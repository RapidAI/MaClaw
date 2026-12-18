package desktoppool

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

type guiNodeRT func(*http.Request) (*http.Response, error)

func (f guiNodeRT) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// guiComputerNode answers the routes the GUI desktop environment service
// serves (guiapp/desktop_env_devices.go): ensure, session, view, screenshot,
// frame.jpg, app, ctl, stop, bot-release, bot-prune, tunnel/, frame/. The
// picture it publishes is a loopback address on the computer itself, under
// a viewer ticket, and it is a PNG snapshot of the screen.
func guiComputerNode(seen *[]string) *http.Client {
	return &http.Client{Transport: guiNodeRT(func(r *http.Request) (*http.Response, error) {
		*seen = append(*seen, r.Method+" "+r.URL.Path)
		json := func(s string) *http.Response {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(s)),
				Request:    r,
			}
		}
		switch r.URL.Path {
		case "/v1/desktops/ensure":
			return json(`{"status":"running"}`), nil
		case "/v1/desktops/session":
			return json(`{"cdp_url":"http://127.0.0.1:19020/v1/desktops/cdp","display":":gui","novnc_url":"http://127.0.0.1:19020/v1/desktops/frame/tkt-abc/view.html"}`), nil
		case "/v1/desktops/view":
			return json(`{"display":":gui","novnc_url":"http://127.0.0.1:19020/v1/desktops/frame/tkt-abc/view.html?view_only=1","desktop_state":"running","desktop_type":"host"}`), nil
		case "/v1/desktops/screenshot":
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"image/png"}}, Body: io.NopCloser(strings.NewReader("\x89PNG")), Request: r}, nil
		case "/v1/desktops/app", "/v1/desktops/ctl", "/v1/desktops/stop", "/v1/desktops/bot-release", "/v1/desktops/bot-prune", "/v1/desktops/frame.jpg":
			return json(`{"ok":true}`), nil
		default:
			return &http.Response{StatusCode: http.StatusNotFound, Header: http.Header{"Content-Type": []string{"text/plain"}}, Body: io.NopCloser(strings.NewReader("404 page not found")), Request: r}, nil
		}
	})}
}

// A bot whose computer is the owner own registered machine opens its
// desktop on that machine, and the picture the hub publishes points at the
// node, not at the machine loopback address only that machine can reach.
func TestPersonalComputerSessionPublishesTheNodeAddress(t *testing.T) {
	pool := New(&memSettings{}, memDir{})
	var seen []string
	pool.Nodes = func(context.Context, string, string, string) *http.Client {
		return guiComputerNode(&seen)
	}
	pool.NodeOnline = func(context.Context, string, string) bool { return true }
	ctx := context.Background()
	if _, err := pool.AttachOwnedServer(ctx, "tenant-a", "alice", Server{
		Name: "alice-pc", BaseURL: NodeBaseURL("node-gui"), AccessToken: "desk-token", NodeID: "node-gui",
	}); err != nil {
		t.Fatal(err)
	}

	botUser := desktop.BotDesktopUser("alice", "bot_a")
	pinned := WithComputer(ctx, "node-gui")
	session, err := pool.OpenDesktop(pinned, "tenant-a", botUser)
	if err != nil {
		t.Fatalf("open on the registered computer: %v", err)
	}
	if session.NodeID != "node-gui" {
		t.Fatalf("session node = %q", session.NodeID)
	}
	if !strings.Contains(session.Novnc, ".node.invalid/") || !strings.Contains(session.Novnc, "/v1/desktops/frame/tkt-abc/view.html") {
		t.Fatalf("the picture did not move onto the node: %+v", session)
	}
	if strings.Contains(session.Novnc, "127.0.0.1") {
		t.Fatalf("the machine loopback address was published: %+v", session)
	}

	novnc, err := pool.PeekDesktopView(pinned, "tenant-a", botUser)
	if err != nil {
		t.Fatalf("read the published picture: %v", err)
	}
	if !strings.Contains(novnc, ".node.invalid/") || !strings.Contains(novnc, "/v1/desktops/frame/tkt-abc/view.html") {
		t.Fatalf("the view picture did not move onto the node: %q", novnc)
	}

	joined := strings.Join(seen, ",")
	if !strings.Contains(joined, "POST /v1/desktops/ensure") {
		t.Fatalf("the computer was never asked whether it is up: %v", seen)
	}
	if !strings.Contains(joined, "POST /v1/desktops/session") {
		t.Fatalf("no session was opened: %v", seen)
	}
}

func hostScreenPool(t *testing.T, sessionJSON, hostKind string) (*Pool, context.Context) {
	t.Helper()
	pool := New(&memSettings{}, memDir{})
	pool.Nodes = func(context.Context, string, string, string) *http.Client {
		return &http.Client{Transport: guiNodeRT(func(r *http.Request) (*http.Response, error) {
			body := `{"ok":true}`
			if r.URL.Path == "/v1/desktops/session" {
				body = sessionJSON
			}
			if r.URL.Path == "/v1/desktops/ensure" {
				body = `{"status":"running"}`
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
		return "alice-pc", hostKind, "", "windows"
	}
	ctx := context.Background()
	if _, err := pool.AttachOwnedServer(ctx, "tenant-a", "alice", Server{
		Name: "alice-pc", BaseURL: NodeBaseURL("node-gui"), AccessToken: "desk-token", NodeID: "node-gui",
	}); err != nil {
		t.Fatal(err)
	}
	return pool, WithComputer(ctx, "node-gui")
}

func TestOpenDesktopMarksTheHostScreenAndSkipsCDP(t *testing.T) {
	pool, ctx := hostScreenPool(t, `{"cdp_url":"","display":":gui","desktop_state":"running","novnc_url":"http://127.0.0.1:1/v"}`, "gui")
	ctx = WithDesktopKind(ctx, desktop.BotDesktopTypeAndroidTablet)
	session, err := pool.OpenDesktop(ctx, "tenant-a", desktop.BotDesktopUser("alice", "bot_a"))
	if err != nil {
		t.Fatal(err)
	}
	if session.HostKind != "gui" || session.Display != ":gui" || session.CDP != "" || session.LocalCDP != "" {
		t.Fatalf("session %+v", session)
	}
}

func TestOpenDesktopLeavesASimulatorUnmarked(t *testing.T) {
	pool, ctx := hostScreenPool(t, `{"cdp_url":"","display":"AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE","desktop_state":"running"}`, "gui")
	session, err := pool.OpenDesktop(ctx, "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if session.HostKind != "" || session.Display == ":gui" {
		t.Fatalf("simulator took the host marker: %+v", session)
	}
}

func TestOpenDesktopStillRequiresCDPForANumberedDisplay(t *testing.T) {
	pool, ctx := hostScreenPool(t, `{"cdp_url":"","display":":99","desktop_state":"running"}`, "")
	if _, err := pool.OpenDesktop(ctx, "tenant-a", "alice"); err == nil || !strings.Contains(err.Error(), "cdp") {
		t.Fatalf("err=%v", err)
	}
}

func TestOpenDesktopStillRequiresAnAdbSerialForAndroid(t *testing.T) {
	pool, ctx := hostScreenPool(t, `{"cdp_url":"","display":":gui","desktop_state":"running"}`, "")
	ctx = WithDesktopKind(ctx, desktop.BotDesktopTypeAndroidTablet)
	if _, err := pool.OpenDesktop(ctx, "tenant-a", desktop.BotDesktopUser("alice", "bot_a")); err == nil || !strings.Contains(err.Error(), "adb") {
		t.Fatalf("err=%v", err)
	}
	pool, ctx = hostScreenPool(t, `{"cdp_url":"","display":"127.0.0.1:44714","desktop_state":"running"}`, "")
	ctx = WithDesktopKind(ctx, desktop.BotDesktopTypeAndroidTablet)
	session, err := pool.OpenDesktop(ctx, "tenant-a", desktop.BotDesktopUser("alice", "bot_a"))
	if err != nil || session.Display != "127.0.0.1:44714" || session.HostKind != "" || session.CDP != "" {
		t.Fatalf("session %+v err=%v", session, err)
	}
}

func TestPoolCtlForwardsAComputerStepAndRefusesAnUnknownOp(t *testing.T) {
	pool := New(&memSettings{}, memDir{})
	var posted []byte
	hits := 0
	pool.Nodes = func(context.Context, string, string, string) *http.Client {
		return &http.Client{Transport: guiNodeRT(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/v1/desktops/ctl" {
				hits++
				posted, _ = io.ReadAll(r.Body)
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"ok":true}`)),
				Request:    r,
			}, nil
		})}
	}
	pool.NodeOnline = func(context.Context, string, string) bool { return true }
	ctx := context.Background()
	if _, err := pool.AttachOwnedServer(ctx, "tenant-a", "alice", Server{
		Name: "alice-pc", BaseURL: NodeBaseURL("node-gui"), AccessToken: "desk-token", NodeID: "node-gui",
	}); err != nil {
		t.Fatal(err)
	}
	ctx = WithComputer(ctx, "node-gui")
	user := desktop.BotDesktopUser("alice", "bot_a")
	if _, err := pool.Ctl(ctx, "tenant-a", user, ":gui", map[string]any{"op": "mousemove"}); err == nil || hits != 0 {
		t.Fatalf("unknown op err=%v hits=%d", err, hits)
	}
	if _, err := pool.Ctl(ctx, "tenant-a", user, ":gui", map[string]any{
		"op": desktop.CtlComputerStep, "kind": "click", "x": 12, "y": 34, "text": "你好",
	}); err != nil {
		t.Fatal(err)
	}
	if hits != 1 || strings.Contains(string(posted), "mousemove") || strings.Contains(string(posted), "--delay") {
		t.Fatalf("hits %d body %s", hits, posted)
	}
	var body map[string]any
	if err := json.Unmarshal(posted, &body); err != nil {
		t.Fatal(err)
	}
	req, _ := body["request"].(map[string]any)
	if req["op"] != desktop.CtlComputerStep || req["kind"] != "click" || req["text"] != "你好" {
		t.Fatalf("request %#v", req)
	}
	if req["x"] != float64(12) || req["y"] != float64(34) {
		t.Fatalf("coords %#v", req)
	}
	if body["display"] != ":gui" || body["user_id"] != user {
		t.Fatalf("envelope %#v", body)
	}
}

func TestOpenDesktopRefusesAnOccupiedHostSeat(t *testing.T) {
	pool, ctx := hostScreenPool(t, `{"cdp_url":"","display":":gui","desktop_state":"occupied","occupied":true,"holder":"chat"}`, "gui")
	_, err := pool.OpenDesktop(ctx, "tenant-a", "alice")
	if err == nil || !strings.Contains(err.Error(), "chat") {
		t.Fatalf("err=%v", err)
	}
}
