package doctor

// 用户画像诊断项（阶段二/四）。

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// shadow 对照记录要能在 doctor 里看到 —— 切 on 的判据靠它（§17.1）。
func TestProfileCheckReportsShadowRecords(t *testing.T) {
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	check := ProfileCheck()
	if check.ID != "user.profile" {
		t.Fatalf("check id = %q", check.ID)
	}
	if _, ok := check.Detail["shadow_events"]; !ok {
		t.Fatalf("doctor detail has no shadow counter: %+v", check.Detail)
	}

	user.UpdateSyncState(func(state *user.SyncState) {
		state.ShadowEvents = 7
		state.ShadowLastKind = user.ShadowKindSuggestion
	})
	check = ProfileCheck()
	events, ok := check.Detail["shadow_events"].(int)
	if !ok || events != 7 {
		t.Fatalf("shadow_events = %v", check.Detail["shadow_events"])
	}
	if kind, _ := check.Detail["shadow_last_kind"].(string); kind != user.ShadowKindSuggestion {
		t.Fatalf("shadow_last_kind = %q", kind)
	}
	if !strings.Contains(check.Message, "shadow") {
		t.Fatalf("message does not mention the shadow log: %q", check.Message)
	}
	// 这个计数是本次进程的条数：别说成总数 —— 照那个数判断「shadow 跑够
	// 时间了没有」会提前切 on（§17.1）。
	if !strings.Contains(check.Message, "本次进程") {
		t.Fatalf("message does not scope the counter to this process: %q", check.Message)
	}
}
