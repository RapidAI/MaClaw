package doctor

// 用户画像诊断项（阶段二/四）。

import (
	"strings"
	"testing"
	"time"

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

// 「上次同步」要说清是推还是拉：只拉过说明本机的改动还没上云。
func TestProfileCheckDistinguishesPushFromPull(t *testing.T) {
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	at := time.Now().UTC().Truncate(time.Second)
	user.UpdateSyncState(func(state *user.SyncState) {
		state.LastSyncAt = at
		state.LastPullAt = at
		state.LastPushAt = at.Add(-time.Hour)
	})
	check := ProfileCheck()
	if _, ok := check.Detail["last_push"]; !ok {
		t.Fatalf("doctor detail has no last_push: %+v", check.Detail)
	}
	if _, ok := check.Detail["last_pull"]; !ok {
		t.Fatalf("doctor detail has no last_pull: %+v", check.Detail)
	}
	if !strings.Contains(check.Message, "上次拉") {
		t.Fatalf("message does not say the last sync was a pull: %q", check.Message)
	}

	// 推比拉新 —— 那一次同步是推出去的。
	user.UpdateSyncState(func(state *user.SyncState) {
		state.LastPushAt = at.Add(time.Hour)
	})
	check = ProfileCheck()
	if !strings.Contains(check.Message, "上次推") {
		t.Fatalf("message does not say the last sync was a push: %q", check.Message)
	}
}

// 推失败是静默的：用户以为画像已经上云了，其实它停在本机上。
// doctor 这一项就是那条反馈回路（§18.2）。
func TestProfileCheckReportsPendingPush(t *testing.T) {
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	user.UpdateSyncState(func(state *user.SyncState) {
		state.PendingPush = true
	})
	check := ProfileCheck()
	if pending, _ := check.Detail["pending_push"].(bool); !pending {
		t.Fatalf("doctor detail does not report the pending push: %+v", check.Detail)
	}
	if !strings.Contains(check.Message, "没上云") {
		t.Fatalf("message does not mention the pending push: %q", check.Message)
	}
}
