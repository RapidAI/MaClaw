package doctor

// 画像诊断项的输出行要**看得见**（§18.6）：「画像是否存在」「Hub 通不通」
// 这两条以前只躺在 detail 里，而 CLI 的 FormatReport 与前端的
// SystemDoctorDialog 都只渲染 message —— 等于没有。

import (
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// doctor 的输出（CLI 报告与前端对话框）里要能看到画像在不在、Hub 通不通。
func TestProfileCheckMessageShowsProfileExistsAndHubReachability(t *testing.T) {
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	user.UpdateSyncState(func(state *user.SyncState) {
		state.SetProfileLocal(user.DesktopOwnerID, true)
		state.HubReachable = false
		// 运行期状态**本进程看见过**（GUI 那一档）：这时「Hub 通不通」说的是
		// 真话。另一个进程（CLI）里没有运行期状态，那一档是「未观察」。
		state.RuntimeObserved = true
	})

	check := ProfileCheck()
	if !strings.Contains(check.Message, "画像存在=是") {
		t.Fatalf("the doctor output does not say whether a profile exists: %q", check.Message)
	}
	if !strings.Contains(check.Message, "Hub 通不通=否") {
		t.Fatalf("the doctor output does not say whether the Hub is reachable: %q", check.Message)
	}
}

// 昨天的额度今天不算数：昨天用满 9 次，今天诊断里不能还显示 9 次。
func TestProfileCheckDoesNotCountYesterdaysModelCalls(t *testing.T) {
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })
	user.DefaultModelCallBudget.Reset()
	t.Cleanup(func() { user.DefaultModelCallBudget.Reset() })

	yesterday := time.Now().Add(-24 * time.Hour)
	user.UpdateSyncState(func(state *user.SyncState) {
		state.ModelCallsToday = 9
		state.ModelCallsDay = user.ProfileCallDay(yesterday)
	})

	check := ProfileCheck()
	used, ok := check.Detail["model_calls_today"].(int)
	if !ok {
		t.Fatalf("model_calls_today is missing: %v", check.Detail["model_calls_today"])
	}
	if used != 0 {
		t.Fatalf("model_calls_today = %d, want 0 (yesterday's count does not count today)", used)
	}
}

// 「画像生效」与「画像在不在」是两件事（§18.2 的字段表里两项都有）。
//
// shadow 下画像照常采集照常存，但一个字都不进对话、不影响推荐（§18.1）——
// 切 on 之前运维要看的正是这一位，只看 mode=shadow 还得自己记着「shadow 是不
// 生效的」。诊断输出（只有一行 message）里必须能一眼看出来。
func TestProfileCheckSaysWhetherTheProfileTakesEffect(t *testing.T) {
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	t.Setenv(user.ProfileModeEnvVar, "shadow")
	check := ProfileCheck()
	if !strings.Contains(check.Message, "画像生效=否") {
		t.Fatalf("the doctor output does not say the profile is inert in shadow mode: %q", check.Message)
	}
	if enabled, ok := check.Detail["enabled"].(bool); !ok || enabled {
		t.Fatalf("enabled = %v, want false in shadow mode", check.Detail["enabled"])
	}

	t.Setenv(user.ProfileModeEnvVar, "on")
	check = ProfileCheck()
	if !strings.Contains(check.Message, "画像生效=是") {
		t.Fatalf("the doctor output does not say the profile takes effect in on mode: %q", check.Message)
	}
	if enabled, ok := check.Detail["enabled"].(bool); !ok || !enabled {
		t.Fatalf("enabled = %v, want true in on mode", check.Detail["enabled"])
	}
}
