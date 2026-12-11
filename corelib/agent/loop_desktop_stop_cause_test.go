package agent

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

// stopCauseSurfaceCallbacks is a host that knows why the desktop step
// stopped. The loop asks it before it keeps a turn open.
type stopCauseSurfaceCallbacks struct {
	renewingSurfaceCallbacks
	code string
	ok   bool
}

func (m *stopCauseSurfaceCallbacks) DesktopStopCause() (string, bool) { return m.code, m.ok }

// stopCauseDesktopServer answers one desktop step, then the model's own
// account of the block. A third request is the continuation the loop sends
// when it believes the tool can still be called.
func stopCauseDesktopServer(t *testing.T, calls *int) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*calls++
		body, _ := io.ReadAll(r.Body)
		var resp map[string]interface{}
		switch *calls {
		case 1:
			resp = map[string]interface{}{"choices": []map[string]interface{}{{
				"message": map[string]interface{}{
					"role": "assistant", "content": "",
					"tool_calls": []map[string]interface{}{{
						"id": "call_desktop", "type": "function",
						"function": map[string]interface{}{"name": "desktop", "arguments": `{"action":"probe"}`},
					}},
				},
				"finish_reason": "tool_calls",
			}}}
		case 2:
			resp = map[string]interface{}{"choices": []map[string]interface{}{{
				"message":       map[string]interface{}{"role": "assistant", "content": "本机桌面工具本轮被限制，无法再执行构建命令。"},
				"finish_reason": "stop",
			}}}
		default:
			if !strings.Contains(string(body), "已再次列入") {
				t.Errorf("the continuation did not re-list the tool: %s", body)
			}
			resp = map[string]interface{}{"choices": []map[string]interface{}{{
				"message":       map[string]interface{}{"role": "assistant", "content": "桌面这一步做完了。"},
				"finish_reason": "stop",
			}}}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(server.Close)
	return server
}

func stopCauseCallbacks(server *httptest.Server, code string, ok bool) *stopCauseSurfaceCallbacks {
	return &stopCauseSurfaceCallbacks{
		renewingSurfaceCallbacks: renewingSurfaceCallbacks{consumedGrantSurfaceCallbacks: consumedGrantSurfaceCallbacks{mockCallbacks: mockCallbacks{
			config:     corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
			maxIter:    6,
			sysPrompt:  "sys",
			toolResult: "refused: person_busy — 用户正在接管这个桌面，本轮不要再操作它",
			tools: []map[string]interface{}{{
				"type": "function",
				"function": map[string]interface{}{
					"name":        "desktop",
					"description": "Desktop step",
					"parameters":  map[string]interface{}{"type": "object", "properties": map[string]interface{}{}},
				},
			}},
		}}},
		code: code,
		ok:   ok,
	}
}

// The host knows the desktop step was refused because the person is at the
// keyboard. The model's sentence reads like a handoff, but another model
// step cannot succeed, so the turn ends there and the host's own account
// is the answer (Bot 1, 2026-12-10).
func TestRunLoopStopsWhenTheHostKnowsTheCause(t *testing.T) {
	calls := 0
	server := stopCauseDesktopServer(t, &calls)
	cb := stopCauseCallbacks(server, "person_busy", true)
	result := RunLoop(cb, "在桌面上跑一次核验", nil, nil)
	if result.Error != "" {
		t.Fatal(result.Error)
	}
	if calls != 2 {
		t.Fatalf("the loop kept the turn open: calls=%d", calls)
	}
	if cb.opened {
		t.Fatal("the tool was published for another wave")
	}
	if !strings.Contains(result.Text, "被限制") {
		t.Fatalf("text=%q", result.Text)
	}
}

// A host that records no cause leaves the wording in charge: the loop
// re-lists the tool and lets the model try again.
func TestRunLoopContinuesWhenTheHostRecordsNoCause(t *testing.T) {
	calls := 0
	server := stopCauseDesktopServer(t, &calls)
	cb := stopCauseCallbacks(server, "", false)
	result := RunLoop(cb, "在桌面上跑一次核验", nil, nil)
	if result.Error != "" {
		t.Fatal(result.Error)
	}
	if calls != 3 {
		t.Fatalf("the loop did not continue: calls=%d", calls)
	}
	if !cb.opened {
		t.Fatal("the tool was not published again")
	}
	if !strings.Contains(result.Text, "桌面这一步做完了") {
		t.Fatalf("text=%q", result.Text)
	}
}
