package guiapp

// 阶段三 · 回流的接线验收（§10.4）：接受 / 跳过要真的落到画像里。

import (
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// profileEvidenceMentions 说证据里有没有提到某个信号。
func profileEvidenceMentions(evidence []user.Evidence, needle string) bool {
	for _, item := range evidence {
		if strings.Contains(item.Observation, needle) {
			return true
		}
	}
	return false
}

func TestProfileSuggestionClassBecomesWorkPattern(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "on")

	if err := app.RecordProfileFeedback(ProfileFeedbackRequest{
		Signal: string(user.FeedbackSuggestionAccepted),
		Class:  bubaoProfileClassSchedule,
	}); err != nil {
		t.Fatal(err)
	}

	model := app.userModelForOwner(desktopUserID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	profile := model.GetProfile()
	// 内部类别键不许进画像 —— 落进去的是一句办事方式。
	if got := profile.WorkPatterns.DisplayValue(); got != "反复做的活交给定时任务" {
		t.Fatalf("work patterns = %q", got)
	}
	if len(profile.WorkPatterns.Evidence) != 1 {
		t.Fatalf("evidence = %d, want 1", len(profile.WorkPatterns.Evidence))
	}
	if profile.Taboos.DisplayValue() != "" {
		t.Fatalf("an accepted suggestion became a taboo: %q", profile.Taboos.DisplayValue())
	}
}

func TestProfileSkippedSuggestionIsOnlyEvidence(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "on")

	model := app.userModelForOwner(desktopUserID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	if err := model.UpdateDimension(user.DimensionWorkPatterns, "先跑通", user.Evidence{
		Observation: "inferred",
		Timestamp:   time.Now(),
		Source:      "pattern",
	}); err != nil {
		t.Fatal(err)
	}
	before := model.GetProfile().WorkPatterns.Confidence

	if err := app.RecordProfileFeedback(ProfileFeedbackRequest{
		Signal: string(user.FeedbackSuggestionSkipped),
		Class:  bubaoProfileClassFinish,
	}); err != nil {
		t.Fatal(err)
	}

	profile := model.GetProfile()
	// 一条跳过不是结论：不改值、不定雷区（D15）。
	if got := profile.WorkPatterns.DisplayValue(); got != "先跑通" {
		t.Fatalf("a skip changed the value: %q", got)
	}
	if profile.Taboos.DisplayValue() != "" {
		t.Fatalf("a skip became a taboo: %q", profile.Taboos.DisplayValue())
	}
	if profile.WorkPatterns.Confidence <= before {
		t.Fatalf("confidence = %f, want > %f", profile.WorkPatterns.Confidence, before)
	}
	if !profileEvidenceMentions(profile.WorkPatterns.Evidence, "suggestion_skipped") {
		t.Fatalf("the skip left no evidence: %+v", profile.WorkPatterns.Evidence)
	}
}

func TestProfileSuggestionFeedbackOffModeIsIgnored(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "off")

	if err := app.RecordProfileFeedback(ProfileFeedbackRequest{
		Signal: string(user.FeedbackSuggestionAccepted),
		Class:  bubaoProfileClassSchedule,
	}); err != nil {
		t.Fatal(err)
	}

	model := app.userModelForOwner(desktopUserID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	profile := model.GetProfile()
	if got := profile.WorkPatterns.DisplayValue(); got != "" {
		t.Fatalf("off mode collected a preference: %q", got)
	}
}

func TestProfileFeedbackClassWithoutValueIsRejected(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "on")

	// 类别认不出来又没有取值：没有可写的东西，不许瞎猜一条。
	if err := app.RecordProfileFeedback(ProfileFeedbackRequest{
		Signal: string(user.FeedbackSuggestionAccepted),
		Class:  "not-a-class",
	}); err == nil {
		t.Fatal("an unknown suggestion class was accepted")
	}
}
