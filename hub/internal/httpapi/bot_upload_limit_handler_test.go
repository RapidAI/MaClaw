package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/hub/internal/auth"
)

// The upload limit is one team-wide value in the MBot settings: it reads the
// 1 GB default, saves a value, reads it back, and refuses bad input.
func TestBotUploadLimitHandlerRoundTrip(t *testing.T) {
	svc := grantedBotService(t, botViewerStub(t))
	alice := fakeVEMachineAuth{token: "viewer-token", viewer: &auth.ViewerPrincipal{TenantID: "tenant-a", UserID: "alice"}}
	do := func(method, body string) *httptest.ResponseRecorder {
		var req *http.Request
		if body == "" {
			req = httptest.NewRequest(method, "/api/v1/bots/upload-limit", nil)
		} else {
			req = httptest.NewRequest(method, "/api/v1/bots/upload-limit", strings.NewReader(body))
		}
		req.Header.Set("Authorization", "Bearer viewer-token")
		rec := httptest.NewRecorder()
		if method == http.MethodGet {
			GetBotUploadLimitHandler(svc, alice).ServeHTTP(rec, req)
		} else {
			PutBotUploadLimitHandler(svc, alice).ServeHTTP(rec, req)
		}
		return rec
	}

	rec := do(http.MethodGet, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"max_mb":1024`) {
		t.Fatalf("get status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = do(http.MethodPut, `{"max_mb":512}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"max_mb":512`) {
		t.Fatalf("put status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = do(http.MethodGet, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"max_mb":512`) {
		t.Fatalf("re-read status=%d body=%s", rec.Code, rec.Body.String())
	}
	for _, bad := range []string{`{"max_mb":100}`, `{"max_mb":4096}`, `{"max_mb":"x"}`, `not-json`} {
		if rec := do(http.MethodPut, bad); rec.Code == http.StatusOK {
			t.Fatalf("bad body %q accepted: %s", bad, rec.Body.String())
		}
	}
}
