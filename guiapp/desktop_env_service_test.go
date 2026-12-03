package guiapp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/desktopenv"
)

func TestDesktopEnvDisableClearsCredentialsAndReleases(t *testing.T) {
	dir := t.TempDir()
	var sawDelete bool
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete && r.URL.Path == "/api/v1/self-desktop-env/node-1" {
			sawDelete = true
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer hub.Close()
	app := &App{testHomeDir: dir, configCacheValid: true, configCache: corelib.AppConfig{
		RemoteHubURL: hub.URL,
		RemoteUserID: "alice",
	}}
	svc := app.desktopEnv()
	svc.mu.Lock()
	svc.prefs.Enabled = true
	svc.creds.NodeID = "node-1"
	svc.creds.NodeSecret = "secret-value"
	svc.creds.HubURL = hub.URL
	svc.token = "desk-token"
	svc.mu.Unlock()
	if _, granted, err := svc.lock.Acquire("alice", "console", "seat", "bot-1"); err != nil || !granted {
		t.Fatal(err)
	}
	if err := svc.disable(context.Background()); err != nil {
		t.Fatal(err)
	}
	snap := svc.snapshot()
	if snap.Enabled || snap.NodeID != "" || snap.Occupied || snap.Status != desktopenv.StatusOffline {
		t.Fatalf("after disable %+v", snap)
	}
	raw, err := os.ReadFile(filepath.Join(dir, ".maclaw", "data", desktopEnvStateFile))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "secret-value") || strings.Contains(string(raw), "desk-token") {
		t.Fatalf("secrets survived disable: %s", raw)
	}
	if !sawDelete {
		t.Fatal("disable did not unregister")
	}
}

func TestDesktopEnvStatusHidesSecrets(t *testing.T) {
	app := &App{testHomeDir: t.TempDir(), configCacheValid: true, configCache: corelib.AppConfig{
		RemoteHubURL: "https://hub.example",
		RemoteUserID: "alice",
	}}
	svc := app.desktopEnv()
	svc.mu.Lock()
	svc.token = "should-not-leak"
	svc.creds.NodeSecret = "also-hidden"
	svc.mu.Unlock()
	raw, err := json.Marshal(svc.snapshot())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "should-not-leak") || strings.Contains(string(raw), "also-hidden") {
		t.Fatalf("status leaked a secret: %s", raw)
	}
}

func TestDesktopEnvEnrollPersistsAndReconnects(t *testing.T) {
	var enrolled bool
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/edge/desktop-env/enroll" {
			http.NotFound(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), "aabbccddeeff0011") && strings.Contains(string(body), "alice") {
			enrolled = true
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"node_id":"node-9","node_secret":"node-secret","hub_token":"","tenant_id":"tenant-a"}`))
	}))
	defer hub.Close()
	app := &App{testHomeDir: t.TempDir(), configCacheValid: true, configCache: corelib.AppConfig{
		RemoteHubURL: hub.URL,
		RemoteUserID: "alice",
		RemoteTenantID: "tenant-a",
	}}
	status, err := app.SetDesktopEnvEnabled(true, hub.URL, "aabbccddeeff0011")
	if err != nil {
		t.Fatal(err)
	}
	if !enrolled || !status.Enabled || status.NodeID != "node-9" || status.HubURL != hub.URL {
		t.Fatalf("enroll status %+v enrolled %v", status, enrolled)
	}
	raw, err := os.ReadFile(filepath.Join(app.GetDataDir(), desktopEnvStateFile))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "node-secret") {
		t.Fatal("credentials were not persisted")
	}
	again, err := app.SetDesktopEnvEnabled(true, hub.URL, "")
	if err != nil || !again.Enabled {
		t.Fatalf("reconnect %+v %v", again, err)
	}
}
