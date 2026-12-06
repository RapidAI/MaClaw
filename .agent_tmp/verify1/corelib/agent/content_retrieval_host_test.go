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

type hostRetrievalStep struct {
	name, args, result string
}

type hostRetrievalCallbacks struct {
	mockCallbacks
	DefaultLoopHooks
	steps    []hostRetrievalStep
	n        int
	executed []string
}

func (c *hostRetrievalCallbacks) RunContentRetrievalStep() (string, string, string, bool) {
	if c.n >= len(c.steps) {
		return "", "", "", false
	}
	step := c.steps[c.n]
	c.n++
	return step.name, step.args, step.result, true
}

func (c *hostRetrievalCallbacks) OnToolExecuted(name, _, result string, success bool) {
	c.executed = append(c.executed, fmt.Sprintf("%s %t %s", name, success, result))
}

func TestContentRetrievalHostResultOK(t *testing.T) {
	if !contentRetrievalHostResultOK("memory card") {
		t.Fatal("a real result was a failure")
	}
	if contentRetrievalHostResultOK("  [system rejected] database is locked") {
		t.Fatal("a rejected result was a success")
	}
}

func TestContentRetrievalHostStepRecordsARejection(t *testing.T) {
	cb := &hostRetrievalCallbacks{steps: []hostRetrievalStep{{
		name: "knowledge_search", args: `{"query":"api2"}`, result: "[system rejected] database is locked",
	}}}
	var calls int
	_, delta := runContentRetrievalHostSteps(cb, cb, nil, nil, 3, &calls)
	if calls != 1 || len(delta) != 2 {
		t.Fatalf("calls=%d delta=%d", calls, len(delta))
	}
	if delta[1].Role != "tool" || delta[1].ToolName != "knowledge_search" || delta[1].ToolOutcome != string(ToolExecutionOutcomeError) {
		t.Fatalf("tool row=%+v", delta[1])
	}
	if delta[0].FinishReason != "tool_calls" {
		t.Fatalf("assistant=%+v", delta[0])
	}
	if len(cb.executed) != 1 || !strings.Contains(cb.executed[0], "knowledge_search false") {
		t.Fatalf("executed=%v", cb.executed)
	}
	if _, _, _, ok := cb.RunContentRetrievalStep(); ok {
		t.Fatal("the host step ran again after the cap of returned steps")
	}
}

func TestRunLoopContentRetrievalHostStepsReachTheModel(t *testing.T) {
	var requests int
	var body string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		var payload struct {
			Messages []map[string]interface{} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(payload.Messages)
		if err != nil {
			t.Fatal(err)
		}
		body = string(raw)
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"DGX Spark is up"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	cb := &hostRetrievalCallbacks{
		mockCallbacks: mockCallbacks{
			config:    corelib.MaclawLLMConfig{URL: server.URL, Model: "test"},
			maxIter:   1,
			sysPrompt: "sys",
			tools: []map[string]interface{}{
				tooldef.BuildToolDef("ssh", "ssh", map[string]interface{}{"type": "object"}),
			},
		},
		steps: []hostRetrievalStep{
			{name: "memory_recall", args: `{"query":"查看 dgx spark服务器状态"}`, result: "memory card"},
			{name: "knowledge_search", args: `{"query":"查看 dgx spark服务器状态"}`, result: "knowledge card"},
		},
	}
	result := RunLoop(cb, "查看 dgx spark服务器状态", nil, server.Client(), cb)
	if result.Error != "" || result.Text != "DGX Spark is up" || result.Iterations != 1 || result.ToolCalls != 2 {
		t.Fatalf("result=%+v", result)
	}
	if requests != 1 {
		t.Fatalf("requests=%d", requests)
	}
	if !strings.Contains(body, "memory card") || !strings.Contains(body, "knowledge card") {
		t.Fatalf("model request missed the host reads: %s", body)
	}
	if !strings.Contains(body, "call_host_retrieval_0_0") || !strings.Contains(body, "call_host_retrieval_0_1") {
		t.Fatalf("host call ids missing: %s", body)
	}
	if strings.Contains(result.Text, "MACLAW_CALL") {
		t.Fatalf("grammar became the answer: %q", result.Text)
	}
	if len(cb.toolEvents) != 2 || cb.toolEvents[0] != "memory_recall" || cb.toolEvents[1] != "knowledge_search" {
		t.Fatalf("tool events=%v", cb.toolEvents)
	}
	if len(cb.executed) != 2 || !strings.Contains(cb.executed[0], "memory_recall true") || !strings.Contains(cb.executed[1], "knowledge_search true") {
		t.Fatalf("executed=%v", cb.executed)
	}
	var toolRows int
	for _, entry := range result.HistoryDelta {
		if strings.EqualFold(entry.Role, "tool") {
			toolRows++
		}
	}
	if toolRows != 2 {
		t.Fatalf("history tool rows=%d", toolRows)
	}
}
