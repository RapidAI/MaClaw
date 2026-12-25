package guiapp

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"
)

const (
	skydiveCaptureModeContinuous = "continuous"
	skydiveCaptureModePTT        = "ptt"
	skydivePTTPollInterval       = 30 * time.Millisecond
)

var (
	skydiveCaptureModeMu sync.Mutex
	skydiveCaptureMode   = skydiveCaptureModeContinuous
	// skydivePTTKeyDownFn reports whether the global Push-to-Talk key (Right Alt
	// on Windows) is currently held down. Replaced in tests.
	skydivePTTKeyDownFn = skydivePTTKeyDownOS
)

// SkydiveSetCaptureMode switches between continuous listening ("continuous")
// and Push-to-Talk ("ptt", hold Right Alt to speak, release to execute).
func (a *App) SkydiveSetCaptureMode(mode string) error {
	m := strings.ToLower(strings.TrimSpace(mode))
	if m == "" {
		m = skydiveCaptureModeContinuous
	}
	switch m {
	case skydiveCaptureModeContinuous, skydiveCaptureModePTT:
	default:
		return errors.New("unknown skydive capture mode: " + mode)
	}
	skydiveCaptureModeMu.Lock()
	skydiveCaptureMode = m
	skydiveCaptureModeMu.Unlock()
	if a != nil {
		skydiveRT.mu.Lock()
		st := skydiveBumpStatusLocked()
		skydiveRT.mu.Unlock()
		skydiveEmitStatusPayload(st, a)
	}
	return nil
}

// SkydiveGetCaptureMode returns the active capture mode ("continuous" or "ptt").
func (a *App) SkydiveGetCaptureMode() string {
	return skydiveCaptureModeGet()
}

func skydiveCaptureModeGet() string {
	skydiveCaptureModeMu.Lock()
	defer skydiveCaptureModeMu.Unlock()
	if skydiveCaptureMode == "" {
		return skydiveCaptureModeContinuous
	}
	return skydiveCaptureMode
}

// skydivePTTLoop polls the global PTT key while Skydive is armed in PTT mode
// and emits "skydive:ptt" {active} transitions to the frontend so microphone
// capture only buffers while the operator holds the key, even when another
// desktop application owns keyboard focus.
func (a *App) skydivePTTLoop(ctx context.Context) {
	if ctx == nil || a == nil {
		return
	}
	ticker := time.NewTicker(skydivePTTPollInterval)
	defer ticker.Stop()
	lastActive := false
	for {
		select {
		case <-ctx.Done():
			if lastActive {
				a.emitEvent("skydive:ptt", map[string]any{"active": false})
			}
			return
		case <-ticker.C:
			if skydiveCaptureModeGet() != skydiveCaptureModePTT {
				if lastActive {
					lastActive = false
					a.emitEvent("skydive:ptt", map[string]any{"active": false})
				}
				continue
			}
			down := skydivePTTKeyDownFn()
			if down != lastActive {
				lastActive = down
				a.emitEvent("skydive:ptt", map[string]any{"active": down})
			}
		}
	}
}
