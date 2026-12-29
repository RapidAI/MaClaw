package guiapp

import (
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
	if !strings.Contains(string(body), "live?") && !strings.Contains(string(body), "frame.png") {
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

func TestDesktopEnvViewerPointMapsPicturePixels(t *testing.T) {
	x, y := desktopEnvViewerPoint(200, 100, 2, 10, 20)
	if x != 110 || y != 70 {
		t.Fatalf("screen point %d,%d", x, y)
	}
	if delta := desktopEnvViewerDelta(50, 2); delta != 25 {
		t.Fatalf("delta %d", delta)
	}
	if keys := strings.Join(desktopEnvViewerKeys("ctrl+c"), " "); keys != "ctrl c" {
		t.Fatalf("chord %q", keys)
	}
	if desktopEnvViewerKeys("  ") != nil {
		t.Fatal("empty chord")
	}
	x, y = desktopEnvViewerPoint(8, 9, 0, 0, 0)
	if x != 8 || y != 9 {
		t.Fatalf("missing scale %d,%d", x, y)
	}
}

// desktopEnvRecordingInput records clicks and keystrokes instead of
// driving the real pointer and keyboard.
type desktopEnvRecordingInput struct {
	clicks [][2]int
	typed  []string
	keys   [][]string
}

func (r *desktopEnvRecordingInput) Click(x, y int) error {
	r.clicks = append(r.clicks, [2]int{x, y})
	return nil
}

func (r *desktopEnvRecordingInput) RightClick(int, int) error  { return nil }
func (r *desktopEnvRecordingInput) DoubleClick(int, int) error { return nil }
func (r *desktopEnvRecordingInput) Type(text string) error {
	r.typed = append(r.typed, text)
	return nil
}
func (r *desktopEnvRecordingInput) KeyCombo(keys ...string) error {
	r.keys = append(r.keys, append([]string(nil), keys...))
	return nil
}
func (r *desktopEnvRecordingInput) Scroll(int, int, int, int) error   { return nil }
func (r *desktopEnvRecordingInput) DragDrop(int, int, int, int) error { return nil }
func (r *desktopEnvRecordingInput) Move(int, int) error                 { return nil }
func (r *desktopEnvRecordingInput) DragPath([][2]int) error             { return nil }

func TestDesktopEnvHostViewerFollowsTheScreen(t *testing.T) {
	app := &App{testHomeDir: t.TempDir(), configCacheValid: true, configCache: corelib.AppConfig{RemoteUserID: "alice"}}
	svc := app.desktopEnv()
	svc.sessions.setHost(&fakeSessionHost{
		can:   true,
		seats: []osSession{{ID: "7", User: "alice", State: "active", Graphical: true, Current: true}},
	})
	recorded := &desktopEnvRecordingInput{}
	svc.input = recorded
	host := desktopEnvTestDevice(t, svc, desktopEnvDeviceMacOS, "desk-token", edgelink.Credentials{})
	if err := svc.listenDevice(host); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.stopDeviceListen(host) })

	out := postDesktopJSON(t, host.addr(), "/v1/desktops/session", map[string]string{"user_id": "alice", "bot_id": "bot-a"})
	page, _ := out["novnc_url"].(string)
	resp, err := http.Get(page)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	html := string(body)
	if !strings.Contains(html, "setTimeout") || !strings.Contains(html, "view_only") || !strings.Contains(html, "live?") || !strings.Contains(html, "keydown") || !strings.Contains(html, "compositionend") {
		t.Fatalf("viewer page does not follow the screen or take keys: %q", html)
	}
	if !strings.Contains(iosSimViewerHTML(), "view_only") {
		t.Fatal("simulator watch page still sends taps")
	}

	path := strings.TrimPrefix(page, "http://"+host.addr())
	inputPath := strings.TrimSuffix(path, "view.html") + "input"
	status, raw := desktopCall(t, host.addr(), http.MethodPost, inputPath, map[string]any{
		"action": "click", "x": 200, "y": 100, "scale": 2, "origin_x": 10, "origin_y": 20,
	})
	if status != http.StatusOK || len(recorded.clicks) != 1 || recorded.clicks[0] != [2]int{110, 70} {
		t.Fatalf("click status %d clicks %v body %s", status, recorded.clicks, raw)
	}
	status, raw = desktopCall(t, host.addr(), http.MethodPost, inputPath, map[string]any{"action": "type", "text": "密码 123"})
	if status != http.StatusOK || len(recorded.typed) != 1 || recorded.typed[0] != "密码 123" {
		t.Fatalf("type status %d typed %q body %s", status, recorded.typed, raw)
	}
	status, raw = desktopCall(t, host.addr(), http.MethodPost, inputPath, map[string]any{"action": "key", "key": "ctrl+c"})
	if status != http.StatusOK || len(recorded.keys) != 1 || strings.Join(recorded.keys[0], " ") != "ctrl c" {
		t.Fatalf("key status %d keys %v body %s", status, recorded.keys, raw)
	}
	if status, raw = desktopCall(t, host.addr(), http.MethodPost, inputPath, map[string]any{"action": "type", "text": ""}); status != http.StatusBadRequest {
		t.Fatalf("empty type status %d body %s", status, raw)
	}
	svc.releaseBot("bot-a")
	if status, _ := desktopCall(t, host.addr(), http.MethodPost, inputPath, map[string]any{"action": "click", "x": 1, "y": 1}); status != http.StatusConflict {
		t.Fatalf("released ticket still clicked: %d", status)
	}
}

func TestDesktopEnvOpenPictureKeepsItsTicket(t *testing.T) {
	app := &App{testHomeDir: t.TempDir(), configCacheValid: true, configCache: corelib.AppConfig{RemoteUserID: "alice"}}
	svc := app.desktopEnv()
	svc.sessions.setHost(&fakeSessionHost{
		can:   true,
		seats: []osSession{{ID: "7", User: "alice", State: "active", Graphical: true, Current: true}},
	})
	svc.input = &desktopEnvRecordingInput{}
	oldCapture := desktopEnvCaptureShot
	desktopEnvCaptureShot = func(*desktopEnvService) (desktopEnvShot, error) {
		return desktopEnvCtlShot(t, 32, 24, 40), nil
	}
	t.Cleanup(func() { desktopEnvCaptureShot = oldCapture })
	host := desktopEnvTestDevice(t, svc, desktopEnvDeviceMacOS, "desk-token", edgelink.Credentials{})
	if err := svc.listenDevice(host); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.stopDeviceListen(host) })

	out := postDesktopJSON(t, host.addr(), "/v1/desktops/session", map[string]string{"user_id": "alice", "bot_id": "bot-a"})
	page, _ := out["novnc_url"].(string)
	ticket := frameTicketOf(page)
	if ticket == "" {
		t.Fatalf("page %q", page)
	}
	svc.mu.Lock()
	item := svc.tickets[ticket]
	item.Until = time.Now().Add(2 * time.Second)
	svc.tickets[ticket] = item
	svc.mu.Unlock()

	picture := strings.Replace(page, "/view.html", "/frame.png", 1)
	resp, err := http.Get(picture)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("picture status %d", resp.StatusCode)
	}
	kept := frameTicketDeadline(svc, ticket)
	if !kept.After(time.Now().Add(time.Minute)) {
		t.Fatalf("an open picture let the ticket die at %s", kept.Format(time.RFC3339))
	}

	svc.releaseBot("bot-a")
	refused, err := http.Get(picture)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(refused.Body)
	refused.Body.Close()
	if refused.StatusCode != http.StatusConflict {
		t.Fatalf("released picture status %d", refused.StatusCode)
	}
	if got := frameTicketDeadline(svc, ticket); !got.Equal(kept) {
		t.Fatalf("a refused picture renewed the ticket: %s -> %s", kept, got)
	}

	svc.mu.Lock()
	item = svc.tickets[ticket]
	item.Until = time.Now().Add(-time.Second)
	svc.tickets[ticket] = item
	svc.mu.Unlock()
	expired, err := http.Get(picture)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(expired.Body)
	expired.Body.Close()
	if expired.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expired picture status %d", expired.StatusCode)
	}
	if got := frameTicketDeadline(svc, ticket); !got.Before(time.Now()) {
		t.Fatalf("an expired ticket was revived: %s", got)
	}
}

func frameTicketOf(page string) string {
	const marker = "/v1/desktops/frame/"
	i := strings.Index(page, marker)
	if i < 0 {
		return ""
	}
	id, _, _ := strings.Cut(page[i+len(marker):], "/")
	return id
}

func frameTicketDeadline(svc *desktopEnvService, ticket string) time.Time {
	svc.mu.Lock()
	defer svc.mu.Unlock()
	return svc.tickets[ticket].Until
}

// inlineScripts returns the body of every <script> block on a page.
func inlineScripts(page string) []string {
	const open, close = "<script>", "</script>"
	var out []string
	for {
		i := strings.Index(page, open)
		if i < 0 {
			return out
		}
		page = page[i+len(open):]
		j := strings.Index(page, close)
		if j < 0 {
			return out
		}
		out = append(out, page[:j])
		page = page[j+len(close):]
	}
}

// A syntax error anywhere in a viewer page's inline script leaves the page as
// an empty <img>: tick() never runs, frame.png is never asked for, and the
// person sees a black frame with the alt text. Both viewer pages are checked
// with node --check so a broken line is caught by the suite.
func TestDesktopEnvViewerScriptsParse(t *testing.T) {
	type viewerCase struct {
		page    string
		script  []string
		pageTag string
	}
	pages := map[string]viewerCase{
		"host": {page: desktopEnvHostViewerHTML(), script: []string{"function tick(", "live?", "classList.add('on')"}, pageTag: "display:none}canvas.on{display:block}"},
		"sim":  {page: iosSimViewerHTML(), script: []string{"function tick(", "frame.png", "classList.add('on')"}, pageTag: "display:none}img.on{display:block}"},
	}
	node, nodeErr := exec.LookPath("node")
	for name, vc := range pages {
		page := vc.page
		scripts := inlineScripts(page)
		if len(scripts) == 0 {
			t.Fatalf("%s viewer page has no inline script", name)
		}
		joined := strings.Join(scripts, "\n")
		// Until the first frame arrives the picture element must stay hidden:
		// an empty <img alt> paints a broken-image icon instead of the screen.
		for _, want := range vc.script {
			if !strings.Contains(joined, want) {
				t.Fatalf("%s viewer script is missing %q", name, want)
			}
		}
		if !strings.Contains(page, vc.pageTag) {
			t.Fatalf("%s viewer page shows the picture before its first frame arrives", name)
		}
		if nodeErr != nil {
			t.Logf("node is not installed, skipping the syntax check: %v", nodeErr)
			continue
		}
		path := filepath.Join(t.TempDir(), name+".js")
		if err := os.WriteFile(path, []byte(joined), 0o644); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(node, "--check", path).CombinedOutput(); err != nil {
			t.Fatalf("%s viewer script does not parse: %v\n%s", name, err, out)
		}
	}
}
