package guiapp

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/googleaiultra"
)

// End-to-end through agent.RunLoop: on the correlated local desktop boundary
// the effectful static families are rendered, and a write_file call carried by
// a provider response with a real response ID passes the epoch+ResponseID
// dispatch gate and actually lands on disk.
func TestCodingCorrelatedLocalRunLoopExecutesWriteWithResponseCorrelation(t *testing.T) {
	project := t.TempDir()
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			_, _ = io.WriteString(w, `{"id":"resp-write-1","choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call_w","type":"function","function":{"name":"write_file","arguments":"{\"path\":\"hello.cpp\",\"content\":\"#include <iostream>\\nint main(){return 0;}\\n\"}"}}]},"finish_reason":"tool_calls"}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"id":"resp-final","choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{
			handler:                  &IMMessageHandler{},
			cfg:                      corelib.MaclawLLMConfig{URL: server.URL, Model: "test"},
			projectPath:              project,
			fullEnvironment:          true,
			correlatedLocalExecution: true,
		},
		task: &TaskItem{Title: "implement hello", Description: "create hello.cpp", RequestKind: codingRequestImplementation},
	}
	result := agent.RunLoop(cb, "create hello.cpp", nil, server.Client())
	if result.Error != "" || result.Text != "done" || result.ToolCalls != 1 {
		t.Fatalf("result=%+v", result)
	}
	data, err := os.ReadFile(filepath.Join(project, "hello.cpp"))
	if err != nil {
		t.Fatalf("correlated write did not land on disk: %v", err)
	}
	if !strings.Contains(string(data), "iostream") {
		t.Fatalf("unexpected written content: %q", data)
	}
}

// Same boundary, but a provider response without a response ID: the effectful
// dispatch must fail closed and the model must see the named rejection.
func TestCodingCorrelatedLocalRunLoopRejectsWriteWithoutResponseID(t *testing.T) {
	project := t.TempDir()
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			// Deliberately no "id" field.
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call_w","type":"function","function":{"name":"write_file","arguments":"{\"path\":\"hello.cpp\",\"content\":\"x\"}"}}]},"finish_reason":"tool_calls"}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{
			handler:                  &IMMessageHandler{},
			cfg:                      corelib.MaclawLLMConfig{URL: server.URL, Model: "test"},
			projectPath:              project,
			fullEnvironment:          true,
			correlatedLocalExecution: true,
		},
		task: &TaskItem{Title: "implement hello", Description: "create hello.cpp", RequestKind: codingRequestImplementation},
	}
	result := agent.RunLoop(cb, "create hello.cpp", nil, server.Client())
	if result.Error != "" || result.Text != "done" {
		t.Fatalf("result=%+v", result)
	}
	if _, err := os.Stat(filepath.Join(project, "hello.cpp")); !os.IsNotExist(err) {
		t.Fatalf("write without provider response correlation must not land on disk")
	}
	var denial string
	for _, entry := range result.HistoryDelta {
		text, _ := entry.Content.(string)
		if entry.Role == "tool" {
			denial = text
		}
	}
	if !strings.Contains(denial, "static_response_correlation_missing") {
		t.Fatalf("denial must name the missing correlation, got %q", denial)
	}
}

// Regression: Google Interactions (Gemini Ultra, store:false) may omit
// interaction.id on interaction.completed while still issuing a provider
// function_call step.id on the wire. Correlated local coding must bind that
// provider correlation and allow write_file through the dispatch gate.
func TestCodingCorrelatedLocalRunLoopGoogleInteractionsStatelessWrite(t *testing.T) {
	project := t.TempDir()
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		if requests.Add(1) == 1 {
			_, _ = io.WriteString(w, ""+
				"data: {\"event_type\":\"step.start\",\"index\":0,\"step\":{\"type\":\"function_call\",\"id\":\"call_9215823997800088348\",\"name\":\"write_file\"}}\n\n"+
				"data: {\"event_type\":\"step.delta\",\"index\":0,\"delta\":{\"type\":\"arguments_delta\",\"arguments\":\"{\\\"path\\\":\\\"Cargo.toml\\\",\\\"content\\\":\\\"[package]\\\\nname = \\\\\\\"demo\\\\\\\"\\\\n\\\"}\"}}\n\n"+
				"data: {\"event_type\":\"step.stop\",\"index\":0}\n\n"+
				"data: {\"event_type\":\"interaction.completed\",\"interaction\":{\"status\":\"requires_action\"}}\n\n"+
				"data: [DONE]\n\n")
			return
		}
		_, _ = io.WriteString(w, ""+
			"data: {\"event_type\":\"step.start\",\"index\":0,\"step\":{\"type\":\"model_output\"}}\n\n"+
			"data: {\"event_type\":\"step.delta\",\"index\":0,\"delta\":{\"type\":\"text\",\"text\":\"done\"}}\n\n"+
			"data: {\"event_type\":\"step.stop\",\"index\":0}\n\n"+
			"data: {\"event_type\":\"interaction.completed\",\"interaction\":{\"status\":\"completed\"}}\n\n"+
			"data: [DONE]\n\n")
	}))
	defer server.Close()

	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{
			handler:                  &IMMessageHandler{},
			cfg:                      corelib.MaclawLLMConfig{URL: server.URL, Key: "tok-test", Model: "gemini-helium", Protocol: googleaiultra.Protocol},
			projectPath:              project,
			fullEnvironment:          true,
			correlatedLocalExecution: true,
		},
		task: &TaskItem{Title: "setup cargo", Description: "write Cargo.toml", RequestKind: codingRequestImplementation},
	}
	result := agent.RunLoop(cb, "write Cargo.toml", nil, server.Client())
	if result.Error != "" || result.Text != "done" || result.ToolCalls != 1 {
		t.Fatalf("result=%+v", result)
	}
	data, err := os.ReadFile(filepath.Join(project, "Cargo.toml"))
	if err != nil {
		t.Fatalf("stateless google_interactions write did not land on disk: %v", err)
	}
	if !strings.Contains(string(data), `name = "demo"`) {
		t.Fatalf("unexpected written content: %q", data)
	}
}
