package guiapp

// 跨端验收（§6）：两台设备各改各的，后推的那台要能合并后重推。
//
// 这一条走的是最难的组合：B 手里那份 revision 是过期的（它还没拉过 A 刚
// 推上去的那份）→ 推送 409 → 拉回来合并 → 再推一次 → 云端两份都在。
// 每一节各有钉子，但这一整串从来没被一起验过。

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

func TestProfileCrossDeviceConflictMergesBothSides(t *testing.T) {
	t.Setenv(user.ProfileModeEnvVar, "on")

	hub := newProfileSyncFakeHub(t, nil)

	// 设备 A：改沟通方式，推上去。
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

	// 设备 B：本机改了领域，还没拉过 A 那份 —— 它的 revision 是过期的。
	appB := newProfileTestApp(t)
	defer appB.saveAndCloseUserModel("test")
	modelB := appB.userModelForOwner(user.DesktopOwnerID)
	if modelB == nil {
		t.Fatal("device B profile model missing")
	}
	if err := modelB.CorrectDimension(user.DimensionDomainExpertise, "Go 后端"); err != nil {
		t.Fatalf("device B correction: %v", err)
	}
	if err := modelB.Save(); err != nil {
		t.Fatalf("device B save: %v", err)
	}

	status, err := appB.ProfileSyncPush(ProfileSyncRequest{
		HubURL:   hub.server.URL,
		HubToken: "test-token",
		Scope:    user.DesktopOwnerID,
	})
	if err != nil {
		t.Fatalf("device B push failed: %v", err)
	}
	if status.Error != "" {
		t.Fatalf("device B push reported %q", status.Error)
	}

	// 云端两份都在。
	document, _, puts, conflicts := hub.snapshot()
	if conflicts == 0 {
		t.Fatal("device B pushed without a conflict —— the stale revision was not enforced")
	}
	if puts < 2 {
		t.Fatalf("puts = %d, want the conflict to be followed by a re-push", puts)
	}
	if !strings.Contains(document, "简短") {
		t.Fatalf("the cloud document lost device A side: %s", document)
	}
	if !strings.Contains(document, "Go 后端") {
		t.Fatalf("the cloud document lost device B side: %s", document)
	}

	// B 的本机画像里两份都在（合并过了）。
	profileB := appB.userModelForOwner(user.DesktopOwnerID).GetProfile()
	if profileB.CommunicationStyle.Value != "简短" {
		t.Fatalf("device B lost device A side: %q", profileB.CommunicationStyle.Value)
	}
	if profileB.DomainExpertise.Value != "Go 后端" {
		t.Fatalf("device B lost its own side: %q", profileB.DomainExpertise.Value)
	}

	// A 再拉一次：它也该看到 B 那一份。
	if _, err := appA.ProfileSyncPull(ProfileSyncRequest{
		HubURL:   hub.server.URL,
		HubToken: "test-token",
		Scope:    user.DesktopOwnerID,
	}); err != nil {
		t.Fatalf("device A pull failed: %v", err)
	}
	profileA := appA.userModelForOwner(user.DesktopOwnerID).GetProfile()
	if profileA.DomainExpertise.Value != "Go 后端" {
		t.Fatalf("device A did not pick up device B side: %q", profileA.DomainExpertise.Value)
	}
}
