package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/hub/internal/desktoppool"
)

type workspaceMemSettings struct {
	raw string
}

func (m *workspaceMemSettings) Get(context.Context, string) (string, error) { return m.raw, nil }
func (m *workspaceMemSettings) Set(_ context.Context, _, v string) error    { m.raw = v; return nil }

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

func TestBotWorkspaceHandlersEndToEndWithFakeDesktopd(t *testing.T) {
	var gotTreePath, gotStreamPath string
	fakeDesktopd := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Path string `json:"path"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		switch r.URL.Path {
		case "/v1/desktops/file-tree":
			gotTreePath = in.Path
			if strings.Contains(in.Path, "missing") {
				w.WriteHeader(http.StatusBadGateway)
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "docker request failed: " + in.Path + ": no such file or directory"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true,
				"entries": []desktoppool.DirEntry{
					{Name: "report.pdf", Path: in.Path + "/report.pdf", IsDir: false, Size: 12},
				},
			})
		case "/v1/desktops/file-stream":
			gotStreamPath = in.Path
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Length", "12")
			_, _ = w.Write([]byte("PDF-CONTENTS"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer fakeDesktopd.Close()

	recBytes, _ := json.Marshal(map[string]any{
		"servers": []map[string]any{
			{"id": "s1", "name": "test", "base_url": fakeDesktopd.URL, "access_token": "tok"},
		},
		"assignments": []map[string]any{
			{"id": "a1", "scope": desktoppool.ScopeGlobal, "server_id": "s1"},
		},
	})
	pool := &desktoppool.Pool{
		System: &workspaceMemSettings{raw: string(recBytes)},
	}
	ident := convAuth{"alice-tok": "alice"}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/bots/{bot_id}/workspace/tree", GetBotWorkspaceTreeHandler(ident, pool))
	mux.HandleFunc("GET /api/v1/bots/{bot_id}/workspace/file", GetBotWorkspaceFileHandler(ident, pool))

	// 1. Canonical path matches MaClawSrv (sanitized bot + run[:12]).
	req := httptest.NewRequest(http.MethodGet, "/api/v1/bots/bot:1/workspace/tree?run_id=run_0123456789abcdef", nil)
	req.Header.Set("Authorization", "Bearer alice-tok")
	req.Header.Set("X-Machine-ID", "m1")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("tree status=%d body=%s", rec.Code, rec.Body.String())
	}
	if gotTreePath != "/home/desktop/work/bot_1/0123456789ab" {
		t.Fatalf("unexpected resolved tree path: %q", gotTreePath)
	}

	// 2. Explicit missing workspace dir returns 200 empty list without falling back to /work/main.
	req = httptest.NewRequest(http.MethodGet, "/api/v1/bots/missing/workspace/tree?path=/home/desktop/work/missing", nil)
	req.Header.Set("Authorization", "Bearer alice-tok")
	req.Header.Set("X-Machine-ID", "m1")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"entries":[]`) {
		t.Fatalf("missing dir status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 2b. Shared bot fallback: when /work/missing-shared is absent, Hub falls back to /work/main.
	req = httptest.NewRequest(http.MethodGet, "/api/v1/bots/missing-shared/workspace/tree?run_id=run_0123456789abcdef", nil)
	req.Header.Set("Authorization", "Bearer alice-tok")
	req.Header.Set("X-Machine-ID", "m1")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || gotTreePath != "/home/desktop/work/main/0123456789ab" {
		t.Fatalf("shared fallback status=%d gotTreePath=%q body=%s", rec.Code, gotTreePath, rec.Body.String())
	}

	// 3. Streaming download returns raw bytes with nosniff + Content-Disposition.
	req = httptest.NewRequest(http.MethodGet, "/api/v1/bots/bot1/workspace/file?path=/home/desktop/work/bot1/0123456789ab/report.pdf", nil)
	req.Header.Set("Authorization", "Bearer alice-tok")
	req.Header.Set("X-Machine-ID", "m1")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "PDF-CONTENTS" {
		t.Fatalf("stream status=%d body=%q", rec.Code, rec.Body.String())
	}
	if gotStreamPath != "/home/desktop/work/bot1/0123456789ab/report.pdf" {
		t.Fatalf("unexpected stream path: %q", gotStreamPath)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing nosniff header")
	}
}
