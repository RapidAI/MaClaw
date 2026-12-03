package desktopd

import (
	"context"
	"log"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// connectRedroidFDroid installs the official client. The version probe uses
// ctx so a cancelled open stops quickly. Download and adb install do not:
// a slow official APK fetch must not fail the desktop open or a rotation.
// Install failure is logged and swallowed; the next open retries.
// A digest mismatch never installs — ensureRedroidFDroid returns before adb
// install in that case.
//
// OpenSession must not call this on its own goroutine. A dial timeout to
// f-droid.org is about 30s and would eat the caller's open budget before
// redroid ready. scheduleRedroidFDroid starts it after the session returns.
func (s *Service) connectRedroidFDroid(ctx context.Context, adbPort int) {
	if err := s.ensureRedroidFDroid(ctx, adbPort); err != nil {
		log.Printf("[desktopd] redroid fdroid: %s: %v", desktop.RedroidADBSerial(adbPort), err)
	}
}

// scheduleRedroidFDroid starts the official-client install off the OpenSession
// critical path. The probe, download, SHA256 gate, HTTPS redirect limit, and
// adb install are unchanged; only the wait is moved past redroid ready.
// One install runs per published adb port. A second open while that install
// is in flight does not start another, and a failed install may be retried
// by the next open. The goroutine is detached from the caller's context so a
// cancelled open does not abort a download that already passed the probe.
func (s *Service) scheduleRedroidFDroid(adbPort int) {
	if s == nil || adbPort <= 0 {
		return
	}
	// Mark before the goroutine so a second open on this stack cannot start
	// another download. The hook, when set, runs in that goroutine too: a
	// test double must not put the install back on the OpenSession stack.
	if !s.markFDroidInstall(adbPort) {
		return
	}
	go func() {
		defer s.clearFDroidInstall(adbPort)
		if s.fdroidHook != nil {
			s.fdroidHook(adbPort)
			return
		}
		s.connectRedroidFDroid(context.Background(), adbPort)
	}()
}

func (s *Service) markFDroidInstall(adbPort int) bool {
	s.fdroidMu.Lock()
	defer s.fdroidMu.Unlock()
	if s.fdroidInstalling == nil {
		s.fdroidInstalling = map[int]struct{}{}
	}
	if _, ok := s.fdroidInstalling[adbPort]; ok {
		return false
	}
	s.fdroidInstalling[adbPort] = struct{}{}
	return true
}

func (s *Service) clearFDroidInstall(adbPort int) {
	s.fdroidMu.Lock()
	delete(s.fdroidInstalling, adbPort)
	s.fdroidMu.Unlock()
}
