package httpapi

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/edgelink"
	"github.com/RapidAI/CodeClaw/hub/internal/desktoppool"
	"github.com/RapidAI/CodeClaw/hub/internal/edgenode"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

// A personal node that enrolled as srv-only (私有云端服务) and later got
// desktopd installed is upgraded to a computer, and the desktop service
// record is created for its owner.
func TestAdoptLiveDesktopdUpgradesASrvOnlyNodeAndAddsItsServiceRecord(t *testing.T) {
	t.Setenv("HUB_EDGE_NODES", "on")
	settings := &edgeMemSettings{}
	reg := edgenode.NewRegistry(settings)
	pool := desktoppool.New(settings, nil)
	ctx := context.Background()
	code, err := reg.IssueOwnedCode(ctx, store.DefaultTenantID, "alice", "srv-box")
	if err != nil {
		t.Fatal(err)
	}
	enrolled, err := reg.Enroll(ctx, code.Code, "desk-key", "srv-admin", "v1", false, true, "")
	if err != nil {
		t.Fatal(err)
	}
	before, err := reg.Lookup(ctx, enrolled.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	if before.HasDesktopd || before.DesktopdKey != "desk-key" {
		t.Fatalf("fixture node = %+v", before)
	}
	if !adoptLiveDesktopd(ctx, reg, pool, store.DefaultTenantID, enrolled.NodeID) {
		t.Fatal("a live desktopd was not adopted")
	}
	node, err := reg.Lookup(ctx, enrolled.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	if !node.HasDesktopd || !node.HasSrv || node.DesktopdKey != "desk-key" || node.OwnerUserID != "alice" {
		t.Fatalf("adopted node = %+v", node)
	}
	servers, active, err := pool.OwnedServers(ctx, store.DefaultTenantID, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(servers) != 1 || servers[0].NodeID != enrolled.NodeID || servers[0].AccessToken != "desk-key" || servers[0].OwnerUserID != "alice" || active != servers[0].ID {
		t.Fatalf("servers=%+v active=%q", servers, active)
	}
	// The second probe of an already upgraded node changes nothing.
	if adoptLiveDesktopd(ctx, reg, pool, store.DefaultTenantID, enrolled.NodeID) {
		t.Fatal("adoption ran twice for an already upgraded node")
	}
	again, _, err := pool.OwnedServers(ctx, store.DefaultTenantID, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(again) != 1 {
		t.Fatalf("adoption duplicated the service row: %+v", again)
	}
}

func TestAdoptLiveDesktopdRefusesAMismatchedTenantOrMissingKey(t *testing.T) {
	t.Setenv("HUB_EDGE_NODES", "on")
	settings := &edgeMemSettings{}
	reg := edgenode.NewRegistry(settings)
	pool := desktoppool.New(settings, nil)
	ctx := context.Background()
	code, err := reg.IssueOwnedCode(ctx, store.DefaultTenantID, "alice", "srv-box")
	if err != nil {
		t.Fatal(err)
	}
	enrolled, err := reg.Enroll(ctx, code.Code, "desk-key", "srv-admin", "v1", false, true, "")
	if err != nil {
		t.Fatal(err)
	}
	if adoptLiveDesktopd(ctx, reg, pool, "tenant-other", enrolled.NodeID) {
		t.Fatal("a mismatched tenant adopted the node")
	}
	node, err := reg.Lookup(ctx, enrolled.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	if node.HasDesktopd {
		t.Fatal("a mismatched tenant flipped the node")
	}
	if servers, _, err := pool.OwnedServers(ctx, store.DefaultTenantID, "alice"); err != nil || len(servers) != 0 {
		t.Fatalf("a mismatched tenant wrote a service row: %+v err=%v", servers, err)
	}

	code2, err := reg.IssueOwnedCode(ctx, store.DefaultTenantID, "bob", "srv-box-2")
	if err != nil {
		t.Fatal(err)
	}
	enrolled2, err := reg.Enroll(ctx, code2.Code, "", "srv-admin", "v1", false, true, "")
	if err != nil {
		t.Fatal(err)
	}
	if adoptLiveDesktopd(ctx, reg, pool, store.DefaultTenantID, enrolled2.NodeID) {
		t.Fatal("a node without a desktopd key was adopted")
	}
	node2, err := reg.Lookup(ctx, enrolled2.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	if node2.HasDesktopd {
		t.Fatal("a node without a desktopd key was flipped")
	}
}

// The desktop service record is written before the node is flipped: when the
// pool refuses it the node stays srv-only, and a later probe can retry.
func TestAdoptLiveDesktopdKeepsTheNodeSrvOnlyWhenThePoolWriteFails(t *testing.T) {
	t.Setenv("HUB_EDGE_NODES", "on")
	settings := &gatedDesktopPoolSettings{}
	reg := edgenode.NewRegistry(settings)
	pool := desktoppool.New(settings, nil)
	ctx := context.Background()
	code, err := reg.IssueOwnedCode(ctx, store.DefaultTenantID, "alice", "srv-box")
	if err != nil {
		t.Fatal(err)
	}
	enrolled, err := reg.Enroll(ctx, code.Code, "desk-key", "srv-admin", "v1", false, true, "")
	if err != nil {
		t.Fatal(err)
	}
	settings.failPool = true
	if adoptLiveDesktopd(ctx, reg, pool, store.DefaultTenantID, enrolled.NodeID) {
		t.Fatal("adoption succeeded although the service row was not stored")
	}
	node, err := reg.Lookup(ctx, enrolled.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	if node.HasDesktopd {
		t.Fatal("the node was flipped without a desktop service record")
	}
	settings.failPool = false
	if !adoptLiveDesktopd(ctx, reg, pool, store.DefaultTenantID, enrolled.NodeID) {
		t.Fatal("adoption did not retry after the pool recovered")
	}
	servers, _, err := pool.OwnedServers(ctx, store.DefaultTenantID, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(servers) != 1 || servers[0].NodeID != enrolled.NodeID {
		t.Fatalf("servers=%+v", servers)
	}
}

// The full automatic claim: a srv-only node's tunnel reaches a healthy
// desktopd, the broker probe reports it, and the Hub upgrades the node and
// adds its service row with no admin action.
func TestLiveDesktopdProbeAdoptsASrvOnlyNodeThroughTheTunnel(t *testing.T) {
	t.Setenv("HUB_EDGE_NODES", "on")
	desktopd := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/health":
			_, _ = w.Write([]byte(`{"ok":true,"version":"1.2.3"}`))
		case "/version":
			_, _ = w.Write([]byte(`{"version":"8.8.0.9"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer desktopd.Close()

	settings := &edgeMemSettings{}
	reg := edgenode.NewRegistry(settings)
	pool := desktoppool.New(settings, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	code, err := reg.IssueOwnedCode(ctx, store.DefaultTenantID, "alice", "srv-box")
	if err != nil {
		t.Fatal(err)
	}
	enrolled, err := reg.Enroll(ctx, code.Code, "desk-key", "srv-admin", "v1", false, true, "")
	if err != nil {
		t.Fatal(err)
	}
	node, err := reg.Lookup(ctx, enrolled.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	left, right := net.Pipe()
	defer left.Close()
	go func() {
		_ = edgelink.Serve(left, map[string]string{
			edgelink.TargetDesktopd: desktopd.Listener.Addr().String(),
			edgelink.TargetSrv:      desktopd.Listener.Addr().String(),
		})
	}()
	broker := edgenode.NewBroker(reg)
	broker.OnDesktopdLive = func(tenantID, nodeID string) {
		adoptLiveDesktopd(context.Background(), reg, pool, tenantID, nodeID)
	}
	go func() { _ = broker.Attach(ctx, node, right) }()

	deadline := time.Now().Add(3 * time.Second)
	for {
		current, lookupErr := reg.Lookup(context.Background(), enrolled.NodeID)
		if lookupErr == nil && current.HasDesktopd && current.DesktopdKey == "desk-key" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the node was not upgraded: node=%+v err=%v", current, lookupErr)
		}
		time.Sleep(20 * time.Millisecond)
	}
	servers, _, err := pool.OwnedServers(context.Background(), store.DefaultTenantID, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(servers) != 1 || servers[0].NodeID != enrolled.NodeID || servers[0].AccessToken != "desk-key" {
		t.Fatalf("servers=%+v", servers)
	}
}

// After a live desktopd is adopted, the account list offers the node as a
// normal computer: one entry with a server id and no no_desktop mark, which
// is what makes it selectable as 本机运行 in the bot creation dialog.
func TestAdoptLiveDesktopdMakesTheNodeSelectableAsAComputer(t *testing.T) {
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
	enrolled, err := reg.Enroll(ctx, code.Code, "desk-key", "srv-admin", "v1", false, true, "")
	if err != nil {
		t.Fatal(err)
	}
	before, err := selfDesktopList(ctx, pool, reg, broker, store.DefaultTenantID, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(before.Nodes) != 1 || !before.Nodes[0].NoDesktop {
		t.Fatalf("before adoption: %+v", before.Nodes)
	}
	if !adoptLiveDesktopd(ctx, reg, pool, store.DefaultTenantID, enrolled.NodeID) {
		t.Fatal("a live desktopd was not adopted")
	}
	after, err := selfDesktopList(ctx, pool, reg, broker, store.DefaultTenantID, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(after.Nodes) != 1 {
		t.Fatalf("after adoption: %+v", after.Nodes)
	}
	entry := after.Nodes[0]
	if entry.NodeID != enrolled.NodeID || entry.NoDesktop || entry.ServerID == "" || entry.Name != "private-srv" {
		t.Fatalf("entry = %+v", entry)
	}
}

// A srv-only node that reconnects reporting a desktopd key the Hub has not
// stored yet (DESKTOPD_TOKEN sits in desktopd.env while the enrolled key was
// empty) must have that refreshed key used by the tunnel probe, not the old
// record: the link hello heals the key, the fresh lookup hands it to Attach,
// and the healthy desktopd then gets adopted end to end.
func TestEdgeLinkRefreshedKeyAdoptsASrvOnlyDesktop(t *testing.T) {
	t.Setenv("HUB_EDGE_NODES", "on")
	desktopd := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/health":
			if r.Header.Get("Authorization") != "Bearer key-new" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"ok":true,"version":"1.2.3"}`))
		case "/version":
			_, _ = w.Write([]byte(`{"version":"8.8.0.9"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer desktopd.Close()

	settings := &edgeMemSettings{}
	reg := edgenode.NewRegistry(settings)
	pool := desktoppool.New(settings, nil)
	broker := edgenode.NewBroker(reg)
	broker.OnDesktopdLive = func(tenantID, nodeID string) {
		adoptLiveDesktopd(context.Background(), reg, pool, tenantID, nodeID)
	}
	ctx, cancel := context.WithCancel(context.Background())
	code, err := reg.IssueOwnedCode(ctx, store.DefaultTenantID, "alice", "srv-box")
	if err != nil {
		t.Fatal(err)
	}
	enrolled, err := reg.Enroll(ctx, code.Code, "key-old", "srv-admin", "v1", false, true, "")
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(GetEdgeLinkHandler(reg, broker, nil, pool))
	defer func() {
		cancel()
		server.Close()
	}()
	link, err := edgelink.LinkURL(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- edgelink.ServeLink(ctx, link, enrolled.NodeID, enrolled.NodeSecret, "key-new", map[string]string{
			edgelink.TargetDesktopd: desktopd.Listener.Addr().String(),
			edgelink.TargetSrv:      desktopd.Listener.Addr().String(),
		}, nil)
	}()

	deadline := time.Now().Add(5 * time.Second)
	for {
		node, lookupErr := reg.Lookup(context.Background(), enrolled.NodeID)
		if lookupErr == nil && node.HasDesktopd && node.DesktopdKey == "key-new" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the refreshed key did not adopt desktopd: node=%+v err=%v", node, lookupErr)
		}
		time.Sleep(20 * time.Millisecond)
	}
	servers, _, err := pool.OwnedServers(context.Background(), store.DefaultTenantID, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(servers) != 1 || servers[0].NodeID != enrolled.NodeID || servers[0].AccessToken != "key-new" {
		t.Fatalf("servers=%+v", servers)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("the link did not stop after cancel")
	}
}

// A failed registry write after the desktop service row was created must
// leave no orphan row behind, and a later probe retries cleanly.
type adoptFailEdgeSettings struct {
	edgeMemSettings
	failEdge bool
}

func (m *adoptFailEdgeSettings) Set(ctx context.Context, key, value string) error {
	if m.failEdge && strings.Contains(key, "edge_nodes") {
		return errors.New("edge node store down")
	}
	return m.edgeMemSettings.Set(ctx, key, value)
}

func TestAdoptLiveDesktopdRollsBackTheNewServiceRowWhenTheRegistryWriteFails(t *testing.T) {
	t.Setenv("HUB_EDGE_NODES", "on")
	settings := &adoptFailEdgeSettings{}
	reg := edgenode.NewRegistry(settings)
	pool := desktoppool.New(settings, nil)
	ctx := context.Background()
	code, err := reg.IssueOwnedCode(ctx, store.DefaultTenantID, "alice", "srv-box")
	if err != nil {
		t.Fatal(err)
	}
	enrolled, err := reg.Enroll(ctx, code.Code, "desk-key", "srv-admin", "v1", false, true, "")
	if err != nil {
		t.Fatal(err)
	}
	settings.failEdge = true
	if adoptLiveDesktopd(ctx, reg, pool, store.DefaultTenantID, enrolled.NodeID) {
		t.Fatal("adoption succeeded although the node record could not be stored")
	}
	node, err := reg.Lookup(ctx, enrolled.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	if node.HasDesktopd {
		t.Fatal("the node was flipped without a stored record")
	}
	servers, _, err := pool.OwnedServers(ctx, store.DefaultTenantID, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(servers) != 0 {
		t.Fatalf("a failed registry write left a service row behind: %+v", servers)
	}
	settings.failEdge = false
	if !adoptLiveDesktopd(ctx, reg, pool, store.DefaultTenantID, enrolled.NodeID) {
		t.Fatal("adoption did not recover after the registry recovered")
	}
	servers, _, err = pool.OwnedServers(ctx, store.DefaultTenantID, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(servers) != 1 || servers[0].NodeID != enrolled.NodeID {
		t.Fatalf("servers=%+v", servers)
	}
}

// A shared node (no owner) that gains desktopd becomes a computer service
// that is still shared: adoption never assigns it to a user, so it only
// appears in an account's computer list after an admin assigns 使用范围.
func TestAdoptLiveDesktopdLeavesASharedNodeWithoutAnAssignment(t *testing.T) {
	t.Setenv("HUB_EDGE_NODES", "on")
	settings := &edgeMemSettings{}
	reg := edgenode.NewRegistry(settings)
	pool := desktoppool.New(settings, nil)
	broker := edgenode.NewBroker(reg)
	ctx := context.Background()
	code, err := reg.IssueCode(ctx, store.DefaultTenantID, "shared-srv")
	if err != nil {
		t.Fatal(err)
	}
	enrolled, err := reg.Enroll(ctx, code.Code, "desk-key", "srv-admin", "v1", false, true, "")
	if err != nil {
		t.Fatal(err)
	}
	if !adoptLiveDesktopd(ctx, reg, pool, store.DefaultTenantID, enrolled.NodeID) {
		t.Fatal("a live desktopd was not adopted")
	}
	node, err := reg.Lookup(ctx, enrolled.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	if !node.HasDesktopd || !node.HasSrv || node.OwnerUserID != "" {
		t.Fatalf("adopted shared node = %+v", node)
	}
	view, err := pool.View(ctx, store.DefaultTenantID)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Servers) != 1 || view.Servers[0].NodeID != enrolled.NodeID || view.Servers[0].OwnerID != "" {
		t.Fatalf("servers=%+v", view.Servers)
	}
	if len(view.Assignments) != 0 {
		t.Fatalf("adoption assigned a shared machine to users: %+v", view.Assignments)
	}
	list, err := selfDesktopList(ctx, pool, reg, broker, store.DefaultTenantID, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Nodes) != 0 {
		t.Fatalf("a shared machine appeared in a user's computer list: %+v", list.Nodes)
	}
}
