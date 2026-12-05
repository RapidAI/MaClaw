package main

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/browser"
)

// The receipt states what THIS purchase was. The 2026-12-05 JD receipt
// rendered the whole order list - and the delivery address priced like an
// item - as the 「订单核对」 table of a single drink, because the host
// dumped every priced row of the page the verification run happened to
// read. A cart is never an order, and a list of orders is never this one.
func TestOrderSummaryIsScopedToOneOrder(t *testing.T) {
	run := "run-order-summary-scope"
	finishRunSteps(t, run)
	paymentFinishEpisode(t, run, "order_success")
	scope := agentruntime.Scope{RunID: run}

	// The order list the verification run read: one row per past order,
	// with the delivery address priced like a product.
	list := []browser.ShopLine{
		{Title: "红牛瞬湃乐维生素电解质饮料 500ml*1瓶 椰子菠萝味电解质水", Price: "¥6.51"},
		{Title: "马勇北京海淀区上地街道上地东路上地佳园8-1-202", Price: "¥28.91"},
		{Title: "清风有芯卷纸 金装4层140克*27卷", Price: "¥35.41"},
	}
	desktopNoteOrderReadback(scope, browser.ShopReadback{Kind: "orders", PaymentStatus: "支付成功", Lines: list})
	if sum := desktopOrderSummaryFor(run); sum != "" {
		t.Fatalf("an order list must not be rendered as this order: %q", sum)
	}

	// The cart the same account had open: never an order either.
	desktopNoteOrderReadback(scope, browser.ShopReadback{Kind: "cart", Lines: list})
	if sum := desktopOrderSummaryFor(run); sum != "" {
		t.Fatalf("a cart must not be rendered as this order: %q", sum)
	}

	// The order detail page: one order, one product. That is this purchase.
	desktopNoteOrderReadback(scope, browser.ShopReadback{
		Kind:          "orders",
		OrderIDs:      []string{"3703476005995962"},
		PaymentStatus: "支付成功",
		Address:       "北京市海淀区上地东路 13800000000",
		Lines: []browser.ShopLine{
			{Title: "红牛瞬湃乐维生素电解质饮料 500ml*1瓶 椰子菠萝味电解质水", Price: "¥6.51"},
			{Title: "红牛瞬湃乐维生素电解质饮料 500ml*1瓶 椰子菠萝味电解质水", Price: "¥6.51"},
			{Title: "北京市海淀区上地东路 13800000000", Price: "¥6.51"},
		},
		Total: "¥6.51",
	})
	sum := desktopOrderSummaryFor(run)
	for _, want := range []string{"3703476005995962", "红牛瞬湃乐维生素电解质饮料", "支付成功"} {
		if !strings.Contains(sum, want) {
			t.Fatalf("summary missing %q: %q", want, sum)
		}
	}
	if strings.Count(sum, "红牛瞬湃乐维生素电解质饮料") != 1 {
		t.Fatalf("a product listed twice must appear once: %q", sum)
	}
	if strings.Contains(sum, "| 商品 | 北京市海淀区") {
		t.Fatalf("the delivery address must not be rendered as a product: %q", sum)
	}

	// A long digit run in a product title is a SKU, not a phone number.
	desktopNoteOrderReadback(scope, browser.ShopReadback{
		Kind:     "orders",
		OrderIDs: []string{"ORDER-9"},
		Lines:    []browser.ShopLine{{Title: "英伟达容天DGX Spark GB10 铭瑄 123456789012", Price: "¥38804.01"}},
	})
	sum = desktopOrderSummaryFor(run)
	if !strings.Contains(sum, "DGX Spark") {
		t.Fatalf("a long digit run must not drop the product: %q", sum)
	}
}

// The page the 2026-12-05 receipt really read: the JD order centre
// (order.jd.com). The parser calls it a review page - it carries the same
// 应付总额/收货 wording - and its newest order is the one just paid, so
// the page-level payment status says 支付成功. Its 22 priced rows are the
// account's other orders, and the receipt rendered them all as what the
// person had bought. Three facts give it away and each one alone must
// refuse the page.
func TestOrderSummaryRefusesTheOrderCentrePage(t *testing.T) {
	run := "run-order-summary-order-centre"
	finishRunSteps(t, run)
	paymentFinishEpisode(t, run, "order_success")
	scope := agentruntime.Scope{RunID: run}

	rows := []browser.ShopLine{
		{Title: "红牛瞬湃乐维生素电解质饮料 500ml*1瓶 椰子菠萝味电解质水", Price: "¥6.51"},
		{Title: "马勇北京海淀区上地街道上地东路上地佳园8-1-202", Price: "¥28.91"},
		{Title: "英伟达容天DGX Spark GB10 BlackwelNVIDIA GB10 2TB桌面AI算力主机", Price: "¥38804.01"},
	}

	// The page as it was read: the newest order is paid, and the rows
	// carry the order statuses the list shows.
	desktopNoteOrderReadback(scope, browser.ShopReadback{
		Kind:          "review",
		PaymentStatus: "支付成功",
		SubmitControl: true,
		Lines: []browser.ShopLine{
			{Title: rows[0].Title, Price: rows[0].Price, Status: "待发货"},
			{Title: rows[1].Title, Price: rows[1].Price, Status: "已签收"},
			{Title: rows[2].Title, Price: rows[2].Price, Status: "交易成功"},
		},
	})
	if sum := desktopOrderSummaryFor(run); sum != "" {
		t.Fatalf("the order centre must not be rendered as this order: %q", sum)
	}

	// The same page without the row statuses: the paid status alone says
	// the payment belongs to one row, not to the page.
	desktopNoteOrderReadback(scope, browser.ShopReadback{
		Kind:          "review",
		PaymentStatus: "支付成功",
		SubmitControl: true,
		Lines:         rows,
	})
	if sum := desktopOrderSummaryFor(run); sum != "" {
		t.Fatalf("a paid multi-row page must not be rendered as this order: %q", sum)
	}

	// The same page with no paid status either: the rows still carry the
	// order statuses of several orders.
	desktopNoteOrderReadback(scope, browser.ShopReadback{
		Kind:  "review",
		Lines: []browser.ShopLine{{Title: rows[0].Title, Price: rows[0].Price, Status: "待发货"}, {Title: rows[2].Title, Price: rows[2].Price, Status: "交易成功"}},
	})
	if sum := desktopOrderSummaryFor(run); sum != "" {
		t.Fatalf("an order list with statuses must not be rendered: %q", sum)
	}

	// A cart page read as a review page: 去结算 is a cart's button, and a
	// cart is never an order.
	desktopNoteOrderReadback(scope, browser.ShopReadback{
		Kind:            "review",
		CheckoutControl: true,
		Lines:           rows,
	})
	if sum := desktopOrderSummaryFor(run); sum != "" {
		t.Fatalf("a cart page must not be rendered as this order: %q", sum)
	}
}

// A page with exactly one priced row is this purchase's own detail: an
// order list shows every order, so a one-row order page is the order being
// verified, or an account that holds exactly one order. The receipt keeps
// it. The residual risk - a list whose only row is somebody else's order -
// is accepted on purpose: refusing every one-row page would strip the item
// line from the common single-item purchase.
func TestOrderSummaryKeepsASingleRowPage(t *testing.T) {
	run := "run-order-summary-single-row"
	finishRunSteps(t, run)
	paymentFinishEpisode(t, run, "order_success")
	scope := agentruntime.Scope{RunID: run}

	desktopNoteOrderReadback(scope, browser.ShopReadback{
		Kind:          "orders",
		PaymentStatus: "支付成功",
		Lines: []browser.ShopLine{
			{Title: "红牛瞬湃乐维生素电解质饮料 500ml*1瓶 椰子菠萝味电解质水", Price: "¥6.51"},
		},
	})
	sum := desktopOrderSummaryFor(run)
	if !strings.Contains(sum, "红牛瞬湃乐维生素电解质饮料") || !strings.Contains(sum, "¥6.51") {
		t.Fatalf("a one-row order page must still be rendered: %q", sum)
	}
}

// The one multi-row page that may be rendered: the confirm page of this
// purchase. It offers the submit control and carries no order status, no
// shipment and no paid order of its own.
func TestOrderSummaryKeepsTheConfirmPageOfThisPurchase(t *testing.T) {
	run := "run-order-summary-confirm"
	finishRunSteps(t, run)
	paymentFinishEpisode(t, run, "order_success")
	scope := agentruntime.Scope{RunID: run}

	desktopNoteOrderReadback(scope, browser.ShopReadback{
		Kind:          "review",
		SubmitControl: true,
		PayableTotal:  "¥29.80",
		Lines: []browser.ShopLine{
			{Title: "机械键盘", Qty: 1, Price: "¥19.90"},
			{Title: "鼠标垫", Qty: 2, Price: "¥4.95"},
		},
		Total: "¥29.80",
	})
	sum := desktopOrderSummaryFor(run)
	for _, want := range []string{"机械键盘 ×1 ¥19.90", "鼠标垫 ×2 ¥4.95"} {
		if !strings.Contains(sum, want) {
			t.Fatalf("summary missing %q: %q", want, sum)
		}
	}
}
