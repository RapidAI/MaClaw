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

// §22.1 item 6: a desktopd link loss may interrupt a desktop turn while a
// side effect is in flight. Reconnect/recovery is another execution attempt of
// the same admitted responsibility: it must reuse the interrupted run's
// commitment mapping, not admit a fresh task or lose the old lease lineage.
func TestSQLiteDesktopdReconnectResumeKeepsOneCommitment(t *testing.T) {
	root := t.TempDir()
	store, err := NewSQLiteStore(filepath.Join(root, "state", "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(Config{DataRoot: root, TokenSecret: "01234567890123456789012345678901", TokenTTL: time.Hour}, store, EchoExecutor{})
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
	inst, err := svc.CreateInstance(ctx, principal, CreateInstanceInput{Name: "desktop bot"})
	if err != nil {
		t.Fatal(err)
	}
	updated, err := svc.UpdateInstance(ctx, principal, inst.ID, UpdateInstanceInput{Metadata: map[string]string{"hub_bot": "1"}})
	if err != nil {
		t.Fatal(err)
	}
	inst = updated
	sess, err := svc.CreateSession(ctx, principal, inst.ID, CreateSessionInput{Title: "desktop"})
	if err != nil {
		t.Fatal(err)
	}
	userMsg := Message{
		ID: NewID("msg"), TenantID: principal.TenantID, UserID: principal.UserID, InstanceID: inst.ID, SessionID: sess.ID,
		Role: MessageRoleUser, Content: "把桌面报表整理好", CreatedAt: time.Now().Add(-time.Minute),
	}
	if err := store.SaveMessage(userMsg); err != nil {
		t.Fatal(err)
	}
	run := Run{
		ID: NewID("run"), TenantID: principal.TenantID, UserID: principal.UserID, InstanceID: inst.ID, SessionID: sess.ID,
		UserMessageID: userMsg.ID, Status: RunStatusInterrupted, Error: runInterruptedError, StartedAt: time.Now().Add(-time.Minute),
		Metadata: map[string]string{
			"bot_id":              inst.ID,
			botTaskMetaKey:        userMsg.Content,
			metaRestartCheckpoint: `{"session_id":"` + sess.ID + `","instance_id":"` + inst.ID + `","uncertain_action":"desktop file write"}`,
			metaRestartTrajectory: `{"entries":[{"role":"user","content":"` + userMsg.Content + `"},{"role":"tool","content":"desktopd link lost during file_write","tool_name":"desktop"}]}`,
		},
	}
	if err := store.SaveRun(run); err != nil {
		t.Fatal(err)
	}
	c, created, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: userMsg.ID, TenantID: principal.TenantID, UserID: principal.UserID, BotID: inst.ID,
		SessionID: sess.ID, Title: userMsg.Content, Request: userMsg.Content,
	})
	if err != nil || !created {
		t.Fatalf("create commitment created=%v err=%v", created, err)
	}
	if _, err := store.BeginExecution(ctx, c.ID, run.ID, "maclawsrv", "pre-reconnect-worker", time.Millisecond); err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Millisecond) // the pre-reconnect lease is abandoned/expired

	if n := svc.ResumeInterruptedRuns(ctx); n != 1 {
		t.Fatalf("resumed %d, want 1", n)
	}
	if n := svc.ResumeInterruptedRuns(ctx); n != 0 {
		t.Fatalf("second reconnect resumed %d, want 0", n)
	}
	items, err := store.ListCommitments(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].ID != c.ID {
		t.Fatalf("commitments after desktopd reconnect = %+v, want only %s", items, c.ID)
	}
	mapped, err := store.CommitmentForRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("interrupted run lost commitment mapping: %v", err)
	}
	if mapped.ID != c.ID {
		t.Fatalf("run mapped to %s, want original commitment %s", mapped.ID, c.ID)
	}
	var runCount, leaseCommitments int
	if err := store.db.QueryRow(`SELECT COUNT(DISTINCT run_id), COUNT(DISTINCT commitment_id) FROM worker_leases`).Scan(&runCount, &leaseCommitments); err != nil {
		t.Fatal(err)
	}
	if runCount != 1 || leaseCommitments != 1 {
		t.Fatalf("lease lineage runs=%d commitments=%d, want 1/1", runCount, leaseCommitments)
	}
}
