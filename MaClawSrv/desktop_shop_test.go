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
