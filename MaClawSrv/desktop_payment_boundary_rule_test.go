package main

import (
	"context"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/browser"
	"github.com/RapidAI/CodeClaw/corelib/taskengine"
)

// enableDesktopOCR makes the scan pipeline runnable in tests: without OCR
// the capture refuses to shoot at all.
func enableDesktopOCR(t *testing.T) {
	t.Helper()
	old := desktopOCRLines
	if old == nil {
		desktopOCRLines = func(context.Context, []byte) []taskengine.OCRResult { return nil }
	}
	t.Cleanup(func() { desktopOCRLines = old })
}

// One rule, one verdict: the same page text must be judged the same way by
// the page probe and by the screen probe. The two rules disagreed — the
// page rule wanted a labelled total, the screen rule accepted a bare amount
// — so a checkout could be a boundary to one probe and not to the other.
func TestPaymentBoundaryRuleIsTheSameForPageAndScreen(t *testing.T) {
	cases := []struct {
		name string
		text string
		want bool
	}{
		{
			name: "bare amount cashier panel",
			text: "京东支付\n中信银行信用卡(1910)\n钱包余额\n微信支付\n¥3.50\n立即支付\n收货 北京海淀区上地街道",
			want: true,
		},
		{
			name: "embedded JD Pay cashier panel with bottom pay button clipped off-screen",
			text: "item.jd.com/848851.html\n确认订单\n地东路上地佳园8-1-202\n农夫山泉 饮用天然水 550ml*24瓶 ¥33.90\n支付安全保障中\n京东支付 国家贴息\n中信银行信用卡(1910)\n不分期 0利息\n交通银行信用卡(8641)\n更多银行卡\n其他付款方式\n先享后付\n¥33.90",
			want: true,
		},
		{
			name: "product page mentioning installments without cashier panel",
			text: "商品详情 农夫山泉 饮用天然水 ¥33.90\n白条3期免息 先享后付 加入购物车 立即购买",
			want: false,
		},
		{
			name: "completed order detail page showing past payment method",
			text: "订单详情\n订单状态：已完成\n支付方式：京东支付\n中信银行信用卡(1910)\n实付款 ¥33.90",
			want: false,
		},
		{
			name: "labelled order total",
			text: "商品结算\n收货人信息 张三 北京海淀区上地街道\n红牛饮料 500ml\n应付总额 ¥34.50\n立即支付",
			want: true,
		},
		{
			name: "amount without a currency symbol and an address block",
			text: "商品结算\n收货地址 北京市海淀区上地东路 1 号院\n红牛饮料 500ml\n应付总额 34.50元\n立即支付",
			want: true,
		},
		{
			name: "order list is not this run's boundary",
			text: "我的订单\n订单号:12345678901 红牛饮料 应付 ¥34.50 去支付\n订单号:98765432109 面包 应付 ¥10.00 去支付",
			want: false,
		},
		{
			name: "product page",
			text: "商品详情 金银花罗汉果植物茶饮 加入购物车 立即购买",
			want: false,
		},
		{
			name: "payment already done",
			text: "支付成功 感谢您的购买 查看订单 ¥34.50",
			want: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := desktopScreenPaymentBoundary(tc.text); got != tc.want {
				t.Fatalf("screen probe read the boundary as %v, want %v for %q", got, tc.want, tc.text)
			}
			page := browser.CheckoutPage{URL: "https://trade.jd.com/shopping/order/getOrderInfo.action", Context: tc.text}
			if got := desktopOrderPaymentBoundary(page); got != tc.want {
				t.Fatalf("page probe read the boundary as %v, want %v for %q", got, tc.want, tc.text)
			}
		})
	}
}

// A stale screen OCR must not decide that there is no payment page on
// screen. The cached text describes the screen as it was; after an action
// that can change the display it is dropped, so the next judgement reads
// the screen as it is then (JD 2026-12-03 04:08:54: the order page became
// a payment page while the cached text still showed the product page).
func TestScreenScanCacheIsDroppedAfterAScreenAffectingAction(t *testing.T) {
	scope := agentruntime.Scope{TenantID: "tenant-a", UserID: "alice", RunID: "run-scan-stale", InstanceID: "inst-scan-stale"}
	key, err := desktopUserKey(scope)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { desktopScreenScans.Delete(key) })
	enableDesktopOCR(t)

	calls := 0
	old := desktopScreenCaptureOCRText
	desktopScreenCaptureOCRText = func(context.Context, agentruntime.Scope) (string, []byte) {
		calls++
		if calls == 1 {
			return "商品详情 某商品 加入购物车", nil
		}
		return "确认订单\n收货人 张三\n应付总额 ¥3.50\n立即支付", nil
	}
	t.Cleanup(func() { desktopScreenCaptureOCRText = old })

	first, _ := desktopScreenScanCapture(context.Background(), scope)
	if calls != 1 || first == "" {
		t.Fatalf("first scan did not capture: calls=%d text=%q", calls, first)
	}
	// Within the cadence the cached text answers again.
	again, _ := desktopScreenScanCapture(context.Background(), scope)
	if calls != 1 || again != first {
		t.Fatalf("cache did not answer within the cadence: calls=%d text=%q", calls, again)
	}
	// A screen-affecting action drops the cache, so the next judgement reads
	// the screen as it is now.
	desktopInvalidateScreenScan(scope)
	if _, ok := desktopScreenScans.Load(key); ok {
		t.Fatal("the cached screen OCR survived the invalidation")
	}
	fresh, _ := desktopScreenScanCapture(context.Background(), scope)
	if calls != 2 || fresh == first {
		t.Fatalf("the scan did not refresh after the invalidation: calls=%d text=%q", calls, fresh)
	}
	if !desktopScreenPaymentBoundary(fresh) {
		t.Fatalf("the refreshed screen is a payment boundary but the rule says otherwise: %q", fresh)
	}
}

// Which actions drop the cached screen OCR: the ones that can change the
// display. An observation (probe, screenshot, file read) changes nothing.
func TestScreenAffectingActionClassification(t *testing.T) {
	for _, action := range []string{"click", "navigate", "type", "press", "script", "shop_buy", "shop_submit", "publish", "open_screen", "app_run", "wait_until"} {
		if !desktopScreenAffectingAction(action) {
			t.Fatalf("%s can change the display but does not invalidate the screen scan", action)
		}
	}
	for _, action := range []string{"probe", "screenshot", "speculate", "bash", "file_read", "job_status", "cap_list"} {
		if desktopScreenAffectingAction(action) {
			t.Fatalf("%s cannot change the display but invalidates the screen scan", action)
		}
	}
}

// The cached scan must not outlive its own age: an entry older than the
// cadence is re-captured, so the judgement never rests on an old screen.
func TestScreenScanCacheExpires(t *testing.T) {
	scope := agentruntime.Scope{TenantID: "tenant-a", UserID: "alice", RunID: "run-scan-age", InstanceID: "inst-scan-age"}
	key, err := desktopUserKey(scope)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { desktopScreenScans.Delete(key) })
	enableDesktopOCR(t)
	desktopScreenScans.Store(key, desktopScreenScanEntry{at: time.Now().Add(-2 * desktopScreenScanInterval), text: "旧文本"})
	calls := 0
	old := desktopScreenCaptureOCRText
	desktopScreenCaptureOCRText = func(context.Context, agentruntime.Scope) (string, []byte) {
		calls++
		return "新文本", nil
	}
	t.Cleanup(func() { desktopScreenCaptureOCRText = old })
	text, _ := desktopScreenScanCapture(context.Background(), scope)
	if calls != 1 || text != "新文本" {
		t.Fatalf("an expired cache entry was answered instead of a fresh capture: calls=%d text=%q", calls, text)
	}
}

func TestScreenScanTimesOutAndBacksOffWithoutFailingRound(t *testing.T) {
	scope := agentruntime.Scope{TenantID: "tenant-a", UserID: "alice", RunID: "run-scan-timeout", InstanceID: "inst-scan-timeout"}
	key, err := desktopUserKey(scope)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { desktopScreenScans.Delete(key) })
	enableDesktopOCR(t)

	oldTimeout := desktopScreenScanTimeout
	desktopScreenScanTimeout = 40 * time.Millisecond
	t.Cleanup(func() { desktopScreenScanTimeout = oldTimeout })

	calls := 0
	oldCapture := desktopScreenCaptureOCRText
	desktopScreenCaptureOCRText = func(ctx context.Context, _ agentruntime.Scope) (string, []byte) {
		calls++
		<-ctx.Done()
		return "", nil
	}
	t.Cleanup(func() { desktopScreenCaptureOCRText = oldCapture })

	start := time.Now()
	text, _ := desktopScreenScanCapture(context.Background(), scope)
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("screen scan did not respect timeout: took %s", elapsed)
	}
	if text != "" || calls != 1 {
		t.Fatalf("unexpected result after timeout: calls=%d text=%q", calls, text)
	}
	ent, ok := desktopScreenScans.Load(key)
	if !ok {
		t.Fatal("timed-out scan did not record a backoff entry")
	}
	entry := ent.(desktopScreenScanEntry)
	if entry.backoff != desktopScreenScanFailureBackoff {
		t.Fatalf("backoff=%s, want %s", entry.backoff, desktopScreenScanFailureBackoff)
	}
	// Immediate second call hits backoff without re-calling OCR.
	desktopScreenScanCapture(context.Background(), scope)
	if calls != 1 {
		t.Fatalf("backoff did not suppress immediate retry: calls=%d", calls)
	}
}
