package guiapp

// 回流那条路对**显式维度**也要守同一套互斥判据（§19.65）。
//
// 这一条钉的是产品侧的那道接缝：回流信号经 RecordProfileFeedback 进来，
// 显式点名维度时，走的是与采集（UpdateDimension）、合并（MergeDimension）
// 同一套判据 —— 撞上互斥分组就换结论、整档一起换、置信度降一档。
//
// 以前回流那条路只并集：同一维度有三个写法、两种判据（§19.65）。

import (
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

func TestProfileFeedbackHonorsExclusiveGroupsOnAnExplicitDimension(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "on")

	for _, value := range []string{"上午", "晚上"} {
		if err := app.RecordProfileFeedback(ProfileFeedbackRequest{
			Signal:    string(user.FeedbackSuggestionAccepted),
			Dimension: user.DimensionCollaborationRhythm,
			Value:     value,
		}); err != nil {
			t.Fatalf("RecordProfileFeedback(%s): %v", value, err)
		}
	}

	model := app.userModelForOwner(desktopUserID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	profile := model.GetProfile()
	if got := profile.CollaborationRhythm.DisplayValue(); got != "晚上" {
		t.Fatalf("collaboration rhythm = %q, want 晚上 —— 互斥的那一档要换掉", got)
	}
}
