package httpapi

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/plugin/spec"
)

func TestPluginSpecDocIsPublic(t *testing.T) {
	mux := http.NewServeMux()
	registerPluginSpec(mux)
	for _, path := range []string{"/docs/maclaw_plugin", "/docs/maclaw_plugin.md"} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status %d", path, rec.Code)
		}
		if got := rec.Header().Get("Content-Type"); got != "text/plain; charset=utf-8" {
			t.Fatalf("%s content-type %q", path, got)
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
			t.Fatalf("%s cache-control %q", path, got)
		}
		if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Fatalf("%s nosniff %q", path, got)
		}
		if rec.Body.String() != string(spec.Markdown) {
			t.Fatalf("%s body is not spec.Markdown", path)
		}
	}
}
