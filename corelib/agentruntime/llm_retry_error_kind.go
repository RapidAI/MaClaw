package agentruntime

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/llm"
)

type LLMRetryErrorKind int

const (
	LLMRetryErrorUnknown LLMRetryErrorKind = iota
	LLMRetryErrorTransientServer
	LLMRetryErrorNetwork
	LLMRetryErrorPeriodLimit
	LLMRetryErrorContextWindow
)

func ClassifyLLMRetryError(err error) LLMRetryErrorKind {
	switch {
	case err == nil:
		return LLMRetryErrorUnknown
	case IsHubPeriodLimitError(err):
		return LLMRetryErrorPeriodLimit
	case IsContextWindowExceeded(err):
		return LLMRetryErrorContextWindow
	case llm.IsResponsesStreamFailure(err):
		// Permanent frames stay unknown. Continuing into the network check
		// would retry a content-filter frame that also says "connection reset".
		if llm.IsTransientResponsesStreamError(err) {
			return LLMRetryErrorTransientServer
		}
		return LLMRetryErrorUnknown
	case IsTransientServerError(err):
		return LLMRetryErrorTransientServer
	case IsNetworkLLMRetryError(err):
		return LLMRetryErrorNetwork
	default:
		return LLMRetryErrorUnknown
	}
}

func (k LLMRetryErrorKind) Retryable() bool {
	return k == LLMRetryErrorTransientServer || k == LLMRetryErrorNetwork
}

func (k LLMRetryErrorKind) TransientServer() bool {
	return k == LLMRetryErrorTransientServer
}

func (k LLMRetryErrorKind) ContextWindowExceeded() bool {
	return k == LLMRetryErrorContextWindow
}

func IsNetworkLLMRetryError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	if llm.IsTieredStreamTimeoutError(err) || llm.IsTieredTimeoutText(err.Error()) {
		return true
	}
	if llm.IsUnexpectedStreamEOF(err) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	return HasLLMNetworkRetryMarker(err.Error())
}

func HasLLMNetworkRetryMarker(s string) bool {
	// These are the Error() texts of the typed failures IsNetworkLLMRetryError
	// already retries: context.DeadlineExceeded, a net.Error timeout
	// ("i/o timeout", the TLS and header timeouts), and the idle reader.
	// A goal continuation only has err.Error(), so the type is gone.
	return strings.Contains(s, "context deadline exceeded") ||
		strings.Contains(s, "Client.Timeout") ||
		strings.Contains(s, "i/o timeout") ||
		strings.Contains(s, "TLS handshake timeout") ||
		strings.Contains(s, "timeout awaiting response headers") ||
		strings.Contains(s, "connection reset") ||
		strings.Contains(s, "connection refused") ||
		llm.IsTieredTimeoutText(s) ||
		llm.IsStreamIdleTimeoutText(s)
}

func IsRetryableLLMError(err error) bool {
	return ClassifyLLMRetryError(err).Retryable()
}

// llmRetryAfterSecondsPattern catches a server's named wait at any depth of
// a lowered string, escaped or not: Hub's "retry_after_seconds", provider
// queue replies such as Qoder's \"retryAfterSeconds\":30 nested inside a
// message field, and the occasional "key=value" or header-style rendering.
var llmRetryAfterSecondsPattern = regexp.MustCompile(`retry[-_]?after(?:[-_]?seconds)?\\?["']?\\?\s*[:=]\s*\\?["']?(\d+)(?:[^-\d]|$)`)

// LLMRetryAfterHint is the pause an upstream asked for before the next call.
// It reads a Hub denial's retry_after_seconds or retry_after_at from an
// HTTPStatusError body, and falls back to a seconds field anywhere in the
// error text. Zero means the error named no wait; now is when it was read.
func LLMRetryAfterHint(err error, now time.Time) time.Duration {
	if err == nil {
		return 0
	}
	var httpErr *llm.HTTPStatusError
	if errors.As(err, &httpErr) && httpErr != nil && len(httpErr.Body) > 0 {
		// HTTPStatusError.Error() is deliberately body-free, so a hint inside
		// the body is only visible here.
		if wait := llm.HubRetryWait(httpErr.Body, now); wait > 0 {
			return wait
		}
		if wait := llmRetryAfterSeconds(string(httpErr.Body)); wait > 0 {
			return wait
		}
	}
	// A wrapped error's text can still embed a JSON body with a snake_case
	// clock, or a retry_after_at timestamp the seconds pattern cannot see.
	if wait := llm.HubRetryWait([]byte(err.Error()), now); wait > 0 {
		return wait
	}
	return llmRetryAfterSeconds(err.Error())
}

func llmRetryAfterSeconds(text string) time.Duration {
	m := llmRetryAfterSecondsPattern.FindStringSubmatch(strings.ToLower(text))
	if m == nil {
		return 0
	}
	seconds, conv := strconv.Atoi(m[1])
	// A bogus or hostile wait (a ten-plus-digit seconds field) overflows
	// either here at parse or below at the multiplication — the caller reads
	// a 0 or wrapped-negative result as "no hint" and retries instantly.
	// The capture is all digits by construction, so any overflow still means
	// "wait": saturate instead of dropping the hint.
	if conv != nil {
		return time.Duration(math.MaxInt64)
	}
	if seconds <= 0 {
		return 0
	}
	if int64(seconds) > math.MaxInt64/int64(time.Second) {
		return time.Duration(math.MaxInt64)
	}
	return time.Duration(seconds) * time.Second
}

func IsLLMHTTPStatusError(err error, status int) bool {
	if err == nil {
		return false
	}
	var httpErr *llm.HTTPStatusError
	if errors.As(err, &httpErr) && httpErr != nil {
		return httpErr.StatusCode == status
	}
	return strings.Contains(err.Error(), fmt.Sprintf("HTTP %d", status))
}

func IsHubPeriodLimitError(err error) bool {
	if err == nil {
		return false
	}
	if HasHubPeriodLimitMarker(err.Error()) {
		return true
	}
	// HTTPStatusError.Error() only reports status+body_len; inspect the body.
	var httpErr *llm.HTTPStatusError
	if errors.As(err, &httpErr) && httpErr != nil && len(httpErr.Body) > 0 {
		return HasHubPeriodLimitMarker(string(httpErr.Body))
	}
	return false
}

func HasHubPeriodLimitMarker(s string) bool {
	s = strings.ToLower(s)
	return strings.Contains(s, "llm_service_period_limited") ||
		strings.Contains(s, "current period credit limit") ||
		strings.Contains(s, "period limit") ||
		strings.Contains(s, "period quota") ||
		strings.Contains(s, "period credit") ||
		strings.Contains(s, "周期限流") ||
		strings.Contains(s, "周期额度") ||
		strings.Contains(s, "period-limited")
}

// HasHubGatewayPressureMarker detects Hub/gateway soft rate-limit / queue pressure
// that should be retried or client-side throttled. Period-quota exhaustion is
// intentionally excluded (callers must check IsHubPeriodLimitError first).
func HasHubGatewayPressureMarker(s string) bool {
	s = strings.ToLower(s)
	return strings.Contains(s, "llm_endpoint_user_rate_limited") ||
		strings.Contains(s, "llm_provider_queue_full") ||
		strings.Contains(s, "llm_provider_queue_timeout") ||
		strings.Contains(s, "llm_endpoint_concurrency_full") ||
		strings.Contains(s, `"code":"10605"`) ||
		strings.Contains(s, `"code": "10605"`) ||
		strings.Contains(s, `"isqueued"`) ||
		strings.Contains(s, `"queuetype"`) ||
		strings.Contains(s, `"queuecount"`) ||
		strings.Contains(s, "请求过于频繁") ||
		strings.Contains(s, "请求过快") ||
		strings.Contains(s, "排队已超时") ||
		strings.Contains(s, "上游队列已满") ||
		strings.Contains(s, "上游排队等待超时") ||
		strings.Contains(s, "网关并发已满") ||
		strings.Contains(s, "调用频率超限")
}

func IsHubRateLimitWaitCanceledError(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	if strings.Contains(s, "llm_endpoint_user_rate_limit_wait_canceled") ||
		strings.Contains(s, "限流排队等待时被取消") ||
		strings.Contains(s, "canceled while waiting in hub user rate-limit queue") {
		return true
	}
	var httpErr *llm.HTTPStatusError
	if errors.As(err, &httpErr) && httpErr != nil && len(httpErr.Body) > 0 {
		body := strings.ToLower(string(httpErr.Body))
		return strings.Contains(body, "llm_endpoint_user_rate_limit_wait_canceled")
	}
	return false
}

func IsTransientServerError(err error) bool {
	if err == nil {
		return false
	}
	// A classified provider refusal (e.g. Google AI Ultra's monthly allowance
	// or a model outside its plan) is a 429 that retrying cannot fix.
	if llm.IsNonRetryableProviderError(err) {
		return false
	}
	if IsHubPeriodLimitError(err) {
		return false
	}
	// An exhausted account quota is a 429 that waiting does not fix.
	if llm.IsQuotaExhaustedError(err) {
		return false
	}
	// Client/parent canceled while Hub was pacing — do not auto-retry as if the server is busy.
	if IsHubRateLimitWaitCanceledError(err) {
		return false
	}
	// A Responses error frame is classified only by its own predicate.
	// Falling through would treat a content-filter frame that also says
	// "overloaded" as a transient server error.
	if llm.IsResponsesStreamFailure(err) {
		return llm.IsTransientResponsesStreamError(err)
	}
	// A Responses socket closed by the server (1011 internal error, 1012
	// restart, 1013 try again). This is the same outage as an in-stream
	// server_error. A policy close does not use these codes.
	if llm.IsTransientWebSocketClose(err) {
		return true
	}
	if llm.IsTransientTokenValidationError(err) {
		return true
	}
	s := strings.ToLower(err.Error())
	if strings.Contains(s, "服务繁忙") ||
		strings.Contains(s, "网络错误") {
		return true
	}
	if strings.Contains(s, "429") ||
		strings.Contains(s, "rate limit") ||
		strings.Contains(s, "rate_limit") ||
		strings.Contains(s, "too many requests") ||
		HasHubGatewayPressureMarker(s) {
		return true
	}
	if strings.Contains(s, "quota exceeded") ||
		strings.Contains(s, "overloaded") ||
		strings.Contains(s, "server is overloaded") ||
		strings.Contains(s, "overloaded_error") ||
		strings.Contains(s, `"code":"1305"`) ||
		strings.Contains(s, `"code": "1305"`) ||
		strings.Contains(s, "鏈嶅姟绻佸繖") ||
		strings.Contains(s, "鏈嶅姟杩囪浇") {
		return true
	}
	if strings.Contains(s, "http 500") ||
		strings.Contains(s, "http 502") ||
		strings.Contains(s, "http 503") ||
		strings.Contains(s, "http 504") ||
		strings.Contains(s, "bad gateway") ||
		strings.Contains(s, "service unavailable") ||
		strings.Contains(s, "gateway timeout") ||
		strings.Contains(s, "鏈嶅姟绔") ||
		strings.Contains(s, "缃戝叧閿欒") ||
		strings.Contains(s, "缃戝叧瓒呮椂") ||
		strings.Contains(s, "鏈嶅姟鏆傛椂") {
		return true
	}
	// A 403 from our own gateway is usually a transient pre-dispatch
	// authorization glitch (HA authorization-sync lag), not a real revocation:
	// back off and retry unless the body names a permanent denial (content
	// policy, region lock, or an explicit entitlement/permission error).
	if strings.Contains(s, "http 403") && !llm.IsPermanentForbiddenError(err) {
		return true
	}
	if strings.Contains(s, "http 408") || strings.Contains(s, "request timeout") {
		return true
	}
	return (strings.Contains(s, `"code":"1234"`) || strings.Contains(s, `"code": "1234"`)) &&
		(strings.Contains(s, "缃戠粶閿欒") || strings.Contains(s, "缃戠粶閿欒"))
}

func IsContextWindowExceeded(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "context_length_exceeded") ||
		strings.Contains(s, "context window") ||
		strings.Contains(s, "maximum context length") ||
		strings.Contains(s, "prompt is too long") ||
		strings.Contains(s, "input exceeds") ||
		strings.Contains(s, "too many tokens") ||
		strings.Contains(s, "token 鏁") ||
		strings.Contains(s, "瓒呭嚭涓婁笅鏂")
}
