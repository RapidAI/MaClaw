package desktopbot

import "testing"

// The chat-path canonicals resolve the same line in all three wordings, by
// the operator's tag first and the message script when no tag is offered.
// The empty tag plus Chinese content keeps today's Simplified wording
// verbatim — the contract the existing intake tests pin.
func TestChatReplyCanonicalsFollowTheLanguage(t *testing.T) {
	const zhText = "继续开工"
	cases := []struct {
		name string
		got  string
		want string
	}{
		{"undecided-chat en", UndecidedChatReplyForLang("en", zhText), undecidedChatReplyEn},
		{"undecided-chat hant", UndecidedChatReplyForLang("zh-Hant", zhText), undecidedChatReplyHant},
		{"undecided-chat empty", UndecidedChatReplyForLang("", zhText), undecidedChatReplyHans},
		{"undecided-order en", UndecidedOrderReplyForLang("en", zhText), undecidedOrderReplyEn},
		{"undecided-order hant", UndecidedOrderReplyForLang("zh-Hant", zhText), undecidedOrderReplyHant},
		{"undecided-order empty", UndecidedOrderReplyForLang("", zhText), undecidedOrderReplyHans},
		{"ask en", AskFallbackReplyForLang("en", zhText), askFallbackReplyEn},
		{"ask hant", AskFallbackReplyForLang("zh-Hant", zhText), askFallbackReplyHant},
		{"ask empty", AskFallbackReplyForLang("", zhText), askFallbackReplyHans},
		{"nothing-running en", NothingRunningReplyForLang("en", zhText), nothingRunningReplyEn},
		{"nothing-running hant", NothingRunningReplyForLang("zh-Hant", zhText), nothingRunningReplyHant},
		{"nothing-running empty", NothingRunningReplyForLang("", zhText), nothingRunningReplyHans},
		{"small-talk en", SmallTalkReplyForLang("en", zhText, ""), smallTalkReplyTableEn[""]},
		{"small-talk hant", SmallTalkReplyForLang("zh-Hant", zhText, SmallTalkGreeting), smallTalkReplyTableHant[SmallTalkGreeting]},
		{"small-talk empty", SmallTalkReplyForLang("", zhText, SmallTalkThanks), smallTalkReplyTableHans[SmallTalkThanks]},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Fatalf("%s = %q, want %q", c.name, c.got, c.want)
		}
	}
}

// The plain functions stay the zh-Hans canonicals: every pre-localization
// caller (detector paths, hub branches without a tag yet) keeps its line.
func TestPlainChatReplyCanonicalsKeepTheChineseWording(t *testing.T) {
	if UndecidedChatReply() != undecidedChatReplyHans ||
		UndecidedOrderReply() != undecidedOrderReplyHans ||
		AskFallbackReply() != askFallbackReplyHans ||
		NothingRunningReply() != nothingRunningReplyHans {
		t.Fatal("plain canonical drifted from the Hans wording")
	}
	if SmallTalkReply(SmallTalkGreeting) != smallTalkReplyTableHans[SmallTalkGreeting] {
		t.Fatal("plain small-talk greeting drifted from the Hans wording")
	}
}
