package main

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/browser"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

func TestLoginFlagsStayAheadOfTheScreenshot(t *testing.T) {
	scope := agentruntime.Scope{TenantID: "tenant-shot", UserID: "alice", InstanceID: "shot-bot"}
	key := desktopHandoffKey(scope.TenantID, scope.UserID, scope.InstanceID)
	old := desktopReadPageFlags
	t.Cleanup(func() {
		desktopReadPageFlags = old
		desktopPageNeed.Delete(key)
		desktopHandoff.Delete(key)
		desktopAttention.Delete(key)
	})
	desktopReadPageFlags = func(*browser.BrowserAgentSession) (browser.BrowserPageFlags, error) {
		return browser.BrowserPageFlags{LoginWall: true}, nil
	}
	// A flag glued on after the screenshot is not the page. Words in the
	// reading, including "page flags:", are not a flag either.
	late := "clicked Continue\nscreen_vision:\n  e0 [text] \"Sign in\" center=1,2\n\x00[maclaw-model-image jpeg]"
	if got := desktopAttentionReason(appendDesktopPageFlags(late, map[string]interface{}{"page_flags": browser.BrowserPageFlags{LoginWall: true}})); got != "" {
		t.Fatalf("a flag after the screenshot counted as the page: %q", got)
	}
	shot := "clicked Continue\nscreen_vision:\n  e0 [text] \"page flags: mfa\" center=1,2\n\x00[maclaw-model-image jpeg]"
	out, err := desktopFinishObserved(context.Background(), scope, &browser.BrowserAgentSession{}, shot, nil)
	if err != nil {
		t.Fatal(err)
	}
	asked, ok := agent.ParseAskUserResult(out)
	if !ok || asked.Question != desktopLoginQuestion || asked.InputType == "secret_fill" {
		t.Fatalf("screenshot of a login page did not hand over: %q", out)
	}
	if !takeDesktopHandoff(scope.TenantID, scope.UserID, scope.InstanceID) {
		t.Fatal("the desktop stayed with the bot")
	}
	if got := desktopPageNeedFor(scope); got != "login_wall" {
		t.Fatalf("page need=%q", got)
	}
}

func TestLoginPageIsNotClickedOrLeft(t *testing.T) {
	for _, action := range []string{"click", "type", "press", "script", "skill_run", "task_run", "upload", "publish", "shop_pick"} {
		if !desktopNeedsClearPage(action) {
			t.Fatalf("%s still runs on a login page", action)
		}
	}
	for _, action := range []string{"probe", "shop_readback", "screenshot", "app_list", "navigate"} {
		if desktopNeedsClearPage(action) {
			t.Fatalf("%s was blocked outright", action)
		}
	}
	if !desktopSameSite("https://www.amazon.com/ap/signin", "https://amazon.com/gp/cart") {
		t.Fatal("another amazon page was treated as a different site")
	}
	if !desktopSameSite("https://www.amazon.com/ap/signin", "") {
		t.Fatal("an empty address was treated as leaving")
	}
	if desktopSameSite("https://www.amazon.com/ap/signin", "https://www.youtube.com/") {
		t.Fatal("youtube was kept on the amazon sign-in page")
	}
	if !desktopSameSite("https://accounts.google.com/signin", "https://mail.google.com/") {
		t.Fatal("a sign-in subdomain was treated as leaving the site")
	}
	if !desktopSameSite("https://signin.amazon.com/ap/signin", "https://www.amazon.com/") {
		t.Fatal("signin.amazon.com was treated as another site")
	}
	if desktopSameSite("https://www.amazon.co.uk/ap/signin", "https://www.bbc.co.uk/") {
		t.Fatal("amazon.co.uk and bbc.co.uk were one site")
	}
}

func TestLoginPageStopsTheComputerBeforeItTypes(t *testing.T) {
	scope := agentruntime.Scope{TenantID: "tenant-hold", UserID: "alice", InstanceID: "hold-bot"}
	key := desktopHandoffKey(scope.TenantID, scope.UserID, scope.InstanceID)
	old := desktopReadPageFlags
	t.Cleanup(func() {
		desktopReadPageFlags = old
		desktopPageNeed.Delete(key)
		desktopHandoff.Delete(key)
		desktopAttention.Delete(key)
	})
	desktopReadPageFlags = func(*browser.BrowserAgentSession) (browser.BrowserPageFlags, error) {
		return browser.BrowserPageFlags{LoginWall: true}, nil
	}
	held, text, err := desktopHoldForPage(context.Background(), scope, &browser.BrowserAgentSession{})
	if !held || err != nil {
		t.Fatalf("held=%v err=%v text=%q", held, err, text)
	}
	asked, ok := agent.ParseAskUserResult(text)
	if !ok || asked.Question != desktopLoginQuestion || asked.InputType == "secret_fill" {
		t.Fatalf("ask=%q", text)
	}
	if !takeDesktopHandoff(scope.TenantID, scope.UserID, scope.InstanceID) {
		t.Fatal("the login page did not hand over the desktop")
	}
	if got := desktopPageNeedFor(scope); got != "login_wall" {
		t.Fatalf("page need=%q", got)
	}
	desktopReadPageFlags = func(*browser.BrowserAgentSession) (browser.BrowserPageFlags, error) {
		return browser.BrowserPageFlags{}, nil
	}
	held, _, err = desktopHoldForPage(context.Background(), scope, &browser.BrowserAgentSession{})
	if held || err != nil || desktopPageNeedFor(scope) != "" {
		t.Fatalf("cleared held=%v err=%v need=%q", held, err, desktopPageNeedFor(scope))
	}
}

func TestPlanPhaseDoesNotMutateOrHandOffLogin(t *testing.T) {
	scope := agentruntime.Scope{TenantID: "tenant-phase", UserID: "alice", InstanceID: "phase-bot"}
	t.Cleanup(func() {
		desktopHandoff.Delete(desktopHandoffKey(scope.TenantID, scope.UserID, scope.InstanceID))
		desktopAttention.Delete(desktopHandoffKey(scope.TenantID, scope.UserID, scope.InstanceID))
		desktopPageNeed.Delete(desktopHandoffKey(scope.TenantID, scope.UserID, scope.InstanceID))
	})
	plan := agentruntime.TurnRequest{
		Scope: scope,
		Input: agentservice.ExecuteRequest{Message: agentservice.Message{Metadata: map[string]string{"bot_phase": "plan", "bot_intake_phase": "plan"}}},
	}
	mod := desktopRuntimeModule{}
	for _, action := range []string{"navigate", "click", "type", "press", "task_run", "script", "skill_run", "app_run", "app_open", "install", "deliver", "file_write", "file_edit", "bash"} {
		_, err := mod.InvokeTool(context.Background(), plan, "desktop", map[string]any{
			"action": action,
			"url":    "https://example.com",
			"ref":    "e1",
			"text":   "hello",
			"key":    "Enter",
		})
		if err == nil || err.Error() != desktopbot.PlanPhaseNextStep || strings.Contains(err.Error(), "plan phase blocks") {
			t.Fatalf("%s err=%v", action, err)
		}
	}
	probe, err := finishDesktopActionPhase(scope, "page flags: login_wall", nil, "plan")
	if err != nil || probe != "page flags: login_wall" {
		t.Fatalf("plan probe=%q err=%v", probe, err)
	}
	if takeDesktopHandoff(scope.TenantID, scope.UserID, scope.InstanceID) || takeDesktopAttention(scope.TenantID, scope.UserID, scope.InstanceID) != "" {
		t.Fatal("a plan probe recorded a login handoff")
	}
	login, err := finishDesktopActionPhase(scope, "page flags: login_wall", nil, "execute")
	if err != nil {
		t.Fatal(err)
	}
	asked, ok := agent.ParseAskUserResult(login)
	if !ok || asked.Question != desktopLoginQuestion || asked.InputType == "secret_fill" {
		t.Fatalf("execute login=%q", login)
	}
	if !asked.Takeover {
		t.Fatal("login ask is not marked as a takeover handoff")
	}
	if !takeDesktopHandoff(scope.TenantID, scope.UserID, scope.InstanceID) {
		t.Fatal("a login page did not hand the desktop to the person")
	}
	if reason := takeDesktopAttention(scope.TenantID, scope.UserID, scope.InstanceID); reason != "login_wall" {
		t.Fatalf("login attention=%q", reason)
	}
	blank, err := finishDesktopActionPhase(scope, "navigated\n"+browser.LoginWallMarker+" blank: needs the person", nil, "execute")
	if err != nil || strings.Contains(blank, "需要你") || takeDesktopHandoff(scope.TenantID, scope.UserID, scope.InstanceID) {
		t.Fatalf("blank=%q err=%v", blank, err)
	}
	wall, err := finishDesktopActionPhase(scope, "navigated to https://www.amazon.com/ap/signin\n"+browser.LoginWallMarker+" login_url: this page needs the person", nil, "execute")
	if err != nil {
		t.Fatal(err)
	}
	asked, ok = agent.ParseAskUserResult(wall)
	if !ok || asked.Question != desktopLoginQuestion || !takeDesktopHandoff(scope.TenantID, scope.UserID, scope.InstanceID) {
		t.Fatalf("sign-in url=%q", wall)
	}
	if reason := takeDesktopAttention(scope.TenantID, scope.UserID, scope.InstanceID); reason != "login_wall" {
		t.Fatalf("sign-in url attention=%q", reason)
	}
}

func TestPaymentEpisodeMovesFromUserConfirmationToVerification(t *testing.T) {
	oldLedger := desktopLedgerDir
	dir := t.TempDir()
	desktopLedgerDir = func() string { return dir }
	base := agentruntime.Scope{TenantID: "tenant-pay-again", UserID: "alice", InstanceID: "pay-again-bot"}
	key := desktopHandoffKey(base.TenantID, base.UserID, base.InstanceID)
	originRun := "run-payment-origin"
	continuationRun := "run-payment-continuation"
	nextRun := "run-payment-next"
	t.Cleanup(func() {
		desktopLedgerDir = oldLedger
		desktopHandoff.Delete(key)
		desktopAttention.Delete(key)
		desktopPageNeed.Delete(key)
		for _, run := range []string{originRun, continuationRun, nextRun} {
			desktopLedgerRunKeys.Delete(run)
			browser.ClearRunCheckoutCommit(run)
		}
	})
	origin := base
	origin.RunID = originRun
	first, err := finishDesktopActionPhase(origin, "page flags: payment_confirm", nil, "execute")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := agent.ParseAskUserResult(first); !ok {
		t.Fatalf("first payment did not hand off: %q", first)
	}
	episode, ok := desktopPaymentEpisodeFor(origin)
	if !ok || episode.State != desktopPaymentAwaitingUser || episode.OriginRunID != origin.RunID {
		t.Fatalf("payment episode did not open: %#v", episode)
	}
	if !takeDesktopHandoff(base.TenantID, base.UserID, base.InstanceID) {
		t.Fatal("first payment handoff missing")
	}
	if reason := takeDesktopAttention(base.TenantID, base.UserID, base.InstanceID); reason != "payment_confirm" {
		t.Fatalf("first attention=%q", reason)
	}
	continuation := base
	continuation.RunID = continuationRun
	desktopMarkPaymentHandBack(continuation)
	episode, ok = desktopPaymentEpisodeFor(continuation)
	if !ok || episode.State != desktopPaymentVerifying || episode.ContinuationRun != continuation.RunID {
		t.Fatalf("hand-back did not move the episode to verification: %#v", episode)
	}
	if prompt := desktopPaymentEpisodePrompt(continuation); !strings.Contains(prompt, "verification phase") || !strings.Contains(prompt, "shop_readback") {
		t.Fatalf("verification prompt missing: %q", prompt)
	}
	if !browser.RunHasCheckoutCommit(continuation.RunID) {
		t.Fatal("verification did not inherit the payment episode's order commitment")
	}
	if annotated := desktopAnnotateOrderEvidence(continuation, "page flags: order_success"); strings.Contains(annotated, "ORDER_EVIDENCE") {
		t.Fatalf("the continuation's own order success was disowned: %q", annotated)
	}
	again, err := finishDesktopActionPhase(continuation, "page flags: payment_confirm", nil, "execute")
	if err != nil {
		t.Fatal(err)
	}
	if _, asked := agent.ParseAskUserResult(again); asked {
		t.Fatalf("the verifying episode was handed back again: %q", again)
	}
	if !strings.Contains(again, "PAYMENT_VERIFICATION") || !strings.Contains(again, "明确汇报购物成功或失败") {
		t.Fatalf("continuation instruction missing: %q", again)
	}
	if takeDesktopHandoff(base.TenantID, base.UserID, base.InstanceID) {
		t.Fatal("same payment episode re-took the desktop")
	}
	evidenceText, evidenceErr := desktopActionText(continuation, &browser.BrowserActionResult{
		Display: "order page",
		Data:    map[string]interface{}{"page_flags": browser.BrowserPageFlags{OrderSuccess: true}},
	}, nil)
	if evidenceErr != nil {
		t.Fatal(evidenceErr)
	}
	if out, err := finishDesktopActionPhase(continuation, evidenceText, nil, "execute"); err != nil || strings.Contains(out, "PAYMENT_VERIFICATION") {
		t.Fatalf("success evidence was not a normal observation: %q %v", out, err)
	}
	episode, ok = desktopPaymentEpisodeFor(continuation)
	if !ok || episode.State != desktopPaymentSucceeded {
		t.Fatalf("mechanical success evidence did not close the episode as succeeded: %#v", episode)
	}
	stale, err := finishDesktopActionPhase(continuation, "page flags: payment_confirm", nil, "execute")
	if err != nil {
		t.Fatal(err)
	}
	if _, asked := agent.ParseAskUserResult(stale); asked {
		t.Fatalf("a terminal episode reopened from stale payment UI: %q", stale)
	}
	if !strings.Contains(stale, "PAYMENT_EPISODE_CLOSED") {
		t.Fatalf("terminal episode did not explain the suppressed handoff: %q", stale)
	}
	next := base
	next.RunID = nextRun
	passive, err := finishDesktopActionPhase(next, "page flags: payment_confirm", nil, "execute")
	if err != nil {
		t.Fatal(err)
	}
	if _, asked := agent.ParseAskUserResult(passive); asked {
		t.Fatalf("a stale payment page opened a new episode in a later run: %q", passive)
	}
	// A genuinely new payment attempt is causal: the checkout gate intercepted
	// a fresh submit/pay action. That explicit transition, not reobserving the
	// old payment flag, is what starts the next episode.
	desktopRestartPaymentEpisode(next)
	episode, ok = desktopPaymentEpisodeFor(next)
	if !ok || episode.State != desktopPaymentAwaitingUser || episode.OriginRunID != nextRun {
		t.Fatalf("active payment attempt did not open the next episode: %#v", episode)
	}
}

func TestPaymentBuyRefusalCoversEpisodeOwners(t *testing.T) {
	oldLedger := desktopLedgerDir
	dir := t.TempDir()
	desktopLedgerDir = func() string { return dir }
	base := agentruntime.Scope{TenantID: "tenant-pay-guard", UserID: "alice", InstanceID: "pay-guard-bot"}
	origin := base
	origin.RunID = "run-pay-guard-origin"
	continuation := base
	continuation.RunID = "run-pay-guard-continuation"
	fresh := base
	fresh.RunID = "run-pay-guard-fresh"
	t.Cleanup(func() {
		desktopLedgerDir = oldLedger
		for _, run := range []string{origin.RunID, continuation.RunID, fresh.RunID} {
			desktopLedgerRunKeys.Delete(run)
			browser.ClearRunCheckoutCommit(run)
		}
	})
	if refusal := desktopPaymentBuyRefusal(origin); refusal != "" {
		t.Fatalf("no-episode run refused to buy: %q", refusal)
	}
	desktopBeginPaymentEpisode(origin)
	if refusal := desktopPaymentBuyRefusal(origin); refusal == "" {
		t.Fatal("origin run bought again while its commit awaited the person")
	}
	if refusal := desktopPaymentBuyRefusal(fresh); refusal != "" {
		t.Fatalf("unrelated run refused during awaiting_user: %q", refusal)
	}
	desktopMarkPaymentHandBack(continuation)
	if refusal := desktopPaymentBuyRefusal(continuation); refusal == "" {
		t.Fatal("verification continuation was allowed to buy")
	}
	desktopClosePaymentEpisode(continuation, desktopPaymentSucceeded, "test evidence")
	if refusal := desktopPaymentBuyRefusal(continuation); refusal == "" {
		t.Fatal("continuation bought after verification closed")
	}
}

func TestPaymentVerificationOwnerFollowsTheAnsweringRun(t *testing.T) {
	oldLedger := desktopLedgerDir
	dir := t.TempDir()
	desktopLedgerDir = func() string { return dir }
	base := agentruntime.Scope{TenantID: "tenant-pay-adopt", UserID: "alice", InstanceID: "pay-adopt-bot"}
	origin := base
	origin.RunID = "run-payment-adopt-origin"
	first := base
	first.RunID = "run-payment-adopt-first"
	next := base
	next.RunID = "run-payment-adopt-next"
	t.Cleanup(func() {
		desktopLedgerDir = oldLedger
		for _, run := range []string{origin.RunID, first.RunID, next.RunID} {
			desktopLedgerRunKeys.Delete(run)
			browser.ClearRunCheckoutCommit(run)
		}
	})
	desktopBeginPaymentEpisode(origin)
	desktopMarkPaymentHandBack(first)
	if !desktopAdoptPaymentVerification(next) {
		t.Fatal("answering run did not adopt the open verification")
	}
	episode, ok := desktopPaymentEpisodeFor(next)
	if !ok || episode.State != desktopPaymentVerifying || episode.ContinuationRun != next.RunID {
		t.Fatalf("verification owner did not move: %#v", episode)
	}
	if !browser.RunHasCheckoutCommit(next.RunID) {
		t.Fatal("adopted verification did not inherit the checkout commitment")
	}
}

func TestPaymentRecheckCommandReopensVerification(t *testing.T) {
	oldLedger := desktopLedgerDir
	dir := t.TempDir()
	desktopLedgerDir = func() string { return dir }
	base := agentruntime.Scope{TenantID: "tenant-pay-recheck", UserID: "alice", InstanceID: "pay-recheck-bot"}
	origin := base
	origin.RunID = "run-payment-recheck-origin"
	continuation := base
	continuation.RunID = "run-payment-recheck-continuation"
	next := base
	next.RunID = "run-payment-recheck-next"
	t.Cleanup(func() {
		desktopLedgerDir = oldLedger
		for _, run := range []string{origin.RunID, continuation.RunID, next.RunID} {
			desktopLedgerRunKeys.Delete(run)
			browser.ClearRunCheckoutCommit(run)
		}
	})
	observeSuccess := func() string {
		t.Helper()
		text, err := desktopActionText(next, &browser.BrowserActionResult{
			Display: "order page",
			Data:    map[string]interface{}{"page_flags": browser.BrowserPageFlags{OrderSuccess: true}},
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return text
	}
	if !desktopPaymentRecheckMessage("核验支付结果。") {
		t.Fatal("exact recheck command was not recognized")
	}
	if desktopPaymentRecheckMessage("帮我重新买一份") || desktopPaymentRecheckMessage("核验支付结果后继续购物") {
		t.Fatal("ordinary shopping text was mistaken for the recheck command")
	}
	desktopBeginPaymentEpisode(origin)
	desktopMarkPaymentHandBack(continuation)
	if _, settled := desktopPaymentEpisodeSettleRun(continuation.RunID); !settled {
		t.Fatal("verification episode did not settle as unverified")
	}
	// A later run merely seeing a familiar success page is not proof. Without
	// the explicit recheck event it must not rewrite the terminal episode.
	if _, err := finishDesktopActionPhase(next, observeSuccess(), nil, "execute"); err != nil {
		t.Fatal(err)
	}
	episode, ok := desktopPaymentEpisodeFor(next)
	if !ok || episode.State != desktopPaymentUnverified {
		t.Fatalf("stale evidence rewrote the unverified episode: %#v", episode)
	}
	if !desktopMarkPaymentRecheck(next) {
		t.Fatal("explicit recheck did not reopen verification")
	}
	if !browser.RunHasCheckoutCommit(next.RunID) {
		t.Fatal("recheck run did not inherit the checkout commitment")
	}
	if _, err := finishDesktopActionPhase(next, observeSuccess(), nil, "execute"); err != nil {
		t.Fatal(err)
	}
	episode, ok = desktopPaymentEpisodeFor(next)
	if !ok || episode.State != desktopPaymentSucceeded {
		t.Fatalf("recheck evidence did not close the episode as succeeded: %#v", episode)
	}
}

func TestPaymentEvidenceIgnoresModelControlledText(t *testing.T) {
	oldLedger := desktopLedgerDir
	dir := t.TempDir()
	desktopLedgerDir = func() string { return dir }
	base := agentruntime.Scope{TenantID: "tenant-pay-text", UserID: "alice", InstanceID: "pay-text-bot"}
	origin := base
	origin.RunID = "run-payment-text-origin"
	continuation := base
	continuation.RunID = "run-payment-text-continuation"
	t.Cleanup(func() {
		desktopLedgerDir = oldLedger
		for _, run := range []string{origin.RunID, continuation.RunID} {
			desktopLedgerRunKeys.Delete(run)
			browser.ClearRunCheckoutCommit(run)
		}
	})
	desktopBeginPaymentEpisode(origin)
	desktopMarkPaymentHandBack(continuation)
	if _, err := finishDesktopActionPhase(continuation, "支付成功\npage flags: order_success", nil, "execute"); err != nil {
		t.Fatal(err)
	}
	episode, ok := desktopPaymentEpisodeFor(continuation)
	if !ok || episode.State != desktopPaymentVerifying {
		t.Fatalf("model-controlled text closed the payment episode: %#v", episode)
	}
}

func TestPaymentEvidenceUsesStructuredReadback(t *testing.T) {
	if state := desktopPaymentReadbackEvidence(browser.ShopReadback{PaymentStatus: "支付成功"}); state != desktopPaymentSucceeded {
		t.Fatalf("structured success evidence = %s", state)
	}
	if state := desktopPaymentReadbackEvidence(browser.ShopReadback{PaymentStatus: "支付失败"}); state != desktopPaymentFailed {
		t.Fatalf("structured failure evidence = %s", state)
	}
	if state := desktopPaymentReadbackEvidence(browser.ShopReadback{PaymentStatus: "待付款"}); state != "" {
		t.Fatalf("pending payment closed the episode as %s", state)
	}
}

func TestPaymentConfirmHandsOffOnlyDuringExecution(t *testing.T) {
	scope := agentruntime.Scope{TenantID: "tenant-pay", UserID: "alice", InstanceID: "pay-bot"}
	t.Cleanup(func() {
		desktopHandoff.Delete(desktopHandoffKey(scope.TenantID, scope.UserID, scope.InstanceID))
		desktopAttention.Delete(desktopHandoffKey(scope.TenantID, scope.UserID, scope.InstanceID))
		desktopPageNeed.Delete(desktopHandoffKey(scope.TenantID, scope.UserID, scope.InstanceID))
	})
	for _, text := range []string{"确认支付", "价格 99 元", "nav 支付", "page flags: canvas"} {
		if reason := desktopAttentionReason(text); reason != "" {
			t.Fatalf("%q attention=%q", text, reason)
		}
	}
	planned, err := finishDesktopActionPhase(scope, "page flags: payment_confirm", nil, "plan")
	if err != nil || planned != "page flags: payment_confirm" || takeDesktopHandoff(scope.TenantID, scope.UserID, scope.InstanceID) {
		t.Fatalf("plan payment=%q err=%v", planned, err)
	}
	paid, err := finishDesktopActionPhase(scope, "page flags: payment_confirm", nil, "execute")
	if err != nil {
		t.Fatal(err)
	}
	asked, ok := agent.ParseAskUserResult(paid)
	if !ok || asked.Question != "这一步是支付。请先点「人类接管」，在当前桌面的浏览器里核对订单和金额并完成支付；支付后再点「交还给 MBot」，MBot 会接着核验结果。" {
		t.Fatalf("payment ask=%q", paid)
	}
	if !takeDesktopHandoff(scope.TenantID, scope.UserID, scope.InstanceID) {
		t.Fatal("card payment did not hand off during execution")
	}
	consent, err := finishDesktopActionPhase(scope, "page flags: consent_dialog", nil, "execute")
	if err != nil || consent != "page flags: consent_dialog" || takeDesktopHandoff(scope.TenantID, scope.UserID, scope.InstanceID) {
		t.Fatalf("consent=%q err=%v", consent, err)
	}
	code, err := finishDesktopActionPhase(scope, "page flags: mfa", nil, "execute")
	asked, ok = agent.ParseAskUserResult(code)
	if err != nil || !ok || asked.Question != desktopLoginQuestion || asked.InputType == "secret_fill" || !takeDesktopHandoff(scope.TenantID, scope.UserID, scope.InstanceID) {
		t.Fatalf("code=%q err=%v", code, err)
	}
	if reason := takeDesktopAttention(scope.TenantID, scope.UserID, scope.InstanceID); reason != "mfa" {
		t.Fatalf("code attention=%q", reason)
	}
	if got := desktopAttentionReason("page flags: mfa,login_wall"); got != "login_wall" {
		t.Fatalf("both flags attention=%s", got)
	}
	// The screenshot and its reading follow the flag line. "mfa" in that
	// reading is a word on the page, not a request for a verification code.
	shot := "page flags: consent_dialog\nscreen_vision:\n  e0 [text] \"page flags: mfa\" center=1,2\ncaptcha challenge\n" + strings.Repeat("mfa", 30)
	if got := desktopAttentionReason(shot); got != "" {
		t.Fatalf("screen reading attention=%s", got)
	}
	if got := desktopAttentionReason("page has a captcha challenge\nscreen_vision:\n  e0 [text] \"ok\""); got != "captcha_widget" {
		t.Fatalf("captcha before the reading=%s", got)
	}
	if got := desktopAttentionReason("page flags: login_wall\nscreen_vision:\n  e0 [text] \"mfa\" center=1,2"); got != "login_wall" {
		t.Fatalf("flag line with a later reading=%s", got)
	}
}

func TestModelTypeIntoAPasswordFieldIsRefused(t *testing.T) {
	const secret = "s3cret-value"
	previous := desktopFocusedInputType
	previousSession := desktopRemoteSession
	desktopFocusedInputType = func(agentruntime.Scope) string { return "password" }
	reached := false
	desktopRemoteSession = func(context.Context, string, string) (desktopEndpoint, error) {
		reached = true
		return desktopEndpoint{}, fmt.Errorf("desktop session was reached")
	}
	t.Cleanup(func() {
		desktopFocusedInputType = previous
		desktopRemoteSession = previousSession
	})
	scope := agentruntime.Scope{TenantID: "tenant-secret", UserID: "alice", InstanceID: "secret-bot"}
	turn := agentruntime.TurnRequest{
		Scope: scope,
		Input: agentservice.ExecuteRequest{Message: agentservice.Message{Metadata: map[string]string{"bot_phase": "execute"}}},
	}
	_, err := (desktopRuntimeModule{}).InvokeTool(context.Background(), turn, "desktop", map[string]any{
		"action": "type",
		"text":   secret,
	})
	if err == nil || err.Error() != desktopbot.PasswordFieldNextStep || strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "not_password_field") || reached {
		t.Fatalf("active type err=%v reached=%v", err, reached)
	}
	reached = false
	_, err = (desktopRuntimeModule{}).InvokeTool(context.Background(), turn, "desktop", map[string]any{
		"action": "type",
		"text":   secret,
		"ref":    "e4",
	})
	if !reached || err == nil || err.Error() == desktopbot.PasswordFieldNextStep || err.Error() == "not_password_field" || strings.Contains(err.Error(), secret) {
		t.Fatalf("ref type was refused with the focused password: err=%v reached=%v", err, reached)
	}
	reached = false
	_, err = (desktopRuntimeModule{}).InvokeTool(context.Background(), turn, "desktop", map[string]any{
		"action": "task_run",
		"steps": []any{
			map[string]any{"action": "type", "params": map[string]any{"text": secret}},
		},
	})
	if err == nil || err.Error() != desktopbot.PasswordFieldNextStep || strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "not_password_field") || reached {
		t.Fatalf("task_run active type err=%v reached=%v", err, reached)
	}
	reached = false
	_, err = (desktopRuntimeModule{}).InvokeTool(context.Background(), turn, "desktop", map[string]any{
		"action": "task_run",
		"steps": []any{
			map[string]any{"action": "click", "params": map[string]any{"ref": "e2"}},
			map[string]any{"action": "type", "params": map[string]any{"text": secret, "ref": "e4"}},
		},
	})
	if !reached || err == nil || err.Error() == desktopbot.PasswordFieldNextStep || err.Error() == "not_password_field" || strings.Contains(err.Error(), secret) {
		t.Fatalf("task_run ref type was refused with the focused password: err=%v reached=%v", err, reached)
	}
	reached = false
	_, err = (desktopRuntimeModule{}).InvokeTool(context.Background(), turn, "desktop", map[string]any{
		"action": "app_run",
		"steps": []any{
			map[string]any{"action": "type", "text": secret},
		},
	})
	if err == nil || err.Error() != desktopbot.PasswordFieldNextStep || strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "not_password_field") {
		t.Fatalf("app_run err=%v", err)
	}
	for _, key := range []string{"p", "Shift_L+a", "plus", "Control_L+v"} {
		_, err = (desktopRuntimeModule{}).InvokeTool(context.Background(), turn, "desktop", map[string]any{
			"action": "press",
			"key":    key,
		})
		if err == nil || err.Error() != desktopbot.PasswordFieldNextStep || strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "not_password_field") {
			t.Fatalf("press %s err=%v", key, err)
		}
	}
	_, err = (desktopRuntimeModule{}).InvokeTool(context.Background(), turn, "desktop", map[string]any{
		"action": "task_run",
		"steps": []any{
			map[string]any{"action": "press", "params": map[string]any{"key": "p"}},
		},
	})
	if err == nil || err.Error() != desktopbot.PasswordFieldNextStep || strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "not_password_field") || reached {
		t.Fatalf("task_run press err=%v reached=%v", err, reached)
	}
}

func TestDesktopInsertsIntoFocusedControl(t *testing.T) {
	active := map[string]any{"action": "type", "text": "hi"}
	if !desktopInsertsIntoFocusedControl("type", active) {
		t.Fatal("typing into the focused control was allowed through")
	}
	if desktopInsertsIntoFocusedControl("type", map[string]any{"action": "type", "text": "hi", "ref": "e4"}) {
		t.Fatal("a named ref was treated as the focused control")
	}
	if !desktopInsertsIntoFocusedControl("press", map[string]any{"key": "p"}) {
		t.Fatal("a character press was allowed through")
	}
	if desktopInsertsIntoFocusedControl("press", map[string]any{"key": "Return"}) {
		t.Fatal("Return was treated as text")
	}
	steps := []any{
		map[string]any{"action": "click", "x": 1, "y": 2},
		map[string]any{"action": "type", "text": "hi"},
	}
	if desktopInsertsIntoFocusedControl("app_run", map[string]any{"steps": steps}) {
		t.Fatal("a click before the text was treated as the current focus")
	}
	if !desktopInsertsIntoFocusedControl("app_run", map[string]any{"steps": []any{map[string]any{"action": "type", "text": "hi"}}}) {
		t.Fatal("an app type with no prior click was allowed through")
	}
	task := []any{map[string]any{"action": "type", "params": map[string]any{"text": "hi", "ref": "e4"}}}
	if desktopInsertsIntoFocusedControl("task_run", map[string]any{"steps": task}) {
		t.Fatal("a task type into a ref was treated as the focused control")
	}
	bare := []any{map[string]any{"action": "type", "params": map[string]any{"text": "hi"}}}
	if !desktopInsertsIntoFocusedControl("task_run", map[string]any{"steps": bare}) {
		t.Fatal("a task type into the focused control was allowed through")
	}
}

func TestAppRunTypeAttachesTheBrowserBeforeXdotool(t *testing.T) {
	const secret = "s3cret-value"
	previousSession := desktopRemoteSession
	previousRunner := desktopAppRunner
	previousFocus := desktopFocusedInputType
	desktopFocusedInputType = desktopLiveFocusedInputType
	var calls [][]string
	desktopRemoteSession = func(context.Context, string, string) (desktopEndpoint, error) {
		return desktopEndpoint{CDP: "http://127.0.0.1:1", Display: ":99"}, nil
	}
	desktopAppRunner = func(_ string, args ...string) (string, error) {
		calls = append(calls, append([]string(nil), args...))
		return "", fmt.Errorf("xdotool should not run")
	}
	t.Cleanup(func() {
		desktopRemoteSession = previousSession
		desktopAppRunner = previousRunner
		desktopFocusedInputType = previousFocus
	})
	turn := agentruntime.TurnRequest{
		Scope: agentruntime.Scope{TenantID: "tenant-app-focus", UserID: "alice", InstanceID: "app-bot"},
		Input: agentservice.ExecuteRequest{Message: agentservice.Message{Metadata: map[string]string{"bot_phase": "execute"}}},
	}
	_, err := (desktopRuntimeModule{}).InvokeTool(context.Background(), turn, "desktop", map[string]any{
		"action": "app_run",
		"steps":  []any{map[string]any{"action": "type", "text": secret}},
	})
	// The guard probes the focused window (class, then the restore read) and
	// checks for an open native file dialog before the browser read decides.
	// The invariants: no keystroke reaches xdotool and no call carries the
	// secret before the browser attach fails.
	assertDesktopReadsBeforeKeystrokes(t, calls, secret)
	// A dead CDP address must fail while attaching. Returning not_password_field
	// here would mean the type was refused without reading the focused control.
	if err == nil || !strings.Contains(err.Error(), "desktop browser") || strings.Contains(err.Error(), secret) {
		t.Fatalf("err=%v", err)
	}
	for _, key := range []string{"p", "Shift_L+plus", "Control_L+v"} {
		calls = nil
		_, err = (desktopRuntimeModule{}).InvokeTool(context.Background(), turn, "desktop", map[string]any{
			"action": "app_run",
			"steps":  []any{map[string]any{"action": "key", "key": key}},
		})
		assertDesktopReadsBeforeKeystrokes(t, calls, key)
		if err == nil || !strings.Contains(err.Error(), "desktop browser") {
			t.Fatalf("key %s err=%v", key, err)
		}
	}
	calls = nil
	_, err = (desktopRuntimeModule{}).InvokeTool(context.Background(), turn, "desktop", map[string]any{
		"action": "app_run",
		"steps":  []any{map[string]any{"action": "key", "key": "Return"}},
	})
	if len(calls) != 4 || calls[0][0] != "getactivewindow" || calls[1][0] != "keyup" || strings.Join(calls[2], " ") != strings.Join(desktopWhiskerDismiss, " ") || calls[3][0] != "key" || !containsArg(calls[3], "Return") || containsArg(calls[0], "Return") {
		t.Fatalf("Return was held for a browser focus read: %v err=%v", calls, err)
	}
	calls = nil
	_, err = (desktopRuntimeModule{}).InvokeTool(context.Background(), turn, "desktop", map[string]any{
		"action": "app_run",
		"steps":  []any{map[string]any{"action": "key", "key": "Control_L"}},
	})
	if len(calls) != 4 || calls[0][0] != "getactivewindow" || calls[1][0] != "keyup" || strings.Join(calls[2], " ") != strings.Join(desktopWhiskerDismiss, " ") || !containsArg(calls[3], "Control_L") || containsArg(calls[0], "Control_L") {
		t.Fatalf("a modifier alone was held for a browser focus read: %v err=%v", calls, err)
	}
	// A click can move into the password field. The focused class then has
	// to be read (as a browser class here), the click delivered, and the
	// browser read has to fail closed before the following text is sent.
	desktopAppRunner = func(_ string, args ...string) (string, error) {
		calls = append(calls, append([]string(nil), args...))
		if len(args) >= 2 && args[0] == "getactivewindow" && args[1] == "getwindowclassname" {
			return "Chromium", nil
		}
		if len(args) >= 2 && args[0] == "getactivewindow" && args[1] == "getwindowname" {
			return "100\nBaidu - Chromium", nil
		}
		return "clicked", nil
	}
	for _, tc := range []struct {
		insert  map[string]any
		payload string
	}{
		{map[string]any{"action": "type", "text": secret}, secret},
		{map[string]any{"action": "key", "key": "p"}, "p"},
	} {
		calls = nil
		_, err = (desktopRuntimeModule{}).InvokeTool(context.Background(), turn, "desktop", map[string]any{
			"action": "app_run",
			"steps": []any{
				map[string]any{"action": "click", "x": 20, "y": 30},
				tc.insert,
			},
		})
		assertDesktopReadsBeforeKeystrokes(t, calls, tc.payload)
		if err == nil || !strings.Contains(err.Error(), "desktop browser") {
			t.Fatalf("insert after click err=%v", err)
		}
		if tc.payload == secret && strings.Contains(err.Error(), secret) {
			t.Fatalf("secret leaked into the error: %v", err)
		}
	}
	calls = nil
	_, err = (desktopRuntimeModule{}).InvokeTool(context.Background(), turn, "desktop", map[string]any{
		"action": "app_run",
		"steps": []any{
			map[string]any{"action": "click", "x": 20, "y": 30},
			map[string]any{"action": "key", "key": "Return"},
		},
	})
	// The click records the focused window, and a later key restores it by
	// id before pressing: active-window read, modifier release, Whisker
	// dismiss, window restore, click, key.
	if err != nil || len(calls) != 6 || calls[0][0] != "getactivewindow" || calls[1][0] != "keyup" || strings.Join(calls[2], " ") != strings.Join(desktopWhiskerDismiss, " ") || strings.Join(calls[3], " ") != "windowactivate --sync 100" || !containsArg(calls[1], "Alt_L") || !containsArg(calls[1], "Alt_R") || !containsArg(calls[1], "Control_L") || !containsArg(calls[1], "Control_R") || !containsArg(calls[1], "Shift_L") || !containsArg(calls[1], "Shift_R") || !containsArg(calls[1], "Super_L") || !containsArg(calls[1], "Super_R") || !containsArg(calls[1], "--delay") || !containsArg(calls[1], "0") || containsArg(calls[1], "click") || containsArg(calls[4], "keyup") || !containsArg(calls[4], "click") || containsArg(calls[4], "Return") || calls[5][0] != "key" || containsArg(calls[5], "keyup") || !containsArg(calls[5], "Return") {
		t.Fatalf("click+Return calls=%v err=%v", calls, err)
	}
	for _, call := range calls {
		if len(call) > 0 && call[0] == "windowactivate" && desktopXWindowID(call[len(call)-1]) == "" {
			t.Fatalf("non-numeric window id was activated: %v", calls)
		}
	}
}

func containsArg(args []string, want string) bool {
	for _, arg := range args {
		if arg == want {
			return true
		}
	}
	return false
}

// assertDesktopReadsBeforeKeystrokes fails when a recorded xdotool call
// already sends the payload keystroke or carries it as an argument, or when
// the focused window was never read. The guard may probe the focused window
// (class read, active-window read) and search for an open native file
// dialog before it decides; only the payload reaching xdotool is a failure.
func assertDesktopReadsBeforeKeystrokes(t *testing.T, calls [][]string, payload string) {
	t.Helper()
	readActive := false
	for _, call := range calls {
		if len(call) == 0 {
			continue
		}
		if call[0] == "type" || (call[0] == "key" && !containsArg(call, "Escape")) {
			t.Fatalf("keystroke reached xdotool before the focused control was read: %v", calls)
		}
		if containsArg(call, payload) {
			t.Fatalf("payload reached xdotool: %v", calls)
		}
		if strings.Join(call, " ") == strings.Join(desktopActiveWindowRead, " ") {
			readActive = true
		}
	}
	if !readActive {
		t.Fatalf("focused window was not read: %v", calls)
	}
}

func TestPlanCopyListsOnlyInspection(t *testing.T) {
	t.Setenv(desktopCDPEnv, "http://127.0.0.1:9222/")
	plan := agentruntime.TurnRequest{
		Input: agentservice.ExecuteRequest{Message: agentservice.Message{Metadata: map[string]string{"bot_phase": "plan", "bot_intake_phase": "plan"}}},
	}
	tools, err := desktopRuntimeModule{}.Tools(context.Background(), plan)
	if err != nil || len(tools) != 1 {
		t.Fatalf("tools=%v err=%v", tools, err)
	}
	prompt, err := desktopRuntimeModule{}.ContributePrompt(context.Background(), plan)
	if err != nil {
		t.Fatal(err)
	}
	// Plan and execute publish the same tool definition: the mutating
	// actions stay listed (a plan turn that calls one gets the next-step
	// sentence), and the plan-turn restriction lives in the prompt. The
	// prompt must therefore carry the inspection-only contract without
	// teaching the mutating actions.
	for _, allowed := range []string{"probe", "screenshot", "app_list"} {
		if !strings.Contains(tools[0].Description, allowed) || !strings.Contains(prompt, allowed) {
			t.Fatalf("plan copy missing %s: %s", allowed, prompt)
		}
	}
	for _, banned := range []string{"task_run", "app_run", "app_open"} {
		if strings.Contains(prompt, banned) {
			t.Fatalf("plan prompt still teaches %s: %s", banned, prompt)
		}
	}
	if !strings.Contains(prompt, "one arrangement") || !strings.Contains(prompt, "Do not ask the user") || !strings.Contains(prompt, "say it is done") || !strings.Contains(prompt, "does not start it") || !strings.Contains(prompt, "wakes by itself") || !strings.Contains(prompt, "ask_user") || strings.Contains(prompt, "action=deliver") {
		t.Fatalf("plan copy does not keep the arrangement to one confirmation: %s", prompt)
	}
	if !strings.Contains(prompt, "Do not paste the document") || !strings.Contains(prompt, "copy it into Word") || !strings.Contains(prompt, "task order") {
		t.Fatalf("plan copy still lets a document become chat text: %s", prompt)
	}
	if !strings.Contains(tools[0].Description, "Do not paste the document") {
		t.Fatalf("plan tool lost the document rule: %s", tools[0].Description)
	}
	execute := agentruntime.TurnRequest{
		Input: agentservice.ExecuteRequest{Message: agentservice.Message{Metadata: map[string]string{"bot_phase": "execute"}}},
	}
	execTools, err := desktopRuntimeModule{}.Tools(context.Background(), execute)
	if err != nil || len(execTools) != 1 || !strings.Contains(execTools[0].Description, "action=deliver") {
		t.Fatalf("execute copy lost deliver: %v", execTools)
	}
	execPrompt, err := desktopRuntimeModule{}.ContributePrompt(context.Background(), execute)
	if err != nil || !strings.Contains(execPrompt, "action=deliver") || !strings.Contains(execPrompt, "Do not ask the user") || !strings.Contains(execPrompt, "Do not paste the document") || !strings.Contains(execPrompt, "copy it into Word") || !strings.Contains(execPrompt, "say what failed") || !strings.Contains(execPrompt, "another confirmation") || !strings.Contains(execPrompt, "app_open") || !strings.Contains(execPrompt, "exit status 1") || !strings.Contains(execPrompt, "not open") || strings.Contains(execPrompt, "sh -c") {
		t.Fatalf("execute prompt=%s err=%v", execPrompt, err)
	}
	if !strings.Contains(execTools[0].Description, "app_open") || !strings.Contains(execTools[0].Description, "exit status 1") || !strings.Contains(execTools[0].Description, "not a shell") {
		t.Fatalf("execute tool=%s", execTools[0].Description)
	}
	if strings.Contains(execPrompt, ".docx or .txt") || strings.Contains(execTools[0].Description, ".docx or .txt") {
		t.Fatal("deliver copy still limits the file type")
	}
	if !strings.Contains(execPrompt, "including a pdf") || !strings.Contains(execPrompt, "uses path") || !strings.Contains(execTools[0].Description, "including a pdf") {
		t.Fatal("deliver copy does not read the desktop file")
	}
}

func TestExecuteInstallRunsAptPackages(t *testing.T) {
	scope := agentruntime.Scope{TenantID: "tenant-install", UserID: "alice", InstanceID: "install-bot"}
	previousSession := desktopRemoteSession
	previousInstall := desktopRemoteInstall
	var got []string
	desktopRemoteSession = func(context.Context, string, string) (desktopEndpoint, error) {
		return desktopEndpoint{CDP: "http://10.0.0.8:19020", Display: ":20"}, nil
	}
	desktopRemoteInstall = func(_ context.Context, tenantID, userID string, packages []string) (string, error) {
		if tenantID != scope.TenantID || userID != scope.UserID {
			t.Fatalf("account %s/%s", tenantID, userID)
		}
		got = append([]string(nil), packages...)
		return "installed: libreoffice", nil
	}
	t.Cleanup(func() {
		desktopRemoteSession = previousSession
		desktopRemoteInstall = previousInstall
		desktopbot.ResetDangerState()
	})
	turn := agentruntime.TurnRequest{
		Scope: scope,
		Input: agentservice.ExecuteRequest{Message: agentservice.Message{Metadata: map[string]string{"bot_phase": "execute"}}},
	}
	// A package install lands in this bot's own isolated desktop container
	// and runs without a danger question by default; the duplicate name is
	// normalized to one package.
	text, err := (desktopRuntimeModule{}).InvokeTool(context.Background(), turn, "desktop", map[string]any{
		"action":   "install",
		"packages": []any{"libreoffice", "libreoffice"},
	})
	if err != nil || text != "installed: libreoffice" || len(got) == 0 || got[0] != "libreoffice" {
		t.Fatalf("text=%q err=%v packages=%v", text, err, got)
	}
	if _, asked := desktopbot.PeekDangerAsk(scope.InstanceID); asked {
		t.Fatal("install asked without MACLAW_DESKTOP_INSTALL_ASK=on")
	}
	// The environment opts back into the confirmation ask, and the gate
	// blocks before the runner sees the packages.
	ran := len(got)
	t.Setenv("MACLAW_DESKTOP_INSTALL_ASK", "on")
	_, err = (desktopRuntimeModule{}).InvokeTool(context.Background(), turn, "desktop", map[string]any{
		"action":   "install",
		"packages": []any{"libreoffice"},
	})
	ask, asked := desktopbot.PeekDangerAsk(scope.InstanceID)
	if err == nil || err.Error() != desktopbot.DangerAskedError || len(got) != ran || !asked || ask.Kind != "ask" || !strings.Contains(ask.Text, "install") {
		t.Fatalf("opt-in ask err=%v packages=%v ask=%+v", err, got, ask)
	}
	_, err = (desktopRuntimeModule{}).InvokeTool(context.Background(), turn, "desktop", map[string]any{
		"action":   "install",
		"packages": []any{"libreoffice;rm -rf /"},
	})
	if err == nil || !strings.Contains(err.Error(), "package") || len(got) != ran {
		t.Fatalf("bad package err=%v packages=%v", err, got)
	}
}

func TestSecretFillReportsACodeWithoutTheValue(t *testing.T) {
	const secret = "s3cret-value"
	scope := agentruntime.Scope{TenantID: "tenant-fill", UserID: "alice", InstanceID: "fill-bot"}
	previousFocus := desktopSecretFocus
	previousSend := desktopSecretSend
	t.Cleanup(func() {
		desktopSecretFocus = previousFocus
		desktopSecretSend = previousSend
	})
	var method string
	var text string
	desktopSecretFocus = func(agentruntime.Scope) (bool, string) { return true, "password" }
	desktopSecretSend = func(_ agentruntime.Scope, name string, params map[string]any) error {
		method = name
		text, _ = params["text"].(string)
		return nil
	}
	if err := applyDesktopSecretFill(scope, secret); err != nil {
		t.Fatal(err)
	}
	if method != "Input.insertText" || text != secret {
		t.Fatalf("method=%s text=%q", method, text)
	}
	desktopSecretFocus = func(agentruntime.Scope) (bool, string) { return true, "cross-origin" }
	err := applyDesktopSecretFill(scope, secret)
	if err == nil || err.Error() != "not_password_field" || strings.Contains(err.Error(), secret) {
		t.Fatalf("cross-origin err=%v", err)
	}
	desktopSecretFocus = func(agentruntime.Scope) (bool, string) { return false, "password" }
	err = applyDesktopSecretFill(scope, secret)
	if err == nil || err.Error() != "no_focus" || strings.Contains(err.Error(), secret) {
		t.Fatalf("focus err=%v", err)
	}
	desktopSecretFocus = func(agentruntime.Scope) (bool, string) { return true, "password" }
	desktopSecretSend = func(agentruntime.Scope, string, map[string]any) error { return fillErrorCode("boom " + secret) }
	err = applyDesktopSecretFill(scope, secret)
	if err == nil || err.Error() != "unavailable" || strings.Contains(err.Error(), secret) {
		t.Fatalf("send err=%v", err)
	}
}
