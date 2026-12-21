package guiapp

import (
	"log"
	"os"
	goruntime "runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/modelmanager"
)

// Idle memory release.
//
// Every modelmanager unload already runs ReleaseMemory, which drops the
// registered scratch arenas and returns freed heap pages to the OS. What that
// does not cover is the transient garbage the Go GC caches in the heap while
// the app works — agent loop buffers, IM payloads, UI-bound strings — and
// which inflates RSS for hours after the work finished. This releaser runs a
// single release pass once the app has been idle for idleMemIdleFor, so the
// resident set actually falls when the user walks away instead of only when
// a model unloads.
//
// Disable with MACLAW_IDLE_MEM_RELEASE=off.
const (
	idleMemCheckInterval    = 60 * time.Second
	idleMemIdleFor          = 10 * time.Minute
	idleMemReclaimThreshold = 64 << 20 // 64 MiB of reclaimable idle heap spans

	defaultSoftMemLimitMiB    = 2048
	defaultSoftMemLimitMinMiB = 512
	defaultSoftMemLimitLowMax = 1536
	highRAMThresholdBytes     = 8 << 30 // 8 GiB
)

var idleMemReleaseOnce sync.Once

// resolveMemoryLimitMB computes the Go soft heap cap in MiB.
//
// Precedence:
//  1. Explicit MACLAW_GO_MEMLIMIT_MB:
//     - "off" / "false" / "no" / "none" / "0" / "-1" disables the soft cap.
//     - Positive integer uses that exact MiB limit.
//  2. Explicit Go runtime GOMEMLIMIT (when MACLAW_GO_MEMLIMIT_MB is unset):
//     - Leave Go's runtime GOMEMLIMIT untouched rather than overwriting it.
//  3. Unset / empty:
//     - >= 8 GiB physical RAM -> 2048 MiB.
//     - < 8 GiB physical RAM  -> clamp(totalRAM/4, 512 MiB, 1536 MiB).
//     - Unknown RAM           -> 2048 MiB.
func resolveMemoryLimitMB(envVal, goMemLimitEnv string, totalRAMBytes uint64, hasRAM bool) (int, string) {
	raw := strings.TrimSpace(envVal)
	if raw != "" {
		switch strings.ToLower(raw) {
		case "off", "false", "no", "none", "0", "-1":
			return 0, "disabled"
		}
		if mb, err := strconv.Atoi(raw); err == nil {
			if mb <= 0 {
				return 0, "disabled"
			}
			return mb, "env"
		}
		// Unparseable override falls through to the safe default rather than
		// leaving the heap completely unbounded.
	} else if strings.TrimSpace(goMemLimitEnv) != "" {
		return 0, "gomemlimit"
	}
	if hasRAM && totalRAMBytes > 0 {
		if totalRAMBytes >= highRAMThresholdBytes {
			return defaultSoftMemLimitMiB, "default"
		}
		quarterMiB := int((totalRAMBytes / 4) >> 20)
		if quarterMiB < defaultSoftMemLimitMinMiB {
			return defaultSoftMemLimitMinMiB, "default"
		}
		if quarterMiB > defaultSoftMemLimitLowMax {
			return defaultSoftMemLimitLowMax, "default"
		}
		return quarterMiB, "default"
	}
	return defaultSoftMemLimitMiB, "default"
}

// applyMemoryLimit sets a soft Go heap cap via debug.SetMemoryLimit so the GC
// collects earlier instead of letting the heap double freely on a memory-heavy
// desktop session. MACLAW_GO_MEMLIMIT_MB overrides the default (positive MiB to
// pin a custom cap, or "off"/"0"/"-1" to leave Go's runtime default). If
// MACLAW_GO_MEMLIMIT_MB is unset and GOMEMLIMIT is set, Go's own GOMEMLIMIT is
// preserved.
func applyMemoryLimit() {
	totalRAM, hasRAM := totalPhysicalMemoryBytes()
	goMemLimit := os.Getenv("GOMEMLIMIT")
	mb, source := resolveMemoryLimitMB(os.Getenv("MACLAW_GO_MEMLIMIT_MB"), goMemLimit, totalRAM, hasRAM)
	if mb <= 0 {
		if source == "gomemlimit" {
			log.Printf("[mem] soft heap limit managed by GOMEMLIMIT=%s", strings.TrimSpace(goMemLimit))
		} else {
			log.Printf("[mem] soft heap limit disabled (%s)", source)
		}
		return
	}
	debug.SetMemoryLimit(int64(mb) << 20)
	log.Printf("[mem] soft heap limit set to %d MiB (%s)", mb, source)
}

// startIdleMemoryReleaser begins the idle-release loop. Safe to call once at
// startup; repeated calls are no-ops.
func startIdleMemoryReleaser() {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("MACLAW_IDLE_MEM_RELEASE"))) {
	case "off", "0", "false", "no":
		return
	}
	idleMemReleaseOnce.Do(func() {
		go idleMemoryReleaseLoop()
	})
}

type idleMemoryReleaseState struct {
	idleSince        time.Time
	lastReleaseAt    time.Time
	releasedThisIdle bool
}

// needsMemStats reports whether shouldRelease will inspect MemStats on this
// tick. Avoiding runtime.ReadMemStats during the cooldown window eliminates
// unnecessary stop-the-world pauses every 60 seconds while idle.
func (s *idleMemoryReleaseState) needsMemStats(now time.Time, llmBusy bool) bool {
	if llmBusy || !s.releasedThisIdle || s.idleSince.IsZero() {
		return false
	}
	if now.Sub(s.idleSince) < idleMemIdleFor {
		return false
	}
	return s.lastReleaseAt.IsZero() || now.Sub(s.lastReleaseAt) >= idleMemIdleFor
}

// shouldRelease decides whether to run a memory release pass at now.
//
// The first pass runs once the app has been LLM-idle for idleMemIdleFor.
// Subsequent passes while still LLM-idle run only if at least idleMemIdleFor
// has elapsed since the previous release AND the Go heap holds at least
// idleMemReclaimThreshold of unreleased idle spans (covering non-LLM spikes
// such as file companion, indexing, Hub sync, or UI queries).
func (s *idleMemoryReleaseState) shouldRelease(now time.Time, llmBusy bool, stats goruntime.MemStats) bool {
	if llmBusy {
		s.idleSince = time.Time{}
		s.releasedThisIdle = false
		return false
	}
	if s.idleSince.IsZero() {
		s.idleSince = now
		return false
	}
	if now.Sub(s.idleSince) < idleMemIdleFor {
		return false
	}
	if !s.releasedThisIdle {
		s.releasedThisIdle = true
		s.lastReleaseAt = now
		return true
	}
	if !s.lastReleaseAt.IsZero() && now.Sub(s.lastReleaseAt) < idleMemIdleFor {
		return false
	}
	if stats.HeapIdle > stats.HeapReleased && stats.HeapIdle-stats.HeapReleased >= idleMemReclaimThreshold {
		s.lastReleaseAt = now
		return true
	}
	return false
}

func idleMemoryReleaseLoop() {
	ticker := time.NewTicker(idleMemCheckInterval)
	defer ticker.Stop()
	var state idleMemoryReleaseState
	for range ticker.C {
		now := time.Now()
		var before goruntime.MemStats
		busy := globalLLMScheduler.anyLLMBusy()
		if state.needsMemStats(now, busy) {
			goruntime.ReadMemStats(&before)
		}
		if !state.shouldRelease(now, busy, before) {
			continue
		}
		if before.HeapAlloc == 0 && before.Sys == 0 {
			goruntime.ReadMemStats(&before)
		}
		t0 := time.Now()
		modelmanager.ReleaseMemory()
		var after goruntime.MemStats
		goruntime.ReadMemStats(&after)
		log.Printf("[mem] idle release: heap=%dMiB->%dMiB sys=%dMiB->%dMiB in %v",
			bytesToMiB(before.HeapAlloc), bytesToMiB(after.HeapAlloc),
			bytesToMiB(before.Sys), bytesToMiB(after.Sys), time.Since(t0))
	}
}
