package ha

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hubcenter/internal/store"
)

func TestPushOpsToPeerCompressesWithGzip(t *testing.T) {
	senderKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	sender := NewService("hc-1", "hc-1", "http://hc-1", "shared-secret", nil)
	sender.SetNodeKeyMaterial(&NodeKeyMaterial{PrivateKey: senderKey})

	receiver := NewService("hc-2", "hc-2", "http://hc-2", "shared-secret", []StaticPeer{{
		NodeID:       "hc-1",
		NodeName:     "hc-1",
		BaseURL:      "http://hc-1",
		PublicKeyPEM: sender.PublicKeyPEM(),
	}})

	var gotEncoding string
	var gotWireLen int
	var gotOps []*store.HASyncOp
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := receiver.AuthenticatePeerRequest(r); err != nil {
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		gotEncoding = r.Header.Get("Content-Encoding")
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		gotWireLen = len(raw)
		if gotEncoding == "gzip" {
			zr, err := gzip.NewReader(bytes.NewReader(raw))
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			defer zr.Close()
			raw, err = io.ReadAll(zr)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		var body struct {
			Ops []*store.HASyncOp `json:"ops"`
		}
		if err := json.Unmarshal(raw, &body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		gotOps = body.Ops
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set(ProtocolHeader, "3")
		_, _ = w.Write([]byte(`{"applied":1,"protocol":3,"cursor_seq":42}`))
	}))
	defer srv.Close()

	peer := &PeerRuntimeState{NodeID: "hc-2", BaseURL: srv.URL}
	sender.peers["hc-2"] = peer
	sender.client = srv.Client()

	largePayload := `{"title":"` + strings.Repeat("compressible-data-", 400) + `"}`
	ops := []*store.HASyncOp{{
		Seq:           42,
		OpID:          "op-42",
		SourceNodeID:  "hc-1",
		EntityType:    EntityNewsArticle,
		EntityID:      "n-42",
		OpType:        OpUpsert,
		EntityVersion: 1,
		OccurredAt:    time.Now().UTC(),
		PayloadJSON:   largePayload,
		PayloadHash:   sha256Hex([]byte(largePayload)),
	}}
	// Also put an already-acked op in the queue to verify cursor_seq evicts it.
	sender.pushPending["hc-2"] = []*store.HASyncOp{{Seq: 41, OpID: "op-41"}, {Seq: 43, OpID: "op-43"}}

	if !sender.pushOpsToPeer(peer, ops) {
		t.Fatal("pushOpsToPeer() = false, want true")
	}
	if gotEncoding != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", gotEncoding)
	}
	if gotWireLen >= len(largePayload)/2 {
		t.Fatalf("compressed wire len = %d, want much smaller than raw payload %d", gotWireLen, len(largePayload))
	}
	if len(gotOps) != 1 || gotOps[0].OpID != "op-42" {
		t.Fatalf("received ops = %+v, want op-42", gotOps)
	}
	sender.pushMu.Lock()
	remaining := sender.pushPending["hc-2"]
	sender.pushMu.Unlock()
	if len(remaining) != 1 || remaining[0].Seq != 43 {
		t.Fatalf("pending push ops after cursor_seq=42 eviction = %+v, want only seq 43", remaining)
	}
}

func TestMetaFirstPullSkipsKnownOpsAndFetchesOnlyMissing(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	p1 := `{"id":"n-1","title":"` + strings.Repeat("a", 2048) + `"}`
	p2 := `{"id":"n-2","title":"` + strings.Repeat("b", 2048) + `"}`
	p3 := `{"id":"n-3","title":"` + strings.Repeat("c", 2048) + `"}`

	allOps := []*store.HASyncOp{
		{Seq: 1, OpID: "op-1", SourceNodeID: "hc-2", EntityType: EntityNewsArticle, EntityID: "n-1", OpType: OpUpsert, EntityVersion: 1, OccurredAt: now, PayloadJSON: p1, PayloadHash: sha256Hex([]byte(p1))},
		{Seq: 2, OpID: "op-2", SourceNodeID: "hc-1", EntityType: EntityNewsArticle, EntityID: "n-2", OpType: OpUpsert, EntityVersion: 1, OccurredAt: now, PayloadJSON: p2, PayloadHash: sha256Hex([]byte(p2))},
		{Seq: 3, OpID: "op-3", SourceNodeID: "hc-2", EntityType: EntityNewsArticle, EntityID: "n-3", OpType: OpUpsert, EntityVersion: 1, OccurredAt: now, PayloadJSON: p3, PayloadHash: sha256Hex([]byte(p3))},
	}

	var fetchCalls atomic.Int32
	var fetchedSeqs []int64
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set(ProtocolHeader, "3")
		switch r.URL.Path {
		case "/api/internal/ha/ops":
			var after int64
			if raw := r.URL.Query().Get("after_seq"); raw != "" {
				for _, ch := range raw {
					after = after*10 + int64(ch-'0')
				}
			}
			var headers []*store.HASyncOp
			for _, op := range allOps {
				if op.Seq > after {
					h := *op
					h.PayloadJSON = ""
					headers = append(headers, &h)
				}
			}
			_ = json.NewEncoder(w).Encode(&PullOpsResponse{
				NodeID:       "hc-2",
				Ops:          headers,
				NextAfterSeq: 3,
				HasMore:      false,
				MaxSeq:       3,
				MinSeq:       1,
				Protocol:     ProtocolVersion,
				MetaOnly:     true,
			})
		case "/api/internal/ha/ops/fetch":
			fetchCalls.Add(1)
			var req struct {
				Seqs []int64 `json:"seqs"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			mu.Lock()
			fetchedSeqs = append(fetchedSeqs, req.Seqs...)
			mu.Unlock()
			want := map[int64]bool{}
			for _, s := range req.Seqs {
				want[s] = true
			}
			var out []*store.HASyncOp
			for _, op := range allOps {
				if want[op.Seq] {
					cp := *op
					out = append(out, &cp)
				}
			}
			_ = json.NewEncoder(w).Encode(&PullOpsResponse{
				NodeID:   "hc-2",
				Ops:      out,
				MaxSeq:   3,
				MinSeq:   1,
				Protocol: ProtocolVersion,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// hc-1 already applied op-1 (via push) and already owns n-2 v1 (self-originated echo!).
	// Only seq=3 (n-3) should be fetched over the network!
	opsRepo := &fakeHASyncOpRepo{applied: map[string]bool{"op-1": true}}
	verRepo := &fakeHAEntityVersionRepo{items: map[string]*store.HAEntityVersion{
		EntityNewsArticle + ":" + "n-2": {EntityType: EntityNewsArticle, EntityID: "n-2", Version: 1, UpdatedAt: now, UpdatedByNodeID: "hc-1"},
	}}
	cursors := &fakeHAPeerCursorRepo{items: map[string]*store.HAPeerCursor{}}
	peer := &PeerRuntimeState{NodeID: "hc-2", NodeName: "hc-2", BaseURL: srv.URL}
	svc := &Service{
		nodeID:   "hc-1",
		peers:    map[string]*PeerRuntimeState{"hc-2": peer},
		ops:      opsRepo,
		versions: verRepo,
		cursors:  cursors,
	}
	syncer := NewSyncer(svc, time.Second, 200)
	syncer.syncPeer(context.Background(), peer)

	if fetchCalls.Load() != 1 {
		t.Fatalf("fetchCalls = %d, want 1", fetchCalls.Load())
	}
	mu.Lock()
	gotFetched := append([]int64(nil), fetchedSeqs...)
	mu.Unlock()
	if len(gotFetched) != 1 || gotFetched[0] != 3 {
		t.Fatalf("fetched seqs = %v, want [3] (op-1 already applied, op-2 self-echo)", gotFetched)
	}
	cur, _ := cursors.Get(context.Background(), "hc-2")
	if cur == nil || cur.LastPulledSeq != 3 {
		t.Fatalf("cursor = %+v, want LastPulledSeq=3", cur)
	}

	// Second pull when cursor is reset to 0 but all 3 ops are now known locally:
	// MUST perform 0 fetch calls (0 payload bytes transferred!).
	_ = cursors.Upsert(context.Background(), &store.HAPeerCursor{PeerNodeID: "hc-2", LastPulledSeq: 0})
	fetchCalls.Store(0)
	syncer.syncPeer(context.Background(), peer)
	if fetchCalls.Load() != 0 {
		t.Fatalf("second pass fetchCalls = %d, want 0 (all ops already known)", fetchCalls.Load())
	}
	cur, _ = cursors.Get(context.Background(), "hc-2")
	if cur == nil || cur.LastPulledSeq != 3 {
		t.Fatalf("cursor after zero-fetch pass = %+v, want LastPulledSeq=3", cur)
	}
}

func TestMetaFirstPullHandlesMidFlightLWWPruneCleanly(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	p1 := `{"id":"n-1","title":"old"}`
	p2 := `{"id":"n-1","title":"new"}`
	op1 := &store.HASyncOp{Seq: 10, OpID: "op-10", SourceNodeID: "hc-2", EntityType: EntityNewsArticle, EntityID: "n-1", OpType: OpUpsert, EntityVersion: 1, OccurredAt: now, PayloadJSON: p1, PayloadHash: sha256Hex([]byte(p1))}
	op2 := &store.HASyncOp{Seq: 12, OpID: "op-12", SourceNodeID: "hc-2", EntityType: EntityNewsArticle, EntityID: "n-1", OpType: OpUpsert, EntityVersion: 2, OccurredAt: now.Add(time.Second), PayloadJSON: p2, PayloadHash: sha256Hex([]byte(p2))}

	var pullCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/internal/ha/ops":
			call := pullCalls.Add(1)
			if call == 1 {
				// First meta scan sees seq 10 before LWW pruning deletes it.
				h := *op1
				h.PayloadJSON = ""
				_ = json.NewEncoder(w).Encode(&PullOpsResponse{
					NodeID: "hc-2", Ops: []*store.HASyncOp{&h}, NextAfterSeq: 10, MaxSeq: 10, MinSeq: 5, Protocol: ProtocolVersion, MetaOnly: true,
				})
				return
			}
			// Second meta scan after mid-flight prune sees only superseding seq 12.
			h := *op2
			h.PayloadJSON = ""
			_ = json.NewEncoder(w).Encode(&PullOpsResponse{
				NodeID: "hc-2", Ops: []*store.HASyncOp{&h}, NextAfterSeq: 12, MaxSeq: 12, MinSeq: 5, Protocol: ProtocolVersion, MetaOnly: true,
			})
		case "/api/internal/ha/ops/fetch":
			var req struct {
				Seqs []int64 `json:"seqs"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			var out []*store.HASyncOp
			for _, seq := range req.Seqs {
				if seq == 12 {
					cp := *op2
					out = append(out, &cp)
				}
			}
			// Note MinSeq=5 <= 10 (an older unrelated entity pins MinSeq).
			_ = json.NewEncoder(w).Encode(&PullOpsResponse{
				NodeID: "hc-2", Ops: out, MaxSeq: 12, MinSeq: 5, Protocol: ProtocolVersion,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cursors := &fakeHAPeerCursorRepo{items: map[string]*store.HAPeerCursor{
		"hc-2": {PeerNodeID: "hc-2", LastPulledSeq: 9},
	}}
	peer := &PeerRuntimeState{NodeID: "hc-2", BaseURL: srv.URL}
	svc := &Service{
		nodeID:   "hc-1",
		peers:    map[string]*PeerRuntimeState{"hc-2": peer},
		ops:      &fakeHASyncOpRepo{applied: map[string]bool{}},
		versions: &fakeHAEntityVersionRepo{items: map[string]*store.HAEntityVersion{}},
		cursors:  cursors,
	}
	syncer := NewSyncer(svc, time.Second, 200)
	syncer.syncPeer(context.Background(), peer)

	if pullCalls.Load() != 2 {
		t.Fatalf("pullCalls = %d, want 2 (initial scan + clean re-scan)", pullCalls.Load())
	}
	if peer.LastError != "" {
		t.Fatalf("peer.LastError = %q, want empty after clean mid-flight prune recovery", peer.LastError)
	}
	cur, _ := cursors.Get(context.Background(), "hc-2")
	if cur == nil || cur.LastPulledSeq != 12 {
		t.Fatalf("cursor = %+v, want LastPulledSeq=12", cur)
	}
}

func TestAdvancePeerCursorOnContiguousPushAndMonotonicGuard(t *testing.T) {
	cursors := &fakeHAPeerCursorRepo{items: map[string]*store.HAPeerCursor{
		"hc-1": {PeerNodeID: "hc-1", LastPulledSeq: 10},
	}}
	svc := NewService("hc-2", "hc-2", "", "secret", []StaticPeer{{NodeID: "hc-1", BaseURL: "http://hc-1"}})
	svc.cursors = cursors
	svc.peers["hc-1"].Backlog = 5

	var gapWakes atomic.Int32
	svc.SetPeerRecoveredHook(func(nodeID string) {
		if nodeID == "hc-1" {
			gapWakes.Add(1)
		}
	})

	// Contiguous run 11, 12 from hc-1 advances cursor to 12 without zeroing positive backlog
	// and without unnecessarily waking idle pull backoff.
	got := svc.AdvancePeerCursorOnContiguousPush(context.Background(), "hc-1", []*store.HASyncOp{
		{Seq: 11, SourceNodeID: "hc-1"},
		{Seq: 12, SourceNodeID: "hc-1"},
	})
	if got != 12 {
		t.Fatalf("contiguous push cursor = %d, want 12", got)
	}
	if gapWakes.Load() != 0 {
		t.Fatalf("contiguous push triggered %d idle wakes, want 0", gapWakes.Load())
	}
	cur, _ := cursors.Get(context.Background(), "hc-1")
	if cur == nil || cur.LastPulledSeq != 12 {
		t.Fatalf("stored cursor = %+v, want 12", cur)
	}
	if svc.peers["hc-1"].Backlog != 5 {
		t.Fatalf("peer backlog = %d, want preserved 5", svc.peers["hc-1"].Backlog)
	}

	// Monotonic cursor advance must not roll back when a stale pull finishes at seq 11.
	effective, err := svc.advancePeerCursorMonotonic(context.Background(), "hc-1", 11, time.Now().UTC())
	if err != nil || effective != 12 {
		t.Fatalf("advancePeerCursorMonotonic(11) = (%d, %v), want (12, nil)", effective, err)
	}
	cur, _ = cursors.Get(context.Background(), "hc-1")
	if cur == nil || cur.LastPulledSeq != 12 {
		t.Fatalf("cursor regressed to %+v, want 12", cur)
	}

	// Nil op element must not panic.
	if got := svc.AdvancePeerCursorOnContiguousPush(context.Background(), "hc-1", []*store.HASyncOp{nil}); got != 0 {
		t.Fatalf("nil op push cursor = %d, want 0", got)
	}

	// Non-contiguous run (gap at 13) must NOT advance cursor past 12, and MUST
	// wake Syncer idle backoff so the gap heals on the next pull tick.
	got = svc.AdvancePeerCursorOnContiguousPush(context.Background(), "hc-1", []*store.HASyncOp{
		{Seq: 14, SourceNodeID: "hc-1"},
	})
	if got != 0 {
		t.Fatalf("non-contiguous push cursor = %d, want 0", got)
	}
	if gapWakes.Load() != 1 {
		t.Fatalf("gap push triggered %d idle wakes, want 1", gapWakes.Load())
	}
	cur, _ = cursors.Get(context.Background(), "hc-1")
	if cur == nil || cur.LastPulledSeq != 12 {
		t.Fatalf("stored cursor after gap = %+v, want still 12", cur)
	}

	// Evicting acked ops must clear trailing pointers in the slice backing array.
	backing := []*store.HASyncOp{{Seq: 1, OpID: "a"}, {Seq: 2, OpID: "b"}, {Seq: 3, OpID: "c"}}
	svc.pushPending["hc-1"] = backing
	svc.evictAckedPendingPushOps("hc-1", 2)
	if backing[1] != nil || backing[2] != nil {
		t.Fatalf("evicted backing slots were not cleared: %+v", backing)
	}
}

func TestFetchOpsBySeqsGzipRequestAndDecompressedLimit(t *testing.T) {
	senderKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	sender := NewService("hc-1", "hc-1", "http://hc-1", "shared-secret", nil)
	sender.SetNodeKeyMaterial(&NodeKeyMaterial{PrivateKey: senderKey})
	receiver := NewService("hc-2", "hc-2", "http://hc-2", "shared-secret", []StaticPeer{{
		NodeID:       "hc-1",
		PublicKeyPEM: sender.PublicKeyPEM(),
	}})

	var gotReqEncoding string
	var gotSeqCount int
	var sendHugeGzip atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := receiver.AuthenticatePeerRequest(r); err != nil {
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		gotReqEncoding = r.Header.Get("Content-Encoding")
		var reader io.Reader = r.Body
		if gotReqEncoding == "gzip" {
			zr, err := gzip.NewReader(r.Body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			defer zr.Close()
			reader = zr
		}
		var req struct {
			Seqs []int64 `json:"seqs"`
		}
		if err := json.NewDecoder(reader).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		gotSeqCount = len(req.Seqs)
		w.Header().Set("Content-Type", "application/json")
		if sendHugeGzip.Load() {
			w.Header().Set("Content-Encoding", "gzip")
			zw := gzip.NewWriter(w)
			_, _ = zw.Write([]byte(`{"node_id":"hc-2","ops":[{"payload_json":"` + strings.Repeat("z", 8192) + `"}]}`))
			_ = zw.Close()
			return
		}
		_ = json.NewEncoder(w).Encode(&PullOpsResponse{NodeID: "hc-2", Ops: []*store.HASyncOp{}, MaxSeq: 400, MinSeq: 1, Protocol: ProtocolVersion})
	}))
	defer srv.Close()

	peer := &PeerRuntimeState{NodeID: "hc-2", BaseURL: srv.URL}
	syncer := NewSyncer(sender, time.Second, 200)
	syncer.client = srv.Client()

	seqs := make([]int64, 300)
	for i := range seqs {
		seqs[i] = int64(100000 + i)
	}
	if _, err := syncer.fetchOpsBySeqsOnce(context.Background(), peer, seqs); err != nil {
		t.Fatalf("fetchOpsBySeqsOnce() error = %v", err)
	}
	if gotReqEncoding != "gzip" || gotSeqCount != 300 {
		t.Fatalf("fetch request encoding=%q seqCount=%d, want gzip and 300", gotReqEncoding, gotSeqCount)
	}

	// Verify gzip-bomb / decompressed size guard triggers errPullResponseBodyTooLarge.
	sendHugeGzip.Store(true)
	syncer.bodyLimit = 2048
	_, err = syncer.fetchOpsBySeqsOnce(context.Background(), peer, []int64{1})
	if err == nil || !strings.Contains(err.Error(), errPullResponseBodyTooLarge.Error()) {
		t.Fatalf("expected errPullResponseBodyTooLarge for oversized decompressed gzip response, got %v", err)
	}
}

func TestPushFailureBackoffDoublesAndWakesImmediatelyOnRecovery(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	svc := NewService("hc-1", "hc-1", "", "secret", []StaticPeer{{NodeID: "hc-2", BaseURL: "http://hc-2"}})
	svc.nowFn = func() time.Time { return now }

	d1 := svc.recordPeerPushFailure("hc-2")
	d2 := svc.recordPeerPushFailure("hc-2")
	d3 := svc.recordPeerPushFailure("hc-2")
	if d1 != 5*time.Second || d2 != 10*time.Second || d3 != 20*time.Second {
		t.Fatalf("backoff delays = %v, %v, %v; want 5s, 10s, 20s", d1, d2, d3)
	}
	for i := 0; i < 6; i++ {
		d3 = svc.recordPeerPushFailure("hc-2")
	}
	if d3 != haPushBackoffMax {
		t.Fatalf("capped backoff = %v, want %v", d3, haPushBackoffMax)
	}

	// Enqueue an op while in 60s backoff, then recover the peer: the sleeping
	// push worker must wake up immediately instead of waiting 60s.
	pushed := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case pushed <- struct{}{}:
		default:
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"applied":1,"protocol":3}`))
	}))
	defer srv.Close()

	peer := &PeerRuntimeState{NodeID: "hc-2", BaseURL: srv.URL}
	svc.peers["hc-2"] = peer
	svc.client = srv.Client()
	svc.pushDebounce = 0

	svc.enqueuePushOp(peer, &store.HASyncOp{Seq: 1, OpID: "op-wake", EntityType: EntityNewsArticle, EntityID: "n-1", PayloadJSON: `{}`})
	// Give the goroutine a moment to enter the 60s backoff select, then wake it.
	time.Sleep(20 * time.Millisecond)
	svc.resetPeerPushBackoff("hc-2")

	select {
	case <-pushed:
	case <-time.After(2 * time.Second):
		t.Fatal("push worker did not wake up immediately after resetPeerPushBackoff")
	}

	if d := svc.recordPeerPushFailure("hc-2"); d != 5*time.Second {
		t.Fatalf("backoff after reset = %v, want 5s", d)
	}
}

func TestTakePeerPushBatchBySizeCapsOpCount(t *testing.T) {
	svc := NewService("hc-1", "hc-1", "", "secret", []StaticPeer{{NodeID: "hc-2", BaseURL: "http://hc-2"}})
	ops := make([]*store.HASyncOp, 2500)
	for i := range ops {
		ops[i] = &store.HASyncOp{
			Seq:         int64(i + 1),
			OpID:        "op",
			EntityType:  EntityNewsArticle,
			EntityID:    "n",
			PayloadJSON: `{}`,
		}
	}
	svc.pushPending["hc-2"] = ops

	first, ok := svc.takePeerPushBatchBySize("hc-2", haMaxPushBodyBudget)
	if !ok || len(first) != maxPushBatchOps {
		t.Fatalf("first batch ok=%v len=%d, want true and %d", ok, len(first), maxPushBatchOps)
	}
	second, ok := svc.takePeerPushBatchBySize("hc-2", haMaxPushBodyBudget)
	if !ok || len(second) != 500 {
		t.Fatalf("second batch ok=%v len=%d, want true and 500", ok, len(second))
	}
	if third, ok := svc.takePeerPushBatchBySize("hc-2", haMaxPushBodyBudget); ok || len(third) != 0 {
		t.Fatalf("third batch ok=%v len=%d, want false and 0", ok, len(third))
	}
}

func TestEnqueuePushOpPreservesSeqOrderAndAppendOnlyEntities(t *testing.T) {
	svc := NewService("hc-1", "hc-1", "", "secret", []StaticPeer{{NodeID: "hc-2", BaseURL: "http://hc-2"}})
	peer := svc.listPeerStates()[0]
	now := time.Now().UTC()
	svc.pushMu.Lock()
	svc.pushRunning["hc-2"] = true
	svc.pushMu.Unlock()

	// LWW replacement must move the newer op to the tail so Seq stays ascending.
	svc.enqueuePushOp(peer, &store.HASyncOp{Seq: 1, OpID: "a-1", EntityType: EntityNewsArticle, EntityID: "a", EntityVersion: 1, OccurredAt: now})
	svc.enqueuePushOp(peer, &store.HASyncOp{Seq: 2, OpID: "b-1", EntityType: EntityNewsArticle, EntityID: "b", EntityVersion: 1, OccurredAt: now})
	svc.enqueuePushOp(peer, &store.HASyncOp{Seq: 3, OpID: "a-2", EntityType: EntityNewsArticle, EntityID: "a", EntityVersion: 2, OccurredAt: now.Add(time.Second)})

	// Append-only ops must never be coalesced/replaced even with matching EntityID.
	svc.enqueuePushOp(peer, &store.HASyncOp{Seq: 4, OpID: "u-1", EntityType: EntityLLMUsageBatch, EntityID: "batch", EntityVersion: 1, OccurredAt: now})
	svc.enqueuePushOp(peer, &store.HASyncOp{Seq: 5, OpID: "u-2", EntityType: EntityLLMUsageBatch, EntityID: "batch", EntityVersion: 2, OccurredAt: now.Add(time.Second)})

	svc.pushMu.Lock()
	pending := append([]*store.HASyncOp(nil), svc.pushPending["hc-2"]...)
	svc.pushMu.Unlock()

	if len(pending) != 4 {
		t.Fatalf("pending len = %d, want 4", len(pending))
	}
	wantSeqs := []int64{2, 3, 4, 5}
	for i, want := range wantSeqs {
		if pending[i].Seq != want {
			t.Fatalf("pending[%d].Seq = %d, want %d (full=%+v)", i, pending[i].Seq, want, pending)
		}
	}
}
