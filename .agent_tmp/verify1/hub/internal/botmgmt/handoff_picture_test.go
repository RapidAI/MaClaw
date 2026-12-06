package botmgmt

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A computer that shows its own screen as a picture publishes a page that is
// not a noVNC page. The gate keeps that name, so the viewer does not ask for
// the H.264 stream of a page that has none, and the proxy asks the computer
// for the very page the computer published.
func TestDesktopHandoffKeepsAPicturePageName(t *testing.T) {
	allowAllHandoffOrigins(t)
	var seenPath string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPath = r.URL.Path
		_, _ = w.Write([]byte("<html>picture</html>"))
	}))
	defer upstream.Close()
	svc := NewService(&memSettings{})
	raw := upstream.URL + "/v1/desktops/frame/tkt-abc/view.html"
	gated := svc.gateDesktopHandoff(raw, "")
	if !strings.Contains(gated, "/view.html") || strings.Contains(gated, "websockify") || strings.Contains(gated, "/vnc.html") {
		t.Fatalf("gated=%q", gated)
	}
	token, rest, err := ParseHandoffPath(gated)
	if err != nil || rest != "view.html" {
		t.Fatalf("token=%q rest=%q err=%v", token, rest, err)
	}
	rec := httptest.NewRecorder()
	svc.ProxyDesktopHandoff(rec, httptest.NewRequest(http.MethodGet, gated, nil), token, rest)
	if rec.Code != http.StatusOK || seenPath != "/v1/desktops/frame/tkt-abc/view.html" {
		t.Fatalf("status=%d seen=%q", rec.Code, seenPath)
	}
}

// A noVNC page keeps the historical answer: the websockify path the page
// needs and the name the viewer expects.
func TestDesktopHandoffKeepsTheNoVNCPage(t *testing.T) {
	allowAllHandoffOrigins(t)
	svc := NewService(&memSettings{})
	gated := svc.gateDesktopHandoff("http://dockerd.example/v1/desktops/tunnel/abcdef0123456789/vnc/vnc.html?autoconnect=1", "")
	if !strings.Contains(gated, "/vnc.html") || !strings.Contains(gated, "websockify") || !strings.Contains(gated, "reconnect=1") {
		t.Fatalf("gated=%q", gated)
	}
}
