package main

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/browser"
	"github.com/RapidAI/CodeClaw/corelib/llm"
)

// desktopTurnTextLLMCall runs a short, bounded text-only classification call
// using the active turn's LLM config (already captured in desktopScanVisionConfigs).
// Returns ("", false) when no model is configured or the call fails.
func desktopTurnTextLLMCall(scope agentruntime.Scope, prompt string, maxTokens int, timeout time.Duration) (string, bool) {
	key, err := desktopUserKey(scope)
	if err != nil || key == "" {
		return "", false
	}
	raw, loaded := desktopScanVisionConfigs.Load(key)
	if !loaded {
		return "", false
	}
	cfg, _ := raw.(corelib.MaclawLLMConfig)
	if strings.TrimSpace(cfg.URL) == "" || strings.TrimSpace(cfg.Model) == "" {
		return "", false
	}
	cctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	client := &http.Client{Timeout: timeout}
	messages := []interface{}{map[string]interface{}{
		"role":    "user",
		"content": prompt,
	}}
	var resp *llm.Response
	if strings.EqualFold(strings.TrimSpace(cfg.Protocol), "anthropic") {
		resp, err = llm.DoAnthropicRequestWithOptions(cctx, cfg, messages, nil, client, llm.AnthropicMessagesRequestOptions{MaxTokens: maxTokens})
	} else {
		resp, err = llm.DoOpenAIRequestWithOptions(cctx, cfg, messages, nil, client, llm.OpenAIChatRequestOptions{
			PassThrough: map[string]interface{}{"max_tokens": maxTokens},
		})
	}
	if err != nil || resp == nil || len(resp.Choices) == 0 {
		return "", false
	}
	return strings.TrimSpace(resp.Choices[0].Message.Content), true
}

const desktopOrderListMatchPrompt = "You are verifying which single order in a shopping site's order history belongs to the current purchase.\n" +
	"Match semantically across any site or language (product titles may be shortened/rephrased, timestamps may be localized or relative like '刚刚'/'Today').\n" +
	"Rules:\n" +
	"- Pick ONE order only if it clearly matches the purchased product/price AND was placed around or after the payment start time.\n" +
	"- If NO order matches, or if two or more orders are equally plausible (ambiguous), answer NONE.\n" +
	"- Answer with ONLY the 1-based order index number (e.g. 1) or NONE. Nothing else.\n\n"

// desktopMatchOrderListLLM semantically narrows a multi-order list to the
// single order belonging to this purchase when deterministic title/time rules
// could not narrow it. Returns (0-based index, true) or (-1, false). Tests
// may replace it.
var desktopMatchOrderListLLM = func(scope agentruntime.Scope, episode desktopPaymentEpisode, orders []browser.ShopOrder) (int, bool) {
	if len(orders) < 2 || len(episode.Items) == 0 {
		return -1, false
	}
	var b strings.Builder
	b.WriteString(desktopOrderListMatchPrompt)
	b.WriteString("Current purchase:\n")
	if !episode.CreatedAt.IsZero() {
		b.WriteString("- Payment started at: ")
		b.WriteString(episode.CreatedAt.Local().Format("2006-01-02 15:04:05"))
		b.WriteString("\n")
	}
	for _, it := range episode.Items {
		b.WriteString("- Item: ")
		b.WriteString(it.Title)
		if strings.TrimSpace(it.Price) != "" {
			b.WriteString(" (price: ")
			b.WriteString(strings.TrimSpace(it.Price))
			b.WriteString(")")
		}
		b.WriteString("\n")
	}
	b.WriteString("\nOrders on page:\n")
	limit := len(orders)
	if limit > 15 {
		limit = 15
	}
	for i := 0; i < limit; i++ {
		o := orders[i]
		st := strings.TrimSpace(o.PaymentStatus)
		if st == "" {
			st = strings.TrimSpace(o.Status)
		}
		fmt.Fprintf(&b, "[%d] id=%s | time=%s | status=%s | total=%s | items=",
			i+1,
			strings.TrimSpace(o.ID),
			strings.TrimSpace(o.Time),
			st,
			strings.TrimSpace(o.Total),
		)
		titles := make([]string, 0, len(o.Items))
		for _, line := range o.Items {
			if t := strings.TrimSpace(line.Title); t != "" {
				titles = append(titles, t)
			}
		}
		b.WriteString(strings.Join(titles, "; "))
		b.WriteString("\n")
	}
	ans, ok := desktopTurnTextLLMCall(scope, b.String(), 12, 10*time.Second)
	if !ok {
		return -1, false
	}
	upper := strings.ToUpper(strings.TrimSpace(ans))
	if upper == "" || strings.Contains(upper, "NONE") {
		return -1, false
	}
	// Accept a single clean integer like "1" or "[1]".
	cleaned := strings.Trim(upper, "[]()# .。:：")
	idx, err := strconv.Atoi(cleaned)
	if err != nil || idx < 1 || idx > limit {
		return -1, false
	}
	return idx - 1, true
}

const desktopOrderStatusClassifyPrompt = "Classify the payment/order outcome of this single shopping order readback from any website or language.\n" +
	"Answer with exactly ONE word:\n" +
	"- SUCCEEDED: payment succeeded or the order is confirmed/paid/awaiting shipment/preparing/delivering/completed (e.g. Order placed, Paid, 买家已付款, 商家已接单, 拼单成功, 待发货, 配送中).\n" +
	"- FAILED: payment failed, declined, or the order was cancelled/closed (e.g. Payment declined, Cancelled, 支付失败, 已取消, 交易关闭).\n" +
	"- PENDING: unpaid, awaiting payment, still in checkout/cart review, or unclear.\n\n"

// desktopClassifyOrderPaymentStatus semantically classifies a single-order
// readback's payment status across any shopping site or language when the
// deterministic status vocabulary does not recognize it. Tests may replace it.
var desktopClassifyOrderPaymentStatus = func(scope agentruntime.Scope, rb browser.ShopReadback) (desktopPaymentEpisodeState, bool) {
	var b strings.Builder
	b.WriteString(desktopOrderStatusClassifyPrompt)
	fmt.Fprintf(&b, "Site: %s\nKind: %s\nOrderIDs: %s\nPaymentStatus: %s\nTotal: %s\nSubmitControl: %v\n",
		strings.TrimSpace(rb.Site),
		strings.TrimSpace(rb.Kind),
		strings.Join(rb.OrderIDs, ", "),
		strings.TrimSpace(rb.PaymentStatus),
		strings.TrimSpace(rb.Total),
		rb.SubmitControl,
	)
	for i, line := range rb.Lines {
		if i >= 5 {
			break
		}
		fmt.Fprintf(&b, "Line %d: title=%s | price=%s | status=%s\n",
			i+1,
			strings.TrimSpace(line.Title),
			strings.TrimSpace(line.Price),
			strings.TrimSpace(line.Status),
		)
	}
	ans, ok := desktopTurnTextLLMCall(scope, b.String(), 8, 10*time.Second)
	if !ok {
		return "", false
	}
	upper := strings.ToUpper(strings.TrimSpace(ans))
	switch {
	case strings.Contains(upper, "SUCCEEDED"):
		return desktopPaymentSucceeded, true
	case strings.Contains(upper, "FAILED"):
		return desktopPaymentFailed, true
	case strings.Contains(upper, "PENDING"):
		return "", true
	default:
		return "", false
	}
}
