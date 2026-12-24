package main

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/browser"
)

// Shopping helpers. shop_pick opens a product page; it never submits an order
// or payment. shop_readback/shop_compare_offers stay read-only.

// desktopPurchaseExpectation is what this run set out to buy: title first
// seen at shop_pick, then the product-page title/price seen at shop_buy. The
// order-review readback compares itself against this run-local memory. It is
// advisory evidence for the model, never a mechanical refusal.
type desktopPurchaseExpectation struct {
	Title string `json:"title"`
	Price string `json:"price,omitempty"`
	// Bought marks the rows shop_buy actually committed to. A bare shop_pick
	// is browsing: the model often opens several cards while comparing, and
	// counting those as expectations makes the order-page check accuse a
	// correct order of carrying goods that were never bought.
	Bought bool `json:"bought,omitempty"`
}

// In-memory is deliberate — a restarted run re-picks or re-buys, and an empty
// expectation degrades to the pre-check behavior rather than blocking.
var desktopBoughtProducts sync.Map // runID -> []desktopPurchaseExpectation

func desktopCompactShoppingText(s string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
}

// desktopLooksLikeProductTitle rejects price-only or punctuation-only page
// titles (such as JD's dynamic "¥1.8 | ¥3.8" document.title) so they never
// overwrite a real picked product title or poison payment episode items.
func desktopLooksLikeProductTitle(s string) bool {
	s = desktopCompactShoppingText(s)
	if s == "" {
		return false
	}
	letters := 0
	for _, f := range strings.Fields(s) {
		switch strings.ToLower(strings.Trim(f, "¥￥$€£|/-:：,，.。()（）[]【】")) {
		case "rmb", "cny", "usd", "hkd", "eur", "gbp", "jpy":
			continue
		}
		for _, r := range f {
			if unicode.IsLetter(r) {
				letters++
				if letters >= 2 {
					return true
				}
			}
		}
	}
	return false
}

func desktopStripLeadingShopTag(s string) string {
	for {
		s = strings.TrimSpace(s)
		if strings.HasPrefix(s, "【") {
			if idx := strings.Index(s, "】"); idx > 0 {
				s = s[idx+len("】"):]
				continue
			}
		}
		if strings.HasPrefix(s, "[") {
			if idx := strings.Index(s, "]"); idx > 0 {
				s = s[idx+1:]
				continue
			}
		}
		return strings.TrimSpace(s)
	}
}

func desktopSameShoppingTitle(a, b string) bool {
	a = strings.ToLower(desktopStripLeadingShopTag(desktopCompactShoppingText(a)))
	b = strings.ToLower(desktopStripLeadingShopTag(desktopCompactShoppingText(b)))
	if a == "" || b == "" {
		return false
	}
	if a == b || strings.Contains(a, b) || strings.Contains(b, a) {
		return true
	}
	headA := []rune(a)
	if len(headA) > 12 {
		headA = headA[:12]
	}
	if len(headA) >= 6 && strings.Contains(b, string(headA)) {
		return true
	}
	headB := []rune(b)
	if len(headB) > 12 {
		headB = headB[:12]
	}
	return len(headB) >= 6 && strings.Contains(a, string(headB))
}

func desktopPurchaseExpectationList(runID string) []desktopPurchaseExpectation {
	var list []desktopPurchaseExpectation
	if v, ok := desktopBoughtProducts.Load(strings.TrimSpace(runID)); ok {
		if old, ok := v.([]desktopPurchaseExpectation); ok {
			list = append(list, old...)
		}
	}
	return list
}

func desktopStorePurchaseExpectations(runID string, list []desktopPurchaseExpectation) {
	if len(list) > 20 {
		list = list[len(list)-20:]
	}
	desktopBoughtProducts.Store(runID, list)
}

func desktopUpdatePurchaseExpectation(list []desktopPurchaseExpectation, index int, title, price string) []desktopPurchaseExpectation {
	list[index].Title = title
	if price != "" {
		list[index].Price = price
	}
	return list
}

func desktopRememberPickedProduct(runID, title, price string) {
	runID = strings.TrimSpace(runID)
	title = desktopCompactShoppingText(title)
	price = strings.TrimSpace(price)
	if runID == "" || !desktopLooksLikeProductTitle(title) {
		return
	}
	list := desktopPurchaseExpectationList(runID)
	for i := range list {
		if desktopSameShoppingTitle(list[i].Title, title) {
			desktopStorePurchaseExpectations(runID, desktopUpdatePurchaseExpectation(list, i, title, price))
			return
		}
	}
	list = append(list, desktopPurchaseExpectation{Title: title, Price: price})
	desktopStorePurchaseExpectations(runID, list)
}

// desktopRememberBoughtProduct keeps the product-page read as the freshest
// expectation. A buy normally follows the latest pick, but when its title
// recognizably matches an earlier pick it refines that row instead. Price is
// variadic so older tests/callers using the title-only form still compile.
func desktopRememberBoughtProduct(runID, product string, price ...string) {
	runID = strings.TrimSpace(runID)
	product = desktopCompactShoppingText(product)
	p := ""
	if len(price) > 0 {
		p = strings.TrimSpace(price[0])
	}
	if runID == "" {
		return
	}
	list := desktopPurchaseExpectationList(runID)
	if !desktopLooksLikeProductTitle(product) {
		// Product pages sometimes expose a price-only document.title
		// (e.g. JD's "¥1.8 | ¥3.8"). Never overwrite a real picked title
		// with it, and still mark the latest unbought pick as bought so
		// the payment episode keeps the real product name for order-list
		// verification.
		if len(list) > 0 && !list[len(list)-1].Bought {
			if p != "" {
				list[len(list)-1].Price = p
			}
			list[len(list)-1].Bought = true
			desktopStorePurchaseExpectations(runID, list)
		}
		return
	}
	for i := range list {
		if desktopSameShoppingTitle(list[i].Title, product) {
			list = desktopUpdatePurchaseExpectation(list, i, product, p)
			list[i].Bought = true
			desktopStorePurchaseExpectations(runID, list)
			return
		}
	}
	// Search-card and product-page titles often differ in suffixes, pack-size
	// punctuation and promotion price. shop_buy follows the latest pick, so
	// an unmatched product-page read refines that row — but only while it is
	// still a bare pick. Refining a row an earlier shop_buy already committed
	// would erase that purchase from a deliberate multi-item order.
	if len(list) > 0 && !list[len(list)-1].Bought {
		list = desktopUpdatePurchaseExpectation(list, len(list)-1, product, p)
		list[len(list)-1].Bought = true
		desktopStorePurchaseExpectations(runID, list)
		return
	}
	list = append(list, desktopPurchaseExpectation{Title: product, Price: p, Bought: true})
	desktopStorePurchaseExpectations(runID, list)
}

func desktopPurchaseExpectations(runID string) []desktopPurchaseExpectation {
	if v, ok := desktopBoughtProducts.Load(strings.TrimSpace(runID)); ok {
		if list, ok := v.([]desktopPurchaseExpectation); ok {
			return append([]desktopPurchaseExpectation(nil), list...)
		}
	}
	return nil
}

func desktopBoughtProduct(runID string) string {
	list := desktopPurchaseExpectations(runID)
	if len(list) == 0 {
		return ""
	}
	return list[len(list)-1].Title
}

func desktopShoppingTitleKey(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// desktopShopMoneyCents parses the shop's displayed money string. Currency
// symbols and thousand separators are presentation; the comparison stays in
// the displayed currency because shop pages never mix currencies in one order.
func desktopShopMoneyCents(s string) (int64, bool) {
	var b strings.Builder
	for _, r := range strings.TrimSpace(s) {
		if unicode.IsDigit(r) || r == '.' {
			b.WriteRune(r)
		}
	}
	raw := b.String()
	if raw == "" || strings.Count(raw, ".") > 1 {
		return 0, false
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || v <= 0 {
		return 0, false
	}
	return int64(math.Round(v * 100)), true
}

func desktopShopLineQty(line browser.ShopLine) int {
	if line.Qty > 0 {
		return line.Qty
	}
	return 1
}

func desktopShopPageTotal(rb browser.ShopReadback) string {
	if strings.TrimSpace(rb.PayableTotal) != "" {
		return rb.PayableTotal
	}
	return rb.Total
}

// desktopShopOrderVerification is the order-page comparison layer. It gives
// the model the mismatch facts in plain language; it deliberately does not
// refuse the action because only the model can tell a legitimate coupon,
// shipping fee, gift or quantity choice from carried cart rows.
func desktopShopOrderVerification(scope agentruntime.Scope, rb browser.ShopReadback) string {
	if rb.Kind != "review" {
		return ""
	}
	expectations := desktopPurchaseExpectations(scope.RunID)
	if bought := desktopBoughtExpectations(expectations); len(bought) > 0 {
		// Only committed purchases count when at least one exists: unpurchased
		// picks are comparison browsing, not goods this order must carry.
		expectations = bought
	}
	if len(expectations) == 0 {
		return "ORDER_CHECK_INCOMPLETE: no shop_pick/shop_buy product and price was recorded in this run, so the order page cannot be mechanically compared. Read item count, titles, quantities and total carefully before shop_submit."
	}
	if len(rb.Lines) == 0 {
		return "ORDER_CHECK_INCOMPLETE: this is the order-review page but no priced item rows could be read. Verify the item count, titles, quantities and total against the task before shop_submit; do not assume they are right."
	}
	lines := make([]browser.ShopLine, 0, len(rb.Lines))
	seenLines := map[string]bool{}
	for _, line := range rb.Lines {
		key := desktopShoppingTitleKey(line.Title) + "|" + line.Price
		if key == "|" || seenLines[key] {
			continue
		}
		seenLines[key] = true
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return "ORDER_CHECK_INCOMPLETE: this is the order-review page but no usable item titles could be read. Verify the order manually before shop_submit."
	}

	var mismatches, facts []string
	if len(lines) != len(expectations) {
		mismatches = append(mismatches, fmt.Sprintf("page has %d priced item row(s), while this run recorded %d product(s)", len(lines), len(expectations)))
	}
	var expectedTotal int64
	expectedPriced := 0
	for _, exp := range expectations {
		match := -1
		for i, line := range lines {
			if desktopSameShoppingTitle(line.Title, exp.Title) || desktopShoppingTitleKey(line.Title) == desktopShoppingTitleKey(exp.Title) {
				match = i
				break
			}
		}
		if match < 0 {
			mismatches = append(mismatches, "expected item is absent from the order page: "+truncateDesktopRunes(exp.Title, 80))
			continue
		}
		line := lines[match]
		qty := desktopShopLineQty(line)
		fact := truncateDesktopRunes(line.Title, 70)
		if line.Price != "" {
			fact += " — " + line.Price
		}
		if qty != 1 {
			fact += fmt.Sprintf(" x%d", qty)
		}
		facts = append(facts, fact)
		expCents, expOK := desktopShopMoneyCents(exp.Price)
		lineCents, lineOK := desktopShopMoneyCents(line.Price)
		switch {
		case expOK && lineOK:
			if lineCents > expCents {
				mismatches = append(mismatches, fmt.Sprintf("unit price for %q is %s on the order page, but the recorded product price was %s", truncateDesktopRunes(exp.Title, 50), line.Price, exp.Price))
			} else if lineCents < expCents {
				// A lower order-page price is a promotion or coupon in the
				// buyer's favor, not carried goods. Accusing it would send the
				// model back to "fix" a correct order and oscillate.
				facts[len(facts)-1] += fmt.Sprintf(" (order price below the recorded %s — promotion/coupon in your favor)", exp.Price)
			}
			expectedTotal += expCents * int64(qty)
			expectedPriced++
		case expOK && !lineOK:
			return "ORDER_CHECK_INCOMPLETE: the order page did not expose a readable unit price for " + truncateDesktopRunes(exp.Title, 70) + ". Verify price and total manually before shop_submit."
		}
	}
	if expectedPriced > 0 && expectedTotal > 0 {
		if total := desktopShopPageTotal(rb); total != "" {
			if totalCents, ok := desktopShopMoneyCents(total); ok {
				allowance := expectedTotal / 2
				if allowance < 2000 { // shipping on a very cheap item is noise; carried cart rows are orders of magnitude larger
					allowance = 2000
				}
				if totalCents > expectedTotal+allowance {
					mismatches = append(mismatches, fmt.Sprintf("page total %s is far above the recorded merchandise total about ¥%.2f", total, float64(expectedTotal)/100))
				}
			}
		}
	}
	if len(mismatches) > 0 {
		return "ORDER_CHECK_MISMATCH: 这不是要买的商品（或订单金额不对）。回去修正购物车/订单页后再提交；不要直接提交。\n- " + strings.Join(mismatches, "\n- ") + "\nrecorded expectation: " + desktopFormatPurchaseExpectations(expectations)
	}
	return "ORDER_CHECK_OK: order-review rows match the recorded shop_pick/shop_buy expectation: " + strings.Join(facts, "; ")
}

func desktopBoughtExpectations(list []desktopPurchaseExpectation) []desktopPurchaseExpectation {
	out := make([]desktopPurchaseExpectation, 0, len(list))
	for _, exp := range list {
		if exp.Bought {
			out = append(out, exp)
		}
	}
	return out
}

func desktopFormatPurchaseExpectations(expectations []desktopPurchaseExpectation) string {
	parts := make([]string, 0, len(expectations))
	for _, exp := range expectations {
		part := truncateDesktopRunes(exp.Title, 70)
		if exp.Price != "" {
			part += " — " + exp.Price
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, "; ")
}

func desktopShopOffersSchema() map[string]any {
	return map[string]any{
		"type":        "array",
		"description": "shop_compare_offers: [{site, title, price, shipping?, url?}], price like ¥1299 or $19.99. Never converts currencies.",
		"items":       map[string]any{"type": "object"},
	}
}

func desktopShopReadback(scope agentruntime.Scope, session *browser.BrowserAgentSession) (string, error) {
	rb, err := session.ShopReadback()
	if err != nil {
		return "", err
	}
	// An order centre lists every past order of the account. Narrow it to
	// this purchase's order before anything reads it, so the model and the
	// receipt both see one order and its number instead of a history.
	page := rb
	rb = desktopNarrowOrderListToPurchase(scope, rb)
	narrowed := len(page.Orders) > 1 && len(rb.Orders) == 1
	desktopObservePaymentReadback(scope, rb)
	desktopNoteOrderReadback(scope, rb)
	body, _ := json.Marshal(rb)
	text := string(body)
	if check := desktopShopOrderVerification(scope, rb); check != "" {
		text += "\n" + check
	}
	// If the run reached the order-confirm page without a valid bought product
	// title (for example, direct navigation to a product page whose title was
	// price-only), capture the confirmed line items so the upcoming payment
	// episode can still narrow the order list after hand-back.
	if strings.EqualFold(strings.TrimSpace(rb.Kind), "review") && rb.SubmitControl &&
		len(rb.Lines) > 0 && len(rb.Lines) <= 5 &&
		len(desktopBoughtExpectations(desktopPurchaseExpectations(scope.RunID))) == 0 {
		for _, line := range rb.Lines {
			desktopRememberBoughtProduct(scope.RunID, line.Title, line.Price)
		}
	}
	// The run learns only from this text, and the ledger prompt was fixed at
	// turn start: it never hears that its own readback just closed the
	// episode. A verification run that cannot see that keeps hunting for
	// proof — in run_f5062af3 it wandered 60+ rounds and re-bought. Say the
	// verdict in the result itself.
	if episode, ok := desktopPaymentEpisodeFor(scope); ok && episode.ContinuationRun != "" && episode.ContinuationRun == strings.TrimSpace(scope.RunID) {
		// The scope line rides every owner readback, not only the residual
		// payment-flag path: the confusion that listed the whole order
		// history (2026-12-05) happened on the order-list page, where no
		// payment flag ever fires. Without a mechanical line between "this
		// purchase" and history, the model compiles everything it can see.
		scopeNote := "VERIFY_SCOPE: 汇报只含本次这一笔订单；不得罗列购物车内容、其它历史订单或候选商品——订单列表页上的其它订单看一眼就够，不要抄进汇报。"
		if !episode.CreatedAt.IsZero() {
			scopeNote += "本次支付发起时间约为 " + episode.CreatedAt.Local().Format("2006-01-02 15:04") + "；下单时间明显早于此的订单一定不是本次订单。"
		}
		if narrowed {
			scopeNote += "本次订单已由 host 机械收窄到这一单，readback 里只有它和它的订单号；订单号、商品、金额以 readback 为准。"
		}
		text += "\n" + scopeNote
		switch episode.State {
		case desktopPaymentSucceeded:
			text += "\nPAYMENT_VERIFIED: this desktop's payment episode is mechanically closed as succeeded. Verification is done — report the order details you have and finish. Do not search or buy again."
		case desktopPaymentFailed:
			text += "\nPAYMENT_VERIFIED: this desktop's payment episode is mechanically closed as failed. Report 购物失败 and finish; a retry belongs to a new turn."
		case desktopPaymentUnverified:
			text += "\nPAYMENT_VERIFIED: this desktop's payment episode is closed as unverified. Report 支付结果未能核验 and finish."
		}
	}
	return text, nil
}

func desktopShopCompareOffers(args map[string]any) (string, error) {
	raw, err := json.Marshal(args["offers"])
	var offers []browser.ShopOffer
	if err == nil {
		err = json.Unmarshal(raw, &offers)
	}
	if err != nil || len(offers) == 0 {
		return "", fmt.Errorf("shop_compare_offers requires offers: [{site, title, price}]")
	}
	if len(offers) > 100 {
		offers = offers[:100]
	}
	ranked, bad := browser.CompareOffers(offers)
	return browser.FormatOfferComparison(ranked, bad), nil
}

func desktopShopPickText(pick browser.ShopPickResult) string {
	picked := pick.Picked
	title := strings.TrimSpace(picked.Title)
	if title == "" {
		title = strings.TrimSpace(picked.Text)
	}
	var b strings.Builder
	b.WriteString("selected product")
	if title != "" {
		b.WriteString(": " + title)
	}
	if picked.Price != "" {
		b.WriteString(" — " + picked.Price)
	}
	if picked.Sales != "" {
		b.WriteString(" — " + picked.Sales)
	}
	if picked.URL != "" {
		b.WriteString("\n" + picked.URL)
	}
	if len(pick.Candidates) > 1 {
		b.WriteString("\nalternatives:")
		for i, c := range pick.Candidates[1:] {
			line := strings.TrimSpace(c.Title)
			if line == "" {
				line = strings.TrimSpace(c.Text)
			}
			if line == "" {
				line = c.URL
			}
			fmt.Fprintf(&b, "\n%d. %s", i+2, truncateDesktopRunes(line, 100))
			if c.Price != "" {
				b.WriteString(" — " + c.Price)
			}
		}
	}
	return b.String()
}

// desktopShopBuyText reports the buy-bar click so the model knows where the
// page landed, or which variant it still has to pick before retrying.
func desktopShopBuyText(buy browser.ShopBuyResult) string {
	var b strings.Builder
	if buy.Product != "" {
		b.WriteString("product: " + truncateDesktopRunes(buy.Product, 120))
		if buy.Price != "" {
			b.WriteString(" — " + buy.Price)
		}
		b.WriteString("\n")
	}
	if buy.NeedSpec {
		b.WriteString("pick a variant first: click one option text on the page for each group, then call shop_buy again.")
		for _, g := range buy.SpecGroups {
			b.WriteString("\n- " + g.Name + ": " + strings.Join(g.Options, " / "))
		}
		if len(buy.Found) > 0 {
			b.WriteString("\nbuy controls on page: " + strings.Join(buy.Found, ", "))
		}
		return strings.TrimSpace(b.String())
	}
	if buy.Clicked != "" {
		b.WriteString("clicked: " + buy.Clicked)
		if strings.Contains(buy.Clicked, "购物车") || strings.Contains(strings.ToLower(buy.Clicked), "cart") {
			b.WriteString("\npath guidance: the cart is only for a deliberate multi-item merged order. For a single item, return to the product page and use shop_buy mode=buy_now (立即购买) instead — it skips the cart so pre-existing cart goods cannot ride into the order.")
		} else {
			b.WriteString("\npath guidance: buy_now/立即购买 is the preferred single-item path because it skips the cart; continue on the order-review page and do not open the cart.")
		}
	}
	landed := buy.LandedURL != "" && buy.LandedURL != buy.PageURL
	if landed {
		b.WriteString("\nlanded: " + buy.LandedURL)
	}
	if buy.Note != "" {
		b.WriteString("\n" + buy.Note)
	}
	if buy.Clicked != "" && !landed && buy.Note == "" {
		// Without this line the output reads exactly like a successful buy,
		// and the model retries the same click forever while the page sits
		// still (JD bot5 run_da707b87, 2026-12-03: three buy retries, then
		// re-picking other products, then closing the browser window in
		// frustration). A motionless click on JD is usually a slider
		// verification overlay or a variant toast the scan did not parse.
		b.WriteString("\nTHE CLICK DID NOT CHANGE THE PAGE — the buy did not happen. Do not retry shop_buy blindly: screenshot once and look for a slider/captcha overlay (then use request_scan) or a variant/toast prompt; if a variant must be chosen, click one option text on the page first.")
	}
	if buy.Clicked == "" && len(buy.Found) > 0 {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("buy controls on page: " + strings.Join(buy.Found, ", "))
	}
	return strings.TrimSpace(b.String())
}

// desktopShopSubmitText reports the guarded final commit. Reaching the
// cashier or payment page after the click is the success path; the readback
// afterwards proves what the order actually became.
func desktopShopSubmitText(su browser.ShopSubmitResult) string {
	var b strings.Builder
	if su.Clicked != "" {
		b.WriteString("clicked: " + su.Clicked)
	} else if len(su.Found) > 0 {
		b.WriteString("submit controls on page: " + strings.Join(su.Found, ", "))
	}
	if su.LandedURL != "" {
		b.WriteString("\nlanded: " + su.LandedURL)
		if su.LandedTitle != "" {
			b.WriteString(" — " + truncateDesktopRunes(su.LandedTitle, 100))
		}
	} else if su.PageURL != "" {
		b.WriteString("\npage: " + su.PageURL)
	}
	if su.Clicked != "" {
		b.WriteString("\nnext: call shop_readback once on the resulting page and report the order id, payment status, address, items and total. If the page is a cashier/payment page that still needs a pay click, verify the amount and call shop_submit once more — the person confirms each commit separately.")
	}
	if su.Note != "" {
		b.WriteString("\n" + su.Note)
	}
	return strings.TrimSpace(b.String())
}

// desktopShopCheckoutText makes the safe settlement transition explicit. The
// important protocol fact is that reaching the order-review page is not
// payment: the final submit/pay click remains a separate guarded step.
func desktopShopCheckoutText(co browser.ShopCheckoutResult) string {
	var b strings.Builder
	if co.Clicked != "" {
		b.WriteString("clicked: " + co.Clicked)
	} else if co.State == "order" {
		b.WriteString("already on the order/payment review page; no settlement click was needed")
	} else if co.State != "" {
		b.WriteString("page state: " + co.State)
	}
	if co.LandedURL != "" {
		b.WriteString("\nlanded: " + co.LandedURL)
		if co.LandedTitle != "" {
			b.WriteString(" — " + truncateDesktopRunes(co.LandedTitle, 100))
		}
	} else if co.PageURL != "" {
		b.WriteString("\npage: " + co.PageURL)
	}
	if co.Cart != nil {
		if audit, err := json.Marshal(co.Cart); err == nil {
			b.WriteString("\ncart audit (read-only; use these checked/title/qty/price facts to correct the cart yourself when needed): ")
			b.Write(audit)
		}
	}
	if co.State == "order" {
		b.WriteString("\nnext: verify item, quantity, delivery address and total on this page; do not return to the cart or call shop_buy again. The final submit/pay control must be clicked once as a separate single step so the person can confirm it.")
	}
	if co.Note != "" {
		b.WriteString("\n" + co.Note)
	}
	if len(co.Found) > 0 {
		b.WriteString("\nsettlement controls on page: " + strings.Join(co.Found, ", "))
	}
	return strings.TrimSpace(b.String())
}

func truncateDesktopRunes(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n]) + "…"
}
