package mesh

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/cluster/wire"
)

func TestSoftStateAndIdempotentTopicRelay(t *testing.T) {
	ctx := context.Background()
	clk := wire.NewFakeClock(1_700_000_000_000)

	ss1 := NewSoftStateStore("n1", clk)
	ss2 := NewSoftStateStore("n2", clk)

	ss1.SetLocal("device_presence", "mach-1", 1, []byte("online"), 30*time.Second)
	ss2.MergeRemote(ss1.ExportLocal())
	if owner := ss2.OwnerNode("device_presence", "mach-1"); owner != "n1" {
		t.Fatalf("expected n2 to see mach-1 owned by n1, got %q", owner)
	}
	// After TTL expires, entry disappears automatically.
	clk.Advance(31 * time.Second)
	if owner := ss2.OwnerNode("device_presence", "mach-1"); owner != "" {
		t.Fatalf("expected expired presence to clear, got %q", owner)
	}

	// Origin-Tag helpers for IM -> Desktop -> origin return routing.
	tagged := TagRequestID("hub-s0-n1", "req-42")
	orig, raw, ok := ParseOriginNode(tagged)
	if !ok || orig != "hub-s0-n1" || raw != "req-42" {
		t.Fatalf("origin tag round-trip failed: (%q,%q,%v)", orig, raw, ok)
	}

	// TopicRelay idempotent L3 write forwarding: retrying same IdempotencyKey executes handler ONCE!
	var execCount atomic.Int32
	var r2 *TopicRelay
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r2.HandleHTTP(w, req)
	}))
	defer srv2.Close()

	tr := wire.NewHTTPTransport(nil, srv2.Client(), clk)
	r1 := NewTopicRelay("n1", tr, clk)
	r2 = NewTopicRelay("n2", tr, clk)
	r2.HandleRPC("l3.redeem", func(ctx context.Context, req RelayRequest) ([]byte, error) {
		execCount.Add(1)
		return []byte("redeemed:" + string(req.Payload)), nil
	})

	req := RelayRequest{
		Topic:          "l3.redeem",
		IdempotencyKey: "redeem-order-777",
		FencingToken:   5,
		Payload:        []byte("CODE123"),
	}
	out1, err := r1.CallNode(ctx, "n2", srv2.URL, req)
	if err != nil || string(out1) != "redeemed:CODE123" {
		t.Fatalf("first call failed: %q err=%v", out1, err)
	}
	out2, err := r1.CallNode(ctx, "n2", srv2.URL, req)
	if err != nil || string(out2) != "redeemed:CODE123" {
		t.Fatalf("idempotent retry failed: %q err=%v", out2, err)
	}
	if execCount.Load() != 1 {
		t.Fatalf("expected idempotent handler to execute ONCE, ran %d times", execCount.Load())
	}

	// Repeated application-level errors (e.g. machine offline) must NOT trip the transport CircuitBreaker!
	r2.HandleRPC("ws.machine.send", func(ctx context.Context, req RelayRequest) ([]byte, error) {
		return nil, errors.New("machine is offline")
	})
	for i := 0; i < 6; i++ {
		_, err := r1.CallNode(ctx, "n2", srv2.URL, RelayRequest{Topic: "ws.machine.send"})
		if err == nil || errors.Is(err, wire.ErrCircuitOpen) {
			t.Fatalf("call %d: expected app error without tripping breaker, got %v", i, err)
		}
	}
	if st := tr.CircuitState("n2"); st != wire.CircuitClosed {
		t.Fatalf("expected peer n2 circuit breaker to remain closed after app-level RPC errors, got %s", st)
	}
}

func TestSoftStateDeleteTombstonePropagation(t *testing.T) {
	clk := wire.NewFakeClock(1_700_000_000_000)
	ss1 := NewSoftStateStore("n1", clk)
	ss2 := NewSoftStateStore("n2", clk)
	ss3 := NewSoftStateStore("n3", clk)

	// 1. Desktop connects to n1; gossip propagates presence to n2.
	ss1.SetLocal("device_presence", "mach-9", 10, []byte{1}, 45*time.Second)
	staleLiveFromN1 := ss1.ExportLocal()
	ss2.MergeRemote(staleLiveFromN1)
	if owner := ss2.OwnerNode("device_presence", "mach-9"); owner != "n1" {
		t.Fatalf("expected n2 to see mach-9 on n1, got %q", owner)
	}

	// 2. Desktop disconnects from n1; DeleteLocal emits a tombstone that clears n2 immediately
	// without waiting for the 45s TTL, and blocks out-of-order stale gossip resurrection.
	ss1.DeleteLocal("device_presence", "mach-9")
	if owner := ss1.OwnerNode("device_presence", "mach-9"); owner != "" {
		t.Fatalf("expected n1 local presence cleared immediately, got %q", owner)
	}
	ss2.MergeRemote(ss1.ExportLocal())
	if owner := ss2.OwnerNode("device_presence", "mach-9"); owner != "" {
		t.Fatalf("expected n2 presence cleared immediately via tombstone, got %q", owner)
	}
	ss2.MergeRemote(staleLiveFromN1)
	if owner := ss2.OwnerNode("device_presence", "mach-9"); owner != "" {
		t.Fatalf("out-of-order stale gossip from n1 resurrected deleted mach-9: owner=%q", owner)
	}

	// 3. Desktop reconnects to n3; a stale tombstone from n1 must NEVER wipe n3's ownership.
	ss3.SetLocal("device_presence", "mach-9", 12, []byte{1}, 45*time.Second)
	ss2.MergeRemote(ss3.ExportLocal())
	ss2.MergeRemote(ss1.ExportLocal()) // delayed tombstone from n1
	if owner := ss2.OwnerNode("device_presence", "mach-9"); owner != "n3" {
		t.Fatalf("expected n3 ownership preserved against n1 tombstone, got %q", owner)
	}

	// 4. Even if n3's clock is slightly behind n1's tombstone epoch, n1 accepts n3's live presence.
	ss3.SetLocal("device_presence", "mach-9", 5, []byte{1}, 45*time.Second)
	ss1.MergeRemote(ss3.ExportLocal())
	if owner := ss1.OwnerNode("device_presence", "mach-9"); owner != "n3" {
		t.Fatalf("expected n1 to accept live n3 reconnect over local tombstone, got %q", owner)
	}

	// 5. Absurd remote TTL (e.g. 24h) is clamped to maxRemoteSoftTTLMs (10m) so stale entries cannot linger forever.
	ss1.MergeRemote([]SoftEntry{{
		Namespace: "device_presence", Key: "mach-longttl", OwnerNodeID: "n3", Epoch: 1, TTLMs: (24 * time.Hour).Milliseconds(),
	}})
	clk.Advance(11 * time.Minute)
	if owner := ss1.OwnerNode("device_presence", "mach-longttl"); owner != "" {
		t.Fatalf("expected remote entry with clamped 10m TTL to expire after 11m, still owned by %q", owner)
	}
}

func TestTopicRelayConcurrentIdempotencySingleflight(t *testing.T) {
	clk := wire.NewFakeClock(1_700_000_000_000)
	relay := NewTopicRelay("n1", nil, clk)

	var execs atomic.Int32
	relay.HandleRPC("l3.charge", func(ctx context.Context, req RelayRequest) ([]byte, error) {
		execs.Add(1)
		time.Sleep(25 * time.Millisecond)
		return []byte("charged:" + string(req.Payload)), nil
	})

	const callers = 6
	results := make(chan string, callers)
	errs := make(chan error, callers)
	for i := 0; i < callers; i++ {
		go func() {
			out, err := relay.CallNode(context.Background(), "n1", "", RelayRequest{
				Topic:          "l3.charge",
				IdempotencyKey: "order-concurrent-99",
				Payload:        []byte("100"),
			})
			if err != nil {
				errs <- err
				return
			}
			results <- string(out)
		}()
	}

	for i := 0; i < callers; i++ {
		select {
		case err := <-errs:
			t.Fatalf("concurrent idempotent call failed: %v", err)
		case out := <-results:
			if out != "charged:100" {
				t.Fatalf("unexpected payload %q", out)
			}
		}
	}
	if execs.Load() != 1 {
		t.Fatalf("expected concurrent L3 retries to execute handler ONCE, ran %d times", execs.Load())
	}
}

func TestSoftStateSetLocalSupersedesPriorOwnerUnderClockSkew(t *testing.T) {
	clkA := wire.NewFakeClock(1_700_000_010_000)
	clkB := wire.NewFakeClock(1_700_000_000_000) // 10s behind Node A
	storeA := NewSoftStateStore("node-a", clkA)
	storeB := NewSoftStateStore("node-b", clkB)

	// 1. Device connects to Node A (faster wall clock -> epoch=1000) and gossips to Node B.
	storeA.SetLocal("device_presence", "m-skew", 1000, []byte{1}, 45*time.Second)
	storeB.MergeRemote(storeA.ExportLocal())
	if got := storeB.OwnerNode("device_presence", "m-skew"); got != "node-a" {
		t.Fatalf("expected node-a on storeB before failover, got %q", got)
	}

	// 2. Device fails over to Node B BEFORE Node A's stale TCP socket closes.
	// Node B's raw wall clock proposes a LOWER epoch (500), yet SetLocal MUST bump above 1000!
	storeB.SetLocal("device_presence", "m-skew", 500, []byte{1}, 45*time.Second)
	entryB, ok := storeB.Get("device_presence", "m-skew")
	if !ok || entryB.Epoch <= 1000 {
		t.Fatalf("expected storeB SetLocal to bump epoch > 1000, got %+v ok=%v", entryB, ok)
	}

	// 3. Node B gossips to Node A -> Node A MUST immediately switch ownership to node-b!
	storeA.MergeRemote(storeB.ExportLocal())
	if got := storeA.OwnerNode("device_presence", "m-skew"); got != "node-b" {
		t.Fatalf("expected node-a to adopt node-b under clock skew, got %q", got)
	}
}

func TestSoftStateRetainsRemoteTombstoneBeforeDelayedLivePacket(t *testing.T) {
	clk := wire.NewFakeClock(1_700_000_000_000)
	storeB := NewSoftStateStore("node-b", clk)

	// Guard empty namespace/key in SetLocal.
	storeB.SetLocal("", "k", 1, []byte{1}, 10*time.Second)
	storeB.SetLocal("ns", "", 1, []byte{1}, 10*time.Second)

	// Fresh node-b receives node-a's deletion tombstone (Epoch=11) BEFORE a delayed older live packet (Epoch=10).
	storeB.MergeRemote([]SoftEntry{{
		Namespace: "device_presence", Key: "m-ooo", OwnerNodeID: "node-a",
		Epoch: 11, TTLMs: 10000, Deleted: true,
	}})
	storeB.MergeRemote([]SoftEntry{{
		Namespace: "device_presence", Key: "m-ooo", OwnerNodeID: "node-a",
		Epoch: 10, TTLMs: 30000, Deleted: false, Payload: []byte{1},
	}})
	if _, ok := storeB.Get("device_presence", "m-ooo"); ok {
		t.Fatalf("delayed older live packet resurrected deleted key on freshly booted node")
	}

	// A genuine reconnect on node-c supersedes the remote tombstone immediately.
	storeB.MergeRemote([]SoftEntry{{
		Namespace: "device_presence", Key: "m-ooo", OwnerNodeID: "node-c",
		Epoch: 1, TTLMs: 30000, Deleted: false, Payload: []byte{1},
	}})
	if got := storeB.OwnerNode("device_presence", "m-ooo"); got != "node-c" {
		t.Fatalf("expected reconnect on node-c to supersede tombstone, got %q", got)
	}
}

func TestTopicRelayCallNodeNon200AndOriginHeaderFallback(t *testing.T) {
	clk := wire.NewFakeClock(1_700_000_000_000)

	// 1. Non-200 HTTP status from peer must return clear HTTP status error (not JSON decode error).
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unauthorized peer", http.StatusUnauthorized)
	}))
	defer errSrv.Close()

	k1, _ := wire.GenerateEphemeralKeyPair()
	s1 := wire.NewSigner("cls-m", "n1", "sec", k1, clk)
	tr1 := wire.NewHTTPTransport(s1, nil, clk)
	r1 := NewTopicRelay("n1", tr1, clk)
	_, err := r1.CallNode(context.Background(), "n2", errSrv.URL, RelayRequest{Topic: "ping"})
	if err == nil || !strings.Contains(err.Error(), "relay http status 401") {
		t.Fatalf("expected clear 'relay http status 401' error, got %v", err)
	}

	// 2. HandleHTTP defaults empty OriginNodeID from authenticated X-Cluster-Node-ID header.
	var seenOrigin string
	r2 := NewTopicRelay("n2", nil, clk)
	r2.HandleRPC("echo.origin", func(_ context.Context, req RelayRequest) ([]byte, error) {
		seenOrigin = req.OriginNodeID
		return []byte(req.OriginNodeID), nil
	})
	req := httptest.NewRequest(http.MethodPost, "/api/internal/cluster/relay/rpc", strings.NewReader(`{"topic":"echo.origin"}`))
	req.Header.Set(wire.HeaderNodeID, "n-auth-peer")
	rec := httptest.NewRecorder()
	r2.HandleHTTP(rec, req)
	if rec.Code != http.StatusOK || seenOrigin != "n-auth-peer" {
		t.Fatalf("expected OriginNodeID defaulted from header 'n-auth-peer', code=%d origin=%q", rec.Code, seenOrigin)
	}

	// 3. Mutating a locally returned idempotency-cached payload slice MUST NOT corrupt subsequent hits.
	r2.HandleRPC("idemp.copy", func(_ context.Context, _ RelayRequest) ([]byte, error) {
		return []byte("original-result"), nil
	})
	first, err := r2.CallNode(context.Background(), "n2", "", RelayRequest{Topic: "idemp.copy", IdempotencyKey: "k-copy-1"})
	if err != nil || string(first) != "original-result" {
		t.Fatalf("first local call failed: %q err=%v", first, err)
	}
	first[0] = 'X' // mutate caller's returned slice
	second, err := r2.CallNode(context.Background(), "n2", "", RelayRequest{Topic: "idemp.copy", IdempotencyKey: "k-copy-1"})
	if err != nil || string(second) != "original-result" {
		t.Fatalf("cached idempotency payload corrupted by caller mutation: got %q err=%v", second, err)
	}

	// 4. Empty peerID must be rejected even when selfNodeID is empty, and padded topic names trim cleanly.
	rEmpty := NewTopicRelay("", nil, clk)
	rEmpty.HandleRPC("  padded.topic  ", func(_ context.Context, _ RelayRequest) ([]byte, error) {
		return []byte("ok"), nil
	})
	if _, err := rEmpty.CallNode(context.Background(), "  ", "", RelayRequest{Topic: "padded.topic"}); err == nil {
		t.Fatalf("expected CallNode to reject empty peerID")
	}
	r2.HandleRPC("  padded.topic  ", func(_ context.Context, _ RelayRequest) ([]byte, error) {
		return []byte("trimmed"), nil
	})
	out, err := r2.CallNode(context.Background(), "n2", "", RelayRequest{Topic: " padded.topic "})
	if err != nil || string(out) != "trimmed" {
		t.Fatalf("expected trimmed topic dispatch to succeed, got %q err=%v", out, err)
	}
}


