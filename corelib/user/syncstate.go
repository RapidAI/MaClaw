package user

import (
	"strings"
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
	// DimensionNames are the dimensions that carry a value, in table order.
	//
	// 光有「几个维度」看不出画像里有什么 —— 核对面要认得出「雷区那一维在
	// 不在」（§19.43 步骤 1）。
	DimensionNames []string
	// ProfileReadError is why the local profile store could not be read.
	//
	// **空 = 读到了（或压根没有存储）**。非空 = 存储在，但读不动：库损坏、
	// 被独占锁、数据目录读不了。
	//
	// 这一条存在的理由：doctor 以前把「读不动」报成「画像存在=否」，
	// 运维朝「为什么没采到」的方向查，而真相是「存储要修」（§19.69）。
	ProfileReadError string
	// RuntimeObserved says this process actually observed the profile's
	// runtime state.
	//
	// **另一个进程里它是 false**：`maclaw-cli doctor` 与 GUI 是两个进程，
	// 运行期状态不共享。不说清楚的话，CLI 会把「本进程没看见」显示成
	// 「没有画像」「Hub 不通」—— 那两句话都是假的（§19.43 步骤 1 指定的
	// 核对面就是 CLI）。
	RuntimeObserved bool
	// LastPushAt / LastPullAt / LastSyncAt are the last sync moments.
	LastPushAt time.Time
	LastPullAt time.Time
	LastSyncAt time.Time
	// HubReachable says whether the last sync attempt reached the Hub.
	HubReachable bool
	// ModelCallsToday is how many model calls the account used today.
	ModelCallsToday int
	// ModelCallsDay is the UTC day that count belongs to.
	//
	// 跨零点要能认出「昨天那个数」：只存一个数的话，昨天用满 9 次，今天诊断
	// 里还显示 9 次 —— 而 §18.2 的反馈回路说的是**今天**用了几次。
	ModelCallsDay string
	// LastError is the most recent sync failure reason.
	LastError string
	// LastRevision is the revision of the last synced document.
	LastRevision string
	// PendingPush says the device holds profile changes that have not
	// reached the Hub yet.
	//
	// 静默最坏：推失败了没人知道，这台机器的画像就停在半路上 —— 而用户
	// 以为它已经上云了（§18.2：画像是看不见的子系统）。
	PendingPush bool
	// ShadowEvents is how many shadow comparison records were persisted.
	// 切 on 之前靠它判断「shadow 跑够时间了没有」（§17.1）。
	ShadowEvents int
	// ShadowLastAt / ShadowLastKind describe the newest persisted record.
	ShadowLastAt   time.Time
	ShadowLastKind string
	// ShadowLastError is why the newest record could not be persisted.
	//
	// 静默失败最坏：计数停在 0，运维分不清「shadow 没跑过」与「日志写不进去」
	// —— 而切 on 的判据正是这个计数（§17.1）。
	ShadowLastError string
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

// ProfileCallDay returns the UTC day key the daily model call budget uses.
//
// 账号级计数存在 Hub 上，Hub 用的也是这个口径（Hub 的 `profileBudgetDay`）。
func ProfileCallDay(now time.Time) string {
	return now.UTC().Format("2006-01-02")
}

// ModelCallsTodayCount 返回这个账号**今天**用掉了几份额度。
//
// 计数带日子：昨天的数今天不算数（跨零点清零）。日子对不上时返回 0 ——
// 调用方（doctor）会退回本机计数。
func (s SyncState) ModelCallsTodayCount(now time.Time) int {
	day := strings.TrimSpace(s.ModelCallsDay)
	if day != "" && day != ProfileCallDay(now) {
		return 0
	}
	return s.ModelCallsToday
}

// ResetSyncState clears the runtime sync state (tests, data dir change).
func ResetSyncState() {
	syncStateStore.mu.Lock()
	defer syncStateStore.mu.Unlock()
	syncStateStore.state = SyncState{}
}
