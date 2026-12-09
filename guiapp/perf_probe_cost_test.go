//go:build windows

package guiapp

import (
	"testing"
	"time"
)

// TestPerfParentMapCost measures one process-table walk so the sampling
// cadence can be judged against a number instead of a guess. It is a
// measurement, not a correctness test.
func TestPerfParentMapCost(t *testing.T) {
	if testing.Short() {
		t.Skip("timing measurement")
	}
	const rounds = 20
	start := time.Now()
	for i := 0; i < rounds; i++ {
		snapshot, err := perfParentMap()
		if err != nil {
			t.Fatalf("perfParentMap: %v", err)
		}
		if i == 0 {
			t.Logf("processes in table: %d", len(snapshot.parents))
		}
	}
	t.Logf("process table walk: %v per round", time.Since(start)/rounds)
}
