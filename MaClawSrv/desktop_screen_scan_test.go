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

// stubScreenScan replaces the capture/OCR plumbing for one test.
func stubScreenScan(t *testing.T, text string) {
	t.Helper()
	old := desktopScreenScanCapture
	desktopScreenScanCapture = func(ctx context.Context, scope agentruntime.Scope) (string, []byte) { return text, nil }
	t.Cleanup(func() { desktopScreenScanCapture = old })
}

func screenScanHarness(t *testing.T, runID string) agentruntime.Scope {
	t.Helper()
	prevPage := desktopReadCheckoutPage
	oldLedger := desktopLedgerDir
	ledgerDir := t.TempDir()
	desktopLedgerDir = func() string { return ledgerDir }
	t.Cleanup(func() {
		desktopReadCheckoutPage = prevPage
		desktopLedgerDir = oldLedger
		desktopLedgerRunKeys.Delete(runID)
		desktopReviewDwell.Delete(runID)
		browser.ClearRunCart(runID)
	})
	return agentruntime.Scope{TenantID: "tenant-scan", UserID: "alice", RunID: runID, InstanceID: "scan-bot"}
}

func TestScreenScanFiresTakeoverWhenCheckoutEscapedCDP(t *testing.T) {
	// The CDP page is a benign product page; the screen shows the payment
	// boundary. Before the screen scan the guards were blind here (JD bot5
	// run_2ea3168e: order page in an unmanaged chromium, probes all saying
	// product page).
	stubScreenScan(t, `确认订单
收货人 张三 北京海淀区上地街道
金银花罗汉果茶饮
应付总额 ¥3.50
立即支付`)
	scope := screenScanHarness(t, "run-scan-escape")
	desktopReadCheckoutPage = func(*browser.BrowserAgentSession) browser.CheckoutPage {
		return browser.CheckoutPage{Context: "商品详情 金银花罗汉果植物茶饮 加入购物车 立即购买", URL: "https://item.jd.com/1.html"}
	}
	ask, hold := desktopProactivePaymentHold(context.Background(), scope)
	if !hold || !ask.Takeover {
		t.Fatalf("screen-visible payment boundary did not fire the takeover: hold=%v ask=%+v", hold, ask)
	}
}

func TestScreenScanClosesAwaitingEpisodeOnSuccessEvidence(t *testing.T) {
	stubScreenScan(t, `支付成功
感谢您的购买
查看订单`)
	scope := screenScanHarness(t, "run-scan-close")
	desktopReadCheckoutPage = func(*browser.BrowserAgentSession) browser.CheckoutPage {
		return browser.CheckoutPage{Context: "商品详情 某商品 加入购物车", URL: "https://item.jd.com/1.html"}
	}
	desktopBeginManualPaymentEpisode(scope)
	if _, hold := desktopProactivePaymentHold(context.Background(), scope); hold {
		t.Fatalf("success screen should close, not hold")
	}
	ep, ok := desktopPaymentEpisodeFor(scope)
	if ok && ep.State == desktopPaymentAwaitingUser {
		t.Fatalf("awaiting episode survived success evidence on screen: %+v", ep)
	}
}

func TestScreenScanBenignScreenDoesNotFire(t *testing.T) {
	stubScreenScan(t, `文档编辑 文件 编辑 视图 帮助
这是一段普通的文档内容。`)
	scope := screenScanHarness(t, "run-scan-benign")
	desktopReadCheckoutPage = func(*browser.BrowserAgentSession) browser.CheckoutPage {
		return browser.CheckoutPage{Context: "文档编辑", URL: ""}
	}
	if _, hold := desktopProactivePaymentHold(context.Background(), scope); hold {
		t.Fatalf("benign screen fired a payment hold")
	}
}

func TestScreenScanRelaxedBoundaryBareAmount(t *testing.T) {
	// JD's embedded cashier panel shows a bare ¥3.50 with no 应付总额
	// label: the strict readback extraction missed it, the relaxed screen
	// rule must not (bot5 run_bce35ab2).
	stubScreenScan(t, `京东支付
中信银行信用卡(1910)
钱包余额
微信支付
¥3.50
立即支付
收货 北京海淀区上地街道`)
	scope := screenScanHarness(t, "run-scan-bare")
	desktopReadCheckoutPage = func(*browser.BrowserAgentSession) browser.CheckoutPage {
		return browser.CheckoutPage{Context: "商品详情 某商品", URL: "https://item.jd.com/1.html"}
	}
	ask, hold := desktopProactivePaymentHold(context.Background(), scope)
	if !hold || !ask.Takeover {
		t.Fatalf("bare-amount payment screen did not fire the takeover: hold=%v ask=%+v", hold, ask)
	}
}

func TestScreenScanVisionTierFiresWhenRulesBlind(t *testing.T) {
	// OCR rules say nothing (exotic layout); the vision classifier says the
	// screen awaits payment. Either positive fires.
	scope := screenScanHarness(t, "run-scan-vision")
	desktopReadCheckoutPage = func(*browser.BrowserAgentSession) browser.CheckoutPage {
		return browser.CheckoutPage{Context: "商品详情", URL: "https://item.jd.com/1.html"}
	}
	oldCapture := desktopScreenScanCapture
	desktopScreenScanCapture = func(ctx context.Context, sc agentruntime.Scope) (string, []byte) {
		return "一些无法匹配规则的页面文字", []byte("png")
	}
	t.Cleanup(func() { desktopScreenScanCapture = oldCapture })
	key, err := desktopUserKey(scope)
	if err != nil {
		t.Fatal(err)
	}
	desktopScanVisionConfigs.Store(key, corelib.MaclawLLMConfig{URL: "https://example.test/v1", Model: "vision-test"})
	defer desktopScanVisionConfigs.Delete(key)
	oldCall := desktopScreenClassify
	desktopScreenClassify = func(ctx context.Context, cfg corelib.MaclawLLMConfig, png []byte) desktopScreenVerdict {
		return desktopScreenVerdict{Waiting: true, OK: true}
	}
	t.Cleanup(func() { desktopScreenClassify = oldCall })
	ask, hold := desktopProactivePaymentHold(context.Background(), scope)
	if !hold || !ask.Takeover {
		t.Fatalf("vision-positive screen did not fire the takeover: hold=%v ask=%+v", hold, ask)
	}
}

func TestScreenScanPaymentNoteSurfacedOnceForTextModel(t *testing.T) {
	scope := screenScanHarness(t, "run-scan-note")
	t.Cleanup(func() { desktopClearScreenPaymentNote(scope.RunID) })
	desktopReadCheckoutPage = func(*browser.BrowserAgentSession) browser.CheckoutPage {
		return browser.CheckoutPage{
			URL:     "https://item.jd.com/10230510530111.html",
			Context: "可口可乐 330ml*24听 商品详情 加入购物车 立即购买",
		}
	}
	stubScreenScan(t, "支付成功\n在线支付：¥75.02\n送至：北京海淀区上地街道上地东路上地佳园8-1-202\n查看订单")

	if _, hold := desktopProactivePaymentHold(context.Background(), scope); hold {
		t.Fatal("payment success screen unexpectedly fired a takeover hold")
	}
	note := desktopConsumeScreenPaymentNote(scope.RunID)
	if !strings.Contains(note, "支付成功") || !strings.Contains(note, "¥75.02") || !strings.Contains(note, "上地佳园") {
		t.Fatalf("expected screen payment note with status/amount/address, got %q", note)
	}
	if again := desktopConsumeScreenPaymentNote(scope.RunID); again != "" {
		t.Fatalf("screen payment note was surfaced twice: %q", again)
	}
	if refusal := desktopPaymentBuyRefusal(scope); !strings.Contains(refusal, "支付成功") {
		t.Fatalf("desktopPaymentBuyRefusal did not guard against double-buy after screen-scan saw 支付成功: %q", refusal)
	}
	if desktopFinishClaimsUnverifiedPayment(scope, "购物成功，订单已支付成功，实付 ¥75.02。") {
		t.Fatal("desktopFinishClaimsUnverifiedPayment rejected a truthful finish backed by host screen-scan 支付成功")
	}
}

func TestScreenScanTextLLMFallbackWorksAcrossArbitraryShopSites(t *testing.T) {
	scope := screenScanHarness(t, "run-scan-text-llm")
	t.Cleanup(func() { desktopClearScreenPaymentNote(scope.RunID) })
	desktopReadCheckoutPage = func(*browser.BrowserAgentSession) browser.CheckoutPage {
		return browser.CheckoutPage{
			URL:     "https://shop.example.jp/checkout",
			Context: "Product details",
		}
	}
	stubScreenScan(t, "Thank you! Your order #JP-998877 has been placed and will arrive Tuesday. Total: $29.99")

	key, err := desktopUserKey(scope)
	if err != nil {
		t.Fatal(err)
	}
	cfg := corelib.MaclawLLMConfig{URL: "https://text-only.test/v1", Model: "text-only-flash"}
	desktopScanVisionConfigs.Store(key, cfg)
	t.Cleanup(func() { desktopScanVisionConfigs.Delete(key) })

	// stubScreenScan returns nil PNG (or a text-only model), so the text-LLM
	// classifier runs on the OCR text without needing site-specific keywords.
	oldTextCall := desktopScreenClassifyText
	called := false
	desktopScreenClassifyText = func(ctx context.Context, _ corelib.MaclawLLMConfig, text string) desktopScreenVerdict {
		called = true
		if strings.Contains(text, "JP-998877") {
			return desktopScreenVerdict{Success: true, OK: true}
		}
		return desktopScreenVerdict{OK: true}
	}
	t.Cleanup(func() { desktopScreenClassifyText = oldTextCall })

	if _, hold := desktopProactivePaymentHold(context.Background(), scope); hold {
		t.Fatal("paid confirmation screen unexpectedly fired takeover")
	}
	if !called {
		t.Fatal("text-only LLM classifier fallback was not called for ambiguous non-keyword site")
	}
	if desktopFinishClaimsUnverifiedPayment(scope, "购物成功，订单已支付成功。") {
		t.Fatal("finish guard rejected payment success verified by general text-LLM classifier")
	}
}

func TestScreenScanCachesFailedVerdictForSameCapture(t *testing.T) {
	scope := screenScanHarness(t, "run-scan-neg-cache")
	key, err := desktopUserKey(scope)
	if err != nil {
		t.Fatal(err)
	}
	cfg := corelib.MaclawLLMConfig{URL: "https://fail-vision.test/v1", Model: "text-only-model"}
	desktopScanVisionConfigs.Store(key, cfg)
	t.Cleanup(func() {
		desktopScanVisionConfigs.Delete(key)
		desktopScreenScans.Delete(key)
		desktopScreenVerdictCache.Delete(key)
	})

	// Seed a cached screen capture at a fixed timestamp.
	t0 := desktopScreenScanEntry{at: time.Now(), text: "desktop wallpaper", png: []byte("png")}
	desktopScreenScans.Store(key, t0)

	calls := 0
	oldClassify := desktopScreenClassify
	desktopScreenClassify = func(ctx context.Context, _ corelib.MaclawLLMConfig, _ []byte) desktopScreenVerdict {
		calls++
		return desktopScreenVerdict{} // OK == false (e.g. model rejects image)
	}
	t.Cleanup(func() { desktopScreenClassify = oldClassify })

	// First call attempts classification and fails.
	v1 := desktopScreenVisionVerdict(context.Background(), scope, t0.text, t0.png)
	if v1.OK || calls != 1 {
		t.Fatalf("first call: ok=%v calls=%d, want ok=false calls=1", v1.OK, calls)
	}
	// Second call on the same capture timestamp must hit the negative cache.
	v2 := desktopScreenVisionVerdict(context.Background(), scope, t0.text, t0.png)
	if v2.OK || calls != 1 {
		t.Fatalf("second call on same scanAt retried failed classifier: ok=%v calls=%d, want calls=1", v2.OK, calls)
	}
	// A fresh capture timestamp must re-evaluate.
	t1 := desktopScreenScanEntry{at: t0.at.Add(1), text: "new screen", png: []byte("png2")}
	desktopScreenScans.Store(key, t1)
	_ = desktopScreenVisionVerdict(context.Background(), scope, t1.text, t1.png)
	if calls != 2 {
		t.Fatalf("fresh scanAt did not re-evaluate: calls=%d, want 2", calls)
	}
}
