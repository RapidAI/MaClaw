package sqlite

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

func TestCollabDesktopSQLiteRepository(t *testing.T) {
	ctx := context.Background()
	p, err := NewProvider(Config{DSN: filepath.Join(t.TempDir(), "hub.db"), WAL: true})
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	defer p.Close()
	if err := RunMigrations(p.Write); err != nil {
		t.Fatalf("RunMigrations: %v", err)
	}
	st := NewStore(p)
	provider, ok := st.System.(store.CollabDesktopRepositoryProvider)
	if !ok {
		t.Fatalf("systemRepo does not implement CollabDesktopRepositoryProvider")
	}
	repo := provider.CollabDesktopRepository()
	if repo == nil {
		t.Fatalf("CollabDesktopRepository returned nil")
	}

	now := time.Now().Unix()
	if err := repo.UpsertGrant(ctx, store.CollabDesktopGrantRow{
		TenantID: "t1", CollabID: "c1", GuestBotID: "b1", OwnerUserID: "bob", AccessLevel: store.CollabDesktopAccessView, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("UpsertGrant: %v", err)
	}
	got, found, err := repo.GetGrant(ctx, "t1", "c1", "b1")
	if err != nil || !found || got.AccessLevel != store.CollabDesktopAccessView {
		t.Fatalf("GetGrant: %+v found=%v err=%v", got, found, err)
	}
	rows, err := repo.ListGrantsByCollabs(ctx, "t1", []string{"c1"})
	if err != nil || len(rows) != 1 {
		t.Fatalf("ListGrantsByCollabs: %d err=%v", len(rows), err)
	}
	// Upserting "none" deletes the grant row.
	if err := repo.UpsertGrant(ctx, store.CollabDesktopGrantRow{
		TenantID: "t1", CollabID: "c1", GuestBotID: "b1", OwnerUserID: "bob", AccessLevel: store.CollabDesktopAccessNone, UpdatedAt: now + 1,
	}); err != nil {
		t.Fatalf("UpsertGrant none: %v", err)
	}
	if _, found, err := repo.GetGrant(ctx, "t1", "c1", "b1"); err != nil || found {
		t.Fatalf("expected grant deleted on none, found=%v err=%v", found, err)
	}

	// Append-only audit logs and 90-day prune.
	oldTS := now - int64(95*24*time.Hour/time.Second)
	if err := repo.AppendAudit(ctx, store.CollabDesktopAuditRow{
		TenantID: "t1", CollabID: "c1", GuestBotID: "b1", OwnerUserID: "bob", ViewerUserID: "alice",
		Action: "view_start", DesktopKind: "linux_isolated", Result: "ok", CreatedAt: oldTS,
	}); err != nil {
		t.Fatalf("AppendAudit old: %v", err)
	}
	if err := repo.AppendAudit(ctx, store.CollabDesktopAuditRow{
		TenantID: "t1", CollabID: "c1", GuestBotID: "b1", OwnerUserID: "bob", ViewerUserID: "alice",
		Action: "takeover_begin", DesktopKind: "linux_isolated", Result: "ok", CreatedAt: now,
	}); err != nil {
		t.Fatalf("AppendAudit new: %v", err)
	}
	pruned, err := repo.PruneAuditBefore(ctx, now-int64(90*24*time.Hour/time.Second), 100)
	if err != nil || pruned != 1 {
		t.Fatalf("PruneAuditBefore: pruned=%d err=%v", pruned, err)
	}
	audits, err := repo.ListAudit(ctx, "t1", "c1", "b1", 50)
	if err != nil || len(audits) != 1 || audits[0].Action != "takeover_begin" {
		t.Fatalf("ListAudit: %+v err=%v", audits, err)
	}
}
