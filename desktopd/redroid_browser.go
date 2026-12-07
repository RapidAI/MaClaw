package desktopd

import (
	"context"
	"log"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// connectRedroidBrowser installs the browser. The version probe uses ctx so
// a cancelled open stops quickly. Download and adb install do not: a slow
// official APK fetch must not fail the desktop open or a rotation. Install
// failure is logged and swallowed; the next open retries. A digest mismatch
// never installs.
//
// OpenSession must not call this on its own goroutine. The install starts
// after the session returns, so a slow fetch never eats the caller's open
// budget before redroid ready.
func (s *Service) connectRedroidBrowser(ctx context.Context, adbPort int) {
	if err := s.ensureRedroidBrowser(ctx, adbPort); err != nil {
		log.Printf("[desktopd] redroid browser: %s: %v", desktop.RedroidADBSerial(adbPort), err)
	}
}

// scheduleRedroidBrowser starts the browser install off the OpenSession
// critical path. The probe, download, SHA256 gate, HTTPS redirect limit, and
// adb install are unchanged; only the wait is moved past redroid ready.
// One install runs per published adb port. A second open while that install
// is in flight does not start another, and a failed install may be retried
// by the next open. The goroutine is detached from the caller's context so a
// cancelled open does not abort a download that already passed the probe.
func (s *Service) scheduleRedroidBrowser(adbPort int) {
	if s == nil || adbPort <= 0 {
		return
	}
	// Mark before the goroutine so a second open on this stack cannot start
	// another download. The hook, when set, runs in that goroutine too: a
	// test double must not put the install back on the OpenSession stack.
	if !s.markBrowserInstall(adbPort) {
		return
	}
	go func() {
		defer s.clearBrowserInstall(adbPort)
		if s.browserHook != nil {
			s.browserHook(adbPort)
			return
		}
		s.connectRedroidBrowser(context.Background(), adbPort)
	}()
}

func (s *Service) markBrowserInstall(adbPort int) bool {
	s.browserMu.Lock()
	defer s.browserMu.Unlock()
	if s.browserInstalling == nil {
		s.browserInstalling = map[int]struct{}{}
	}
	if _, ok := s.browserInstalling[adbPort]; ok {
		return false
	}
	s.browserInstalling[adbPort] = struct{}{}
	return true
}

func (s *Service) clearBrowserInstall(adbPort int) {
	s.browserMu.Lock()
	delete(s.browserInstalling, adbPort)
	s.browserMu.Unlock()
}
