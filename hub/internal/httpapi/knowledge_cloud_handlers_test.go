package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
)

// knowledgeCloudAuth accepts exactly one viewer token, the credential the
// desktop's pusher holds.
type knowledgeCloudAuth struct {
	tenant, user, token string
}

func (a knowledgeCloudAuth) AuthenticateMachine(_ context.Context, _, _ string) (*auth.MachinePrincipal, error) {
	return nil, errors.New("no machine")
}

func (a knowledgeCloudAuth) AuthenticateViewer(_ context.Context, raw string) (*auth.ViewerPrincipal, error) {
	if raw == a.token {
		return &auth.ViewerPrincipal{TenantID: a.tenant, UserID: a.user}, nil
	}
	return nil, errors.New("bad viewer token")
}

type knowledgeCloudSettings struct {
	mu sync.Mutex
	m  map[string]string
}

func (s *knowledgeCloudSettings) Get(_ context.Context, key string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.m[key], nil
}

func (s *knowledgeCloudSettings) Set(_ context.Context, key, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[key] = value
	return nil
}

func knowledgeCloudHandlerFixture(t *testing.T, importStatus int) (*knowledgeCloudSettings, *httptest.Server, string, *[]string, *[]byte) {
	t.Helper()
	var mu sync.Mutex
	var idemKeys []string
	var importBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			var in map[string]string
			_ = json.NewDecoder(r.Body).Decode(&in)
			if in["api_key"] != "key-alice" || in["api_secret"] != "sec-alice" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"access_token":"alice-token","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/knowledge/import/package":
			body, _ := io.ReadAll(r.Body)
			mu.Lock()
			idemKeys = append(idemKeys, r.Header.Get("Idempotency-Key"))
			importBody = body
			mu.Unlock()
			w.WriteHeader(importStatus)
			_, _ = w.Write([]byte(`{"job_id":"job_1","status":"queued"}`))
		default:
			t.Errorf("unexpected srv call %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	rec := map[string]any{
		"base_url": srv.URL,
		"principals": []map[string]any{{
			"hub_user_id": "alice", "tenant_id": "maclaw-tenant",
			"user_id": "user_alice", "api_key": "key-alice", "api_secret": "sec-alice",
		}},
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	settings := &knowledgeCloudSettings{m: map[string]string{
		botmgmt.SettingsKey: string(raw),
	}}
	return settings, srv, "tok-alice", &idemKeys, &importBody
}

func TestKnowledgeCloudImportRouteForwardsViewerRequest(t *testing.T) {
	settings, _, token, idemKeys, importBody := knowledgeCloudHandlerFixture(t, http.StatusAccepted)
	h := PostKnowledgeCloudImportPackage(botmgmt.NewService(settings), knowledgeCloudAuth{
		tenant: "tenant_default", user: "alice", token: token,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/knowledge/cloud/import/package", strings.NewReader(
		`{"manifest":{"format":"maclaw.knowledge.package"},"sources":[{"id":"s1","machine_id":"m_1"}]}`))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Idempotency-Key", "kxp_digest")
	rec := httptest.NewRecorder()
	h(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out["job_id"] != "job_1" {
		t.Fatalf("relay payload: %#v", out)
	}
	if len(*idemKeys) != 1 || (*idemKeys)[0] != "kxp_digest" {
		t.Fatalf("Idempotency-Key did not survive the relay: %v", *idemKeys)
	}
	if !strings.Contains(string(*importBody), `"machine_id":"m_1"`) {
		t.Fatalf("package body: %s", string(*importBody))
	}
}

func TestKnowledgeCloudImportRouteRejectsWrongViewerAndBadJSON(t *testing.T) {
	settings, _, token, _, _ := knowledgeCloudHandlerFixture(t, http.StatusAccepted)
	h := PostKnowledgeCloudImportPackage(botmgmt.NewService(settings), knowledgeCloudAuth{
		tenant: "tenant_default", user: "alice", token: token,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/knowledge/cloud/import/package", strings.NewReader(`{`))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad json status = %d", rec.Code)
	}

	other := PostKnowledgeCloudImportPackage(botmgmt.NewService(settings), knowledgeCloudAuth{
		tenant: "tenant_default", user: "alice", token: "tok-bob",
	})
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/knowledge/cloud/import/package", strings.NewReader(`{}`))
	req2.Header.Set("Authorization", "Bearer "+token)
	rec2 := httptest.NewRecorder()
	other(rec2, req2)
	if rec2.Code != http.StatusUnauthorized {
		t.Fatalf("wrong viewer status = %d", rec2.Code)
	}
}

func TestKnowledgeCloudRouteNotProvisionedIsAPrecondition(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("no srv call expected, got %s %s", r.Method, r.URL.Path)
	}))
	t.Cleanup(srv.Close)
	settings := &knowledgeCloudSettings{m: map[string]string{
		botmgmt.SettingsKey: `{"base_url":"` + srv.URL + `"}`,
	}}
	h := PostKnowledgeCloudImportPackage(botmgmt.NewService(settings), knowledgeCloudAuth{
		tenant: "tenant_default", user: "alice", token: "tok-alice",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/knowledge/cloud/import/package", strings.NewReader(`{"sources":[]}`))
	req.Header.Set("Authorization", "Bearer tok-alice")
	rec := httptest.NewRecorder()
	h(rec, req)
	if rec.Code != http.StatusPreconditionFailed {
		t.Fatalf("not provisioned status = %d body = %s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out["code"] != "KNOWLEDGE_CLOUD_NOT_PROVISIONED" {
		t.Fatalf("error code: %#v", out)
	}
}

func TestKnowledgeCloudImportRoutePreservesUpstream4xx(t *testing.T) {
	settings, _, token, _, _ := knowledgeCloudHandlerFixture(t, http.StatusConflict)
	h := PostKnowledgeCloudImportPackage(botmgmt.NewService(settings), knowledgeCloudAuth{
		tenant: "tenant_default", user: "alice", token: token,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/knowledge/cloud/import/package", strings.NewReader(
		`{"manifest":{"format":"maclaw.knowledge.package"},"sources":[{"id":"s1","machine_id":"m_1"}]}`))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Idempotency-Key", "kcx2_conflict")
	rec := httptest.NewRecorder()
	h(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409; body = %s", rec.Code, rec.Body.String())
	}
}
