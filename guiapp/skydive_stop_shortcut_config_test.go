package guiapp

import "testing"

func TestPatchConfigFieldsSkydiveStopShortcutRoundTrip(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	app := &App{testHomeDir: tmpHome}
	patched, err := app.PatchConfigFields(map[string]interface{}{"skydive_stop_shortcut": "Ctrl+Shift+K"})
	if err != nil {
		t.Fatalf("PatchConfigFields() error = %v", err)
	}
	if patched.SkydiveStopShortcut != "Ctrl+Shift+K" {
		t.Fatalf("SkydiveStopShortcut = %q, want Ctrl+Shift+K", patched.SkydiveStopShortcut)
	}
	reloaded, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	if reloaded.SkydiveStopShortcut != "Ctrl+Shift+K" {
		t.Fatalf("reloaded SkydiveStopShortcut = %q, want Ctrl+Shift+K", reloaded.SkydiveStopShortcut)
	}
	if _, err := app.PatchConfigFields(map[string]interface{}{"skydive_stop_shortcut": "  "}); err == nil {
		t.Fatal("empty skydive_stop_shortcut must be rejected")
	}
}

func TestSkydiveStopShortcutChordForDefaultsWhenUnset(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	app := &App{testHomeDir: tmpHome}
	if got := skydiveStopShortcutChordFor(app); got != skydiveStopShortcutDefaultChord {
		t.Fatalf("chord = %q, want default %q", got, skydiveStopShortcutDefaultChord)
	}
	if got := skydiveStopShortcutChordFor(nil); got != skydiveStopShortcutDefaultChord {
		t.Fatalf("nil-app chord = %q, want default %q", got, skydiveStopShortcutDefaultChord)
	}
}
