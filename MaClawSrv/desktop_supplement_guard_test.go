package main

import (
	"context"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

// A supplement queued for the next loop iteration means the person already
// changed the task. The worker must not keep executing the old step, hand the
// desktop over, or raise the payment ask_user pause; it must leave a plain
// note so the next iteration folds the supplement in and re-plans.
func TestDesktopPendingSupplementBlocksStaleActionsAndHandoffs(t *testing.T) {
	scope := agentruntime.Scope{TenantID: "tenant-sup", UserID: "alice", InstanceID: "inst-sup", RunID: "run-sup-guard"}
	prevProbe := desktopRunHasPendingSupplement
	t.Cleanup(func() {
		desktopRunHasPendingSupplement = prevProbe
		desktopCheckoutGateStateCleanup(scope)
	})
	desktopRunHasPendingSupplement = func(runID string) bool { return runID == scope.RunID }

	// 1. An execution-phase page flag (payment) must not become a handoff.
	out, err := finishDesktopActionPhase(scope, "page flags: payment_confirm", nil, "execute")
	if err != nil {
		t.Fatalf("finishDesktopActionPhase err=%v", err)
	}
	if !strings.Contains(out, desktopSupplementGuardNote) {
		t.Fatalf("guard note missing from output: %q", out)
	}
	if _, ok := agent.ParseAskUserResult(out); ok {
		t.Fatalf("guard output still carried an ask_user marker: %q", out)
	}
	if desktopPageNeedFor(scope) != "" || takeDesktopHandoff(scope.TenantID, scope.UserID, scope.InstanceID) {
		t.Fatal("payment handoff state was recorded despite pending supplement")
	}

	// 2. The checkout pause must not open a payment episode or ask to pay.
	out, err = desktopCheckoutPause(scope, desktopCheckoutApproval{Takeover: true})
	if err != nil {
		t.Fatalf("desktopCheckoutPause err=%v", err)
	}
	if !strings.Contains(out, desktopSupplementGuardNote) {
		t.Fatalf("checkout pause did not return the guard note: %q", out)
	}
	if _, ok := agent.ParseAskUserResult(out); ok {
		t.Fatalf("checkout pause still asked the person to pay: %q", out)
	}
	if _, ok := desktopPaymentEpisodeFor(scope); ok {
		t.Fatal("payment episode was opened despite pending supplement")
	}

	// 3. A takeover request must have no side effects.
	out, err = requestDesktopTakeover(context.Background(), scope, "请登录")
	if err != nil {
		t.Fatalf("requestDesktopTakeover err=%v", err)
	}
	if out != desktopSupplementGuardNote {
		t.Fatalf("takeover output = %q, want guard note", out)
	}
	if takeDesktopHandoff(scope.TenantID, scope.UserID, scope.InstanceID) {
		t.Fatal("takeover recorded a handoff despite pending supplement")
	}

	// 4. operateDesktopBody must postpone the step before it runs at all.
	out, err = operateDesktopBody(context.Background(), scope, map[string]any{"action": "type", "text": "hello"})
	if err != nil {
		t.Fatalf("operateDesktopBody err=%v", err)
	}
	if out != desktopSupplementGuardNote {
		t.Fatalf("operateDesktopBody output = %q, want guard note", out)
	}

	// 5. invokeDesktopTool must defer even the branches that skip
	// operateDesktopBody (say/delegate/batch/notify).
	request := agentruntime.TurnRequest{
		Scope: scope,
		Input: agentservice.ExecuteRequest{Message: agentservice.Message{Metadata: map[string]string{}}},
	}
	out, err = (desktopRuntimeModule{}).invokeDesktopTool(context.Background(), request, "desktop", map[string]any{"action": "say", "text": "我先去提交订单"})
	if err != nil {
		t.Fatalf("invokeDesktopTool err=%v", err)
	}
	if out != desktopSupplementGuardNote {
		t.Fatalf("invokeDesktopTool say output = %q, want guard note", out)
	}
}
