package httpapi

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/llmservice"
)

func TestKnowledgeSyncNormalUserPackageFlow(t *testing.T) {
	_, identity, syncDir := newKnowledgeShareHandlerTestDeps(t)
	viewerToken, _ := issueViewerToken(t, identity, "sync-owner@example.com")
	payload := []byte("encrypted-sync-payload")

	uploadRec := doKnowledgeShareJSON(t, UploadKnowledgeSyncPackageHandler(identity, syncDir), http.MethodPut, "/api/knowledge/sync/package", viewerToken, map[string]any{
		"package_id":            "ksync_test",
		"package_version":       1,
		"compressed_size_bytes": 123,
		"payload_base64":        base64.StdEncoding.EncodeToString(payload),
		"encryption":            map[string]any{"algorithm": "AES-256-GCM", "kdf": "scrypt", "salt": "s", "nonce": "n"},
	})
	if uploadRec.Code != http.StatusOK {
		t.Fatalf("upload status = %d body=%s", uploadRec.Code, uploadRec.Body.String())
	}
	var uploaded KnowledgeSyncView
	if err := json.Unmarshal(uploadRec.Body.Bytes(), &uploaded); err != nil {
		t.Fatalf("decode upload: %v", err)
	}
	if uploaded.ServiceStatus != "normal" || uploaded.LimitBytes != knowledgeSyncNormalLimitBytes || uploaded.ExpiresAt == "" {
		t.Fatalf("uploaded status = %+v", uploaded)
	}

	statusRec := doKnowledgeShareJSON(t, KnowledgeSyncStatusHandler(identity, syncDir), http.MethodGet, "/api/knowledge/sync/status", viewerToken, nil)
	if statusRec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", statusRec.Code, statusRec.Body.String())
	}
	var status KnowledgeSyncView
	if err := json.Unmarshal(statusRec.Body.Bytes(), &status); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if !status.HasPackage || status.StoredSizeBytes != int64(len(payload)) {
		t.Fatalf("status view = %+v", status)
	}

	downloadRec := doKnowledgeShareJSON(t, DownloadKnowledgeSyncPackageHandler(identity, syncDir), http.MethodGet, "/api/knowledge/sync/package", viewerToken, nil)
	if downloadRec.Code != http.StatusOK || downloadRec.Body.String() != string(payload) {
		t.Fatalf("download = %d %q", downloadRec.Code, downloadRec.Body.String())
	}

	deleteRec := doKnowledgeShareJSON(t, DeleteKnowledgeSyncPackageHandler(identity, syncDir), http.MethodDelete, "/api/knowledge/sync/package", viewerToken, nil)
	if deleteRec.Code != http.StatusOK {
		t.Fatalf("delete = %d body=%s", deleteRec.Code, deleteRec.Body.String())
	}
}

func TestKnowledgeSyncOfficialExpiredIsReadOnlyButDownloadable(t *testing.T) {
	_, identity, syncDir := newKnowledgeShareHandlerTestDeps(t)
	viewerToken, _ := issueViewerToken(t, identity, "expired-sync@example.com")
	ac := llmservice.NewTenantLLMAccessControl(nil)
	ac.UpdateFromHeartbeat("tenant_default", &llmservice.TenantAuthorizationStatus{
		TenantID: "tenant_default",
		Authorizations: []llmservice.AuthorizationSummary{{
			ServiceGroupID: llmservice.MaClawOfficialServiceGroupID,
			Status:         "expired",
			Active:         false,
			ExpiresAt:      time.Now().Add(-time.Hour).Format(time.RFC3339),
		}},
	})
	previous := GetMaClawModule()
	SetMaClawModule(&llmservice.MaClawModule{AccessCtrl: ac})
	t.Cleanup(func() { SetMaClawModule(previous) })

	uploadRec := doKnowledgeShareJSON(t, UploadKnowledgeSyncPackageHandler(identity, syncDir), http.MethodPut, "/api/knowledge/sync/package", viewerToken, map[string]any{
		"payload_base64": base64.StdEncoding.EncodeToString([]byte("new")),
	})
	if uploadRec.Code != http.StatusPaymentRequired {
		t.Fatalf("expired upload = %d body=%s", uploadRec.Code, uploadRec.Body.String())
	}

	SetMaClawModule(previous)
	okRec := doKnowledgeShareJSON(t, UploadKnowledgeSyncPackageHandler(identity, syncDir), http.MethodPut, "/api/knowledge/sync/package", viewerToken, map[string]any{
		"package_id":            "ksync_old",
		"package_version":       1,
		"compressed_size_bytes": 3,
		"payload_base64":        base64.StdEncoding.EncodeToString([]byte("old")),
		"encryption":            map[string]any{"algorithm": "AES-256-GCM"},
	})
	if okRec.Code != http.StatusOK {
		t.Fatalf("seed upload = %d body=%s", okRec.Code, okRec.Body.String())
	}
	SetMaClawModule(&llmservice.MaClawModule{AccessCtrl: ac})

	downloadRec := doKnowledgeShareJSON(t, DownloadKnowledgeSyncPackageHandler(identity, syncDir), http.MethodGet, "/api/knowledge/sync/package", viewerToken, nil)
	if downloadRec.Code != http.StatusOK || downloadRec.Body.String() != "old" {
		t.Fatalf("expired download = %d body=%s", downloadRec.Code, downloadRec.Body.String())
	}
}

func TestKnowledgeSyncOfficialFutureExpiryIsActive(t *testing.T) {
	_, identity, syncDir := newKnowledgeShareHandlerTestDeps(t)
	viewerToken, _ := issueViewerToken(t, identity, "active-sync@example.com")
	ac := llmservice.NewTenantLLMAccessControl(nil)
	ac.UpdateFromHeartbeat("tenant_default", &llmservice.TenantAuthorizationStatus{
		TenantID: "tenant_default",
		Authorizations: []llmservice.AuthorizationSummary{{
			ServiceGroupID:   llmservice.MaClawOfficialServiceGroupID,
			Status:           "valid",
			Active:           false,
			CreditsTotal:     81001,
			CreditsUsed:      16413,
			CreditsRemaining: 64588,
			ExpiresAt:        time.Now().AddDate(0, 0, 30).Format(time.RFC3339),
		}},
	})
	previous := GetMaClawModule()
	SetMaClawModule(&llmservice.MaClawModule{AccessCtrl: ac})
	t.Cleanup(func() { SetMaClawModule(previous) })

	statusRec := doKnowledgeShareJSON(t, KnowledgeSyncStatusHandler(identity, syncDir), http.MethodGet, "/api/knowledge/sync/status", viewerToken, nil)
	if statusRec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", statusRec.Code, statusRec.Body.String())
	}
	var status KnowledgeSyncView
	if err := json.Unmarshal(statusRec.Body.Bytes(), &status); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if status.ServiceStatus != "official_active" || status.LimitBytes != knowledgeSyncOfficialLimitBytes || status.ReadonlyReason != "" {
		t.Fatalf("future-expiry official status = %+v", status)
	}

	uploadRec := doKnowledgeShareJSON(t, UploadKnowledgeSyncPackageHandler(identity, syncDir), http.MethodPut, "/api/knowledge/sync/package", viewerToken, map[string]any{
		"package_id":            "ksync_active",
		"package_version":       1,
		"compressed_size_bytes": 4,
		"payload_base64":        base64.StdEncoding.EncodeToString([]byte("data")),
		"encryption":            map[string]any{"algorithm": "AES-256-GCM"},
	})
	if uploadRec.Code != http.StatusOK {
		t.Fatalf("active official upload = %d body=%s", uploadRec.Code, uploadRec.Body.String())
	}
}

func TestKnowledgeSyncUsesLocalTenantHeaderForOfficialStatus(t *testing.T) {
	_, identity, syncDir := newKnowledgeShareHandlerTestDeps(t)
	viewerToken, _ := issueViewerToken(t, identity, "remote-tenant-sync@example.com")
	ac := llmservice.NewTenantLLMAccessControl(nil)
	ac.UpdateFromHeartbeat("tenant_remote", &llmservice.TenantAuthorizationStatus{
		TenantID: "tenant_remote",
		Authorizations: []llmservice.AuthorizationSummary{{
			ServiceGroupID: llmservice.MaClawOfficialServiceGroupID,
			Status:         "valid",
			ExpiresAt:      time.Now().AddDate(0, 0, 30).Format(time.RFC3339),
		}},
	})
	previous := GetMaClawModule()
	SetMaClawModule(&llmservice.MaClawModule{AccessCtrl: ac})
	t.Cleanup(func() { SetMaClawModule(previous) })

	req := httptest.NewRequest(http.MethodGet, "/api/knowledge/sync/status", nil)
	req.Header.Set("Authorization", "Bearer "+viewerToken)
	req.Header.Set("X-Maclaw-Tenant-ID", "tenant_remote")
	req.Header.Set("X-Maclaw-User-Email", "remote-tenant-sync@example.com")
	rec := httptest.NewRecorder()
	KnowledgeSyncStatusHandler(identity, syncDir)(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var status KnowledgeSyncView
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if status.ServiceStatus != "official_active" || status.LimitBytes != knowledgeSyncOfficialLimitBytes {
		t.Fatalf("local tenant official status = %+v", status)
	}
}

func TestKnowledgeSyncIgnoresLocalTenantHeaderForDifferentEmail(t *testing.T) {
	_, identity, syncDir := newKnowledgeShareHandlerTestDeps(t)
	viewerToken, _ := issueViewerToken(t, identity, "owner-sync@example.com")
	ac := llmservice.NewTenantLLMAccessControl(nil)
	ac.UpdateFromHeartbeat("tenant_remote", &llmservice.TenantAuthorizationStatus{
		TenantID: "tenant_remote",
		Authorizations: []llmservice.AuthorizationSummary{{
			ServiceGroupID: llmservice.MaClawOfficialServiceGroupID,
			Status:         "valid",
			ExpiresAt:      time.Now().AddDate(0, 0, 30).Format(time.RFC3339),
		}},
	})
	previous := GetMaClawModule()
	SetMaClawModule(&llmservice.MaClawModule{AccessCtrl: ac})
	t.Cleanup(func() { SetMaClawModule(previous) })

	req := httptest.NewRequest(http.MethodGet, "/api/knowledge/sync/status", nil)
	req.Header.Set("Authorization", "Bearer "+viewerToken)
	req.Header.Set("X-Maclaw-Tenant-ID", "tenant_remote")
	req.Header.Set("X-Maclaw-User-Email", "other@example.com")
	rec := httptest.NewRecorder()
	KnowledgeSyncStatusHandler(identity, syncDir)(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var status KnowledgeSyncView
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if status.ServiceStatus != "normal" || status.LimitBytes != knowledgeSyncNormalLimitBytes {
		t.Fatalf("mismatched local tenant header should be ignored: %+v", status)
	}
}

func TestKnowledgeSyncOfficialPastExpiryOverridesValidStatus(t *testing.T) {
	_, identity, syncDir := newKnowledgeShareHandlerTestDeps(t)
	viewerToken, _ := issueViewerToken(t, identity, "stale-valid-sync@example.com")
	ac := llmservice.NewTenantLLMAccessControl(nil)
	ac.UpdateFromHeartbeat("tenant_default", &llmservice.TenantAuthorizationStatus{
		TenantID: "tenant_default",
		Authorizations: []llmservice.AuthorizationSummary{{
			ServiceGroupID: llmservice.MaClawOfficialServiceGroupID,
			Status:         "valid",
			Active:         true,
			ExpiresAt:      time.Now().Add(-time.Hour).Format(time.RFC3339),
		}},
	})
	previous := GetMaClawModule()
	SetMaClawModule(&llmservice.MaClawModule{AccessCtrl: ac})
	t.Cleanup(func() { SetMaClawModule(previous) })

	statusRec := doKnowledgeShareJSON(t, KnowledgeSyncStatusHandler(identity, syncDir), http.MethodGet, "/api/knowledge/sync/status", viewerToken, nil)
	if statusRec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", statusRec.Code, statusRec.Body.String())
	}
	var status KnowledgeSyncView
	if err := json.Unmarshal(statusRec.Body.Bytes(), &status); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if status.ServiceStatus != "official_expired" || status.ReadonlyReason == "" {
		t.Fatalf("past-expiry official status = %+v", status)
	}
}

func TestKnowledgeSyncRefreshesStaleExpiredOfficialStatus(t *testing.T) {
	_, identity, syncDir := newKnowledgeShareHandlerTestDeps(t)
	viewerToken, _ := issueViewerToken(t, identity, "refresh-sync@example.com")
	expiresAt := time.Now().AddDate(0, 0, 30).Format(time.RFC3339)
	center := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/llm/v1/authorization" {
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
		if got := r.URL.Query().Get("tenant_id"); got != "tenant_default" {
			t.Fatalf("tenant_id = %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(llmservice.TenantAuthorizationStatus{
			HubID:    "hub_test",
			TenantID: "tenant_default",
			Authorizations: []llmservice.AuthorizationSummary{{
				ServiceGroupID:   llmservice.MaClawOfficialServiceGroupID,
				Status:           "valid",
				ExpiresAt:        expiresAt,
				CreditsTotal:     81001,
				CreditsUsed:      16413,
				CreditsRemaining: 64588,
			}},
		})
	}))
	defer center.Close()

	client := llmservice.NewMaClawProviderClient(llmservice.MaClawProviderConfig{
		HubCenterURL: center.URL,
		HubID:        "hub_test",
		MachineToken: "machine_token",
	})
	ac := llmservice.NewTenantLLMAccessControl(client)
	ac.UpdateFromHeartbeat("tenant_default", &llmservice.TenantAuthorizationStatus{
		TenantID: "tenant_default",
		Authorizations: []llmservice.AuthorizationSummary{{
			ServiceGroupID: llmservice.MaClawOfficialServiceGroupID,
			Status:         "expired",
			Active:         false,
			ExpiresAt:      time.Now().Add(-time.Hour).Format(time.RFC3339),
		}},
	})
	previous := GetMaClawModule()
	SetMaClawModule(&llmservice.MaClawModule{Client: client, AccessCtrl: ac})
	t.Cleanup(func() { SetMaClawModule(previous) })

	statusRec := doKnowledgeShareJSON(t, KnowledgeSyncStatusHandler(identity, syncDir), http.MethodGet, "/api/knowledge/sync/status", viewerToken, nil)
	if statusRec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", statusRec.Code, statusRec.Body.String())
	}
	var status KnowledgeSyncView
	if err := json.Unmarshal(statusRec.Body.Bytes(), &status); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if status.ServiceStatus != "official_active" || status.LimitBytes != knowledgeSyncOfficialLimitBytes {
		t.Fatalf("refreshed official status = %+v", status)
	}

	uploadRec := doKnowledgeShareJSON(t, UploadKnowledgeSyncPackageHandler(identity, syncDir), http.MethodPut, "/api/knowledge/sync/package", viewerToken, map[string]any{
		"package_id":            "ksync_refreshed",
		"package_version":       1,
		"compressed_size_bytes": 4,
		"payload_base64":        base64.StdEncoding.EncodeToString([]byte("data")),
		"encryption":            map[string]any{"algorithm": "AES-256-GCM"},
	})
	if uploadRec.Code != http.StatusOK {
		t.Fatalf("upload after refresh = %d body=%s", uploadRec.Code, uploadRec.Body.String())
	}
}

func TestKnowledgeSyncUnrelatedAuthorizationStaysTemporary(t *testing.T) {
	_, identity, syncDir := newKnowledgeShareHandlerTestDeps(t)
	viewerToken, _ := issueViewerToken(t, identity, "ordinary-sync@example.com")
	ac := llmservice.NewTenantLLMAccessControl(nil)
	ac.UpdateFromHeartbeat("tenant_default", &llmservice.TenantAuthorizationStatus{
		TenantID: "tenant_default",
		Authorizations: []llmservice.AuthorizationSummary{{
			ServiceGroupID: "other_service",
			Status:         "active",
			Active:         true,
			Source:         "enterprise",
		}},
	})
	previous := GetMaClawModule()
	SetMaClawModule(&llmservice.MaClawModule{AccessCtrl: ac})
	t.Cleanup(func() { SetMaClawModule(previous) })

	statusRec := doKnowledgeShareJSON(t, KnowledgeSyncStatusHandler(identity, syncDir), http.MethodGet, "/api/knowledge/sync/status", viewerToken, nil)
	if statusRec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", statusRec.Code, statusRec.Body.String())
	}
	var status KnowledgeSyncView
	if err := json.Unmarshal(statusRec.Body.Bytes(), &status); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if status.ServiceStatus != "normal" || status.LimitBytes != knowledgeSyncNormalLimitBytes || status.RetentionDays != knowledgeSyncNormalRetentionDays {
		t.Fatalf("status with unrelated authorization = %+v", status)
	}

	uploadRec := doKnowledgeShareJSON(t, UploadKnowledgeSyncPackageHandler(identity, syncDir), http.MethodPut, "/api/knowledge/sync/package", viewerToken, map[string]any{
		"package_id":            "ksync_normal_auth",
		"package_version":       1,
		"compressed_size_bytes": 4,
		"payload_base64":        base64.StdEncoding.EncodeToString([]byte("data")),
		"encryption":            map[string]any{"algorithm": "AES-256-GCM"},
	})
	if uploadRec.Code != http.StatusOK {
		t.Fatalf("upload with unrelated authorization = %d body=%s", uploadRec.Code, uploadRec.Body.String())
	}
}

func TestKnowledgeSyncUsesOnePackagePerEmail(t *testing.T) {
	_, identity, syncDir := newKnowledgeShareHandlerTestDeps(t)
	firstToken, _ := issueViewerToken(t, identity, "same-sync@example.com")
	secondToken, _ := issueViewerToken(t, identity, "same-sync@example.com")
	payload := []byte("email-owned")

	uploadRec := doKnowledgeShareJSON(t, UploadKnowledgeSyncPackageHandler(identity, syncDir), http.MethodPut, "/api/knowledge/sync/package", firstToken, map[string]any{
		"package_id":            "ksync_email",
		"package_version":       1,
		"compressed_size_bytes": int64(len(payload)),
		"payload_base64":        base64.StdEncoding.EncodeToString(payload),
		"encryption":            map[string]any{"algorithm": "AES-256-GCM"},
	})
	if uploadRec.Code != http.StatusOK {
		t.Fatalf("upload = %d body=%s", uploadRec.Code, uploadRec.Body.String())
	}

	statusRec := doKnowledgeShareJSON(t, KnowledgeSyncStatusHandler(identity, syncDir), http.MethodGet, "/api/knowledge/sync/status", secondToken, nil)
	if statusRec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", statusRec.Code, statusRec.Body.String())
	}
	var status KnowledgeSyncView
	if err := json.Unmarshal(statusRec.Body.Bytes(), &status); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if !status.HasPackage || status.PackageID != "ksync_email" {
		t.Fatalf("same email status = %+v", status)
	}

	downloadRec := doKnowledgeShareJSON(t, DownloadKnowledgeSyncPackageHandler(identity, syncDir), http.MethodGet, "/api/knowledge/sync/package", secondToken, nil)
	if downloadRec.Code != http.StatusOK || downloadRec.Body.String() != string(payload) {
		t.Fatalf("download = %d body=%s", downloadRec.Code, downloadRec.Body.String())
	}
}

func TestKnowledgeSyncUsesOnePackagePerEmailAcrossTenants(t *testing.T) {
	_, identity, syncDir := newKnowledgeShareHandlerTestDeps(t)
	firstToken := issueViewerTokenForTenant(t, identity, "tenant_a", "same-cross-tenant@example.com")
	secondToken := issueViewerTokenForTenant(t, identity, "tenant_b", "same-cross-tenant@example.com")
	payload := []byte("email-owned-cross-tenant")

	uploadRec := doKnowledgeShareJSON(t, UploadKnowledgeSyncPackageHandler(identity, syncDir), http.MethodPut, "/api/knowledge/sync/package", firstToken, map[string]any{
		"package_id":            "ksync_email_cross_tenant",
		"package_version":       1,
		"compressed_size_bytes": int64(len(payload)),
		"payload_base64":        base64.StdEncoding.EncodeToString(payload),
		"encryption":            map[string]any{"algorithm": "AES-256-GCM"},
	})
	if uploadRec.Code != http.StatusOK {
		t.Fatalf("upload = %d body=%s", uploadRec.Code, uploadRec.Body.String())
	}

	statusRec := doKnowledgeShareJSON(t, KnowledgeSyncStatusHandler(identity, syncDir), http.MethodGet, "/api/knowledge/sync/status", secondToken, nil)
	if statusRec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", statusRec.Code, statusRec.Body.String())
	}
	var status KnowledgeSyncView
	if err := json.Unmarshal(statusRec.Body.Bytes(), &status); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if !status.HasPackage || status.PackageID != "ksync_email_cross_tenant" {
		t.Fatalf("same email cross tenant status = %+v", status)
	}

	downloadRec := doKnowledgeShareJSON(t, DownloadKnowledgeSyncPackageHandler(identity, syncDir), http.MethodGet, "/api/knowledge/sync/package", secondToken, nil)
	if downloadRec.Code != http.StatusOK || downloadRec.Body.String() != string(payload) {
		t.Fatalf("download = %d body=%s", downloadRec.Code, downloadRec.Body.String())
	}
}

func TestKnowledgeSyncUsesOnePackagePerEmailCaseInsensitive(t *testing.T) {
	_, identity, syncDir := newKnowledgeShareHandlerTestDeps(t)
	firstToken := issueViewerTokenForTenant(t, identity, "tenant_a", "Case.Email@example.com")
	secondToken := issueViewerTokenForTenant(t, identity, "tenant_b", "case.email@example.com")
	payload := []byte("email-owned-case-insensitive")

	uploadRec := doKnowledgeShareJSON(t, UploadKnowledgeSyncPackageHandler(identity, syncDir), http.MethodPut, "/api/knowledge/sync/package", firstToken, map[string]any{
		"package_id":            "ksync_email_case",
		"package_version":       1,
		"compressed_size_bytes": int64(len(payload)),
		"payload_base64":        base64.StdEncoding.EncodeToString(payload),
		"encryption":            map[string]any{"algorithm": "AES-256-GCM"},
	})
	if uploadRec.Code != http.StatusOK {
		t.Fatalf("upload = %d body=%s", uploadRec.Code, uploadRec.Body.String())
	}

	statusRec := doKnowledgeShareJSON(t, KnowledgeSyncStatusHandler(identity, syncDir), http.MethodGet, "/api/knowledge/sync/status", secondToken, nil)
	if statusRec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", statusRec.Code, statusRec.Body.String())
	}
	var status KnowledgeSyncView
	if err := json.Unmarshal(statusRec.Body.Bytes(), &status); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if !status.HasPackage || status.PackageID != "ksync_email_case" {
		t.Fatalf("same email with different case status = %+v", status)
	}

	downloadRec := doKnowledgeShareJSON(t, DownloadKnowledgeSyncPackageHandler(identity, syncDir), http.MethodGet, "/api/knowledge/sync/package", secondToken, nil)
	if downloadRec.Code != http.StatusOK || downloadRec.Body.String() != string(payload) {
		t.Fatalf("download = %d body=%s", downloadRec.Code, downloadRec.Body.String())
	}
}

func TestKnowledgeSyncMigratesLegacyEmailCaseDirectory(t *testing.T) {
	_, identity, syncDir := newKnowledgeShareHandlerTestDeps(t)
	viewerToken := issueViewerTokenForTenant(t, identity, "tenant_case", "Case.Legacy@example.com")
	payload := []byte("legacy-email-case-dir")
	legacyDir := filepath.Join(syncDir, "_email", "Case.Legacy@example.com")
	if err := os.MkdirAll(legacyDir, 0o755); err != nil {
		t.Fatalf("mkdir legacy dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(legacyDir, "package.mksync"), payload, 0o600); err != nil {
		t.Fatalf("write legacy package: %v", err)
	}
	metaBytes, err := json.Marshal(knowledgeSyncMeta{
		OwnerUserEmail:      "Case.Legacy@example.com",
		TenantID:            "tenant_case",
		PackageID:           "ksync_legacy_case",
		PackageVersion:      1,
		CompressedSizeBytes: int64(len(payload)),
		StoredSizeBytes:     int64(len(payload)),
		CreatedAt:           time.Now().UTC().Format(time.RFC3339),
		UpdatedAt:           time.Now().UTC().Format(time.RFC3339),
		ServiceStatus:       "normal",
	})
	if err != nil {
		t.Fatalf("marshal legacy meta: %v", err)
	}
	if err := os.WriteFile(filepath.Join(legacyDir, "meta.json"), metaBytes, 0o600); err != nil {
		t.Fatalf("write legacy meta: %v", err)
	}

	statusRec := doKnowledgeShareJSON(t, KnowledgeSyncStatusHandler(identity, syncDir), http.MethodGet, "/api/knowledge/sync/status", viewerToken, nil)
	if statusRec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", statusRec.Code, statusRec.Body.String())
	}
	var status KnowledgeSyncView
	if err := json.Unmarshal(statusRec.Body.Bytes(), &status); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if !status.HasPackage || status.PackageID != "ksync_legacy_case" {
		t.Fatalf("legacy email case status = %+v", status)
	}

	canonicalPackage := filepath.Join(syncDir, "_email", "case.legacy@example.com", "package.mksync")
	migratedPayload, err := os.ReadFile(canonicalPackage)
	if err != nil {
		t.Fatalf("canonical package was not readable: %v", err)
	}
	if string(migratedPayload) != string(payload) {
		t.Fatalf("canonical package payload = %q", string(migratedPayload))
	}

	downloadRec := doKnowledgeShareJSON(t, DownloadKnowledgeSyncPackageHandler(identity, syncDir), http.MethodGet, "/api/knowledge/sync/package", viewerToken, nil)
	if downloadRec.Code != http.StatusOK || downloadRec.Body.String() != string(payload) {
		t.Fatalf("download = %d body=%s", downloadRec.Code, downloadRec.Body.String())
	}
}

func writeKnowledgeSyncCaseDir(t *testing.T, dir, packageID, body string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	payload := []byte(body)
	meta, err := json.Marshal(knowledgeSyncMeta{
		OwnerUserEmail:      "Case.Legacy@example.com",
		TenantID:            "tenant_case",
		PackageID:           packageID,
		PackageVersion:      1,
		CompressedSizeBytes: int64(len(payload)),
		StoredSizeBytes:     int64(len(payload)),
		CreatedAt:           time.Now().UTC().Format(time.RFC3339),
		UpdatedAt:           time.Now().UTC().Format(time.RFC3339),
		ServiceStatus:       "normal",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "meta.json"), meta, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "package.mksync"), payload, 0o600); err != nil {
		t.Fatal(err)
	}
}

// skipKnowledgeSyncEmailCaseOnWindows hides the POSIX case-semantics tests on
// a case-insensitive filesystem: the two case variants collapse into one
// directory, symlink setup needs extra privileges, and os.Lstat keeps
// resolving a variant after its case-only rename. The Linux production hub is
// the platform these tests verify.
func skipKnowledgeSyncEmailCaseOnWindows(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("email-case dir tests need a case-sensitive filesystem (linux)")
	}
}

func TestAdoptKnowledgeSyncEmailCaseDirDoesNotClobberOrCrossUsers(t *testing.T) {
	skipKnowledgeSyncEmailCaseOnWindows(t)
	const want = "case.legacy@example.com"
	principal := &auth.ViewerPrincipal{TenantID: "tenant_case", UserID: "user-case", Email: want}

	t.Run("existing canonical meta is not replaced", func(t *testing.T) {
		base := t.TempDir()
		canonical := filepath.Join(base, "_email", want)
		writeKnowledgeSyncCaseDir(t, canonical, "canonical-id", "canonical-body")
		variant := filepath.Join(base, "_email", "Case.Legacy@example.com")
		writeKnowledgeSyncCaseDir(t, variant, "variant-id", "variant-body")

		meta, path, err := loadKnowledgeSyncMeta(base, principal)
		if err != nil || meta == nil || meta.PackageID != "canonical-id" || path == "" {
			t.Fatalf("meta = %#v path %q", meta, path)
		}
		got, err := os.ReadFile(filepath.Join(canonical, "package.mksync"))
		if err != nil || string(got) != "canonical-body" {
			t.Fatalf("canonical package = %q err=%v", got, err)
		}
		if _, err := os.Stat(filepath.Join(variant, "package.mksync")); err != nil {
			t.Fatalf("variant was removed: %v", err)
		}
	})

	t.Run("incomplete canonical path is not overwritten", func(t *testing.T) {
		base := t.TempDir()
		canonical := filepath.Join(base, "_email", want)
		if err := os.MkdirAll(canonical, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(canonical, "note.txt"), []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
		variant := filepath.Join(base, "_email", "CASE.LEGACY@example.com")
		writeKnowledgeSyncCaseDir(t, variant, "variant-id", "variant-body")

		if meta, _, err := loadKnowledgeSyncMeta(base, principal); err != nil || meta != nil {
			t.Fatalf("incomplete canonical was replaced: %#v", meta)
		}
		note, err := os.ReadFile(filepath.Join(canonical, "note.txt"))
		if err != nil || string(note) != "keep" {
			t.Fatalf("note = %q err=%v", note, err)
		}
		body, err := os.ReadFile(filepath.Join(variant, "package.mksync"))
		if err != nil || string(body) != "variant-body" {
			t.Fatalf("variant package = %q err=%v", body, err)
		}
	})

	t.Run("a file at the canonical path is not replaced", func(t *testing.T) {
		base := t.TempDir()
		canonical := filepath.Join(base, "_email", want)
		if err := os.MkdirAll(filepath.Join(base, "_email"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(canonical, []byte("file-blocks-rename"), 0o600); err != nil {
			t.Fatal(err)
		}
		variant := filepath.Join(base, "_email", "Case.Legacy@example.com")
		writeKnowledgeSyncCaseDir(t, variant, "variant-id", "variant-body")
		outside := filepath.Join(base, "Case.Legacy@example.com")
		writeKnowledgeSyncCaseDir(t, outside, "escape-id", "escape-body")

		meta, _, err := loadKnowledgeSyncMeta(base, principal)
		if err != nil || meta != nil {
			t.Fatalf("file canonical was adopted: meta=%#v err=%v", meta, err)
		}
		blocked, err := os.ReadFile(canonical)
		if err != nil || string(blocked) != "file-blocks-rename" {
			t.Fatalf("canonical file = %q err=%v", blocked, err)
		}
		body, err := os.ReadFile(filepath.Join(variant, "package.mksync"))
		if err != nil || string(body) != "variant-body" {
			t.Fatalf("variant package = %q err=%v", body, err)
		}
		escaped, err := os.ReadFile(filepath.Join(outside, "package.mksync"))
		if err != nil || string(escaped) != "escape-body" {
			t.Fatalf("outside package = %q err=%v", escaped, err)
		}
	})

	t.Run("an empty canonical directory blocks migration", func(t *testing.T) {
		base := t.TempDir()
		canonical := filepath.Join(base, "_email", want)
		if err := os.MkdirAll(canonical, 0o755); err != nil {
			t.Fatal(err)
		}
		variant := filepath.Join(base, "_email", "Case.Legacy@example.com")
		writeKnowledgeSyncCaseDir(t, variant, "variant-id", "variant-body")

		meta, path, err := loadKnowledgeSyncMeta(base, principal)
		if err != nil || meta != nil || path != "" {
			t.Fatalf("empty canonical promoted the variant: meta=%#v path=%q err=%v", meta, path, err)
		}
		entries, err := os.ReadDir(canonical)
		if err != nil || len(entries) != 0 {
			t.Fatalf("empty canonical = %v err=%v", entries, err)
		}
		body, err := os.ReadFile(filepath.Join(variant, "package.mksync"))
		if err != nil || string(body) != "variant-body" {
			t.Fatalf("variant package = %q err=%v", body, err)
		}
	})

	t.Run("two case variants are not migrated", func(t *testing.T) {
		base := t.TempDir()
		first := filepath.Join(base, "_email", "Case.Legacy@example.com")
		second := filepath.Join(base, "_email", "CASE.LEGACY@example.com")
		writeKnowledgeSyncCaseDir(t, first, "first-id", "first-body")
		writeKnowledgeSyncCaseDir(t, second, "second-id", "second-body")
		canonical := filepath.Join(base, "_email", want)

		meta, path, err := loadKnowledgeSyncMeta(base, principal)
		if !errors.Is(err, errKnowledgeSyncEmailCaseConflict) || meta != nil || path != "" {
			t.Fatalf("meta=%#v path=%q err=%v", meta, path, err)
		}
		if _, err := os.Lstat(canonical); !os.IsNotExist(err) {
			t.Fatalf("canonical was created: %v", err)
		}
		for _, dir := range []string{first, second} {
			body, err := os.ReadFile(filepath.Join(dir, "package.mksync"))
			if err != nil {
				t.Fatalf("%s moved: %v", dir, err)
			}
			if dir == first && string(body) != "first-body" || dir == second && string(body) != "second-body" {
				t.Fatalf("%s payload changed to %q", dir, body)
			}
		}
	})

	t.Run("other users and paths outside _email are not moved", func(t *testing.T) {
		base := t.TempDir()
		variant := filepath.Join(base, "_email", "Case.Legacy@example.com")
		writeKnowledgeSyncCaseDir(t, variant, "variant-id", "variant-body")
		other := filepath.Join(base, "_email", "other.user@example.com")
		writeKnowledgeSyncCaseDir(t, other, "other-id", "other-body")
		prefix := filepath.Join(base, "_email", "case.legacy@example.com.extra")
		writeKnowledgeSyncCaseDir(t, prefix, "prefix-id", "prefix-body")
		outside := filepath.Join(base, "tenant_case", "Case.Legacy@example.com")
		writeKnowledgeSyncCaseDir(t, outside, "outside-id", "outside-body")
		link := filepath.Join(base, "_email", "CaSe.LeGaCy@example.com")
		if err := os.Symlink(other, link); err != nil {
			t.Fatal(err)
		}

		meta, _, err := loadKnowledgeSyncMeta(base, principal)
		if err != nil || meta == nil || meta.PackageID != "variant-id" {
			t.Fatalf("meta = %#v", meta)
		}
		for _, dir := range []string{other, prefix, outside} {
			body, err := os.ReadFile(filepath.Join(dir, "package.mksync"))
			if err != nil {
				t.Fatalf("%s was moved: %v", dir, err)
			}
			if _, err := os.Stat(dir); err != nil {
				t.Fatalf("%s missing: %v", dir, err)
			}
			_ = body
		}
		if target, err := os.Readlink(link); err != nil || target != other {
			t.Fatalf("symlink = %q err=%v", target, err)
		}
		otherBody, err := os.ReadFile(filepath.Join(other, "package.mksync"))
		if err != nil || string(otherBody) != "other-body" {
			t.Fatalf("other user package = %q err=%v", otherBody, err)
		}
	})
}

func TestKnowledgeSyncStatusAndDownloadReportEmailCaseConflict(t *testing.T) {
	skipKnowledgeSyncEmailCaseOnWindows(t)
	_, identity, syncDir := newKnowledgeShareHandlerTestDeps(t)
	token := issueViewerTokenForTenant(t, identity, "tenant_case", "Case.Legacy@example.com")
	writeKnowledgeSyncCaseDir(t, filepath.Join(syncDir, "_email", "Case.Legacy@example.com"), "first-id", "first-body")
	writeKnowledgeSyncCaseDir(t, filepath.Join(syncDir, "_email", "CASE.LEGACY@example.com"), "second-id", "second-body")

	statusRec := doKnowledgeShareJSON(t, KnowledgeSyncStatusHandler(identity, syncDir), http.MethodGet, "/api/knowledge/sync/status", token, nil)
	if statusRec.Code != http.StatusConflict || !strings.Contains(statusRec.Body.String(), knowledgeSyncEmailCaseConflictCode) {
		t.Fatalf("status = %d body=%s", statusRec.Code, statusRec.Body.String())
	}
	downloadRec := doKnowledgeShareJSON(t, DownloadKnowledgeSyncPackageHandler(identity, syncDir), http.MethodGet, "/api/knowledge/sync/package", token, nil)
	if downloadRec.Code != http.StatusConflict || !strings.Contains(downloadRec.Body.String(), knowledgeSyncEmailCaseConflictCode) {
		t.Fatalf("download = %d body=%s", downloadRec.Code, downloadRec.Body.String())
	}
	uploadRec := doKnowledgeShareJSON(t, UploadKnowledgeSyncPackageHandler(identity, syncDir), http.MethodPut, "/api/knowledge/sync/package", token, map[string]any{
		"package_id":            "should-not-land",
		"package_version":       1,
		"compressed_size_bytes": 4,
		"payload_base64":        base64.StdEncoding.EncodeToString([]byte("nope")),
	})
	if uploadRec.Code != http.StatusConflict || !strings.Contains(uploadRec.Body.String(), knowledgeSyncEmailCaseConflictCode) {
		t.Fatalf("upload = %d body=%s", uploadRec.Code, uploadRec.Body.String())
	}
	if _, err := os.Lstat(filepath.Join(syncDir, "_email", "case.legacy@example.com")); !os.IsNotExist(err) {
		t.Fatalf("conflict created a canonical directory: %v", err)
	}
	for _, name := range []string{"Case.Legacy@example.com", "CASE.LEGACY@example.com"} {
		if _, err := os.Stat(filepath.Join(syncDir, "_email", name, "package.mksync")); err != nil {
			t.Fatalf("%s was moved: %v", name, err)
		}
	}
}

func TestAdoptKnowledgeSyncEmailCaseDirRace(t *testing.T) {
	skipKnowledgeSyncEmailCaseOnWindows(t)
	principal := &auth.ViewerPrincipal{TenantID: "tenant_case", UserID: "user-case", Email: "case.legacy@example.com"}

	t.Run("ambiguous candidates never promote a canonical directory", func(t *testing.T) {
		base := t.TempDir()
		first := filepath.Join(base, "_email", "Case.Legacy@example.com")
		second := filepath.Join(base, "_email", "CASE.LEGACY@example.com")
		writeKnowledgeSyncCaseDir(t, first, "first-id", "first-body")
		writeKnowledgeSyncCaseDir(t, second, "second-id", "second-body")
		var wg sync.WaitGroup
		errs := make(chan error, 16)
		for i := 0; i < 16; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, _, err := loadKnowledgeSyncMeta(base, principal)
				errs <- err
			}()
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if !errors.Is(err, errKnowledgeSyncEmailCaseConflict) {
				t.Fatalf("err = %v", err)
			}
		}
		if _, err := os.Lstat(filepath.Join(base, "_email", principal.Email)); !os.IsNotExist(err) {
			t.Fatalf("race created canonical: %v", err)
		}
		for _, dir := range []string{first, second} {
			if _, err := os.Stat(filepath.Join(dir, "package.mksync")); err != nil {
				t.Fatalf("%s moved during the race: %v", dir, err)
			}
		}
	})

	t.Run("one candidate is renamed by exactly one caller", func(t *testing.T) {
		base := t.TempDir()
		variant := filepath.Join(base, "_email", "Case.Legacy@example.com")
		writeKnowledgeSyncCaseDir(t, variant, "only-id", "only-body")
		var wg sync.WaitGroup
		for i := 0; i < 16; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, _, _ = loadKnowledgeSyncMeta(base, principal)
			}()
		}
		wg.Wait()
		canonical := filepath.Join(base, "_email", principal.Email)
		body, err := os.ReadFile(filepath.Join(canonical, "package.mksync"))
		if err != nil || string(body) != "only-body" {
			t.Fatalf("canonical package = %q err=%v", body, err)
		}
		if _, err := os.Lstat(variant); !os.IsNotExist(err) {
			t.Fatalf("variant still present: %v", err)
		}
		entries, err := os.ReadDir(filepath.Join(base, "_email"))
		if err != nil || len(entries) != 1 || entries[0].Name() != principal.Email {
			t.Fatalf("email dir = %v err=%v", entries, err)
		}
	})
}
