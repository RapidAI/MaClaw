package botmgmt

import (
	"strings"
	"testing"
)

// The reply on the wire carries one body, and it is the host's sentence.
// The model's prose stays on the run record: a client that renders `text`
// as the message body showed the person the model's own account of what
// happened ("本机桌面工具本轮被限制，无法再执行构建命令") while the host
// knew the real cause all along.
func TestReplyPersonFacingPrefersTheHostSentence(t *testing.T) {
	reply := Reply{
		Text:       "本机桌面工具本轮被限制，无法再执行构建命令",
		SendToUser: "这一步需要你接管电脑。",
	}
	got := reply.PersonFacing()
	if got.Text != "这一步需要你接管电脑。" {
		t.Fatalf("text = %q, want the host's sentence", got.Text)
	}
	if got.SendToUser != "这一步需要你接管电脑。" {
		t.Fatalf("send_to_user = %q", got.SendToUser)
	}
	// The record keeps the prose: only the body on the wire changed.
	if reply.Text == got.Text {
		t.Fatal("PersonFacing changed the reply it was given")
	}
}

// A reply with no sentence keeps its text: the run still said something,
// and the record must not lose it.
func TestReplyPersonFacingKeepsTextWithoutASentence(t *testing.T) {
	reply := Reply{Text: "无变化"}
	if got := reply.PersonFacing(); got.Text != "无变化" {
		t.Fatalf("text = %q, want it kept", got.Text)
	}
}

// The sentence the run called is what the reply carries, not the prose.
func TestDesktopSentenceReplyIsTheHostSentence(t *testing.T) {
	body := desktopCommandBody{
		Text:     "本机桌面工具本轮被限制，无法再执行构建命令",
		Metadata: map[string]string{"send_to_user": "这一步需要你接管电脑。"},
	}
	reply := desktopSentenceReply(body)
	if !strings.Contains(reply.Text, "这一步需要你接管电脑。") {
		t.Fatalf("text = %q, want the host's sentence", reply.Text)
	}
	if strings.Contains(reply.Text, "本机桌面工具") {
		t.Fatalf("the prose is on the wire: %q", reply.Text)
	}
}

// A bot with no computer answers the same way: the host's sentence, not
// the model's prose.
func TestNoneDesktopSettleIsTheHostSentence(t *testing.T) {
	body := desktopCommandBody{
		Text:     "本机桌面工具本轮被限制，无法再执行构建命令",
		Metadata: map[string]string{"send_to_user": "这一步需要你接管电脑。"},
	}
	reply, err := noneDesktopSettle(body)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(reply.Text, "这一步需要你接管电脑。") {
		t.Fatalf("text = %q, want the host's sentence", reply.Text)
	}
	if strings.Contains(reply.Text, "本机桌面工具") {
		t.Fatalf("the prose is on the wire: %q", reply.Text)
	}
}

// A run this Hub never admitted is answered the same way: the sentence the
// run spoke, not the prose it wrote.
func TestDesktopServerRunReplyIsTheHostSentence(t *testing.T) {
	view := desktopRunView{ID: "run_1", Status: "succeeded"}
	view.Message.Content = "本机桌面工具本轮被限制，无法再执行构建命令"
	view.Message.Metadata = map[string]string{"send_to_user": "这一步需要你接管电脑。"}
	reply := desktopServerRunReply(view)
	if reply.Text != "这一步需要你接管电脑。" {
		t.Fatalf("text = %q, want the host's sentence", reply.Text)
	}
	if strings.Contains(reply.Text, "本机桌面工具") {
		t.Fatalf("the prose is on the wire: %q", reply.Text)
	}
}
