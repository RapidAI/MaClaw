package guiapp

import (
	"context"
	"testing"
	"time"
)

func TestMCPRuntimeRetentionDropsAgedTerminalRuns(t *testing.T) {
	now := time.Now()
	old := now.Add(-mcpStateRetention - time.Hour)
	oldDone := normalizeProjectSessionPath("old-done")
	oldRunning := normalizeProjectSessionPath("old-running")
	freshDone := normalizeProjectSessionPath("fresh-done")
	app := &App{
		mcpRuns: map[string]*mcpRunRecord{
			oldDone:    {ProjectPath: oldDone, RunID: "run-old", Status: mcpStatusCompleted, StartedAt: old, FinishedAt: old},
			oldRunning: {ProjectPath: oldRunning, RunID: "run-live", Status: mcpStatusRunning, StartedAt: old, progressAt: old},
			freshDone:  {ProjectPath: freshDone, RunID: "run-fresh", Status: mcpStatusCompleted, StartedAt: now, FinishedAt: now},
		},
		mcpRunArchive: map[string][]*mcpRunRecord{
			oldDone: {
				{ProjectPath: oldDone, RunID: "run-old-archive", Status: mcpStatusFailed, StartedAt: old, FinishedAt: old},
			},
			freshDone: {
				{ProjectPath: freshDone, RunID: "run-fresh-archive-old", Status: mcpStatusFailed, StartedAt: old, FinishedAt: old},
				{ProjectPath: freshDone, RunID: "run-fresh-archive", Status: mcpStatusFailed, StartedAt: now, FinishedAt: now},
			},
		},
	}
	app.mcpPruneStaleRuns(now)

	if _, ok := app.mcpRuns[oldDone]; ok {
		t.Fatal("aged terminal run was not pruned")
	}
	if _, ok := app.mcpRunArchive[oldDone]; ok {
		t.Fatal("archive of an aged terminal task was not pruned")
	}
	if app.mcpRuns[oldRunning] == nil {
		t.Fatal("active run was pruned because its start time is old")
	}
	if app.mcpRuns[freshDone] == nil {
		t.Fatal("fresh terminal run was pruned")
	}
	archived := app.mcpRunArchive[freshDone]
	if len(archived) != 1 || archived[0].RunID != "run-fresh-archive" {
		t.Fatalf("fresh archive = %+v, want only the recent round", archived)
	}
	if _, err := app.mcpGetTask(context.Background(), oldDone, ""); err == nil || !mcpCodeIs(err, mcpCodeTaskExpired) {
		t.Fatalf("aged task after prune = %v, want task_expired", err)
	}
}

func TestMCPGetTaskPrunesAgedTerminalRun(t *testing.T) {
	old := time.Now().Add(-mcpStateRetention - time.Hour)
	path := normalizeProjectSessionPath("aged-on-read")
	app := &App{
		mcpRuns: map[string]*mcpRunRecord{
			path: {ProjectPath: path, RunID: "run-aged", Status: mcpStatusCancelled, StartedAt: old, FinishedAt: old},
		},
	}
	if _, err := app.mcpGetTask(context.Background(), path, ""); err == nil || !mcpCodeIs(err, mcpCodeTaskExpired) {
		t.Fatalf("aged task read = %v, want task_expired", err)
	}
	if _, ok := app.mcpRuns[path]; ok {
		t.Fatal("mcpGetTask did not prune the aged run")
	}
}

func TestMCPPruneStaleRunsDropsIdleTurnSequenceForGoneTasks(t *testing.T) {
	now := time.Now()
	old := now.Add(-mcpStateRetention - time.Hour)
	stale := normalizeProjectSessionPath("turn-stale")
	busy := normalizeProjectSessionPath("turn-busy")
	fresh := normalizeProjectSessionPath("turn-fresh")
	app := &App{
		mcpRuns: map[string]*mcpRunRecord{
			stale: {ProjectPath: stale, RunID: "run-stale", Status: mcpStatusCompleted, StartedAt: old, FinishedAt: old},
			fresh: {ProjectPath: fresh, RunID: "run-fresh", Status: mcpStatusCompleted, StartedAt: now, FinishedAt: now},
		},
		mcpTurnSeq: map[string]uint64{
			stale: 7,
			busy:  3,
			fresh: 2,
		},
		mcpTurnHeld: map[string]uint64{
			busy: 3,
		},
	}
	app.mcpPruneStaleRuns(now)

	if _, ok := app.mcpTurnSeq[stale]; ok {
		t.Fatal("turn sequence for a pruned task was kept")
	}
	if _, ok := app.mcpTurnHeld[stale]; ok {
		t.Fatal("idle held-turn entry for a pruned task was kept")
	}
	if app.mcpTurnSeq[busy] != 3 || app.mcpTurnHeld[busy] != 3 {
		t.Fatalf("held turn changed: seq=%d held=%d, want 3/3", app.mcpTurnSeq[busy], app.mcpTurnHeld[busy])
	}
	if app.mcpTurnSeq[fresh] != 2 {
		t.Fatalf("turn sequence for a fresh task changed: %d, want 2", app.mcpTurnSeq[fresh])
	}
}

func TestMCPMarkTaskExpiredPrunesAgedTombstones(t *testing.T) {
	now := time.Now()
	oldPath := normalizeProjectSessionPath("expired-old")
	freshPath := normalizeProjectSessionPath("expired-fresh")
	app := &App{
		mcpExpired: map[string]time.Time{
			oldPath: now.Add(-mcpStateRetention - time.Hour),
		},
	}
	app.mcpMarkTaskExpired(freshPath, now)

	if _, ok := app.mcpExpired[oldPath]; ok {
		t.Fatal("aged expired tombstone was kept after recording a new one")
	}
	if _, ok := app.mcpExpired[freshPath]; !ok {
		t.Fatal("newly recorded expired tombstone is missing")
	}
}
