package browser

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"unicode"
)

// ShopLine is one priced row read back from a cart or order page.
type ShopLine struct {
	Title  string `json:"title"`
	Price  string `json:"price,omitempty"`
	Qty    int    `json:"qty,omitempty"`
	Status string `json:"status,omitempty"`
}

// ShopTracking is one shipment number found on an order/logistics page.
type ShopTracking struct {
	Carrier string `json:"carrier,omitempty"`
	Number  string `json:"number"`
	Status  string `json:"status,omitempty"`
}

// ShopReadback is a read-only summary of what a shopping page shows.
type ShopReadback struct {
	Site          string         `json:"site"`
	Kind          string         `json:"kind"` // cart | review | orders | tracking | page
	Lines         []ShopLine     `json:"lines,omitempty"`
	Total         string         `json:"total,omitempty"`
	Tracking      []ShopTracking `json:"tracking,omitempty"`
	Address       string         `json:"address,omitempty"`
	OrderIDs      []string       `json:"order_ids,omitempty"`
	ItemCount     int            `json:"item_count,omitempty"`
	PaymentStatus string         `json:"payment_status,omitempty"`
	// Structured facts, not conclusions: the model decides what they mean.
	// These exist because a bare kind label ("orders") once sent the model
	// bouncing between cart and review pages — the facts below are what it
	// actually needs: is the final control here, what is payable, how many
	// items are about to be settled.
	SubmitControl   bool   `json:"submit_control,omitempty"`
	CheckoutControl bool   `json:"checkout_control,omitempty"`
	PayableTotal    string `json:"payable_total,omitempty"`
	SelectedCount   int    `json:"selected_count,omitempty"`
	// Next is the one deterministic affordance: deep in a long run the model
	// forgets the system prompt's shopping playbook, but it reads tool output
	// carefully. Naming the exact deterministic action here keeps it off the
	// probe/click/script rabbit hole without removing its judgment — the
	// model still decides whether the facts are right before acting.
	Next string `json:"next,omitempty"`
}

// ShopSite maps a URL to taobao | jd | amazon | "" (unknown).
func ShopSite(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	h := strings.ToLower(u.Hostname())
	switch {
	case strings.HasSuffix(h, "taobao.com") || strings.HasSuffix(h, "tmall.com"):
		return "taobao"
	case strings.HasSuffix(h, "jd.com"):
		return "jd"
	case strings.Contains(h, "amazon."):
		return "amazon"
	}
	return ""
}

func shopKind(raw string, text string) string {
	l := strings.ToLower(raw)
	reviewText := strings.Contains(text, "提交订单") || strings.Contains(text, "确认订单") || (strings.Contains(text, "应付总额") && strings.Contains(text, "收货"))
	switch {
	case strings.Contains(l, "logistics") || strings.Contains(l, "progress-tracker") || strings.Contains(l, "track"):
		return "tracking"
	// The order-review/confirm page must be checked before the orders list:
	// JD's confirm URL trade.jd.com/shopping/order/getOrderInfo.action itself
	// contains "order", and misreading the review page as the orders list sent
	// the model bouncing back to the cart or believing the purchase was done.
	case strings.Contains(l, "trade.jd.com/shopping/order/") || strings.Contains(l, "confirm_order") || strings.Contains(l, "confirmorder") || strings.Contains(l, "order-confirm") || strings.Contains(l, "order_confirm") || reviewText:
		return "review"
	case strings.Contains(l, "order") || strings.Contains(l, "bought") || strings.Contains(l, "your-orders") || strings.Contains(l, "paysuccess") || strings.Contains(l, "order-success"):
		return "orders"
	case strings.Contains(l, "cart") || strings.Contains(l, "/gp/cart"):
		return "cart"
	case strings.Contains(text, "购物车") || strings.Contains(text, "Shopping Cart"):
		return "cart"
	}
	return "page"
}

var (
	shopPriceRe     = regexp.MustCompile(`(?:[¥￥]|US\$|\$|CNY\s?|RMB\s?)\s?\d[\d,]*(?:\.\d{1,2})?`)
	shopQtyRe       = regexp.MustCompile(`(?i)(?:[x×]\s?(\d{1,3})\b|数量[:：]?\s?(\d{1,3})|qty[:：]?\s?(\d{1,3}))`)
	shopTotalRe     = regexp.MustCompile(`(?i)(?:合计|总计|实付款|应付总额|实付|subtotal|order total|total)[^\d¥￥$]{0,12}((?:[¥￥]|US\$|\$)\s?\d[\d,]*(?:\.\d{1,2})?)`)
	shopTrackRe     = regexp.MustCompile(`(?i)(?:运单号|快递单号|物流单号|tracking (?:id|number)|tracking#?)[:：\s]*([A-Z0-9]{8,30})`)
	shopCarrierRe   = regexp.MustCompile(`(顺丰|中通|圆通|申通|韵达|京东物流|极兔|邮政|EMS|UPS|FedEx|USPS|DHL|Amazon Logistics)`)
	shopStatusRe    = regexp.MustCompile(`(?i)(待付款|待发货|已发货|待收货|运输中|派送中|已签收|交易成功|已取消|Delivered|Shipped|Out for delivery|Arriving [A-Za-z]+ ?\d*|Cancelled)`)
	shopAddressRe   = regexp.MustCompile(`(?i)(?:送至|收货地址|收货人|配送至|deliver(?:y)? to|shipping address)\s*[:：]?\s*([^\n]{4,160})`)
	shopItemCountRe = regexp.MustCompile(`共\s*(\d{1,3})\s*件`)
	shopOrderTextRe = regexp.MustCompile(`(?i)(?:订单号|order(?:\s*id|\s*number)?)\s*[:：#]?\s*([A-Z0-9]{8,32})`)
	shopOrderURLRe  = regexp.MustCompile(`(?i)(?:orderid|order_id|ordernumber|order_number)=([A-Za-z0-9_-]{6,40})`)
)

func noteShopOrderID(seen map[string]bool, ids *[]string, id string) {
	id = strings.Trim(strings.TrimSpace(id), "\"'，,。;；")
	if id == "" || seen[id] {
		return
	}
	seen[id] = true
	*ids = append(*ids, id)
}

// shopTabClusterRe matches an order-center filter tab bar: two or more tab
// words separated only by whitespace or counts. Those occurrences are page
// chrome, never the status of one order — an unpaid order's list page still
// carries "待发货" in the tab bar. Isolated occurrences survive: a single
// "待付款" next to one order row is that order's real status.
var (
	shopSubmitControlRe   = regexp.MustCompile(`(?i)提交订单|确认订单并支付|立即支付|立即付款|去支付|去付款|确认支付|place (your )?order|pay now|submit order`)
	shopCheckoutControlRe = regexp.MustCompile(`(?i)去结算|领券结算|proceed to checkout`)
	shopPayableRe         = regexp.MustCompile(`(?:应付总额|应付|实付款|实付|需支付|支付金额)[^\d¥￥$]{0,10}((?:[¥￥]|US\$|\$)\s?\d[\d,]*(?:\.\d{1,2})?)`)
	shopSelectedRe        = regexp.MustCompile(`(?:去结算\s*[（(]\s*(\d{1,3})|已选\s*(\d{1,3})\s*件|勾选\s*(\d{1,3})\s*件|(\d{1,3})\s*件商品)`)
)

var shopTabClusterRe = regexp.MustCompile(`(?:全部订单|待付款|待发货|待收货|待评价|退款/售后|售后|已取消)(?:[\s\d]{1,8}(?:全部订单|待付款|待发货|待收货|待评价|退款/售后|售后|已取消))+`)

// shopStripFilterTabs blanks the tab-bar clusters so status detection reads
// only order-borne text.
func shopStripFilterTabs(text string) string {
	return shopTabClusterRe.ReplaceAllString(text, " ")
}

// shopPaymentPendingRe mirrors the page-flag scanner's paymentPendingText:
// cashier chrome (payment-method offers, countdowns, pay verbs) means money
// has not moved yet, however celebratory the submit banner reads. A cashier
// page often carries 订单提交成功 next to 微信支付 without the literal 待付款
// (JD bot1 review, 2026-12-03): without this guard the readback evidence
// closes the payment episode as succeeded while the person is still looking
// at the payment options.
var shopPaymentPendingRe = regexp.MustCompile(`(?i)待付款|等待付款|去支付|去付款|立即付款|立即支付|扫码付款|扫码支付|微信支付|支付宝支付|请支付|剩余支付时间|收银台|awaiting payment|complete (your )?payment|pay now`)

func shopPaymentStatus(text string) string {
	switch {
	case strings.Contains(text, "支付失败") || strings.Contains(text, "付款失败"):
		return "支付失败"
	case strings.Contains(text, "订单已取消") || strings.Contains(text, "交易已取消") || strings.Contains(text, "交易关闭"):
		return "订单已取消"
	case strings.Contains(text, "支付成功") || strings.Contains(text, "付款成功"):
		return "支付成功"
	case strings.Contains(text, "等待发货") || strings.Contains(text, "待发货"):
		return "待发货"
	case shopPaymentPendingRe.MatchString(text):
		// Payment pending outranks bare submit success: “订单提交成功” only
		// means the order was created, and pay-after-submit pages say it next
		// to 待付款 before anything was paid.
		return "待付款"
	case strings.Contains(text, "下单成功") || strings.Contains(text, "订单提交成功"):
		return "下单成功"
	default:
		return ""
	}
}

// ParseShopPage extracts cart lines, totals and tracking from page text.
// It is best effort: each line is the nearest non-price text above a price.
func ParseShopPage(rawURL, text string) ShopReadback {
	rb := ShopReadback{Site: ShopSite(rawURL), Kind: shopKind(rawURL, text)}
	text = shopStripFilterTabs(text)
	rb.PaymentStatus = shopPaymentStatus(text)
	// Facts are read from raw page text before row filtering so a control
	// label on its own line is still seen. Amounts come first-match-wins:
	// the payable figure on a review page sits above any per-item price.
	rb.SubmitControl = shopSubmitControlRe.MatchString(text)
	rb.CheckoutControl = shopCheckoutControlRe.MatchString(text)
	if m := shopPayableRe.FindStringSubmatch(text); m != nil {
		rb.PayableTotal = strings.ReplaceAll(m[1], " ", "")
	}
	// The affordance reflects raw page facts, not row-parse luck.
	switch {
	case rb.Kind == "review" && rb.SubmitControl:
		rb.Next = "order-review page: verify item/quantity/address/total against the task, then call shop_submit once — never probe, click or script for the submit control"
	case rb.Kind == "cart" && rb.CheckoutControl && rb.SelectedCount > 0:
		rb.Next = "cart with selected rows: call shop_checkout once — do not click the checkout control yourself"
	case rb.PaymentStatus == "支付成功" || rb.PaymentStatus == "待发货" || rb.PaymentStatus == "下单成功":
		rb.Next = "payment evidence is on the page: report the order number, amount and status; do not click anything further"
	}
	if m := shopSelectedRe.FindStringSubmatch(text); m != nil {
		for _, g := range m[1:] {
			if g != "" {
				_, _ = fmt.Sscanf(g, "%d", &rb.SelectedCount)
				break
			}
		}
	}
	seenIDs := map[string]bool{}
	for _, m := range shopOrderURLRe.FindAllStringSubmatch(rawURL, -1) {
		noteShopOrderID(seenIDs, &rb.OrderIDs, m[1])
	}
	rows := strings.Split(text, "\n")
	lastTitle := ""
	for i, row := range rows {
		row = strings.TrimSpace(row)
		if row == "" {
			continue
		}
		if rb.Address == "" {
			if m := shopAddressRe.FindStringSubmatch(row); m != nil {
				rb.Address = strings.TrimSpace(m[1])
			}
		}
		if rb.ItemCount == 0 {
			if m := shopItemCountRe.FindStringSubmatch(row); m != nil {
				_, _ = fmt.Sscanf(m[1], "%d", &rb.ItemCount)
			}
		}
		for _, m := range shopOrderTextRe.FindAllStringSubmatch(row, -1) {
			noteShopOrderID(seenIDs, &rb.OrderIDs, m[1])
		}
		if shopTotalRe.MatchString(row) {
			if m := shopTotalRe.FindStringSubmatch(row); m != nil {
				rb.Total = strings.ReplaceAll(m[1], " ", "")
			}
			continue
		}
		price := shopPriceRe.FindString(row)
		if price == "" {
			if len([]rune(row)) >= 6 && shopTitleish(row) && !shopStatusRe.MatchString(row) && !shopTrackRe.MatchString(row) {
				lastTitle = row
			}
			continue
		}
		title := strings.TrimSpace(shopPriceRe.ReplaceAllString(row, ""))
		if len([]rune(title)) < 6 || !shopTitleish(title) {
			// A sku/qty cell ("848851 1 0") carries the price but no name: the
			// product name is the text row above it.
			if lastTitle != "" {
				title = lastTitle
			}
		}
		if title == "" {
			continue
		}
		line := ShopLine{Title: truncateRunes(title, 120), Price: strings.ReplaceAll(price, " ", "")}
		window := row
		for j := i + 1; j < len(rows) && j <= i+2; j++ {
			window += "\n" + rows[j]
		}
		if m := shopQtyRe.FindStringSubmatch(window); m != nil {
			for _, g := range m[1:] {
				if g != "" {
					fmt.Sscanf(g, "%d", &line.Qty)
				}
			}
		}
		if s := shopStatusRe.FindString(window); s != "" {
			line.Status = s
		}
		rb.Lines = append(rb.Lines, line)
		lastTitle = ""
		if len(rb.Lines) >= 50 {
			break
		}
	}
	for _, m := range shopTrackRe.FindAllStringSubmatchIndex(text, 10) {
		t := ShopTracking{Number: text[m[2]:m[3]]}
		lo, hi := m[0]-80, m[1]+80
		if lo < 0 {
			lo = 0
		}
		if hi > len(text) {
			hi = len(text)
		}
		ctx := text[lo:hi]
		t.Carrier = shopCarrierRe.FindString(ctx)
		t.Status = shopStatusRe.FindString(ctx)
		rb.Tracking = append(rb.Tracking, t)
	}
	if len(rb.OrderIDs) >= 2 {
		switch rb.PaymentStatus {
		case "待发货", "待付款", "下单成功", "订单已取消":
			// Row-level statuses on a multi-order page belong to some order in
			// the list, not necessarily the purchase being verified. Only
			// page-level phrases (支付成功/支付失败) survive there; anything
			// row-level must be read on the one order's detail page.
			rb.PaymentStatus = ""
		}
	}
	return rb
}

// shopTitleish reports whether s can be a product name: it must contain a
// letter or CJK character, not only digits and punctuation ("848851 1 0").
func shopTitleish(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// ShopReadback reads the current page and summarizes it. Read-only: it never
// clicks, so it cannot place or pay for an order.
func (s *BrowserAgentSession) ShopReadback() (ShopReadback, error) {
	if s == nil || s.session == nil {
		return ShopReadback{}, fmt.Errorf("no browser session")
	}
	href, err := s.session.Eval(`location.href`)
	if err != nil {
		return ShopReadback{}, err
	}
	return ParseShopPage(strings.Trim(href, `"`), s.checkoutPageText()), nil
}
