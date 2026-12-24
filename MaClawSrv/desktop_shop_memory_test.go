package main

import "testing"

func TestDesktopBoughtProductMemoryRoundTrip(t *testing.T) {
	runID := "run_test_cartmem"
	desktopBoughtProducts.Delete(runID)
	if got := desktopBoughtProduct(runID); got != "" {
		t.Fatalf("empty memory must yield empty expectation, got %q", got)
	}
	desktopRememberBoughtProduct(runID, "金银花罗汉果茶饮 单瓶")
	if got := desktopBoughtProduct(runID); got != "金银花罗汉果茶饮 单瓶" {
		t.Fatalf("memory round trip = %q", got)
	}
	desktopRememberBoughtProduct(runID, "")
	if got := desktopBoughtProduct(runID); got != "金银花罗汉果茶饮 单瓶" {
		t.Fatalf("empty product must not overwrite memory, got %q", got)
	}
	desktopRememberBoughtProduct("", "x")
	desktopBoughtProducts.Delete(runID)
}

func TestDesktopPurchaseExpectationRefinesSinglePickOnBuy(t *testing.T) {
	runID := "run_test_cartmem_refine"
	desktopBoughtProducts.Delete(runID)
	t.Cleanup(func() { desktopBoughtProducts.Delete(runID) })
	desktopRememberPickedProduct(runID, "可口可乐 300ml 单瓶", "")
	desktopRememberBoughtProduct(runID, "可口可乐 300ml*12瓶 整箱装", "¥33.90")
	list := desktopPurchaseExpectations(runID)
	if len(list) != 1 || list[0].Title != "可口可乐 300ml*12瓶 整箱装" || list[0].Price != "¥33.90" {
		t.Fatalf("single picked product should refine, not duplicate: %+v", list)
	}
}

func TestDesktopPurchaseExpectationKeepsSeparatePicks(t *testing.T) {
	runID := "run_test_cartmem_multi"
	desktopBoughtProducts.Delete(runID)
	t.Cleanup(func() { desktopBoughtProducts.Delete(runID) })
	desktopRememberPickedProduct(runID, "可口可乐 300ml 单瓶", "¥3.50")
	desktopRememberPickedProduct(runID, "金银花罗汉果茶饮 单瓶", "¥4.50")
	desktopRememberBoughtProduct(runID, "金银花罗汉果茶饮 350ml*15瓶 整箱装", "¥42.00")
	list := desktopPurchaseExpectations(runID)
	if len(list) != 2 || list[0].Title != "可口可乐 300ml 单瓶" || list[1].Title != "金银花罗汉果茶饮 350ml*15瓶 整箱装" || list[1].Price != "¥42.00" {
		t.Fatalf("separate picks should stay separate while buy refines the latest: %+v", list)
	}
}

func TestDesktopPurchaseExpectationMergesPickAndBuyPrice(t *testing.T) {
	runID := "run_test_cartmem_price"
	desktopBoughtProducts.Delete(runID)
	t.Cleanup(func() { desktopBoughtProducts.Delete(runID) })
	desktopRememberPickedProduct(runID, "可口可乐 300ml 单瓶", "¥33.90")
	desktopRememberBoughtProduct(runID, "可口可乐 300ml*12瓶 整箱装", "¥33.90")
	list := desktopPurchaseExpectations(runID)
	if len(list) != 1 || list[0].Price != "¥33.90" {
		t.Fatalf("pick+buy expectation should merge with price: %+v", list)
	}
	if got := desktopBoughtProduct(runID); got != "可口可乐 300ml*12瓶 整箱装" {
		t.Fatalf("freshest product title = %q", got)
	}
}

func TestDesktopPurchaseExpectationMultiItemCartKeepsBothBuys(t *testing.T) {
	runID := "run_test_cartmem_multiitem"
	desktopBoughtProducts.Delete(runID)
	t.Cleanup(func() { desktopBoughtProducts.Delete(runID) })
	// Deliberate merged-cart order: each pick is followed by its own add_cart
	// buy. Even when the product-page title differs from the search card, the
	// second buy must not overwrite the first committed purchase.
	desktopRememberPickedProduct(runID, "可口可乐 300ml 单瓶", "¥3.50")
	desktopRememberBoughtProduct(runID, "可口可乐 300ml*12瓶 整箱装", "¥33.90")
	desktopRememberPickedProduct(runID, "金银花罗汉果茶饮 单瓶", "¥4.50")
	desktopRememberBoughtProduct(runID, "金银花罗汉果茶饮 350ml*15瓶", "¥42.00")
	list := desktopPurchaseExpectations(runID)
	if len(list) != 2 || !list[0].Bought || !list[1].Bought {
		t.Fatalf("both merged-cart buys must stay recorded as bought: %+v", list)
	}
	if list[0].Title != "可口可乐 300ml*12瓶 整箱装" || list[1].Title != "金银花罗汉果茶饮 350ml*15瓶" {
		t.Fatalf("merged-cart titles corrupted: %+v", list)
	}
}

func TestDesktopPurchaseExpectationBrowsingPicksAreNotBought(t *testing.T) {
	runID := "run_test_cartmem_browse"
	desktopBoughtProducts.Delete(runID)
	t.Cleanup(func() { desktopBoughtProducts.Delete(runID) })
	// The model opened two cards while comparing, then bought only the
	// second. The unpurchased pick is browsing noise and must not become an
	// order-page expectation.
	desktopRememberPickedProduct(runID, "可口可乐 300ml 单瓶", "¥3.50")
	desktopRememberPickedProduct(runID, "金银花罗汉果茶饮 单瓶", "¥4.50")
	desktopRememberBoughtProduct(runID, "金银花罗汉果茶饮 单瓶", "¥4.50")
	list := desktopPurchaseExpectations(runID)
	bought := desktopBoughtExpectations(list)
	if len(list) != 2 || len(bought) != 1 || bought[0].Title != "金银花罗汉果茶饮 单瓶" {
		t.Fatalf("browsing picks must stay unbought: %+v bought %+v", list, bought)
	}
}

func TestDesktopPurchaseExpectationBuyWithoutPickAppends(t *testing.T) {
	runID := "run_test_cartmem_directbuy"
	desktopBoughtProducts.Delete(runID)
	t.Cleanup(func() { desktopBoughtProducts.Delete(runID) })
	// A direct second buy (no fresh pick — the model navigated itself) must
	// append a second committed row instead of overwriting the first buy.
	desktopRememberPickedProduct(runID, "可口可乐 300ml 单瓶", "¥3.50")
	desktopRememberBoughtProduct(runID, "可口可乐 300ml*12瓶 整箱装", "¥33.90")
	desktopRememberBoughtProduct(runID, "完全无关的另一件商品", "¥9.90")
	list := desktopPurchaseExpectations(runID)
	if len(list) != 2 || list[0].Title != "可口可乐 300ml*12瓶 整箱装" || list[1].Title != "完全无关的另一件商品" {
		t.Fatalf("direct second buy must append, not overwrite: %+v", list)
	}
}

func TestDesktopPurchaseExpectationPriceOnlyBuyKeepsPickedTitle(t *testing.T) {
	runID := "run_test_cartmem_price_only"
	desktopBoughtProducts.Delete(runID)
	t.Cleanup(func() { desktopBoughtProducts.Delete(runID) })
	// JD's new product page sets document.title to "¥1.8 | ¥3.8". shop_buy
	// must not overwrite the real picked product title with that price string,
	// and must still mark the picked product as bought so the payment episode
	// keeps the product name for order-list narrowing.
	desktopRememberPickedProduct(runID, "风味花果茶蓝莓汁果味饮料 360ml*1瓶", "¥1.80")
	desktopRememberBoughtProduct(runID, "¥1.8 | ¥3.8", "¥1.80")
	bought := desktopBoughtExpectations(desktopPurchaseExpectations(runID))
	if len(bought) != 1 || bought[0].Title != "风味花果茶蓝莓汁果味饮料 360ml*1瓶" || bought[0].Price != "¥1.80" {
		t.Fatalf("price-only buy must preserve picked title and mark bought: %+v", bought)
	}
}

func TestDesktopPurchaseExpectationPriceOnlyBuyWithoutPickIsIgnored(t *testing.T) {
	runID := "run_test_cartmem_price_only_nopick"
	desktopBoughtProducts.Delete(runID)
	t.Cleanup(func() { desktopBoughtProducts.Delete(runID) })
	desktopRememberBoughtProduct(runID, "¥1.8 | ¥3.8", "¥1.80")
	if got := desktopPurchaseExpectations(runID); len(got) != 0 {
		t.Fatalf("price-only title must not be stored without a pick: %+v", got)
	}
}

func TestDesktopSameShoppingTitleHandlesShopTagSymmetrically(t *testing.T) {
	a := "【京喜自营】风味花果茶蓝莓汁果味饮料 蓝莓汁360ml*1瓶"
	b := "风味花果茶蓝莓汁果味饮料 360ml*1瓶 包邮"
	if !desktopSameShoppingTitle(a, b) || !desktopSameShoppingTitle(b, a) {
		t.Fatalf("titles with leading shop tag should match in both directions: %q vs %q", a, b)
	}
}
