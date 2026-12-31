package desktopd

import (
	"context"

	"github.com/RapidAI/CodeClaw/corelib/mrdp"
)

// RevokeMRDPSession performs real-time permission revocation across both the
// authoritative SQLite lease table and any live WebRTC PeerConnection.
func (s *Service) RevokeMRDPSession(ctx context.Context, tenantID, userID, botKey, sessionID, actorID string) (mrdp.LeaseRecord, error) {
	if s != nil && s.MRDPWebRTC != nil && sessionID != "" {
		s.MRDPWebRTC.CloseSession(sessionID)
	}
	coord := s.mrdpLeaseCoordinator()
	rec, err := coord.Release(ctx, tenantID, userID, botKey, mrdp.RoleHuman, actorID, "revoked")
	if err == nil {
		s.notifyMRDPLeaseSync(ctx, rec)
	}
	return rec, err
}
