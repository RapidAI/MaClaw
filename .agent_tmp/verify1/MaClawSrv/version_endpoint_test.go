package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/versioncheck"
)

func TestVersionEndpointReportsComponentAndProtocol(t *testing.T) {
	oldVersion, oldCommit, oldBuiltAt := serviceVersion, serviceCommit, serviceBuiltAt
	serviceVersion, serviceCommit, serviceBuiltAt = "12758", "abc123", "2026-01-02T03:04:05Z"
	t.Cleanup(func() { serviceVersion, serviceCommit, serviceBuiltAt = oldVersion, oldCommit, oldBuiltAt })

	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()
	server := NewHTTPServer(svc, "admin-secret", nil)
	defer server.Close()

	for _, path := range []string{"/version", "/health"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		w := httptest.NewRecorder()
		server.Handler().ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("%s status = %d body = %s", path, w.Code, w.Body.String())
		}
		var body struct {
			Component       string `json:"component"`
			Version         string `json:"version"`
			ProtocolVersion int    `json:"protocol_version"`
		}
		if err := json.NewDecoder(w.Body).Decode(&body); err != nil {
			t.Fatalf("%s decode: %v", path, err)
		}
		if body.Component != versioncheck.ComponentMaclawSrv {
			t.Fatalf("%s component = %q, want %q", path, body.Component, versioncheck.ComponentMaclawSrv)
		}
		if body.Version != "12758" {
			t.Fatalf("%s version = %q, want 12758", path, body.Version)
		}
		if body.ProtocolVersion != versioncheck.ProtocolVersion {
			t.Fatalf("%s protocol = %d, want %d", path, body.ProtocolVersion, versioncheck.ProtocolVersion)
		}
	}
}
