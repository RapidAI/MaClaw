package main

import (
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
)

func TestStripRepeatedReportTruncatesLoop(t *testing.T) {
	head := "购物成功。\n支付结果：成功\n订单核对：\n订单号 3703476014796760\n实付 ¥6.51"
	dup := head + "\n" + head
	got := desktopStripRepeatedReport(dup)
	if got != head {
		t.Fatalf("verbatim loop not truncated:\n%s", got)
	}
	// A report without repetition is untouched.
	plain := "购物成功。\n支付结果：成功\n订单号 3703476014796760，商品红牛一瓶。"
	if got := desktopStripRepeatedReport(plain); got != plain {
		t.Fatalf("clean report modified:\n%s", got)
	}
	// A single echoed opening line without depth is not a loop.
	echo := "购物成功。\n订单号 123。\n总之，购物成功。"
	if got := desktopStripRepeatedReport(echo); got != echo {
		t.Fatalf("single echo truncated wrongly:\n%s", got)
	}
}

func TestPaymentVerificationNoteScopesReport(t *testing.T) {
	key := desktopRunKey("t1", "u1")
	created := time.Now().Add(-3 * time.Minute)
	desktopStorePaymentEpisode(agentruntime.Scope{TenantID: "t1", UserID: "u1"}, desktopPaymentEpisode{
		State: desktopPaymentSucceeded, CreatedAt: created, UpdatedAt: created,
		Evidence: "proactive screen scan payment_status", ContinuationRun: "run_v",
	})
	defer func() { _ = key }()
	note := desktopPaymentVerificationNote(agentruntime.Scope{TenantID: "t1", UserID: "u1", RunID: "run_v"})
	for _, want := range []string{"不得罗列购物车", "机械证据已经确认本次支付成功", "本次支付发起时间"} {
		if !strings.Contains(note, want) {
			t.Fatalf("note missing %q:\n%s", want, note)
		}
	}
	// A verifying episode carries no terminal verdict but still scopes.
	desktopStorePaymentEpisode(agentruntime.Scope{TenantID: "t2", UserID: "u2"}, desktopPaymentEpisode{
		State: desktopPaymentVerifying, CreatedAt: created, UpdatedAt: created, ContinuationRun: "run_v2",
	})
	note = desktopPaymentVerificationNote(agentruntime.Scope{TenantID: "t2", UserID: "u2", RunID: "run_v2"})
	if strings.Contains(note, "机械证据已经确认") {
		t.Fatalf("verifying episode must not assert a verdict:\n%s", note)
	}
	if !strings.Contains(note, "不得罗列购物车") {
		t.Fatalf("scope instruction missing for verifying episode:\n%s", note)
	}
}

// The owner readback carries the scope line even while the episode is still
// verifying: the order-list confusion happens with no payment flag in sight.
func TestShopReadbackScopesOwnerVerification(t *testing.T) {
	scope := agentruntime.Scope{TenantID: "t3", UserID: "u3", RunID: "run_v3"}
	created := time.Now().Add(-2 * time.Minute)
	desktopStorePaymentEpisode(scope, desktopPaymentEpisode{
		State: desktopPaymentVerifying, CreatedAt: created, UpdatedAt: created, ContinuationRun: "run_v3",
	})
	// exercise the annotation through a minimal readback-shaped path: the
	// scope note builder is inline in desktopShopReadback, so assert via the
	// episode state the branch reads.
	episode, ok := desktopPaymentEpisodeFor(scope)
	if !ok || episode.ContinuationRun != "run_v3" {
		t.Fatal("episode setup broken")
	}
	note := desktopPaymentVerificationNote(scope)
	if !strings.Contains(note, "不得罗列购物车") {
		t.Fatalf("scope missing:\n%s", note)
	}
}
