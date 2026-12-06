package httpapi

// The knowledge cloud relay: the person's desktop pushes its own knowledge
// updates into the MaClawSrv library its bots read. These handlers forward to
// MaClawSrv's existing user knowledge APIs under the account's provisioned
// principal (botmgmt minted bearer); the Hub stores nothing itself.

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
)

// knowledgeCloudImportBodyLimit mirrors MaClawSrv's own package body cap, so
// a package the desktop fits for MaClawSrv is never rejected by the relay in
// front of it.
const knowledgeCloudImportBodyLimit = 50 << 20

// writeKnowledgeCloudError maps the relay's errors for the desktop. Not
// provisioned is a steady state the pusher backs off from, not an outage.
func writeKnowledgeCloudError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, botmgmt.ErrOwnerNotProvisioned):
		writeError(w, http.StatusPreconditionFailed, "KNOWLEDGE_CLOUD_NOT_PROVISIONED", err.Error())
	case errors.Is(err, botmgmt.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, "INVALID_KNOWLEDGE_CLOUD_REQUEST", err.Error())
	case errors.Is(err, botmgmt.ErrSettingsUnavailable):
		writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
	default:
		writeError(w, http.StatusBadGateway, "KNOWLEDGE_CLOUD_FAILED", err.Error())
	}
}

// PostKnowledgeCloudImportPackage POST /api/v1/knowledge/cloud/import/package
//
// Forwards one maclaw.knowledge.package to MaClawSrv's async import job. The
// Idempotency-Key header is passed through so a retried push cannot admit the
// same batch twice.
func PostKnowledgeCloudImportPackage(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, knowledgeCloudImportBodyLimit))
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_KNOWLEDGE_CLOUD_REQUEST", "knowledge package is too large or unreadable")
			return
		}
		if !json.Valid(raw) {
			writeError(w, http.StatusBadRequest, "INVALID_KNOWLEDGE_CLOUD_REQUEST", "knowledge package must be JSON")
			return
		}
		out, err := svc.ImportKnowledgePackage(r.Context(), principal.TenantID, principal.UserID, r.Header.Get("Idempotency-Key"), json.RawMessage(raw))
		if err != nil {
			writeKnowledgeCloudError(w, err)
			return
		}
		writeJSON(w, http.StatusAccepted, out)
	}
}

// GetKnowledgeCloudSources GET /api/v1/knowledge/cloud/sources
//
// The owner's sanitized cloud source list, for the desktop's deletion
// reconcile.
func GetKnowledgeCloudSources(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		out, err := svc.ListKnowledgeSources(r.Context(), principal.TenantID, principal.UserID)
		if err != nil {
			writeKnowledgeCloudError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, out)
	}
}

// DeleteKnowledgeCloudSource DELETE /api/v1/knowledge/cloud/sources/{sourceId}
func DeleteKnowledgeCloudSource(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		if err := svc.DeleteKnowledgeSource(r.Context(), principal.TenantID, principal.UserID, r.PathValue("sourceId")); err != nil {
			writeKnowledgeCloudError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
	}
}

// GetKnowledgeCloudImportJob GET /api/v1/knowledge/cloud/import/jobs/{jobId}
func GetKnowledgeCloudImportJob(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		out, err := svc.KnowledgeImportJobStatus(r.Context(), principal.TenantID, principal.UserID, r.PathValue("jobId"))
		if err != nil {
			writeKnowledgeCloudError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, out)
	}
}

// GetKnowledgeCloudImportBatches GET /api/v1/knowledge/cloud/import/batches
//
// Batch items carry the per-source cloud IDs the desktop's local→cloud
// mapping is built from.
func GetKnowledgeCloudImportBatches(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		out, err := svc.KnowledgeImportBatches(r.Context(), principal.TenantID, principal.UserID, r.URL.RawQuery)
		if err != nil {
			writeKnowledgeCloudError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, out)
	}
}
