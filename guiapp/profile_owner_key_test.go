package guiapp

// 一份画像文件只能有一份内存副本（§12.1 / §10.3）。
//
// 基座文件（老用户那份）的规范主人是桌面主助手：**空 owner 与它指的是同一个
// 文件**。以前缓存按 owner 字符串分，两种写法就是两份内存副本 —— 落盘是
// 「先删后写」，后写的那份把前一份的改动整份盖掉：用户刚说过的话当场没了，
// 而且没有任何人看得见。
//
// 另一半症状更隐蔽：拉回来时合并进的是那份**没人读**的副本 —— 提示词里还是
// 旧画像（用户以为已经同步了）；revision 也记在另一个 state 上，下一次推送
// 继续带「只许创建」，于是每次都吃 409（§4.4）。

import (
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// 空 owner 与桌面主助手必须是同一份画像。
func TestProfileEmptyOwnerAndDesktopOwnerShareOneModel(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	empty := app.userModelForOwner("")
	desktop := app.userModelForOwner(user.DesktopOwnerID)
	if empty == nil || desktop == nil {
		t.Fatal("profile model missing")
	}
	if empty != desktop {
		t.Fatal("空 owner 与桌面主助手打开了两份画像副本 —— 落盘时后写的那份会把前一份的改动整份盖掉")
	}
}

// 一份文件被写两次不能丢改动：先写的那一份不能被后写的抹掉。
//
// 退出时每个 owner 都会存一遍（`saveAndCloseUserModel`）—— 两份副本指向同一个
// 文件时，谁最后存谁说了算，另一份的改动当场没了。
func TestProfileSaveKeepsTheOtherCopyChanges(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	// 两份副本都在这里开出来（都还是同一份文件的内容）。
	empty := app.userModelForOwner("")
	desktop := app.userModelForOwner(user.DesktopOwnerID)

	// 用户说了一句话 → 写进桌面主助手那份 → 落盘。
	if err := desktop.UpdateDimension(user.DimensionCommunicationStyle, "简短", user.Evidence{
		Observation: "以后回答简短点",
		Timestamp:   time.Now(),
		Source:      "pattern",
	}); err != nil {
		t.Fatalf("update: %v", err)
	}
	if err := desktop.Save(); err != nil {
		t.Fatalf("save: %v", err)
	}

	// 退出时另一份副本也存一遍（`saveAndCloseUserModel` 每个 owner 都存）。
	if err := empty.Save(); err != nil {
		t.Fatalf("second save: %v", err)
	}

	reopened, err := user.NewModelForOwner(app.userModelPath(), user.DesktopOwnerID)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer func() { _ = reopened.Close() }()
	dim := reopened.GetProfile().CommunicationStyle
	if dim.DisplayValue() != "简短" {
		t.Fatalf("value = %q, want %q —— 另一份副本落盘时把这份改动整份盖掉了", dim.DisplayValue(), "简短")
	}
}

// 不带 scope 的拉取要落进**提示词读的那一份**（桌面主助手那份）。
//
// 拉取/推送是公开绑定，scope 可以缺省。缺省时合并要落进桌面主助手那份 ——
// 否则用户看到的是「同步成功了，画像却没变」。
func TestProfilePullWithoutScopeMergesIntoTheDesktopProfile(t *testing.T) {
	t.Setenv(user.ProfileModeEnvVar, "on")

	hub := newProfileSyncFakeHub(t, nil)

	// 设备 A：用户纠正过沟通方式，推上云。
	deviceA := newProfileTestApp(t)
	defer deviceA.saveAndCloseUserModel("test")
	modelA := deviceA.userModelForOwner(user.DesktopOwnerID)
	if modelA == nil {
		t.Fatal("device A profile model missing")
	}
	if err := modelA.CorrectDimension(user.DimensionCommunicationStyle, "简短"); err != nil {
		t.Fatalf("device A correction: %v", err)
	}
	if err := modelA.Save(); err != nil {
		t.Fatalf("device A save: %v", err)
	}
	if status, err := deviceA.ProfileSyncPush(ProfileSyncRequest{
		HubURL:   hub.server.URL,
		HubToken: "test-token",
		Scope:    user.DesktopOwnerID,
	}); err != nil || status.Error != "" {
		t.Fatalf("device A push: %v / %q", err, status.Error)
	}

	// 设备 B：不带 scope 拉回来。
	//
	// 桌面主助手那份画像在这个进程里**已经开着了**（第一次消息就会开），
	// 所以拉回来的内容落进另一份副本时，提示词读的那份不会跟着变。
	deviceB := newProfileTestApp(t)
	defer deviceB.saveAndCloseUserModel("test")
	handler := &IMMessageHandler{app: deviceB}
	if section := handler.userProfilePromptSection(user.DesktopOwnerID, false); section == nil {
		t.Fatal("profile prompt section missing")
	}
	if status, err := deviceB.ProfileSyncPull(ProfileSyncRequest{
		HubURL:   hub.server.URL,
		HubToken: "test-token",
	}); err != nil || status.Error != "" {
		t.Fatalf("device B pull: %v / %q", err, status.Error)
	}

	// 提示词读的就是这一份：里面必须有那条偏好。
	section := handler.userProfilePromptSection(user.DesktopOwnerID, false)
	if section == nil {
		t.Fatal("profile prompt section missing")
	}
	if payload := section(); !strings.Contains(payload, "简短") {
		t.Fatalf("prompt payload = %q —— 拉回来了，画像却没生效", payload)
	}

	// revision 也得记在同一份 state 上：否则下一次推送继续带「只许创建」，
	// 每次都吃 409（§4.4）。
	if got := deviceB.profileSyncRevisionFor(user.DesktopOwnerID); got == "" {
		t.Fatal("拉取之后没记住云端的 revision —— 下一次推送会一直吃 409")
	}
}
