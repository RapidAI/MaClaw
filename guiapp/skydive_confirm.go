package guiapp

import (
	"log"
	"os"
	"strings"
	"time"
)

// A14: voice-source confirmation grading. Destructive typed input is
// denied outright; Enter / delete keys are parked until the operator
// confirms by voice. The work card is a read-only HUD, so confirmation
// travels only by voice phrase ("确认" / "继续" release, "取消" / "算了"
// cancel); no sidebar or card click channel was built. An expired park
// defaults to deny.
// MACLAW_SKYDIVE_CONFIRM=off restores ungraded voice commits.

const skydiveConfirmWindow = 10 * time.Second

type skydivePendingConfirm struct {
	call      skydiveToolCall
	sig       string
	expiresAt time.Time
	// N1: bind the parked confirmation to the foreground window observed
	// when the action was proposed, so a window switch or popup dialog
	// arriving during the 10s confirm window cannot hijack the release.
	observedRoot uintptr
	observedRect skydiveRect
	// timer fires the expiry sweeper. It lives and dies with this entry:
	// every terminal path (release, cancel, disarm, arm reset, replacement
	// by a newer park) stops it before clearing the entry, and the callback
	// re-validates pointer identity before clearing so a stale timer can
	// never drop a newer pending confirm.
	timer *time.Timer
}

// skydiveStopPendingConfirmTimerLocked stops an entry's expiry timer.
// Caller holds skydiveRT.mu.
func skydiveStopPendingConfirmTimerLocked(pending *skydivePendingConfirm) {
	if pending != nil && pending.timer != nil {
		pending.timer.Stop()
		pending.timer = nil
	}
}

// skydiveClearPendingConfirmLocked stops the current entry's timer and
// drops it. It reports whether an entry was present. Caller holds
// skydiveRT.mu. Callers that need a status bump publish after unlocking.
func skydiveClearPendingConfirmLocked() bool {
	if skydiveRT.pendingConfirm == nil {
		return false
	}
	skydiveStopPendingConfirmTimerLocked(skydiveRT.pendingConfirm)
	skydiveRT.pendingConfirm = nil
	return true
}

// skydivePendingConfirmSummary renders the parked action for the work
// card's pending-confirm row: the tool and its salient argument, never a
// raw payload dump.
func skydivePendingConfirmSummary(call skydiveToolCall) string {
	switch call.Tool {
	case "computer_key":
		if key, _ := call.Args["key"].(string); strings.TrimSpace(key) != "" {
			return "按 " + strings.TrimSpace(key) + " 键"
		}
		return "按键"
	case "computer_type":
		if text, _ := call.Args["text"].(string); strings.TrimSpace(text) != "" {
			return "输入文本"
		}
		return "输入"
	default:
		return call.Tool
	}
}

func skydiveConfirmEnabled() bool {
	return !strings.EqualFold(strings.TrimSpace(os.Getenv("MACLAW_SKYDIVE_CONFIRM")), "off")
}

var skydiveDestructiveTypePatterns = []string{
	"rm -rf", "del /s", "rd /s", "format ", "shutdown", "mkfs", "dd if=",
	"> /dev/", "remove-item", "stop-computer", "diskpart", "rmdir /s",
}

func skydiveTypeIsDestructive(text string) bool {
	lower := strings.ToLower(text)
	for _, pattern := range skydiveDestructiveTypePatterns {
		if strings.Contains(lower, pattern) {
			return true
		}
	}
	return false
}

func skydiveKeyNeedsConfirm(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	return strings.Contains(lower, "enter") || strings.Contains(lower, "delete")
}

// skydiveWindowAllowsPlainEnter reports local productivity/utility windows
// where a bare Enter key simply inserts a newline or evaluates a calculation
// rather than sending a message, submitting a web form, or running a shell
// command. Delete keys and modifier+Enter combos still require confirmation.
func skydiveWindowAllowsPlainEnter(window string) bool {
	lower := strings.ToLower(strings.TrimSpace(window))
	if lower == "" {
		return false
	}
	// Exact/suffix matching for Word prevents false positives on titles like
	// "1Password" or "Change Password" that contain the substring "word".
	if lower == "word" || strings.HasSuffix(lower, " - word") || strings.Contains(lower, "microsoft word") {
		return true
	}
	for _, safe := range []string{
		"计算器", "calculator",
		"记事本", " - notepad",
		"wps 文字", "wps writer",
	} {
		if strings.Contains(lower, safe) {
			return true
		}
	}
	return false
}

// skydiveConfirmGate returns "", "deny" or "confirm" for a commit attempt.
// Only voice-sourced model actions are graded; local commands and other
// sources keep their existing paths.
func skydiveConfirmGate(beat *skydiveBeat, call skydiveToolCall) string {
	if !skydiveConfirmEnabled() || beat == nil || beat.source != skydiveSourceVoice || call.Local || beat.confirmed {
		return ""
	}
	switch call.Tool {
	case "computer_type":
		if text, _ := call.Args["text"].(string); skydiveTypeIsDestructive(text) {
			return "deny"
		}
	case "computer_key":
		if key, _ := call.Args["key"].(string); skydiveKeyNeedsConfirm(key) {
			lowerKey := strings.ToLower(strings.TrimSpace(key))
			if (lowerKey == "enter" || lowerKey == "return") && skydiveWindowAllowsPlainEnter(beat.window) {
				return ""
			}
			return "confirm"
		}
	}
	return ""
}

func skydiveParkPendingConfirm(call skydiveToolCall, sig string) {
	skydiveParkPendingConfirmForBeat(nil, call, sig)
}

func skydiveParkPendingConfirmForBeat(beat *skydiveBeat, call skydiveToolCall, sig string) {
	var obsRoot uintptr
	var obsRect skydiveRect
	if beat != nil {
		obsRoot = beat.foregroundRoot
		obsRect = beat.observedRect
	}
	pending := &skydivePendingConfirm{
		call:         call,
		sig:          sig,
		expiresAt:    skydiveNowFn().Add(skydiveConfirmWindow),
		observedRoot: obsRoot,
		observedRect: obsRect,
	}
	skydiveRT.mu.Lock()
	// A newer park replaces the old one: stop its timer first so the old
	// entry's sweeper can never clear (or double-bump) the new entry.
	skydiveStopPendingConfirmTimerLocked(skydiveRT.pendingConfirm)
	skydiveRT.pendingConfirm = pending
	remaining := time.Until(pending.expiresAt)
	if remaining < 0 {
		remaining = 0
	}
	pending.timer = time.AfterFunc(remaining, func() { skydivePendingConfirmExpire(pending) })
	skydiveRT.mu.Unlock()
	log.Printf("[skydive] confirm parked tool=%s summary=%q window=%s", call.Tool, skydivePendingConfirmSummary(call), skydiveConfirmWindow)
	skydiveDiagRecord(skydiveDiagEntry{Phase: "commit", Reason: skydiveReasonConfirmPending, Tool: call.Tool})
	// The work card must see the park at once; before this, a park only
	// wrote a diagnostic and the operator had to guess what was waiting.
	skydivePublishStatus()
}

// skydivePendingConfirmExpire is the expiry sweeper. It fires from the
// AfterFunc armed at park time instead of waiting for the next confirm
// phrase: an operator who hears nothing still sees the pending row clear
// and the status bump at the deadline. It only clears when the parked
// entry is still this very one.
func skydivePendingConfirmExpire(pending *skydivePendingConfirm) {
	skydiveRT.mu.Lock()
	if skydiveRT.pendingConfirm != pending {
		skydiveRT.mu.Unlock()
		return
	}
	skydiveRT.pendingConfirm = nil
	pending.timer = nil
	skydiveRT.mu.Unlock()
	log.Printf("[skydive] confirm timeout tool=%s", pending.call.Tool)
	skydiveDiagRecord(skydiveDiagEntry{Phase: "commit", Reason: "confirm_timeout", Tool: pending.call.Tool})
	skydivePublishStatus()
}

var skydiveConfirmPhrases = []string{
	"确认", "确认执行", "继续", "执行吧", "好的，执行", "confirm", "go ahead", "do it",
}

var skydiveConfirmCancelPhrases = []string{
	"取消", "算了", "先不", "别做了", "cancel", "abort", "never mind",
}

func skydivePhraseInSet(text string, set []string) bool {
	key := skydivePartialTextKey(text)
	for _, phrase := range set {
		if key == skydivePartialTextKey(phrase) {
			return true
		}
	}
	return false
}

// skydiveHandleConfirmPhraseGo intercepts confirmation phrases while a
// parked action is waiting. It reports whether the utterance was consumed.
// A confirm phrase with nothing parked falls through as ordinary speech.
func skydiveHandleConfirmPhraseGo(a *App, text string) bool {
	if !skydiveConfirmEnabled() {
		return false
	}
	isConfirm := skydivePhraseInSet(text, skydiveConfirmPhrases)
	isCancel := skydivePhraseInSet(text, skydiveConfirmCancelPhrases)
	if !isConfirm && !isCancel {
		return false
	}
	skydiveRT.mu.Lock()
	now := skydiveNowFn()
	pending := skydiveRT.pendingConfirm
	expired := pending != nil && !now.Before(pending.expiresAt)
	// If SkydiveHearPartial already consumed this confirm/cancel phrase a
	// moment ago, swallow the matching finalized utterance so it does not
	// get sent to the LLM as a brand-new voice command.
	if pending == nil {
		consumedRecently := !skydiveRT.confirmConsumedAt.IsZero() &&
			now.Sub(skydiveRT.confirmConsumedAt) < 4*time.Second &&
			skydivePartialTextKey(text) == skydiveRT.confirmConsumedKey
		skydiveRT.mu.Unlock()
		return consumedRecently
	}
	skydiveRT.mu.Unlock()
	if expired {
		skydiveRT.mu.Lock()
		skydiveClearPendingConfirmLocked()
		skydiveRT.mu.Unlock()
		skydiveDiagRecord(skydiveDiagEntry{Phase: "commit", Reason: "confirm_timeout", Tool: pending.call.Tool})
		skydivePublishStatus()
		return true
	}
	if isCancel {
		skydiveRT.mu.Lock()
		skydiveClearPendingConfirmLocked()
		skydiveRT.confirmConsumedAt = now
		skydiveRT.confirmConsumedKey = skydivePartialTextKey(text)
		skydiveRT.mu.Unlock()
		skydiveDiagRecord(skydiveDiagEntry{Phase: "commit", Reason: "confirm_cancelled", Tool: pending.call.Tool})
		skydivePublishStatus()
		return true
	}
	skydiveRT.mu.Lock()
	skydiveRT.confirmConsumedAt = now
	skydiveRT.confirmConsumedKey = skydivePartialTextKey(text)
	skydiveRT.mu.Unlock()
	return skydiveReleasePendingConfirm(a, pending)
}

// skydiveReleasePendingConfirm re-commits a parked action under a fresh
// actor/observe generation: the screen may have moved on since the action
// was decided, and the confirm phrase is a new decision, not a replay.
// The parked entry is consumed either way.
func skydiveReleasePendingConfirm(a *App, pending *skydivePendingConfirm) bool {
	skydiveRT.mu.Lock()
	if skydiveRT.pendingConfirm != pending {
		skydiveRT.mu.Unlock()
		return false
	}
	// Paused sessions keep the park: the commit gate would refuse the
	// release anyway, and consuming here would silently drop the action.
	if skydivePausedLocked(skydiveNowFn()) {
		skydiveRT.mu.Unlock()
		return true
	}
	skydiveClearPendingConfirmLocked()
	armed, epoch := skydiveRT.armed, skydiveRT.epoch
	cancelSeq := skydiveRT.cancelSeq
	skydiveRT.mu.Unlock()
	skydivePublishStatus()
	if !armed || epoch == 0 {
		return true
	}
	// N1: verify the foreground window has not switched since the action
	// was parked. A popup dialog or window switch during the confirm window
	// invalidates the approval instead of sending Enter/Delete into the new
	// window. Unknown roots (0) remain non-blocking.
	curRoot := skydiveForegroundRoot()
	if pending.observedRoot != 0 && curRoot != 0 && curRoot != pending.observedRoot {
		log.Printf("[skydive] confirm refused tool=%s reason=%s observed_root=%#x current_root=%#x",
			pending.call.Tool, skydiveReasonWindowChanged, pending.observedRoot, curRoot)
		skydiveDiagRecord(skydiveDiagEntry{Phase: "commit", Reason: skydiveReasonWindowChanged, Tool: pending.call.Tool})
		if a != nil {
			a.ShowToast("前台窗口已切换，待确认操作已取消。", "warning")
		}
		return true
	}
	root := pending.observedRoot
	if root == 0 {
		root = curRoot
	}
	actorGen, ctx, cancel := skydiveBeginActorSince(epoch, cancelSeq)
	if ctx == nil {
		return true
	}
	defer skydiveEndActor(actorGen, cancel)
	beat := &skydiveBeat{
		epoch:          epoch,
		actorGen:       actorGen,
		observeGen:     skydiveMarkWakeObserved(),
		source:         skydiveSourceVoice,
		ownsChat:       true,
		foregroundRoot: root,
		observedRect:   pending.observedRect,
		confirmed:      true,
	}
	if _, ok, _ := skydiveCommitAction(beat, pending.call); ok {
		skydiveDiagRecord(skydiveDiagEntry{Phase: "commit", Reason: "confirm_released", Tool: pending.call.Tool})
	}
	return true
}
