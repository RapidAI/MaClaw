package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
	"github.com/RapidAI/CodeClaw/hub/internal/edgenode"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

type runtimeNodeSettingsMem struct {
	value string
}

func (m *runtimeNodeSettingsMem) Get(context.Context, string) (string, error) {
	if m.value == "" {
		return "{}", nil
	}
	return m.value, nil
}

func (m *runtimeNodeSettingsMem) Set(_ context.Context, _, valueJSON string) error {
	m.value = valueJSON
	return nil
}

func runtimeNodeTestService(t *testing.T, tenant, nodeID string, srv *httptest.Server) *botmgmt.Service {
	t.Helper()
	svc := botmgmt.NewService(&runtimeNodeSettingsMem{})
	svc.HTTP = srv.Client()
	svc.NodeHTTP = func(string) *http.Client { return &http.Client{Timeout: 15 * time.Second} }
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
	if err := svc.AttachNodeSrv(ctx, tenant, nodeID, srv.URL, "admin-secret"); err != nil {
		t.Fatal(err)
	}
	if err := svc.PinOwnerNode(ctx, tenant, "alice", nodeID); err != nil {
		t.Fatal(err)
	}
	return svc
}

// runtimeNodeList calls the runtime-nodes list and hands back the nodes as
// plain maps, so a test can read a field without a typed struct.
func runtimeNodeList(t *testing.T, svc *botmgmt.Service, reg *edgenode.Registry, broker *edgenode.Broker, authn fakeVEMachineAuth) []map[string]any {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/bots/runtime-nodes", nil)
	req.Header.Set("Authorization", "Bearer machine-token")
	req.Header.Set("X-Machine-ID", "machine-1")
	rec := httptest.NewRecorder()
	GetBotRuntimeNodesHandler(svc, reg, broker, authn).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var raw map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	items, _ := raw["nodes"].([]any)
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		node, ok := item.(map[string]any)
		if !ok {
			continue
		}
		out = append(out, node)
	}
	return out
}

// The hosts an account's bots run on are visible: the node the admin bound
// to the account and what that host provides. A person can then say which
// maclawsrv runs the bot without asking anyone.
func TestGetBotRuntimeNodesListsTheBoundNode(t *testing.T) {
	setup := newComputerNodeSetup(t, "alice", true, true)
	srv := nodeSrvStub(t)
	svc := runtimeNodeTestService(t, store.DefaultTenantID, setup.node.ID, srv)
	broker := edgenode.NewBroker(setup.reg)
	nodes := runtimeNodeList(t, svc, setup.reg, broker, computerBotAuth(store.DefaultTenantID, "alice"))
	if len(nodes) != 1 {
		t.Fatalf("nodes=%+v", nodes)
	}
	got := nodes[0]
	if got["id"] != setup.node.ID {
		t.Fatalf("node=%+v want id=%s", got, setup.node.ID)
	}
	if got["name"] != setup.node.Name {
		t.Fatalf("node=%+v want name=%s", got, setup.node.Name)
	}
	if got["has_srv"] != true || got["has_desktopd"] != true {
		t.Fatalf("node=%+v", got)
	}
	if got["version"] != "v1" {
		t.Fatalf("version=%v want v1", got["version"])
	}
	if got["kind"] == "" {
		t.Fatalf("expected kind on runtime node: %+v", got)
	}
}

// A node of another tenant is none of this account's business, even when a
// bot names it. It stays out of the list.
func TestGetBotRuntimeNodesSkipsAnotherTenantsNode(t *testing.T) {
	setup := newComputerNodeSetup(t, "alice", true, true)
	srv := nodeSrvStub(t)
	svc := runtimeNodeTestService(t, store.DefaultTenantID, setup.node.ID, srv)
	ctx := context.Background()
	// A node that belongs to another tenant, linked and pinned by mistake.
	code, err := setup.reg.IssueOwnedCode(ctx, "other-tenant", "bob", "other pc")
	if err != nil {
		t.Fatal(err)
	}
	res, err := setup.reg.Enroll(ctx, code.Code, "desk-key", "srv-admin", "v1", true, true, "")
	if err != nil {
		t.Fatal(err)
	}
	other, err := setup.reg.Lookup(ctx, res.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.AttachNodeSrv(ctx, store.DefaultTenantID, other.ID, srv.URL, "admin-secret"); err != nil {
		t.Fatal(err)
	}
	if err := svc.PinOwnerNode(ctx, store.DefaultTenantID, "alice", other.ID); err != nil {
		t.Fatal(err)
	}
	broker := edgenode.NewBroker(setup.reg)
	nodes := runtimeNodeList(t, svc, setup.reg, broker, computerBotAuth(store.DefaultTenantID, "alice"))
	for _, node := range nodes {
		if node["id"] == other.ID {
			t.Fatalf("another tenant's node was listed: %+v", nodes)
		}
	}
}
