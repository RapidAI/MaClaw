package wire

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

func TestHLCMonotonicityAndTotalOrder(t *testing.T) {
	clk := NewFakeClock(1_700_000_000_000)
	a := NewHLCClock("node-a", clk, 0, 0)
	b := NewHLCClock("node-b", clk, 0, 0)

	h1 := a.Next()
	h2 := a.Next()
	if h1.Compare(h2) >= 0 {
		t.Fatalf("expected h1 < h2, got %s vs %s", h1, h2)
	}
	if h1.WallMs != h2.WallMs || h2.Logical != h1.Logical+1 {
		t.Fatalf("expected same wall ms and logical+1: %s vs %s", h1, h2)
	}

	// Simulate NTP backward jump on wall clock: HLC must stay strictly monotonic.
	clk.SetWallShift(-5 * time.Second)
	h3 := a.Next()
	if h2.Compare(h3) >= 0 {
		t.Fatalf("HLC regressed on backward NTP jump: %s vs %s", h2, h3)
	}

	// Observe remote ahead within allowed drift.
	remoteAhead := HLC{WallMs: h3.WallMs + 10_000, Logical: 7, NodeID: "node-b"}
	obs, err := a.Observe(remoteAhead)
	if err != nil {
		t.Fatalf("observe within drift failed: %v", err)
	}
	if remoteAhead.Compare(obs) >= 0 {
		t.Fatalf("expected observed > remote: remote=%s obs=%s", remoteAhead, obs)
	}

	// Observe remote beyond max drift must be rejected.
	remoteTooFar := HLC{WallMs: clk.NowMilli() + DefaultMaxHLCDriftMs + 5000, Logical: 0, NodeID: "node-b"}
	if _, err := b.Observe(remoteTooFar); err == nil {
		t.Fatalf("expected drift error for runaway remote clock")
	}

	// Deterministic tie-break by NodeID.
	tA := HLC{WallMs: 100, Logical: 1, NodeID: "node-a"}
	tB := HLC{WallMs: 100, Logical: 1, NodeID: "node-b"}
	if tA.Compare(tB) >= 0 || tB.Compare(tA) <= 0 {
		t.Fatalf("expected node-a < node-b tie-break")
	}
}

func TestSyncKeyCodecRoundTripAndCollisionResistance(t *testing.T) {
	// Strings containing commas, quotes, colons, spaces must never collide across tuple boundaries.
	k1, err := EncodeSyncKey("a,b", "c")
	if err != nil {
		t.Fatalf("encode k1: %v", err)
	}
	k2, err := EncodeSyncKey("a", "b,c")
	if err != nil {
		t.Fatalf("encode k2: %v", err)
	}
	if k1 == k2 {
		t.Fatalf("composite key collision: %q == %q", k1, k2)
	}

	// Complex mixed tuple: string with quotes/commas, int64, float64, blob, nil.
	rawBlob := []byte{0x00, 0xde, 0xad, 0xbe, 0xef}
	enc, err := EncodeSyncKey("it's,a'test", int64(-42), 3.5, rawBlob, nil)
	if err != nil {
		t.Fatalf("encode mixed: %v", err)
	}
	dec, err := DecodeSyncKey(enc)
	if err != nil {
		t.Fatalf("decode mixed: %v", err)
	}
	if len(dec) != 5 {
		t.Fatalf("expected 5 values, got %d", len(dec))
	}
	if dec[0] != "it's,a'test" || dec[1] != int64(-42) || dec[2] != 3.5 || !bytes.Equal(dec[3].([]byte), rawBlob) || dec[4] != nil {
		t.Fatalf("decoded mismatch: %#v", dec)
	}

	expr := SQLQuoteKeyExpr("NEW", []string{"tenant_id", "order_no"})
	want := `quote(NEW."tenant_id") || ',' || quote(NEW."order_no")`
	if expr != want {
		t.Fatalf("SQLQuoteKeyExpr = %q, want %q", expr, want)
	}

	// time.Time values scanned from modernc.org/sqlite DATETIME/TIMESTAMP columns must convert cleanly.
	ts := time.Date(2026, 12, 28, 15, 4, 5, 123456789, time.FixedZone("UTC+8", 8*3600))
	wantTS := ts.UTC().Format(time.RFC3339Nano)
	cv, err := ColumnValueFromAny("created_at", ts)
	if err != nil {
		t.Fatalf("ColumnValueFromAny(time.Time): %v", err)
	}
	if cv.Tag != TagText || cv.Text != wantTS {
		t.Fatalf("ColumnValueFromAny(time.Time) = %+v, want TagText %q", cv, wantTS)
	}
	tsKey, err := EncodeSyncKey("u-1", ts)
	if err != nil {
		t.Fatalf("EncodeSyncKey(time.Time): %v", err)
	}
	decTS, err := DecodeSyncKey(tsKey)
	if err != nil || len(decTS) != 2 || decTS[0] != "u-1" || decTS[1] != wantTS {
		t.Fatalf("DecodeSyncKey(time.Time) = %#v err=%v, want [u-1 %s]", decTS, err, wantTS)
	}
}

func TestRowFrameBatchEncodeDecodeZstdAndBlobRef(t *testing.T) {
	blobHash := sha256.Sum256([]byte("large-column-payload"))
	var opUID [16]byte
	copy(opUID[:], []byte("0123456789abcdef"))

	batch := &BatchWireFrame{
		SourceNodeID:    "hub-s0-n1",
		DBIncarnationID: 987654321,
		MaxSeq:          500,
		MinSeq:          100,
		HasMore:         true,
		Frames: []RowFrame{
			{
				DBID:      "main",
				Plane:     "shard",
				ShardID:   "shard-0",
				Table:     "users",
				SyncKey:   "'u-1'",
				Op:        OpUpsert,
				OpUID:     opUID,
				TxGroupID: 42,
				HLC:       HLC{WallMs: 1_700_000_001_000, Logical: 3, NodeID: "hub-s0-n1"},
				LocalSeq:  101,
				Columns: []ColumnValue{
					{Name: "id", Tag: TagText, Text: "u-1"},
					{Name: "age", Tag: TagInt64, Int64: 30},
					{Name: "score", Tag: TagFloat64, Float64: 99.25},
					{Name: "avatar", Tag: TagBlob, Blob: []byte{1, 2, 3, 4}},
					{Name: "deleted_at", Tag: TagNull},
					{Name: "large_doc", Tag: TagBlobRef, BlobRefOrig: TagText, Blob: blobHash[:]},
				},
			},
		},
	}

	// Add repetitive frames to ensure zstd compression activates and shrinks payload.
	for i := 0; i < 20; i++ {
		cp := batch.Frames[0]
		cp.LocalSeq = int64(102 + i)
		batch.Frames = append(batch.Frames, cp)
	}

	rawUncompressed, err := EncodeBatch(batch, false)
	if err != nil {
		t.Fatalf("encode uncompressed: %v", err)
	}
	rawCompressed, err := EncodeBatch(batch, true)
	if err != nil {
		t.Fatalf("encode compressed: %v", err)
	}
	if len(rawCompressed) >= len(rawUncompressed) {
		t.Fatalf("expected zstd compression to shrink batch: compressed=%d raw=%d", len(rawCompressed), len(rawUncompressed))
	}

	got, err := DecodeBatch(rawCompressed)
	if err != nil {
		t.Fatalf("decode compressed: %v", err)
	}
	if got.SourceNodeID != batch.SourceNodeID || got.DBIncarnationID != batch.DBIncarnationID || len(got.Frames) != len(batch.Frames) {
		t.Fatalf("batch metadata mismatch: %+v", got)
	}
	f0 := got.Frames[0]
	if f0.Table != "users" || f0.TxGroupID != 42 || f0.OpUID != opUID || len(f0.Columns) != 6 {
		t.Fatalf("frame[0] mismatch: %+v", f0)
	}
	if f0.Columns[5].Tag != TagBlobRef || f0.Columns[5].BlobRefOrig != TagText || !bytes.Equal(f0.Columns[5].Blob, blobHash[:]) {
		t.Fatalf("blob ref mismatch: %+v", f0.Columns[5])
	}
	if f0.RowHash() != batch.Frames[0].RowHash() {
		t.Fatalf("row hash mismatch after round-trip")
	}
}

func TestSignerV2VerifyReplayAndSecretRotation(t *testing.T) {
	clk := NewFakeClock(1_700_000_000_000)
	tmp := t.TempDir()
	keyPath := filepath.Join(tmp, "node1.pem")
	km1, err := EnsureNodeKeyPair(keyPath)
	if err != nil {
		t.Fatalf("ensure key pair: %v", err)
	}
	// Reloading from disk must return identical public key.
	km1Reloaded, err := EnsureNodeKeyPair(keyPath)
	if err != nil {
		t.Fatalf("reload key pair: %v", err)
	}
	if !bytes.Equal(km1.PublicKeyDER, km1Reloaded.PublicKeyDER) {
		t.Fatalf("reloaded key does not match persisted key")
	}

	km2, err := GenerateEphemeralKeyPair()
	if err != nil {
		t.Fatalf("gen km2: %v", err)
	}

	sender := NewSigner("cluster-1", "node-1", "secret-new", km1, clk)
	receiver := NewSigner("cluster-1", "node-2", "secret-new", km2, clk)
	receiver.SetPeerPublicKey("node-1", km1.PublicKey)

	body := []byte("binary-payload")
	req, _ := http.NewRequest(http.MethodPost, "https://hub2.example.com/api/internal/cluster/cdc/push", bytes.NewReader(body))
	if err := sender.SignRequest(req, body); err != nil {
		t.Fatalf("sign: %v", err)
	}
	peerID, err := receiver.VerifyRequest(req, body, false)
	if err != nil || peerID != "node-1" {
		t.Fatalf("verify failed: peer=%q err=%v", peerID, err)
	}

	// Replaying the exact same request must be rejected by NonceCache.
	if _, err := receiver.VerifyRequest(req, body, false); err == nil {
		t.Fatalf("expected replay rejection")
	}

	// Tampered body must be rejected.
	req2, _ := http.NewRequest(http.MethodPost, "https://hub2.example.com/api/internal/cluster/cdc/push", bytes.NewReader(body))
	_ = sender.SignRequest(req2, body)
	if _, err := receiver.VerifyRequest(req2, []byte("tampered"), false); err == nil {
		t.Fatalf("expected tampered body rejection")
	}

	// Dual-secret rotation: sender still uses old secret, receiver rotated to new with PrevClusterSecret=old.
	oldSender := NewSigner("cluster-1", "node-1", "secret-old", km1, clk)
	receiver.ClusterSecret = "secret-v2"
	receiver.PrevClusterSecret = "secret-old"
	req3, _ := http.NewRequest(http.MethodPost, "https://hub2.example.com/api/internal/cluster/cdc/push", bytes.NewReader(body))
	_ = oldSender.SignRequest(req3, body)
	if _, err := receiver.VerifyRequest(req3, body, false); err != nil {
		t.Fatalf("expected dual-secret rotation to accept prev secret: %v", err)
	}

	// Expired timestamp outside replay window must be rejected.
	req4, _ := http.NewRequest(http.MethodPost, "https://hub2.example.com/api/internal/cluster/cdc/push", bytes.NewReader(body))
	_ = sender.SignRequest(req4, body)
	clk.Advance(90 * time.Second)
	if _, err := receiver.VerifyRequest(req4, body, false); err == nil {
		t.Fatalf("expected expired timestamp rejection")
	}
}

func TestCircuitBreakerTransitions(t *testing.T) {
	clk := NewFakeClock(1_700_000_000_000)
	cb := NewCircuitBreaker(clk, CircuitBreakerConfig{FailureThreshold: 3, OpenDuration: 10 * time.Second})

	for i := 0; i < 3; i++ {
		if !cb.Allow() {
			t.Fatalf("expected closed breaker to allow attempt %d", i)
		}
		cb.RecordFailure()
	}
	if cb.State() != CircuitOpen {
		t.Fatalf("expected open after 3 failures, got %s", cb.State())
	}
	if cb.Allow() {
		t.Fatalf("open breaker must reject calls")
	}

	clk.Advance(10 * time.Second)
	if cb.State() != CircuitHalfOpen {
		t.Fatalf("expected half-open after open duration, got %s", cb.State())
	}
	if !cb.Allow() {
		t.Fatalf("half-open breaker must allow 1 probe")
	}
	if cb.Allow() {
		t.Fatalf("half-open breaker must reject concurrent second probe")
	}
	cb.RecordSuccess()
	if cb.State() != CircuitClosed {
		t.Fatalf("expected closed after half-open success, got %s", cb.State())
	}
}

func TestDecodeBatchRejectsOversizedCountsWithoutOOM(t *testing.T) {
	// Crafted 9-byte batch claiming dictCount = 1,000,000 (varint 0xc0, 0x84, 0x3d).
	hugeDict := []byte{wireMagic0, wireMagic1, WireProtocolVersion, 0, 0xc0, 0x84, 0x3d, 0, 0}
	if _, err := DecodeBatch(hugeDict); err == nil {
		t.Fatalf("expected DecodeBatch to reject dictCount exceeding remaining bytes")
	}

	// Crafted batch with dictCount=1 and a string claiming length = 50 MiB in a 10-byte buffer.
	var buf bytes.Buffer
	buf.Write([]byte{wireMagic0, wireMagic1, WireProtocolVersion, 0})
	writeUvarint(&buf, 1)
	writeUvarint(&buf, 50<<20)
	buf.WriteString("short")
	if _, err := DecodeBatch(buf.Bytes()); err == nil {
		t.Fatalf("expected DecodeBatch to reject string length exceeding remaining bytes")
	}
}

func TestHTTPTransportCanceledContextDoesNotTripBreaker(t *testing.T) {
	clk := NewFakeClock(1_700_000_000_000)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()

	tr := NewHTTPTransport(nil, srv.Client(), clk)
	// Five caller-canceled requests (e.g. quorum short-circuit) MUST NOT trip the circuit breaker.
	for i := 0; i < 5; i++ {
		cctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := tr.Do(cctx, "peer-healthy", srv.URL, http.MethodGet, "/ping", nil, ""); err == nil {
			t.Fatalf("expected canceled error on attempt %d", i)
		}
	}
	if st := tr.CircuitState("peer-healthy"); st != CircuitClosed {
		t.Fatalf("caller context.Canceled must not trip breaker; got state %s", st)
	}

	// Verify a canceled HalfOpen probe releases its probe slot instead of wedging HalfOpen.
	cb := NewCircuitBreaker(clk, CircuitBreakerConfig{FailureThreshold: 1, OpenDuration: 5 * time.Second})
	cb.RecordFailure()
	clk.Advance(5 * time.Second)
	if !cb.Allow() {
		t.Fatalf("expected half-open probe allowed")
	}
	cb.CancelProbe()
	if !cb.Allow() {
		t.Fatalf("expected second half-open probe allowed after CancelProbe")
	}
}

func TestHLCOverflowAndRowFrameValidation(t *testing.T) {
	clk := NewFakeClock(1_700_000_000_000)

	// 1. HLCClock.Next() at math.MaxInt32 must advance WallMs instead of wrapping negative.
	c := NewHLCClock("n1", clk, 1_700_000_000_000, math.MaxInt32)
	next := c.Next()
	if next.WallMs != 1_700_000_000_001 || next.Logical != 0 {
		t.Fatalf("expected Next() overflow carry to wall+1, logical=0; got %s", next)
	}

	// 2. HLCClock.Observe() must reject negative timestamps and safely carry math.MaxInt32.
	if _, err := c.Observe(HLC{WallMs: -1, Logical: 0, NodeID: "bad"}); err == nil {
		t.Fatalf("expected Observe to reject negative WallMs")
	}
	if _, err := c.Observe(HLC{WallMs: 1_700_000_000_000, Logical: -5, NodeID: "bad"}); err == nil {
		t.Fatalf("expected Observe to reject negative Logical")
	}
	obs, err := c.Observe(HLC{WallMs: 1_700_000_000_500, Logical: math.MaxInt32, NodeID: "n2"})
	if err != nil {
		t.Fatalf("Observe MaxInt32 within drift failed: %v", err)
	}
	if obs.WallMs != 1_700_000_000_501 || obs.Logical != 0 {
		t.Fatalf("expected Observe carry to 501.0, got %s", obs)
	}

	// 3. EncodeBatch rejects invalid TagBlobRef orig tag.
	var hash [32]byte
	if _, err := EncodeBatch(&BatchWireFrame{
		SourceNodeID: "n1",
		Frames: []RowFrame{{
			DBID: "main", Plane: "global", ShardID: "shard-0", Table: "t", SyncKey: "'k'", Op: OpUpsert,
			Columns: []ColumnValue{{Name: "c", Tag: TagBlobRef, BlobRefOrig: TagInt64, Blob: hash[:]}},
		}},
	}, false); err == nil {
		t.Fatalf("expected EncodeBatch to reject TagBlobRef with BlobRefOrig=TagInt64")
	}

	// 4. DecodeBatch rejects unknown header flags, invalid OpKind, and negative HLC.Logical.
	validRaw, err := EncodeBatch(&BatchWireFrame{
		SourceNodeID: "n1",
		Frames: []RowFrame{{
			DBID: "main", Plane: "global", ShardID: "shard-0", Table: "t", SyncKey: "'k'", Op: OpUpsert,
			HLC: HLC{WallMs: 100, Logical: 1, NodeID: "n1"},
		}},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	badFlags := append([]byte(nil), validRaw...)
	badFlags[3] = 0x80
	if _, err := DecodeBatch(badFlags); err == nil {
		t.Fatalf("expected DecodeBatch to reject unknown flag bits")
	}
	if _, err := EncodeFrame(nil); err == nil {
		t.Fatalf("expected EncodeFrame(nil) to return error")
	}
	if _, err := DecodeBatch(append(append([]byte(nil), validRaw...), 0xde, 0xad)); err == nil {
		t.Fatalf("expected DecodeBatch to reject trailing garbage bytes")
	}

	badOpRaw, err := EncodeBatch(&BatchWireFrame{
		SourceNodeID: "n1",
		Frames: []RowFrame{{
			DBID: "main", Plane: "global", ShardID: "shard-0", Table: "t", SyncKey: "'k'", Op: OpKind(99),
			HLC: HLC{WallMs: 100, Logical: 1, NodeID: "n1"},
		}},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeBatch(badOpRaw); err == nil {
		t.Fatalf("expected DecodeBatch to reject invalid OpKind=99")
	}

	badLogicRaw, err := EncodeBatch(&BatchWireFrame{
		SourceNodeID: "n1",
		Frames: []RowFrame{{
			DBID: "main", Plane: "global", ShardID: "shard-0", Table: "t", SyncKey: "'k'", Op: OpUpsert,
			HLC: HLC{WallMs: 100, Logical: -3, NodeID: "n1"},
		}},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeBatch(badLogicRaw); err == nil {
		t.Fatalf("expected DecodeBatch to reject negative HLC.Logical")
	}

	// 5. SyncKey codec rejects NaN / Inf floats in both Encode and Decode.
	for _, badFloat := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		if _, err := EncodeSyncKey(badFloat); err == nil {
			t.Fatalf("expected EncodeSyncKey to reject non-finite float %v", badFloat)
		}
	}
	for _, badTok := range []string{"NaN", "Inf", "+Inf", "-Inf"} {
		if _, err := DecodeSyncKey(badTok); err == nil {
			t.Fatalf("expected DecodeSyncKey to reject non-finite float token %q", badTok)
		}
	}
}

func TestJoinKeyReenrollmentProofOfPossessionAndCircuitStateReadOnly(t *testing.T) {
	clk := NewFakeClock(1_700_000_000_000)
	kmOld, err := GenerateEphemeralKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	kmNew, err := GenerateEphemeralKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	kmRecv, err := GenerateEphemeralKeyPair()
	if err != nil {
		t.Fatal(err)
	}

	// Receiver already remembers node-1's OLD Ed25519 key.
	receiver := NewSigner("cluster-1", "node-seed", "shared-secret-1", kmRecv, clk)
	receiver.SetPeerPublicKey("node-1", kmOld.PublicKey)

	// Rebuilt node-1 re-enrolls with a fresh Ed25519 keypair and valid ClusterSecret.
	rebuiltSender := NewSigner("cluster-1", "node-1", "shared-secret-1", kmNew, clk)
	body := []byte(`{"cluster_id":"cluster-1","node_id":"node-1"}`)
	req, _ := http.NewRequest(http.MethodPost, "https://seed.example.com/api/internal/cluster/membership/join", bytes.NewReader(body))
	if err := rebuiltSender.SignRequest(req, body); err != nil {
		t.Fatal(err)
	}

	// Normal strict VerifyRequest still rejects mismatched Ed25519 key.
	if _, err := receiver.VerifyRequest(req, body, false); err == nil {
		t.Fatalf("strict VerifyRequest must still reject rotated key prior to re-enrollment")
	}

	// VerifyJoinRequest accepts valid ClusterSecret HMAC so rebuilt node can re-enroll.
	peerID, err := receiver.VerifyJoinRequest(req, body)
	if err != nil || peerID != "node-1" {
		t.Fatalf("VerifyJoinRequest failed for rebuilt node: peer=%q err=%v", peerID, err)
	}

	// Proof-of-possession must succeed for kmNew.PublicKey and fail for kmOld.PublicKey.
	if err := receiver.VerifyKeyProofOfPossession(req, body, kmNew.PublicKey); err != nil {
		t.Fatalf("expected proof-of-possession to succeed for new key: %v", err)
	}
	if err := receiver.VerifyKeyProofOfPossession(req, body, kmOld.PublicKey); err == nil {
		t.Fatalf("expected proof-of-possession to reject mismatched public key")
	}

	// HTTPTransport.CircuitState must NOT allocate/insert breakers for unobserved peers.
	tr := NewHTTPTransport(receiver, nil, clk)
	if st := tr.CircuitState("never-contacted-peer"); st != CircuitClosed {
		t.Fatalf("expected CircuitClosed for unobserved peer, got %v", st)
	}
	tr.mu.Lock()
	nBreakers := len(tr.breakers)
	tr.mu.Unlock()
	if nBreakers != 0 {
		t.Fatalf("expected CircuitState not to mutate breakers map, got %d entries", nBreakers)
	}

	// Malformed non-32-byte Ed25519 keys must NOT panic in SetPeerPublicKey / VerifyKeyProofOfPossession.
	receiver.SetPeerPublicKey("bad-peer", []byte("too-short"))
	if err := receiver.VerifyKeyProofOfPossession(req, body, []byte("too-short")); err == nil {
		t.Fatalf("expected VerifyKeyProofOfPossession to reject short public key")
	}

	// Empty baseURL in HTTPTransport.Do must fail cleanly without tripping peer's CircuitBreaker.
	for i := 0; i < 5; i++ {
		if _, err := tr.Do(context.Background(), "empty-url-peer", "   ", http.MethodGet, "/healthz", nil, ""); err == nil {
			t.Fatalf("expected error on empty baseURL")
		}
	}
	if st := tr.CircuitState("empty-url-peer"); st != CircuitClosed {
		t.Fatalf("empty baseURL must not trip peer circuit breaker, got %v", st)
	}
}

func TestHTTPTransportStaleCancelPreservesHalfOpenProbeAndNilClientSafe(t *testing.T) {
	// 1. Struct-literal HTTPTransport with nil Client/breakers must return error cleanly (no panic).
	bare := &HTTPTransport{}
	if _, err := bare.Do(context.Background(), "p1", "http://127.0.0.1:1", http.MethodGet, "/ping", nil, ""); err == nil {
		t.Fatalf("expected error for nil Client HTTPTransport")
	}

	// 2. A stale request that started while CircuitClosed getting canceled AFTER a new HalfOpen
	//    probe started MUST NOT clear the active HalfOpen probe slot!
	clk := NewFakeClock(1_700_000_000_000)
	staleStarted := make(chan struct{})
	probeStarted := make(chan struct{})
	releaseProbe := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/stale":
			close(staleStarted)
			<-r.Context().Done()
		case "/fail":
			w.WriteHeader(http.StatusInternalServerError)
		case "/probe":
			close(probeStarted)
			<-releaseProbe
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()

	tr := NewHTTPTransport(nil, srv.Client(), clk)
	tr.Breaker = CircuitBreakerConfig{FailureThreshold: 1, OpenDuration: 5 * time.Second}

	staleCtx, cancelStale := context.WithCancel(context.Background())
	staleDone := make(chan struct{})
	go func() {
		defer close(staleDone)
		_, _ = tr.Do(staleCtx, "p1", srv.URL, http.MethodGet, "/stale", nil, "")
	}()
	<-staleStarted

	// Trip breaker Open, advance clock, and launch the sole HalfOpen probe.
	_, _ = tr.Do(context.Background(), "p1", srv.URL, http.MethodGet, "/fail", nil, "")
	clk.Advance(5 * time.Second)
	probeDone := make(chan error, 1)
	go func() {
		_, err := tr.Do(context.Background(), "p1", srv.URL, http.MethodGet, "/probe", nil, "")
		probeDone <- err
	}()
	<-probeStarted

	// Cancel the older Closed-state request while HalfOpen probe is still in flight.
	cancelStale()
	<-staleDone

	// Concurrent request MUST still see ErrCircuitOpen while the HalfOpen probe is in flight!
	if _, err := tr.Do(context.Background(), "p1", srv.URL, http.MethodGet, "/fail", nil, ""); !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("stale Closed-state cancel cleared active HalfOpen probe slot! got err=%v", err)
	}

	close(releaseProbe)
	if err := <-probeDone; err != nil {
		t.Fatalf("expected HalfOpen probe to succeed, got %v", err)
	}
	if st := tr.CircuitState("p1"); st != CircuitClosed {
		t.Fatalf("expected CircuitClosed after probe success, got %s", st)
	}

	// 3. Signer with nil Clock works cleanly and VerifyRequest rejects oversized nonces (>128 bytes).
	bareSigner := &Signer{ClusterID: "cls-nilclk", NodeID: "n1", ClusterSecret: "sec-1"}
	req := httptest.NewRequest(http.MethodPost, "http://peer/api/internal/cluster/cdc/push", nil)
	if err := bareSigner.SignRequest(req, []byte("ok")); err != nil {
		t.Fatalf("SignRequest with nil Clock failed: %v", err)
	}
	if peer, err := bareSigner.VerifyRequest(req, []byte("ok"), true); err != nil || peer != "n1" {
		t.Fatalf("VerifyRequest with nil Clock failed: peer=%q err=%v", peer, err)
	}
	req.Header.Set(HeaderNonce, string(bytes.Repeat([]byte("a"), 200)))
	if _, err := bareSigner.VerifyRequest(req, []byte("ok"), true); err == nil {
		t.Fatalf("expected VerifyRequest to reject oversized 200-byte nonce")
	}
}



