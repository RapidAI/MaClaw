package rdpd

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCDPBrowserDiscoveryAndFlattenCommand(t *testing.T) {
	if got := DisplayCDPPort(10); got != 18010 {
		t.Fatalf("expected 18010, got %d", got)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/json/version" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"webSocketDebuggerUrl":"ws://127.0.0.1:18010/devtools/browser/abc"}`))
	}))
	defer srv.Close()

	ws, err := FetchBrowserCDPWSURL(context.Background(), srv.URL)
	if err != nil || ws != "ws://127.0.0.1:18010/devtools/browser/abc" {
		t.Fatalf("unexpected CDP ws URL: ws=%q err=%v", ws, err)
	}
	cmd := AttachFlattenCommand(1, "tgt-9")
	params := cmd["params"].(map[string]any)
	if cmd["method"] != "Target.attachToTarget" || params["flatten"] != true || params["targetId"] != "tgt-9" {
		t.Fatalf("unexpected attach command: %+v", cmd)
	}
}
