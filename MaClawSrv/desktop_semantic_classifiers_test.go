package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/browser"
)

func TestScreenClassifierLLMPrimaryOverridesKeywordHeuristics(t *testing.T) {
	scope := agentruntime.Scope{
		TenantID:   "tenant-llm-primary",
		UserID:     "alice",
		RunID:      "run-llm-primary",
		InstanceID: "inst-llm-primary",
	}
	key, err := desktopUserKey(scope)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("MACLAW_SRV_DATA_DIR", t.TempDir())
	t.Cleanup(func() {
		desktopScreenScans.Delete(key)
		desktopScreenVerdictCache.Delete(key)
		desktopScanVisionConfigs.Delete(key)
		desktopClearScreenPaymentNote(scope.RunID)
		desktopClearSystemDialogState(scope.RunID)
	})
	enableDesktopOCR(t)

	cfg := corelib.MaclawLLMConfig{URL: "https://llm.example/v1", Model: "text-model"}
	desktopNoteScanVisionConfig(scope, cfg)

	oldRead := desktopReadCheckoutPage
	desktopReadCheckoutPage = func(*browser.BrowserAgentSession) browser.CheckoutPage {
		return browser.CheckoutPage{URL: "https://shop.example/item/1", Context: "Ordinary product page"}
	}
	t.Cleanup(func() { desktopReadCheckoutPage = oldRead })

	oldHasScreen := desktopSystemDialogHasScreen
	desktopSystemDialogHasScreen = func(agentruntime.Scope) bool { return true }
	t.Cleanup(func() { desktopSystemDialogHasScreen = oldHasScreen })

	// 1. Even if screen OCR contains keyword-like words (e.g. a blog post
	//    discussing 京东支付 + 信用卡), LLM-primary verdict OTHER prevents a
	//    false payment takeover.
	var nextText string
	var nextVerdict desktopScreenVerdict
	oldCap := desktopScreenCaptureOCRText
	desktopScreenCaptureOCRText = func(context.Context, agentruntime.Scope) (string, []byte) {
		return nextText, nil
	}
	t.Cleanup(func() { desktopScreenCaptureOCRText = oldCap })

	oldClassifyText := desktopScreenClassifyText
	desktopScreenClassifyText = func(context.Context, corelib.MaclawLLMConfig, string) desktopScreenVerdict {
		return nextVerdict
	}
	t.Cleanup(func() { desktopScreenClassifyText = oldClassifyText })

	nextText = "技术博客：京东支付 信用卡(1910) 支付安全保障中 评测 ¥33.90"
	nextVerdict = desktopScreenVerdict{OK: true} // OTHER
	if _, held := desktopProactivePaymentHold(context.Background(), scope); held {
		t.Fatal("expected LLM-primary OTHER verdict to prevent keyword false-positive payment hold")
	}

	// 2. Arbitrary Japanese site payment failure -> LLM-primary PAYFAILED records
	//    terminal failure note without any Japanese keywords in code.
	desktopInvalidateScreenScan(scope)
	nextText = "楽天市場 お支払いに失敗しました 注文がキャンセルされました ¥1,280"
	nextVerdict = desktopScreenVerdict{Failed: true, OK: true}
	if _, held := desktopProactivePaymentHold(context.Background(), scope); held {
		t.Fatal("expected PAYFAILED not to trigger payment takeover")
	}
	note := desktopConsumeScreenPaymentNote(scope.RunID)
	if !strings.Contains(note, "支付失败") {
		t.Fatalf("expected PAYFAILED screen note, got %q", note)
	}

	// 3. Arbitrary non-English native system dialog -> LLM-primary SYSDIALOG
	//    escalates after 2 distinct scans without any language-specific regex.
	desktopInvalidateScreenScan(scope)
	nextText = "shop.rakuten.co.jp がローカルネットワークへのアクセスを求めています [ブロック] [許可]"
	nextVerdict = desktopScreenVerdict{SystemDialog: true, OK: true}
	if _, held := desktopProactiveSystemDialogHold(context.Background(), scope, "probe"); held {
		t.Fatal("first scan should not escalate immediately")
	}
	desktopInvalidateScreenScan(scope)
	time.Sleep(20 * time.Millisecond)
	marker, held := desktopProactiveSystemDialogHold(context.Background(), scope, "probe")
	if !held || !strings.Contains(marker, "人类接管") {
		t.Fatalf("expected second LLM-primary SYSDIALOG scan to escalate, held=%v marker=%q", held, marker)
	}
}

func TestRequestTakeoverStructuredKindAndLLMFallback(t *testing.T) {
	scope := agentruntime.Scope{
		TenantID:   "tenant-tk",
		UserID:     "alice",
		RunID:      "run-tk",
		InstanceID: "inst-tk",
	}
	approved := context.WithValue(context.Background(), desktopPublishApprovedKey{}, true)

	// 1. Structured takeover_kind=consent_dialog bypasses prose keyword checks
	//    even if reason mentions "popup" / "overlay" (which legacy
	//    desktopElementMissingRe would otherwise refuse).
	out, err := requestDesktopTakeoverWithKind(approved, scope, "A browser popup overlay appeared on screen", "consent_dialog")
	if err != nil {
		t.Fatalf("structured takeover_kind=consent_dialog unexpectedly refused: %v", err)
	}
	if !strings.Contains(out, "Takeover requested") {
		t.Fatalf("unexpected takeover response: %q", out)
	}

	// 2. Omitted takeover_kind uses LLM classifier when available, handling
	//    arbitrary languages without keyword tables.
	oldClassify := desktopClassifyTakeoverReason
	t.Cleanup(func() { desktopClassifyTakeoverReason = oldClassify })

	desktopClassifyTakeoverReason = func(context.Context, agentruntime.Scope, string) (string, bool) {
		return "missing_element", true
	}
	if _, err := requestDesktopTakeoverWithKind(approved, scope, "ボタンが見当たらない", ""); err == nil || !strings.Contains(err.Error(), "takeover_for_missing_element") {
		t.Fatalf("expected LLM missing_element refusal, got err=%v", err)
	}

	desktopClassifyTakeoverReason = func(context.Context, agentruntime.Scope, string) (string, bool) {
		return "payment_confirm", true
	}
	if _, err := requestDesktopTakeoverWithKind(approved, scope, "お支払い画面で決済を完了してください", ""); err != nil {
		t.Fatalf("expected LLM payment_confirm to succeed, got err=%v", err)
	}

	// 3. Generic takeover_kind="computer_takeover" must NOT bypass the
	//    publish-only refusal when publishing is already approved.
	desktopClassifyTakeoverReason = func(context.Context, agentruntime.Scope, string) (string, bool) {
		return "publish_click", true
	}
	if _, err := requestDesktopTakeoverWithKind(approved, scope, "请你在编辑页亲自点「发布文章」", "computer_takeover"); err == nil || !strings.Contains(err.Error(), "takeover_for_publish") {
		t.Fatalf("expected computer_takeover with publish_click to be refused when publish is approved, got err=%v", err)
	}
}

func TestFinishClaimsUnverifiedPaymentLLMFallback(t *testing.T) {
	scope := agentruntime.Scope{
		TenantID:   "tenant-fin",
		UserID:     "alice",
		RunID:      "run-fin",
		InstanceID: "inst-fin",
	}
	t.Setenv("MACLAW_SRV_DATA_DIR", t.TempDir())
	desktopBeginManualPaymentEpisode(scope)

	oldClassify := desktopClassifyPaymentSuccessClaim
	t.Cleanup(func() { desktopClassifyPaymentSuccessClaim = oldClassify })

	// English false payment claim caught by semantic LLM check (regex only had Chinese).
	desktopClassifyPaymentSuccessClaim = func(agentruntime.Scope, string) (bool, bool) {
		return true, true
	}
	if !desktopFinishClaimsUnverifiedPayment(scope, "Your payment has succeeded and your order is confirmed!") {
		t.Fatal("expected unverified English payment claim to be rejected")
	}

	// Truthful report that payment could not be verified is allowed even if
	// it contains the words "支付成功".
	desktopClassifyPaymentSuccessClaim = func(agentruntime.Scope, string) (bool, bool) {
		return false, true
	}
	if desktopFinishClaimsUnverifiedPayment(scope, "未能确认支付成功，请检查订单。") {
		t.Fatal("expected truthful unverified report to be allowed by LLM check")
	}
}

func TestScreenScanSlowOCRReturnsWithinInlineWaitAndPopulatesCacheAsync(t *testing.T) {
	scope := agentruntime.Scope{
		TenantID:   "tenant-async-scan",
		UserID:     "alice",
		RunID:      "run-async-scan",
		InstanceID: "inst-async-scan",
	}
	key, err := desktopUserKey(scope)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		desktopScreenScans.Delete(key)
		desktopScreenScanInFlight.Delete(key)
	})
	enableDesktopOCR(t)

	oldInline := desktopScreenScanInlineWait
	desktopScreenScanInlineWait = 40 * time.Millisecond
	t.Cleanup(func() { desktopScreenScanInlineWait = oldInline })

	release := make(chan struct{})
	oldCap := desktopScreenCaptureOCRText
	desktopScreenCaptureOCRText = func(context.Context, agentruntime.Scope) (string, []byte) {
		<-release
		return "async-ocr-ready", nil
	}
	t.Cleanup(func() {
		desktopScreenCaptureOCRText = oldCap
	})

	start := time.Now()
	text, _ := desktopScreenScanCapture(context.Background(), scope)
	elapsed := time.Since(start)
	if elapsed > 250*time.Millisecond {
		close(release)
		t.Fatalf("slow OCR stalled foreground call for %s (inline wait %s)", elapsed, desktopScreenScanInlineWait)
	}
	if text != "" {
		close(release)
		t.Fatalf("expected empty text before slow OCR completes, got %q", text)
	}

	// Complete the background scan and verify the next foreground call gets it in 0ms.
	close(release)
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		got, _ := desktopScreenScanCapture(context.Background(), scope)
		if got == "async-ocr-ready" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("background screen scan never populated cache")
}
