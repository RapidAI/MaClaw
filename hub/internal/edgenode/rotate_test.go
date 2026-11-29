package edgenode

import (
	"context"
	"testing"
)

func TestRotateCodeReplacesTheSecretWithoutASecondNode(t *testing.T) {
	t.Setenv("HUB_EDGE_NODES", "on")
	reg := NewRegistry(&memSettings{})
	ctx := context.Background()
	if err := reg.SetPolicy(ctx, "tenant-a", Policy{AllowSelf: true, MaxNodes: 1}); err != nil {
		t.Fatal(err)
	}
	code, err := reg.IssueCode(ctx, "tenant-a", "lab")
	if err != nil {
		t.Fatal(err)
	}
	first, err := reg.Enroll(ctx, code.Code, "desk-key", "srv-admin", "v1", true, true, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.SetDirectBase(ctx, first.NodeID, "http://10.0.0.8:18081"); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.IssueCode(ctx, "tenant-a", "another"); err == nil {
		t.Fatal("a tenant at its node cap issued a second node")
	}
	rotate, err := reg.IssueRotateCode(ctx, "tenant-a", first.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	if rotate.NodeID != first.NodeID || !rotate.Rotate {
		t.Fatalf("code = %+v", rotate)
	}
	if _, err := reg.IssueRotateCode(ctx, "tenant-b", first.NodeID); err == nil {
		t.Fatal("another tenant issued a rotation code")
	}
	second, err := reg.Enroll(ctx, rotate.Code, "desk-key-2", "srv-admin", "v2", true, true, "")
	if err != nil {
		t.Fatal(err)
	}
	if !second.Rotated || second.NodeID != first.NodeID || second.NodeSecret == first.NodeSecret || second.HubToken == first.HubToken {
		t.Fatalf("rotated = %+v", second)
	}
	if _, err := reg.Authenticate(ctx, first.NodeID, first.NodeSecret); err == nil {
		t.Fatal("the old secret still opens the tunnel")
	}
	if _, err := reg.Authenticate(ctx, first.NodeID, second.NodeSecret); err != nil {
		t.Fatal(err)
	}
	if reg.TenantForHubToken(first.HubToken) != "" {
		t.Fatal("the old hub token still locks a tenant")
	}
	if reg.TenantForHubToken(second.HubToken) != "tenant-a" {
		t.Fatal("the new hub token was not stored")
	}
	nodes, err := reg.List(ctx, "tenant-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(nodes) != 1 || nodes[0].Version != "v2" || nodes[0].DirectBase != "http://10.0.0.8:18081" {
		t.Fatalf("nodes = %+v", nodes)
	}
}

func TestTunnelAttachDoesNotRestoreAStaleNodeSnapshot(t *testing.T) {
	t.Setenv("HUB_EDGE_NODES", "on")
	reg := NewRegistry(&memSettings{})
	ctx := context.Background()
	code, err := reg.IssueCode(ctx, "tenant-a", "lab")
	if err != nil {
		t.Fatal(err)
	}
	enrolled, err := reg.Enroll(ctx, code.Code, "desk-key", "", "v1", true, false, "")
	if err != nil {
		t.Fatal(err)
	}
	stale, err := reg.Lookup(ctx, enrolled.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.SetDirectBaseAdmin(ctx, enrolled.NodeID, "http://192.168.1.30:18081"); err != nil {
		t.Fatal(err)
	}
	reg.remember(stale)
	node, err := reg.Lookup(ctx, enrolled.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	if node.DirectBase != "http://192.168.1.30:18081" || !node.DirectBaseAdmin {
		t.Fatalf("tunnel attach restored a stale snapshot: %+v", node)
	}
}

func TestRotationCommitKeepsTheCurrentDirectBaseDecision(t *testing.T) {
	t.Setenv("HUB_EDGE_NODES", "on")
	reg := NewRegistry(&memSettings{})
	ctx := context.Background()
	code, err := reg.IssueCode(ctx, "tenant-a", "lab")
	if err != nil {
		t.Fatal(err)
	}
	enrolled, err := reg.Enroll(ctx, code.Code, "desk-key", "", "v1", true, false, "")
	if err != nil {
		t.Fatal(err)
	}
	stale, err := reg.Lookup(ctx, enrolled.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.SetDirectBaseAdmin(ctx, enrolled.NodeID, "http://192.168.1.30:18081"); err != nil {
		t.Fatal(err)
	}
	owner := "alice"
	if err := reg.UpdateNode(ctx, enrolled.NodeID, "renamed", &owner); err != nil {
		t.Fatal(err)
	}
	stale.SecretHash = hashSecret("rotated-secret")
	if err := reg.commitRotation(ctx, stale); err != nil {
		t.Fatal(err)
	}
	node, err := reg.Lookup(ctx, enrolled.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	if node.DirectBase != "http://192.168.1.30:18081" || !node.DirectBaseAdmin || node.Name != "renamed" || node.OwnerUserID != "alice" {
		t.Fatalf("rotation restored a stale admin-field snapshot: %+v", node)
	}
}

func TestDirectBaseReportCannotReplaceAnAdminDecision(t *testing.T) {
	t.Setenv("HUB_EDGE_NODES", "on")
	reg := NewRegistry(&memSettings{})
	ctx := context.Background()
	code, err := reg.IssueCode(ctx, "tenant-a", "lab")
	if err != nil {
		t.Fatal(err)
	}
	enrolled, err := reg.Enroll(ctx, code.Code, "desk-key", "", "v1", true, false, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.SetDirectBaseAdmin(ctx, enrolled.NodeID, "http://192.168.1.30:18081"); err != nil {
		t.Fatal(err)
	}
	if err := reg.SetDirectBaseReport(ctx, enrolled.NodeID, "http://10.2.0.9:18081"); err != nil {
		t.Fatal(err)
	}
	node, err := reg.Lookup(ctx, enrolled.NodeID)
	if err != nil || node.DirectBase != "http://192.168.1.30:18081" || !node.DirectBaseAdmin {
		t.Fatalf("report replaced admin decision: %+v err=%v", node, err)
	}
	if err := reg.SetDirectBase(ctx, enrolled.NodeID, "http://10.2.0.9:18081"); err != nil {
		t.Fatal(err)
	}
	node, _ = reg.Lookup(ctx, enrolled.NodeID)
	if node.DirectBase != "http://10.2.0.9:18081" || node.DirectBaseAdmin {
		t.Fatalf("unconditional repair did not replace the field: %+v", node)
	}
}
