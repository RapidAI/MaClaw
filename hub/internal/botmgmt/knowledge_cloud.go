package botmgmt

// The cloud knowledge library lives in MaClawSrv (knowledgeMgr.AgentStore(),
// the "cloud" half of local_knowledge_search). The person's desktop pushes
// its own knowledge updates into it through this proxy: the Hub resolves the
// account's provisioned principal, mints that user's bearer, and forwards to
// the existing MaClawSrv user knowledge APIs. The Hub never stores knowledge
// itself — the package streams through.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// ErrOwnerNotProvisioned says this Hub account has no provisioned MaClawSrv
// principal yet, so there is no cloud knowledge library to sync into. The GUI
// treats it as a steady state (retry on the next reconcile), not a failure to
// escalate.
var ErrOwnerNotProvisioned = errors.New("cloud knowledge library is not provisioned yet; sign in and let the account finish provisioning")

// knowledgeCloudBearer resolves the account record and mints the owner
// principal's bearer. The owner credential is the same one capabilities
// pushes ride on; it answers for exactly that user, so MaClawSrv scopes
// every knowledge write and read to the account's own library.
func (s *Service) knowledgeCloudBearer(ctx context.Context, tenantID, hubUserID string) (record, string, error) {
	if s == nil || s.System == nil {
		return record{}, "", ErrSettingsUnavailable
	}
	hubUserID = strings.TrimSpace(hubUserID)
	if hubUserID == "" {
		return record{}, "", fmt.Errorf("%w: hub user id is required", ErrInvalidInput)
	}
	s.mu.Lock()
	rec, err := s.load(ctx, tenantID)
	s.mu.Unlock()
	if err != nil {
		return record{}, "", err
	}
	principal := findPrincipal(rec.Principals, hubUserID)
	if principal == nil || strings.TrimSpace(principal.UserID) == "" || strings.TrimSpace(principal.TenantID) == "" {
		return record{}, "", ErrOwnerNotProvisioned
	}
	bearer, _, err := s.exchangeToken(ctx, rec, principal.APIKey, principal.APISecret, principal.UserID)
	if err != nil {
		return record{}, "", err
	}
	return rec, bearer, nil
}

// ImportKnowledgePackage forwards one maclaw.knowledge.package JSON body to
// MaClawSrv's async import job. idempotencyKey, when non-empty, rides the
// Idempotency-Key header so a retried push cannot admit the batch twice.
// The reply is the 202 job payload (job_id, idempotent_replay, ...).
func (s *Service) ImportKnowledgePackage(ctx context.Context, tenantID, hubUserID, idempotencyKey string, pkg json.RawMessage) (map[string]any, error) {
	rec, bearer, err := s.knowledgeCloudBearer(ctx, tenantID, hubUserID)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	ctx = withKnowledgeIdempotencyKey(ctx, idempotencyKey)
	if err := s.call(ctx, rec, bearer, "", http.MethodPost, "/api/v1/knowledge/import/package", pkg, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ListKnowledgeSources relays the owner's cloud source list (sanitized by
// MaClawSrv: IDs, machine attribution, hashes, timestamps survive; content
// does not travel). The desktop reconciles deletions against it.
func (s *Service) ListKnowledgeSources(ctx context.Context, tenantID, hubUserID string) (map[string]any, error) {
	rec, bearer, err := s.knowledgeCloudBearer(ctx, tenantID, hubUserID)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := s.call(ctx, rec, bearer, "", http.MethodGet, "/api/v1/knowledge/sources", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// DeleteKnowledgeSource removes one cloud source. A source that is already
// gone (deleted on the server, or restored from an older backup) reads as
// success: the desktop's reconcile only wants the row not to exist
// afterwards, and treating the missing row as an error would retry forever.
func (s *Service) DeleteKnowledgeSource(ctx context.Context, tenantID, hubUserID, sourceID string) error {
	sourceID = strings.TrimSpace(sourceID)
	if sourceID == "" {
		return fmt.Errorf("%w: source id is required", ErrInvalidInput)
	}
	rec, bearer, err := s.knowledgeCloudBearer(ctx, tenantID, hubUserID)
	if err != nil {
		return err
	}
	path := "/api/v1/knowledge/sources/" + url.PathEscape(sourceID)
	if err := s.call(ctx, rec, bearer, "", http.MethodDelete, path, nil, nil); err != nil && !errors.Is(err, ErrSrvNotFound) {
		return err
	}
	return nil
}

// KnowledgeImportJobStatus relays one import job poll. The desktop waits on
// this before it advances its local→cloud mapping.
func (s *Service) KnowledgeImportJobStatus(ctx context.Context, tenantID, hubUserID, jobID string) (map[string]any, error) {
	jobID = strings.TrimSpace(jobID)
	if jobID == "" {
		return nil, fmt.Errorf("%w: job id is required", ErrInvalidInput)
	}
	rec, bearer, err := s.knowledgeCloudBearer(ctx, tenantID, hubUserID)
	if err != nil {
		return nil, err
	}
	path := "/api/v1/knowledge/import/jobs/" + url.PathEscape(jobID)
	var out map[string]any
	if err := s.call(ctx, rec, bearer, "", http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// KnowledgeImportBatches relays the import batch listing (limit/page query
// forwarded verbatim). Batch items carry the per-source cloud IDs the
// desktop's mapping is built from.
func (s *Service) KnowledgeImportBatches(ctx context.Context, tenantID, hubUserID, rawQuery string) (map[string]any, error) {
	rec, bearer, err := s.knowledgeCloudBearer(ctx, tenantID, hubUserID)
	if err != nil {
		return nil, err
	}
	path := "/api/v1/knowledge/import/batches"
	if strings.TrimSpace(rawQuery) != "" {
		path += "?" + strings.TrimPrefix(rawQuery, "?")
	}
	var out map[string]any
	if err := s.call(ctx, rec, bearer, "", http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ImportKnowledgeRelay forwards one already-encoded body to a MaClawSrv user
// knowledge route under the account's own principal. The Hub does not keep
// the bytes. idempotencyKey, when set, rides Idempotency-Key so a retried
// upload cannot admit the same batch twice.
func (s *Service) ImportKnowledgeRelay(ctx context.Context, tenantID, hubUserID, idempotencyKey, method, path, contentType string, body []byte, dest any) error {
	rec, bearer, err := s.knowledgeCloudBearer(ctx, tenantID, hubUserID)
	if err != nil {
		return err
	}
	ctx = withKnowledgeIdempotencyKey(ctx, idempotencyKey)
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	return s.callReader(ctx, rec, bearer, "", method, path, reader, int64(len(body)), contentType, dest)
}

// SearchKnowledgeCloud relays a knowledge search query to MaClawSrv.
func (s *Service) SearchKnowledgeCloud(ctx context.Context, tenantID, hubUserID string, body json.RawMessage) (map[string]any, error) {
	rec, bearer, err := s.knowledgeCloudBearer(ctx, tenantID, hubUserID)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := s.call(ctx, rec, bearer, "", http.MethodPost, "/api/v1/knowledge/search", body, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// KnowledgeCloudStats relays the user's cloud knowledge base stats.
func (s *Service) KnowledgeCloudStats(ctx context.Context, tenantID, hubUserID string) (map[string]any, error) {
	rec, bearer, err := s.knowledgeCloudBearer(ctx, tenantID, hubUserID)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := s.call(ctx, rec, bearer, "", http.MethodGet, "/api/v1/knowledge/stats", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// GetKnowledgeSource relays one cloud knowledge source detail.
func (s *Service) GetKnowledgeSource(ctx context.Context, tenantID, hubUserID, sourceID string) (map[string]any, error) {
	sourceID = strings.TrimSpace(sourceID)
	if sourceID == "" {
		return nil, fmt.Errorf("%w: source id is required", ErrInvalidInput)
	}
	rec, bearer, err := s.knowledgeCloudBearer(ctx, tenantID, hubUserID)
	if err != nil {
		return nil, err
	}
	path := "/api/v1/knowledge/sources/" + url.PathEscape(sourceID)
	var out map[string]any
	if err := s.call(ctx, rec, bearer, "", http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// UpdateKnowledgeSource relays a PATCH update (title/labels/metadata) for one source.
func (s *Service) UpdateKnowledgeSource(ctx context.Context, tenantID, hubUserID, sourceID string, body json.RawMessage) (map[string]any, error) {
	sourceID = strings.TrimSpace(sourceID)
	if sourceID == "" {
		return nil, fmt.Errorf("%w: source id is required", ErrInvalidInput)
	}
	rec, bearer, err := s.knowledgeCloudBearer(ctx, tenantID, hubUserID)
	if err != nil {
		return nil, err
	}
	path := "/api/v1/knowledge/sources/" + url.PathEscape(sourceID)
	var out map[string]any
	if err := s.call(ctx, rec, bearer, "", http.MethodPatch, path, body, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// SetKnowledgeSourceEnabled enables or disables one cloud knowledge source.
func (s *Service) SetKnowledgeSourceEnabled(ctx context.Context, tenantID, hubUserID, sourceID string, enabled bool) (map[string]any, error) {
	sourceID = strings.TrimSpace(sourceID)
	if sourceID == "" {
		return nil, fmt.Errorf("%w: source id is required", ErrInvalidInput)
	}
	rec, bearer, err := s.knowledgeCloudBearer(ctx, tenantID, hubUserID)
	if err != nil {
		return nil, err
	}
	verb := "disable"
	if enabled {
		verb = "enable"
	}
	path := "/api/v1/knowledge/sources/" + url.PathEscape(sourceID) + "/" + verb
	var out map[string]any
	if err := s.call(ctx, rec, bearer, "", http.MethodPost, path, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}
