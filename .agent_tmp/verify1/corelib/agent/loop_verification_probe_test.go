package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

type verificationProbeLoopCallbacks struct {
	mockCallbacks
	prompt       string
	responseText []string
	responseTool []bool
}

func (c *verificationProbeLoopCallbacks) VerificationProbePrompt() string { return c.prompt }

func (c *verificationProbeLoopCallbacks) ExecuteVerificationProbeResponse(responseText string, responseHasToolCalls bool) {
	c.responseText = append(c.responseText, responseText)
	c.responseTool = append(c.responseTool, responseHasToolCalls)
}

func TestRunLoopInjectsOneVerificationProbeRoundBeforeFinish(t *testing.T) {
	var calls atomic.Int64
	promptSeen := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call := calls.Add(1)
		var payload struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err == nil && call == 2 {
			for _, message := range payload.Messages {
				if message.Role == "user" && strings.Contains(message.Content, "[测试验证请求]") {
					promptSeen = true
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		if call == 1 {
			_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"原始答复"},"finish_reason":"stop"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"verify:\n - effect: download\n   target: report.pdf\n   probe: \"go version\"\n"},"finish_reason":"stop"}]}`))
	}))
	defer server.Close()

	cb := &verificationProbeLoopCallbacks{
		mockCallbacks: mockCallbacks{
			config:    corelib.MaclawLLMConfig{URL: server.URL, Model: "test"},
			maxIter:   4,
			sysPrompt: "sys",
		},
		prompt: "[测试验证请求] 请声明 probe",
	}
	result := RunLoop(cb, "下载 report.pdf", nil, server.Client())
	if result.Error != "" || result.Text != "原始答复" {
		t.Fatalf("result=%+v", result)
	}
	if calls.Load() != 2 {
		t.Fatalf("llm calls=%d want 2", calls.Load())
	}
	if !promptSeen {
		t.Fatal("verification prompt was not injected before the second model request")
	}
	if len(cb.responseText) != 1 || !strings.Contains(cb.responseText[0], "effect: download") {
		t.Fatalf("probe response not handed to host: %#v", cb.responseText)
	}
	if len(cb.responseTool) != 1 || cb.responseTool[0] {
		t.Fatalf("tool flag=%#v", cb.responseTool)
	}
}

func TestRunLoopVerificationProbeResponseWithToolCallsDoesNotExecuteThem(t *testing.T) {
	var calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call := calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if call == 1 {
			_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"原始答复"},"finish_reason":"stop"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call-probe","type":"function","function":{"name":"bash","arguments":"{\"command\":\"echo bad\"}"}}]},"finish_reason":"tool_calls"}]}`))
	}))
	defer server.Close()

	cb := &verificationProbeLoopCallbacks{
		mockCallbacks: mockCallbacks{
			config:     corelib.MaclawLLMConfig{URL: server.URL, Model: "test"},
			maxIter:    4,
			sysPrompt:  "sys",
			toolResult: "must-not-run",
		},
		prompt: "[测试验证请求] 请声明 probe",
	}
	result := RunLoop(cb, "下载 report.pdf", nil, server.Client())
	if result.Error != "" || result.Text != "原始答复" {
		t.Fatalf("result=%+v", result)
	}
	if len(cb.responseTool) != 1 || !cb.responseTool[0] {
		t.Fatalf("tool-calling probe response was not reported: %#v", cb.responseTool)
	}
	if len(cb.toolCalls) != 0 {
		t.Fatalf("verification-round tool calls must not execute: %#v", cb.toolCalls)
	}
}
