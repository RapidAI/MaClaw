package guiapp

import (
	"strings"
	"sync"
	"sync/atomic"
)

const (
	skydiveMicOwnerRail     = "rail"
	skydiveMicOwnerWorkCard = "work_card"
)

var (
	skydiveMainHandoffMu      sync.Mutex
	skydiveHidMainWindow      atomic.Bool
	skydiveHideMainWindowFn   = func(a *App) { a.hideMainWindow() }
	skydiveRevealMainWindowFn = func(a *App) { a.revealMainWindow() }
)

func skydiveMicOwnerLocked() string {
	if skydiveRT.micOwner == skydiveMicOwnerWorkCard {
		return skydiveMicOwnerWorkCard
	}
	return skydiveMicOwnerRail
}

// SkydiveClaimWorkCardMic hands microphone capture ownership from the hidden
// main window's rail component to the visible work-card window. Every call
// issues a fresh monotonic token so a stale async cleanup cannot release a
// newer claim. Returns 0 when Skydive is not armed.
func (a *App) SkydiveClaimWorkCardMic() int {
	skydiveRT.mu.Lock()
	if !skydiveRT.armed {
		skydiveRT.mu.Unlock()
		return 0
	}
	skydiveRT.workCardMicToken++
	token := skydiveRT.workCardMicToken
	skydiveRT.micOwner = skydiveMicOwnerWorkCard
	skydiveRT.workCardMicLive = false
	st := skydiveBumpStatusLocked()
	target := skydiveRT.app
	skydiveRT.mu.Unlock()
	if a != nil {
		target = a
	}
	skydiveEmitStatusPayload(st, target)
	return int(token)
}

// SkydiveReleaseWorkCardMic returns microphone capture to the rail (and thus
// to a visible main window) when a token's claim ends while still armed.
func (a *App) SkydiveReleaseWorkCardMic(token int) {
	if token <= 0 {
		return
	}
	skydiveRT.mu.Lock()
	if skydiveRT.micOwner != skydiveMicOwnerWorkCard || skydiveRT.workCardMicToken != uint64(token) {
		skydiveRT.mu.Unlock()
		return
	}
	skydiveRT.micOwner = skydiveMicOwnerRail
	skydiveRT.workCardMicLive = false
	armed := skydiveRT.armed
	st := skydiveBumpStatusLocked()
	target := skydiveRT.app
	skydiveRT.mu.Unlock()
	if a != nil {
		target = a
	}
	skydiveEmitStatusPayload(st, target)
	if armed {
		a.restoreMainWindowAfterSkydive()
	}
}

// SkydiveWorkCardMicLive is called by the work card once its audio graph is
// attached and ticking. Only then is it safe to hide the main window: before
// this point the rail's capture or a still-loading card has not delivered audio.
func (a *App) SkydiveWorkCardMicLive(token int) bool {
	skydiveRT.mu.Lock()
	if !skydiveRT.armed || skydiveRT.micOwner != skydiveMicOwnerWorkCard || token <= 0 || skydiveRT.workCardMicToken != uint64(token) {
		skydiveRT.mu.Unlock()
		return false
	}
	already := skydiveRT.workCardMicLive
	skydiveRT.workCardMicLive = true
	skydiveRT.mu.Unlock()
	if !already {
		a.hideMainWindowForSkydive()
	}
	return true
}

// SkydiveWorkCardMicFailed disarms the session from a work-card microphone
// failure and keeps the human-readable reason in the status payload so the
// restored main window's rail panel can display it.
func (a *App) SkydiveWorkCardMicFailed(message string) (map[string]any, error) {
	message = strings.TrimSpace(message)
	if message == "" {
		message = "麦克风不可用，Skydive 已关闭"
	}
	skydiveRT.mu.Lock()
	armed := skydiveRT.armed
	if armed {
		skydiveRT.micError = message
	}
	skydiveRT.mu.Unlock()
	if !armed {
		return skydiveStatusSnapshot(), nil
	}
	return skydiveDisarmWithReason(a, skydiveReasonMicFailed)
}

func (a *App) hideMainWindowForSkydive() {
	if a == nil || !skydiveWorkArmedNow() {
		return
	}
	skydiveMainHandoffMu.Lock()
	defer skydiveMainHandoffMu.Unlock()
	if a.mainWindowHidden.Load() || skydiveHidMainWindow.Load() {
		return
	}
	skydiveHidMainWindow.Store(true)
	skydiveHideMainWindowFn(a)
}

func (a *App) restoreMainWindowAfterSkydive() {
	if a == nil {
		return
	}
	skydiveMainHandoffMu.Lock()
	claimed := skydiveHidMainWindow.Swap(false)
	if !claimed {
		skydiveMainHandoffMu.Unlock()
		return
	}
	if a.startupSuperseded.Load() || (a.ctx != nil && a.ctx.Err() != nil) {
		skydiveMainHandoffMu.Unlock()
		return
	}
	if !a.mainWindowHidden.Load() {
		skydiveMainHandoffMu.Unlock()
		return
	}
	skydiveRevealMainWindowFn(a)
	skydiveMainHandoffMu.Unlock()
}
