package agent

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/tooldef"
)

// askUserDeferHook models the supplement hook: a supplement is queued while
// the tool call runs, so the ask_user marker that call returned must not end
// the turn. The next iteration folds the supplement in and the model re-plans.
type askUserDeferHook struct {
	DefaultLoopHooks
	pending     atomic.Bool
	injected    atomic.Bool
	deferredFor atomic.Int32
}

func (h *askUserDeferHook) TransformConversation(conversation []interface{}) []interface{} {
	if !h.pending.CompareAndSwap(true, false) {
		return nil
	}
	h.injected.Store(true)
	next := append([]interface{}(nil), conversation...)
	return append(next, map[string]string{"role": "system", "content": "[supplementary] 用户改口：重新找30多块钱的纯牛奶"})
}

func (h *askUserDeferHook) DeferAskUser(*AskUserRequest) bool {
	if h.pending.Load() {
		h.deferredFor.Add(1)
		return true
	}
	return false
}

type askUserDeferCallbacks struct {
	mockCallbacks
	hook *askUserDeferHook
}

func (m *askUserDeferCallbacks) BuildTools(string) []map[string]interface{} {
	return []map[string]interface{}{tooldef.BuildToolDef("desktop", "operate desktop", map[string]interface{}{"type": "object"})}
}

func (m *askUserDeferCallbacks) ExecuteToolStructured(name, args string) ToolExecutionResult {
	m.toolCalls = append(m.toolCalls, name)
	m.toolArgs = append(m.toolArgs, args)
	// The person's new instruction arrives while this tool call is running.
	m.hook.pending.Store(true)
	return ToolExecutionResult{
		Result:  AskUserResultMarker(&AskUserRequest{Question: "这一步是支付。请先点「人类接管」", InputType: "text", Takeover: true}),
		Outcome: ToolExecutionOutcomeOK,
	}
}

func TestRunLoop_AskUserDeferredWhileSupplementQueued(t *testing.T) {
	hook := &askUserDeferHook{}
	cb := &askUserDeferCallbacks{
		hook: hook,
		mockCallbacks: mockCallbacks{
			config:    corelib.MaclawLLMConfig{URL: "https://llm.test", Model: "test", Key: "test-key"},
			maxIter:   3,
			sysPrompt: "sys",
		},
	}
	paused := `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call_pay","type":"function","function":{"name":"desktop","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`
	var requests atomic.Int32
	var sawNote, sawSupplement, sawMarker atomic.Bool
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		requests.Add(1)
		var req struct {
			Messages []map[string]interface{} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, err
		}
		body := paused
		for _, msg := range req.Messages {
			content := fmt.Sprint(msg["content"])
			if strings.Contains(content, "USER_UPDATED_REQUEST") {
				sawNote.Store(true)
			}
			if strings.Contains(content, "重新找30多块钱的纯牛奶") {
				sawSupplement.Store(true)
			}
			if strings.Contains(content, "__ASK_USER__") {
				sawMarker.Store(true)
			}
		}
		if sawSupplement.Load() {
			body = `{"choices":[{"message":{"role":"assistant","content":"已按新要求重新挑选30多块的纯牛奶"},"finish_reason":"stop"}]}`
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})}

	result := RunLoop(cb, "去京东买牛奶", nil, client, hook)
	if result.Error != "" || result.HardExit {
		t.Fatalf("RunLoop error = %+v", result)
	}
	if result.AskUser != nil {
		t.Fatalf("ask_user pause was honored despite a queued supplement: %+v", result.AskUser)
	}
	if result.Text != "已按新要求重新挑选30多块的纯牛奶" {
		t.Fatalf("result text = %q, want the re-planned answer", result.Text)
	}
	if hook.deferredFor.Load() != 1 || !hook.injected.Load() {
		t.Fatalf("deferred=%d injected=%v, want one deferral and one injection", hook.deferredFor.Load(), hook.injected.Load())
	}
	if !sawNote.Load() || !sawSupplement.Load() {
		t.Fatalf("next request missing replacement note (%v) or supplement (%v)", sawNote.Load(), sawSupplement.Load())
	}
	if sawMarker.Load() {
		t.Fatal("the deferred ask_user marker was still sent to the model")
	}
	if requests.Load() < 2 {
		t.Fatalf("loop did not continue to a new model request, got %d request(s)", requests.Load())
	}
}
