package desktoppool

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

func TestWindowsDesktopTypeForwardedToDesktopd(t *testing.T) {
	var mu sync.Mutex
	calls := map[string]map[string]any{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		calls[r.URL.Path] = body
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/desktops/session":
			_, _ = w.Write([]byte(`{"novnc_url":"http://127.0.0.1/vnc.html","display":"vnc","desktop_state":"running","desktop_type":"windows"}`))
		case "/v1/desktops/view":
			_, _ = w.Write([]byte(`{"desktop_state":"running","novnc_url":"http://127.0.0.1/vnc.html","running_seconds":12}`))
		case "/v1/desktops/ensure":
			_, _ = w.Write([]byte(`{"status":"running"}`))
		default:
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer srv.Close()

	pool := assignedPool(t, srv.URL)
	ctx := WithDesktopKind(context.Background(), desktop.BotDesktopTypeWindows)
	botUser := "alice" + desktop.BotUserSep + "winbot"

	if err := pool.Ensure(ctx, "tenant-a", botUser); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if _, err := pool.OpenDesktop(ctx, "tenant-a", botUser); err != nil {
		t.Fatalf("OpenDesktop: %v", err)
	}
	if _, _, err := pool.DesktopViewState(ctx, "tenant-a", botUser); err != nil {
		t.Fatalf("DesktopViewState: %v", err)
	}
	if _, err := pool.DesktopBotUsageSeconds(context.Background(), "tenant-a", botUser, desktop.BotDesktopTypeWindows); err != nil {
		t.Fatalf("DesktopBotUsageSeconds: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	for _, path := range []string{"/v1/desktops/ensure", "/v1/desktops/session", "/v1/desktops/view"} {
		body, ok := calls[path]
		if !ok {
			t.Fatalf("missing call to %s", path)
		}
		if got := body["desktop_type"]; got != desktop.BotDesktopTypeWindows {
			t.Fatalf("%s desktop_type = %v, want %q", path, got, desktop.BotDesktopTypeWindows)
		}
		if path != "/v1/desktops/view" {
			if got := body["image"]; got != "" {
				t.Fatalf("%s image = %v, want empty so desktopd picks Windows image", path, got)
			}
		}
	}
}

func TestResolveWindowsEndpointAddsOriginAndToken(t *testing.T) {
	raw := "/v1/desktops/windows/maclaw-win-af24af109248707f/vnc.html?autoconnect=1&resize=scale"
	srv := Server{BaseURL: "http://192.168.1.166:18081", AccessToken: "tok123"}
	got := nodeEndpoint(srv, raw)
	want := "http://desktopd:tok123@192.168.1.166:18081/v1/desktops/windows/maclaw-win-af24af109248707f/vnc.html?autoconnect=1&resize=scale"
	if got != want {
		t.Fatalf("nodeEndpoint = %q, want %q", got, want)
	}
	edge := Server{NodeID: "node_1", AccessToken: "tok456"}
	gotEdge := nodeEndpoint(edge, raw)
	if !strings.Contains(gotEdge, "desktopd:tok456@") || !strings.Contains(gotEdge, "/v1/desktops/windows/maclaw-win-af24af109248707f/vnc.html?autoconnect=1&resize=scale") {
		t.Fatalf("edge nodeEndpoint = %q", gotEdge)
	}
}
