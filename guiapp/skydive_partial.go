package guiapp

import "strings"

const skydivePartialMax = 5

// skydivePartial is one reversible preparation that has not been sent yet.
type skydivePartial struct {
	text string
	call skydiveToolCall
}

var skydivePartialState struct {
	lastActed string
	count     int
	pending   *skydivePartial
	inflight  int
}

func skydiveResetPartials() {
	skydivePartialState.lastActed = ""
	skydivePartialState.count = 0
	skydivePartialState.pending = nil
	skydivePartialState.inflight = 0
}

func skydivePartialWhitelist(tool string) bool {
	switch tool {
	case "computer_focus", "computer_scroll", "computer_click":
		return true
	default:
		return false
	}
}

// skydiveStagePartial keeps at most one unsent preparation. A newer partial
// replaces it. Typing, keys, and a sixth preparation are refused. Text that
// is not longer than the last acted partial is not prepared again.
func skydiveStagePartial(text string, call skydiveToolCall) (bool, string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return false, "empty"
	}
	if skydivePartialState.lastActed != "" && len([]rune(text)) <= len([]rune(skydivePartialState.lastActed)) {
		return false, "not longer"
	}
	if !skydivePartialWhitelist(call.Tool) {
		return false, call.Tool + " waits for the final utterance"
	}
	if skydivePartialState.count >= skydivePartialMax {
		return false, "partial limit"
	}
	skydivePartialState.pending = &skydivePartial{text: text, call: call}
	skydivePartialState.count++
	skydivePartialState.lastActed = text
	return true, ""
}

// skydiveTakePartial returns the unsent preparation when the final utterance
// still contains it. A contradicted preparation is dropped and not sent.
func skydiveTakePartial(final string) (skydiveToolCall, bool) {
	pending := skydivePartialState.pending
	skydivePartialState.pending = nil
	if pending == nil {
		return skydiveToolCall{}, false
	}
	if !strings.Contains(final, pending.text) {
		return skydiveToolCall{}, false
	}
	return pending.call, true
}

// skydivePartialBusy reports that one transcription is already in flight.
// The caller skips the new buffer instead of queueing it.
func skydivePartialBusy() bool {
	return skydivePartialState.inflight > 0
}

func skydivePartialBeginTranscribe() bool {
	if skydivePartialState.inflight > 0 {
		return false
	}
	skydivePartialState.inflight = 1
	return true
}

func skydivePartialEndTranscribe() {
	if skydivePartialState.inflight > 0 {
		skydivePartialState.inflight--
	}
}

// skydiveRunStaged sends one reversible preparation. A click or a focus
// observes the current foreground first. That observe is not one of the
// five whitelist actions.
func skydiveRunStaged(call skydiveToolCall) string {
	if call.Tool == "computer_click" || call.Tool == "computer_focus" {
		skydiveObserveForWake(strings.TrimSpace(cuForegroundTitle()))
	}
	return skydiveBeatPerform(&skydiveBeat{}, call)
}
