package coord

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/cluster/wire"
	"github.com/RapidAI/CodeClaw/corelib/sqlitex"
)

func openCoordDB(t *testing.T, name string) *sqlitex.Provider {
	t.Helper()
	p, err := sqlitex.NewProvider(sqlitex.Config{
		DSN:                 filepath.Join(t.TempDir(), name),
		WAL:                 true,
		BusyTimeoutMS:       5000,
		MaxWriteOpenConns:   1,
		MaxWriteIdleConns:   1,
		MaxReadOpenConns:    4,
		MaxReadIdleConns:    2,
		DisableCheckpointer: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Close() })
	if err := InitCoordSchema(context.Background(), p.Write); err != nil {
		t.Fatal(err)
	}
	return p
}

// partitionTransport routes HTTP calls among in-test servers with controllable network partitions.
type partitionTransport struct {
	inner   wire.Transport
	mu      *sync.RWMutex
	blocked map[string]bool // "from->to"
	fromID  string
}

func (pt *partitionTransport) Do(ctx context.Context, peerID, baseURL, method, path string, body []byte, contentType string) (*wire.PeerResponse, error) {
	pt.mu.RLock()
	cut := pt.blocked[pt.fromID+"->"+peerID] || pt.blocked[peerID+"->"+pt.fromID]
	pt.mu.RUnlock()
	if cut {
		return nil, context.DeadlineExceeded
	}
	return pt.inner.Do(ctx, peerID, baseURL, method, path, body, contentType)
}

func (pt *partitionTransport) CircuitState(peerID string) wire.CircuitState {
	return wire.CircuitClosed
}

func TestQuorumLeaseMutualExclusionAnd2NodeWitness(t *testing.T) {
	ctx := context.Background()
	clk := wire.NewFakeClock(1_700_000_000_000)

	// 2 Hub nodes (n1, n2) + 1 HubCenter Witness (w1) = 3 voters!
	p1 := openCoordDB(t, "n1.db")
	p2 := openCoordDB(t, "n2.db")
	pw := openCoordDB(t, "witness.db")

	var blockedMu sync.RWMutex
	blocked := make(map[string]bool)
	var lm1, lm2, lmw *LeaseManager

	srv1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { lm1.HandleHTTP(w, r) }))
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { lm2.HandleHTTP(w, r) }))
	srvw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { lmw.HandleHTTP(w, r) }))
	defer srv1.Close()
	defer srv2.Close()
	defer srvw.Close()

	voters := func() []VoterEndpoint {
		return []VoterEndpoint{
			{NodeID: "n1", AdvertiseURL: srv1.URL},
			{NodeID: "n2", AdvertiseURL: srv2.URL},
			{NodeID: "w1", AdvertiseURL: srvw.URL, IsWitness: true},
		}
	}

	lc1 := NewLifecycleController()
	lc1.SetState(StateActive)
	lc2 := NewLifecycleController()
	lc2.SetState(StateActive)

	baseHTTP := wire.NewHTTPTransport(nil, srv1.Client(), clk)
	lm1 = NewLeaseManager(p1.Write, p1.Read, LeaseConfig{
		ClusterID: "c1", SelfNodeID: "n1", TTL: 15 * time.Second, GuardWindow: 2 * time.Second,
		Clock: clk, Transport: &partitionTransport{inner: baseHTTP, mu: &blockedMu, blocked: blocked, fromID: "n1"},
		Voters: voters, Lifecycle: lc1,
	})
	lm2 = NewLeaseManager(p2.Write, p2.Read, LeaseConfig{
		ClusterID: "c1", SelfNodeID: "n2", TTL: 15 * time.Second, GuardWindow: 2 * time.Second,
		Clock: clk, Transport: &partitionTransport{inner: baseHTTP, mu: &blockedMu, blocked: blocked, fromID: "n2"},
		Voters: voters, Lifecycle: lc2,
	})
	lmw = NewLeaseManager(pw.Write, pw.Read, LeaseConfig{
		ClusterID: "c1", SelfNodeID: "w1", TTL: 15 * time.Second, GuardWindow: 2 * time.Second, Clock: clk,
	})

	// n1 acquires IM Feishu lease (votes: n1 + n2 + w1 = 3/3).
	h1, err := lm1.AcquireOrRenew(ctx, "im:t1:feishu")
	if err != nil {
		t.Fatalf("n1 acquire failed: %v", err)
	}
	if h1.FencingToken != 1 {
		t.Fatalf("expected fencing token 1, got %d", h1.FencingToken)
	}

	// While n1 holds lease, n2 MUST be denied (strict mutual exclusion).
	if _, err := lm2.AcquireOrRenew(ctx, "im:t1:feishu"); err == nil {
		t.Fatalf("SPLIT-BRAIN! n2 acquired lease while n1 still held it")
	}

	// Network partition isolates n1 from BOTH n2 and Witness w1!
	blockedMu.Lock()
	blocked["n1->n2"] = true
	blocked["n1->w1"] = true
	blockedMu.Unlock()

	// Advance clock by 13s: n1 passes SafeUntil (15s - 2s guard = 13s) -> n1 MUST stop holding BEFORE TTL expires!
	clk.Advance(13 * time.Second)
	if held, _ := lm1.IsHeld("im:t1:feishu"); held {
		t.Fatalf("n1 must stop holding lease at TTL - GuardWindow")
	}
	// Advance remaining 3s past TTL (total 16s): n2 + Witness w1 (2/3 majority) now grant n2 with higher fencing token!
	clk.Advance(3 * time.Second)
	h2, err := lm2.AcquireOrRenew(ctx, "im:t1:feishu")
	if err != nil {
		t.Fatalf("n2 + Witness takeover after TTL failed: %v", err)
	}
	if h2.FencingToken <= h1.FencingToken {
		t.Fatalf("fencing token did not increase: n1=%d n2=%d", h1.FencingToken, h2.FencingToken)
	}

	// Isolated n1 MUST fail renewal even with higher token!
	if _, err := lm1.AcquireOrRenew(ctx, "im:t1:feishu"); err == nil {
		t.Fatalf("isolated n1 must not acquire lease without quorum")
	}

	// LifecycleController transitions isolated n1 to StateIsolated and drops local leases!
	if st := lc1.EvaluateQuorum(1, 3); st != StateIsolated {
		t.Fatalf("expected StateIsolated for 1/3 voters, got %s", st)
	}
	if lc1.CanAcceptSensitiveWrite() {
		t.Fatalf("isolated node must reject sensitive writes")
	}
	// Operator disaster override restores degraded write capability.
	lc1.ForceSingleSurvivor(true)
	if !lc1.CanAcceptSensitiveWrite() {
		t.Fatalf("single-survivor disaster override should allow writes")
	}
}

func TestMembershipShardRoutingAndRendezvousBalance(t *testing.T) {
	ctx := context.Background()
	p := openCoordDB(t, "mem.db")
	ms := NewMembershipStore(p.Write, p.Read, wire.NewFakeClock(1_700_000_000_000))

	if err := ms.UpsertNode(ctx, NodeRecord{
		ClusterID: "c1", ShardID: "shard-0", NodeID: "n1", NodeName: "hub1",
		FQDN: "hub1.x.com", AdvertiseURL: "https://hub1.x.com", PublicURL: "https://hub1.x.com",
		Role: RoleActive, State: StateActive, Priority: 100, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	nodes, err := ms.ListNodes(ctx, "c1")
	if err != nil || len(nodes) != 1 || nodes[0].NodeID != "n1" {
		t.Fatalf("list nodes mismatch: %+v err=%v", nodes, err)
	}

	// Large-tenant user_bucket routing overrides tenant default shard.
	_ = ms.UpsertShardRoute(ctx, ShardRoute{RouteScope: "tenant", TenantID: "tenant_default", BucketID: -1, ShardID: "shard-0", Version: 1})
	targetBucket := int(HashBucket("tenant_default:user-999", 4))
	_ = ms.UpsertShardRoute(ctx, ShardRoute{RouteScope: "user_bucket", TenantID: "tenant_default", BucketID: targetBucket, ShardID: "shard-1", Version: 1})

	sh, err := ms.ResolveShard(ctx, "tenant_default", "user-999", 4)
	if err != nil || sh != "shard-1" {
		t.Fatalf("expected user_bucket override to shard-1, got %q err=%v", sh, err)
	}

	// RendezvousHash spreads 100 tenant IM leases across 3 nodes fairly.
	counts := map[string]int{}
	candidates := []string{"n1", "n2", "n3"}
	for i := 0; i < 100; i++ {
		owner := RendezvousOwner("im:tenant-"+string(rune('A'+i%26))+string(rune('0'+i/26))+":feishu", candidates)
		counts[owner]++
	}
	for _, id := range candidates {
		if counts[id] < 15 {
			t.Fatalf("rendezvous balance skewed: %v", counts)
		}
	}
}

func TestWitnessVotePathAndBearerAuth(t *testing.T) {
	ctx := context.Background()
	clk := wire.NewFakeClock(1_700_000_000_000)
	pW := openCoordDB(t, "witness.db")
	witnessLM := NewLeaseManager(pW.Write, pW.Read, LeaseConfig{
		ClusterID: "hubcenter-witness", SelfNodeID: "witness", TTL: 15 * time.Second, Clock: clk,
	})

	const wantSecret = "hub-secret-xyz"
	var sawPath string
	var sawAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawPath = r.URL.Path
		sawAuth = r.Header.Get("Authorization")
		if sawPath != "/api/hubs/hub-1/cluster/witness/vote" || sawAuth != "Bearer "+wantSecret {
			http.Error(w, "unauthorized or wrong path", http.StatusUnauthorized)
			return
		}
		witnessLM.HandleHTTP(w, r)
	}))
	defer srv.Close()

	p1 := openCoordDB(t, "hub-n1.db")
	lm1 := NewLeaseManager(p1.Write, p1.Read, LeaseConfig{
		ClusterID: "hub-cluster-1", SelfNodeID: "n1", TTL: 15 * time.Second, GuardWindow: 2 * time.Second, Clock: clk,
		Voters: func() []VoterEndpoint {
			return []VoterEndpoint{
				{NodeID: "n1"},
				{NodeID: "n2", AdvertiseURL: "http://127.0.0.1:1"}, // unreachable peer
				{
					NodeID:       "witness",
					AdvertiseURL: srv.URL,
					VotePath:     "/api/hubs/hub-1/cluster/witness/vote",
					AuthToken:    wantSecret,
					IsWitness:    true,
				},
			}
		},
	})

	// 2-node cluster where n2 is down MUST still achieve 2/3 majority via authenticated HubCenter Witness!
	hl, err := lm1.AcquireOrRenew(ctx, "im:t1:feishu")
	if err != nil {
		t.Fatalf("expected 2/3 lease via authenticated Witness, got err=%v (path=%q auth=%q)", err, sawPath, sawAuth)
	}
	if hl.FencingToken <= 0 {
		t.Fatalf("expected positive fencing token, got %d", hl.FencingToken)
	}
	lm1.Release(ctx, "im:t1:feishu")
}

func TestLeaseAcquireShortCircuitsOnSlowVoterAndDeduplicatesVoters(t *testing.T) {
	ctx := context.Background()
	clk := wire.NewFakeClock(1_700_000_000_000)

	p1 := openCoordDB(t, "n1.db")
	p2 := openCoordDB(t, "n2.db")
	pEdge := openCoordDB(t, "edge.db")

	lm2 := NewLeaseManager(p2.Write, p2.Read, LeaseConfig{
		ClusterID: "c1", SelfNodeID: "n2", TTL: 15 * time.Second, GuardWindow: 2 * time.Second, Clock: clk,
	})
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { lm2.HandleHTTP(w, r) }))
	defer srv2.Close()

	// n3 is blackholed/hanging until the client cancels the request (or 3s elapses).
	srvSlow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
		}
	}))
	defer srvSlow.Close()

	baseHTTP := wire.NewHTTPTransport(nil, srv2.Client(), clk)

	// Voters intentionally contains a duplicate n2 entry to verify deduplication (totalVoters must be 3, quorum 2).
	voters := func() []VoterEndpoint {
		return []VoterEndpoint{
			{NodeID: "n1"},
			{NodeID: "n2", AdvertiseURL: srv2.URL},
			{NodeID: "n2", AdvertiseURL: srv2.URL}, // duplicate
			{NodeID: "n3", AdvertiseURL: srvSlow.URL},
		}
	}

	lm1 := NewLeaseManager(p1.Write, p1.Read, LeaseConfig{
		ClusterID:   "c1",
		SelfNodeID:  "n1",
		TTL:         15 * time.Second,
		GuardWindow: 2 * time.Second,
		VoteTimeout: 2 * time.Second,
		Clock:       clk,
		Transport:   baseHTTP,
		Voters:      voters,
	})

	start := time.Now()
	hl, err := lm1.AcquireOrRenew(ctx, "im:fast:feishu")
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("expected 2/3 quorum acquire despite slow n3, got err=%v", err)
	}
	if hl.FencingToken != 1 {
		t.Fatalf("expected token 1, got %d", hl.FencingToken)
	}
	if elapsed >= 800*time.Millisecond {
		t.Fatalf("AcquireOrRenew stalled on slow voter for %v (expected <800ms short-circuit, VoteTimeout=2s)", elapsed)
	}

	// Verify non-voter node (edge1 not in voters) does NOT cast a local vote or inflate totalVoters.
	// With only n2 reachable (n1 unreachable URL, n3 slow), edge1 gets 1/3 votes -> MUST fail quorum
	// rather than adding itself as a fake 2nd vote!
	lmEdge := NewLeaseManager(pEdge.Write, pEdge.Read, LeaseConfig{
		ClusterID:   "c1",
		SelfNodeID:  "edge1",
		TTL:         15 * time.Second,
		GuardWindow: 2 * time.Second,
		VoteTimeout: 200 * time.Millisecond,
		Clock:       clk,
		Transport:   baseHTTP,
		Voters: func() []VoterEndpoint {
			return []VoterEndpoint{
				{NodeID: "n1", AdvertiseURL: "http://127.0.0.1:1"},
				{NodeID: "n2", AdvertiseURL: srv2.URL},
				{NodeID: "n3", AdvertiseURL: srvSlow.URL},
			}
		},
	})
	if _, err := lmEdge.AcquireOrRenew(ctx, "im:edge:only"); err == nil {
		t.Fatalf("non-voter edge1 must not self-vote to fabricate quorum")
	}
}

func TestLeaseTakeoverAutoBumpsStaleFencingToken(t *testing.T) {
	ctx := context.Background()
	clk := wire.NewFakeClock(1_700_000_000_000)

	p2 := openCoordDB(t, "n2.db")
	p3 := openCoordDB(t, "n3.db")

	lm3 := NewLeaseManager(p3.Write, p3.Read, LeaseConfig{
		ClusterID: "c1", SelfNodeID: "n3", TTL: 15 * time.Second, GuardWindow: 2 * time.Second, Clock: clk,
	})
	// Simulate n1 having previously won a lease on n3 with fencing_token=5 (while n2 never saw it).
	if r := lm3.HandleVote(ctx, LeaseVoteRequest{
		ClusterID: "c1", LeaseKey: "im:t1:feishu", CandidateID: "n1", FencingToken: 5, TTLMs: 15000,
	}); !r.Granted {
		t.Fatalf("setup n3 vote failed: %+v", r)
	}
	srv3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { lm3.HandleHTTP(w, r) }))
	defer srv3.Close()

	lm2 := NewLeaseManager(p2.Write, p2.Read, LeaseConfig{
		ClusterID:   "c1",
		SelfNodeID:  "n2",
		TTL:         15 * time.Second,
		GuardWindow: 2 * time.Second,
		Clock:       clk,
		Transport:   wire.NewHTTPTransport(nil, srv3.Client(), clk),
		Voters: func() []VoterEndpoint {
			return []VoterEndpoint{
				{NodeID: "n1", AdvertiseURL: "http://127.0.0.1:1"}, // partitioned n1
				{NodeID: "n2"},
				{NodeID: "n3", AdvertiseURL: srv3.URL},
			}
		},
	})

	// While n1's lease on n3 is still unexpired, a candidate MUST be rejected with ErrLeaseBusy.
	if _, err := lm2.AcquireOrRenew(ctx, "im:t1:feishu"); err == nil {
		t.Fatalf("expected busy rejection while n1 lease is unexpired")
	}

	// Once TTL expires on n3, a cold candidate with maxToken=0 (never saw token=5) MUST
	// automatically bump its fencing token above 5 and succeed on its very first AcquireOrRenew call!
	clk.Advance(16 * time.Second)
	p2Cold := openCoordDB(t, "n2_cold.db")
	lm2Cold := NewLeaseManager(p2Cold.Write, p2Cold.Read, LeaseConfig{
		ClusterID:   "c1",
		SelfNodeID:  "n2",
		TTL:         15 * time.Second,
		GuardWindow: 2 * time.Second,
		Clock:       clk,
		Transport:   wire.NewHTTPTransport(nil, srv3.Client(), clk),
		Voters: func() []VoterEndpoint {
			return []VoterEndpoint{
				{NodeID: "n1", AdvertiseURL: "http://127.0.0.1:1"}, // partitioned n1
				{NodeID: "n2"},
				{NodeID: "n3", AdvertiseURL: srv3.URL},
			}
		},
	})
	hl, err := lm2Cold.AcquireOrRenew(ctx, "im:t1:feishu")
	if err != nil {
		t.Fatalf("expected automatic stale-token bump takeover after TTL expiry, got err=%v", err)
	}
	if hl.FencingToken <= 5 {
		t.Fatalf("expected fencing token > 5 after takeover, got %d", hl.FencingToken)
	}
}

func TestLeaseHandleHTTPRejectsSpoofedCandidateID(t *testing.T) {
	clk := wire.NewFakeClock(1_700_000_000_000)
	p := openCoordDB(t, "spoof.db")
	lm := NewLeaseManager(p.Write, p.Read, LeaseConfig{
		ClusterID: "c1", SelfNodeID: "n1", TTL: 15 * time.Second, Clock: clk,
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/internal/cluster/lease/vote",
		strings.NewReader(`{"cluster_id":"c1","lease_key":"im:t1:feishu","candidate_id":"victim-node","fencing_token":1,"release":true}`))
	req.Header.Set(wire.HeaderNodeID, "attacker-node")
	lm.HandleHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for spoofed candidate_id, got %d (%s)", rec.Code, rec.Body.String())
	}
}



