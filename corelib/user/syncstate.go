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
// ProfilePresence 说一个 owner 的画像在哪儿。
//
// 「画像存在」由两半组成：Hub 上有一份（拉回来过/看得到）与本机有一份。
// 任何一半都算「存在」（§14.5 层 2 的前提是「Hub 上有，本机读不到」）。
//
// 两半分开记不是为了好看：**只有分开才能复位** —— 合成一个布尔就再也分不清
// 「Hub 上那份还在」与「本机那份还在」，删掉哪一份都复位不了（§19.93）。
type ProfilePresence struct {
	// Local says this device holds a profile with content for that owner.
	Local bool
	// Hub says the Hub holds a profile document for that owner.
	Hub bool
}

// Exists says the profile exists for that owner (either half).
func (p ProfilePresence) Exists() bool {
	return p.Local || p.Hub
}

type SyncState struct {
	// ProfileOwners says, per owner, where that owner's profile is known to be.
	//
	// 画像是**按 owner 隔离**的（§12.1），「画像存在」也就不是一个全局布尔：
	// 以前那个全局位有两个毛病 —— 任一 owner 拉回来一份就把全局置真（A 身份在
	// Hub 上有画像，被说成「桌面主助手有画像」），而且**永不复位**（Hub 上那份
	// 删掉了也还当真）。欢迎页层 2 与诊断的「画像存在」都读它（§19.93）。
	ProfileOwners map[string]ProfilePresence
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

// ProfilePresenceFor 返回这个 owner 的画像在哪儿。
func (s SyncState) ProfilePresenceFor(ownerID string) ProfilePresence {
	return s.ProfileOwners[NormalizeOwnerID(ownerID)]
}

// ProfileExistsFor 说这个 owner 的画像是否存在（Hub 那半或本机那半）。
func (s SyncState) ProfileExistsFor(ownerID string) bool {
	return s.ProfilePresenceFor(ownerID).Exists()
}

// SetProfileLocal 记下「本机有没有这个 owner 的画像」。
func (s *SyncState) SetProfileLocal(ownerID string, exists bool) {
	s.setProfilePresence(ownerID, func(p *ProfilePresence) { p.Local = exists })
}

// SetProfileHub 记下「Hub 上有没有这个 owner 的画像」。
func (s *SyncState) SetProfileHub(ownerID string, exists bool) {
	s.setProfilePresence(ownerID, func(p *ProfilePresence) { p.Hub = exists })
}

// setProfilePresence 改一份画像存在性，**换新 map**（不原地改）。
//
// 这份状态是按值拷出去的（CurrentSyncState 返回副本）：原地改 map 的话，
// 之前拿到的副本会跟着变 —— 那份副本可能正在别的 goroutine 里读。
func (s *SyncState) setProfilePresence(ownerID string, mutate func(*ProfilePresence)) {
	ownerID = NormalizeOwnerID(ownerID)
	next := make(map[string]ProfilePresence, len(s.ProfileOwners)+1)
	for key, presence := range s.ProfileOwners {
		next[key] = presence
	}
	presence := next[ownerID]
	mutate(&presence)
	next[ownerID] = presence
	s.ProfileOwners = next
}

// ProfileCallDay returns the calendar day key (YYYY-MM-DD) the daily model call
// budget uses.
//
// 口径按调用方传入时间的自然日（本机运行传 `time.Now()` 即用户所在时区自然日；
// 测试传指定时区 `time.Date` 时亦保持确定性）。与 Hub 同步时客户端一并传给
// `POST /api/profile/budget` 和 `GET /api/profile/status?day=...`，Hub 在 ±1 天
// 校验窗内采信，两端对齐自然日零点重置。
func ProfileCallDay(now time.Time) string {
	return now.Format("2006-01-02")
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
