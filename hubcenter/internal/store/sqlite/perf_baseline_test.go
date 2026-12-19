package sqlite

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hubcenter/internal/store"
)

func newCenterBenchmarkStore(b *testing.B) (*Provider, *store.Store) {
	return newCenterBenchmarkStoreWithReads(b, 4, 2)
}

func newCenterBenchmarkStoreWithReads(b *testing.B, readOpenConns, readIdleConns int) (*Provider, *store.Store) {
	b.Helper()
	provider, err := NewProvider(Config{
		DSN:               filepath.Join(b.TempDir(), "hubcenter-bench.db"),
		WAL:               true,
		BusyTimeoutMS:     5000,
		MaxReadOpenConns:  readOpenConns,
		MaxReadIdleConns:  readIdleConns,
		MaxWriteOpenConns: 1,
		MaxWriteIdleConns: 1,
	})
	if err != nil {
		b.Fatalf("new provider: %v", err)
	}
	b.Cleanup(func() {
		_ = provider.Close()
	})
	if err := RunMigrations(provider.Write); err != nil {
		b.Fatalf("run migrations: %v", err)
	}
	return provider, NewStore(provider)
}

func seedBenchmarkHub(b *testing.B, st *store.Store, hubID string) {
	b.Helper()
	now := time.Now().UTC()
	hub := &store.HubInstance{
		ID: hubID, OwnerEmail: "bench@example.com", Name: "Bench Hub",
		BaseURL: "https://bench.example.com", Host: "bench.example.com", Port: 9399,
		Visibility: "shared", EnrollmentMode: "open", Status: "online",
		HubSecretHash: strings.Repeat("a", 64), CreatedAt: now, UpdatedAt: now,
	}
	if err := st.Hubs.Create(context.Background(), hub); err != nil {
		b.Fatalf("create hub: %v", err)
	}
}

// BenchmarkHubRepoGetByID measures the hub row read that every heartbeat (and
// every cached-auth miss) performs.
func BenchmarkHubRepoGetByID(b *testing.B) {
	_, st := newCenterBenchmarkStore(b)
	const hubID = "hub_bench_get"
	seedBenchmarkHub(b, st, hubID)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		hub, err := st.Hubs.GetByID(ctx, hubID)
		if err != nil || hub == nil {
			b.Fatalf("get hub: %v", err)
		}
	}
}

// BenchmarkHubDomainRouteListByHubID measures the route lookup the heartbeat
// diff runs on every heartbeat to decide whether any route changed.
func BenchmarkHubDomainRouteListByHubID(b *testing.B) {
	_, st := newCenterBenchmarkStore(b)
	const hubID = "hub_bench_routes"
	seedBenchmarkHub(b, st, hubID)
	ctx := context.Background()
	now := time.Now().UTC()
	for i := 0; i < 200; i++ {
		route := &store.HubDomainRoute{
			ID: fmt.Sprintf("%s_route_%03d", hubID, i), HubID: hubID,
			Domain: fmt.Sprintf("domain%03d.example.com", i), Enabled: true, Priority: 100 + i,
			CreatedAt: now, UpdatedAt: now,
		}
		if err := st.HubDomainRoutes.Upsert(ctx, route); err != nil {
			b.Fatalf("seed route: %v", err)
		}
	}
	lister, ok := st.HubDomainRoutes.(interface {
		ListByHubID(ctx context.Context, hubID string) ([]*store.HubDomainRoute, error)
	})
	if !ok {
		b.Fatal("route repository must implement ListByHubID")
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		routes, err := lister.ListByHubID(ctx, hubID)
		if err != nil || len(routes) != 200 {
			b.Fatalf("list routes: len=%d err=%v", len(routes), err)
		}
	}
}

// BenchmarkHubDomainRouteApplyChanges measures the single-transaction diff
// apply introduced for P2-9 (2 deletes + 3 upserts).
func BenchmarkHubDomainRouteApplyChanges(b *testing.B) {
	_, st := newCenterBenchmarkStore(b)
	applier, ok := st.HubDomainRoutes.(hubDomainRouteBatchApplier)
	if !ok {
		b.Fatal("route repository must implement ApplyHubDomainRouteChanges")
	}
	ctx := context.Background()
	const hubID = "hub_bench_apply"
	seedBenchmarkHub(b, st, hubID)
	now := time.Now().UTC()
	upserts := make([]*store.HubDomainRoute, 0, 3)
	for i := 0; i < 5; i++ {
		route := &store.HubDomainRoute{
			ID: fmt.Sprintf("%s_route_%03d", hubID, i), HubID: hubID,
			Domain: fmt.Sprintf("apply%03d.example.com", i), Enabled: true, Priority: 100 + i,
			CreatedAt: now, UpdatedAt: now,
		}
		if err := st.HubDomainRoutes.Upsert(ctx, route); err != nil {
			b.Fatalf("seed route: %v", err)
		}
		if i < 3 {
			upserts = append(upserts, route)
		}
	}
	deletes := []string{fmt.Sprintf("%s_route_003", hubID), fmt.Sprintf("%s_route_004", hubID)}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for _, route := range upserts {
			route.UpdatedAt = now.Add(time.Duration(i) * time.Millisecond)
		}
		if err := applier.ApplyHubDomainRouteChanges(ctx, deletes, upserts); err != nil {
			b.Fatalf("apply routes: %v", err)
		}
	}
}

// BenchmarkHubUserLinkListByHubID measures the per-sync read of a hub's
// inventory links (200 rows) used by the P2-7 diff path.
func BenchmarkHubUserLinkListByHubID(b *testing.B) {
	_, st := newCenterBenchmarkStore(b)
	const hubID = "hub_bench_links"
	seedBenchmarkHub(b, st, hubID)
	ctx := context.Background()
	now := time.Now().UTC()
	for i := 0; i < 200; i++ {
		link := &store.HubUserLink{
			ID: fmt.Sprintf("hul_user_%s_%03d", hubID, i), HubID: hubID,
			Email: fmt.Sprintf("user%03d@example.com", i), CreatedAt: now, UpdatedAt: now,
		}
		if err := st.HubUserLinks.Upsert(ctx, link); err != nil {
			b.Fatalf("seed link: %v", err)
		}
	}
	lister, ok := st.HubUserLinks.(interface {
		ListByHubID(ctx context.Context, hubID string) ([]*store.HubUserLink, error)
	})
	if !ok {
		b.Fatal("user link repository must implement ListByHubID")
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		links, err := lister.ListByHubID(ctx, hubID)
		if err != nil || len(links) != 200 {
			b.Fatalf("list links: len=%d err=%v", len(links), err)
		}
	}
}

// BenchmarkHubUserLinkListByEmails measures the batched administrator-link
// lookup used when the P2-7 inventory sync has candidate emails to write.
func BenchmarkHubUserLinkListByEmails(b *testing.B) {
	_, st := newCenterBenchmarkStore(b)
	const hubID = "hub_bench_emails"
	seedBenchmarkHub(b, st, hubID)
	ctx := context.Background()
	now := time.Now().UTC()
	emails := make([]string, 0, 40)
	for i := 0; i < 40; i++ {
		email := fmt.Sprintf("candidate%02d@example.com", i)
		emails = append(emails, email)
		admin := &store.HubUserLink{
			ID: fmt.Sprintf("hul_admin_%s_%02d", hubID, i), HubID: hubID,
			Email: email, CreatedAt: now, UpdatedAt: now,
		}
		if err := st.HubUserLinks.Upsert(ctx, admin); err != nil {
			b.Fatalf("seed admin link: %v", err)
		}
	}
	lister, ok := st.HubUserLinks.(interface {
		ListByEmails(ctx context.Context, emails []string) ([]*store.HubUserLink, error)
	})
	if !ok {
		b.Fatal("user link repository must implement ListByEmails")
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		links, err := lister.ListByEmails(ctx, emails)
		if err != nil || len(links) != 40 {
			b.Fatalf("list links by emails: len=%d err=%v", len(links), err)
		}
	}
}

// BenchmarkHubUserLinkApplyChanges measures the single-transaction inventory
// diff apply (1 delete + 1 upsert) introduced for P2-7.
func BenchmarkHubUserLinkApplyChanges(b *testing.B) {
	_, st := newCenterBenchmarkStore(b)
	applier, ok := st.HubUserLinks.(interface {
		ApplyHubUserLinkChanges(ctx context.Context, deleteIDs []string, upserts []*store.HubUserLink) error
	})
	if !ok {
		b.Fatal("user link repository must implement ApplyHubUserLinkChanges")
	}
	ctx := context.Background()
	const hubID = "hub_bench_link_apply"
	seedBenchmarkHub(b, st, hubID)
	now := time.Now().UTC()
	removed := &store.HubUserLink{
		ID: "hul_user_" + hubID + "_removed", HubID: hubID,
		Email: "removed@example.com", CreatedAt: now, UpdatedAt: now,
	}
	added := &store.HubUserLink{
		ID: "hul_user_" + hubID + "_added", HubID: hubID,
		Email: "added@example.com", CreatedAt: now, UpdatedAt: now,
	}
	if err := st.HubUserLinks.Upsert(ctx, removed); err != nil {
		b.Fatalf("seed removed link: %v", err)
	}
	deletes := []string{removed.ID}
	upserts := []*store.HubUserLink{added}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		added.UpdatedAt = now.Add(time.Duration(i) * time.Millisecond)
		if err := applier.ApplyHubUserLinkChanges(ctx, deletes, upserts); err != nil {
			b.Fatalf("apply links: %v", err)
		}
	}
}

// BenchmarkHASyncOpRepoListAfterSeq measures the cursor-based pull read of
// HA ops (500-op backlog, 200-op page).
func BenchmarkHASyncOpRepoListAfterSeq(b *testing.B) {
	_, st := newCenterBenchmarkStore(b)
	appender, ok := st.HASyncOps.(interface {
		AppendLocalWithVersion(ctx context.Context, op *store.HASyncOp) (int64, error)
	})
	if !ok {
		b.Fatal("HA op repository must implement AppendLocalWithVersion")
	}
	ctx := context.Background()
	now := time.Now().UTC()
	for i := 0; i < 500; i++ {
		op := &store.HASyncOp{
			OpID: fmt.Sprintf("op-bench-%04d", i), SourceNodeID: "node-a",
			EntityType: "hub_instance", EntityID: fmt.Sprintf("hub_%04d", i), OpType: "upsert",
			OccurredAt: now, PayloadJSON: fmt.Sprintf(`{"id":"hub_%04d","name":"bench"}`, i),
			PayloadHash: fmt.Sprintf("%064x", i),
		}
		if _, err := appender.AppendLocalWithVersion(ctx, op); err != nil {
			b.Fatalf("seed op %d: %v", i, err)
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ops, err := st.HASyncOps.ListAfterSeq(ctx, 300, 200)
		if err != nil || len(ops) != 200 {
			b.Fatalf("list ops: len=%d err=%v", len(ops), err)
		}
	}
}

// BenchmarkHASyncOpRepoAppendLocal measures one local HA op append including
// the BEGIN IMMEDIATE transaction, entity version bump and cache update.
func BenchmarkHASyncOpRepoAppendLocal(b *testing.B) {
	_, st := newCenterBenchmarkStore(b)
	appender, ok := st.HASyncOps.(interface {
		AppendLocalWithVersion(ctx context.Context, op *store.HASyncOp) (int64, error)
	})
	if !ok {
		b.Fatal("HA op repository must implement AppendLocalWithVersion")
	}
	ctx := context.Background()
	now := time.Now().UTC()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		op := &store.HASyncOp{
			OpID: fmt.Sprintf("op-append-%d", i), SourceNodeID: "node-a",
			EntityType: "hub_instance", EntityID: "hub_append", OpType: "upsert",
			OccurredAt: now, PayloadJSON: fmt.Sprintf(`{"id":"hub_append","n":%d}`, i),
			PayloadHash: fmt.Sprintf("%064x", i),
		}
		if _, err := appender.AppendLocalWithVersion(ctx, op); err != nil {
			b.Fatalf("append op: %v", err)
		}
	}
}

// BenchmarkHubRepoGetByIDParallelReadPool compares concurrent hub row reads
// with hubcenter's read pool sized 4 vs 8 (P2-6). It is local evidence for
// whether widening max_read_open_conns helps under parallel readers; the
// production value still depends on the Phase 0 baseline (RSS headroom, busy
// retries, report latency).
func BenchmarkHubRepoGetByIDParallelReadPool(b *testing.B) {
	for _, readConns := range []int{4, 8} {
		b.Run(fmt.Sprintf("read_conns_%d", readConns), func(b *testing.B) {
			_, st := newCenterBenchmarkStoreWithReads(b, readConns, readConns)
			const hubID = "hub_bench_parallel"
			seedBenchmarkHub(b, st, hubID)
			b.ReportAllocs()
			b.ResetTimer()
			b.RunParallel(func(pb *testing.PB) {
				ctx := context.Background()
				for pb.Next() {
					hub, err := st.Hubs.GetByID(ctx, hubID)
					if err != nil || hub == nil {
						b.Fatalf("get hub: %v", err)
					}
				}
			})
		})
	}
}
