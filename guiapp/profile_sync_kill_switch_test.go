package guiapp

// 总开关罩住跨端同步的两个对外入口（§18.1：off = 画像完全不参与）。
//
// 后台那条路早就查过开关（scheduleProfilePush / PullProfileInBackground），
// 这两个入口没查 —— off 模式下拉取会把云端那份**合并进本机画像并落盘**，
// 推送会把本机那份交给服务端。off 是出事时的回滚开关：回滚之后画像还在
// 读写，比没有这个开关还糟。

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// off 模式下推送不许发出去 —— 本机那份画像一个字都不许交给服务端。
func TestProfileSyncPushIsRefusedWhenTheProfileIsOff(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "off")

	hub := newProfileSyncFakeHub(t, nil)

	status, err := app.ProfileSyncPush(ProfileSyncRequest{
		HubURL:   hub.server.URL,
		HubToken: "test-token",
		Scope:    user.DesktopOwnerID,
	})
	if err != nil {
		t.Fatalf("push failed: %v", err)
	}
	if !strings.Contains(status.Error, "关闭") {
		t.Fatalf("push error = %q, want it to say the profile is off", status.Error)
	}
	_, _, puts, _ := hub.snapshot()
	if puts != 0 {
		t.Fatalf("the hub saw %d pushes in off mode, want none", puts)
	}
}

// off 模式下拉取不许把云端那份合并进本机画像。
//
// 这一条比推送更要紧：合并是要落盘的 —— 画像在 off 模式下回到本机，
// 下次切 on 时它就在那儿等着生效了，而用户以为 off 期间什么都没发生。
func TestProfileSyncPullDoesNotMergeWhenTheProfileIsOff(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "off")

	// 云端那份是另一台设备推上去的（有一维「工具偏好 = Python」）。
	hub := newProfileSyncFakeHub(t, profileSyncOtherDeviceDocument(t, app))

	status, err := app.ProfileSyncPull(ProfileSyncRequest{
		HubURL:   hub.server.URL,
		HubToken: "test-token",
		Scope:    user.DesktopOwnerID,
	})
	if err != nil {
		t.Fatalf("pull failed: %v", err)
	}
	if !strings.Contains(status.Error, "关闭") {
		t.Fatalf("pull error = %q, want it to say the profile is off", status.Error)
	}
	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	profile := model.GetProfile()
	if got := profile.PreferredLanguages.DisplayValue(); got != "" {
		t.Fatalf("off mode merged a cloud dimension into the local profile: %q", got)
	}
	if pulls := profileSyncFakeHubPulls(hub); pulls != 0 {
		t.Fatalf("the hub saw %d pulls in off mode, want none", pulls)
	}
}

// shadow 模式下同步照常 —— 这是上一条的护栏，别把开关连同步一起堵死
// （shadow 的语义是「照常采集、照常存、照常合并」，只是不注入、不影响推荐）。
func TestProfileSyncStillWorksInShadowMode(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "shadow")

	hub := newProfileSyncFakeHub(t, nil)

	status, err := app.ProfileSyncPush(ProfileSyncRequest{
		HubURL:   hub.server.URL,
		HubToken: "test-token",
		Scope:    user.DesktopOwnerID,
	})
	if err != nil {
		t.Fatalf("push failed: %v", err)
	}
	if status.Error != "" {
		t.Fatalf("push reported %q in shadow mode", status.Error)
	}
	_, _, puts, _ := hub.snapshot()
	if puts != 1 {
		t.Fatalf("puts = %d, want the push to go through in shadow mode", puts)
	}
}

// profileSyncFakeHubPulls 读回假 Hub 收到的拉取次数。
func profileSyncFakeHubPulls(h *profileSyncFakeHub) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.pulls
}
