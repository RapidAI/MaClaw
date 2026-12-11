package guiapp

// 复查轮四：画像的本机实况 → 诊断状态（§18.2）。

import (
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// 维度数、过期数、画像是否存在 —— 这三个字段以前**没人写**，doctor 里
// 永远是 0 / false：「画像是看不见的子系统」（§18.2），出了事没有反馈
// 回路。
func TestProfileStateFeedsTheDoctorCounters(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	defer stopProfileTestMemoryStore(app)
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	ev := user.Evidence{Observation: "在写科研申报书", Timestamp: time.Now(), Source: "pattern"}
	if err := model.UpdateDimension(user.DimensionCurrentGoals, "科研申报", ev); err != nil {
		t.Fatal(err)
	}

	app.syncProfileState(user.DesktopOwnerID)
	state := user.CurrentSyncState()
	if state.Dimensions != 1 {
		t.Fatalf("dimensions = %d, want 1", state.Dimensions)
	}
	if state.Expired != 0 {
		t.Fatalf("expired = %d, want 0", state.Expired)
	}
	if !state.ProfileExists {
		t.Fatal("profile exists = false, want true")
	}
}

// 过期维度：值还留着（§15.3），所以它既算「有值」，也算「过期」。
func TestProfileStateCountsExpiredDimensions(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	defer stopProfileTestMemoryStore(app)
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	past := time.Now().Add(-100 * 24 * time.Hour)
	incoming := user.Dimension{Value: "写周报", Values: []string{"写周报"}, Confidence: 0.5, UpdatedAt: past, ExpiredAt: &past}
	if err := model.MergeDimension(user.DimensionCurrentGoals, incoming); err != nil {
		t.Fatal(err)
	}

	app.syncProfileState(user.DesktopOwnerID)
	state := user.CurrentSyncState()
	if state.Dimensions != 1 {
		t.Fatalf("dimensions = %d, want 1", state.Dimensions)
	}
	if state.Expired != 1 {
		t.Fatalf("expired = %d, want 1", state.Expired)
	}
}

// 诊断状态要说明「本进程看见过」—— doctor 据此区分「没有」与「本进程没
// 看见」（§19.43 步骤 1 的核对面是另一个进程，那边没有运行期状态）。
//
// 顺带把「是哪几维」也带上：光有「几个维度」看不出画像里有什么。
func TestProfileStateMarksTheRuntimeAsObserved(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	defer stopProfileTestMemoryStore(app)
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	ev := user.Evidence{Observation: "以后别再搞竞品分析", Timestamp: time.Now(), Source: "pattern"}
	if err := model.UpdateDimension(user.DimensionTaboos, "搞竞品分析", ev); err != nil {
		t.Fatal(err)
	}

	app.syncProfileState(user.DesktopOwnerID)
	state := user.CurrentSyncState()
	if !state.RuntimeObserved {
		t.Fatal("the runtime state was not marked as observed")
	}
	if len(state.DimensionNames) != 1 || state.DimensionNames[0] != user.DimensionTaboos {
		t.Fatalf("dimension names = %v", state.DimensionNames)
	}
}

// Hub 上有画像文档 → 「画像存在」为真：欢迎页层 2（「画像在 Hub 上却读不到
// 时用本机项目」）靠它 —— 以前它永远是 false，那一层**从来没跑过**。
func TestProfilePullMarksTheProfileAsExisting(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	app.recordProfileSyncResult("pull", ProfileSyncStatus{LoggedIn: true, HasDocument: true}, nil)
	if !user.CurrentSyncState().ProfileExists {
		t.Fatal("a pull that found a document did not mark the profile as existing")
	}
}
