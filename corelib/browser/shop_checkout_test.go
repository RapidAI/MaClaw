package browser

import "testing"

func TestShoppingWorkspacePrefersOrderOverCart(t *testing.T) {
	pages := []TargetInfo{
		{ID: "product", Type: "page", URL: "https://item.jd.com/1.html", WebSocketDebugURL: "ws"},
		{ID: "cart", Type: "page", URL: "https://cart.jd.com/cart.action", Title: "京东商城 - 购物车", WebSocketDebugURL: "ws"},
		{ID: "order", Type: "page", URL: "https://trade.jd.com/shopping/order/getOrderInfo.action", Title: "确认订单", WebSocketDebugURL: "ws"},
	}
	if got := shoppingWorkspaceTarget(pages, "cart"); got != "order" {
		t.Fatalf("must not regress from order review to cart, got %q", got)
	}
	if got := shoppingWorkspaceTarget(pages, "product"); got != "order" {
		t.Fatalf("product target should adopt order review, got %q", got)
	}
}

func TestShoppingWorkspaceFindsCartFromProductTarget(t *testing.T) {
	pages := []TargetInfo{
		{ID: "product", Type: "page", URL: "https://item.jd.com/1.html", WebSocketDebugURL: "ws"},
		{ID: "cart", Type: "page", URL: "https://cart.jd.com/cart.action", Title: "京东商城 - 购物车", WebSocketDebugURL: "ws"},
	}
	if got := shoppingWorkspaceTarget(pages, "product"); got != "cart" {
		t.Fatalf("cart target = %q", got)
	}
}

func TestShoppingPageKind(t *testing.T) {
	if got := shoppingPageKind("https://cart.jd.com/cart.action", "京东商城 - 购物车"); got != "cart" {
		t.Fatalf("cart kind = %q", got)
	}
	if got := shoppingPageKind("https://trade.jd.com/shopping/order/getOrderInfo.action", "确认订单"); got != "order" {
		t.Fatalf("order kind = %q", got)
	}
	if got := shoppingPageKind("https://item.jd.com/1.html", "商品页 购物车"); got != "" {
		t.Fatalf("product page header cart text must not classify as cart: %q", got)
	}
}

func TestShoppingCartURLForPage(t *testing.T) {
	if got := shoppingCartURLForPage("https://item.jd.com/1.html"); got != "https://cart.jd.com/cart.action" {
		t.Fatalf("jd cart url = %q", got)
	}
	if got := shoppingCartURLForPage("https://example.com/item"); got != "" {
		t.Fatalf("unknown shop cart url = %q", got)
	}
}
