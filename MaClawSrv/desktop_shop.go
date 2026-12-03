package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/browser"
)

// Shopping helpers. shop_pick opens a product page; it never submits an order
// or payment. shop_readback/shop_compare_offers stay read-only.

// desktopBoughtProducts remembers the product title each run actually bought
// (captured at shop_buy). shop_checkout uses it as the expectation for the
// deterministic cart audit: only that row may stay checked into settlement.
// In-memory is deliberate — a restarted run re-buys or re-navigates, and an
// empty expectation degrades to the pre-audit behavior rather than refusing.
var desktopBoughtProducts sync.Map // runID -> product title

func desktopRememberBoughtProduct(runID, product string) {
	runID, product = strings.TrimSpace(runID), strings.TrimSpace(product)
	if runID == "" || product == "" {
		return
	}
	desktopBoughtProducts.Store(runID, product)
}

func desktopBoughtProduct(runID string) string {
	if v, ok := desktopBoughtProducts.Load(strings.TrimSpace(runID)); ok {
		if title, ok := v.(string); ok {
			return title
		}
	}
	return ""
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
	desktopObservePaymentReadback(scope, rb)
	desktopNoteOrderReadback(scope, rb)
	body, _ := json.Marshal(rb)
	text := string(body)
	// The run learns only from this text, and the ledger prompt was fixed at
	// turn start: it never hears that its own readback just closed the
	// episode. A verification run that cannot see that keeps hunting for
	// proof — in run_f5062af3 it wandered 60+ rounds and re-bought. Say the
	// verdict in the result itself.
	if episode, ok := desktopPaymentEpisodeFor(scope); ok && episode.ContinuationRun != "" && episode.ContinuationRun == strings.TrimSpace(scope.RunID) {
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
