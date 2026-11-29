package agentservice

import (
	"context"

	"github.com/RapidAI/CodeClaw/corelib"
	"path/filepath"
	"testing"
	"time"
)

// Production runs the service on SQLiteStore, but most service-level tests use
// the memory store — and shadow commitment creation is gated on *SQLiteStore.
// This test drives the real production path end to end: SendMessage admission
// must durably write the commitment row and its execution lease.
func TestSQLiteIntakeShadowCreatesCommitmentAndLease(t *testing.T) {
	root := t.TempDir()
	store, err := NewSQLiteStore(filepath.Join(root, "state", "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(Config{DataRoot: root, TokenSecret: "01234567890123456789012345678901", TokenTTL: time.Hour}, store, &captureExecutor{})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	ctx := context.Background()
	tenant, err := svc.CreateTenant(ctx, CreateTenantInput{Name: "T"})
	if err != nil {
		t.Fatal(err)
	}
	user, err := svc.CreateUser(ctx, CreateUserInput{TenantID: tenant.ID, Name: "U"})
	if err != nil {
		t.Fatal(err)
	}
	principal := Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, principal, corelib.AppConfig{MaclawLLMUrl: "https://llm.example/v1", MaclawLLMKey: "test-key", MaclawLLMModel: "test-model"}); err != nil {
		t.Fatal(err)
	}
	inst, err := svc.CreateInstance(ctx, principal, CreateInstanceInput{Name: "bot"})
	if err != nil {
		t.Fatal(err)
	}
	_, run, _, err := svc.SendMessage(ctx, principal, inst.ID, SendMessageInput{
		ClientSessionKey: "bot_p#t-a", ClientMessageID: "sqlite-intake-1", Content: "整理报表",
	})
	if err != nil {
		t.Fatal(err)
	}
	items, err := store.ListCommitments(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("commitments = %d, want 1", len(items))
	}
	c := items[0]
	if c.OriginalRequest != "整理报表" || c.Status == "" {
		t.Fatalf("commitment = %+v", c)
	}
	// The capture executor finishes instantly, so the lease may already be
	// released — what matters is that intake durably WROTE it (§22.1 item 8's
	// fencing basis). Query the table directly rather than the active-only view.
	var leaseRun string
	var epoch int
	if err := store.db.QueryRow(`SELECT run_id, execution_epoch FROM worker_leases WHERE commitment_id=? ORDER BY created_at DESC LIMIT 1`, c.ID).Scan(&leaseRun, &epoch); err != nil {
		t.Fatalf("lease row missing after intake: %v", err)
	}
	if leaseRun != run.ID || epoch < 1 {
		t.Fatalf("lease run=%s epoch=%d want run %s", leaseRun, epoch, run.ID)
	}
	// A duplicate delivery of the same client message id must not create a
	// second commitment (§22.1 item 1 against the production store).
	if _, _, _, err := svc.SendMessage(ctx, principal, inst.ID, SendMessageInput{
		ClientSessionKey: "bot_p#t-a", ClientMessageID: "sqlite-intake-1", Content: "整理报表",
	}); err != nil {
		t.Fatal(err)
	}
	items, err = store.ListCommitments(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("after duplicate delivery commitments = %d, want 1", len(items))
	}
}
