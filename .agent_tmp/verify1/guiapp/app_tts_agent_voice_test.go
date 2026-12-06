package guiapp

import (
	"path/filepath"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/tts"
)

func TestAgentVoiceReadbackDefaultsOffAndPersists(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	if app.GetAgentVoiceReadback() {
		t.Fatal("absent agent voice readback must stay off")
	}
	if err := app.SpeakAgentOutputSummary("不应出声"); err == nil {
		t.Fatal("a reply that arrives before the switch is saved must be retryable")
	}
	if err := app.SetAgentVoiceReadback(true); err != nil {
		t.Fatalf("SetAgentVoiceReadback(true) error = %v", err)
	}
	reloaded, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	if !reloaded.AgentVoiceReadback || !app.GetAgentVoiceReadback() {
		t.Fatalf("agent voice readback = %v", reloaded.AgentVoiceReadback)
	}
	if err := app.SetAgentVoiceReadback(false); err != nil {
		t.Fatalf("SetAgentVoiceReadback(false) error = %v", err)
	}
	reloaded, err = app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() reload error = %v", err)
	}
	if reloaded.AgentVoiceReadback || app.GetAgentVoiceReadback() {
		t.Fatal("agent voice readback stayed on")
	}
}

func TestAgentVoiceKeepsKokoroWhenMasterTTSTurnsOff(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	if err := app.SetAgentVoiceReadback(true); err != nil {
		t.Fatalf("SetAgentVoiceReadback(true) error = %v", err)
	}
	app.ttsManager = tts.NewKokoroManager(filepath.Join(t.TempDir(), "kokoro.onnx"), t.TempDir(), "")
	if err := app.SetTTSEnabled(false); err != nil {
		t.Fatalf("SetTTSEnabled(false) error = %v", err)
	}
	if app.ttsManager == nil {
		t.Fatal("agent summaries still use the local model after the master switch is off")
	}
	if err := app.SetAgentVoiceReadback(false); err != nil {
		t.Fatalf("SetAgentVoiceReadback(false) error = %v", err)
	}
	if app.ttsManager != nil {
		t.Fatal("local model should unload when both voice switches are off")
	}
}

func TestAgentVoiceSpeakWhileOnDoesNotBlockTheBinding(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	if err := app.SetAgentVoiceReadback(true); err != nil {
		t.Fatalf("SetAgentVoiceReadback(true) error = %v", err)
	}
	if err := app.SpeakAgentOutputSummary("你好"); err != nil {
		t.Fatalf("SpeakAgentOutputSummary() error = %v", err)
	}
}

func TestAgentVoiceKeepsKokoroWhileMasterTTSStaysOn(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	if err := app.SetAgentVoiceReadback(true); err != nil {
		t.Fatalf("SetAgentVoiceReadback(true) error = %v", err)
	}
	app.ttsManager = tts.NewKokoroManager(filepath.Join(t.TempDir(), "kokoro.onnx"), t.TempDir(), "")
	if err := app.SetAgentVoiceReadback(false); err != nil {
		t.Fatalf("SetAgentVoiceReadback(false) error = %v", err)
	}
	if app.ttsManager == nil {
		t.Fatal("the master switch still uses the local model")
	}
	if err := app.SetTTSEnabled(false); err != nil {
		t.Fatalf("SetTTSEnabled(false) error = %v", err)
	}
	if app.ttsManager != nil {
		t.Fatal("local model should unload when both voice switches are off")
	}
}
