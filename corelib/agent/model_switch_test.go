package agent

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/llm"
)

func TestSanitizeConversationForModelSwitch(t *testing.T) {
	origAssistant := map[string]interface{}{
		"role":              "assistant",
		"content":           []interface{}{map[string]interface{}{"type": "thinking", "thinking": "secret", "signature": "sig-1"}, map[string]interface{}{"type": "redacted_thinking", "data": "enc"}, map[string]interface{}{"type": "text", "text": "hello"}},
		"reasoning_content": "private cot",
		"thought_signature": "top-sig",
		"tool_calls": []llm.ToolCall{{
			ID:                   "call_1",
			Type:                 "function",
			ThoughtSignature:     "tc-sig",
			GoogleFunctionCallID: "g-1",
		}},
	}
	origMapToolCall := map[string]interface{}{
		"role":    "assistant",
		"content": "ok",
		"tool_calls": []interface{}{
			map[string]interface{}{
				"id":                "call_2",
				"thought_signature": "map-sig",
				"extra_content": map[string]interface{}{
					"google": map[string]interface{}{"function_call_id": "g-2"},
				},
			},
		},
	}
	origTypedMapToolCall := map[string]interface{}{
		"role":    "assistant",
		"content": "ok",
		"tool_calls": []map[string]interface{}{
			{
				"id":                      "call_3",
				"thought_signature":       "typed-map-sig",
				"google_function_call_id": "fc-3",
				"extra_content": map[string]interface{}{
					"google": map[string]interface{}{"function_call_id": "g-3", "thought_signature": "g-sig-3"},
				},
			},
		},
	}
	userMsg := map[string]interface{}{"role": "user", "content": "hi"}
	conv := []interface{}{userMsg, origAssistant, origMapToolCall, origTypedMapToolCall}

	got := sanitizeConversationForModelSwitch(conv)
	if len(got) != 4 {
		t.Fatalf("len=%d, want 4", len(got))
	}
	// Original message must not be mutated.
	if origAssistant["thought_signature"] != "top-sig" || origAssistant["reasoning_content"] != "private cot" {
		t.Fatalf("original assistant message was mutated: %+v", origAssistant)
	}
	cleaned := got[1].(map[string]interface{})
	if _, exists := cleaned["thought_signature"]; exists {
		t.Fatalf("thought_signature should be removed: %+v", cleaned)
	}
	if rc, ok := cleaned["reasoning_content"].(string); !ok || rc != "" {
		t.Fatalf("reasoning_content = %#v, want empty string", cleaned["reasoning_content"])
	}
	blocks := cleaned["content"].([]interface{})
	if len(blocks) != 1 || blocks[0].(map[string]interface{})["type"] != "text" {
		t.Fatalf("thinking blocks were not stripped: %+v", blocks)
	}
	tcs := cleaned["tool_calls"].([]llm.ToolCall)
	if tcs[0].ThoughtSignature != "" || tcs[0].GoogleFunctionCallID != "" {
		t.Fatalf("tool call signatures were not cleared: %+v", tcs[0])
	}

	cleaned2 := got[2].(map[string]interface{})
	tc2 := cleaned2["tool_calls"].([]interface{})[0].(map[string]interface{})
	if _, exists := tc2["thought_signature"]; exists {
		t.Fatalf("map tool_call thought_signature should be removed: %+v", tc2)
	}
	if _, exists := tc2["extra_content"]; exists {
		t.Fatalf("empty extra_content should be removed: %+v", tc2)
	}

	cleaned3 := got[3].(map[string]interface{})
	tc3 := cleaned3["tool_calls"].([]map[string]interface{})[0]
	if _, exists := tc3["thought_signature"]; exists {
		t.Fatalf("typed map tool_call thought_signature should be removed: %+v", tc3)
	}
	if _, exists := tc3["google_function_call_id"]; exists {
		t.Fatalf("typed map tool_call google_function_call_id should be removed: %+v", tc3)
	}
	if _, exists := tc3["extra_content"]; exists {
		t.Fatalf("empty extra_content should be removed from typed map tool_call: %+v", tc3)
	}
}

type nextRequestSwitchCallbacks struct {
	mockCallbacks
	mu              sync.Mutex
	next            corelib.MaclawLLMConfig
	switched        bool
	progress        []string
	promptModelSeen []string
}

func (c *nextRequestSwitchCallbacks) GetLLMConfig() corelib.MaclawLLMConfig {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.config
}

func (c *nextRequestSwitchCallbacks) BuildSystemPrompt(userText string, isFirstTurn bool) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.promptModelSeen = append(c.promptModelSeen, c.config.Model)
	return "sys:" + c.config.Model
}

func (c *nextRequestSwitchCallbacks) ExecuteTool(name, argsJSON string) string {
	c.mu.Lock()
	c.switched = true
	c.mu.Unlock()
	return "tool-ok"
}

func (c *nextRequestSwitchCallbacks) ExecuteToolStructured(name, argsJSON string) ToolExecutionResult {
	res := c.ExecuteTool(name, argsJSON)
	return ToolExecutionResult{Result: res, Outcome: executionOutcomeFromToolOutcome(classifyToolResult(res).kind)}
}

func (c *nextRequestSwitchCallbacks) RefreshLLMSelection(current corelib.MaclawLLMConfig) (corelib.MaclawLLMConfig, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.switched || !LLMSelectionChanged(current, c.next) {
		return corelib.MaclawLLMConfig{}, false
	}
	c.config = c.next
	return c.next, true
}

func (c *nextRequestSwitchCallbacks) OnProgress(text string) {
	c.mu.Lock()
	c.progress = append(c.progress, text)
	c.mu.Unlock()
}

func TestRunLoopAdoptsModelSwitchOnNextRequest(t *testing.T) {
	var (
		mu             sync.Mutex
		modelsSeen     []string
		secondReqBody  string
		secondSysText  string
		requestCounter int
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var payload struct {
			Model    string                   `json:"model"`
			Messages []map[string]interface{} `json:"messages"`
		}
		_ = json.Unmarshal(body, &payload)
		mu.Lock()
		requestCounter++
		reqN := requestCounter
		modelsSeen = append(modelsSeen, payload.Model)
		if reqN == 2 {
			secondReqBody = string(body)
			if len(payload.Messages) > 0 {
				secondSysText, _ = payload.Messages[0]["content"].(string)
			}
		}
		mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		if reqN == 1 {
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"role\":\"assistant\",\"reasoning_content\":\"old model private cot\",\"thought_signature\":\"old-sig-123\",\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"type\":\"function\",\"function\":{\"name\":\"echo\",\"arguments\":\"{}\"},\"thought_signature\":\"tc-sig-123\"}]},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n")
			return
		}
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"role\":\"assistant\",\"content\":\"all done\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()

	cb := &nextRequestSwitchCallbacks{
		mockCallbacks: mockCallbacks{
			config: corelib.MaclawLLMConfig{URL: server.URL, Model: "old-model", ProviderName: "ProvA"},
			tools: []map[string]interface{}{{
				"type": "function",
				"function": map[string]interface{}{
					"name":       "echo",
					"parameters": map[string]interface{}{"type": "object", "properties": map[string]interface{}{}},
				},
			}},
			maxIter: 4,
		},
		next: corelib.MaclawLLMConfig{URL: server.URL, Model: "new-model", ProviderName: "ProvB"},
	}

	result := RunLoop(cb, "run tool then answer", nil, server.Client())
	if result.Error != "" || result.Text != "all done" {
		t.Fatalf("result=%+v", result)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(modelsSeen) != 2 || modelsSeen[0] != "old-model" || modelsSeen[1] != "new-model" {
		t.Fatalf("modelsSeen=%v, want [old-model new-model]", modelsSeen)
	}
	if strings.Contains(secondReqBody, "old-sig-123") || strings.Contains(secondReqBody, "tc-sig-123") {
		t.Fatalf("second request leaked previous model thought_signature: %s", secondReqBody)
	}
	if strings.Contains(secondReqBody, "old model private cot") {
		t.Fatalf("second request leaked previous model reasoning_content: %s", secondReqBody)
	}
	if !strings.Contains(secondSysText, "sys:new-model") {
		t.Fatalf("system prompt was not refreshed for new model: %q", secondSysText)
	}
	if result.Route.Model != "new-model" || result.Usage.Model != "new-model" {
		t.Fatalf("route/usage not updated: route=%+v usage=%+v", result.Route, result.Usage)
	}
	joined := strings.Join(cb.progress, "\n")
	if !strings.Contains(joined, "已从「ProvA/old-model」改用「ProvB/new-model」，从本轮请求开始生效。") {
		t.Fatalf("progress=%q, want next-request switch status", joined)
	}
}
