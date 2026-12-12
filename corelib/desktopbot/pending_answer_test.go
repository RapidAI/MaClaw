package desktopbot

import (
	"strings"
	"testing"
)

// A reply to an open question settles it. These are the messages that
// arrived on hub3 on 2026-12-12 while the bot was waiting for the answer
// to its Mac mini question.
func TestDetectPendingAnswerAcceptsRepliesToAnOpenQuestion(t *testing.T) {
	question := "Mac mini 现在够不到。你这台 Windows 不在它的网上，知识库里也没有它的地址。要在 mini 上训练，我需要一个能连上的入口。"
	cases := []struct {
		name string
		text string
	}{
		{"an option letter", "A"},
		{"an option letter with a space", " B "},
		{"an option letter in a sentence", "C，mini 和这台 Windows 在同一个局域网"},
		{"the facts the question asked for", "mini 的地址是 192.168.1.155，用户名 znsoft"},
		{"where the person put the facts", "已经存入知识库，你检索下"},
		{"a plain go-ahead", "确认"},
		{"a go-ahead with a particle", "好的"},
		{"a numbered option", "3"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := DetectPendingAnswer(tc.text, question)
			if !ok {
				t.Fatalf("DetectPendingAnswer(%q) = not an answer, want an answer", tc.text)
			}
			if got.Kind == "" {
				t.Fatalf("DetectPendingAnswer(%q) has no kind", tc.text)
			}
		})
	}
}

// The tables that claim a message says nothing keep their claim: a
// greeting, a status question and a refusal are never the answer to the
// open question.
func TestDetectPendingAnswerRejectsMessagesThatSayNothing(t *testing.T) {
	question := "要在 mini 上训练，我需要一个能连上的入口。"
	cases := []struct {
		name string
		text string
	}{
		{"a greeting", "你好"},
		{"a status question", "现在什么情况"},
		{"a refusal", "算了"},
		{"a refusal with a particle", "算了吧"},
		{"a stop", "先停"},
		{"an empty message", "   "},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, ok := DetectPendingAnswer(tc.text, question); ok {
				t.Fatalf("DetectPendingAnswer(%q) = an answer, want not an answer", tc.text)
			}
		})
	}
}

// A bare confirmation is an answer only when a question is open. With no
// question, 「确认」 names no work and stays a chat line.
func TestDetectPendingAnswerNeedsAQuestionForABareConfirmation(t *testing.T) {
	if _, ok := DetectPendingAnswer("确认", ""); ok {
		t.Fatal("a bare confirmation with no open question = an answer, want not an answer")
	}
	if _, ok := DetectPendingAnswer("确认", "要在 mini 上训练，我需要一个能连上的入口。"); !ok {
		t.Fatal("a bare confirmation with an open question = not an answer, want an answer")
	}
}

// A sentence that names its own target is a new job even while a question
// is open. The person can order something else while waiting.
func TestDetectPendingAnswerRejectsANewOrder(t *testing.T) {
	question := "要在 mini 上训练，我需要一个能连上的入口。"
	if _, ok := DetectPendingAnswer("帮我把桌面上那个文件删了", question); ok {
		t.Fatal("DetectPendingAnswer(new order) = an answer, want not an answer")
	}
}

// The answer line says the answer was received and the work goes on. It
// must not read like a receipt for a NEW task.
func TestPendingAnswerReplyIsNotATaskReceipt(t *testing.T) {
	line := PendingAnswerReply()
	if line == "" {
		t.Fatal("PendingAnswerReply() is empty")
	}
	for _, bad := range []string{"这就开始做", "已开始", "已受理", "已收录"} {
		if strings.Contains(line, bad) {
			t.Fatalf("PendingAnswerReply() = %q, which reads like a receipt for a new task", line)
		}
	}
}
