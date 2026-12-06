package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
	"github.com/RapidAI/CodeClaw/hub/internal/desktoppool"
	"github.com/RapidAI/CodeClaw/hub/internal/edgenode"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

// computerNodeSetup is a Hub that knows one desktop node of one user.
type computerNodeSetup struct {
	reg  *edgenode.Registry
	pool *desktoppool.Pool
	node edgenode.Node
}

// newComputerNodeSetup registers one desktop node for owner. A GUI desktop
// environment has a desktop service and no srv, so hasSrv stays false.
func newComputerNodeSetup(t *testing.T, owner string, hasDesktopd, hasSrv bool) computerNodeSetup {
	t.Helper()
	t.Setenv("HUB_EDGE_NODES", "on")
	settings := &edgeMemSettings{}
	reg := edgenode.NewRegistry(settings)
	pool := desktoppool.New(settings, nil)
	ctx := context.Background()
	code, err := reg.IssueOwnedCode(ctx, store.DefaultTenantID, owner, "my pc")
	if err != nil {
		t.Fatal(err)
	}
	res, err := reg.Enroll(ctx, code.Code, "desk-key", "srv-admin", "v1", hasDesktopd, hasSrv, "")
	if err != nil {
		t.Fatal(err)
	}
	node, err := reg.Lookup(ctx, res.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.AttachOwnedServer(ctx, store.DefaultTenantID, owner, desktoppool.Server{
		Name: "my pc", BaseURL: desktoppool.NodeBaseURL(node.ID), AccessToken: "desk-key", NodeID: node.ID,
	}); err != nil {
		t.Fatal(err)
	}
	return computerNodeSetup{reg: reg, pool: pool, node: node}
}

// computerBotService is a bot service with one MaClawSrv behind it.
func computerBotService(t *testing.T, tenant string) *botmgmt.Service {
	t.Helper()
	srv := botViewerStub(t)
	svc := botmgmt.NewService(&botSettingsMem{})
	svc.HTTP = srv.Client()
	ctx := context.Background()
	if _, err := svc.SaveConnection(ctx, tenant, srv.URL, "secret-token", true); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SaveAdminSecret(ctx, tenant, "admin-secret"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateGrant(ctx, tenant, botmgmt.Grant{Scope: botmgmt.ScopeUser, TargetID: "alice"}); err != nil {
		t.Fatal(err)
	}
	return svc
}

func computerBotAuth(tenant, userID string) fakeVEMachineAuth {
	return fakeVEMachineAuth{token: "machine-token", principals: map[string]*auth.MachinePrincipal{
		"machine-1": {TenantID: tenant, UserID: userID, MachineID: "machine-1"},
	}}
}

func postBotWithComputer(t *testing.T, svc *botmgmt.Service, setup computerNodeSetup, authn fakeVEMachineAuth, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/bots", bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer machine-token")
	req.Header.Set("X-Machine-ID", "machine-1")
	rec := httptest.NewRecorder()
	PostBotUserHandler(svc, setup.pool, setup.reg, authn).ServeHTTP(rec, req)
	return rec
}

// A bot may name one of the caller's own machines as its computer. A GUI
// desktop environment has no srv, so the agent keeps running on the cloud
// srv and only the screen lands on that machine.
func TestPostBotAcceptsOwnDesktopEnvironmentComputer(t *testing.T) {
	setup := newComputerNodeSetup(t, "alice", true, false)
	svc := computerBotService(t, store.DefaultTenantID)
	rec := postBotWithComputer(t, svc, setup, computerBotAuth(store.DefaultTenantID, "alice"), map[string]any{
		"name":             "own pc",
		"computer_node_id": setup.node.ID,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "\"computer_node_id\":\""+setup.node.ID+"\"") {
		t.Fatalf("body=%s", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "\"node_id\"") {
		t.Fatalf("the agent must stay on the cloud srv: %s", rec.Body.String())
	}
	bots, err := svc.BotsForUser(context.Background(), store.DefaultTenantID, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(bots) != 1 || bots[0].ComputerNodeID != setup.node.ID {
		t.Fatalf("bots=%+v", bots)
	}
	if bots[0].NodeID != "" {
		t.Fatalf("node=%q, the agent stays on the cloud srv", bots[0].NodeID)
	}
}

// A computer of somebody else is not this caller's machine.
func TestPostBotRejectsAComputerOfSomebodyElse(t *testing.T) {
	setup := newComputerNodeSetup(t, "bob", true, false)
	svc := computerBotService(t, store.DefaultTenantID)
	rec := postBotWithComputer(t, svc, setup, computerBotAuth(store.DefaultTenantID, "alice"), map[string]any{
		"name":             "foreign pc",
		"computer_node_id": setup.node.ID,
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "不能用来创建 Bot") {
		t.Fatalf("body=%s", rec.Body.String())
	}
}

// A node that has no desktop service cannot be a computer at all.
func TestPostBotRejectsANodeWithoutADesktop(t *testing.T) {
	setup := newComputerNodeSetup(t, "alice", false, true)
	svc := computerBotService(t, store.DefaultTenantID)
	rec := postBotWithComputer(t, svc, setup, computerBotAuth(store.DefaultTenantID, "alice"), map[string]any{
		"name":             "srv only",
		"computer_node_id": setup.node.ID,
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "桌面服务") {
		t.Fatalf("body=%s", rec.Body.String())
	}
}

// A node that is neither the caller's nor a desktop machine is refused.
func TestPostBotRejectsAForeignNodeWithoutADesktop(t *testing.T) {
	setup := newComputerNodeSetup(t, "bob", false, true)
	svc := computerBotService(t, store.DefaultTenantID)
	rec := postBotWithComputer(t, svc, setup, computerBotAuth(store.DefaultTenantID, "alice"), map[string]any{
		"name":             "foreign srv",
		"computer_node_id": setup.node.ID,
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "不能用来创建 Bot") {
		t.Fatalf("body=%s", rec.Body.String())
	}
}

// Without a computer the old answer stands: the bot is created as before.
func TestPostBotWithoutAComputerKeepsTheOldAnswer(t *testing.T) {
	setup := newComputerNodeSetup(t, "alice", true, false)
	svc := computerBotService(t, store.DefaultTenantID)
	rec := postBotWithComputer(t, svc, setup, computerBotAuth(store.DefaultTenantID, "alice"), map[string]any{
		"name": "plain bot",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "computer_node_id") {
		t.Fatalf("body=%s", rec.Body.String())
	}
}
