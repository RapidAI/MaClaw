package desktopd

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/mrdp"
)

func TestMRDPLeaseCoordinatorSurvivesRestart(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "coord.db")
	store, err := OpenMRDPStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	coord := NewMRDPLeaseCoordinator(store)
	ctx := context.Background()

	rec, err := coord.TakeoverHuman(ctx, "t1", "alice", "bot-9", "alice", 5*time.Minute, "human_takeover")
	if err != nil || rec.State != mrdp.LeaseHumanTakeover {
		t.Fatalf("TakeoverHuman failed: rec=%+v err=%v", rec, err)
	}
	if _, err := coord.ClaimBot(ctx, "t1", "alice", "bot-9", "bot-9", time.Minute); err == nil {
		t.Fatal("expected bot claim to fail while human holds takeover")
	}
	_ = store.Close()

	// Simulate desktopd restart with a fresh coordinator.
	store2, err := OpenMRDPStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store2.Close()
	coord2 := NewMRDPLeaseCoordinator(store2)

	// Handback must succeed immediately using persisted SQLite state.
	rec, err = coord2.HandbackToBot(ctx, "t1", "alice", "bot-9", "alice", "bot-9", time.Minute)
	if err != nil || rec.State != mrdp.LeaseBotActive {
		t.Fatalf("HandbackToBot after restart failed: rec=%+v err=%v", rec, err)
	}
}

func TestMRDPPoolLifecycle(t *testing.T) {
	pool := NewMRDPPool()
	c1 := pool.GetOrCreate("ctr-1", "172.30.0.10", "tok")
	c2 := pool.GetOrCreate("ctr-1", "172.30.0.10", "tok")
	if c1 != c2 {
		t.Fatal("expected pooled client reuse")
	}
	pool.Forget("ctr-1")
	c3 := pool.GetOrCreate("ctr-1", "172.30.0.10", "tok")
	if c1 == c3 {
		t.Fatal("expected new client after Forget")
	}
}
