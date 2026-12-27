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

// A new order that OPENS the sentence is not swallowed by the open question.
// The request vocabulary is the one DetectWorkOrder reads, so a person can
// order something else while a question is open and that order still runs.
func TestDetectPendingAnswerKeepsANewOrderThatOpensTheSentence(t *testing.T) {
	question := "要在 mini 上训练，我需要一个能连上的入口。"
	cases := []struct {
		name string
		text string
	}{
		{"a request verb", "查一下知识库里的 Mac mini"},
		{"a request marker", "检索下 Mac mini 的地址"},
		{"an install order", "安装一下安卓环境"},
		{"a do-it order", "把桌面上那个文件删了"},
		{"a go-do-it order", "去查一下那台机器"},
		{"a retry-action order", "重试连接你自己的云桌面"},
		{"a reconnect order", "重连云桌面"},
		{"a full reconnect order", "重新连接一下云桌面"},
		{"an english reconnect order", "reconnect to your cloud desktop"},
		{"an english request", "search for the mac mini address"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, ok := DetectPendingAnswer(tc.text, question); ok {
				t.Fatalf("DetectPendingAnswer(%q) = an answer, want not an answer", tc.text)
			}
		})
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

// A new request that does not open the sentence must not be swallowed by the
// question that is open. The front-only rule read 「另外帮我查一下天气」 as
// the answer to the open question, and the request was lost (review
// 2026-12-13).
func TestDetectPendingAnswerKeepsANewRequestThatDoesNotOpenTheSentence(t *testing.T) {
	question := "要在 mini 上训练，我需要一个能连上的入口。"
	cases := []struct {
		name string
		text string
	}{
		{"a request introducer in the middle", "另外帮我查一下天气"},
		{"a request introducer after a clause", "还有一件事，帮我把文档翻译一下"},
		{"an additional request", "顺便把报告也做了"},
		{"an additional request with a by-the-way", "对了，顺便把那个 PDF 也发我"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, ok := DetectPendingAnswer(tc.text, question); ok {
				t.Fatalf("DetectPendingAnswer(%q) = an answer, want not an answer: a real request must not be swallowed", tc.text)
			}
		})
	}
}

// A request that opens with a word that says nothing about what is asked for
// is still a request: 「能不能帮我装一下」 asks for the same work as 「帮我装一下」,
// and 「现在查一下日志」 asks for the same work as 「查一下日志」.
//
// The front-only rule missed these, and the request was swallowed by the
// question that happened to be open.
func TestDetectPendingAnswerKeepsARequestBehindAnOpeningWord(t *testing.T) {
	question := "要在 mini 上训练，我需要一个能连上的入口。"
	cases := []struct {
		name string
		text string
	}{
		{"a modal in front", "能不能帮我装一下"},
		{"a modal in front of an english ask", "could you install the sdk"},
		{"now in front", "现在查一下日志"},
		{"right away in front", "马上跑一下测试"},
		{"first in front", "先把安卓环境装好"},
		{"an english pronoun in front", "i need the sdk"},
		{"an english request word in front", "can you install the sdk"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, ok := DetectPendingAnswer(tc.text, question); ok {
				t.Fatalf("DetectPendingAnswer(%q) = an answer, want not an answer: a real request must not be swallowed", tc.text)
			}
		})
	}
}

// A sentence that reports where the facts are is still the answer, even when
// it carries a word the work-order table reads as a request.
func TestDetectPendingAnswerKeepsAPointerToTheFacts(t *testing.T) {
	question := "要在 mini 上训练，我需要一个能连上的入口。"
	cases := []string{
		"已经存入知识库，你检索下",
		"知识库中有呀，你检索下",
		"另外地址发给你了",
		"顺便，密码是sunion123",
		"还有那个地址是192.168.1.155",
	}
	for _, text := range cases {
		if _, ok := DetectPendingAnswer(text, question); !ok {
			t.Fatalf("DetectPendingAnswer(%q) = not an answer, want an answer", text)
		}
	}
}
