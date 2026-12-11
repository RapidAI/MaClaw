package guiapp

// 回流信号改了画像，卡片却因为复用键没变而被直接复用 —— 「回流信号回到推荐」
// 这条链在最后一步断了。
//
// 卡片的复用键里带着一份「画像摘要」（bubaoProfileFactsDigest）：画像变了
// 就该重做那张卡。回流信号落在「办事偏好」与「交付偏好」上，而摘要以前只
// 算主线、领域、工具、雷区 —— 那一维变了，摘要没变 → 卡片被复用 → 回流的
// 效果当天看不出来。

import (
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// 回流信号落在的那一维（办事偏好）必须进卡片的复用键。
func TestProfileFactsDigestFollowsTheFeedbackDimension(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	// shadow：画像不影响推荐，卡不该因为画像变而重做。
	t.Setenv(user.ProfileModeEnvVar, "shadow")
	if digest := app.bubaoProfileFactsDigest(); digest != "" {
		t.Fatalf("shadow mode changed the card digest: %q", digest)
	}

	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	ev := user.Evidence{Observation: "在写申报书", Timestamp: time.Now(), Source: "pattern"}
	if err := model.UpdateDimension(user.DimensionCurrentGoals, "科研申报", ev); err != nil {
		t.Fatal(err)
	}

	t.Setenv(user.ProfileModeEnvVar, "on")
	first := app.bubaoProfileFactsDigest()
	if first == "" {
		t.Fatal("on mode did not fold the profile into the card digest")
	}

	// 办事偏好 —— 回流信号落的那一维。
	if err := model.UpdateDimension(user.DimensionWorkPatterns, "反复做的活交给定时任务", ev); err != nil {
		t.Fatal(err)
	}
	if second := app.bubaoProfileFactsDigest(); second == first {
		t.Fatalf("办事偏好变了，卡片的复用键却没变: %q", second)
	}
}

// 走真实的回流入口：用户接受一条建议 → 画像变了 → 卡片要重做。
func TestProfileFeedbackRemakesTheCard(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "on")

	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	ev := user.Evidence{Observation: "在写申报书", Timestamp: time.Now(), Source: "pattern"}
	if err := model.UpdateDimension(user.DimensionCurrentGoals, "科研申报", ev); err != nil {
		t.Fatal(err)
	}

	before := app.bubaoProfileFactsDigest()
	if before == "" {
		t.Fatal("the card digest is empty")
	}
	// 今天那张卡是按旧摘要做的。
	key := "profile-key"
	existing := &bubaoProfileBriefingFile{
		Key:        key,
		FactDigest: before,
		ModelCalls: 1,
		Briefing: BubaoProfileBriefing{
			Key:         key,
			Suggestions: []BubaoProfileSuggestion{{Title: "先把手上这些收尾"}},
		},
	}

	// 用户接受了一条建议 → 回流落到画像。
	if err := app.RecordProfileFeedback(ProfileFeedbackRequest{
		Signal: string(user.FeedbackSuggestionAccepted),
		Class:  bubaoProfileClassSchedule,
	}); err != nil {
		t.Fatalf("feedback: %v", err)
	}

	after := app.bubaoProfileFactsDigest()
	if after == before {
		t.Fatal("回流信号改了画像，卡片的复用键却没变 —— 回流到推荐这条链在最后一步断了")
	}
	// 而且那张卡要重做，不能复用。
	if decision := bubaoProfileDecideRefresh(existing, key, after); decision.Reuse {
		t.Fatal("画像变了，那张卡却还是被复用 —— 回流的效果当天看不到")
	}
}
