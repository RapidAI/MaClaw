package llm

import (
	"errors"
	"net/http"
	"strings"
	"testing"
)

// The typed body is the precise form of a refusal: the machine code is still
// there, so the cause is exact.
func TestClassifyLimitReasonReadsTheResponseBody(t *testing.T) {
	err := &HTTPStatusError{StatusCode: http.StatusTooManyRequests, Body: []byte(`{"ok":false,"code":"LLM_SERVICE_PERIOD_LIMITED","message":"current period credit limit is exhausted"}`)}
	got, ok := ClassifyLimitReason(err)
	if !ok {
		t.Fatal("a Hub period limit was not classified")
	}
	if got.Code != ReasonQuotaExhausted {
		t.Fatalf("code=%q want %q", got.Code, ReasonQuotaExhausted)
	}
	if !strings.Contains(got.Detail, "周期限流") {
		t.Fatalf("detail=%q", got.Detail)
	}
}

// A bare 429 names the rate limit, so the person knows to wait instead of
// looking for a broken key.
func TestClassifyLimitReasonBareRateLimit(t *testing.T) {
	err := &HTTPStatusError{StatusCode: http.StatusTooManyRequests, Body: []byte(`{"error":{"message":"too many requests"}}`)}
	got, ok := ClassifyLimitReason(err)
	if !ok || got.Code != ReasonRateLimited {
		t.Fatalf("got=%+v ok=%v", got, ok)
	}
}

// The Hub answers an empty quota with HTTP 403. The status alone says
// "forbidden"; the code says the credits ran out.
func TestClassifyLimitReasonCreditsInsufficientOn403(t *testing.T) {
	err := &HTTPStatusError{StatusCode: http.StatusForbidden, Body: []byte(`{"code":"LLM_SERVICE_CREDITS_INSUFFICIENT_FOR_REQUEST","message":"credits insufficient for request"}`)}
	got, ok := ClassifyLimitReason(err)
	if !ok || got.Code != ReasonCreditsInsufficient {
		t.Fatalf("got=%+v ok=%v", got, ok)
	}
}

func TestLimitReasonFromResponse(t *testing.T) {
	if _, ok := LimitReasonFromResponse(http.StatusOK, []byte(`{"code":"LLM_SERVICE_CREDITS_EXHAUSTED"}`)); ok {
		t.Fatal("a 200 with a denial body was treated as a refusal")
	}
	got, ok := LimitReasonFromResponse(http.StatusForbidden, []byte(`{"code":"LLM_SERVICE_CREDITS_EXHAUSTED"}`))
	if !ok || got.Code != ReasonQuotaExhausted {
		t.Fatalf("got=%+v ok=%v", got, ok)
	}
	got, ok = LimitReasonFromResponse(http.StatusTooManyRequests, nil)
	if !ok || got.Code != ReasonRateLimited {
		t.Fatalf("bare 429 got=%+v ok=%v", got, ok)
	}
}

// An empty quota answers 403. The sentence for the person must name the
// credits, not repeat the English sentence the server sent.
func TestUserFacingCreditsInsufficientNamesTheCredits(t *testing.T) {
	body := []byte(`{"ok":false,"code":"LLM_SERVICE_CREDITS_INSUFFICIENT_FOR_REQUEST","message":"credits insufficient for request"}`)
	got := UserFacingHTTPStatus(http.StatusForbidden, body)
	if !strings.Contains(got, "额度不足") {
		t.Fatalf("got %q, want the credits named", got)
	}
	if strings.Contains(got, "credits insufficient") {
		t.Fatalf("the raw server sentence leaked: %q", got)
	}
}

// An ordinary failure stays out of the limit vocabulary.
func TestClassifyLimitReasonIgnoresOtherFailures(t *testing.T) {
	if _, ok := ClassifyLimitReason(errors.New("request failed: dial tcp: i/o timeout")); ok {
		t.Fatal("a transport failure was classified as a limit")
	}
	if _, ok := ClassifyLimitReason(nil); ok {
		t.Fatal("nil was classified")
	}
}

// The rendered sentence is the only thing the receipt and the watchdog see.
func TestClassifyLimitReasonTextReadsTheRenderedSentence(t *testing.T) {
	got, ok := ClassifyLimitReasonText("LLM call failed: Hub 服务周期限流：当前周期额度已用尽，约 6 小时 后恢复。")
	if !ok || got.Code != ReasonQuotaExhausted {
		t.Fatalf("got=%+v ok=%v", got, ok)
	}
	if !IsLimitReasonCode(got.Code) {
		t.Fatalf("code %q is not a limit code", got.Code)
	}
	if IsLimitReasonCode("probe_retryable") {
		t.Fatal("a probe reason was taken for a limit")
	}
}
