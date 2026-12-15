//go:build windows

package guiapp

import (
	"syscall"
	"time"
)

var botNotifyKernel32 = syscall.NewLazyDLL("kernel32.dll")

var procBotNotifyBeep = botNotifyKernel32.NewProc("Beep")

// playBotNotifyTones plays the phrase through the kernel Beep API — the same
// voice the desktop pet uses, so it needs no audio file and no player. A tone
// with Hz 0 is a pause. The call blocks for the length of the phrase, so it
// runs off the caller's goroutine.
func playBotNotifyTones(tones []botNotifyTone) {
	for _, tone := range tones {
		if tone.Ms <= 0 {
			continue
		}
		if tone.Hz <= 0 {
			time.Sleep(time.Duration(tone.Ms) * time.Millisecond)
			continue
		}
		procBotNotifyBeep.Call(uintptr(tone.Hz), uintptr(tone.Ms))
	}
}
