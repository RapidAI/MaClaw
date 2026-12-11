package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

func TestDesktopBotUserFollowsHubMetadata(t *testing.T) {
	if got := desktopBotUser("alice", map[string]string{"hub_desktop_bot": "bot_1"}); got != desktop.BotDesktopUser("alice", "bot_1") {
		t.Fatalf("isolated user %q", got)
	}
	if got := desktopBotUser("alice", map[string]string{}); got != "alice" {
		t.Fatalf("shared user %q", got)
	}
	if got := desktopBotUser("alice", map[string]string{"hub_desktop_bot": "bad id"}); got != "alice" {
		t.Fatalf("invalid bot %q", got)
	}
}

func TestRequestTakeoverMarksTheBotDisplayAndYields(t *testing.T) {
	var ops []string
	takeover := false
	old := desktopRemoteCtl
	desktopRemoteCtl = func(_ context.Context, tenantID, userID, display string, request map[string]any) (map[string]any, error) {
		if userID != desktop.BotDesktopUser("alice", "bot_1") || display != "" {
			t.Errorf("ctl went to %q %q", userID, display)
		}
		op, _ := request["op"].(string)
		ops = append(ops, op)
		switch op {
		case desktop.CtlTakeoverBegin:
			takeover = true
		case desktop.CtlBotState:
			return map[string]any{"yield": takeover, "takeover": takeover, "reason": "login"}, nil
		}
		return map[string]any{"ok": true}, nil
	}
	defer func() { desktopRemoteCtl = old }()
	scope := agentruntime.Scope{TenantID: "t", UserID: desktop.BotDesktopUser("alice", "bot_1"), InstanceID: "inst-takeover-test"}
	if err := desktopBotYield(context.Background(), scope); err != nil {
		t.Fatalf("yield before takeover: %v", err)
	}
	text, err := requestDesktopTakeover(context.Background(), scope, "请登录")
	if err != nil || !strings.Contains(text, "End your turn") {
		t.Fatalf("takeover %v %q", err, text)
	}
	handoff, attention := takeDesktopTurn(scope.TenantID, scope.UserID, scope.InstanceID)
	// The attention line is the host's closed class, never the model's own
	// reason: the reason was free text and it became the host's account.
	if !handoff || attention != "login_wall" {
		t.Fatalf("handoff %v attention %q", handoff, attention)
	}
	if err := desktopBotYield(context.Background(), scope); err == nil {
		t.Fatal("bot kept acting during takeover")
	}
	if _, err := requestDesktopTakeover(context.Background(), scope, " "); err == nil {
		t.Fatal("empty reason accepted")
	}
	// A shared bot neither calls bot ctl ops nor yields on them.
	ops = nil
	shared := agentruntime.Scope{TenantID: "t", UserID: "alice"}
	if err := desktopBotYield(context.Background(), shared); err != nil || len(ops) != 0 {
		t.Fatalf("shared %v %v", err, ops)
	}
}

// The supervisor's input lease alone makes the bot yield: a person holding
// the H.264 viewer's lease stops the bot even if yield is not set.
func TestDesktopBotYieldFollowsInputLease(t *testing.T) {
	lease := "bot"
	old := desktopRemoteCtl
	desktopRemoteCtl = func(_ context.Context, _, _, _ string, request map[string]any) (map[string]any, error) {
		return map[string]any{"yield": false, "lease": lease}, nil
	}
	defer func() { desktopRemoteCtl = old }()
	scope := agentruntime.Scope{TenantID: "t", UserID: desktop.BotDesktopUser("alice", "bot_1")}
	if err := desktopBotYield(context.Background(), scope); err != nil {
		t.Fatalf("bot lease: %v", err)
	}
	lease = "human"
	if err := desktopBotYield(context.Background(), scope); err == nil {
		t.Fatal("bot kept acting while the person held the lease")
	}
}

func TestRequestScanOpensGUIAndDoesNotWriteTheCamera(t *testing.T) {
	var ops []string
	old := desktopRemoteCtl
	desktopRemoteCtl = func(_ context.Context, _, _, _ string, request map[string]any) (map[string]any, error) {
		op, _ := request["op"].(string)
		ops = append(ops, op)
		return map[string]any{"ok": true}, nil
	}
	defer func() { desktopRemoteCtl = old }()
	scope := agentruntime.Scope{TenantID: "t", UserID: desktop.BotDesktopUser("alice", "bot_1"), InstanceID: "inst-scan"}
	text, err := requestDesktopQRScan(context.Background(), scope, "请扫登录码", "to_android")
	if err != nil || !strings.Contains(text, "screenshot box") {
		t.Fatalf("scan %v %q", err, text)
	}
	notice, ok := peekDesktopScan(scope.TenantID, scope.UserID, scope.InstanceID)
	if !ok || notice.Direction != "to_android" || notice.Reason != "请扫登录码" {
		t.Fatalf("notice %+v ok=%v", notice, ok)
	}
	if len(ops) != 0 {
		t.Fatalf("android received a scan op before the GUI chose a frame: %v", ops)
	}
	taken, ok := takeDesktopScan(scope.TenantID, scope.UserID, scope.InstanceID)
	if !ok || taken.Direction != "to_android" {
		t.Fatalf("take %+v ok=%v", taken, ok)
	}
	if _, still := peekDesktopScan(scope.TenantID, scope.UserID, scope.InstanceID); still {
		t.Fatal("scan request stayed after the GUI took it")
	}
	noteDesktopScan(scope.TenantID, scope.UserID, scope.InstanceID, "请扫登录码", "to_android")
	if _, ok := takeDesktopScan(scope.TenantID, scope.UserID, scope.InstanceID); !ok {
		t.Fatal("ack did not take the pending scan")
	}
	if _, still := peekDesktopScan(scope.TenantID, scope.UserID, scope.InstanceID); still {
		t.Fatal("scan request returned after ack")
	}
	run := &agentservice.Run{ID: "run-scan-ack", TenantID: scope.TenantID, UserID: scope.UserID, InstanceID: scope.InstanceID, Status: agentservice.RunStatusRunning}
	t.Cleanup(func() { desktopTurnResults.Delete(run.ID) })
	noteDesktopScan(scope.TenantID, scope.UserID, scope.InstanceID, "请扫登录码", "to_android")
	storeDesktopTurnResult(run, &agentservice.Message{Content: "请扫码"}, false, "")
	if _, ok := takeDesktopScan(scope.TenantID, scope.UserID, scope.InstanceID); !ok {
		t.Fatal("stored scan was not pending")
	}
	stored, err := json.Marshal(desktopRunAPIBody("", run, nil))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(stored), "scan_reason") || strings.Contains(string(stored), "scan_direction") {
		t.Fatalf("acked scan was written back from the stored turn: %s", stored)
	}
	again, err := requestDesktopQRScan(context.Background(), scope, "请再扫一次", "to_gui")
	if err != nil || !strings.Contains(again, "another device") {
		t.Fatalf("new scan %v %q", err, again)
	}
	againBody, err := json.Marshal(desktopRunAPIBody("", run, nil))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(againBody), `"scan_reason":"请再扫一次"`) || !strings.Contains(string(againBody), `"scan_direction":"to_gui"`) {
		t.Fatalf("a new scan stayed hidden: %s", againBody)
	}
	if _, ok := takeDesktopScan(scope.TenantID, scope.UserID, scope.InstanceID); !ok {
		t.Fatal("new scan was not pending")
	}
	if _, err := requestDesktopQRScan(context.Background(), scope, "再扫一次", "sideways"); err == nil {
		t.Fatal("bad direction accepted")
	}
	linux := agentruntime.Scope{TenantID: "t", UserID: "alice"}
	if _, err := requestDesktopQRScan(context.Background(), linux, "扫码", "to_android"); err == nil {
		t.Fatal("linux desktop opened a scan")
	}
	if len(ops) != 0 {
		t.Fatalf("ctl ops=%v", ops)
	}
}
