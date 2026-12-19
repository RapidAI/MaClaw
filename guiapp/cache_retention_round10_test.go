package guiapp

import (
	"fmt"
	"testing"
	"time"
)

func TestKeyedMutexTableReleasesIdleEntries(t *testing.T) {
	var table keyedMutexTable
	unlock := table.lock("a")
	if got := table.count(); got != 1 {
		t.Fatalf("keyed mutex table holds %d entries while locked, want 1", got)
	}
	acquired := make(chan func(), 1)
	go func() { acquired <- table.lock("a") }()
	select {
	case second := <-acquired:
		second()
		unlock()
		t.Fatal("second lock for the same key entered while held")
	case <-time.After(50 * time.Millisecond):
	}
	if got := table.count(); got != 1 {
		t.Fatalf("keyed mutex table holds %d entries with a waiter, want 1", got)
	}
	unlock()
	select {
	case second := <-acquired:
		second()
	case <-time.After(2 * time.Second):
		t.Fatal("waiting lock was not released")
	}
	if got := table.count(); got != 0 {
		t.Fatalf("keyed mutex table holds %d entries after all unlocks, want 0", got)
	}
}

func TestKeyedMutexTableKeepsDifferentKeysIndependent(t *testing.T) {
	var table keyedMutexTable
	unlockA := table.lock("a")
	defer unlockA()
	done := make(chan func(), 1)
	go func() { done <- table.lock("b") }()
	select {
	case unlockB := <-done:
		unlockB()
	case <-time.After(time.Second):
		t.Fatal("lock on another key blocked")
	}
	if got := table.count(); got != 1 {
		t.Fatalf("keyed mutex table holds %d entries, want only the held key", got)
	}
}

func TestKeyedMutexTableTryLockReleasesFailedAttempt(t *testing.T) {
	var table keyedMutexTable
	unlock := table.lock("a")
	if _, ok := table.tryLock("a"); ok {
		unlock()
		t.Fatal("tryLock entered a held key")
	}
	if got := table.count(); got != 1 {
		t.Fatalf("keyed mutex table holds %d entries after a failed tryLock, want the held key only", got)
	}
	unlock()
	release, ok := table.tryLock("a")
	if !ok {
		t.Fatal("tryLock refused after release")
	}
	release()
	if got := table.count(); got != 0 {
		t.Fatalf("keyed mutex table holds %d entries after tryLock release, want 0", got)
	}
}

func TestPathKeyedMutexTablesReleaseIdleEntries(t *testing.T) {
	cases := []struct {
		name    string
		acquire func(string) func()
		count   func() int
	}{
		{"viewer", viewerSessionLock, viewerSessionGates.count},
		{"parallel-merge", codingParallelMergeLock, codingParallelMergeLocks.count},
		{"pptx-preview", pptxPreviewLock, pptxPreviewLocks.count},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			key := "cache-retention-round10/" + tc.name
			base := tc.count()
			unlock := tc.acquire(key)
			if got := tc.count(); got != base+1 {
				t.Fatalf("table holds %d entries while locked, want %d", got, base+1)
			}
			unlock()
			if got := tc.count(); got != base {
				t.Fatalf("table holds %d entries after unlock, want %d", got, base)
			}
		})
	}
}

func TestCompanionRestoreGateTableBoundsIdleGates(t *testing.T) {
	var table companionRestoreGateTable
	heldGate, releaseHeld := table.acquire("held.pdf")
	defer releaseHeld()
	var firstGate *companionRestoreGate
	for i := 0; i < companionRestoreGateMaxEntries+20; i++ {
		gate, release := table.acquire(fmt.Sprintf("doc-%d.pdf", i))
		if i == 0 {
			firstGate = gate
		}
		release()
	}
	if got := table.count(); got > companionRestoreGateMaxEntries {
		t.Fatalf("companion gate table holds %d entries, cap is %d", got, companionRestoreGateMaxEntries)
	}
	again, releaseAgain := table.acquire("held.pdf")
	if again != heldGate {
		t.Fatal("active gate was evicted while referenced")
	}
	releaseAgain()
	reacquired, releaseReacquired := table.acquire("doc-0.pdf")
	if reacquired == firstGate {
		t.Fatal("least recently used idle gate was not evicted")
	}
	releaseReacquired()
}

func TestCompanionRestoreGateTableShrinksBurstBackToCap(t *testing.T) {
	var table companionRestoreGateTable
	releases := make([]func(), 0, companionRestoreGateMaxEntries+16)
	for i := 0; i < companionRestoreGateMaxEntries+16; i++ {
		_, release := table.acquire(fmt.Sprintf("active-%d.pdf", i))
		releases = append(releases, release)
	}
	if got := table.count(); got != companionRestoreGateMaxEntries+16 {
		t.Fatalf("companion gate table holds %d active gates, want %d", got, companionRestoreGateMaxEntries+16)
	}
	for _, release := range releases {
		release()
	}
	fresh, releaseFresh := table.acquire("fresh.pdf")
	releaseFresh()
	if fresh == nil {
		t.Fatal("fresh gate was not created")
	}
	if got := table.count(); got != companionRestoreGateMaxEntries {
		t.Fatalf("companion gate table holds %d entries after the burst drained, want cap %d", got, companionRestoreGateMaxEntries)
	}
}

func TestCompanionRestoreGateTableKeepsRecentlyFinishedGate(t *testing.T) {
	var table companionRestoreGateTable
	gateA, releaseA := table.acquire("a.pdf")
	for i := 0; i < companionRestoreGateMaxEntries-1; i++ {
		_, release := table.acquire(fmt.Sprintf("fill-%d.pdf", i))
		release()
	}
	if got := table.count(); got != companionRestoreGateMaxEntries {
		t.Fatalf("companion gate table holds %d entries, want cap %d", got, companionRestoreGateMaxEntries)
	}
	releaseA()
	_, releaseNew := table.acquire("new.pdf")
	releaseNew()
	again, releaseAgain := table.acquire("a.pdf")
	if again != gateA {
		t.Fatal("recently finished gate was evicted before older idle gates")
	}
	releaseAgain()
}

func TestCompanionRestoreGateLocksReleaseEntries(t *testing.T) {
	const key = "cache-retention-round10-companion.pdf"
	unlock, ok := lockCompanionConvert(key)
	if !ok {
		t.Fatal("first convert lock was refused")
	}
	if _, again := lockCompanionConvert(key); again {
		t.Fatal("second convert lock was granted while busy")
	}
	unlock()
	unlock2, ok2 := lockCompanionConvert(key)
	if !ok2 {
		t.Fatal("convert lock was refused after release")
	}
	unlock2()

	workUnlock := lockCompanionRestoreWork(key)
	done := make(chan func(), 1)
	go func() { done <- lockCompanionRestoreWork(key) }()
	select {
	case second := <-done:
		second()
		workUnlock()
		t.Fatal("second restore work lock entered while held")
	case <-time.After(50 * time.Millisecond):
	}
	workUnlock()
	select {
	case second := <-done:
		second()
	case <-time.After(2 * time.Second):
		t.Fatal("restore work lock was not released")
	}
}
