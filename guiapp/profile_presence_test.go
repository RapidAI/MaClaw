package guiapp

// 「画像存在」是**按 owner** 的事实（§19.93）。
//
// 以前那是一个全局布尔：任一 owner 拉回来一份就把全局置真（A 身份在 Hub 上有
// 画像，被说成「桌面主助手有画像」），而且**永不复位**（Hub 上那份删掉了也还
// 当真）。欢迎页层 2（「画像在 Hub 上却读不到时用本机项目」）与诊断项的
// 「画像存在」都读它 —— 于是层 2 会因为**别的**身份的画像而触发。

import (
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// 拉回来一份，是**那个 owner** 的画像存在；别的 owner 不受影响；Hub 上那份
// 删掉了会复位。
func TestProfilePresenceIsRecordedPerOwner(t *testing.T) {
	app := newProfileTestApp(t)
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	other := "desktop-user:D:/projects/a"
	app.recordProfileSyncResult("pull", other, ProfileSyncStatus{LoggedIn: true, HasDocument: true}, nil)
	state := user.CurrentSyncState()
	if !state.ProfileExistsFor(other) {
		t.Fatal("那个 owner 在 Hub 上有画像，状态里却没有")
	}
	if state.ProfileExistsFor(user.DesktopOwnerID) {
		t.Fatal("别的 owner 在 Hub 上有画像，被说成桌面主助手也有")
	}

	// Hub 上那份删掉了 → 复位（以前那一个全局位永不复位）。
	app.recordProfileSyncResult("pull", other, ProfileSyncStatus{LoggedIn: true, HasDocument: false}, nil)
	if user.CurrentSyncState().ProfileExistsFor(other) {
		t.Fatal("Hub 上那份删掉了，画像存在却还当真")
	}
}

// 本机那半也是按 owner 记的。
func TestSyncProfileStateRecordsTheOwnerItWasGiven(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	other := "desktop-user:D:/projects/a"
	model := app.userModelForOwner(other)
	if model == nil {
		t.Fatal("profile model missing")
	}
	ev := user.Evidence{Observation: "说话简短点", Timestamp: time.Now(), Source: "pattern"}
	if err := model.UpdateDimension(user.DimensionCommunicationStyle, "简短", ev); err != nil {
		t.Fatal(err)
	}

	app.syncProfileState(other)
	state := user.CurrentSyncState()
	if !state.ProfileExistsFor(other) {
		t.Fatal("那个 owner 本机有画像，状态里却没有")
	}
	if state.ProfileExistsFor(user.DesktopOwnerID) {
		t.Fatal("别的 owner 本机有画像，被说成桌面主助手也有")
	}
}

// 本机那半能复位：画像被清掉后要说没有（以前那一个全局位永不复位）。
func TestSyncProfileStateResetsTheLocalPresenceWhenTheProfileIsGone(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	other := "desktop-user:D:/projects/a"
	model := app.userModelForOwner(other)
	if model == nil {
		t.Fatal("profile model missing")
	}
	ev := user.Evidence{Observation: "说话简短点", Timestamp: time.Now(), Source: "pattern"}
	if err := model.UpdateDimension(user.DimensionCommunicationStyle, "简短", ev); err != nil {
		t.Fatal(err)
	}

	app.syncProfileState(other)
	if !user.CurrentSyncState().ProfileExistsFor(other) {
		t.Fatal("那个 owner 本机有画像，状态里却没有")
	}

	// 画像被清掉（用户改口、数据被清）→ 本机那半要复位。
	if err := model.ResetDimension(user.DimensionCommunicationStyle); err != nil {
		t.Fatal(err)
	}
	app.syncProfileState(other)
	if user.CurrentSyncState().ProfileExistsFor(other) {
		t.Fatal("画像已经清空了，画像存在却还当真")
	}
}

// 欢迎页层 2 不因**别的**身份的画像而触发。
//
// 层 2 的前提是「画像在 Hub 上却读不到」—— 说的是**这个** owner 的画像。
// 以前那一个全局位让任何一个 owner 的画像都能把层 2 点亮。
func TestProfileTaskSuggestionsDoesNotUseAnotherOwnersProfile(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "on")

	original := bubaoProfileProjectsSource
	bubaoProfileProjectsSource = func(a *App) ([]BubaoProfileProject, string) {
		return testProfileProjects(), ""
	}
	t.Cleanup(func() { bubaoProfileProjectsSource = original })

	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	// 另一个身份在 Hub 上有画像；桌面主助手那份是空的。
	app.recordProfileSyncResult("pull", "desktop-user:D:/projects/a", ProfileSyncStatus{LoggedIn: true, HasDocument: true}, nil)

	result, err := app.ProfileTaskSuggestions()
	if err != nil {
		t.Fatalf("ProfileTaskSuggestions() error = %v", err)
	}
	if result.Source == "project" {
		t.Fatal("层 2 用上了别的身份的画像：桌面主助手那份明明是空的")
	}
}

// 本机那份整个没了（库不在）→ 本机那半也要复位。
//
// 这一档与上一档是**同一个判据的两条路**：库在但没值（上一档）与库不在
// （这一档），都得说「没有画像」。
func TestSyncProfileStateClearsTheLocalPresenceWhenTheStoreIsGone(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	other := "desktop-user:D:/projects/a"
	// 先说它有（本机有过一份）。
	user.UpdateSyncState(func(state *user.SyncState) {
		state.SetProfileLocal(other, true)
	})
	// 本机那份没了 → 说没有。
	app.syncProfileState(other)
	if user.CurrentSyncState().ProfileExistsFor(other) {
		t.Fatal("本机那份画像已经不在了，画像存在却还当真")
	}
}
