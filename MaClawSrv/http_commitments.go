package main

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

func commitmentErrorStatus(err error) int {
	if errors.Is(err, agentservice.ErrCommitmentNotFound) || errors.Is(err, agentservice.ErrRunNotFound) {
		return http.StatusNotFound
	}
	if errors.Is(err, agentservice.ErrRunNotRunning) || errors.Is(err, agentservice.ErrCommitmentClosed) {
		return http.StatusConflict
	}
	return http.StatusInternalServerError
}

func (s *HTTPServer) handleListCommitments(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	limit := 100
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 1 || v > 500 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid limit"})
			return
		}
		limit = v
	}
	items, err := s.svc.ListCommitmentProjectionsForPrincipal(r.Context(), p, limit)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return
	}
	if r.URL.Query().Get("open") == "1" || r.URL.Query().Get("open") == "true" {
		openItems := make([]agentservice.CommitmentProjection, 0, len(items))
		for _, item := range items {
			if item.Status != agentservice.CommitmentStatusCompleted && item.Status != agentservice.CommitmentStatusClosed {
				openItems = append(openItems, item)
			}
		}
		items = openItems
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "limit": limit})
}

func (s *HTTPServer) handleGetCommitment(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	item, err := s.svc.GetCommitmentProjection(r.Context(), p, strings.TrimSpace(r.PathValue("commitmentId")))
	if err != nil {
		writeJSON(w, commitmentErrorStatus(err), map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (s *HTTPServer) handleGetCommitmentCheckpoint(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	checkpoint, err := s.svc.GetCommitmentCheckpoint(r.Context(), p, strings.TrimSpace(r.PathValue("commitmentId")))
	if err != nil {
		writeJSON(w, commitmentErrorStatus(err), map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return
	}
	writeJSON(w, http.StatusOK, checkpoint)
}

type userCommitmentCommandRequest struct {
	Reason     string `json:"reason"`
	Priority   int    `json:"priority"`
	MessageID  string `json:"message_id"`
	Answer     string `json:"answer"`
	TimeoutSec int64  `json:"timeout_sec"`
}

func (s *HTTPServer) handleListCommitmentEvents(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	limit := 200
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 1000 {
			limit = n
		}
	}
	items, err := s.svc.ListCommitmentEvents(r.Context(), p, strings.TrimSpace(r.PathValue("commitmentId")), limit)
	if err != nil {
		writeJSON(w, commitmentErrorStatus(err), map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "limit": limit})
}

func (s *HTTPServer) handleCancelCommitment(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	var in userCommitmentCommandRequest
	if !decodeOptionalJSON(w, r, &in) {
		return
	}
	commitmentID := strings.TrimSpace(r.PathValue("commitmentId"))
	if err := s.svc.CancelCommitment(r.Context(), p, commitmentID, in.Reason); err != nil {
		writeJSON(w, commitmentErrorStatus(err), map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "commitment_id": commitmentID})
}

func (s *HTTPServer) handleCompleteCommitment(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	var in userCommitmentCommandRequest
	if !decodeOptionalJSON(w, r, &in) {
		return
	}
	commitmentID := strings.TrimSpace(r.PathValue("commitmentId"))
	if err := s.svc.CompleteCommitment(r.Context(), p, commitmentID, in.Reason); err != nil {
		writeJSON(w, commitmentErrorStatus(err), map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "commitment_id": commitmentID})
}

func (s *HTTPServer) handleReprioritizeCommitment(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	var in userCommitmentCommandRequest
	if !decodeJSON(w, r, &in) {
		return
	}
	commitmentID := strings.TrimSpace(r.PathValue("commitmentId"))
	if in.Priority < -100 || in.Priority > 100 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "priority must be between -100 and 100"})
		return
	}
	if err := s.svc.ReprioritizeCommitment(r.Context(), p, commitmentID, in.Priority); err != nil {
		writeJSON(w, commitmentErrorStatus(err), map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "commitment_id": commitmentID, "priority": in.Priority})
}

func (s *HTTPServer) handlePauseCommitment(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	var in userCommitmentCommandRequest
	if !decodeOptionalJSON(w, r, &in) {
		return
	}
	out, err := s.svc.PauseCommitment(r.Context(), p, strings.TrimSpace(r.PathValue("commitmentId")), in.Reason, time.Duration(in.TimeoutSec)*time.Second)
	if err != nil {
		writeJSON(w, commitmentErrorStatus(err), map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *HTTPServer) handleResumeCommitment(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	out, err := s.svc.ResumeCommitment(r.Context(), p, strings.TrimSpace(r.PathValue("commitmentId")))
	if err != nil {
		writeJSON(w, commitmentErrorStatus(err), map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *HTTPServer) handleAnswerCommitment(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	var in userCommitmentCommandRequest
	if !decodeJSON(w, r, &in) {
		return
	}
	commitmentID := strings.TrimSpace(r.PathValue("commitmentId"))
	if err := s.svc.AnswerCommitmentQuestion(r.Context(), p, commitmentID, in.MessageID, in.Answer); err != nil {
		writeJSON(w, commitmentErrorStatus(err), map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "commitment_id": commitmentID})
}
