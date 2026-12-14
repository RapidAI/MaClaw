package guiapp

// User profile sync: the human-layer profile lives on the Hub so it survives a
// device change. Push is debounced, pull merges by dimension (§4.5), and every
// failure is soft — the profile sync must never block a conversation.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

const (
	// profileSyncPullInterval is the minimum gap between two automatic pulls.
	profileSyncPullInterval = 30 * time.Minute
	// profileSyncTimeout bounds one Hub round trip.
	profileSyncTimeout = 20 * time.Second
	// profileSyncCreateOnlyRevision is the create-only precondition.
	//
	// 照 virtual_repository_sync 的规矩：「*」=「我只看到云端没有那份」。
	// 云端已经有的话服务端回 409，我们拉回来合并再推 —— 不至于把另一台机器
	// 攒的画像整份盖掉（§4.4 / §4.5）。
	profileSyncCreateOnlyRevision = "*"
	// profileSyncPushAttempts is how many times one push may try to settle a
	// cross-device conflict (冲突 → 拉回来合并 → 再推).
	//
	// 一次就够：两台设备同时改同一份画像时，合并之后通常就推得上去；还不成
	// 说明对方还在写 —— 那就软失败，等下一次改动再推（§6 跨端验收）。
	profileSyncPushAttempts = 2
	// profileSyncOffMessage 是总开关关着时同步入口的回执。
	//
	// 口径照 manage_user_model 那条路（off 模式直接回「未生效」）：off 是
	// 出事时的回滚开关，回滚之后画像一个字都不许写、也不许读进来。
	profileSyncOffMessage = "画像当前处于关闭状态（MACLAW_PROFILE=off），本操作未生效"
	// profileSyncMaxAutoRetries 是推送失败之后自动重试的上限。
	//
	// 失败要重试（网络抖一下、另一台设备刚写完、Hub 刚升级），但不能无限
	// 重试：Hub 不可达或老 Hub 上，一次接一次的无尽重推只是噪音。超过上限
	// 就停下，等下一次画像改动再推（那次改动会重来一次 leading 推送）。
	profileSyncMaxAutoRetries = 3
)

// ProfileSyncRequest carries optional Hub overrides (defaults to current login).
type ProfileSyncRequest struct {
	HubURL   string `json:"hub_url,omitempty"`
	HubToken string `json:"hub_token,omitempty"`
	TenantID string `json:"tenant_id,omitempty"`
	Email    string `json:"email,omitempty"`
	// Scope is the assistant identity whose profile is synced.
	Scope string `json:"scope,omitempty"`
}

// ProfileSyncStatus mirrors Hub ProfileSyncView.
type ProfileSyncStatus struct {
	OwnerUserID     string `json:"owner_user_id,omitempty"`
	OwnerUserEmail  string `json:"owner_user_email,omitempty"`
	TenantID        string `json:"tenant_id,omitempty"`
	Scope           string `json:"scope,omitempty"`
	HasDocument     bool   `json:"has_document"`
	Revision        string `json:"revision,omitempty"`
	StoredSizeBytes int64  `json:"stored_size_bytes,omitempty"`
	DimensionCount  int    `json:"dimension_count,omitempty"`
	CreatedAt       string `json:"created_at,omitempty"`
	UpdatedAt       string `json:"updated_at,omitempty"`
	LimitBytes      int64  `json:"limit_bytes"`
	ModelCallsToday int    `json:"model_calls_today"`
	ModelCallLimit  int    `json:"model_call_limit"`
	Message         string `json:"message,omitempty"`
	// Local helper fields (not from Hub)
	LoggedIn bool   `json:"logged_in"`
	HubURL   string `json:"hub_url,omitempty"`
	Error    string `json:"error,omitempty"`
}

// profileSyncDebounce is the minimum gap between two automatic pushes.
//
// 它是 var 而不是 const：测试要能把它缩小（尾随重投那条路要等它到期）。
var profileSyncDebounce = 2 * time.Minute

// profileSyncNetworkInTests 允许测试真的把请求发到假 Hub。
//
// 后台推送在测试里默认是关掉的（后台拉取会读配置、写数据目录，撞 TempDir
// 清理）。但「推送失败之后会怎样」这条路径只有真的发过请求才算跑过 ——
// 这个开关只给测试用，生产里永远是关的。
var profileSyncNetworkInTests = false

// profileSyncOwnerState tracks the debounce window of one owner.
type profileSyncOwnerState struct {
	dirty    bool
	pending  bool
	lastPush time.Time
	lastPull time.Time
	// revision is the cloud revision of the last successful push.
	revision string
	// generation counts the profile changes; the last successful push
	// carries the generation it saw.
	//
	// 推送期间发生的改动**不能**被这次推送的「成功」顺手清掉 —— 那样它就
	// 再也不会上云，而 doctor 还会说「没有待推送」（§18.2 的反馈回路）。
	generation uint64
	// trailing is the trailing debounce timer: when the window closes and
	// something is still unpushed, push it without waiting for the next
	// message.
	trailing *time.Timer
	// autoRetries counts the consecutive failed pushes of the trailing retry
	// chain (重试有上限，见 profileSyncMaxAutoRetries).
	autoRetries int
}

// profileSyncScope resolves the assistant scope for an owner.
func profileSyncScope(ownerID string) string {
	return user.NormalizeOwnerID(ownerID)
}

// profileCloudScope 取上云用的 scope。
//
// scope 是**上云的键**，不是本机的 owner 标识：owner 标识里带项目路径
// （desktop-user:D:/work/prj），原样上云就把这台机器的目录结构交给了服务端
// —— 文档的 scope 字段、Hub 的目录名、meta.json 三处都带着（§2.3 / §4.6
// 的人层不含本机路径）。§12.1 说的 scope 是「助手身份 id」，不是路径。
//
// 带路径的 owner 标识在这里换成一段摘要：同一台机器上的同一个助手身份还是
// 同一个 scope（各存各的），服务端看不见路径。
func profileCloudScope(ownerID string) string {
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return user.DesktopOwnerID
	}
	if !user.ContainsLocalPath(ownerID) {
		return ownerID
	}
	sum := sha256.Sum256([]byte(ownerID))
	return "scope-" + hex.EncodeToString(sum[:])[:16]
}

// profileSyncStateFor returns the debounce state of one owner.
func (a *App) profileSyncStateFor(ownerID string) *profileSyncOwnerState {
	if a == nil {
		return nil
	}
	// 键也要归一：空 owner 与桌面主助手是同一份画像的状态（§12.1）。
	ownerID = user.NormalizeOwnerID(ownerID)
	a.profileSyncMu.Lock()
	defer a.profileSyncMu.Unlock()
	if a.profileSyncOwners == nil {
		a.profileSyncOwners = map[string]*profileSyncOwnerState{}
	}
	state, ok := a.profileSyncOwners[ownerID]
	if !ok || state == nil {
		state = &profileSyncOwnerState{}
		a.profileSyncOwners[ownerID] = state
	}
	return state
}

// ScheduleProfileSync marks the profile of one owner dirty and pushes it
// in the background once the debounce window opens. Never blocks the caller.
//
// 只在**画像真的变了**的时候调它 —— 「每来一句话就推一次」是 Hub 上的无谓
// 往返，而且会把「有改动还没上云」这条信号冲淡。
func (a *App) ScheduleProfileSync(ownerID string) {
	if a == nil || !user.ProfileModeCollects() {
		return
	}
	ownerID = user.NormalizeOwnerID(ownerID)
	state := a.profileSyncStateFor(ownerID)
	if state == nil {
		return
	}
	a.profileSyncMu.Lock()
	// 记下「画像又变了一次」：推送结束时按这个号数判断「这次推的有没有带上
	// 这一处改动」—— 推送期间发生的改动不能被这次推送的「成功」顺手清掉。
	state.dirty = true
	state.generation++
	leading := !state.pending && time.Since(state.lastPush) >= profileSyncDebounce
	a.profileSyncMu.Unlock()
	if leading {
		a.scheduleProfilePush(ownerID)
	}
	// 尾随：防抖窗口到了还没推干净，就再推一次。
	//
	// 不靠「下一句话」来触发 —— 推送期间发生的改动如果等下一句话才上云，
	// 用户不再说话时它就永远停在本地。
	a.armProfileTrailingPush(ownerID)
}

// scheduleProfilePush 起一次后台推送：已经在推、或者没什么可推，就不起。
func (a *App) scheduleProfilePush(ownerID string) {
	if a == nil || !user.ProfileModeCollects() {
		return
	}
	state := a.profileSyncStateFor(ownerID)
	if state == nil {
		return
	}
	a.profileSyncMu.Lock()
	if state.pending || !state.dirty {
		a.profileSyncMu.Unlock()
		return
	}
	state.pending = true
	a.profileSyncMu.Unlock()
	if testing.Testing() && !profileSyncNetworkInTests {
		// 测试里不自动连 Hub：后台拉取会读配置、写数据目录，撞 TempDir 清理。
		// 同步本身仍可用 ProfileSyncPush / ProfileSyncPull 直接测。
		// （要验「推送失败之后会怎样」那条路，测试可以打开
		// profileSyncNetworkInTests，让它真的发到假 Hub。）
		return
	}
	go a.pushProfileToHub(ownerID)
}

// armProfileTrailingPush 挂上尾随重投的定时器：防抖窗口到了还没推干净就再推。
func (a *App) armProfileTrailingPush(ownerID string) {
	state := a.profileSyncStateFor(ownerID)
	if state == nil {
		return
	}
	a.profileSyncMu.Lock()
	if state.trailing != nil {
		state.trailing.Stop()
	}
	state.trailing = time.AfterFunc(profileSyncDebounce, func() {
		a.scheduleProfilePush(ownerID)
	})
	a.profileSyncMu.Unlock()
}

// pushProfileToHub 推一份画像到 Hub；推完之后按「这次推送的结果」决定要不要
// 再推一次。
//
// 「再推一次」有两种，**不能混成一句「还脏就再推」**：
//
//   - 推成了，而且推送期间又来了新改动 → 立刻再推一次。那正是「推送期间
//     发生的改动不许被这次推送的『成功』清掉」要修的那件事。
//   - 推失败了 → **不立刻重推**。立刻重推会变成「推一次失败、立刻再推、
//     还是失败」的死循环：Hub 不可达、老 Hub、冲突解不开的时候永远停不
//     下来，Hub 上一轮无谓往返接一轮。失败改成走尾随重投（有上限），超过
//     上限就等下一次画像改动再推（§4.4：软失败，继续用本地那份）。
func (a *App) pushProfileToHub(ownerID string) {
	pushed := false
	defer func() {
		a.profileSyncMu.Lock()
		state := a.profileSyncOwners[ownerID]
		if state != nil {
			state.pending = false
		}
		again := false
		trailing := false
		if state != nil {
			if pushed {
				// 推成了：dirty 在这里的意思是「推送期间又来了新改动」——
				// 那部分改动不在这份文档里，要再推一次才上得去。
				again = state.dirty
			} else {
				// 推失败了：dirty 的意思是「还有改动没上云」。留着它，doctor
				// 才说得出「有改动还没上云」（§18.2 的反馈回路）。
				state.autoRetries++
				trailing = state.autoRetries <= profileSyncMaxAutoRetries
			}
		}
		a.profileSyncMu.Unlock()
		if again {
			a.scheduleProfilePush(ownerID)
			return
		}
		if trailing {
			a.armProfileTrailingPush(ownerID)
		}
	}()
	status, err := a.ProfileSyncPush(ProfileSyncRequest{Scope: profileSyncScope(ownerID)})
	pushed = err == nil && status.Error == "" && status.LoggedIn
	a.recordProfileSyncResult("push", ownerID, status, err)
}

// PullProfileInBackground pulls the cloud profile for one owner once per
// pull interval. Failures are soft: the local profile stays authoritative.
func (a *App) PullProfileInBackground(ownerID string) {
	if a == nil || !user.ProfileModeCollects() {
		return
	}
	if testing.Testing() {
		// 测试里不自动连 Hub（同上）。
		return
	}
	ownerID = user.NormalizeOwnerID(ownerID)
	state := a.profileSyncStateFor(ownerID)
	if state == nil {
		return
	}
	a.profileSyncMu.Lock()
	if time.Since(state.lastPull) < profileSyncPullInterval {
		a.profileSyncMu.Unlock()
		return
	}
	state.lastPull = time.Now()
	a.profileSyncMu.Unlock()
	go func() {
		status, err := a.ProfileSyncPull(ProfileSyncRequest{Scope: profileSyncScope(ownerID)})
		a.recordProfileSyncResult("pull", ownerID, status, err)
	}()
}

// recordProfileSyncResult keeps the runtime sync state for the doctor (§18.2).
func (a *App) recordProfileSyncResult(direction string, ownerID string, status ProfileSyncStatus, err error) {
	if a == nil {
		return
	}
	user.UpdateSyncState(func(state *user.SyncState) {
		state.HubReachable = err == nil && status.LoggedIn
		if err != nil {
			state.LastError = err.Error()
		} else if status.Error != "" {
			state.LastError = status.Error
		} else {
			state.LastError = ""
		}
		if status.Revision != "" {
			state.LastRevision = status.Revision
		}
		// 额度计数要带日子：昨天那个数今天不算数。
		//
		// 以前是「> 0 才记」—— Hub 权威地说 0（今天还没用）时，本机留着
		// 昨天的数，诊断里于是显示「今天用了 9 次」（§18.2 的反馈回路说的
		// 是今天）。现在：数与日子一起记，跨零点把昨天的数清掉。
		today := user.ProfileCallDay(time.Now())
		if status.ModelCallsToday > 0 {
			state.ModelCallsToday = status.ModelCallsToday
			state.ModelCallsDay = today
		} else if state.ModelCallsDay != today {
			state.ModelCallsToday = 0
			state.ModelCallsDay = today
		}
		succeeded := err == nil && status.Error == "" && status.LoggedIn
		if direction == "pull" && succeeded {
			// Hub 那半：**按 owner 记**（画像按 owner 隔离，§12.1）。以前是一个
			// 全局位：任一 owner 拉回来一份就把全局置真，桌面主助手那份明明是空的
			// 也被说成「画像存在」（§19.93）。
			//
			// 记成「有/没有」而不是「有就置真」：Hub 上那份删掉了，这一半要能复位
			// （以前永不复位）。拉失败时不改 —— 那时候是**不知道**，不是「没有」。
			state.SetProfileHub(ownerID, status.HasDocument)
		} else if direction == "push" && succeeded {
			state.SetProfileHub(ownerID, true)
		}
		// 仅在真正同步成功时刷新时刻：推送/拉取失败时不覆盖 LastPushAt / LastPullAt /
		// LastSyncAt，避免 doctor 或设置页把失败误报为「刚刚同步成功」。
		if succeeded {
			now := time.Now()
			if direction == "push" {
				state.LastPushAt = now
			} else {
				state.LastPullAt = now
			}
			state.LastSyncAt = now
		}
	})
}

// ProfileSyncStatusOf queries the Hub for the profile status of one scope.
func (a *App) ProfileSyncStatusOf(req ProfileSyncRequest) (ProfileSyncStatus, error) {
	req = a.fillProfileSyncIdentity(req)
	hubURL, token, err := a.resolveProfileSyncHub(req)
	if err != nil {
		return ProfileSyncStatus{LoggedIn: false, Error: err.Error()}, nil
	}
	path := "/api/profile/status?scope=" + url.QueryEscape(profileCloudScope(req.Scope)) + "&day=" + url.QueryEscape(user.ProfileCallDay(time.Now()))
	statusCode, body, err := a.doProfileSyncRequest(req, hubURL, token, http.MethodGet, path, nil)
	if err != nil {
		return ProfileSyncStatus{LoggedIn: false, HubURL: hubURL, Error: err.Error()}, nil
	}
	if statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden {
		return ProfileSyncStatus{LoggedIn: false, HubURL: hubURL, Error: strings.TrimSpace(string(body))}, nil
	}
	if statusCode == http.StatusNotFound {
		return ProfileSyncStatus{LoggedIn: true, HubURL: hubURL, Error: "hub does not support profile sync (upgrade hub)"}, nil
	}
	if statusCode < 200 || statusCode >= 300 {
		return ProfileSyncStatus{}, fmt.Errorf("hub returned %d: %s", statusCode, strings.TrimSpace(string(body)))
	}
	var status ProfileSyncStatus
	if err := json.Unmarshal(body, &status); err != nil {
		return ProfileSyncStatus{}, fmt.Errorf("decode profile sync status: %w", err)
	}
	status.LoggedIn = true
	status.HubURL = hubURL
	return status, nil
}

// ProfileSyncPush uploads the local profile of one owner to the Hub.
//
// 跨端冲突（服务端 revision 变了）在这条链路里就地解决：拉回来合并，再推
// 一次（§6 跨端验收：合并后重推，不报「保存失败」）。
func (a *App) ProfileSyncPush(req ProfileSyncRequest) (ProfileSyncStatus, error) {
	// 总开关罩住所有入口（§18.1：off = 画像完全不参与）。
	//
	// 后台那条路早就查过开关（scheduleProfilePush），这两个是对外的入口 ——
	// 它们不查的话，off 模式下拉取会把云端那份**合并进本机画像并落盘**，
	// 推送会把本机那份交给服务端：off 模式「一个字都不写」这条红线就漏了。
	// off 是出事时的回滚开关，回滚之后画像还在动是最坏的一种。
	if !user.ProfileModeCollects() {
		return ProfileSyncStatus{Error: profileSyncOffMessage}, nil
	}
	status, err := a.profileSyncPush(req, profileSyncPushAttempts)
	// 推成没推成，运维得看得见（§18.2：画像是看不见的子系统）。
	a.publishProfilePendingPush()
	return status, err
}

// profileSyncPush uploads the local profile, settling a cross-device conflict
// at most attempts-1 times.
//
// attempts 是**总次数**而不是重试次数：只剩一次机会时，冲突就如实报出来
// （软失败），不去跟另一台设备来回顶。
func (a *App) profileSyncPush(req ProfileSyncRequest, attempts int) (ProfileSyncStatus, error) {
	req = a.fillProfileSyncIdentity(req)
	hubURL, token, err := a.resolveProfileSyncHub(req)
	if err != nil {
		return ProfileSyncStatus{LoggedIn: false, Error: err.Error()}, nil
	}
	ownerID := user.NormalizeOwnerID(req.Scope)
	// 推之前先记着「本地有还没上云的改动」，推成了才清：推失败时没人会再
	// 说这件事 —— 用户以为画像已经上云了，其实停在本机上（§18.2）。
	state := a.profileSyncStateFor(ownerID)
	a.profileSyncMu.Lock()
	// 记下这份文档带走的号数：推送期间又发生的改动，不能被这次推送的
	// 「成功」顺手清掉 —— 那样它们就再也不会上云，doctor 还会说「没有待推送」。
	pushGeneration := uint64(0)
	if state != nil {
		state.dirty = true
		pushGeneration = state.generation
	}
	a.profileSyncMu.Unlock()
	model := a.userModelForOwner(ownerID)
	if model == nil {
		return ProfileSyncStatus{LoggedIn: false, HubURL: hubURL, Error: "profile model unavailable"}, nil
	}
	document, err := profileSyncDocument(model, profileCloudScope(req.Scope))
	if err != nil {
		return ProfileSyncStatus{}, err
	}
	// 带什么 revision 推：看见过云端那份就带它的 revision；没看见过（第一次
	// 推送、或者开机拉取还没回来）就带「只许创建」——
	// 云端已经有的话服务端回 409，我们拉回来合并再推（§4.4 的行为表）。
	//
	// 以前这里带的是空串：空串在服务端等于「不检查」，于是这份推送直接盖掉
	// 云端那份 —— 另一台机器攒的画像当场没了（§4.5：整份 last-write-wins 会
	// 让两台机器互相抹掉）。
	revision := a.profileSyncRevisionFor(ownerID)
	if revision == "" {
		revision = profileSyncCreateOnlyRevision
	}
	payload, err := json.Marshal(map[string]any{
		"payload":           json.RawMessage(document),
		"if_match_revision": revision,
	})
	if err != nil {
		return ProfileSyncStatus{}, err
	}
	path := "/api/profile?scope=" + url.QueryEscape(profileCloudScope(req.Scope)) + "&day=" + url.QueryEscape(user.ProfileCallDay(time.Now()))
	statusCode, body, err := a.doProfileSyncRequest(req, hubURL, token, http.MethodPut, path, payload)
	if err != nil {
		return ProfileSyncStatus{LoggedIn: false, HubURL: hubURL, Error: err.Error()}, nil
	}
	if statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden {
		return ProfileSyncStatus{LoggedIn: false, HubURL: hubURL, Error: strings.TrimSpace(string(body))}, nil
	}
	if statusCode == http.StatusNotFound {
		return ProfileSyncStatus{LoggedIn: true, HubURL: hubURL, Error: "hub does not support profile sync (upgrade hub)"}, nil
	}
	if statusCode == http.StatusConflict {
		// 另一台设备改过同一份画像：软失败 —— 先拉回来合并，再推。
		if attempts > 1 {
			return a.resolveProfileSyncConflict(req, ownerID, body, hubURL, attempts-1)
		}
		return ProfileSyncStatus{LoggedIn: true, HubURL: hubURL, Error: "cloud profile changed on another device"}, nil
	}
	if statusCode < 200 || statusCode >= 300 {
		return ProfileSyncStatus{}, fmt.Errorf("hub returned %d: %s", statusCode, strings.TrimSpace(string(body)))
	}
	var status ProfileSyncStatus
	if err := json.Unmarshal(body, &status); err != nil {
		return ProfileSyncStatus{}, fmt.Errorf("decode profile sync status: %w", err)
	}
	status.LoggedIn = true
	status.HubURL = hubURL
	a.profileSyncMu.Lock()
	if state := a.profileSyncOwners[ownerID]; state != nil {
		state.lastPush = time.Now()
		// 只有「这次推的这份带上了当前全部改动」才算推干净了。
		state.dirty = state.generation != pushGeneration
		state.revision = status.Revision
		// 推通了：失败计数归零，下一次失败又从第一次开始算。
		state.autoRetries = 0
	}
	a.profileSyncMu.Unlock()
	return status, nil
}

// ProfileSyncPull downloads the cloud profile of one scope and merges it
// into the local model by dimension (§4.5).
//
// 拉回来合并之后，本机可能还与云端差着 —— 那部分要补一次推送（见
// profileSyncPull 的 pushBack）。
func (a *App) ProfileSyncPull(req ProfileSyncRequest) (ProfileSyncStatus, error) {
	if !user.ProfileModeCollects() {
		return ProfileSyncStatus{Error: profileSyncOffMessage}, nil
	}
	return a.profileSyncPull(req, true)
}

// profileSyncPull 拉回云端那份并按维度合并。
//
// pushBack 说合并之后要不要补一次推送。拉回来只是把**云端**那份收进本机：
// 本机赢下的结论、多值并集出来的那几条、用户在本机删掉的那一条，仍然只在
// 本地 —— 合并不会把它们送上去。不补一次推送的话那部分永远停在本地：拉取
// 看着成功了，两边其实不一致（§4.4「本地画像有更新 → 推一次」）。
//
// 冲突链那条路不补：它紧接着自己就要再推一次，补了会多推一趟。
func (a *App) profileSyncPull(req ProfileSyncRequest, pushBack bool) (ProfileSyncStatus, error) {
	req = a.fillProfileSyncIdentity(req)
	hubURL, token, err := a.resolveProfileSyncHub(req)
	if err != nil {
		return ProfileSyncStatus{LoggedIn: false, Error: err.Error()}, nil
	}
	ownerID := user.NormalizeOwnerID(req.Scope)
	path := "/api/profile?scope=" + url.QueryEscape(profileCloudScope(req.Scope))
	statusCode, body, header, err := a.doProfileSyncRequestWithHeader(req, hubURL, token, http.MethodGet, path, nil)
	if err != nil {
		return ProfileSyncStatus{LoggedIn: false, HubURL: hubURL, Error: err.Error()}, nil
	}
	if statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden {
		return ProfileSyncStatus{LoggedIn: false, HubURL: hubURL, Error: strings.TrimSpace(string(body))}, nil
	}
	if statusCode == http.StatusNotFound {
		// Cloud document does not exist (never created or deleted remotely).
		// Clear any cached revision so the next push sends an empty
		// if_match_revision instead of looping forever on 409 Conflict.
		a.clearProfileSyncRevision(ownerID)
		return ProfileSyncStatus{LoggedIn: true, HubURL: hubURL}, nil
	}
	if statusCode < 200 || statusCode >= 300 {
		return ProfileSyncStatus{}, fmt.Errorf("hub returned %d: %s", statusCode, strings.TrimSpace(string(body)))
	}
	model := a.userModelForOwner(ownerID)
	if model == nil {
		return ProfileSyncStatus{LoggedIn: true, HubURL: hubURL, Error: "profile model unavailable"}, nil
	}
	diverged, err := applyProfileDocumentDiff(model, body)
	if err != nil {
		return ProfileSyncStatus{}, fmt.Errorf("merge cloud profile: %w", err)
	}
	status := ProfileSyncStatus{LoggedIn: true, HubURL: hubURL, HasDocument: true}
	// 云端当前 revision：拉回来之后，下一次推送要带它 ——
	// 带旧的那次就是 409，而且会是那种永远解不开的 409。
	//
	// 状态没有就建一个（`setProfileSyncRevision` 自己建）：第一次推送之前先
	// 拉过一次的机器，不该因为「还没有状态」把云端的 revision 丢掉 ——
	// 丢掉之后每次推送都吃一个 409，白跑一趟「拉回来合并再推」。
	a.setProfileSyncRevision(ownerID, header.Get("X-Profile-Revision"))
	a.profileSyncMu.Lock()
	if state := a.profileSyncOwners[ownerID]; state != nil {
		state.lastPull = time.Now()
	}
	a.profileSyncMu.Unlock()
	if pushBack && diverged {
		// 合并之后本机与云端还差着：本机赢下的结论、多值并集出来的那几条、
		// 用户在本机删掉的那一条 —— 它们只在本地。补一次推送，带的是刚拉
		// 到的 revision；服务端那边「内容相同就不算冲突」会吃掉无谓的写入
		// （§4.3）。
		a.pushProfileBackAfterPull(ownerID)
	}
	if ownerID == user.DesktopOwnerID {
		a.notifyProfileConsumersChanged()
	}
	return status, nil
}

// pushProfileBackAfterPull 在拉取合并之后把本机剩下的那份推上去。
//
// 「本机有改动还没上云」这个记账要在这里重算：合并改的是**本机**，
// 所以合并之后本机与云端不一致时，这一维就得重新算成「没上云」。
func (a *App) pushProfileBackAfterPull(ownerID string) {
	if a == nil {
		return
	}
	ownerID = user.NormalizeOwnerID(ownerID)
	state := a.profileSyncStateFor(ownerID)
	if state == nil {
		return
	}
	a.profileSyncMu.Lock()
	state.dirty = true
	a.profileSyncMu.Unlock()
	a.scheduleProfilePush(ownerID)
}

// resolveProfileSyncConflict 处理一次跨端冲突：把云端那份拉回来合并，再推一次。
//
// 「先拉回来合并，再推」是三个动作，缺一不可（§6 跨端验收）：只拉不推，
// 本机的改动仍然没上云；不换掉过期的 revision，下一次推送照样 409 —— 这台
// 机器的画像就此停在上云之前，还没有人看得见。
//
// 拉取直接走 ProfileSyncPull，不走带 30 分钟节流的后台拉取：冲突时的拉取
// 必须真的发生，节流会把修复挡掉。
func (a *App) resolveProfileSyncConflict(
	req ProfileSyncRequest,
	ownerID string,
	conflictBody []byte,
	hubURL string,
	attempts int,
) (ProfileSyncStatus, error) {
	// 云端当前 revision：冲突响应里就带着（Hub 的 409 带着当前状态）。
	// 若云端文档已被删除（has_document=false / revision=""），必须把本地缓存的
	// 旧 revision 清空，否则重试推送仍带着旧 revision 会陷入永久 409。
	if rev, hasDoc, parsed := profileSyncConflictStatus(conflictBody); parsed {
		if rev != "" {
			a.setProfileSyncRevision(ownerID, rev)
		} else if !hasDoc {
			a.clearProfileSyncRevision(ownerID)
		}
	} else if rev := profileSyncConflictRevision(conflictBody); rev != "" {
		a.setProfileSyncRevision(ownerID, rev)
	}
	// 先拉回来合并（按维度合并，user_confirmed 胜出）。
	//
	// 拉不回来就别再推了：没有合并过就重推，还是带着过期的 revision，
	// 只会再吃一个 409，白跑一趟。
	// 冲突链里紧跟着自己就要再推一次，所以这条拉取不补推（会多推一趟）。
	status, err := a.profileSyncPull(req, false)
	if err != nil || status.Error != "" {
		reason := "cloud profile changed on another device"
		if err != nil {
			reason += ": " + err.Error()
		} else if status.Error != "" {
			reason += ": " + status.Error
		}
		return ProfileSyncStatus{LoggedIn: true, HubURL: hubURL, Error: reason}, nil
	}
	// 再推一次：带上云端当前的 revision。
	return a.profileSyncPush(req, attempts)
}

// profileSyncConflictRevision reads the cloud revision out of a conflict body.
//
// Hub 的 409 带着当前状态，revision 就在里面 —— 不必再问一次（冲突时更该
// 少说多问）。
func profileSyncConflictRevision(body []byte) string {
	var payload struct {
		Status struct {
			Revision string `json:"revision"`
		} `json:"status"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return ""
	}
	return strings.TrimSpace(payload.Status.Revision)
}

func profileSyncConflictStatus(body []byte) (revision string, hasDocument bool, parsed bool) {
	var payload struct {
		Status struct {
			HasDocument bool   `json:"has_document"`
			Revision    string `json:"revision"`
		} `json:"status"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return "", false, false
	}
	return strings.TrimSpace(payload.Status.Revision), payload.Status.HasDocument, true
}

// setProfileSyncRevision 记下云端当前的 revision。
func (a *App) setProfileSyncRevision(ownerID string, revision string) {
	revision = strings.TrimSpace(revision)
	if revision == "" {
		return
	}
	state := a.profileSyncStateFor(ownerID)
	if state == nil {
		return
	}
	a.profileSyncMu.Lock()
	state.revision = revision
	a.profileSyncMu.Unlock()
}

// clearProfileSyncRevision 清空已缓存的云端 revision（例如云端文档被删除后）。
func (a *App) clearProfileSyncRevision(ownerID string) {
	if a == nil {
		return
	}
	ownerID = user.NormalizeOwnerID(ownerID)
	a.profileSyncMu.Lock()
	if state := a.profileSyncOwners[ownerID]; state != nil {
		state.revision = ""
	}
	a.profileSyncMu.Unlock()
}

// profileSyncPendingPush says whether any owner still holds local changes that
// have not reached the Hub.
func (a *App) profileSyncPendingPush() bool {
	a.profileSyncMu.Lock()
	defer a.profileSyncMu.Unlock()
	for _, state := range a.profileSyncOwners {
		if state != nil && state.dirty {
			return true
		}
	}
	return false
}

// publishProfilePendingPush 把「本地有改动还没上云」写进诊断状态。
//
// 推失败是静默的：用户以为画像已经上云了，其实它停在本机上。doctor 的
// user.profile 这一项就是那条反馈回路（§18.2）。
func (a *App) publishProfilePendingPush() {
	if a == nil {
		return
	}
	pending := a.profileSyncPendingPush()
	user.UpdateSyncState(func(state *user.SyncState) {
		state.PendingPush = pending
	})
}

// ClaimProfileModelCall takes one call from the shared daily model call
// budget (D17). The Hub holds the counter so two machines share one
// allowance; when the Hub is unreachable the local counter takes over.
//
// 额度是**账号级**的：请求里只带「几次」，不带动手身份 —— Hub 那边按登录
// 身份（租户 + email）计。这个方法以前收一个 owner 参数却从来没用过，那是
// 「额度按 owner 分桶」的错觉的源头（§19.91）。
//
// request 里的 Hub 身份优先（按请求指定时用），空着就取本机配置里那份。
func (a *App) ClaimProfileModelCall(request ProfileSyncRequest) (granted bool, reachedHub bool) {
	if a == nil {
		return false, false
	}
	req := a.fillProfileSyncIdentity(request)
	hubURL, token, err := a.resolveProfileSyncHub(req)
	if err != nil {
		return false, false
	}
	day := user.ProfileCallDay(time.Now())
	payload, _ := json.Marshal(map[string]any{"calls": 1, "day": day})
	statusCode, body, err := a.doProfileSyncRequest(req, hubURL, token, http.MethodPost, "/api/profile/budget", payload)
	if err != nil || statusCode < 200 || statusCode >= 300 {
		return false, false
	}
	var budget struct {
		Day       string `json:"day"`
		Used      int    `json:"used"`
		Limit     int    `json:"limit"`
		Granted   int    `json:"granted"`
		Remaining int    `json:"remaining"`
	}
	if err := json.Unmarshal(body, &budget); err != nil {
		return false, false
	}
	user.UpdateSyncState(func(state *user.SyncState) {
		state.HubReachable = true
		state.ModelCallsToday = budget.Used
		state.ModelCallsDay = day
	})
	return budget.Granted > 0, true
}

// profileSyncDocument builds the cloud document for one owner.
func profileSyncDocument(model *user.Model, scope string) ([]byte, error) {
	profile := model.GetProfile()
	dimensions := map[string]user.Dimension{}
	for _, name := range user.DimensionNames {
		dim, ok := user.ProfileDimension(profile, name)
		if !ok {
			continue
		}
		// 上云的那份人层不许带本机路径（§4.6）：取值与证据观测里带路径的
		// 那几条剔掉。**本地那份不动** —— 用户亲口说的「别再改 D:/work/x」
		// 在本机仍然管用，只是不跟着上云（那条路径换台机器本来也对不上）。
		cleaned, keep := user.StripLocalPaths(dim)
		if !keep {
			// 删过的维度也得跟着上云（§4.5）：云端文档里少一个维度，两种
			// 意思分不开 ——「这台机器不知道这一维」与「用户把它删了」。
			// 以前直接 continue：用户在 A 上删掉的偏好，在 B 上拉回来时
			// 原封不动（合并只处理文档里有的维度），等于没删。
			//
			// 带删除标记的维度值与证据本来就是空的（ResetDimension 清了），
			// StripLocalPaths 判 keep=false；这里按删除标记兜住。
			if dim.ClearedAt == nil && len(cleaned.ValueClearedAt) == 0 {
				continue
			}
		}
		dimensions[name] = cleaned
	}
	doc := map[string]any{
		// owner_id 也不许带本机路径：项目页签的助手身份是
		// 「desktop-user:<项目路径>」，原样上云就是把这台机器的目录结构交给
		// 了服务端（§2.3 / §4.6 的人层不含本机路径）。它跟 scope 用同一套
		// 口径：带路径就换成摘要，不带路径原样留着。
		"owner_id":   profileCloudScope(model.OwnerID()),
		"scope":      scope,
		"dimensions": dimensions,
		"updated_at": time.Now().UTC().Format(time.RFC3339),
		"source":     "maclaw-desktop",
	}
	return json.Marshal(doc)
}

// applyProfileDocument merges a cloud document into the local model.
//
// 按维度合并，不整份覆盖（§4.5）：user_confirmed 的一方胜出，多值取并集，
// 互斥取值取新的并降置信度。
func applyProfileDocument(model *user.Model, raw []byte) error {
	_, err := applyProfileDocumentDiff(model, raw)
	return err
}

// applyProfileDocumentDiff 合并云端那份，并回报「合并之后本机与云端还差着」。
//
// 差着就是「本机这份里有云端没有的东西」：本机赢下的结论、多值并集出来的
// 那几条、用户在本机删掉的那一条。它们都只在本地 —— 合并不会把它们送上去。
func applyProfileDocumentDiff(model *user.Model, raw []byte) (bool, error) {
	var doc struct {
		Dimensions map[string]user.Dimension `json:"dimensions"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return false, err
	}
	diverged := false
	seenRemote := make(map[string]bool, len(doc.Dimensions))
	for name, incoming := range doc.Dimensions {
		canonical := user.CanonicalDimensionName(name)
		if canonical == "" {
			continue
		}
		seenRemote[canonical] = true
		if err := model.MergeDimension(canonical, incoming); err != nil {
			continue
		}
		after, ok := model.DimensionSnapshot(canonical)
		if !ok {
			continue
		}
		if dimensionDiverged(after, incoming) {
			diverged = true
		}
	}
	// 远端文档里根本没有、但本机有内容（或删除/墓碑标记）的维度同样算差着，
	// 合并后需要回推上云。
	if !diverged {
		profile := model.GetProfile()
		for _, name := range user.DimensionNames {
			if seenRemote[name] {
				continue
			}
			dim, ok := user.ProfileDimension(profile, name)
			if !ok {
				continue
			}
			cleaned, keep := user.StripLocalPaths(dim)
			if keep || dim.ClearedAt != nil || len(cleaned.ValueClearedAt) > 0 {
				diverged = true
				break
			}
		}
	}
	if err := model.Save(); err != nil {
		return false, err
	}
	return diverged, nil
}

// dimensionDiverged 说合并之后本机这一维与云端那份还差着。
func dimensionDiverged(local user.Dimension, remote user.Dimension) bool {
	if local.UserConfirmed != remote.UserConfirmed {
		return true
	}
	if (local.ClearedAt != nil) != (remote.ClearedAt != nil) {
		return true
	}
	if len(local.ValueClearedAt) != len(remote.ValueClearedAt) {
		return true
	}
	for k := range local.ValueClearedAt {
		if _, ok := remote.ValueClearedAt[k]; !ok {
			return true
		}
	}
	localValues := profileDimensionValueSet(local)
	remoteValues := profileDimensionValueSet(remote)
	if len(localValues) != len(remoteValues) {
		return true
	}
	for i := range localValues {
		if localValues[i] != remoteValues[i] {
			return true
		}
	}
	return false
}

// resetProfileSyncStateForDataDirChange stops pending debounce timers and drops
// path-bound per-owner sync state (lastPull / revision) when DataDir changes.
func (a *App) resetProfileSyncStateForDataDirChange() {
	if a == nil {
		return
	}
	a.profileSyncMu.Lock()
	for _, st := range a.profileSyncOwners {
		if st != nil && st.trailing != nil {
			st.trailing.Stop()
			st.trailing = nil
		}
	}
	a.profileSyncOwners = nil
	a.profileSyncMu.Unlock()
}

// profileDimensionValueSet 把一维的取值摊平成一个集合（去重、排序）。
//
// 比的是**集合**不是拼接串：多值维度的 DisplayValue 是用「、」连起来的，
// 两边的顺序不一定一样（云端那份是原样存回来的）。
func profileDimensionValueSet(dim user.Dimension) []string {
	values := make([]string, 0, len(dim.Values)+1)
	values = append(values, dim.Values...)
	values = append(values, dim.Value)
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}

// profileSyncRevisionFor returns the revision of the last pushed document.
func (a *App) profileSyncRevisionFor(ownerID string) string {
	if a == nil {
		return ""
	}
	ownerID = user.NormalizeOwnerID(ownerID)
	a.profileSyncMu.Lock()
	defer a.profileSyncMu.Unlock()
	state := a.profileSyncOwners[ownerID]
	if state == nil {
		return ""
	}
	return state.revision
}

func (a *App) fillProfileSyncIdentity(req ProfileSyncRequest) ProfileSyncRequest {
	welcome := a.fillWelcomeSyncIdentity(WelcomeSyncRequest{
		HubURL:   req.HubURL,
		HubToken: req.HubToken,
		TenantID: req.TenantID,
		Email:    req.Email,
	})
	req.HubURL = welcome.HubURL
	req.HubToken = welcome.HubToken
	req.TenantID = welcome.TenantID
	req.Email = welcome.Email
	return req
}

func (a *App) resolveProfileSyncHub(req ProfileSyncRequest) (string, string, error) {
	return a.resolveWelcomeSyncHub(WelcomeSyncRequest{
		HubURL:   req.HubURL,
		HubToken: req.HubToken,
		TenantID: req.TenantID,
		Email:    req.Email,
	})
}

func (a *App) doProfileSyncRequest(
	req ProfileSyncRequest,
	hubURL, token, method, path string,
	body []byte,
) (int, []byte, error) {
	return a.doWelcomeSyncRequest(WelcomeSyncRequest{
		HubURL:   req.HubURL,
		HubToken: req.HubToken,
		TenantID: req.TenantID,
		Email:    req.Email,
	}, hubURL, token, method, path, body, profileSyncTimeout)
}

// doProfileSyncRequestWithHeader 是 doProfileSyncRequest 的带响应头版本：
// 拉取时要读云端当前的 revision（响应头 X-Profile-Revision）。
func (a *App) doProfileSyncRequestWithHeader(
	req ProfileSyncRequest,
	hubURL, token, method, path string,
	body []byte,
) (int, []byte, http.Header, error) {
	return a.doWelcomeSyncRequestWithHeader(WelcomeSyncRequest{
		HubURL:   req.HubURL,
		HubToken: req.HubToken,
		TenantID: req.TenantID,
		Email:    req.Email,
	}, hubURL, token, method, path, body, profileSyncTimeout)
}

// profileSyncContext bounds the Hub round trip with the app lifetime.
func (a *App) profileSyncContext() context.Context {
	if a != nil {
		return a.knowledgeContext()
	}
	return context.Background()
}
