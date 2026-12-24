package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/browser"
)

// jdOrderListText is JD's order centre as it really renders: the order
// number sits on the line BELOW its label, and every past order of the
// account has its own card. The same drink was bought twice here, two days
// apart, which is exactly the ambiguity a receipt must resolve.
const jdOrderListText = `订单中心
全部
待付款
待收货/使用
已完成
已取消
待评价
退款/售后
订单详情
金额
物流信息
操作
2026-12-06 07:17:14
订单号：
3704000000000023
京喜自营官方店
待发货
风味花果茶蓝莓汁果味饮料 蓝莓汁360ml*1瓶
共
1
件
¥1.80
在线支付
张三 北京市海淀区示例小区 1 号楼 101
订单详情
立即购买
删除订单
2026-12-04 19:54:51
订单号：
3702000000000006
京喜自营官方店
已取消
风味花果茶蓝莓汁果味饮料 蓝莓汁360ml*1瓶
共
1
件
¥1.80
在线支付
张三 北京市海淀区示例小区 1 号楼 101
订单详情
立即购买
删除订单
`

// desktopOrderListEpisode is the payment episode of Bot 5 (2026-12-06):
// the payment step was held at 07:14:45 and it was one bottle of the
// drink.
func desktopOrderListEpisode(t *testing.T, scope agentruntime.Scope, title string) {
	t.Helper()
	episode, ok := desktopPaymentEpisodeFor(scope)
	if !ok {
		t.Fatal("no payment episode")
	}
	episode.CreatedAt = time.Date(2026, 12, 6, 7, 14, 45, 0, time.Local)
	episode.Items = []desktopPaymentEpisodeItem{{Title: title}}
	desktopStorePaymentEpisode(scope, episode)
}

// An order centre lists every past order of the account. The receipt of
// this purchase must name THIS order, not the list, and it must carry the
// order number at all (Bot 5, 2026-12-06: the receipt said 「订单号 未显示」
// while the page had the number in front of it).
func TestOrderListNarrowsToThisPurchase(t *testing.T) {
	run := "run-order-list-narrow"
	finishRunSteps(t, run)
	scope := paymentFinishEpisode(t, run, "")
	desktopOrderListEpisode(t, scope, "风味花果茶蓝莓汁果味饮料 蓝莓汁360ml*1瓶")

	rb := browser.ParseShopPage("https://order.jd.com/center/list.action", jdOrderListText)
	if len(rb.Orders) != 2 {
		t.Fatalf("the order list must be read as two orders: %+v", rb.Orders)
	}
	narrowed := desktopNarrowOrderListToPurchase(scope, rb)
	if len(narrowed.OrderIDs) != 1 || narrowed.OrderIDs[0] != "3704000000000023" {
		t.Fatalf("narrowed order numbers=%v", narrowed.OrderIDs)
	}
	if len(narrowed.Lines) != 1 || !strings.Contains(narrowed.Lines[0].Title, "风味花果茶") || narrowed.Lines[0].Price != "¥1.80" {
		t.Fatalf("narrowed lines=%+v", narrowed.Lines)
	}

	// The receipt of this purchase carries its own order number.
	desktopNoteOrderReadback(scope, narrowed)
	sum := desktopOrderSummaryFor(run)
	if !strings.Contains(sum, "3704000000000023") {
		t.Fatalf("receipt missing the order number: %q", sum)
	}
	if strings.Contains(sum, "3702000000000006") {
		t.Fatalf("receipt carries another order: %q", sum)
	}
}

// A list that is not about this purchase stays a list, and a list is never
// the receipt of one order (the 2026-12-05 guard).
func TestOrderListStaysAListWithoutThisPurchase(t *testing.T) {
	run := "run-order-list-refused"
	finishRunSteps(t, run)
	scope := paymentFinishEpisode(t, run, "")
	rb := browser.ParseShopPage("https://order.jd.com/center/list.action", jdOrderListText)

	// Another run may not claim one of the account's orders.
	other := scope
	other.RunID = run + "-other"
	if got := desktopNarrowOrderListToPurchase(other, rb); len(got.Orders) != len(rb.Orders) {
		t.Fatalf("another run must not narrow the list: %+v", got.Orders)
	}

	// A purchase this list does not contain stays a list too.
	desktopOrderListEpisode(t, scope, "清风有芯卷纸 金装4层140克*27卷")
	if got := desktopNarrowOrderListToPurchase(scope, rb); len(got.Orders) != len(rb.Orders) {
		t.Fatalf("a list without this purchase must not be narrowed: %+v", got.Orders)
	}
	desktopNoteOrderReadback(scope, rb)
	if sum := desktopOrderSummaryFor(run); sum != "" {
		t.Fatalf("an order list must not be rendered as this order: %q", sum)
	}
}

// A cart button printed around the order list is the page's chrome, not
// this order's: the receipt of one order must not be refused because of it.
func TestOrderListNarrowingDropsThePageChrome(t *testing.T) {
	run := "run-order-list-chrome"
	finishRunSteps(t, run)
	scope := paymentFinishEpisode(t, run, "")
	desktopOrderListEpisode(t, scope, "风味花果茶蓝莓汁果味饮料 蓝莓汁360ml*1瓶")
	text := strings.Replace(jdOrderListText, "订单中心", "购物车 去结算\n订单中心", 1)
	rb := browser.ParseShopPage("https://order.jd.com/center/list.action", text)
	if !rb.CheckoutControl {
		t.Fatal("setup: the page must carry the cart button")
	}
	narrowed := desktopNarrowOrderListToPurchase(scope, rb)
	if narrowed.CheckoutControl || narrowed.SubmitControl {
		t.Fatalf("the narrowed order kept the page chrome: %+v", narrowed)
	}
	desktopNoteOrderReadback(scope, narrowed)
	if sum := desktopOrderSummaryFor(run); !strings.Contains(sum, "3704000000000023") {
		t.Fatalf("receipt missing the order number: %q", sum)
	}
}

// Two orders of the same product inside the payment window are ambiguous:
// neither may be picked.
func TestOrderListRefusesAnAmbiguousMatch(t *testing.T) {
	run := "run-order-list-ambiguous"
	finishRunSteps(t, run)
	scope := paymentFinishEpisode(t, run, "")
	desktopOrderListEpisode(t, scope, "风味花果茶蓝莓汁果味饮料 蓝莓汁360ml*1瓶")
	text := strings.Replace(jdOrderListText, "2026-12-04 19:54:51", "2026-12-06 08:10:00", 1)
	rb := browser.ParseShopPage("https://order.jd.com/center/list.action", text)
	if got := desktopNarrowOrderListToPurchase(scope, rb); len(got.Orders) != 2 {
		t.Fatalf("two matching orders must stay ambiguous: %+v", got.Orders)
	}
}

// Without the product the episode does not know what this payment was
// for: an order of another shop must not be claimed as this purchase's.
func TestOrderListNeedsThePurchaseItself(t *testing.T) {
	run := "run-order-list-no-product"
	finishRunSteps(t, run)
	scope := paymentFinishEpisode(t, run, "")
	episode, ok := desktopPaymentEpisodeFor(scope)
	if !ok {
		t.Fatal("no payment episode")
	}
	episode.CreatedAt = time.Date(2026, 12, 6, 7, 14, 45, 0, time.Local)
	episode.Items = nil
	desktopStorePaymentEpisode(scope, episode)
	rb := browser.ParseShopPage("https://order.jd.com/center/list.action", jdOrderListText)
	if got := desktopNarrowOrderListToPurchase(scope, rb); len(got.Orders) != len(rb.Orders) {
		t.Fatalf("a purchase without a known product must not narrow: %+v", got.Orders)
	}
}

// An order that prints no time is not evidence against: the product
// decides, and the time only rules orders out.
func TestOrderListNarrowsAnOrderWithoutATime(t *testing.T) {
	run := "run-order-list-no-time"
	finishRunSteps(t, run)
	scope := paymentFinishEpisode(t, run, "")
	desktopOrderListEpisode(t, scope, "风味花果茶蓝莓汁果味饮料 蓝莓汁360ml*1瓶")
	text := strings.Replace(jdOrderListText, "2026-12-06 07:17:14\n订单号：\n3704000000000023", "订单号：\n3704000000000023", 1)
	rb := browser.ParseShopPage("https://order.jd.com/center/list.action", text)
	narrowed := desktopNarrowOrderListToPurchase(scope, rb)
	if len(narrowed.OrderIDs) != 1 || narrowed.OrderIDs[0] != "3704000000000023" {
		t.Fatalf("narrowed order numbers=%v", narrowed.OrderIDs)
	}
}

// The page's own payment status is stronger than one order's row status,
// and the affordance belongs to the order, not to the page.
func TestOrderListKeepsThePagePaymentStatus(t *testing.T) {
	run := "run-order-list-page-status"
	finishRunSteps(t, run)
	scope := paymentFinishEpisode(t, run, "")
	desktopOrderListEpisode(t, scope, "风味花果茶蓝莓汁果味饮料 蓝莓汁360ml*1瓶")
	text := strings.Replace(jdOrderListText, "订单中心", "支付成功\n订单中心", 1)
	rb := browser.ParseShopPage("https://order.jd.com/center/list.action", text)
	if rb.PaymentStatus != "支付成功" {
		t.Fatalf("setup: page status=%q", rb.PaymentStatus)
	}
	narrowed := desktopNarrowOrderListToPurchase(scope, rb)
	if narrowed.PaymentStatus != "支付成功" {
		t.Fatalf("the page status must win: %q", narrowed.PaymentStatus)
	}
	if !strings.Contains(narrowed.Next, "report the order number") {
		t.Fatalf("next=%q", narrowed.Next)
	}
}

// Reproduces the 2026-12-24 Bot 2 JD incident: shop_pick recorded the real
// drink title, shop_buy read JD's price-only document.title ("¥1.8 | ¥3.8").
// The payment episode must preserve the picked product title so post-payment
// order-list readback narrows to the paid order and closes the episode as
// succeeded instead of unverified.
func TestOrderListNarrowsAndVerifiesAfterPriceOnlyBuyTitle(t *testing.T) {
	oldLedger := desktopLedgerDir
	dir := t.TempDir()
	desktopLedgerDir = func() string { return dir }
	originRun := "run-jd-origin-price-title"
	verifyRun := "run-jd-verify-price-title"
	desktopBoughtProducts.Delete(originRun)
	t.Cleanup(func() {
		desktopLedgerDir = oldLedger
		desktopBoughtProducts.Delete(originRun)
		for _, id := range []string{originRun, verifyRun} {
			desktopLedgerRunKeys.Delete(id)
			browser.ClearRunCheckoutCommit(id)
			desktopOrderSnapshotClear(id)
		}
	})

	origin := agentruntime.Scope{TenantID: "t-price-title", UserID: "u-price-title", InstanceID: "inst-price-title", RunID: originRun}
	verify := origin
	verify.RunID = verifyRun

	desktopRememberPickedProduct(originRun, "风味花果茶蓝莓汁果味饮料 360ml*1瓶", "¥1.80")
	desktopRememberBoughtProduct(originRun, "¥1.8 | ¥3.8", "¥1.80")
	desktopBeginManualPaymentEpisode(origin)

	episode, ok := desktopPaymentEpisodeFor(origin)
	if !ok || len(episode.Items) != 1 || episode.Items[0].Title != "风味花果茶蓝莓汁果味饮料 360ml*1瓶" {
		t.Fatalf("episode items=%+v", episode.Items)
	}
	episode.CreatedAt = time.Date(2026, 12, 6, 7, 14, 45, 0, time.Local)
	episode.State = desktopPaymentVerifying
	episode.ContinuationRun = verifyRun
	desktopStorePaymentEpisode(verify, episode)

	rb := browser.ParseShopPage("https://order.jd.com/center/list.action", jdOrderListText)
	narrowed := desktopNarrowOrderListToPurchase(verify, rb)
	if len(narrowed.OrderIDs) != 1 || narrowed.OrderIDs[0] != "3704000000000023" {
		t.Fatalf("narrowed order numbers=%v", narrowed.OrderIDs)
	}
	desktopObservePaymentReadback(verify, narrowed)
	after, ok := desktopPaymentEpisodeFor(verify)
	if !ok || after.State != desktopPaymentSucceeded {
		t.Fatalf("payment episode must close as succeeded, got state=%q evidence=%q", after.State, after.Evidence)
	}
}

// On a new shopping site whose order titles are rephrased, timestamps are
// localized/relative, and status wording is outside the fixed vocabulary
// (e.g. Amazon "Preparing for shipment" or Taobao "买家已付款"), the semantic
// LLM fallback narrows the order list and verifies the payment outcome.
func TestOrderListSemanticLLMFallbackForArbitraryShopSite(t *testing.T) {
	run := "run-order-list-semantic-llm"
	finishRunSteps(t, run)
	scope := paymentFinishEpisode(t, run, "")
	desktopOrderListEpisode(t, scope, "Organic Fruit Tea Drink")

	oldMatch := desktopMatchOrderListLLM
	oldStatus := desktopClassifyOrderPaymentStatus
	t.Cleanup(func() {
		desktopMatchOrderListLLM = oldMatch
		desktopClassifyOrderPaymentStatus = oldStatus
	})
	matchCalls := 0
	desktopMatchOrderListLLM = func(_ agentruntime.Scope, _ desktopPaymentEpisode, orders []browser.ShopOrder) (int, bool) {
		matchCalls++
		if len(orders) != 2 {
			t.Fatalf("expected 2 orders, got %d", len(orders))
		}
		return 0, true
	}
	statusCalls := 0
	desktopClassifyOrderPaymentStatus = func(_ agentruntime.Scope, rb browser.ShopReadback) (desktopPaymentEpisodeState, bool) {
		statusCalls++
		if rb.PaymentStatus != "Preparing for shipment" {
			t.Fatalf("unexpected status passed to semantic classifier: %q", rb.PaymentStatus)
		}
		return desktopPaymentSucceeded, true
	}

	rb := browser.ShopReadback{
		Site: "shop.example.com",
		Kind: "orders",
		Orders: []browser.ShopOrder{
			{
				ID:            "ORD-2026-NEW",
				Time:          "Just now",
				PaymentStatus: "Preparing for shipment",
				Total:         "$1.80",
				Items:         []browser.ShopLine{{Title: "Blueberry Herbal Tea 360ml", Price: "$1.80"}},
			},
			{
				ID:            "ORD-2026-OLD",
				Time:          "2 days ago",
				PaymentStatus: "Delivered",
				Total:         "$12.00",
				Items:         []browser.ShopLine{{Title: "USB-C Cable 2m", Price: "$12.00"}},
			},
		},
		OrderIDs: []string{"ORD-2026-NEW", "ORD-2026-OLD"},
	}

	narrowed := desktopNarrowOrderListToPurchase(scope, rb)
	if matchCalls != 1 {
		t.Fatalf("expected semantic order matcher to be called once, got %d", matchCalls)
	}
	if len(narrowed.OrderIDs) != 1 || narrowed.OrderIDs[0] != "ORD-2026-NEW" {
		t.Fatalf("expected semantic narrowing to ORD-2026-NEW, got %v", narrowed.OrderIDs)
	}

	desktopObservePaymentReadback(scope, narrowed)
	if statusCalls != 1 {
		t.Fatalf("expected semantic status classifier to be called once, got %d", statusCalls)
	}
	after, ok := desktopPaymentEpisodeFor(scope)
	if !ok || after.State != desktopPaymentSucceeded {
		t.Fatalf("expected episode closed as succeeded, got state=%q evidence=%q", after.State, after.Evidence)
	}
}

// Regression (Bot 3 run_2acb3af2 2026-12-24): after a restart during payment
// verification, the model inspected https://order.jd.com/center/list.action
// via script/bash OCR and never called shop_readback. Because ParseShopPage
// clears top-level PaymentStatus on multi-order pages, proactive page scan
// previously ignored the order list and the episode settled as unverified.
// Proactive page scan must narrow the multi-order list to this purchase and
// close the verifying episode as succeeded.
func TestProactivePaymentHoldNarrowsMultiOrderListWithoutShopReadback(t *testing.T) {
	oldLedger := desktopLedgerDir
	tmpDir := t.TempDir()
	desktopLedgerDir = func() string { return tmpDir }
	originRun := "run-proactive-narrow-origin"
	verifyRun := "run-proactive-narrow-verify"
	desktopBoughtProducts.Delete(originRun)
	t.Cleanup(func() {
		desktopLedgerDir = oldLedger
		desktopBoughtProducts.Delete(originRun)
		for _, id := range []string{originRun, verifyRun} {
			desktopLedgerRunKeys.Delete(id)
			browser.ClearRunCheckoutCommit(id)
			desktopOrderSnapshotClear(id)
		}
	})

	origin := agentruntime.Scope{TenantID: "t-proactive", UserID: "u-proactive", InstanceID: "inst-proactive", RunID: originRun}
	verify := origin
	verify.RunID = verifyRun

	desktopRememberPickedProduct(originRun, "风味花果茶蓝莓汁果味饮料 360ml*1瓶", "¥1.80")
	desktopRememberBoughtProduct(originRun, "风味花果茶蓝莓汁果味饮料 360ml*1瓶", "¥1.80")
	desktopBeginManualPaymentEpisode(origin)
	episode, ok := desktopPaymentEpisodeFor(origin)
	if !ok || len(episode.Items) != 1 {
		t.Fatalf("expected payment episode with item, got ok=%v items=%+v", ok, episode.Items)
	}
	episode.CreatedAt = time.Date(2026, 12, 6, 7, 14, 45, 0, time.Local)
	episode.State = desktopPaymentVerifying
	episode.ContinuationRun = verifyRun
	desktopStorePaymentEpisode(verify, episode)

	prevPage := desktopReadCheckoutPage
	t.Cleanup(func() { desktopReadCheckoutPage = prevPage })
	desktopReadCheckoutPage = func(*browser.BrowserAgentSession) browser.CheckoutPage {
		return browser.CheckoutPage{
			URL:     "https://order.jd.com/center/list.action",
			Context: jdOrderListText,
		}
	}

	desktopProactivePaymentHold(context.Background(), verify)

	after, ok := desktopPaymentEpisodeFor(verify)
	if !ok || after.State != desktopPaymentSucceeded {
		t.Fatalf("proactive page scan must narrow multi-order list and close episode as succeeded, got state=%q evidence=%q", after.State, after.Evidence)
	}
}

func TestProactivePaymentHoldDeduplicatesUnchangedOrderListPage(t *testing.T) {
	oldLedger := desktopLedgerDir
	tmpDir := t.TempDir()
	desktopLedgerDir = func() string { return tmpDir }
	originRun := "run-proactive-dedupe-origin"
	verifyRun := "run-proactive-dedupe-verify"
	desktopBoughtProducts.Delete(originRun)
	t.Cleanup(func() {
		desktopLedgerDir = oldLedger
		desktopBoughtProducts.Delete(originRun)
		for _, id := range []string{originRun, verifyRun} {
			desktopLedgerRunKeys.Delete(id)
			browser.ClearRunCheckoutCommit(id)
			desktopOrderSnapshotClear(id)
		}
	})

	origin := agentruntime.Scope{TenantID: "t-dedupe", UserID: "u-dedupe", InstanceID: "inst-dedupe", RunID: originRun}
	verify := origin
	verify.RunID = verifyRun

	desktopRememberPickedProduct(originRun, "Completely Different Item", "¥9.99")
	desktopRememberBoughtProduct(originRun, "Completely Different Item", "¥9.99")
	desktopBeginManualPaymentEpisode(origin)
	episode, ok := desktopPaymentEpisodeFor(origin)
	if !ok {
		t.Fatalf("expected payment episode")
	}
	episode.State = desktopPaymentVerifying
	episode.ContinuationRun = verifyRun
	desktopStorePaymentEpisode(verify, episode)

	oldMatch := desktopMatchOrderListLLM
	t.Cleanup(func() { desktopMatchOrderListLLM = oldMatch })
	matchCalls := 0
	desktopMatchOrderListLLM = func(_ agentruntime.Scope, _ desktopPaymentEpisode, _ []browser.ShopOrder) (int, bool) {
		matchCalls++
		return -1, false
	}

	prevPage := desktopReadCheckoutPage
	t.Cleanup(func() { desktopReadCheckoutPage = prevPage })
	desktopReadCheckoutPage = func(*browser.BrowserAgentSession) browser.CheckoutPage {
		return browser.CheckoutPage{
			URL:     "https://order.jd.com/center/list.action",
			Context: jdOrderListText,
		}
	}

	desktopProactivePaymentHold(context.Background(), verify)
	desktopProactivePaymentHold(context.Background(), verify)
	if matchCalls != 1 {
		t.Fatalf("expected unchanged order list page to invoke semantic matcher once, got %d", matchCalls)
	}
}
