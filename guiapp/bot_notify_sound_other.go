//go:build !windows

package guiapp

import (
	"os"
	"os/exec"
	"runtime"

	"github.com/RapidAI/CodeClaw/guiapp/petpack"
)

// playBotNotifyTones plays the phrase through the system player. Windows uses
// the kernel Beep path; here the phrase is rendered to a WAV and handed to
// afplay (macOS) or paplay (Linux). A machine without a player stays quiet —
// the tray message still says what happened.
func playBotNotifyTones(tones []botNotifyTone) {
	player := botNotifySoundPlayer()
	if player == "" {
		return
	}
	wav := writeBotNotifyWAV(tones)
	if len(wav) < 44 {
		return
	}
	file, err := os.CreateTemp("", "maclaw-notify-sound-*.wav")
	if err != nil {
		return
	}
	name := file.Name()
	if _, writeErr := file.Write(wav); writeErr != nil {
		_ = file.Close()
		_ = os.Remove(name)
		return
	}
	if closeErr := file.Close(); closeErr != nil {
		_ = os.Remove(name)
		return
	}
	defer os.Remove(name)
	_ = exec.Command(player, name).Run()
}

// botNotifySoundPlayer is the command that plays a WAV on this platform, or
// an empty string when the machine has none.
func botNotifySoundPlayer() string {
	switch runtime.GOOS {
	case "darwin":
		if _, err := exec.LookPath("afplay"); err == nil {
			return "afplay"
		}
	case "linux":
		if _, err := exec.LookPath("paplay"); err == nil {
			return "paplay"
		}
	}
	return ""
}

// writeBotNotifyWAV renders the phrase with the shared tone renderer. A pause
// tone has no note of its own, so it drops out of the waveform.
func writeBotNotifyWAV(tones []botNotifyTone) []byte {
	rig := make([]petpack.RigTone, 0, len(tones))
	for _, tone := range tones {
		if tone.Hz <= 0 || tone.Ms <= 0 {
			continue
		}
		rig = append(rig, petpack.RigTone{Hz: tone.Hz, Ms: tone.Ms})
	}
	if len(rig) == 0 {
		return nil
	}
	return writeDutyWAV(rig, 1)
}
