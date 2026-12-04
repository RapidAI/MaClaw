package httpapi

import (
	"context"
	"fmt"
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

// A confirmed oversize send is the only way past the team limit; the same
// chunk without the flag is refused. This pins the handler's json tag.
func TestMaterialChunkAllowOversize(t *testing.T) {
	svc := grantedBotService(t, botViewerStub(t))
	svc.MaterialStageDir = t.TempDir()
	ctx := context.Background()
	bots, err := svc.BotsForUser(ctx, "tenant-a", "alice")
	if err != nil || len(bots) == 0 {
		t.Fatalf("bots %v %v", bots, err)
	}
	if err := svc.SetMaterialUploadMaxMB(ctx, "tenant-a", "alice", 200); err != nil {
		t.Fatal(err)
	}
	alice := fakeVEMachineAuth{token: "viewer-token", viewer: &auth.ViewerPrincipal{TenantID: "tenant-a", UserID: "alice"}}
	post := func(allow bool) *httptest.ResponseRecorder {
		body := fmt.Sprintf(`{"upload_id":"up-12345678","name":"a.mp4","offset":0,"total":%d,"data":"YQ==","allow_oversize":%t}`, 201<<20, allow)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/bots/"+bots[0].ID+"/desktop/files", strings.NewReader(body))
		req.SetPathValue("id", bots[0].ID)
		req.Header.Set("Authorization", "Bearer viewer-token")
		rec := httptest.NewRecorder()
		PostBotDesktopMaterialHandler(svc, alice).ServeHTTP(rec, req)
		return rec
	}
	if rec := post(true); rec.Code != http.StatusOK {
		t.Fatalf("confirmed oversize status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := post(false); rec.Code != http.StatusRequestEntityTooLarge || !strings.Contains(rec.Body.String(), "MATERIAL_TOO_LARGE") {
		t.Fatalf("unconfirmed oversize status=%d body=%s", rec.Code, rec.Body.String())
	}
}
