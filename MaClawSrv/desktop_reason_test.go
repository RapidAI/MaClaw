package main

import (
	"context"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// Bot 1, 2026-12-10: the person read 「桌面工具本轮被限制，没法再跑核验
// 命令」 while the host knew the person was using the bot's desktop. The
// host's own account replaces the model's guess; the rest of the sentence
// stays, because it may carry the truth about what was done.
func TestDesktopReasonRewriteReplacesWrongCause(t *testing.T) {
	runID := "run_reason_wrong_cause"
	desktopNoteReasonCode(runID, desktopReasonPersonBusy, "the person is using the desktop")
	defer desktopClearReasonCode(runID)

	text := "桌面工具本轮被限制，没法再跑核验命令。但重试已经在后台跑了。"
	got := desktopReasonRewriteDelivery(runID, text)
	if strings.Contains(got, "被限制") {
		t.Fatalf("the model's own cause survived: %q", got)
	}
	if !strings.Contains(got, desktopReasonSentence(desktopReasonPersonBusy)) {
		t.Fatalf("the host's sentence is missing: %q", got)
	}
	if !strings.Contains(got, "但重试已经在后台跑了") {
		t.Fatalf("the true part was dropped: %q", got)
	}
}

// A reply that names the cause the host recorded is left alone: the host
// does not overwrite a sentence that is already true.
func TestDesktopReasonRewriteKeepsMatchingCause(t *testing.T) {
	runID := "run_reason_matching"
	desktopNoteReasonCode(runID, desktopReasonPersonBusy, "")
	defer desktopClearReasonCode(runID)
	text := "你正在用这个桌面，我先停一下。"
	if got := desktopReasonRewriteDelivery(runID, text); got != text {
		t.Fatalf("a matching cause was rewritten: %q", got)
	}
}

// A reply that names no cause names none: the host's account replaces only
// where the model actually made a claim.
func TestDesktopReasonRewriteKeepsTextWithoutCause(t *testing.T) {
	runID := "run_reason_no_cause"
	desktopNoteReasonCode(runID, desktopReasonPersonBusy, "")
	defer desktopClearReasonCode(runID)
	text := "编译已经完成，产物在 /tmp/gui-build.log。"
	if got := desktopReasonRewriteDelivery(runID, text); got != text {
		t.Fatalf("a cause-free reply was rewritten: %q", got)
	}
}

// A report about the desktop is not a claim that the tools are
// restricted: only the blocked thing itself makes a claim.
func TestDesktopReasonRewriteKeepsDesktopReports(t *testing.T) {
	runID := "run_reason_report"
	desktopNoteReasonCode(runID, desktopReasonPersonBusy, "")
	defer desktopClearReasonCode(runID)
	for _, text := range []string{
		"桌面没法截图，我换用页面脚本读内容。",
		"登录页已经打开了，标题是「创建账号」。",
	} {
		if got := desktopReasonRewriteDelivery(runID, text); got != text {
			t.Fatalf("a report was rewritten: %q", got)
		}
	}
}

// Without a recorded cause the host has nothing to say, so the model's own
// account stays: the host must not invent a cause either.
func TestDesktopReasonRewriteWithoutRecordedCause(t *testing.T) {
	text := "桌面工具本轮被限制。"
	if got := desktopReasonRewriteDelivery("run_reason_none", text); got != text {
		t.Fatalf("an unrecorded cause was rewritten: %q", got)
	}
}

// The attention channel speaks in closed classes only. The model's own
// reason is a sentence about a cause it guessed.
func TestDesktopTakeoverAttentionClassIsClosed(t *testing.T) {
	for _, tc := range []struct {
		reason string
		want   string
	}{
		{"请扫码登录小红书后点交还", "login_qr"},
		{"请在收银台完成支付", "payment_confirm"},
		{"页面有验证码，请完成人机验证", "captcha_widget"},
		{"需要二次验证（动态口令）", "mfa"},
		{"请在浏览器里登录账号", "login_wall"},
		{"请点同意授权", "consent_dialog"},
		{"本机桌面工具本轮被限制，无法继续执行命令；请在桌面里继续构建", "computer_takeover"},
	} {
		got := desktopTakeoverAttentionClass(tc.reason)
		if got != tc.want {
			t.Fatalf("%q: class %q want %q", tc.reason, got, tc.want)
		}
		if !desktopAttentionClassKnown(got) {
			t.Fatalf("%q: class %q is not in the closed set", tc.reason, got)
		}
	}
}

// The attention line the person reads is the host's class, never the
// model's reason: the reason was free text and it became the host's own
// account of what happened.
func TestRequestTakeoverAttentionCarriesTheHostClass(t *testing.T) {
	old := desktopRemoteCtl
	desktopRemoteCtl = func(_ context.Context, _, _, _ string, _ map[string]any) (map[string]any, error) {
		return map[string]any{"ok": true}, nil
	}
	defer func() { desktopRemoteCtl = old }()
	scope := agentruntime.Scope{TenantID: "t", UserID: desktop.BotDesktopUser("alice", "bot_1"), InstanceID: "inst-takeover-class"}
	reason := "本机桌面工具本轮被限制，无法继续执行命令；请在桌面里继续构建，或允许下一步执行。"
	if _, err := requestDesktopTakeover(context.Background(), scope, reason); err != nil {
		t.Fatalf("takeover: %v", err)
	}
	_, attention := takeDesktopTurn(scope.TenantID, scope.UserID, scope.InstanceID)
	if attention == reason {
		t.Fatalf("the model's own reason became the attention line: %q", attention)
	}
	if !desktopAttentionClassKnown(attention) {
		t.Fatalf("attention %q is not a closed class", attention)
	}
}

// The silent token is a machine word. The main receipt path never wrote it
// to the person: Bot 1 read 「NO_UPDATE」 and then
// 「这件还不能确认已经完成，请以实际结果为准。\nNO_UPDATE」.
func TestDesktopStripSilentToken(t *testing.T) {
	if text, silent := desktopStripSilentToken("NO_UPDATE"); !silent || text != "" {
		t.Fatalf("%q silent=%v", text, silent)
	}
	text, silent := desktopStripSilentToken("这件还不能确认已经完成，请以实际结果为准。\nNO_UPDATE")
	if silent {
		t.Fatal("a delivery with real content was read as silent")
	}
	if strings.Contains(text, "NO_UPDATE") {
		t.Fatalf("the token survived: %q", text)
	}
	if !strings.Contains(text, "还不能确认") {
		t.Fatalf("the content was dropped: %q", text)
	}
}

// The model's own notes about the host's machinery are not a message for
// the person.
func TestDesktopInternalMonologue(t *testing.T) {
	leak := "The final reply goes through send_to_user; the timer round instruction says don't report, wait for next round. job_875636c3e5b74f9dae653d3ac5f6e104"
	if !desktopInternalMonologue(leak) {
		t.Fatal("the leaked monologue passed")
	}
	for _, ok := range []string{
		"编译已经完成，产物在 /tmp/gui-build.log。",
		"已经发出去了，链接在上面。",
		"这件事还在跑，我盯着它。",
		// Naming one tool is still a message to the person.
		"我用 action=deliver 把文件发给你了。",
	} {
		if desktopInternalMonologue(ok) {
			t.Fatalf("%q was read as a monologue", ok)
		}
	}
}

// One delivery, guarded: the token is gone, the model's wrong account of
// the cause is the host's sentence.
func TestDesktopApplyDeliveryGuards(t *testing.T) {
	runID := "run_guard_message"
	desktopNoteReasonCode(runID, desktopReasonPersonBusy, "")
	defer desktopClearReasonCode(runID)
	msg := &agentservice.Message{
		Content:  "桌面工具本轮被限制，没法再跑核验命令。",
		Metadata: map[string]string{"send_to_user": "NO_UPDATE"},
	}
	desktopApplyDeliveryGuards(runID, msg)
	if strings.Contains(msg.Content, "被限制") {
		t.Fatalf("content %q", msg.Content)
	}
	if !strings.Contains(msg.Content, desktopReasonSentence(desktopReasonPersonBusy)) {
		t.Fatalf("content %q", msg.Content)
	}
	if msg.Metadata["send_to_user"] != "" {
		t.Fatalf("send_to_user %q", msg.Metadata["send_to_user"])
	}
}

// The person reads send_to_user: the host's account of the cause has
// to be in that field, or the truth stays in the run's record and never
// reaches the person.
func TestDesktopCauseSentenceReachesTheVisibleField(t *testing.T) {
	runID := "run_cause_visible"
	desktopNoteReasonCode(runID, desktopReasonPersonBusy, "")
	defer desktopClearReasonCode(runID)
	msg := &agentservice.Message{
		Content:  "这件事没做完。",
		Metadata: map[string]string{"send_to_user": "这件事没做完。"},
	}
	desktopApplyDeliveryGuards(runID, msg)
	host := desktopReasonSentence(desktopReasonPersonBusy)
	if !strings.Contains(msg.Metadata["send_to_user"], host) {
		t.Fatalf("send_to_user %q has no host sentence", msg.Metadata["send_to_user"])
	}
	if !strings.Contains(msg.Content, host) {
		t.Fatalf("content %q has no host sentence", msg.Content)
	}
	// The guards run twice on some paths (the receipt, then the timer
	// round). The host's sentence must not be stacked.
	desktopApplyDeliveryGuards(runID, msg)
	if strings.Count(msg.Metadata["send_to_user"], host) != 1 {
		t.Fatalf("host sentence stacked in send_to_user: %q", msg.Metadata["send_to_user"])
	}
	if strings.Count(msg.Content, host) != 1 {
		t.Fatalf("host sentence stacked in content: %q", msg.Content)
	}
}

// A delivery the host cleared stays cleared: the cause does not resurrect
// it (the host decided this round has nothing new to say).
func TestDesktopCauseSentenceDoesNotReviveAnEmptyDelivery(t *testing.T) {
	runID := "run_cause_empty"
	desktopNoteReasonCode(runID, desktopReasonPersonBusy, "")
	defer desktopClearReasonCode(runID)
	msg := &agentservice.Message{Metadata: map[string]string{"send_to_user": ""}}
	desktopApplyDeliveryGuards(runID, msg)
	if strings.TrimSpace(msg.Content) != "" {
		t.Fatalf("content %q", msg.Content)
	}
	if strings.TrimSpace(msg.Metadata["send_to_user"]) != "" {
		t.Fatalf("send_to_user %q", msg.Metadata["send_to_user"])
	}
}

// The host's own instruction in a reply is the model talking to itself.
// One host phrase is enough.
func TestDesktopInternalMonologueHostPhraseAlone(t *testing.T) {
	for _, leak := range []string{
		"The timer round instruction says don't report.",
		"This is the watcher turn.",
	} {
		if !desktopInternalMonologue(leak) {
			t.Fatalf("%q was not read as a monologue", leak)
		}
	}
}

// The attention channel takes a closed class or the host's own
// sentence. Free text never enters it: the attention line is the host's
// voice, and a model's summary of it is how a wrong cause became the
// host's account.
func TestDesktopAttentionValueIsAClosedClass(t *testing.T) {
	for _, class := range []string{"login_wall", "captcha_widget", "mfa", "login_qr", "payment_confirm", "consent_dialog", "computer_takeover", "login"} {
		if got := desktopAttentionValue(class); got != class {
			t.Fatalf("%q: %q", class, got)
		}
	}
	if got := desktopAttentionValue("  "); got != "" {
		t.Fatalf("empty reason %q", got)
	}
	// A code the clients do not know becomes the host's own sentence: the
	// person must not read a raw class.
	unavailable := desktopAttentionValue("desktop_unavailable")
	if unavailable == "desktop_unavailable" || !strings.Contains(unavailable, "电脑") {
		t.Fatalf("desktop_unavailable %q", unavailable)
	}
	// A free text reason becomes the host's reading of what the person has
	// to do.
	if got := desktopAttentionValue("请在收银台完成支付"); got != "payment_confirm" {
		t.Fatalf("free text %q", got)
	}
	if got := desktopAttentionValue("本机桌面工具本轮被限制，无法继续执行命令"); !desktopAttentionClassKnown(got) {
		t.Fatalf("free text %q is not a class", got)
	}
}

// The stored attention is the host's value, not the caller's text.
func TestNoteDesktopAttentionStoresTheHostClass(t *testing.T) {
	scope := agentruntime.Scope{TenantID: "t", UserID: "alice", InstanceID: "inst-attention"}
	noteDesktopAttention(scope.TenantID, scope.UserID, scope.InstanceID, "本机桌面工具本轮被限制，无法继续执行命令")
	reason := takeDesktopAttention(scope.TenantID, scope.UserID, scope.InstanceID)
	if !desktopAttentionClassKnown(reason) {
		t.Fatalf("attention %q", reason)
	}
}

// A report is not a claim: the wall is already past, and the round has
// nothing new to report.
func TestDesktopReasonRewriteKeepsReportsAboutPastWalls(t *testing.T) {
	runID := "run_reason_past_wall"
	desktopNoteReasonCode(runID, desktopReasonPersonBusy, "")
	defer desktopClearReasonCode(runID)
	for _, text := range []string{
		"账号已经登录好了，我接着做。",
		"这轮没有新的进展，我先停一下。",
	} {
		if got := desktopReasonRewriteDelivery(runID, text); got != text {
			t.Fatalf("a report was rewritten: %q", got)
		}
	}
}

// A delivery that did not finish leads with the host's own account of
// the cause: the person must not be left with "中途出了问题" and the
// model's guess.
func TestDesktopCauseSentenceLeadsTheFailedDelivery(t *testing.T) {
	runID := "run_cause_lead"
	desktopNoteReasonCode(runID, desktopReasonPersonBusy, "")
	defer desktopClearReasonCode(runID)
	msg := &agentservice.Message{Content: "这件我没做成，中途出了问题。"}
	desktopApplyDeliveryGuards(runID, msg)
	if !strings.HasPrefix(msg.Content, desktopReasonSentence(desktopReasonPersonBusy)) {
		t.Fatalf("content %q", msg.Content)
	}
	done := &agentservice.Message{Content: "编译已经完成，产物在 /tmp/gui-build.log。"}
	desktopApplyDeliveryGuards(runID, done)
	if done.Content != "编译已经完成，产物在 /tmp/gui-build.log。" {
		t.Fatalf("a finished delivery was changed: %q", done.Content)
	}
}

// The receipt itself must not carry the token: the receipt is what the
// person reads.
func TestDesktopReceiptDropsTheSilentToken(t *testing.T) {
	dir := t.TempDir()
	old := desktopLedgerDir
	desktopLedgerDir = func() string { return dir }
	defer func() { desktopLedgerDir = old }()
	scope := agentruntime.Scope{TenantID: "t", UserID: "u1"}
	run := &agentservice.Run{ID: "run_silent_receipt", Status: agentservice.RunStatusSucceeded}
	msg := &agentservice.Message{Content: "NO_UPDATE"}
	out := desktopEnsureReceipt(scope, run, msg, nil, false, false)
	if out == nil {
		t.Fatal("no receipt")
	}
	if strings.Contains(out.Content, "NO_UPDATE") {
		t.Fatalf("receipt %q", out.Content)
	}
	if send := out.Metadata["send_to_user"]; strings.Contains(send, "NO_UPDATE") {
		t.Fatalf("send_to_user %q", send)
	}
}

// The loop must not keep a turn open on the model's wording when the host
// knows why the step stopped: a person at the keyboard, a pending
// takeover, a spent budget and a login wall all need the person, not
// another model step. A route subset is not one of them — the tool was
// simply not offered this turn.
func TestDesktopStopCauseForRun(t *testing.T) {
	runID := "run_stop_cause"
	defer desktopClearReasonCode(runID)
	if _, ok := desktopStopCauseForRun(runID); ok {
		t.Fatal("a run without a cause stopped the turn")
	}
	for _, code := range []string{desktopReasonPersonBusy, desktopReasonTakeoverPending, desktopReasonBudgetSpent, desktopReasonLoginWall} {
		desktopNoteReasonCode(runID, code, "")
		got, ok := desktopStopCauseForRun(runID)
		if !ok || got != code {
			t.Fatalf("cause %q: got %q ok=%v", code, got, ok)
		}
	}
	desktopNoteReasonCode(runID, desktopReasonRouteSubset, "")
	if _, ok := desktopStopCauseForRun(runID); ok {
		t.Fatal("a route subset stopped the turn")
	}
	// The service wires the host's account into the loop.
	desktopNoteReasonCode(runID, desktopReasonPersonBusy, "")
	if agentservice.DesktopStopCause == nil {
		t.Fatal("the service did not wire the host's account")
	}
	if got, ok := agentservice.DesktopStopCause(runID); !ok || got != desktopReasonPersonBusy {
		t.Fatalf("wired cause: got %q ok=%v", got, ok)
	}
}

// The record must not outlive the block it describes: a cause that stayed
// after the person left the desktop would keep the loop from continuing
// on a later, unrelated failure.
func TestDesktopClearReasonCodeIf(t *testing.T) {
	runID := "run_clear_cause"
	defer desktopClearReasonCode(runID)
	desktopNoteReasonCode(runID, desktopReasonPersonBusy, "")
	desktopClearReasonCodeIf(runID, desktopReasonTakeoverPending)
	if code, _ := desktopReasonCodeOf(runID); code != desktopReasonPersonBusy {
		t.Fatalf("a different cause cleared the record: %q", code)
	}
	desktopClearReasonCodeIf(runID, desktopReasonPersonBusy)
	if code, _ := desktopReasonCodeOf(runID); code != "" {
		t.Fatalf("the record stayed: %q", code)
	}
}
