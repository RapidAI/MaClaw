package guiapp

// 换数据目录后，画像的诊断状态要跟着重置（§18.2）。

import (
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// 诊断状态是**路径绑定**的：维度数、画像是否存在、上次同步时刻说的都是
// 旧数据目录的画像。换目录后不清零，doctor 报的是上一个目录的实况 ——
// 「画像是看不见的子系统」那条反馈回路会指着错的目录说话。
func TestProfileDiagnosticStateIsResetWhenTheDataDirChanges(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	user.UpdateSyncState(func(state *user.SyncState) {
		state.Dimensions = 3
		state.Expired = 1
		state.SetProfileLocal(user.DesktopOwnerID, true)
		state.LastSyncAt = time.Now()
	})

	app.resetPathBoundStateForDataDirChange()

	state := user.CurrentSyncState()
	if state.Dimensions != 0 || state.Expired != 0 || state.ProfileExistsFor(user.DesktopOwnerID) {
		t.Fatalf("the diagnostic state survived the data dir change: %+v", state)
	}
}

func TestSyncProfileStateClearsDesktopCountsWhenStoreDisappears(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	user.UpdateSyncState(func(state *user.SyncState) {
		state.Dimensions = 4
		state.Expired = 2
		state.DimensionNames = []string{user.DimensionPreferredLanguages, user.DimensionToolPreferences}
		state.SetProfileLocal(user.DesktopOwnerID, true)
	})

	// 本机尚未建立桌面画像存储：syncProfileState 必须把维度计数和名称一并清零，
	// 不能留下「画像存在=否; dimensions=4」的自相矛盾诊断状态。
	app.syncProfileState(user.DesktopOwnerID)

	state := user.CurrentSyncState()
	if state.ProfileExistsFor(user.DesktopOwnerID) {
		t.Fatalf("expected desktop profile existence to reset, got %+v", state)
	}
	if state.Dimensions != 0 || state.Expired != 0 || len(state.DimensionNames) != 0 {
		t.Fatalf("stale desktop counts survived syncProfileState: dims=%d expired=%d names=%v",
			state.Dimensions, state.Expired, state.DimensionNames)
	}
}
