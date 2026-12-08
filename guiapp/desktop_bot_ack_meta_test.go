package guiapp

import (
	"strings"
	"testing"
)

func TestDesktopBotAckLineRejectsBriefEcho(t *testing.T) {
	zh := DesktopBotAckRequest{Kind: "idle", Lang: "zh-Hans", Message: "暂停任务"}
	for _, raw := range []string{
		"They asked to stop but nothing is running. Say plainly nothing was running.",
		"The user asked to stop but nothing was running. Say plainly in Chinese.",
		`idle" - they asked to stop`,
		"Nothing to stop right now.",
	} {
		if got := desktopBotAckLine(raw, zh); got != "" {
			t.Fatalf("%q accepted as %q", raw, got)
		}
	}
	if got := desktopBotAckLine("好，我先停下来了。", zh); got != "好，我先停下来了。" {
		t.Fatalf("natural line rejected: %q", got)
	}
	notice := DesktopBotAckRequest{Kind: "notice", Lang: "zh-Hans", Instruction: "目标已暂停"}
	if got := desktopBotAckLine("目标先停着，想继续就发 /goal resume。", notice); got == "" {
		t.Fatal("literal command in a Chinese line rejected")
	}
	en := DesktopBotAckRequest{Kind: "stopped", Lang: "en"}
	if got := desktopBotAckLine("Stopped the Zhihu post.", en); got == "" {
		t.Fatal("english line rejected for english")
	}
}

func TestDesktopBotAckLineCollapsesAndSkipsRepeats(t *testing.T) {
	req := DesktopBotAckRequest{Kind: "queued", Lang: "zh-Hans", Message: "继续"}
	twice := "现在的活还在跑，我会在它结束后马上接这件事。现在的活还在跑，我会在它结束后马上接这件事。"
	if got := desktopBotAckLine(twice, req); got != "现在的活还在跑，我会在它结束后马上接这件事。" {
		t.Fatalf("collapse = %q", got)
	}
	req.Recent = []string{"你: 继续", "我: 知乎那篇还在发，登录后已经接着做了。"}
	if got := desktopBotAckLine("知乎那篇还在发，登录后已经接着做了。", req); got != "" {
		t.Fatalf("repeat of an earlier line accepted: %q", got)
	}
}

func TestDesktopBotAckUserCarriesStatusAndRecent(t *testing.T) {
	user := desktopBotAckUser(DesktopBotAckRequest{Kind: "continuing", Lang: "zh-Hans", Message: "继续",
		Status: &DesktopBotStatus{ActiveRun: "发知乎摘要", CurrentStep: "正在填正文", Takeover: "handed_back"},
		Recent: []string{"你: 继续"}})
	for _, want := range []string{"active_run: 发知乎摘要", "current_step: 正在填正文", "takeover: handed_back", "recent chat:", "你: 继续"} {
		if !strings.Contains(user, want) {
			t.Fatalf("prompt lacks %q:\n%s", want, user)
		}
	}
}


// The line from the screenshot of 2026-12-08: a bot whose reading had failed
// answered a question about its running job by talking about the pipeline.
// That is not a line for the person, so it is refused.
func TestDesktopBotAckLineRejectsMachineryTalk(t *testing.T) {
	req := DesktopBotAckRequest{Kind: "accept", Lang: "zh-Hans", Message: "可以了吗？", Fallback: true}
	for _, raw := range []string{
		"开始按你原话做，先把这条“可以了吗？”作为提示词跑一遍看看效果。",
		"先把这句当提示词跑一遍试试。",
		"我先按原话跑一遍看效果。",
		"我把你这句话作为测试跑一下。",
		"Let me run it once as a prompt to see what happens.",
	} {
		if got := desktopBotAckLine(raw, req); got != "" {
			t.Fatalf("%q accepted as %q", raw, got)
		}
	}
	// A plain sentence about the work is still welcome.
	if got := desktopBotAckLine("牛奶还在下单，我盯着页面，有结果就告诉你。", req); got == "" {
		t.Fatal("a natural line was rejected")
	}
}

// The prompt that produced the machinery line must not offer the model a
// copyable frame for it. The old rule was "say you are going with their
// exact words", and the model wrote that out literally. The new rule names
// the wording only to forbid it, so the check is that the old frame is gone
// and the prohibition is there.
func TestDesktopBotAckPromptDoesNotTeachMachineryTalk(t *testing.T) {
	lower := strings.ToLower(desktopBotAckSystem)
	if strings.Contains(lower, "their exact words") {
		t.Fatal("the brief still offers the exact-words frame the model copied")
	}
	for _, banned := range []string{"as a prompt", "as a test", "run it once", "see what happens"} {
		if !strings.Contains(lower, banned) {
			t.Fatalf("the brief no longer forbids %q", banned)
		}
	}
}

func TestDesktopBotAckMetaRejectsRawCauseForNotices(t *testing.T) {
	raw := "run interrupted: service restarted while the run was active"
	req := DesktopBotAckRequest{Kind: "interrupted", Lang: "en", Status: &DesktopBotStatus{StopReason: raw, LastTask: "Zhihu answer"}}
	if !desktopBotAckMeta(raw, req) {
		t.Fatalf("raw cause passed through as the notice")
	}
	if desktopBotAckMeta("The Zhihu answer got cut off when the desktop restarted. Want me to pick it up again?", req) {
		t.Fatalf("a rewritten notice was rejected")
	}
}

// The line from the screenshot quoted the person's own question back and
// then talked about it. A reply that quotes the question it was asked is a
// line about the question, not about the work.
func TestDesktopBotAckLineRejectsTheQuestionQuotedBack(t *testing.T) {
	req := DesktopBotAckRequest{Kind: "accept", Lang: "zh-Hans", Message: "可以了吗？"}
	for _, raw := range []string{
		"你问的“可以了吗？”我听到了，还在等物流那边回话。",
		"关于「可以了吗？」这件事，我现在能给你确切答案。",
		"先把这条“可以了吗？”弄清楚再说。",
	} {
		if got := desktopBotAckLine(raw, req); got != "" {
			t.Fatalf("%q accepted as %q", raw, got)
		}
	}
	// Quoting a word to confirm an order is a normal reply.
	if got := desktopBotAckLine("你确认的是「三个」对吧，我按三个下单。", req); got == "" {
		t.Fatal("a normal reply that quotes a word was rejected")
	}
}

// The machinery guard has to name the machinery, not the work. 「我先跑一遍
// 看看效果」 is about the work; refusing it would throw away a line the
// person can use.
func TestDesktopBotMachineryGuardStaysNarrow(t *testing.T) {
	for _, line := range []string{
		"我先跑一遍看看效果。",
		"我跑一遍试试。",
		"先跑一遍试试看行不行。",
		"我再试一次看看效果。",
	} {
		if desktopBotMachinery(line) {
			t.Fatalf("%q taken for machinery talk", line)
		}
	}
	req := DesktopBotAckRequest{Kind: "accept", Lang: "zh-Hans", Message: "可以了吗？"}
	if got := desktopBotAckLine("我先跑一遍看看效果。", req); got == "" {
		t.Fatal("a line about the work was rejected")
	}
}
