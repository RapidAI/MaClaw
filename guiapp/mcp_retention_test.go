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
