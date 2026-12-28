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
	"strings"

	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
	"github.com/RapidAI/CodeClaw/hub/internal/upstream"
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
			writeKnowledgeImportError(w, err)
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

// knowledgeCloudUploadBodyLimit is one document (MaClawSrv's 50MB cap) plus
// multipart framing. A directory is uploaded in batches that stay under this.
const knowledgeCloudUploadBodyLimit = 52 << 20

// knowledgeCloudTextBodyLimit matches MaClawSrv's JSON body cap. A larger
// note would be refused after the relay had already accepted it.
const knowledgeCloudTextBodyLimit = 1 << 20

func writeKnowledgeImportError(w http.ResponseWriter, err error) {
	var statusErr *upstream.StatusError
	if errors.As(err, &statusErr) && statusErr.Status >= 400 && statusErr.Status < 500 {
		writeError(w, statusErr.Status, "INVALID_KNOWLEDGE_CLOUD_REQUEST", statusErr.Error())
		return
	}
	writeKnowledgeCloudError(w, err)
}

func knowledgeCloudPrincipal(w http.ResponseWriter, r *http.Request, identity botAuthenticator, svc *botmgmt.Service) (tenantID, userID string, ok bool) {
	principal, ok := botMachine(w, r, identity)
	if !ok || svc == nil {
		if ok {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
		}
		return "", "", false
	}
	return principal.TenantID, principal.UserID, true
}

// PostKnowledgeCloudImportText POST /api/v1/knowledge/cloud/import/text
//
// Saves one note into the account's shared library. Images that belong with
// the note are a separate image upload; this body is text only.
func PostKnowledgeCloudImportText(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tenantID, userID, ok := knowledgeCloudPrincipal(w, r, identity, svc)
		if !ok {
			return
		}
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, knowledgeCloudTextBodyLimit))
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_KNOWLEDGE_CLOUD_REQUEST", "text is too large or unreadable")
			return
		}
		var req struct {
			Text      string `json:"text"`
			Title     string `json:"title"`
			TopicHint string `json:"topic_hint"`
			Labels    string `json:"labels"`
			Kind      string `json:"kind"`
		}
		if err := json.Unmarshal(raw, &req); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_KNOWLEDGE_CLOUD_REQUEST", "text import must be JSON")
			return
		}
		if strings.TrimSpace(req.Text) == "" {
			writeError(w, http.StatusBadRequest, "INVALID_KNOWLEDGE_CLOUD_REQUEST", "text is required")
			return
		}
		if strings.TrimSpace(req.Labels) == "" {
			req.Labels = "mbot"
		}
		body, err := json.Marshal(req)
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_KNOWLEDGE_CLOUD_REQUEST", "text import must be JSON")
			return
		}
		var out map[string]any
		if err := svc.ImportKnowledgeRelay(r.Context(), tenantID, userID, r.Header.Get("Idempotency-Key"), http.MethodPost, "/api/v1/knowledge/import/text", "application/json", body, &out); err != nil {
			writeKnowledgeImportError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, out)
	}
}

// PostKnowledgeCloudImportFile POST /api/v1/knowledge/cloud/import/file
//
// Forwards a multipart document upload. The desktop reads the files; a remote
// MaClawSrv cannot see the person's folder, so this is also how a whole
// directory arrives (as batches, or as a zip the server already extracts).
func PostKnowledgeCloudImportFile(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return knowledgeCloudUpload(svc, identity, "/api/v1/knowledge/import/file", http.StatusAccepted)
}

// PostKnowledgeCloudImportImage POST /api/v1/knowledge/cloud/import/image
//
// Forwards one image. MaClawSrv indexes it (including OCR) into the same
// per-user library the document and text imports use.
func PostKnowledgeCloudImportImage(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return knowledgeCloudUpload(svc, identity, "/api/v1/knowledge/import/image", http.StatusOK)
}

func knowledgeCloudUpload(svc *botmgmt.Service, identity botAuthenticator, srvPath string, okStatus int) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tenantID, userID, ok := knowledgeCloudPrincipal(w, r, identity, svc)
		if !ok {
			return
		}
		contentType := r.Header.Get("Content-Type")
		if !strings.HasPrefix(strings.ToLower(contentType), "multipart/form-data") {
			writeError(w, http.StatusBadRequest, "INVALID_KNOWLEDGE_CLOUD_REQUEST", "upload must be multipart")
			return
		}
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, knowledgeCloudUploadBodyLimit))
		if err != nil || len(raw) == 0 {
			writeError(w, http.StatusBadRequest, "INVALID_KNOWLEDGE_CLOUD_REQUEST", "upload is empty or too large")
			return
		}
		var out map[string]any
		if err := svc.ImportKnowledgeRelay(r.Context(), tenantID, userID, r.Header.Get("Idempotency-Key"), http.MethodPost, srvPath, contentType, raw, &out); err != nil {
			writeKnowledgeImportError(w, err)
			return
		}
		writeJSON(w, okStatus, out)
	}
}

// PostKnowledgeCloudSearch POST /api/v1/knowledge/cloud/search
func PostKnowledgeCloudSearch(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tenantID, userID, ok := knowledgeCloudPrincipal(w, r, identity, svc)
		if !ok {
			return
		}
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		if err != nil || !json.Valid(raw) {
			writeError(w, http.StatusBadRequest, "INVALID_KNOWLEDGE_CLOUD_REQUEST", "search payload must be JSON")
			return
		}
		out, err := svc.SearchKnowledgeCloud(r.Context(), tenantID, userID, json.RawMessage(raw))
		if err != nil {
			writeKnowledgeCloudError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, out)
	}
}

// GetKnowledgeCloudStats GET /api/v1/knowledge/cloud/stats
func GetKnowledgeCloudStats(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tenantID, userID, ok := knowledgeCloudPrincipal(w, r, identity, svc)
		if !ok {
			return
		}
		out, err := svc.KnowledgeCloudStats(r.Context(), tenantID, userID)
		if err != nil {
			writeKnowledgeCloudError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, out)
	}
}

// GetKnowledgeCloudSource GET /api/v1/knowledge/cloud/sources/{sourceId}
func GetKnowledgeCloudSource(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tenantID, userID, ok := knowledgeCloudPrincipal(w, r, identity, svc)
		if !ok {
			return
		}
		out, err := svc.GetKnowledgeSource(r.Context(), tenantID, userID, r.PathValue("sourceId"))
		if err != nil {
			writeKnowledgeCloudError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, out)
	}
}

// PatchKnowledgeCloudSource PATCH /api/v1/knowledge/cloud/sources/{sourceId}
func PatchKnowledgeCloudSource(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tenantID, userID, ok := knowledgeCloudPrincipal(w, r, identity, svc)
		if !ok {
			return
		}
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		if err != nil || !json.Valid(raw) {
			writeError(w, http.StatusBadRequest, "INVALID_KNOWLEDGE_CLOUD_REQUEST", "update payload must be JSON")
			return
		}
		out, err := svc.UpdateKnowledgeSource(r.Context(), tenantID, userID, r.PathValue("sourceId"), json.RawMessage(raw))
		if err != nil {
			writeKnowledgeCloudError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, out)
	}
}

// PostKnowledgeCloudSourceEnabled POST /api/v1/knowledge/cloud/sources/{sourceId}/enable|disable
func PostKnowledgeCloudSourceEnabled(svc *botmgmt.Service, identity botAuthenticator, enabled bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tenantID, userID, ok := knowledgeCloudPrincipal(w, r, identity, svc)
		if !ok {
			return
		}
		out, err := svc.SetKnowledgeSourceEnabled(r.Context(), tenantID, userID, r.PathValue("sourceId"), enabled)
		if err != nil {
			writeKnowledgeCloudError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, out)
	}
}
