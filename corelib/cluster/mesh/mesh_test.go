package mesh

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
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
	ss2.MergeRemote(ss1.ExportLocal())
	if owner := ss2.OwnerNode("device_presence", "mach-9"); owner != "n1" {
		t.Fatalf("expected n2 to see mach-9 on n1, got %q", owner)
	}

	// 2. Desktop disconnects from n1; DeleteLocal emits a tombstone that clears n2 immediately
	// without waiting for the 45s TTL.
	ss1.DeleteLocal("device_presence", "mach-9")
	if owner := ss1.OwnerNode("device_presence", "mach-9"); owner != "" {
		t.Fatalf("expected n1 local presence cleared immediately, got %q", owner)
	}
	ss2.MergeRemote(ss1.ExportLocal())
	if owner := ss2.OwnerNode("device_presence", "mach-9"); owner != "" {
		t.Fatalf("expected n2 presence cleared immediately via tombstone, got %q", owner)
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
