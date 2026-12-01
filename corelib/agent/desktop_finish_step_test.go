package agent

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/tooldef"
)

type finishGateCallbacks struct {
	mockCallbacks
	needs bool
	armed bool
	calls []string
}

func (g *finishGateCallbacks) DesktopNeedsFinish() bool { return g.needs }
func (g *finishGateCallbacks) ArmDesktopFinishStep()    { g.armed = true }
func (g *finishGateCallbacks) ClearDesktopFinishStep()  { g.armed = false }
func (g *finishGateCallbacks) DesktopFinishArmed() (bool, string) {
	if !g.armed {
		return false, ""
	}
	return true, "desktop"
}
func (g *finishGateCallbacks) ExecuteToolStructured(name, args string) ToolExecutionResult {
	g.calls = append(g.calls, name+" "+args)
	return ToolExecutionResult{Result: "finish recorded", Outcome: ToolExecutionOutcomeOK}
}

type finishPinningCallbacks struct {
	finishGateCallbacks
	pinned []map[string]interface{}
}

func (g *finishPinningCallbacks) PinModelTools([]map[string]interface{}) []map[string]interface{} {
	return g.pinned
}

func TestFinishOnlyToolSurvivesPromptPinning(t *testing.T) {
	desktop := tooldef.BuildToolDef("desktop", "desktop", map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"action": map[string]interface{}{"type": "string", "enum": []interface{}{"bash", "finish"}},
		},
	})
	bash := tooldef.BuildToolDef("bash", "bash", map[string]interface{}{"type": "object"})
	full := []map[string]interface{}{desktop, bash}
	cb := &finishPinningCallbacks{pinned: full}
	cb.armed = true
	cb.tools = full
	got := buildToolsForModelRequest(cb, "", 0)
	if len(got) != 1 || tooldef.Name(got[0]) != "desktop" {
		t.Fatalf("finish-only surface %#v", got)
	}
	fn, _ := got[0]["function"].(map[string]interface{})
	params, _ := fn["parameters"].(map[string]interface{})
	props, _ := params["properties"].(map[string]interface{})
	action, _ := props["action"].(map[string]interface{})
	raw, _ := json.Marshal(action["enum"])
	if string(raw) != `["finish"]` {
		t.Fatalf("finish-only action enum %s surface %#v", raw, got)
	}
}

func TestFinishOnlyStepRejectsOtherToolsAtExecution(t *testing.T) {
	cb := &finishGateCallbacks{}
	cb.armed = true
	if result, rejected := authorizeLoopTool(cb, "bash", `{}`); !rejected || result.Outcome != ToolExecutionOutcomeError {
		t.Fatalf("bash during finish step result=%+v rejected=%v", result, rejected)
	}
	if result, rejected := authorizeLoopTool(cb, "desktop", `{"action":"bash"}`); !rejected || result.Outcome != ToolExecutionOutcomeError {
		t.Fatalf("non-finish desktop action result=%+v rejected=%v", result, rejected)
	}
	if result, rejected := authorizeLoopTool(cb, "desktop", `{"action":"finish","outcome":"done"}`); rejected {
		t.Fatalf("finish itself rejected: %+v", result)
	}
}

func TestForcedFinishStepUsesOnlyThatTool(t *testing.T) {
	var choices []string
	var enums []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			ToolChoice interface{}              `json:"tool_choice"`
			Tools      []map[string]interface{} `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(payload.ToolChoice)
		choices = append(choices, string(raw))
		enum := ""
		if len(payload.Tools) == 1 {
			fn, _ := payload.Tools[0]["function"].(map[string]interface{})
			params, _ := fn["parameters"].(map[string]interface{})
			props, _ := params["properties"].(map[string]interface{})
			action, _ := props["action"].(map[string]interface{})
			encoded, _ := json.Marshal(action["enum"])
			enum = string(encoded)
		}
		enums = append(enums, enum)
		switch len(choices) {
		case 1:
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"做好了"},"finish_reason":"stop"}]}`)
		case 2:
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call-finish","type":"function","function":{"name":"desktop","arguments":"{\"action\":\"finish\",\"outcome\":\"done\",\"text\":\"做好了\"}"}}]},"finish_reason":"tool_calls"}]}`)
		default:
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"做好了"},"finish_reason":"stop"}]}`)
		}
	}))
	defer server.Close()
	desktop := tooldef.BuildToolDef("desktop", "desktop", map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"action": map[string]interface{}{"type": "string", "enum": []interface{}{"bash", "finish"}},
		},
	})
	cb := &finishGateCallbacks{mockCallbacks: mockCallbacks{
		config:     corelib.MaclawLLMConfig{URL: server.URL, Model: "test"},
		maxIter:    4,
		sysPrompt:  "sys",
		tools:      []map[string]interface{}{desktop, tooldef.BuildToolDef("bash", "bash", map[string]interface{}{"type": "object"})},
		toolResult: "finish recorded",
	}, needs: true}
	result := RunLoop(cb, "做完告诉我", nil, server.Client())
	if result.Error != "" || result.Text != "做好了" {
		t.Fatalf("result=%+v", result)
	}
	if len(choices) < 2 || choices[1] == "null" || !strings.Contains(choices[1], "desktop") {
		t.Fatalf("tool choices %#v", choices)
	}
	if enums[1] != `["finish"]` {
		t.Fatalf("finish enum %q choices %#v", enums[1], choices)
	}
	if len(cb.calls) != 1 || !strings.Contains(cb.calls[0], "finish") {
		t.Fatalf("calls %#v", cb.calls)
	}
	// finish has run, so the next iteration is a normal step. The gate stays
	// armed only if the loop never clears it.
	if len(choices) < 3 || enums[2] == `["finish"]` || strings.Contains(choices[2], `"desktop"`) {
		t.Fatalf("finish stayed armed: choices %#v enums %#v", choices, enums)
	}
	if cb.armed {
		t.Fatal("finish-only flag still set after finish ran")
	}
}

type finishDeclarerCallbacks struct {
	mockCallbacks
	declared bool
	sentence string
	calls    []string
}

func (g *finishDeclarerCallbacks) DesktopFinishDeclared() (string, bool) {
	return g.sentence, g.declared
}
func (g *finishDeclarerCallbacks) ExecuteToolStructured(name, args string) ToolExecutionResult {
	g.calls = append(g.calls, name+" "+args)
	if strings.Contains(args, `"finish"`) {
		g.declared = true
	}
	return ToolExecutionResult{Result: "recorded", Outcome: ToolExecutionOutcomeOK}
}

func TestDeclaredFinishEndsTurnAfterBatch(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		// The model declares finish mid-batch and keeps asking for more
		// calls. The turn must end after the declaring batch, so only one
		// request may ever arrive.
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call-finish","type":"function","function":{"name":"desktop","arguments":"{\"action\":\"finish\",\"outcome\":\"done\",\"text\":\"购物成功，订单完成\"}"}},{"id":"call-bash","type":"function","function":{"name":"bash","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
	}))
	defer server.Close()
	desktop := tooldef.BuildToolDef("desktop", "desktop", map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"action": map[string]interface{}{"type": "string", "enum": []interface{}{"bash", "finish"}},
		},
	})
	cb := &finishDeclarerCallbacks{
		mockCallbacks: mockCallbacks{
			config:    corelib.MaclawLLMConfig{URL: server.URL, Model: "test"},
			maxIter:   8,
			sysPrompt: "sys",
			tools:     []map[string]interface{}{desktop, tooldef.BuildToolDef("bash", "bash", map[string]interface{}{"type": "object"})},
		},
		sentence: "购物成功，订单完成",
	}
	result := RunLoop(cb, "买瓶饮料", nil, server.Client())
	if result.Error != "" || result.Text != "购物成功，订单完成" {
		t.Fatalf("result=%+v", result)
	}
	if requests != 1 {
		t.Fatalf("declared finish did not end the turn: requests=%d calls=%#v", requests, cb.calls)
	}
	// The batch is atomic: every call in the declaring response ran before
	// the turn ended.
	if len(cb.calls) != 2 {
		t.Fatalf("declaring batch did not complete: %#v", cb.calls)
	}
}

func TestDeepSeekFlashFinishStepUsesExpressibleToolChoice(t *testing.T) {
	var choices []string
	var parallels []interface{}
	var enums []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			ToolChoice        interface{}              `json:"tool_choice"`
			ParallelToolCalls interface{}              `json:"parallel_tool_calls"`
			Tools             []map[string]interface{} `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(payload.ToolChoice)
		choices = append(choices, string(raw))
		parallels = append(parallels, payload.ParallelToolCalls)
		enum := ""
		if len(payload.Tools) == 1 {
			fn, _ := payload.Tools[0]["function"].(map[string]interface{})
			params, _ := fn["parameters"].(map[string]interface{})
			props, _ := params["properties"].(map[string]interface{})
			action, _ := props["action"].(map[string]interface{})
			encoded, _ := json.Marshal(action["enum"])
			enum = string(encoded)
		}
		enums = append(enums, enum)
		switch len(choices) {
		case 1:
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"做好了"},"finish_reason":"stop"}]}`)
		case 2:
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call-finish","type":"function","function":{"name":"desktop","arguments":"{\"action\":\"finish\",\"outcome\":\"done\",\"text\":\"做好了\"}"}}]},"finish_reason":"tool_calls"}]}`)
		default:
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"做好了"},"finish_reason":"stop"}]}`)
		}
	}))
	defer server.Close()
	desktop := tooldef.BuildToolDef("desktop", "desktop", map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"action": map[string]interface{}{"type": "string", "enum": []interface{}{"bash", "finish"}},
		},
	})
	cb := &finishGateCallbacks{mockCallbacks: mockCallbacks{
		config:    corelib.MaclawLLMConfig{URL: server.URL, Model: "deepseek-v4-flash"},
		maxIter:   4,
		sysPrompt: "sys",
		tools:     []map[string]interface{}{desktop, tooldef.BuildToolDef("bash", "bash", map[string]interface{}{"type": "object"})},
	}, needs: true}
	result := RunLoop(cb, "查询北京当前天气并在桌面显示结果", nil, server.Client())
	if result.Error != "" || result.Text != "做好了" {
		t.Fatalf("result=%+v choices=%#v", result, choices)
	}
	finishAt := -1
	for i, enum := range enums {
		if enum == `["finish"]` {
			finishAt = i
			break
		}
	}
	if finishAt < 0 || choices[finishAt] != `"auto"` || parallels[finishAt] != false {
		t.Fatalf("finish request choices %#v parallels %#v enums %#v", choices, parallels, enums)
	}
	if len(cb.calls) != 1 || !strings.Contains(cb.calls[0], "finish") {
		t.Fatalf("calls %#v", cb.calls)
	}
}

func TestProjectDeepSeekFlashInvocationPolicy(t *testing.T) {
	flash := corelib.MaclawLLMConfig{URL: "https://api.deepseek.com/v1", Model: "deepseek-v4-flash"}
	forced := ToolSurfaceInvocationPolicy{
		Envelope:          ToolSurfaceEnvelopeOpenAIChat,
		ToolChoice:        ToolSurfaceToolChoice{Mode: ToolSurfaceToolChoiceSpecific, Name: "desktop"},
		ParallelToolCalls: ToolSurfaceOptionalBool{Present: true, Value: false},
	}
	got := projectDeepSeekFlashInvocationPolicy(flash, forced)
	if got.ToolChoice.Mode != ToolSurfaceToolChoiceAuto || got.ToolChoice.Name != "" || !got.ParallelToolCalls.Present || got.ParallelToolCalls.Value {
		t.Fatalf("projected %#v", got)
	}
	required := forced
	required.ToolChoice = ToolSurfaceToolChoice{Mode: ToolSurfaceToolChoiceRequired}
	if got := projectDeepSeekFlashInvocationPolicy(flash, required); got.ToolChoice.Mode != ToolSurfaceToolChoiceAuto {
		t.Fatalf("required projected %#v", got.ToolChoice)
	}
	for _, mode := range []string{ToolSurfaceToolChoiceNone, ToolSurfaceToolChoiceAuto, ToolSurfaceToolChoiceProviderDefault} {
		policy := forced
		policy.ToolChoice = ToolSurfaceToolChoice{Mode: mode}
		if got := projectDeepSeekFlashInvocationPolicy(flash, policy); got.ToolChoice.Mode != mode {
			t.Fatalf("mode %s became %s", mode, got.ToolChoice.Mode)
		}
	}
	if got := projectDeepSeekFlashInvocationPolicy(corelib.MaclawLLMConfig{Model: "gpt-test"}, forced); got.ToolChoice.Mode != ToolSurfaceToolChoiceSpecific || got.ToolChoice.Name != "desktop" {
		t.Fatalf("non-flash projected %#v", got.ToolChoice)
	}
	responses := flash
	responses.WireAPI = "responses"
	if got := projectDeepSeekFlashInvocationPolicy(responses, forced); got.ToolChoice.Mode != ToolSurfaceToolChoiceSpecific {
		t.Fatalf("responses projected %#v", got.ToolChoice)
	}
}
