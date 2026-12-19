package hubs

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hubcenter/internal/store"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/store/sqlite"
)

type inventoryLinkRepo struct {
	store.HubUserLinkRepository
	applier      hubUserLinkBatchApplier
	emailLister  hubUserLinkBatchEmailLister
	hubLister    hubUserLinkByHubLister
	mu           sync.Mutex
	upserts      int
	deletesByID  int
	listByEmail  int
	listByHubID  int
	listByEmails int
	emailQueries []int
	batchApplies int
	batchDeletes int
	batchUpserts int
	failApply    bool
}

func newInventoryLinkRepo(t *testing.T, base store.HubUserLinkRepository) *inventoryLinkRepo {
	t.Helper()
	applier, ok := base.(hubUserLinkBatchApplier)
	if !ok {
		t.Fatal("user link repository must implement ApplyHubUserLinkChanges")
	}
	emailLister, ok := base.(hubUserLinkBatchEmailLister)
	if !ok {
		t.Fatal("user link repository must implement ListByEmails")
	}
	hubLister, ok := base.(hubUserLinkByHubLister)
	if !ok {
		t.Fatal("user link repository must implement ListByHubID")
	}
	return &inventoryLinkRepo{HubUserLinkRepository: base, applier: applier, emailLister: emailLister, hubLister: hubLister}
}

func (r *inventoryLinkRepo) Upsert(ctx context.Context, link *store.HubUserLink) error {
	r.mu.Lock()
	r.upserts++
	r.mu.Unlock()
	return r.HubUserLinkRepository.Upsert(ctx, link)
}

func (r *inventoryLinkRepo) DeleteByID(ctx context.Context, id string) error {
	r.mu.Lock()
	r.deletesByID++
	r.mu.Unlock()
	return r.HubUserLinkRepository.DeleteByID(ctx, id)
}

func (r *inventoryLinkRepo) ListByEmail(ctx context.Context, email string) ([]*store.HubUserLink, error) {
	r.mu.Lock()
	r.listByEmail++
	r.mu.Unlock()
	return r.HubUserLinkRepository.ListByEmail(ctx, email)
}

func (r *inventoryLinkRepo) ListByHubID(ctx context.Context, hubID string) ([]*store.HubUserLink, error) {
	r.mu.Lock()
	r.listByHubID++
	r.mu.Unlock()
	return r.hubLister.ListByHubID(ctx, hubID)
}

func (r *inventoryLinkRepo) ListByEmails(ctx context.Context, emails []string) ([]*store.HubUserLink, error) {
	r.mu.Lock()
	r.listByEmails++
	r.emailQueries = append(r.emailQueries, len(emails))
	r.mu.Unlock()
	return r.emailLister.ListByEmails(ctx, emails)
}

func (r *inventoryLinkRepo) ApplyHubUserLinkChanges(ctx context.Context, deleteIDs []string, upserts []*store.HubUserLink) error {
	r.mu.Lock()
	r.batchApplies++
	r.batchDeletes += len(deleteIDs)
	r.batchUpserts += len(upserts)
	fail := r.failApply
	r.mu.Unlock()
	if fail {
		return errors.New("link batch failed")
	}
	return r.applier.ApplyHubUserLinkChanges(ctx, deleteIDs, upserts)
}

type inventoryLinkCounts struct {
	upserts, deletesByID, listByEmail, listByHubID, listByEmails int
	batchApplies, batchDeletes, batchUpserts                     int
	emailQueries                                                 []int
}

func (r *inventoryLinkRepo) snapshot() inventoryLinkCounts {
	r.mu.Lock()
	defer r.mu.Unlock()
	return inventoryLinkCounts{
		upserts: r.upserts, deletesByID: r.deletesByID, listByEmail: r.listByEmail,
		listByHubID: r.listByHubID, listByEmails: r.listByEmails,
		batchApplies: r.batchApplies, batchDeletes: r.batchDeletes, batchUpserts: r.batchUpserts,
		emailQueries: append([]int(nil), r.emailQueries...),
	}
}

func (r *inventoryLinkRepo) reset() {
	r.mu.Lock()
	r.upserts, r.deletesByID, r.listByEmail, r.listByHubID, r.listByEmails = 0, 0, 0, 0, 0
	r.batchApplies, r.batchDeletes, r.batchUpserts = 0, 0, 0
	r.emailQueries = nil
	r.mu.Unlock()
}

type inventorySyncRecorder struct {
	fakeSyncRecorder
	appendedLinks []*store.HubUserLink
}

func (r *inventorySyncRecorder) AppendHubUserLink(_ context.Context, link *store.HubUserLink) {
	r.appendedLinks = append(r.appendedLinks, link)
}

func (r *inventorySyncRecorder) reset() {
	r.appendedLinks = nil
	r.deletedHubLinks = nil
}

func TestSyncHubTenantUserEmailInventoryDiffsInOneBatch(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	repo := newInventoryLinkRepo(t, st.HubUserLinks)
	syncRec := &inventorySyncRecorder{}
	svc := NewService(st.Hubs, repo, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	svc.SetSyncRecorder(syncRec)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	hub := &store.HubInstance{ID: "hub_inventory_diff", OwnerEmail: "owner@example.com", Name: "Inventory Diff", BaseURL: "https://diff.example.com", Status: "online", HubSecretHash: hashToken("secret"), CreatedAt: now, UpdatedAt: now}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	emails := make([]string, 40)
	for i := range emails {
		emails[i] = fmt.Sprintf("user-%02d@example.com", i)
	}
	if err := svc.syncHubTenantUserEmailInventory(ctx, hub.ID, map[string][]string{"": emails}, now); err != nil {
		t.Fatalf("initial sync: %v", err)
	}
	c := repo.snapshot()
	if c.batchApplies != 1 || c.batchUpserts != 40 || c.batchDeletes != 0 {
		t.Fatalf("initial batch applies=%d upserts=%d deletes=%d, want 1/40/0", c.batchApplies, c.batchUpserts, c.batchDeletes)
	}
	if c.upserts != 0 || c.deletesByID != 0 || c.listByEmail != 0 {
		t.Fatalf("initial sync used per-row access: upserts=%d deletes=%d listByEmail=%d", c.upserts, c.deletesByID, c.listByEmail)
	}
	if c.listByEmails != 1 || len(c.emailQueries) != 1 || c.emailQueries[0] != 40 {
		t.Fatalf("initial admin check queries=%v calls=%d, want one 40-email query", c.emailQueries, c.listByEmails)
	}
	if len(syncRec.appendedLinks) != 40 || len(syncRec.deletedHubLinks) != 0 {
		t.Fatalf("initial HA ops append=%d delete=%d, want 40/0", len(syncRec.appendedLinks), len(syncRec.deletedHubLinks))
	}

	// Same inventory again: no writes, no HA ops, no per-email admin query.
	repo.reset()
	syncRec.reset()
	if err := svc.syncHubTenantUserEmailInventory(ctx, hub.ID, map[string][]string{"": emails}, now.Add(time.Minute)); err != nil {
		t.Fatalf("unchanged sync: %v", err)
	}
	c = repo.snapshot()
	if c.batchApplies != 0 || c.batchUpserts != 0 || c.batchDeletes != 0 || c.listByEmails != 0 || c.listByEmail != 0 || c.upserts != 0 {
		t.Fatalf("unchanged sync wrote or queried: %+v", c)
	}
	if len(syncRec.appendedLinks) != 0 || len(syncRec.deletedHubLinks) != 0 {
		t.Fatalf("unchanged sync emitted HA ops: append=%d delete=%d", len(syncRec.appendedLinks), len(syncRec.deletedHubLinks))
	}
	keptID := primaryUserLinkIDForTenant(hub.ID, "", emails[1])
	kept, err := findRouteUserLink(st, ctx, keptID)
	if err != nil || kept == nil || !kept.UpdatedAt.Equal(now) {
		t.Fatalf("unchanged link = %+v err=%v, want updated_at %s", kept, err, now)
	}

	// One removal and one addition: only the diff is written, in one batch.
	nextEmails := append(append([]string(nil), emails[1:]...), "new@example.com")
	repo.reset()
	syncRec.reset()
	if err := svc.syncHubTenantUserEmailInventory(ctx, hub.ID, map[string][]string{"": nextEmails}, now.Add(2*time.Minute)); err != nil {
		t.Fatalf("diff sync: %v", err)
	}
	c = repo.snapshot()
	if c.batchApplies != 1 || c.batchUpserts != 1 || c.batchDeletes != 1 {
		t.Fatalf("diff batch applies=%d upserts=%d deletes=%d, want 1/1/1", c.batchApplies, c.batchUpserts, c.batchDeletes)
	}
	if c.listByEmails != 1 || len(c.emailQueries) != 1 || c.emailQueries[0] != 1 {
		t.Fatalf("diff admin check queries=%v calls=%d, want one 1-email query", c.emailQueries, c.listByEmails)
	}
	if c.upserts != 0 || c.deletesByID != 0 || c.listByEmail != 0 {
		t.Fatalf("diff sync used per-row access: %+v", c)
	}
	if len(syncRec.appendedLinks) != 1 || syncRec.appendedLinks[0].Email != "new@example.com" {
		t.Fatalf("diff HA appends = %+v", syncRec.appendedLinks)
	}
	removedID := primaryUserLinkIDForTenant(hub.ID, "", emails[0])
	if len(syncRec.deletedHubLinks) != 1 || syncRec.deletedHubLinks[0] != removedID {
		t.Fatalf("diff HA deletes = %+v, want %s", syncRec.deletedHubLinks, removedID)
	}
	if gone, err := findRouteUserLink(st, ctx, removedID); err != nil || gone != nil {
		t.Fatalf("removed link still present: %+v err=%v", gone, err)
	}
	if added, err := findRouteUserLink(st, ctx, primaryUserLinkIDForTenant(hub.ID, "", "new@example.com")); err != nil || added == nil {
		t.Fatalf("new link missing: %+v err=%v", added, err)
	}
	kept, err = findRouteUserLink(st, ctx, keptID)
	if err != nil || kept == nil || !kept.UpdatedAt.Equal(now) {
		t.Fatalf("kept link rewritten: %+v err=%v", kept, err)
	}
}

func TestSyncHubUserInventoriesRespectsAdminManagedLinks(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	repo := newInventoryLinkRepo(t, st.HubUserLinks)
	syncRec := &inventorySyncRecorder{}
	svc := NewService(st.Hubs, repo, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	svc.SetSyncRecorder(syncRec)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	hub := &store.HubInstance{ID: "hub_inventory_admin", OwnerEmail: "owner@example.com", Name: "Admin Managed", BaseURL: "https://managed.example.com", Status: "online", HubSecretHash: hashToken("secret"), CreatedAt: now, UpdatedAt: now}
	otherHub := &store.HubInstance{ID: "hub_other", OwnerEmail: "owner2@example.com", Name: "Other", BaseURL: "https://other.example.com", Status: "online", HubSecretHash: hashToken("secret2"), CreatedAt: now, UpdatedAt: now}
	for _, item := range []*store.HubInstance{hub, otherHub} {
		if err := st.Hubs.Create(ctx, item); err != nil {
			t.Fatalf("create hub %s: %v", item.ID, err)
		}
	}
	if err := st.HubUserLinks.Upsert(ctx, &store.HubUserLink{ID: adminUserLinkIDForTenant("tenant_a", "boss@example.com"), HubID: otherHub.ID, TenantID: "tenant_a", Email: "boss@example.com", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("seed admin link: %v", err)
	}
	if err := st.HubUserLinks.Upsert(ctx, &store.HubUserLink{ID: adminMigrationUserLinkIDForTenant("", "migrated@example.com"), HubID: otherHub.ID, Email: "migrated@example.com", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("seed migration link: %v", err)
	}

	if err := svc.syncHubTenantUserEmailInventory(ctx, hub.ID, map[string][]string{
		"tenant_a": {"boss@example.com", "user@example.com"},
		"":         {"migrated@example.com"},
	}, now); err != nil {
		t.Fatalf("sync users: %v", err)
	}
	c := repo.snapshot()
	if c.batchApplies != 1 || c.batchUpserts != 1 || c.batchDeletes != 0 {
		t.Fatalf("batch applies=%d upserts=%d deletes=%d, want 1/1/0", c.batchApplies, c.batchUpserts, c.batchDeletes)
	}
	if len(syncRec.appendedLinks) != 1 || syncRec.appendedLinks[0].Email != "user@example.com" {
		t.Fatalf("HA appends = %+v, want only user@example.com", syncRec.appendedLinks)
	}
	for _, blocked := range []string{
		primaryUserLinkIDForTenant(hub.ID, "tenant_a", "boss@example.com"),
		primaryUserLinkIDForTenant(hub.ID, "", "migrated@example.com"),
	} {
		if link, err := findRouteUserLink(st, ctx, blocked); err != nil || link != nil {
			t.Fatalf("admin-managed primary link %s was created: %+v err=%v", blocked, link, err)
		}
	}
}

func TestSyncHubUserInventoriesAdminInventoryDiffs(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	repo := newInventoryLinkRepo(t, st.HubUserLinks)
	syncRec := &inventorySyncRecorder{}
	svc := NewService(st.Hubs, repo, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	svc.SetSyncRecorder(syncRec)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	hub := &store.HubInstance{ID: "hub_admin_inventory", OwnerEmail: "owner@example.com", Name: "Admin Inventory", BaseURL: "https://admin-inv.example.com", Status: "online", HubSecretHash: hashToken("secret"), CreatedAt: now, UpdatedAt: now}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	caps := map[string]any{
		"user_emails":                     []string{"user@example.com"},
		"tenant_user_emails":              map[string]any{"tenant_a": []any{"user@example.com"}},
		"tenant_admin_emails":             map[string]any{"tenant_a": []any{"admin@example.com"}},
		"tenant_admin_counts":             map[string]any{"tenant_a": 1},
		"tenant_admin_inventory_revision": now.Format(time.RFC3339Nano),
	}
	if err := svc.syncHubUserInventoriesFromCapabilities(ctx, hub.ID, caps, now); err != nil {
		t.Fatalf("initial inventory sync: %v", err)
	}
	adminLinkID := hubTenantAdminLinkIDForTenant(hub.ID, "tenant_a", "admin@example.com")
	if link, err := findRouteUserLink(st, ctx, adminLinkID); err != nil || link == nil {
		t.Fatalf("tenant admin link missing: %+v err=%v", link, err)
	}
	// The user diff batch and the admin diff batch are separate calls (one
	// for new users, one for the admin link) or may merge; the key is that
	// every write went through the batch path and nothing per-row ran.
	c := repo.snapshot()
	if c.batchUpserts != 2 || c.upserts != 0 || c.deletesByID != 0 {
		t.Fatalf("initial inventory batch upserts=%d per-row=%d/%d, want 2/0/0", c.batchUpserts, c.upserts, c.deletesByID)
	}

	repo.reset()
	syncRec.reset()
	if err := svc.syncHubUserInventoriesFromCapabilities(ctx, hub.ID, caps, now.Add(time.Minute)); err != nil {
		t.Fatalf("unchanged inventory sync: %v", err)
	}
	c = repo.snapshot()
	if c.batchApplies != 0 || c.batchUpserts != 0 || c.batchDeletes != 0 || len(syncRec.appendedLinks) != 0 || len(syncRec.deletedHubLinks) != 0 {
		t.Fatalf("unchanged inventory sync wrote: %+v HA append=%d delete=%d", c, len(syncRec.appendedLinks), len(syncRec.deletedHubLinks))
	}

	// Administrator removed: the tenant admin link is deleted in one batch.
	caps["tenant_admin_emails"] = map[string]any{"tenant_a": []any{}}
	caps["tenant_admin_counts"] = map[string]any{"tenant_a": 0}
	repo.reset()
	syncRec.reset()
	if err := svc.syncHubUserInventoriesFromCapabilities(ctx, hub.ID, caps, now.Add(2*time.Minute)); err != nil {
		t.Fatalf("admin removal sync: %v", err)
	}
	c = repo.snapshot()
	if c.batchApplies != 1 || c.batchDeletes != 1 || c.batchUpserts != 0 {
		t.Fatalf("admin removal batch applies=%d deletes=%d upserts=%d, want 1/1/0", c.batchApplies, c.batchDeletes, c.batchUpserts)
	}
	if len(syncRec.deletedHubLinks) != 1 || syncRec.deletedHubLinks[0] != adminLinkID {
		t.Fatalf("admin removal HA deletes = %+v, want %s", syncRec.deletedHubLinks, adminLinkID)
	}
	if link, err := findRouteUserLink(st, ctx, adminLinkID); err != nil || link != nil {
		t.Fatalf("removed admin link still present: %+v err=%v", link, err)
	}
}

func TestSyncHubTenantUserEmailInventoryBatchFailureLeavesRowsUntouched(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	repo := newInventoryLinkRepo(t, st.HubUserLinks)
	syncRec := &inventorySyncRecorder{}
	svc := NewService(st.Hubs, repo, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	svc.SetSyncRecorder(syncRec)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	hub := &store.HubInstance{ID: "hub_inventory_fail", OwnerEmail: "owner@example.com", Name: "Inventory Fail", BaseURL: "https://fail.example.com", Status: "online", HubSecretHash: hashToken("secret"), CreatedAt: now, UpdatedAt: now}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	repo.failApply = true
	if err := svc.syncHubTenantUserEmailInventory(ctx, hub.ID, map[string][]string{"": {"a@example.com", "b@example.com"}}, now); err == nil {
		t.Fatal("expected batch failure")
	}
	if len(syncRec.appendedLinks) != 0 || len(syncRec.deletedHubLinks) != 0 {
		t.Fatalf("failed batch emitted HA ops: append=%d delete=%d", len(syncRec.appendedLinks), len(syncRec.deletedHubLinks))
	}
	all, err := st.HubUserLinks.ListAll(ctx)
	if err != nil {
		t.Fatalf("ListAll: %v", err)
	}
	for _, link := range all {
		if link != nil && link.HubID == hub.ID {
			t.Fatalf("failed batch wrote link: %+v", link)
		}
	}
}

func findRouteUserLink(st *store.Store, ctx context.Context, id string) (*store.HubUserLink, error) {
	items, err := st.HubUserLinks.ListAll(ctx)
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		if item != nil && item.ID == id {
			return item, nil
		}
	}
	return nil, nil
}
