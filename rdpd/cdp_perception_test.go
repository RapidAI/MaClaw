package rdpd

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCDPPerceptionBackend(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/json/list":
			_, _ = w.Write([]byte(`[{"id":"p1","type":"page","title":"Home","url":"https://example.com"},{"id":"sw1","type":"service_worker","title":"SW","url":""}]`))
		case "/json/version":
			_, _ = w.Write([]byte(`{"webSocketDebuggerUrl":"ws://127.0.0.1:18010/devtools/browser/xyz"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	b := &CDPPerceptionBackend{BaseURL: srv.URL, Width: 1280, Height: 800}
	wins, active, err := b.Windows(context.Background())
	if err != nil || len(wins) != 1 || active == nil || active.Title != "Home" {
		t.Fatalf("unexpected Windows: wins=%+v active=%+v err=%v", wins, active, err)
	}
	_, url, err := b.UINodes(context.Background(), false, true, 0)
	if err != nil || url != "https://example.com" {
		t.Fatalf("unexpected URL: %q err=%v", url, err)
	}
	if !b.CDPNetworkIdle(context.Background()) {
		t.Fatal("expected CDPNetworkIdle true")
	}
}
