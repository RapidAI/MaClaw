package guiapp

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/maclawpath"
)

// Durable outcome persistence: a process restart must not zero the canary
// evidence — the slot file accumulates across writes and the fleet view sums.
func TestSharedLoopOutcomePersistSurvivesRestart(t *testing.T) {
	oldBase := maclawpath.BaseDir()
	base := t.TempDir()
	maclawpath.SetBaseDir(base)
	t.Cleanup(func() { maclawpath.SetBaseDir(oldBase) })

	// Reset process counters so the snapshot is deterministic.
	processSharedLoopStats.sharedTurns.Store(0)
	processSharedLoopStats.sharedSuccess.Store(0)
	processSharedLoopStats.sharedError.Store(0)
	processSharedLoopStats.sharedCancelled.Store(0)
	processSharedLoopStats.legacyTurns.Store(0)

	// Simulate "process A" accumulating outcomes and flushing.
	processSharedLoopStats.sharedTurns.Add(3)
	processSharedLoopStats.sharedSuccess.Add(2)
	processSharedLoopStats.sharedError.Add(1)
	if err := writeSharedLoopOutcomeSlot(snapshotProcessSlot()); err != nil {
		t.Fatalf("write slot: %v", err)
	}
	if _, err := os.Stat(SharedLoopOutcomeStatsPath()); err != nil {
		t.Fatalf("stats file missing after write: %v", err)
	}

	// "Restart": zero process counters, then verify the fleet view still has
	// the evidence purely from disk.
	processSharedLoopStats.sharedTurns.Store(0)
	processSharedLoopStats.sharedSuccess.Store(0)
	processSharedLoopStats.sharedError.Store(0)
	fleet := LoadSharedLoopOutcomeFleet()
	if fleet.SharedTurns != 3 || fleet.SharedSuccess != 2 || fleet.SharedError != 1 {
		t.Fatalf("fleet view = %+v, want turns=3 success=2 error=1", fleet)
	}
	if fleet.Instances != 1 {
		t.Fatalf("instances = %d, want 1", fleet.Instances)
	}

	// A second write accumulates in the same slot (same process id) rather
	// than multiplying instances.
	processSharedLoopStats.sharedTurns.Add(5)
	if err := writeSharedLoopOutcomeSlot(snapshotProcessSlot()); err != nil {
		t.Fatalf("rewrite slot: %v", err)
	}
	fleet = LoadSharedLoopOutcomeFleet()
	if fleet.SharedTurns != 5 {
		t.Fatalf("after rewrite fleet turns = %d, want 5 (slot replaced, not added)", fleet.SharedTurns)
	}
	if fleet.Instances != 1 {
		t.Fatalf("after rewrite instances = %d, want 1", fleet.Instances)
	}
}

// The debounce scheduler must coalesce rapid records into one flush.
func TestSharedLoopOutcomePersistDebounce(t *testing.T) {
	oldBase := maclawpath.BaseDir()
	base := t.TempDir()
	maclawpath.SetBaseDir(base)
	t.Cleanup(func() { maclawpath.SetBaseDir(oldBase) })

	processSharedLoopStats.sharedTurns.Store(0)
	processSharedLoopStats.sharedSuccess.Store(0)

	scheduleSharedLoopOutcomePersist()
	processSharedLoopStats.sharedSuccess.Add(1)
	scheduleSharedLoopOutcomePersist()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(filepath.Join(base, "data", "stats", "shared_loop_outcomes.json")); err == nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("debounced flush did not write stats file within 3s")
}
