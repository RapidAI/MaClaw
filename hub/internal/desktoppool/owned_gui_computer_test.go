package desktoppool

import (
	"context"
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
