package guiapp

import (
	"context"
	"io"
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

// The Hub probes every node's desktopd at /v1/health. A node that only
// answers /healthz makes the probe 404 and the Hub logs "probe empty".
func TestDesktopEnvHealthAnswersHubProbe(t *testing.T) {
	app := &App{testHomeDir: t.TempDir(), configCacheValid: true, configCache: corelib.AppConfig{RemoteUserID: "alice"}}
	svc := app.desktopEnv()
	host := desktopEnvTestDevice(t, svc, desktopEnvDeviceMacOS, "desk-token", edgelink.Credentials{})
	if err := svc.listenDevice(host); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.stopDeviceListen(host) })
	req, err := http.NewRequest(http.MethodGet, "http://"+host.addr()+"/v1/health", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer desk-token")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"ok":true`) || !strings.Contains(string(body), `"version":"gui-desktopd"`) {
		t.Fatalf("health status %d body %q", resp.StatusCode, string(body))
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
	stored, ok, readErr := loadDesktopEnvSQLite(svc.dbPath())
	if readErr != nil || !ok {
		t.Fatalf("load sqlite: ok=%v err=%v", ok, readErr)
	}
	keptMacos := false
	for _, st := range stored.Devices {
		if st.Creds.NodeSecret == "secret-sim" || st.Creds.NodeID == "node-sim" {
			t.Fatalf("the unregistered computer was written back: %+v", stored.Devices)
		}
		if st.Creds.NodeID == "node-macos" {
			keptMacos = true
		}
	}
	if !keptMacos {
		t.Fatalf("the computer still on the hub was dropped: %+v", stored.Devices)
	}
}

// The hub authenticates a machine token by the bearer token AND the machine
// id header together. Without X-Machine-ID it treats the bearer as a viewer
// token and answers 401, which used to make 取消注册 fail forever.
func TestDesktopEnvUnregisterSendsTheMachineIdentity(t *testing.T) {
	gotAuth, gotMachine := "", ""
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete || !strings.HasPrefix(r.URL.Path, "/api/v1/self-desktop-env/") {
			http.NotFound(w, r)
			return
		}
		gotAuth = r.Header.Get("Authorization")
		gotMachine = r.Header.Get("X-Machine-ID")
		if gotAuth != "Bearer machine-token" || gotMachine != "machine-1" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"code":"MACHINE_UNAUTHORIZED","message":"machine authorization required"}`))
			return
		}
		// The computer was already deleted on the hub. A missing node is a
		// finished unregister, not a failure.
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"code":"DESKTOP_ENV_GONE","message":"desktop environment is not registered"}`))
	}))
	defer hub.Close()
	app := &App{testHomeDir: t.TempDir(), configCacheValid: true, configCache: corelib.AppConfig{
		RemoteHubURL: hub.URL, RemoteUserID: "alice",
		RemoteMachineID: "machine-1", RemoteMachineToken: "machine-token",
	}}
	svc := app.desktopEnv()
	svc.mu.Lock()
	svc.prefs.Enabled = true
	svc.mu.Unlock()
	desktopEnvTestDevice(t, svc, desktopEnvDeviceMacOS, "desk-token", edgelink.Credentials{
		NodeID: "node-gone", NodeSecret: "secret-gone", HubURL: hub.URL,
	})
	if err := svc.disable(context.Background()); err != nil {
		t.Fatalf("unregistering a computer already gone on the hub failed: %v", err)
	}
	if gotAuth != "Bearer machine-token" || gotMachine != "machine-1" {
		t.Fatalf("unregister sent Authorization=%q X-Machine-ID=%q", gotAuth, gotMachine)
	}
	snap := svc.snapshot()
	if snap.Enabled || snap.NodeID != "" || len(snap.Devices) != 0 || snap.Error != "" {
		t.Fatalf("after unregistering a gone computer %+v", snap)
	}
}

// The machine token belongs to the hub this GUI is signed in to. A node
// registered to another hub must not receive it; the hub there answers 401
// and that computer stays kept, as any refused delete does.
func TestDesktopEnvUnregisterKeepsTheMachineTokenOffAnotherHub(t *testing.T) {
	sawAuth := ""
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			sawAuth = r.Header.Get("Authorization")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		http.NotFound(w, r)
	}))
	defer other.Close()
	app := &App{testHomeDir: t.TempDir(), configCacheValid: true, configCache: corelib.AppConfig{
		RemoteHubURL: "https://signed-in.example", RemoteUserID: "alice",
		RemoteMachineID: "machine-1", RemoteMachineToken: "machine-token",
	}}
	svc := app.desktopEnv()
	svc.mu.Lock()
	svc.prefs.Enabled = true
	svc.mu.Unlock()
	desktopEnvTestDevice(t, svc, desktopEnvDeviceMacOS, "desk-token", edgelink.Credentials{
		NodeID: "node-other", NodeSecret: "secret-other", HubURL: other.URL,
	})
	t.Cleanup(func() {
		for _, dev := range svc.deviceList() {
			svc.stopDeviceListen(dev)
			svc.mu.Lock()
			link := dev.link
			svc.mu.Unlock()
			if link != nil {
				link.stop()
			}
		}
	})
	if err := svc.disable(context.Background()); err == nil {
		t.Fatal("an unauthorized unregister was reported as success")
	}
	if strings.Contains(sawAuth, "machine-token") {
		t.Fatalf("the signed-in hub's machine token reached another hub: %q", sawAuth)
	}
	if sawAuth != "Bearer secret-other" {
		t.Fatalf("cross-hub unregister should authenticate with node secret, got %q", sawAuth)
	}
	snap := svc.snapshot()
	if !snap.Enabled || len(snap.Devices) != 1 || snap.Devices[0].NodeID != "node-other" {
		t.Fatalf("the computer that could not unregister was dropped: %+v", snap)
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
