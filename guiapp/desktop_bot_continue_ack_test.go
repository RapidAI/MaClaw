package guiapp

import (
	"strings"
	"testing"
)

// 继续 gets a line that names the job it is picking back up. The prompt is
// the only place that can ask for it, and the kind has to be a first reply
// so the line races the models instead of waiting for the ordered attempts.
func TestDesktopBotContinuingPromptNamesTheJob(t *testing.T) {
	system := desktopBotAckSystemFor("continuing")
	for _, want := range []string{
		"naming that job in a few words",
		"never a position in a list",
		"Never answer with a bare 好的/收到",
	} {
		if !strings.Contains(system, want) {
			t.Fatalf("the continuing prompt lacks %q:\n%s", want, system)
		}
	}
	if strings.Contains(system, "kind accept:") {
		t.Fatal("the continuing brief kept the accept line: the model would say the work is starting")
	}
	if !desktopBotFirstReplyKind("continuing") {
		t.Fatal("the continuing line is not a first reply: it waits for the ordered attempts")
	}
}

// The line is written from facts only: the job that is running and the
// recent chat. The person's bare 继续 is not a work card.
func TestDesktopBotContinuingUserPromptCarriesTheJob(t *testing.T) {
	user := desktopBotAckUser(DesktopBotAckRequest{
		Kind:        "continuing",
		Lang:        "zh-Hans",
		Message:     "继续",
		RunningTask: "整理黄仁勋的演讲稿，做成带照片的简历",
	})
	if !strings.Contains(user, "job already running: 整理黄仁勋的演讲稿，做成带照片的简历") {
		t.Fatalf("the prompt lacks the running job:\n%s", user)
	}
	if strings.Contains(user, "work card:") {
		t.Fatalf("the bare continue became a work card:\n%s", user)
	}
}
