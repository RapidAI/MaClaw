package botmgmt

import (
	"context"
	"errors"
	"testing"
	"time"
)

type failingSettingsRepo struct {
	getErr error
	raw    string
	writes int
}

func (r *failingSettingsRepo) Get(ctx context.Context, key string) (string, error) {
	if r.getErr != nil {
		return "", r.getErr
	}
	return r.raw, nil
}

func (r *failingSettingsRepo) Set(ctx context.Context, key, valueJSON string) error {
	r.writes++
	r.raw = valueJSON
	return nil
}

func TestServiceLoadPropagatesStorageAndCorruptErrors(t *testing.T) {
	ctx := context.Background()

	// Transient DB error must NOT be swallowed into an empty record.
	dbErr := errors.New("sqlite busy")
	repo := &failingSettingsRepo{getErr: dbErr}
	svc := &Service{System: repo}
	if _, err := svc.load(ctx, "tenant-a"); !errors.Is(err, dbErr) {
		t.Fatalf("load with DB error = %v, want wrapped %v", err, dbErr)
	}

	// Corrupt JSON must return ErrSettingsCorrupt and persistDesktopState must skip writing.
	corruptRepo := &failingSettingsRepo{raw: "{not-valid-json"}
	svc2 := &Service{
		System:          corruptRepo,
		desktopHydrated: map[string]bool{"tenant-a": true},
	}
	if _, err := svc2.load(ctx, "tenant-a"); !errors.Is(err, ErrSettingsCorrupt) {
		t.Fatalf("load with corrupt JSON = %v, want ErrSettingsCorrupt", err)
	}
	svc2.mu.Lock()
	svc2.persistDesktopState("tenant-a")
	svc2.mu.Unlock()
	if corruptRepo.writes != 0 {
		t.Fatalf("persistDesktopState overwrote corrupt record (%d writes)", corruptRepo.writes)
	}
}

func TestApplyCommitmentProjectionMapsUserPauseToPaused(t *testing.T) {
	row := &ActiveDesktopRun{RunID: "run-1", Status: "running"}
	applyCommitmentProjection(row, srvCommitmentRow{
		ID:         "cmt-1",
		Status:     "waiting",
		WaitReason: "user_pause",
	})
	if !row.Paused {
		t.Fatalf("expected row.Paused=true for user_pause commitment")
	}
}

func TestServiceCloseUnblocksSleepOrDone(t *testing.T) {
	svc := &Service{}
	done := make(chan bool, 1)
	go func() {
		done <- svc.sleepOrDone(10 * time.Second)
	}()
	time.Sleep(20 * time.Millisecond)
	svc.Close()
	select {
	case ok := <-done:
		if ok {
			t.Fatalf("expected sleepOrDone to return false after Close")
		}
	case <-time.After(time.Second):
		t.Fatalf("sleepOrDone did not exit promptly after Close")
	}
}

func TestSupplementDeliveredChecksReceiptAndState(t *testing.T) {
	if !supplementDelivered(SupplementResult{Accepted: true, State: "queued"}, nil) {
		t.Fatalf("expected accepted queued supplement to be delivered")
	}
	if supplementDelivered(SupplementResult{Accepted: false, State: "queued"}, nil) {
		t.Fatalf("expected accepted=false supplement not to be delivered")
	}
	if supplementDelivered(SupplementResult{Accepted: true, State: "missed"}, nil) {
		t.Fatalf("expected state=missed supplement not to be delivered")
	}
	if supplementDelivered(SupplementResult{Accepted: true, State: "queued"}, ErrNotFound) {
		t.Fatalf("expected error supplement not to be delivered")
	}
}

func TestMarkPausedRunsEvictsStaleUserPauseWhenCommitmentResumed(t *testing.T) {
	svc := &Service{Now: time.Now}
	kA := runPauseKey("tenant-a", "alice", "bot-1", "run-a")
	kB := runPauseKey("tenant-a", "alice", "bot-1", "run-b")
	svc.runPauses.Store(kA, RunPauseState{RunID: "run-a", Paused: true, Reason: "user_pause"})
	svc.runPauses.Store(kB, RunPauseState{RunID: "run-b", Paused: true, Reason: "user_pause"})

	items := []ActiveDesktopRun{
		{RunID: "run-a", Status: "running", CommitmentID: "cmt-a", CommitmentStatus: "in_progress", CommitmentWaitReason: ""},
		{RunID: "run-b", Status: "running", CommitmentID: "cmt-b", CommitmentStatus: "waiting", CommitmentWaitReason: "user_pause"},
	}
	svc.markPausedRuns("tenant-a", "alice", "bot-1", items)

	if items[0].Paused {
		t.Fatalf("resumed commitment run-a must not be forced back to Paused=true")
	}
	if _, stillCached := svc.runPauses.Load(kA); stillCached {
		t.Fatalf("expected stale user_pause cache for run-a to be evicted")
	}
	if !items[1].Paused {
		t.Fatalf("sibling paused commitment run-b must stay Paused=true")
	}
	if _, stillCached := svc.runPauses.Load(kB); !stillCached {
		t.Fatalf("expected sibling user_pause cache for run-b to remain cached")
	}
}
