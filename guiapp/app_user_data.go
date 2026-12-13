package guiapp

// 设置页的「用户数据」面：用户画像的查看与清除。
//
// 画像是**私有用户数据**（§4.5）：用户有权看见它，也有权删掉它。以前 GUI
// 里只有 System Doctor 能看到画像，那是给运维看的诊断口径 —— 不是给人看的
// 「机器现在怎么理解我」。用户看不懂的那份画像，也就谈不上「我同意它这么
// 理解我」。

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/memory"
	"github.com/RapidAI/CodeClaw/corelib/user"
)

// UserProfileDimensionView 是一条画像维度的展示形态。
type UserProfileDimensionView struct {
	// Name 是存储维度的规范名（SQLite 里就是这个名字）。
	Name string `json:"name"`
	// Label 是这一维的口径名（维度表里的中文名）。
	Label string `json:"label"`
	// Value 是这一维读起来的样子（多值维度用顿号连起来）。
	Value string `json:"value"`
	// Values 是多值维度的取值集合（单值维度为空数组）。
	Values []string `json:"values"`
	// MultiValue 表示该维度是否支持多值（前端用于渲染单条可删除标签，如雷区）。
	MultiValue bool `json:"multi_value"`
	// Confidence 是置信度 [0,1]。
	Confidence float64 `json:"confidence"`
	// UserConfirmed 表示这条是用户亲口说的（永不被自动推断覆盖、不过期）。
	UserConfirmed bool `json:"user_confirmed"`
	// Expired 表示这条已过期（值仍在，只是不再进提示词，§15.3）。
	Expired bool `json:"expired"`
	// UpdatedAt 是这条结论最后一次变化的时刻（RFC3339；没有结论时为空）。
	UpdatedAt string `json:"updated_at"`
	// HasValue 表示这一维现在有取值。
	HasValue bool `json:"has_value"`
	// Cleared 表示用户删过这一维（值与证据都清了，删除这件事跟着画像走）。
	Cleared bool `json:"cleared"`
}

// UserProfileSnapshot 是设置页看到的画像实况。
type UserProfileSnapshot struct {
	// OwnerID 是这份画像的主人（桌面主助手 = desktop-user）。
	OwnerID string `json:"owner_id"`
	// Mode 是画像总开关：off / shadow / on（§18.1）。
	Mode string `json:"mode"`
	// ModeFromEnv 表示当前模式由环境变量 MACLAW_PROFILE 强制指定。
	ModeFromEnv bool `json:"mode_from_env,omitempty"`
	// StorePath 是画像存储文件在本机的位置。
	StorePath string `json:"store_path"`
	// Exists 表示本机确实有一份画像存储。
	Exists bool `json:"exists"`
	// Dimensions 是全部存储维度（有值的与没值的都列出来，好让人看见缺哪几维）。
	Dimensions []UserProfileDimensionView `json:"dimensions"`
	// Filled 是有取值的维度条数。
	Filled int `json:"filled"`
	// Expired 是其中已过期的条数（过期仍算有值，§15.3）。
	Expired int `json:"expired"`
	// ReadError 是读不动画像时的原因（空串 = 读到了或确实没有）。
	ReadError string `json:"read_error"`
	// HubStatus 说明云端那份的处置情况：off / pending / synced / error。
	//
	// **结构化而不是一句话**：前端要按当前界面语言把这句话说出来，后端只
	// 报事实（§18.2：画像是看不见的子系统，用户刚点完「清除」时最想知道
	// 的就是「云端那份删掉了没有」）。
	HubStatus string `json:"hub_status"`
	// HubError 是 HubStatus 为 error 时的原因。
	HubError string `json:"hub_error"`
}

// UserProfileSnapshot 读出当前用户的画像实况，供设置页展示。
//
// **只读**：内存里已经加载了一份就用它（那是新鲜的：刚纠正过、还没落盘的那
// 一维也要看得见）；没有就只读磁盘上那份 —— 存储不在就当「没有画像」，读不动
// 就报出原因（§19.69）。绝不因为用户看了一眼设置页就在他的 data 目录里凭空
// 造出一份画像出来（§19.61）。
func (a *App) UserProfileSnapshot() (UserProfileSnapshot, error) {
	if a == nil {
		return UserProfileSnapshot{}, fmt.Errorf("app unavailable")
	}
	ownerID := desktopUserID
	snapshot := UserProfileSnapshot{
		OwnerID:     ownerID,
		Mode:        user.ResolveProfileMode(),
		ModeFromEnv: user.ProfileModeFromEnv(),
		StorePath:   userProfileStorePath(a.userModelPath()),
		Dimensions:  []UserProfileDimensionView{},
	}
	profile, ok, readErr := a.userProfileForRead(ownerID)
	if readErr != nil {
		// 「读不动」与「没有画像」要分开说：说成同一句的话，运维看到
		// 「没有画像」会去找「为什么没采到」，而真相是「存储坏了，要修存储」。
		snapshot.ReadError = readErr.Error()
	}
	snapshot.Exists = ok

	now := time.Now()
	for _, name := range user.DimensionNames {
		dim, found := user.ProfileDimension(profile, name)
		if !found {
			continue
		}
		view := UserProfileDimensionView{
			Name:          name,
			Label:         user.DimensionLabel(name),
			Value:         dim.DisplayValue(),
			Values:        dim.Values,
			MultiValue:    user.IsMultiDimension(name),
			Confidence:    dim.Confidence,
			UserConfirmed: dim.UserConfirmed,
			Expired:       dim.IsExpired(now, user.DimensionTTL(name)),
			HasValue:      strings.TrimSpace(dim.DisplayValue()) != "",
			Cleared:       dim.ClearedAt != nil,
		}
		if len(view.Values) == 0 && view.HasValue {
			view.Values = []string{strings.TrimSpace(dim.Value)}
		}
		if !dim.UpdatedAt.IsZero() {
			view.UpdatedAt = dim.UpdatedAt.Format(time.RFC3339)
		}
		if view.HasValue {
			snapshot.Filled++
			if view.Expired {
				snapshot.Expired++
			}
		}
		snapshot.Dimensions = append(snapshot.Dimensions, view)
	}
	snapshot.HubStatus, snapshot.HubError = userProfileHubStatus()
	return snapshot, nil
}

// userProfileHubStatus 报云端那份的处置情况。
//
// 走运行期的同步状态（§18.2）：那是同步那条路自己写的记账，不用这份代码
// 再记一遍 —— 两处各记一份迟早漂，漂了用户看到的还是「同步成功」。
func userProfileHubStatus() (string, string) {
	state := user.CurrentSyncState()
	switch {
	case state.LastError != "":
		return "error", state.LastError
	case state.PendingPush:
		return "pending", ""
	case !state.LastPushAt.IsZero():
		return "synced", ""
	default:
		return "", ""
	}
}

// SetUserProfileMode 持久化切换用户画像运行模式（on / shadow / off）。
// 若环境变量 MACLAW_PROFILE 已显式设置，则返回错误（运维硬开关优先级更高）。
func (a *App) SetUserProfileMode(mode string) (UserProfileSnapshot, error) {
	if a == nil {
		return UserProfileSnapshot{}, fmt.Errorf("app unavailable")
	}
	if user.ProfileModeFromEnv() {
		return UserProfileSnapshot{}, fmt.Errorf("MACLAW_PROFILE environment variable overrides this setting")
	}
	normalized := strings.ToLower(strings.TrimSpace(mode))
	switch normalized {
	case user.ProfileModeOn, user.ProfileModeShadow, user.ProfileModeOff:
	default:
		return UserProfileSnapshot{}, fmt.Errorf("invalid profile mode: %s", strings.TrimSpace(mode))
	}
	if _, err := a.PatchConfigFields(map[string]interface{}{"user_profile_mode": normalized}); err != nil {
		return UserProfileSnapshot{}, fmt.Errorf("save config: %w", err)
	}
	user.SetConfiguredProfileMode(normalized)
	a.syncProfileState(desktopUserID)
	if normalized != user.ProfileModeOff {
		a.PullProfileInBackground(desktopUserID)
		// off 期间积压在磁盘上的批量观察要在切回采集模式后立刻抽一遍，
		// 不能等用户再聊满 10 轮才触发（§18.1：切回后照旧能被抽出来）。
		go func() {
			defer func() {
				if r := recover(); r != nil {
					fmt.Printf("[profile] mode-switch flush panicked: %v\n", r)
				}
			}()
			if _, err := a.flushEvidenceBatch(desktopUserID, a.profileEvidenceSummarizer(desktopUserID)); err != nil {
				fmt.Printf("[profile] mode-switch flush failed: %v\n", err)
			}
		}()
	}
	a.notifyProfileConsumersChanged()
	return a.UserProfileSnapshot()
}

// ClearUserProfile 清空当前用户的画像，并返回清空后的实况。
//
// **删除要留痕**（§4.5）：值与证据都清掉，但记下删除时刻（ClearedAt）。没有
// 这个标记的话，「用户删了」与「这台机器从来没有过这一维」在云端文档里分不
// 开 —— 用户在这台机器上删掉的偏好，在另一台机器上拉回来时原封不动。
//
// 删除也要跟着画像走：本机清空之后要把「删过」推上去，否则用户等于没删
// （§4.5）。推送是**软失败** —— Hub 不通、断网都不挡「本机已经删干净了」，
// 只是要让人看见云端那份还没跟上（§4.4）。
func (a *App) ClearUserProfile() (UserProfileSnapshot, error) {
	if a == nil {
		return UserProfileSnapshot{}, fmt.Errorf("app unavailable")
	}
	ownerID := desktopUserID
	mode := user.ResolveProfileMode()
	model := a.loadedUserModelForOwner(ownerID)
	if model == nil {
		// 存储不在 = 本机没有画像可清。**不因为用户点了一次「清除」就凭空
		// 造一份出来**（§19.61）；off 模式下画像一个字都不写，这条红线更不能
		// 破。
		if mode == user.ProfileModeOff {
			if _, ok, err := user.LocalProfileSnapshot(a.userModelPath(), ownerID); err != nil {
				return UserProfileSnapshot{}, err
			} else if !ok {
				// 本机没有 corelib/user 画像，但仍联动清理可能残留的 memory 画像。
				a.clearMemoryProfileData(ownerID)
				return a.UserProfileSnapshot()
			}
		}
		// 自己开，不走 userModelForOwner：那条路会起一次后台拉取，**拉回来
		// 的旧画像会把刚清掉的维度带回来** —— 用户点了「清除」，几秒后画像
		// 又回来了，那就不是清除，是刷新。
		opened, err := user.NewModelForOwner(a.userModelPath(), ownerID)
		if err != nil {
			return UserProfileSnapshot{}, fmt.Errorf("open user profile store: %w", err)
		}
		a.setUserModel(ownerID, opened)
		model = opened
	}
	for _, name := range user.DimensionNames {
		if err := model.ResetDimension(name); err != nil {
			return UserProfileSnapshot{}, fmt.Errorf("clear profile dimension %s: %w", name, err)
		}
	}
	if err := model.Save(); err != nil {
		return UserProfileSnapshot{}, fmt.Errorf("save cleared profile: %w", err)
	}
	// 批量抽取队列一并清掉（内存 + 磁盘）：否则清空之前积攒的对话会在下一次
	// 满 10 轮或 /new 时被批量抽取重新写回，已清空的画像会复活。
	a.clearProfileBatchQueue(ownerID, model)
	// 与 corelib/memory 里的画像联动清理（CategoryProfile + memory/profile.md）：
	// 两套画像保持同一清除口径，避免清空后旧记忆画像继续残留在上下文中。
	a.clearMemoryProfileData(ownerID)
	// 诊断面要立刻看得见「画像空了」：维度数与过期数是运行期状态，清空是
	// 画像状态的一部分，两边得对上（§18.2）。
	//
	// 「画像存在」那一项是**只增不减**的闩：它答的是「这台机器或云端知不知道
	// 有过这份画像」，云端那份文档还在（只是空了），所以它仍然是 true ——
	// 这里不动它。
	a.syncProfileState(ownerID)

	// 云端那份单独推一趟（后台，不挡 UI）：推去抖是 2 分钟，用户刚点完
	// 「清除」时云端那份还留着，用户会以为没删干净。
	//
	// 先触发（同步置 PendingPush=true）再采快照：这样返回的快照立刻反映
	// 「同步中」，而不是滞后的旧状态。
	a.pushClearedProfileToHub(ownerID, mode)
	a.notifyProfileConsumersChanged()

	snapshot, err := a.UserProfileSnapshot()
	if err != nil {
		return UserProfileSnapshot{}, err
	}
	return snapshot, nil
}

// ResetUserProfileDimension 清空单个画像维度并同步到云端，返回最新实况。
func (a *App) ResetUserProfileDimension(dimension string) (UserProfileSnapshot, error) {
	if a == nil {
		return UserProfileSnapshot{}, fmt.Errorf("app unavailable")
	}
	canonical := user.CanonicalDimensionName(dimension)
	if canonical == "" {
		return UserProfileSnapshot{}, fmt.Errorf("unknown profile dimension: %s", strings.TrimSpace(dimension))
	}
	ownerID := desktopUserID
	mode := user.ResolveProfileMode()
	model, err := a.openExistingOrWritableUserModelForMutation(ownerID, mode)
	if err != nil {
		return UserProfileSnapshot{}, err
	}
	if model == nil {
		return a.UserProfileSnapshot()
	}
	if err := model.ResetDimension(canonical); err != nil {
		return UserProfileSnapshot{}, fmt.Errorf("reset profile dimension %s: %w", canonical, err)
	}
	if err := model.Save(); err != nil {
		return UserProfileSnapshot{}, fmt.Errorf("save profile: %w", err)
	}
	a.syncProfileState(ownerID)
	a.pushClearedProfileToHub(ownerID, mode)
	a.notifyProfileConsumersChanged()
	return a.UserProfileSnapshot()
}

// RemoveUserProfileValue 从多值画像维度（如雷区/工具偏好/专长）中删除单条取值，
// 写下值级删除墓碑并同步到云端，返回最新实况。
func (a *App) RemoveUserProfileValue(dimension string, value string) (UserProfileSnapshot, error) {
	if a == nil {
		return UserProfileSnapshot{}, fmt.Errorf("app unavailable")
	}
	canonical := user.CanonicalDimensionName(dimension)
	if canonical == "" {
		return UserProfileSnapshot{}, fmt.Errorf("unknown profile dimension: %s", strings.TrimSpace(dimension))
	}
	val := strings.TrimSpace(value)
	if val == "" {
		return UserProfileSnapshot{}, fmt.Errorf("value is required")
	}
	ownerID := desktopUserID
	mode := user.ResolveProfileMode()
	model, err := a.openExistingOrWritableUserModelForMutation(ownerID, mode)
	if err != nil {
		return UserProfileSnapshot{}, err
	}
	if model == nil {
		return a.UserProfileSnapshot()
	}
	ev := user.Evidence{
		Observation: "settings removed: " + val,
		Timestamp:   time.Now(),
		Source:      "settings",
	}
	res, err := model.RemoveDimensionValue(canonical, val, ev)
	if err != nil {
		return UserProfileSnapshot{}, fmt.Errorf("remove profile value from %s: %w", canonical, err)
	}
	if len(res.Removed) > 0 {
		if err := model.Save(); err != nil {
			return UserProfileSnapshot{}, fmt.Errorf("save profile: %w", err)
		}
		a.syncProfileState(ownerID)
		a.pushClearedProfileToHub(ownerID, mode)
		a.notifyProfileConsumersChanged()
	}
	return a.UserProfileSnapshot()
}

func (a *App) openExistingOrWritableUserModelForMutation(ownerID string, _ string) (*user.Model, error) {
	if model := a.loadedUserModelForOwner(ownerID); model != nil {
		return model, nil
	}
	// 删除/重置单维或单条取值时，本机若本来就没有画像存储，不凭空新建空库。
	if _, ok, err := user.LocalProfileSnapshot(a.userModelPath(), ownerID); err != nil {
		return nil, err
	} else if !ok {
		return nil, nil
	}
	opened, err := user.NewModelForOwner(a.userModelPath(), ownerID)
	if err != nil {
		return nil, fmt.Errorf("open user profile store: %w", err)
	}
	a.setUserModel(ownerID, opened)
	return opened, nil
}

// clearProfileBatchQueue 清空某个 owner 内存与磁盘上的待抽取队列。
func (a *App) clearProfileBatchQueue(ownerID string, model *user.Model) {
	if a == nil {
		return
	}
	normalized := user.NormalizeOwnerID(ownerID)
	a.evidenceCollectorsMu.Lock()
	collector := a.evidenceCollectors[normalized]
	a.evidenceCollectorsMu.Unlock()
	if collector != nil {
		collector.ClearBatchQueue()
	}
	path := profileBatchQueuePathForModel(model)
	if path == "" {
		path = user.OwnerStorePath(a.userModelPath(), normalized) + profileBatchQueueSuffix
	}
	profileBatchQueueMu.Lock()
	_ = os.Remove(path)
	profileBatchQueueMu.Unlock()
}

// clearMemoryProfileData 联动清理 corelib/memory 中的 CategoryProfile 条目与
// memory/profile.md 热副本，确保与 corelib/user 画像清除口径一致。
func (a *App) clearMemoryProfileData(ownerID string) {
	if a == nil {
		return
	}
	memory.ClearDesktopBookProfile(ownerID)
	a.memoryStoreMu.Lock()
	ms := a.memoryStore
	a.memoryStoreMu.Unlock()
	if ms != nil {
		_, _ = ms.ClearProfileEntries(ownerID)
	}
	if dir := strings.TrimSpace(a.GetDataDir()); dir != "" {
		_ = os.Remove(filepath.Join(dir, "memory", "profile.md"))
	}
}

// pushClearedProfileToHub 在后台把「删过」推上云端。
//
// 同时纳入 profileSyncOwners 脏标记与失败尾随重投：若清除时 Hub 临时
// 不可达，PendingPush 保持为真并在防抖窗口后自动重试，避免清除操作静默
// 丢失在本地。
func (a *App) pushClearedProfileToHub(ownerID string, mode string) {
	if a == nil {
		return
	}
	if mode == user.ProfileModeOff || !user.ProfileModeCollects() {
		// 总开关关着的时候画像不参与任何同步（§18.1）：本机删干净就够了，
		// 云端那份留着不动。
		return
	}
	ownerID = user.NormalizeOwnerID(ownerID)
	var pushGen uint64
	alreadyPending := false
	if ownerState := a.profileSyncStateFor(ownerID); ownerState != nil {
		a.profileSyncMu.Lock()
		ownerState.dirty = true
		ownerState.generation++
		pushGen = ownerState.generation
		if ownerState.trailing != nil {
			ownerState.trailing.Stop()
			ownerState.trailing = nil
		}
		if ownerState.pending {
			alreadyPending = true
		} else {
			ownerState.pending = true
		}
		a.profileSyncMu.Unlock()
	}
	// 先记下「有改动还没上云」：推是后台做的，用户在这几秒里点开设置，
	// 看到的应该是「同步中」，不是「已同步」。
	user.UpdateSyncState(func(state *user.SyncState) {
		state.PendingPush = true
	})
	if alreadyPending {
		// 同一 owner 已有在途推送：它的 defer 会看到 dirty=true 并自动补推，
		// 避免两个并发 PUT 在云端互撞 409。
		return
	}
	go func() {
		status, err := a.ProfileSyncPush(ProfileSyncRequest{Scope: profileSyncScope(ownerID)})
		recordProfilePushOutcome(status, err)
		succeeded := err == nil && status.Error == "" && status.LoggedIn
		armRetry := false
		pushAgain := false
		if ownerState := a.profileSyncStateFor(ownerID); ownerState != nil {
			a.profileSyncMu.Lock()
			ownerState.pending = false
			if succeeded {
				ownerState.autoRetries = 0
				if ownerState.generation == pushGen {
					ownerState.dirty = false
				} else if ownerState.dirty {
					pushAgain = true
				}
			} else {
				ownerState.dirty = true
				ownerState.autoRetries++
				armRetry = ownerState.autoRetries <= profileSyncMaxAutoRetries
			}
			a.profileSyncMu.Unlock()
		}
		a.publishProfilePendingPush()
		if pushAgain {
			a.scheduleProfilePush(ownerID)
			return
		}
		if armRetry && (!testing.Testing() || profileSyncNetworkInTests) {
			a.armProfileTrailingPush(ownerID)
		}
	}()
}

// recordProfilePushOutcome 把这一次推送的结果写进运行期的同步状态（§18.2）：
// 推成了记时刻，失败了记原因 —— 设置页下一次读快照就能看见「云端那份删掉了
// 没有」。失败时不覆盖 LastPushAt，避免设置页误判为「已同步」。
func recordProfilePushOutcome(status ProfileSyncStatus, err error) {
	user.UpdateSyncState(func(state *user.SyncState) {
		state.HubReachable = err == nil && status.LoggedIn
		switch {
		case err != nil:
			state.LastError = err.Error()
		case status.Error != "":
			state.LastError = status.Error
		default:
			state.LastError = ""
		}
		if status.Revision != "" {
			state.LastRevision = status.Revision
		}
		if err == nil && status.Error == "" && status.LoggedIn {
			now := time.Now()
			state.LastPushAt = now
			state.LastSyncAt = now
		}
	})
}

// userProfileForRead 读出这个 owner 的画像，**绝不新建存储**。
//
// 内存里已经有一份就用它（那是新鲜的：刚纠正过、还没落盘的那一维，诊断要
// 看得见）；没有就只读磁盘上那份（存储不在就当「没有画像」）。
func (a *App) userProfileForRead(ownerID string) (user.Profile, bool, error) {
	if model := a.loadedUserModelForOwner(ownerID); model != nil {
		return model.GetProfile(), true, nil
	}
	return user.LocalProfileSnapshot(a.userModelPath(), ownerID)
}

// userProfileStorePath 是画像存储文件在本机的位置（给设置页显示用）。
//
// 与 corelib/user 里的 userModelDBPath 同一把尺子：两处算出来的路径不一样
// 的话，用户看到的位置就不是真正落盘的那份。
func userProfileStorePath(base string) string {
	ext := filepath.Ext(base)
	if strings.EqualFold(ext, ".json") {
		return strings.TrimSuffix(base, ext) + ".db"
	}
	return base + ".db"
}
