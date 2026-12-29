package guiapp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/desktopenv"
	"github.com/RapidAI/CodeClaw/corelib/edgelink"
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
	svc.mu.Unlock()
	desktopEnvTestDevice(t, svc, desktopEnvDeviceMacOS, "desk-token", edgelink.Credentials{
		NodeID: "node-1", NodeSecret: "secret-value", HubURL: hub.URL,
	})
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
	stored, ok, err := loadDesktopEnvSQLite(svc.dbPath())
	if err != nil || !ok {
		t.Fatalf("load sqlite: ok=%v err=%v", ok, err)
	}
	for _, st := range stored.Devices {
		if st.Creds.NodeSecret == "secret-value" || st.Token == "desk-token" {
			t.Fatalf("secrets survived disable: %+v", stored.Devices)
		}
	}
	if !sawDelete {
		t.Fatal("disable did not unregister")
	}
}

func TestDesktopEnvStatusNamesTheAccountByEmailOrPhone(t *testing.T) {
	cases := []struct {
		name   string
		email  string
		mobile string
		want   string
	}{
		{name: "email", email: "alice@example.com", mobile: "13800138000", want: "alice@example.com"},
		{name: "phone", mobile: "13800138000", want: "13800138000"},
		{name: "phone keeps the mobile when the stored form has a country code", mobile: "86 138-0013-8000", want: "13800138000"},
		{name: "internal id stays hidden"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app := &App{testHomeDir: t.TempDir(), configCacheValid: true, configCache: corelib.AppConfig{
				RemoteUserID: "u_1796907026447172867_23",
				RemoteEmail:  tc.email,
				RemoteMobile: tc.mobile,
			}}
			if got := app.desktopEnv().snapshot().Account; got != tc.want {
				t.Fatalf("account %q", got)
			}
		})
	}
}

func TestDesktopEnvStatusExplainsMissingSimulator(t *testing.T) {
	app := &App{testHomeDir: t.TempDir(), configCacheValid: true, configCache: corelib.AppConfig{RemoteUserID: "alice"}}
	svc := app.desktopEnv()
	svc.mu.Lock()
	svc.simGOOS = "windows"
	svc.simRun = func(context.Context, string, ...string) ([]byte, error) {
		t.Fatal("non-macOS status must not call simctl")
		return nil, nil
	}
	svc.mu.Unlock()
	snap := svc.snapshot()
	if snap.SimulatorOK || !strings.Contains(snap.SimulatorReason, "macOS") {
		t.Fatalf("non-macOS status %+v", snap)
	}

	svc.mu.Lock()
	svc.simGOOS = "darwin"
	svc.simRun = func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if len(args) >= 2 && args[1] == "help" {
			return nil, context.DeadlineExceeded
		}
		t.Fatalf("unexpected %v", args)
		return nil, nil
	}
	svc.mu.Unlock()
	snap = svc.snapshot()
	if snap.SimulatorOK || !strings.Contains(snap.SimulatorReason, "xcrun simctl") {
		t.Fatalf("missing tools status %+v", snap)
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "simulator_reason") {
		t.Fatalf("status omitted the GUI hint: %s", raw)
	}
}

func TestDesktopEnvStatusHidesSecrets(t *testing.T) {
	app := &App{testHomeDir: t.TempDir(), configCacheValid: true, configCache: corelib.AppConfig{
		RemoteHubURL: "https://hub.example",
		RemoteUserID: "alice",
	}}
	svc := app.desktopEnv()
	desktopEnvTestDevice(t, svc, desktopEnvDeviceMacOS, "should-not-leak", edgelink.Credentials{NodeSecret: "also-hidden"})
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
		RemoteHubURL:   hub.URL,
		RemoteUserID:   "alice",
		RemoteTenantID: "tenant-a",
	}}
	status, err := app.SetDesktopEnvEnabled(true, hub.URL, "aabbccddeeff0011")
	if err != nil {
		t.Fatal(err)
	}
	if !enrolled || !status.Enabled || status.NodeID != "node-9" || status.HubURL != hub.URL {
		t.Fatalf("enroll status %+v enrolled %v", status, enrolled)
	}
	stored, ok, err := loadDesktopEnvSQLite(app.desktopEnv().dbPath())
	if err != nil || !ok {
		t.Fatalf("load sqlite: ok=%v err=%v", ok, err)
	}
	foundSecret := false
	for _, st := range stored.Devices {
		if st.Creds.NodeSecret == "node-secret" {
			foundSecret = true
		}
	}
	if !foundSecret {
		t.Fatal("credentials were not persisted")
	}
	again, err := app.SetDesktopEnvEnabled(true, hub.URL, "")
	if err != nil || !again.Enabled {
		t.Fatalf("reconnect %+v %v", again, err)
	}
}

func TestDesktopEnvSessionSplitsBotAndReleases(t *testing.T) {
	app := &App{testHomeDir: t.TempDir(), configCacheValid: true, configCache: corelib.AppConfig{
		RemoteUserID: "alice",
	}}
	svc := app.desktopEnv()
	// The seat is injected: a test must not depend on the machine it
	// runs on having a signed-in graphical session.
	svc.sessions.setHost(&fakeSessionHost{
		can:   true,
		seats: []osSession{{ID: "7", User: "alice", State: "active", Graphical: true, Current: true}},
	})
	dev := desktopEnvTestDevice(t, svc, desktopEnvDeviceMacOS, "desk-token", edgelink.Credentials{})
	if err := svc.listenDevice(dev); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.stopDeviceListen(dev) })
	addr := dev.addr()
	userA := desktop.BotDesktopUser("alice", "bot-a")
	userB := desktop.BotDesktopUser("alice", "bot-b")

	first := postDesktopJSON(t, addr, "/v1/desktops/session", map[string]string{"user_id": userA})
	if first["holder"] != "bot-a" || first["desktop_state"] != "running" {
		t.Fatalf("first session %+v", first)
	}
	queued := postDesktopJSON(t, addr, "/v1/desktops/session", map[string]string{"user_id": userB})
	if queued["holder"] != "bot-a" || queued["desktop_state"] != "occupied" {
		t.Fatalf("queued session %+v", queued)
	}
	snap := svc.snapshot()
	if snap.Holder != "bot-a" || snap.Queue < 1 {
		t.Fatalf("snapshot holder %q queue %d", snap.Holder, snap.Queue)
	}
	denied := desktopStatus(t, addr, http.MethodPost, "/v1/desktops/screenshot", map[string]string{"user_id": userB})
	if denied != http.StatusConflict {
		t.Fatalf("other bot screenshot %d", denied)
	}
	released := postDesktopJSON(t, addr, "/v1/desktops/bot-release", map[string]string{
		"tenant_id": "tenant-a", "user_id": "alice", "bot_id": "bot-a",
	})
	if released["released"] != true {
		t.Fatalf("release %+v", released)
	}
	next := postDesktopJSON(t, addr, "/v1/desktops/session", map[string]string{"user_id": userB})
	if next["holder"] != "bot-b" || next["desktop_state"] != "running" {
		t.Fatalf("promoted session %+v", next)
	}
}

func TestDesktopEnvFrameTicketFollowsHolder(t *testing.T) {
	app := &App{testHomeDir: t.TempDir(), configCacheValid: true, configCache: corelib.AppConfig{
		RemoteUserID: "alice",
	}}
	svc := app.desktopEnv()
	// The seat is injected: a test must not depend on the machine it
	// runs on having a signed-in graphical session.
	svc.sessions.setHost(&fakeSessionHost{
		can:   true,
		seats: []osSession{{ID: "7", User: "alice", State: "active", Graphical: true, Current: true}},
	})
	dev := desktopEnvTestDevice(t, svc, desktopEnvDeviceMacOS, "desk-token", edgelink.Credentials{})
	if err := svc.listenDevice(dev); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.stopDeviceListen(dev) })
	addr := dev.addr()
	opened := postDesktopJSON(t, addr, "/v1/desktops/session", map[string]string{"user_id": "alice"})
	if opened["holder"] != "viewer" {
		t.Fatalf("owner session %+v", opened)
	}
	page, _ := opened["novnc_url"].(string)
	if !strings.Contains(page, "/v1/desktops/frame/") {
		t.Fatalf("missing frame ticket %q", page)
	}
	req, err := http.NewRequest(http.MethodGet, page, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusConflict {
		t.Fatalf("holder ticket status %d", resp.StatusCode)
	}
	stolen := desktopStatus(t, addr, http.MethodGet, "/v1/desktops/frame/not-a-ticket/vnc.html", map[string]string{})
	if stolen != http.StatusUnauthorized {
		t.Fatalf("stolen ticket %d", stolen)
	}
}

func postDesktopJSON(t *testing.T, addr, path string, body any) map[string]any {
	t.Helper()
	status, raw := desktopCall(t, addr, http.MethodPost, path, body)
	if status != http.StatusOK {
		t.Fatalf("%s status %d %s", path, status, raw)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func desktopStatus(t *testing.T, addr, method, path string, body any) int {
	t.Helper()
	status, _ := desktopCall(t, addr, method, path, body)
	return status
}

func desktopCall(t *testing.T, addr, method, path string, body any) (int, []byte) {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(method, "http://"+addr+path, strings.NewReader(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer desk-token")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	payload, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, payload
}

func TestWriteStateKeepsTheLastSnapshot(t *testing.T) {
	app := &App{testHomeDir: t.TempDir(), configCacheValid: true, configCache: corelib.AppConfig{}}
	svc := app.desktopEnv()
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		svc.mu.Lock()
		svc.prefs.Enabled = false
		svc.devices = map[string]*desktopEnvDevice{}
		svc.mu.Unlock()
		if err := svc.writeState(); err != nil {
			t.Error(err)
		}
	}()
	go func() {
		defer wg.Done()
		svc.mu.Lock()
		svc.prefs.Enabled = true
		dev := svc.deviceLocked(desktopEnvDeviceMacOS)
		dev.state.Creds.NodeID = "node-a"
		dev.state.Creds.NodeSecret = "secret-a"
		svc.mu.Unlock()
		if err := svc.writeState(); err != nil {
			t.Error(err)
		}
	}()
	wg.Wait()
	raw, err := os.ReadFile(svc.statePath())
	if err != nil {
		t.Fatal(err)
	}
	var stored struct {
		Prefs   desktopEnvPrefs                  `json:"prefs"`
		Devices map[string]desktopEnvDeviceState `json:"devices"`
	}
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatal(err)
	}
	svc.mu.Lock()
	enabled := svc.prefs.Enabled
	node := ""
	if dev := svc.devices[desktopEnvDeviceMacOS]; dev != nil {
		node = dev.state.Creds.NodeID
	}
	svc.mu.Unlock()
	if stored.Prefs.Enabled != enabled {
		t.Fatalf("file enabled %v, memory %v", stored.Prefs.Enabled, enabled)
	}
	got := ""
	if dev, ok := stored.Devices[desktopEnvDeviceMacOS]; ok {
		got = dev.Creds.NodeID
	}
	if got != node {
		t.Fatalf("file node %q, memory %q", got, node)
	}
}
