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

var previewReelStore = struct {
	mu sync.Mutex
	m  map[string]PetPreviewReel
}{m: map[string]PetPreviewReel{}}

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
	previewReelStore.m[key] = reel
	return reel
}
