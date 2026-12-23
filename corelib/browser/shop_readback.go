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

// ShopOrderNext is the affordance of an order page that carries payment
// evidence. The page reader gives the same sentence, so a narrowed order
// speaks with the same voice as the page it came from.
func ShopOrderNext(paymentStatus string) string {
	switch paymentStatus {
	case "支付成功", "待发货", "下单成功":
		return "payment evidence is on the page: report the order number, amount and status; do not click anything further"
	}
	return ""
}

// ShopOrder is one order read back from an order page. An order centre
// lists every past order of the account, so its rows belong to several
// orders and only the order that matches this purchase may be rendered as
// this purchase's receipt.
type ShopOrder struct {
	ID            string     `json:"id,omitempty"`
	Time          string     `json:"time,omitempty"`
	Status        string     `json:"status,omitempty"`
	PaymentStatus string     `json:"payment_status,omitempty"`
	Items         []ShopLine `json:"items,omitempty"`
	Total         string     `json:"total,omitempty"`
	Address       string     `json:"address,omitempty"`
	ItemCount     int        `json:"item_count,omitempty"`
}

// ShopReadback is a read-only summary of what a shopping page shows.
type ShopReadback struct {
	Site     string         `json:"site"`
	Kind     string         `json:"kind"` // cart | review | orders | tracking | page
	Lines    []ShopLine     `json:"lines,omitempty"`
	Total    string         `json:"total,omitempty"`
	Tracking []ShopTracking `json:"tracking,omitempty"`
	Address  string         `json:"address,omitempty"`
	OrderIDs []string       `json:"order_ids,omitempty"`
	// Orders are the individual orders of an order page. An order centre
	// shows one card per past order, and each card keeps its own number,
	// time, status and items.
	Orders        []ShopOrder `json:"orders,omitempty"`
	ItemCount     int         `json:"item_count,omitempty"`
	PaymentStatus string      `json:"payment_status,omitempty"`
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
	// shopOrderLabelOnlyRe matches a line that carries nothing but the
	// order-number label. JD's order centre prints 「订单号」 and the
	// number as two blocks, so the number is on the next line and never
	// shares a line with its label.
	shopOrderLabelOnlyRe = regexp.MustCompile(`^(?:订单号|order(?:\s*id|\s*number)?)\s*[:：#]?\s*$`)
	// shopOrderIDTokenRe is a standalone order number: one run of letters
	// and digits and nothing else.
	shopOrderIDTokenRe = regexp.MustCompile(`^[A-Za-z0-9]{8,32}$`)
	// shopOrderTimeRe is the time the order itself carries.
	shopOrderTimeRe = regexp.MustCompile(`\d{4}[-/]\d{2}[-/]\d{2}[ T]\d{2}:\d{2}(?::\d{2})?`)
)

func noteShopOrderID(seen map[string]bool, ids *[]string, id string) {
	id = strings.Trim(strings.TrimSpace(id), "\"'，,。;；")
	if id == "" || seen[id] || !shopOrderIDLooksLikeNumber(id) {
		return
	}
	seen[id] = true
	*ids = append(*ids, id)
}

// shopOrderIDLooksLikeNumber reports whether a candidate is an order number
// and not an ordinary word. The order-number labels are read
// case-insensitively and the capture accepts letters, so an English heading
// like 「Order Tracking」 would otherwise hand the model the word
// "Tracking" as this purchase's order number.
func shopOrderIDLooksLikeNumber(id string) bool {
	id = strings.TrimSpace(id)
	if id == "" {
		return false
	}
	digit := false
	for _, r := range id {
		switch {
		case r >= '0' && r <= '9':
			digit = true
		case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z', r == '-', r == '_':
		default:
			return false
		}
	}
	return digit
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
	case strings.Contains(text, "支付成功") || strings.Contains(text, "付款成功") || strings.Contains(text, "已支付") || strings.Contains(text, "已付款"):
		return "支付成功"
	case strings.Contains(text, "等待发货") || strings.Contains(text, "待发货") || strings.Contains(text, "等待收货") || strings.Contains(text, "正在出库") || strings.Contains(text, "商品出库"):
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
	return parseShopPage(rawURL, text, 0)
}

// shopOrderCardDepth is how deep the order cards of a page are read. A
// card is read with the ordinary page reader, so the guard keeps a page
// whose cards carry order numbers of their own from reading cards forever.
const shopOrderCardDepth = 1

func parseShopPage(rawURL, text string, depth int) ShopReadback {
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
		rb.Next = ShopOrderNext(rb.PaymentStatus)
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
	// The order numbers are read again over the whole page: a shop may
	// print the label and the number on two lines, and a page with several
	// numbers is a list of orders that must not be flattened into one row
	// per past purchase.
	anchors := shopOrderAnchors(rows)
	for _, a := range anchors {
		noteShopOrderID(seenIDs, &rb.OrderIDs, a.id)
	}
	if len(anchors) >= 2 && depth < shopOrderCardDepth {
		rb.Orders = shopOrderCards(rawURL, rows, anchors, depth)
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

// shopOrderAnchor is one order number on the page: the line that carries
// the label and the number itself.
type shopOrderAnchor struct {
	row int
	id  string
}

// shopOrderAnchors finds the order numbers on the page. A shop may print
// the label and the number on one line (「订单号：3704476006118436」) or on
// two: JD's order centre renders the label and the number as separate
// blocks, so the number never shares a line with its label and a per-line
// match alone loses every order of that page.
func shopOrderAnchors(rows []string) []shopOrderAnchor {
	var out []shopOrderAnchor
	for i, row := range rows {
		row = strings.TrimSpace(row)
		if row == "" {
			continue
		}
		matched := false
		for _, m := range shopOrderTextRe.FindAllStringSubmatch(row, -1) {
			if !shopOrderIDLooksLikeNumber(m[1]) {
				continue
			}
			out = append(out, shopOrderAnchor{row: i, id: m[1]})
			matched = true
		}
		if matched || !shopOrderLabelOnlyRe.MatchString(row) {
			continue
		}
		// The label owns its line; the number is the next one.
		for j := i + 1; j < len(rows) && j <= i+2; j++ {
			next := strings.TrimSpace(rows[j])
			if next == "" {
				continue
			}
			if shopOrderIDTokenRe.MatchString(next) && shopOrderIDLooksLikeNumber(next) {
				out = append(out, shopOrderAnchor{row: i, id: next})
			}
			break
		}
	}
	return out
}

// shopOrderCards reads an order page as the list of orders it shows. Every
// order carries its own number, its own status and its own items, so the
// page is split at the order numbers instead of being flattened into one
// row per past purchase (2026-12-05: an order centre was rendered as the
// receipt of a single drink).
func shopOrderCards(rawURL string, rows []string, anchors []shopOrderAnchor, depth int) []ShopOrder {
	// A page may print one order number twice (a header and its row) or two
	// numbers on one line. That is one order, not two.
	starts := make([]shopOrderAnchor, 0, len(anchors))
	for _, a := range anchors {
		if len(starts) > 0 && (starts[len(starts)-1].id == a.id || starts[len(starts)-1].row == a.row) {
			continue
		}
		starts = append(starts, a)
	}
	out := make([]ShopOrder, 0, len(starts))
	for i, a := range starts {
		end := len(rows)
		if i+1 < len(starts) {
			end = starts[i+1].row
		}
		out = append(out, parseShopOrderCard(rawURL, rows, a, end, depth))
	}
	return out
}

// parseShopOrderCard reads one order of an order page: its number, the time
// it was placed, its status and its own items. The card is read with the
// ordinary page reader, so a card of one order yields the rows an order
// detail page of that order would.
func parseShopOrderCard(rawURL string, rows []string, a shopOrderAnchor, end int, depth int) ShopOrder {
	// The card starts after the line that carried the label: the number
	// itself is the card's id, and a card that started on its own
	// label would read itself again.
	chunk := rows[a.row+1 : end]
	card := ShopOrder{ID: a.id, Time: shopOrderTimeBefore(rows, a.row)}
	rb := parseShopPage(rawURL, strings.Join(chunk, "\n"), depth+1)
	card.Items = rb.Lines
	card.Total = rb.Total
	card.Address = rb.Address
	card.ItemCount = rb.ItemCount
	card.PaymentStatus = rb.PaymentStatus
	card.Status = shopOrderCardStatus(chunk)
	return card
}

// shopOrderCardStatus is the order's own status word: the first status the
// card prints. It is a fact of that order, not of the page.
func shopOrderCardStatus(chunk []string) string {
	for _, row := range chunk {
		if m := shopStatusRe.FindString(row); m != "" {
			return m
		}
	}
	return ""
}

// shopOrderTimeBefore is the time the order carries. Shops print it on the
// line above the order number.
func shopOrderTimeBefore(rows []string, idx int) string {
	for j := idx - 1; j >= 0 && j >= idx-3; j-- {
		t := strings.TrimSpace(rows[j])
		if t == "" {
			continue
		}
		return shopOrderTimeRe.FindString(t)
	}
	return ""
}
