package guiapp

// 跨端整条链的端到端钉子。
//
// 前几轮修的都是这条链上的某一节（推、拉、合并、冲突、过期、隐私、上云时机）。
// 每一节各有钉子，但**整条链**从来没有被一次性验过 —— 于是「每一节都绿」
// 并不等于「另一台机器真的能用上这份画像」。
//
// 这里走完整一圈：设备 A 改画像 → 推上云 → 设备 B 拉回来 → B 的提示词里
// 真的出现那条偏好。中间任何一节没接上，这条钉子就红。

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

func TestProfileCrossDeviceRoundTripReachesThePrompt(t *testing.T) {
	t.Setenv(user.ProfileModeEnvVar, "on")

	hub := newProfileSyncFakeHub(t, nil)

	// 设备 A：用户亲口确认了沟通方式。
	appA := newProfileTestApp(t)
	defer appA.saveAndCloseUserModel("test")
	modelA := appA.userModelForOwner(user.DesktopOwnerID)
	if modelA == nil {
		t.Fatal("device A profile model missing")
	}
	if err := modelA.CorrectDimension(user.DimensionCommunicationStyle, "简短"); err != nil {
		t.Fatalf("device A correction: %v", err)
	}
	if err := modelA.Save(); err != nil {
		t.Fatalf("device A save: %v", err)
	}

	// A 推上云。
	status, err := appA.ProfileSyncPush(ProfileSyncRequest{
		HubURL:   hub.server.URL,
		HubToken: "test-token",
		Scope:    user.DesktopOwnerID,
	})
	if err != nil {
		t.Fatalf("device A push failed: %v", err)
	}
	if status.Error != "" {
		t.Fatalf("device A push reported %q", status.Error)
	}

	// 设备 B：另一台机器，本机画像是空的。
	appB := newProfileTestApp(t)
	defer appB.saveAndCloseUserModel("test")
	if got := appB.userModelForOwner(user.DesktopOwnerID).GetProfile().CommunicationStyle.Value; got != "" {
		t.Fatalf("device B already has a profile value %q", got)
	}

	// B 拉回来。
	pullStatus, err := appB.ProfileSyncPull(ProfileSyncRequest{
		HubURL:   hub.server.URL,
		HubToken: "test-token",
		Scope:    user.DesktopOwnerID,
	})
	if err != nil {
		t.Fatalf("device B pull failed: %v", err)
	}
	if pullStatus.Error != "" {
		t.Fatalf("device B pull reported %q", pullStatus.Error)
	}

	// B 的画像里真的有那条偏好。
	if got := appB.userModelForOwner(user.DesktopOwnerID).GetProfile().CommunicationStyle.Value; got != "简短" {
		t.Fatalf("device B profile value = %q, want %q —— 拉回来的画像没进本机画像", got, "简短")
	}

	// **B 的提示词里真的带着它** —— 这一步才是「另一台机器用上了这份画像」。
	handlerB := &IMMessageHandler{app: appB}
	section := handlerB.userProfilePromptSection(user.DesktopOwnerID, false)
	if section == nil {
		t.Fatal("device B did not build a profile prompt section")
	}
	payload := section()
	if !strings.Contains(payload, "简短") {
		t.Fatalf("device B prompt payload = %q —— 拉回来的画像没进提示词", payload)
	}
}
