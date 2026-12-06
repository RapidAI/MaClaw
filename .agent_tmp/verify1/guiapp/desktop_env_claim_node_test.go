package guiapp

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

func TestDesktopEnvRegisterReplacesTheOldNodeOfOneComputer(t *testing.T) {
	deleted := []string{}
	fake := &desktopEnvFakeHub{verifiedAnswer: true}
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			deleted = append(deleted, strings.TrimPrefix(r.URL.Path, "/api/v1/self-desktop-env/"))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		}
		fake.handler(t)(w, r)
	}))
	defer hub.Close()
	app := &App{testHomeDir: t.TempDir(), configCacheValid: true, configCache: corelib.AppConfig{
		RemoteHubURL: hub.URL, RemoteMachineToken: "machine-token", RemoteUserID: "alice",
	}}

	first, err := app.RegisterDesktopEnv(hub.URL, "alice@example.com", []string{"macos"})
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Devices) != 1 || first.Devices[0].NodeID != "node-1" {
		t.Fatalf("the first registration %+v", first.Devices)
	}
	second, err := app.RegisterDesktopEnv(hub.URL, "alice@example.com", []string{"macos"})
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Devices) != 1 || second.Devices[0].NodeID != "node-2" {
		t.Fatalf("the second registration %+v", second.Devices)
	}
	if len(deleted) != 1 || deleted[0] != "node-1" {
		t.Fatalf("the old node stayed on the hub: %v", deleted)
	}
}
