package agent

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/RapidAI/CodeClaw/corelib/tooldef"
)

func globToolDefForRepairTest() map[string]interface{} {
	return map[string]interface{}{
		"type": "function",
		"function": map[string]interface{}{
			"name":        "Glob",
			"description": "find files",
			"parameters": map[string]interface{}{
				"type":       "object",
				"properties": map[string]interface{}{"pattern": map[string]interface{}{"type": "string"}},
				"required":   []interface{}{"pattern"},
			},
		},
	}
}

func invalidToolOutputStream() string {
	return "data: {\"error\":{\"message\":\"Tool 'Glob' arguments violate 'required' at /\",\"type\":\"invalid_request_error\",\"code\":\"invalid_tool_output\"}}\n\n"
}

func TestToolOutputCorrectionPromptNamesToolAndRequiredArgs(t *testing.T) {
	err := fmt.Errorf("[http://192.168.1.120:8080/v1/chat/completions] %w", &llm.UpstreamModelError{
		Message: "Tool 'Glob' arguments violate 'required' at / (invalid_tool_output)",
		Code:    "invalid_tool_output",
	})
	if _, ok := toolOutputSchemaRejection(err); !ok {
		t.Fatal("invalid_tool_output upstream rejection was not recognized")
	}
	msg, ok := toolOutputCorrectionPrompt(err, []map[string]interface{}{globToolDefForRepairTest()})
	if !ok {
		t.Fatal("no correction prompt built")
	}
	for _, want := range []string{"Glob", "pattern", "arguments violate 'required'", "必填参数"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("correction prompt missing %q: %s", want, msg)
		}
	}
	if _, ok := toolOutputCorrectionPrompt(&llm.UpstreamModelError{Message: "content policy violation", Code: "content_policy_violation"}, nil); ok {
		t.Fatal("a content-policy rejection must not be treated as a tool-output schema rejection")
	}
	unknownMsg, ok := toolOutputCorrectionPrompt(err, nil)
	if !ok || !strings.Contains(unknownMsg, "没有名为 Glob 的工具") {
		t.Fatalf("a rejected tool missing from the rendered surface needs the unknown-tool hint: %q", unknownMsg)
	}
	rgDef := map[string]interface{}{
		"type": "function",
		"function": map[string]interface{}{
			"name":       "ripgrep",
			"parameters": map[string]interface{}{"type": "object", "required": []string{"pattern"}},
		},
	}
	rgErr := &llm.UpstreamModelError{Message: "Tool 'ripgrep' arguments violate 'required' at /", Code: "invalid_tool_output"}
	if msg, ok := toolOutputCorrectionPrompt(rgErr, []map[string]interface{}{rgDef}); !ok || !strings.Contains(msg, "pattern") {
		t.Fatalf("[]string required names were not rendered: %q", msg)
	}
	flatDef := map[string]interface{}{
		"name":       "Glob",
		"parameters": map[string]interface{}{"type": "object", "required": []string{"pattern"}},
	}
	if msg, ok := toolOutputCorrectionPrompt(err, []map[string]interface{}{flatDef}); !ok || !strings.Contains(msg, "pattern") {
		t.Fatalf("legacy flat tool shape required names were not rendered: %q", msg)
	}
	longErr := fmt.Errorf("invalid_tool_output %s", strings.Repeat("x", 2000))
	bounded, ok := toolOutputCorrectionPrompt(longErr, nil)
	if !ok || strings.Count(bounded, "x") > 500 {
		t.Fatalf("upstream text was not bounded before entering the prompt: %d x's", strings.Count(bounded, "x"))
	}
}

func TestRunLoopRecoversFromUpstreamInvalidToolOutput(t *testing.T) {
	var requests int
	var users []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		body, _ := io.ReadAll(r.Body)
		users = append(users, lastUserContentFromRequest(body))
		if requests == 1 {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, invalidToolOutputStream())
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(textResponse("工具调用已修正，任务完成。"))
	}))
	defer server.Close()
	cb := &mockCallbacks{
		config:    corelib.MaclawLLMConfig{URL: server.URL, Model: "glimmer_1_5", Key: "test-key"},
		maxIter:   6,
		sysPrompt: "sys",
		tools:     []map[string]interface{}{globToolDefForRepairTest()},
	}
	result := RunLoop(cb, "实现游戏核心逻辑", nil, nil)
	if result.Error != "" {
		t.Fatalf("loop failed instead of repairing the model output: %s", result.Error)
	}
	if requests != 2 {
		t.Fatalf("requests = %d, want 2 (one corrective round)", requests)
	}
	if !strings.Contains(users[1], "invalid_tool_output") || !strings.Contains(users[1], "Glob") || !strings.Contains(users[1], "pattern") {
		t.Fatalf("corrective message did not carry the rejection and the Glob required args: %q", users[1])
	}
	if result.Text != "工具调用已修正，任务完成。" {
		t.Fatalf("text = %q", result.Text)
	}
}

func TestRunLoopStopsAfterToolOutputRepairBudget(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, invalidToolOutputStream())
	}))
	defer server.Close()
	cb := &mockCallbacks{
		config:    corelib.MaclawLLMConfig{URL: server.URL, Model: "glimmer_1_5", Key: "test-key"},
		maxIter:   12,
		sysPrompt: "sys",
		tools:     []map[string]interface{}{globToolDefForRepairTest()},
	}
	result := RunLoop(cb, "实现游戏核心逻辑", nil, nil)
	if result.Error == "" || !strings.Contains(result.Error, "invalid_tool_output") {
		t.Fatalf("error = %q, want the upstream rejection after the repair budget is spent", result.Error)
	}
	if requests != maxToolOutputRepairs+1 {
		t.Fatalf("requests = %d, want %d (repair budget bounds the corrective rounds)", requests, maxToolOutputRepairs+1)
	}
}

func TestRunLoopToolOutputRepairBudgetResetsAfterUsableResponse(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		switch requests {
		case 1, 3, 5:
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, invalidToolOutputStream())
		case 2, 4:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(toolCallResponse("bash", `{"command":"true"}`))
		default:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(textResponse("done after three repairs"))
		}
	}))
	defer server.Close()
	cb := &mockCallbacks{
		config:      corelib.MaclawLLMConfig{URL: server.URL, Model: "glimmer_1_5", Key: "test-key"},
		maxIter:     12,
		sysPrompt:   "sys",
		toolResult:  "ok",
		toolOutcome: ToolExecutionOutcomeOK,
		tools: []map[string]interface{}{
			globToolDefForRepairTest(),
			tooldef.BuildToolDef("bash", "Run a command", map[string]interface{}{"type": "object"}),
		},
	}
	result := RunLoop(cb, "实现游戏核心逻辑", nil, nil)
	if result.Error != "" {
		t.Fatalf("three rejections separated by usable responses exhausted the repair budget: %s", result.Error)
	}
	if requests != 6 {
		t.Fatalf("requests = %d, want 6", requests)
	}
	if result.Text != "done after three repairs" {
		t.Fatalf("text = %q", result.Text)
	}
}

func TestRunLoopRepairsInvalidToolOutputCarriedByHTTPStatusBody(t *testing.T) {
	for _, status := range []int{http.StatusUnprocessableEntity, http.StatusInternalServerError} {
		t.Run(fmt.Sprintf("HTTP %d", status), func(t *testing.T) {
			requests := 0
			var users []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				body, _ := io.ReadAll(r.Body)
				users = append(users, lastUserContentFromRequest(body))
				if requests == 1 {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(status)
					_, _ = io.WriteString(w, `{"error":{"message":"Tool 'Glob' arguments violate 'required' at /","type":"invalid_request_error","code":"invalid_tool_output"}}`)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(textResponse("已按纠错重发并完成。"))
			}))
			defer server.Close()
			cb := &mockCallbacks{
				config:    corelib.MaclawLLMConfig{URL: server.URL, Model: "glimmer_1_5", Key: "test-key"},
				maxIter:   6,
				sysPrompt: "sys",
				tools:     []map[string]interface{}{globToolDefForRepairTest()},
			}
			result := RunLoop(cb, "实现游戏核心逻辑", nil, nil)
			if result.Error != "" {
				t.Fatalf("loop failed instead of repairing from the HTTP body: %s", result.Error)
			}
			if requests != 2 {
				t.Fatalf("requests = %d, want 2 (no transient retry before the corrective round)", requests)
			}
			if len(users) < 2 || !strings.Contains(users[1], "invalid_tool_output") || !strings.Contains(users[1], "pattern") {
				t.Fatalf("corrective message did not carry the rejection and the Glob required args: %q", users)
			}
			if result.Text != "已按纠错重发并完成。" {
				t.Fatalf("text = %q", result.Text)
			}
		})
	}
}

func contentWithToolCallResponse(content, name, args string) map[string]interface{} {
	resp := toolCallResponse(name, args)
	choices := resp["choices"].([]map[string]interface{})
	msg := choices[0]["message"].(map[string]interface{})
	msg["content"] = content
	return resp
}

func TestRunLoopErrorAfterDoneCheckKeepsPriorDeliverable(t *testing.T) {
	var requests int
	var users []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		body, _ := io.ReadAll(r.Body)
		users = append(users, lastUserContentFromRequest(body))
		switch requests {
		case 1:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(toolCallResponse("bash", `{"command":"true"}`))
		case 2:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(textResponse("T2 游戏核心逻辑已完成，测试全部通过。"))
		case 3:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(contentWithToolCallResponse("先核验未关闭问题与上一轮交付状态。", "bash", `{"command":"true"}`))
		default:
			// A permanent upstream rejection that is not a tool-output
			// schema error: the loop ends on the ordinary LLM call failure.
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "data: {\"error\":{\"message\":\"content policy violation\",\"code\":\"content_policy_violation\"}}\n\n")
		}
	}))
	defer server.Close()
	cb := &mockCallbacks{
		config:      corelib.MaclawLLMConfig{URL: server.URL, Model: "glimmer_1_5", Key: "test-key"},
		maxIter:     8,
		sysPrompt:   "sys",
		toolResult:  "fail",
		toolOutcome: ToolExecutionOutcomeError,
		tools:       []map[string]interface{}{tooldef.BuildToolDef("bash", "Run a command", map[string]interface{}{"type": "object"})},
	}
	result := RunLoop(cb, "实现游戏核心逻辑", nil, nil)
	if requests < 4 {
		t.Fatalf("requests = %d, want the done-check round then the failure", requests)
	}
	if !strings.Contains(users[2], "还有未关闭问题") {
		t.Fatalf("request 3 did not carry the done-check nudge: %q", users[2])
	}
	if result.Error == "" || !strings.Contains(result.Error, "LLM call failed") {
		t.Fatalf("error = %q, want LLM call failed", result.Error)
	}
	if result.Text != "T2 游戏核心逻辑已完成，测试全部通过。" {
		t.Fatalf("fallback text was replaced by the nudge acknowledgement: %q", result.Text)
	}
}

func TestCloseOpenOnTrustClosesSiblingFamilyOpens(t *testing.T) {
	state := NewWorkingState("交付游戏")
	var fail workingStateBatch
	fail.note(state, "edit_file", `{"path":"tests/game_tests.cpp","old_string":"a","new_string":"b"}`, ToolExecutionOutcomeError)
	_ = fail.apply(state)
	if UnclosedOpenCount(state) != 1 {
		t.Fatalf("setup open: %+v", state.Open)
	}
	// A success on a DIFFERENT file must not settle the failed edit.
	var otherFile workingStateBatch
	otherFile.note(state, "edit_lines", `{"path":"src/Game.cpp","start_line":1,"end_line":1,"content":"x"}`, ToolExecutionOutcomeOK)
	_ = otherFile.apply(state)
	if UnclosedOpenCount(state) != 1 {
		t.Fatalf("an edit of another file closed the failed edit open: %+v", state.Open)
	}
	// The model switched from edit_file (line-ending mismatch) to edit_lines
	// and edited the same file; relative and absolute paths name the same
	// file. The earlier edit failure is settled.
	var ok workingStateBatch
	ok.note(state, "edit_lines", `{"path":`+"\""+`E:\\work\\game\\tests\\game_tests.cpp`+"\""+`,"start_line":1,"end_line":1,"content":"x"}`, ToolExecutionOutcomeOK)
	_ = ok.apply(state)
	if UnclosedOpenCount(state) != 0 {
		t.Fatalf("same-file success left the edit_file open unclosed: %+v", state.Open)
	}

	state = NewWorkingState("交付游戏")
	var navFail workingStateBatch
	navFail.note(state, "code_navigation", `{"operation":"explore","query":"Game Mole"}`, ToolExecutionOutcomeError)
	_ = navFail.apply(state)
	if UnclosedOpenCount(state) != 1 {
		t.Fatalf("setup open: %+v", state.Open)
	}
	var readOK workingStateBatch
	readOK.note(state, "read_file", `{"path":"src/Game.h"}`, ToolExecutionOutcomeOK)
	_ = readOK.apply(state)
	if UnclosedOpenCount(state) != 0 {
		t.Fatalf("read success left the code_navigation open unclosed: %+v", state.Open)
	}

	// A bash failure is a different capability family: a file success must
	// not settle it, or the done-check would lose a real unresolved failure.
	state = NewWorkingState("交付游戏")
	var bashFail workingStateBatch
	bashFail.note(state, "bash", `{"command":"g++ tests.cpp"}`, ToolExecutionOutcomeError)
	_ = bashFail.apply(state)
	var writeOK workingStateBatch
	writeOK.note(state, "write_file", `{"path":"a.go","content":"x"}`, ToolExecutionOutcomeOK)
	_ = writeOK.apply(state)
	if UnclosedOpenCount(state) != 1 || state.Open[0].Tool != "bash" {
		t.Fatalf("bash open must survive a file success: %+v", state.Open)
	}
}
