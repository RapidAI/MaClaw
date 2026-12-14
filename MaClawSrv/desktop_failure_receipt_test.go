package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/browser"
)

// A malformed call fails on its own terms: the model reshapes the same broken
// call and gets the same error, so the intent class must be blocked instead
// of counted as a method that might still work (run_9c232bcd sent seven
// malformed app_run calls and was never told to stop using that method).
func TestDesktopBadArgsClassBlocksTheReshapedCall(t *testing.T) {
	scope := agentruntime.Scope{TenantID: "t", UserID: "u-badargs", InstanceID: "i", RunID: "run-badargs"}
	bad := errors.New(`each step needs "action" (one of click, double_click, right_click, move, drag, scroll, type, key, wait, screenshot); this step carried keys [type] — rewrite it as a flat object with an "action" field`)
	a1 := map[string]any{"action": "app_run", "steps": []any{map[string]any{"action": "screenshot"}}}
	a2 := map[string]any{"action": "app_run", "steps": []any{map[string]any{"action": "wait"}}}
	if err := desktopFailClassCheck(scope, "app_run", a1); err != nil {
		t.Fatal(err)
	}
	if w := desktopFailClassRecord(scope, "app_run", a1, "", bad); w != "" {
		t.Fatalf("the first failure warned: %q", w)
	}
	w := desktopFailClassRecord(scope, "app_run", a2, "", bad)
	if !strings.Contains(w, "bad_args") {
		t.Fatalf("the second failure must name the class: %q", w)
	}
	err := desktopFailClassCheck(scope, "app_run", a2)
	if err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("the third call must be refused: %v", err)
	}
	if !strings.Contains(err.Error(), "different action") {
		t.Fatalf("the refusal must send the model to another method: %v", err)
	}
}

// A run that stops on failures still delivered something before it broke
// (Bot 5 built and started the snake game and then lost the run on a
// malformed call). The stop reply names it.
func TestDesktopWatchdogErrorsReplyNamesWhatWasDelivered(t *testing.T) {
	scope := agentruntime.Scope{TenantID: "t", UserID: "u", RunID: "run_wd_delivered"}
	t.Cleanup(func() { desktopWatchdogEnd(scope.RunID) })
	desktopWatchdogBefore(scope, "file_write", map[string]any{"action": "file_write", "path": "/home/desktop/snake.cpp", "content": "x"})
	desktopWatchdogResult(scope, "file_write", map[string]any{"action": "file_write", "path": "/home/desktop/snake.cpp", "content": "x"}, "wrote", nil)
	for i := 0; i < watchdogErrStop; i++ {
		desktopWatchdogBefore(scope, "click", map[string]any{"action": "click", "i": i})
		desktopWatchdogAfter(scope, watchdogError("boom"))
	}
	reply, ok := desktopWatchdogVerdict(scope.RunID)
	if !ok {
		t.Fatal("consecutive failures did not stop the run")
	}
	if !strings.Contains(reply, "已写出的文件：/home/desktop/snake.cpp") {
		t.Fatalf("the stop reply drops what the run delivered: %q", reply)
	}
}

// The model was being refused the whole time the run stood still (hub3
// run_5df6aa03: HTTP 429 for twenty minutes, then the watchdog ended the
// run). The receipt has to name the refusal: "很久没有可测的进展" alone
// leaves the person guessing.
func TestDesktopFailedRunReceiptNamesTheLimitBehindAStall(t *testing.T) {
	scope := agentruntime.Scope{TenantID: "t", UserID: "u-limit", RunID: "run_limit_stall"}
	t.Cleanup(func() { desktopWatchdogEnd(scope.RunID) })
	desktopWatchdogAfter(scope, errors.New("LLM call failed: Hub 服务周期限流：当前周期额度已用尽"))
	run := &agentservice.Run{ID: scope.RunID, TenantID: "t", UserID: "u-limit", InstanceID: "i", Status: agentservice.RunStatusFailed}
	out := desktopFailedRunReceipt(run, "", nil, "", "key-limit-stall")
	if !strings.Contains(out, "周期限流") {
		t.Fatalf("the receipt does not name the refusal: %q", out)
	}
}

// The run's own error already names the cause: the receipt must not say it
// twice.
func TestDesktopFailedRunReceiptDoesNotRepeatTheCause(t *testing.T) {
	run := &agentservice.Run{ID: "run_limit_once", TenantID: "t", UserID: "u-limit", InstanceID: "i", Status: agentservice.RunStatusFailed}
	out := desktopFailedRunReceipt(run, "", errors.New("LLM call failed: 模型服务 API 请求过于频繁，请稍后再试 (HTTP 429)"), "", "key-limit-once")
	if !strings.Contains(out, "过于频繁") {
		t.Fatalf("the receipt does not name the refusal: %q", out)
	}
	if strings.Count(out, "过于频繁") != 1 {
		t.Fatalf("the cause is repeated: %q", out)
	}
}

// A failed run leaves one result: the receipt revises the message the
// service already stored for it, in the same row, and the agent's own stop
// sentence is replaced by the receipt.
func TestDesktopFailedRunReceiptReplacesTheStoredStopSentence(t *testing.T) {
	dir := t.TempDir()
	old := desktopLedgerDir
	desktopLedgerDir = func() string { return dir }
	t.Cleanup(func() { desktopLedgerDir = old })
	scope := agentruntime.Scope{TenantID: "t", UserID: "u", RunID: "run_failed_receipt"}
	t.Cleanup(func() { desktopWatchdogEnd(scope.RunID) })
	desktopWatchdogBefore(scope, "file_write", map[string]any{"action": "file_write", "path": "/home/desktop/snake.cpp", "content": "x"})
	desktopWatchdogResult(scope, "file_write", map[string]any{"action": "file_write", "path": "/home/desktop/snake.cpp", "content": "x"}, "wrote", nil)
	run := &agentservice.Run{ID: scope.RunID, SessionID: "sess_failed", TenantID: "t", UserID: "u", InstanceID: "i", Status: agentservice.RunStatusFailed, AssistantMessageID: "msg_partial"}
	stored := &agentservice.Message{ID: "msg_partial", SessionID: "sess_failed", TenantID: "t", UserID: "u", InstanceID: "i", Role: agentservice.MessageRoleAssistant, Content: agent.NoProgressStopText}
	out := desktopEnsureReceipt(scope, run, stored, errors.New("hard stop: no successful tool call in 5 consecutive iterations"), false, false)
	if out == nil {
		t.Fatal("the failed run got no receipt")
	}
	if out.ID != "msg_partial" {
		t.Fatalf("the receipt must revise the stored message instead of adding one: %q", out.ID)
	}
	if strings.Contains(out.Content, agent.NoProgressStopText) {
		t.Fatalf("the agent's stop sentence stayed in the receipt: %q", out.Content)
	}
	if !strings.Contains(out.Content, "已写出的文件：/home/desktop/snake.cpp") {
		t.Fatalf("the receipt drops what the run delivered: %q", out.Content)
	}
	if !strings.Contains(out.Content, "剩下的部分还没做") {
		t.Fatalf("the receipt does not say what is left: %q", out.Content)
	}
	if !strings.Contains(out.Content, "最后一次可测的进展在") || !strings.Contains(out.Content, "写出文件 /home/desktop/snake.cpp") {
		t.Fatalf("the receipt does not say where the run got to: %q", out.Content)
	}
	if strings.TrimSpace(out.Metadata["send_to_user"]) == "" {
		t.Fatalf("the receipt is not visible: %#v", out.Metadata)
	}
}

// A run that delivered nothing claims nothing.
func TestDesktopFailedRunReceiptWithoutLeftoversClaimsNoFiles(t *testing.T) {
	dir := t.TempDir()
	old := desktopLedgerDir
	desktopLedgerDir = func() string { return dir }
	t.Cleanup(func() { desktopLedgerDir = old })
	scope := agentruntime.Scope{TenantID: "t", UserID: "u", RunID: "run_failed_empty"}
	t.Cleanup(func() { desktopWatchdogEnd(scope.RunID) })
	run := &agentservice.Run{ID: scope.RunID, SessionID: "sess_empty", TenantID: "t", UserID: "u", InstanceID: "i", Status: agentservice.RunStatusFailed, AssistantMessageID: "msg_partial2"}
	stored := &agentservice.Message{ID: "msg_partial2", SessionID: "sess_empty", TenantID: "t", UserID: "u", InstanceID: "i", Role: agentservice.MessageRoleAssistant, Content: agent.NoProgressStopText}
	out := desktopEnsureReceipt(scope, run, stored, errors.New("boom"), false, false)
	if out == nil || strings.TrimSpace(out.Content) == "" {
		t.Fatal("the failed run got no receipt")
	}
	if strings.Contains(out.Content, "已写出的文件") {
		t.Fatalf("the receipt claims files a run never wrote: %q", out.Content)
	}
	if strings.Contains(out.Content, "后台任务没有被停掉") {
		t.Fatalf("the receipt claims a job that is not running: %q", out.Content)
	}
}

// A failed run leaves exactly one assistant message: the receipt revises
// the one the service stored, instead of landing beside it as a second voice
// about the same run (run_9c232bcd: the person read two different failure
// stories about one run).
func TestAFailedRunLeavesOneAssistantMessage(t *testing.T) {
	root := t.TempDir()
	view := runReceiptTurn(t, root, receiptTurn{content: "开发一个贪吃蛇游戏", result: agent.NoProgressStopText, failErr: "hard stop: no successful tool call in 5 consecutive iterations"})
	t.Cleanup(func() {
		_ = view.svc.Close()
		view.server.Close()
	})
	messages, err := view.svc.ListMessages(context.Background(), view.principal, view.run.InstanceID, view.run.SessionID, agentservice.ListMessagesInput{})
	if err != nil {
		t.Fatal(err)
	}
	assistant := 0
	for _, m := range messages {
		if m.Role == agentservice.MessageRoleAssistant {
			assistant++
		}
	}
	if assistant != 1 {
		t.Fatalf("the failed run left %d assistant messages: %#v", assistant, messages)
	}
	stored, err := view.svc.GetMessage(context.Background(), view.principal, view.run.InstanceID, view.run.SessionID, view.run.AssistantMessageID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored.Content, agent.NoProgressStopText) {
		t.Fatalf("the agent's stop sentence is still the result: %q", stored.Content)
	}
	if !strings.Contains(stored.Content, "没做完") {
		t.Fatalf("the receipt does not say what is left: %q", stored.Content)
	}
	if strings.TrimSpace(stored.Metadata["send_to_user"]) == "" {
		t.Fatalf("the receipt is not visible: %#v", stored.Metadata)
	}
}

// A task whose result was confirmed before the turn broke is not reported as
// a failure: the delivery answers it.
func TestDesktopFailedRunReceiptKeepsTheConfirmedDelivery(t *testing.T) {
	dir := t.TempDir()
	old := desktopLedgerDir
	desktopLedgerDir = func() string { return dir }
	t.Cleanup(func() { desktopLedgerDir = old })
	scope := agentruntime.Scope{TenantID: "t", UserID: "u", RunID: "run_failed_published"}
	t.Cleanup(func() { desktopPublishRecordTake(scope.RunID) })
	desktopPublishRecordUpdate(scope, func(r *desktopPublishRecord) {
		r.State = browser.PublishLive
		r.Title = "贪吃蛇"
		r.URL = "https://zhuanlan.zhihu.com/p/1"
	})
	run := &agentservice.Run{ID: scope.RunID, SessionID: "sess_published", TenantID: "t", UserID: "u", InstanceID: "i", Status: agentservice.RunStatusFailed, AssistantMessageID: "msg_partial3"}
	stored := &agentservice.Message{ID: "msg_partial3", SessionID: "sess_published", TenantID: "t", UserID: "u", InstanceID: "i", Role: agentservice.MessageRoleAssistant, Content: agent.NoProgressStopText}
	out := desktopEnsureReceipt(scope, run, stored, errors.New("boom"), false, false)
	if out == nil {
		t.Fatal("the failed run got no receipt")
	}
	if strings.Contains(out.Content, "没做成") {
		t.Fatalf("a published task was reported as not done: %q", out.Content)
	}
	if !strings.Contains(out.Content, "贪吃蛇") && !strings.Contains(out.Content, "zhuanlan.zhihu.com/p/1") {
		t.Fatalf("the receipt dropped the confirmed delivery: %q", out.Content)
	}
}
