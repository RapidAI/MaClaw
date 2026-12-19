package sqlite

import (
	"context"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hubcenter/internal/store"
)

type hubDomainRouteBatchApplier interface {
	ApplyHubDomainRouteChanges(ctx context.Context, deleteIDs []string, upserts []*store.HubDomainRoute) error
}

func TestHubDomainRouteRepoApplyChanges(t *testing.T) {
	st := newCenterTestStore(t)
	applier, ok := st.HubDomainRoutes.(hubDomainRouteBatchApplier)
	if !ok {
		t.Fatal("route repository must implement ApplyHubDomainRouteChanges")
	}
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	seed := []*store.HubDomainRoute{
		{ID: "route-1", HubID: "hub_1", Domain: "a.example", Enabled: true, Priority: 100, CreatedAt: now, UpdatedAt: now},
		{ID: "route-2", HubID: "hub_1", Domain: "b.example", Enabled: true, Priority: 101, CreatedAt: now, UpdatedAt: now},
	}
	for _, route := range seed {
		if err := st.HubDomainRoutes.Upsert(ctx, route); err != nil {
			t.Fatalf("seed route: %v", err)
		}
	}
	created2 := now.Add(-time.Hour)
	updated := []*store.HubDomainRoute{
		{ID: "route-2", HubID: "hub_1", TenantID: "tenant_a", Domain: "b2.example", Enabled: true, Priority: 101, CreatedAt: created2, UpdatedAt: now.Add(time.Minute)},
		{ID: "route-3", HubID: "hub_1", Domain: "c.example", Enabled: true, Priority: 102, CreatedAt: now.Add(time.Minute), UpdatedAt: now.Add(time.Minute)},
	}
	if err := applier.ApplyHubDomainRouteChanges(ctx, []string{"route-1"}, updated); err != nil {
		t.Fatalf("apply changes: %v", err)
	}
	routes, err := st.HubDomainRoutes.ListAll(ctx)
	if err != nil {
		t.Fatalf("list routes: %v", err)
	}
	byID := map[string]*store.HubDomainRoute{}
	for _, route := range routes {
		if route != nil {
			byID[route.ID] = route
		}
	}
	if byID["route-1"] != nil {
		t.Fatalf("deleted route still present: %+v", byID["route-1"])
	}
	route2 := byID["route-2"]
	if route2 == nil || route2.Domain != "b2.example" || route2.TenantID != "tenant_a" || !route2.CreatedAt.Equal(created2) {
		t.Fatalf("updated route = %+v", route2)
	}
	if byID["route-3"] == nil || byID["route-3"].Domain != "c.example" {
		t.Fatalf("inserted route = %+v", byID["route-3"])
	}

	// An invalid batch is rejected before the transaction opens, so its
	// deletes never run and existing rows stay intact.
	if err := applier.ApplyHubDomainRouteChanges(ctx, []string{"route-2"}, []*store.HubDomainRoute{nil}); err == nil {
		t.Fatal("expected invalid upsert error")
	}
	routes, err = st.HubDomainRoutes.ListAll(ctx)
	if err != nil {
		t.Fatalf("list routes after invalid batch: %v", err)
	}
	found := false
	for _, route := range routes {
		if route != nil && route.ID == "route-2" {
			found = true
		}
	}
	if !found {
		t.Fatal("invalid batch deleted route-2")
	}
	if err := applier.ApplyHubDomainRouteChanges(ctx, nil, nil); err != nil {
		t.Fatalf("empty batch: %v", err)
	}
}
