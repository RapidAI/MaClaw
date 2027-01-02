package guiapp

import (
	"log"
	"math"
	"os"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// A1 — human takeover guard.
//
// Upstream AnyDive refuses to dispatch an action while a human is operating
// the machine (anydive/app/input-guard.js actionGuard): a key held down, a
// mouse button held down, or a pointer that moved too far. A hit pauses the
// agent; the action never reaches the desktop.
//
// Three local constraints shaped this file:
//
//   - SendInput updates the asynchronous key state, so Skydive's own
//     computer_key looks exactly like "a human is typing". The key codes
//     Skydive injects are registered around the dispatch and skipped by the
//     probe — the upstream "ignored" set.
//
//   - The decision must happen with skydiveRT.mu released. The takeover
//     handling takes that same mutex and a sync.Mutex is not reentrant:
//     judging inside the commit gate would deadlock the session.
//
//   - The pointer anchor is the agent's own last known pointer position, not
//     the position at observe time. The model thinks for seconds between the
//     observation and the dispatch, and the operator moves the mouse during
//     that time as a matter of course; that movement must not be read as a
//     takeover.

const (
	skydiveTakeoverDefaultMovePx   = 8
	skydiveTakeoverDefaultPauseSec  = 5
	skydiveTakeoverDefaultMaxStreak = 3
)

// Dispositions recorded on a takeover diagnostic entry. A takeover entry
// carries its own disposition so the "hard takeover disposition" indicator
// can be computed; the ordinary pause entries (reason "paused") cannot be
// told apart from a takeover without it.
const (
	skydiveDispositionPause  = "pause"
	skydiveDispositionDisarm = "disarm"
	skydiveDispositionReject = "reject"
)

// Virtual key codes the probe and the injected-key registry speak.
const (
	skydiveVKLBUTTON = 0x01
	skydiveVKRBUTTON = 0x02
	skydiveVKMBUTTON = 0x04
	skydiveVKCONTROL = 0x11
	skydiveVKV       = 0x56
)

// skydiveHumanInputProbe reports whether a physical key or mouse button is
// currently held, plus the pointer position. ok=false means "unknown" (the
// non-Windows stub) and must never block an action.
var skydiveHumanInputProbe = skydiveHumanInputProbeDefault

// skydiveInjectedKeys counts the virtual key codes Skydive is injecting
// right now. The probe skips them, so a dispatched key press can never be
// mistaken for the operator typing — that mistake would make Skydive abort
// itself after every input.
var skydiveInjectedKeys = struct {
	mu    sync.Mutex
	codes map[int]int
}{codes: map[int]int{}}

func skydiveRegisterInjectedKeys(codes []int) {
	if len(codes) == 0 {
		return
	}
	skydiveInjectedKeys.mu.Lock()
	defer skydiveInjectedKeys.mu.Unlock()
	for _, vk := range codes {
		if vk <= 0 {
			continue
		}
		skydiveInjectedKeys.codes[vk]++
	}
}

func skydiveReleaseInjectedKeys(codes []int) {
	if len(codes) == 0 {
		return
	}
	skydiveInjectedKeys.mu.Lock()
	defer skydiveInjectedKeys.mu.Unlock()
	for _, vk := range codes {
		n := skydiveInjectedKeys.codes[vk]
		if n <= 1 {
			delete(skydiveInjectedKeys.codes, vk)
			continue
		}
		skydiveInjectedKeys.codes[vk] = n - 1
	}
}

// skydiveKeyIsInjected reports whether a virtual key code is one Skydive is
// pressing itself right now. Left/right modifier VKs map back to the generic
// modifier because SendInput with VK_CONTROL/VK_SHIFT/VK_MENU also updates
// the corresponding side-specific async key state.
func skydiveKeyIsInjected(vk int) bool {
	skydiveInjectedKeys.mu.Lock()
	defer skydiveInjectedKeys.mu.Unlock()
	if skydiveInjectedKeys.codes[vk] > 0 {
		return true
	}
	switch vk {
	case 0xA0, 0xA1: // VK_LSHIFT, VK_RSHIFT
		return skydiveInjectedKeys.codes[0x10] > 0
	case 0xA2, 0xA3: // VK_LCONTROL, VK_RCONTROL
		return skydiveInjectedKeys.codes[0x11] > 0
	case 0xA4, 0xA5: // VK_LMENU, VK_RMENU
		return skydiveInjectedKeys.codes[0x12] > 0
	}
	return false
}

// skydiveTakeoverEnabled reads the rollback switch. The guard is on by
// default and turns off with MACLAW_SKYDIVE_TAKEOVER=off.
//
// Unit tests are the exception: the guard reads the real key state, so a
// key that happens to be held would block every unrelated test. A test
// opts in explicitly with MACLAW_SKYDIVE_TAKEOVER=force.
func skydiveTakeoverEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("MACLAW_SKYDIVE_TAKEOVER"))) {
	case "off", "0", "false", "no":
		return false
	case "on", "force", "1", "true", "yes":
		return true
	}
	if testing.Testing() {
		return false
	}
	return true
}

func skydiveTakeoverEnvInt(name string, def int) int {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return def
	}
	return n
}

// skydiveTakeoverMovePx is the pointer travel that counts as the operator
// taking over. It is calibrated in logical pixels (§6.2 of the plan).
// skydiveTakeoverMode names the A12 execution tier. Only environment
// variables preset it (no new Go config field): autonomous tolerates
// larger pointer drift (16px, upstream controller), sensitive trips on
// small drift (5px), and anything else keeps the 8px default. An
// explicit MACLAW_SKYDIVE_TAKEOVER_MOVE always wins over the mode.
func skydiveTakeoverMode() string {
	return strings.ToLower(strings.TrimSpace(os.Getenv("MACLAW_SKYDIVE_TAKEOVER_MODE")))
}

func skydiveTakeoverMovePx() int {
	if raw := strings.TrimSpace(os.Getenv("MACLAW_SKYDIVE_TAKEOVER_MOVE")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return n
		}
	}
	switch skydiveTakeoverMode() {
	case "autonomous":
		return 16
	case "sensitive":
		return 5
	}
	return skydiveTakeoverDefaultMovePx
}

// skydiveTakeoverPauseSeconds is how long a hard takeover pauses the session.
func skydiveTakeoverPauseSeconds() int {
	return skydiveTakeoverEnvInt("MACLAW_SKYDIVE_TAKEOVER_PAUSE", skydiveTakeoverDefaultPauseSec)
}

// skydiveTakeoverMaxStreak is how many hard takeovers in a row escalate
// from a soft pause to a disarm.
func skydiveTakeoverMaxStreak() int {
	return skydiveTakeoverEnvInt("MACLAW_SKYDIVE_TAKEOVER_MAX", skydiveTakeoverDefaultMaxStreak)
}

// skydiveHumanInputProbeDefault combines the platform seams. Each seam
// reports its own "known" flag; a component that cannot be read counts as
// "not held", and the probe stays unknown only when nothing could be read
// at all. An unknown probe never blocks an action.
func skydiveHumanInputProbeDefault() (keysHeld bool, buttonHeld bool, x, y int, ok bool) {
	keysHeld, buttonHeld, x, y, ok, _ = skydiveHumanInputProbeWithKeys()
	return
}

func skydiveHumanInputProbeWithKeys() (keysHeld bool, buttonHeld bool, x, y int, ok bool, heldVKs []int) {
	known := false
	if codes, k := skydiveRawHeldKeyCodes(); k {
		known = true
		for _, vk := range codes {
			if skydiveKeyIsInjected(vk) {
				continue
			}
			keysHeld = true
			heldVKs = append(heldVKs, vk)
		}
	}
	if held, m := skydiveRawMouseButton(); m {
		known = true
		buttonHeld = held
	}
	if px, py, p := skydiveRawPointer(); p {
		known = true
		x, y = px, py
	}
	return keysHeld, buttonHeld, x, y, known, heldVKs
}

// skydiveTakeoverJudge reports whether the action must be refused because a
// human is operating the machine right now. It must be called with
// skydiveRT.mu released: the takeover handling takes that mutex.
func skydiveTakeoverJudge(call skydiveToolCall) (string, bool) {
	return skydiveTakeoverJudgeForBeat(nil, call)
}

func skydiveTakeoverJudgeForBeat(beat *skydiveBeat, call skydiveToolCall) (string, bool) {
	if !skydiveTakeoverEnabled() {
		return "", false
	}
	if !skydiveMovesForeground(call.Tool) {
		return "", false
	}
	if skydiveHumanInputProbe == nil {
		return "", false
	}
	var keysHeld, buttonHeld, ok bool
	var x, y int
	var heldVKs []int
	if reflect.ValueOf(skydiveHumanInputProbe).Pointer() == reflect.ValueOf(skydiveHumanInputProbeDefault).Pointer() {
		keysHeld, buttonHeld, x, y, ok, heldVKs = skydiveHumanInputProbeWithKeys()
	} else {
		keysHeld, buttonHeld, x, y, ok = skydiveHumanInputProbe()
	}
	if !ok {
		return "", false
	}
	if keysHeld || buttonHeld {
		log.Printf("[skydive] takeover blocked tool=%s reason=%s keys_held=%t button_held=%t held_vks=%v", call.Tool, skydiveReasonTakeover, keysHeld, buttonHeld, heldVKs)
		return skydiveReasonTakeover, true
	}
	// Passive cursor drift conflicts with pointer-using tools (click, drag,
	// scroll, select) and with autonomous background wake focus switches
	// (which must not rip focus away after the user clicks another window).
	// Keyboard-only tools (type, key), app launches, and explicit voice focus
	// requests must not be aborted mid-batch by passive mouse drift.
	allowFocusDrift := call.Tool == "computer_focus" && beat != nil && beat.source == skydiveSourceVoice
	if !skydiveTakeoverMovesPointer(call.Tool) && (call.Tool != "computer_focus" || allowFocusDrift) {
		return "", false
	}
	skydiveRT.mu.Lock()
	baseSet := skydiveRT.pointerBaseSet
	baseX, baseY := skydiveRT.pointerBaseX, skydiveRT.pointerBaseY
	skydiveRT.mu.Unlock()
	if !baseSet {
		// The first probe only records the anchor. Without it every first
		// dispatch would compare against (0,0) and report a takeover.
		skydiveTakeoverSetPointerBase(x, y)
		return "", false
	}
	dx := float64(x - baseX)
	dy := float64(y - baseY)
	limit := float64(skydiveTakeoverMovePx())
	if !testing.Testing() {
		if _, _, scale, ok := skydivePrimaryScreenSizeFn(); ok && scale > 1 {
			limit *= scale
		}
	}
	if dx*dx+dy*dy > limit*limit {
		log.Printf("[skydive] takeover blocked tool=%s reason=%s from=(%d,%d) to=(%d,%d) dist_px=%.1f limit_px=%.0f",
			call.Tool, skydiveReasonPointerMoved, baseX, baseY, x, y, math.Hypot(dx, dy), limit)
		// Take the operator's current position as the new anchor, so one
		// takeover does not block every later action.
		skydiveTakeoverSetPointerBase(x, y)
		return skydiveReasonPointerMoved, true
	}
	return "", false
}

// skydiveTakeoverHandle applies the takeover disposition.
//
// A hard takeover (a physical key or button held down) pauses the session
// softly: the session stays armed, the microphone keeps listening and the
// in-flight utterance is NOT dropped — the operator was probably talking
// when Skydive took over, and that speech must not be eaten as a command.
// Only repeated hard takeovers escalate to a disarm.
//
// A soft takeover (the pointer moved too far) refuses this action and keeps
// the session armed.
//
// The caller must not hold skydiveRT.mu.
func skydiveTakeoverHandle(reason string) {
	switch reason {
	case skydiveReasonPointerMoved:
		skydiveRT.mu.Lock()
		skydiveRT.reason = reason
		st := skydiveBumpStatusLocked()
		app := skydiveRT.app
		skydiveRT.mu.Unlock()
		skydiveDiagRecord(skydiveDiagEntry{
			Phase:       "control",
			Reason:      reason,
			Disposition: skydiveDispositionReject,
			HumanIdleMs: skydiveHumanIdleMs(),
		})
		skydiveEmitStatusPayload(st, app)
		return
	case skydiveReasonTakeover:
	default:
		return
	}
	skydiveRT.mu.Lock()
	skydiveRT.takeoverStreak++
	streak := skydiveRT.takeoverStreak
	skydiveRT.mu.Unlock()
	if streak >= skydiveTakeoverMaxStreak() {
		skydiveDiagRecord(skydiveDiagEntry{
			Phase:       "control",
			Reason:      reason,
			Disposition: skydiveDispositionDisarm,
			HumanIdleMs: skydiveHumanIdleMs(),
		})
		skydiveDisarmControl(reason)
		return
	}
	skydiveRT.mu.Lock()
	skydiveRT.pausedUntil = skydiveNowFn().Add(time.Duration(skydiveTakeoverPauseSeconds()) * time.Second)
	skydiveRT.reason = reason
	st := skydiveBumpStatusLocked()
	app := skydiveRT.app
	skydiveRT.mu.Unlock()
	skydiveDiagRecord(skydiveDiagEntry{
		Phase:       "control",
		Reason:      reason,
		Disposition: skydiveDispositionPause,
		HumanIdleMs: skydiveHumanIdleMs(),
	})
	skydiveEmitStatusPayload(st, app)
}

// skydiveTakeoverSetPointerBase stores the pointer anchor the next
// displacement check compares against.
func skydiveTakeoverSetPointerBase(x, y int) {
	skydiveRT.mu.Lock()
	skydiveRT.pointerBaseX = x
	skydiveRT.pointerBaseY = y
	skydiveRT.pointerBaseSet = true
	skydiveRT.mu.Unlock()
}

// skydiveTakeoverResetPointerBase forgets the anchor. A new session must
// record a fresh anchor before any displacement is judged.
func skydiveTakeoverResetPointerBase() {
	skydiveRT.mu.Lock()
	skydiveRT.pointerBaseSet = false
	skydiveRT.pointerBaseX = 0
	skydiveRT.pointerBaseY = 0
	skydiveRT.mu.Unlock()
}

// skydiveTakeoverNotePointerMoved re-anchors the pointer after Skydive moved
// it itself. The anchor must be taken after the injection finished: the
// injection moves the pointer by itself.
func skydiveTakeoverNotePointerMoved() {
	if skydiveRawPointer == nil {
		return
	}
	x, y, ok := skydiveRawPointer()
	if !ok {
		return
	}
	skydiveTakeoverSetPointerBase(x, y)
}

// skydiveTakeoverMovesPointer reports whether a tool moves the pointer on
// screen. Only those tools re-anchor the pointer afterwards.
func skydiveTakeoverMovesPointer(tool string) bool {
	switch tool {
	case "computer_click", "computer_drag", "computer_scroll", "computer_select", "computer_scroll_into_view":
		return true
	default:
		return false
	}
}

// skydiveTakeoverClearStreak resets the consecutive-hard-takeover counter.
// A successful decision means the operator handed the machine back.
func skydiveTakeoverClearStreak() {
	skydiveRT.mu.Lock()
	skydiveRT.takeoverStreak = 0
	skydiveRT.mu.Unlock()
}

// skydiveHumanIdleMs reports how long the system saw no input, for the
// takeover diagnostic. Zero means "unknown" (non-Windows, or the call
// failed) and is not written.
func skydiveHumanIdleMs() int64 {
	idle := systemInputIdleDuration()
	if idle <= 0 {
		return 0
	}
	return idle.Milliseconds()
}

// skydiveInjectedKeyCodesFor derives the virtual key codes one action will
// press, so the probe can ignore Skydive's own input.
//
// Only the actions that really press keys are listed. computer_type with
// ASCII text injects KEYEVENTF_UNICODE, which never touches the virtual key
// state; non-ASCII text is pasted through Ctrl+V by the Windows input layer
// and does press keys.
func skydiveInjectedKeyCodesFor(call skydiveToolCall) []int {
	switch call.Tool {
	case "computer_key":
		parts := splitKeyCombo(skydiveArgString(call.Args, "keys"))
		codes := make([]int, 0, len(parts))
		for _, p := range parts {
			if vk, ok := skydiveKeyVK(p); ok {
				codes = append(codes, vk)
			}
		}
		return codes
	case "computer_click", "computer_drag":
		switch strings.ToLower(strings.TrimSpace(skydiveArgString(call.Args, "button"))) {
		case "right":
			return []int{skydiveVKRBUTTON}
		case "middle":
			return []int{skydiveVKMBUTTON}
		default:
			return []int{skydiveVKLBUTTON}
		}
	case "computer_select":
		return []int{skydiveVKLBUTTON}
	case "computer_type":
		text := skydiveArgString(call.Args, "text")
		if skydiveTypeUsesClipboard(text) {
			return []int{skydiveVKCONTROL, skydiveVKV}
		}
		return nil
	}
	return nil
}

// skydiveTypeUsesClipboard mirrors the Windows input layer rule: text with
// a non-ASCII rune is pasted through the clipboard (Ctrl+V) because Chinese
// IM, Office and Electron apps drop KEYEVENTF_UNICODE.
func skydiveTypeUsesClipboard(text string) bool {
	for _, r := range text {
		if r > 127 {
			return true
		}
	}
	return false
}

// skydiveKeyVK maps a key name to the virtual key code the Windows input
// layer presses for it. The names match the ones the input layer accepts.
func skydiveKeyVK(key string) (int, bool) {
	k := strings.ToLower(strings.TrimSpace(key))
	switch k {
	case "ctrl", "control":
		return 0x11, true
	case "alt":
		return 0x12, true
	case "shift":
		return 0x10, true
	case "win", "meta", "cmd", "command":
		return 0x5B, true
	case "tab":
		return 0x09, true
	case "enter", "return":
		return 0x0D, true
	case "esc", "escape":
		return 0x1B, true
	case "backspace":
		return 0x08, true
	case "delete", "del":
		return 0x2E, true
	case "space":
		return 0x20, true
	case "insert":
		return 0x2D, true
	case "home":
		return 0x24, true
	case "end":
		return 0x23, true
	case "pageup":
		return 0x21, true
	case "pagedown":
		return 0x22, true
	case "printscreen":
		return 0x2C, true
	case "up":
		return 0x26, true
	case "down":
		return 0x28, true
	case "left":
		return 0x25, true
	case "right":
		return 0x27, true
	}
	if (len(k) == 2 || len(k) == 3) && k[0] == 'f' {
		if n, err := strconv.Atoi(k[1:]); err == nil && n >= 1 && n <= 24 {
			return 0x70 + n - 1, true
		}
	}
	if len(k) == 1 {
		c := k[0]
		if c >= 'a' && c <= 'z' {
			return int(c - 32), true
		}
		if c >= '0' && c <= '9' {
			return int(c), true
		}
	}
	return 0, false
}
