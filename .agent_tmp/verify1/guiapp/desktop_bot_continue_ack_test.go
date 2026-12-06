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

// The line has to sound like the person who owns the bot, not like a
// receipt. These bans live in the brief itself, so they hold even when the
// shared style layer is off.
func TestDesktopBotAckBriefsDoNotSoundLikeAReceipt(t *testing.T) {
	base := desktopBotAckSystem
	for _, want := range []string{
		"Do not open with a receipt phrase",
		"do not promise a later report",
	} {
		if !strings.Contains(base, want) {
			t.Fatalf("the ack brief lacks %q:\n%s", want, base)
		}
	}
	accept := desktopBotAckSystemFor("accept")
	if !strings.Contains(accept, "the one concrete thing you are starting with") {
		t.Fatalf("the accept brief does not ask for the first concrete thing:\n%s", accept)
	}
	if strings.Contains(accept, "briefly how you will go about it") {
		t.Fatal("the accept brief still asks for a narrated plan")
	}
	if !strings.Contains(accept, "do not promise a report later") {
		t.Fatalf("the accept brief allows a promised report:\n%s", accept)
	}
	if !strings.Contains(desktopBotAckSystemFor("continuing"), "never promise a report later") {
		t.Fatalf("the continuing brief allows a promised report:\n%s", desktopBotAckSystemFor("continuing"))
	}
	// The locked contract still stands.
	for _, want := range []string{
		"working partner",
		"show you understood it",
		"do not claim any part is done",
		"do not add goals",
	} {
		if !strings.Contains(accept, want) {
			t.Fatalf("the accept brief lost %q:\n%s", want, accept)
		}
	}
}

// The line is written for the person, not about the message. A routing
// label or a filing phrase would put the ticket system back in the chat.
func TestDesktopBotAckDoesNotTalkAboutTheRouting(t *testing.T) {
	base := desktopBotAckSystem
	for _, want := range []string{
		"Do not talk about the routing either",
		"put their message's category on display",
		"已受理",
		"including picking it back up, is not a label",
	} {
		if !strings.Contains(base, want) {
			t.Fatalf("the ack brief lacks %q:\n%s", want, base)
		}
	}
	// The earlier wording banned "a continuation" as a category name, which
	// read as a ban on saying you are continuing.
	if strings.Contains(base, "no category names") {
		t.Fatal("the ack brief still reads as a ban on continuing")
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
