package agent

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/llm"
)

// Regression: Agent Share requests are gzip-compressed at the wire layer, and
// that compression must sit UNDER the tool-surface receipt gate. When the body
// was compressed above the gate, every Agent Share chat call failed locally in
// ~1ms with "surface_integrity_failure: invalid outbound request JSON" (status
// 0, retried 5x), while GET /models kept succeeding.
func TestAgentShareGzipRequestPassesToolSurfaceReceiptGate(t *testing.T) {
	type wireObservation struct {
		encoding string
		body     []byte
	}
	observed := make(chan wireObservation, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read request body: %v", err)
		}
		obs := wireObservation{encoding: r.Header.Get("Content-Encoding"), body: raw}
		if obs.encoding == "gzip" {
			gz, err := gzip.NewReader(bytes.NewReader(raw))
			if err != nil {
				t.Errorf("gzip reader: %v", err)
			} else {
				obs.body, err = io.ReadAll(gz)
				if err != nil {
					t.Errorf("read gzip body: %v", err)
				}
				_ = gz.Close()
			}
		}
		observed <- obs
		_, _ = w.Write([]byte("{\"id\":\"chatcmpl-test\",\"choices\":[{\"message\":{\"role\":\"assistant\",\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}"))
	}))
	defer srv.Close()

	tools := []map[string]interface{}{{
		"type": "function",
		"function": map[string]interface{}{
			"name":        "get_weather",
			"description": "查询指定城市今天的天气",
			"parameters": map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"city": map[string]interface{}{"type": "string", "description": "城市名"},
				},
				"required": []interface{}{"city"},
			},
		},
	}}
	policy := DefaultToolSurfaceInvocationPolicy(ToolSurfaceEnvelopeOpenAIChat)
	client, err := NewToolSurfaceReceiptHTTPClientWithInvocationPolicy(srv.Client(), tools, policy, nil)
	if err != nil {
		t.Fatalf("NewToolSurfaceReceiptHTTPClientWithInvocationPolicy: %v", err)
	}
	cfg := corelib.MaclawLLMConfig{
		URL:      srv.URL + "/api/v1/agent-share/v1",
		Key:      "macl-test",
		Model:    "vendor/GLM-5.3-Flash",
		Protocol: "openai",
	}
	messages := []interface{}{
		map[string]interface{}{"role": "user", "content": strings.Repeat("北京今天天气怎么样？", 80)},
	}
	resp, _, err := llm.DoOpenAIRequestRaw(context.Background(), cfg, messages, tools, client)
	if err != nil {
		t.Fatalf("DoOpenAIRequestRaw through the real receipt gate: %v", err)
	}
	if len(resp.Choices) == 0 || resp.Choices[0].Message.Content != "ok" {
		t.Fatalf("unexpected response: %+v", resp)
	}
	obs := <-observed
	if obs.encoding != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", obs.encoding)
	}
	if !json.Valid(obs.body) {
		t.Fatalf("gunzipped wire body is not JSON: %s", obs.body)
	}
	var payload struct {
		Tools []struct {
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(obs.body, &payload); err != nil {
		t.Fatalf("unmarshal wire body: %v", err)
	}
	if len(payload.Tools) != 1 || payload.Tools[0].Function.Name != "get_weather" {
		t.Fatalf("wire tools = %+v, want get_weather", payload.Tools)
	}
}

// Streaming shares the same nesting: the streaming request must also pass the
// real receipt gate as JSON and reach the network gzip-compressed.
func TestAgentShareGzipStreamingRequestPassesToolSurfaceReceiptGate(t *testing.T) {
	type wireObservation struct {
		encoding string
		body     []byte
	}
	observed := make(chan wireObservation, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read request body: %v", err)
		}
		obs := wireObservation{encoding: r.Header.Get("Content-Encoding"), body: raw}
		if obs.encoding == "gzip" {
			gz, err := gzip.NewReader(bytes.NewReader(raw))
			if err != nil {
				t.Errorf("gzip reader: %v", err)
			} else {
				obs.body, err = io.ReadAll(gz)
				if err != nil {
					t.Errorf("read gzip body: %v", err)
				}
				_ = gz.Close()
			}
		}
		observed <- obs
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"id\":\"chatcmpl-test\",\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"))
	}))
	defer srv.Close()

	tools := []map[string]interface{}{{
		"type": "function",
		"function": map[string]interface{}{
			"name":        "get_weather",
			"description": "查询指定城市今天的天气",
			"parameters": map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"city": map[string]interface{}{"type": "string", "description": "城市名"},
				},
				"required": []interface{}{"city"},
			},
		},
	}}
	policy := DefaultToolSurfaceInvocationPolicy(ToolSurfaceEnvelopeOpenAIChat)
	client, err := NewToolSurfaceReceiptHTTPClientWithInvocationPolicy(srv.Client(), tools, policy, nil)
	if err != nil {
		t.Fatalf("NewToolSurfaceReceiptHTTPClientWithInvocationPolicy: %v", err)
	}
	cfg := corelib.MaclawLLMConfig{
		URL:      srv.URL + "/api/v1/agent-share/v1",
		Key:      "macl-test",
		Model:    "vendor/GLM-5.3-Flash",
		Protocol: "openai",
	}
	messages := []interface{}{
		map[string]interface{}{"role": "user", "content": strings.Repeat("北京今天天气怎么样？", 80)},
	}
	var streamed strings.Builder
	resp, err := llm.DoOpenAIRequestStreamWithOptions(
		context.Background(), cfg, messages, tools, client,
		func(token string) { streamed.WriteString(token) }, nil,
		llm.OpenAIChatRequestOptions{Stream: true, Tools: tools},
	)
	if err != nil {
		t.Fatalf("DoOpenAIRequestStreamWithOptions through the real receipt gate: %v", err)
	}
	if streamed.String() != "ok" {
		t.Fatalf("streamed = %q, want ok (resp=%+v)", streamed.String(), resp)
	}
	obs := <-observed
	if obs.encoding != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", obs.encoding)
	}
	if !json.Valid(obs.body) {
		t.Fatalf("gunzipped wire body is not JSON: %s", obs.body)
	}
}
