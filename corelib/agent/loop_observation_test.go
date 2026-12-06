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

// observedCallCallbacks is a host that knows one tool call only looked at
// the world.
type observedCallCallbacks struct {
	mockCallbacks
}

func (o *observedCallCallbacks) IdenticalSuccessIsPollArgs(name, argsJSON string) bool {
	return strings.EqualFold(strings.TrimSpace(name), "desktop")
}

// Bot 5 (2026-12-06): the bot re-read the same page with the same call
// and got the same summary back, and the drift guard ended the whole turn
// with "相同参数已经执行成功，停止重复。要改结果，请换参数。" — a run whose three
// posts were already published was reported as a failure. An observation
// the host classified as such gets a note, not the end of the turn.
func TestRunLoopObservedRepeatDoesNotEndTheTurn(t *testing.T) {
	callCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		var respData map[string]interface{}
		if callCount <= 4 {
			respData = map[string]interface{}{
				"choices": []map[string]interface{}{
					{
						"message": map[string]interface{}{
							"role":    "assistant",
							"content": "",
							"tool_calls": []map[string]interface{}{
								{
									"id":   fmt.Sprintf("call_%d", callCount),
									"type": "function",
									"function": map[string]interface{}{
										"name":      "desktop",
										"arguments": `{"action":"navigate","url":"https://creator.xiaohongshu.com/new/note-manager"}`,
									},
								},
							},
						},
						"finish_reason": "tool_calls",
					},
				},
			}
		} else {
			respData = map[string]interface{}{
				"choices": []map[string]interface{}{
					{
						"message":       map[string]interface{}{"role": "assistant", "content": "三个平台都发出去了。"},
						"finish_reason": "stop",
					},
				},
			}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(respData)
	}))
	defer server.Close()

	cb := &observedCallCallbacks{mockCallbacks{
		config:     corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
		maxIter:    20,
		sysPrompt:  "test",
		tools:      []map[string]interface{}{tooldef.BuildToolDef("desktop", "cloud desktop", map[string]interface{}{"type": "object"})},
		toolResult: "opened in a new tab",
	}}

	result := RunLoop(cb, "发到知乎、CSDN和小红书", nil, nil)
	if result.Error != "" {
		t.Fatalf("an identical observation must not end the turn: %q", result.Error)
	}
	if result.HardExit {
		t.Fatal("an identical observation must not be a hard exit")
	}
	injected := false
	for _, e := range result.HistoryDelta {
		if e.Role != "user" {
			continue
		}
		if s, ok := e.Content.(string); ok && strings.Contains(s, "你已经用相同的参数做了同一个读取") {
			injected = true
			break
		}
	}
	if !injected {
		t.Fatal("the observation note was never injected")
	}
}

// A truncated preview is not the observation: two cuts of a growing page
// share the marker, and comparing it would stop a read whose page is
// still changing.
func TestObservedTruncatedResultIsNotARepeat(t *testing.T) {
	cut := "line\n\n... (已截断，共 20000 字节) ...\n\nline"
	calls := repeatToolCalls("desktop", `{"action":"probe"}`, cut, true, true, 3)
	for i := range calls {
		calls[i].observed = true
	}
	if _, seen := repeatedObservedCall(calls); seen != 1 {
		t.Fatalf("a truncated preview must not count as the same observation, seen=%d", seen)
	}
}

// A call the host classified as an observation is not a stalled continuous
// call: the same summary is not the same state.
func TestObservedCallIsNotAStalledContinuousCall(t *testing.T) {
	stalled := repeatToolCalls("desktop", `{"action":"navigate","url":"https://creator.xiaohongshu.com/new/note-manager"}`, "opened in a new tab", true, true, 3)
	if _, seen := repeatedStalledContinuousCall(stalled); seen != 3 {
		t.Fatalf("without the host's answer the repeat must still look stalled, seen=%d", seen)
	}
	for i := range stalled {
		stalled[i].observed = true
	}
	if _, seen := repeatedStalledContinuousCall(stalled); seen != 0 {
		t.Fatalf("an observation must not look stalled, seen=%d", seen)
	}
	id, seen := repeatedObservedCall(stalled)
	if seen != 3 || id == "" {
		t.Fatalf("identical observation seen=%d id=%q", seen, id)
	}
}
