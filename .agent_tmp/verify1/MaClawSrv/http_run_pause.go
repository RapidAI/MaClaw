package main

import (
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

// handlePauseRun holds a running run at its next step boundary. Body is
// optional: {"reason":"...","timeout_sec":n}.
func (s *HTTPServer) handlePauseRun(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	var in struct {
		Reason     string `json:"reason"`
		TimeoutSec int64  `json:"timeout_sec"`
	}
	if r.Body != nil {
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 64<<10))
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &in); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]string{"code": "INVALID_REQUEST", "message": "invalid pause body"}})
				return
			}
		}
	}
	if in.TimeoutSec < 0 {
		in.TimeoutSec = 0
	}
	out, err := s.svc.PauseRun(r.Context(), p, r.PathValue("instanceId"), r.PathValue("runId"), in.Reason, time.Duration(in.TimeoutSec)*time.Second)
	if err != nil {
		writeRedactedError(w, err, s.svc.DataRoot())
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// handleAckDesktopScan clears the pending GUI scan popup for this instance.
// The GUI calls it after the person sends a frame, shows the bot screen, or
// cancels. It does not write a camera frame. The next run read then has no
// scan_reason, so the popup does not open again.
func (s *HTTPServer) handleAckDesktopScan(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	inst, err := s.svc.GetInstance(r.Context(), p, r.PathValue("instanceId"))
	if err != nil {
		writeRedactedError(w, err, s.svc.DataRoot())
		return
	}
	if inst == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "instance not found"})
		return
	}
	if _, err := s.svc.GetRun(r.Context(), p, inst.ID, r.PathValue("runId")); err != nil {
		writeRedactedError(w, err, s.svc.DataRoot())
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
	_, _ = takeDesktopScan(scope.TenantID, scope.UserID, scope.InstanceID)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "acked": true})
}

func (s *HTTPServer) handleResumeRun(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	out, err := s.svc.ResumeRun(r.Context(), p, r.PathValue("instanceId"), r.PathValue("runId"))
	if err != nil {
		writeRedactedError(w, err, s.svc.DataRoot())
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *HTTPServer) handleGetRunPause(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	out, err := s.svc.RunPause(r.Context(), p, r.PathValue("instanceId"), r.PathValue("runId"))
	if err != nil {
		writeRedactedError(w, err, s.svc.DataRoot())
		return
	}
	writeJSON(w, http.StatusOK, out)
}
