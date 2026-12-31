package guiapp

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/edgelink"
)

func postDesktopJSONToken(t *testing.T, addr, token, path string, body any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, "http://"+addr+path, bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%s status %d %s", path, resp.StatusCode, strings.TrimSpace(string(data)))
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("%s decode: %v (%s)", path, err, string(data))
	}
	return out
}

func TestDesktopEnvMultiHubIsolationWorkspacesAndSelfUnregister(t *testing.T) {
	var unregisteredNode, unregisteredAuth, unregisteredNodeHdr string
	hubB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/edge/desktop-env/enroll":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"node_id":     "node-hub-b",
				"node_secret": "secret-hub-b",
			})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/v1/self-desktop-env/"):
			unregisteredNode = strings.TrimPrefix(r.URL.Path, "/api/v1/self-desktop-env/")
			unregisteredAuth = r.Header.Get("Authorization")
			unregisteredNodeHdr = r.Header.Get("X-Node-Id")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer hubB.Close()

	home := t.TempDir()
	app := &App{testHomeDir: home, configCacheValid: true, configCache: corelib.AppConfig{
		RemoteHubURL:       "https://hub-a.example",
		RemoteUserID:       "alice",
		RemoteMachineToken: "hub-a-machine-token",
	}}
	svc := app.desktopEnv()
	svc.sessions.setHost(&fakeSessionHost{
		can:   true,
		seats: []osSession{{ID: "7", User: "alice", State: "active", Graphical: true, Current: true}},
	})

	// 1. Register Hub A device and Hub B device simultaneously.
	devA := desktopEnvTestDevice(t, svc, desktopEnvDeviceMacOS, "token-a", edgelink.Credentials{
		NodeID: "node-hub-a", NodeSecret: "secret-hub-a", HubURL: "https://hub-a.example",
	})
	if err := svc.listenDevice(devA); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.stopDeviceListen(devA) })

	if err := svc.addHub(context.Background(), hubB.URL, "bob@hub-b.example", "CODE-B", desktopEnvDeviceMacOS); err != nil {
		t.Fatalf("addHub B: %v", err)
	}
	devB := svc.deviceForHub(hubB.URL, desktopEnvDeviceMacOS)
	t.Cleanup(func() {
		svc.stopDeviceListen(devB)
		if devB.link != nil {
			devB.link.stop()
		}
	})
	if len(svc.deviceList()) != 2 {
		t.Fatalf("expected 2 hub registrations, got %d", len(svc.deviceList()))
	}

	// Verify SQLite persistence (no desktop-env.json created).
	if _, err := os.Stat(svc.dbPath()); err != nil {
		t.Fatalf("expected SQLite db at %s: %v", svc.dbPath(), err)
	}
	if _, err := os.Stat(svc.statePath()); !os.IsNotExist(err) {
		t.Fatalf("legacy desktop-env.json must not be written")
	}

	// 2. Verify isolated per-(Hub, User, Bot) workspace directories for same-named bots.
	wsAliceA := svc.botWorkspaceDir(devA, "alice", "shared-bot")
	wsBobA := svc.botWorkspaceDir(devA, "bob", "shared-bot")
	wsBobB := svc.botWorkspaceDir(devB, "bob", "shared-bot")
	if wsAliceA == wsBobA || wsBobA == wsBobB || wsAliceA == wsBobB {
		t.Fatalf("workspace collision: aliceA=%q bobA=%q bobB=%q", wsAliceA, wsBobA, wsBobB)
	}
	if !strings.Contains(filepath.ToSlash(wsAliceA), "node-hub-a/alice/shared-bot") {
		t.Fatalf("unexpected workspace path: %q", wsAliceA)
	}

	// 3. Hub A's bot-1 acquires the physical screen. Hub B's bot-1 (same name!)
	// must be queued (occupied) and Hub B's /view must NOT receive Hub A's screen.
	sessA := postDesktopJSONToken(t, devA.addr(), devA.state.Token, "/v1/desktops/session", map[string]string{"user_id": "alice", "bot_id": "bot-1"})
	t.Cleanup(func() { svc.releaseAll() })
	if sessA["desktop_state"] != "running" || sessA["novnc_url"] == "" {
		t.Fatalf("Hub A session failed: %+v", sessA)
	}
	if ws, _ := sessA["workspace_dir"].(string); !strings.Contains(filepath.ToSlash(ws), "node-hub-a/alice/bot-1") {
		t.Fatalf("Hub A workspace_dir=%q", ws)
	}

	sessB := postDesktopJSONToken(t, devB.addr(), devB.state.Token, "/v1/desktops/session", map[string]string{"user_id": "bob", "bot_id": "bot-1"})
	if sessB["desktop_state"] != "occupied" || sessB["novnc_url"] != "" || sessB["holder"] != "" {
		t.Fatalf("Hub B must be occupied without leaking Hub A holder/url: %+v", sessB)
	}

	viewB := postDesktopJSONToken(t, devB.addr(), devB.state.Token, "/v1/desktops/view", map[string]string{"user_id": "bob", "bot_id": "bot-1"})
	if viewB["novnc_url"] != "" || viewB["desktop_state"] != "occupied" {
		t.Fatalf("cross-Hub /view leaked screen: %+v", viewB)
	}

	// 4. Release Hub A's bot-1 via node-scoped release → Hub B's bot-1 is promoted or can acquire.
	if n := svc.releaseNodeHolds("node-hub-a"); n != 1 {
		t.Fatalf("releaseNodeHolds released %d, want 1", n)
	}

	// 5. Cross-Hub removeHub uses NodeSecret (NOT Hub A's machine token!).
	if err := svc.removeHub(context.Background(), hubB.URL, desktopEnvDeviceMacOS); err != nil {
		t.Fatalf("removeHub B: %v", err)
	}
	if unregisteredNode != "node-hub-b" || unregisteredNodeHdr != "node-hub-b" || unregisteredAuth != "Bearer secret-hub-b" {
		t.Fatalf("cross-Hub unregister used wrong creds: node=%q hdr=%q auth=%q", unregisteredNode, unregisteredNodeHdr, unregisteredAuth)
	}
	if strings.Contains(unregisteredAuth, "hub-a-machine-token") {
		t.Fatalf("Hub A machine token leaked to Hub B!")
	}
}

func TestDesktopEnvStreamHumanIdleRevokeAndBotNonPreemption(t *testing.T) {
	oldIdle := hostStreamHumanIdleTimeout
	oldWarn := hostStreamHumanIdleWarnBefore
	oldBotWin := hostStreamBotActiveWindow
	hostStreamHumanIdleTimeout = 220 * time.Millisecond
	hostStreamHumanIdleWarnBefore = 110 * time.Millisecond
	hostStreamBotActiveWindow = 2 * time.Second
	t.Cleanup(func() {
		hostStreamHumanIdleTimeout = oldIdle
		hostStreamHumanIdleWarnBefore = oldWarn
		hostStreamBotActiveWindow = oldBotWin
	})

	pixels := make([]byte, 64*64*4)
	oldCapture := desktopEnvCaptureViewerFrame
	desktopEnvCaptureViewerFrame = func(*desktopEnvService, int) (desktopEnvViewerFrame, error) {
		return desktopEnvViewerFrame{
			pixels: pixels, width: 64, height: 64, screenW: 64, screenH: 64,
			region: desktop.ShotRegion{Width: 64, Height: 64}, scale: 1,
		}, nil
	}
	t.Cleanup(func() { desktopEnvCaptureViewerFrame = oldCapture })

	app := &App{testHomeDir: t.TempDir(), configCacheValid: true, configCache: corelib.AppConfig{RemoteUserID: "alice"}}
	svc := app.desktopEnv()
	svc.sessions.setHost(&fakeSessionHost{
		can:   true,
		seats: []osSession{{ID: "7", User: "alice", State: "active", Graphical: true, Current: true}},
	})
	rec := &hostStreamRecordingInput{}
	svc.input = rec
	host := desktopEnvTestDevice(t, svc, desktopEnvDeviceMacOS, "desk-token", edgelink.Credentials{})
	if err := svc.listenDevice(host); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.stopDeviceListen(host) })

	out := postDesktopJSON(t, host.addr(), "/v1/desktops/session", map[string]string{"user_id": "alice", "bot_id": "bot-guard"})
	t.Cleanup(func() { svc.releaseAll() })
	page, _ := out["novnc_url"].(string)
	wsURL := strings.Replace(strings.Replace(page, "http://", "ws://", 1), "/view.html", "/stream", 1)

	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))

	// Mark bot as actively driving; human click must be denied (bot_active).
	svc.noteBotActivity("bot-guard")
	_ = conn.WriteJSON(map[string]any{"type": "input", "action": "click", "x": 10, "y": 10, "scale": 1})

	sawDenied, sawWarn, sawRevoked := false, false, false
	for !(sawDenied && sawWarn && sawRevoked) {
		msgType, raw, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("read failed (denied=%v warn=%v revoked=%v): %v", sawDenied, sawWarn, sawRevoked, err)
		}
		if msgType != websocket.TextMessage {
			continue
		}
		var m map[string]any
		if json.Unmarshal(raw, &m) != nil {
			continue
		}
		switch m["type"] {
		case "input_denied":
			if m["reason"] == "bot_active" {
				sawDenied = true
			}
		case "idle_warning":
			sawWarn = true
		case "control_revoked":
			if m["reason"] == "idle_timeout" {
				sawRevoked = true
			}
		}
	}
	if len(rec.clicks) != 0 {
		t.Fatalf("human click should not have preempted active bot: clicks=%v", rec.clicks)
	}
}

func TestDesktopEnvEnrollDeviceOmitsForeignTenantIDCrossHub(t *testing.T) {
	var gotTenant string
	var gotCode string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/edge/desktop-env/enroll" {
			http.NotFound(w, r)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotTenant, _ = body["tenant_id"].(string)
		gotCode, _ = body["code"].(string)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"node_id":     "node-cross-1",
			"node_secret": "secret-cross-1",
		})
	}))
	defer srv.Close()

	app := &App{
		testHomeDir:      t.TempDir(),
		configCacheValid: true,
		configCache: corelib.AppConfig{
			RemoteHubURL:   "https://maclaw.callpro.mn",
			RemoteTenantID: "tenant-callpro",
			RemoteEmail:    "owner@callpro.mn",
			RemoteUserID:   "user-callpro",
		},
	}

	svc := app.desktopEnv()
	t.Cleanup(func() {
		svc.mu.Lock()
		devs := make([]*desktopEnvDevice, 0, len(svc.devices))
		for _, d := range svc.devices {
			devs = append(devs, d)
		}
		svc.mu.Unlock()
		for _, d := range devs {
			if d.link != nil {
				d.link.stop()
			}
			svc.stopDeviceListen(d)
		}
	})
	if err := svc.enrollDevice(context.Background(), srv.URL, "364479@qq.com", " EA7EE800C27B8482 ", desktopEnvDeviceMacOS); err != nil {
		t.Fatalf("enrollDevice cross-hub failed: %v", err)
	}
	if gotTenant != "" {
		t.Fatalf("cross-hub enroll sent foreign tenant_id %q, want empty", gotTenant)
	}
	if gotCode != "EA7EE800C27B8482" {
		t.Fatalf("cross-hub enroll code=%q, want trimmed", gotCode)
	}
}

func TestDesktopEnvScopedBotDoesNotBlockItselfAndTakeoverClearsBotActivity(t *testing.T) {
	resetScreenInputGateForTest()
	t.Cleanup(resetScreenInputGateForTest)

	app := &App{
		testHomeDir:      t.TempDir(),
		configCacheValid: true,
		configCache: corelib.AppConfig{
			RemoteHubURL: "https://hub-a.example",
			RemoteUserID: "u_owner_1",
		},
	}
	svc := app.desktopEnv()
	svc.sessions.setHost(&fakeSessionHost{
		can:   true,
		seats: []osSession{{ID: "1", User: "alice", State: "active", Graphical: true, Current: true}},
	})
	dev := desktopEnvTestDevice(t, svc, desktopEnvDeviceMacOS, "tok-self", edgelink.Credentials{
		NodeID: "node-hub1-abc", NodeSecret: "sec-1", HubURL: "https://hub-a.example",
	})
	if err := svc.listenDevice(dev); err != nil {
		t.Fatalf("listenDevice: %v", err)
	}
	t.Cleanup(func() {
		svc.releaseAll()
		svc.stopDeviceListen(dev)
	})

	// 1. Session acquires the seat and claims desktopScreenInputGate with scopedBotID.
	ens := postDesktopJSONToken(t, dev.addr(), "tok-self", "/v1/desktops/session", map[string]any{
		"user_id": "u_hub_user::desk::bot_1",
	})
	if ens["occupied"] != false {
		t.Fatalf("session failed: %#v", ens)
	}
	scoped1 := scopedBotID(dev, "u_owner_1", "bot_1")
	if !strings.HasPrefix(scoped1, desktopEnvScopedPrefix) {
		t.Fatalf("expected scoped bot id, got %q", scoped1)
	}

	// 2. Same bot calling desktopEnvInputOccupantBlocksBot via device context must NOT block itself.
	reqSame := httptest.NewRequest(http.MethodPost, "/v1/desktops/ctl", nil)
	reqSame = reqSame.WithContext(context.WithValue(reqSame.Context(), desktopEnvDeviceKey{}, dev))
	if msg := svc.desktopEnvInputOccupantBlocksBot(desktopEnvCtlRequest{UserID: "u_hub_user::desk::bot_1"}, reqSame); msg != "" {
		t.Fatalf("owning scoped bot was blocked by itself: %q", msg)
	}
	// A different bot MUST still be blocked.
	if msg := svc.desktopEnvInputOccupantBlocksBot(desktopEnvCtlRequest{UserID: "u_hub_user::desk::bot_2"}, reqSame); !strings.Contains(msg, scoped1) {
		t.Fatalf("different bot was not blocked by %q: got %q", scoped1, msg)
	}

	// 3. Human takeover_begin over HTTP /v1/desktops/ctl must clear botActivelyDriving immediately.
	svc.noteBotActivity(scoped1)
	if !svc.botActivelyDriving(scoped1) {
		t.Fatal("expected botActivelyDriving to be true right after noteBotActivity")
	}
	res := postDesktopJSONToken(t, dev.addr(), "tok-self", "/v1/desktops/ctl", map[string]any{
		"user_id": "u_hub_user::desk::bot_1",
		"request": map[string]any{"op": desktop.CtlTakeoverBegin},
	})
	if res["ok"] != true || res["input_granted"] != true {
		t.Fatalf("takeover_begin unexpected response: %#v", res)
	}
	if svc.botActivelyDriving(scoped1) {
		t.Fatal("expected takeover_begin to clear botActivelyDriving immediately")
	}

	// 4. Unnamed takeover_begin (no user_id/bot_id) on the same device must also clear holder's botActivelyDriving.
	svc.noteBotActivity(scoped1)
	if !svc.botActivelyDriving(scoped1) {
		t.Fatal("expected botActivelyDriving to be true before unnamed takeover_begin")
	}
	resUnnamed := postDesktopJSONToken(t, dev.addr(), "tok-self", "/v1/desktops/ctl", map[string]any{
		"request": map[string]any{"op": desktop.CtlTakeoverBegin},
	})
	if resUnnamed["ok"] != true || resUnnamed["input_granted"] != true {
		t.Fatalf("unnamed takeover_begin unexpected response: %#v", resUnnamed)
	}
	if svc.botActivelyDriving(scoped1) {
		t.Fatal("expected unnamed takeover_begin to clear holder botActivelyDriving immediately")
	}

	// 5. /v1/desktops/bot-prune with unscoped keep_bots must keep the scoped bot,
	//    and /v1/desktops/stop must release the scoped bot and clear desktopScreenInputGate.
	pruned := postDesktopJSONToken(t, dev.addr(), "tok-self", "/v1/desktops/bot-prune", map[string]any{
		"keep_bots": []string{"bot_1"},
	})
	if rel, _ := pruned["released"].([]any); len(rel) != 0 {
		t.Fatalf("prune should have kept scoped bot_1, got released=%#v", pruned["released"])
	}
	stopped := postDesktopJSONToken(t, dev.addr(), "tok-self", "/v1/desktops/stop", map[string]any{
		"user_id": "u_hub_user::desk::bot_1",
	})
	if stopped["released"] != true {
		t.Fatalf("stop should have released scoped bot_1, got %#v", stopped)
	}
	if occ := desktopScreenInputGate.snapshotOccupant(); occ != "" {
		t.Fatalf("expected screen gate cleared after stop, still got %q", occ)
	}
}
