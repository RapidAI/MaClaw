package llm

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"
)

// LLMErrorClass is the failure category used by the model-call retry policy.
type LLMErrorClass string

const (
	LLMErrorAuth          LLMErrorClass = "auth"
	LLMErrorQuota         LLMErrorClass = "quota"
	LLMErrorPermission    LLMErrorClass = "permission"
	LLMErrorRateLimit     LLMErrorClass = "rate_limit"
	LLMErrorServerBusy    LLMErrorClass = "server_busy"
	LLMErrorNetwork       LLMErrorClass = "network"
	LLMErrorStreamIdle    LLMErrorClass = "stream_idle"
	LLMErrorStreamTimeout LLMErrorClass = "stream_timeout"
	LLMErrorCancelled     LLMErrorClass = "cancelled"
	LLMErrorUnknown       LLMErrorClass = "unknown"
)

// ClassifyLLMError classifies a provider call error. Text classification is
// used because providers differ in error shapes; context errors are checked
// first so a user stop is never retried as a transient failure.
func ClassifyLLMError(err error) LLMErrorClass {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.Canceled) {
		return LLMErrorCancelled
	}
	if class, ok := TieredTimeoutClass(err); ok {
		return class
	}
	// An idle-reader abort wraps the read error, which can itself be
	// context.DeadlineExceeded. The typed idle marker wins so a stalled
	// stream is not relabelled as a generic timeout.
	if IsSSEIdleTimeoutError(err) {
		return LLMErrorStreamIdle
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return LLMErrorStreamTimeout
	}
	var httpErr *HTTPStatusError
	if errors.As(err, &httpErr) && httpErr != nil {
		switch {
		case httpErr.StatusCode == http.StatusUnauthorized:
			return LLMErrorAuth
		case httpErr.StatusCode == http.StatusPaymentRequired:
			return LLMErrorQuota
		case httpErr.StatusCode == http.StatusForbidden:
			return LLMErrorPermission
		case httpErr.StatusCode == http.StatusTooManyRequests:
			return LLMErrorRateLimit
		case httpErr.StatusCode == http.StatusRequestTimeout:
			return LLMErrorStreamTimeout
		case httpErr.StatusCode >= 500:
			return LLMErrorServerBusy
		}
	}
	return ClassifyLLMErrorText(err.Error())
}

// ClassifyLLMErrorText classifies a provider error message.
func ClassifyLLMErrorText(text string) LLMErrorClass {
	lower := strings.ToLower(strings.TrimSpace(text))
	if lower == "" {
		return LLMErrorUnknown
	}
	if strings.Contains(lower, "context canceled") || strings.Contains(lower, "context cancelled") ||
		strings.Contains(lower, "cancelled by user") || strings.Contains(lower, "canceled by user") ||
		strings.Contains(lower, "request cancelled") || strings.Contains(lower, "request canceled") {
		return LLMErrorCancelled
	}
	if strings.Contains(lower, "sse idle timeout") || strings.Contains(lower, "stream idle") ||
		strings.Contains(lower, "idle timeout") {
		return LLMErrorStreamIdle
	}
	if IsTieredTimeoutText(lower) {
		return LLMErrorStreamTimeout
	}
	if strings.Contains(lower, "http 401") || strings.Contains(lower, "status code 401") || strings.Contains(lower, "unauthorized") ||
		strings.Contains(lower, "invalid api key") || strings.Contains(lower, "invalid_api_key") ||
		strings.Contains(lower, "authentication failed") || strings.Contains(lower, "incorrect api key") {
		return LLMErrorAuth
	}
	if strings.Contains(lower, "http 402") || strings.Contains(lower, "status code 402") || strings.Contains(lower, "insufficient balance") ||
		strings.Contains(lower, "insufficient quota") || strings.Contains(lower, "quota exceeded") ||
		strings.Contains(lower, "quota_exceeded") || strings.Contains(lower, "billing") ||
		strings.Contains(lower, "payment required") || strings.Contains(lower, "credits exhausted") ||
		strings.Contains(lower, "exceeded your current quota") {
		return LLMErrorQuota
	}
	if strings.Contains(lower, "http 403") || strings.Contains(lower, "status code 403") || strings.Contains(lower, "forbidden") ||
		strings.Contains(lower, "permission denied") || strings.Contains(lower, "model_forbidden") ||
		strings.Contains(lower, "entitlement") {
		return LLMErrorPermission
	}
	if strings.Contains(lower, "http 429") || strings.Contains(lower, "status code 429") || strings.Contains(lower, "rate limit") ||
		strings.Contains(lower, "rate_limited") || strings.Contains(lower, "too many requests") ||
		strings.Contains(lower, "user request rate exceeded") {
		return LLMErrorRateLimit
	}
	if strings.Contains(lower, "http 500") || strings.Contains(lower, "http 502") ||
		strings.Contains(lower, "http 503") || strings.Contains(lower, "http 504") ||
		strings.Contains(lower, "status code 500") || strings.Contains(lower, "status code 502") ||
		strings.Contains(lower, "status code 503") || strings.Contains(lower, "status code 504") ||
		strings.Contains(lower, "internal server error") || strings.Contains(lower, "bad gateway") ||
		strings.Contains(lower, "gateway timeout") || strings.Contains(lower, "service unavailable") ||
		strings.Contains(lower, "overloaded") || strings.Contains(lower, "server busy") ||
		strings.Contains(lower, "temporarily unavailable") {
		return LLMErrorServerBusy
	}
	if strings.Contains(lower, "connection reset") || strings.Contains(lower, "connection refused") ||
		strings.Contains(lower, "unexpected eof") || strings.Contains(lower, "broken pipe") ||
		strings.Contains(lower, "tls handshake timeout") || strings.Contains(lower, "no such host") ||
		strings.Contains(lower, "network is unreachable") || strings.Contains(lower, "eof") {
		return LLMErrorNetwork
	}
	if strings.Contains(lower, "context deadline exceeded") || strings.Contains(lower, "client.timeout") ||
		strings.Contains(lower, "timeout awaiting response headers") || strings.Contains(lower, "i/o timeout") ||
		strings.Contains(lower, "timed out") || strings.Contains(lower, "http 408") ||
		strings.Contains(lower, "status code 408") {
		return LLMErrorStreamTimeout
	}
	return LLMErrorUnknown
}

// LLMErrorAttemptLimit is the total number of tries allowed for a class
// (first try + retries). Auth/quota/permission/cancelled never retry.
func LLMErrorAttemptLimit(class LLMErrorClass) int {
	switch class {
	case LLMErrorRateLimit, LLMErrorServerBusy:
		return 3 // up to two retries
	case LLMErrorNetwork, LLMErrorStreamIdle, LLMErrorStreamTimeout:
		return 2 // one retry
	case LLMErrorAuth, LLMErrorQuota, LLMErrorPermission, LLMErrorCancelled:
		return 1
	}
	return 1
}

// LLMErrorBackoff is the wait before retry number retryIndex (1-based).
// Rate limit/server busy use 1s then 4s; other retryable classes wait 1s.
func LLMErrorBackoff(class LLMErrorClass, retryIndex int) time.Duration {
	if retryIndex < 1 {
		retryIndex = 1
	}
	if class == LLMErrorRateLimit || class == LLMErrorServerBusy {
		if retryIndex >= 2 {
			return 4 * time.Second
		}
		return time.Second
	}
	return time.Second
}
