package llm

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

func TestOpenAISDKStreamForwardsReasoningAliases(t *testing.T) {
	for _, field := range []string{"reasoning", "thinking"} {
		t.Run(field, func(t *testing.T) {
			var reasoning string
			client := &http.Client{Transport: openAISDKHeaderRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				if !strings.Contains(req.URL.Path, "/chat/completions") {
					t.Fatalf("request path = %q", req.URL.Path)
				}
				body := `data: {"choices":[{"delta":{"` + field + `":"Plan first."}}]}` + "\n" +
					`data: {"choices":[{"delta":{"content":"Done."},"finish_reason":"stop"}]}` + "\n" +
					"data: [DONE]\n"
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
					Body:       io.NopCloser(strings.NewReader(body)),
					Request:    req,
				}, nil
			})}

			response, err := DoOpenAIRequestStreamWithReasoning(
				context.Background(),
				corelib.MaclawLLMConfig{URL: "https://api.openai.com/v1", Model: "agnes", Protocol: "openai"},
				[]interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
				nil,
				client,
				nil,
				func(delta string) { reasoning += delta },
			)
			if err != nil {
				t.Fatalf("DoOpenAIRequestStreamWithReasoning: %v", err)
			}
			if got, want := response.Choices[0].Message.ReasoningContent, "Plan first."; got != want {
				t.Fatalf("response reasoning = %q, want %q", got, want)
			}
			if got, want := reasoning, "Plan first."; got != want {
				t.Fatalf("reasoning callback = %q, want %q", got, want)
			}
		})
	}
}

func TestOpenAISDKDoesNotSendCodeGenHeaderForDeepSeek(t *testing.T) {
	client := &http.Client{Transport: openAISDKHeaderRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if got := req.Header.Get(corelib.CodeGenClientNameHeader); got != "" {
			t.Fatalf("non-CodeGen %s = %q, want empty", corelib.CodeGenClientNameHeader, got)
		}
		return openAISDKHeaderResponse(req), nil
	})}

	resp, err := DoOpenAIRequest(context.Background(), corelib.MaclawLLMConfig{
		URL:       "https://api.deepseek.com/v1",
		Model:     "deepseek-v4-flash",
		Protocol:  "openai",
		AgentType: "opencode",
	}, []interface{}{map[string]interface{}{"role": "user", "content": "hi"}}, nil, client)
	if err != nil {
		t.Fatalf("DoOpenAIRequest() error = %v", err)
	}
	if resp == nil || len(resp.Choices) != 1 {
		t.Fatalf("response = %#v", resp)
	}
}

func TestOpenAISDKSendsCodeGenHeaderForCodeGen(t *testing.T) {
	client := &http.Client{Transport: openAISDKHeaderRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if got := req.Header.Get("User-Agent"); got != corelib.CodeGenClientName {
			t.Fatalf("User-Agent = %q, want %q", got, corelib.CodeGenClientName)
		}
		if got := req.Header.Get(corelib.CodeGenClientNameHeader); got != corelib.CodeGenClientName {
			t.Fatalf("%s = %q, want %q", corelib.CodeGenClientNameHeader, got, corelib.CodeGenClientName)
		}
		return openAISDKHeaderResponse(req), nil
	})}

	resp, err := DoOpenAIRequest(context.Background(), corelib.MaclawLLMConfig{
		URL:       "https://codegen.qianxin-inc.cn/api/v1",
		Model:     "auto",
		Protocol:  "openai",
		AgentType: "openclaw",
	}, []interface{}{map[string]interface{}{"role": "user", "content": "hi"}}, nil, client)
	if err != nil {
		t.Fatalf("DoOpenAIRequest() error = %v", err)
	}
	if resp == nil || len(resp.Choices) != 1 {
		t.Fatalf("response = %#v", resp)
	}
}

func TestOpenAISDKSendsOpenCodeSessionHeader(t *testing.T) {
	client := &http.Client{Transport: openAISDKHeaderRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if got := req.Header.Get("User-Agent"); got != "opencode/"+corelib.OpenCodeClientVersion {
			t.Fatalf("User-Agent = %q", got)
		}
		if got := req.Header.Get(corelib.OpenCodeSessionHeader); got != corelib.OpenCodeDescendingSessionID("conv-42") {
			t.Fatalf("%s = %q, want the official session for conv-42", corelib.OpenCodeSessionHeader, got)
		}
		if got := req.Header.Get("x-opencode-client"); got != "cli" {
			t.Fatalf("x-opencode-client = %q", got)
		}
		session := req.Header.Get(corelib.OpenCodeSessionHeader)
		if got := req.Header.Get(corelib.OpenCodeSessionIDHeader); got != session {
			t.Fatalf("x-opencode-session-id = %q, want %q", got, session)
		}
		if got := req.Header.Get(corelib.OpenCodeRequestHeader); got != corelib.OpenCodeClientRequestID(session, "request") {
			t.Fatalf("x-opencode-request = %q", got)
		}
		if got := req.Header.Get("x-opencode-project"); got != "global" {
			t.Fatalf("x-opencode-project = %q", got)
		}
		return openAISDKHeaderResponse(req), nil
	})}

	resp, err := DoOpenAIRequest(context.Background(), corelib.MaclawLLMConfig{
		URL:       "https://opencode.ai/zen/go/v1",
		Model:     "glm-5.3-flash",
		Protocol:  "openai",
		AgentType: "opencode",
		SessionID: "conv-42",
	}, []interface{}{map[string]interface{}{"role": "user", "content": "hi"}}, nil, client)
	if err != nil {
		t.Fatalf("DoOpenAIRequest() error = %v", err)
	}
	if resp == nil || len(resp.Choices) != 1 {
		t.Fatalf("response = %#v", resp)
	}
}

func TestOpenAISDKOmitsOpenCodeSessionHeaderForOtherHosts(t *testing.T) {
	client := &http.Client{Transport: openAISDKHeaderRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if got := req.Header.Get(corelib.OpenCodeSessionHeader); got != "" {
			t.Fatalf("non-OpenCode %s = %q, want empty", corelib.OpenCodeSessionHeader, got)
		}
		return openAISDKHeaderResponse(req), nil
	})}

	resp, err := DoOpenAIRequest(context.Background(), corelib.MaclawLLMConfig{
		URL:       "https://api.deepseek.com/v1",
		Model:     "deepseek-v4-flash",
		Protocol:  "openai",
		AgentType: "opencode",
		SessionID: "conv-42",
	}, []interface{}{map[string]interface{}{"role": "user", "content": "hi"}}, nil, client)
	if err != nil {
		t.Fatalf("DoOpenAIRequest() error = %v", err)
	}
	if resp == nil || len(resp.Choices) != 1 {
		t.Fatalf("response = %#v", resp)
	}
}

func TestOpenAISDKSendsXAIOAuthHeader(t *testing.T) {
	client := &http.Client{Transport: openAISDKHeaderRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if got := req.Header.Get("X-XAI-Token-Auth"); got != "xai-grok-cli" {
			t.Fatalf("X-XAI-Token-Auth = %q, want xai-grok-cli", got)
		}
		return openAISDKHeaderResponse(req), nil
	})}

	resp, err := DoOpenAIRequest(context.Background(), corelib.MaclawLLMConfig{
		URL: "https://api.x.ai/v1", Key: "oauth-token", Model: "grok-4.5",
		Protocol: "openai", ProviderName: "xAI-Grok", AuthType: "oauth",
	}, []interface{}{map[string]interface{}{"role": "user", "content": "hi"}}, nil, client)
	if err != nil {
		t.Fatalf("DoOpenAIRequest() error = %v", err)
	}
	if resp == nil || len(resp.Choices) != 1 {
		t.Fatalf("response = %#v", resp)
	}
}

func TestOpenAISDKAdaptsDevEcoCodeNonStreamRequest(t *testing.T) {
	var seenPath string
	var seenAuth, seenLang, seenChatID string
	client := &http.Client{Transport: openAISDKHeaderRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		seenPath = req.URL.Path
		seenAuth = req.Header.Get("Authorization")
		seenLang = req.Header.Get("lang")
		seenChatID = req.Header.Get("Chat-Id")
		return openAISDKHeaderResponse(req), nil
	})}

	resp, err := DoOpenAIRequest(context.Background(), corelib.MaclawLLMConfig{
		URL:          "https://cn.devecostudio.huawei.com/sse/codeGenie/maas/v2",
		Key:          "test-access-token",
		Model:        "glm-5",
		Protocol:     "openai",
		ProviderName: "DevEco Code",
		AuthType:     "oauth",
	}, []interface{}{map[string]interface{}{"role": "user", "content": "hi"}}, nil, client)
	if err != nil {
		t.Fatalf("DoOpenAIRequest() error = %v", err)
	}
	if resp == nil || len(resp.Choices) != 1 {
		t.Fatalf("response = %#v", resp)
	}
	if want := "/sse/codeGenie/maas/v2/no-stream/chat/completions"; !strings.HasSuffix(seenPath, want) {
		t.Fatalf("path = %q, want suffix %q", seenPath, want)
	}
	if seenAuth != "Bearer test-access-token" {
		t.Fatalf("Authorization = %q, want bearer token", seenAuth)
	}
	if seenLang != "en" {
		t.Fatalf("lang = %q, want en", seenLang)
	}
	if len(seenChatID) != 32 || strings.Trim(seenChatID, "0123456789abcdef") != "" {
		t.Fatalf("Chat-Id = %q, want 32 lowercase hex chars", seenChatID)
	}
}

type openAISDKHeaderRoundTripFunc func(*http.Request) (*http.Response, error)

func (fn openAISDKHeaderRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func openAISDKHeaderResponse(req *http.Request) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(bytes.NewBufferString(`{"id":"chatcmpl-test","object":"chat.completion","model":"test-model","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)),
		Request:    req,
	}
}
