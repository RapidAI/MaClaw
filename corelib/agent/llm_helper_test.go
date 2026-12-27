package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/intent"
	"github.com/RapidAI/CodeClaw/corelib/llm"
)

func TestDoSimpleLLMRequest_OpenAISSEFallback(t *testing.T) {
	sseBody := strings.Join([]string{
		"data: {\"choices\":[{\"delta\":{\"content\":\"Hello\"}}]}",
		"data: {\"choices\":[{\"delta\":{\"content\":\" world\"}}]}",
		"data: [DONE]",
		"",
	}, "\n")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(sseBody))
	}))
	defer srv.Close()

	cfg := corelib.MaclawLLMConfig{URL: srv.URL, Model: "test-model"}
	resp, err := DoSimpleLLMRequest(cfg, []interface{}{
		map[string]interface{}{"role": "user", "content": "hi"},
	}, srv.Client(), 2*time.Second)
	if err != nil {
		t.Fatalf("DoSimpleLLMRequest returned error: %v", err)
	}
	if got := resp.Content; got != "Hello world" {
		t.Fatalf("content = %q, want %q", got, "Hello world")
	}
}

func TestDoSimpleLLMRequest_NormalizesCodeGenAutoModel(t *testing.T) {
	var gotModel string
	client := &http.Client{Transport: agentRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		var body map[string]interface{}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("Decode: %v", err)
		}
		gotModel, _ = body["model"].(string)
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)),
			Request:    r,
		}, nil
	})}

	cfg := corelib.MaclawLLMConfig{URL: "https://codegen.qianxin-inc.cn/api/v1", Model: "auto"}
	resp, err := DoSimpleLLMRequest(cfg, []interface{}{
		map[string]interface{}{"role": "user", "content": "hi"},
	}, client, 2*time.Second)
	if err != nil {
		t.Fatalf("DoSimpleLLMRequest returned error: %v", err)
	}
	if resp.Content != "ok" {
		t.Fatalf("content = %q, want ok", resp.Content)
	}
	if gotModel != corelib.CodeGenDefaultModelID {
		t.Fatalf("model = %q, want %q", gotModel, corelib.CodeGenDefaultModelID)
	}
}

type agentRoundTripFunc func(*http.Request) (*http.Response, error)

func (f agentRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestDoSimpleLLMRequest_OpenAIReasoningFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"","reasoning_content":"hidden answer"},"finish_reason":"stop"}]}`))
	}))
	defer srv.Close()

	cfg := corelib.MaclawLLMConfig{URL: srv.URL, Model: "test-model"}
	resp, err := DoSimpleLLMRequest(cfg, []interface{}{
		map[string]interface{}{"role": "user", "content": "hi"},
	}, srv.Client(), 2*time.Second)
	if err != nil {
		t.Fatalf("DoSimpleLLMRequest returned error: %v", err)
	}
	if got := resp.Content; got != "hidden answer" {
		t.Fatalf("content = %q, want %q", got, "hidden answer")
	}
}

func TestDoSimpleLLMRequest_UsesResponsesWireAPI(t *testing.T) {
	var gotPath string
	var gotBody map[string]interface{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Fatalf("Decode request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"resp_test","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"responses ok"}]}]}`))
	}))
	defer srv.Close()

	cfg := corelib.MaclawLLMConfig{URL: srv.URL + "/v1", Model: "test-model", WireAPI: "responses"}
	resp, err := DoSimpleLLMRequest(cfg, []interface{}{
		map[string]interface{}{"role": "user", "content": "hi"},
	}, srv.Client(), 2*time.Second)
	if err != nil {
		t.Fatalf("DoSimpleLLMRequest returned error: %v", err)
	}
	if resp.Content != "responses ok" {
		t.Fatalf("content = %q, want responses ok", resp.Content)
	}
	if gotPath != "/v1/responses" {
		t.Fatalf("path = %q, want /v1/responses", gotPath)
	}
	if _, ok := gotBody["input"]; !ok {
		t.Fatalf("request body missing Responses input: %#v", gotBody)
	}
	if _, ok := gotBody["messages"]; ok {
		t.Fatalf("request body leaked chat messages: %#v", gotBody)
	}
}

func TestDoSimpleLLMRequestContextWithOptionsSendsStrictIntentContract(t *testing.T) {
	for _, tc := range []struct {
		name    string
		wireAPI string
	}{
		{name: "chat"},
		{name: "responses", wireAPI: "responses"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gotBody map[string]interface{}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
					t.Fatalf("decode request: %v", err)
				}
				w.Header().Set("Content-Type", "application/json")
				if tc.wireAPI == "responses" {
					_, _ = w.Write([]byte(`{"id":"resp_test","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"{\"top\":[{\"skill\":\"live_data\",\"score\":0.9,\"workflow_type\":\"\"}]}"}]}]}`))
					return
				}
				_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"{\"top\":[{\"skill\":\"live_data\",\"score\":0.9,\"workflow_type\":\"\"}]"},"finish_reason":"stop"}]}`))
			}))
			defer srv.Close()

			cfg := corelib.MaclawLLMConfig{URL: srv.URL + "/v1", Model: "test-model", WireAPI: tc.wireAPI}
			response, err := DoSimpleLLMRequestContextWithOptions(context.Background(), cfg, []interface{}{map[string]interface{}{"role": "user", "content": "classify"}}, srv.Client(), 2*time.Second, SimpleLLMRequestOptions{
				ResponseFormat:         intent.TreeResponseFormat(),
				PreserveResponseFormat: true,
			})
			if err != nil || response.Content == "" {
				t.Fatalf("response=%#v err=%v", response, err)
			}
			if stream, _ := gotBody["stream"].(bool); stream {
				t.Fatal("structured intent request must be a single JSON body")
			}
			if tc.wireAPI == "responses" {
				text, _ := gotBody["text"].(map[string]interface{})
				format, _ := text["format"].(map[string]interface{})
				if format["type"] != "json_schema" || format["strict"] != true {
					t.Fatalf("Responses text.format = %#v, want strict JSON schema", format)
				}
				return
			}
			format, _ := gotBody["response_format"].(map[string]interface{})
			if format["type"] != "json_schema" {
				t.Fatalf("Chat response_format = %#v, want JSON schema", format)
			}
		})
	}
}

func TestDoSimpleLLMRequestContextWithOptionsAnthropicUsesToolChoice(t *testing.T) {
	var gotBody map[string]interface{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"msg_test","type":"message","role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"intent_tree_candidates","input":{"top":[{"skill":"live_data","score":0.9,"workflow_type":""}]}}],"stop_reason":"tool_use"}`))
	}))
	defer srv.Close()

	cfg := corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "claude-test", Protocol: "anthropic"}
	response, err := DoSimpleLLMRequestContextWithOptions(context.Background(), cfg, []interface{}{map[string]interface{}{"role": "user", "content": "classify"}}, srv.Client(), 2*time.Second, SimpleLLMRequestOptions{
		ResponseFormat:         intent.TreeResponseFormat(),
		PreserveResponseFormat: true,
	})
	if err != nil || response == nil || !strings.Contains(response.Content, `"live_data"`) {
		t.Fatalf("response=%#v err=%v", response, err)
	}
	tc, _ := gotBody["tool_choice"].(map[string]interface{})
	if tc["type"] != "tool" || tc["name"] != "intent_tree_candidates" {
		t.Fatalf("Anthropic tool_choice = %#v, want forced tool intent_tree_candidates", tc)
	}
	tools, _ := gotBody["tools"].([]interface{})
	if len(tools) != 1 {
		t.Fatalf("Anthropic tools len = %d, want 1", len(tools))
	}

	// When thinking is explicitly enabled, Anthropic rejects forced tool_choice
	// (type:"tool"); downgrade to tool_choice:"auto" while keeping the schema tool.
	thinkingCfg := corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "claude-test", Protocol: "anthropic", ThinkingMode: "enabled"}
	gotBody = nil
	if _, err := DoSimpleLLMRequestContextWithOptions(context.Background(), thinkingCfg, []interface{}{map[string]interface{}{"role": "user", "content": "classify"}}, srv.Client(), 2*time.Second, SimpleLLMRequestOptions{
		ResponseFormat:         intent.TreeResponseFormat(),
		PreserveResponseFormat: true,
	}); err != nil {
		t.Fatalf("thinking anthropic structured call failed: %v", err)
	}
	tc, _ = gotBody["tool_choice"].(map[string]interface{})
	if tc["type"] != "auto" {
		t.Fatalf("Anthropic thinking tool_choice = %#v, want auto", tc)
	}
}

func TestDoSimpleLLMRequestContextWithOptionsRejectsUnsupportedStructuredProtocol(t *testing.T) {
	called := false
	client := &http.Client{Transport: agentRoundTripFunc(func(*http.Request) (*http.Response, error) {
		called = true
		return nil, errors.New("request must not be sent")
	})}
	_, err := DoSimpleLLMRequestContextWithOptions(context.Background(), corelib.MaclawLLMConfig{URL: "https://example.invalid", Model: "claude-test", Protocol: "anthropic"}, nil, client, time.Second, SimpleLLMRequestOptions{
		ResponseFormat:         map[string]interface{}{"type": "json_object"},
		PreserveResponseFormat: true,
	})
	if err == nil || !strings.Contains(err.Error(), "unsupported for Anthropic") {
		t.Fatalf("error = %v, want explicit structured-output capability failure", err)
	}
	if called {
		t.Fatal("Anthropic request was sent after structured-output capability failure")
	}
}

func TestDoSimpleLLMRequestContextWithOptionsAnthropicDoesNotLeakTruncatedThinking(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"msg_trunc","type":"message","role":"assistant","content":[{"type":"thinking","thinking":"Let me think carefully about this user message..."}],"stop_reason":"max_tokens"}`))
	}))
	defer srv.Close()

	cfg := corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "DeepSeek-Flash", Protocol: "anthropic"}
	_, err := DoSimpleLLMRequestContextWithOptions(context.Background(), cfg, []interface{}{map[string]interface{}{"role": "user", "content": "classify"}}, srv.Client(), 2*time.Second, SimpleLLMRequestOptions{})
	if err == nil {
		t.Fatal("expected error when max_tokens truncated response inside thinking block with empty text")
	}
}

func TestDoSimpleLLMRequest_RetriesUntilSuccess(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		current := attempts.Add(1)
		if current < 3 {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(fmt.Sprintf("temporary failure %d", current)))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"recovered"},"finish_reason":"stop"}]}`))
	}))
	defer srv.Close()

	cfg := corelib.MaclawLLMConfig{URL: srv.URL, Model: "test-model"}
	resp, err := DoSimpleLLMRequest(cfg, []interface{}{
		map[string]interface{}{"role": "user", "content": "hi"},
	}, srv.Client(), 2*time.Second)
	if err != nil {
		t.Fatalf("DoSimpleLLMRequest returned error: %v", err)
	}
	if resp.Content != "recovered" {
		t.Fatalf("content = %q, want %q", resp.Content, "recovered")
	}
	if got := attempts.Load(); got != 3 {
		t.Fatalf("attempts = %d, want 3", got)
	}
}

func TestDoSimpleLLMRequest_HTTPErrorIncludesStatus(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("gateway failed"))
	}))
	defer srv.Close()

	cfg := corelib.MaclawLLMConfig{URL: srv.URL, Model: "test-model"}
	_, err := DoSimpleLLMRequest(cfg, []interface{}{
		map[string]interface{}{"role": "user", "content": "hi"},
	}, srv.Client(), 10*time.Second)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !errors.Is(err, err) {
		// keep staticcheck happy; actual assertion is string-based below
	}
	if !strings.Contains(err.Error(), "HTTP 502") {
		t.Fatalf("error = %q, want HTTP 502 included", err.Error())
	}
	if !strings.Contains(err.Error(), "after 5 attempts") {
		t.Fatalf("error = %q, want retry count included", err.Error())
	}
	if got := attempts.Load(); got != 5 {
		t.Fatalf("attempts = %d, want 5", got)
	}
}

func TestDoSimpleLLMRequest_HTTPErrorDoesNotExposeBodyOrPrompt(t *testing.T) {
	const responseSecret = "Browser: SECRET_RESPONSE_BODY"
	const promptSecret = "SECRET_REQUEST_PROMPT"
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(responseSecret))
	}))
	defer srv.Close()

	cfg := corelib.MaclawLLMConfig{URL: srv.URL, Model: "test-model"}
	_, err := DoSimpleLLMRequest(cfg, []interface{}{
		map[string]interface{}{"role": "user", "content": promptSecret},
	}, srv.Client(), 5*time.Second)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	errText := err.Error()
	if strings.Contains(errText, responseSecret) || strings.Contains(errText, promptSecret) || strings.Contains(errText, "llm_context_") {
		t.Fatalf("error leaked sensitive data or dump path: %q", errText)
	}
	if !strings.Contains(errText, "request body not dumped") {
		t.Fatalf("error = %q, want request body not dumped marker", errText)
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("attempts = %d, want 1", got)
	}
}

func TestDoSimpleLLMRequest_DoesNotRetryClientErrors(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte("invalid api key"))
	}))
	defer srv.Close()

	cfg := corelib.MaclawLLMConfig{URL: srv.URL, Model: "test-model"}
	_, err := DoSimpleLLMRequest(cfg, []interface{}{
		map[string]interface{}{"role": "user", "content": "hi"},
	}, srv.Client(), 2*time.Second)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if strings.Contains(err.Error(), "after 5 attempts") {
		t.Fatalf("error = %q, should not include retry count for non-retryable error", err.Error())
	}
	if !strings.Contains(err.Error(), "HTTP 401") {
		t.Fatalf("error = %q, want HTTP 401 included", err.Error())
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("attempts = %d, want 1", got)
	}
}

func TestDoSimpleLLMRequest_StopsWaitingWhenTimeoutExpires(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("gateway failed"))
	}))
	defer srv.Close()

	cfg := corelib.MaclawLLMConfig{URL: srv.URL, Model: "test-model"}
	start := time.Now()
	_, err := DoSimpleLLMRequest(cfg, []interface{}{
		map[string]interface{}{"role": "user", "content": "hi"},
	}, srv.Client(), 50*time.Millisecond)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), context.DeadlineExceeded.Error()) {
		t.Fatalf("error = %q, want context deadline exceeded", err.Error())
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("attempts = %d, want 1", got)
	}
	if elapsed := time.Since(start); elapsed > 180*time.Millisecond {
		t.Fatalf("elapsed = %s, want backoff wait to stop promptly", elapsed)
	}
}

func TestApplyRefreshedLLMAuth(t *testing.T) {
	dst := corelib.MaclawLLMConfig{Key: "old", AuthType: "oauth", Model: "grok-4.6"}
	got := applyRefreshedLLMAuth(dst, corelib.MaclawLLMConfig{Key: "new", AuthType: "oauth"})
	if got.Key != "new" || got.Model != "grok-4.6" {
		t.Fatalf("got %+v", got)
	}
	got = applyRefreshedLLMAuth(dst, corelib.MaclawLLMConfig{})
	if got.Key != "old" {
		t.Fatalf("empty refresh must keep key, got %q", got.Key)
	}
}

func TestShouldRetrySimpleLLMError_SkipsTerminalHubDenials(t *testing.T) {
	period := &llm.HTTPStatusError{
		StatusCode: http.StatusTooManyRequests,
		Body:       []byte(`{"code":"LLM_SERVICE_PERIOD_LIMITED","message":"current period credit limit is exhausted"}`),
	}
	if shouldRetrySimpleLLMError(period) {
		t.Fatal("period limit must not be retried")
	}
	canceled := &llm.HTTPStatusError{
		StatusCode: http.StatusRequestTimeout,
		Body:       []byte(`{"code":"LLM_ENDPOINT_USER_RATE_LIMIT_WAIT_CANCELED","message":"request canceled while waiting in Hub user rate-limit queue"}`),
	}
	if shouldRetrySimpleLLMError(canceled) {
		t.Fatal("canceled rate-limit wait must not be retried")
	}
	pressure := &llm.HTTPStatusError{
		StatusCode: http.StatusTooManyRequests,
		Body:       []byte(`{"code":"LLM_ENDPOINT_USER_RATE_LIMITED","message":"please retry shortly"}`),
	}
	if !shouldRetrySimpleLLMError(pressure) {
		t.Fatal("hub queue-timeout 429 should still be retried")
	}
	if shouldRetrySimpleLLMError(fmt.Errorf("gateway: %w", period)) {
		t.Fatal("wrapped period limit must not be retried")
	}
	if shouldRetrySimpleLLMError(newLLMHTTPError(http.StatusRequestTimeout, "LLM_ENDPOINT_USER_RATE_LIMIT_WAIT_CANCELED")) {
		t.Fatal("canceled wait carried on llmHTTPError must not be retried")
	}
	if shouldRetrySimpleLLMError(errors.New("Hub 服务周期限流：当前周期额度已用尽")) {
		t.Fatal("user-facing period-limit text must not be retried")
	}
	// A client that still speaks the older brand-named wording must keep the
	// same no-retry decision.
	if shouldRetrySimpleLLMError(errors.New("MaClaw 官方周期限流：当前周期额度已用尽")) {
		t.Fatal("legacy brand-named period-limit text must not be retried")
	}
}

func TestShouldRetrySimpleLLMError_ForbiddenBackoff(t *testing.T) {
	// Hub gateway pre-dispatch authorization glitch: in an HA deployment this
	// is usually a transient authorization-sync gap, so it must get the same
	// exponential backoff as 5xx instead of killing the whole round.
	transient := &llm.HTTPStatusError{
		StatusCode: http.StatusForbidden,
		Body:       []byte(`{"error":"authorization denied: no active authorization for hub=h tenant=t group=g"}`),
	}
	if !shouldRetrySimpleLLMError(transient) {
		t.Fatal("transient gateway 403 should be retried with backoff")
	}
	if !shouldRetrySimpleLLMError(&llm.HTTPStatusError{StatusCode: http.StatusForbidden}) {
		t.Fatal("body-free 403 should be retried with backoff")
	}
	if !shouldRetrySimpleLLMError(fmt.Errorf("stream: %w", transient)) {
		t.Fatal("wrapped transient 403 should be retried with backoff")
	}
	for _, body := range []string{
		`{"error":{"type":"content_policy_violation","message":"blocked by content policy"}}`,
		`{"error":{"type":"RegionError","message":"model is not supported in your region"}}`,
		`{"code":"LLM_MODEL_FORBIDDEN","message":"no active model service entitlement"}`,
	} {
		if shouldRetrySimpleLLMError(&llm.HTTPStatusError{StatusCode: http.StatusForbidden, Body: []byte(body)}) {
			t.Fatalf("permanent 403 body must not be retried: %s", body)
		}
	}
}

func TestShouldRetrySimpleLLMError_UpstreamStreamIdle(t *testing.T) {
	stalled := &llm.UpstreamModelError{Message: "upstream stream idle timeout after 2m0s"}
	if !shouldRetrySimpleLLMError(stalled) {
		t.Fatal("an upstream stream idle stall should wait on the outer backoff")
	}
	if !gatewayRejectedLLMFailure(nil, stalled) {
		t.Fatal("a coding host must retry an empty upstream idle stall")
	}
	rejected := &llm.UpstreamModelError{Message: "content policy violation"}
	if shouldRetrySimpleLLMError(rejected) || gatewayRejectedLLMFailure(nil, rejected) {
		t.Fatal("a named model rejection must not be retried")
	}
}

func TestShouldRetrySimpleLLMError_UnexpectedEOF(t *testing.T) {
	dropped := fmt.Errorf("[https://codegen.qianxin-inc.cn/api/v1/chat/completions] SSE stream read: %w", io.ErrUnexpectedEOF)
	if !shouldRetrySimpleLLMError(dropped) {
		t.Fatal("a dropped SSE frame should wait on the outer backoff")
	}
	if shouldRetrySimpleLLMError(errors.New("SSE stream read: unexpected EOF")) {
		t.Fatal("the same words without io.ErrUnexpectedEOF are not a dropped stream")
	}
	if shouldRetrySimpleLLMError(io.EOF) {
		t.Fatal("a clean EOF is not a dropped stream")
	}
	if shouldRetrySimpleLLMError(errors.New("unexpected end of JSON input")) {
		t.Fatal("a JSON parse error stays on the immediate fallback path")
	}
}

func TestShouldRetrySimpleLLMError_ResponsesStreamFailure(t *testing.T) {
	overloaded := errors.New("Responses API stream failed: provider overloaded (code=overloaded)")
	if !shouldRetrySimpleLLMError(overloaded) {
		t.Fatal("an in-stream overloaded error should wait on the outer backoff")
	}
	if !gatewayRejectedLLMFailure(nil, overloaded) {
		t.Fatal("a coding host must retry an in-stream error that delivered no payload")
	}
	if gatewayRejectedLLMFailure(&llm.Response{Choices: []llm.Choice{{Message: llm.Message{Content: "partial answer"}}}}, overloaded) {
		t.Fatal("visible assistant text must not be resent")
	}
	leftover := errors.New("Responses API stream failed: payload_len=115")
	if !shouldRetrySimpleLLMError(leftover) || !gatewayRejectedLLMFailure(nil, leftover) {
		t.Fatal("an unparsed in-stream error is still a temporary upstream failure")
	}
	blocked := errors.New("Responses API stream failed: blocked by content filter (code=content_filter)")
	if shouldRetrySimpleLLMError(blocked) || gatewayRejectedLLMFailure(nil, blocked) {
		t.Fatal("a content filter must not be retried")
	}
	quotedClose := errors.New("Responses API stream failed: blocked by content filter (code=content_filter) WebSocket unexpected close (code=1011)")
	if shouldRetrySimpleLLMError(quotedClose) || gatewayRejectedLLMFailure(nil, quotedClose) {
		t.Fatal("a permanent frame that quotes a close code must not be retried")
	}
}

func TestShouldRetrySimpleLLMError_TransientWebSocketClose(t *testing.T) {
	for _, code := range []string{"1011", "1012", "1013"} {
		err := errors.New("WebSocket unexpected close (code=" + code + "): websocket: close " + code)
		if !shouldRetrySimpleLLMError(err) || !gatewayRejectedLLMFailure(nil, err) {
			t.Fatalf("close %s should reach the outer backoff", code)
		}
	}
	policy := errors.New("WebSocket unexpected close (code=1008): websocket: close 1008 (policy violation)")
	if shouldRetrySimpleLLMError(policy) || gatewayRejectedLLMFailure(nil, policy) {
		t.Fatal("a policy close must not be retried")
	}
	abnormal := errors.New("WebSocket unexpected close (code=1006): websocket: close 1006")
	if shouldRetrySimpleLLMError(abnormal) || gatewayRejectedLLMFailure(nil, abnormal) {
		t.Fatal("an abnormal close is not a server retry")
	}
	answered := &llm.Response{Choices: []llm.Choice{{Message: llm.Message{Content: "partial answer"}}}}
	server := errors.New("WebSocket unexpected close (code=1011): websocket: close 1011")
	if gatewayRejectedLLMFailure(answered, server) {
		t.Fatal("assistant text must not be resent after a server close")
	}
}

// headerTimeoutError mirrors the transport's response-header timeout: a
// net.Error whose Timeout reports true and that carries no model payload.
type headerTimeoutError struct{}

func (headerTimeoutError) Error() string   { return "timeout awaiting response headers" }
func (headerTimeoutError) Timeout() bool   { return true }
func (headerTimeoutError) Temporary() bool { return true }

func TestGatewayRejectedLLMFailure_TransportTimeout(t *testing.T) {
	timedOut := fmt.Errorf("[https://api.example.test/v1/chat/completions] %w", headerTimeoutError{})
	if !shouldRetrySimpleLLMError(timedOut) {
		t.Fatal("a transport timeout should be retryable")
	}
	if !gatewayRejectedLLMFailure(nil, timedOut) {
		t.Fatal("a coding host must retry a pre-header transport timeout that delivered no payload")
	}
	if gatewayRejectedLLMFailure(&llm.Response{}, timedOut) {
		t.Fatal("a partial response must not be retried even when the error is a timeout")
	}
	if !gatewayRejectedLLMFailure(nil, context.DeadlineExceeded) {
		t.Fatal("a route deadline with no payload should reach the outer backoff")
	}
	// A non-timeout network error is still ambiguous for coding hosts: the
	// request may have been written and reset mid-flight.
	reset := &net.DNSError{Err: "connection reset by peer", IsTimeout: false}
	if gatewayRejectedLLMFailure(nil, reset) {
		t.Fatal("a non-timeout transport error is not a definitive rejection")
	}
}

func TestShouldRetrySimpleLLMError_OAuthTokenValidation(t *testing.T) {
	oauthErr := &llm.HTTPStatusError{
		StatusCode: http.StatusForbidden,
		Body:       []byte(`{"error":{"message":"The OAuth2 access token could not be validated."}}`),
	}
	if !shouldRetrySimpleLLMError(oauthErr) {
		t.Fatal("OAuth token-validation 403 should be retried")
	}
	if shouldRetrySimpleLLMError(&llm.HTTPStatusError{
		StatusCode: http.StatusForbidden,
		Body:       []byte(`{"code":"LLM_MODEL_FORBIDDEN","message":"no active model service entitlement"}`),
	}) {
		t.Fatal("generic model-forbidden 403 should not be retried")
	}
	if shouldRetrySimpleLLMError(errors.New("OpenAI 认证失败 (HTTP 401)")) {
		t.Fatal("generic 401 should not be retried")
	}
}

func TestDoSimpleLLMRequest_RetriesOAuthTokenValidation403(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		current := attempts.Add(1)
		if current < 3 {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"message":"The OAuth2 access token could not be validated."}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"recovered"},"finish_reason":"stop"}]}`))
	}))
	defer srv.Close()

	cfg := corelib.MaclawLLMConfig{URL: srv.URL, Model: "test-model"}
	resp, err := DoSimpleLLMRequest(cfg, []interface{}{
		map[string]interface{}{"role": "user", "content": "hi"},
	}, srv.Client(), 10*time.Second)
	if err != nil {
		t.Fatalf("DoSimpleLLMRequest returned error: %v", err)
	}
	if resp.Content != "recovered" {
		t.Fatalf("content = %q, want recovered", resp.Content)
	}
	if got := attempts.Load(); got != 3 {
		t.Fatalf("attempts = %d, want 3", got)
	}
}

func TestLLMContinuationKeepsRecoverableFailures(t *testing.T) {
	now := time.Date(2026, 10, 13, 5, 45, 0, 0, time.UTC)
	period := &llm.HTTPStatusError{
		StatusCode: http.StatusTooManyRequests,
		Body:       []byte(`{"code":"LLM_SERVICE_PERIOD_LIMITED","message":"current period credit limit is exhausted","retry_after_seconds":90}`),
	}
	var budget llmContinuationBudget
	wait, kind := budget.next(period, now)
	if kind != llmContinuePeriod || wait != 90*time.Second+periodLimitWaitSlack {
		t.Fatalf("period wait=%s kind=%d", wait, kind)
	}
	noClock := &llm.HTTPStatusError{
		StatusCode: http.StatusTooManyRequests,
		Body:       []byte(`{"code":"LLM_SERVICE_PERIOD_LIMITED","message":"current period credit limit is exhausted"}`),
	}
	if _, kind := budget.next(noClock, now); kind != llmContinueStop {
		t.Fatalf("period limit without a clock kind=%d, want stop", kind)
	}
	canceled := &llm.HTTPStatusError{
		StatusCode: http.StatusRequestTimeout,
		Body:       []byte(`{"code":"LLM_ENDPOINT_USER_RATE_LIMIT_WAIT_CANCELED","message":"request canceled while waiting in Hub user rate-limit queue"}`),
	}
	if _, kind := budget.next(canceled, now); kind != llmContinueStop {
		t.Fatalf("canceled wait kind=%d, want stop", kind)
	}
	exhausted := &llm.HTTPStatusError{
		StatusCode: http.StatusPaymentRequired,
		Body:       []byte(`{"code":"LLM_SERVICE_CREDITS_EXHAUSTED","message":"selected model grant credits are exhausted"}`),
	}
	if _, kind := budget.next(exhausted, now); kind != llmContinueStop {
		t.Fatalf("spent credits kind=%d, want stop", kind)
	}
	busy := &llm.HTTPStatusError{StatusCode: http.StatusBadGateway, Body: []byte("unavailable")}
	for i := 0; i < maxLLMRetries; i++ {
		_, kind := budget.next(busy, now)
		if kind != llmContinueFast {
			t.Fatalf("fast retry %d kind=%d", i+1, kind)
		}
	}
	if _, kind := budget.next(busy, now); kind != llmContinueKeepGoing {
		t.Fatalf("outage after the fast budget kind=%d, want keep going", kind)
	}
}

func TestLLMContinuationFastOnlyStopsAfterExponentialBudget(t *testing.T) {
	now := time.Date(2026, 10, 13, 5, 45, 0, 0, time.UTC)
	busy := &llm.HTTPStatusError{StatusCode: http.StatusBadGateway, Body: []byte("unavailable")}
	budget := llmContinuationBudget{fastOnly: true}
	var lastWait time.Duration
	for i := 0; i < maxLLMRetries; i++ {
		wait, kind := budget.next(busy, now)
		if kind != llmContinueFast {
			t.Fatalf("fast retry %d kind=%d", i+1, kind)
		}
		if wait < lastWait {
			t.Fatalf("backoff %s shrank after %s", wait, lastWait)
		}
		lastWait = wait
	}
	if _, kind := budget.next(busy, now); kind != llmContinueStop {
		t.Fatalf("outage after the exponential budget kind=%d, want stop", kind)
	}
}

func TestLLMContinuationWindowStopsTheEpisode(t *testing.T) {
	now := time.Date(2026, 10, 13, 5, 45, 0, 0, time.UTC)
	busy := &llm.HTTPStatusError{StatusCode: http.StatusBadGateway, Body: []byte("unavailable")}
	budget := llmContinuationBudget{window: 5 * time.Minute}
	// The first failure arms the window; it does not stop the episode.
	if _, kind := budget.next(busy, now); kind != llmContinueFast {
		t.Fatalf("first failure kind=%d, want a fast retry inside the window", kind)
	}
	// Spend the fast budget inside the window, then run keep-going up to its edge.
	for i := 1; i < maxLLMRetries; i++ {
		if _, kind := budget.next(busy, now.Add(time.Duration(i)*time.Second)); kind != llmContinueFast {
			t.Fatalf("fast retry %d kind=%d", i+1, kind)
		}
	}
	for elapsed := 2 * time.Minute; elapsed < 5*time.Minute; elapsed += 32 * time.Second {
		if _, kind := budget.next(busy, now.Add(elapsed)); kind != llmContinueKeepGoing {
			t.Fatalf("keep-going at %s kind=%d, want keep going inside the window", elapsed, kind)
		}
	}
	if _, kind := budget.next(busy, now.Add(5*time.Minute)); kind != llmContinueStop {
		t.Fatalf("failure at the window edge kind=%d, want stop", kind)
	}
	// A window that has not elapsed yet keeps the ordinary phases.
	fresh := llmContinuationBudget{window: time.Hour}
	for i := 0; i < maxLLMRetries; i++ {
		if _, kind := fresh.next(busy, now); kind != llmContinueFast {
			t.Fatalf("fresh budget fast retry %d kind=%d", i+1, kind)
		}
	}
	if _, kind := fresh.next(busy, now); kind != llmContinueKeepGoing {
		t.Fatalf("fresh budget keep-going kind=%d", kind)
	}
}
