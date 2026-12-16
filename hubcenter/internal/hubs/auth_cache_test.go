package hubs

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hubcenter/internal/store"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/store/sqlite"
)

func TestVerifyHubSecretUsesCacheAndInvalidatesOnDisable(t *testing.T) {
	ctx := context.Background()
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	repo := &countingHubRepo{HubRepository: st.Hubs}
	svc := NewService(repo, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	now := time.Now()
	hub := &store.HubInstance{ID: "hub_auth_cache", OwnerEmail: "owner@example.com", Name: "Cache Hub", BaseURL: "https://cache.example.com", Status: "online", HubSecretHash: hashToken("s3cret"), CreatedAt: now, UpdatedAt: now}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}

	for i := 0; i < 5; i++ {
		if err := svc.VerifyHubSecret(ctx, hub.ID, "s3cret"); err != nil {
			t.Fatalf("verify #%d: %v", i, err)
		}
	}
	if _, calls := repo.Calls(); calls != 1 {
		t.Fatalf("GetByID calls = %d, want 1 (cached)", calls)
	}
	if err := svc.VerifyHubSecret(ctx, hub.ID, "wrong"); !errors.Is(err, ErrHubUnauthorized) {
		t.Fatalf("wrong secret err = %v, want ErrHubUnauthorized", err)
	}
	if _, calls := repo.Calls(); calls != 1 {
		t.Fatalf("wrong secret should still use cache, GetByID calls = %d", calls)
	}

	if err := svc.DisableHub(ctx, hub.ID, "test"); err != nil {
		t.Fatalf("disable hub: %v", err)
	}
	_, callsBeforeVerify := repo.Calls()
	if err := svc.VerifyHubSecret(ctx, hub.ID, "s3cret"); !errors.Is(err, ErrHubUnauthorized) {
		t.Fatalf("disabled hub err = %v, want ErrHubUnauthorized", err)
	}
	if _, callsAfterVerify := repo.Calls(); callsAfterVerify != callsBeforeVerify+1 {
		t.Fatalf("GetByID calls delta after invalidation = %d, want 1", callsAfterVerify-callsBeforeVerify)
	}

	if err := svc.EnableHub(ctx, hub.ID); err != nil {
		t.Fatalf("enable hub: %v", err)
	}
	if err := svc.VerifyHubSecret(ctx, hub.ID, "s3cret"); err != nil {
		t.Fatalf("re-enabled hub: %v", err)
	}
}

func TestVerifyHubSecretCacheExpiresAfterTTL(t *testing.T) {
	ctx := context.Background()
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	repo := &countingHubRepo{HubRepository: st.Hubs}
	svc := NewService(repo, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	now := time.Now()
	hub := &store.HubInstance{ID: "hub_auth_ttl", OwnerEmail: "owner@example.com", Name: "TTL Hub", BaseURL: "https://ttl.example.com", Status: "online", HubSecretHash: hashToken("ttl-secret"), CreatedAt: now, UpdatedAt: now}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	if err := svc.VerifyHubSecret(ctx, hub.ID, "ttl-secret"); err != nil {
		t.Fatalf("verify: %v", err)
	}
	entry, ok := svc.authCache.get(hub.ID, time.Now())
	if !ok {
		t.Fatal("expected cached entry")
	}
	entry.loadedAt = time.Now().Add(-hubAuthCacheTTL - time.Second)
	svc.authCache.set(hub.ID, entry)
	if err := svc.VerifyHubSecret(ctx, hub.ID, "ttl-secret"); err != nil {
		t.Fatalf("verify after ttl: %v", err)
	}
	if _, calls := repo.Calls(); calls != 2 {
		t.Fatalf("GetByID calls after TTL = %d, want 2", calls)
	}
}

type gatedHubRepo struct {
	store.HubRepository
	calls   atomic.Int32
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (r *gatedHubRepo) GetByID(ctx context.Context, id string) (*store.HubInstance, error) {
	r.calls.Add(1)
	if r.started != nil {
		r.once.Do(func() { close(r.started) })
	}
	if r.release != nil {
		<-r.release
	}
	return r.HubRepository.GetByID(ctx, id)
}

// An invalidation that lands while a cache-miss load is in flight must not be
// undone by that load filling the cache with the pre-invalidation row. The
// stale entry would otherwise keep a disabled hub accepted for the whole TTL.
func TestVerifyHubSecretCacheDoesNotRefillAfterConcurrentInvalidation(t *testing.T) {
	ctx := context.Background()
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	now := time.Now()
	hub := &store.HubInstance{ID: "hub_auth_race", OwnerEmail: "owner@example.com", Name: "Race Hub", BaseURL: "https://race.example.com", Status: "online", HubSecretHash: hashToken("race-secret"), CreatedAt: now, UpdatedAt: now}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	repo := &gatedHubRepo{HubRepository: st.Hubs, started: make(chan struct{}), release: make(chan struct{})}
	svc := NewService(repo, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")

	errs := make(chan error, 1)
	go func() {
		errs <- svc.VerifyHubSecret(ctx, hub.ID, "race-secret")
	}()
	<-repo.started
	svc.InvalidateHubAuth(hub.ID)
	close(repo.release)
	if err := <-errs; err != nil {
		t.Fatalf("in-flight verify: %v", err)
	}
	if _, ok := svc.authCache.get(hub.ID, time.Now()); ok {
		t.Fatal("stale in-flight load refilled the cache after invalidation")
	}
	if err := svc.VerifyHubSecret(ctx, hub.ID, "race-secret"); err != nil {
		t.Fatalf("verify after invalidation: %v", err)
	}
	if got := repo.calls.Load(); got != 2 {
		t.Fatalf("GetByID calls = %d, want 2 (in-flight + fresh reload)", got)
	}
}

func TestVerifyHubSecretCacheCoalescesConcurrentMisses(t *testing.T) {
	ctx := context.Background()
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	now := time.Now()
	hub := &store.HubInstance{ID: "hub_auth_sf", OwnerEmail: "owner@example.com", Name: "SF Hub", BaseURL: "https://sf.example.com", Status: "online", HubSecretHash: hashToken("sf-secret"), CreatedAt: now, UpdatedAt: now}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	repo := &gatedHubRepo{HubRepository: st.Hubs, started: make(chan struct{}), release: make(chan struct{})}
	svc := NewService(repo, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")

	var wg sync.WaitGroup
	errs := make(chan error, 16)
	wg.Add(1)
	go func() {
		defer wg.Done()
		errs <- svc.VerifyHubSecret(ctx, hub.ID, "sf-secret")
	}()
	<-repo.started
	for i := 0; i < 15; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- svc.VerifyHubSecret(ctx, hub.ID, "sf-secret")
		}()
	}
	// Give the followers time to enter singleflight while the leader is blocked.
	time.Sleep(50 * time.Millisecond)
	close(repo.release)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent verify: %v", err)
		}
	}
	if got := repo.calls.Load(); got != 1 {
		t.Fatalf("GetByID calls = %d, want 1 (singleflight)", got)
	}
}
