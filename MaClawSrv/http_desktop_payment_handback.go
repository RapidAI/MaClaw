package main

import (
	"net/http"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

// handleDesktopPaymentHandBack is the hub-facing single-flight gate for a
// payment hand-back continuation. The episode's awaiting_user → verifying
// transition is claimed before the continuation is posted; duplicate fan-in
// paths then lose atomically instead of each spawning a verifier.
func (s *HTTPServer) handleDesktopPaymentHandBack(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	var in struct {
		Claim   string `json:"claim"`
		Release bool   `json:"release"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	in.Claim = strings.TrimSpace(in.Claim)
	if in.Claim == "" || len(in.Claim) > 200 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "claim is required"})
		return
	}
	inst, err := s.svc.GetInstance(r.Context(), p, r.PathValue("instanceId"))
	if err != nil {
		writeRedactedError(w, err, s.svc.DataRoot())
		return
	}
	if inst == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "instance not found"})
		return
	}
	scope, _, err := desktopScopeForTurn(agentruntime.TurnRequest{
		Scope: agentruntime.Scope{TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID},
		Input: agentservice.ExecuteRequest{Instance: *inst},
	})
	if err != nil {
		writeRedactedError(w, err, s.svc.DataRoot())
		return
	}
	claimed, episodeExists := false, false
	released := false
	if in.Release {
		released = desktopReleasePaymentHandBackClaim(scope, in.Claim)
	} else {
		claimed, episodeExists = desktopClaimPaymentHandBack(scope, in.Claim)
	}
	episode, exists := desktopPaymentEpisodeFor(scope)
	if in.Release {
		episodeExists = exists
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"episode":  episodeExists,
		"claimed":  claimed,
		"released": released,
		"state":    episode.State,
	})
}
