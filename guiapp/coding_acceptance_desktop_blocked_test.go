package guiapp

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestAcceptanceDesktopNotInteractiveBlocksInsteadOfFailing(t *testing.T) {
	lockAcceptanceHooks(t)
	dir := t.TempDir()
	exe := filepath.Join(dir, "game.exe")

	keyBlocked := &acceptanceDesktopDriveFault{
		detail: acceptanceDetailDesktopNotInteractive,
		reason: acceptanceReasonDesktopNotInteractive,
	}
	desk := &scriptedDesktop{image: exe, title: "Game", hasBounds: true, right: 400, bottom: 436, keyErr: keyBlocked}
	acc := runDesktopAcceptance(context.Background(), desk, exe, dir, nil, nil)
	if acc.Status != acceptanceStatusPlatformBlocked || acc.Reason != acceptanceReasonDesktopNotInteractive {
		t.Fatalf("key block status=%q reason=%q", acc.Status, acc.Reason)
	}
	if len(desk.keys) != 0 || len(desk.clicks) != 0 {
		t.Fatalf("input sent while blocked: keys=%v clicks=%v", desk.keys, desk.clicks)
	}
	if len(acc.Checks) != 1 || acc.Checks[0].Detail != acceptanceDetailDesktopNotInteractive {
		t.Fatalf("checks = %+v", acc.Checks)
	}
	summary := spliceAcceptanceSummary("已实现。", acc)
	if strings.Contains(summary, "交互验证未通过") || !strings.Contains(summary, acceptanceReasonDesktopNotInteractive) {
		t.Fatalf("summary = %q", summary)
	}

	x, y := 10, 12
	clickBlocked := &acceptanceDesktopDriveFault{
		detail: acceptanceDetailDesktopNotInteractive,
		reason: acceptanceReasonDesktopNotInteractive,
	}
	clickDesk := &scriptedDesktop{image: exe, title: "Game", hasBounds: true, right: 400, bottom: 436, clickErr: clickBlocked}
	checks := []codingAcceptanceCheck{{ID: "play", ClickX: &x, ClickY: &y, Expect: "click"}}
	acc = runDesktopAcceptance(context.Background(), clickDesk, exe, dir, checks, nil)
	if acc.Status != acceptanceStatusPlatformBlocked || acc.Reason != acceptanceReasonDesktopNotInteractive {
		t.Fatalf("click block status=%q reason=%q", acc.Status, acc.Reason)
	}
	if len(clickDesk.clicks) != 0 || len(clickDesk.keys) != 0 {
		t.Fatalf("input sent while blocked: keys=%v clicks=%v", clickDesk.keys, clickDesk.clicks)
	}
}
