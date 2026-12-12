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
