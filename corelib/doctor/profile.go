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
	}
	if state.LastRevision != "" {
		detail["revision"] = state.LastRevision
	}

	hint := "MACLAW_PROFILE=off|shadow|on; 默认 shadow（先观察再切 on）"
	msg := fmt.Sprintf("profile mode=%s", mode)
	if state.Dimensions > 0 {
		msg += fmt.Sprintf("; dimensions=%d expired=%d", state.Dimensions, state.Expired)
	}
	if used > 0 {
		msg += fmt.Sprintf("; model_calls_today=%d", used)
	}
	if state.LastError != "" {
		msg += "; last_error=" + state.LastError
	}
	status := StatusInfo
	if state.LastError != "" {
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
