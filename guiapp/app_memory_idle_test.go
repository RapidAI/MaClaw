package guiapp

import (
	goruntime "runtime"
	"testing"
	"time"
)

func TestResolveMemoryLimitMB(t *testing.T) {
	const gib = uint64(1 << 30)
	cases := []struct {
		name       string
		env        string
		goMemLimit string
		totalRAM   uint64
		hasRAM     bool
		wantMB     int
		wantSource string
	}{
		{"unset_16gib", "", "", 16 * gib, true, defaultSoftMemLimitMiB, "default"},
		{"unset_8gib", "", "", 8 * gib, true, defaultSoftMemLimitMiB, "default"},
		{"unset_6gib", "", "", 6 * gib, true, 1536, "default"},
		{"unset_4gib", "", "", 4 * gib, true, 1024, "default"},
		{"unset_1gib_floor", "", "", 1 * gib, true, defaultSoftMemLimitMinMiB, "default"},
		{"unset_unknown_ram", "", "", 0, false, defaultSoftMemLimitMiB, "default"},
		{"gomemlimit_respected", "", "1500MiB", 16 * gib, true, 0, "gomemlimit"},
		{"env_override", "3072", "", 16 * gib, true, 3072, "env"},
		{"env_overrides_gomemlimit", "3072", "1500MiB", 16 * gib, true, 3072, "env"},
		{"env_off", "off", "", 16 * gib, true, 0, "disabled"},
		{"env_off_overrides_gomemlimit", "off", "1500MiB", 16 * gib, true, 0, "disabled"},
		{"env_zero", "0", "", 16 * gib, true, 0, "disabled"},
		{"env_negative", "-1", "", 16 * gib, true, 0, "disabled"},
		{"env_invalid_falls_back", "abc", "", 16 * gib, true, defaultSoftMemLimitMiB, "default"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotMB, gotSource := resolveMemoryLimitMB(tc.env, tc.goMemLimit, tc.totalRAM, tc.hasRAM)
			if gotMB != tc.wantMB || gotSource != tc.wantSource {
				t.Fatalf("resolveMemoryLimitMB(%q, %q, %d, %v) = (%d, %q), want (%d, %q)",
					tc.env, tc.goMemLimit, tc.totalRAM, tc.hasRAM, gotMB, gotSource, tc.wantMB, tc.wantSource)
			}
		})
	}
}

func TestIdleMemoryReleaseStateRetriggersOnNonLLMHeapGrowth(t *testing.T) {
	var state idleMemoryReleaseState
	t0 := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)

	// First idle tick records idleSince without releasing yet or needing MemStats.
	if state.needsMemStats(t0, false) {
		t.Fatal("should not need MemStats before first release")
	}
	if state.shouldRelease(t0, false, goruntime.MemStats{}) {
		t.Fatal("released immediately on first idle tick")
	}
	// Before idleMemIdleFor elapses: still no release.
	if state.needsMemStats(t0.Add(idleMemIdleFor-time.Second), false) {
		t.Fatal("should not need MemStats before first release fires")
	}
	if state.shouldRelease(t0.Add(idleMemIdleFor-time.Second), false, goruntime.MemStats{}) {
		t.Fatal("released before idleMemIdleFor")
	}
	// At idleMemIdleFor: first release fires.
	t1 := t0.Add(idleMemIdleFor)
	if !state.shouldRelease(t1, false, goruntime.MemStats{}) {
		t.Fatal("expected first idle release at idleMemIdleFor")
	}
	// During cooldown: should NOT trigger STW ReadMemStats.
	if state.needsMemStats(t1.Add(time.Minute), false) {
		t.Fatal("should not need MemStats during release cooldown")
	}
	if state.needsMemStats(t1.Add(idleMemIdleFor-time.Second), false) {
		t.Fatal("should not need MemStats just before cooldown elapses")
	}
	// Once cooldown elapses: needsMemStats becomes true (unless busy).
	if !state.needsMemStats(t1.Add(idleMemIdleFor), false) {
		t.Fatal("expected needsMemStats to be true once cooldown elapses")
	}
	if state.needsMemStats(t1.Add(idleMemIdleFor), true) {
		t.Fatal("should not need MemStats while LLM is busy")
	}
	// Immediately after cooldown with low reclaimable heap: no release.
	smallIdle := goruntime.MemStats{HeapIdle: 32 << 20, HeapReleased: 16 << 20}
	if state.shouldRelease(t1.Add(idleMemIdleFor), false, smallIdle) {
		t.Fatal("released again when reclaimable idle heap is below threshold")
	}
	// Large non-LLM heap spike before cooldown elapses: wait for cooldown.
	bigIdle := goruntime.MemStats{HeapIdle: 200 << 20, HeapReleased: 20 << 20}
	if state.shouldRelease(t1.Add(idleMemIdleFor-time.Second), false, bigIdle) {
		t.Fatal("released again before cooldown elapsed")
	}
	// After cooldown with >= 64 MiB reclaimable idle heap: re-triggers!
	t2 := t1.Add(idleMemIdleFor)
	if !state.shouldRelease(t2, false, bigIdle) {
		t.Fatal("expected idle release to re-trigger on non-LLM heap growth")
	}
	// Busy resets idle tracking cleanly.
	if state.shouldRelease(t2.Add(time.Minute), true, bigIdle) {
		t.Fatal("released while LLM is busy")
	}
	if !state.idleSince.IsZero() || state.releasedThisIdle {
		t.Fatal("busy tick did not reset idle state")
	}
}
