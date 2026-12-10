package user

import (
	"sync"
	"time"
)

// SyncState is the runtime state of the cross-device profile sync.
//
// 画像是「看不见的子系统」：owner 隔离、跨端合并、每日总闸三处出问题时
// 用户和运维都看不见 —— doctor 读这份状态（§18.2）。
type SyncState struct {
	// ProfileExists says whether a profile document is known on this device.
	ProfileExists bool
	// Dimensions is how many dimensions currently carry a value.
	Dimensions int
	// Expired is how many dimensions are past their TTL.
	Expired int
	// LastPushAt / LastPullAt / LastSyncAt are the last sync moments.
	LastPushAt time.Time
	LastPullAt time.Time
	LastSyncAt time.Time
	// HubReachable says whether the last sync attempt reached the Hub.
	HubReachable bool
	// ModelCallsToday is how many model calls the account used today.
	ModelCallsToday int
	// LastError is the most recent sync failure reason.
	LastError string
	// LastRevision is the revision of the last synced document.
	LastRevision string
}

var syncStateStore struct {
	mu    sync.Mutex
	state SyncState
}

// UpdateSyncState mutates the runtime sync state under a lock.
func UpdateSyncState(mutate func(*SyncState)) {
	if mutate == nil {
		return
	}
	syncStateStore.mu.Lock()
	defer syncStateStore.mu.Unlock()
	mutate(&syncStateStore.state)
}

// CurrentSyncState returns a copy of the runtime sync state.
func CurrentSyncState() SyncState {
	syncStateStore.mu.Lock()
	defer syncStateStore.mu.Unlock()
	return syncStateStore.state
}

// ResetSyncState clears the runtime sync state (tests, data dir change).
func ResetSyncState() {
	syncStateStore.mu.Lock()
	defer syncStateStore.mu.Unlock()
	syncStateStore.state = SyncState{}
}
