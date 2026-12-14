package computeruse

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLeaseIsExclusivePerHost(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lease.json")
	lease, err := AcquireLease(path, "provider-a")
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	defer lease.Release()

	// A second provider must be refused while the first one is alive.
	if _, err := AcquireLease(path, "provider-b"); !errors.Is(err, ErrLeaseHeld) {
		t.Fatalf("second provider must be refused, got %v", err)
	}
	// The same provider adopts the lease it already holds.
	again, err := AcquireLease(path, "provider-a")
	if err != nil {
		t.Fatalf("re-acquire by the same provider: %v", err)
	}
	again.Release()
}

func TestLeaseRecordsTheHolder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lease.json")
	lease, err := AcquireLease(path, "provider-a")
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	defer lease.Release()
	state, ok := ReadLease(path)
	if !ok {
		t.Fatal("the lease file must be readable")
	}
	if state.Provider != "provider-a" {
		t.Fatalf("provider = %q", state.Provider)
	}
	if state.PID != os.Getpid() {
		t.Fatalf("pid = %d, want %d", state.PID, os.Getpid())
	}
}

func TestLeaseTakesOverFromADeadHolder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lease.json")
	raw, err := json.Marshal(LeaseState{Provider: "ghost", PID: 4194304})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	lease, err := AcquireLease(path, "provider-a")
	if err != nil {
		t.Fatalf("a dead holder must not lock the desktop: %v", err)
	}
	defer lease.Release()
	state, ok := ReadLease(path)
	if !ok || state.Provider != "provider-a" {
		t.Fatalf("state = %+v ok=%v", state, ok)
	}
}

func TestLeaseReleaseGivesTheDesktopBack(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lease.json")
	lease, err := AcquireLease(path, "provider-a")
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	lease.Release()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the lease file must be gone, stat err = %v", err)
	}
	lease.Release() // releasing twice is safe
	next, err := AcquireLease(path, "provider-b")
	if err != nil {
		t.Fatalf("acquire after release: %v", err)
	}
	next.Release()
}

func TestLeaseTakesOverFromAStaleHeartbeat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lease.json")
	// A live pid with a heartbeat nobody refreshes: the holder is gone.
	raw, err := json.Marshal(LeaseState{
		Provider:    "ghost",
		PID:         os.Getpid(),
		HeartbeatAt: time.Now().Add(-2 * LeaseStaleAfter),
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	lease, err := AcquireLease(path, "provider-a")
	if err != nil {
		t.Fatalf("a stale heartbeat must not lock the desktop: %v", err)
	}
	defer lease.Release()
}

func TestLeaseHeartbeatDoesNotStompASuccessor(t *testing.T) {
	prev := LeaseHeartbeat
	LeaseHeartbeat = 20 * time.Millisecond
	t.Cleanup(func() { LeaseHeartbeat = prev })

	path := filepath.Join(t.TempDir(), "lease.json")
	lease, err := AcquireLease(path, "provider-a")
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	defer lease.Release()

	// Another provider takes the lease over.
	raw, err := json.Marshal(LeaseState{
		Provider:    "provider-b",
		PID:         os.Getpid(),
		HeartbeatAt: time.Now(),
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && !lease.Lost() {
		time.Sleep(10 * time.Millisecond)
	}
	if !lease.Lost() {
		t.Fatal("the holder must notice that it lost the lease")
	}
	// The file must still name the real holder.
	state, ok := ReadLease(path)
	if !ok || state.Provider != "provider-b" {
		t.Fatalf("the successor's record was overwritten: %+v ok=%v", state, ok)
	}
}

func TestLeaseReleaseLeavesASuccessorWithTheSameProviderName(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lease.json")
	lease, err := AcquireLease(path, "provider-a")
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	// Another process with the same provider name took over.
	successorPID := os.Getpid() + 1
	raw, err := json.Marshal(LeaseState{
		Provider:    "provider-a",
		PID:         successorPID,
		StartedAt:   time.Now(),
		HeartbeatAt: time.Now(),
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	lease.Release()
	state, ok := ReadLease(path)
	if !ok || state.PID != successorPID {
		t.Fatalf("the old holder removed its successor's lease: %+v ok=%v", state, ok)
	}
}

func TestLeaseHeartbeatDoesNotResurrectADeletedFile(t *testing.T) {
	prev := LeaseHeartbeat
	LeaseHeartbeat = 20 * time.Millisecond
	t.Cleanup(func() { LeaseHeartbeat = prev })

	path := filepath.Join(t.TempDir(), "lease.json")
	lease, err := AcquireLease(path, "provider-a")
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	defer lease.Release()
	if err := os.Remove(path); err != nil {
		t.Fatalf("remove: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && !lease.Lost() {
		time.Sleep(10 * time.Millisecond)
	}
	if !lease.Lost() {
		t.Fatal("a holder whose lease file vanished must notice it lost the lease")
	}
	time.Sleep(60 * time.Millisecond)
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the heartbeat recreated a lease it no longer holds: stat err = %v", err)
	}
}

func TestLeaseRefusesAnEmptyProvider(t *testing.T) {
	if _, err := AcquireLease(filepath.Join(t.TempDir(), "lease.json"), "  "); err == nil {
		t.Fatal("a lease without a provider name must be refused")
	}
}
