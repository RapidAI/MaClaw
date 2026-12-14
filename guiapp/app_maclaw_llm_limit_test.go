package guiapp

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/llmreason"
)

// A Hub quota denial answers 403. A reader that only looks at the status
// would say the key is broken, so the limit check has to come first.
func TestMaclawLLMProfileHealthNamesALimit(t *testing.T) {
	record := maclawLLMProfileHealthFromPing(MaclawLLMStatus{Configured: true, Error: "HTTP 403: Hub 服务本次请求额度不足"})
	if record.Health != "unverified" {
		t.Fatalf("health=%q want unverified", record.Health)
	}
	if record.ReasonCode != llmreason.ReasonCreditsInsufficient {
		t.Fatalf("reason=%q want %q", record.ReasonCode, llmreason.ReasonCreditsInsufficient)
	}
	auth := maclawLLMProfileHealthFromPing(MaclawLLMStatus{Configured: true, Error: "HTTP 401"})
	if auth.ReasonCode != "authentication_failed" {
		t.Fatalf("reason=%q want authentication_failed", auth.ReasonCode)
	}
	outage := maclawLLMProfileHealthFromPing(MaclawLLMStatus{Configured: true, Error: "request failed: dial tcp: i/o timeout"})
	if outage.ReasonCode != "probe_retryable" {
		t.Fatalf("reason=%q want probe_retryable", outage.ReasonCode)
	}
}

// The probe has to read the refusal body: the status alone cannot say
// whether the credits ran out or the key is wrong.
func TestMaclawLLMLimitStatusNamesTheRefusal(t *testing.T) {
	status, ok := maclawLLMLimitStatus(http.StatusTooManyRequests, []byte(`{"code":"LLM_SERVICE_PERIOD_LIMITED"}`))
	if !ok {
		t.Fatal("a Hub period limit was not classified")
	}
	if status.Online {
		t.Fatal("a refused model was reported online")
	}
	if !strings.Contains(status.Error, "周期限流") {
		t.Fatalf("error=%q", status.Error)
	}
	if _, ok := maclawLLMLimitStatus(http.StatusOK, nil); ok {
		t.Fatal("an answered request was treated as a refusal")
	}
}

// The note is what the status row reads when a real request was refused.
func TestMaclawLLMLimitNoteIsReadBackAndCleared(t *testing.T) {
	app := &App{}
	if code := app.maclawLLMLimitReasonCode(); code != "" {
		t.Fatalf("a fresh app reports %q", code)
	}
	app.noteMaclawLLMLimit(llmreason.ReasonQuotaExhausted)
	if code := app.maclawLLMLimitReasonCode(); code != llmreason.ReasonQuotaExhausted {
		t.Fatalf("code=%q", code)
	}
	app.clearMaclawLLMLimit()
	if code := app.maclawLLMLimitReasonCode(); code != "" {
		t.Fatalf("a cleared note still reads %q", code)
	}
	// A note that aged out must not keep naming a limit.
	app.noteMaclawLLMLimit(llmreason.ReasonRateLimited)
	app.llmLimitMu.Lock()
	app.llmLimitNote.At = time.Now().Add(-2 * maclawLLMLimitNoteTTL)
	app.llmLimitMu.Unlock()
	if code := app.maclawLLMLimitReasonCode(); code != "" {
		t.Fatalf("an old note still reads %q", code)
	}
}
