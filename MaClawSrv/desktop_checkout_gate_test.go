package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/browser"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

func bindDesktopCheckoutApprovalForTest(scope agentruntime.Scope, question string) string {
	desktopRestartPaymentEpisode(scope)
	approvalID := browser.IssueCheckoutApprovalID(question)
	desktopNotePaymentApproval(scope, question, approvalID)
	return approvalID
}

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
		{"navigate", map[string]any{"url": "https://trade.jd.com/shopping-order/getOrderInfo.action"}},
	}
	for _, action := range actions {
		ask, hold := desktopHoldCheckout(context.Background(), scope, nil, ":1", action.name, action.args)
		if !hold || !strings.Contains(ask.Question, "确认支付") || !strings.Contains(ask.Question, "面包") || strings.Contains(ask.Question, "牛奶") {
			t.Fatalf("%s hold=%v ask=%#v", action.name, hold, ask)
		}
	}
	composite := []struct {
		name string
		args map[string]any
	}{
		{"script", map[string]any{"script": `document.querySelector('button').innerText.includes('提交订单'); button.click()`}},
		{"type", map[string]any{"text": "abc\n"}},
		{"app_run", map[string]any{"steps": []any{
			map[string]any{"action": "type", "text": "x"},
			map[string]any{"action": "click", "x": 10, "y": 20},
		}}},
		{"task_run", map[string]any{"steps": []any{
			map[string]any{"action": "type", "params": map[string]string{"text": "x"}},
			map[string]any{"action": "click", "params": map[string]string{"text": "立即支付"}},
		}}},
	}
	for _, action := range composite {
		ask, hold := desktopHoldCheckout(context.Background(), scope, nil, ":1", action.name, action.args)
		if !hold || ask.Refusal == nil || !strings.Contains(ask.Refusal.Error(), "单步") {
			t.Fatalf("composite %s was not hard-refused: hold=%v ask=%#v", action.name, hold, ask)
		}
		if result, err := desktopCheckoutPause(scope, ask); err == nil || result != "" {
			t.Fatalf("composite %s pause result=%q err=%v", action.name, result, err)
		}
	}
	addAsk, addHold := desktopHoldCheckout(context.Background(), scope, nil, ":1", "click", map[string]any{"text": "加入购物车"})
	if addHold || addAsk.Question != "" {
		t.Fatalf("add to cart held: %#v", addAsk)
	}
	navAsk, navHold := desktopHoldCheckout(context.Background(), scope, nil, ":1", "navigate", map[string]any{"url": "https://item.jd.com/100012043978.html"})
	if navHold || navAsk.Question != "" {
		t.Fatalf("product-page navigate held: %#v", navAsk)
	}
	approval, hold := desktopHoldCheckout(context.Background(), scope, nil, ":1", "click", map[string]any{"text": "提交订单"})
	if !hold || approval.Question == "" {
		t.Fatalf("unconfirmed commit was not held: %#v hold=%v", approval, hold)
	}
	approvalID := bindDesktopCheckoutApprovalForTest(scope, approval.Question)
	if _, ok := browser.RecordCheckoutConfirmationForApproval("tenant-a:alice", "确认支付 ¥88", approval.Question, approvalID); !ok {
		t.Fatal("record")
	}
	if ask, hold := desktopHoldCheckout(context.Background(), scope, nil, ":1", "click", map[string]any{"text": "提交订单"}); hold || ask.Question != "" {
		t.Fatalf("confirmed click still held: %#v", ask)
	}
	if browser.CheckoutReady("tenant-a:alice", "应付 ¥88.00") {
		t.Fatal("the gate left a spent confirmation reusable")
	}
	if ask, hold := desktopHoldCheckout(context.Background(), scope, nil, ":1", "app_run", map[string]any{"steps": []any{map[string]any{"action": "click", "x": 3, "y": 4}}}); !hold || !strings.Contains(ask.Question, "确认支付") {
		t.Fatalf("second commit did not require a fresh confirmation: hold=%v ask=%#v", hold, ask)
	}
}

// The person's confirmation is recorded under their own account; an isolated
// bot's ::desk:: scope must resolve to the same owner or the confirmation can
// never be spent (regression: hub bot kept re-asking 确认支付 forever).
func TestCheckoutOwnerIgnoresDesktopBotSuffix(t *testing.T) {
	scope := agentruntime.Scope{TenantID: "tenant-hub", UserID: desktop.BotDesktopUser("u_person", "bot_x"), InstanceID: "inst-bot-x"}
	want := browser.CheckoutOwnerForInstance("tenant-hub:u_person", "inst-bot-x")
	if got := desktopCheckoutOwner(scope); got != want {
		t.Fatalf("owner=%q want %q", got, want)
	}
	other := scope
	other.UserID = desktop.BotDesktopUser("u_person", "bot_y")
	other.InstanceID = "inst-bot-y"
	if desktopCheckoutOwner(other) == want {
		t.Fatal("two isolated bots share one checkout capability owner")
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

	approval, hold := desktopHoldCheckout(context.Background(), scope, nil, ":1", "click", map[string]any{"text": "提交订单"})
	if !hold || approval.Question == "" {
		t.Fatalf("unconfirmed commit was not held: %#v hold=%v", approval, hold)
	}
	approvalID := bindDesktopCheckoutApprovalForTest(scope, approval.Question)
	if _, ok := browser.RecordCheckoutConfirmationForApproval("tenant-a:alice", "确认支付 ¥66", approval.Question, approvalID); !ok {
		t.Fatal("record")
	}
	if ask, hold := desktopHoldCheckout(context.Background(), scope, nil, ":1", "click", map[string]any{"text": "提交订单"}); hold || ask.Question != "" {
		t.Fatalf("confirmed click still held: %#v", ask)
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

func TestCheckoutAuthorizationPauseReservesDesktopWithoutHandoff(t *testing.T) {
	oldLedger := desktopLedgerDir
	ledgerDir := t.TempDir()
	desktopLedgerDir = func() string { return ledgerDir }
	scope := agentruntime.Scope{TenantID: "tenant-authz", UserID: "alice", InstanceID: "inst-authz", RunID: "run-authz"}
	key := desktopRunKey(scope.TenantID, scope.UserID)
	t.Cleanup(func() {
		desktopLedgerDir = oldLedger
		desktopHandoff.Delete(desktopHandoffKey(scope.TenantID, scope.UserID, scope.InstanceID))
		desktopAttention.Delete(desktopHandoffKey(scope.TenantID, scope.UserID, scope.InstanceID))
		desktopPersonInstance.Delete(key)
		desktopResumeFocus.Delete(desktopResumeKey(scope))
		desktopResumeUser.Delete(key)
		desktopLoginDocument.Delete(key)
		desktopClearRunFinishFacts(scope.RunID)
		desktopRunsMu.Lock()
		delete(desktopHolds, key)
		desktopRunsMu.Unlock()
	})

	result, err := desktopCheckoutPause(scope, desktopCheckoutApproval{
		Question: browser.CheckoutConfirmQuestionForPage("提交订单", nil, "应付总额 1.43"),
		Options:  []string{"确认支付 1.43", "取消支付"},
	})
	if err != nil || !agent.IsAskUserResult(result) {
		t.Fatalf("pause=%q err=%v", result, err)
	}
	asked, parsed := agent.ParseAskUserResult(result)
	if !parsed || asked.InputType != "choice" || len(asked.Options) != 2 || asked.Options[0] != "确认支付 1.43" || asked.Options[1] != "取消支付" {
		t.Fatalf("structured checkout approval=%#v parsed=%v", asked, parsed)
	}
	if _, handedOff := desktopHandoff.Load(desktopHandoffKey(scope.TenantID, scope.UserID, scope.InstanceID)); handedOff {
		t.Fatal("typed payment authorization transferred keyboard control")
	}
	if attention, _ := desktopAttention.Load(desktopHandoffKey(scope.TenantID, scope.UserID, scope.InstanceID)); attention != nil {
		t.Fatalf("typed payment authorization reused takeover attention: %v", attention)
	}
	desktopRunsMu.Lock()
	holds := desktopHolds[key]
	person, personHeld := desktopPersonInstance.Load(key)
	desktopRunsMu.Unlock()
	if holds != 1 || !personHeld || person != scope.InstanceID {
		t.Fatalf("authorization did not reserve the desktop: holds=%d person=%v held=%v", holds, person, personHeld)
	}
	episode, ok := desktopPaymentEpisodeFor(scope)
	if !ok || episode.State != desktopPaymentAwaitingUser || episode.OriginRunID != scope.RunID {
		t.Fatalf("payment episode=%#v ok=%v", episode, ok)
	}
	kind, self := desktopBlockerKind("payment_authorization")
	if kind != "payment_authorization" || self {
		t.Fatalf("authorization blocker=%q self=%v", kind, self)
	}
}

func TestCheckoutApprovalQuestionBindsDesktopSpend(t *testing.T) {
	prevPage := desktopReadCheckoutPage
	prevAt := desktopCheckoutElementAt
	oldLedger := desktopLedgerDir
	ledgerDir := t.TempDir()
	desktopLedgerDir = func() string { return ledgerDir }
	scope := agentruntime.Scope{TenantID: "tenant-bound", UserID: "alice", RunID: "run-bound-origin", InstanceID: "inst-bound"}
	owner := "tenant-bound:alice"
	key := desktopRunKey(scope.TenantID, scope.UserID)
	t.Cleanup(func() {
		desktopReadCheckoutPage = prevPage
		desktopCheckoutElementAt = prevAt
		desktopLedgerDir = oldLedger
		browser.ClearCheckoutConfirmation(owner)
		browser.ClearRunCheckoutCommit(scope.RunID)
		desktopLedgerRunKeys.Delete(scope.RunID)
		desktopHandoff.Delete(desktopHandoffKey(scope.TenantID, scope.UserID, scope.InstanceID))
		desktopAttention.Delete(desktopHandoffKey(scope.TenantID, scope.UserID, scope.InstanceID))
		desktopPersonInstance.Delete(key)
		desktopResumeFocus.Delete(desktopResumeKey(scope))
		desktopResumeUser.Delete(key)
		desktopRunsMu.Lock()
		delete(desktopHolds, key)
		desktopRunsMu.Unlock()
	})
	pageText := "应付总额 ¥7.65\n收货地址"
	desktopReadCheckoutPage = func(*browser.BrowserAgentSession) browser.CheckoutPage {
		return browser.CheckoutPage{URL: "https://shop.example/checkout", Context: pageText, Focused: "提交订单"}
	}
	desktopCheckoutElementAt = func(context.Context, agentruntime.Scope, *browser.BrowserAgentSession, string, float64, float64) (string, string) {
		return "提交订单", "提交订单"
	}

	approval, hold := desktopHoldCheckout(context.Background(), scope, nil, ":1", "click", map[string]any{"text": "提交订单"})
	if !hold || approval.Question == "" {
		t.Fatalf("initial commit was not held: %#v hold=%v", approval, hold)
	}
	result, err := desktopCheckoutPause(scope, approval)
	if err != nil || !agent.IsAskUserResult(result) {
		t.Fatalf("pause=%q err=%v", result, err)
	}
	asked, parsed := agent.ParseAskUserResult(result)
	approvalID := browser.ParseCheckoutApprovalID(asked.Context)
	if !parsed || approvalID == "" {
		t.Fatalf("checkout approval ticket missing: %#v parsed=%v", asked, parsed)
	}

	wrongQuestion := browser.CheckoutConfirmQuestionForPage("立即支付", nil, pageText)
	if wrongQuestion == approval.Question {
		t.Fatal("test questions collided")
	}
	if _, ok := browser.RecordCheckoutConfirmationForApproval(owner, "确认支付 7.65", wrongQuestion, browser.IssueCheckoutApprovalID(wrongQuestion)); !ok {
		t.Fatal("record wrong-question approval")
	}
	if again, held := desktopHoldCheckout(context.Background(), scope, nil, ":1", "click", map[string]any{"text": "提交订单"}); !held {
		t.Fatalf("approval for another checkout question spent here: %#v", again)
	}
	if _, pending := browser.PendingCheckoutConfirmation(owner); !pending {
		t.Fatal("mismatched approval was consumed")
	}

	if _, ok := browser.RecordCheckoutConfirmationForApproval(owner, "确认支付 7.65", approval.Question, approvalID); !ok {
		t.Fatal("record exact approval")
	}
	if again, held := desktopHoldCheckout(context.Background(), scope, nil, ":1", "click", map[string]any{"text": "提交订单"}); held || again.Question != "" {
		t.Fatalf("exact approval did not admit the commit: %#v hold=%v", again, held)
	}
	if _, pending := browser.PendingCheckoutConfirmation(owner); pending {
		t.Fatal("exact approval remained reusable")
	}
	episode, ok := desktopPaymentEpisodeFor(scope)
	if !ok || episode.State != desktopPaymentVerifying || episode.ApprovalHash == "" || episode.ApprovalID != approvalID {
		t.Fatalf("bound approval did not open verification with its fingerprint: %#v", episode)
	}
}

func TestPaymentCancelAnswerCancelsEpisodeAndBlocksCommit(t *testing.T) {
	prevPage := desktopReadCheckoutPage
	prevAt := desktopCheckoutElementAt
	oldLedger := desktopLedgerDir
	ledgerDir := t.TempDir()
	desktopLedgerDir = func() string { return ledgerDir }
	owner := "tenant-cancel:alice"
	origin := agentruntime.Scope{TenantID: "tenant-cancel", UserID: "alice", InstanceID: "inst-cancel", RunID: "run-origin"}
	continuation := origin
	continuation.RunID = "run-cancel"
	t.Cleanup(func() {
		desktopReadCheckoutPage = prevPage
		desktopCheckoutElementAt = prevAt
		desktopLedgerDir = oldLedger
		browser.ClearCheckoutConfirmation(owner)
		browser.ClearRunCheckoutCommit(origin.RunID)
		browser.ClearRunCheckoutCommit(continuation.RunID)
		desktopLedgerRunKeys.Delete(origin.RunID)
		desktopLedgerRunKeys.Delete(continuation.RunID)
	})
	desktopRestartPaymentEpisode(origin)
	question := browser.CheckoutConfirmQuestionForPage("提交订单", nil, "应付总额 1.43")
	if _, ok := browser.RecordCheckoutConfirmationForApproval(owner, "确认支付 1.43", question, browser.IssueCheckoutApprovalID(question)); !ok {
		t.Fatal("record")
	}
	wrapped := agent.FormatPendingAskUserAnswerHint("当前页面识别到的应付金额是 1.43", "取消支付", "")
	turn := agentruntime.TurnRequest{Input: agentservice.ExecuteRequest{
		Message:             agentservice.Message{Content: wrapped},
		RawUserContent:      "2",
		ResolvedUserContent: "取消支付",
	}}
	if !desktopPaymentCancelOnTurn(turn, continuation) {
		t.Fatal("exact cancellation answer did not cancel the payment episode")
	}
	episode, ok := desktopPaymentEpisodeFor(continuation)
	if !ok || episode.State != desktopPaymentCanceled || episode.ContinuationRun != continuation.RunID {
		t.Fatalf("canceled episode=%#v ok=%v", episode, ok)
	}
	if amount, pending := browser.PendingCheckoutConfirmation(owner); pending {
		t.Fatalf("cancellation left a spendable amount confirmation %q", amount)
	}

	desktopReadCheckoutPage = func(*browser.BrowserAgentSession) browser.CheckoutPage {
		return browser.CheckoutPage{URL: "https://shop.example/checkout", Context: "应付 ¥1.43\n收货地址", Focused: "提交订单"}
	}
	desktopCheckoutElementAt = func(context.Context, agentruntime.Scope, *browser.BrowserAgentSession, string, float64, float64) (string, string) {
		return "提交订单", "提交订单"
	}
	approval, hold := desktopHoldCheckout(context.Background(), continuation, nil, ":1", "click", map[string]any{"text": "提交订单"})
	if !hold {
		t.Fatal("canceled payment commit was not intercepted")
	}
	if result, err := desktopCheckoutPause(continuation, approval); err == nil || !strings.Contains(err.Error(), "取消") || result != "" {
		t.Fatalf("canceled checkout pause result=%q err=%v", result, err)
	}
	if kind, self := desktopBlockerKind("payment_canceled"); kind != "payment_canceled" || self {
		t.Fatalf("cancellation blocker=%q self=%v", kind, self)
	}
	if lines := desktopRunMeasuredResults(continuation.RunID); len(lines) != 1 || lines[0] != "支付结果：用户已取消" {
		t.Fatalf("cancellation measured results=%#v", lines)
	}
	episode, ok = desktopPaymentEpisodeFor(continuation)
	if !ok || episode.State != desktopPaymentCanceled || episode.ContinuationRun != continuation.RunID {
		t.Fatalf("canceled episode restarted: %#v ok=%v", episode, ok)
	}
	if refusal := desktopPaymentBuyRefusal(continuation); !strings.Contains(refusal, "canceled") {
		t.Fatalf("cancellation did not mechanically refuse repurchase: %q", refusal)
	}
}

func TestCanceledPaymentEpisodeReachesPromptWithoutOtherLedgerEntries(t *testing.T) {
	oldLedger := desktopLedgerDir
	ledgerDir := t.TempDir()
	desktopLedgerDir = func() string { return ledgerDir }
	t.Cleanup(func() { desktopLedgerDir = oldLedger })
	scope := agentruntime.Scope{TenantID: "tenant-cancel-prompt", UserID: "alice", InstanceID: "inst-cancel-prompt", RunID: "run-cancel-prompt"}
	desktopStorePaymentEpisode(scope, desktopPaymentEpisode{
		State:           desktopPaymentCanceled,
		ContinuationRun: scope.RunID,
		Confirmation:    "person canceled payment",
	})
	prompt := desktopLedgerPromptText(scope)
	if !strings.Contains(prompt, "explicitly canceled") || !strings.Contains(prompt, "PAYMENT STATE") {
		t.Fatalf("canceled payment state missing from prompt: %q", prompt)
	}
}

// shop_submit is the deterministic final commit: the gate must hold it for
// the person's confirmation exactly like a manual click on 提交订单, and let
// it through once that confirmation is recorded — regression coverage for the
// JD run where the model spent minutes hunting the submit ref before the gate
// ever saw a commit.
func TestCheckoutGateHoldsDeterministicShopSubmit(t *testing.T) {
	prevPage := desktopReadCheckoutPage
	oldLedger := desktopLedgerDir
	ledgerDir := t.TempDir()
	desktopLedgerDir = func() string { return ledgerDir }
	t.Cleanup(func() {
		desktopReadCheckoutPage = prevPage
		desktopLedgerDir = oldLedger
		desktopLedgerRunKeys.Delete("run-submit")
		browser.ClearCheckoutConfirmation("tenant-a:alice")
		browser.ClearRunCart("run-submit")
	})
	desktopReadCheckoutPage = func(*browser.BrowserAgentSession) browser.CheckoutPage {
		return browser.CheckoutPage{
			URL: "https://trade.jd.com/shopping/order/getOrderInfo.action", Context: "应付总额 ¥88.00\n收货地址 北京",
			Focused: "", Selected: []string{"牛奶"},
		}
	}
	scope := agentruntime.Scope{TenantID: "tenant-a", UserID: "alice", RunID: "run-submit", InstanceID: "inst-submit"}
	approval, hold := desktopHoldCheckout(context.Background(), scope, nil, ":1", "shop_submit", map[string]any{})
	if !hold || !strings.Contains(approval.Question, "确认支付") {
		t.Fatalf("shop_submit was not held for confirmation: hold=%v ask=%#v", hold, approval)
	}
	approvalID := bindDesktopCheckoutApprovalForTest(scope, approval.Question)
	if _, ok := browser.RecordCheckoutConfirmationForApproval("tenant-a:alice", "确认支付 ¥88", approval.Question, approvalID); !ok {
		t.Fatal("record")
	}
	if ask, hold := desktopHoldCheckout(context.Background(), scope, nil, ":1", "shop_submit", map[string]any{}); hold || ask.Question != "" {
		t.Fatalf("confirmed shop_submit still held: %#v", ask)
	}
	if browser.CheckoutReady("tenant-a:alice", "应付总额 ¥88.00") {
		t.Fatal("the gate left a spent confirmation reusable")
	}
}

// desktopCheckoutGateStateCleanup drops the process state a checkout hold
// leaves behind: the hold count, the ownership pin and the handoff flags.
// The pin is per user, so a test that keeps it makes the next test of the
// same user read a desktop that is "at the keyboard" and refuse its step.
func desktopCheckoutGateStateCleanup(scope agentruntime.Scope) {
	key := desktopRunKey(scope.TenantID, scope.UserID)
	handoffKey := desktopHandoffKey(scope.TenantID, scope.UserID, scope.InstanceID)
	desktopHandoff.Delete(handoffKey)
	desktopHandoffRun.Delete(handoffKey)
	desktopHandoffAt.Delete(handoffKey)
	desktopHandoffWaiting.Delete(handoffKey)
	desktopHandoffWaitReason.Delete(handoffKey)
	desktopHandoffTakeoverOK.Delete(handoffKey)
	desktopAttention.Delete(handoffKey)
	desktopAttentionRun.Delete(handoffKey)
	desktopPersonInstance.Delete(key)
	desktopResumeFocus.Delete(desktopResumeKey(scope))
	desktopResumeUser.Delete(key)
	desktopLoginDocument.Delete(key)
	desktopClearRunFinishFacts(scope.RunID)
	desktopRunsMu.Lock()
	delete(desktopHolds, key)
	delete(desktopSpentHolds, key)
	desktopRunsMu.Unlock()
}

// A commit on the cashier page moves money and can drop straight into a
// bank password, OTP or scan. The gate must hand the desktop to the person
// with the takeover button there, not ask for a typed confirmation the bot
// would spend clicking 立即支付 itself.
func TestCheckoutGateHandsOffCashierPaymentToThePerson(t *testing.T) {
	prevPage := desktopReadCheckoutPage
	oldLedger := desktopLedgerDir
	ledgerDir := t.TempDir()
	desktopLedgerDir = func() string { return ledgerDir }
	scope := agentruntime.Scope{TenantID: "tenant-a", UserID: "alice", RunID: "run-cashier", InstanceID: "inst-cashier"}
	t.Cleanup(func() {
		desktopReadCheckoutPage = prevPage
		desktopLedgerDir = oldLedger
		desktopLedgerRunKeys.Delete("run-cashier")
		browser.ClearCheckoutConfirmation("tenant-a:alice")
		browser.ClearRunCart("run-cashier")
		desktopCheckoutGateStateCleanup(scope)
	})
	desktopReadCheckoutPage = func(*browser.BrowserAgentSession) browser.CheckoutPage {
		return browser.CheckoutPage{
			URL: "https://pay.jd.com/cashier", Context: "应付金额 ¥40.20",
			Focused: "立即支付", Selected: nil,
		}
	}
	approval, hold := desktopHoldCheckout(context.Background(), scope, nil, ":1", "click", map[string]any{"text": "立即支付"})
	if !hold || !approval.Takeover {
		t.Fatalf("cashier payment click did not become a takeover hold: hold=%v ask=%#v", hold, approval)
	}
	marker, err := desktopCheckoutPause(scope, approval)
	if err != nil {
		t.Fatalf("pause: %v", err)
	}
	if !strings.Contains(marker, "人类接管") || !strings.Contains(marker, "takeover") {
		t.Fatalf("cashier hold is not a takeover handoff: %q", marker)
	}
	if strings.Contains(marker, "确认支付") {
		t.Fatalf("cashier hold must not ask for the typed bot-click confirmation: %q", marker)
	}

	// The order-review page stays on the typed confirmation path: submitting
	// the order only creates it, money has not moved yet.
	desktopReadCheckoutPage = func(*browser.BrowserAgentSession) browser.CheckoutPage {
		return browser.CheckoutPage{
			URL: "https://trade.jd.com/shopping/order/getOrderInfo.action", Context: "应付总额 ¥40.20",
			Focused: "提交订单", Selected: nil,
		}
	}
	review, hold := desktopHoldCheckout(context.Background(), scope, nil, ":1", "click", map[string]any{"text": "提交订单"})
	if !hold || review.Takeover {
		t.Fatalf("order review submit must keep the typed confirmation path: hold=%v ask=%#v", hold, review)
	}
}

// JD's in-stock order-submit page carries no 提交订单 button: the red control
// is 立即支付 ¥34.50 on trade.jd.com, which is not a cashier host. The
// proactive round check must hand the desktop over there — the run that
// sat 20+ rounds on exactly that page never got a prompt (run_96cc4efd).
func TestProactivePaymentHoldFiresOnJDOrderPayPage(t *testing.T) {
	prevPage := desktopReadCheckoutPage
	oldLedger := desktopLedgerDir
	ledgerDir := t.TempDir()
	desktopLedgerDir = func() string { return ledgerDir }
	t.Cleanup(func() {
		desktopReadCheckoutPage = prevPage
		desktopLedgerDir = oldLedger
		desktopLedgerRunKeys.Delete("run-proactive-jd")
		desktopReviewDwell.Delete("run-proactive-jd")
		browser.ClearRunCart("run-proactive-jd")
	})
	desktopReadCheckoutPage = func(*browser.BrowserAgentSession) browser.CheckoutPage {
		return browser.CheckoutPage{
			URL:     "https://trade.jd.com/shopping/order/getOrderInfo.action",
			Context: "商品结算\n收货人信息 张三 北京海淀区上地街道 上地东路\n红牛饮料 500ml\n应付总额 ¥34.50\n立即支付",
		}
	}
	scope := agentruntime.Scope{TenantID: "tenant-a", UserID: "alice", RunID: "run-proactive-jd", InstanceID: "inst-proactive-jd"}
	approval, hold := desktopProactivePaymentHold(context.Background(), scope)
	if !hold || !approval.Takeover {
		t.Fatalf("JD order-pay page did not become a proactive takeover: hold=%v ask=%#v", hold, approval)
	}
}

// The order list carries row-level 去支付 buttons too, but paying there is
// not this run's boundary: several order numbers, no single payable/address
// block. It must never escalate, however many rounds pass.
func TestProactivePaymentHoldIgnoresOrderListPage(t *testing.T) {
	prevPage := desktopReadCheckoutPage
	oldLedger := desktopLedgerDir
	ledgerDir := t.TempDir()
	desktopLedgerDir = func() string { return ledgerDir }
	t.Cleanup(func() {
		desktopReadCheckoutPage = prevPage
		desktopLedgerDir = oldLedger
		desktopLedgerRunKeys.Delete("run-proactive-list")
		desktopReviewDwell.Delete("run-proactive-list")
	})
	desktopReadCheckoutPage = func(*browser.BrowserAgentSession) browser.CheckoutPage {
		return browser.CheckoutPage{
			URL:     "https://order.jd.com/center/list.action",
			Context: "我的订单\n订单号:12345678901 红牛饮料 应付 ¥34.50 去支付\n订单号:98765432109 面包 应付 ¥10.00 去支付",
		}
	}
	scope := agentruntime.Scope{TenantID: "tenant-a", UserID: "alice", RunID: "run-proactive-list", InstanceID: "inst-proactive-list"}
	for round := 0; round < desktopReviewDwellRounds+2; round++ {
		if approval, hold := desktopProactivePaymentHold(context.Background(), scope); hold {
			t.Fatalf("order list page escalated at round %d: %#v", round, approval)
		}
	}
}

// A review page whose commit is 提交订单 keeps the typed path, but the host
// does not wait forever for the model to call shop_submit: after
// desktopReviewDwellRounds on the unsubmitted page it asks the person itself.
func TestProactiveReviewDwellEscalatesToTypedConfirmation(t *testing.T) {
	prevPage := desktopReadCheckoutPage
	oldLedger := desktopLedgerDir
	ledgerDir := t.TempDir()
	desktopLedgerDir = func() string { return ledgerDir }
	t.Cleanup(func() {
		desktopReadCheckoutPage = prevPage
		desktopLedgerDir = oldLedger
		desktopLedgerRunKeys.Delete("run-proactive-dwell")
		desktopReviewDwell.Delete("run-proactive-dwell")
		browser.ClearRunCart("run-proactive-dwell")
	})
	desktopReadCheckoutPage = func(*browser.BrowserAgentSession) browser.CheckoutPage {
		return browser.CheckoutPage{
			URL:     "https://trade.jd.com/shopping/order/getOrderInfo.action",
			Context: "商品结算\n收货人信息 张三 北京海淀区上地街道\n红牛饮料\n应付总额 ¥34.50\n提交订单",
		}
	}
	scope := agentruntime.Scope{TenantID: "tenant-a", UserID: "alice", RunID: "run-proactive-dwell", InstanceID: "inst-proactive-dwell"}
	for round := 1; round < desktopReviewDwellRounds; round++ {
		if approval, hold := desktopProactivePaymentHold(context.Background(), scope); hold {
			t.Fatalf("review page escalated too early at round %d: %#v", round, approval)
		}
	}
	approval, hold := desktopProactivePaymentHold(context.Background(), scope)
	if !hold || approval.Takeover {
		t.Fatalf("review dwell did not escalate to the typed confirmation: hold=%v ask=%#v", hold, approval)
	}
	if !strings.Contains(approval.Question, "34.50") {
		t.Fatalf("escalated confirmation does not bind the page amount: %q", approval.Question)
	}

	// Once the episode owns the page the escalation goes quiet: a second
	// question must not stack on the awaiting one.
	bindDesktopCheckoutApprovalForTest(scope, approval.Question)
	if again, hold := desktopProactivePaymentHold(context.Background(), scope); hold {
		t.Fatalf("proactive hold re-fired over an awaiting episode: %#v", again)
	}
}

// Leaving the review page resets the dwell count: a run that goes back to
// the cart to fix the selection is not racing a stale counter when it
// returns to the review page.
func TestProactiveReviewDwellResetsOffReviewPage(t *testing.T) {
	prevPage := desktopReadCheckoutPage
	oldLedger := desktopLedgerDir
	ledgerDir := t.TempDir()
	desktopLedgerDir = func() string { return ledgerDir }
	t.Cleanup(func() {
		desktopReadCheckoutPage = prevPage
		desktopLedgerDir = oldLedger
		desktopLedgerRunKeys.Delete("run-proactive-reset")
		desktopReviewDwell.Delete("run-proactive-reset")
		browser.ClearRunCart("run-proactive-reset")
	})
	review := browser.CheckoutPage{
		URL:     "https://trade.jd.com/shopping/order/getOrderInfo.action",
		Context: "商品结算\n收货人信息 张三 北京海淀区上地街道\n红牛饮料\n应付总额 ¥34.50\n提交订单",
	}
	cart := browser.CheckoutPage{
		URL:     "https://cart.jd.com/cart.action",
		Context: "购物车\n红牛饮料\n去结算 (1)",
	}
	page := review
	desktopReadCheckoutPage = func(*browser.BrowserAgentSession) browser.CheckoutPage { return page }
	scope := agentruntime.Scope{TenantID: "tenant-a", UserID: "alice", RunID: "run-proactive-reset", InstanceID: "inst-proactive-reset"}
	for round := 1; round < desktopReviewDwellRounds; round++ {
		_, _ = desktopProactivePaymentHold(context.Background(), scope)
	}
	page = cart
	_, _ = desktopProactivePaymentHold(context.Background(), scope)
	page = review
	for round := 1; round < desktopReviewDwellRounds; round++ {
		if approval, hold := desktopProactivePaymentHold(context.Background(), scope); hold {
			t.Fatalf("dwell counter survived the cart detour: round %d ask=%#v", round, approval)
		}
	}
	if _, hold := desktopProactivePaymentHold(context.Background(), scope); !hold {
		t.Fatal("dwell escalation did not fire after a fresh full dwell")
	}
}

// The typed confirmation must never arm a payment-verb page: shop_submit's
// synthetic target label always reads 提交订单/支付, so without the page
// facts the bot clicked 立即支付 itself after the person's amount answer
// (bot_23cbe66792abd6a8, 2026-12-03 09:46). The commit classification reads
// the page: an order page whose forward control is payment is a takeover.
func TestCheckoutGateShopSubmitOnPayVerbPageIsTakeover(t *testing.T) {
	prevPage := desktopReadCheckoutPage
	oldLedger := desktopLedgerDir
	ledgerDir := t.TempDir()
	desktopLedgerDir = func() string { return ledgerDir }
	scope := agentruntime.Scope{TenantID: "tenant-a", UserID: "alice", RunID: "run-payverb-submit", InstanceID: "inst-payverb-submit"}
	t.Cleanup(func() {
		desktopReadCheckoutPage = prevPage
		desktopLedgerDir = oldLedger
		desktopLedgerRunKeys.Delete("run-payverb-submit")
		browser.ClearCheckoutConfirmation("tenant-a:alice")
		browser.ClearRunCart("run-payverb-submit")
		desktopCheckoutGateStateCleanup(scope)
	})
	desktopReadCheckoutPage = func(*browser.BrowserAgentSession) browser.CheckoutPage {
		return browser.CheckoutPage{
			URL:     "https://trade.jd.com/shopping/order/getOrderInfo.action",
			Context: "商品结算\n收货人信息 张三 北京海淀区上地街道\n红牛饮料 500ml\n应付总额 ¥34.50\n立即支付",
		}
	}
	approval, hold := desktopHoldCheckout(context.Background(), scope, nil, ":1", "shop_submit", map[string]any{})
	if !hold || !approval.Takeover {
		t.Fatalf("shop_submit on a 立即支付 order page must be a takeover, not a typed confirmation: hold=%v ask=%#v", hold, approval)
	}
	marker, err := desktopCheckoutPause(scope, approval)
	if err != nil {
		t.Fatalf("pause: %v", err)
	}
	if !strings.Contains(marker, "人类接管") {
		t.Fatalf("pay-verb order page hold is not a takeover handoff: %q", marker)
	}
	if strings.Contains(marker, "确认支付 ¥") || strings.Contains(marker, "应付总额") {
		t.Fatalf("pay-verb order page must not offer the typed bot-click confirmation: %q", marker)
	}
	// The episode is a manual step: the person's hand-back, not a chat
	// answer, moves it into verification.
	episode, ok := desktopPaymentEpisodeFor(scope)
	if !ok || episode.UserStep != desktopPaymentStepManual {
		t.Fatalf("takeover episode is not a manual user step: %#v", episode)
	}
}

// The payment-success narrative is host-verifiable: a finish claiming the
// payment succeeded or was confirmed with no mechanical evidence is the
// model papering over a confirmation answer that never parsed. Evidence —
// a terminal episode or the run's own readback — must make the same words
// pass, because the verification report needs them.
func TestFinishRejectsUnverifiedPaymentSuccessClaim(t *testing.T) {
	oldLedger := desktopLedgerDir
	ledgerDir := t.TempDir()
	desktopLedgerDir = func() string { return ledgerDir }
	scope := agentruntime.Scope{TenantID: "tenant-a", UserID: "alice", RunID: "run-claim-check", InstanceID: "inst-claim-check"}
	t.Cleanup(func() {
		desktopLedgerDir = oldLedger
		desktopLedgerRunKeys.Delete("run-claim-check")
		desktopOrderSnapshots.Delete("run-claim-check")
	})
	if !desktopFinishClaimsUnverifiedPayment(scope, "好的，支付成功，订单已经提交。") {
		t.Fatal("a payment-success claim with no evidence must be rejected")
	}
	if !desktopFinishClaimsUnverifiedPayment(scope, "你已确认支付，我这就提交。") {
		t.Fatal("a confirmation claim with no evidence must be rejected")
	}
	if desktopFinishClaimsUnverifiedPayment(scope, "购物车里有 3 件商品，合计 ¥20。") {
		t.Fatal("plain cart facts are not a payment claim")
	}
	// Mechanical readback evidence makes the same words truthful.
	desktopOrderSnapshots.Store("run-claim-check", browser.ShopReadback{PaymentStatus: "支付成功"})
	if desktopFinishClaimsUnverifiedPayment(scope, "支付成功，订单号 123。") {
		t.Fatal("a success claim backed by the run's readback evidence must pass")
	}
	desktopOrderSnapshots.Delete("run-claim-check")
	// A terminal succeeded episode is evidence too, even in another run's
	// report about it.
	desktopStorePaymentEpisode(scope, desktopPaymentEpisode{State: desktopPaymentSucceeded})
	if desktopFinishClaimsUnverifiedPayment(scope, "支付成功。") {
		t.Fatal("a success claim backed by the terminal episode must pass")
	}
}

// The hand-back protocol chain is fragile: the person can pay on a phone,
// hand back by typing chat text, or the display takeover flag never clears.
// Mechanical success evidence in the bot's own active tab is stronger than
// any of those control events, so it closes an episode that is still
// awaiting the person instead of waiting for a transition that never comes.
// (JD bot1 run_83dbd165, 2026-12-03.)
func TestPaymentEvidenceClosesAwaitingManualEpisode(t *testing.T) {
	oldLedger := desktopLedgerDir
	ledgerDir := t.TempDir()
	desktopLedgerDir = func() string { return ledgerDir }
	t.Cleanup(func() { desktopLedgerDir = oldLedger })
	scope := agentruntime.Scope{TenantID: "tenant-a", UserID: "alice", RunID: "run-evidence-awaiting", InstanceID: "inst-evidence"}
	desktopBeginManualPaymentEpisode(scope)
	episode, ok := desktopPaymentEpisodeFor(scope)
	if !ok || episode.State != desktopPaymentAwaitingUser {
		t.Fatalf("episode did not open awaiting: %#v", episode)
	}
	// A later continuation run — not the origin run — reads the success page.
	verify := scope
	verify.RunID = "run-evidence-continuation"
	desktopObservePaymentReadback(verify, browser.ShopReadback{PaymentStatus: "支付成功"})
	episode, ok = desktopPaymentEpisodeFor(scope)
	if !ok || episode.State != desktopPaymentSucceeded {
		t.Fatalf("awaiting episode did not close on success evidence: %#v", episode)
	}
}

// Negative control: a terminal episode is never rewritten by later familiar
// page text, exactly as before.
func TestPaymentEvidenceDoesNotRewriteTerminalEpisode(t *testing.T) {
	oldLedger := desktopLedgerDir
	ledgerDir := t.TempDir()
	desktopLedgerDir = func() string { return ledgerDir }
	t.Cleanup(func() { desktopLedgerDir = oldLedger })
	scope := agentruntime.Scope{TenantID: "tenant-a", UserID: "alice", RunID: "run-evidence-terminal", InstanceID: "inst-evidence-t"}
	desktopBeginManualPaymentEpisode(scope)
	desktopObservePaymentReadback(scope, browser.ShopReadback{PaymentStatus: "支付成功"})
	episode, ok := desktopPaymentEpisodeFor(scope)
	if !ok || episode.State != desktopPaymentSucceeded {
		t.Fatalf("setup: episode not succeeded: %#v", episode)
	}
	later := scope
	later.RunID = "run-evidence-later"
	desktopObservePaymentReadback(later, browser.ShopReadback{PaymentStatus: "支付失败"})
	episode, _ = desktopPaymentEpisodeFor(scope)
	if episode.State != desktopPaymentSucceeded {
		t.Fatalf("terminal episode rewritten by later evidence: %#v", episode)
	}
}

// The cashier page carries a celebratory 订单提交成功 banner next to the
// payment-method offers. That banner only means the order was created: with
// 微信支付/收银台 chrome on the page no money has moved, and the episode must
// stay open. (Review finding, JD bot1, 2026-12-03.)
func TestPaymentEvidenceIgnoresCashierSubmitBanner(t *testing.T) {
	oldLedger := desktopLedgerDir
	ledgerDir := t.TempDir()
	desktopLedgerDir = func() string { return ledgerDir }
	t.Cleanup(func() { desktopLedgerDir = oldLedger })
	scope := agentruntime.Scope{TenantID: "tenant-a", UserID: "alice", RunID: "run-cashier-banner", InstanceID: "inst-cashier"}
	desktopBeginManualPaymentEpisode(scope)
	text := "订单提交成功，请尽快付款\n收银台\n微信支付\n支付宝支付\n剩余支付时间 23:59\n应付金额 ¥5.90"
	rb := browser.ParseShopPage("https://pay.jd.com/cashier", text)
	if rb.PaymentStatus == "下单成功" || rb.PaymentStatus == "支付成功" {
		t.Fatalf("cashier banner misread as success: %q", rb.PaymentStatus)
	}
	desktopObservePaymentReadback(scope, rb)
	episode, ok := desktopPaymentEpisodeFor(scope)
	if !ok || episode.State != desktopPaymentAwaitingUser {
		t.Fatalf("cashier banner closed the episode: %#v", episode)
	}
}

// The proactive round scan is the host's own eyes: an awaiting episode closes
// on the success page even when the model never calls shop_readback.
func TestProactiveScanClosesAwaitingEpisodeOnSuccessPage(t *testing.T) {
	prevPage := desktopReadCheckoutPage
	oldLedger := desktopLedgerDir
	ledgerDir := t.TempDir()
	desktopLedgerDir = func() string { return ledgerDir }
	t.Cleanup(func() {
		desktopReadCheckoutPage = prevPage
		desktopLedgerDir = oldLedger
		desktopLedgerRunKeys.Delete("run-proactive-close")
		desktopReviewDwell.Delete("run-proactive-close")
	})
	desktopReadCheckoutPage = func(*browser.BrowserAgentSession) browser.CheckoutPage {
		return browser.CheckoutPage{
			URL:     "https://success.jd.com/paySuccess.action",
			Context: "支付成功\n订单号:12345678901\n应付金额 ¥5.90\n查看订单",
		}
	}
	scope := agentruntime.Scope{TenantID: "tenant-a", UserID: "alice", RunID: "run-proactive-close", InstanceID: "inst-proactive-close"}
	desktopBeginManualPaymentEpisode(scope)
	if _, hold := desktopProactivePaymentHold(context.Background(), scope); hold {
		t.Fatalf("success page held as a payment boundary")
	}
	episode, ok := desktopPaymentEpisodeFor(scope)
	if !ok || episode.State != desktopPaymentSucceeded {
		t.Fatalf("proactive scan did not close the awaiting episode: %#v", episode)
	}
}

func TestDesktopWindowLooksLikeBrowser(t *testing.T) {
	cases := []struct {
		title, class string
		want         bool
	}{
		{"猕猴桃汁 - 京东", "chromium", true},
		{"可口可乐 - item.jd.com - Chromium", "chromium-browser", true},
		{"京东收银台 - Google Chrome", "google-chrome", true},
		{"Mozilla Firefox", "firefox", true},
		{"终端", "gnome-terminal", false},
		{"文件管理器", "nautilus", false},
		{"京东JD.COM官网 - Microsoft Edge", "msedge", true},
	}
	for _, c := range cases {
		if got := desktopWindowLooksLikeBrowser(c.title, c.class); got != c.want {
			t.Errorf("title=%q class=%q: got %v want %v", c.title, c.class, got, c.want)
		}
	}
}

// A takeover the person walks away from must not suppress the boundary
// forever: past the verification grace the proactive scan re-fires the
// handoff, inside the grace the honest verify path is undisturbed.
// (bot2 2026-12-03: takeover 13:48, person left unpaid, resume 13:51, the
// 立即支付 page never re-asked while the bot kept working it.)
func TestAbandonedManualTakeoverRearmsAfterGrace(t *testing.T) {
	oldLedger := desktopLedgerDir
	ledgerDir := t.TempDir()
	desktopLedgerDir = func() string { return ledgerDir }
	t.Cleanup(func() { desktopLedgerDir = oldLedger })
	scope := agentruntime.Scope{TenantID: "tenant-a", UserID: "alice", RunID: "run-rearm", InstanceID: "inst-rearm"}
	desktopBeginManualPaymentEpisode(scope)
	if desktopAbandonedManualTakeover(scope) {
		t.Fatal("fresh episode must stay inside the verification grace")
	}
	// Age the episode past the grace. The store layer stamps UpdatedAt=now on
	// every write, so the aging goes into the file directly.
	episode, ok := desktopPaymentEpisodeFor(scope)
	if !ok {
		t.Fatal("episode missing")
	}
	episode.UpdatedAt = time.Now().Add(-(desktopTakeoverRearmGrace + time.Minute))
	episode.CreatedAt = episode.UpdatedAt
	writePaymentEpisodeAged(t, scope, episode)
	if !desktopAbandonedManualTakeover(scope) {
		t.Fatal("stale awaiting-manual episode should re-arm")
	}
	// Authorization (typed-confirmation) episodes never re-arm as takeover:
	// their surface is the typed answer, not the person's hands.
	episode.UserStep = desktopPaymentStepAuthorization
	desktopStorePaymentEpisode(scope, episode)
	if desktopAbandonedManualTakeover(scope) {
		t.Fatal("authorization episode must not re-arm as a manual takeover")
	}
}

// writePaymentEpisodeAged writes the episode file without the store layer's
// UpdatedAt refresh, so a test can age an episode past the rearm grace.
func writePaymentEpisodeAged(t *testing.T, scope agentruntime.Scope, episode desktopPaymentEpisode) {
	t.Helper()
	body, err := json.Marshal(episode)
	if err != nil {
		t.Fatal(err)
	}
	path := desktopPaymentEpisodePath(desktopLedgerKey(scope))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
}

// A verification continuation that still sees the cashier must not be turned
// back into a payment handoff. The page is the evidence surface it is meant
// to read; a commit attempt is refused as verification misuse, and the
// episode stays verifying instead of being rewritten to awaiting_user.
func TestCheckoutPauseDoesNotReRaisePaymentDuringVerification(t *testing.T) {
	oldLedger := desktopLedgerDir
	ledgerDir := t.TempDir()
	desktopLedgerDir = func() string { return ledgerDir }
	t.Cleanup(func() {
		desktopLedgerDir = oldLedger
		desktopLedgerRunKeys.Delete("run-verify-gate")
	})
	scope := agentruntime.Scope{TenantID: "tenant-a", UserID: "alice", RunID: "run-verify-gate", InstanceID: "inst-verify-gate"}
	desktopStorePaymentEpisode(scope, desktopPaymentEpisode{
		State:           desktopPaymentVerifying,
		UserStep:        desktopPaymentStepManual,
		OriginRunID:     "run-origin-gate",
		ContinuationRun: scope.RunID,
	})
	text, err := desktopCheckoutPause(scope, desktopCheckoutApproval{Takeover: true})
	if err == nil || !strings.Contains(err.Error(), "核验") {
		t.Fatalf("verification commit was not refused as verification misuse: text=%q err=%v", text, err)
	}
	if strings.Contains(text, "ASK_USER") || strings.Contains(text, "人类接管") {
		t.Fatalf("verification re-raised a payment takeover: %q", text)
	}
	episode, ok := desktopPaymentEpisodeFor(scope)
	if !ok || episode.State != desktopPaymentVerifying || episode.ContinuationRun != scope.RunID {
		t.Fatalf("verification episode rewritten by the residual cashier: %#v", episode)
	}
}
