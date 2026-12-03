package desktopd

import (
	"context"
	"log"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// connectRedroidFDroid is the hook that belongs immediately after
// applyRedroidProxy inside connectRedroidADB. Install failure is logged and
// swallowed so an Android desktop still opens; the next open retries.
// A digest mismatch never installs — ensureRedroidFDroid returns before adb
// install in that case.
func (s *Service) connectRedroidFDroid(ctx context.Context, adbPort int) {
	if err := s.ensureRedroidFDroid(ctx, adbPort); err != nil {
		log.Printf("[desktopd] redroid fdroid: %s: %v", desktop.RedroidADBSerial(adbPort), err)
	}
}
