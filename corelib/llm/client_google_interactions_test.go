package llm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/googleaiultra"
)

func googleInteractionsTestConfig(baseURL, token string) corelib.MaclawLLMConfig {
	return corelib.MaclawLLMConfig{
		URL:      baseURL,
		Key:      token,
		Model:    "gemini-4-hydrogen",
		Protocol: googleaiultra.Protocol,
	}
}

func writeInteractionSSE(w http.ResponseWriter, lines ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, line := range lines {
		_, _ = io.WriteString(w, "data: "+line+"\n\n")
	}
}

func TestGoogleInteractionsNonStreamAggregatesSSE(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/interactions:createPerUserQuota" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer access-tok-1" {
			t.Errorf("expected Bearer auth, got %q", got)
		}
		if r.Header.Get("DPoP") != "" {
			t.Errorf("inference request must not send a DPoP header")
		}
		if !strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
			t.Errorf("expected SSE Accept header, got %q", r.Header.Get("Accept"))
		}
		raw, _ := io.ReadAll(r.Body)
		var body map[string]interface{}
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Errorf("decode request body: %v", err)
		}
		if body["model"] != "gemini-4-hydrogen" || body["store"] != false || body["stream"] != true {
			t.Errorf("unexpected body envelope: %#v", body)
		}
		if body["system_instruction"] != "Be concise" {
			t.Errorf("expected system_instruction, got %#v", body["system_instruction"])
		}
		steps, _ := body["input"].([]interface{})
		if len(steps) == 0 {
			t.Errorf("expected input steps")
		} else {
			step, _ := steps[0].(map[string]interface{})
			if step["type"] != "user_input" {
				t.Errorf("expected user_input step, got %#v", step)
			}
		}
		genCfg, _ := body["generation_config"].(map[string]interface{})
		if genCfg["thinking_level"] == "" || genCfg["thinking_summaries"] != "auto" {
			t.Errorf("expected thinking config, got %#v", genCfg)
		}
		if intFromAny(genCfg["max_output_tokens"]) != googleaiultra.MaxOutputTokens {
			t.Errorf("expected default max_output_tokens, got %#v", genCfg["max_output_tokens"])
		}
		writeInteractionSSE(w,
			`{"event_type":"step.start","index":0,"step":{"type":"thought"}}`,
			`{"event_type":"step.delta","index":0,"delta":{"type":"thought_summary","content":{"type":"text","text":"hmm"}}}`,
			`{"event_type":"step.delta","index":0,"delta":{"type":"thought_signature","signature":"sig-"}}`,
			`{"event_type":"step.delta","index":0,"delta":{"type":"thought_signature","signature":"abc"}}`,
			`{"event_type":"step.start","index":1,"step":{"type":"model_output"}}`,
			`{"event_type":"step.delta","index":1,"delta":{"type":"text","text":"Hel"}}`,
			`{"event_type":"step.delta","index":1,"delta":{"type":"text","text":"lo"}}`,
			`{"event_type":"step.start","index":2,"step":{"type":"function_call","id":"call_1","name":"get_weather"}}`,
			`{"event_type":"step.delta","index":2,"delta":{"type":"arguments_delta","arguments":"{\"city\":"}}`,
			`{"event_type":"step.delta","index":2,"delta":{"type":"arguments_delta","arguments":"\"Tokyo\"}"}}`,
			`{"event_type":"step.stop","index":2}`,
			`{"event_type":"interaction.completed","interaction":{"id":"int-123","status":"requires_action","usage":{"total_input_tokens":10,"total_cached_tokens":4,"total_thought_tokens":3,"total_output_tokens":2,"total_tokens":15}}}`,
			`[DONE]`,
		)
	}))
	defer srv.Close()

	cfg := googleInteractionsTestConfig(srv.URL, "access-tok-1")
	msgs := []interface{}{
		map[string]interface{}{"role": "system", "content": "Be concise"},
		map[string]interface{}{"role": "user", "content": "Hi"},
	}
	resp, err := DoOpenAIRequestWithOptions(context.Background(), cfg, msgs, nil, srv.Client(), OpenAIChatRequestOptions{})
	if err != nil {
		t.Fatalf("DoOpenAIRequestWithOptions: %v", err)
	}
	if resp.ResponseID != "int-123" || resp.Choices[0].Message.Content != "Hello" ||
		resp.Choices[0].Message.ReasoningContent != "hmm" ||
		resp.Choices[0].Message.ThoughtSignature != "sig-abc" {
		t.Fatalf("unexpected response: %#v", resp)
	}
	if resp.Choices[0].FinishReason != "tool_calls" {
		t.Fatalf("expected tool_calls finish reason, got %q", resp.Choices[0].FinishReason)
	}
	calls := resp.Choices[0].Message.ToolCalls
	if len(calls) != 1 || calls[0].ID != "call_1" || calls[0].Function.Name != "get_weather" ||
		calls[0].Function.Arguments != `{"city":"Tokyo"}` {
		t.Fatalf("unexpected tool calls: %#v", calls)
	}
	if resp.Usage == nil {
		t.Fatalf("expected usage")
	}
	u := resp.Usage
	if u.PromptTokens != 10 || u.CompletionTokens != 5 || u.CachedInputTokens != 4 || u.TotalTokens != 15 {
		t.Fatalf("unexpected usage: %#v", u)
	}
}

func TestGoogleInteractionsStreamCallbacks(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]interface{}
		_ = json.Unmarshal(raw, &body)
		if body["stream"] != true || body["store"] != false {
			t.Errorf("stream request must be store:false stream:true, got %#v", body)
		}
		writeInteractionSSE(w,
			`{"event_type":"step.start","index":0,"step":{"type":"thought"}}`,
			`{"event_type":"step.delta","index":0,"delta":{"type":"thought_summary","content":{"type":"text","text":"think "}}}`,
			`{"event_type":"step.delta","index":0,"delta":{"type":"thought_summary","content":{"type":"text","text":"hard"}}}`,
			`{"event_type":"step.start","index":1,"step":{"type":"model_output"}}`,
			`{"event_type":"step.delta","index":1,"delta":{"type":"text","text":"Hel"}}`,
			`{"event_type":"step.delta","index":1,"delta":{"type":"text","text":"lo"}}`,
			`{"event_type":"step.stop","index":1}`,
			`{"event_type":"interaction.completed","interaction":{"id":"s-1","status":"completed","usage":{"total_input_tokens":8,"total_output_tokens":4,"total_tokens":12}}}`,
			`[DONE]`,
		)
	}))
	defer srv.Close()

	cfg := googleInteractionsTestConfig(srv.URL, "access-tok-2")
	var gotText, gotReason strings.Builder
	resp, err := DoOpenAIRequestStreamWithOptions(
		context.Background(),
		cfg,
		[]interface{}{map[string]interface{}{"role": "user", "content": "Hi"}},
		nil,
		srv.Client(),
		func(tok string) { gotText.WriteString(tok) },
		func(tok string) { gotReason.WriteString(tok) },
		OpenAIChatRequestOptions{},
	)
	if err != nil {
		t.Fatalf("DoOpenAIRequestStreamWithOptions: %v", err)
	}
	if gotText.String() != "Hello" || gotReason.String() != "think hard" {
		t.Fatalf("unexpected stream callbacks: text=%q reason=%q", gotText.String(), gotReason.String())
	}
	if resp.ResponseID != "s-1" || resp.Choices[0].Message.Content != "Hello" ||
		resp.Choices[0].Message.ReasoningContent != "think hard" ||
		resp.Choices[0].FinishReason != "stop" {
		t.Fatalf("unexpected stream response: %#v", resp)
	}
	if resp.Usage == nil || resp.Usage.PromptTokens != 8 || resp.Usage.CompletionTokens != 4 || resp.Usage.TotalTokens != 12 {
		t.Fatalf("unexpected stream usage: %#v", resp.Usage)
	}
}

func TestGoogleInteractionsStreamRequiresInteractionCompleted(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeInteractionSSE(w,
			`{"event_type":"step.start","index":0,"step":{"type":"model_output"}}`,
			`{"event_type":"step.delta","index":0,"delta":{"type":"text","text":"partial"}}`,
		)
	}))
	defer srv.Close()

	cfg := googleInteractionsTestConfig(srv.URL, "access-tok-3")
	_, err := DoOpenAIRequestWithOptions(
		context.Background(),
		cfg,
		[]interface{}{map[string]interface{}{"role": "user", "content": "Hi"}},
		nil,
		srv.Client(),
		OpenAIChatRequestOptions{},
	)
	if err == nil || !strings.Contains(err.Error(), "interaction.completed") {
		t.Fatalf("expected missing interaction.completed error, got %v", err)
	}
}

func TestGoogleInteractionsStreamErrorEvent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeInteractionSSE(w, `{"event_type":"error","error":{"message":"quota exceeded"}}`)
	}))
	defer srv.Close()

	cfg := googleInteractionsTestConfig(srv.URL, "access-tok-4")
	_, err := DoGoogleInteractionsRequest(
		context.Background(),
		cfg,
		[]interface{}{map[string]interface{}{"role": "user", "content": "Hi"}},
		srv.Client(),
		OpenAIChatRequestOptions{},
	)
	if err == nil || !strings.Contains(err.Error(), "quota exceeded") {
		t.Fatalf("expected stream error event to surface, got %v", err)
	}
}

func TestGoogleInteractionsHTTPErrorStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"RESOURCE_EXHAUSTED"}}`))
	}))
	defer srv.Close()

	cfg := googleInteractionsTestConfig(srv.URL, "access-tok-5")
	_, err := DoGoogleInteractionsRequest(
		context.Background(),
		cfg,
		[]interface{}{map[string]interface{}{"role": "user", "content": "Hi"}},
		srv.Client(),
		OpenAIChatRequestOptions{},
	)
	if err == nil {
		t.Fatalf("expected HTTP error")
	}
	var statusErr *HTTPStatusError
	if !errors.As(err, &statusErr) || statusErr.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected HTTPStatusError 429, got %v", err)
	}

	emptyCfg := googleInteractionsTestConfig(srv.URL, "")
	if _, err := DoGoogleInteractionsRequest(
		context.Background(),
		emptyCfg,
		[]interface{}{map[string]interface{}{"role": "user", "content": "Hi"}},
		srv.Client(),
		OpenAIChatRequestOptions{},
	); err == nil || !strings.Contains(err.Error(), "access token is empty") {
		t.Fatalf("expected empty access token error, got %v", err)
	}
}

func TestGoogleInteractionsJSONFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id": "int-123",
			"status": "completed",
			"outputs": [{"type": "thought", "signature": "json-sig", "summary": [{"type": "text", "text": "hmm"}]}, {"type": "text", "text": "hello ultra"}],
			"usage": {"total_input_tokens": 5, "total_output_tokens": 2, "total_tokens": 7}
		}`))
	}))
	defer srv.Close()

	cfg := googleInteractionsTestConfig(srv.URL, "access-tok-6")
	resp, err := DoGoogleInteractionsRequest(
		context.Background(),
		cfg,
		[]interface{}{map[string]interface{}{"role": "user", "content": "Hi"}},
		srv.Client(),
		OpenAIChatRequestOptions{},
	)
	if err != nil {
		t.Fatalf("DoGoogleInteractionsRequest: %v", err)
	}
	if resp.ResponseID != "int-123" || resp.Choices[0].Message.Content != "hello ultra" ||
		resp.Choices[0].Message.ReasoningContent != "hmm" || resp.Choices[0].Message.ThoughtSignature != "json-sig" ||
		resp.Choices[0].FinishReason != "stop" {
		t.Fatalf("unexpected JSON fallback response: %#v", resp)
	}
	if resp.Usage == nil || resp.Usage.PromptTokens != 5 || resp.Usage.CompletionTokens != 2 || resp.Usage.TotalTokens != 7 {
		t.Fatalf("unexpected usage: %#v", resp.Usage)
	}
}

func TestGoogleInteractionsBuildBodySafeFieldsAndToolCalls(t *testing.T) {
	cfg := googleInteractionsTestConfig("", "")
	opts := OpenAIChatRequestOptions{
		ToolChoice: "required",
		Tools: []map[string]interface{}{
			{
				"type": "function",
				"function": map[string]interface{}{
					"name":        "get_weather",
					"description": "Get weather",
					"parameters": map[string]interface{}{
						"type":                 "object",
						"additionalProperties": false,
						"properties": map[string]interface{}{
							"city": map[string]interface{}{"type": "string"},
						},
					},
				},
			},
		},
	}
	msgs := []interface{}{
		map[string]interface{}{"role": "user", "content": "check weather"},
		map[string]interface{}{
			"role": "assistant",
			"tool_calls": []map[string]interface{}{
				{
					"function": map[string]interface{}{
						"name":      "get_weather",
						"arguments": `{"city":"Tokyo"}`,
					},
				},
			},
		},
		map[string]interface{}{
			"role":    "tool",
			"content": "  sunny  ",
		},
	}
	body, err := BuildGoogleInteractionsRequestBody(cfg, msgs, opts)
	if err != nil {
		t.Fatalf("BuildGoogleInteractionsRequestBody: %v", err)
	}
	if body["store"] != false || body["stream"] != true {
		t.Fatalf("expected store:false stream:true, got %#v", body)
	}
	steps := body["input"].([]interface{})
	if len(steps) != 4 {
		t.Fatalf("expected 4 steps (user, skip-thought, function_call, function_result), got %d: %#v", len(steps), steps)
	}
	thought := steps[1].(map[string]interface{})
	if thought["type"] != "thought" || thought["signature"] != googleInteractionsSkipThoughtSignature {
		t.Fatalf("expected skip-thought before unsigned function call, got %#v", thought)
	}
	fc := steps[2].(map[string]interface{})
	if fc["type"] != "function_call" || fc["name"] != "get_weather" {
		t.Fatalf("unexpected function_call step: %#v", fc)
	}
	if _, hasID := fc["id"]; hasID {
		t.Fatalf("expected absent id instead of <nil>, got %#v", fc["id"])
	}
	args, _ := fc["arguments"].(map[string]interface{})
	if args["city"] != "Tokyo" {
		t.Fatalf("unexpected function_call arguments: %#v", fc["arguments"])
	}
	fr := steps[3].(map[string]interface{})
	if fr["type"] != "function_result" || fr["result"] != "  sunny  " {
		t.Fatalf("expected exact tool result preserved, got %#v", fr)
	}
	if _, hasCallID := fr["call_id"]; hasCallID {
		t.Fatalf("expected absent call_id instead of <nil>, got %#v", fr["call_id"])
	}

	tools, _ := body["tools"].([]interface{})
	if len(tools) != 1 {
		t.Fatalf("expected 1 tool, got %#v", body["tools"])
	}
	tool := tools[0].(map[string]interface{})
	if tool["type"] != "function" || tool["name"] != "get_weather" || tool["description"] != "Get weather" {
		t.Fatalf("unexpected tool decl: %#v", tool)
	}
	params, _ := tool["parameters"].(map[string]interface{})
	if _, has := params["additionalProperties"]; has {
		t.Fatalf("tool schema should be sanitized, got %#v", params)
	}
	genCfg := body["generation_config"].(map[string]interface{})
	if genCfg["tool_choice"] != "any" {
		t.Fatalf("expected required tool choice mapped to any, got %#v", genCfg["tool_choice"])
	}
}

func TestGoogleInteractionsReplayLinksToolResultToCall(t *testing.T) {
	cfg := googleInteractionsTestConfig("", "")
	msgs := []interface{}{
		map[string]interface{}{"role": "user", "content": "look it up"},
		map[string]interface{}{
			"role":    "assistant",
			"content": "calling",
			"tool_calls": []map[string]interface{}{
				{
					"id": "call_1",
					"function": map[string]interface{}{
						"name":      "lookup",
						"arguments": `{"q":"x"}`,
					},
				},
			},
		},
		map[string]interface{}{
			"role":         "tool",
			"tool_call_id": "call_1",
			"content":      `{"ok":true}`,
		},
	}
	body, err := BuildGoogleInteractionsRequestBody(cfg, msgs, OpenAIChatRequestOptions{})
	if err != nil {
		t.Fatalf("BuildGoogleInteractionsRequestBody: %v", err)
	}
	steps := body["input"].([]interface{})
	types := make([]string, 0, len(steps))
	for _, s := range steps {
		types = append(types, stringField(s.(map[string]interface{}), "type"))
	}
	want := []string{"user_input", "model_output", "thought", "function_call", "function_result"}
	if strings.Join(types, ",") != strings.Join(want, ",") {
		t.Fatalf("expected step types %v, got %v", want, types)
	}
	fc := steps[3].(map[string]interface{})
	if fc["id"] != "call_1" {
		t.Fatalf("expected function_call id, got %#v", fc)
	}
	fr := steps[4].(map[string]interface{})
	if fr["call_id"] != "call_1" || fr["name"] != "lookup" || fr["result"] != `{"ok":true}` {
		t.Fatalf("expected function_result linked to call id/name, got %#v", fr)
	}
}

func interactionSSEFrame(t *testing.T, event string, data map[string]interface{}) string {
	t.Helper()
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatalf("marshal SSE frame: %v", err)
	}
	return "event: " + event + "\ndata: " + string(raw) + "\n\n"
}

func TestGoogleInteractionsSSEStandardFrames(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, ": keepalive\n\n")
		// A JSON event split across two data: lines; the event name lives only
		// on the SSE event: line (no event_type in the payload).
		rawStep, _ := json.Marshal(map[string]interface{}{
			"index": 0,
			"step":  map[string]interface{}{"type": "model_output"},
		})
		split := strings.Index(string(rawStep), ",")
		_, _ = io.WriteString(w, "event: step.start\ndata: "+string(rawStep)[:split+1]+"\n")
		_, _ = io.WriteString(w, "data: "+string(rawStep)[split+1:]+"\n\n")
		_, _ = io.WriteString(w, interactionSSEFrame(t, "step.delta", map[string]interface{}{
			"index": 0,
			"delta": map[string]interface{}{"type": "text", "text": "Split"},
		}))
		_, _ = io.WriteString(w, interactionSSEFrame(t, "step.stop", map[string]interface{}{"index": 0}))
		_, _ = io.WriteString(w, interactionSSEFrame(t, "interaction.completed", map[string]interface{}{
			"interaction": map[string]interface{}{"id": "sse-1", "status": "completed"},
		}))
		_, _ = io.WriteString(w, "event: done\ndata: [DONE]\n\n")
	}))
	defer srv.Close()

	cfg := googleInteractionsTestConfig(srv.URL, "access-tok-frame")
	resp, err := DoOpenAIRequestWithOptions(
		context.Background(),
		cfg,
		[]interface{}{map[string]interface{}{"role": "user", "content": "Hi"}},
		nil,
		srv.Client(),
		OpenAIChatRequestOptions{},
	)
	if err != nil {
		t.Fatalf("DoOpenAIRequestWithOptions: %v", err)
	}
	if resp.ResponseID != "sse-1" || resp.Choices[0].Message.Content != "Split" || resp.Choices[0].FinishReason != "stop" {
		t.Fatalf("unexpected framed SSE response: %#v", resp)
	}
}

func TestGoogleInteractionsImageDataURLAndToolResultImage(t *testing.T) {
	cfg := googleInteractionsTestConfig("", "")
	msgs := []interface{}{
		map[string]interface{}{
			"role": "user",
			"content": []interface{}{
				map[string]interface{}{
					"type":      "image_url",
					"image_url": map[string]interface{}{"url": "DATA:IMAGE/PNG;base64,QUJD"},
				},
			},
		},
		map[string]interface{}{
			"role":    "user",
			"content": map[string]interface{}{"type": "text", "text": "solo"},
		},
		map[string]interface{}{
			"role": "assistant",
			"tool_calls": []map[string]interface{}{
				map[string]interface{}{
					"id":   "call_img",
					"type": "function",
					"function": map[string]interface{}{
						"name":      "shot",
						"arguments": "{}",
					},
				},
			},
		},
		map[string]interface{}{
			"role":         "tool",
			"tool_call_id": "call_img",
			"content": []interface{}{
				map[string]interface{}{"type": "text", "text": "caption"},
				map[string]interface{}{
					"type":      "image_url",
					"image_url": map[string]interface{}{"url": "data:image/jpeg;base64,REVG"},
				},
			},
		},
	}
	body, err := BuildGoogleInteractionsRequestBody(cfg, msgs, OpenAIChatRequestOptions{})
	if err != nil {
		t.Fatalf("BuildGoogleInteractionsRequestBody: %v", err)
	}
	steps := body["input"].([]interface{})
	if len(steps) != 5 {
		t.Fatalf("expected 5 steps, got %d: %#v", len(steps), steps)
	}
	firstContent := steps[0].(map[string]interface{})["content"].([]interface{})
	image, _ := firstContent[0].(map[string]interface{})
	if image["type"] != "image" || image["mime_type"] != "image/png" || image["data"] != "QUJD" {
		t.Fatalf("unexpected data URL image part: %#v", image)
	}
	secondContent := steps[1].(map[string]interface{})["content"].([]interface{})
	if len(secondContent) != 1 || secondContent[0].(map[string]interface{})["text"] != "solo" {
		t.Fatalf("single map content should become one text part: %#v", secondContent)
	}
	fr := steps[4].(map[string]interface{})
	parts, ok := fr["result"].([]interface{})
	if !ok || len(parts) != 2 {
		t.Fatalf("tool result with image must use a content-part array: %#v", fr["result"])
	}
	if parts[0].(map[string]interface{})["text"] != "caption" {
		t.Fatalf("unexpected tool result text part: %#v", parts[0])
	}
	imgPart := parts[1].(map[string]interface{})
	if imgPart["type"] != "image" || imgPart["mime_type"] != "image/jpeg" || imgPart["data"] != "REVG" {
		t.Fatalf("unexpected tool result image part: %#v", imgPart)
	}
}

func TestGoogleInteractionsReplaySignedThoughtWithoutSummary(t *testing.T) {
	cfg := googleInteractionsTestConfig("", "")
	msgs := []interface{}{
		map[string]interface{}{"role": "user", "content": "do it"},
		map[string]interface{}{
			"role":              "assistant",
			"content":           "calling",
			"thought_signature": "sig-1",
			"tool_calls": []map[string]interface{}{
				map[string]interface{}{
					"id": "call_1",
					"function": map[string]interface{}{
						"name":      "echo",
						"arguments": "{}",
					},
				},
			},
		},
	}
	body, err := BuildGoogleInteractionsRequestBody(cfg, msgs, OpenAIChatRequestOptions{})
	if err != nil {
		t.Fatalf("BuildGoogleInteractionsRequestBody: %v", err)
	}
	raw, _ := json.Marshal(body)
	if strings.Contains(string(raw), googleInteractionsSkipThoughtSignature) {
		t.Fatalf("a signed thought must not add the skip sentinel: %s", raw)
	}
	steps := body["input"].([]interface{})
	if len(steps) != 4 {
		t.Fatalf("expected 4 steps (user_input, thought, model_output, function_call), got %d: %#v", len(steps), steps)
	}
	thought := steps[1].(map[string]interface{})
	if thought["type"] != "thought" || thought["signature"] != "sig-1" {
		t.Fatalf("expected signed thought without summary, got %#v", thought)
	}
	if _, hasSummary := thought["summary"]; hasSummary {
		t.Fatalf("empty reasoning must not emit a summary part: %#v", thought)
	}
	fc := steps[3].(map[string]interface{})
	if fc["type"] != "function_call" || fc["id"] != "call_1" {
		t.Fatalf("unexpected function_call step: %#v", fc)
	}
}

func TestGoogleInteractionsReplayTypedToolCallsFromLoop(t *testing.T) {
	cfg := googleInteractionsTestConfig("", "")
	msgs := []interface{}{
		map[string]interface{}{"role": "user", "content": "look it up"},
		map[string]interface{}{
			"role":    "assistant",
			"content": "",
			"tool_calls": []ToolCall{
				{
					ID:   "call_typed",
					Type: "function",
					Function: ToolCallFunction{
						Name:      "lookup",
						Arguments: "{\"q\":\"typed\"}",
					},
				},
			},
		},
		map[string]interface{}{
			"role":         "tool",
			"tool_call_id": "call_typed",
			"content":      "found",
		},
	}
	body, err := BuildGoogleInteractionsRequestBody(cfg, msgs, OpenAIChatRequestOptions{})
	if err != nil {
		t.Fatalf("BuildGoogleInteractionsRequestBody: %v", err)
	}
	steps := body["input"].([]interface{})
	types := make([]string, 0, len(steps))
	for _, s := range steps {
		types = append(types, stringField(s.(map[string]interface{}), "type"))
	}
	want := []string{"user_input", "thought", "function_call", "function_result"}
	if strings.Join(types, ",") != strings.Join(want, ",") {
		t.Fatalf("expected step types %v, got %v", want, types)
	}
	thought := steps[1].(map[string]interface{})
	if thought["signature"] != googleInteractionsSkipThoughtSignature {
		t.Fatalf("expected skip-thought before unsigned typed call, got %#v", thought)
	}
	fc := steps[2].(map[string]interface{})
	if fc["type"] != "function_call" || fc["id"] != "call_typed" || fc["name"] != "lookup" {
		t.Fatalf("typed ToolCall fields were lost: %#v", fc)
	}
	args, _ := fc["arguments"].(map[string]interface{})
	if args["q"] != "typed" {
		t.Fatalf("typed ToolCall arguments were lost: %#v", fc["arguments"])
	}
	fr := steps[3].(map[string]interface{})
	if fr["call_id"] != "call_typed" || fr["name"] != "lookup" || fr["result"] != "found" {
		t.Fatalf("typed tool result was not linked: %#v", fr)
	}
}

func TestGoogleInteractionsSSEStepStartArgumentsAndRecordedUsage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Recorded gemini-4-hydrogen tool turn: step.start carries an empty
		// arguments object while the real arguments stream as deltas.
		w.Header().Set("Content-Type", "text/event-stream")
		write := func(event string, data map[string]interface{}) {
			_, _ = io.WriteString(w, interactionSSEFrame(t, event, data))
		}
		write("step.start", map[string]interface{}{"event_type": "step.start", "index": 0, "step": map[string]interface{}{"type": "thought"}})
		write("step.delta", map[string]interface{}{"event_type": "step.delta", "index": 0, "delta": map[string]interface{}{"type": "thought_summary", "content": map[string]interface{}{"type": "text", "text": "Need the file."}}})
		write("step.delta", map[string]interface{}{"event_type": "step.delta", "index": 0, "delta": map[string]interface{}{"type": "thought_signature", "signature": "c2ln"}})
		write("step.stop", map[string]interface{}{"event_type": "step.stop", "index": 0})
		write("step.start", map[string]interface{}{"event_type": "step.start", "index": 1, "step": map[string]interface{}{"type": "model_output"}})
		write("step.delta", map[string]interface{}{"event_type": "step.delta", "index": 1, "delta": map[string]interface{}{"type": "text", "text": "Reading it."}})
		write("step.stop", map[string]interface{}{"event_type": "step.stop", "index": 1})
		write("step.start", map[string]interface{}{"event_type": "step.start", "index": 2, "step": map[string]interface{}{"type": "function_call", "id": "call_1", "name": "read_file", "arguments": map[string]interface{}{}}})
		write("step.delta", map[string]interface{}{"event_type": "step.delta", "index": 2, "delta": map[string]interface{}{"type": "arguments_delta", "arguments": `{"path":`}})
		write("step.delta", map[string]interface{}{"event_type": "step.delta", "index": 2, "delta": map[string]interface{}{"type": "arguments_delta", "arguments": `"a.py"}`}})
		write("step.stop", map[string]interface{}{"event_type": "step.stop", "index": 2})
		// A call whose arguments were complete in step.start (no deltas).
		write("step.start", map[string]interface{}{"event_type": "step.start", "index": 3, "step": map[string]interface{}{"type": "function_call", "id": "call_2", "name": "stat", "arguments": map[string]interface{}{"q": "x"}}})
		write("interaction.completed", map[string]interface{}{"event_type": "interaction.completed", "interaction": map[string]interface{}{
			"id":     "rec-1",
			"status": "requires_action",
			"usage": map[string]interface{}{
				"total_tokens":         184,
				"total_input_tokens":   114,
				"total_cached_tokens":  10,
				"total_output_tokens":  26,
				"total_thought_tokens": 44,
			},
		}})
		_, _ = io.WriteString(w, "event: done\ndata: [DONE]\n\n")
	}))
	defer srv.Close()

	cfg := googleInteractionsTestConfig(srv.URL, "access-tok-recorded")
	resp, err := DoOpenAIRequestWithOptions(
		context.Background(),
		cfg,
		[]interface{}{map[string]interface{}{"role": "user", "content": "read a.py"}},
		nil,
		srv.Client(),
		OpenAIChatRequestOptions{},
	)
	if err != nil {
		t.Fatalf("DoOpenAIRequestWithOptions: %v", err)
	}
	msg := resp.Choices[0].Message
	if msg.Content != "Reading it." || msg.ReasoningContent != "Need the file." || msg.ThoughtSignature != "c2ln" {
		t.Fatalf("unexpected recorded fixture message: %#v", msg)
	}
	if len(msg.ToolCalls) != 2 {
		t.Fatalf("expected 2 tool calls, got %#v", msg.ToolCalls)
	}
	if msg.ToolCalls[0].Function.Arguments != `{"path":"a.py"}` {
		t.Fatalf("step.start arguments must not pollute streamed deltas: %#v", msg.ToolCalls[0])
	}
	if msg.ToolCalls[1].Function.Arguments != `{"q":"x"}` {
		t.Fatalf("complete step.start arguments were lost: %#v", msg.ToolCalls[1])
	}
	if resp.Choices[0].FinishReason != "tool_calls" {
		t.Fatalf("finish reason = %q, want tool_calls", resp.Choices[0].FinishReason)
	}
	u := resp.Usage
	if u == nil || u.PromptTokens != 114 || u.CompletionTokens != 70 || u.CachedInputTokens != 10 || u.TotalTokens != 184 {
		t.Fatalf("unexpected recorded usage: %#v", u)
	}
}

func TestGoogleInteractionsInputImageBlock(t *testing.T) {
	cfg := googleInteractionsTestConfig("", "")
	body, err := BuildGoogleInteractionsRequestBody(cfg, []interface{}{
		map[string]interface{}{
			"role": "user",
			"content": []interface{}{
				map[string]interface{}{"type": "input_image", "image_url": "data:image/webp;base64,V0VC"},
			},
		},
	}, OpenAIChatRequestOptions{})
	if err != nil {
		t.Fatalf("BuildGoogleInteractionsRequestBody: %v", err)
	}
	steps := body["input"].([]interface{})
	parts := steps[0].(map[string]interface{})["content"].([]interface{})
	if len(parts) != 1 {
		t.Fatalf("expected one image part, got %#v", parts)
	}
	part := parts[0].(map[string]interface{})
	if part["type"] != "image" || part["mime_type"] != "image/webp" || part["data"] != "V0VC" {
		t.Fatalf("input_image was not converted: %#v", part)
	}
}

func TestGoogleInteractionsMemberOutputTokenCap(t *testing.T) {
	cfg := googleInteractionsTestConfig("", "")
	cfg.MemberOutputTokenCap = 4096
	body, err := BuildGoogleInteractionsRequestBody(cfg, []interface{}{
		map[string]interface{}{"role": "user", "content": "Hi"},
	}, OpenAIChatRequestOptions{})
	if err != nil {
		t.Fatalf("BuildGoogleInteractionsRequestBody: %v", err)
	}
	genCfg, _ := body["generation_config"].(map[string]interface{})
	if intFromAny(genCfg["max_output_tokens"]) != 4096 {
		t.Fatalf("member output cap was not applied: %#v", genCfg)
	}
}

func TestGoogleInteractionsMemberExtraBodyAndDropFields(t *testing.T) {
	build := func(cfg corelib.MaclawLLMConfig) map[string]interface{} {
		t.Helper()
		body, err := BuildGoogleInteractionsRequestBody(cfg, []interface{}{
			map[string]interface{}{"role": "system", "content": "Be concise"},
			map[string]interface{}{"role": "user", "content": "Hi"},
		}, OpenAIChatRequestOptions{})
		if err != nil {
			t.Fatalf("BuildGoogleInteractionsRequestBody: %v", err)
		}
		return body
	}

	// extra_body is merged after the generated body and drop_fields removes
	// names after the merge.
	cfg := googleInteractionsTestConfig("", "")
	cfg.MemberExtraBody = map[string]any{
		"service_tier":      "flex",
		"generation_config": map[string]any{"max_output_tokens": float64(100000)},
	}
	cfg.MemberDropFields = []string{"system_instruction"}
	body := build(cfg)
	if body["service_tier"] != "flex" {
		t.Fatalf("member extra_body was not merged: %#v", body)
	}
	if _, ok := body["system_instruction"]; ok {
		t.Fatalf("member drop_fields did not remove system_instruction: %#v", body)
	}
	genCfg, _ := body["generation_config"].(map[string]interface{})
	if intFromAny(genCfg["max_output_tokens"]) != 100000 {
		t.Fatalf("member extra_body did not replace generation_config: %#v", genCfg)
	}

	// The member output ceiling applies again after extra_body, which can
	// raise generation_config.max_output_tokens as a whole.
	cfg.MemberOutputTokenCap = 16384
	body = build(cfg)
	genCfg, _ = body["generation_config"].(map[string]interface{})
	if intFromAny(genCfg["max_output_tokens"]) != 16384 {
		t.Fatalf("member output cap was not applied after extra_body: %#v", genCfg)
	}

	// A downstream-priority member extra_body keeps the budget the caller set.
	cfg = googleInteractionsTestConfig("", "")
	cfg.MaxOutputTokens = 1000
	cfg.MemberExtraBodyPriority = "downstream"
	cfg.MemberExtraBody = map[string]any{
		"generation_config": map[string]any{"max_output_tokens": float64(100000)},
	}
	cfg.MemberOutputTokenCap = 16384
	body = build(cfg)
	genCfg, _ = body["generation_config"].(map[string]interface{})
	if intFromAny(genCfg["max_output_tokens"]) != 1000 {
		t.Fatalf("downstream-priority member replaced the caller budget: %#v", genCfg)
	}

	// A cap of 0 leaves the member-supplied budget untouched.
	cfg = googleInteractionsTestConfig("", "")
	cfg.MemberExtraBody = map[string]any{
		"generation_config": map[string]any{"max_output_tokens": float64(100000)},
	}
	body = build(cfg)
	genCfg, _ = body["generation_config"].(map[string]interface{})
	if intFromAny(genCfg["max_output_tokens"]) != 100000 {
		t.Fatalf("cap 0 must leave the member budget alone: %#v", genCfg)
	}
}

func TestGoogleInteractionsStreamJSONFallbackDeliversCallbacks(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		payload, _ := json.Marshal(map[string]interface{}{
			"id":     "json-stream",
			"status": "completed",
			"outputs": []interface{}{
				map[string]interface{}{"type": "thought", "signature": "s", "summary": []interface{}{map[string]interface{}{"type": "text", "text": "why"}}},
				map[string]interface{}{"type": "text", "text": "answer"},
			},
			"usage": map[string]interface{}{"total_input_tokens": 3, "total_output_tokens": 2, "total_tokens": 5},
		})
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	cfg := googleInteractionsTestConfig(srv.URL, "access-tok-json")
	var gotText, gotReason strings.Builder
	resp, err := DoOpenAIRequestStreamWithOptions(
		context.Background(),
		cfg,
		[]interface{}{map[string]interface{}{"role": "user", "content": "Hi"}},
		nil,
		srv.Client(),
		func(tok string) { gotText.WriteString(tok) },
		func(tok string) { gotReason.WriteString(tok) },
		OpenAIChatRequestOptions{},
	)
	if err != nil {
		t.Fatalf("DoOpenAIRequestStreamWithOptions: %v", err)
	}
	if gotText.String() != "answer" || gotReason.String() != "why" {
		t.Fatalf("JSON fallback must deliver callbacks: text=%q reason=%q", gotText.String(), gotReason.String())
	}
	if resp == nil || resp.Choices[0].Message.Content != "answer" || resp.Usage == nil || resp.Usage.PromptTokens != 3 || resp.Usage.CompletionTokens != 2 {
		t.Fatalf("unexpected JSON fallback response: %#v", resp)
	}
}

func TestGoogleInteractionsRequestSummaryCountsInputSteps(t *testing.T) {
	cfg := googleInteractionsTestConfig("https://generativelanguage.googleapis.com/v1beta", "access-tok-summary")
	_, body, err := BuildGoogleInteractionsRequestData(cfg, []interface{}{
		map[string]interface{}{"role": "system", "content": "be concise"},
		map[string]interface{}{"role": "user", "content": "hello"},
	}, OpenAIChatRequestOptions{})
	if err != nil {
		t.Fatalf("BuildGoogleInteractionsRequestData: %v", err)
	}
	summary := SummarizeOpenAIChatRequestBody(body)
	if !strings.Contains(summary, "messages=0") || !strings.Contains(summary, "input=1") {
		t.Fatalf("summary %q should count the interactions input step", summary)
	}
	if strings.Contains(summary, "hello") || strings.Contains(summary, "be concise") {
		t.Fatalf("summary leaked prompt content: %q", summary)
	}
}

func TestGoogleInteractionsSanitizesOrphanedToolCalls(t *testing.T) {
	cfg := googleInteractionsTestConfig("", "")
	msgs := []interface{}{
		map[string]interface{}{"role": "user", "content": "check models"},
		map[string]interface{}{
			"role": "assistant",
			"tool_calls": []map[string]interface{}{
				{
					"id":   "call_kept",
					"type": "function",
					"function": map[string]interface{}{
						"name":      "web_fetch",
						"arguments": `{"url":"https://example.com/b"}`,
					},
				},
			},
		},
		// Orphaned sibling tool result whose parent tool_call was stripped from assistant.
		map[string]interface{}{
			"role":         "tool",
			"tool_call_id": "call_dropped",
			"content":      "orphan result",
		},
		map[string]interface{}{
			"role":         "tool",
			"tool_call_id": "call_kept",
			"content":      "kept result",
		},
		map[string]interface{}{"role": "user", "content": "compare speeds"},
	}

	body, err := BuildGoogleInteractionsRequestBody(cfg, msgs, OpenAIChatRequestOptions{})
	if err != nil {
		t.Fatalf("BuildGoogleInteractionsRequestBody: %v", err)
	}
	steps, ok := body["input"].([]interface{})
	if !ok {
		t.Fatalf("input is not a slice: %#v", body["input"])
	}
	for i, raw := range steps {
		step, _ := raw.(map[string]interface{})
		stepType, _ := step["type"].(string)
		if stepType == "function_call" || stepType == "function_result" {
			t.Fatalf("step %d should not contain unpaired %s: %#v", i, stepType, steps)
		}
	}
	if len(steps) != 2 {
		t.Fatalf("expected 2 user_input steps after sanitizing orphaned tool group, got %d: %#v", len(steps), steps)
	}
}

func TestGoogleInteractionsDropsToolResultForSkippedNamelessCall(t *testing.T) {
	cfg := googleInteractionsTestConfig("", "")
	msgs := []interface{}{
		map[string]interface{}{"role": "user", "content": "hi"},
		map[string]interface{}{
			"role": "assistant",
			"tool_calls": []map[string]interface{}{
				{
					"id":   "call_nameless",
					"type": "function",
					"function": map[string]interface{}{
						"name":      "",
						"arguments": "{}",
					},
				},
			},
		},
		map[string]interface{}{
			"role":         "tool",
			"tool_call_id": "call_nameless",
			"content":      "result for skipped call",
		},
	}

	body, err := BuildGoogleInteractionsRequestBody(cfg, msgs, OpenAIChatRequestOptions{})
	if err != nil {
		t.Fatalf("BuildGoogleInteractionsRequestBody: %v", err)
	}
	steps := body["input"].([]interface{})
	if len(steps) != 1 {
		t.Fatalf("expected only user_input step when function_call had empty name, got %d: %#v", len(steps), steps)
	}
}

func TestGoogleInteractionsSSEResponseIDFromStartAndConflictRejection(t *testing.T) {
	t.Run("interaction.created supplies id omitted from interaction.completed", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeInteractionSSE(w,
				`{"event_type":"interaction.created","interaction":{"id":"int-created-1","status":"in_progress"}}`,
				`{"event_type":"step.start","index":0,"step":{"type":"model_output"}}`,
				`{"event_type":"step.delta","index":0,"delta":{"type":"text","text":"ok"}}`,
				`{"event_type":"step.stop","index":0}`,
				`{"event_type":"interaction.completed","interaction":{"status":"completed"}}`,
				`[DONE]`,
			)
		}))
		defer srv.Close()

		resp, err := DoGoogleInteractionsRequestStream(context.Background(), googleInteractionsTestConfig(srv.URL, "tok"), []interface{}{map[string]interface{}{"role": "user", "content": "hi"}}, srv.Client(), nil, nil, OpenAIChatRequestOptions{})
		if err != nil {
			t.Fatalf("DoGoogleInteractionsRequestStream: %v", err)
		}
		if resp.ResponseID != "int-created-1" {
			t.Fatalf("ResponseID = %q, want %q", resp.ResponseID, "int-created-1")
		}
	})

	t.Run("conflicting interaction ids in one stream fail closed", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeInteractionSSE(w,
				`{"event_type":"interaction.start","interaction":{"id":"int-a","status":"in_progress"}}`,
				`{"event_type":"interaction.completed","interaction":{"id":"int-b","status":"completed"}}`,
			)
		}))
		defer srv.Close()

		_, err := DoGoogleInteractionsRequestStream(context.Background(), googleInteractionsTestConfig(srv.URL, "tok"), []interface{}{map[string]interface{}{"role": "user", "content": "hi"}}, srv.Client(), nil, nil, OpenAIChatRequestOptions{})
		if err == nil || !strings.Contains(err.Error(), "response ID changed") {
			t.Fatalf("expected conflicting response ID error, got %v", err)
		}
	})
}

func TestGoogleInteractionsSSEResponseIDFallbacksForStatelessStoreFalse(t *testing.T) {
	t.Run("event_id fallback", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeInteractionSSE(w,
				`{"event_type":"step.start","index":0,"event_id":"evt-100","step":{"type":"model_output"}}`,
				`{"event_type":"step.delta","index":0,"event_id":"evt-101","delta":{"type":"text","text":"hi"}}`,
				`{"event_type":"interaction.completed","event_id":"evt-102","interaction":{"status":"completed"}}`,
			)
		}))
		defer srv.Close()

		resp, err := DoGoogleInteractionsRequestStream(context.Background(), googleInteractionsTestConfig(srv.URL, "tok"), []interface{}{map[string]interface{}{"role": "user", "content": "hi"}}, srv.Client(), nil, nil, OpenAIChatRequestOptions{})
		if err != nil {
			t.Fatalf("DoGoogleInteractionsRequestStream: %v", err)
		}
		if resp.ResponseID != "evt-102" {
			t.Fatalf("ResponseID = %q, want %q", resp.ResponseID, "evt-102")
		}
	})

	t.Run("SSE id header fallback", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "id: sse-frame-7\nevent: interaction.completed\ndata: {\"interaction\":{\"status\":\"completed\"}}\n\n")
		}))
		defer srv.Close()

		resp, err := DoGoogleInteractionsRequestStream(context.Background(), googleInteractionsTestConfig(srv.URL, "tok"), []interface{}{map[string]interface{}{"role": "user", "content": "hi"}}, srv.Client(), nil, nil, OpenAIChatRequestOptions{})
		if err != nil {
			t.Fatalf("DoGoogleInteractionsRequestStream: %v", err)
		}
		if resp.ResponseID != "sse-frame-7" {
			t.Fatalf("ResponseID = %q, want %q", resp.ResponseID, "sse-frame-7")
		}
	})

	t.Run("HTTP response header fallback", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Goog-Request-Id", "goog-req-999")
			writeInteractionSSE(w,
				`{"event_type":"interaction.completed","interaction":{"status":"completed"}}`,
			)
		}))
		defer srv.Close()

		resp, err := DoGoogleInteractionsRequestStream(context.Background(), googleInteractionsTestConfig(srv.URL, "tok"), []interface{}{map[string]interface{}{"role": "user", "content": "hi"}}, srv.Client(), nil, nil, OpenAIChatRequestOptions{})
		if err != nil {
			t.Fatalf("DoGoogleInteractionsRequestStream: %v", err)
		}
		if resp.ResponseID != "goog-req-999" {
			t.Fatalf("ResponseID = %q, want %q", resp.ResponseID, "goog-req-999")
		}
	})

	t.Run("provider-issued function_call step id fallback when store:false omits interaction id", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeInteractionSSE(w,
				`{"event_type":"step.start","index":0,"step":{"type":"function_call","id":"call_9215823997800088348","name":"edit_lines"}}`,
				`{"event_type":"step.delta","index":0,"delta":{"type":"arguments_delta","arguments":"{\"path\":\"Cargo.toml\"}"}}`,
				`{"event_type":"step.stop","index":0}`,
				`{"event_type":"interaction.completed","interaction":{"status":"requires_action"}}`,
			)
		}))
		defer srv.Close()

		resp, err := DoGoogleInteractionsRequestStream(context.Background(), googleInteractionsTestConfig(srv.URL, "tok"), []interface{}{map[string]interface{}{"role": "user", "content": "hi"}}, srv.Client(), nil, nil, OpenAIChatRequestOptions{})
		if err != nil {
			t.Fatalf("DoGoogleInteractionsRequestStream: %v", err)
		}
		if resp.ResponseID != "interactions-call:call_9215823997800088348" {
			t.Fatalf("ResponseID = %q, want %q", resp.ResponseID, "interactions-call:call_9215823997800088348")
		}
	})

	t.Run("synthetic call id never fabricates ResponseID", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeInteractionSSE(w,
				`{"event_type":"step.start","index":0,"step":{"type":"function_call","name":"edit_lines"}}`,
				`{"event_type":"step.delta","index":0,"delta":{"type":"arguments_delta","arguments":"{\"path\":\"Cargo.toml\"}"}}`,
				`{"event_type":"step.stop","index":0}`,
				`{"event_type":"interaction.completed","interaction":{"status":"requires_action"}}`,
			)
		}))
		defer srv.Close()

		resp, err := DoGoogleInteractionsRequestStream(context.Background(), googleInteractionsTestConfig(srv.URL, "tok"), []interface{}{map[string]interface{}{"role": "user", "content": "hi"}}, srv.Client(), nil, nil, OpenAIChatRequestOptions{})
		if err != nil {
			t.Fatalf("DoGoogleInteractionsRequestStream: %v", err)
		}
		if resp.ResponseID != "" {
			t.Fatalf("ResponseID = %q, want empty when provider sent no correlation id", resp.ResponseID)
		}
		if len(resp.Choices[0].Message.ToolCalls) != 1 || resp.Choices[0].Message.ToolCalls[0].ID != "call_1" {
			t.Fatalf("unexpected synthetic tool call: %#v", resp.Choices[0].Message.ToolCalls)
		}
	})

	t.Run("skipped nameless function_call id does not become ResponseID", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeInteractionSSE(w,
				`{"event_type":"step.start","index":0,"step":{"type":"function_call","id":"call_discarded","name":""}}`,
				`{"event_type":"step.stop","index":0}`,
				`{"event_type":"interaction.completed","interaction":{"status":"completed"}}`,
			)
		}))
		defer srv.Close()

		resp, err := DoGoogleInteractionsRequestStream(context.Background(), googleInteractionsTestConfig(srv.URL, "tok"), []interface{}{map[string]interface{}{"role": "user", "content": "hi"}}, srv.Client(), nil, nil, OpenAIChatRequestOptions{})
		if err != nil {
			t.Fatalf("DoGoogleInteractionsRequestStream: %v", err)
		}
		if resp.ResponseID != "" {
			t.Fatalf("ResponseID = %q, want empty when only skipped nameless call had an id", resp.ResponseID)
		}
	})

	t.Run("non-request-id trace and upload headers are ignored", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
			w.Header().Set("X-Cloud-Trace-Context", "105445aa7843bc8bf206b12000100000/1;o=1")
			w.Header().Set("X-Guploader-Uploadid", "upload-123")
			writeInteractionSSE(w,
				`{"event_type":"interaction.completed","interaction":{"status":"completed"}}`,
			)
		}))
		defer srv.Close()

		resp, err := DoGoogleInteractionsRequestStream(context.Background(), googleInteractionsTestConfig(srv.URL, "tok"), []interface{}{map[string]interface{}{"role": "user", "content": "hi"}}, srv.Client(), nil, nil, OpenAIChatRequestOptions{})
		if err != nil {
			t.Fatalf("DoGoogleInteractionsRequestStream: %v", err)
		}
		if resp.ResponseID != "" {
			t.Fatalf("ResponseID = %q, want empty for non-correlation headers", resp.ResponseID)
		}
	})

	t.Run("JSON envelope preserves outer event_id and rejects conflicting outer/inner ids", func(t *testing.T) {
		parsed, source, err := parseGoogleInteractionsJSON([]byte(`{"event_id":"evt-outer-1","interaction":{"status":"completed","outputs":[{"type":"text","text":"ok"}]}}`), nil)
		if err != nil {
			t.Fatalf("parseGoogleInteractionsJSON: %v", err)
		}
		if parsed.ResponseID != "evt-outer-1" || source != "event" {
			t.Fatalf("got id=%q source=%q, want evt-outer-1/event", parsed.ResponseID, source)
		}

		_, _, err = parseGoogleInteractionsJSON([]byte(`{"id":"int-outer","interaction":{"id":"int-inner","status":"completed"}}`), nil)
		if err == nil || !strings.Contains(err.Error(), "response ID changed") {
			t.Fatalf("expected conflicting response ID error, got %v", err)
		}
	})
}
