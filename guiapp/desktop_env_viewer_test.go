package guiapp

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/edgelink"
)

// The picture of a registered computer is a page that shows the screen
// scaled, and the picture itself is the PNG under the same ticket. The hub
// proxies the page, so the page asks for the picture by a relative path.
func TestDesktopEnvViewerPageShowsTheScreen(t *testing.T) {
	app := &App{testHomeDir: t.TempDir(), configCacheValid: true, configCache: corelib.AppConfig{RemoteUserID: "alice"}}
	svc := app.desktopEnv()
	// The seat is injected: a test must not depend on the machine it
	// runs on having a signed-in graphical session.
	svc.sessions.setHost(&fakeSessionHost{
		can:   true,
		seats: []osSession{{ID: "7", User: "alice", State: "active", Graphical: true, Current: true}},
	})
	host := desktopEnvTestDevice(t, svc, desktopEnvDeviceMacOS, "desk-token", edgelink.Credentials{})
	if err := svc.listenDevice(host); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.stopDeviceListen(host) })

	out := postDesktopJSON(t, host.addr(), "/v1/desktops/session", map[string]string{"user_id": "alice", "bot_id": "bot-a"})
	page, _ := out["novnc_url"].(string)
	if !strings.Contains(page, "/v1/desktops/frame/") || !strings.HasSuffix(page, "/view.html") {
		t.Fatalf("the session did not publish a viewer page: %q", page)
	}
	resp, err := http.Get(page)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("viewer page status %d type %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	if !strings.Contains(string(body), "frame.png") {
		t.Fatalf("the viewer page does not ask for the picture: %q", string(body))
	}

	picture, err := http.Get(strings.Replace(page, "/view.html", "/frame.png", 1))
	if err != nil {
		t.Fatal(err)
	}
	picture.Body.Close()
	if picture.StatusCode != http.StatusOK || !strings.Contains(picture.Header.Get("Content-Type"), "image/png") {
		t.Fatalf("picture status %d type %q", picture.StatusCode, picture.Header.Get("Content-Type"))
	}
}
