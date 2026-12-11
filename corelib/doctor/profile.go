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

	used := state.ModelCallsToday
	if used == 0 {
		used = user.DefaultModelCallBudget.Used("", time.Now())
	}
	detail := map[string]any{
		"mode":              mode,
		"env":               strings.TrimSpace(os.Getenv(user.ProfileModeEnvVar)),
		"profile_exists":    state.ProfileExists,
		"dimensions":        state.Dimensions,
		"expired":           state.Expired,
		"last_sync":         formatProfileTime(state.LastSyncAt),
		"hub_reachable":     state.HubReachable,
		"model_calls_today": used,
		"last_error":        state.LastError,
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

// formatProfileTime renders a sync moment for the doctor detail.
func formatProfileTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}
