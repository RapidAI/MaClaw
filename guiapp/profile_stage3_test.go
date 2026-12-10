package guiapp

// 用户画像：消费端接线与跨端合并的验收（阶段三）。

import (
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

func TestMergeProfileHumanLayerKeepsBudget(t *testing.T) {
	merged := mergeProfileHumanLayer("用户偏好与指令: 偏好文档", "沟通方式：简短 | 工具偏好：Go", 20)
	if !strings.Contains(merged, "沟通方式：简短") {
		t.Fatalf("merged = %q", merged)
	}
	if len([]rune(merged)) > 20 {
		t.Fatalf("merged block exceeds its budget: %q", merged)
	}
	if got := mergeProfileHumanLayer("偏好文档", "", 600); got != "偏好文档" {
		t.Fatalf("empty human layer changed the block: %q", got)
	}
}

func TestProfileDocumentRoundTripMergesByDimension(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	ev := user.Evidence{Observation: "uses Go", Timestamp: time.Now(), Source: "pattern"}
	if err := model.UpdateDimension("preferred_languages", "Go", ev); err != nil {
		t.Fatal(err)
	}

	document, err := profileSyncDocument(model, user.DesktopOwnerID)
	if err != nil {
		t.Fatal(err)
	}
	other := app.userModelForOwner("desktop-user:other")
	if other == nil {
		t.Fatal("second profile model missing")
	}
	if err := applyProfileDocument(other, document); err != nil {
		t.Fatal(err)
	}
	profile := other.GetProfile()
	if !dimensionHasValue(profile.PreferredLanguages, "Go") {
		t.Fatalf("cloud profile did not reach the other scope: %#v", profile.PreferredLanguages.Values)
	}
}

func dimensionHasValue(dim user.Dimension, value string) bool {
	if strings.EqualFold(strings.TrimSpace(dim.Value), value) {
		return true
	}
	for _, item := range dim.Values {
		if strings.EqualFold(strings.TrimSpace(item), value) {
			return true
		}
	}
	return false
}
