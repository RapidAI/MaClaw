package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/botlog"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
	"github.com/RapidAI/CodeClaw/hub/internal/desktoppool"
	"github.com/RapidAI/CodeClaw/hub/internal/upstream"
)

// desktopFrameFake answers desktopd's view and ctl routes. The view state
// and the screen capture are set per test; every hit is recorded so a test
// can prove the route never started the container.
type desktopFrameFake struct {
	mu              sync.Mutex
	hits            []string
	state           string
	novnc           string
	ctlBody         map[string]any
	ctlStatus       int
	ctlCalls        []map[string]any
	holdSession     chan struct{}
	sessionStarted  chan struct{}
	sessionCanceled chan struct{}
}

func (f *desktopFrameFake) hit(path string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hits = append(f.hits, path)
}

func (f *desktopFrameFake) handler(w http.ResponseWriter, r *http.Request) {
	f.hit(r.URL.Path)
	switch r.URL.Path {
	case "/v1/desktops/session":
		if f.sessionStarted != nil {
			select {
			case <-f.sessionStarted:
			default:
				close(f.sessionStarted)
			}
		}
		if f.holdSession != nil {
			select {
			case <-f.holdSession:
			case <-r.Context().Done():
				if f.sessionCanceled != nil {
					close(f.sessionCanceled)
				}
				http.Error(w, "canceled", http.StatusGatewayTimeout)
				return
			}
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"display":"127.0.0.1:34567","desktop_state":"running"}`))
	case "/v1/desktops/view":
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"novnc_url":"` + f.novnc + `","desktop_state":"` + f.state + `"}`))
	case "/v1/desktops/ctl":
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.ctlCalls = append(f.ctlCalls, body)
		status := f.ctlStatus
		ctlBody := f.ctlBody
		f.mu.Unlock()
		if status == 0 {
			status = http.StatusOK
		}
		w.WriteHeader(status)
		out, _ := json.Marshal(ctlBody)
		_, _ = w.Write(out)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (f *desktopFrameFake) lastCtl() map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.ctlCalls) == 0 {
		return nil
	}
	return f.ctlCalls[len(f.ctlCalls)-1]
}

func newDesktopFrameTestPool(t *testing.T, fake *desktopFrameFake) *desktoppool.Pool {
	t.Helper()
	settings := newDesktopSettingsMem()
	pool := desktoppool.New(settings, nil)
	dockerd := httptest.NewServer(http.HandlerFunc(fake.handler))
	t.Cleanup(dockerd.Close)
	server, err := pool.CreateServer(t.Context(), "tenant-a", desktoppool.Server{
		Name: "lab", BaseURL: dockerd.URL, AccessToken: "desk-key",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.CreateAssignment(t.Context(), "tenant-a", desktoppool.Assignment{Scope: desktoppool.ScopeGlobal, ServerID: server.ID}); err != nil {
		t.Fatal(err)
	}
	return pool
}

func newDesktopFrameBotService(t *testing.T, botID, desktopType string) *botmgmt.Service {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"bots": []botmgmt.Bot{{
			ID: botID, Name: "phone", InstanceID: "inst_" + botID, OwnerUserID: "alice",
			DesktopMode: desktop.BotDesktopModeIsolated, DesktopType: desktopType,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	settings := newDesktopSettingsMem()
	if err := settings.Set(t.Context(), "tenant:tenant-a:bot_management", string(raw)); err != nil {
		t.Fatal(err)
	}
	return botmgmt.NewService(settings)
}

func desktopFrameRequest(t *testing.T, pool *desktoppool.Pool, bots *botmgmt.Service, botID string) *httptest.ResponseRecorder {
	t.Helper()
	authn := fakeVEMachineAuth{token: "viewer-token", viewer: &auth.ViewerPrincipal{TenantID: "tenant-a", UserID: "alice"}}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/bots/"+botID+"/desktop/frame", strings.NewReader(`{}`))
	req.SetPathValue("id", botID)
	req.Header.Set("Authorization", "Bearer viewer-token")
	rec := httptest.NewRecorder()
	PostBotDesktopFrameHandler(pool, bots, authn).ServeHTTP(rec, req)
	return rec
}

// Human input rides the same ownership and android-only checks as the
// frame route; the request travels to desktopd as one ctl op.
func TestDesktopInputRoutesTheTouchAndRefusesLinux(t *testing.T) {
	fake := &desktopFrameFake{
		state:   "running",
		ctlBody: map[string]any{"ok": true, "desktop_type": desktop.BotDesktopTypeAndroidPhone, "action": "tap"},
	}
	pool := newDesktopFrameTestPool(t, fake)
	bots := newDesktopFrameBotService(t, "bot_phone", desktop.BotDesktopTypeAndroidPhone)

	authn := fakeVEMachineAuth{token: "viewer-token", viewer: &auth.ViewerPrincipal{TenantID: "tenant-a", UserID: "alice"}}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/bots/bot_phone/desktop/input", strings.NewReader(`{"action":"tap","x":120,"y":300}`))
	req.SetPathValue("id", "bot_phone")
	req.Header.Set("Authorization", "Bearer viewer-token")
	rec := httptest.NewRecorder()
	PostBotDesktopInputHandler(pool, bots, authn).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d %s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out["ok"] != true || out["action"] != "tap" {
		t.Fatalf("input answer %#v", out)
	}

	// A Linux bot has the noVNC takeover lane and is refused here.
	fakeLinux := &desktopFrameFake{}
	poolLinux := newDesktopFrameTestPool(t, fakeLinux)
	botsLinux := newDesktopFrameBotService(t, "bot_linux", "")
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/bots/bot_linux/desktop/input", strings.NewReader(`{"action":"tap","x":1,"y":2}`))
	req2.SetPathValue("id", "bot_linux")
	req2.Header.Set("Authorization", "Bearer viewer-token")
	rec2 := httptest.NewRecorder()
	PostBotDesktopInputHandler(poolLinux, botsLinux, authn).ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusBadRequest {
		t.Fatalf("linux bot status %d %s", rec2.Code, rec2.Body.String())
	}
	if len(fakeLinux.hits) != 0 {
		t.Fatalf("linux bot reached desktopd via %v", fakeLinux.hits)
	}
	t.Logf("phone tap status=%d action=%v; linux status=%d desktopd_calls=%d", rec.Code, out["action"], rec2.Code, len(fakeLinux.hits))
}

// Keys a client smuggles into the input body never reach the desktop
// service: the route keeps only the named action's own fields.
func TestDesktopInputDropsSmuggledKeys(t *testing.T) {
	fake := &desktopFrameFake{
		state:   "running",
		ctlBody: map[string]any{"ok": true, "action": "tap"},
	}
	pool := newDesktopFrameTestPool(t, fake)
	bots := newDesktopFrameBotService(t, "bot_phone", desktop.BotDesktopTypeAndroidPhone)

	authn := fakeVEMachineAuth{token: "viewer-token", viewer: &auth.ViewerPrincipal{TenantID: "tenant-a", UserID: "alice"}}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/bots/bot_phone/desktop/input",
		strings.NewReader(`{"action":"tap","x":120,"y":300,"orientation":"portrait","capture":true,"text":"evil"}`))
	req.SetPathValue("id", "bot_phone")
	req.Header.Set("Authorization", "Bearer viewer-token")
	rec := httptest.NewRecorder()
	PostBotDesktopInputHandler(pool, bots, authn).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d %s", rec.Code, rec.Body.String())
	}
	// pool.Ctl wraps the request: the inner map is what desktopd's handler
	// receives.
	outer := fake.lastCtl()
	if outer == nil {
		t.Fatalf("desktopd saw no ctl call")
	}
	ctl, _ := outer["request"].(map[string]any)
	if ctl == nil {
		t.Fatalf("forwarded body has no request: %#v", outer)
	}
	for _, smuggled := range []string{"orientation", "capture", "text"} {
		if _, exists := ctl[smuggled]; exists {
			t.Fatalf("smuggled key %q reached desktopd: %#v", smuggled, ctl)
		}
	}
	if ctl["op"] != desktop.CtlAndroidInput || ctl["action"] != "tap" {
		t.Fatalf("forwarded request %#v", ctl)
	}
	x, _ := ctl["x"].(float64)
	y, _ := ctl["y"].(float64)
	if x != 120 || y != 300 {
		t.Fatalf("tap coordinates lost: %#v", ctl)
	}
}

// A Linux bot has the noVNC stage; the frame route refuses it outright.
func TestDesktopFrameRefusesALinuxBot(t *testing.T) {
	fake := &desktopFrameFake{}
	pool := newDesktopFrameTestPool(t, fake)
	bots := newDesktopFrameBotService(t, "bot_linux", "")
	rec := desktopFrameRequest(t, pool, bots, "bot_linux")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status %d %s", rec.Code, rec.Body.String())
	}
	if len(fake.hits) != 0 {
		t.Fatalf("linux bot reached desktopd via %v", fake.hits)
	}
}

// adb_not_ready is a container that is already up. The frame route must
// retry OpenSession and then capture. A stopped container stays asleep
// and must not open a session.
func TestDesktopFrameRetriesOpenWhenADBNotReady(t *testing.T) {
	fake := &desktopFrameFake{
		state: "adb_not_ready",
		ctlBody: map[string]any{
			"ok": true, "mime": "image/jpeg", "image_base64": "aGVsbG8=",
			"width": 1080, "height": 2400,
		},
	}
	pool := newDesktopFrameTestPool(t, fake)
	bots := newDesktopFrameBotService(t, "bot_phone", desktop.BotDesktopTypeAndroidPhone)
	rec := desktopFrameRequest(t, pool, bots, "bot_phone")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d %s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out["desktop_state"] != "running" || out["image_base64"] != "aGVsbG8=" || out["mime"] != "image/jpeg" {
		t.Fatalf("frame body %#v", out)
	}
	ctl, _ := fake.lastCtl()["request"].(map[string]any)
	if _, has := ctl["format"]; has {
		t.Fatalf("the viewer frame request still asks for a format: %#v", ctl)
	}
	if _, has := ctl["quality"]; has {
		t.Fatalf("the viewer frame request still asks for a quality: %#v", ctl)
	}
	joined := strings.Join(fake.hits, " ")
	if !strings.Contains(joined, "/v1/desktops/session") || !strings.Contains(joined, "/v1/desktops/ctl") {
		t.Fatalf("adb-not-ready frame hits %v", fake.hits)
	}
}

// The frame poll's own deadline must not cancel the open. A first boot can
// outlive that 30s call; the retry has to find the session already up.
func TestDesktopFrameOpenOutlivesThePoll(t *testing.T) {
	fake := &desktopFrameFake{
		state:           "adb_not_ready",
		holdSession:     make(chan struct{}),
		sessionStarted:  make(chan struct{}),
		sessionCanceled: make(chan struct{}),
	}
	pool := newDesktopFrameTestPool(t, fake)
	bots := newDesktopFrameBotService(t, "bot_phone", desktop.BotDesktopTypeAndroidPhone)
	authn := fakeVEMachineAuth{token: "viewer-token", viewer: &auth.ViewerPrincipal{TenantID: "tenant-a", UserID: "alice"}}
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodPost, "/api/v1/bots/bot_phone/desktop/frame", strings.NewReader(`{}`)).WithContext(ctx)
	req.SetPathValue("id", "bot_phone")
	req.Header.Set("Authorization", "Bearer viewer-token")
	done := make(chan struct{})
	go func() {
		defer close(done)
		PostBotDesktopFrameHandler(pool, bots, authn).ServeHTTP(httptest.NewRecorder(), req)
	}()
	select {
	case <-fake.sessionStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("frame route did not open a session")
	}
	cancel()
	select {
	case <-fake.sessionCanceled:
		t.Fatal("poll cancel aborted the adb retry")
	case <-time.After(150 * time.Millisecond):
	}
	close(fake.holdSession)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("frame route did not finish after the open")
	}
}

// An asleep container answers its typed state and never starts.
func TestDesktopFrameAnswersAsleepWithoutStarting(t *testing.T) {
	fake := &desktopFrameFake{state: "asleep"}
	pool := newDesktopFrameTestPool(t, fake)
	bots := newDesktopFrameBotService(t, "bot_phone", desktop.BotDesktopTypeAndroidPhone)
	rec := desktopFrameRequest(t, pool, bots, "bot_phone")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d %s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out["desktop_state"] != "asleep" || out["desktop_type"] != desktop.BotDesktopTypeAndroidPhone {
		t.Fatalf("asleep body %#v", out)
	}
	for _, hit := range fake.hits {
		if hit == "/v1/desktops/ctl" {
			t.Fatalf("asleep read still captured: %v", fake.hits)
		}
	}
}

// A running redroid screen answers the screencap with the device facts.
func TestDesktopFrameCarriesTheDeviceFacts(t *testing.T) {
	fake := &desktopFrameFake{
		state: "running",
		ctlBody: map[string]any{
			"ok": true, "desktop_type": desktop.BotDesktopTypeAndroidPhone,
			"device": "phone", "device_name": "手机",
			"orientation": "portrait", "orientation_name": "竖屏",
			"width": 1080, "height": 2400, "scale": 1.0,
			"display": "127.0.0.1:34567",
			"mime":    "image/jpeg", "image_base64": "aGVsbG8=",
		},
	}
	pool := newDesktopFrameTestPool(t, fake)
	bots := newDesktopFrameBotService(t, "bot_phone", desktop.BotDesktopTypeAndroidPhone)
	rec := desktopFrameRequest(t, pool, bots, "bot_phone")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d %s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out["image_base64"] != "aGVsbG8=" || out["mime"] != "image/jpeg" || out["desktop_state"] != "running" || out["width"] != float64(1080) {
		t.Fatalf("frame body %#v", out)
	}
}

// A failed /desktop/frame names the bot, the status Hub answered, how long
// it took, and the bytes against the response cap. The picture and any
// token the upstream error quotes stay out of that line.
func TestDesktopFrameFailureLogsStatusDurationAndBytes(t *testing.T) {
	secret := "sk-frame-test-secret"
	picture := "iVBORw0KGgoAAAANSUhEUgAAAAEAAAAB"
	fake := &desktopFrameFake{
		state:     "running",
		ctlStatus: http.StatusBadGateway,
		ctlBody: map[string]any{
			"error":        "screencap failed token=" + secret,
			"image_base64": picture,
		},
	}
	pool := newDesktopFrameTestPool(t, fake)
	bots := newDesktopFrameBotService(t, "bot_tablet", desktop.BotDesktopTypeAndroidTablet)
	dir := t.TempDir()
	t.Setenv("MACLAW_BOT_LOG_DIR", dir)

	rec := desktopFrameRequest(t, pool, bots, "bot_tablet")
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status %d %s", rec.Code, rec.Body.String())
	}
	raw, err := os.ReadFile(filepath.Join(dir, "bot_tablet.log"))
	if err != nil {
		t.Fatal(err)
	}
	line := string(raw)
	for _, want := range []string{
		"stage=hub.desktop_frame",
		"bot=bot_tablet",
		"status=" + fmt.Sprint(http.StatusBadGateway),
		"dur_ms=",
		"bytes=" + fmt.Sprint(rec.Body.Len()),
		"limit=" + fmt.Sprint(desktopFrameResponseLimit),
	} {
		if !strings.Contains(line, want) {
			t.Fatalf("log %q missing %q", line, want)
		}
	}
	if strings.Contains(line, secret) || strings.Contains(line, picture) || strings.Contains(line, "image_base64") || strings.Contains(line, "Bearer") {
		t.Fatalf("log leaked a secret or the picture: %s", line)
	}
	if desktopFrameResponseLimit < 1<<20+1_200_000 {
		t.Fatalf("frame response limit %d", desktopFrameResponseLimit)
	}
	// A success does not append another failure line.
	okFake := &desktopFrameFake{state: "running", ctlBody: map[string]any{"ok": true, "mime": "image/jpeg", "image_base64": "aGVsbG8="}}
	okPool := newDesktopFrameTestPool(t, okFake)
	okBots := newDesktopFrameBotService(t, "bot_tablet_ok", desktop.BotDesktopTypeAndroidTablet)
	if rec := desktopFrameRequest(t, okPool, okBots, "bot_tablet_ok"); rec.Code != http.StatusOK {
		t.Fatalf("success status %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "bot_tablet_ok.log")); !os.IsNotExist(err) {
		t.Fatalf("success wrote a frame log: %v", err)
	}
}

func TestDesktopFrameLogErrDropsSecrets(t *testing.T) {
	err := upstream.NewStatusError(desktoppool.ErrService, http.StatusBadGateway, []byte(`{"error":"Bearer sk-live image_base64=AAAA"}`))
	got := desktopFrameLogErr(err)
	if got == nil || strings.Contains(got.Error(), "sk-live") || strings.Contains(got.Error(), "AAAA") || strings.Contains(got.Error(), "Bearer") {
		t.Fatalf("log err %v", got)
	}
	_ = botlog.Host("http://hub.example")
}

// The viewer sends the token of the picture it holds. The token must
// reach desktopd, and a screen that did not change must come back without
// the picture. A client that knows nothing about the token (the mobile
// app) sends no body and still gets every picture.
func TestDesktopFrameForwardsTheFrameToken(t *testing.T) {
	fake := &desktopFrameFake{
		state: "running",
		ctlBody: map[string]any{
			"ok": true, "mime": "image/jpeg", "unchanged": true, "frame_token": "tok-1",
			"frame_state": "live", "width": 1080, "height": 2400,
		},
	}
	pool := newDesktopFrameTestPool(t, fake)
	bots := newDesktopFrameBotService(t, "bot_phone", desktop.BotDesktopTypeAndroidPhone)
	authn := fakeVEMachineAuth{token: "viewer-token", viewer: &auth.ViewerPrincipal{TenantID: "tenant-a", UserID: "alice"}}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/bots/bot_phone/desktop/frame",
		strings.NewReader(`{"frame_token":"tok-1"}`))
	req.SetPathValue("id", "bot_phone")
	req.Header.Set("Authorization", "Bearer viewer-token")
	rec := httptest.NewRecorder()
	PostBotDesktopFrameHandler(pool, bots, authn).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d %s", rec.Code, rec.Body.String())
	}

	outer := fake.lastCtl()
	if outer == nil {
		t.Fatal("desktopd saw no ctl call")
	}
	ctl, _ := outer["request"].(map[string]any)
	if ctl == nil {
		t.Fatalf("forwarded body has no request: %#v", outer)
	}
	if ctl["frame_token"] != "tok-1" {
		t.Fatalf("the frame token did not reach desktopd: %#v", ctl)
	}

	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out["unchanged"] != true {
		t.Fatalf("the unchanged answer did not reach the viewer: %#v", out)
	}
	if _, exists := out["image_base64"]; exists {
		t.Fatalf("an unchanged screen was sent again: %#v", out)
	}
	if out["frame_state"] != "live" {
		t.Fatalf("frame_state %#v", out["frame_state"])
	}

	// A client that sends no body still gets the picture.
	fake.ctlBody = map[string]any{
		"ok": true, "mime": "image/jpeg", "image_base64": "aGVsbG8=", "frame_token": "tok-2",
	}
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/bots/bot_phone/desktop/frame", nil)
	req2.SetPathValue("id", "bot_phone")
	req2.Header.Set("Authorization", "Bearer viewer-token")
	rec2 := httptest.NewRecorder()
	PostBotDesktopFrameHandler(pool, bots, authn).ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("status %d %s", rec2.Code, rec2.Body.String())
	}
	outer2 := fake.lastCtl()
	ctl2, _ := outer2["request"].(map[string]any)
	if _, exists := ctl2["frame_token"]; exists {
		t.Fatalf("a body-less request sent a frame token: %#v", ctl2)
	}
	var out2 map[string]any
	if err := json.Unmarshal(rec2.Body.Bytes(), &out2); err != nil {
		t.Fatal(err)
	}
	if picture, _ := out2["image_base64"].(string); picture == "" {
		t.Fatalf("a body-less request got no picture: %#v", out2)
	}
}

// The router returns its mux unchanged and registers the frame route
// plainly, so nothing may drain the body before the handler reads it. This
// posts through a mux registered the same way.
func TestDesktopFrameTokenSurvivesTheMux(t *testing.T) {
	fake := &desktopFrameFake{
		state: "running",
		ctlBody: map[string]any{
			"ok": true, "mime": "image/jpeg", "unchanged": true, "frame_token": "tok-9",
			"frame_state": "live", "width": 1080, "height": 2400,
		},
	}
	pool := newDesktopFrameTestPool(t, fake)
	bots := newDesktopFrameBotService(t, "bot_phone", desktop.BotDesktopTypeAndroidPhone)
	authn := fakeVEMachineAuth{token: "viewer-token", viewer: &auth.ViewerPrincipal{TenantID: "tenant-a", UserID: "alice"}}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/bots/{id}/desktop/frame", PostBotDesktopFrameHandler(pool, bots, authn))

	req := httptest.NewRequest(http.MethodPost, "/api/v1/bots/bot_phone/desktop/frame",
		strings.NewReader(`{"frame_token":"tok-9"}`))
	req.Header.Set("Authorization", "Bearer viewer-token")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d %s", rec.Code, rec.Body.String())
	}
	outer := fake.lastCtl()
	if outer == nil {
		t.Fatal("desktopd saw no ctl call")
	}
	ctl, _ := outer["request"].(map[string]any)
	if ctl == nil {
		t.Fatalf("forwarded body has no request: %#v", outer)
	}
	if ctl["frame_token"] != "tok-9" {
		t.Fatalf("the frame token did not reach desktopd through the mux: %#v", ctl)
	}
}
