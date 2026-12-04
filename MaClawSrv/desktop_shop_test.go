package main

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/browser"
)

func TestDesktopShopActionsAreReadOnlyVocabulary(t *testing.T) {
	for _, a := range []string{"shop_readback", "shop_compare_offers"} {
		if !desktopActionAllowed(a) || !desktopPlanActionAllowed(a) {
			t.Fatalf("%s must be allowed in execute and plan", a)
		}
	}
}

func TestDesktopShopPickIsExecuteOnly(t *testing.T) {
	if !desktopActionAllowed("shop_pick") {
		t.Fatal("shop_pick must be allowed in execute")
	}
	if desktopPlanActionAllowed("shop_pick") {
		t.Fatal("shop_pick must not run in plan")
	}
}

func TestDesktopShopBuyIsExecuteOnlyAndClearsPage(t *testing.T) {
	if !desktopActionAllowed("shop_buy") {
		t.Fatal("shop_buy must be allowed in execute")
	}
	if desktopPlanActionAllowed("shop_buy") {
		t.Fatal("shop_buy must not run in plan")
	}
	if !desktopNeedsClearPage("shop_buy") {
		t.Fatal("shop_buy changes the page like a click")
	}
}

func TestDesktopShopBuyText(t *testing.T) {
	spec := desktopShopBuyText(browser.ShopBuyResult{
		Product: "风味花果茶蓝莓汁", Price: "¥1.80", NeedSpec: true,
		SpecGroups: []browser.ShopSpecGroup{{Name: "口味", Options: []string{"蓝莓", "芒果"}}},
		Found:      []string{"立即购买", "加入购物车"},
	})
	for _, want := range []string{"pick a variant first", "口味", "蓝莓 / 芒果", "加入购物车"} {
		if !strings.Contains(spec, want) {
			t.Fatalf("spec text %q missing %q", spec, want)
		}
	}
	out := desktopShopBuyText(browser.ShopBuyResult{
		Product: "风味花果茶蓝莓汁", Price: "¥1.80", Clicked: "立即购买",
		PageURL: "https://item.jd.com/1.html", LandedURL: "https://trade.jd.com/shopping/order/getOrderInfo.action",
	})
	for _, want := range []string{"clicked: 立即购买", "trade.jd.com"} {
		if !strings.Contains(out, want) {
			t.Fatalf("buy text %q missing %q", out, want)
		}
	}
}

func TestDesktopShopCompareOffers(t *testing.T) {
	out, err := desktopShopCompareOffers(map[string]any{"offers": []any{
		map[string]any{"site": "jd", "title": "A", "price": "¥10"},
		map[string]any{"site": "taobao", "title": "B", "price": "¥8", "shipping": "¥1"},
	}})
	if err != nil || !strings.Contains(out, "1. [taobao] B") {
		t.Fatalf("%v %s", err, out)
	}
	if _, err := desktopShopCompareOffers(map[string]any{}); err == nil {
		t.Fatal("empty offers must fail")
	}
}

func TestDesktopShopReadbackNilSession(t *testing.T) {
	if _, err := desktopShopReadback(agentruntime.Scope{}, nil); err == nil {
		t.Fatal("nil session must fail")
	}
}

func TestDesktopShopCheckoutIsExecuteOnlyAndClearsPage(t *testing.T) {
	if !desktopActionAllowed("shop_checkout") {
		t.Fatal("shop_checkout must be allowed in execute")
	}
	if desktopPlanActionAllowed("shop_checkout") {
		t.Fatal("shop_checkout must not run in plan")
	}
	if !desktopNeedsClearPage("shop_checkout") {
		t.Fatal("shop_checkout changes the page like a click")
	}
}

func TestDesktopShopCheckoutTextStopsBeforeFinalPayment(t *testing.T) {
	got := desktopShopCheckoutText(browser.ShopCheckoutResult{
		State:       "order",
		Clicked:     "去结算(1)",
		LandedURL:   "https://trade.jd.com/shopping/order/getOrderInfo.action",
		LandedTitle: "确认订单",
	})
	for _, want := range []string{"clicked: 去结算(1)", "do not return to the cart", "separate single step", "person can confirm"} {
		if !strings.Contains(got, want) {
			t.Fatalf("checkout text missing %q:\n%s", want, got)
		}
	}
}

func TestDesktopShopCheckoutTextIncludesReadOnlyCartAudit(t *testing.T) {
	got := desktopShopCheckoutText(browser.ShopCheckoutResult{
		State:   "cart",
		Clicked: "去结算(2)",
		Cart: &browser.ShopCartAudit{
			Rows: 2, Checked: 2,
			Items: []browser.ShopCartRow{
				{Checked: true, Title: "可口可乐 300ml", Qty: "1", Price: "¥33.90"},
				{Checked: true, Title: "遗留商品", Qty: "3", Price: "¥256000.00"},
			},
		},
	})
	for _, want := range []string{"cart audit (read-only", `"checked":true`, "可口可乐 300ml", "遗留商品", `"qty":"3"`, `¥256000.00`} {
		if !strings.Contains(got, want) {
			t.Fatalf("checkout audit missing %q:\n%s", want, got)
		}
	}
}

func TestDesktopShopBuyTextGuidesSingleItemAwayFromCart(t *testing.T) {
	got := desktopShopBuyText(browser.ShopBuyResult{Product: "可口可乐", Clicked: "加入购物车"})
	for _, want := range []string{"path guidance", "single item", "buy_now", "skips the cart"} {
		if !strings.Contains(got, want) {
			t.Fatalf("cart-path guidance missing %q:\n%s", want, got)
		}
	}
	got = desktopShopBuyText(browser.ShopBuyResult{Product: "可口可乐", Clicked: "立即购买"})
	if !strings.Contains(got, "preferred single-item path") {
		t.Fatalf("buy-now guidance missing:\n%s", got)
	}
}

func TestDesktopShopOrderVerificationMismatchIsInformative(t *testing.T) {
	scope := agentruntime.Scope{RunID: "run_test_ordercheck_mismatch"}
	desktopBoughtProducts.Delete(scope.RunID)
	t.Cleanup(func() { desktopBoughtProducts.Delete(scope.RunID) })
	desktopRememberPickedProduct(scope.RunID, "可口可乐 300ml", "¥33.90")
	got := desktopShopOrderVerification(scope, browser.ShopReadback{
		Kind: "review",
		Lines: []browser.ShopLine{
			{Title: "可口可乐 300ml", Price: "¥33.90", Qty: 1},
			{Title: "购物车遗留商品", Price: "¥256000.00", Qty: 1},
		},
		PayableTotal: "¥256033.90",
	})
	for _, want := range []string{"ORDER_CHECK_MISMATCH", "这不是要买的商品", "page has 2 priced item row", "recorded expectation", "¥33.90"} {
		if !strings.Contains(got, want) {
			t.Fatalf("order mismatch missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "refuse") || strings.Contains(got, "hard") {
		t.Fatalf("check must be informative, not a hard refusal:\n%s", got)
	}
}

func TestDesktopShopOrderVerificationMatchAndIncomplete(t *testing.T) {
	scope := agentruntime.Scope{RunID: "run_test_ordercheck_match"}
	desktopBoughtProducts.Delete(scope.RunID)
	t.Cleanup(func() { desktopBoughtProducts.Delete(scope.RunID) })
	desktopRememberPickedProduct(scope.RunID, "可口可乐 300ml", "¥33.90")
	got := desktopShopOrderVerification(scope, browser.ShopReadback{
		Kind:         "review",
		Lines:        []browser.ShopLine{{Title: "可口可乐 300ml", Price: "¥33.90", Qty: 1}},
		PayableTotal: "¥39.90", // ordinary shipping is not a carried-cart mismatch
	})
	if !strings.Contains(got, "ORDER_CHECK_OK") || !strings.Contains(got, "可口可乐 300ml") {
		t.Fatalf("order match = %q", got)
	}

	emptyScope := agentruntime.Scope{RunID: "run_test_ordercheck_empty"}
	desktopBoughtProducts.Delete(emptyScope.RunID)
	got = desktopShopOrderVerification(emptyScope, browser.ShopReadback{Kind: "review"})
	if !strings.Contains(got, "ORDER_CHECK_INCOMPLETE") {
		t.Fatalf("missing expectation must say incomplete, got %q", got)
	}
}

func TestDesktopShopOrderVerificationIgnoresBrowsingPicks(t *testing.T) {
	scope := agentruntime.Scope{RunID: "run_test_ordercheck_browse"}
	desktopBoughtProducts.Delete(scope.RunID)
	t.Cleanup(func() { desktopBoughtProducts.Delete(scope.RunID) })
	// Two cards opened while comparing, only one bought. A correct one-item
	// order page must check OK — the other card was never purchased.
	desktopRememberPickedProduct(scope.RunID, "可口可乐 300ml 单瓶", "¥3.50")
	desktopRememberPickedProduct(scope.RunID, "金银花罗汉果茶饮 单瓶", "¥4.50")
	desktopRememberBoughtProduct(scope.RunID, "金银花罗汉果茶饮 单瓶", "¥4.50")
	got := desktopShopOrderVerification(scope, browser.ShopReadback{
		Kind:         "review",
		Lines:        []browser.ShopLine{{Title: "金银花罗汉果茶饮 单瓶", Price: "¥4.50", Qty: 1}},
		PayableTotal: "¥9.50",
	})
	if !strings.Contains(got, "ORDER_CHECK_OK") {
		t.Fatalf("correct single-item order must not be accused of carrying browsing picks:\n%s", got)
	}
}

func TestDesktopShopOrderVerificationMultiItemCartOrder(t *testing.T) {
	scope := agentruntime.Scope{RunID: "run_test_ordercheck_multi"}
	desktopBoughtProducts.Delete(scope.RunID)
	t.Cleanup(func() { desktopBoughtProducts.Delete(scope.RunID) })
	desktopRememberPickedProduct(scope.RunID, "可口可乐 300ml 单瓶", "¥3.50")
	desktopRememberBoughtProduct(scope.RunID, "可口可乐 300ml*12瓶 整箱装", "¥33.90")
	desktopRememberPickedProduct(scope.RunID, "金银花罗汉果茶饮 单瓶", "¥4.50")
	desktopRememberBoughtProduct(scope.RunID, "金银花罗汉果茶饮 350ml*15瓶", "¥42.00")
	got := desktopShopOrderVerification(scope, browser.ShopReadback{
		Kind: "review",
		Lines: []browser.ShopLine{
			{Title: "可口可乐 300ml*12瓶 整箱装", Price: "¥33.90", Qty: 1},
			{Title: "金银花罗汉果茶饮 350ml*15瓶", Price: "¥42.00", Qty: 1},
		},
		PayableTotal: "¥81.90",
	})
	if !strings.Contains(got, "ORDER_CHECK_OK") {
		t.Fatalf("deliberate two-item merged order must check OK:\n%s", got)
	}
}

func TestDesktopShopOrderVerificationLowerPriceIsNotMismatch(t *testing.T) {
	scope := agentruntime.Scope{RunID: "run_test_ordercheck_promo"}
	desktopBoughtProducts.Delete(scope.RunID)
	t.Cleanup(func() { desktopBoughtProducts.Delete(scope.RunID) })
	desktopRememberPickedProduct(scope.RunID, "可口可乐 300ml", "¥33.90")
	// The order page shows a promotion price below the recorded one. That is
	// money in the buyer's favor, not carried goods: accusing it would loop
	// the model back into "fixing" a correct order.
	got := desktopShopOrderVerification(scope, browser.ShopReadback{
		Kind:         "review",
		Lines:        []browser.ShopLine{{Title: "可口可乐 300ml", Price: "¥29.90", Qty: 1}},
		PayableTotal: "¥29.90",
	})
	if !strings.Contains(got, "ORDER_CHECK_OK") || !strings.Contains(got, "promotion/coupon") {
		t.Fatalf("lower price must pass as a promotion fact, got:\n%s", got)
	}
	if strings.Contains(got, "MISMATCH") {
		t.Fatalf("lower price must never be a mismatch:\n%s", got)
	}
}
