package desktopd

import (
	"context"
	"log"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// connectRedroidFDroid is the hook that belongs immediately after
// applyRedroidProxy inside connectRedroidADB. The version probe uses ctx so
// a cancelled open stops quickly. Download and adb install do not: the
// caller passes the 3-minute boot deadline, and a slow official APK fetch
// must not fail the desktop open or a rotation that shares that deadline.
// Install failure is logged and swallowed; the next open retries.
// A digest mismatch never installs — ensureRedroidFDroid returns before adb
// install in that case.
func (s *Service) connectRedroidFDroid(ctx context.Context, adbPort int) {
	if err := s.ensureRedroidFDroid(ctx, adbPort); err != nil {
		log.Printf("[desktopd] redroid fdroid: %s: %v", desktop.RedroidADBSerial(adbPort), err)
	}
}
