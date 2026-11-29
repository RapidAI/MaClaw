package main

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

func (s *HTTPServer) handleAdminCommitmentMetrics(w http.ResponseWriter, r *http.Request) {
	metrics, err := s.svc.CommitmentMetricsSnapshot(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return
	}
	writeJSON(w, http.StatusOK, metrics)
}

func (s *HTTPServer) handleAdminCommitments(w http.ResponseWriter, r *http.Request) {
	limit := 100
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 1 || v > 500 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid limit"})
			return
		}
		limit = v
	}
	items, err := s.svc.ListCommitmentProjections(r.Context(), limit)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "limit": limit})
}

type adminCommitmentCommandRequest struct {
	Reason   string `json:"reason"`
	Priority int    `json:"priority"`
}

func (s *HTTPServer) handleAdminCancelCommitment(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminOwner(w, r) {
		return
	}
	commitmentID := strings.TrimSpace(r.PathValue("commitmentId"))
	if commitmentID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "commitment id is required"})
		return
	}
	var in adminCommitmentCommandRequest
	if !decodeJSON(w, r, &in) {
		return
	}
	if err := s.svc.ControlPlaneCancelCommitment(r.Context(), commitmentID, "admin", in.Reason); err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, agentservice.ErrCommitmentNotFound) {
			status = http.StatusNotFound
		}
		writeJSON(w, status, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "commitment_id": commitmentID})
}

func (s *HTTPServer) handleAdminReprioritizeCommitment(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminOwner(w, r) {
		return
	}
	commitmentID := strings.TrimSpace(r.PathValue("commitmentId"))
	if commitmentID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "commitment id is required"})
		return
	}
	var in adminCommitmentCommandRequest
	if !decodeJSON(w, r, &in) {
		return
	}
	if in.Priority < -100 || in.Priority > 100 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "priority must be between -100 and 100"})
		return
	}
	if err := s.svc.ControlPlaneReprioritizeCommitment(r.Context(), commitmentID, in.Priority, "admin"); err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, agentservice.ErrCommitmentNotFound) {
			status = http.StatusNotFound
		}
		writeJSON(w, status, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "commitment_id": commitmentID, "priority": in.Priority})
}
