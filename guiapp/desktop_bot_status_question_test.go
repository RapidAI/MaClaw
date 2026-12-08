package guiapp

import (
	"strings"
	"testing"
)

// 2026-12-08: the person wrote 「可以了吗？」 about the milk-buy job Bot 6
// was running. The message was run as a new job, and the bot answered about
// the pipeline instead of about the job: 「开始按你原话做，先把这条"可以了吗？"
// 作为提示词跑一遍看看效果。」 The brief must say that a short
// done-question is a question about the running work, even when it names
// nothing at all.
func TestDesktopBotUnderstandPromptTreatsShortDoneQuestionAsStatus(t *testing.T) {
	for _, want := range []string{"可以了吗", "好了吗", "买好了吗", "下单了吗"} {
		if !strings.Contains(desktopBotUnderstandSystem, want) {
			t.Fatalf("the brief does not name %q as a status question", want)
		}
	}
	if !strings.Contains(desktopBotUnderstandSystem, "short question that only asks whether something is done is status") {
		t.Fatal("the brief does not say that a short done-question is status")
	}
}
