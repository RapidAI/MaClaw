package botmgmt

import (
	"context"
	"strings"
	"time"
)

// ProxyProjectNotes forwards a project-notes or projects API call from Hub to
// the MaClawSrv node hosting the user's MBot(s), authenticated as the owner.
func (s *Service) ProxyProjectNotes(ctx context.Context, tenantID, userID, botID, method, pathAndQuery string, body any) (map[string]any, error) {
	if s == nil {
		return nil, ErrSettingsUnavailable
	}
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		return nil, err
	}
	nodeID := ""
	botID = strings.TrimSpace(botID)
	if botID != "" {
		if idx := indexOf(rec.Bots, botID); idx >= 0 && rec.Bots[idx].OwnerUserID == userID {
			nodeID = rec.Bots[idx].NodeID
		}
	}
	if nodeID == "" {
		for _, b := range rec.Bots {
			if b.OwnerUserID == userID && strings.TrimSpace(b.InstanceID) != "" {
				nodeID = b.NodeID
				break
			}
		}
	}
	callCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	fresh, token, err := s.ownerTokenOn(callCtx, tenantID, userID, nodeID)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := s.authAsOwner(callCtx, tenantID, userID, &fresh, &token, method, pathAndQuery, body, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = map[string]any{}
	}
	return out, nil
}
