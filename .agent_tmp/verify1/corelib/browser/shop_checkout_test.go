package browser

import (
	"encoding/json"
	"fmt"
	"testing"
)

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

func TestShopCheckoutScanIsReadOnlyCartAuditInDOM(t *testing.T) {
	body := `
<div class="item-item">
  <input type="checkbox" checked>
  <div class="p-name">可口可乐 300ml</div>
  <div class="p-promo">满¥199减100</div>
  <input type="text" class="quantity" value="1">
  <div class="p-price">¥33.90</div>
</div>
<div class="item-item">
  <input type="checkbox">
  <div class="p-name">购物车遗留商品</div>
  <input type="text" class="quantity" value="3">
  <span>¥256000.00</span>
</div>
<button>去结算(1)</button>`
	raw := runPageExpressionInJSDOM(t, fmt.Sprintf(shopCheckoutScanJS, "true"), body, "https://cart.jd.com/cart.action")
	var scan struct {
		State   string `json:"state"`
		Clicked string `json:"clicked"`
		Cart    struct {
			Rows    int `json:"rows"`
			Checked int `json:"checked"`
			Items   []struct {
				Checked bool   `json:"checked"`
				Title   string `json:"title"`
				Qty     string `json:"qty"`
				Price   string `json:"price"`
			} `json:"items"`
		} `json:"cart"`
	}
	if err := json.Unmarshal([]byte(raw), &scan); err != nil {
		t.Fatalf("scan json %v: %s", err, raw)
	}
	if scan.Clicked != "去结算(1)" || scan.Cart.Rows != 2 || scan.Cart.Checked != 1 || len(scan.Cart.Items) != 2 {
		t.Fatalf("scan=%s", raw)
	}
	if !scan.Cart.Items[0].Checked || scan.Cart.Items[1].Checked {
		t.Fatalf("audit must preserve checkbox states rather than normalizing them: %s", raw)
	}
	if scan.Cart.Items[0].Title == "" || scan.Cart.Items[0].Qty != "1" || scan.Cart.Items[0].Price != "¥33.90" {
		t.Fatalf("structured row facts missing or promo price shadowing the unit price: %s", raw)
	}
}
