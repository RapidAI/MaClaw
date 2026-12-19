package skill

import (
	"context"
	"sync"
	"testing"
	"time"
)

type captureSkillRecorder struct {
	mu    sync.Mutex
	snaps []*Snapshot
	ch    chan *Snapshot
}

func (r *captureSkillRecorder) AppendSkillHubSnapshot(_ context.Context, snap *Snapshot) {
	r.mu.Lock()
	r.snaps = append(r.snaps, snap)
	r.mu.Unlock()
	r.ch <- snap
}

func waitSkillSnapshot(t *testing.T, ch <-chan *Snapshot) *Snapshot {
	t.Helper()
	select {
	case snap := <-ch:
		return snap
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for skill sync snapshot")
		return nil
	}
}

func TestSkillHubDeltaSnapshotReplicatesChangesAndDeletes(t *testing.T) {
	ctx := context.Background()
	origin := NewSkillStore(t.TempDir())
	peer := NewSkillStore(t.TempDir())
	rec := &captureSkillRecorder{ch: make(chan *Snapshot, 8)}
	origin.SetSyncRecorder(rec)

	var first HubSkillFull
	first.ID = "s1"
	first.Name = "One"
	origin.mu.Lock()
	origin.skills["s1"] = &first
	origin.mu.Unlock()
	origin.emitSync(ctx)
	full := waitSkillSnapshot(t, rec.ch)
	if full.Delta {
		t.Fatal("first emission must be a full snapshot")
	}
	if len(full.Skills) != 1 {
		t.Fatalf("full snapshot skills = %d, want 1", len(full.Skills))
	}
	if err := peer.LoadSnapshot(full); err != nil {
		t.Fatalf("peer load full: %v", err)
	}

	var second HubSkillFull
	second.ID = "s2"
	second.Name = "Two"
	updated := first
	updated.Name = "One v2"
	origin.mu.Lock()
	origin.skills["s1"] = &updated
	origin.skills["s2"] = &second
	origin.mu.Unlock()
	origin.emitSync(ctx)
	delta := waitSkillSnapshot(t, rec.ch)
	if !delta.Delta {
		t.Fatal("follow-up emission must be a delta snapshot")
	}
	if len(delta.Skills) != 2 {
		t.Fatalf("delta skills = %d, want 2 changed entries", len(delta.Skills))
	}
	if err := peer.LoadSnapshot(delta); err != nil {
		t.Fatalf("peer load delta: %v", err)
	}

	origin.mu.Lock()
	delete(origin.skills, "s1")
	origin.mu.Unlock()
	origin.emitSync(ctx)
	removal := waitSkillSnapshot(t, rec.ch)
	if !removal.Delta || len(removal.DeletedSkills) != 1 || removal.DeletedSkills[0] != "s1" {
		t.Fatalf("removal delta = %+v, want DeletedSkills=[s1]", removal)
	}
	if err := peer.LoadSnapshot(removal); err != nil {
		t.Fatalf("peer load removal: %v", err)
	}

	peer.mu.RLock()
	_, hasFirst := peer.skills["s1"]
	gotSecond, hasSecond := peer.skills["s2"]
	peer.mu.RUnlock()
	if hasFirst {
		t.Fatal("peer still has deleted skill s1")
	}
	if !hasSecond || gotSecond == nil || gotSecond.Name != "Two" {
		t.Fatalf("peer skill s2 = %+v, want Two", gotSecond)
	}
}
