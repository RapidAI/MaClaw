package main

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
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
