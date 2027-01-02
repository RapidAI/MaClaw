package desktopd

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// Repair starts one maintenance action on this desktop service: it
// rebuilds a desktop image that is missing, or mounts the host binderfs the
// Android containers need. It never removes an image that is there and
// never touches a running container.
//
// An image repair returns as soon as the pull is under way: pulling a
// desktop image takes minutes, and the caller should not hold a request
// open for it. The capability report shows the progress, so the operator
// refreshes it to see the image arrive.
func (s *Service) Repair(ctx context.Context, target, image string) (map[string]any, error) {
	if s == nil {
		return nil, fmt.Errorf("%w: desktop service is unavailable", ErrInvalid)
	}
	switch strings.TrimSpace(target) {
	case "image":
		name := strings.TrimSpace(image)
		if name == "" {
			name = desktop.RedroidImage
		}
		if name != DefaultImage && name != desktop.RedroidImage && name != desktop.WindowsImage && name != desktop.MacOSImage {
			return nil, fmt.Errorf("%w: only the desktop images can be repaired", ErrInvalid)
		}
		if s.imagePresent(ctx, name) {
			return map[string]any{"ok": true, "target": "image", "image": name, "present": true, "state": "present"}, nil
		}
		if source, ok := s.imageSource(name); ok {
			call := s.startImagePull(name, source)
			s.pulls.mu.Lock()
			st := call.status
			s.pulls.mu.Unlock()
			return map[string]any{
				"ok":      true,
				"target":  "image",
				"image":   name,
				"started": st.State == "pulling",
				"state":   st.State,
				"message": st.Message,
			}, nil
		}
		go s.installImageInBackground(name)
		return map[string]any{"ok": true, "target": "image", "image": name, "started": true, "state": "pulling"}, nil
	case "binder":
		path, err := s.ensureBinderFS(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "target": "binder", "path": path}, nil
	default:
		return nil, fmt.Errorf("%w: target must be image or binder", ErrInvalid)
	}
}

// installImageInBackground pulls or builds a missing desktop image. The
// request that asked for the repair is already gone, so the work gets its
// own deadline.
func (s *Service) installImageInBackground(image string) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Minute)
	defer cancel()
	if err := s.installImage(ctx, image); err != nil {
		log.Printf("[desktopd] image repair failed image=%s err=%v", image, err)
		return
	}
	log.Printf("[desktopd] image repair finished image=%s", image)
}
