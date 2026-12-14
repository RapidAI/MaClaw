package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
	"github.com/RapidAI/CodeClaw/hub/internal/edgenode"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

func TestBotServersListNamesThePublicAndTheNodeSrv(t *testing.T) {
	t.Setenv("HUB_EDGE_NODES", "on")
	settings := &edgeMemSettings{}
	reg := edgenode.NewRegistry(settings)
	ctx := context.Background()
	code, err := reg.IssueCode(ctx, store.DefaultTenantID, "lab")
	if err != nil {
		t.Fatal(err)
	}
	enrolled, err := reg.Enroll(ctx, code.Code, "desk-key", "srv-admin-secret", "v1", true, true, "")
	if err != nil {
		t.Fatal(err)
	}
	record := map[string]any{
		"base_url":     "http://public.invalid",
		"admin_secret": "public-admin",
		"node_links": []map[string]any{{
			"node_id":      enrolled.NodeID,
			"base_url":     "http://node.invalid",
			"admin_secret": "node-admin",
		}},
	}
	raw, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(ctx, botmgmt.SettingsKey, string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := botmgmt.NewService(settings)
	broker := edgenode.NewBroker(reg)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/admin/bots/servers", nil)
	GetBotServersAdminHandler(reg, broker, svc).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Servers []botmgmt.SrvTarget `json:"servers"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Servers) != 2 {
		t.Fatalf("servers = %+v", out.Servers)
	}
	public := out.Servers[0]
	if public.Kind != "public" || public.ID != "" || !public.Ready {
		t.Fatalf("public srv = %+v", public)
	}
	node := out.Servers[1]
	if node.Kind != "node" || node.ID != enrolled.NodeID {
		t.Fatalf("node srv = %+v", node)
	}
	// The node never opened its link, so the Hub cannot reach its srv and
	// the panel must not offer it as a target.
	if node.Ready {
		t.Fatalf("an offline node was offered as a target: %+v", node)
	}
}

func TestBotMoveErrorsNameTheReason(t *testing.T) {
	cases := []struct {
		err    error
		status int
		code   string
	}{
		{botmgmt.ErrMoveTarget, http.StatusBadRequest, "BOT_MOVE_TARGET"},
		{botmgmt.ErrBotMoved, http.StatusConflict, "BOT_MOVED"},
		{botmgmt.ErrNotFound, http.StatusNotFound, "BOT_NOT_FOUND"},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		writeBotMoveError(rec, tc.err)
		if rec.Code != tc.status {
			t.Fatalf("%v: status %d body %s", tc.err, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), tc.code) {
			t.Fatalf("%v: body %s", tc.err, rec.Body.String())
		}
	}
}
func TestBotMoveRefusesASrvTheHubCannotUse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer srv.Close()
	settings := &edgeMemSettings{}
	record := map[string]any{
		"base_url":     srv.URL,
		"admin_secret": "public-admin",
		"bots": []map[string]any{{
			"id":            "bot-1",
			"name":          "Move Bot",
			"instance_id":   "inst-public",
			"owner_user_id": "alice",
			"created_at":    "2026-12-01T00:00:00Z",
		}},
	}
	raw, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), botmgmt.SettingsKey, string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := botmgmt.NewService(settings)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/admin/bots/bot-1/move", strings.NewReader(`{"node_id":"node-unknown"}`))
	req.SetPathValue("id", "bot-1")
	PostBotMoveAdminHandler(svc, nil).ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "BOT_MOVE_TARGET") {
		t.Fatalf("body %s", rec.Body.String())
	}
}
