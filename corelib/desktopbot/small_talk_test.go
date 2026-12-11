package desktopbot

import (
	"strings"
	"testing"
)

// A greeting, a thank-you and a question about the bot are the messages
// that must never become a task.
func TestDetectSmallTalkCoversGreetingsAndThanks(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"你好：）", SmallTalkGreeting},
		{"你好", SmallTalkGreeting},
		{"你好呀", SmallTalkGreeting},
		{"您好", SmallTalkGreeting},
		{"hi", SmallTalkGreeting},
		{"在吗", SmallTalkGreeting},
		{"谢谢", SmallTalkThanks},
		{"谢谢你", SmallTalkThanks},
		{"你是谁", SmallTalkIdentity},
		{"你不好", SmallTalkMood},
		{"你好吗", SmallTalkMood},
		{"：）", SmallTalkReaction},
	}
	for _, c := range cases {
		got, ok := DetectSmallTalk(c.in)
		if !ok || got.Category != c.want {
			t.Fatalf("DetectSmallTalk(%q) = %+v ok=%v, want category %q", c.in, got, ok, c.want)
		}
	}
}

// A message that carries work is work, however it opens. The list is
// narrow on purpose: a greeting with a request in it must still start a
// task.
func TestDetectSmallTalkKeepsWorkOutOfTheGreeting(t *testing.T) {
	for _, in := range []string{
		"",
		"你好，顺便查一下北京天气",
		"任务完成了吗",
		"继续",
		"发个小红书",
		"好的",
		"嗯",
		"帮我把这份报告发给张总",
		"打开报表",
	} {
		if got, ok := DetectSmallTalk(in); ok {
			t.Fatalf("DetectSmallTalk(%q) = %+v, want no small talk", in, got)
		}
	}
}

// The fallback line is what the person reads when no model wrote one. It
// may not read like a receipt for a task.
func TestSmallTalkReplyOpensNoWork(t *testing.T) {
	for _, category := range []string{
		SmallTalkGreeting, SmallTalkThanks, SmallTalkIdentity,
		SmallTalkMood, SmallTalkReaction, "",
	} {
		line := SmallTalkReply(category)
		if strings.TrimSpace(line) == "" {
			t.Fatalf("SmallTalkReply(%q) is empty", category)
		}
		if strings.Contains(line, "这就开始做") || strings.Contains(line, "收到") {
			t.Fatalf("SmallTalkReply(%q) reads like a task receipt: %q", category, line)
		}
	}
}
