package guiapp

import (
	"encoding/base64"
	"sync"

	"github.com/RapidAI/CodeClaw/guiapp/petpack"
)

// PetPreviewReel is the settings-stage film of a pack's own performance.
// Frames are data URLs. An empty list means the pack has no live rig, and
// the stage keeps its still.
type PetPreviewReel struct {
	FrameMS int      `json:"frame_ms"`
	Frames  []string `json:"frames"`
}

// previewReelStoreMaxEntries bounds the rendered preview films. Each reel
// carries base64 PNG data URLs, so a long-lived process that previews many
// packs/states would otherwise keep every rendered film in memory. A miss only
// costs one re-render.
const previewReelStoreMaxEntries = 8

var previewReelStore = struct {
	mu    sync.Mutex
	m     map[string]PetPreviewReel
	order []string
}{m: map[string]PetPreviewReel{}}

// storePreviewReelLocked caches one reel and evicts the oldest entries past
// the cap. The caller holds previewReelStore.mu.
func storePreviewReelLocked(key string, reel PetPreviewReel) {
	if _, exists := previewReelStore.m[key]; exists {
		previewReelStore.m[key] = reel
		return
	}
	previewReelStore.m[key] = reel
	previewReelStore.order = append(previewReelStore.order, key)
	for len(previewReelStore.m) > previewReelStoreMaxEntries && len(previewReelStore.order) > 0 {
		oldest := previewReelStore.order[0]
		previewReelStore.order = previewReelStore.order[1:]
		if _, ok := previewReelStore.m[oldest]; !ok {
			continue
		}
		delete(previewReelStore.m, oldest)
	}
}

// GetPetPackPreviewReel renders the selected pack's performance once and
// reuses it. Idle plays her authored actions (walk, run, jump, bend, sing,
// and the rest of the idle pool). Other states play that state's own clips.
func (a *App) GetPetPackPreviewReel(packID, state, variant string) PetPreviewReel {
	reg := petpack.EnsureGlobal()
	if reg == nil {
		return PetPreviewReel{}
	}
	key := packID + "\n" + variant + "\n" + state
	previewReelStore.mu.Lock()
	defer previewReelStore.mu.Unlock()
	if hit, ok := previewReelStore.m[key]; ok {
		return hit
	}
	pngs, frameMS := reg.RenderPreviewReel(packID, variant, state)
	reel := PetPreviewReel{FrameMS: frameMS}
	if frameMS > 0 && len(pngs) > 1 {
		reel.Frames = make([]string, 0, len(pngs))
		for _, png := range pngs {
			if len(png) == 0 {
				continue
			}
			reel.Frames = append(reel.Frames, "data:image/png;base64,"+base64.StdEncoding.EncodeToString(png))
		}
	}
	if len(reel.Frames) < 2 {
		reel = PetPreviewReel{}
	}
	storePreviewReelLocked(key, reel)
	return reel
}
