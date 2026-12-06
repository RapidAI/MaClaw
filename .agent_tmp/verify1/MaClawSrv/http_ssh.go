package main

import (
	"errors"
	"net/http"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

// writeSSHCommandError keeps the not-found/operational-failure distinction
// the executor makes: 404 for a target this principal does not have, 500 for
// a kill/close that reached the resource but failed (MaClawSrv is the origin
// here, not a gateway). Hub reads the upstream detail out of either one, so
// the owner sees the real reason.
func writeSSHCommandError(w http.ResponseWriter, err error) {
	if errors.Is(err, agentservice.ErrSSHResourceNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
}

// SetCoreAgentExecutor wires the process executor after transport construction.
// The management handlers keep the concrete executor out of the agentservice
// transport-neutral surface while still sharing its per-principal SSH managers.
func (s *HTTPServer) SetCoreAgentExecutor(executor *agentservice.CoreAgentExecutor) {
	if s != nil {
		s.coreExecutor = executor
	}
}

func (s *HTTPServer) sshExecutor(w http.ResponseWriter) *agentservice.CoreAgentExecutor {
	if s == nil || s.coreExecutor == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "ssh management is unavailable on this host"})
		return nil
	}
	return s.coreExecutor
}

// handleGetSSHState returns only the authenticated principal's SSH resources.
// MaClawSrv's executor shards SSH managers by tenant:user, so the per-instance
// bot path in Hub can safely proxy this endpoint with the owner's identity.
func (s *HTTPServer) handleGetSSHState(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	executor := s.sshExecutor(w)
	if executor == nil {
		return
	}
	writeJSON(w, http.StatusOK, executor.SSHStateForUser(p.TenantID, p.UserID))
}

func (s *HTTPServer) handleCloseSSHSession(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	executor := s.sshExecutor(w)
	if executor == nil {
		return
	}
	sessionID := strings.TrimSpace(r.PathValue("sessionId"))
	if err := executor.CloseSSHSessionForUser(p.TenantID, p.UserID, sessionID); err != nil {
		writeSSHCommandError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "session_id": sessionID})
}

func (s *HTTPServer) handleKillSSHBackgroundTask(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	executor := s.sshExecutor(w)
	if executor == nil {
		return
	}
	taskID := strings.TrimSpace(r.PathValue("taskId"))
	if err := executor.KillSSHBackgroundTaskForUser(p.TenantID, p.UserID, taskID); err != nil {
		writeSSHCommandError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "task_id": taskID})
}
