package desktoppool

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestOwnedReachSurvivesAnAdminRename(t *testing.T) {
	pool := New(&memSettings{}, memDir{})
	ctx := context.Background()
	owned, err := pool.AttachOwnedServer(ctx, "tenant-a", "alice", Server{
		Name: "lab", BaseURL: NodeBaseURL("dn_lab"), AccessToken: "desk-token", NodeID: "dn_lab",
	})
	if err != nil {
		t.Fatal(err)
	}
	reach := DesktopReach{
		Mode: "ssh", Host: "192.168.1.49", Port: 22, User: "znsoft",
		HostKey: "ssh-ed25519 AAAA", DeployDir: "/opt/desktopd",
		DesktopdAddr: ":18081", DesktopdPort: 18081,
	}
	if err := pool.SetOwnedReach(ctx, "tenant-a", "alice", owned.ID, reach); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.UpdateServer(ctx, "tenant-a", owned.ID, Server{
		Name: "renamed", BaseURL: owned.BaseURL,
	}, false); err != nil {
		t.Fatal(err)
	}
	servers, _, err := pool.OwnedServers(ctx, "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(servers) != 1 {
		t.Fatalf("servers = %d", len(servers))
	}
	got := servers[0]
	if got.Name != "renamed" || got.ReachHost != "192.168.1.49" || got.ReachUser != "znsoft" || got.ReachPort != 22 || got.DeployDir != "/opt/desktopd" || got.DesktopdPort != 18081 || got.ReachHostKey != "ssh-ed25519 AAAA" {
		t.Fatalf("reach was not kept: %+v", got)
	}
	if err := pool.SetOwnedReach(ctx, "tenant-a", "bob", owned.ID, DesktopReach{Host: "10.0.0.2"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other user = %v", err)
	}
	if err := pool.SetOwnedReach(ctx, "tenant-a", "alice", owned.ID, DesktopReach{Host: "bad host"}); err == nil {
		t.Fatal("a host with a space was stored")
	}
	if err := pool.SetOwnedReach(ctx, "tenant-a", "alice", owned.ID, DesktopReach{
		Host: "10.0.0.2", HostKey: "-----BEGIN OPENSSH PRIVATE KEY-----\nabc",
	}); err == nil || !strings.Contains(err.Error(), "host key") {
		t.Fatalf("private key = %v", err)
	}
	if err := pool.SetOwnedReach(ctx, "tenant-a", "alice", owned.ID, DesktopReach{Host: "2001:db8::1", User: "root"}); err != nil {
		t.Fatal(err)
	}
	if err := pool.SetOwnedReach(ctx, "tenant-a", "alice", owned.ID, DesktopReach{Host: "[2001:db8::10]"}); err != nil {
		t.Fatal(err)
	}
	servers, _, err = pool.OwnedServers(ctx, "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if servers[0].ReachHost != "2001:db8::10" {
		t.Fatalf("bracketed host stored as %q", servers[0].ReachHost)
	}
	if err := pool.SetOwnedReach(ctx, "tenant-a", "alice", owned.ID, DesktopReach{Host: "2001:0db8:0000:0000:0000:0000:0000:0001"}); err != nil {
		t.Fatal(err)
	}
	servers, _, err = pool.OwnedServers(ctx, "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if servers[0].ReachHost != "2001:db8::1" {
		t.Fatalf("expanded host stored as %q", servers[0].ReachHost)
	}
	if err := pool.SetOwnedReach(ctx, "tenant-a", "alice", owned.ID, DesktopReach{Host: "Hub-Qianxin.MyPapers.Top"}); err != nil {
		t.Fatal(err)
	}
	servers, _, err = pool.OwnedServers(ctx, "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if servers[0].ReachHost != "Hub-Qianxin.MyPapers.Top" {
		t.Fatalf("hostname stored as %q", servers[0].ReachHost)
	}
	if err := pool.SetOwnedReach(ctx, "tenant-a", "alice", owned.ID, DesktopReach{Host: "fe80::1%eth0"}); err == nil {
		t.Fatal("a zone id was stored")
	}
	if err := pool.SetOwnedReach(ctx, "tenant-a", "alice", owned.ID, DesktopReach{Host: "not_a_host:22"}); err == nil {
		t.Fatal("a colon that is not an address was stored")
	}
	if err := pool.SetOwnedReach(ctx, "tenant-a", "alice", owned.ID, DesktopReach{}); err != nil {
		t.Fatal(err)
	}
	servers, _, err = pool.OwnedServers(ctx, "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if servers[0].ReachHost != "" || servers[0].ReachUser != "" || servers[0].DeployDir != "" {
		t.Fatalf("empty reach did not clear: %+v", servers[0])
	}
}
