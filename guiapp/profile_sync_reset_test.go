package guiapp

// 跨端验收第四条（§4.5）：用户在一台机器上**删掉**一条偏好，那条偏好不该
// 继续活在另一台机器上。
//
// 删除与「还没有」是两件事：上云文档里少了一个维度，本来可以理解成「这台
// 机器不知道这一维」，也可以理解成「用户把它删了」。以前两者不分 ——
// 客户端把「值空 + 证据空」的维度整个从文档里省掉，另一台机器拉回来时
// 按维度合并，只合并文档里有的维度：本机那条旧值原封不动。用户明明删了，
// 换个设备那条偏好又冒出来了。
//
// 现在的口径：**重置要留痕**。删过的维度在文档里是「空的但有删除标记」，
// 另一台机器拉到这条标记就把本机那条一起清掉 —— 跟「用户亲口说的最大」
// 同一套规矩（§4.5）。

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// profileDocumentDimensions 读回上云文档里的维度表。
func profileDocumentDimensions(t *testing.T, document string) map[string]user.Dimension {
	t.Helper()
	var doc struct {
		Dimensions map[string]user.Dimension `json:"dimensions"`
	}
	if err := json.Unmarshal([]byte(document), &doc); err != nil {
		t.Fatalf("decode cloud document: %v", err)
	}
	return doc.Dimensions
}

func TestProfileCrossDeviceResetClearsTheValueOnTheOtherDevice(t *testing.T) {
	t.Setenv(user.ProfileModeEnvVar, "on")

	hub := newProfileSyncFakeHub(t, nil)

	// 设备 A：用户纠正过沟通方式（user_confirmed），推上云。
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

	// 设备 B：拉回来，那条偏好在 B 上。
	appB := newProfileTestApp(t)
	defer appB.saveAndCloseUserModel("test")
	if status, err := appB.ProfileSyncPull(ProfileSyncRequest{
		HubURL:   hub.server.URL,
		HubToken: "test-token",
		Scope:    user.DesktopOwnerID,
	}); err != nil || status.Error != "" {
		t.Fatalf("device B pull failed: %v / %q", err, status.Error)
	}
	if got := appB.userModelForOwner(user.DesktopOwnerID).GetProfile().CommunicationStyle.Value; got != "简短" {
		t.Fatalf("device B value = %q, want %q", got, "简短")
	}

	// 用户在 A 上把它删了（manage_user_model reset 那条路），并推上云。
	if err := modelA.ResetDimension(user.DimensionCommunicationStyle); err != nil {
		t.Fatalf("device A reset: %v", err)
	}
	if err := modelA.Save(); err != nil {
		t.Fatalf("device A save after reset: %v", err)
	}
	if status, err := appA.ProfileSyncPush(ProfileSyncRequest{
		HubURL:   hub.server.URL,
		HubToken: "test-token",
		Scope:    user.DesktopOwnerID,
	}); err != nil || status.Error != "" {
		t.Fatalf("device A push after reset failed: %v / %q", err, status.Error)
	}

	// 云端文档里要留着这一维度（空的，但有删除标记）——
	// 整个省掉就分不清「删了」与「不知道」。
	document, _, _, _ := hub.snapshot()
	dimensions := profileDocumentDimensions(t, document)
	dim, ok := dimensions[user.DimensionCommunicationStyle]
	if !ok {
		t.Fatalf("the reset dimension vanished from the cloud document: %s", document)
	}
	if dim.DisplayValue() != "" {
		t.Fatalf("the reset dimension still carries a value: %q", dim.DisplayValue())
	}

	// B 再拉一次：那条偏好在 B 上也要没了。
	if status, err := appB.ProfileSyncPull(ProfileSyncRequest{
		HubURL:   hub.server.URL,
		HubToken: "test-token",
		Scope:    user.DesktopOwnerID,
	}); err != nil || status.Error != "" {
		t.Fatalf("device B second pull failed: %v / %q", err, status.Error)
	}
	got := appB.userModelForOwner(user.DesktopOwnerID).GetProfile().CommunicationStyle
	if got.DisplayValue() != "" {
		t.Fatalf("device B still has the deleted value %q —— 用户删掉的偏好继续活在另一台机器上", got.DisplayValue())
	}
	// 提示词里也不能再有它。
	handlerB := &IMMessageHandler{app: appB}
	if section := handlerB.userProfilePromptSection(user.DesktopOwnerID, false); section != nil {
		if payload := section(); strings.Contains(payload, "简短") {
			t.Fatalf("the deleted value is still in the prompt: %q", payload)
		}
	}
}
