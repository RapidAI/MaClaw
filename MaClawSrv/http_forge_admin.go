package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/botforge"
)

const botForgeSyncBodyLimit = 1 << 20

// handleAdminUpsertForgeSecret is the privileged execution-plane sync for one
// owner-approved forge credential. The body is the only place the token
// crosses the wire. It is written as a 0600 file and is never echoed back.
func (s *HTTPServer) handleAdminUpsertForgeSecret(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminOwner(w, r) {
		return
	}
	var in botforge.SyncRequest
	dec := json.NewDecoder(io.LimitReader(r.Body, botForgeSyncBodyLimit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid forge sync body"})
		return
	}
	service := strings.TrimSpace(r.PathValue("service"))
	if !botforge.ValidService(service) || strings.TrimSpace(in.Service) != service {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "forge service mismatch"})
		return
	}
	if strings.TrimSpace(in.Token) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "forge token is empty"})
		return
	}
	p := s.adminUserPrincipal(r)
	if strings.TrimSpace(desktopForgeSecretDir) == "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "forge secret store is not configured"})
		return
	}
	if err := writeDesktopForgeSecret(p.TenantID, p.UserID, service, in); err != nil {
		writeRedactedError(w, err, s.svc.DataRoot())
		return
	}
	_ = s.recordAdminAudit(r.Context(), "admin.bot_forge_granted", "forge", service, map[string]string{
		"tenant_id": p.TenantID, "user_id": p.UserID, "remote_ip": requestClientIP(r),
	})
	writeJSON(w, http.StatusOK, map[string]any{"granted": true, "service": service})
}

// handleAdminDeleteForgeSecret revokes one owner-approved forge credential on
// the execution plane. Deletion is idempotent because a retried revoke must
// still remove any secret that survived an earlier partial failure.
func (s *HTTPServer) handleAdminDeleteForgeSecret(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminOwner(w, r) {
		return
	}
	service := strings.TrimSpace(r.PathValue("service"))
	if !botforge.ValidService(service) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid forge service"})
		return
	}
	p := s.adminUserPrincipal(r)
	if strings.TrimSpace(desktopForgeSecretDir) != "" {
		if err := deleteDesktopForgeSecret(p.TenantID, p.UserID, service); err != nil {
			writeRedactedError(w, err, s.svc.DataRoot())
			return
		}
	}
	_ = s.recordAdminAudit(r.Context(), "admin.bot_forge_revoked", "forge", service, map[string]string{
		"tenant_id": p.TenantID, "user_id": p.UserID, "remote_ip": requestClientIP(r),
	})
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}
