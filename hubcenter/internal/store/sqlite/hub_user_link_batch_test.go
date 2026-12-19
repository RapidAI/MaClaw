package sqlite

import (
	"context"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hubcenter/internal/store"
)

type hubUserLinkBatchApplier interface {
	ApplyHubUserLinkChanges(ctx context.Context, deleteIDs []string, upserts []*store.HubUserLink) error
}

type hubUserLinkBatchEmailLister interface {
	ListByEmails(ctx context.Context, emails []string) ([]*store.HubUserLink, error)
}

func TestHubUserLinkRepoListByEmails(t *testing.T) {
	st := newCenterTestStore(t)
	lister, ok := st.HubUserLinks.(hubUserLinkBatchEmailLister)
	if !ok {
		t.Fatal("user link repository must implement ListByEmails")
	}
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	seed := []*store.HubUserLink{
		{ID: "link-a", HubID: "hub_1", TenantID: "tenant_a", Email: "a@example.com", CreatedAt: now, UpdatedAt: now},
		{ID: "link-b", HubID: "hub_1", TenantID: "tenant_b", Email: "b@example.com", CreatedAt: now, UpdatedAt: now},
		{ID: "link-c", HubID: "hub_2", Email: "c@example.com", CreatedAt: now, UpdatedAt: now},
	}
	for _, link := range seed {
		if err := st.HubUserLinks.Upsert(ctx, link); err != nil {
			t.Fatalf("seed link: %v", err)
		}
	}
	links, err := lister.ListByEmails(ctx, []string{"A@Example.com", " a@example.com ", "b@example.com", "missing@example.com", ""})
	if err != nil {
		t.Fatalf("ListByEmails: %v", err)
	}
	byID := map[string]*store.HubUserLink{}
	for _, link := range links {
		if link != nil {
			byID[link.ID] = link
		}
	}
	if len(byID) != 2 || byID["link-a"] == nil || byID["link-b"] == nil || byID["link-c"] != nil {
		t.Fatalf("ListByEmails returned %+v, want link-a and link-b only", byID)
	}
	empty, err := lister.ListByEmails(ctx, nil)
	if err != nil || len(empty) != 0 {
		t.Fatalf("ListByEmails(nil) = %+v err=%v, want empty", empty, err)
	}
}

func TestHubUserLinkRepoApplyChanges(t *testing.T) {
	st := newCenterTestStore(t)
	applier, ok := st.HubUserLinks.(hubUserLinkBatchApplier)
	if !ok {
		t.Fatal("user link repository must implement ApplyHubUserLinkChanges")
	}
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	created := now.Add(-time.Hour)
	seed := []*store.HubUserLink{
		{ID: "link-1", HubID: "hub_1", Email: "a@example.com", CreatedAt: created, UpdatedAt: created},
		{ID: "link-2", HubID: "hub_1", Email: "b@example.com", CreatedAt: created, UpdatedAt: created},
	}
	for _, link := range seed {
		if err := st.HubUserLinks.Upsert(ctx, link); err != nil {
			t.Fatalf("seed link: %v", err)
		}
	}
	upserts := []*store.HubUserLink{
		{ID: "link-2", HubID: "hub_1", TenantID: "tenant_a", Email: "b2@example.com", IsDefault: false, CreatedAt: created, UpdatedAt: now},
		{ID: "link-3", HubID: "hub_1", TenantID: "tenant_a", Email: "c@example.com", CreatedAt: now, UpdatedAt: now},
	}
	if err := applier.ApplyHubUserLinkChanges(ctx, []string{"link-1"}, upserts); err != nil {
		t.Fatalf("apply changes: %v", err)
	}
	lister, ok := st.HubUserLinks.(interface {
		ListByHubID(ctx context.Context, hubID string) ([]*store.HubUserLink, error)
	})
	if !ok {
		t.Fatal("user link repository must implement ListByHubID")
	}
	items, err := lister.ListByHubID(ctx, "hub_1")
	if err != nil {
		t.Fatalf("ListByHubID: %v", err)
	}
	byID := map[string]*store.HubUserLink{}
	for _, item := range items {
		if item != nil {
			byID[item.ID] = item
		}
	}
	if byID["link-1"] != nil {
		t.Fatalf("deleted link still present: %+v", byID["link-1"])
	}
	link2 := byID["link-2"]
	if link2 == nil || link2.Email != "b2@example.com" || link2.TenantID != "tenant_a" || !link2.CreatedAt.Equal(created) {
		t.Fatalf("updated link = %+v", link2)
	}
	if byID["link-3"] == nil || byID["link-3"].Email != "c@example.com" {
		t.Fatalf("inserted link = %+v", byID["link-3"])
	}

	// A batch with an invalid upsert is rejected before the transaction
	// opens, so its deletes never run.
	if err := applier.ApplyHubUserLinkChanges(ctx, []string{"link-2"}, []*store.HubUserLink{nil}); err == nil {
		t.Fatal("expected invalid upsert error")
	}
	items, err = lister.ListByHubID(ctx, "hub_1")
	if err != nil {
		t.Fatalf("ListByHubID after invalid batch: %v", err)
	}
	found := false
	for _, item := range items {
		if item != nil && item.ID == "link-2" {
			found = true
		}
	}
	if !found {
		t.Fatal("invalid batch deleted link-2")
	}
	if err := applier.ApplyHubUserLinkChanges(ctx, nil, nil); err != nil {
		t.Fatalf("empty batch: %v", err)
	}
}
