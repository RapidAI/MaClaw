package agent

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

type guidedBudgetCallbacks struct {
	grantBudgetCallbacks
	guidance string
	consumed bool
}

func (g *guidedBudgetCallbacks) IterationExtensionGuidance() string {
	if g.consumed {
		return ""
	}
	g.consumed = true
	return g.guidance
}

// A conditional wave grant carries its directive into the very next model
// request: the note is appended as the last user message before the call
// that spends the fresh budget, and it is not replayed on later requests.
func TestRunLoopExtensionGuidanceRidesTheGrantedWave(t *testing.T) {
	var mu sync.Mutex
	var bodies []string
	callCounter.Store(0)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(body))
		mu.Unlock()
		var toolCalls interface{}
		if len(bodies) <= 3 {
			toolCalls = []map[string]interface{}{
				{
					"id":   fmt.Sprintf("call_%d", callCounter.Add(1)),
					"type": "function",
					"function": map[string]interface{}{
						"name":      "bash",
						"arguments": `{"command":"echo loop"}`,
					},
				},
			}
		}
		message := map[string]interface{}{"role": "assistant", "content": ""}
		if len(bodies) > 3 {
			message["content"] = "done reporting"
		} else {
			message["tool_calls"] = toolCalls
		}
		resp := map[string]interface{}{
			"choices": []map[string]interface{}{
				{
					"message":       message,
					"finish_reason": map[bool]string{true: "stop", false: "tool_calls"}[len(bodies) > 3],
				},
			},
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()

	cb := &guidedBudgetCallbacks{
		grantBudgetCallbacks: grantBudgetCallbacks{
			mockCallbacks: mockCallbacks{
				config: corelib.MaclawLLMConfig{
					URL:   server.URL,
					Model: "test",
					Key:   "test-key",
				},
				maxIter:    2,
				sysPrompt:  "test",
				toolResult: "ok",
			},
			extra: 2,
		},
		guidance: "[系统] 停止探查，立即汇报。",
	}

	result := RunLoop(cb, "keep going", nil, nil)
	if result.Text != "done reporting" {
		t.Fatalf("text=%q, want the post-guidance reply", result.Text)
	}
	if len(bodies) != 4 {
		t.Fatalf("model calls=%d, want 4 (2 original + 2 guided)", len(bodies))
	}
	for i, body := range bodies {
		has := strings.Contains(body, cb.guidance)
		if i < 2 && has {
			t.Fatalf("request %d must not carry the guidance before the grant: %s", i, body)
		}
		if i >= 2 && !has {
			t.Fatalf("request %d must carry the granted wave's guidance: %s", i, body)
		}
	}
	// The note lands as a user message after the tool results, not glued to
	// the tool payload of a single call.
	var lastReq struct {
		Messages []struct {
			Role    string `json:"role"`
			Content any    `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(bodies[2]), &lastReq); err != nil {
		t.Fatalf("decode request 2: %v", err)
	}
	if len(lastReq.Messages) == 0 || lastReq.Messages[len(lastReq.Messages)-1].Role != "user" {
		t.Fatalf("guidance must be the last message of the granted request, got %+v", lastReq.Messages)
	}
}

type refusalReportCallbacks struct {
	mockCallbacks
	prompt  string
	errText string
	calls   int
}

func (r *refusalReportCallbacks) ExtendIterationBudget(int, int) int {
	r.calls++
	return 0
}

func (r *refusalReportCallbacks) IterationRefusalReport(used, toolCalls int) (string, string) {
	return r.prompt, r.errText
}

// When ExtendIterationBudget refuses further waves and the host implements
// IterationRefusalReportSource, RunLoop executes one final tool-less LLM call
// and returns both the closing report text and the host's refusal error.
func TestRunLoopRefusalReportRunsOneToolLessClosingCall(t *testing.T) {
	var mu sync.Mutex
	var bodies []string
	callCounter.Store(0)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(body))
		idx := len(bodies)
		mu.Unlock()
		message := map[string]interface{}{"role": "assistant", "content": ""}
		finishReason := "tool_calls"
		if idx <= 2 {
			message["tool_calls"] = []map[string]interface{}{
				{
					"id":   fmt.Sprintf("call_%d", callCounter.Add(1)),
					"type": "function",
					"function": map[string]interface{}{
						"name":      "bash",
						"arguments": `{"command":"echo probe"}`,
					},
				},
			}
		} else {
			message["content"] = "verified facts and blocker summary"
			finishReason = "stop"
		}
		resp := map[string]interface{}{
			"choices": []map[string]interface{}{
				{
					"message":       message,
					"finish_reason": finishReason,
				},
			},
			"usage": map[string]interface{}{
				"prompt_tokens":     10,
				"completion_tokens": 5,
				"total_tokens":      15,
			},
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()

	cb := &refusalReportCallbacks{
		mockCallbacks: mockCallbacks{
			config: corelib.MaclawLLMConfig{
				URL:   server.URL,
				Model: "test",
				Key:   "test-key",
			},
			maxIter:    2,
			sysPrompt:  "test",
			toolResult: "ok",
		},
		prompt:  "[系统] 工具已禁用，请汇报卡点。",
		errText: "mutation stalled: no workspace mutation in 2 iterations",
	}

	result := RunLoop(cb, "fix bug", nil, nil)
	if cb.calls != 1 {
		t.Fatalf("ExtendIterationBudget calls=%d, want 1", cb.calls)
	}
	if result.Text != "verified facts and blocker summary" {
		t.Fatalf("text=%q, want closing report text", result.Text)
	}
	if result.Error != cb.errText {
		t.Fatalf("error=%q, want %q", result.Error, cb.errText)
	}
	if len(bodies) != 3 {
		t.Fatalf("model calls=%d, want 3 (2 loop + 1 tool-less closing report)", len(bodies))
	}
	var closingReq map[string]interface{}
	if err := json.Unmarshal([]byte(bodies[2]), &closingReq); err != nil {
		t.Fatalf("decode closing request: %v", err)
	}
	if tools, hasTools := closingReq["tools"]; hasTools && tools != nil {
		if list, ok := tools.([]interface{}); ok && len(list) > 0 {
			t.Fatalf("closing report request must not offer tools, got %v", tools)
		}
	}
	if !strings.Contains(bodies[2], cb.prompt) {
		t.Fatalf("closing report request must carry refusal prompt: %s", bodies[2])
	}
	if result.Usage.InputTokens != 30 || result.Usage.OutputTokens != 15 {
		t.Fatalf("usage=(in=%d out=%d), want (30, 15) including closing report call", result.Usage.InputTokens, result.Usage.OutputTokens)
	}
}
