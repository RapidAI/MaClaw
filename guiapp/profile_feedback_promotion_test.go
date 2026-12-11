package guiapp

// 回流信号要真的把推荐带偏（§14.6 的第三条候选来源、§14.4 的快捷任务一行）：
// 用户接下过哪一类建议，那一类就该往前排。

import (
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

func TestProfileFeedbackSignalLiftsItsCategory(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	defer stopProfileTestMemoryStore(app)

	t.Setenv(user.ProfileModeEnvVar, "on")

	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	// 用户接下了「排成定时任务」那一类建议 —— 回流写进办事偏好。
	if err := app.RecordProfileFeedback(ProfileFeedbackRequest{
		Signal: string(user.FeedbackSuggestionAccepted),
		Class:  bubaoProfileClassSchedule,
	}); err != nil {
		t.Fatal(err)
	}
	profile := model.GetProfile()
	if got := profile.WorkPatterns.DisplayValue(); got != "反复做的活交给定时任务" {
		t.Fatalf("work patterns = %q", got)
	}

	result, err := app.ProfileTaskSuggestions()
	if err != nil {
		t.Fatal(err)
	}
	if result.Categories[0] != "workflow" {
		t.Fatalf("categories[0] = %q, want workflow (the user took the scheduling kind)", result.Categories[0])
	}
}

// 画像没有别的线索时，回流信号就是唯一的排序依据。
func TestProfileFeedbackSignalAloneOrdersTheCategories(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	defer stopProfileTestMemoryStore(app)

	t.Setenv(user.ProfileModeEnvVar, "on")
	if err := app.RecordProfileFeedback(ProfileFeedbackRequest{
		Signal: string(user.FeedbackSuggestionAccepted),
		Class:  bubaoProfileClassSchedule,
	}); err != nil {
		t.Fatal(err)
	}

	result, err := app.ProfileTaskSuggestions()
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Categories) != len(bubaoProfileTaskCategories) {
		t.Fatalf("categories = %v", result.Categories)
	}
	if result.Categories[0] != "workflow" {
		t.Fatalf("categories[0] = %q, want workflow", result.Categories[0])
	}
	// 别的类一条都没少（固定表兜底照旧）。
	if len(result.Categories) != 8 {
		t.Fatalf("categories = %v", result.Categories)
	}
}
