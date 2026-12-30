package hubbus

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"

	cb "github.com/RapidAI/CodeClaw/corelib/hubbus"
)

// RegisterAdminRoutes mounts HubCenter admin routes for bus policy/kill-switch management and audit logs.
func RegisterAdminRoutes(mux *http.ServeMux, svc *Service, requireAdmin func(http.HandlerFunc) http.HandlerFunc) {
	if mux == nil || svc == nil {
		return
	}
	wrap := func(h http.HandlerFunc) http.HandlerFunc {
		if requireAdmin != nil {
			return requireAdmin(h)
		}
		return h
	}
	mux.HandleFunc("GET /api/admin/hub-bus/policies", wrap(svc.handleAdminListPolicies))
	mux.HandleFunc("POST /api/admin/hub-bus/policies", wrap(svc.handleAdminUpsertPolicy))
	mux.HandleFunc("GET /api/admin/hub-bus/audit", wrap(svc.handleAdminListAudit))
	mux.HandleFunc("GET /api/admin/hub-bus/metrics", wrap(svc.handleAdminMetrics))
}

func (s *Service) handleAdminMetrics(w http.ResponseWriter, _ *http.Request) {
	writeBusJSON(w, http.StatusOK, s.Metrics())
}

func (s *Service) handleAdminListPolicies(w http.ResponseWriter, r *http.Request) {
	rules, err := s.store.ListPolicies(r.Context())
	if err != nil {
		writeBusJSON(w, http.StatusInternalServerError, map[string]any{"code": "INTERNAL", "message": err.Error()})
		return
	}
	writeBusJSON(w, http.StatusOK, map[string]any{"policies": rules, "policy_version": s.policy.Snapshot().PolicyVersion})
}

func (s *Service) handleAdminUpsertPolicy(w http.ResponseWriter, r *http.Request) {
	var rule cb.PolicyRule
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&rule); err != nil {
		writeBusJSON(w, http.StatusBadRequest, map[string]any{"code": cb.ErrCodeInvalidInput, "message": err.Error()})
		return
	}
	if err := s.UpsertPolicy(r.Context(), rule); err != nil {
		code := cb.ErrorCodeOf(err)
		if code == "" {
			code = "INTERNAL"
		}
		writeBusJSON(w, cb.HTTPStatusForCode(code), map[string]any{"code": code, "message": err.Error()})
		return
	}
	writeBusJSON(w, http.StatusOK, map[string]any{"ok": true, "policy_version": s.policy.Snapshot().PolicyVersion})
}

func (s *Service) handleAdminListAudit(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	entries, err := s.store.ListAudit(r.Context(), limit)
	if err != nil {
		writeBusJSON(w, http.StatusInternalServerError, map[string]any{"code": "INTERNAL", "message": err.Error()})
		return
	}
	writeBusJSON(w, http.StatusOK, map[string]any{"entries": entries})
}
