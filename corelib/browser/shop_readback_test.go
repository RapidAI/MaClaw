package browser

import (
	"strings"
	"testing"
)

func TestShopSiteAndKind(t *testing.T) {
	cases := map[string][2]string{
		"https://cart.taobao.com/cart.htm":                                   {"taobao", "cart"},
		"https://buyertrade.taobao.com/trade/itemlist/list_bought_items.htm": {"taobao", "orders"},
		"https://order.jd.com/center/list.action":                            {"jd", "orders"},
		"https://trade.jd.com/shopping/order/getOrderInfo.action?cartType=1": {"jd", "review"},
		"https://www.amazon.com/progress-tracker/package":                    {"amazon", "tracking"},
		"https://example.com/":                                               {"", "page"},
	}
	for u, want := range cases {
		rb := ParseShopPage(u, "")
		if rb.Site != want[0] || rb.Kind != want[1] {
			t.Fatalf("%s -> %s/%s", u, rb.Site, rb.Kind)
		}
	}
}

func TestParseShopPageCart(t *testing.T) {
	text := "购物车\n小米 充电宝 20000mAh 快充版\n¥129.00\n数量: 2\n罗技 无线鼠标 M720\n￥ 199.50 x1\n合计: ¥457.50\n"
	rb := ParseShopPage("https://cart.taobao.com/cart.htm", text)
	if len(rb.Lines) != 2 || rb.Lines[0].Price != "¥129.00" || rb.Lines[0].Qty != 2 || !strings.Contains(rb.Lines[0].Title, "充电宝") {
		t.Fatalf("%+v", rb.Lines)
	}
	if rb.Lines[1].Price != "￥199.50" || rb.Lines[1].Qty != 1 || rb.Total != "¥457.50" {
		t.Fatalf("%+v total=%s", rb.Lines[1], rb.Total)
	}
}

func TestParseShopPageSkuRowUsesNameLine(t *testing.T) {
	// JD order pages print "sku qty flag price" as the priced row; the
	// product name sits on the line above. The sku digits are not a title.
	text := "订单号：3699476004466024\n可口可乐 300ml*12瓶 整箱装\n848851 1 0 ¥33.90\nPLUS免运费：¥6.00\n支付成功\n"
	rb := ParseShopPage("https://success.jd.com/success/m_success.action?orderId=3699476004466024", text)
	if len(rb.Lines) == 0 || !strings.Contains(rb.Lines[0].Title, "可口可乐") {
		t.Fatalf("%+v", rb.Lines)
	}
	for _, l := range rb.Lines {
		if !shopTitleish(l.Title) {
			t.Fatalf("digit title leaked: %+v", l)
		}
	}
}

func TestParseShopPageTracking(t *testing.T) {
	text := "订单号 123\nAnker USB-C Cable 6ft\n$12.99\nShipped\n承运: 顺丰 运单号: SF1234567890123 运输中\nTracking ID: TBA987654321000 Amazon Logistics Delivered"
	rb := ParseShopPage("https://www.amazon.com/gp/your-account/order-history", text)
	if rb.Kind != "orders" || len(rb.Lines) != 1 || rb.Lines[0].Status != "Shipped" {
		t.Fatalf("%+v", rb)
	}
	if len(rb.Tracking) != 2 || rb.Tracking[0].Number != "SF1234567890123" || rb.Tracking[0].Carrier != "顺丰" || rb.Tracking[1].Number != "TBA987654321000" {
		t.Fatalf("%+v", rb.Tracking)
	}
}

func TestCompareOffers(t *testing.T) {
	ranked, bad := CompareOffers([]ShopOffer{
		{Site: "jd", Title: "A", Price: "¥1,299.00"},
		{Site: "taobao", Title: "B", Price: "¥1,250", Shipping: "¥60"},
		{Site: "taobao", Title: "C", Price: "1199"},
		{Site: "amazon", Title: "D", Price: "$179.99", Shipping: "$5"},
		{Site: "jd", Title: "E", Price: "面议"},
		{Site: "amazon", Title: "F", Price: "$100", Shipping: "¥5"},
	})
	cny := ranked["CNY"]
	if len(cny) != 3 || cny[0].Title != "C" || cny[1].Title != "A" || cny[2].Landed != 1310 {
		t.Fatalf("%+v", cny)
	}
	if usd := ranked["USD"]; len(usd) != 1 || usd[0].Landed != 184.99 {
		t.Fatalf("%+v", usd)
	}
	if len(bad) != 2 {
		t.Fatalf("bad %+v", bad)
	}
	out := FormatOfferComparison(ranked, bad)
	if !strings.Contains(out, "不同币种未换算") || !strings.Contains(out, "1. [taobao] C") {
		t.Fatal(out)
	}
}

func TestParseShopPagePaymentSuccess(t *testing.T) {
	text := "支付成功\n送至: 北京海淀区上地街道上地东路上 马勇 170****4628\n商品: 共1件\n订单号: 3696476003659609\n实付: ¥45.80\n等待发货\n"
	rb := ParseShopPage("https://trade.jd.com/shopping/orderSuccess?orderId=3696476003659609&channelCode=x", text)
	if rb.Kind != "orders" || rb.PaymentStatus != "支付成功" {
		t.Fatalf("%+v", rb)
	}
	if len(rb.OrderIDs) != 1 || rb.OrderIDs[0] != "3696476003659609" {
		t.Fatalf("order ids %+v", rb.OrderIDs)
	}
	if rb.Address == "" || rb.ItemCount != 1 || rb.Total != "¥45.80" {
		t.Fatalf("%+v", rb)
	}
}

func TestParseShopPagePaymentFailure(t *testing.T) {
	for text, want := range map[string]string{
		"支付失败，请更换支付方式":      "支付失败",
		"订单已取消":             "订单已取消",
		"待付款\n剩余支付时间 29:59": "待付款",
	} {
		if rb := ParseShopPage("https://order.jd.com/center/list.action", text); rb.PaymentStatus != want {
			t.Fatalf("%q -> %+v", text, rb)
		}
	}
}

func TestOrderSuccessSuppressesPersonWallFlagsInScripts(t *testing.T) {
	for _, script := range []string{browserPageFlagsCollectJS, wrapPageScript("return true", "jd.com")} {
		for _, marker := range []string{"order_success: orderSuccess", "mfa: !orderSuccess", "payment_confirm: !orderSuccess"} {
			if !strings.Contains(script, marker) {
				t.Fatalf("script missing %q", marker)
			}
		}
	}
	if !strings.Contains(browserPageFlagsCollectJS, "signedInChrome = /退出登录|已登录/.test(fullText) || orderSuccess") {
		t.Fatal("peek flags do not treat order success as a terminal signed-in state")
	}
	if !strings.Contains(wrapPageScript("return true", "jd.com"), "const signedIn = orderSuccess") {
		t.Fatal("page-script flags do not treat order success as a terminal signed-in state")
	}
}

func TestCashierPendingPaymentRaisesPaymentConfirm(t *testing.T) {
	for _, script := range []string{browserPageFlagsCollectJS, wrapPageScript("return true", "jd.com")} {
		if !strings.Contains(script, "__maclawCashierPageURL() && paymentPendingText") {
			t.Fatal("a cashier page with pending-payment text does not raise payment_confirm")
		}
		if !strings.Contains(script, "host.endsWith('.jd.com')") || !strings.Contains(script, "host.endsWith('.alipay.com')") {
			t.Fatal("the in-page cashier detector no longer covers the Chinese cashier hosts")
		}
	}
}

func TestPaymentFailureIsAStructuredPageFlag(t *testing.T) {
	for _, script := range []string{browserPageFlagsCollectJS, wrapPageScript("return true", "jd.com")} {
		for _, marker := range []string{"const paymentFailed = !orderSuccess", "payment_failed: paymentFailed"} {
			if !strings.Contains(script, marker) {
				t.Fatalf("script missing %q", marker)
			}
		}
	}
}

// The order-center filter tab bar carries 待付款/待发货/待收货 whether or not
// any order has that status. Those occurrences are chrome: an unpaid order's
// list page must not become payment evidence through its own tab bar.
func TestOrderListFilterTabsAreNotPaymentEvidence(t *testing.T) {
	tabs := "我的订单\n全部订单 待付款 待发货 待收货 待评价\n"
	unpaid := tabs + "宿舍用小锅 白色\n¥45.80\n待付款\n订单号: 3696476003659609"
	if rb := ParseShopPage("https://order.jd.com/center/list.action", unpaid); rb.PaymentStatus != "待付款" {
		t.Fatalf("unpaid list page -> %q, want 待付款", rb.PaymentStatus)
	}
	paid := tabs + "宿舍用小锅 白色\n¥45.80\n待发货\n订单号: 3696476003659609"
	if rb := ParseShopPage("https://order.jd.com/center/list.action", paid); rb.PaymentStatus != "待发货" {
		t.Fatalf("paid list page -> %q, want 待发货", rb.PaymentStatus)
	}
	// The same tab bar extracted one word per line is still chrome.
	multiline := "我的订单\n全部订单\n待付款\n待发货\n待收货\n待评价\n宿舍用小锅\n¥45.80\n待发货\n订单号: 3696476003659609"
	if rb := ParseShopPage("https://order.jd.com/center/list.action", multiline); rb.PaymentStatus != "待发货" {
		t.Fatalf("multiline tab bar -> %q, want 待发货", rb.PaymentStatus)
	}
	// The flag scripts apply the same cluster strip before reading evidence.
	for _, script := range []string{browserPageFlagsCollectJS, wrapPageScript("return true", "jd.com")} {
		if !strings.Contains(script, "const orderText =") || !strings.Contains(script, "全部订单|待付款|待发货|待收货|待评价") {
			t.Fatalf("script does not strip the order-center filter tab bar")
		}
		for _, consumer := range []string{"paymentPendingText", "orderSuccess", "paymentFailed"} {
			if !strings.Contains(script, consumer+" = ") && !strings.Contains(script, "const "+consumer) {
				t.Fatalf("script missing %q", consumer)
			}
		}
		if !strings.Contains(script, ".test(orderText)") {
			t.Fatalf("script still reads payment evidence from the unstripped page text")
		}
	}
}

// 下单成功/订单提交成功 only proves the order was created. On pay-after-submit
// pages nothing was paid yet, so it is payment evidence only when the page
// shows no pending-payment cue.
func TestSubmitSuccessAloneIsNotPaymentEvidence(t *testing.T) {
	for text, want := range map[string]string{
		"订单提交成功\n待付款\n剩余支付时间 29:59": "待付款",
		"下单成功\n请在 24 小时内完成支付\n等待付款": "待付款",
		"下单成功\n订单号: 123\n收货地址: 北京":  "下单成功",
		"订单提交成功\n等待发货\n订单号: 124":    "待发货",
	} {
		if rb := ParseShopPage("https://order.jd.com/center/list.action", text); rb.PaymentStatus != want {
			t.Fatalf("%q -> payment_status %q, want %q", text, rb.PaymentStatus, want)
		}
	}
	for _, script := range []string{browserPageFlagsCollectJS, wrapPageScript("return true", "jd.com")} {
		if !strings.Contains(script, "paymentPendingText") || !strings.Contains(script, "下单成功|订单提交成功/.test(") || !strings.Contains(script, "&& !paymentPendingText") {
			t.Fatalf("script still treats bare submit success as payment success")
		}
		// The page-level payment-complete phrases stay unconditional evidence;
		// row-level statuses are gated on the page not being a multi-order list.
		if !strings.Contains(script, "/支付成功|付款成功|payment successful|payment succeeded/i.test(orderText)") {
			t.Fatalf("script lost the unconditional payment-complete evidence")
		}
		if !strings.Contains(script, "const multiOrder = new Set(orderIdClaims).size >= 2") || !strings.Contains(script, "!multiOrder && (/等待发货|待发货|order placed|order confirmed/i.test(orderText)") {
			t.Fatalf("script does not gate row-level statuses on multi-order pages")
		}
	}
}

// Row-level statuses on a multi-order list belong to some order in the list,
// not necessarily the purchase being verified. Only page-level phrases may
// report there; the verification must open the one order's detail page.
func TestMultiOrderListSuppressesRowLevelPaymentStatus(t *testing.T) {
	tabs := "我的订单\n全部订单 待付款 待发货 待收货 待评价\n"
	multi := tabs + "旧商品 收纳箱\n¥99.00\n待发货\n订单号: 1111111111111\n新商品 小锅\n¥45.80\n待付款\n订单号: 2222222222222"
	if rb := ParseShopPage("https://order.jd.com/center/list.action", multi); rb.PaymentStatus != "" {
		t.Fatalf("multi-order list -> %q, want empty (unproven)", rb.PaymentStatus)
	}
	// A single-order list keeps the row-level status of that one order.
	single := tabs + "新商品 小锅\n¥45.80\n待付款\n订单号: 2222222222222"
	if rb := ParseShopPage("https://order.jd.com/center/list.action", single); rb.PaymentStatus != "待付款" {
		t.Fatalf("single-order list -> %q, want 待付款", rb.PaymentStatus)
	}
	// Page-level success is evidence even with several orders in the text.
	successPage := "支付成功\n订单号: 2222222222222\n实付: ¥45.80\n推荐订单 订单号: 1111111111111"
	if rb := ParseShopPage("https://trade.jd.com/shopping/orderSuccess?orderId=2222222222222", successPage); rb.PaymentStatus != "支付成功" {
		t.Fatalf("success page -> %q, want 支付成功", rb.PaymentStatus)
	}
}

// The review page readback must carry the facts the model needs to decide:
// the final control exists, the payable amount, and how many items are about
// to be settled. A bare kind label is what misled the JD run into treating
// the review page as a finished orders list.
func TestParseShopPageReviewFacts(t *testing.T) {
	text := "填写并核对订单信息\n收货人: 马勇 北京海淀区\n可口可乐 300ml\n¥33.90 x1\n应付总额: ¥40.20\n提交订单\n"
	rb := ParseShopPage("https://trade.jd.com/shopping/order/getOrderInfo.action?cartType=1", text)
	if rb.Kind != "review" {
		t.Fatalf("kind = %q", rb.Kind)
	}
	if !rb.SubmitControl {
		t.Fatal("submit control fact missing")
	}
	if rb.PayableTotal != "¥40.20" {
		t.Fatalf("payable = %q", rb.PayableTotal)
	}
	if rb.CheckoutControl {
		t.Fatal("review page must not report a cart settlement control")
	}
}

func TestParseShopPageCartSelectedCount(t *testing.T) {
	text := "购物车\n可口可乐 300ml\n¥33.90\n已选 3 件\n合计: ¥101.70\n去结算(3)\n"
	rb := ParseShopPage("https://cart.jd.com/cart_index", text)
	if rb.Kind != "cart" || rb.SelectedCount != 3 {
		t.Fatalf("kind=%q selected=%d", rb.Kind, rb.SelectedCount)
	}
	if !rb.CheckoutControl {
		t.Fatal("cart page must report the settlement control fact")
	}
	if rb.SubmitControl {
		t.Fatal("cart page must not report a final submit control")
	}
}
