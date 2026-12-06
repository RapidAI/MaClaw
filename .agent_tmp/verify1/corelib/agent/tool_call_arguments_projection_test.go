package agent

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/RapidAI/CodeClaw/corelib/tooldef"
	"github.com/RapidAI/CodeClaw/corelib/toolresult"
)

type toolArgumentProjectingCallbacks struct {
	*mockCallbacks
}

func (c *toolArgumentProjectingCallbacks) ProjectToolCallArguments(conversation []interface{}, history []ConversationEntry, call llm.ToolCall) ([]interface{}, []ConversationEntry) {
	if len(call.Function.Arguments) < 100 {
		return conversation, history
	}
	const summary = `{"_context_compressed":true,"preview":"recoverable"}`
	for _, raw := range conversation {
		msg, ok := raw.(map[string]interface{})
		if !ok || msg["role"] != "assistant" {
			continue
		}
		calls, ok := msg["tool_calls"].([]llm.ToolCall)
		if !ok {
			continue
		}
		calls = append([]llm.ToolCall(nil), calls...)
		for i := range calls {
			if calls[i].ID == call.ID {
				calls[i].Function.Arguments = summary
			}
		}
		msg["tool_calls"] = calls
	}
	for i := range history {
		calls, ok := history[i].ToolCalls.([]llm.ToolCall)
		if !ok {
			continue
		}
		calls = append([]llm.ToolCall(nil), calls...)
		for j := range calls {
			if calls[j].ID == call.ID {
				calls[j].Function.Arguments = summary
			}
		}
		history[i].ToolCalls = calls
	}
	return conversation, history
}

func TestRunLoopProjectsArgumentsWithoutChangingExecutionInput(t *testing.T) {
	original := `{"command":"` + strings.Repeat("x", 5000) + `"}`
	const summary = `{"_context_compressed":true,"preview":"recoverable"}`
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.Header().Set("Content-Type", "application/json")
		if requests == 1 {
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"choices": []interface{}{map[string]interface{}{
					"message": map[string]interface{}{
						"role": "assistant", "content": "",
						"tool_calls": []interface{}{map[string]interface{}{
							"id": "call-large", "type": "function",
							"function": map[string]interface{}{"name": "bash", "arguments": original},
						}},
					},
					"finish_reason": "tool_calls",
				}},
			})
			return
		}
		var payload struct {
			Messages []map[string]interface{} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
			return
		}
		found := false
		for _, msg := range payload.Messages {
			if msg["role"] != "assistant" {
				continue
			}
			calls, _ := msg["tool_calls"].([]interface{})
			for _, raw := range calls {
				call, _ := raw.(map[string]interface{})
				fn, _ := call["function"].(map[string]interface{})
				if call["id"] == "call-large" {
					found = true
					if got := fmt.Sprint(fn["arguments"]); got != summary {
						t.Errorf("next outbound arguments = %q, want compact preview", got)
					}
				}
			}
		}
		if !found {
			t.Error("next outbound request omitted the projected assistant tool call")
		}
		_ = json.NewEncoder(w).Encode(textResponse("done"))
	}))
	defer server.Close()

	cb := &toolArgumentProjectingCallbacks{mockCallbacks: &mockCallbacks{
		config:     corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
		maxIter:    2,
		sysPrompt:  "sys",
		tools:      []map[string]interface{}{tooldef.BuildToolDef("bash", "Run", map[string]interface{}{"type": "object"})},
		toolResult: "ok",
	}}
	result := RunLoop(cb, "run", nil, server.Client())
	if result.Error != "" || result.Text != "done" {
		t.Fatalf("result=%+v", result)
	}
	if len(cb.toolArgs) != 1 || cb.toolArgs[0] != original {
		t.Fatalf("execution input changed: %#v", cb.toolArgs)
	}
	found := false
	for _, entry := range result.HistoryDelta {
		calls, ok := entry.ToolCalls.([]llm.ToolCall)
		if !ok {
			continue
		}
		for _, call := range calls {
			if call.ID == "call-large" {
				found = true
				if call.Function.Arguments != summary {
					t.Fatalf("durable history kept original arguments: %d bytes", len(call.Function.Arguments))
				}
			}
		}
	}
	if !found {
		t.Fatal("history delta omitted the projected tool call")
	}
}

func TestRepairToolCallArgumentsRestoresOnlyProjectedValues(t *testing.T) {
	const original = `{"pattern":"desktop_type"}`
	const wrapper = `{"_context_compressed":true,"preview":"wrapped"}`
	repair := func(args string) (string, bool) {
		if args == wrapper {
			return original, true
		}
		return "", false
	}
	calls := []llm.ToolCall{{
		ID:       "call-1",
		Function: llm.ToolCallFunction{Name: "ripgrep", Arguments: wrapper},
	}, {
		ID:       "call-2",
		Function: llm.ToolCallFunction{Name: "read_file", Arguments: `{"path":"a.go"}`},
	}}
	got := RepairToolCallArguments(calls, repair).([]llm.ToolCall)
	if got[0].Function.Arguments != original {
		t.Fatalf("projected arguments = %s", got[0].Function.Arguments)
	}
	if got[1].Function.Arguments != `{"path":"a.go"}` {
		t.Fatalf("real arguments changed: %s", got[1].Function.Arguments)
	}
	if calls[0].Function.Arguments != wrapper {
		t.Fatal("repair mutated the input slice")
	}

	asMaps := []interface{}{map[string]interface{}{
		"id": "call-1",
		"function": map[string]interface{}{
			"name":      "ripgrep",
			"arguments": wrapper,
		},
	}}
	repaired := RepairToolCallArguments(asMaps, repair).([]interface{})
	fn := repaired[0].(map[string]interface{})["function"].(map[string]interface{})
	if fn["arguments"] != original {
		t.Fatalf("map arguments = %#v", fn["arguments"])
	}
	if asMaps[0].(map[string]interface{})["function"].(map[string]interface{})["arguments"] != wrapper {
		t.Fatal("repair mutated the input map")
	}
}

func TestHealProjectedToolCallArgumentsKeepsTheSpillFooter(t *testing.T) {
	const original = `{"pattern":"desktop_type"}`
	const wrapper = `{"_context_compressed":true,"preview":"wrapped"}`
	calls := []llm.ToolCall{{
		ID:       "call-1",
		Function: llm.ToolCallFunction{Name: "ripgrep", Arguments: wrapper},
	}}
	history := []ConversationEntry{
		{Role: "assistant", ToolCalls: calls},
		{Role: "tool", ToolCallID: "call-1", Content: "missing pattern"},
		{Role: "tool", ToolCallID: "call-2", Content: "ok"},
	}
	HealProjectedToolCallArguments(history, func(args string) (string, string, bool) {
		if args == wrapper {
			return original, "spill-1", true
		}
		return "", "", false
	})
	if got := history[0].ToolCalls.([]llm.ToolCall)[0].Function.Arguments; got != original {
		t.Fatalf("arguments = %s", got)
	}
	if calls[0].Function.Arguments != wrapper {
		t.Fatal("heal mutated the input slice")
	}
	content, _ := history[1].Content.(string)
	if !strings.Contains(content, "missing pattern") || !strings.Contains(content, "id: spill-1") || !strings.Contains(content, toolresult.HandleFooterMarker) {
		t.Fatalf("tool result = %q", content)
	}
	if history[2].Content != "ok" {
		t.Fatalf("unrelated tool result changed: %#v", history[2].Content)
	}
}
