package desktoppool

import (
	"context"
	"testing"
)

// A node with a desktop service row can be picked as the computer a bot
// drives; a node without one is a private service only. The admin needs to
// tell them apart before it says that a scope change reached the user.
func TestNodeDesktopCountAndNodeIDsWithDesktop(t *testing.T) {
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
	ids, err := pool.NodeIDsWithDesktop(ctx, "tenant-a")
	if err != nil || !ids["dn_lab"] || ids["dn_srv"] {
		t.Fatalf("ids = %+v err=%v", ids, err)
	}
}
