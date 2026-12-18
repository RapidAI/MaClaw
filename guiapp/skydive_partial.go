package guiapp

import (
	"errors"
	"strings"
	"sync"
)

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
	skydivePartialFlight.mu.Lock()
	skydivePartialState.lastActed = ""
	skydivePartialState.count = 0
	skydivePartialState.pending = nil
	skydivePartialState.inflight = 0
	skydivePartialFlight.gen++
	skydivePartialFlight.flying = false
	skydivePartialFlight.done = true
	skydivePartialFlight.latest = ""
	skydivePartialFlight.mu.Unlock()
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
	beat := &skydiveBeat{}
	if armed, epoch := skydiveRuntimeSnapshot(); armed && epoch != 0 {
		beat.epoch = epoch
	}
	return skydiveRunStagedBeat(call, beat)
}

func skydiveRunStagedBeat(call skydiveToolCall, beat *skydiveBeat) string {
	defer skydiveClearWakeObserved()
	if call.Tool == "computer_click" || call.Tool == "computer_focus" {
		observed, _, _, _ := skydiveObserveForWake(strings.TrimSpace(cuForegroundTitle()))
		if strings.Contains(observed, "not in the foreground") || strings.Contains(observed, "could not bring") {
			return observed
		}
		if beat != nil && beat.bound() && !skydiveRuntimeEpochValid(beat.epoch) {
			return ""
		}
		gen := skydiveMarkWakeObserved()
		if beat != nil {
			beat.observeGen = gen
		}
	}
	return skydiveBeatPerform(beat, call)
}

// skydivePartialFlight keeps one model call in flight. A newer partial
// replaces that call's text. It does not queue a second call.
var skydivePartialFlight struct {
	mu     sync.Mutex
	gen    int
	flying bool
	done   bool
	latest string
}

func skydivePartialPrompt() string {
	return "说话还没结束。只允许一个 computer_focus、computer_scroll 或 computer_click。不要 computer_type，不要 computer_key，不要发送、删除或付款。只输出 JSON：{\"tool\":\"computer_click|computer_scroll|computer_focus|none\",\"ref\":\"\",\"x\":0,\"y\":0}。"
}

func skydivePartialCurrent(gen int) bool {
	skydivePartialFlight.mu.Lock()
	defer skydivePartialFlight.mu.Unlock()
	return !skydivePartialFlight.done && gen == skydivePartialFlight.gen
}

// SkydiveHearPartial is one in-progress transcript. The newest text replaces
// a model call that has not returned. The result is one whitelist action.
func (a *App) SkydiveHearPartial(text string) error {
	if !skydiveArmed() {
		return errors.New("skydive is off")
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	skydivePartialFlight.mu.Lock()
	skydivePartialFlight.done = false
	skydivePartialFlight.gen++
	gen := skydivePartialFlight.gen
	skydivePartialFlight.latest = text
	start := !skydivePartialFlight.flying
	if start {
		skydivePartialFlight.flying = true
	}
	skydivePartialFlight.mu.Unlock()
	if !start {
		return nil
	}
	a.skydivePartialFly(gen)
	return nil
}

func (a *App) skydivePartialFly(gen int) {
	for {
		skydivePartialFlight.mu.Lock()
		if skydivePartialFlight.done || !skydiveArmed() {
			skydivePartialFlight.flying = false
			skydivePartialFlight.mu.Unlock()
			return
		}
		text := skydivePartialFlight.latest
		gen = skydivePartialFlight.gen
		skydivePartialFlight.mu.Unlock()
		a.skydivePartialOnce(text, gen)
		skydivePartialFlight.mu.Lock()
		if skydivePartialFlight.done || gen == skydivePartialFlight.gen {
			skydivePartialFlight.flying = false
			skydivePartialFlight.mu.Unlock()
			return
		}
		skydivePartialFlight.mu.Unlock()
	}
}

func (a *App) skydivePartialOnce(text string, gen int) {
	if !skydivePartialCurrent(gen) || strings.TrimSpace(text) == "" {
		return
	}
	armed, epoch := skydiveRuntimeSnapshot()
	if !armed || epoch == 0 {
		return
	}
	defer skydiveClearWakeObserved()
	observed, image, visionW, visionH := skydiveObserveForWake(strings.TrimSpace(cuForegroundTitle()))
	if strings.Contains(observed, "not in the foreground") || strings.Contains(observed, "could not bring") {
		return
	}
	if !skydiveRuntimeEpochValid(epoch) {
		return
	}
	observeGen := skydiveMarkWakeObserved()
	if !skydivePartialCurrent(gen) {
		return
	}
	ctx := skydiveModelContext()
	if ctx == nil {
		return
	}
	call, err := skydiveAskModel(ctx, a, skydivePartialPrompt(), observed+"\n"+text, image, visionW, visionH)
	if err != nil {
		return
	}
	if call.Done || call.Tool == "" || call.Tool == "none" {
		return
	}
	skydivePartialFlight.mu.Lock()
	if skydivePartialFlight.done || gen != skydivePartialFlight.gen || !skydiveRuntimeEpochValid(epoch) {
		skydivePartialFlight.mu.Unlock()
		return
	}
	ok, _ := skydiveStagePartial(text, call)
	if ok && skydivePartialState.pending != nil && skydivePartialState.pending.text == text {
		skydivePartialState.pending = nil
	}
	skydivePartialFlight.mu.Unlock()
	if !ok {
		return
	}
	beat := &skydiveBeat{epoch: epoch, observeGen: observeGen}
	if !beat.commitAllowed() {
		return
	}
	skydiveBeatPerform(beat, call)
}

// SkydiveFinishUtterance drops a preparation the final words no longer
// contain. A preparation that is still in those words is sent once.
func (a *App) SkydiveFinishUtterance(text string) error {
	if !skydiveArmed() {
		skydiveResetPartials()
		return nil
	}
	beat := &skydiveBeat{}
	skydivePartialFlight.mu.Lock()
	skydivePartialFlight.gen++
	skydivePartialFlight.done = true
	skydivePartialFlight.latest = ""
	call, ok := skydiveTakePartial(text)
	skydivePartialState.count = 0
	skydivePartialState.lastActed = ""
	if armed, epoch := skydiveRuntimeSnapshot(); armed && epoch != 0 {
		beat.epoch = epoch
	}
	skydiveBumpObserveGen()
	skydivePartialFlight.mu.Unlock()
	if ok {
		skydiveRunStagedBeat(call, beat)
	}
	return nil
}
