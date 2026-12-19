package guiapp

import (
	"strings"
	"time"
	"unicode/utf8"
)

// C4a zero-model fast paths: a whole-sentence stop or cancel-mark phrase is
// matched conservatively against the normalised sentence key and never runs
// a model call or a screenshot. The front-end clock intercepts the same
// phrases; the Go side repeats the check as a backstop.

var skydiveStopPhrases = map[string]bool{
	"停": true, "停止": true, "别动了": true, "别动": true, "停下": true, "停一下": true, "stop": true,
}

var skydiveCancelMarkPhrases = map[string]bool{
	"取消": true, "清除标注": true, "取消标注": true, "清除标记": true,
}

func skydivePhraseKey(text string) string {
	key := skydivePartialTextKey(text)
	key = strings.Join(strings.Fields(key), "")
	if key == "" || utf8.RuneCountInString(key) > 6 {
		return ""
	}
	return key
}

func skydiveStopPhraseGo(text string) bool {
	key := skydivePhraseKey(text)
	return key != "" && skydiveStopPhrases[key]
}

func skydiveCancelMarkPhraseGo(text string) bool {
	key := skydivePhraseKey(text)
	return key != "" && skydiveCancelMarkPhrases[key]
}

// skydiveHandleStopPhraseGo disarms immediately when the whole sentence is a
// stop phrase: the actor is cancelled, pendingWake and the in-flight voice
// decision are dropped, the circle hides, and no model call happens.
func skydiveHandleStopPhraseGo(a *App, text string) bool {
	if !skydiveStopPhraseGo(text) {
		return false
	}
	skydiveRT.mu.Lock()
	armed := skydiveRT.armed
	skydiveRT.mu.Unlock()
	if !armed {
		return true
	}
	if a == nil {
		a = skydiveCurrentApp()
	}
	skydiveDiagRecord(skydiveDiagEntry{Phase: "control", Reason: "stop_phrase"})
	_, _ = skydiveDisarmWithReason(a, skydiveReasonDisarmed)
	return true
}

// skydiveHandleCancelMarkPhraseGo clears the landing mark and on-screen
// circle and cancels the in-flight decision without disarming or touching the
// microphone.
func skydiveHandleCancelMarkPhraseGo(text string) bool {
	if !skydiveCancelMarkPhraseGo(text) {
		return false
	}
	skydiveRT.mu.Lock()
	armed := skydiveRT.armed
	var st map[string]any
	var app *App
	if armed {
		skydiveCancelForControlLocked()
		skydiveRT.pendingWake = false
		// Close the cancelled sentence's freshness so the diff loop cannot
		// raise a fresh wake for the cancelled request on the next screen
		// change; only new speech can start a decision again.
		skydiveRT.utterance = ""
		skydiveRT.utteranceAt = time.Time{}
		skydiveResetPartialsLocked()
		st = skydiveBumpStatusLocked()
		app = skydiveRT.app
	}
	skydiveRT.mu.Unlock()
	if armed {
		skydiveDiagRecord(skydiveDiagEntry{Phase: "control", Reason: "cancel_mark_phrase"})
		skydiveEmitStatusPayload(st, app)
	}
	skydiveClearLanding()
	skydiveForgetPlacedCircle()
	// Drop the cancelled sentence's backend VAD state here for both the
	// partial and the sentence-final cancel paths: a stream that was still
	// active could otherwise report its endpoint after new speech starts.
	skydiveResetVADStream()
	if skydiveHideCircle != nil {
		skydiveHideCircle()
	}
	return true
}
