package blob

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/cluster/wire"
)

func TestPeerReplicatedStoreReadThroughAndIntegrity(t *testing.T) {
	ctx := context.Background()
	d1, err := NewLocalFSDriver(t.TempDir())
	if err != nil {
		t.Fatalf("d1: %v", err)
	}
	d2, err := NewLocalFSDriver(t.TempDir())
	if err != nil {
		t.Fatalf("d2: %v", err)
	}

	var s1, s2 *PeerReplicatedStore
	srv1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s1.HandleHTTP(w, r)
	}))
	defer srv1.Close()

	tr := wire.NewHTTPTransport(nil, srv1.Client(), nil)
	s1 = NewPeerReplicatedStore(d1, tr, nil, func() []PeerEndpoint { return nil }, Config{
		SelfNodeID:        "n1",
		ReplicationFactor: 1,
	})
	defer s1.Close()
	s2 = NewPeerReplicatedStore(d2, tr, nil, func() []PeerEndpoint {
		return []PeerEndpoint{{NodeID: "n1", AdvertiseURL: srv1.URL}}
	}, Config{
		SelfNodeID:        "n2",
		ReplicationFactor: 2,
	})
	defer s2.Close()

	payload := []byte("hello content-addressed cluster blob!")
	hash, err := s1.Put(ctx, "chat_files", payload)
	if err != nil {
		t.Fatalf("s1 put: %v", err)
	}

	// s2 does not have it locally yet; Get must transparently Read-Through from s1 and cache locally.
	if has, _, _ := d2.Has(ctx, "chat_files", hash); has {
		t.Fatalf("expected s2 local driver to miss before Read-Through")
	}
	got, err := s2.Get(ctx, "chat_files", hash)
	if err != nil {
		t.Fatalf("s2 read-through get: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("payload mismatch: got %q want %q", got, payload)
	}
	if has, sz, _ := d2.Has(ctx, "chat_files", hash); !has || sz != int64(len(payload)) {
		t.Fatalf("expected s2 local driver to cache blob after Read-Through")
	}

	// Corrupt s2's local blob on disk and verify s2.Get self-heals from s1 via SHA-256 Read-Through!
	localPath, err := d2.pathFor("chat_files", hash)
	if err != nil {
		t.Fatalf("pathFor: %v", err)
	}
	if err := os.WriteFile(localPath, []byte("corrupted-bit-rot-bytes"), 0o600); err != nil {
		t.Fatalf("corrupt local blob: %v", err)
	}
	healed, err := s2.Get(ctx, "chat_files", hash)
	if err != nil {
		t.Fatalf("expected s2.Get to self-heal corrupt local blob from s1, got err=%v", err)
	}
	if !bytes.Equal(healed, payload) {
		t.Fatalf("healed payload mismatch: got %q want %q", healed, payload)
	}
	// Verify local disk copy is now repaired and readable without peers.
	diskData, err := d2.GetBytes(ctx, "chat_files", hash)
	if err != nil || !bytes.Equal(diskData, payload) {
		t.Fatalf("expected local disk copy repaired after self-heal, got %q err=%v", diskData, err)
	}
}

func TestPeerReplicatedStoreReadThroughSingleflight(t *testing.T) {
	ctx := context.Background()
	d1, err := NewLocalFSDriver(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	d2, err := NewLocalFSDriver(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	var peerGets atomic.Int32
	var s1, s2 *PeerReplicatedStore
	srv1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		peerGets.Add(1)
		time.Sleep(40 * time.Millisecond)
		s1.HandleHTTP(w, r)
	}))
	defer srv1.Close()

	tr := wire.NewHTTPTransport(nil, srv1.Client(), nil)
	s1 = NewPeerReplicatedStore(d1, tr, nil, func() []PeerEndpoint { return nil }, Config{SelfNodeID: "n1", ReplicationFactor: 1})
	defer s1.Close()
	s2 = NewPeerReplicatedStore(d2, tr, nil, func() []PeerEndpoint {
		return []PeerEndpoint{{NodeID: "n1", AdvertiseURL: srv1.URL}}
	}, Config{SelfNodeID: "n2", ReplicationFactor: 2})
	defer s2.Close()

	payload := []byte("shared-large-blob-singleflight-payload")
	hash, err := s1.Put(ctx, "attachments", payload)
	if err != nil {
		t.Fatal(err)
	}

	const waiters = 8
	var wg sync.WaitGroup
	errs := make(chan error, waiters)
	for i := 0; i < waiters; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := s2.Get(ctx, "attachments", hash)
			if err != nil {
				errs <- err
				return
			}
			if !bytes.Equal(got, payload) {
				errs <- ErrIntegrityMismatch
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Get failed: %v", err)
	}
	if n := peerGets.Load(); n != 1 {
		t.Fatalf("expected 8 concurrent Read-Through misses to coalesce into 1 peer HTTP GET, got %d", n)
	}
}

func TestPeerReplicatedStoreCloseSafetyAndCorruptGET404(t *testing.T) {
	ctx := context.Background()
	d1, err := NewLocalFSDriver(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tr := wire.NewHTTPTransport(nil, nil, nil)
	s1 := NewPeerReplicatedStore(d1, tr, nil, func() []PeerEndpoint {
		return []PeerEndpoint{{NodeID: "n2", AdvertiseURL: "http://127.0.0.1:1"}}
	}, Config{SelfNodeID: "n1", ReplicationFactor: 2})

	payload := []byte("corrupt-get-check")
	hash, err := d1.PutBytes(ctx, "ns1", payload)
	if err != nil {
		t.Fatal(err)
	}
	p, err := d1.pathFor("ns1", hash)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("bit-rot"), 0o600); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/internal/cluster/blob?ns=ns1&sha256="+hex.EncodeToString(hash[:]), nil)
	rec := httptest.NewRecorder()
	s1.HandleHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected HTTP 404 (not 500) on locally corrupt blob, got %d", rec.Code)
	}
	if has, _, _ := d1.Has(ctx, "ns1", hash); has {
		t.Fatalf("expected corrupt local blob to be evicted on HandleHTTP GET")
	}

	// Closing the store and issuing Get on a missing hash must return context.Canceled without WaitGroup panic.
	s1.Close()
	if _, err := s1.Get(ctx, "ns1", hash); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled on Get after Close, got %v", err)
	}
}

func TestLocalFSDriverHealsTruncatedBlobAndThrottleIgnoresCanceledCtx(t *testing.T) {
	ctx := context.Background()
	drv, err := NewLocalFSDriver(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("verified-blob-payload-123456")
	hash, err := drv.PutBytes(ctx, "ns1", data)
	if err != nil {
		t.Fatal(err)
	}
	p, err := drv.pathFor("ns1", hash)
	if err != nil {
		t.Fatal(err)
	}
	// Truncate local blob to 0 bytes (simulating crash corruption).
	if err := os.WriteFile(p, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// PutWithHash with verified bytes MUST overwrite and heal the truncated file!
	if err := drv.PutWithHash(ctx, "ns1", hash, data); err != nil {
		t.Fatalf("PutWithHash heal failed: %v", err)
	}
	got, err := drv.GetBytes(ctx, "ns1", hash)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("expected healed blob after PutWithHash, got %q err=%v", got, err)
	}

	// Same-size bit-flip corruption on disk MUST also be detected and healed by PutWithHash!
	flipped := append([]byte(nil), data...)
	flipped[0] ^= 0xff
	if err := os.WriteFile(p, flipped, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := drv.PutWithHash(ctx, "ns1", hash, data); err != nil {
		t.Fatalf("PutWithHash bit-flip heal failed: %v", err)
	}
	got, err = drv.GetBytes(ctx, "ns1", hash)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("expected bit-flipped blob healed by PutWithHash, got %q err=%v", got, err)
	}

	// Canceled ctx must NOT advance bwNextAllow or stall subsequent healthy calls.
	store := NewPeerReplicatedStore(drv, nil, nil, nil, Config{
		SelfNodeID:          "n1",
		MaxSyncBandwidthBPS: 100, // 100 B/s => 1000 bytes would reserve 10 seconds!
		MaxBlobBytes:        64,
	})
	defer store.Close()

	cCtx, cancel := context.WithCancel(ctx)
	cancel()
	if err := store.throttle(cCtx, 1000); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	start := time.Now()
	if err := store.throttle(ctx, 10); err != nil {
		t.Fatalf("healthy throttle failed: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
		t.Fatalf("canceled caller poisoned throttle bucket and stalled healthy call by %v", elapsed)
	}

	// ReplicateSync rejects oversized blobs and tampered hashes up front.
	if err := store.ReplicateSync(ctx, "ns1", hash, make([]byte, 128), 1); err == nil {
		t.Fatalf("expected ReplicateSync to reject oversized blob > MaxBlobBytes")
	}
	if err := store.ReplicateSync(ctx, "ns1", hash, []byte("wrong-bytes"), 1); !errors.Is(err, ErrIntegrityMismatch) {
		t.Fatalf("expected ErrIntegrityMismatch from ReplicateSync on wrong hash, got %v", err)
	}
}
