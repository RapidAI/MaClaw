package skillmarket

import (
	"context"
	"testing"
)

func TestRegisterSkillIDOwnershipConflictAndIdempotency(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)

	if err := st.RegisterSkillIDOwnership(ctx, "acme.pdf-tool", "user-1", "u1@example.com"); err != nil {
		t.Fatalf("first register failed: %v", err)
	}
	// Same owner re-registering is idempotent.
	if err := st.RegisterSkillIDOwnership(ctx, "acme.pdf-tool", "user-1", "u1@example.com"); err != nil {
		t.Fatalf("same-owner re-register failed: %v", err)
	}
	// Different owner must be rejected.
	if err := st.RegisterSkillIDOwnership(ctx, "acme.pdf-tool", "user-2", "u2@example.com"); err == nil {
		t.Fatal("expected error when different user registers already-owned skill_id")
	}
	// RegisterSkillIDOwnershipIfAbsent must succeed without overwriting owner.
	if err := st.RegisterSkillIDOwnershipIfAbsent(ctx, "acme.pdf-tool", "user-2", "u2@example.com"); err != nil {
		t.Fatalf("RegisterSkillIDOwnershipIfAbsent should be idempotent, got: %v", err)
	}
	owner, err := st.GetSkillIDOwner(ctx, "acme.pdf-tool")
	if err != nil {
		t.Fatalf("GetSkillIDOwner: %v", err)
	}
	if owner == nil || owner.UserID != "user-1" {
		t.Fatalf("expected owner user-1 preserved, got %+v", owner)
	}
}

func TestTransferSkillIDOwnershipMismatch(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)

	if err := st.RegisterSkillIDOwnership(ctx, "acme.writer", "user-1", "u1@example.com"); err != nil {
		t.Fatalf("register failed: %v", err)
	}
	if err := st.TransferSkillIDOwnership(ctx, "acme.writer", "wrong-user", "user-2", "u2@example.com"); err == nil {
		t.Fatal("expected error on owner mismatch")
	}
	if err := st.TransferSkillIDOwnership(ctx, "acme.writer", "user-1", "user-2", "u2@example.com"); err != nil {
		t.Fatalf("transfer failed: %v", err)
	}
	owner, err := st.GetSkillIDOwner(ctx, "acme.writer")
	if err != nil {
		t.Fatalf("GetSkillIDOwner: %v", err)
	}
	if owner == nil || owner.UserID != "user-2" || owner.TransferredFrom != "user-1" {
		t.Fatalf("unexpected transferred owner: %+v", owner)
	}
}
