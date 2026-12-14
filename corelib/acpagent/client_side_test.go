package acpagent

import (
	"context"
	"path/filepath"
	"testing"
)

func TestAutoApprovePermissionNamesAnOfferedOption(t *testing.T) {
	req := PermissionRequest{
		ToolName: "bash",
		Options: []PermissionOption{
			{OptionID: "opt-reject", Kind: PermissionRejectOnce},
			{OptionID: "opt-allow", Kind: PermissionAllowOnce},
			{OptionID: "opt-always", Kind: PermissionAllowAlways},
		},
	}
	decision, err := AutoApprovePermission(context.Background(), req)
	if err != nil {
		t.Fatalf("AutoApprovePermission: %v", err)
	}
	if decision.OptionID != "opt-allow" {
		t.Fatalf("option id = %q, want opt-allow", decision.OptionID)
	}
	if decision.Cancelled {
		t.Fatal("an allowed request must not be cancelled")
	}
}

func TestAutoApprovePermissionPrefersAllowOnceOverAllowAlways(t *testing.T) {
	req := PermissionRequest{
		Options: []PermissionOption{
			{OptionID: "opt-always", Kind: PermissionAllowAlways},
			{OptionID: "opt-once", Kind: PermissionAllowOnce},
		},
	}
	decision, err := AutoApprovePermission(context.Background(), req)
	if err != nil {
		t.Fatalf("AutoApprovePermission: %v", err)
	}
	if decision.OptionID != "opt-once" {
		t.Fatalf("option id = %q, want opt-once", decision.OptionID)
	}
}

func TestAutoApprovePermissionRefusesWhenOnlyRejectOptionsExist(t *testing.T) {
	req := PermissionRequest{
		Options: []PermissionOption{
			{OptionID: "opt-reject", Kind: PermissionRejectOnce},
		},
	}
	decision, err := AutoApprovePermission(context.Background(), req)
	if err != nil {
		t.Fatalf("AutoApprovePermission: %v", err)
	}
	if !decision.Cancelled {
		t.Fatalf("decision = %#v, want a refusal", decision)
	}
}

func TestResolveWithinRootKeepsPathsInside(t *testing.T) {
	root := t.TempDir()
	resolved, err := ResolveWithinRoot(root, "sub/dir")
	if err != nil {
		t.Fatalf("ResolveWithinRoot: %v", err)
	}
	if resolved != filepath.Join(root, "sub", "dir") {
		t.Fatalf("resolved = %q", resolved)
	}
}

func TestResolveWithinRootRefusesEscapes(t *testing.T) {
	root := t.TempDir()
	for _, candidate := range []string{"../outside", filepath.Join("..", "..", "etc"), filepath.Join(root, "..", "outside")} {
		if _, err := ResolveWithinRoot(root, candidate); err == nil {
			t.Fatalf("ResolveWithinRoot(%q) must refuse a path outside the workspace", candidate)
		}
	}
}
