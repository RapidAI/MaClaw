package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/RapidAI/CodeClaw/hub/internal/desktoppool"
	"github.com/RapidAI/CodeClaw/hub/internal/edgenode"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

// desktopEnvRegisterAuth is the identity the direct registration sees: one
// signed-in account that is also reachable by email.
func desktopEnvRegisterAuth() desktopClaimAuth {
	return desktopClaimAuth{
		tenantID: "tenant-a",
		userID:   "u-alice",
		users: desktopClaimUsers{items: []*store.User{
			{ID: "u-alice", TenantID: "tenant-a", Email: "alice@example.com"},
			{ID: "u-bob", TenantID: "tenant-a", Email: "bob@example.com"},
		}},
	}
}

func desktopEnvRegisterRequest(t *testing.T, handler http.HandlerFunc, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/bots/desktop-env/enroll", bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("X-Machine-ID", "machine-1")
	rec := httptest.NewRecorder()
	handler(rec, req)
	return rec
}

func desktopEnvRegisterHandler(t *testing.T) (http.HandlerFunc, *edgenode.Registry, *desktoppool.Pool) {
	t.Helper()
	t.Setenv("HUB_EDGE_NODES", "on")
	settings := &edgeMemSettings{}
	reg := edgenode.NewRegistry(settings)
	pool := desktoppool.New(settings, nil)
	return PostDesktopEnvRegisterHandler(desktopEnvRegisterAuth(), reg, pool, nil), reg, pool
}

// The client registers itself: no code is carried, and the hub issues and
// spends the one-time code inside the call.
func TestDesktopEnvRegisterAddsAComputerOfTheSignedInAccount(t *testing.T) {
	handler, reg, pool := desktopEnvRegisterHandler(t)
	rec := desktopEnvRegisterRequest(t, handler, map[string]any{
		"name": "MacBook-Pro", "device": "macos", "desktopd_key": "key-1", "version": "gui-desktopd",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("register %d %s", rec.Code, rec.Body.String())
	}
	var out struct {
		NodeID  string `json:"node_id"`
		Secret  string `json:"node_secret"`
		Account string `json:"account"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.NodeID == "" || out.Secret == "" {
		t.Fatalf("no credentials %s", rec.Body.String())
	}
	if out.Account != "u-alice" {
		t.Fatalf("the computer belongs to %q", out.Account)
	}
	node, err := reg.Lookup(context.Background(), out.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	if node.OwnerUserID != "u-alice" || node.DeviceKind != "macos" || node.HostKind != "gui" {
		t.Fatalf("the node is %+v", node)
	}
	// The computer joins the account list, so another machine of the same
	// account can pick it when it creates a bot.
	servers, _, err := pool.OwnedServers(context.Background(), "tenant-a", "u-alice")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, server := range servers {
		if server.NodeID == out.NodeID {
			found = true
		}
	}
	if !found {
		t.Fatalf("the computer is not in the account list: %+v", servers)
	}
}

// The own account may be named by the address the person knows it by.
func TestDesktopEnvRegisterAcceptsTheOwnAccountByEmail(t *testing.T) {
	handler, _, _ := desktopEnvRegisterHandler(t)
	rec := desktopEnvRegisterRequest(t, handler, map[string]any{
		"account": "Alice@Example.com", "name": "MacBook-Pro", "device": "macos", "desktopd_key": "key-1",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("register %d %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Account string `json:"account"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Account != "u-alice" {
		t.Fatalf("the computer belongs to %q", out.Account)
	}
}

// Another account is not the caller's own: that registration needs the
// verification code flow, which proves the caller may name it.
func TestDesktopEnvRegisterRefusesAnotherAccount(t *testing.T) {
	handler, reg, _ := desktopEnvRegisterHandler(t)
	rec := desktopEnvRegisterRequest(t, handler, map[string]any{
		"account": "bob@example.com", "name": "MacBook-Pro", "device": "macos", "desktopd_key": "key-1",
	})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("register %d %s", rec.Code, rec.Body.String())
	}
	var failure struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &failure); err != nil {
		t.Fatal(err)
	}
	if failure.Code != "DESKTOP_ENV_ACCOUNT" {
		t.Fatalf("the refusal is %q", failure.Code)
	}
	// Nothing was registered for that account.
	owned, err := desktopEnvOwnedNodes(reg, "tenant-a", "u-bob")
	if err != nil {
		t.Fatal(err)
	}
	if len(owned) != 0 {
		t.Fatalf("the refused registration created %d nodes", len(owned))
	}
}

// desktopEnvOwnedNodes are the nodes of one account in one tenant.
func desktopEnvOwnedNodes(reg *edgenode.Registry, tenantID, userID string) ([]edgenode.Node, error) {
	out := []edgenode.Node{}
	nodes, err := reg.List(context.Background(), tenantID)
	if err != nil {
		return nil, err
	}
	for _, node := range nodes {
		if node.OwnerUserID == userID {
			out = append(out, node)
		}
	}
	return out, nil
}

func TestDesktopEnvRegisterRefusesAnUnknownDeviceAndAMissingKey(t *testing.T) {
	handler, _, _ := desktopEnvRegisterHandler(t)
	rec := desktopEnvRegisterRequest(t, handler, map[string]any{
		"name": "MacBook-Pro", "device": "windows", "desktopd_key": "key-1",
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown device %d %s", rec.Code, rec.Body.String())
	}
	rec = desktopEnvRegisterRequest(t, handler, map[string]any{
		"name": "MacBook-Pro", "device": "macos",
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing key %d %s", rec.Code, rec.Body.String())
	}
}
