package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/hub/internal/desktoppool"
	"github.com/RapidAI/CodeClaw/hub/internal/edgenode"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

// A private service without a desktop (私有云端服务) has no desktop service
// row, so the account list used to be empty for its owner. The owner must
// see the service, marked as one that shows no screen.
func TestSelfDesktopListKeepsTheOwnServiceWithoutADesktop(t *testing.T) {
	t.Setenv("HUB_EDGE_NODES", "on")
	settings := &edgeMemSettings{}
	reg := edgenode.NewRegistry(settings)
	pool := desktoppool.New(settings, nil)
	broker := edgenode.NewBroker(reg)
	ctx := context.Background()

	code, err := reg.IssueOwnedCode(ctx, store.DefaultTenantID, "alice", "private-srv")
	if err != nil {
		t.Fatal(err)
	}
	mine, err := reg.Enroll(ctx, code.Code, "", "srv-admin", "v1", false, true, "")
	if err != nil {
		t.Fatal(err)
	}
	otherCode, err := reg.IssueOwnedCode(ctx, store.DefaultTenantID, "bob", "bob-srv")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Enroll(ctx, otherCode.Code, "", "srv-admin", "v1", false, true, ""); err != nil {
		t.Fatal(err)
	}

	view, err := selfDesktopList(ctx, pool, reg, broker, store.DefaultTenantID, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Nodes) != 1 {
		t.Fatalf("nodes = %+v", view.Nodes)
	}
	entry := view.Nodes[0]
	if entry.NodeID != mine.NodeID {
		t.Fatalf("node = %+v, want %s", entry, mine.NodeID)
	}
	if !entry.NoDesktop {
		t.Fatalf("a service without a desktop must be marked: %+v", entry)
	}
	if entry.Name != "private-srv" {
		t.Fatalf("name = %q", entry.Name)
	}
	if entry.WithSrv == nil || !*entry.WithSrv {
		t.Fatalf("with_srv = %v", entry.WithSrv)
	}
}

// A node with a desktop is listed once, through its desktop row.
func TestSelfDesktopListDoesNotDuplicateADesktopNode(t *testing.T) {
	t.Setenv("HUB_EDGE_NODES", "on")
	settings := &edgeMemSettings{}
	reg := edgenode.NewRegistry(settings)
	pool := desktoppool.New(settings, nil)
	broker := edgenode.NewBroker(reg)
	ctx := context.Background()

	code, err := reg.IssueOwnedCode(ctx, store.DefaultTenantID, "alice", "desk")
	if err != nil {
		t.Fatal(err)
	}
	desk, err := reg.Enroll(ctx, code.Code, "desk-key", "srv-admin", "v1", true, true, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.AttachOwnedServer(ctx, store.DefaultTenantID, "alice", desktoppool.Server{
		Name: "desk", BaseURL: desktoppool.NodeBaseURL(desk.NodeID), AccessToken: "desk-key", NodeID: desk.NodeID,
	}); err != nil {
		t.Fatal(err)
	}

	view, err := selfDesktopList(ctx, pool, reg, broker, store.DefaultTenantID, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Nodes) != 1 {
		t.Fatalf("nodes = %+v", view.Nodes)
	}
	entry := view.Nodes[0]
	if entry.NodeID != desk.NodeID || entry.NoDesktop {
		t.Fatalf("entry = %+v", entry)
	}
	if entry.ServerID == "" {
		t.Fatalf("the desktop row must carry its server id: %+v", entry)
	}
}

// The scope of a node without a desktop service cannot reach a user's
// computer list, so the Hub says so instead of saving silently.
func TestNodeSettingsWarnsWhenTheScopeCannotReachAComputer(t *testing.T) {
	t.Setenv("HUB_EDGE_NODES", "on")
	settings := &edgeMemSettings{}
	reg := edgenode.NewRegistry(settings)
	pool := desktoppool.New(settings, nil)
	ctx := context.Background()

	code, err := reg.IssueCode(ctx, store.DefaultTenantID, "private-srv")
	if err != nil {
		t.Fatal(err)
	}
	enrolled, err := reg.Enroll(ctx, code.Code, "", "srv-admin", "v1", false, true, "")
	if err != nil {
		t.Fatal(err)
	}
	post := func(body string) map[string]any {
		out := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/admin/bots/nodes/"+enrolled.NodeID+"/settings", strings.NewReader(body))
		req.SetPathValue("id", enrolled.NodeID)
		PostEdgeNodeSettingsAdminHandler(reg, pool, nil).ServeHTTP(out, req)
		if out.Code != http.StatusOK {
			t.Fatalf("settings %d %s", out.Code, out.Body.String())
		}
		var view map[string]any
		if err := json.Unmarshal(out.Body.Bytes(), &view); err != nil {
			t.Fatal(err)
		}
		return view
	}

	view := post(`{"name":"private-srv","owner_user_id":"alice"}`)
	if view["warning_code"] != "NODE_WITHOUT_DESKTOP" {
		t.Fatalf("warning = %v body %v", view["warning_code"], view)
	}
	if text, _ := view["warning"].(string); text == "" {
		t.Fatalf("warning text missing: %v", view)
	}
	// The scope still moved: the service is the account's own now.
	node, err := reg.Lookup(ctx, enrolled.NodeID)
	if err != nil || node.OwnerUserID != "alice" {
		t.Fatalf("node owner = %q err=%v", node.OwnerUserID, err)
	}
	// A rename that does not touch the scope is not a scope change.
	again := post(`{"name":"private-srv-2","owner_user_id":"alice"}`)
	if _, warned := again["warning_code"]; warned {
		t.Fatalf("a rename must not warn: %v", again)
	}
}

// A node with a desktop service row reaches the user's computer list, so
// its scope change has nothing to warn about.
func TestNodeSettingsStaysQuietWhenTheNodeHasADesktop(t *testing.T) {
	t.Setenv("HUB_EDGE_NODES", "on")
	settings := &edgeMemSettings{}
	reg := edgenode.NewRegistry(settings)
	pool := desktoppool.New(settings, nil)
	ctx := context.Background()

	code, err := reg.IssueOwnedCode(ctx, store.DefaultTenantID, "alice", "desk")
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	enroll := httptest.NewRequest(http.MethodPost, "/api/v1/edge/enroll", strings.NewReader(`{"code":"`+code.Code+`","desktopd_key":"key-1","version":"v1","has_desktopd":true}`))
	PostEdgeEnrollHandler(reg, pool, nil).ServeHTTP(rec, enroll)
	if rec.Code != http.StatusCreated {
		t.Fatalf("enroll %d %s", rec.Code, rec.Body.String())
	}
	var enrolled edgenode.EnrollResult
	if err := json.Unmarshal(rec.Body.Bytes(), &enrolled); err != nil {
		t.Fatal(err)
	}

	out := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/admin/bots/nodes/"+enrolled.NodeID+"/settings", strings.NewReader(`{"name":"desk","owner_user_id":"bob"}`))
	req.SetPathValue("id", enrolled.NodeID)
	PostEdgeNodeSettingsAdminHandler(reg, pool, nil).ServeHTTP(out, req)
	if out.Code != http.StatusOK {
		t.Fatalf("settings %d %s", out.Code, out.Body.String())
	}
	var view map[string]any
	if err := json.Unmarshal(out.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if _, warned := view["warning_code"]; warned {
		t.Fatalf("a node with a desktop must not warn: %v", view)
	}
}
// Another account’s desktop must not hide the caller’s own service: the
// service has no desktop row of its own, so it belongs in the account list
// even though the tenant has desktops.
func TestSelfDesktopListKeepsTheOwnServiceBesideAnotherDesktop(t *testing.T) {
	t.Setenv("HUB_EDGE_NODES", "on")
	settings := &edgeMemSettings{}
	reg := edgenode.NewRegistry(settings)
	pool := desktoppool.New(settings, nil)
	broker := edgenode.NewBroker(reg)
	ctx := context.Background()

	code, err := reg.IssueOwnedCode(ctx, store.DefaultTenantID, "alice", "private-srv")
	if err != nil {
		t.Fatal(err)
	}
	mine, err := reg.Enroll(ctx, code.Code, "", "srv-admin", "v1", false, true, "")
	if err != nil {
		t.Fatal(err)
	}
	otherCode, err := reg.IssueOwnedCode(ctx, store.DefaultTenantID, "bob", "bob-desk")
	if err != nil {
		t.Fatal(err)
	}
	desk, err := reg.Enroll(ctx, otherCode.Code, "desk-key", "srv-admin", "v1", true, true, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.AttachOwnedServer(ctx, store.DefaultTenantID, "bob", desktoppool.Server{
		Name: "desk", BaseURL: desktoppool.NodeBaseURL(desk.NodeID), AccessToken: "desk-key", NodeID: desk.NodeID,
	}); err != nil {
		t.Fatal(err)
	}

	view, err := selfDesktopList(ctx, pool, reg, broker, store.DefaultTenantID, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Nodes) != 1 {
		t.Fatalf("nodes = %+v", view.Nodes)
	}
	if view.Nodes[0].NodeID != mine.NodeID || !view.Nodes[0].NoDesktop {
		t.Fatalf("entry = %+v", view.Nodes[0])
	}
}

