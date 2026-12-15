package guiapp

import (
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

// stubBotNotifyAlert replaces the takeover alert player and returns the
// presets it saw, so a test can count the alarms without making noise.
func stubBotNotifyAlert(t *testing.T) (*[]string, func()) {
	t.Helper()
	original := playBotNotifyAlert
	seen := &[]string{}
	playBotNotifyAlert = func(preset string) {
		*seen = append(*seen, preset)
	}
	return seen, func() { playBotNotifyAlert = original }
}

func TestNormalizeBotNotifySoundPreset(t *testing.T) {
	cases := map[string]string{
		"":         botNotifySoundChime,
		"chime":    botNotifySoundChime,
		"  Ding ":  botNotifySoundDing,
		"BELL":     botNotifySoundBell,
		"alarm":    botNotifySoundAlarm,
		"soft":     botNotifySoundSoft,
		"laser":    botNotifySoundChime,
		"chime-ish": botNotifySoundChime,
	}
	for raw, want := range cases {
		if got := normalizeBotNotifySoundPreset(raw); got != want {
			t.Fatalf("normalizeBotNotifySoundPreset(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestBotNotifySoundEnabledDefaultsToOn(t *testing.T) {
	if !botNotifySoundEnabled(nil) {
		t.Fatal("a missing config must keep the alert on")
	}
	if !botNotifySoundEnabled(&corelib.AppConfig{}) {
		t.Fatal("an unset switch must keep the alert on")
	}
	off := false
	if botNotifySoundEnabled(&corelib.AppConfig{BotNotifySoundEnabled: &off}) {
		t.Fatal("an explicit off must silence the alert")
	}
	on := true
	if !botNotifySoundEnabled(&corelib.AppConfig{BotNotifySoundEnabled: &on}) {
		t.Fatal("an explicit on must keep the alert")
	}
}

func TestBotNotifyTonesForEveryPreset(t *testing.T) {
	for _, preset := range botNotifySoundPresets {
		tones := botNotifyTonesFor(preset)
		if len(tones) == 0 {
			t.Fatalf("preset %q has no tone", preset)
		}
		for _, tone := range tones {
			if tone.Ms <= 0 {
				t.Fatalf("preset %q has a tone with no length", preset)
			}
			if tone.Hz < 0 {
				t.Fatalf("preset %q has a negative frequency", preset)
			}
		}
	}
}

func TestNotifyTaskResponseTrayPlaysTakeoverAlertForDesktopBot(t *testing.T) {
	notifs, _, restore := stubTrayNotifyEnv(t, false)
	defer restore()
	seen, restoreAlert := stubBotNotifyAlert(t)
	defer restoreAlert()

	a := &App{}
	a.notifyTaskResponseTray(&IMAgentResponse{
		RequestID:      "desktop-bot-1",
		AskUserQuestion: "用哪个目录？",
	})
	if len(*notifs) != 1 {
		t.Fatalf("notifs = %v, want one tray message", *notifs)
	}
	if len(*seen) != 1 {
		t.Fatalf("alerts = %v, want one takeover alert", *seen)
	}
	if (*seen)[0] != botNotifySoundChime {
		t.Fatalf("alert preset = %q, want %q", (*seen)[0], botNotifySoundChime)
	}
}

func TestNotifyTaskResponseTrayPlaysAlertOnDesktopTakeover(t *testing.T) {
	_, _, restore := stubTrayNotifyEnv(t, false)
	defer restore()
	seen, restoreAlert := stubBotNotifyAlert(t)
	defer restoreAlert()

	a := &App{}
	a.notifyTaskResponseTray(&IMAgentResponse{
		RequestID:   "desktop-bot-2",
		DesktopUserControl: true,
	})
	if len(*seen) != 1 {
		t.Fatalf("alerts = %v, want one takeover alert", *seen)
	}
}

func TestNotifyTaskResponseTrayStaysSilentForOtherTurns(t *testing.T) {
	_, _, restore := stubTrayNotifyEnv(t, false)
	defer restore()
	seen, restoreAlert := stubBotNotifyAlert(t)
	defer restoreAlert()

	a := &App{}
	// A local assistant turn is not an MBot turn: the person is at this
	// window and reads the message there.
	a.notifyTaskResponseTray(&IMAgentResponse{
		RequestID:      "task-1",
		AskUserQuestion: "用哪个目录？",
	})
	if len(*seen) != 0 {
		t.Fatalf("alerts = %v, want none for a non-MBot turn", *seen)
	}
}

func TestNotifyTaskResponseTrayKeepsSilentWhenTheSwitchIsOff(t *testing.T) {
	_, _, restore := stubTrayNotifyEnv(t, false)
	defer restore()
	seen, restoreAlert := stubBotNotifyAlert(t)
	defer restoreAlert()

	off := false
	a := &App{}
	a.configSnap.Store(&corelib.AppConfig{
		BotNotifySoundEnabled: &off,
		BotNotifySoundPreset:  botNotifySoundBell,
	})
	a.notifyTaskResponseTray(&IMAgentResponse{
		RequestID:      "desktop-bot-3",
		AskUserQuestion: "用哪个目录？",
	})
	if len(*seen) != 0 {
		t.Fatalf("alerts = %v, want none when the switch is off", *seen)
	}
}

func TestNotifyTaskResponseTrayUsesTheConfiguredPreset(t *testing.T) {
	_, _, restore := stubTrayNotifyEnv(t, false)
	defer restore()
	seen, restoreAlert := stubBotNotifyAlert(t)
	defer restoreAlert()

	a := &App{}
	a.configSnap.Store(&corelib.AppConfig{
		BotNotifySoundPreset: botNotifySoundBell,
	})
	a.notifyTaskResponseTray(&IMAgentResponse{
		RequestID:      "desktop-bot-4",
		AskUserQuestion: "用哪个目录？",
	})
	if len(*seen) != 1 || (*seen)[0] != botNotifySoundBell {
		t.Fatalf("alerts = %v, want one %q alert", *seen, botNotifySoundBell)
	}
}

func TestPreviewBotNotifySoundAlwaysPlays(t *testing.T) {
	seen, restore := stubBotNotifyAlert(t)
	defer restore()

	a := &App{}
	off := false
	a.configSnap.Store(&corelib.AppConfig{BotNotifySoundEnabled: &off})
	if err := a.PreviewBotNotifySound("ding"); err != nil {
		t.Fatalf("PreviewBotNotifySound: %v", err)
	}
	if len(*seen) != 1 || (*seen)[0] != botNotifySoundDing {
		t.Fatalf("alerts = %v, want one %q alert", *seen, botNotifySoundDing)
	}
}

func TestPatchConfigFieldsBotNotifySound(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	app := &App{testHomeDir: tmpHome}
	patched, err := app.PatchConfigFields(map[string]interface{}{
		"bot_notify_sound_enabled": false,
		"bot_notify_sound_preset":  "bell",
	})
	if err != nil {
		t.Fatalf("PatchConfigFields() error = %v", err)
	}
	if patched.BotNotifySoundEnabled == nil || *patched.BotNotifySoundEnabled {
		t.Fatalf("BotNotifySoundEnabled = %v, want false", patched.BotNotifySoundEnabled)
	}
	if patched.BotNotifySoundPreset != botNotifySoundBell {
		t.Fatalf("BotNotifySoundPreset = %q, want %q", patched.BotNotifySoundPreset, botNotifySoundBell)
	}
	reloaded, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	if reloaded.BotNotifySoundEnabled == nil || *reloaded.BotNotifySoundEnabled {
		t.Fatalf("BotNotifySoundEnabled did not persist as false: %v", reloaded.BotNotifySoundEnabled)
	}
	if reloaded.BotNotifySoundPreset != botNotifySoundBell {
		t.Fatalf("BotNotifySoundPreset did not persist: %q", reloaded.BotNotifySoundPreset)
	}
}

func TestPatchConfigFieldsBotNotifySoundRejectsAnUnknownPreset(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	app := &App{testHomeDir: tmpHome}
	patched, err := app.PatchConfigFields(map[string]interface{}{
		"bot_notify_sound_preset": "laser-horn",
	})
	if err != nil {
		t.Fatalf("PatchConfigFields() error = %v", err)
	}
	// A hand-edited config must not silence the alert: the unknown preset
	// falls back to the default chime.
	if patched.BotNotifySoundPreset != botNotifySoundChime {
		t.Fatalf("BotNotifySoundPreset = %q, want %q", patched.BotNotifySoundPreset, botNotifySoundChime)
	}
}


func TestNotifyTaskResponseTrayPlaysAlertOnDesktopBotError(t *testing.T) {
	notifs, _, restore := stubTrayNotifyEnv(t, false)
	defer restore()
	seen, restoreAlert := stubBotNotifyAlert(t)
	defer restoreAlert()

	a := &App{}
	// A failed MBot run is waiting for the person to step in, not for a reply
	// or a confirmation — the error balloon is the takeover notice here.
	a.notifyTaskResponseTray(&IMAgentResponse{
		RequestID: "desktop-bot-5",
		Text:      "无变化",
		Error:     "browser broke",
	})
	if len(*notifs) != 1 {
		t.Fatalf("notifs = %v, want one error tray message", *notifs)
	}
	if len(*seen) != 1 {
		t.Fatalf("alerts = %v, want one takeover alert on a desktop bot error", *seen)
	}
}
