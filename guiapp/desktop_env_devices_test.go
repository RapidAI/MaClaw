package guiapp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/edgelink"
)

// desktopEnvTestDevice gives a test one computer with its own local token
// and hub credentials, without talking to a hub.
func desktopEnvTestDevice(t *testing.T, svc *desktopEnvService, kind, token string, creds edgelink.Credentials) *desktopEnvDevice {
	t.Helper()
	if svc == nil {
		t.Fatal("desktop environment service is unavailable")
	}
	name := svc.deviceName(kind)
	dev := svc.device(kind)
	svc.mu.Lock()
	dev.state = desktopEnvDeviceState{Device: kind, Name: name, Token: token, Creds: creds}
	svc.mu.Unlock()
	return dev
}

// desktopEnvTestSimRunner answers the simulator inspect calls with one
// booted device.
func desktopEnvTestSimRunner(t *testing.T, udid string) iosSimRunner {
	t.Helper()
	return func(_ context.Context, _ string, args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "list devices available") {
			return []byte(`{"devices":{"com.apple.CoreSimulator.SimRuntime.iOS-17-5":[{"udid":"` + udid + `","name":"iPhone 15","state":"Booted"}]}}`), nil
		}
		return []byte("ok"), nil
	}
}

func TestDesktopEnvEveryComputerGetsItsOwnPort(t *testing.T) {
	app := &App{testHomeDir: t.TempDir(), configCacheValid: true, configCache: corelib.AppConfig{RemoteUserID: "alice"}}
	svc := app.desktopEnv()
	host := desktopEnvTestDevice(t, svc, desktopEnvDeviceMacOS, "desk-token", edgelink.Credentials{})
	sim := desktopEnvTestDevice(t, svc, iosSimTargetKind, "desk-token", edgelink.Credentials{})
	if err := svc.listenDevice(host); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.stopDeviceListen(host) })
	if err := svc.listenDevice(sim); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.stopDeviceListen(sim) })
	if host.addr() == "" || sim.addr() == "" {
		t.Fatalf("no local port %q %q", host.addr(), sim.addr())
	}
	if host.addr() == sim.addr() {
		t.Fatal("two computers share one local port")
	}
}

func TestDesktopEnvComputerServesOnlyItsOwnTarget(t *testing.T) {
	app := &App{testHomeDir: t.TempDir(), configCacheValid: true, configCache: corelib.AppConfig{RemoteUserID: "alice"}}
	svc := app.desktopEnv()
	svc.mu.Lock()
	svc.simGOOS = "darwin"
	svc.simRun = desktopEnvTestSimRunner(t, iosSimTestUDID)
	svc.mu.Unlock()
	host := desktopEnvTestDevice(t, svc, desktopEnvDeviceMacOS, "desk-token", edgelink.Credentials{})
	sim := desktopEnvTestDevice(t, svc, iosSimTargetKind, "desk-token", edgelink.Credentials{})
	if err := svc.listenDevice(host); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.stopDeviceListen(host) })
	if err := svc.listenDevice(sim); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.stopDeviceListen(sim) })

	status, raw := desktopCall(t, host.addr(), http.MethodPost, "/v1/desktops/session", map[string]string{
		"user_id": "alice", "target": iosSimTargetKind,
	})
	if status != http.StatusConflict {
		t.Fatalf("the macOS console answered a simulator request: %d", status)
	}
	if !strings.Contains(string(raw), iosSimTargetKind) {
		t.Fatalf("the refusal does not name the device: %q", raw)
	}

	served := postDesktopJSON(t, sim.addr(), "/v1/desktops/session", map[string]string{
		"user_id": "alice", "bot_id": "bot-a", "target": iosSimTargetKind,
	})
	if served["desktop_type"] != iosSimTargetKind || served["desktop_state"] != "running" {
		t.Fatalf("the simulator computer did not serve the simulator: %+v", served)
	}
}

func TestDesktopEnvLegacyStateFileBecomesOneComputer(t *testing.T) {
	dir := t.TempDir()
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer hub.Close()
	app := &App{testHomeDir: dir, configCacheValid: true, configCache: corelib.AppConfig{RemoteHubURL: hub.URL, RemoteUserID: "alice"}}
	dataDir := app.GetDataDir()
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	legacy := `{"prefs":{"enabled":true,"hub_url":"` + hub.URL + `"},"creds":{"hub_url":"` + hub.URL + `","node_id":"node-legacy","node_secret":"secret-legacy"},"token":"legacy-token"}`
	if err := os.WriteFile(filepath.Join(dataDir, desktopEnvStateFile), []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	svc := app.desktopEnv()
	snap := svc.snapshot()
	if snap.NodeID != "node-legacy" {
		t.Fatalf("the legacy file lost its node: %+v", snap)
	}
	if len(snap.Devices) != 1 || snap.Devices[0].Device != desktopEnvDeviceMacOS {
		t.Fatalf("the legacy file did not become one computer: %+v", snap.Devices)
	}
	dev := svc.device(desktopEnvDeviceMacOS)
	svc.mu.Lock()
	token := dev.state.Token
	svc.mu.Unlock()
	if token != "legacy-token" {
		t.Fatalf("the legacy token was lost: %q", token)
	}
}

func TestDesktopEnvDisableUnregistersEveryComputer(t *testing.T) {
	deleted := []string{}
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/v1/self-desktop-env/") {
			deleted = append(deleted, strings.TrimPrefix(r.URL.Path, "/api/v1/self-desktop-env/"))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer hub.Close()
	app := &App{testHomeDir: t.TempDir(), configCacheValid: true, configCache: corelib.AppConfig{
		RemoteHubURL: hub.URL, RemoteUserID: "alice",
	}}
	svc := app.desktopEnv()
	desktopEnvTestDevice(t, svc, desktopEnvDeviceMacOS, "desk-token", edgelink.Credentials{
		NodeID: "node-macos", NodeSecret: "secret-macos", HubURL: hub.URL,
	})
	desktopEnvTestDevice(t, svc, iosSimTargetKind, "desk-token", edgelink.Credentials{
		NodeID: "node-sim", NodeSecret: "secret-sim", HubURL: hub.URL,
	})
	if err := svc.disable(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(deleted) != 2 {
		t.Fatalf("unregistered %v", deleted)
	}
	snap := svc.snapshot()
	if snap.Enabled || snap.NodeID != "" || len(snap.Devices) != 0 {
		t.Fatalf("after disable %+v", snap)
	}
}

func TestDesktopEnvDisableDropsTheComputerThatDidUnregister(t *testing.T) {
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/v1/self-desktop-env/") {
			if strings.HasSuffix(r.URL.Path, "node-macos") {
				http.Error(w, "still registered", http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer hub.Close()
	app := &App{testHomeDir: t.TempDir(), configCacheValid: true, configCache: corelib.AppConfig{
		RemoteHubURL: hub.URL, RemoteUserID: "alice",
	}}
	svc := app.desktopEnv()
	svc.mu.Lock()
	svc.prefs.Enabled = true
	svc.mu.Unlock()
	desktopEnvTestDevice(t, svc, desktopEnvDeviceMacOS, "desk-token", edgelink.Credentials{
		NodeID: "node-macos", NodeSecret: "secret-macos", HubURL: hub.URL,
	})
	desktopEnvTestDevice(t, svc, iosSimTargetKind, "sim-token", edgelink.Credentials{
		NodeID: "node-sim", NodeSecret: "secret-sim", HubURL: hub.URL,
	})
	t.Cleanup(func() {
		svc.mu.Lock()
		defer svc.mu.Unlock()
		for _, dev := range svc.devices {
			if dev != nil && dev.link != nil {
				dev.link.stop()
			}
		}
	})
	err := svc.disable(context.Background())
	if err == nil {
		t.Fatal("disable reported success while one computer stayed on the hub")
	}
	snap := svc.snapshot()
	if !snap.Enabled || len(snap.Devices) != 1 || snap.Devices[0].NodeID != "node-macos" {
		t.Fatalf("the computer that failed to unregister was not the one kept: %+v", snap.Devices)
	}
	raw, readErr := os.ReadFile(svc.statePath())
	if readErr != nil {
		t.Fatal(readErr)
	}
	if strings.Contains(string(raw), "secret-sim") || strings.Contains(string(raw), "node-sim") {
		t.Fatalf("the unregistered computer was written back: %s", raw)
	}
	if !strings.Contains(string(raw), "node-macos") {
		t.Fatalf("the computer still on the hub was dropped: %s", raw)
	}
}

func TestDesktopEnvDeviceNameTellsTheComputersApart(t *testing.T) {
	if got := desktopEnvTrimName(strings.Repeat("x", 120)); len([]rune(got)) != desktopEnvNameLimit {
		t.Fatalf("the name limit is not kept: %d", len([]rune(got)))
	}
	app := &App{testHomeDir: t.TempDir(), configCacheValid: true, configCache: corelib.AppConfig{RemoteUserID: "alice"}}
	svc := app.desktopEnv()
	machine := svc.machineNameOf()
	if machine == "" {
		t.Fatal("the machine name is empty")
	}
	host := svc.deviceName(desktopEnvDeviceMacOS)
	sim := svc.deviceName(iosSimTargetKind)
	if host != machine {
		t.Fatalf("the computer name is not the machine name: %q %q", host, machine)
	}
	if sim == host || !strings.Contains(sim, "iOS 模拟器") {
		t.Fatalf("the simulator computer is not told apart: %q", sim)
	}
}
