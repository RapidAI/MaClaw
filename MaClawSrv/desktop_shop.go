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
	return string(body), nil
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

func truncateDesktopRunes(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n]) + "…"
}
