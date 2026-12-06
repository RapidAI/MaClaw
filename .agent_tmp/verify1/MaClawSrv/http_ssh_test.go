package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

func TestSSHStateEndpointIsOwnerScopedAndEmptyBeforeUse(t *testing.T) {
	executor := &agentservice.CoreAgentExecutor{}
	defer executor.Close()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), executor)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	principal := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	token, _, err := agentservice.NewTokenManager("test-token-secret-0123456789012345", time.Hour).Issue(principal)
	if err != nil {
		t.Fatalf("Issue token: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	if server == nil {
		t.Fatal("NewHTTPServer returned nil")
	}
	defer server.Close()
	server.SetCoreAgentExecutor(executor)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/ssh/state", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("ssh state status=%d body=%s", w.Code, w.Body.String())
	}
	var out agentservice.SSHStateView
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode ssh state: %v", err)
	}
	if len(out.Sessions) != 0 || len(out.BackgroundTasks) != 0 {
		t.Fatalf("empty ssh state=%#v", out)
	}

	closeReq := httptest.NewRequest(http.MethodPost, "/api/v1/ssh/sessions/missing/close", nil)
	closeReq.Header.Set("Authorization", "Bearer "+token)
	closeW := httptest.NewRecorder()
	server.Handler().ServeHTTP(closeW, closeReq)
	if closeW.Code != http.StatusNotFound {
		t.Fatalf("close missing status=%d body=%s", closeW.Code, closeW.Body.String())
	}

	killReq := httptest.NewRequest(http.MethodPost, "/api/v1/ssh/background-tasks/missing/kill", nil)
	killReq.Header.Set("Authorization", "Bearer "+token)
	killW := httptest.NewRecorder()
	server.Handler().ServeHTTP(killW, killReq)
	if killW.Code != http.StatusNotFound {
		t.Fatalf("kill missing status=%d body=%s", killW.Code, killW.Body.String())
	}
}

func TestSSHStateEndpointRequiresAuthentication(t *testing.T) {
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	if server == nil {
		t.Fatal("NewHTTPServer returned nil")
	}
	defer server.Close()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/ssh/state", nil)
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status=%d body=%s", w.Code, w.Body.String())
	}
}
