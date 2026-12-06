package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/websearch"
	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
)

// The probe runs on the Hub, so the answer is what the provider said about
// the key. The key itself never comes back in the answer.
func TestBotSearchEngineTestHandlerProbesOnTheHub(t *testing.T) {
	svc := grantedBotService(t, botViewerStub(t))
	restore := botmgmt.SetOwnerWebSearchProbeForTest(func(_ context.Context, _ string, _ int, engine corelib.WebSearchEngineConfig, _ bool) (websearch.SearchResponse, error) {
		return websearch.SearchResponse{
			Results: []websearch.SearchResult{{Title: "Go", URL: "https://go.dev/"}},
		}, nil
	})
	defer restore()
	alice := fakeVEMachineAuth{token: "viewer-token", viewer: &auth.ViewerPrincipal{TenantID: "tenant-a", UserID: "alice"}}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/bots/search-engines/test", strings.NewReader(`{"engine_id":"brave","api_key":"sk-secret"}`))
	req.Header.Set("Authorization", "Bearer viewer-token")
	rec := httptest.NewRecorder()
	PostBotSearchEngineTestHandler(svc, alice).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("test status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("test body=%s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"preview_url":"https://go.dev/"`) {
		t.Fatalf("the answer carries no preview: %s", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "sk-secret") {
		t.Fatalf("the answer leaked the key: %s", rec.Body.String())
	}
}

// A free engine searches through the bot desktop network, so the Hub
// refuses to pretend it can prove one.
func TestBotSearchEngineTestHandlerRefusesAFreeEngine(t *testing.T) {
	svc := grantedBotService(t, botViewerStub(t))
	alice := fakeVEMachineAuth{token: "viewer-token", viewer: &auth.ViewerPrincipal{TenantID: "tenant-a", UserID: "alice"}}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/bots/search-engines/test", strings.NewReader(`{"engine_id":"bing_cn"}`))
	req.Header.Set("Authorization", "Bearer viewer-token")
	rec := httptest.NewRecorder()
	PostBotSearchEngineTestHandler(svc, alice).ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("free engine status=%d body=%s", rec.Code, rec.Body.String())
	}
}

// An engine without a key cannot be probed.
func TestBotSearchEngineTestHandlerRefusesAnEngineWithoutAKey(t *testing.T) {
	svc := grantedBotService(t, botViewerStub(t))
	alice := fakeVEMachineAuth{token: "viewer-token", viewer: &auth.ViewerPrincipal{TenantID: "tenant-a", UserID: "alice"}}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/bots/search-engines/test", strings.NewReader(`{"engine_id":"tavily"}`))
	req.Header.Set("Authorization", "Bearer viewer-token")
	rec := httptest.NewRecorder()
	PostBotSearchEngineTestHandler(svc, alice).ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("keyless engine status=%d body=%s", rec.Code, rec.Body.String())
	}
}

// The search engines are one team-wide setting in the MBot settings: it reads
// the default, saves a paid engine key, reads it back without ever showing
// the key, and refuses a clear request that names an engine without one.
func TestBotSearchEnginesHandlerRoundTrip(t *testing.T) {
	svc := grantedBotService(t, botViewerStub(t))
	alice := fakeVEMachineAuth{token: "viewer-token", viewer: &auth.ViewerPrincipal{TenantID: "tenant-a", UserID: "alice"}}
	do := func(method, body string) *httptest.ResponseRecorder {
		var req *http.Request
		if body == "" {
			req = httptest.NewRequest(method, "/api/v1/bots/search-engines", nil)
		} else {
			req = httptest.NewRequest(method, "/api/v1/bots/search-engines", strings.NewReader(body))
		}
		req.Header.Set("Authorization", "Bearer viewer-token")
		rec := httptest.NewRecorder()
		if method == http.MethodGet {
			GetBotSearchEnginesHandler(svc, alice).ServeHTTP(rec, req)
		} else {
			PutBotSearchEnginesHandler(svc, alice).ServeHTTP(rec, req)
		}
		return rec
	}

	rec := do(http.MethodGet, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("get status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"id":"bing_cn"`) {
		t.Fatalf("get body=%s", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), `"api_key":`) {
		t.Fatalf("the response carries a key field: %s", rec.Body.String())
	}

	rec = do(http.MethodPut, `{"engines":[{"id":"brave","enabled":true,"priority":1,"api_key":"sk-secret"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("put status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "sk-secret") {
		t.Fatalf("the response leaked the key: %s", rec.Body.String())
	}

	rec = do(http.MethodGet, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("re-read status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "sk-secret") {
		t.Fatalf("the response leaked the key: %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"id":"brave"`) || !strings.Contains(rec.Body.String(), `"has_api_key":true`) {
		t.Fatalf("the re-read does not report the stored key: %s", rec.Body.String())
	}

	// A free engine has no key to clear.
	rec = do(http.MethodPut, `{"engines":[{"id":"brave","enabled":true,"priority":1}],"clear_api_key_engine_ids":["bing_cn"]}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("clear status=%d body=%s", rec.Code, rec.Body.String())
	}
	// An unknown engine is refused too.
	rec = do(http.MethodPut, `{"engines":[{"id":"no_such_engine","enabled":true,"priority":1}]}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown engine status=%d body=%s", rec.Code, rec.Body.String())
	}
	// A paid engine without a key cannot be enabled.
	rec = do(http.MethodPut, `{"engines":[{"id":"tavily","enabled":true,"priority":1}]}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("keyless engine status=%d body=%s", rec.Code, rec.Body.String())
	}
}
