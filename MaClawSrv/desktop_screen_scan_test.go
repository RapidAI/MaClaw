package main

import (
	"context"
	"testing"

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
