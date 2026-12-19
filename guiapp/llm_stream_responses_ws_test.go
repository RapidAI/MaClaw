package guiapp

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/llm"
)

func TestBuildResponsesWSHeadersDefaultsCodeGenClientName(t *testing.T) {
	cfg := corelib.MaclawLLMConfig{Key: "sk-test", AgentType: "openclaw"}
	headers := buildResponsesWSHeaders(cfg, "wss://codegen.qianxin-inc.cn/api/v1/responses")
	if got := headers.Get(corelib.CodeGenClientNameHeader); got != corelib.CodeGenClientName {
		t.Fatalf("%s = %q, want %q", corelib.CodeGenClientNameHeader, got, corelib.CodeGenClientName)
	}
	if got := headers.Get("User-Agent"); got != "openclaw" {
		t.Fatalf("User-Agent = %q, want openclaw", got)
	}
}

func TestBuildResponsesWSHeadersPreservesCustomCodeGenClientName(t *testing.T) {
	cfg := corelib.MaclawLLMConfig{Key: "sk-test", AgentType: "custom-agent"}
	headers := buildResponsesWSHeaders(cfg, "wss://api.codegen.qianxin-inc.cn/api/v1/responses")
	if got := headers.Get(corelib.CodeGenClientNameHeader); got != "custom-agent" {
		t.Fatalf("%s = %q, want custom-agent", corelib.CodeGenClientNameHeader, got)
	}
}

func TestBuildResponsesWSHeadersAttachesHubHints(t *testing.T) {
	cfg := corelib.MaclawLLMConfig{
		URL: "https://hub.example.com/api/llm/v1", Model: "auto", Key: "sk-test",
	}.WithHubWorkloadHints("reasoning", "coding", "implementation")
	headers := buildResponsesWSHeaders(cfg, "wss://hub.example.com/api/llm/v1/responses")
	if got := headers.Get("X-MaClaw-Task-Type"); got != "reasoning" {
		t.Fatalf("task type = %q", got)
	}
	if got := headers.Get("X-MaClaw-Workflow-Type"); got != "coding" {
		t.Fatalf("workflow type = %q", got)
	}
	if got := headers.Get("X-MaClaw-Phase-Kind"); got != "implementation" {
		t.Fatalf("phase kind = %q", got)
	}
}

func TestBuildResponsesWSHeadersSkipsNonCodeGenURL(t *testing.T) {
	cfg := corelib.MaclawLLMConfig{Key: "sk-test", AgentType: "custom-agent"}
	headers := buildResponsesWSHeaders(cfg, "wss://api.example.com/v1/responses")
	if got := headers.Get(corelib.CodeGenClientNameHeader); got != "" {
		t.Fatalf("non-CodeGen %s = %q, want empty", corelib.CodeGenClientNameHeader, got)
	}
}

func TestBuildResponsesWSFrameProjectsHostOwnedInvocationPolicy(t *testing.T) {
	data, err := buildResponsesWSFrame(
		corelib.MaclawLLMConfig{URL: "https://api.openai.com/v1", Model: "gpt-test"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
		[]map[string]interface{}{{
			"type": "function",
			"function": map[string]interface{}{
				"name":       "only_tool",
				"parameters": map[string]interface{}{"type": "object"},
			},
		}},
		agent.ToolSurfaceInvocationPolicy{
			Envelope:          agent.ToolSurfaceEnvelopeResponses,
			ToolChoice:        agent.ToolSurfaceToolChoice{Mode: agent.ToolSurfaceToolChoiceSpecific, Name: "only_tool"},
			ParallelToolCalls: agent.ToolSurfaceOptionalBool{Present: true, Value: false},
		},
	)
	if err != nil {
		t.Fatalf("build response.create frame: %v", err)
	}
	var frame map[string]interface{}
	if err := json.Unmarshal(data, &frame); err != nil {
		t.Fatal(err)
	}
	choice, _ := frame["tool_choice"].(map[string]interface{})
	if choice["type"] != "function" || choice["name"] != "only_tool" || frame["parallel_tool_calls"] != false {
		t.Fatalf("frame policy=%#v", frame)
	}
	if _, err := verifyResponsesWSFrameToolSurface(data, []map[string]interface{}{{
		"type": "function",
		"function": map[string]interface{}{
			"name":       "only_tool",
			"parameters": map[string]interface{}{"type": "object"},
		},
	}}, agent.ToolSurfaceInvocationPolicy{
		Envelope:          agent.ToolSurfaceEnvelopeResponses,
		ToolChoice:        agent.ToolSurfaceToolChoice{Mode: agent.ToolSurfaceToolChoiceSpecific, Name: "only_tool"},
		ParallelToolCalls: agent.ToolSurfaceOptionalBool{Present: true, Value: false},
	}); err != nil {
		t.Fatalf("frame receipt rejected host policy: %v", err)
	}
}

func TestResponsesWSEndpointNormalizesBaseURL(t *testing.T) {
	tests := []struct {
		name string
		url  string
		want string
	}{
		{"bare https", "https://api.example.com", "wss://api.example.com/v1/responses"},
		{"v1 https", "https://api.example.com/v1", "wss://api.example.com/v1/responses"},
		{"full wss", "wss://api.example.com/v1/responses", "wss://api.example.com/v1/responses"},
		{"qwen compatible", "https://dashscope.aliyuncs.com/compatible-mode/v1", "wss://dashscope.aliyuncs.com/compatible-mode/v1/responses"},
		{"glm v4", "https://open.bigmodel.cn/api/paas/v4", "wss://open.bigmodel.cn/api/paas/v4/responses"},
		{"codex subscription base", "https://chatgpt.com/backend-api/codex", "wss://chatgpt.com/backend-api/codex/responses"},
		{"codex subscription full", "wss://chatgpt.com/backend-api/codex/responses", "wss://chatgpt.com/backend-api/codex/responses"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := responsesWSEndpoint(tt.url); got != tt.want {
				t.Fatalf("endpoint = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestResponsesWSStreamConvertsBareJSONToolCallsAndSuppressesTokens(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			t.Fatalf("path = %q, want /v1/responses", r.URL.Path)
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Fatalf("upgrade websocket: %v", err)
		}
		defer conn.Close()
		if _, _, err := conn.ReadMessage(); err != nil {
			t.Fatalf("read response.create: %v", err)
		}
		frames := []string{
			`{"type":"response.output_text.delta","delta":"{\"tool_calls\":[{\"function\":{\"name\":\"bash\","}`,
			`{"type":"response.output_text.delta","delta":"\"arguments\":\"{\\\"command\\\":\\\"dir\\\"}\"}}]}"}`,
			`{"type":"response.completed","response":{"status":"completed"}}`,
		}
		for _, frame := range frames {
			if err := conn.WriteMessage(websocket.TextMessage, []byte(frame)); err != nil {
				t.Fatalf("write frame: %v", err)
			}
		}
	}))
	defer srv.Close()

	cfg := corelib.MaclawLLMConfig{
		URL:      srv.URL,
		Key:      "test-key",
		Model:    "test-model",
		Protocol: "openai",
		WireAPI:  "responses_ws",
	}
	var streamed strings.Builder
	resp, err := (&IMMessageHandler{}).doResponsesWSLLMRequestStream(
		context.Background(),
		cfg,
		[]interface{}{map[string]interface{}{"role": "user", "content": "run dir"}},
		nil,
		srv.Client(),
		func(delta string) { streamed.WriteString(delta) },
		nil,
	)
	if err != nil {
		t.Fatalf("doResponsesWSLLMRequestStream returned error: %v", err)
	}
	if got := streamed.String(); got != "" {
		t.Fatalf("stream leaked bare JSON tool call: %q", got)
	}
	if len(resp.Choices) != 1 {
		t.Fatalf("choices len = %d, want 1", len(resp.Choices))
	}
	choice := resp.Choices[0]
	if choice.FinishReason != "tool_calls" {
		t.Fatalf("finish_reason = %q, want tool_calls", choice.FinishReason)
	}
	if choice.Message.Content != "" {
		t.Fatalf("content = %q, want empty after tool conversion", choice.Message.Content)
	}
	if len(choice.Message.ToolCalls) != 1 {
		t.Fatalf("tool_calls len = %d, want 1", len(choice.Message.ToolCalls))
	}
	call := choice.Message.ToolCalls[0]
	if call.Function.Name != "bash" {
		t.Fatalf("tool name = %q, want bash", call.Function.Name)
	}
	if call.Function.Arguments != `{"command":"dir"}` {
		t.Fatalf("tool arguments = %s, want command dir", call.Function.Arguments)
	}
}

func TestBuildResponsesWSFrameNormalizesCodeGenAutoModelAndSanitizesTools(t *testing.T) {
	data, err := buildResponsesWSFrame(
		corelib.MaclawLLMConfig{URL: "https://codegen.qianxin-inc.cn/api/v1", Model: "auto"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
		[]map[string]interface{}{{
			"type": "function",
			"function": map[string]interface{}{
				"name":   "strict_tool",
				"strict": true,
				"parameters": map[string]interface{}{
					"additionalProperties": false,
					"properties": map[string]interface{}{
						"values": map[string]interface{}{"type": "array"},
					},
				},
			},
		}},
	)
	if err != nil {
		t.Fatalf("buildResponsesWSFrame: %v", err)
	}
	var frame map[string]interface{}
	if err := json.Unmarshal(data, &frame); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	if got := frame["model"]; got != corelib.CodeGenDefaultModelID {
		t.Fatalf("model = %#v, want %q", got, corelib.CodeGenDefaultModelID)
	}
	tool := frame["tools"].([]interface{})[0].(map[string]interface{})
	if _, ok := tool["strict"]; ok {
		t.Fatalf("strict leaked into Responses WS tool: %#v", tool)
	}
	params := tool["parameters"].(map[string]interface{})
	if _, ok := params["additionalProperties"]; ok {
		t.Fatalf("additionalProperties=false leaked: %#v", params)
	}
	properties := params["properties"].(map[string]interface{})
	for _, bad := range []string{"type", "properties"} {
		if _, ok := properties[bad]; ok {
			t.Fatalf("Responses WS properties container was treated as schema and leaked %q: %#v", bad, properties)
		}
	}
	values := properties["values"].(map[string]interface{})
	if got := values["items"].(map[string]interface{})["type"]; got != "string" {
		t.Fatalf("array items type = %#v, want string", got)
	}
}

func TestBuildResponsesWSFrameSanitizesQwenOpenAICompatProvider(t *testing.T) {
	data, err := buildResponsesWSFrame(
		corelib.MaclawLLMConfig{URL: "https://dashscope.aliyuncs.com/compatible-mode/v1", Model: "qwen-27b", ProviderName: "Qwen"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
		[]map[string]interface{}{{
			"type": "function",
			"function": map[string]interface{}{
				"name":   "strict_tool",
				"strict": true,
				"parameters": map[string]interface{}{
					"additionalProperties": false,
					"properties": map[string]interface{}{
						"values": map[string]interface{}{"type": "array"},
					},
				},
			},
		}},
	)
	if err != nil {
		t.Fatalf("buildResponsesWSFrame: %v", err)
	}
	var frame map[string]interface{}
	if err := json.Unmarshal(data, &frame); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	if _, ok := frame["store"]; ok {
		t.Fatalf("store leaked into Qwen Responses WS frame: %#v", frame)
	}
	tool := frame["tools"].([]interface{})[0].(map[string]interface{})
	if _, ok := tool["strict"]; ok {
		t.Fatalf("strict leaked into Qwen Responses WS tool: %#v", tool)
	}
	params := tool["parameters"].(map[string]interface{})
	if _, ok := params["additionalProperties"]; ok {
		t.Fatalf("additionalProperties=false leaked: %#v", params)
	}
	properties := params["properties"].(map[string]interface{})
	for _, bad := range []string{"type", "properties"} {
		if _, ok := properties[bad]; ok {
			t.Fatalf("Qwen Responses WS properties container was treated as schema and leaked %q: %#v", bad, properties)
		}
	}
	values := properties["values"].(map[string]interface{})
	if got := values["items"].(map[string]interface{})["type"]; got != "string" {
		t.Fatalf("array items type = %#v, want string", got)
	}
}

func TestBuildResponsesWSFrameHonorsGlobalThinkingMode(t *testing.T) {
	tests := []struct {
		name       string
		cfg        corelib.MaclawLLMConfig
		wantKey    string
		wantValue  interface{}
		absentKeys []string
	}{
		{
			name:      "DeepSeek compatible disabled",
			cfg:       corelib.MaclawLLMConfig{URL: "https://api.deepseek.com/v1", Model: "deepseek-reasoner", ThinkingMode: "disabled"},
			wantKey:   "thinking",
			wantValue: map[string]interface{}{"type": "disabled"},
			absentKeys: []string{
				"reasoning", "reasoning_effort", "enable_thinking",
			},
		},
		{
			name:      "OpenAI enabled",
			cfg:       corelib.MaclawLLMConfig{URL: "https://api.openai.com/v1", Model: "gpt-5", ThinkingMode: "enabled", ReasoningEffort: "high"},
			wantKey:   "reasoning",
			wantValue: map[string]interface{}{"effort": "high", "summary": "auto"},
			absentKeys: []string{
				"thinking", "reasoning_effort", "enable_thinking",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data, err := buildResponsesWSFrame(tt.cfg, []interface{}{map[string]interface{}{"role": "user", "content": "hi"}}, nil)
			if err != nil {
				t.Fatalf("buildResponsesWSFrame: %v", err)
			}
			var frame map[string]interface{}
			if err := json.Unmarshal(data, &frame); err != nil {
				t.Fatalf("json.Unmarshal: %v", err)
			}
			if !reflect.DeepEqual(frame[tt.wantKey], tt.wantValue) {
				t.Fatalf("%s = %#v, want %#v", tt.wantKey, frame[tt.wantKey], tt.wantValue)
			}
			for _, key := range tt.absentKeys {
				if _, exists := frame[key]; exists {
					t.Fatalf("unexpected %s in frame: %#v", key, frame)
				}
			}
		})
	}
}

func TestResponsesWSStreamForwardsReasoningSummaryToThinkingChannel(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Fatalf("upgrade websocket: %v", err)
		}
		defer conn.Close()
		if _, _, err := conn.ReadMessage(); err != nil {
			t.Fatalf("read response.create: %v", err)
		}
		for _, frame := range []string{
			`{"type":"response.reasoning_summary_text.delta","delta":"Check inputs. "}`,
			`{"type":"response.reasoning_summary_text.delta","delta":"Then answer."}`,
			`{"type":"response.output_text.delta","delta":"Done."}`,
			`{"type":"response.completed","response":{"status":"completed"}}`,
		} {
			if err := conn.WriteMessage(websocket.TextMessage, []byte(frame)); err != nil {
				t.Fatalf("write frame: %v", err)
			}
		}
	}))
	defer srv.Close()

	var streamed strings.Builder
	resp, err := (&IMMessageHandler{}).doResponsesWSLLMRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses_ws"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "test"}},
		nil,
		srv.Client(),
		func(delta string) { streamed.WriteString(delta) },
		nil,
	)
	if err != nil {
		t.Fatalf("doResponsesWSLLMRequestStream returned error: %v", err)
	}
	if got, want := resp.Choices[0].Message.ReasoningContent, "Check inputs. Then answer."; got != want {
		t.Fatalf("reasoning_content = %q, want %q", got, want)
	}
	if got := resp.Choices[0].Message.Content; got != "Done." {
		t.Fatalf("content = %q, want Done.", got)
	}
	if got := streamed.String(); !strings.Contains(got, "\x01Check inputs. Then answer.") {
		t.Fatalf("reasoning summary was not sent to thinking channel: %q", got)
	}
}

func TestResponsesWSStreamUsesFinalReasoningItemWhenDeltasAreAbsent(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Fatalf("upgrade websocket: %v", err)
		}
		defer conn.Close()
		if _, _, err := conn.ReadMessage(); err != nil {
			t.Fatalf("read response.create: %v", err)
		}
		for _, frame := range []string{
			`{"type":"response.output_item.done","item":{"type":"reasoning","summary":[{"type":"summary_text","text":"Use the final summary."}]}}`,
			`{"type":"response.output_text.delta","delta":"Done."}`,
			`{"type":"response.completed","response":{"status":"completed"}}`,
		} {
			if err := conn.WriteMessage(websocket.TextMessage, []byte(frame)); err != nil {
				t.Fatalf("write frame: %v", err)
			}
		}
	}))
	defer srv.Close()

	var streamed strings.Builder
	resp, err := (&IMMessageHandler{}).doResponsesWSLLMRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses_ws"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "test"}},
		nil,
		srv.Client(),
		func(delta string) { streamed.WriteString(delta) },
		nil,
	)
	if err != nil {
		t.Fatalf("doResponsesWSLLMRequestStream returned error: %v", err)
	}
	if got, want := resp.Choices[0].Message.ReasoningContent, "Use the final summary."; got != want {
		t.Fatalf("reasoning_content = %q, want %q", got, want)
	}
	if got := streamed.String(); !strings.Contains(got, "\x01Use the final summary.") {
		t.Fatalf("final reasoning summary was not sent to thinking channel: %q", got)
	}
}

func TestResponsesWSStreamUsesCompletedResponseReasoningSummaryFallback(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Fatalf("upgrade websocket: %v", err)
		}
		defer conn.Close()
		if _, _, err := conn.ReadMessage(); err != nil {
			t.Fatalf("read response.create: %v", err)
		}
		frame := `{"type":"response.completed","response":{"status":"completed","output":[{"type":"reasoning","summary":[{"type":"summary_text","text":"Completed summary."}]}]}}`
		if err := conn.WriteMessage(websocket.TextMessage, []byte(frame)); err != nil {
			t.Fatalf("write frame: %v", err)
		}
	}))
	defer srv.Close()

	var streamed strings.Builder
	resp, err := (&IMMessageHandler{}).doResponsesWSLLMRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses_ws"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "test"}},
		nil,
		srv.Client(),
		func(delta string) { streamed.WriteString(delta) },
		nil,
	)
	if err != nil {
		t.Fatalf("doResponsesWSLLMRequestStream returned error: %v", err)
	}
	if got, want := resp.Choices[0].Message.ReasoningContent, "Completed summary."; got != want {
		t.Fatalf("reasoning_content = %q, want %q", got, want)
	}
	if got := streamed.String(); !strings.Contains(got, "\x01Completed summary.") {
		t.Fatalf("completed response summary was not streamed: %q", got)
	}
}

func TestResponsesWSStreamPreservesProviderResponseID(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Fatalf("upgrade websocket: %v", err)
		}
		defer conn.Close()
		if _, _, err := conn.ReadMessage(); err != nil {
			t.Fatalf("read response.create: %v", err)
		}
		for _, frame := range []string{
			`{"type":"response.created","response":{"id":"resp-ws-1","status":"in_progress"}}`,
			`{"type":"response.completed","response":{"id":"resp-ws-1","status":"completed"}}`,
		} {
			if err := conn.WriteMessage(websocket.TextMessage, []byte(frame)); err != nil {
				t.Fatalf("write frame: %v", err)
			}
		}
	}))
	defer srv.Close()

	resp, err := (&IMMessageHandler{}).doResponsesWSLLMRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses_ws"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "test"}}, nil, srv.Client(), nil, nil,
	)
	if err != nil {
		t.Fatalf("doResponsesWSLLMRequestStream returned error: %v", err)
	}
	if got, want := resp.ResponseID, "resp-ws-1"; got != want {
		t.Fatalf("response ID = %q, want %q", got, want)
	}
}

func TestResponsesWSStreamRejectsConflictingProviderResponseIDs(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Fatalf("upgrade websocket: %v", err)
		}
		defer conn.Close()
		if _, _, err := conn.ReadMessage(); err != nil {
			t.Fatalf("read response.create: %v", err)
		}
		for _, frame := range []string{
			`{"type":"response.created","response":{"id":"resp-ws-a","status":"in_progress"}}`,
			`{"type":"response.completed","response":{"id":"resp-ws-b","status":"completed"}}`,
		} {
			if err := conn.WriteMessage(websocket.TextMessage, []byte(frame)); err != nil {
				t.Fatalf("write frame: %v", err)
			}
		}
	}))
	defer srv.Close()

	_, err := (&IMMessageHandler{}).doResponsesWSLLMRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses_ws"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "test"}}, nil, srv.Client(), nil, nil,
	)
	if err == nil || !strings.Contains(err.Error(), "response ID changed") {
		t.Fatalf("conflicting response IDs were accepted: %v", err)
	}
}

func TestReserveCodingResponsesWSRequestChannelBindsLiveSocketAndAllowsOneRequest(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Fatalf("upgrade websocket: %v", err)
		}
		defer conn.Close()
		if _, _, err := conn.ReadMessage(); err != nil {
			t.Fatalf("read response.create: %v", err)
		}
		if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.completed","response":{"id":"resp-channel-1","status":"completed"}}`)); err != nil {
			t.Fatalf("write frame: %v", err)
		}
	}))
	defer srv.Close()

	cfg := corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses-ws"}
	requestChannel, err := reserveCodingResponsesWSRequestChannel(context.Background(), &IMMessageHandler{}, cfg, srv.Client())
	if err != nil {
		t.Fatalf("reserve channel: %v", err)
	}
	defer requestChannel.Close(nil)
	execution := requestChannel.ExecutionContext()
	if execution.Protocol != "openai-responses-ws" || execution.ConnectionID == "" || !strings.HasPrefix(execution.ConnectionID, "responses-ws:") {
		t.Fatalf("execution context=%+v", execution)
	}
	// This direct transport test deliberately has no dynamic plan. Even a static
	// empty audit record must be attached before the one-shot channel can write
	// its final frame; otherwise the channel fails closed before network I/O.
	if err := requestChannel.(agent.ToolSurfaceDispatchPreparationRequestChannel).SetToolSurfaceDispatchPreparation(agent.ToolSurfaceDispatchPreparation{AuditEvidence: agent.ToolSurfacePlanEvidence{}, InvocationPolicy: agent.DefaultToolSurfaceInvocationPolicy(agent.ToolSurfaceEnvelopeResponses)}); err != nil {
		t.Fatalf("set dispatch preparation: %v", err)
	}
	resp, err := requestChannel.Do(context.Background(), nil, nil, nil, true)
	if err != nil || resp.ResponseID != "resp-channel-1" {
		t.Fatalf("channel response=%+v err=%v", resp, err)
	}
	if _, err := requestChannel.Do(context.Background(), nil, nil, nil, true); err == nil || !strings.Contains(err.Error(), "already used") {
		t.Fatalf("channel allowed a successor request: %v", err)
	}
}

func TestCodingResponsesWSRequestChannelFreezesAuditEvidenceBeforeDispatch(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Fatalf("upgrade websocket: %v", err)
		}
		defer conn.Close()
		if _, _, err := conn.ReadMessage(); err != nil {
			t.Fatalf("read response.create: %v", err)
		}
		if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.completed","response":{"id":"resp-audit-freeze","status":"completed"}}`)); err != nil {
			t.Fatalf("write completed response: %v", err)
		}
	}))
	defer srv.Close()

	cfg := corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses-ws"}
	requestChannel, err := reserveCodingResponsesWSRequestChannel(context.Background(), &IMMessageHandler{}, cfg, srv.Client())
	if err != nil {
		t.Fatalf("reserve channel: %v", err)
	}
	defer requestChannel.Close(nil)
	evidence := agent.ToolSurfacePlanEvidence{
		Available:          true,
		PlanID:             "ws-plan-freeze",
		PlanSnapshotDigest: "ws-snapshot-freeze",
		CatalogGeneration:  12,
		Omitted:            []agent.ToolSurfaceOmission{{NeedID: "network", ReasonCode: "policy_denied"}},
	}
	if err := requestChannel.(agent.ToolSurfaceDispatchPreparationRequestChannel).SetToolSurfaceDispatchPreparation(agent.ToolSurfaceDispatchPreparation{AuditEvidence: evidence, InvocationPolicy: agent.DefaultToolSurfaceInvocationPolicy(agent.ToolSurfaceEnvelopeResponses)}); err != nil {
		t.Fatalf("set dispatch preparation: %v", err)
	}
	want, err := agent.VerifyToolSurfaceWirePayloadWithAuditEvidence(nil, nil, agent.DefaultToolSurfaceInvocationPolicy(agent.ToolSurfaceEnvelopeResponses), evidence)
	if err != nil {
		t.Fatalf("build expected receipt: %v", err)
	}
	// Mutating caller-owned evidence after Set must not alter the record used by
	// the pending socket dispatch.
	evidence.Omitted[0].ReasonCode = "mutated_after_set"
	dispatch, err := requestChannel.(agent.VerifiedToolSurfaceRequestChannel).DoVerified(context.Background(), nil, nil, nil, true)
	if err != nil || dispatch.Response == nil || dispatch.Response.ResponseID != "resp-audit-freeze" || !dispatch.Receipt.Verified {
		t.Fatalf("dispatch=%+v err=%v", dispatch, err)
	}
	if dispatch.Receipt.AuditDigest != want.AuditDigest {
		t.Fatalf("receipt used mutated audit evidence: receipt=%+v want=%+v", dispatch.Receipt, want)
	}
}

func TestReserveCodingResponsesWSRequestChannelDoesNotUseConfiguredLabelsAsConnectionID(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Fatalf("upgrade websocket: %v", err)
		}
		defer conn.Close()
		_, _, _ = conn.ReadMessage()
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.completed","response":{"id":"resp-channel-2","status":"completed"}}`))
	}))
	defer srv.Close()

	cfg := corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "connection-from-model", ProviderID: "connection-from-provider", ProviderName: "connection-from-name", Protocol: "openai", WireAPI: "responses-ws"}
	requestChannel, err := reserveCodingResponsesWSRequestChannel(context.Background(), &IMMessageHandler{}, cfg, srv.Client())
	if err != nil {
		t.Fatalf("reserve channel: %v", err)
	}
	defer requestChannel.Close(nil)
	if err := requestChannel.(agent.ToolSurfaceDispatchPreparationRequestChannel).SetToolSurfaceDispatchPreparation(agent.ToolSurfaceDispatchPreparation{AuditEvidence: agent.ToolSurfacePlanEvidence{}, InvocationPolicy: agent.DefaultToolSurfaceInvocationPolicy(agent.ToolSurfaceEnvelopeResponses)}); err != nil {
		t.Fatalf("set dispatch preparation: %v", err)
	}
	connectionID := requestChannel.ExecutionContext().ConnectionID
	for _, forbidden := range []string{cfg.URL, cfg.Model, cfg.ProviderID, cfg.ProviderName, "connection-from"} {
		if strings.Contains(connectionID, forbidden) {
			t.Fatalf("connection ID %q derived from config field %q", connectionID, forbidden)
		}
	}
	if _, err := requestChannel.Do(context.Background(), nil, nil, nil, true); err != nil {
		t.Fatalf("one request through socket channel: %v", err)
	}
}

func TestCodingResponsesWSRequestChannelMissingAuditEvidenceIsTerminalBeforeWrite(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	receivedFrame := make(chan bool, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			receivedFrame <- false
			return
		}
		defer conn.Close()
		_, frame, err := conn.ReadMessage()
		receivedFrame <- err == nil && len(frame) > 0
	}))
	defer srv.Close()

	cfg := corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses-ws"}
	requestChannel, err := reserveCodingResponsesWSRequestChannel(context.Background(), &IMMessageHandler{}, cfg, srv.Client())
	if err != nil {
		t.Fatalf("reserve channel: %v", err)
	}
	if _, err := requestChannel.Do(context.Background(), nil, nil, nil, true); err == nil || !strings.Contains(err.Error(), "audit evidence was not set") {
		t.Fatalf("missing audit evidence accepted: %v", err)
	}
	preparer := requestChannel.(agent.ToolSurfaceDispatchPreparationRequestChannel)
	if err := preparer.SetToolSurfaceDispatchPreparation(agent.ToolSurfaceDispatchPreparation{AuditEvidence: agent.ToolSurfacePlanEvidence{}, InvocationPolicy: agent.DefaultToolSurfaceInvocationPolicy(agent.ToolSurfaceEnvelopeResponses)}); err == nil || !strings.Contains(err.Error(), "after dispatch attempt") {
		t.Fatalf("failed pre-handoff dispatch was reused after setting preparation: %v", err)
	}
	if _, err := requestChannel.Do(context.Background(), nil, nil, nil, true); err == nil || !strings.Contains(err.Error(), "already used") {
		t.Fatalf("failed pre-handoff dispatch admitted a successor: %v", err)
	}
	requestChannel.Close(nil)
	if got := <-receivedFrame; got {
		t.Fatal("channel wrote a WebSocket frame after missing audit evidence")
	}
}

func TestCodingResponsesWSRequestChannelRejectsNonStreamAsTerminalBeforeWrite(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	receivedFrame := make(chan bool, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			receivedFrame <- false
			return
		}
		defer conn.Close()
		_, frame, err := conn.ReadMessage()
		receivedFrame <- err == nil && len(frame) > 0
	}))
	defer srv.Close()

	cfg := corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses-ws"}
	requestChannel, err := reserveCodingResponsesWSRequestChannel(context.Background(), &IMMessageHandler{}, cfg, srv.Client())
	if err != nil {
		t.Fatalf("reserve channel: %v", err)
	}
	if err := requestChannel.(agent.ToolSurfaceDispatchPreparationRequestChannel).SetToolSurfaceDispatchPreparation(agent.ToolSurfaceDispatchPreparation{AuditEvidence: agent.ToolSurfacePlanEvidence{}, InvocationPolicy: agent.DefaultToolSurfaceInvocationPolicy(agent.ToolSurfaceEnvelopeResponses)}); err != nil {
		t.Fatalf("set dispatch preparation: %v", err)
	}
	if _, err := requestChannel.Do(context.Background(), nil, nil, nil, false); err == nil || !strings.Contains(err.Error(), "requires stream mode") {
		t.Fatalf("non-stream request accepted: %v", err)
	}
	if _, err := requestChannel.Do(context.Background(), nil, nil, nil, true); err == nil || !strings.Contains(err.Error(), "already used") {
		t.Fatalf("non-stream request admitted a successor send: %v", err)
	}
	requestChannel.Close(nil)
	if got := <-receivedFrame; got {
		t.Fatal("channel wrote a WebSocket frame after non-stream rejection")
	}
}

func TestCodingResponsesWSRequestChannelRejectsSplitOrChangedDispatchPreparation(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	receivedFrame := make(chan bool, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			receivedFrame <- false
			return
		}
		defer conn.Close()
		_, frame, err := conn.ReadMessage()
		receivedFrame <- err == nil && len(frame) > 0
	}))
	defer srv.Close()

	cfg := corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses-ws"}
	requestChannel, err := reserveCodingResponsesWSRequestChannel(context.Background(), &IMMessageHandler{}, cfg, srv.Client())
	if err != nil {
		t.Fatalf("reserve channel: %v", err)
	}
	preparer := requestChannel.(agent.ToolSurfaceDispatchPreparationRequestChannel)
	first := agent.ToolSurfaceDispatchPreparation{AuditEvidence: agent.ToolSurfacePlanEvidence{}, InvocationPolicy: agent.DefaultToolSurfaceInvocationPolicy(agent.ToolSurfaceEnvelopeResponses)}
	if err := preparer.SetToolSurfaceDispatchPreparation(first); err != nil {
		t.Fatalf("set atomic dispatch preparation: %v", err)
	}
	changed := first
	changed.InvocationPolicy = agent.ToolSurfaceInvocationPolicy{Envelope: agent.ToolSurfaceEnvelopeResponses, ToolChoice: agent.ToolSurfaceToolChoice{Mode: agent.ToolSurfaceToolChoiceRequired}}
	if err := preparer.SetToolSurfaceDispatchPreparation(changed); err == nil || !strings.Contains(err.Error(), "dispatch preparation changed") {
		t.Fatalf("changed preparation accepted: %v", err)
	}
	if _, err := requestChannel.Do(context.Background(), nil, nil, nil, false); err == nil || !strings.Contains(err.Error(), "requires stream mode") {
		t.Fatalf("channel did not consume reservation after rejected split setup: %v", err)
	}
	requestChannel.Close(nil)
	if got := <-receivedFrame; got {
		t.Fatal("channel wrote after rejected/terminal preparation sequence")
	}
}

func TestBuildResponsesWSFrameUsesOpenAIChatToolSanitizer(t *testing.T) {
	data, err := buildResponsesWSFrame(
		corelib.MaclawLLMConfig{URL: "https://api.openai.com/v1", Model: "gpt-test"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
		[]map[string]interface{}{{
			"type":  "function",
			"extra": "drop-me",
			"function": map[string]interface{}{
				"name":  "strict_tool",
				"extra": "drop-me",
				"parameters": map[string]interface{}{
					"type":                 "object",
					"additionalProperties": false,
					"properties": map[string]interface{}{
						"values": map[string]interface{}{"type": "array"},
					},
				},
			},
		}},
	)
	if err != nil {
		t.Fatalf("buildResponsesWSFrame: %v", err)
	}
	var frame map[string]interface{}
	if err := json.Unmarshal(data, &frame); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	tool := frame["tools"].([]interface{})[0].(map[string]interface{})
	if _, ok := tool["extra"]; ok {
		t.Fatalf("tool extra leaked into Responses WS frame: %#v", tool)
	}
	if got := tool["name"]; got != "strict_tool" {
		t.Fatalf("tool name = %#v, want strict_tool", got)
	}
	params := tool["parameters"].(map[string]interface{})
	values := params["properties"].(map[string]interface{})["values"].(map[string]interface{})
	if got := values["items"].(map[string]interface{})["type"]; got != "string" {
		t.Fatalf("array items type = %#v, want string", got)
	}
}

func TestBuildResponsesWSFrameDropsQwenOrphanedToolHistory(t *testing.T) {
	data, err := buildResponsesWSFrame(
		corelib.MaclawLLMConfig{URL: "https://dashscope.aliyuncs.com/compatible-mode/v1", Model: "qwen-27b", ProviderName: "Qwen"},
		[]interface{}{
			map[string]interface{}{"role": "user", "content": "hi"},
			map[string]interface{}{
				"role":    "assistant",
				"content": "",
				"tool_calls": []interface{}{
					map[string]interface{}{"id": "call_1", "type": "function", "function": map[string]interface{}{"name": "a", "arguments": "{"}},
					map[string]interface{}{"id": "call_2", "type": "function", "function": map[string]interface{}{"name": "b", "arguments": `{}`}},
				},
			},
			map[string]interface{}{"role": "tool", "tool_call_id": "call_1", "content": "partial"},
			map[string]interface{}{"role": "user", "content": "next"},
		},
		nil,
	)
	if err != nil {
		t.Fatalf("buildResponsesWSFrame: %v", err)
	}
	var frame map[string]interface{}
	if err := json.Unmarshal(data, &frame); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	for i, item := range frame["input"].([]interface{}) {
		m, _ := item.(map[string]interface{})
		if typ, _ := m["type"].(string); typ == "function_call" || typ == "function_call_output" {
			t.Fatalf("input item %d leaked orphaned tool history: %#v", i, m)
		}
	}
}

func TestBuildResponsesWSFrameDropsOrphanedToolHistory(t *testing.T) {
	data, err := buildResponsesWSFrame(
		corelib.MaclawLLMConfig{URL: "https://api.openai.com/v1", Model: "gpt-test"},
		[]interface{}{
			map[string]interface{}{"role": "user", "content": "hi"},
			map[string]interface{}{
				"role":    "assistant",
				"content": "",
				"tool_calls": []interface{}{
					map[string]interface{}{"id": "call_1", "type": "function", "function": map[string]interface{}{"name": "a", "arguments": `{}`}},
					map[string]interface{}{"id": "call_2", "type": "function", "function": map[string]interface{}{"name": "b", "arguments": `{}`}},
				},
			},
			map[string]interface{}{"role": "tool", "tool_call_id": "call_1", "content": "partial"},
			map[string]interface{}{"role": "user", "content": "next"},
		},
		nil,
	)
	if err != nil {
		t.Fatalf("buildResponsesWSFrame: %v", err)
	}
	var frame map[string]interface{}
	if err := json.Unmarshal(data, &frame); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	for i, item := range frame["input"].([]interface{}) {
		m, _ := item.(map[string]interface{})
		if typ, _ := m["type"].(string); typ == "function_call" || typ == "function_call_output" {
			t.Fatalf("input item %d leaked orphaned tool history: %#v", i, m)
		}
	}
}

func TestBuildResponsesWSFrameStringifiesToolArgumentObjects(t *testing.T) {
	data, err := buildResponsesWSFrame(
		corelib.MaclawLLMConfig{URL: "https://api.openai.com/v1", Model: "gpt-test"},
		[]interface{}{
			map[string]interface{}{
				"role":    "assistant",
				"content": "",
				"tool_calls": []interface{}{
					map[string]interface{}{
						"id":   "call_1",
						"type": "function",
						"function": map[string]interface{}{
							"name":      "search",
							"arguments": map[string]interface{}{"q": "golang", "limit": float64(3)},
						},
					},
				},
			},
			map[string]interface{}{"role": "tool", "tool_call_id": "call_1", "content": "ok"},
		},
		nil,
	)
	if err != nil {
		t.Fatalf("buildResponsesWSFrame: %v", err)
	}
	var frame map[string]interface{}
	if err := json.Unmarshal(data, &frame); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	input := frame["input"].([]interface{})
	call := input[0].(map[string]interface{})
	if call["type"] != "function_call" {
		t.Fatalf("first input type = %#v, want function_call", call["type"])
	}
	if got := call["arguments"]; got != `{"limit":3,"q":"golang"}` {
		t.Fatalf("function_call arguments = %#v, want object encoded as JSON string", got)
	}
}

func TestResponsesWSStreamFailedFrameReturnsPartialResponseWithReasoning(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Fatalf("upgrade websocket: %v", err)
		}
		defer conn.Close()
		if _, _, err := conn.ReadMessage(); err != nil {
			t.Fatalf("read response.create: %v", err)
		}
		for _, frame := range []string{
			`{"type":"response.reasoning_summary_text.delta","delta":"ws thinking step"}`,
			`{"type":"response.output_text.delta","delta":"ws partial answer"}`,
			`{"type":"response.failed","response":{"error":{"message":"boom","code":"server_error"}}}`,
		} {
			if err := conn.WriteMessage(websocket.TextMessage, []byte(frame)); err != nil {
				t.Fatalf("write frame: %v", err)
			}
		}
	}))
	defer srv.Close()

	resp, err := (&IMMessageHandler{}).doResponsesWSLLMRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses_ws"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "test"}}, nil, srv.Client(), nil, nil,
	)
	if err == nil || !strings.Contains(err.Error(), "Responses API stream failed: boom") || !strings.Contains(err.Error(), "code=server_error") {
		t.Fatalf("err = %v, want Responses API stream failed", err)
	}
	if resp == nil || len(resp.Choices) != 1 {
		t.Fatalf("partial response was dropped with the error: %#v", resp)
	}
	if got := resp.Choices[0].Message.ReasoningContent; got != "ws thinking step" {
		t.Fatalf("reasoning_content = %q, want accumulated partial reasoning", got)
	}
	if got := resp.Choices[0].Message.Content; got != "ws partial answer" {
		t.Fatalf("content = %q, want accumulated partial content", got)
	}
}

func TestResponsesWSStreamErrorFrameReturnsPartialResponse(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Fatalf("upgrade websocket: %v", err)
		}
		defer conn.Close()
		if _, _, err := conn.ReadMessage(); err != nil {
			t.Fatalf("read response.create: %v", err)
		}
		for _, frame := range []string{
			`{"type":"response.reasoning_summary_text.delta","delta":"ws reasoning before error"}`,
			`{"type":"error","status":500,"error":{"code":"internal","message":"frame boom"}}`,
		} {
			if err := conn.WriteMessage(websocket.TextMessage, []byte(frame)); err != nil {
				t.Fatalf("write frame: %v", err)
			}
		}
	}))
	defer srv.Close()

	resp, err := (&IMMessageHandler{}).doResponsesWSLLMRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses_ws"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "test"}}, nil, srv.Client(), nil, nil,
	)
	if err == nil || !strings.Contains(err.Error(), "Responses API stream failed: frame boom") || !strings.Contains(err.Error(), "code=internal") {
		t.Fatalf("err = %v, want Responses API stream failed", err)
	}
	if resp == nil || len(resp.Choices) != 1 {
		t.Fatalf("partial response was dropped with the error: %#v", resp)
	}
	if got := resp.Choices[0].Message.ReasoningContent; got != "ws reasoning before error" {
		t.Fatalf("reasoning_content = %q, want accumulated partial reasoning", got)
	}
}

func TestResponsesWSStreamOfficialErrorEventKeepsReasoning(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Fatalf("upgrade websocket: %v", err)
		}
		defer conn.Close()
		if _, _, err := conn.ReadMessage(); err != nil {
			t.Fatalf("read response.create: %v", err)
		}
		for _, frame := range []string{
			`{"type":"response.reasoning_summary_text.delta","delta":"ws thinking step"}`,
			`{"type":"error","code":"server_error","message":"The server had an error while processing your request.","param":null,"sequence_number":1}`,
		} {
			if err := conn.WriteMessage(websocket.TextMessage, []byte(frame)); err != nil {
				t.Fatalf("write frame: %v", err)
			}
		}
	}))
	defer srv.Close()

	resp, err := (&IMMessageHandler{}).doResponsesWSLLMRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses_ws"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "test"}}, nil, srv.Client(), nil, nil,
	)
	if err == nil || !strings.Contains(err.Error(), "Responses API stream failed: The server had an error while processing your request.") || !strings.Contains(err.Error(), "code=server_error") {
		t.Fatalf("err = %v, want the top-level server_error", err)
	}
	if strings.Contains(err.Error(), "unknown error") || strings.Contains(err.Error(), "payload_len=") {
		t.Fatalf("err = %v, top-level message was dropped", err)
	}
	if resp == nil || resp.Choices[0].Message.ReasoningContent != "ws thinking step" {
		t.Fatalf("partial reasoning dropped: %#v", resp)
	}
	if resp.Choices[0].Message.Content != "" {
		t.Fatalf("content = %q, want no assistant text", resp.Choices[0].Message.Content)
	}
}

// The WebSocket twin of the finished-stream case: a reasoning-only answer
// on a stream that ended cleanly still belongs in the bubble.
func TestResponsesWSStreamFinishedStreamPromotesReasoningOnlyAnswer(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Fatalf("upgrade websocket: %v", err)
		}
		defer conn.Close()
		if _, _, err := conn.ReadMessage(); err != nil {
			t.Fatalf("read response.create: %v", err)
		}
		for _, frame := range []string{
			`{"type":"response.reasoning_summary_text.delta","delta":"ws only answer"}`,
			`{"type":"response.completed","response":{"status":"completed"}}`,
		} {
			if err := conn.WriteMessage(websocket.TextMessage, []byte(frame)); err != nil {
				t.Fatalf("write frame: %v", err)
			}
		}
	}))
	defer srv.Close()

	resp, err := (&IMMessageHandler{}).doResponsesWSLLMRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses_ws"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "test"}}, nil, srv.Client(), nil, nil,
	)
	if err != nil {
		t.Fatalf("err = %v, want a finished stream", err)
	}
	if resp == nil || len(resp.Choices) != 1 {
		t.Fatalf("response = %#v, want one choice", resp)
	}
	if got := resp.Choices[0].Message.Content; got != "ws only answer" {
		t.Fatalf("content = %q, want the reasoning answer promoted", got)
	}
}

func TestResponsesWSStreamUnexpectedCloseKeepsPartialAndError(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Fatalf("upgrade websocket: %v", err)
		}
		defer conn.Close()
		if _, _, err := conn.ReadMessage(); err != nil {
			t.Fatalf("read response.create: %v", err)
		}
		if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.reasoning_summary_text.delta","delta":"ws thinking step"}`)); err != nil {
			t.Fatalf("write frame: %v", err)
		}
		_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseInternalServerErr, "dropped"), time.Now().Add(time.Second))
	}))
	defer srv.Close()

	resp, err := (&IMMessageHandler{}).doResponsesWSLLMRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses_ws"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "test"}}, nil, srv.Client(), nil, nil,
	)
	if err == nil || !strings.Contains(err.Error(), "WebSocket unexpected close (code=1011)") {
		t.Fatalf("err = %v, want the dropped socket", err)
	}
	if resp == nil || resp.Choices[0].Message.ReasoningContent != "ws thinking step" {
		t.Fatalf("partial reasoning dropped: %#v", resp)
	}
	if resp.Choices[0].Message.Content != "" {
		t.Fatalf("content = %q, want no assistant text", resp.Choices[0].Message.Content)
	}
}

func TestResponsesWSStreamIdleTimeoutAbortsWithoutFrames(t *testing.T) {
	oldIdle := guiSSEIdleTimeout
	guiSSEIdleTimeout = 150 * time.Millisecond
	defer func() { guiSSEIdleTimeout = oldIdle }()

	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
		if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.output_text.delta","delta":"ws partial answer"}`)); err != nil {
			return
		}
		// Stay open without another frame: the idle watchdog must cut this
		// stream once the model stops producing output.
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}))
	defer srv.Close()

	resp, err := (&IMMessageHandler{}).doResponsesWSLLMRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses_ws"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "test"}}, nil, srv.Client(), nil, nil,
	)
	if err == nil || !strings.Contains(err.Error(), "WebSocket idle timeout") {
		t.Fatalf("err = %v, want WebSocket idle timeout", err)
	}
	if got := llm.ClassifyLLMError(err); got != llm.LLMErrorStreamIdle {
		t.Fatalf("class = %q, want stream_idle", got)
	}
	if resp == nil || len(resp.Choices) == 0 || resp.Choices[0].Message.Content != "ws partial answer" {
		t.Fatalf("partial content dropped: %#v", resp)
	}
}

func TestResponsesWSStreamActiveFramesOutliveIdleBound(t *testing.T) {
	oldIdle := guiSSEIdleTimeout
	guiSSEIdleTimeout = 300 * time.Millisecond
	defer func() { guiSSEIdleTimeout = oldIdle }()

	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
		// The stream runs longer than the idle bound while every gap stays
		// well inside it: progress resets the watchdog and there is no
		// wall-clock total cap.
		for _, delta := range []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j"} {
			time.Sleep(50 * time.Millisecond)
			frame := `{"type":"response.output_text.delta","delta":"` + delta + `"}`
			if err := conn.WriteMessage(websocket.TextMessage, []byte(frame)); err != nil {
				return
			}
		}
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.completed","response":{"status":"completed"}}`))
	}))
	defer srv.Close()

	resp, err := (&IMMessageHandler{}).doResponsesWSLLMRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses_ws"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "test"}}, nil, srv.Client(), nil, nil,
	)
	if err != nil {
		t.Fatalf("err = %v, want an active stream to finish past the idle bound", err)
	}
	if resp == nil || len(resp.Choices) == 0 || resp.Choices[0].Message.Content != "abcdefghij" {
		t.Fatalf("content = %#v, want abcdefghij", resp)
	}
}

func TestResponsesWSPongsDoNotMaskIdleTimeout(t *testing.T) {
	oldIdle := guiSSEIdleTimeout
	oldPing := guiWSPingInterval
	guiSSEIdleTimeout = 400 * time.Millisecond
	guiWSPingInterval = 30 * time.Millisecond
	defer func() {
		guiSSEIdleTimeout = oldIdle
		guiWSPingInterval = oldPing
	}()

	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	var pingCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		conn.SetPingHandler(func(appData string) error {
			pingCount.Add(1)
			return conn.WriteControl(websocket.PongMessage, []byte(appData), time.Now().Add(time.Second))
		})
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
		if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.output_text.delta","delta":"ws partial"}`)); err != nil {
			return
		}
		// Answer transport pings but never send another model frame. A pong
		// that reset the idle timer would keep this stalled stream open.
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}))
	defer srv.Close()

	type wsStreamResult struct {
		resp *llm.Response
		err  error
	}
	done := make(chan wsStreamResult, 1)
	go func() {
		resp, err := (&IMMessageHandler{}).doResponsesWSLLMRequestStream(
			context.Background(),
			corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses_ws"},
			[]interface{}{map[string]interface{}{"role": "user", "content": "test"}}, nil, srv.Client(), nil, nil,
		)
		done <- wsStreamResult{resp: resp, err: err}
	}()

	var got wsStreamResult
	select {
	case got = <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("stalled stream was not cut: transport pongs kept the idle timer alive")
	}
	if got.err == nil || !strings.Contains(got.err.Error(), "WebSocket idle timeout") {
		t.Fatalf("err = %v, want WebSocket idle timeout", got.err)
	}
	if pingCount.Load() == 0 {
		t.Fatal("test did not observe any transport ping/pong; pong handling was not exercised")
	}
	if got.resp == nil || len(got.resp.Choices) == 0 || got.resp.Choices[0].Message.Content != "ws partial" {
		t.Fatalf("partial content dropped: %#v", got.resp)
	}
}

func TestResponsesWSStreamCompletedFailedStatusIsNotSuccess(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Fatalf("upgrade websocket: %v", err)
		}
		defer conn.Close()
		if _, _, err := conn.ReadMessage(); err != nil {
			t.Fatalf("read response.create: %v", err)
		}
		for _, frame := range []string{
			`{"type":"response.reasoning_summary_text.delta","delta":"ws thinking step"}`,
			`{"type":"response.completed","response":{"status":"failed","error":{"code":"server_error","message":"The server had an error while processing your request."}}}`,
		} {
			if err := conn.WriteMessage(websocket.TextMessage, []byte(frame)); err != nil {
				t.Fatalf("write frame: %v", err)
			}
		}
	}))
	defer srv.Close()

	resp, err := (&IMMessageHandler{}).doResponsesWSLLMRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses_ws"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "test"}}, nil, srv.Client(), nil, nil,
	)
	if err == nil || !strings.Contains(err.Error(), "code=server_error") {
		t.Fatalf("err = %v, want the failed completed frame", err)
	}
	if resp == nil || resp.Choices[0].Message.ReasoningContent != "ws thinking step" {
		t.Fatalf("partial reasoning dropped: %#v", resp)
	}
	if resp.Choices[0].Message.Content != "" {
		t.Fatalf("content = %q, want no assistant text", resp.Choices[0].Message.Content)
	}
}

func TestResponsesWSStreamNumericErrorCodeIsNotSwallowed(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Fatalf("upgrade websocket: %v", err)
		}
		defer conn.Close()
		if _, _, err := conn.ReadMessage(); err != nil {
			t.Fatalf("read response.create: %v", err)
		}
		frame := `{"type":"error","error":{"code":503,"message":"upstream unavailable"}}`
		if err := conn.WriteMessage(websocket.TextMessage, []byte(frame)); err != nil {
			t.Fatalf("write frame: %v", err)
		}
	}))
	defer srv.Close()

	_, err := (&IMMessageHandler{}).doResponsesWSLLMRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses_ws"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "test"}}, nil, srv.Client(), nil, nil,
	)
	if err == nil || !strings.Contains(err.Error(), "Responses API stream failed: upstream unavailable (code=503)") {
		t.Fatalf("err = %v, want numeric code 503", err)
	}
}

func TestResponsesWSStreamResponseIDChangeReturnsPartialResponse(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Fatalf("upgrade websocket: %v", err)
		}
		defer conn.Close()
		if _, _, err := conn.ReadMessage(); err != nil {
			t.Fatalf("read response.create: %v", err)
		}
		for _, frame := range []string{
			`{"type":"response.created","response":{"id":"resp-a","status":"in_progress"}}`,
			`{"type":"response.reasoning_summary_text.delta","delta":"reasoning before id change"}`,
			`{"type":"response.completed","response":{"id":"resp-b","status":"completed"}}`,
		} {
			if err := conn.WriteMessage(websocket.TextMessage, []byte(frame)); err != nil {
				t.Fatalf("write frame: %v", err)
			}
		}
	}))
	defer srv.Close()

	resp, err := (&IMMessageHandler{}).doResponsesWSLLMRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses_ws"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "test"}}, nil, srv.Client(), nil, nil,
	)
	if err == nil || !strings.Contains(err.Error(), "response ID changed") {
		t.Fatalf("err = %v, want response ID changed error", err)
	}
	if resp == nil || len(resp.Choices) != 1 {
		t.Fatalf("partial response was dropped with the error: %#v", resp)
	}
	if got := resp.Choices[0].Message.ReasoningContent; got != "reasoning before id change" {
		t.Fatalf("reasoning_content = %q, want accumulated partial reasoning", got)
	}
}

func TestResponsesWSStreamReasoningSummaryPartAdded(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Fatalf("upgrade websocket: %v", err)
		}
		defer conn.Close()
		if _, _, err := conn.ReadMessage(); err != nil {
			t.Fatalf("read response.create: %v", err)
		}
		for _, frame := range []string{
			`{"type":"response.reasoning_summary_part.added","part":{"type":"summary_text","text":"WS whole summary part."}}`,
			`{"type":"response.output_text.delta","delta":"Done."}`,
			`{"type":"response.completed","response":{"status":"completed"}}`,
		} {
			if err := conn.WriteMessage(websocket.TextMessage, []byte(frame)); err != nil {
				t.Fatalf("write frame: %v", err)
			}
		}
	}))
	defer srv.Close()

	var streamed strings.Builder
	resp, err := (&IMMessageHandler{}).doResponsesWSLLMRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses_ws"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "test"}},
		nil,
		srv.Client(),
		func(delta string) { streamed.WriteString(delta) },
		nil,
	)
	if err != nil {
		t.Fatalf("doResponsesWSLLMRequestStream returned error: %v", err)
	}
	if got, want := resp.Choices[0].Message.ReasoningContent, "WS whole summary part."; got != want {
		t.Fatalf("reasoning_content = %q, want %q", got, want)
	}
	if got := streamed.String(); !strings.Contains(got, "\x01WS whole summary part.") {
		t.Fatalf("summary part was not sent to thinking channel: %q", got)
	}
}

func TestResponsesWSStreamOutlivesRouteDeadlineAfterHeaders(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Fatalf("upgrade websocket: %v", err)
		}
		defer conn.Close()
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
		if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.output_text.delta","delta":"hello "}`)); err != nil {
			return
		}
		select {
		case <-time.After(350 * time.Millisecond):
		}
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.output_text.delta","delta":"there"}`))
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.completed","response":{"status":"completed"}}`))
	}))
	defer srv.Close()

	parent, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()
	deadline, _ := parent.Deadline()
	parent = llm.WithOwnedRouteDeadline(parent, deadline)

	resp, err := (&IMMessageHandler{}).doResponsesWSLLMRequestStream(
		parent,
		corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses_ws"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
		nil,
		srv.Client(),
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("stream error = %v, want the body to finish after the route deadline", err)
	}
	if resp == nil || len(resp.Choices) == 0 {
		t.Fatal("missing response")
	}
	if got := resp.Choices[0].Message.Content; got != "hello there" {
		t.Fatalf("content = %q, want hello there", got)
	}
}

func TestResponsesWSStreamStopAbortsAfterHeaders(t *testing.T) {
	cancelParent, stopTurn := context.WithCancel(context.Background())
	defer stopTurn()
	route, cancelRoute := context.WithTimeout(cancelParent, 2*time.Second)
	defer cancelRoute()
	deadline, _ := route.Deadline()
	route = llm.BindRouteStreamDeadline(route, deadline, cancelParent)

	startedFrames := make(chan struct{})
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
		if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.output_text.delta","delta":"hello "}`)); err != nil {
			return
		}
		close(startedFrames)
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, _, _ = conn.ReadMessage()
	}))
	defer srv.Close()

	go func() {
		select {
		case <-startedFrames:
		case <-time.After(time.Second):
			return
		}
		stopTurn()
	}()

	started := time.Now()
	_, err := (&IMMessageHandler{}).doResponsesWSLLMRequestStream(
		route,
		corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses_ws"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
		nil,
		srv.Client(),
		nil,
		nil,
	)
	if err == nil {
		t.Fatal("stop after headers returned a finished stream")
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("elapsed = %s, want the stop to abort the socket", elapsed)
	}
}

// wsBlockingWriteConn passes the WebSocket handshake through and then blocks
// data writes until gorilla hands down a write deadline, returning the same
// i/o timeout a real socket write produces.
type wsBlockingWriteConn struct {
	net.Conn
	blockWrites atomic.Bool
	deadline    atomic.Int64
	deadlineSet chan struct{}
}

type wsBlockedWriteTimeoutError struct{}

func (wsBlockedWriteTimeoutError) Error() string   { return "write tcp 127.0.0.1: i/o timeout" }
func (wsBlockedWriteTimeoutError) Timeout() bool   { return true }
func (wsBlockedWriteTimeoutError) Temporary() bool { return true }

func newWSBlockingWriteConn(conn net.Conn) *wsBlockingWriteConn {
	return &wsBlockingWriteConn{Conn: conn, deadlineSet: make(chan struct{}, 1)}
}

func (c *wsBlockingWriteConn) Write(p []byte) (int, error) {
	if !c.blockWrites.Load() {
		return c.Conn.Write(p)
	}
	if c.deadline.Load() != 0 {
		return 0, wsBlockedWriteTimeoutError{}
	}
	select {
	case <-c.deadlineSet:
		return 0, wsBlockedWriteTimeoutError{}
	case <-time.After(5 * time.Second):
		return 0, errors.New("test: websocket write blocked without a deadline")
	}
}

func (c *wsBlockingWriteConn) SetWriteDeadline(t time.Time) error {
	if !c.blockWrites.Load() {
		return c.Conn.SetWriteDeadline(t)
	}
	if !t.IsZero() {
		c.deadline.Store(t.UnixNano())
		select {
		case c.deadlineSet <- struct{}{}:
		default:
		}
	}
	return nil
}

func TestResponsesWSStreamResponseCreateWriteHonorsWriteDeadline(t *testing.T) {
	oldWrite := guiWSWriteTimeout
	guiWSWriteTimeout = 80 * time.Millisecond
	defer func() { guiWSWriteTimeout = oldWrite }()

	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	accepted := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		close(accepted)
		// Never read a frame: the client's initial write must still end on
		// its write deadline instead of blocking before the idle watchdog
		// exists.
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}))
	defer srv.Close()

	wsURL := responsesWSEndpoint(srv.URL)
	var wrapped atomic.Pointer[wsBlockingWriteConn]
	dialer := websocket.Dialer{
		NetDialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := (&net.Dialer{}).DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			blocking := newWSBlockingWriteConn(conn)
			wrapped.Store(blocking)
			return blocking, nil
		},
	}
	conn, resp, err := dialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial websocket: %v", err)
	}
	channel := &responsesWSRequestChannel{conn: conn, wsURL: wsURL, connectionID: "responses-ws:write-deadline-test"}
	defer channel.Close()
	if resp != nil && resp.Body != nil {
		resp.Body.Close()
	}
	select {
	case <-accepted:
	case <-time.After(2 * time.Second):
		t.Fatal("websocket server did not accept the connection")
	}
	blocking := wrapped.Load()
	if blocking == nil {
		t.Fatal("custom dialer did not wrap the network connection")
	}
	blocking.blockWrites.Store(true)

	started := time.Now()
	dispatch, err := (&IMMessageHandler{}).streamResponsesWSRequestChannelVerified(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses_ws"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
		nil, nil, nil, channel,
		agent.ToolSurfacePlanEvidence{},
		agent.DefaultToolSurfaceInvocationPolicy(agent.ToolSurfaceEnvelopeResponses),
	)
	if err == nil || !strings.Contains(err.Error(), "failed to send response.create frame") {
		t.Fatalf("err = %v, want response.create send failure", err)
	}
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Fatalf("write stall took %s, write deadline not enforced", elapsed)
	}
	if blocking.deadline.Load() == 0 {
		t.Fatal("response.create write ran without a write deadline")
	}
	if dispatch.Receipt.Handoff != agent.ToolSurfaceHandoffAmbiguous {
		t.Fatalf("handoff = %q, want ambiguous after an unconfirmed frame write", dispatch.Receipt.Handoff)
	}
	if got := llm.ClassifyLLMError(err); got != llm.LLMErrorStreamTimeout {
		t.Fatalf("class = %q (err=%v), want stream_timeout", got, err)
	}
}

func TestResponsesWSStreamReasoningStutterAbortsSocket(t *testing.T) {
	payload, err := json.Marshal(map[string]string{
		"type":  "response.reasoning_summary_text.delta",
		"delta": strings.Repeat(".\n", reasoningStutterHaltCount),
	})
	if err != nil {
		t.Fatal(err)
	}
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
		if err := conn.WriteMessage(websocket.TextMessage, payload); err != nil {
			return
		}
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		if _, _, err := conn.ReadMessage(); err == nil {
			return
		}
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.output_text.delta","delta":"should-not-bind"}`))
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.completed","response":{"status":"completed"}}`))
	}))
	defer srv.Close()

	started := time.Now()
	resp, err := (&IMMessageHandler{}).doResponsesWSLLMRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses_ws"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
		nil,
		srv.Client(),
		nil,
		nil,
	)
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("elapsed = %s, want the reasoning stutter to abort the socket", elapsed)
	}
	if err != nil {
		t.Fatalf("stream error = %v, want an empty stop", err)
	}
	if resp == nil || len(resp.Choices) != 1 {
		t.Fatalf("response = %#v", resp)
	}
	msg := resp.Choices[0].Message
	if msg.Content != "" || msg.ReasoningContent != "" || len(msg.ToolCalls) != 0 || strings.Contains(msg.Content, "should-not-bind") {
		t.Fatalf("chant kept as the answer: %#v", msg)
	}
	if resp.Choices[0].FinishReason != "stop" {
		t.Fatalf("finish_reason = %q, want stop", resp.Choices[0].FinishReason)
	}
}
