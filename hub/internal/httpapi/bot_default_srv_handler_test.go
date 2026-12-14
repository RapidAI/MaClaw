package httpapi

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

// boundBotService is a bot service whose account alice is bound to a node
// with a maclawsrv. The node srv is the same stub as the public one: only
// the record decides where a bot lands.
// nodeSrvStub stands in for a MaClawSrv: it answers the tenant, user,
// credential, token and instance calls the bot creation makes.
func nodeSrvStub(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/me":
			_, _ = w.Write([]byte(`{"id":"svc","tenant_id":"maclaw-tenant"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/admin/tenants":
			_, _ = w.Write([]byte(`{"items":[{"id":"maclaw-tenant"}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/admin/tenants/maclaw-tenant/users":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"user_member"}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/credentials"):
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"api_key":"key-member","api_secret":"sec-member"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-member","principal":{"user_id":"user_member"}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/instances":
			_, _ = io.WriteString(w, `{"id":"inst_alice"}`)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/instances/"):
			_, _ = io.WriteString(w, `{"id":"inst_alice","metadata":{}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func boundBotService(t *testing.T, tenant, nodeID string, srv *httptest.Server) *botmgmt.Service {
	t.Helper()
	svc := botmgmt.NewService(&botSettingsMem{})
	svc.HTTP = srv.Client()
	// The node srv is reached by its real address here: production calls
	// go through the node tunnel instead.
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

// An older client sends an empty node id when it has no node to offer. That
// is no choice at all, so the account the admin bound to a node keeps its
// bots on that node instead of landing on the public srv.
func TestPostBotEmptyNodeIDKeepsTheBoundNode(t *testing.T) {
	setup := newComputerNodeSetup(t, "alice", true, true)
	srv := nodeSrvStub(t)
	svc := boundBotService(t, store.DefaultTenantID, setup.node.ID, srv)
	rec := postBotWithComputer(t, svc, setup, computerBotAuth(store.DefaultTenantID, "alice"), map[string]any{
		"name":    "bound bot",
		"node_id": "",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	bots, err := svc.BotsForUser(context.Background(), store.DefaultTenantID, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(bots) != 1 || bots[0].NodeID != setup.node.ID {
		t.Fatalf("bots=%+v", bots)
	}
}

// The public srv on purpose is the one thing that overrides the binding.
func TestPostBotSrvChoiceCloudOverridesTheBinding(t *testing.T) {
	setup := newComputerNodeSetup(t, "alice", true, true)
	srv := botViewerStub(t)
	svc := boundBotService(t, store.DefaultTenantID, setup.node.ID, srv)
	rec := postBotWithComputer(t, svc, setup, computerBotAuth(store.DefaultTenantID, "alice"), map[string]any{
		"name":       "cloud bot",
		"srv_choice": "cloud",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	bots, err := svc.BotsForUser(context.Background(), store.DefaultTenantID, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(bots) != 1 || bots[0].NodeID != "" {
		t.Fatalf("bots=%+v", bots)
	}
}
