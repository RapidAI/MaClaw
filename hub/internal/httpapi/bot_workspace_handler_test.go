package httpapi

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/RapidAI/CodeClaw/hub/internal/desktoppool"
)

func TestBotWorkspaceHandlersAuthAndPathGuard(t *testing.T) {
	ident := convAuth{"alice-tok": "alice"}
	pool := &desktoppool.Pool{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/bots/{bot_id}/workspace/tree", GetBotWorkspaceTreeHandler(ident, pool))
	mux.HandleFunc("GET /api/v1/bots/{bot_id}/workspace/file", GetBotWorkspaceFileHandler(ident, pool))

	// Unauthenticated request rejected.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/bots/bot1/workspace/tree", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauth tree, got %d", rec.Code)
	}

	// Non-deliverable paths (hidden dir / outside work) rejected with 400.
	for _, bad := range []string{
		"/api/v1/bots/bot1/workspace/tree?path=/etc/passwd",
		"/api/v1/bots/bot1/workspace/tree?path=/home/desktop/.ssh",
		"/api/v1/bots/bot1/workspace/file?path=/home/desktop/.config/secret",
		"/api/v1/bots/bot1/workspace/file?path=/tmp/foo",
	} {
		req := httptest.NewRequest(http.MethodGet, bad, nil)
		req.Header.Set("Authorization", "Bearer alice-tok")
		req.Header.Set("X-Machine-ID", "m1")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: expected 400, got %d body=%s", bad, rec.Code, rec.Body.String())
		}
	}
}
