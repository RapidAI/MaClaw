package guiapp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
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

func TestDesktopEnvRegisterKeepsTheNewNodeWhenTheOldOneCannotBeRemoved(t *testing.T) {
	deleted := 0
	fake := &desktopEnvFakeHub{verifiedAnswer: true}
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			deleted++
			http.Error(w, "still registered", http.StatusInternalServerError)
			return
		}
		fake.handler(t)(w, r)
	}))
	defer hub.Close()
	app := desktopEnvTestApp(t, hub.URL)
	t.Cleanup(func() {
		svc := app.desktopEnv()
		if svc == nil {
			return
		}
		for _, dev := range svc.deviceList() {
			svc.stopDeviceListen(dev)
		}
	})

	if _, err := app.RegisterDesktopEnv(hub.URL, "alice@example.com", []string{"macos"}); err != nil {
		t.Fatal(err)
	}
	second, err := app.RegisterDesktopEnv(hub.URL, "alice@example.com", []string{"macos"})
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Devices) != 1 || second.Devices[0].NodeID != "node-2" {
		t.Fatalf("the new computer was dropped: %+v", second.Devices)
	}
	if deleted != 1 {
		t.Fatalf("unregister attempts = %d", deleted)
	}
	if second.Error != "the previous registration of this computer is still on the hub" {
		t.Fatalf("error = %q", second.Error)
	}
	if len(fake.registered) != 2 {
		t.Fatalf("registrations = %d", len(fake.registered))
	}
}

func TestDesktopEnvRetiredNodeIsRemovedWhenTheHubAcceptsIt(t *testing.T) {
	fail := true
	deleted := []string{}
	fake := &desktopEnvFakeHub{verifiedAnswer: true}
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			deleted = append(deleted, strings.TrimPrefix(r.URL.Path, "/api/v1/self-desktop-env/"))
			if fail {
				http.Error(w, "still registered", http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		}
		fake.handler(t)(w, r)
	}))
	defer hub.Close()
	app := desktopEnvTestApp(t, hub.URL)
	stop := func(target *App) {
		svc := target.desktopEnv()
		if svc == nil {
			return
		}
		for _, dev := range svc.deviceList() {
			svc.stopDeviceListen(dev)
		}
	}
	t.Cleanup(func() { stop(app) })

	if _, err := app.RegisterDesktopEnv(hub.URL, "alice@example.com", []string{"macos"}); err != nil {
		t.Fatal(err)
	}
	second, err := app.RegisterDesktopEnv(hub.URL, "alice@example.com", []string{"macos"})
	if err != nil {
		t.Fatal(err)
	}
	if second.Error != errDesktopEnvPreviousRegistration.Error() || len(second.Devices) != 1 || second.Devices[0].NodeID != "node-2" {
		t.Fatalf("second %+v err %v", second.Devices, second.Error)
	}
	raw, err := os.ReadFile(app.desktopEnv().statePath())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "node-1") {
		t.Fatalf("the old node was not remembered: %s", raw)
	}

	restarted := &App{testHomeDir: app.testHomeDir, configCacheValid: true, configCache: app.configCache}
	t.Cleanup(func() { stop(restarted) })
	if got := restarted.GetDesktopEnvStatus(); got.Error != errDesktopEnvPreviousRegistration.Error() {
		t.Fatalf("restart forgot the old node: %q", got.Error)
	}
	fail = false
	restarted.desktopEnv().retryRetiredNodes(context.Background())
	if got := restarted.GetDesktopEnvStatus(); got.Error != "" {
		t.Fatalf("the hub accepted the delete and the page still says %q", got.Error)
	}
	raw, err = os.ReadFile(restarted.desktopEnv().statePath())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "node-1") {
		t.Fatalf("the old node is still stored: %s", raw)
	}
	if len(deleted) != 2 || deleted[0] != "node-1" || deleted[1] != "node-1" {
		t.Fatalf("deletes %v", deleted)
	}
}
