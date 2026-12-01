package main

import (
	"context"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/browser"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

func TestCheckoutGateStopsEveryActionUntilThePersonConfirms(t *testing.T) {
	prevPage := desktopReadCheckoutPage
	prevAt := desktopCheckoutElementAt
	oldLedger := desktopLedgerDir
	ledgerDir := t.TempDir()
	desktopLedgerDir = func() string { return ledgerDir }
	t.Cleanup(func() {
		desktopReadCheckoutPage = prevPage
		desktopCheckoutElementAt = prevAt
		desktopLedgerDir = oldLedger
		desktopLedgerRunKeys.Delete("run-pay")
		browser.ClearCheckoutConfirmation("tenant-a:alice")
		browser.ClearRunCart("run-pay")
	})
	desktopReadCheckoutPage = func(*browser.BrowserAgentSession) browser.CheckoutPage {
		return browser.CheckoutPage{
			URL: "https://shop.example/checkout", Context: "应付 ¥88.00\n收货地址",
			Focused: "提交订单", Selected: []string{"牛奶", "面包"},
		}
	}
	desktopCheckoutElementAt = func(context.Context, agentruntime.Scope, *browser.BrowserAgentSession, string, float64, float64) (string, string) {
		return "提交订单", "提交订单"
	}
	browser.NoteRunCartAdd("run-pay", "牛奶")
	scope := agentruntime.Scope{TenantID: "tenant-a", UserID: "alice", RunID: "run-pay", InstanceID: "inst-pay"}
	actions := []struct {
		name string
		args map[string]any
	}{
		{"click", map[string]any{"text": "提交订单"}},
		{"press", map[string]any{"key": "Return"}},
		{"type", map[string]any{"text": "\n"}},
		{"app_run", map[string]any{"steps": []any{map[string]any{"action": "click", "x": 10, "y": 20}}}},
		{"computer", map[string]any{"actions": []any{map[string]any{"type": "keypress", "keys": []any{"ENTER"}}}}},
		{"task_run", map[string]any{"steps": []any{map[string]any{"action": "click", "params": map[string]string{"text": "立即支付"}}}}},
		{"script", map[string]any{"script": `document.querySelector('button').innerText.includes('提交订单'); button.click()`}},
		{"navigate", map[string]any{"url": "https://trade.jd.com/shopping-order/getOrderInfo.action"}},
	}
	for _, action := range actions {
		ask, hold := desktopHoldCheckout(context.Background(), scope, nil, ":1", action.name, action.args)
		if !hold || !strings.Contains(ask, "确认支付") || !strings.Contains(ask, "面包") || strings.Contains(ask, "牛奶") {
			t.Fatalf("%s hold=%v ask=%q", action.name, hold, ask)
		}
	}
	addAsk, addHold := desktopHoldCheckout(context.Background(), scope, nil, ":1", "click", map[string]any{"text": "加入购物车"})
	if addHold || addAsk != "" {
		t.Fatalf("add to cart held: %q", addAsk)
	}
	navAsk, navHold := desktopHoldCheckout(context.Background(), scope, nil, ":1", "navigate", map[string]any{"url": "https://item.jd.com/100012043978.html"})
	if navHold || navAsk != "" {
		t.Fatalf("product-page navigate held: %q", navAsk)
	}
	if _, ok := browser.RecordCheckoutConfirmation("tenant-a:alice", "确认支付 ¥88"); !ok {
		t.Fatal("record")
	}
	if ask, hold := desktopHoldCheckout(context.Background(), scope, nil, ":1", "click", map[string]any{"text": "提交订单"}); hold || ask != "" {
		t.Fatalf("confirmed click still held: %q", ask)
	}
	if ask, hold := desktopHoldCheckout(context.Background(), scope, nil, ":1", "app_run", map[string]any{"steps": []any{map[string]any{"action": "click", "x": 3, "y": 4}}}); hold || ask != "" {
		t.Fatalf("confirmed app click still held: %q", ask)
	}
	if browser.CheckoutReady("tenant-a:alice", "应付 ¥88.00") {
		t.Fatal("app_run left the confirmation unused")
	}
}

// The person's confirmation is recorded under their own account; an isolated
// bot's ::desk:: scope must resolve to the same owner or the confirmation can
// never be spent (regression: hub bot kept re-asking 确认支付 forever).
func TestCheckoutOwnerIgnoresDesktopBotSuffix(t *testing.T) {
	scope := agentruntime.Scope{TenantID: "tenant-hub", UserID: desktop.BotDesktopUser("u_person", "bot_x")}
	if got := desktopCheckoutOwner(scope); got != "tenant-hub:u_person" {
		t.Fatalf("owner=%q", got)
	}
}

func TestCheckoutGateLeavesOrdinaryClicksAlone(t *testing.T) {
	prev := desktopReadCheckoutPage
	t.Cleanup(func() { desktopReadCheckoutPage = prev })
	desktopReadCheckoutPage = func(*browser.BrowserAgentSession) browser.CheckoutPage {
		return browser.CheckoutPage{URL: "https://shop.example/item", Focused: "搜索", Context: "搜索商品"}
	}
	scope := agentruntime.Scope{TenantID: "tenant-a", UserID: "alice", RunID: "run-look"}
	if ask, hold := desktopHoldCheckout(context.Background(), scope, nil, ":1", "click", map[string]any{"text": "加入购物车"}); hold {
		t.Fatal(ask)
	}
	if ask, hold := desktopHoldCheckout(context.Background(), scope, nil, ":1", "press", map[string]any{"key": "Return"}); hold {
		t.Fatal(ask)
	}
	if ask, hold := desktopHoldCheckout(context.Background(), scope, nil, ":1", "probe", nil); hold {
		t.Fatal(ask)
	}
}

func TestCheckoutCommitScopesTheOrderSuccessEvidence(t *testing.T) {
	prevPage := desktopReadCheckoutPage
	prevAt := desktopCheckoutElementAt
	oldLedger := desktopLedgerDir
	ledgerDir := t.TempDir()
	desktopLedgerDir = func() string { return ledgerDir }
	t.Cleanup(func() {
		desktopReadCheckoutPage = prevPage
		desktopCheckoutElementAt = prevAt
		desktopLedgerDir = oldLedger
		desktopLedgerRunKeys.Delete("run-evidence")
		browser.ClearCheckoutConfirmation("tenant-a:alice")
		browser.ClearRunCheckoutCommit("run-evidence")
	})
	desktopReadCheckoutPage = func(*browser.BrowserAgentSession) browser.CheckoutPage {
		return browser.CheckoutPage{
			URL: "https://shop.example/checkout", Context: "应付 ¥66.00\n收货地址",
			Focused: "提交订单", Selected: []string{"饮料"},
		}
	}
	desktopCheckoutElementAt = func(context.Context, agentruntime.Scope, *browser.BrowserAgentSession, string, float64, float64) (string, string) {
		return "提交订单", "提交订单"
	}
	scope := agentruntime.Scope{TenantID: "tenant-a", UserID: "alice", RunID: "run-evidence", InstanceID: "inst-evidence"}

	// Before this run commits anything, an order-success page is history it
	// walked into — the note must say so, or a fresh purchase that opens on
	// the previous order's page reads it as its own completion and stops.
	stale := desktopAnnotateOrderEvidence(scope, "page; page flags: order_success")
	if !strings.Contains(stale, "ORDER_EVIDENCE") || !strings.Contains(stale, "不能算完成证据") {
		t.Fatalf("uncommitted run read the stale page as its own: %q", stale)
	}
	if plain := desktopAnnotateOrderEvidence(scope, "page; page flags: login_wall"); strings.Contains(plain, "ORDER_EVIDENCE") {
		t.Fatalf("order note on a non-success page: %q", plain)
	}

	if _, ok := browser.RecordCheckoutConfirmation("tenant-a:alice", "确认支付 ¥66"); !ok {
		t.Fatal("record")
	}
	if ask, hold := desktopHoldCheckout(context.Background(), scope, nil, ":1", "click", map[string]any{"text": "提交订单"}); hold || ask != "" {
		t.Fatalf("confirmed click still held: %q", ask)
	}
	if !browser.RunHasCheckoutCommit("run-evidence") {
		t.Fatal("the confirmed commit did not mark the run")
	}
	episode, ok := desktopPaymentEpisodeFor(scope)
	if !ok || episode.State != desktopPaymentVerifying || episode.ContinuationRun != scope.RunID || episode.Confirmation == "" {
		t.Fatalf("typed confirmation did not open verification: %#v", episode)
	}
	// After its own commit the same page is this run's evidence: untouched.
	own := desktopAnnotateOrderEvidence(scope, "page; page flags: order_success")
	if strings.Contains(own, "ORDER_EVIDENCE") {
		t.Fatalf("this run's own success annotated as stale: %q", own)
	}
}
