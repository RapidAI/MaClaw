package guiapp

// 跨端验收第三条（§6）：A 与 B 同时改**同一**维度 → 不丢用户确认的那条。
//
// 用户亲口说的最大（§4.5）：A 纠正过的那条是 user_confirmed，B 那边是自动
// 推断出来的 —— 合并时 A 那条必须留下，**B 那条不能盖掉它**。

import (
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

func TestProfileCrossDeviceKeepsTheUserConfirmedValue(t *testing.T) {
	t.Setenv(user.ProfileModeEnvVar, "on")

	hub := newProfileSyncFakeHub(t, nil)

	// 设备 A：用户亲口确认了沟通方式（user_confirmed）。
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
	if status, err := appA.ProfileSyncPush(ProfileSyncRequest{
		HubURL:   hub.server.URL,
		HubToken: "test-token",
		Scope:    user.DesktopOwnerID,
	}); err != nil || status.Error != "" {
		t.Fatalf("device A push failed: %v / %q", err, status.Error)
	}

	// 设备 B：自动推断出的沟通方式（不是 user_confirmed）。
	appB := newProfileTestApp(t)
	defer appB.saveAndCloseUserModel("test")
	modelB := appB.userModelForOwner(user.DesktopOwnerID)
	if modelB == nil {
		t.Fatal("device B profile model missing")
	}
	if err := modelB.UpdateDimension(user.DimensionCommunicationStyle, "详细", user.Evidence{
		Observation: "自动推断",
		Timestamp:   time.Now(),
		Source:      "pattern",
	}); err != nil {
		t.Fatalf("device B inference: %v", err)
	}
	if err := modelB.Save(); err != nil {
		t.Fatalf("device B save: %v", err)
	}

	// B 推 → 409 → 拉回合并 → 再推。
	if status, err := appB.ProfileSyncPush(ProfileSyncRequest{
		HubURL:   hub.server.URL,
		HubToken: "test-token",
		Scope:    user.DesktopOwnerID,
	}); err != nil || status.Error != "" {
		t.Fatalf("device B push failed: %v / %q", err, status.Error)
	}

	// 本机合并后要留下用户确认的那条。
	if got := appB.userModelForOwner(user.DesktopOwnerID).GetProfile().CommunicationStyle.Value; got != "简短" {
		t.Fatalf("device B profile value = %q, want %q —— 用户确认的那条被自动推断盖掉了", got, "简短")
	}

	// 云端那份也一样。
	document, _, _, _ := hub.snapshot()
	if !strings.Contains(document, "简短") {
		t.Fatalf("the cloud document lost the confirmed value: %s", document)
	}
}
