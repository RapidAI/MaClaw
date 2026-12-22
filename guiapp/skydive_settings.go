package guiapp

import (
	"strings"
	"time"
)

// G7: the L0 settings borrowed from OpenAI Skydive — model speed,
// mouse speed, custom instructions and memory reset. They live in
// config keys (skydive_model_speed, skydive_mouse_speed,
// skydive_custom_instructions) read through LoadConfig, never in
// localStorage: they govern model behaviour, not a display
// preference, and a fresh install must pick them up from the same
// place the shortcut chords do. Empty values keep the defaults, so
// PatchConfigFields accepts "" as "reset to default" and rejects
// any other id outside the enum.

const (
	skydiveModelSpeedDefault             = "balanced"
	skydiveMouseSpeedDefault             = "normal"
	skydiveCustomInstructionsMaxRunes    = 2000
	skydiveCustomInstructionsPromptRunes = 200
)

// skydiveModelSpeedFor resolves the configured model speed,
// falling back to balanced when unset, unknown, or the config
// cannot load. An unknown value must never reach the timeout
// mapping.
func skydiveModelSpeedFor(a *App) string {
	if a != nil {
		if cfg, err := a.LoadConfig(); err == nil {
			switch strings.TrimSpace(cfg.SkydiveModelSpeed) {
			case "slow", "balanced", "fast":
				return strings.TrimSpace(cfg.SkydiveModelSpeed)
			}
		}
	}
	return skydiveModelSpeedDefault
}

// skydiveMouseSpeedFor resolves the configured mouse speed,
// falling back to normal on the same conditions.
func skydiveMouseSpeedFor(a *App) string {
	if a != nil {
		if cfg, err := a.LoadConfig(); err == nil {
			switch strings.TrimSpace(cfg.SkydiveMouseSpeed) {
			case "slow", "normal", "fast":
				return strings.TrimSpace(cfg.SkydiveMouseSpeed)
			}
		}
	}
	return skydiveMouseSpeedDefault
}

// skydiveCustomInstructionsFor returns the operator's custom
// instructions, cleaned the way a prompt-bound string must be:
// credentials masked, newlines collapsed, trimmed. Empty when
// unset, so callers can skip injection entirely.
func skydiveCustomInstructionsFor(a *App) string {
	if a == nil {
		return ""
	}
	cfg, err := a.LoadConfig()
	if err != nil {
		return ""
	}
	return skydiveOneLine(redactCredentialText(cfg.SkydiveCustomInstructions))
}

// skydiveModelTimeoutForSpeed scales a model-call timeout by the
// model-speed setting. slow waits twice as long for a slow
// provider, fast fails over sooner; balanced keeps the base. Pure
// so the mapping is testable without a model call.
func skydiveModelTimeoutForSpeed(speed string, base time.Duration) time.Duration {
	switch speed {
	case "slow":
		return base * 2
	case "fast":
		return base * 3 / 5
	default:
		return base
	}
}

// skydiveMouseSpeedSettle is the post-action settle wait for a
// Skydive-owned action. slow lets slow UIs catch up, fast returns
// to the next beat sooner. Pure; cuPostActionSettle consults it
// only while the call owner is Skydive, so the shared computer_use
// path keeps its fixed wait.
func skydiveMouseSpeedSettle(speed string) time.Duration {
	switch speed {
	case "slow":
		return 160 * time.Millisecond
	case "fast":
		return 16 * time.Millisecond
	default:
		return 80 * time.Millisecond
	}
}

// skydiveRecentBeatsPrompt wraps the bounded beats block with the
// operator's custom instructions when set. With no custom text the
// inner block is returned untouched, so every existing prompt
// shape and budget assertion holds.
func skydiveRecentBeatsPrompt() string {
	inner := skydiveRecentBeatsPromptInner()
	custom := skydiveCustomInstructionsFor(skydiveCurrentApp())
	if custom == "" {
		return inner
	}
	line := "操作者自定义指令：" + skydiveTruncateRunes(custom, skydiveCustomInstructionsPromptRunes)
	if inner == "" {
		return line
	}
	return line + "\n" + inner
}

// SkydiveResetMemory is the L0 panel's binding for the G7 memory
// reset. It clears the bounded beat memory, failure bookkeeping
// and watch items; the session itself keeps running.
func (a *App) SkydiveResetMemory() error {
	skydiveRT.mu.Lock()
	skydiveResetMemoryLocked()
	skydiveRT.mu.Unlock()
	skydiveDiagRecord(skydiveDiagEntry{Phase: "memory_reset"})
	skydivePublishStatus()
	return nil
}
