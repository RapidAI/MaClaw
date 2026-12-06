package main

import (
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
