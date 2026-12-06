package desktopd

import (
	"context"
	"log"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// connectRedroidADBKeyboard installs the IME and makes it current. The
// package probe uses ctx so a cancelled open stops quickly. Download and adb
// install do not: a slow official APK fetch must not fail the desktop open
// or a rotation. Install failure is logged and swallowed; the next open
// retries. A digest mismatch never installs.
//
// OpenSession must not call this on its own goroutine. A dial timeout to
// f-droid.org is about 30s and would eat the caller's open budget before
// redroid ready. scheduleRedroidADBKeyboard starts it after the session
// returns.
func (s *Service) connectRedroidADBKeyboard(ctx context.Context, adbPort int) {
	if err := s.ensureRedroidADBKeyboard(ctx, adbPort); err != nil {
		log.Printf("[desktopd] redroid adbkeyboard: %s: %v", desktop.RedroidADBSerial(adbPort), err)
	}
}

// scheduleRedroidADBKeyboard starts the IME install off the OpenSession
// critical path. The probe, download, SHA256 gate, HTTPS redirect limit, and
// adb install are unchanged; only the wait is moved past redroid ready.
// One install runs per published adb port. A second open while that install
// is in flight does not start another, and a failed install may be retried
// by the next open. The goroutine is detached from the caller's context so a
// cancelled open does not abort a download that already passed the probe.
func (s *Service) scheduleRedroidADBKeyboard(adbPort int) {
	if s == nil || adbPort <= 0 {
		return
	}
	// Mark before the goroutine so a second open on this stack cannot start
	// another download. The hook, when set, runs in that goroutine too: a
	// test double must not put the install back on the OpenSession stack.
	if !s.markADBKeyboardInstall(adbPort) {
		return
	}
	go func() {
		defer s.clearADBKeyboardInstall(adbPort)
		if s.adbKeyboardHook != nil {
			s.adbKeyboardHook(adbPort)
			return
		}
		s.connectRedroidADBKeyboard(context.Background(), adbPort)
	}()
}

func (s *Service) markADBKeyboardInstall(adbPort int) bool {
	s.adbKeyboardMu.Lock()
	defer s.adbKeyboardMu.Unlock()
	if s.adbKeyboardInstalling == nil {
		s.adbKeyboardInstalling = map[int]struct{}{}
	}
	if _, ok := s.adbKeyboardInstalling[adbPort]; ok {
		return false
	}
	s.adbKeyboardInstalling[adbPort] = struct{}{}
	return true
}

func (s *Service) clearADBKeyboardInstall(adbPort int) {
	s.adbKeyboardMu.Lock()
	delete(s.adbKeyboardInstalling, adbPort)
	s.adbKeyboardMu.Unlock()
}
