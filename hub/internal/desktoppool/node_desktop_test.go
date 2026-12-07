package desktoppool

import (
	"context"
	"testing"
)

// A node with a desktop service row can be picked as the computer a bot
// drives; a node without one is a private service only. The admin needs to
// tell them apart before it says that a scope change reached the user, and
// the account list needs both the owned services and the nodes that own a
// desktop at all — from one read of the tenant record.
func TestNodeDesktopCountAndOwnedServersWithDesktopNodes(t *testing.T) {
	pool := New(&memSettings{}, memDir{})
	ctx := context.Background()
	if _, err := pool.AttachOwnedServer(ctx, "tenant-a", "alice", Server{
		Name: "lab", BaseURL: NodeBaseURL("dn_lab"), AccessToken: "desk-token", NodeID: "dn_lab",
	}); err != nil {
		t.Fatal(err)
	}
	count, err := pool.NodeDesktopCount(ctx, "tenant-a", "dn_lab")
	if err != nil || count != 1 {
		t.Fatalf("count = %d err=%v", count, err)
	}
	count, err = pool.NodeDesktopCount(ctx, "tenant-a", "dn_srv")
	if err != nil || count != 0 {
		t.Fatalf("count of a node without a desktop = %d err=%v", count, err)
	}
	servers, active, withDesktop, err := pool.OwnedServersWithDesktopNodes(ctx, "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(servers) != 1 || servers[0].NodeID != "dn_lab" {
		t.Fatalf("servers = %+v", servers)
	}
	if active != servers[0].ID {
		t.Fatalf("active = %q, want the service just attached", active)
	}
	if !withDesktop["dn_lab"] || withDesktop["dn_srv"] {
		t.Fatalf("withDesktop = %+v", withDesktop)
	}
}
