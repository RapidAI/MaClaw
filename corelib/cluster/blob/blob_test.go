package blob

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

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
	s2 = NewPeerReplicatedStore(d2, tr, nil, func() []PeerEndpoint {
		return []PeerEndpoint{{NodeID: "n1", AdvertiseURL: srv1.URL}}
	}, Config{
		SelfNodeID:        "n2",
		ReplicationFactor: 2,
	})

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
