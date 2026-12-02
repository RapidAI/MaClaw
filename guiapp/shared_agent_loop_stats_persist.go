package guiapp

// Durable shared/legacy loop outcome counters under
// ~/.maclaw/stats/shared_loop_outcomes.json. Canary evidence must survive GUI
// restarts or every reboot silently zeroes the rollout signal. Mirrors the
// host-pid slot pattern of corelib/llm/cost_persist.go: each process writes
// its own instance slot; readers sum slots for the fleet view.

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/maclawpath"
)

// SharedLoopOutcomeDiskFile is the on-disk shape.
type SharedLoopOutcomeDiskFile struct {
	Instances map[string]SharedLoopOutcomeSlot `json:"instances,omitempty"`
	UpdatedAt string                           `json:"updated_at,omitempty"`
}

// SharedLoopOutcomeSlot is one process's cumulative contribution.
type SharedLoopOutcomeSlot struct {
	SharedTurns     int64            `json:"shared_turns,omitempty"`
	SharedSuccess   int64            `json:"shared_success,omitempty"`
	SharedError     int64            `json:"shared_error,omitempty"`
	SharedCancelled int64            `json:"shared_cancelled,omitempty"`
	LegacyTurns     int64            `json:"legacy_turns,omitempty"`
	SkipCanary      int64            `json:"skip_canary,omitempty"`
	SkipIneligible  int64            `json:"skip_ineligible,omitempty"`
	ShadowEligible  int64            `json:"shadow_eligible,omitempty"`
	SkipByReason    map[string]int64 `json:"skip_by_reason,omitempty"`
	UpdatedAt       string           `json:"updated_at,omitempty"`
}

// SharedLoopOutcomeFleetView is the summed cross-instance view.
type SharedLoopOutcomeFleetView struct {
	SharedTurns     int64            `json:"shared_turns"`
	SharedSuccess   int64            `json:"shared_success"`
	SharedError     int64            `json:"shared_error"`
	SharedCancelled int64            `json:"shared_cancelled"`
	LegacyTurns     int64            `json:"legacy_turns"`
	SkipCanary      int64            `json:"skip_canary"`
	SkipIneligible  int64            `json:"skip_ineligible"`
	ShadowEligible  int64            `json:"shadow_eligible"`
	SkipByReason    map[string]int64 `json:"skip_by_reason,omitempty"`
	Instances       int              `json:"instances"`
	Path            string           `json:"path,omitempty"`
}

// SharedLoopOutcomeStatsPath is the durable outcomes file.
func SharedLoopOutcomeStatsPath() string {
	return filepath.Join(maclawpath.DataDir(), "stats", "shared_loop_outcomes.json")
}

var (
	sharedLoopSlotOnce sync.Once
	sharedLoopSlotID   string

	sharedLoopPersistMu     sync.Mutex
	sharedLoopPersistTimer  *time.Timer
	sharedLoopPersistDirty  bool
	sharedLoopOutcomeFileMu sync.Mutex
)

func sharedLoopInstanceSlot() string {
	sharedLoopSlotOnce.Do(func() {
		host, err := os.Hostname()
		if err != nil || host == "" {
			host = "unknown-host"
		}
		sharedLoopSlotID = fmt.Sprintf("%s-%d", host, os.Getpid())
	})
	return sharedLoopSlotID
}

// snapshotProcessSlot copies the process-local counters into a slot.
func snapshotProcessSlot() SharedLoopOutcomeSlot {
	slot := SharedLoopOutcomeSlot{
		SharedTurns:     processSharedLoopStats.sharedTurns.Load(),
		SharedSuccess:   processSharedLoopStats.sharedSuccess.Load(),
		SharedError:     processSharedLoopStats.sharedError.Load(),
		SharedCancelled: processSharedLoopStats.sharedCancelled.Load(),
		LegacyTurns:     processSharedLoopStats.legacyTurns.Load(),
		SkipCanary:      processSharedLoopStats.skipCanary.Load(),
		SkipIneligible:  processSharedLoopStats.skipIneligible.Load(),
		ShadowEligible:  processSharedLoopStats.shadowEligible.Load(),
		UpdatedAt:       time.Now().UTC().Format(time.RFC3339),
	}
	processSharedLoopStats.mu.Lock()
	if len(processSharedLoopStats.skipByReason) > 0 {
		slot.SkipByReason = make(map[string]int64, len(processSharedLoopStats.skipByReason))
		for k, v := range processSharedLoopStats.skipByReason {
			slot.SkipByReason[k] = v
		}
	}
	processSharedLoopStats.mu.Unlock()
	return slot
}

// scheduleSharedLoopOutcomePersist debounce-writes this process's slot.
func scheduleSharedLoopOutcomePersist() {
	sharedLoopPersistMu.Lock()
	sharedLoopPersistDirty = true
	if sharedLoopPersistTimer != nil {
		sharedLoopPersistMu.Unlock()
		return
	}
	sharedLoopPersistTimer = time.AfterFunc(800*time.Millisecond, flushSharedLoopOutcomePersist)
	sharedLoopPersistMu.Unlock()
}

func flushSharedLoopOutcomePersist() {
	sharedLoopPersistMu.Lock()
	sharedLoopPersistTimer = nil
	dirty := sharedLoopPersistDirty
	sharedLoopPersistDirty = false
	sharedLoopPersistMu.Unlock()
	if !dirty {
		return
	}
	if err := writeSharedLoopOutcomeSlot(snapshotProcessSlot()); err != nil {
		log.Printf("[shared-loop] outcome persist failed: %v", err)
	}
}

// writeSharedLoopOutcomeSlot RMWs the disk file for this process's slot.
func writeSharedLoopOutcomeSlot(slot SharedLoopOutcomeSlot) error {
	sharedLoopOutcomeFileMu.Lock()
	defer sharedLoopOutcomeFileMu.Unlock()
	path := SharedLoopOutcomeStatsPath()
	disk := SharedLoopOutcomeDiskFile{}
	if raw, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(raw, &disk)
	}
	if disk.Instances == nil {
		disk.Instances = make(map[string]SharedLoopOutcomeSlot)
	}
	// Merge skip reasons: the slot snapshot is process-cumulative, so replace
	// scalars outright but union-replace the map as a whole (same lifetime).
	disk.Instances[sharedLoopInstanceSlot()] = slot
	disk.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	raw, err := json.Marshal(disk)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// LoadSharedLoopOutcomeFleet sums all instance slots from disk.
func LoadSharedLoopOutcomeFleet() SharedLoopOutcomeFleetView {
	path := SharedLoopOutcomeStatsPath()
	view := SharedLoopOutcomeFleetView{Path: path}
	raw, err := os.ReadFile(path)
	if err != nil {
		return view
	}
	disk := SharedLoopOutcomeDiskFile{}
	if err := json.Unmarshal(raw, &disk); err != nil {
		return view
	}
	merged := make(map[string]int64)
	for _, slot := range disk.Instances {
		view.SharedTurns += slot.SharedTurns
		view.SharedSuccess += slot.SharedSuccess
		view.SharedError += slot.SharedError
		view.SharedCancelled += slot.SharedCancelled
		view.LegacyTurns += slot.LegacyTurns
		view.SkipCanary += slot.SkipCanary
		view.SkipIneligible += slot.SkipIneligible
		view.ShadowEligible += slot.ShadowEligible
		for k, v := range slot.SkipByReason {
			merged[k] += v
		}
		view.Instances++
	}
	if len(merged) > 0 {
		view.SkipByReason = merged
	}
	return view
}
