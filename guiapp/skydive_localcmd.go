package guiapp

import (
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/computeruse"
)

// A6: local zero-model command table. A finalized utterance (voice) or an
// in-progress transcript (partial) that exactly matches a conservative
// phrase is turned into a skydiveToolCall and submitted through the normal
// commit gate with a bound beat -- never through a bypass. Only the model
// call is saved; an observe still runs, because the foreground-window guard
// compares against the last observe. Voice may use the whole table;
// partials only the no-side-effect scroll subset, matching the partial
// source whitelist. Local calls carry Local=true so the repeat and
// no-effect guards exempt them (the signature itself is unchanged, so a
// local and a model call with the same Tool+Args still compare equal).
//
// Contextual repeats ("again") reuse the last successful local scroll for
// up to 15 seconds and may be spoken repeatedly: unlike the upstream
// table, which clears on every hit, a user commonly says "again, again"
// back to back. Any other local command, or disarming, clears the memory.

const skydiveLocalScrollMemory = 15 * time.Second

// skydiveLocalCommand is one table entry. partial reports whether the
// entry is safe for the in-progress (partial) source; voice-only entries
// (keys, typing) fall through to the model at the partial stage.
type skydiveLocalCommand struct {
	tool    string
	args    map[string]interface{}
	partial bool
}

func skydiveLocalScroll(dx, dy int) skydiveLocalCommand {
	return skydiveLocalCommand{
		tool:    "computer_scroll",
		args:    map[string]interface{}{"delta_x": dx, "delta_y": dy},
		partial: true,
	}
}

func skydiveLocalKey(keys string) skydiveLocalCommand {
	// Handlers read "keys" (cuHandleKey); skydiveToolArgsValid and the
	// injected-key probe read "key". Carry both so neither gate trips.
	return skydiveLocalCommand{
		tool: "computer_key",
		args: map[string]interface{}{"key": keys, "keys": keys},
	}
}

var skydiveLocalCommands = map[string]skydiveLocalCommand{
	// Scroll: the only partial-safe subset.
	"向下滚动":        skydiveLocalScroll(0, 3),
	"向下滚":         skydiveLocalScroll(0, 3),
	"往下滚动":        skydiveLocalScroll(0, 3),
	"向下滚动一点":      skydiveLocalScroll(0, 1),
	"向上滚动":        skydiveLocalScroll(0, -3),
	"向上滚":         skydiveLocalScroll(0, -3),
	"往上滚动":        skydiveLocalScroll(0, -3),
	"向上滚动一点":      skydiveLocalScroll(0, -1),
	"scroll down": skydiveLocalScroll(0, 3),
	"scroll up":   skydiveLocalScroll(0, -3),
	// Page and key commands: voice only.
	"向下翻页":      skydiveLocalKey("PageDown"),
	"向上翻页":      skydiveLocalKey("PageUp"),
	"page down": skydiveLocalKey("PageDown"),
	"page up":   skydiveLocalKey("PageUp"),
	"回车":        skydiveLocalKey("Enter"),
	"enter":     skydiveLocalKey("Enter"),
	"空格":        skydiveLocalKey("Space"),
	"退格":        skydiveLocalKey("Backspace"),
	"复制":        skydiveLocalKey("ctrl+c"),
	"copy":      skydiveLocalKey("ctrl+c"),
	"粘贴":        skydiveLocalKey("ctrl+v"),
	"paste":     skydiveLocalKey("ctrl+v"),
	"撤销":        skydiveLocalKey("ctrl+z"),
	"undo":      skydiveLocalKey("ctrl+z"),
	"刷新":        skydiveLocalKey("F5"),
	"refresh":   skydiveLocalKey("F5"),
	"切换窗口":      skydiveLocalKey("alt+Tab"),
	"左箭头":       skydiveLocalKey("Left"),
	"右箭头":       skydiveLocalKey("Right"),
	"上箭头":       skydiveLocalKey("Up"),
	"下箭头":       skydiveLocalKey("Down"),
	"esc":       skydiveLocalKey("Escape"),
	"退出":        skydiveLocalKey("Escape"),
}

// Contextual repeats of the last local scroll.
var skydiveLocalRepeatPhrases = map[string]bool{
	"再滚一次": true, "再滚一下": true, "再来一次": true,
	"scroll again": true, "again": true,
}

var skydiveLocalRepeatMorePhrases = map[string]bool{
	"再滚一点": true, "再来一点": true, "再来一点点": true,
}

func skydiveLocalCommandsEnabled() bool {
	return !strings.EqualFold(strings.TrimSpace(os.Getenv("MACLAW_SKYDIVE_LOCALCMD")), "off")
}

func skydiveLocalArgInt(args map[string]interface{}, key string) int {
	switch v := args[key].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	default:
		return 0
	}
}

// skydiveLastLocalScroll returns the last successful local scroll within
// the reuse window.
func skydiveLastLocalScroll() (dx, dy int, ok bool) {
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	if skydiveRT.lastLocalScrollAt.IsZero() {
		return 0, 0, false
	}
	if skydiveNowFn().Sub(skydiveRT.lastLocalScrollAt) > skydiveLocalScrollMemory {
		return 0, 0, false
	}
	return skydiveRT.lastLocalScrollDX, skydiveRT.lastLocalScrollDY, true
}

func skydiveRecordLastLocalScroll(call skydiveToolCall) {
	skydiveRT.mu.Lock()
	skydiveRT.lastLocalScrollDX = skydiveLocalArgInt(call.Args, "delta_x")
	skydiveRT.lastLocalScrollDY = skydiveLocalArgInt(call.Args, "delta_y")
	skydiveRT.lastLocalScrollAt = skydiveNowFn()
	skydiveRT.mu.Unlock()
}

func skydiveClearLastLocalScrollLocked() {
	skydiveRT.lastLocalScrollDX = 0
	skydiveRT.lastLocalScrollDY = 0
	skydiveRT.lastLocalScrollAt = time.Time{}
}

// skydiveMatchLocalCommand maps a whole utterance to a local tool call.
// The key is the normalised sentence (case and trailing punctuation
// dropped), so "向下滚动。" matches but a sentence that merely contains a
// phrase does not. Contextual repeats reuse the last local scroll; any
// other local hit clears the scroll memory.
func skydiveMatchLocalCommand(text, source string) (skydiveToolCall, bool) {
	if !skydiveLocalCommandsEnabled() {
		return skydiveToolCall{}, false
	}
	key := skydivePartialTextKey(text)
	if key == "" {
		return skydiveToolCall{}, false
	}
	if skydiveLocalRepeatPhrases[key] || skydiveLocalRepeatMorePhrases[key] {
		dx, dy, ok := skydiveLastLocalScroll()
		if !ok {
			return skydiveToolCall{}, false
		}
		if skydiveLocalRepeatMorePhrases[key] {
			if dy > 0 {
				dy++
			} else if dy < 0 {
				dy--
			}
		}
		return skydiveToolCall{Tool: "computer_scroll", Args: map[string]interface{}{"delta_x": dx, "delta_y": dy}, Local: true}, true
	}
	entry, ok := skydiveLocalCommands[key]
	if !ok {
		return skydiveToolCall{}, false
	}
	if source == skydiveSourcePartial && !entry.partial {
		return skydiveToolCall{}, false
	}
	if entry.tool != "computer_scroll" {
		skydiveRT.mu.Lock()
		skydiveClearLastLocalScrollLocked()
		skydiveRT.mu.Unlock()
	}
	args := make(map[string]interface{}, len(entry.args))
	for k, v := range entry.args {
		args[k] = v
	}
	return skydiveToolCall{Tool: entry.tool, Args: args, Local: true}, true
}

// skydiveRunLocalVoice runs a local command matched at sentence finish.
// It mirrors skydiveRunVoiceBeatImpl's screen/actor/observe sequence, but
// the call is already known: no model call, no question branch.
func (a *App) skydiveRunLocalVoice(epoch uint64, text string, call skydiveToolCall) {
	skydiveRunLocalDecision(a, epoch, text, call, skydiveSourceVoice, func() {
		skydiveReleaseVoiceSlot(a, epoch)
	})
}

// skydiveRunLocalPartial runs a local scroll matched mid-sentence. It
// mirrors skydivePartialOnce's sequence with the call already known.
func (a *App) skydiveRunLocalPartial(epoch uint64, text string, call skydiveToolCall) {
	skydiveRunLocalDecision(a, epoch, text, call, skydiveSourcePartial, func() {
		skydiveRT.mu.Lock()
		if skydiveRT.partialWorkerEpoch == epoch {
			skydiveRT.partialWorker = false
		}
		skydiveRT.mu.Unlock()
	})
}

// skydiveRunLocalDecision is the shared observe -> bound beat -> commit
// sequence for local commands. The caller has already claimed the
// running flag for its source; cleanup releases it on every exit path.
func skydiveRunLocalDecision(a *App, epoch uint64, text string, call skydiveToolCall, source string, cleanup func()) {
	defer cleanup()
	if !skydiveRuntimeEpochValid(epoch) || skydiveYieldToAcceptance() || skydivePaused() {
		return
	}
	defer skydiveClearWakeObserved()
	skydiveClearWakeObserved()
	skydiveActorMu.Lock()
	defer skydiveActorMu.Unlock()
	skydiveRT.mu.Lock()
	cancelSeq := skydiveRT.cancelSeq
	if !skydiveRT.armed || skydiveRT.epoch != epoch || skydivePausedLocked(skydiveNowFn()) {
		skydiveRT.mu.Unlock()
		return
	}
	if a == nil {
		a = skydiveRT.app
	}
	skydiveRT.mu.Unlock()
	release, ok := skydiveEnterScreen(epoch, cancelSeq, a)
	if !ok {
		return
	}
	defer release()
	defer skydiveFinishWakeSteps()
	if !skydiveRuntimeEpochValid(epoch) || skydiveYieldToAcceptance() {
		return
	}
	window := skydiveForegroundTitle()
	if computeruse.TitleBlocked(window) {
		log.Printf("[skydive] local skip reason=security_window source=%s tool=%s window=%q", source, call.Tool, window)
		skydiveSetReason(skydiveReasonSecurityWindow)
		return
	}
	observed, image, visionW, visionH := skydiveObserveForWake(window)
	_ = image
	_ = visionW
	_ = visionH
	if skydiveObserveRefused(observed) {
		diagReason := "observe_refused"
		if reason := skydiveObserveRefusalReason(observed); reason != "" {
			skydiveSetReason(reason)
			diagReason = reason
		}
		log.Printf("[skydive] local skip reason=%s source=%s tool=%s window=%q out=%q", diagReason, source, call.Tool, window, skydiveTruncateRunes(skydiveOneLine(observed), 120))
		return
	}
	if !skydiveRuntimeEpochValid(epoch) {
		return
	}
	actorGen, ctx, cancel := skydiveBeginActorSince(epoch, cancelSeq)
	if ctx == nil {
		return
	}
	defer skydiveEndActor(actorGen, cancel)
	observeGen := skydiveMarkWakeObserved()
	beat := &skydiveBeat{
		epoch:      epoch,
		actorGen:   actorGen,
		observeGen: observeGen,
		source:     source,
		ownsChat:   true,
		text:       text,
		foregroundRoot: skydiveForegroundRoot(),
	}
	if !beat.commitAllowed() {
		return
	}
	skydiveDiagRecord(skydiveDiagEntry{
		Phase:    "local",
		Source:   source,
		Reason:   "hit",
		Tool:     call.Tool,
		LocalHit: true,
		ArgHash:  skydiveArgHash(call.Args),
	})
	if _, committed, _ := skydiveCommitAction(beat, call); !committed {
		return
	}
	if call.Tool == "computer_scroll" {
		skydiveRecordLastLocalScroll(call)
	}
	if a != nil && strings.TrimSpace(observed) != "" {
		skydiveRT.mu.Lock()
		key := skydiveRT.sessionKey
		skydiveRT.mu.Unlock()
		if strings.TrimSpace(key) == "" {
			key = desktopUserID
		}
		a.emitAIAssistantStreamEvent("ai-assistant-token", AIAssistantStreamEvent{
			RequestID:  fmt.Sprintf("skydive-local-%d", time.Now().UnixNano()),
			SessionKey: key,
			Text:       skydiveCaption(call),
		})
	}
}
