package llm

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestClassifyLLMErrorText(t *testing.T) {
	cases := []struct {
		text string
		want LLMErrorClass
	}{
		{"HTTP 401 unauthorized", LLMErrorAuth},
		{"HTTP 403 Forbidden: model_forbidden", LLMErrorPermission},
		{"insufficient quota for this month", LLMErrorQuota},
		{"HTTP 429 rate limit exceeded", LLMErrorRateLimit},
		{"HTTP 503 service unavailable", LLMErrorServerBusy},
		{"504 Gateway Timeout", LLMErrorServerBusy},
		{"status code 429: slow down", LLMErrorRateLimit},
		{"read tcp: connection reset by peer", LLMErrorNetwork},
		{"sse idle timeout after 4m", LLMErrorStreamIdle},
		{"timeout awaiting response headers", LLMErrorStreamTimeout},
		{"context canceled", LLMErrorCancelled},
		{"something odd", LLMErrorUnknown},
	}
	for _, tc := range cases {
		if got := ClassifyLLMErrorText(tc.text); got != tc.want {
			t.Errorf("ClassifyLLMErrorText(%q) = %q, want %q", tc.text, got, tc.want)
		}
	}
	if got := ClassifyLLMError(fmt.Errorf("wrapped: %w", context.Canceled)); got != LLMErrorCancelled {
		t.Fatalf("context.Canceled class = %q", got)
	}
	if got := ClassifyLLMError(fmt.Errorf("wrapped: %w", context.DeadlineExceeded)); got != LLMErrorStreamTimeout {
		t.Fatalf("context.DeadlineExceeded class = %q", got)
	}
	if got := ClassifyLLMError(&idleTimeoutError{cause: context.DeadlineExceeded}); got != LLMErrorStreamIdle {
		t.Fatalf("idle timeout wrapping DeadlineExceeded class = %q", got)
	}
	statusCases := []struct {
		code int
		want LLMErrorClass
	}{
		{401, LLMErrorAuth},
		{402, LLMErrorQuota},
		{403, LLMErrorPermission},
		{429, LLMErrorRateLimit},
		{500, LLMErrorServerBusy},
		{504, LLMErrorServerBusy},
	}
	for _, tc := range statusCases {
		if got := ClassifyLLMError(&HTTPStatusError{StatusCode: tc.code}); got != tc.want {
			t.Errorf("ClassifyLLMError(status %d) = %q, want %q", tc.code, got, tc.want)
		}
	}
}

func TestLLMErrorRetryPolicy(t *testing.T) {
	if LLMErrorAttemptLimit(LLMErrorAuth) != 1 || LLMErrorAttemptLimit(LLMErrorPermission) != 1 ||
		LLMErrorAttemptLimit(LLMErrorQuota) != 1 || LLMErrorAttemptLimit(LLMErrorCancelled) != 1 {
		t.Fatalf("non-retryable classes must allow one attempt")
	}
	if got := LLMErrorAttemptLimit(LLMErrorRateLimit); got != 3 {
		t.Fatalf("rate limit attempts = %d, want 3", got)
	}
	if got := LLMErrorAttemptLimit(LLMErrorNetwork); got != 2 {
		t.Fatalf("network attempts = %d, want 2", got)
	}
	if LLMErrorBackoff(LLMErrorRateLimit, 1) != time.Second || LLMErrorBackoff(LLMErrorRateLimit, 2) != 4*time.Second {
		t.Fatalf("rate limit backoff sequence changed")
	}
}
