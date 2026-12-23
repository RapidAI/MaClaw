package main

import (
	"context"
	"fmt"
	"log"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
)

// desktop_system_dialog.go — proactive detection and user takeover escalation
// for native browser permission bubbles and OS system dialogs that sit outside
// the page DOM.
//
// Observed on JD bot5 (run_35dda4c4, 2026-12-23): Chromium popped up its
// native Local Network Access permission bubble ("item.jd.com wants to Access
// other apps and services on this device [Block] [Allow]"). Because the bubble
// is outside the DOM, CDP/script/shop_readback could not see it, app_probe
// saw 0 windows, Escape did not dismiss it, and the bot spun for dozens of
// bash/OCR steps without ever asking the user to take over.

const (
	// desktopSystemDialogDistinctScans is how many distinct fresh screen OCR
	// captures must show the native dialog before escalating. 2 lets the bot
	// attempt one screen-affecting dismissal (click/press/app_run) and only
	// escalates if a fresh capture confirms the dialog is still there.
	desktopSystemDialogDistinctScans = 2
	// desktopSystemDialogSameScanRounds is the cap on consecutive rounds spent
	// on the SAME cached screen capture (e.g. a bash/screenshot OCR spin loop
	// that never attempts a screen-affecting action) before escalating anyway.
	desktopSystemDialogSameScanRounds = 4
)

type desktopSystemDialogState struct {
	distinctScans  int
	sameScanRounds int
	lastScanAt     time.Time
}

var (
	desktopSystemDialogDwell     sync.Map // run id -> desktopSystemDialogState
	desktopSystemDialogEscalated sync.Map // run id -> struct{}
)

// desktopSystemDialogHasScreen gates the proactive screen scan so pure
// non-GUI bash/file runs never pay screenshot+OCR latency when no display or
// browser is open. Tests may replace it.
var desktopSystemDialogHasScreen = func(scope agentruntime.Scope) bool {
	return strings.TrimSpace(desktopRoundDisplay(scope)) != "" || desktopAttachedBrowserSession(scope) != nil
}

var (
	// Matches Chromium/Chrome English permission bubbles such as:
	//   "item.jd.com wants to\nAccess other apps and services on this device\nBlock Allow"
	desktopBrowserWantsToRe  = regexp.MustCompile(`(?i)\b([a-z0-9.-]+\.[a-z]{2,})\s+wants\s+to\b`)
	desktopBrowserActionEnRe = regexp.MustCompile(`(?i)\b(block|allow|deny|cancel)\b`)
	// Known Chromium permission prompt descriptions (English).
	desktopBrowserPermEnRe = regexp.MustCompile(`(?i)access other apps and services on this device|look for and connect to any device on your local network|wants to open this application|use your (camera|microphone)|know your location|show notifications`)
	// Known Chromium permission prompt descriptions (Chinese).
	desktopBrowserPermZhRe   = regexp.MustCompile(`想要.{0,12}(访问此设备上的其他应用和服务|访问本地网络|连接到本地网络|使用您的摄像头|使用您的麦克风|获取您的位置|显示通知|打开此应用)`)
	desktopBrowserActionZhRe = regexp.MustCompile(`允许|禁止|阻止|拒绝|取消`)
	// OS-level authentication / keyring dialogs.
	desktopOSSystemDialogRe = regexp.MustCompile(`(?i)authentication required|unlock login keyring|enter password to unlock|需要身份验证|解锁登录密钥环`)
)

// desktopScreenSystemDialog inspects screen OCR text for a native browser
// permission bubble or OS system dialog. Both the prompt phrase and its
// native buttons are required for browser bubbles so ordinary page copy does
// not false-trigger.
func desktopScreenSystemDialog(text string) (string, bool) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return "", false
	}
	if desktopOSSystemDialogRe.MatchString(trimmed) {
		return "系统认证/密钥环弹窗", true
	}
	if desktopBrowserPermEnRe.MatchString(trimmed) && desktopBrowserActionEnRe.MatchString(trimmed) {
		if m := desktopBrowserWantsToRe.FindStringSubmatch(trimmed); len(m) >= 2 {
			return fmt.Sprintf("%s 浏览器权限弹窗", m[1]), true
		}
		return "浏览器权限弹窗", true
	}
	if desktopBrowserPermZhRe.MatchString(trimmed) && desktopBrowserActionZhRe.MatchString(trimmed) {
		return "浏览器权限弹窗", true
	}
	if m := desktopBrowserWantsToRe.FindStringSubmatch(trimmed); len(m) >= 2 && desktopBrowserActionEnRe.MatchString(trimmed) {
		return fmt.Sprintf("%s 浏览器权限弹窗", m[1]), true
	}
	return "", false
}

func desktopSystemDialogTakeoverQuestion(summary string) string {
	summary = strings.TrimSpace(summary)
	if summary == "" {
		summary = "浏览器或系统弹窗提示"
	}
	return fmt.Sprintf("桌面上出现了%s，我无法自动处理并继续。请先点「人类接管」，在当前桌面上处理该弹窗（允许、阻止或关闭）；处理完后再点「交还给 MBot」，我接着往下做。", summary)
}

func desktopNoteSystemDialogDwell(runID string, scanAt time.Time) desktopSystemDialogState {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return desktopSystemDialogState{}
	}
	var st desktopSystemDialogState
	if raw, ok := desktopSystemDialogDwell.Load(runID); ok {
		st, _ = raw.(desktopSystemDialogState)
	}
	if !scanAt.IsZero() && !st.lastScanAt.IsZero() && scanAt.Equal(st.lastScanAt) {
		st.sameScanRounds++
	} else {
		st.distinctScans++
		st.sameScanRounds = 1
		st.lastScanAt = scanAt
	}
	desktopSystemDialogDwell.Store(runID, st)
	return st
}

func desktopResetSystemDialogDwell(runID string) {
	desktopSystemDialogDwell.Delete(strings.TrimSpace(runID))
}

func desktopClearSystemDialogState(runID string) {
	runID = strings.TrimSpace(runID)
	desktopSystemDialogDwell.Delete(runID)
	desktopSystemDialogEscalated.Delete(runID)
}

// desktopProactiveSystemDialogHold runs after desktopProactivePaymentHold and
// reuses its cached screen OCR capture at zero extra cost when a browser is
// attached. Pure non-GUI runs with no open display skip the scan entirely.
// If a native browser/OS permission or system dialog persists across fresh
// captures (or across repeated non-GUI spin rounds on the same capture), it
// pauses the run and hands control to the user via ask_user_takeover.
func desktopProactiveSystemDialogHold(ctx context.Context, scope agentruntime.Scope, action string) (string, bool) {
	runID := strings.TrimSpace(scope.RunID)
	if runID == "" || desktopLongJobInternal(ctx) || !desktopSystemDialogHasScreen(scope) {
		return "", false
	}
	screenText, screenPNG := desktopScreenScanCapture(ctx, scope)
	var summary string
	var ok bool
	// LLM-first semantic classification (reuses the cached verdict from
	// desktopProactivePaymentHold at zero extra cost when both run).
	if strings.TrimSpace(screenText) != "" || len(screenPNG) > 0 {
		if verdict := desktopScreenVisionVerdict(ctx, scope, screenText, screenPNG); verdict.OK {
			if verdict.SystemDialog {
				summary, ok = "浏览器或系统弹窗提示", true
			}
		} else {
			summary, ok = desktopScreenSystemDialog(screenText)
		}
	}
	if !ok {
		desktopResetSystemDialogDwell(runID)
		return "", false
	}
	if desktopUnattended(scope.InstanceID) || desktopSupplementPending(scope) {
		return "", false
	}
	if _, done := desktopSystemDialogEscalated.Load(runID); done {
		return "", false
	}
	st := desktopNoteSystemDialogDwell(runID, desktopScreenScanLastAt(scope))
	log.Printf("[screen-scan] system-dialog run=%s summary=%q distinct=%d/%d same_scan=%d/%d action=%s",
		runID, summary, st.distinctScans, desktopSystemDialogDistinctScans, st.sameScanRounds, desktopSystemDialogSameScanRounds, action)
	if st.distinctScans < desktopSystemDialogDistinctScans {
		// If the bot is about to run a screen-affecting action (e.g. app_run
		// clicking Block or pressing Escape), let that attempt execute first;
		// defer desktopInvalidateScreenScan will force a fresh capture on the
		// next round so distinctScans escalates immediately if it failed.
		if desktopScreenAffectingAction(action) || st.sameScanRounds < desktopSystemDialogSameScanRounds {
			return "", false
		}
	}
	desktopResetSystemDialogDwell(runID)
	desktopSystemDialogEscalated.Store(runID, struct{}{})
	noteDesktopPageNeed(scope, "system dialog: "+summary)
	noteDesktopHandoffReason(scope.TenantID, scope.UserID, scope.InstanceID, "consent_dialog", scope.RunID)
	noteDesktopAttention(scope.TenantID, scope.UserID, scope.InstanceID, "consent_dialog", scope.RunID)
	noteDesktopResume(scope)
	desktopNoteRunBlocker(scope.RunID, "consent_dialog")
	return agent.AskUserResultMarker(&agent.AskUserRequest{
		Question:  desktopSystemDialogTakeoverQuestion(summary),
		InputType: "text",
		Takeover:  true,
	}), true
}
