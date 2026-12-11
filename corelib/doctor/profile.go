package doctor

// User profile subsystem diagnostics (8 fields, §18.2).

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// ProfileCheck reports the user profile mode, store state and sync state.
//
// 画像是「看不见的子系统」：owner 隔离、跨端合并、每日总闸三处出问题时
// 用户和运维都看不见 —— 这一项就是那条反馈回路。
func ProfileCheck() Check {
	mode := user.ResolveProfileMode()
	state := user.CurrentSyncState()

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
	detail := map[string]any{
		"mode": mode,
		// 「生效」与「模式」是两件事（§18.2 的字段表里两项都有）：shadow 下
		// 画像照常采集照常存，但**一个字都不进对话、不影响推荐**。切 on
		// 之前运维要看的正是这一位 —— 只看 mode=shadow 还得自己记着
		// 「shadow 是不生效的」。
		"enabled":        user.ProfileModeInjects(),
		"env":            strings.TrimSpace(os.Getenv(user.ProfileModeEnvVar)),
		"profile_exists": state.ProfileExists,
		"dimensions":     state.Dimensions,
		"expired":        state.Expired,
		"last_sync":      formatProfileTime(state.LastSyncAt),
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
	msg += fmt.Sprintf("; 画像存在=%s", profileYesNo(state.ProfileExists))
	msg += fmt.Sprintf("; Hub 通不通=%s", profileYesNo(state.HubReachable))
	if state.Dimensions > 0 {
		msg += fmt.Sprintf("; dimensions=%d expired=%d", state.Dimensions, state.Expired)
	}
	if used > 0 {
		msg += fmt.Sprintf("; model_calls_today=%d", used)
	}
	if state.ShadowEvents > 0 {
		// 这个数是**本次进程**写的条数，重启就从零再数 —— 别说成总数：
		// 照那个数判断「shadow 跑够时间了没有」会提前切 on。累计条数与
		// 首次时刻在 System Doctor 的「对照记录」那一节（跨重启看得到）。
		msg += fmt.Sprintf("; shadow 对照记录 本次进程 %d 条（最近：%s）", state.ShadowEvents, state.ShadowLastKind)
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
	status := StatusInfo
	if state.LastError != "" || state.ShadowLastError != "" {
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
