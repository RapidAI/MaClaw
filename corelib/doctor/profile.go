package doctor

// User profile subsystem diagnostics (8 fields, §18.2).

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/maclawpath"
	"github.com/RapidAI/CodeClaw/corelib/user"
)

// ProfileCheck reports the user profile mode, store state and sync state.
//
// 画像是「看不见的子系统」：owner 隔离、跨端合并、每日总闸三处出问题时
// 用户和运维都看不见 —— 这一项就是那条反馈回路。
func ProfileCheck() Check {
	return ProfileCheckAt("")
}

// ProfileCheckAt is ProfileCheck with an explicit home dir.
//
// **CLI 与 GUI 看到的不是同一份状态**：运行期状态（推/拉时刻、shadow 计数、
// Hub 通不通）只在 GUI 进程里有 —— `maclaw-cli doctor` 是另一个进程，那份
// 内存状态是空的。但**本机画像在磁盘上**：这个进程没观察到运行期状态时，
// doctor 从存储里现算一遍 —— §19.43 步骤 1 指定的核对面就是那条命令，它
// 得真能看到画像采得对不对。
func ProfileCheckAt(baseDir string) Check {
	mode := user.ResolveProfileMode()
	state := user.CurrentSyncState()
	// 对照记录的实况从**落盘那份**现算：另一个进程（`maclaw-cli doctor`）
	// 的运行期状态是空的，「本次进程 N 条」永远是 0 —— 而切 on 的判据恰恰
	// 是这份记录（§17.1）。文件里那条不少（上限 1MB，超了留后一半）。
	shadowFacts := user.ShadowLogFactsOf(profileShadowLogPath(baseDir))
	if !state.RuntimeObserved {
		// 这个进程没观察到运行期状态（另一个进程）：从本机存储现算。
		facts, ok, readErr := user.LocalProfileFacts(profileStorePath(baseDir), user.DesktopOwnerID)
		switch {
		case readErr != nil:
			// **「读不动」不是「没有」**（§19.69）：库坏了 / 被独占锁 / 目录读不了。
			// 报成「画像存在=否」的话，运维会去找「为什么没采到」—— 而真相是
			// 「存储读不动，要修存储」（§18.2 的反馈回路）。
			state.ProfileReadError = readErr.Error()
		case ok:
			state.Dimensions = facts.Dimensions
			state.Expired = facts.Expired
			state.DimensionNames = facts.DimensionNames
			state.ProfileExists = state.ProfileExists || facts.Dimensions > 0
		}
	}

	// 本机今日总额：额度按 owner 分桶（modelCallBudgetKey），只读桌面桶
	// 的话，非桌面助手身份用掉的额度在诊断里永远是 0。
	localUsed := user.DefaultModelCallBudget.UsedTodayTotal(time.Now())
	// 跨零点要清：昨天用满 9 次，今天诊断里不能还显示 9 次（§18.2 的反馈
	// 回路说的是**今天**）。计数带日子，日期对不上就是 0。
	used := state.ModelCallsTodayCount(time.Now())
	if used == 0 {
		// Hub 不通（或今天还没记账）时退回本机计数 —— 这条路以前读的是
		// 桌面桶，别的 owner 用掉的额度看不见。
		used = localUsed
	}
	// 本机除桌面主档案之外还有几份画像（§19.77）：核对面以前只报桌面那
	// 一份 —— 任务级身份各留一份（owner id = 任务的工作目录），运维看不见。
	// **看得见才谈得上核对**（§17.1 的核对是按条对值的）。
	otherOwners, otherErr := user.LocalOwnerProfiles(profileStorePath(baseDir))
	otherWithValues := 0
	otherDimensionTotal := 0
	otherStoreNames := make([]string, 0, len(otherOwners))
	for _, owner := range otherOwners {
		otherStoreNames = append(otherStoreNames, owner.StoreName)
		if owner.Dimensions > 0 {
			otherWithValues++
		}
		otherDimensionTotal += owner.Dimensions
	}

	detail := map[string]any{
		"mode": mode,
		// 「生效」与「模式」是两件事（§18.2 的字段表里两项都有）：shadow 下
		// 画像照常采集照常存，但**一个字都不进对话、不影响推荐**。切 on
		// 之前运维要看的正是这一位 —— 只看 mode=shadow 还得自己记着
		// 「shadow 是不生效的」。
		"enabled":        user.ProfileModeInjects(),
		"env":            strings.TrimSpace(os.Getenv(user.ProfileModeEnvVar)),
		"profile_exists": state.ProfileExists,
		// 「读不动」的原因：核对面要能看出是**存储的问题**，还是真没画像。
		"profile_read_error": state.ProfileReadError,
		"dimensions":         state.Dimensions,
		"expired":            state.Expired,
		"dimension_names":    state.DimensionNames,
		// 运行期状态本进程有没有看见：CLI 与 GUI 的差别就在这里。
		"runtime_observed": state.RuntimeObserved,
		"last_sync":        formatProfileTime(state.LastSyncAt),
		// 推与拉分开记：「上次同步」只有一个时刻，看不出是本机的改动上去了
		// （推），还是只是把云端那份拉回来了（拉）—— 只拉过就说明本机的
		// 改动还没上云（§17.1 的判据靠这个）。
		"last_push":         formatProfileTime(state.LastPushAt),
		"last_pull":         formatProfileTime(state.LastPullAt),
		"hub_reachable":     state.HubReachable,
		"model_calls_today": used,
		// 本机今日总额：Hub 那份是账号级（跨端共享），这一份是这台
		// 机器上所有 owner 桶加起来。
		"local_model_calls_today": localUsed,
		"last_error":              state.LastError,
		// 本地有改动还没上云：推失败是静默的 —— 用户以为画像已经上云了，
		// 其实它停在本机上（§18.2）。
		"pending_push": state.PendingPush,
		// shadow 对照记录：切 on 之前靠它判断「跑够时间了没有」（§17.1）。
		"shadow_events": state.ShadowEvents,
		// 这个计数是**本次进程**写的条数：重启就从零再数。累计跑了多久
		// 要看 System Doctor 的「对照记录」那一节（每条带出现次数与首次
		// 时刻）—— 那个跨重启看得到。
		"shadow_events_scope": "process",
		"shadow_last_at":      formatProfileTime(state.ShadowLastAt),
		"shadow_last_kind":    state.ShadowLastKind,
		"shadow_last_error":   state.ShadowLastError,
		"shadow_buffer":       len(user.RecentShadowEvents(0)),
		// 落盘那份的实况：跨重启看得到，命令行也看得到（另一个进程只有它）。
		"shadow_records_total":    shadowFacts.Total,
		"shadow_records_by_kind":  shadowFacts.ByKind,
		"shadow_records_first_at": shadowFacts.FirstAt,
		"shadow_records_last_at":  shadowFacts.LastAt,
		"shadow_records_path":     shadowFacts.Path,
		"shadow_records_scope":    "file",
		// 本机除桌面主档案之外的那几份画像：只有文件名（owner id 里有本机
		// 路径，诊断面不报路径 —— §4.6「人层不含本机路径」）。
		"other_profiles":                len(otherOwners),
		"other_profiles_with_values":    otherWithValues,
		"other_profile_dimension_total": otherDimensionTotal,
		"other_profile_stores":          otherStoreNames,
	}
	if otherErr != nil {
		detail["other_profiles_error"] = otherErr.Error()
	}
	if state.LastRevision != "" {
		detail["revision"] = state.LastRevision
	}

	hint := "MACLAW_PROFILE=off|shadow|on; 默认 shadow（先观察再切 on）；shadow 对照记录在 System Doctor 里逐条核对"
	msg := fmt.Sprintf("profile mode=%s", mode)
	// 画像现在到底影不影响对话与推荐：shadow / off 下答案是「否」。
	msg += fmt.Sprintf("; 画像生效=%s", profileYesNo(user.ProfileModeInjects()))
	// 画像在不在、Hub 通不通：§18.6 的验收要「doctor 输出里能看到」——
	// 而输出里只有这一行 message（detail 那一坨 CLI 的 FormatReport 与
	// 前端的 SystemDoctorDialog **都不渲染**）。这两条以前只躺在 detail
	// 里，等于**看不见**：画像没了、Hub 断了，运维看不出所以然。
	msg += fmt.Sprintf("; 画像存在=%s", profileExistsLabel(state))
	if state.RuntimeObserved {
		msg += fmt.Sprintf("; Hub 通不通=%s", profileYesNo(state.HubReachable))
	} else {
		// **不是「否」，是「没看见」**：另一个进程里没有运行期状态。
		// 说成「否」就是撒谎 —— 运维会以为 Hub 断了。字段名照样在输出里
		// （§18.6：关键字段必须看得见），值是第三态。
		msg += "; Hub 通不通=未观察（运行期状态不在本进程：推拉、shadow 计数请用 GUI 的 System Doctor 看）"
	}
	if state.Dimensions > 0 {
		msg += fmt.Sprintf("; dimensions=%d expired=%d", state.Dimensions, state.Expired)
		if len(state.DimensionNames) > 0 {
			// 规范名（taboos / current_goals …）—— 与文档里的维度表一一
			// 对得上，grep 得到。中文层名在 LayerDimensions 里（那一层是
			// 8 条的口径，跟这里的存储维度不是一回事，两边混着写会看错）。
			msg += "; 维度=" + strings.Join(state.DimensionNames, ",")
		}
	}
	if len(otherOwners) > 0 {
		// 这一行是 §19.77 那次核对的产物：核对面只报桌面那一份时，
		// 「本机有 5 份画像、核对面说 dimensions=4」这件事没人看得见 ——
		// 另外那几份（任务级身份就是其中一类）也就永远没人核对。
		msg += fmt.Sprintf("; 另有 %d 个助手身份的画像（%d 个有值，共 %d 条维度）不在本核对面", len(otherOwners), otherWithValues, otherDimensionTotal)
	}
	if used > 0 {
		msg += fmt.Sprintf("; model_calls_today=%d", used)
	}
	if state.ShadowEvents > 0 {
		// 这个数是**本次进程**写的条数，重启就从零再数 —— 别说成总数：
		// 照那个数判断「shadow 跑够时间了没有」会提前切 on。累计条数在下面
		// 那一行（从落盘那份现算，跨重启看得到）。
		msg += fmt.Sprintf("; shadow 对照记录 本次进程 %d 条（最近：%s）", state.ShadowEvents, state.ShadowLastKind)
	}
	// 累计条数：从落盘那份现算。
	//
	// 另一个进程（`maclaw-cli doctor`）的运行期状态是空的，上面那行**根本
	// 不会出现**（本次进程 0 条）—— 而 §19.43 步骤 2 让人在命令行看的就是
	// 这一位。没有它，切 on 的判据在命令行就没法执行：看到的只有一片
	// 空白，读起来像「shadow 一次都没跑过」。
	if shadowFacts.Exists {
		msg += fmt.Sprintf("; shadow 对照记录 累计 %d 条（跨重启，落盘 %s）", shadowFacts.Total, shadowFacts.Path)
		if shadowFacts.FirstAt != "" {
			msg += fmt.Sprintf("，最早 %s", shadowFacts.FirstAt)
		}
		if shadowFacts.LastAt != "" {
			msg += fmt.Sprintf("，最近 %s", shadowFacts.LastAt)
		}
		if summary := shadowFacts.KindSummary(); summary != "" {
			msg += "；" + summary
		}
	} else {
		// 文件不在要说得清楚是哪一种「不在」：GUI 没写过、还是数据目录
		// 被改过。这两种都不等于「画像有问题」，但排查的路子完全不同。
		msg += fmt.Sprintf("; shadow 对照记录 累计 0 条（记录文件不在 %s：GUI 没写过，或数据目录被改过）", shadowFacts.Path)
	}
	if state.ShadowLastError != "" {
		// 记录写不进去：计数停在 0，运维会以为 shadow 一次都没跑过 ——
		// 而切 on 的判据就是这个计数（§17.1）。
		msg += "; shadow 记录写不进去=" + state.ShadowLastError
	}
	if !state.LastSyncAt.IsZero() {
		// 上次同步要说清是推还是拉：只拉过说明本机的改动还没上云。
		which := "同步"
		switch {
		case state.LastPushAt.After(state.LastPullAt):
			which = "推"
		case state.LastPullAt.After(state.LastPushAt):
			which = "拉"
		}
		msg += fmt.Sprintf("; 上次%s %s", which, formatProfileTime(state.LastSyncAt))
	}
	if state.PendingPush {
		// 有改动没上云：这句话不说，运维看不出「这台机器的画像停在半路上」。
		msg += "; 有改动还没上云"
	}
	if state.LastError != "" {
		msg += "; last_error=" + state.LastError
	}
	// 存储读不动：说清楚是「读不动」，不是「没有画像」。
	if state.ProfileReadError != "" {
		msg += "; 画像存储读不动=" + state.ProfileReadError
	}
	status := StatusInfo
	if state.LastError != "" || state.ShadowLastError != "" || state.ProfileReadError != "" {
		status = StatusWarn
	}
	return Check{
		ID:      "user.profile",
		Status:  status,
		Message: msg,
		Hint:    hint,
		Detail:  detail,
	}
}

// profileStorePath 是本机画像存储的位置。
//
// 数据目录是 `<base>/data`（`maclawpath.DataDir()`），画像存储在那底下。
func profileStorePath(baseDir string) string {
	dir := profileDataDir(baseDir)
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "user_model.json")
}

// profileShadowLogPath 是 shadow 对照记录的落盘位置。
//
// 与 GUI 写的那份是同一个约定（`guiapp/profile_shadow_log.go` 的
// `a.GetDataDir()` = `<base>/data`）—— 口径不一样的话，doctor 读的是
// 另一份文件（一份永远是空的）。
func profileShadowLogPath(baseDir string) string {
	dir := profileDataDir(baseDir)
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, user.ShadowLogFileName)
}

// profileDataDir 是本机的数据目录（`<base>/data`）。
func profileDataDir(baseDir string) string {
	baseDir = strings.TrimSpace(baseDir)
	if baseDir == "" {
		baseDir = maclawpath.BaseDir()
	}
	if baseDir == "" {
		return ""
	}
	return filepath.Join(baseDir, "data")
}

// profileExistsLabel renders the profile-existence state.
//
// **三态**：「是」/「否」/「读不动」。存储在但读不动的时候说「否」是撒谎
// —— 运维会朝「为什么没采到」的方向查，而真相是「存储读不动」（§18.2、
// §19.69）。这跟同一段里「Hub 通不通=未观察」是同一个道理：不是「否」，
// 是「没看见」。
func profileExistsLabel(state user.SyncState) string {
	if strings.TrimSpace(state.ProfileReadError) != "" {
		return "读不动"
	}
	return profileYesNo(state.ProfileExists)
}

// profileYesNo renders a boolean for the doctor message.
func profileYesNo(v bool) string {
	if v {
		return "是"
	}
	return "否"
}

// formatProfileTime renders a sync moment for the doctor detail.
func formatProfileTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}
