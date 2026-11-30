package main

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

func commitmentSayTestService(t *testing.T, metadata map[string]string) (*agentservice.Service, agentservice.Commitment) {
	t.Helper()
	ctx := context.Background()
	store, err := agentservice.NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345", TokenTTL: time.Hour}, store, agentservice.EchoExecutor{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Close() })
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatal(err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatal(err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	inst, err := svc.CreateInstance(ctx, p, agentservice.CreateInstanceInput{Name: "Bot", Metadata: metadata, AllowInvalidConfig: true})
	if err != nil {
		t.Fatal(err)
	}
	return svc, agentservice.Commitment{ID: "commitment_1", TenantID: p.TenantID, UserID: p.UserID, BotID: inst.ID}
}

func TestDesktopCommitmentNotifySayPostsStableKey(t *testing.T) {
	svc, c := commitmentSayTestService(t, map[string]string{"hub_tenant_id": "hub_t", "hub_user_id": "hub_u"})
	var bodies []map[string]any
	desktopRemoteAssign = func(_ context.Context, path string, body map[string]any) (map[string]any, error) {
		if path != "/api/v1/desktop-services/say" {
			t.Fatalf("path=%s", path)
		}
		bodies = append(bodies, body)
		return map[string]any{"ok": true}, nil
	}
	defer func() { desktopRemoteAssign = nil }()

	n := agentservice.NotificationOutbox{ID: "notice:commitment_1:run_x", Kind: "final", Payload: `{}`}
	if err := desktopCommitmentNotifySay(context.Background(), svc, n, c, "订单已完成。"); err != nil {
		t.Fatal(err)
	}
	if len(bodies) != 1 {
		t.Fatalf("posts=%d", len(bodies))
	}
	b := bodies[0]
	if b["tenant_id"] != "hub_t" || b["user_id"] != "hub_u" || b["instance_id"] != c.BotID {
		t.Fatalf("body=%#v", b)
	}
	if b["text"] != "订单已完成。" || b["key"] != "commitment:notice:commitment_1:run_x" || b["message_kind"] != "outcome" {
		t.Fatalf("body=%#v", b)
	}
}

func TestDesktopCommitmentNotifySaySkipsNonHubAndToleratesDup(t *testing.T) {
	// A bot with no hub identity has no feed: the notification quietly ends
	// at the durable record instead of retrying forever.
	svc, c := commitmentSayTestService(t, nil)
	calls := 0
	desktopRemoteAssign = func(_ context.Context, _ string, _ map[string]any) (map[string]any, error) {
		calls++
		return nil, fmt.Errorf("should not post")
	}
	defer func() { desktopRemoteAssign = nil }()
	n := agentservice.NotificationOutbox{ID: "notice:1", Kind: "progress", Payload: `{}`}
	if err := desktopCommitmentNotifySay(context.Background(), svc, n, c, "进度"); err != nil || calls != 0 {
		t.Fatalf("non-hub bot: err=%v calls=%d", err, calls)
	}

	// ALREADY_SAID is a delivered say, not a failure — the outbox row must
	// settle instead of retrying a duplicate the Hub refuses.
	svc, c = commitmentSayTestService(t, map[string]string{"hub_tenant_id": "hub_t", "hub_user_id": "hub_u"})
	desktopRemoteAssign = func(_ context.Context, _ string, _ map[string]any) (map[string]any, error) {
		calls++
		return nil, fmt.Errorf("ALREADY_SAID same note")
	}
	if err := desktopCommitmentNotifySay(context.Background(), svc, n, c, "进度"); err != nil {
		t.Fatalf("dup say should be tolerated: %v", err)
	}
	if calls != 1 {
		t.Fatalf("calls=%d", calls)
	}
}
