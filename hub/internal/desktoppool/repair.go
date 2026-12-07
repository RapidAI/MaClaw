package desktoppool

import (
	"context"
	"net/http"
	"strings"
	"time"
)

// desktopRepairTimeout bounds one repair call. The service answers as soon
// as the work is under way, so the budget only covers the trip there.
const desktopRepairTimeout = 60 * time.Second

// Repair asks a desktop service to fix one thing: rebuild a desktop image
// that is missing, or mount the host binderfs the Android containers need.
//
// The service answers with what it did. The call travels the same way the
// picture does, so a service behind a node tunnel is repaired through that
// tunnel.
func (p *Pool) Repair(ctx context.Context, tenantID, serverID, target, image string) (map[string]any, error) {
	if p == nil {
		return nil, ErrSettingsUnavailable
	}
	target = strings.TrimSpace(target)
	if target != "image" && target != "binder" {
		return nil, ErrInvalidInput
	}
	p.mu.Lock()
	rec, err := p.load(ctx, tenantID)
	p.mu.Unlock()
	if err != nil {
		return nil, err
	}
	server, err := serverByID(rec.Servers, strings.TrimSpace(serverID))
	if err != nil {
		return nil, err
	}
	server, err = p.stamp(tenantID, server, nil)
	if err != nil {
		return nil, err
	}
	body := map[string]any{"target": target}
	if image = strings.TrimSpace(image); image != "" {
		body["image"] = image
	}
	var out map[string]any
	callCtx, cancel := context.WithTimeout(ctx, desktopRepairTimeout)
	defer cancel()
	if err := p.call(callCtx, server, http.MethodPost, "/v1/repair", body, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = map[string]any{"ok": true, "target": target}
	}
	return out, nil
}
