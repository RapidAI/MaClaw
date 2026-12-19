package hubs

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hubcenter/internal/store"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/store/sqlite"
)

type diffCountingRouteRepo struct {
	store.HubDomainRouteRepository
	mu             sync.Mutex
	upserts        int
	deletesByID    int
	deletesByHub   int
	listByHubCalls int
}

func (r *diffCountingRouteRepo) Upsert(ctx context.Context, route *store.HubDomainRoute) error {
	r.mu.Lock()
	r.upserts++
	r.mu.Unlock()
	return r.HubDomainRouteRepository.Upsert(ctx, route)
}

func (r *diffCountingRouteRepo) DeleteByID(ctx context.Context, id string) error {
	r.mu.Lock()
	r.deletesByID++
	r.mu.Unlock()
	return r.HubDomainRouteRepository.DeleteByID(ctx, id)
}

func (r *diffCountingRouteRepo) DeleteByHubID(ctx context.Context, hubID string) error {
	r.mu.Lock()
	r.deletesByHub++
	r.mu.Unlock()
	return r.HubDomainRouteRepository.DeleteByHubID(ctx, hubID)
}

type hubDomainRouteByHubListerImpl interface {
	ListByHubID(ctx context.Context, hubID string) ([]*store.HubDomainRoute, error)
}

func (r *diffCountingRouteRepo) ListByHubID(ctx context.Context, hubID string) ([]*store.HubDomainRoute, error) {
	r.mu.Lock()
	r.listByHubCalls++
	r.mu.Unlock()
	if lister, ok := r.HubDomainRouteRepository.(hubDomainRouteByHubListerImpl); ok {
		return lister.ListByHubID(ctx, hubID)
	}
	all, err := r.HubDomainRouteRepository.ListAll(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*store.HubDomainRoute, 0, len(all))
	for _, route := range all {
		if route != nil && route.HubID == hubID {
			out = append(out, route)
		}
	}
	return out, nil
}

func (r *diffCountingRouteRepo) reset() {
	r.mu.Lock()
	r.upserts, r.deletesByID, r.deletesByHub, r.listByHubCalls = 0, 0, 0, 0
	r.mu.Unlock()
}

func (r *diffCountingRouteRepo) snapshot() (upserts, deletesByID, deletesByHub, listCalls int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.upserts, r.deletesByID, r.deletesByHub, r.listByHubCalls
}

type countingSyncRecorder struct {
	fakeSyncRecorder
	hubInstances int
}

func (c *countingSyncRecorder) AppendHubInstance(_ context.Context, _ *store.HubInstance) {
	c.hubInstances++
}

// HB-3: unchanged sync writes nothing and emits no HA op; changed domains are
// added, removed or renamed in place; admin routes are preserved untouched.
func TestSyncDomainRoutesDiff(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	repo := &diffCountingRouteRepo{HubDomainRouteRepository: st.HubDomainRoutes}
	sync := &countingSyncRecorder{}
	svc := NewService(st.Hubs, st.HubUserLinks, repo, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	svc.SetSyncRecorder(sync)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	hub := &store.HubInstance{
		ID: "hub_diff", OwnerEmail: "owner@example.com", Name: "Diff Hub",
		BaseURL: "https://diff.example.com", Status: "online",
		CapabilitiesJSON: `{"tenant_domains":{"tenant_a":["acme.example"]},"tenant_domain_source":"configured"}`,
		CreatedAt:        now, UpdatedAt: now,
	}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	adminID := adminDomainRouteID("admin.example")
	adminCreated := now.Add(-time.Hour)
	adminUpdated := now.Add(-time.Hour)
	if err := st.HubDomainRoutes.Upsert(ctx, &store.HubDomainRoute{ID: adminID, HubID: hub.ID, Domain: "admin.example", Enabled: true, Priority: 0, CreatedAt: adminCreated, UpdatedAt: adminUpdated}); err != nil {
		t.Fatalf("seed admin route: %v", err)
	}

	t0 := now.Add(time.Minute)
	if err := svc.syncDomainRoutes(ctx, hub, []string{"a.example", "b.example"}, t0); err != nil {
		t.Fatalf("initial sync: %v", err)
	}
	upserts, deletesByID, deletesByHub, _ := repo.snapshot()
	// 2 global domains + 1 tenant route; admin route untouched.
	if upserts != 3 || deletesByID != 0 || deletesByHub != 0 {
		t.Fatalf("initial sync upserts=%d deletes=%d deletesByHub=%d, want 3/0/0", upserts, deletesByID, deletesByHub)
	}
	if len(sync.appendedHubRoutes) != 3 || len(sync.deletedHubRoutes) != 0 {
		t.Fatalf("initial HA ops append=%d delete=%d, want 3/0", len(sync.appendedHubRoutes), len(sync.deletedHubRoutes))
	}

	// Unchanged sync: zero writes, zero HA ops, preserved timestamps.
	repo.reset()
	sync.appendedHubRoutes = nil
	sync.deletedHubRoutes = nil
	if err := svc.syncDomainRoutes(ctx, hub, []string{"a.example", "b.example"}, t0.Add(time.Minute)); err != nil {
		t.Fatalf("unchanged sync: %v", err)
	}
	upserts, deletesByID, deletesByHub, _ = repo.snapshot()
	if upserts != 0 || deletesByID != 0 || deletesByHub != 0 {
		t.Fatalf("unchanged sync wrote: upserts=%d deletes=%d deletesByHub=%d", upserts, deletesByID, deletesByHub)
	}
	if len(sync.appendedHubRoutes) != 0 || len(sync.deletedHubRoutes) != 0 {
		t.Fatalf("unchanged sync emitted HA ops: append=%d delete=%d", len(sync.appendedHubRoutes), len(sync.deletedHubRoutes))
	}
	routes, err := listHubDomainRoutesByHub(ctx, st.HubDomainRoutes, hub.ID)
	if err != nil {
		t.Fatalf("ListByHubID: %v", err)
	}
	for _, route := range routes {
		if route == nil || route.ID == adminID {
			continue
		}
		if !route.CreatedAt.Equal(t0) || !route.UpdatedAt.Equal(t0) {
			t.Fatalf("unchanged route timestamps moved: %+v", route)
		}
	}

	// Rename: b.example -> c.example at the same index (same route ID).
	repo.reset()
	sync.appendedHubRoutes = nil
	if err := svc.syncDomainRoutes(ctx, hub, []string{"a.example", "c.example"}, t0.Add(2*time.Minute)); err != nil {
		t.Fatalf("rename sync: %v", err)
	}
	upserts, deletesByID, _, _ = repo.snapshot()
	if upserts != 1 || deletesByID != 0 {
		t.Fatalf("rename upserts=%d deletes=%d, want 1/0", upserts, deletesByID)
	}
	renamed, err := listHubDomainRoutesByHub(ctx, st.HubDomainRoutes, hub.ID)
	if err != nil {
		t.Fatalf("ListByHubID after rename: %v", err)
	}
	for _, route := range renamed {
		if route.ID == domainRouteID(hub.ID, 1) {
			if route.Domain != "c.example" || !route.CreatedAt.Equal(t0) {
				t.Fatalf("renamed route = %+v", route)
			}
		}
	}

	// Shrink to one domain: index 1 route removed and the HA delete emitted.
	repo.reset()
	sync.appendedHubRoutes = nil
	sync.deletedHubRoutes = nil
	if err := svc.syncDomainRoutes(ctx, hub, []string{"a.example"}, t0.Add(3*time.Minute)); err != nil {
		t.Fatalf("shrink sync: %v", err)
	}
	_, deletesByID, _, _ = repo.snapshot()
	if deletesByID != 1 {
		t.Fatalf("shrink deletes=%d, want 1", deletesByID)
	}
	if len(sync.deletedHubRoutes) != 1 || sync.deletedHubRoutes[0] != domainRouteID(hub.ID, 1) {
		t.Fatalf("shrink HA deletes = %+v", sync.deletedHubRoutes)
	}

	// Admin route survives every sync untouched.
	admin, err := findRouteByID(st, ctx, hub.ID, adminID)
	if err != nil || admin == nil {
		t.Fatalf("admin route missing: %v %v", admin, err)
	}
	if !admin.UpdatedAt.Equal(adminUpdated) || !admin.CreatedAt.Equal(adminCreated) {
		t.Fatalf("admin route was rewritten: %+v", admin)
	}
}

type staleFirstHubRepo struct {
	store.HubRepository
	mu    sync.Mutex
	stale *store.HubInstance
	used  bool
}

func (r *staleFirstHubRepo) GetByID(ctx context.Context, id string) (*store.HubInstance, error) {
	r.mu.Lock()
	if !r.used && r.stale != nil && r.stale.ID == id {
		r.used = true
		snapshot := *r.stale
		r.mu.Unlock()
		return &snapshot, nil
	}
	r.mu.Unlock()
	return r.HubRepository.GetByID(ctx, id)
}

// The unlocked heartbeat fast path must not act on a row that a concurrent
// writer already replaced: when the re-read sees a different registration it
// falls through to the locked slow path and applies the update to the fresh
// row instead of silently returning the stale snapshot.
func TestHeartbeatFastPathFallsBackWhenRowChangedAfterUnlockedRead(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	ctx := context.Background()
	mailer := &testMailer{}
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, mailer, "http://127.0.0.1:9388")
	result, err := svc.RegisterHub(ctx, RegisterHubRequest{
		OwnerEmail: "owner@example.com", Name: "Stale Path Hub",
		BaseURL: "https://old.example.com", Host: "old.example.com", Port: 9399,
		Visibility: "private", EnrollmentMode: "open",
	})
	if err != nil {
		t.Fatalf("RegisterHub: %v", err)
	}
	hub, err := st.Hubs.GetByID(ctx, result.HubID)
	if err != nil || hub == nil {
		t.Fatalf("GetByID: %v", err)
	}
	hub.Status = "online"
	if err := st.Hubs.UpdateRegistration(ctx, hub); err != nil {
		t.Fatalf("activate hub: %v", err)
	}
	hub, err = st.Hubs.GetByID(ctx, result.HubID)
	if err != nil || hub == nil {
		t.Fatalf("GetByID after activation: %v", err)
	}
	stale := *hub
	// Another writer moves the row after the fast path's unlocked read.
	fresh := *hub
	fresh.BaseURL = "https://fresh.example.com"
	fresh.Host = "fresh.example.com"
	fresh.UpdatedAt = time.Now().UTC()
	if err := st.Hubs.UpdateRegistration(ctx, &fresh); err != nil {
		t.Fatalf("concurrent update: %v", err)
	}
	repo := &staleFirstHubRepo{HubRepository: st.Hubs, stale: &stale}
	fastSvc := NewService(repo, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, mailer, "http://127.0.0.1:9388")
	update := &HeartbeatHubUpdate{
		BaseURL: stale.BaseURL, Host: stale.Host, Port: stale.Port,
		Visibility: stale.Visibility, EnrollmentMode: stale.EnrollmentMode,
	}
	if err := fastSvc.HeartbeatHubWithSecret(ctx, result.HubID, result.HubSecret, nil, update); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	after, err := st.Hubs.GetByID(ctx, result.HubID)
	if err != nil || after == nil {
		t.Fatalf("GetByID after heartbeat: %v", err)
	}
	if after.BaseURL != stale.BaseURL {
		t.Fatalf("stale fast path skipped the update: base_url=%q, want %q", after.BaseURL, stale.BaseURL)
	}
}

type flakyHubInstanceRecorder struct {
	fakeSyncRecorder
	mu    sync.Mutex
	fail  bool
	calls int
}

func (r *flakyHubInstanceRecorder) AppendHubInstanceError(_ context.Context, _ *store.HubInstance) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	if r.fail {
		return errors.New("append failed")
	}
	return nil
}

func (r *flakyHubInstanceRecorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

// A failed HA append must not be remembered as replicated, and an
// invalidation (local write or HA-applied change) must forget the cached
// fingerprint so the next heartbeat re-evaluates the row.
func TestRecordHubInstanceFingerprintCache(t *testing.T) {
	svc := &Service{}
	rec := &flakyHubInstanceRecorder{}
	svc.SetSyncRecorder(rec)
	ctx := context.Background()
	hub := &store.HubInstance{ID: "hub_fp", BaseURL: "https://fp.example.com", Status: "online", UpdatedAt: time.Now().UTC()}

	rec.fail = true
	svc.recordHubInstance(ctx, hub)
	svc.recordHubInstance(ctx, hub)
	if got := rec.count(); got != 2 {
		t.Fatalf("failed appends = %d, want 2 (failure must not be cached)", got)
	}
	rec.fail = false
	svc.recordHubInstance(ctx, hub)
	if got := rec.count(); got != 3 {
		t.Fatalf("append calls = %d, want 3", got)
	}
	svc.recordHubInstance(ctx, hub)
	if got := rec.count(); got != 3 {
		t.Fatalf("cached fingerprint still appended: calls = %d, want 3", got)
	}
	svc.InvalidateHubAuth(hub.ID)
	svc.recordHubInstance(ctx, hub)
	if got := rec.count(); got != 4 {
		t.Fatalf("invalidated fingerprint was not re-appended: calls = %d, want 4", got)
	}
}

func findRouteByID(st *store.Store, ctx context.Context, hubID, id string) (*store.HubDomainRoute, error) {
	routes, err := listHubDomainRoutesByHub(ctx, st.HubDomainRoutes, hubID)
	if err != nil {
		return nil, err
	}
	for _, route := range routes {
		if route != nil && route.ID == id {
			return route, nil
		}
	}
	return nil, nil
}

// HB-1/HB-3: an unchanged heartbeat does not rewrite the hub registration
// row and emits no hub-instance or domain-route HA ops.
func TestUnchangedHeartbeatSkipsRegistrationAndHAOps(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	repo := &diffCountingRouteRepo{HubDomainRouteRepository: st.HubDomainRoutes}
	sync := &countingSyncRecorder{}
	svc := NewService(st.Hubs, st.HubUserLinks, repo, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	svc.SetSyncRecorder(sync)
	ctx := context.Background()

	result, err := svc.RegisterHub(ctx, RegisterHubRequest{
		OwnerEmail: "owner@example.com", Name: "Fast Path Hub",
		BaseURL: "https://fast.example.com", Host: "fast.example.com", Port: 9399,
		Visibility: "private", EnrollmentMode: "open",
	})
	if err != nil {
		t.Fatalf("RegisterHub: %v", err)
	}
	hub, err := st.Hubs.GetByID(ctx, result.HubID)
	if err != nil || hub == nil {
		t.Fatalf("GetByID: %v", err)
	}
	hub.Status = "online"
	if err := st.Hubs.UpdateRegistration(ctx, hub); err != nil {
		t.Fatalf("activate hub: %v", err)
	}
	hub, _ = st.Hubs.GetByID(ctx, result.HubID)

	update := &HeartbeatHubUpdate{
		BaseURL: hub.BaseURL, Host: hub.Host, Port: hub.Port,
		Visibility: hub.Visibility, EnrollmentMode: hub.EnrollmentMode,
	}
	// First heartbeat after the out-of-band status activation may append one
	// hub_instance op (status changed). Establish that baseline, then verify
	// the following identical heartbeat is a complete no-op.
	if err := svc.HeartbeatHubWithSecret(ctx, result.HubID, result.HubSecret, nil, update); err != nil {
		t.Fatalf("baseline heartbeat: %v", err)
	}
	hub, _ = st.Hubs.GetByID(ctx, result.HubID)
	repo.reset()
	sync.appendedHubRoutes = nil
	sync.deletedHubRoutes = nil
	sync.hubInstances = 0
	beforeUpdatedAt := hub.UpdatedAt

	if err := svc.HeartbeatHubWithSecret(ctx, result.HubID, result.HubSecret, nil, update); err != nil {
		t.Fatalf("unchanged heartbeat: %v", err)
	}
	upserts, deletesByID, deletesByHub, _ := repo.snapshot()
	if upserts != 0 || deletesByID != 0 || deletesByHub != 0 {
		t.Fatalf("unchanged heartbeat wrote routes: upserts=%d deletes=%d deletesByHub=%d", upserts, deletesByID, deletesByHub)
	}
	if len(sync.appendedHubRoutes) != 0 || len(sync.deletedHubRoutes) != 0 {
		t.Fatalf("unchanged heartbeat emitted route HA ops: %d/%d", len(sync.appendedHubRoutes), len(sync.deletedHubRoutes))
	}
	if sync.hubInstances != 0 {
		t.Fatalf("unchanged heartbeat appended %d hub instance ops, want 0", sync.hubInstances)
	}
	after, err := st.Hubs.GetByID(ctx, result.HubID)
	if err != nil || after == nil {
		t.Fatalf("GetByID after heartbeat: %v", err)
	}
	if !after.UpdatedAt.Equal(beforeUpdatedAt) {
		t.Fatalf("unchanged heartbeat rewrote registration: updated_at %v -> %v", beforeUpdatedAt, after.UpdatedAt)
	}

	// A real registration change still writes and appends the hub instance.
	changed := *update
	changed.BaseURL = "https://changed.example.com"
	if err := svc.HeartbeatHubWithSecret(ctx, result.HubID, result.HubSecret, nil, &changed); err != nil {
		t.Fatalf("changed heartbeat: %v", err)
	}
	after, _ = st.Hubs.GetByID(ctx, result.HubID)
	if after == nil || after.BaseURL != "https://changed.example.com" {
		t.Fatalf("changed heartbeat did not persist base_url: %+v", after)
	}
	if sync.hubInstances == 0 {
		t.Fatal("changed heartbeat did not append hub instance op")
	}
}
