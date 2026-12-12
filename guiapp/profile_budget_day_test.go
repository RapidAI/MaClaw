package guiapp

// 额度计数跨零点要清零：昨天用满 9 次，今天诊断里不能还显示 9 次
// （§18.2 的反馈回路说的是**今天**用了几次）。

import (
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// Hub 报了今天的额度 → 数与日子一起记（日子是跨零点认数的依据）。
func TestProfileSyncRecordsTheDayOfTheModelCallCount(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	app.recordProfileSyncResult("push", user.DesktopOwnerID, ProfileSyncStatus{LoggedIn: true, ModelCallsToday: 3}, nil)
	state := user.CurrentSyncState()
	if state.ModelCallsToday != 3 {
		t.Fatalf("model calls today = %d, want 3", state.ModelCallsToday)
	}
	if want := user.ProfileCallDay(time.Now()); state.ModelCallsDay != want {
		t.Fatalf("model calls day = %q, want %q", state.ModelCallsDay, want)
	}
}

// 昨天的数今天不算数：Hub 说 0（今天还没用）时，本机不能留着昨天的 9 次。
func TestProfileSyncDropsYesterdaysModelCallCount(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	yesterday := time.Now().Add(-24 * time.Hour)
	user.UpdateSyncState(func(state *user.SyncState) {
		state.ModelCallsToday = 9
		state.ModelCallsDay = user.ProfileCallDay(yesterday)
	})

	app.recordProfileSyncResult("pull", user.DesktopOwnerID, ProfileSyncStatus{LoggedIn: true}, nil)
	state := user.CurrentSyncState()
	if state.ModelCallsToday != 0 {
		t.Fatalf("model calls today = %d, want 0 (yesterday's count does not count today)", state.ModelCallsToday)
	}
}
