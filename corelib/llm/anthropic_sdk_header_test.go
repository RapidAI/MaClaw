package llm

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/llmpool"
)

type anthropicSDKHeaderRoundTripFunc func(*http.Request) (*http.Response, error)

func (fn anthropicSDKHeaderRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func TestAnthropicSDKDoesNotSendCodeGenHeaderForGLM(t *testing.T) {
	client := &http.Client{Transport: anthropicSDKHeaderRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if got := req.Header.Get(corelib.CodeGenClientNameHeader); got != "" {
			t.Fatalf("non-CodeGen %s = %q, want empty", corelib.CodeGenClientNameHeader, got)
		}
		return anthropicSDKHeaderErrorResponse(req), nil
	})}

	_, err := DoAnthropicRequest(context.Background(), corelib.MaclawLLMConfig{
		URL:       "https://open.bigmodel.cn/api/anthropic",
		Model:     "glm-5.1",
		Protocol:  "anthropic",
		AgentType: "claude code 2.0",
	}, []interface{}{map[string]interface{}{"role": "user", "content": "hi"}}, nil, client)
	if err == nil {
		t.Fatal("DoAnthropicRequest() error = nil, want upstream error")
	}
}

func TestAnthropicSDKSendsCodeGenHeaderForCodeGen(t *testing.T) {
	client := &http.Client{Transport: anthropicSDKHeaderRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if got := req.Header.Get(corelib.CodeGenClientNameHeader); got != corelib.CodeGenClientName {
			t.Fatalf("%s = %q, want %q", corelib.CodeGenClientNameHeader, got, corelib.CodeGenClientName)
		}
		return anthropicSDKHeaderErrorResponse(req), nil
	})}

	_, err := DoAnthropicRequest(context.Background(), corelib.MaclawLLMConfig{
		URL:       "https://codegen.qianxin-inc.cn/api/anthropic",
		Model:     "claude-test",
		Protocol:  "anthropic",
		AgentType: "openclaw",
	}, []interface{}{map[string]interface{}{"role": "user", "content": "hi"}}, nil, client)
	if err == nil {
		t.Fatal("DoAnthropicRequest() error = nil, want upstream error")
	}
}

func TestAnthropicSDKSendsHubWorkloadHints(t *testing.T) {
	client := &http.Client{Transport: anthropicSDKHeaderRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if got := req.Header.Get("X-MaClaw-Task-Type"); got != "fast" {
			t.Fatalf("task type = %q", got)
		}
		if got := req.Header.Get("X-MaClaw-Workflow-Type"); got != "coding" {
			t.Fatalf("workflow type = %q", got)
		}
		if got := req.Header.Get("X-MaClaw-Phase-Kind"); got != "execution" {
			t.Fatalf("phase kind = %q", got)
		}
		if got := req.Header.Get("X-MaClaw-Workload-Class"); got != "" {
			t.Fatalf("desktop must not invent P0 class, got %q", got)
		}
		if got := req.Header.Get(llmpool.ServiceGroupIDHeader); got != "system-free" {
			t.Fatalf("service group = %q", got)
		}
		return anthropicSDKHeaderErrorResponse(req), nil
	})}

	cfg := corelib.MaclawLLMConfig{
		URL:            "https://hub.example.com/api/llm/v1",
		Model:          "auto",
		Protocol:       "anthropic",
		ServiceGroupID: "system-free",
	}.WithHubWorkloadHints("fast", "coding", "execution")
	_, err := DoAnthropicRequest(context.Background(), cfg,
		[]interface{}{map[string]interface{}{"role": "user", "content": "hi"}}, nil, client)
	if err == nil {
		t.Fatal("DoAnthropicRequest() error = nil, want upstream error")
	}
}

func TestAnthropicSDKDoesNotSendHintsToThirdParty(t *testing.T) {
	client := &http.Client{Transport: anthropicSDKHeaderRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if got := req.Header.Get("X-MaClaw-Task-Type"); got != "" {
			t.Fatalf("third-party sent task hint %q", got)
		}
		if got := req.Header.Get(llmpool.ServiceGroupIDHeader); got != "" {
			t.Fatalf("third-party sent service group %q", got)
		}
		return anthropicSDKHeaderErrorResponse(req), nil
	})}

	cfg := corelib.MaclawLLMConfig{
		URL:            "https://api.anthropic.com",
		Model:          "claude-sonnet-4",
		Protocol:       "anthropic",
		TaskTypeHint:   "fast",
		ServiceGroupID: "system-free",
	}
	_, err := DoAnthropicRequest(context.Background(), cfg,
		[]interface{}{map[string]interface{}{"role": "user", "content": "hi"}}, nil, client)
	if err == nil {
		t.Fatal("DoAnthropicRequest() error = nil, want upstream error")
	}
}

func TestAnthropicSDKOptionsOmitsRequestTimeoutWhenContextHasDeadline(t *testing.T) {
	cfg := corelib.MaclawLLMConfig{URL: "https://api.anthropic.com", TimeoutSec: 600}
	withDeadline, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	open := anthropicSDKOptions(context.Background(), cfg, http.DefaultClient)
	bound := anthropicSDKOptions(withDeadline, cfg, http.DefaultClient)
	if len(bound) >= len(open) {
		t.Fatalf("deadline context should omit SDK request timeout, open=%d bound=%d", len(open), len(bound))
	}
}

func TestAnthropicSDKOptionsOmitsRequestTimeoutOnLiveStream(t *testing.T) {
	cfg := corelib.MaclawLLMConfig{URL: "https://api.anthropic.com", TimeoutSec: 600}
	parent, cancel := context.WithTimeout(context.Background(), time.Hour)
	defer cancel()
	deadline, ok := parent.Deadline()
	if !ok {
		t.Fatal("parent missing deadline")
	}
	parent = WithOwnedRouteDeadline(parent, deadline)
	reqCtx, stop, markHeaders, _ := streamingRequestContext(parent)
	defer stop()
	if !markHeaders() {
		t.Fatal("headers did not own the body")
	}
	if _, hasDeadline := reqCtx.Deadline(); hasDeadline {
		t.Fatal("live stream context still has a deadline")
	}
	open := anthropicSDKOptions(context.Background(), cfg, http.DefaultClient)
	live := anthropicSDKOptions(reqCtx, cfg, http.DefaultClient)
	if len(live) >= len(open) {
		t.Fatalf("live stream should omit SDK request timeout, open=%d live=%d", len(open), len(live))
	}
}

func TestAnthropicSDKStreamOptionsOmitRequestTimeout(t *testing.T) {
	cfg := corelib.MaclawLLMConfig{URL: "https://api.anthropic.com", TimeoutSec: 600}
	open := anthropicSDKOptions(context.Background(), cfg, http.DefaultClient)
	stream := anthropicSDKStreamOptions(context.Background(), cfg, http.DefaultClient)
	if len(open) != len(stream)+1 {
		t.Fatalf("stream options should omit exactly the SDK request timeout, open=%d stream=%d", len(open), len(stream))
	}
}

func TestAnthropicStreamRouteContextBoundsHeaderWaitOnlyWithoutCallerDeadline(t *testing.T) {
	cfg := corelib.MaclawLLMConfig{URL: "https://api.anthropic.com", TimeoutSec: 600}
	routeCtx, cancel := anthropicStreamRouteContext(context.Background(), cfg)
	defer cancel()
	deadline, ok := routeCtx.Deadline()
	if !ok {
		t.Fatal("background stream should get a route deadline for the header wait")
	}
	owned, ok := OwnedRouteDeadline(routeCtx)
	if !ok || !owned.Equal(deadline) {
		t.Fatalf("owned route deadline = %v, %v; want %v", owned, ok, deadline)
	}
	reqCtx, stop, markHeaders, _ := streamingRequestContext(routeCtx)
	defer stop()
	if !markHeaders() {
		t.Fatal("headers did not own the body")
	}
	if got, has := reqCtx.Deadline(); has {
		t.Fatalf("live stream context still bounded by %v", got)
	}

	// A caller-supplied deadline keeps its existing meaning and is not
	// converted into a route deadline.
	hostCtx, hostCancel := context.WithTimeout(context.Background(), time.Minute)
	defer hostCancel()
	gotCtx, gotCancel := anthropicStreamRouteContext(hostCtx, cfg)
	defer gotCancel()
	if gotCtx != hostCtx {
		t.Fatal("caller deadline context should pass through unchanged")
	}
	if _, owned := OwnedRouteDeadline(gotCtx); owned {
		t.Fatal("caller deadline must not become an owned route deadline")
	}
}

func TestAnthropicSDKOmitsBearerHeaderForAWSBedrock(t *testing.T) {
	client := &http.Client{Transport: anthropicSDKHeaderRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if got := req.Header.Get("x-api-key"); got != "bedrock-key" {
			t.Fatalf("x-api-key = %q, want bedrock-key", got)
		}
		if got := req.Header.Get("Authorization"); got != "" {
			t.Fatalf("Bedrock must not receive Authorization alongside x-api-key, got %q", got)
		}
		if got := req.Header.Get("anthropic-version"); got != "2023-06-01" {
			t.Fatalf("anthropic-version = %q, want 2023-06-01", got)
		}
		if req.URL.Path != "/anthropic/v1/messages" {
			t.Fatalf("path = %q, want /anthropic/v1/messages", req.URL.Path)
		}
		return anthropicSDKHeaderErrorResponse(req), nil
	})}

	_, err := DoAnthropicRequest(context.Background(), corelib.MaclawLLMConfig{
		URL:      "https://bedrock-runtime.ap-southeast-1.amazonaws.com/anthropic",
		Key:      "bedrock-key",
		Model:    "arn:aws:bedrock:ap-southeast-1:039324592030:application-inference-profile/wjs2wtx12x9m",
		Protocol: "anthropic",
	}, []interface{}{map[string]interface{}{"role": "user", "content": "say ok"}}, nil, client)
	if err == nil {
		t.Fatal("DoAnthropicRequest() error = nil, want upstream error")
	}
}

func TestAnthropicSDKKeepsBothAuthHeadersForNonBedrock(t *testing.T) {
	client := &http.Client{Transport: anthropicSDKHeaderRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if got := req.Header.Get("x-api-key"); got != "gateway-key" {
			t.Fatalf("x-api-key = %q, want gateway-key", got)
		}
		if got := req.Header.Get("Authorization"); got != "Bearer gateway-key" {
			t.Fatalf("Authorization = %q, want Bearer gateway-key", got)
		}
		return anthropicSDKHeaderErrorResponse(req), nil
	})}

	_, err := DoAnthropicRequest(context.Background(), corelib.MaclawLLMConfig{
		URL:      "https://open.bigmodel.cn/api/anthropic",
		Key:      "gateway-key",
		Model:    "glm-5.1",
		Protocol: "anthropic",
	}, []interface{}{map[string]interface{}{"role": "user", "content": "hi"}}, nil, client)
	if err == nil {
		t.Fatal("DoAnthropicRequest() error = nil, want upstream error")
	}
}

func TestAnthropicStreamNon200BodyUsesLivenessIdleTimeout(t *testing.T) {
	body := newStallReadCloser(`{"type":"error","error":{"type":"overloaded_error"`)
	marked := false
	transport := streamBodyDeadlineTransport{
		base: anthropicSDKHeaderRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusInternalServerError,
				Header:     make(http.Header),
				Body:       body,
				Request:    req,
			}, nil
		}),
		markHeaders: func() bool {
			marked = true
			return true
		},
		limits: TieredStreamTimeouts{FirstByte: time.Second, Idle: 30 * time.Millisecond},
	}
	req, err := http.NewRequest(http.MethodPost, "https://api.anthropic.com/v1/messages", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip: %v", err)
	}
	defer resp.Body.Close()
	if marked {
		t.Fatal("non-200 error body must not claim headers for a live stream")
	}
	if _, err := io.ReadAll(resp.Body); err == nil || !IsTieredStreamTimeoutError(err) {
		t.Fatalf("err=%v, want tiered timeout on a stalled non-200 body", err)
	} else {
		if got := ClassifyLLMError(err); got != LLMErrorStreamIdle {
			t.Fatalf("class=%q, want stream_idle (err=%v)", got, err)
		}
		if !strings.Contains(err.Error(), "llm_timeout") {
			t.Fatalf("err text missing llm_timeout: %v", err)
		}
	}
}

func anthropicSDKHeaderErrorResponse(req *http.Request) *http.Response {
	return &http.Response{
		StatusCode: http.StatusBadRequest,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(bytes.NewBufferString(`{"type":"error","error":{"type":"invalid_request_error","message":"bad request"}}`)),
		Request:    req,
	}
}
