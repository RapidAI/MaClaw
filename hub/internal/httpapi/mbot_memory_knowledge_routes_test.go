package httpapi

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
)

func TestMbotMemoryAndKnowledgeCloudRoutes(t *testing.T) {
	var mu sync.Mutex
	var upstreamLog []string

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		upstreamLog = append(upstreamLog, r.Method+" "+r.URL.RequestURI())
		mu.Unlock()

		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"alice-token","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/memory":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"items":[{"id":"mem_1","content":"用中文回答","category":"preference"}],"total":1}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/memory":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"mem_2","content":"` + strings.ReplaceAll(string(body), `"`, `'`) + `"}`))
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/memory/mem_1":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"mem_1","content":"更新后的偏好","category":"preference"}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/memory/mem_1":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"deleted"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/knowledge/search":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"results":[{"source_id":"src_1","title":"架构手册","snippet":"Hub 负责中继"}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/knowledge/stats":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"stats":{"sources":3,"document_nodes":12}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/knowledge/sources/src_1":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"src_1","title":"架构手册","status":"active"}`))
		case r.Method == http.MethodPatch && r.URL.Path == "/api/v1/knowledge/sources/src_1":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"src_1","title":"新版架构手册","status":"active"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/knowledge/sources/src_1/enable":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"src_1","status":"active"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/knowledge/sources/src_1/disable":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"src_1","status":"disabled"}`))
		default:
			http.Error(w, "unexpected upstream "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer upstream.Close()

	cfgBytes, err := json.Marshal(map[string]any{
		"base_url":     upstream.URL,
		"access_token": "secret-token",
		"admin_secret": "admin-secret",
		"bots": []map[string]any{
			{"id": "bot_a", "name": "助手A", "instance_id": "inst_a", "owner_user_id": "alice"},
		},
		"grants": []map[string]any{
			{"id": "g1", "scope": "user", "target_id": "alice"},
		},
		"principals": []map[string]any{{
			"hub_user_id": "alice",
			"tenant_id":   "maclaw-tenant",
			"user_id":     "user_alice",
			"api_key":     "key-alice",
			"api_secret":  "sec-alice",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	settings := &knowledgeCloudSettings{m: map[string]string{
		botmgmt.SettingsKey: string(cfgBytes),
	}}
	svc := botmgmt.NewService(settings)
	svc.HTTP = upstream.Client()

	auth := knowledgeCloudAuth{tenant: "tenant_default", user: "alice", token: "tok-alice"}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/bots/{id}/memory", GetBotMemoryHandler(svc, auth))
	mux.HandleFunc("POST /api/v1/bots/{id}/memory", PostBotMemoryHandler(svc, auth))
	mux.HandleFunc("PUT /api/v1/bots/{id}/memory", PutBotMemoryHandler(svc, auth))
	mux.HandleFunc("DELETE /api/v1/bots/{id}/memory", DeleteBotMemoryHandler(svc, auth))
	mux.HandleFunc("POST /api/v1/knowledge/cloud/search", PostKnowledgeCloudSearch(svc, auth))
	mux.HandleFunc("GET /api/v1/knowledge/cloud/stats", GetKnowledgeCloudStats(svc, auth))
	mux.HandleFunc("GET /api/v1/knowledge/cloud/sources/{sourceId}", GetKnowledgeCloudSource(svc, auth))
	mux.HandleFunc("PATCH /api/v1/knowledge/cloud/sources/{sourceId}", PatchKnowledgeCloudSource(svc, auth))
	mux.HandleFunc("POST /api/v1/knowledge/cloud/sources/{sourceId}/enable", PostKnowledgeCloudSourceEnabled(svc, auth, true))
	mux.HandleFunc("POST /api/v1/knowledge/cloud/sources/{sourceId}/disable", PostKnowledgeCloudSourceEnabled(svc, auth, false))

	doReq := func(method, target, token, rawBody string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, bytes.NewBufferString(rawBody))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if rawBody != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	// 1. Auth enforcement: missing token must be rejected with 401 on both families.
	if rec := doReq(http.MethodGet, "/api/v1/bots/bot_a/memory", "", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET memory = %d, want 401", rec.Code)
	}
	if rec := doReq(http.MethodGet, "/api/v1/knowledge/cloud/stats", "", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET knowledge stats = %d, want 401", rec.Code)
	}

	// 2. Invalid JSON payload must be rejected with 400.
	if rec := doReq(http.MethodPost, "/api/v1/bots/bot_a/memory", "tok-alice", "{bad-json"); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid JSON POST memory = %d, want 400", rec.Code)
	}
	if rec := doReq(http.MethodPut, "/api/v1/bots/bot_a/memory?memoryID=mem_1", "tok-alice", "{bad-json"); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid JSON PUT memory = %d, want 400", rec.Code)
	}
	if rec := doReq(http.MethodPost, "/api/v1/knowledge/cloud/search", "tok-alice", "{bad-json"); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid JSON POST knowledge search = %d, want 400", rec.Code)
	}
	if rec := doReq(http.MethodPatch, "/api/v1/knowledge/cloud/sources/src_1", "tok-alice", "{bad-json"); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid JSON PATCH knowledge source = %d, want 400", rec.Code)
	}

	// 3. Happy-path forwarding for all 9 routes.
	if rec := doReq(http.MethodGet, "/api/v1/bots/bot_a/memory?q=%E4%B8%AD%E6%96%87&category=preference", "tok-alice", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "mem_1") {
		t.Fatalf("GET memory = %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPost, "/api/v1/bots/bot_a/memory", "tok-alice", `{"content":"回复尽量简洁","category":"preference"}`); rec.Code != http.StatusCreated && rec.Code != http.StatusOK {
		t.Fatalf("POST memory = %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPut, "/api/v1/bots/bot_a/memory?memoryID=mem_1", "tok-alice", `{"content":"更新后的偏好","category":"preference"}`); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "更新后的偏好") {
		t.Fatalf("PUT memory = %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodDelete, "/api/v1/bots/bot_a/memory?memoryID=mem_1", "tok-alice", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "deleted") {
		t.Fatalf("DELETE memory = %d %s", rec.Code, rec.Body.String())
	}

	if rec := doReq(http.MethodPost, "/api/v1/knowledge/cloud/search", "tok-alice", `{"query":"Hub 负责","limit":5}`); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "架构手册") {
		t.Fatalf("POST knowledge search = %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodGet, "/api/v1/knowledge/cloud/stats", "tok-alice", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"sources":3`) {
		t.Fatalf("GET knowledge stats = %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodGet, "/api/v1/knowledge/cloud/sources/src_1", "tok-alice", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "架构手册") {
		t.Fatalf("GET knowledge source = %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPatch, "/api/v1/knowledge/cloud/sources/src_1", "tok-alice", `{"title":"新版架构手册"}`); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "新版架构手册") {
		t.Fatalf("PATCH knowledge source = %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPost, "/api/v1/knowledge/cloud/sources/src_1/enable", "tok-alice", `{}`); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "active") {
		t.Fatalf("POST knowledge source enable = %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPost, "/api/v1/knowledge/cloud/sources/src_1/disable", "tok-alice", `{}`); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "disabled") {
		t.Fatalf("POST knowledge source disable = %d %s", rec.Code, rec.Body.String())
	}
}
