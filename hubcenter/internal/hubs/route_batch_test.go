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

type batchCountingRouteRepo struct {
	store.HubDomainRouteRepository
	applier      hubDomainRouteBatchApplier
	mu           sync.Mutex
	batchCalls   int
	batchDeletes int
	batchUpserts int
	upserts      int
	deletesByID  int
}

func (r *batchCountingRouteRepo) Upsert(ctx context.Context, route *store.HubDomainRoute) error {
	r.mu.Lock()
	r.upserts++
	r.mu.Unlock()
	return r.HubDomainRouteRepository.Upsert(ctx, route)
}

func (r *batchCountingRouteRepo) DeleteByID(ctx context.Context, id string) error {
	r.mu.Lock()
	r.deletesByID++
	r.mu.Unlock()
	return r.HubDomainRouteRepository.DeleteByID(ctx, id)
}

func (r *batchCountingRouteRepo) ApplyHubDomainRouteChanges(ctx context.Context, deleteIDs []string, upserts []*store.HubDomainRoute) error {
	r.mu.Lock()
	r.batchCalls++
	r.batchDeletes += len(deleteIDs)
	r.batchUpserts += len(upserts)
	r.mu.Unlock()
	return r.applier.ApplyHubDomainRouteChanges(ctx, deleteIDs, upserts)
}

func (r *batchCountingRouteRepo) snapshot() (batchCalls, batchDeletes, batchUpserts, upserts, deletesByID int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.batchCalls, r.batchDeletes, r.batchUpserts, r.upserts, r.deletesByID
}

func (r *batchCountingRouteRepo) reset() {
	r.mu.Lock()
	r.batchCalls, r.batchDeletes, r.batchUpserts, r.upserts, r.deletesByID = 0, 0, 0, 0, 0
	r.mu.Unlock()
}

type failingBatchRouteRepo struct {
	store.HubDomainRouteRepository
	err error
}

func (r *failingBatchRouteRepo) ApplyHubDomainRouteChanges(context.Context, []string, []*store.HubDomainRoute) error {
	return r.err
}

func TestSyncDomainRoutesAppliesDiffInOneBatch(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	applier, ok := st.HubDomainRoutes.(hubDomainRouteBatchApplier)
	if !ok {
		t.Fatal("sqlite route repository must implement batch apply")
	}
	repo := &batchCountingRouteRepo{HubDomainRouteRepository: st.HubDomainRoutes, applier: applier}
	sync := &countingSyncRecorder{}
	svc := NewService(st.Hubs, st.HubUserLinks, repo, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	svc.SetSyncRecorder(sync)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	hub := &store.HubInstance{
		ID: "hub_batch", OwnerEmail: "owner@example.com", Name: "Batch Hub",
		BaseURL: "https://batch.example.com", Status: "online",
		CapabilitiesJSON: `{"tenant_domains":{"tenant_a":["acme.example"]},"tenant_domain_source":"configured"}`,
		CreatedAt:        now, UpdatedAt: now,
	}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	t0 := now.Add(time.Minute)
	if err := svc.syncDomainRoutes(ctx, hub, []string{"a.example", "b.example"}, t0); err != nil {
		t.Fatalf("initial sync: %v", err)
	}
	batchCalls, batchDeletes, batchUpserts, upserts, deletesByID := repo.snapshot()
	if batchCalls != 1 || batchDeletes != 0 || batchUpserts != 3 {
		t.Fatalf("initial batch calls=%d deletes=%d upserts=%d, want 1/0/3", batchCalls, batchDeletes, batchUpserts)
	}
	if upserts != 0 || deletesByID != 0 {
		t.Fatalf("initial sync used per-row writes: upserts=%d deletes=%d", upserts, deletesByID)
	}
	if len(sync.appendedHubRoutes) != 3 || len(sync.deletedHubRoutes) != 0 {
		t.Fatalf("initial HA ops append=%d delete=%d, want 3/0", len(sync.appendedHubRoutes), len(sync.deletedHubRoutes))
	}
	if !svc.routesDirty.Load() {
		t.Fatal("changed sync must mark routes dirty")
	}

	repo.reset()
	sync.appendedHubRoutes, sync.deletedHubRoutes = nil, nil
	if err := svc.syncDomainRoutes(ctx, hub, []string{"a.example", "b.example"}, t0.Add(time.Minute)); err != nil {
		t.Fatalf("unchanged sync: %v", err)
	}
	batchCalls, _, _, upserts, deletesByID = repo.snapshot()
	if batchCalls != 0 || upserts != 0 || deletesByID != 0 {
		t.Fatalf("unchanged sync wrote: batch=%d upserts=%d deletes=%d", batchCalls, upserts, deletesByID)
	}

	// Shrink + rename in one change: index 0 renamed, index 1 deleted.
	repo.reset()
	sync.appendedHubRoutes, sync.deletedHubRoutes = nil, nil
	if err := svc.syncDomainRoutes(ctx, hub, []string{"c.example"}, t0.Add(2*time.Minute)); err != nil {
		t.Fatalf("change sync: %v", err)
	}
	batchCalls, batchDeletes, batchUpserts, upserts, deletesByID = repo.snapshot()
	if batchCalls != 1 || batchDeletes != 1 || batchUpserts != 1 || upserts != 0 || deletesByID != 0 {
		t.Fatalf("change batch calls=%d deletes=%d upserts=%d per-row upserts=%d deletes=%d", batchCalls, batchDeletes, batchUpserts, upserts, deletesByID)
	}
	if len(sync.deletedHubRoutes) != 1 || sync.deletedHubRoutes[0] != domainRouteID(hub.ID, 1) {
		t.Fatalf("HA deletes = %+v, want route 1", sync.deletedHubRoutes)
	}
	if len(sync.appendedHubRoutes) != 1 || sync.appendedHubRoutes[0].Domain != "c.example" {
		t.Fatalf("HA appends = %+v, want c.example", sync.appendedHubRoutes)
	}
	routes, err := listHubDomainRoutesByHub(ctx, st.HubDomainRoutes, hub.ID)
	if err != nil {
		t.Fatalf("list routes: %v", err)
	}
	seen := map[string]*store.HubDomainRoute{}
	for _, route := range routes {
		if route != nil {
			seen[route.ID] = route
		}
	}
	if seen[domainRouteID(hub.ID, 1)] != nil {
		t.Fatalf("removed route still present: %+v", seen[domainRouteID(hub.ID, 1)])
	}
	renamed := seen[domainRouteID(hub.ID, 0)]
	if renamed == nil || renamed.Domain != "c.example" || !renamed.CreatedAt.Equal(t0) {
		t.Fatalf("renamed route = %+v", renamed)
	}
	if seen[tenantDomainRouteID(hub.ID, "tenant_a", 0)] == nil {
		t.Fatal("tenant route missing after batch apply")
	}
}

func TestSyncDomainRoutesBatchFailureLeavesRowsAndHAUntouched(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	repo := &failingBatchRouteRepo{HubDomainRouteRepository: st.HubDomainRoutes, err: errors.New("batch failed")}
	sync := &countingSyncRecorder{}
	svc := NewService(st.Hubs, st.HubUserLinks, repo, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	svc.SetSyncRecorder(sync)
	ctx := context.Background()
	now := time.Now().UTC()
	hub := &store.HubInstance{ID: "hub_batch_fail", OwnerEmail: "owner@example.com", Name: "Batch Fail", BaseURL: "https://fail.example.com", Status: "online", CreatedAt: now, UpdatedAt: now}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	if err := svc.syncDomainRoutes(ctx, hub, []string{"a.example"}, now); err == nil {
		t.Fatal("expected batch failure")
	}
	if len(sync.appendedHubRoutes) != 0 || len(sync.deletedHubRoutes) != 0 {
		t.Fatalf("failed batch emitted HA ops: append=%d delete=%d", len(sync.appendedHubRoutes), len(sync.deletedHubRoutes))
	}
	routes, err := listHubDomainRoutesByHub(ctx, st.HubDomainRoutes, hub.ID)
	if err != nil {
		t.Fatalf("list routes: %v", err)
	}
	if len(routes) != 0 {
		t.Fatalf("failed batch wrote routes: %+v", routes)
	}
	if svc.routesDirty.Load() {
		t.Fatal("failed batch must not mark routes dirty")
	}
}
