package desktopbot

import (
	"strings"
	"testing"
)

// A question about work that is already running asks for no new work. It
// is answered with the state of the running tasks and never becomes a task
// of its own.
//
// 2026-12-12: the decision model behind intake timed out on hub3 for every
// message (srv 8s + late 5s, both exhausted), so every status question fell
// back to "a task that was never understood" and opened a desktop run. The
// person's question about their running job turned into a second job.
func TestDetectStatusQuestionCoversDoneAndProgressQuestions(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"好了吗", StatusQuestionDone},
		{"好了吗？", StatusQuestionDone},
		{"做完了吗", StatusQuestionDone},
		{"完成了吗？", StatusQuestionDone},
		{"可以了吗", StatusQuestionDone},
		{"买好了吗", StatusQuestionDone},
		{"下单了吗", StatusQuestionDone},
		{"还在跑吗", StatusQuestionProgress},
		{"进度怎么样了", StatusQuestionProgress},
		{"到哪一步了", StatusQuestionProgress},
		{"任务状态", StatusQuestionProgress},
		{"is it done", StatusQuestionDone},
		{"status", StatusQuestionProgress},
	}
	for _, c := range cases {
		got, ok := DetectStatusQuestion(c.in)
		if !ok || got.Kind != c.want {
			t.Fatalf("DetectStatusQuestion(%q) = %+v ok=%v, want kind %q", c.in, got, ok, c.want)
		}
	}
}

// A message that carries work is work. The list is narrow on purpose: a
// question word inside an order must still start a task.
func TestDetectStatusQuestionKeepsWorkOutOfTheQuestion(t *testing.T) {
	for _, in := range []string{
		"",
		"：）",
		"顺便把进度条做了",
		"帮我查一下北京天气",
		"发个小红书",
		"继续",
		"确认",
		"用flutter开发手机native版本阿",
		"把任务做完再告诉我",
		"任务完成了就发给我",
		"跑完那个测试",
		"好的",
		"嗯",
	} {
		if got, ok := DetectStatusQuestion(in); ok {
			t.Fatalf("DetectStatusQuestion(%q) = %+v, want no status question", in, got)
		}
	}
}

// The fallback line is what the person reads when no status could be read.
// It may not read like a receipt for a task.
func TestStatusQuestionReplyOpensNoWork(t *testing.T) {
	line := StatusQuestionReply()
	if strings.TrimSpace(line) == "" {
		t.Fatal("StatusQuestionReply is empty")
	}
	if strings.Contains(line, "这就开始做") || strings.Contains(line, "收到") {
		t.Fatalf("StatusQuestionReply reads like a task receipt: %q", line)
	}
}
