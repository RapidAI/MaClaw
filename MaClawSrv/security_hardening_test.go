package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

func newTestServiceForSecurity(t *testing.T, dataRoot string) *agentservice.Service {
	t.Helper()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: dataRoot, TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	return svc
}

func TestAdminBootstrapWithoutSetupTokenRequiresDirectLoopback(t *testing.T) {
	t.Setenv(adminBootstrapSetupTokenEnv, "")
	svc := newTestServiceForSecurity(t, t.TempDir())
	server := NewHTTPServer(svc, "root-admin-secret", nil)
	body := `{"username":"owner","password":"owner-password-123"}`

	remote := httptest.NewRequest(http.MethodPost, "/api/v1/admin/bootstrap/initialize", bytes.NewBufferString(body))
	remote.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, remote)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("remote bootstrap without setup token status=%d body=%s", w.Code, w.Body.String())
	}

	proxied := httptest.NewRequest(http.MethodPost, "/api/v1/admin/bootstrap/initialize", bytes.NewBufferString(body))
	proxied.RemoteAddr = "127.0.0.1:12345"
	proxied.Header.Set("X-Forwarded-For", "203.0.113.9")
	proxied.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, proxied)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("proxied bootstrap status=%d body=%s", w.Code, w.Body.String())
	}

	local := httptest.NewRequest(http.MethodPost, "/api/v1/admin/bootstrap/initialize", bytes.NewBufferString(body))
	local.RemoteAddr = "127.0.0.1:12345"
	local.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, local)
	if w.Code != http.StatusCreated {
		t.Fatalf("local bootstrap status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestKnowledgeImportDirectoryPathPolicy(t *testing.T) {
	dataRoot := t.TempDir()
	stateDir := filepath.Join(dataRoot, "state")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatalf("mkdir state: %v", err)
	}
	allowedRoot := t.TempDir()
	allowedDir := filepath.Join(allowedRoot, "docs")
	if err := os.MkdirAll(allowedDir, 0o755); err != nil {
		t.Fatalf("mkdir docs: %v", err)
	}
	svc := newTestServiceForSecurity(t, dataRoot)
	server := &HTTPServer{svc: svc}

	local := httptest.NewRequest(http.MethodPost, "/api/v1/knowledge/import/directory", nil)
	local.RemoteAddr = "127.0.0.1:12345"
	if _, status, reason := server.resolveKnowledgeImportDirectoryPath(local, allowedDir); status != 0 {
		t.Fatalf("local allowed dir rejected status=%d reason=%s", status, reason)
	}
	if _, status, _ := server.resolveKnowledgeImportDirectoryPath(local, stateDir); status != http.StatusForbidden {
		t.Fatalf("local state dir status=%d, want 403", status)
	}

	remote := httptest.NewRequest(http.MethodPost, "/api/v1/knowledge/import/directory", nil)
	remote.RemoteAddr = "192.0.2.10:12345"
	t.Setenv("MACLAW_KNOWLEDGE_IMPORT_ROOTS", "")
	if _, status, _ := server.resolveKnowledgeImportDirectoryPath(remote, allowedDir); status != http.StatusForbidden {
		t.Fatalf("remote without roots status=%d, want 403", status)
	}
	t.Setenv("MACLAW_KNOWLEDGE_IMPORT_ROOTS", allowedRoot)
	if _, status, reason := server.resolveKnowledgeImportDirectoryPath(remote, allowedDir); status != 0 {
		t.Fatalf("remote within root rejected status=%d reason=%s", status, reason)
	}
	elsewhere := t.TempDir()
	if _, status, _ := server.resolveKnowledgeImportDirectoryPath(remote, elsewhere); status != http.StatusForbidden {
		t.Fatalf("remote outside root status=%d, want 403", status)
	}
}
