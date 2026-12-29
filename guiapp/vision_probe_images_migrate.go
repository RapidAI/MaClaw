package guiapp

import (
	"log"

	"github.com/RapidAI/CodeClaw/corelib"
)

// migrateVisionProbeImagesOnce drops negative vision-probe verdicts recorded
// before request building kept media blocks. A probe whose image was stripped
// locally could only answer "no image" or be refused, so those negatives are
// not capability evidence; the model becomes unknown and the normal image
// probe re-tests it on first use. Safe to call multiple times.
func (a *App) migrateVisionProbeImagesOnce() {
	if a == nil {
		return
	}
	if cfg := a.PeekConfig(); cfg != nil && cfg.VisionProbeImagesMigrated {
		return
	}
	changed, err := a.PatchConfigIfChanged(func(cfg *corelib.AppConfig) bool {
		return corelib.ApplyVisionProbeImagesMigration(cfg)
	})
	if err != nil {
		log.Printf("[migrate] vision probe images: %v", err)
		return
	}
	if changed {
		log.Printf("[migrate] vision probe negatives reset for existing install (one-time media-preserving migration)")
	}
}
