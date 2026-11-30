package main

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/browser"
)

// Shopping helpers. shop_pick opens a product page; it never submits an order
// or payment. shop_readback/shop_compare_offers stay read-only.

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
	if buy.LandedURL != "" && buy.LandedURL != buy.PageURL {
		b.WriteString("\nlanded: " + buy.LandedURL)
	}
	if buy.Note != "" {
		b.WriteString("\n" + buy.Note)
	}
	if buy.Clicked == "" && len(buy.Found) > 0 {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("buy controls on page: " + strings.Join(buy.Found, ", "))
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
