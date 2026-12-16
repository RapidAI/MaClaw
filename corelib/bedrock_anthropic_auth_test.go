package corelib

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestIsAWSBedrockAnthropicURL(t *testing.T) {
	tests := []struct {
		name string
		url  string
		want bool
	}{
		{"runtime anthropic base", "https://bedrock-runtime.ap-southeast-1.amazonaws.com/anthropic", true},
		{"runtime messages", "https://bedrock-runtime.us-east-1.amazonaws.com/anthropic/v1/messages", true},
		{"runtime china region", "https://bedrock-runtime.cn-north-1.amazonaws.com.cn/anthropic", true},
		{"runtime fips", "https://bedrock-runtime-fips.us-gov-west-1.amazonaws.com/anthropic", true},
		{"mantle", "https://bedrock-mantle.us-east-1.api.aws/anthropic/v1/messages", true},
		{"official anthropic", "https://api.anthropic.com", false},
		{"gateway anthropic path", "https://open.bigmodel.cn/api/anthropic", false},
		{"lookalike host", "https://bedrock-runtime.evil.example/anthropic", false},
		{"lookalike suffix", "https://bedrock-runtime.ap-southeast-1.amazonaws.com.evil.example/anthropic", false},
		{"empty", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsAWSBedrockAnthropicURL(tt.url); got != tt.want {
				t.Fatalf("IsAWSBedrockAnthropicURL(%q) = %v, want %v", tt.url, got, tt.want)
			}
		})
	}
}

func TestSetAnthropicAuthHeadersSkipsBearerForAWSBedrock(t *testing.T) {
	req, err := http.NewRequest(http.MethodPost, "https://bedrock-runtime.ap-southeast-1.amazonaws.com/anthropic/v1/messages", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer stale-key")
	SetAnthropicAuthHeaders(req, "bedrock-key")
	if got := req.Header.Get("x-api-key"); got != "bedrock-key" {
		t.Fatalf("x-api-key = %q, want bedrock-key", got)
	}
	if got := req.Header.Get("Authorization"); got != "" {
		t.Fatalf("Authorization = %q, want empty for Bedrock", got)
	}
}

func TestSetAnthropicAuthHeadersKeepsBothForOtherGateways(t *testing.T) {
	req, err := http.NewRequest(http.MethodPost, "https://open.bigmodel.cn/api/anthropic/v1/messages", nil)
	if err != nil {
		t.Fatal(err)
	}
	SetAnthropicAuthHeaders(req, "gateway-key")
	if got := req.Header.Get("x-api-key"); got != "gateway-key" {
		t.Fatalf("x-api-key = %q, want gateway-key", got)
	}
	if got := req.Header.Get("Authorization"); got != "Bearer gateway-key" {
		t.Fatalf("Authorization = %q, want Bearer gateway-key", got)
	}
}

type bedrockCaptureRoundTrip func(*http.Request) (*http.Response, error)

func (fn bedrockCaptureRoundTrip) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func TestForwardAnthropicMessageWithSDKOmitsBearerForAWSBedrock(t *testing.T) {
	var gotAPIKey, gotAuth, gotPath string
	client := &http.Client{Transport: bedrockCaptureRoundTrip(func(req *http.Request) (*http.Response, error) {
		gotAPIKey = req.Header.Get("x-api-key")
		gotAuth = req.Header.Get("Authorization")
		gotPath = req.URL.Path
		return &http.Response{
			StatusCode: http.StatusBadRequest,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"type":"error","error":{"type":"invalid_request_error","message":"bad"}}`)),
			Request:    req,
		}, nil
	})}

	_, status, err := forwardAnthropicMessageWithSDK(context.Background(), MaclawLLMConfig{
		URL:      "https://bedrock-runtime.ap-southeast-1.amazonaws.com/anthropic",
		Key:      "bedrock-key",
		Model:    "arn:aws:bedrock:ap-southeast-1:039324592030:application-inference-profile/wjs2wtx12x9m",
		Protocol: "anthropic",
	}, map[string]interface{}{
		"model":      "arn:aws:bedrock:ap-southeast-1:039324592030:application-inference-profile/wjs2wtx12x9m",
		"max_tokens": 64,
		"messages":   []interface{}{map[string]interface{}{"role": "user", "content": "say ok"}},
	}, client)
	if status != http.StatusBadRequest || err == nil {
		t.Fatalf("status=%d err=%v, want 400", status, err)
	}
	if gotPath != "/anthropic/v1/messages" {
		t.Fatalf("path = %q, want /anthropic/v1/messages", gotPath)
	}
	if gotAPIKey != "bedrock-key" {
		t.Fatalf("x-api-key = %q, want bedrock-key", gotAPIKey)
	}
	if gotAuth != "" {
		t.Fatalf("Authorization = %q, want empty for Bedrock", gotAuth)
	}
}
