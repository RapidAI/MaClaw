package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
)

func enableSystemDialogScreen(t *testing.T) {
	t.Helper()
	old := desktopSystemDialogHasScreen
	desktopSystemDialogHasScreen = func(agentruntime.Scope) bool { return true }
	t.Cleanup(func() { desktopSystemDialogHasScreen = old })
}

func TestScreenSystemDialogDetection(t *testing.T) {
	cases := []struct {
		name     string
		text     string
		wantOK   bool
		wantPart string
	}{
		{
			name:     "chromium local network access bubble",
			text:     "item.jd.com/848851.html\nitem.jd.com wants to\nAccess other apps and services on this device\nBlock Allow",
			wantOK:   true,
			wantPart: "item.jd.com",
		},
		{
			name:     "chromium chinese permission bubble",
			text:     "item.jd.com 想要访问此设备上的其他应用和服务\n阻止 允许",
			wantOK:   true,
			wantPart: "浏览器权限弹窗",
		},
		{
			name:     "os keyring dialog",
			text:     "Unlock Login Keyring\nEnter password to unlock your login keyring",
			wantOK:   true,
			wantPart: "系统认证/密钥环弹窗",
		},
		{
			name:   "ordinary product page",
			text:   "农夫山泉 饮用天然水 550ml*24瓶 ¥33.90 加入购物车 立即购买",
			wantOK: false,
		},
		{
			name:   "ordinary english article without native buttons",
			text:   "This brand wants to bring better drinks to every home.",
			wantOK: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			summary, ok := desktopScreenSystemDialog(tc.text)
			if ok != tc.wantOK {
				t.Fatalf("desktopScreenSystemDialog(%q) ok=%v, want %v (summary=%q)", tc.text, ok, tc.wantOK, summary)
			}
			if tc.wantPart != "" && !strings.Contains(summary, tc.wantPart) {
				t.Fatalf("summary=%q, want substring %q", summary, tc.wantPart)
			}
		})
	}
}

func TestProactiveSystemDialogHoldSkipsWithoutOpenScreen(t *testing.T) {
	scope := agentruntime.Scope{
		TenantID:   "tenant-dlg",
		UserID:     "alice",
		InstanceID: "inst-dlg-noscreen",
		RunID:      "run-dlg-noscreen",
	}
	t.Cleanup(func() { desktopClearSystemDialogState(scope.RunID) })

	called := false
	oldCapture := desktopScreenScanCapture
	desktopScreenScanCapture = func(context.Context, agentruntime.Scope) (string, []byte) {
		called = true
		return "item.jd.com wants to\nAccess other apps and services on this device\nBlock Allow", nil
	}
	t.Cleanup(func() { desktopScreenScanCapture = oldCapture })

	if marker, hold := desktopProactiveSystemDialogHold(context.Background(), scope, "bash"); hold || marker != "" {
		t.Fatalf("unexpected hold without open screen: hold=%v marker=%q", hold, marker)
	}
	if called {
		t.Fatal("desktopScreenScanCapture was called even though no screen/browser was open")
	}
}

func TestProactiveSystemDialogHoldEscalatesAfterFreshRecapture(t *testing.T) {
	scope := agentruntime.Scope{
		TenantID:   "tenant-dlg",
		UserID:     "alice",
		InstanceID: "inst-dlg",
		RunID:      "run-dlg-1",
	}
	t.Cleanup(func() { desktopClearSystemDialogState(scope.RunID) })
	enableSystemDialogScreen(t)

	oldCapture := desktopScreenScanCapture
	screenText := "item.jd.com/848851.html\nitem.jd.com wants to\nAccess other apps and services on this device\nBlock Allow"
	desktopScreenScanCapture = func(context.Context, agentruntime.Scope) (string, []byte) {
		return screenText, nil
	}
	t.Cleanup(func() { desktopScreenScanCapture = oldCapture })

	// Round 1: first sight gives the bot one chance to dismiss it.
	if marker, hold := desktopProactiveSystemDialogHold(context.Background(), scope, "press"); hold || marker != "" {
		t.Fatalf("first round escalated prematurely: hold=%v marker=%q", hold, marker)
	}
	// Round 2: still on screen -> pause and ask user to take over.
	marker, hold := desktopProactiveSystemDialogHold(context.Background(), scope, "screenshot")
	if !hold || marker == "" {
		t.Fatalf("second round did not escalate: hold=%v marker=%q", hold, marker)
	}
	req, ok := agent.ParseAskUserResult(marker)
	if !ok || req == nil {
		t.Fatalf("marker is not a valid ask_user result: %q", marker)
	}
	if !req.Takeover {
		t.Fatalf("system dialog ask_user is not marked Takeover=true: %+v", req)
	}
	if !strings.Contains(req.Question, "人类接管") || !strings.Contains(req.Question, "item.jd.com") {
		t.Fatalf("unexpected takeover question: %q", req.Question)
	}
	// Round 3: same run does not ask twice.
	if marker2, hold2 := desktopProactiveSystemDialogHold(context.Background(), scope, "bash"); hold2 || marker2 != "" {
		t.Fatalf("same run escalated twice: hold=%v marker=%q", hold2, marker2)
	}
}

func TestProactiveSystemDialogHoldWaitsForDismissalOnSameCachedScan(t *testing.T) {
	scope := agentruntime.Scope{
		TenantID:   "tenant-dlg",
		UserID:     "alice",
		InstanceID: "inst-dlg-cache",
		RunID:      "run-dlg-cache",
	}
	key, err := desktopUserKey(scope)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		desktopClearSystemDialogState(scope.RunID)
		desktopScreenScans.Delete(key)
	})
	enableSystemDialogScreen(t)
	enableDesktopOCR(t)

	now := time.Now()
	popupText := "item.jd.com wants to\nAccess other apps and services on this device\nBlock Allow"
	desktopScreenScans.Store(key, desktopScreenScanEntry{at: now, text: popupText})

	// Round 1, 2, 3 on the exact same cached screenshot do NOT interrupt yet.
	for round := 1; round <= 3; round++ {
		if _, hold := desktopProactiveSystemDialogHold(context.Background(), scope, "bash"); hold {
			t.Fatalf("same cached scan escalated too early on round %d", round)
		}
	}
	// A screen-affecting action on round 4 is still allowed to attempt dismissal
	// before escalating on the same stale scan.
	if _, hold := desktopProactiveSystemDialogHold(context.Background(), scope, "app_run"); hold {
		t.Fatal("screen-affecting dismissal attempt was blocked on stale cached scan")
	}
	// A non-screen-affecting spin round escalates immediately once >= 4.
	if marker, hold := desktopProactiveSystemDialogHold(context.Background(), scope, "bash"); !hold || marker == "" {
		t.Fatalf("spin on same cached scan did not escalate: hold=%v", hold)
	}
}

func TestProactiveSystemDialogHoldResetsWhenCleared(t *testing.T) {
	scope := agentruntime.Scope{
		TenantID:   "tenant-dlg",
		UserID:     "alice",
		InstanceID: "inst-dlg-clear",
		RunID:      "run-dlg-clear",
	}
	t.Cleanup(func() { desktopClearSystemDialogState(scope.RunID) })
	enableSystemDialogScreen(t)

	oldCapture := desktopScreenScanCapture
	screenText := "item.jd.com wants to\nAccess other apps and services on this device\nBlock Allow"
	desktopScreenScanCapture = func(context.Context, agentruntime.Scope) (string, []byte) {
		return screenText, nil
	}
	t.Cleanup(func() { desktopScreenScanCapture = oldCapture })

	if _, hold := desktopProactiveSystemDialogHold(context.Background(), scope, "press"); hold {
		t.Fatal("first round escalated prematurely")
	}
	// Dialog dismissed before second round -> dwell resets.
	screenText = "农夫山泉 饮用天然水 550ml*24瓶 ¥33.90"
	if _, hold := desktopProactiveSystemDialogHold(context.Background(), scope, "screenshot"); hold {
		t.Fatal("cleared screen escalated")
	}
	// Appearing again starts fresh at dwell=1, not 2.
	screenText = "item.jd.com wants to\nAccess other apps and services on this device\nBlock Allow"
	if _, hold := desktopProactiveSystemDialogHold(context.Background(), scope, "screenshot"); hold {
		t.Fatal("fresh appearance escalated on round 1 instead of resetting dwell")
	}
}

func TestRequestTakeoverAllowsSystemPermissionDialog(t *testing.T) {
	reason := "浏览器出现系统弹窗提示（item.jd.com wants to Access other apps），无法继续"
	if got := desktopTakeoverAttentionClass(reason); got != "consent_dialog" {
		t.Fatalf("desktopTakeoverAttentionClass(%q) = %q, want consent_dialog", reason, got)
	}
	if !desktopSystemDialogTakeoverRe.MatchString(reason) {
		t.Fatalf("desktopSystemDialogTakeoverRe did not match %q", reason)
	}
	// Ordinary prose with "wants to" must NOT falsely match system-dialog bypass.
	ordinary := "The user wants to click publish, button not found"
	if desktopSystemDialogTakeoverRe.MatchString(ordinary) {
		t.Fatalf("ordinary reason falsely matched desktopSystemDialogTakeoverRe: %q", ordinary)
	}
	if kind, self := desktopBlockerKind("consent_dialog"); kind != "permission" || self {
		t.Fatalf("desktopBlockerKind(consent_dialog) = (%q, %v), want (permission, false)", kind, self)
	}
}
