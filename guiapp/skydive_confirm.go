package guiapp

import (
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
			return "confirm"
		}
	}
	return ""
}

func skydiveParkPendingConfirm(call skydiveToolCall, sig string) {
	skydiveRT.mu.Lock()
	skydiveRT.pendingConfirm = &skydivePendingConfirm{
		call:      call,
		sig:       sig,
		expiresAt: skydiveNowFn().Add(skydiveConfirmWindow),
	}
	skydiveRT.mu.Unlock()
	skydiveDiagRecord(skydiveDiagEntry{Phase: "commit", Reason: skydiveReasonConfirmPending, Tool: call.Tool})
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
	pending := skydiveRT.pendingConfirm
	expired := pending != nil && !skydiveNowFn().Before(pending.expiresAt)
	skydiveRT.mu.Unlock()
	if pending == nil {
		return false
	}
	if expired {
		skydiveRT.mu.Lock()
		skydiveRT.pendingConfirm = nil
		skydiveRT.mu.Unlock()
		skydiveDiagRecord(skydiveDiagEntry{Phase: "commit", Reason: "confirm_timeout", Tool: pending.call.Tool})
		return true
	}
	if isCancel {
		skydiveRT.mu.Lock()
		skydiveRT.pendingConfirm = nil
		skydiveRT.mu.Unlock()
		skydiveDiagRecord(skydiveDiagEntry{Phase: "commit", Reason: "confirm_cancelled", Tool: pending.call.Tool})
		return true
	}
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
	skydiveRT.pendingConfirm = nil
	armed, epoch := skydiveRT.armed, skydiveRT.epoch
	cancelSeq := skydiveRT.cancelSeq
	skydiveRT.mu.Unlock()
	if !armed || epoch == 0 {
		return true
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
		foregroundRoot: skydiveForegroundRoot(),
		confirmed:      true,
	}
	if _, ok, _ := skydiveCommitAction(beat, pending.call); ok {
		skydiveDiagRecord(skydiveDiagEntry{Phase: "commit", Reason: "confirm_released", Tool: pending.call.Tool})
	}
	return true
}
