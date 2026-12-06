package browser

import (
	"os"
	"strings"
	"testing"
)

// JD's order centre prints the order number on the line BELOW its label
// (「订单号」 and the number are separate blocks), and every past order of
// the account has its own card. A per-line match alone loses every number
// of that page, so the receipt of a paid order carried no order number at
// all (Bot 5, 2026-12-06).
func TestJDOrderCentreReadsTheOrderNumbers(t *testing.T) {
	raw, err := os.ReadFile("testdata/jd_order_center.txt")
	if err != nil {
		t.Fatal(err)
	}
	rb := ParseShopPage("https://order.jd.com/center/list.action", string(raw))
	if len(rb.OrderIDs) != 12 {
		t.Fatalf("order numbers=%v", rb.OrderIDs)
	}
	if rb.OrderIDs[0] != "3704000000000023" {
		t.Fatalf("first order number=%q", rb.OrderIDs[0])
	}
	if len(rb.Orders) != 12 {
		t.Fatalf("orders=%d", len(rb.Orders))
	}
	first := rb.Orders[0]
	if first.ID != "3704000000000023" || first.Time != "2026-12-06 07:17:14" {
		t.Fatalf("first order=%+v", first)
	}
	if len(first.Items) != 1 || !strings.Contains(first.Items[0].Title, "风味花果茶蓝莓汁果味饮料 蓝莓汁360ml*1瓶") || first.Items[0].Price != "¥1.80" {
		t.Fatalf("first order items=%+v", first.Items)
	}
	// A page with one order number is one order, not a list.
	single := ParseShopPage("https://order.jd.com/center/list.action", "2026-12-06 07:17:14\n订单号：\n3704000000000023\n待发货\n风味花果茶蓝莓汁果味饮料 蓝莓汁360ml*1瓶\n¥1.80\n")
	if len(single.OrderIDs) != 1 || single.OrderIDs[0] != "3704000000000023" {
		t.Fatalf("single order numbers=%v", single.OrderIDs)
	}
	if len(single.Orders) != 0 {
		t.Fatalf("a single order is not a list: %+v", single.Orders)
	}
}

// An English heading must not be read as this purchase's order number,
// and it must not split the page into order cards either: the labels are
// read case-insensitively and the capture accepts letters.
func TestOrderHeadingIsNotAnOrderNumber(t *testing.T) {
	text := "Order Tracking\nOrder Information\nMy Orders\nOrder Number: 3704000000000023\nTrack your package\n"
	rb := ParseShopPage("https://www.amazon.com/gp/your-account/order-history", text)
	for _, id := range rb.OrderIDs {
		if id != "3704000000000023" {
			t.Fatalf("a heading was read as an order number: %q", id)
		}
	}
	if len(rb.Orders) != 0 {
		t.Fatalf("one order is not a list: %+v", rb.Orders)
	}
}

// One order printed twice (a header and its row) is one order, not two.
func TestRepeatedOrderNumberIsOneOrder(t *testing.T) {
	text := "订单号：\n3704000000000023\n待发货\n风味花果茶蓝莓汁果味饮料 蓝莓汁360ml*1瓶\n¥1.80\n订单号：3704000000000023\n在线支付\n"
	rb := ParseShopPage("https://order.jd.com/center/list.action", text)
	if len(rb.Orders) != 1 || rb.Orders[0].ID != "3704000000000023" {
		t.Fatalf("orders=%+v", rb.Orders)
	}
}

// The order number may share the label's line as well.
func TestOrderNumberOnTheLabelLineIsStillRead(t *testing.T) {
	rb := ParseShopPage("https://order.jd.com/center/list.action", "2026-12-06 07:17:14\n订单号：3704000000000023\n待发货\n风味花果茶蓝莓汁果味饮料 蓝莓汁360ml*1瓶\n¥1.80\n")
	if len(rb.OrderIDs) != 1 || rb.OrderIDs[0] != "3704000000000023" {
		t.Fatalf("order numbers=%v", rb.OrderIDs)
	}
}

// A shop may print the order time with slashes.
func TestOrderTimeWithSlashes(t *testing.T) {
	text := "2026/12/06 07:17:14\n订单号：\n3704000000000023\n待发货\n风味花果茶蓝莓汁果味饮料 蓝莓汁360ml*1瓶\n¥1.80\n2026/12/05 19:37:54\n订单号：\n3703000000000021\n已取消\n红牛瞬湃乐维生素电解质饮料 500ml*1瓶\n¥6.51\n"
	rb := ParseShopPage("https://order.jd.com/center/list.action", text)
	if len(rb.Orders) != 2 {
		t.Fatalf("orders=%+v", rb.Orders)
	}
	if rb.Orders[0].Time != "2026/12/06 07:17:14" {
		t.Fatalf("time=%q", rb.Orders[0].Time)
	}
}
