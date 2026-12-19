package codingruntime

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestCodingRuntimeLiveWriterHelperProcess is not a real test: the parent
// re-executes this test binary with the marker env set so the live writer
// lock is held by a genuinely different process.
func TestCodingRuntimeLiveWriterHelperProcess(t *testing.T) {
	if os.Getenv("CODING_RUNTIME_LIVE_HELPER") != "1" {
		t.Skip("helper process only")
	}
	dbPath := os.Getenv("CODING_RUNTIME_LIVE_DB")
	attemptID := os.Getenv("CODING_RUNTIME_LIVE_ATTEMPT")
	store, err := NewSQLiteStore(dbPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "open store:", err)
		os.Exit(2)
	}
	if !store.acquireAttemptLiveLock(attemptID) {
		fmt.Fprintln(os.Stderr, "acquire attempt lock failed")
		store.Close()
		os.Exit(3)
	}
	fmt.Println("locked")
	_, _ = io.Copy(io.Discard, os.Stdin)
	store.releaseAttemptLiveLock(attemptID)
	_ = store.Close()
	os.Exit(0)
}

func TestSQLiteInterruptAbandonedRunsSparesLiveCrossProcessWriter(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "coding_runtime.db")
	store, err := NewSQLiteStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	started := time.Date(2026, 12, 19, 5, 17, 0, 0, time.UTC)
	liveTask, err := store.CreateTask(Task{TaskID: "live", ProjectRef: "repo-live", Mode: "local"})
	if err != nil {
		t.Fatal(err)
	}
	liveAttempt, err := store.StartAttempt(liveTask.TaskID, "gui:local", 15*time.Minute, PolicySnapshot{ProjectRoot: "repo-live", Mode: "local"}, started)
	if err != nil {
		t.Fatal(err)
	}
	deadTask, err := store.CreateTask(Task{TaskID: "dead", ProjectRef: "repo-dead", Mode: "local"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.StartAttempt(deadTask.TaskID, "gui:local", 15*time.Minute, PolicySnapshot{ProjectRoot: "repo-dead", Mode: "local"}, started); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateTask(Task{TaskID: "queued", ProjectRef: "repo-queued", Mode: "local"}); err != nil {
		t.Fatal(err)
	}
	// Close the setup store so only the helper process holds a live session.
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestCodingRuntimeLiveWriterHelperProcess$", "-test.timeout=60s")
	cmd.Env = append(os.Environ(),
		"CODING_RUNTIME_LIVE_HELPER=1",
		"CODING_RUNTIME_LIVE_DB="+dbPath,
		"CODING_RUNTIME_LIVE_ATTEMPT="+liveAttempt.AttemptID,
	)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	helperDone := make(chan error, 1)
	go func() { helperDone <- cmd.Wait() }()
	locked := make(chan bool, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			if strings.TrimSpace(scanner.Text()) == "locked" {
				locked <- true
				return
			}
		}
		locked <- false
	}()
	select {
	case ok := <-locked:
		if !ok {
			_ = cmd.Process.Kill()
			t.Fatal("helper process did not take the live writer lock")
		}
	case <-time.After(20 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("helper process did not report lock acquisition")
	}
	cleanupHelper := func() {
		_ = stdin.Close()
		select {
		case <-helperDone:
		case <-time.After(10 * time.Second):
			_ = cmd.Process.Kill()
			<-helperDone
		}
	}

	// A second process opens the shared ledger while the helper runs.
	// Its startup reconciliation must spare the marked attempt and, because
	// another live session owns the ledger, queued rows too.
	other, err := NewSQLiteStore(dbPath)
	if err != nil {
		cleanupHelper()
		t.Fatal(err)
	}
	now := started.Add(20 * time.Minute)
	interrupted, err := other.InterruptAbandonedRuns(now)
	if err != nil {
		other.Close()
		cleanupHelper()
		t.Fatal(err)
	}
	if len(interrupted) != 1 || interrupted[0].TaskID != deadTask.TaskID {
		other.Close()
		cleanupHelper()
		t.Fatalf("interrupted=%+v, want only the unmarked dead attempt", interrupted)
	}
	if task, err := other.GetTask(liveTask.TaskID); err != nil || task.Status != TaskRunning {
		other.Close()
		cleanupHelper()
		t.Fatalf("live task=%+v err=%v, want still running", task, err)
	}
	if task, err := other.GetTask("queued"); err != nil || task.Status != TaskQueued {
		other.Close()
		cleanupHelper()
		t.Fatalf("queued task=%+v err=%v, want still queued while another session is live", task, err)
	}
	if _, err := other.InterruptUnstartedChildren(now); err != nil {
		other.Close()
		cleanupHelper()
		t.Fatal(err)
	}
	if task, err := other.GetTask("queued"); err != nil || task.Status != TaskQueued {
		other.Close()
		cleanupHelper()
		t.Fatalf("queued task after child sweep=%+v err=%v, want still queued", task, err)
	}
	if err := other.Close(); err != nil {
		cleanupHelper()
		t.Fatal(err)
	}

	// Once the helper process exits its OS lock disappears immediately, so
	// restart reconciliation still cleans the abandoned rows without waiting
	// out the lease clock.
	cleanupHelper()
	reopened, err := NewSQLiteStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	interrupted, err = reopened.InterruptAbandonedRuns(now)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, attempt := range interrupted {
		got[attempt.TaskID] = true
	}
	if !got[liveTask.TaskID] || len(got) != 1 {
		t.Fatalf("interrupted after helper exit=%v, want the formerly live running attempt", got)
	}
	if task, err := reopened.GetTask("queued"); err != nil || task.Status != TaskInterrupted {
		t.Fatalf("queued task after helper exit=%+v err=%v, want interrupted", task, err)
	}
}

func TestSQLiteRunnerHoldsAttemptMarkerUntilLeaseStops(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "coding_runtime.db")
	store, err := NewSQLiteStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	var markerSeen bool
	var markerPath string
	task, attempt, err := (Runner{Store: store, LeaseOwner: "owner", LeaseDuration: time.Minute}).Run(
		context.Background(),
		Task{ProjectRef: "repo", Mode: "local"},
		PolicySnapshot{ProjectRoot: "repo", Mode: "local"},
		executorFunc(func(ctx context.Context, req ExecutionRequest) ExecutionResult {
			markerPath = store.attemptLiveLockPath(req.Attempt.AttemptID)
			if _, statErr := os.Stat(markerPath); statErr == nil {
				markerSeen = true
			}
			if !store.holdsAttemptLiveLock(req.Attempt.AttemptID) {
				t.Errorf("runner attempt has no live marker while executing")
			}
			return ExecutionResult{Status: TaskCompleted, SideEffectState: SideEffectConfirmed}
		}),
	)
	if err != nil {
		t.Fatal(err)
	}
	if !markerSeen {
		t.Fatalf("attempt marker was not present while the executor ran")
	}
	if task == nil || task.Status != TaskCompleted || attempt == nil || attempt.Status != TaskCompleted {
		t.Fatalf("task=%+v attempt=%+v", task, attempt)
	}
	if _, statErr := os.Stat(markerPath); !os.IsNotExist(statErr) {
		t.Fatalf("attempt marker still on disk after the lease stopped: %v", statErr)
	}
	if store.holdsAttemptLiveLock(attempt.AttemptID) {
		t.Fatalf("attempt marker still registered after the runner finished")
	}
}

func TestAttemptLiveLockDuplicateAcquireKeepsHeldMarker(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "coding_runtime.db")
	store, err := NewSQLiteStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	const attemptID = "attempt-duplicate"
	if !store.acquireAttemptLiveLock(attemptID) {
		t.Fatal("first attempt marker acquire failed")
	}
	if store.acquireAttemptLiveLock(attemptID) {
		t.Fatal("duplicate attempt marker acquire should report no new marker")
	}
	if !store.holdsAttemptLiveLock(attemptID) {
		t.Fatal("duplicate acquire dropped the held marker")
	}
	live, probeErr := probeLiveLock(store.attemptLiveLockPath(attemptID))
	if probeErr != nil || !live {
		t.Fatalf("held marker probe = live:%v err:%v, want live", live, probeErr)
	}
	store.releaseAttemptLiveLock(attemptID)
	if store.holdsAttemptLiveLock(attemptID) {
		t.Fatal("marker still registered after release")
	}
	if _, statErr := os.Stat(store.attemptLiveLockPath(attemptID)); !os.IsNotExist(statErr) {
		t.Fatalf("marker still on disk after release: %v", statErr)
	}
}

func TestAttemptLiveLockAfterWriterReleaseIsRefused(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "coding_runtime.db")
	store, err := NewSQLiteStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	store.releaseLiveWriterState()
	if store.acquireAttemptLiveLock("attempt-after-close") {
		t.Fatal("a retired writer state must not acquire a new attempt marker")
	}
	if store.holdsAttemptLiveLock("attempt-after-close") {
		t.Fatal("retired writer state registered an attempt marker")
	}
	if _, statErr := os.Stat(store.attemptLiveLockPath("attempt-after-close")); !os.IsNotExist(statErr) {
		t.Fatalf("refused marker left a lock file behind: %v", statErr)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
}
