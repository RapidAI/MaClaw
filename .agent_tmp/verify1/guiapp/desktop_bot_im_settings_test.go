package guiapp

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"
)

// botIMQRPollTestApp wires the poll to a fake Hub exchange.
func botIMQRPollTestApp(t *testing.T, fn func(ctx context.Context, method, path string, body any, dest any, timeout time.Duration, headers map[string]string) (int, error)) {
	t.Helper()
	prev := desktopBotExchangeOverride
	prevWait := botIMQRPollRetryWait
	t.Cleanup(func() {
		desktopBotExchangeOverride = prev
		botIMQRPollRetryWait = prevWait
	})
	botIMQRPollRetryWait = time.Millisecond
	desktopBotExchangeOverride = fn
}

// botIMQRPollAnswer fills the destination the way a real Hub reply does.
func botIMQRPollAnswer(dest any, body map[string]interface{}) {
	if out, ok := dest.(*map[string]interface{}); ok {
		*out = body
	}
}

func TestPollBotIMWeixinQRLoginRetriesAnUnreachableHub(t *testing.T) {
	calls := 0
	botIMQRPollTestApp(t, func(_ context.Context, _ string, _ string, _ any, dest any, _ time.Duration, _ map[string]string) (int, error) {
		calls++
		if calls < 3 {
			// The first two attempts never got an answer.
			return 0, errors.New("dial tcp: lookup hub.mypapers.top: no such host")
		}
		botIMQRPollAnswer(dest, map[string]interface{}{"status": "wait"})
		return http.StatusOK, nil
	})

	out, err := (&App{}).PollBotIMWeixinQRLogin("tok")
	if err != nil {
		t.Fatalf("poll failed: %v", err)
	}
	if calls != 3 {
		t.Fatalf("attempts = %d, want 3", calls)
	}
	if out == nil {
		t.Fatal("poll returned no result")
	}
}

// A Hub that stays unreachable must not look like a broken code: the panel
// has to keep watching, because the phone may have scanned it already.
func TestPollBotIMWeixinQRLoginReportsUnreachableInsteadOfFailing(t *testing.T) {
	botIMQRPollTestApp(t, func(_ context.Context, _ string, _ string, _ any, _ any, _ time.Duration, _ map[string]string) (int, error) {
		return 0, errors.New("dial tcp: lookup hub.mypapers.top: no such host")
	})

	out, err := (&App{}).PollBotIMWeixinQRLogin("tok")
	if err != nil {
		t.Fatalf("an unreachable Hub must not fail the poll: %v", err)
	}
	if got := out["status"]; got != botIMQRPollStatusUnreachable {
		t.Fatalf("status = %v, want %q", got, botIMQRPollStatusUnreachable)
	}
	if retryable, _ := out["retryable"].(bool); !retryable {
		t.Fatal("an unreachable Hub must be reported as retryable")
	}
}

// One attempt gets its own budget: a hung Hub must not eat the whole poll
// and leave the remaining attempts with nothing to try.
func TestPollBotIMWeixinQRLoginBoundsEachAttempt(t *testing.T) {
	var timeouts []time.Duration
	botIMQRPollTestApp(t, func(_ context.Context, _ string, _ string, _ any, _ any, timeout time.Duration, _ map[string]string) (int, error) {
		timeouts = append(timeouts, timeout)
		return 0, errors.New("dial tcp: lookup hub.mypapers.top: no such host")
	})

	if _, err := (&App{}).PollBotIMWeixinQRLogin("tok"); err != nil {
		t.Fatalf("an unreachable Hub must not fail the poll: %v", err)
	}
	if len(timeouts) != botIMQRPollAttempts {
		t.Fatalf("attempts = %d, want %d", len(timeouts), botIMQRPollAttempts)
	}
	for _, timeout := range timeouts {
		if timeout != botIMQRPollAttemptTimeout {
			t.Fatalf("attempt timeout = %v, want %v", timeout, botIMQRPollAttemptTimeout)
		}
		if timeout >= botIMQRPollTimeout {
			t.Fatalf("one attempt may not take the whole budget: %v >= %v", timeout, botIMQRPollTimeout)
		}
	}
}

// A decision from Hub is final: the same answer would come back, so the
// poll must not be repeated.
func TestPollBotIMWeixinQRLoginDoesNotRetryADecidedAnswer(t *testing.T) {
	calls := 0
	botIMQRPollTestApp(t, func(_ context.Context, _ string, _ string, _ any, _ any, _ time.Duration, _ map[string]string) (int, error) {
		calls++
		return http.StatusBadRequest, errors.New("qrcode token is not active for this user")
	})

	if _, err := (&App{}).PollBotIMWeixinQRLogin("tok"); err == nil {
		t.Fatal("a rejected poll must fail")
	}
	if calls != 1 {
		t.Fatalf("attempts = %d, want 1", calls)
	}
}

// Hub's own 502 means it could not reach the service that holds the QR
// code, not that the code is finished. The phone may have scanned it
// already, so the poll is repeated and the panel keeps watching.
func TestPollBotIMWeixinQRLoginRetriesAHubServiceFailure(t *testing.T) {
	calls := 0
	botIMQRPollTestApp(t, func(_ context.Context, _ string, _ string, _ any, _ any, _ time.Duration, _ map[string]string) (int, error) {
		calls++
		return http.StatusBadGateway, errors.New("MBot service is unavailable, contact the administrator")
	})

	out, err := (&App{}).PollBotIMWeixinQRLogin("tok")
	if err != nil {
		t.Fatalf("poll failed: %v", err)
	}
	if calls != botIMQRPollAttempts {
		t.Fatalf("attempts = %d, want %d", calls, botIMQRPollAttempts)
	}
	if got := out["status"]; got != botIMQRPollStatusUnreachable {
		t.Fatalf("status = %v, want %q", got, botIMQRPollStatusUnreachable)
	}
}

// The reason Hub gave travels with the unreachable status: a tenant whose
// bot was never connected to MaClawSrv has to learn that from the panel.
func TestPollBotIMWeixinQRLoginCarriesTheHubReason(t *testing.T) {
	botIMQRPollTestApp(t, func(_ context.Context, _ string, _ string, _ any, _ any, _ time.Duration, _ map[string]string) (int, error) {
		return http.StatusBadGateway, errors.New("bot 服务还没有对接 MaClawSrv，请联系管理员在系统设置里完成配置")
	})

	out, err := (&App{}).PollBotIMWeixinQRLogin("tok")
	if err != nil {
		t.Fatalf("poll failed: %v", err)
	}
	if got := out["message"]; got != "bot 服务还没有对接 MaClawSrv，请联系管理员在系统设置里完成配置" {
		t.Fatalf("message = %v, want Hub's own words", got)
	}
}

// A proxy that answered in Hub's place never reached a decision, so the
// poll is safe to repeat.
func TestPollBotIMWeixinQRLoginRetriesAProxyFailure(t *testing.T) {
	calls := 0
	botIMQRPollTestApp(t, func(_ context.Context, _ string, _ string, _ any, _ any, _ time.Duration, _ map[string]string) (int, error) {
		calls++
		return http.StatusBadGateway, desktopHubNotReachedError{}
	})

	out, err := (&App{}).PollBotIMWeixinQRLogin("tok")
	if err != nil {
		t.Fatalf("poll failed: %v", err)
	}
	if calls != 3 {
		t.Fatalf("attempts = %d, want 3", calls)
	}
	if got := out["status"]; got != botIMQRPollStatusUnreachable {
		t.Fatalf("status = %v, want %q", got, botIMQRPollStatusUnreachable)
	}
}

func TestBotIMQRPollRetryable(t *testing.T) {
	plain := errors.New("boom")
	cases := []struct {
		name   string
		status int
		err    error
		want   bool
	}{
		{"no answer at all", 0, plain, true},
		{"proxy answered for Hub", http.StatusBadGateway, desktopHubNotReachedError{}, true},
		{"Hub could not reach the service", http.StatusBadGateway, plain, true},
		{"Hub is broken", http.StatusInternalServerError, plain, true},
		{"service unavailable", http.StatusServiceUnavailable, plain, true},
		{"gateway timeout", http.StatusGatewayTimeout, plain, true},
		{"rejected", http.StatusBadRequest, plain, false},
		{"missing", http.StatusNotFound, plain, false},
		{"disabled", http.StatusForbidden, plain, false},
	}
	for _, tc := range cases {
		if got := botIMQRPollRetryable(tc.status, tc.err); got != tc.want {
			t.Fatalf("botIMQRPollRetryable(%s) = %v, want %v", tc.name, got, tc.want)
		}
	}
	if botIMQRPollRetryable(0, nil) {
		t.Fatal("a successful poll is not retryable")
	}
}
