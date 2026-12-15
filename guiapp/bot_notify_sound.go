package guiapp

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

// The takeover alert. An MBot runs on this computer while the person is
// somewhere else, so the tray message alone is easy to miss. The alert is a
// short tone phrase: the person hears it from another room and knows the bot
// is waiting for them.
//
// The preset is chosen in the bot settings notification tab.
const (
	botNotifySoundChime = "chime"
	botNotifySoundDing  = "ding"
	botNotifySoundBell  = "bell"
	botNotifySoundAlarm = "alarm"
	botNotifySoundSoft  = "soft"
)

// botNotifySoundPresets is the preset list the settings tab shows, in the
// order it shows them.
var botNotifySoundPresets = []string{
	botNotifySoundChime,
	botNotifySoundDing,
	botNotifySoundBell,
	botNotifySoundAlarm,
	botNotifySoundSoft,
}

// botNotifyTone is one note of a preset phrase. A tone with Hz 0 is a pause
// between two notes.
type botNotifyTone struct {
	Hz int
	Ms int
}

// normalizeBotNotifySoundPreset keeps a stored or typed value inside the
// preset set. An unknown or empty value falls back to the default chime, so
// a hand-edited config file can never silence the alert by accident.
func normalizeBotNotifySoundPreset(raw string) string {
	switch strings.TrimSpace(strings.ToLower(raw)) {
	case botNotifySoundChime:
		return botNotifySoundChime
	case botNotifySoundDing:
		return botNotifySoundDing
	case botNotifySoundBell:
		return botNotifySoundBell
	case botNotifySoundAlarm:
		return botNotifySoundAlarm
	case botNotifySoundSoft:
		return botNotifySoundSoft
	default:
		return botNotifySoundChime
	}
}

// botNotifySoundPreset reads the configured tone. A missing config keeps the
// default chime.
func botNotifySoundPreset(cfg *corelib.AppConfig) string {
	if cfg == nil {
		return botNotifySoundChime
	}
	return normalizeBotNotifySoundPreset(cfg.BotNotifySoundPreset)
}

// botNotifySoundEnabled is the notification tab switch. Nil means on: a user
// who never opened the tab still hears the alert.
func botNotifySoundEnabled(cfg *corelib.AppConfig) bool {
	if cfg == nil || cfg.BotNotifySoundEnabled == nil {
		return true
	}
	return *cfg.BotNotifySoundEnabled
}

// botNotifyTonesFor is the note phrase of one preset.
func botNotifyTonesFor(preset string) []botNotifyTone {
	switch normalizeBotNotifySoundPreset(preset) {
	case botNotifySoundDing:
		return []botNotifyTone{{1568, 170}, {1047, 250}}
	case botNotifySoundBell:
		return []botNotifyTone{{1047, 130}, {1319, 130}, {1568, 310}}
	case botNotifySoundAlarm:
		return []botNotifyTone{{880, 210}, {0, 110}, {880, 210}}
	case botNotifySoundSoft:
		return []botNotifyTone{{988, 230}, {1319, 270}}
	default:
		return []botNotifyTone{{1319, 120}, {1760, 180}}
	}
}

// playBotNotifyAlert plays the takeover alert once. It is a variable so tests
// can observe the call instead of making noise.
var playBotNotifyAlert = func(preset string) {
	// A test that does not stub this variable must not beep the machine it
	// runs on: tray-notify tests exercise this path through real turns.
	if testing.Testing() {
		return
	}
	tones := botNotifyTonesFor(preset)
	if len(tones) == 0 {
		return
	}
	go playBotNotifyTones(tones)
}

// notifyBotTakeoverSound plays the alert for an MBot turn that needs the
// person to take over. It honours the notification tab switch, so a user who
// turned the sound off keeps the tray message and loses the noise.
func (a *App) notifyBotTakeoverSound() {
	if a == nil {
		return
	}
	cfg := a.PeekConfig()
	if !botNotifySoundEnabled(cfg) {
		return
	}
	playBotNotifyAlert(botNotifySoundPreset(cfg))
}

// PreviewBotNotifySound plays one preset so the user can hear it before
// saving. It ignores the enabled switch: the user asked for this sound.
func (a *App) PreviewBotNotifySound(preset string) error {
	playBotNotifyAlert(normalizeBotNotifySoundPreset(preset))
	return nil
}
