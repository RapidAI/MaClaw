package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
	"github.com/RapidAI/CodeClaw/hub/internal/desktoppool"
)

// deviceKindSettings is the system settings store the bot record lives in.
type deviceKindSettings struct {
	mu    sync.Mutex
	value string
}

func (m *deviceKindSettings) Get(context.Context, string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.value == "" {
		return "", context.Canceled
	}
	return m.value, nil
}

func (m *deviceKindSettings) Set(_ context.Context, _, valueJSON string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.value = valueJSON
	return nil
}

// poolSettings serves the desktop pool record. It ignores writes: the pool
// record and the bot record live in different stores.
type poolSettings struct {
	value string
}

func (m poolSettings) Get(context.Context, string) (string, error) { return m.value, nil }
func (m poolSettings) Set(context.Context, string, string) error   { return nil }

// androidTabletBot is a bot record with an android tablet of its own.
const androidTabletBot = `{"base_url":"http://srv.example","admin_secret":"secret","bots":[{"id":"bot_tablet","name":"tablet","instance_id":"inst_1","owner_user_id":"alice","desktop_mode":"isolated","desktop_type":"android_tablet"}]}`

// androidTabletService is a desktop service that answers a session call
// with a redroid adb serial and no browser.
func androidTabletService(t *testing.T, body *map[string]any) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"cdp_url":"","display":"127.0.0.1:44714","novnc_url":"http://127.0.0.1:6080/vnc.html"}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func androidTabletPool(t *testing.T, srv *httptest.Server) *desktoppool.Pool {
	t.Helper()
	record := `{"servers":[{"id":"srv_1","name":"desktop","base_url":"` + srv.URL + `","access_token":"tok","image":"maclaw-desktop"}],"assignments":[{"id":"a1","scope":"user","target_id":"alice","server_id":"srv_1"}]}`
	pool := desktoppool.New(poolSettings{value: record}, nil)
	pool.HTTP = srv.Client()
	return pool
}

// A tablet bot drives its own redroid container. The kind is on the bot
// record, so the session call carries it and desktopd opens that device
// instead of the owner's Linux screen.
func TestPostDesktopSessionOpensTheBotAndroidDevice(t *testing.T) {
	settings := &deviceKindSettings{value: androidTabletBot}
	svc := botmgmt.NewService(settings)
	var body map[string]any
	srv := androidTabletService(t, &body)
	pool := androidTabletPool(t, srv)

	t.Setenv("MACLAW_DESKTOP_API_TOKEN", "desk-token")
	user := desktop.BotDesktopUser("alice", "bot_tablet")
	req := httptest.NewRequest(http.MethodPost, "/api/v1/desktop-services/session", strings.NewReader(`{"tenant_id":"tenant","user_id":"`+user+`"}`))
	req.Header.Set("Authorization", "Bearer desk-token")
	rec := httptest.NewRecorder()
	PostDesktopSessionHandler(pool, svc)(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
	if body["desktop_type"] != desktop.BotDesktopTypeAndroidTablet {
		t.Fatalf("the session call did not name the device: %v", body)
	}
	if body["user_id"] != user {
		t.Fatalf("the session call named another desktop: %v", body)
	}
	var reply map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	if reply["display"] != "127.0.0.1:44714" {
		t.Fatalf("the session answered with another screen: %v", reply)
	}
	if reply["cdp_url"] != "" {
		t.Fatalf("an android device handed out a browser: %v", reply)
	}
	if reply["desktop_type"] != desktop.BotDesktopTypeAndroidTablet {
		t.Fatalf("the session did not name the device: %v", reply)
	}
}

// The owner's own desktop is not a bot device. It keeps the Linux screen
// and its browser.
func TestPostDesktopSessionKeepsTheLinuxScreenForAnOwnerDesktop(t *testing.T) {
	settings := &deviceKindSettings{value: androidTabletBot}
	svc := botmgmt.NewService(settings)
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"cdp_url":"http://127.0.0.1:9222","display":":22"}`))
	}))
	defer srv.Close()
	pool := androidTabletPool(t, srv)

	t.Setenv("MACLAW_DESKTOP_API_TOKEN", "desk-token")
	req := httptest.NewRequest(http.MethodPost, "/api/v1/desktop-services/session", strings.NewReader(`{"tenant_id":"tenant","user_id":"alice"}`))
	req.Header.Set("Authorization", "Bearer desk-token")
	rec := httptest.NewRecorder()
	PostDesktopSessionHandler(pool, svc)(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
	if _, named := body["desktop_type"]; named {
		t.Fatalf("the owner's desktop was named as a device: %v", body)
	}
	var reply map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	if reply["display"] != ":22" || reply["cdp_url"] != "http://127.0.0.1:9222" {
		t.Fatalf("the owner's desktop lost its browser: %v", reply)
	}
}

// The device of a bot is read from the bot record, not from the caller.
func TestDesktopDeviceContextNamesTheBotDevice(t *testing.T) {
	settings := &deviceKindSettings{value: androidTabletBot}
	svc := botmgmt.NewService(settings)
	user := desktop.BotDesktopUser("alice", "bot_tablet")

	ctx, kind := desktopDeviceContext(context.Background(), []*botmgmt.Service{svc}, "tenant", user)
	if kind != desktop.BotDesktopTypeAndroidTablet {
		t.Fatalf("kind %q", kind)
	}
	if got := desktoppool.DesktopKindOf(ctx); got != desktop.BotDesktopTypeAndroidTablet {
		t.Fatalf("the context did not carry the device: %q", got)
	}

	// The owner's own desktop is not a bot device: no kind, so the pool
	// opens the Linux screen as before.
	ctx, kind = desktopDeviceContext(context.Background(), []*botmgmt.Service{svc}, "tenant", "alice")
	if kind != "" || desktoppool.DesktopKindOf(ctx) != "" {
		t.Fatalf("the owner desktop was named as a device: %q", kind)
	}
}

func TestHostScreenSessionSkipsCDPEvenWithAnEdgeOrigin(t *testing.T) {
	t.Setenv("HUB_EDGE_NODES", "on")
	ctx := context.WithValue(context.Background(), edgeOriginKey{}, "https://hub.example")
	host := desktoppool.DesktopSession{
		HostKind: "gui", Display: ":gui", NodeID: "node-gui",
		CDP: "http://10.0.0.8:9222", LocalCDP: "http://10.0.0.8:9222",
	}
	cdp, err := desktopSessionBrowserCDP(ctx, "tenant", "alice::desk::bot_a", host)
	if err != nil || cdp != "" {
		t.Fatalf("host cdp %q err %v", cdp, err)
	}
	linux := desktoppool.DesktopSession{Display: ":22", NodeID: "node-linux", CDP: "http://10.0.0.8:9222"}
	if _, err := desktopSessionBrowserCDP(ctx, "tenant", "alice", linux); err == nil {
		t.Fatal("a numbered display skipped the CDP relay")
	}
}

func TestDesktopDeviceContextAndCDPSkipForWindows(t *testing.T) {
	t.Setenv("HUB_EDGE_NODES", "on")
	const windowsBot = `{"base_url":"http://srv.example","admin_secret":"secret","bots":[{"id":"bot_win","name":"win","instance_id":"inst_1","owner_user_id":"alice","desktop_mode":"isolated","desktop_type":"windows"}]}`
	svc := botmgmt.NewService(&deviceKindSettings{value: windowsBot})
	user := desktop.BotDesktopUser("alice", "bot_win")

	ctx, kind := desktopDeviceContext(context.Background(), []*botmgmt.Service{svc}, "tenant", user)
	if kind != desktop.BotDesktopTypeWindows {
		t.Fatalf("kind = %q, want %q", kind, desktop.BotDesktopTypeWindows)
	}
	if got := desktoppool.DesktopKindOf(ctx); got != desktop.BotDesktopTypeWindows {
		t.Fatalf("context kind = %q, want %q", got, desktop.BotDesktopTypeWindows)
	}

	ctx = context.WithValue(ctx, edgeOriginKey{}, "https://hub.example")
	winSession := desktoppool.DesktopSession{Display: "vnc", NodeID: "node-linux"}
	cdp, err := desktopSessionBrowserCDP(ctx, "tenant", user, winSession)
	if err != nil || cdp != "" {
		t.Fatalf("windows cdp = %q err = %v", cdp, err)
	}
}

func TestPostDesktopSessionHostScreenOmitsTheFakeCDP(t *testing.T) {
	t.Setenv("MACLAW_DESKTOP_API_TOKEN", "desk-token")
	t.Setenv("HUB_EDGE_NODES", "on")
	pool := desktoppool.New(&deviceKindSettings{}, nil)
	pool.Nodes = func(context.Context, string, string, string) *http.Client {
		return &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			body := `{"ok":true}`
			if r.URL.Path == "/v1/desktops/ensure" {
				body = `{"status":"running"}`
			}
			if r.URL.Path == "/v1/desktops/session" {
				body = `{"cdp_url":"http://127.0.0.1:9/v1/desktops/cdp","display":":gui","desktop_state":"running"}`
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(body)),
				Request:    r,
			}, nil
		})}
	}
	pool.NodeOnline = func(context.Context, string, string) bool { return true }
	pool.NodeInfo = func(context.Context, string, string) (string, string, string, string) {
		return "alice-pc", "gui", "", "windows"
	}
	if _, err := pool.AttachOwnedServer(context.Background(), "tenant", "alice", desktoppool.Server{
		Name: "alice-pc", BaseURL: desktoppool.NodeBaseURL("node-gui"), AccessToken: "desk-token", NodeID: "node-gui",
	}); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/desktop-services/session", strings.NewReader(`{"tenant_id":"tenant","user_id":"alice"}`))
	req.Header.Set("Authorization", "Bearer desk-token")
	req.Host = "hub.example"
	rec := httptest.NewRecorder()
	PostDesktopSessionHandler(pool, nil)(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "127.0.0.1:9") || strings.Contains(rec.Body.String(), "/v1/desktops/cdp") {
		t.Fatalf("fake cdp leaked: %s", rec.Body.String())
	}
	var reply map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	if reply["host_kind"] != "gui" || reply["display"] != ":gui" || reply["cdp_url"] != "" {
		t.Fatalf("reply %#v", reply)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// A redroid session answers with an adb serial. An X display is not one.
func TestDesktopSessionIsAndroid(t *testing.T) {
	if !desktopSessionIsAndroid(desktoppool.DesktopSession{Display: "127.0.0.1:44714"}) {
		t.Fatal("an adb serial was not read as an android session")
	}
	if desktopSessionIsAndroid(desktoppool.DesktopSession{Display: ":22"}) {
		t.Fatal("an X display was read as an android session")
	}
}
