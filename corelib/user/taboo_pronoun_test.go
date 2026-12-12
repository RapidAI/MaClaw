package user

// 雷区对象里的「我」是**受事**，不是被禁的那件事。
//
// 用户说「以后别再提醒我了」，采集端记下的对象是「提醒我」—— 折成关键词时
// 得剩下「提醒」：候选文案写的是「每日提醒」「提醒助手」，「提醒我」一个字
// 都匹配不上，用户明说的长期禁令一条候选都挡不住（§11.5：雷区是**硬过滤**，
// 不是排在后面）。
//
// 折词那把尺子原来漏了三处：
//
//  1. 末尾那个「我」没人剥 —— 而且剥「提」会把「提醒」切成「醒」；
//  2. 动作词后面那个「我」没人剥（「问我需求」→「我需求」）；
//  3. 末尾的客套话没人剥（「发邮件给我」→「邮件给我」）。
//
// 剥词也不能把词切成半截：宁可留着那个动作词，也不要一条永远匹配不上的
// 死关键词（§11.5）。

import "testing"

// 末尾那个「我」不是那件事的一部分。
func TestTheTrailingMeIsNotPartOfTheBannedThing(t *testing.T) {
	if got := TabooObjectKeyword("提醒我"); got != "提醒" {
		t.Fatalf("TabooObjectKeyword = %q, want %q", got, "提醒")
	}
}

// 动作词后面那个「我」是那个动作的**受事**（「问**我**需求」），不是被禁的那件事。
func TestTheMeAfterTheActionWordIsNotPartOfTheThing(t *testing.T) {
	if got := TabooObjectKeyword("问我需求"); got != "需求" {
		t.Fatalf("TabooObjectKeyword = %q, want %q", got, "需求")
	}
}

// 末尾的客套话（「给我」）也不是那件事的一部分。
func TestTheTrailingGiveMeIsNotPartOfTheThing(t *testing.T) {
	if got := TabooObjectKeyword("发邮件给我"); got != "邮件" {
		t.Fatalf("TabooObjectKeyword = %q, want %q", got, "邮件")
	}
}

// 带「的」的受事代词一起走：「问我的需求」→「需求」。
func TestThePossessiveMeIsNotPartOfTheThing(t *testing.T) {
	if got := TabooObjectKeyword("问我的需求"); got != "需求" {
		t.Fatalf("TabooObjectKeyword = %q, want %q", got, "需求")
	}
}

// 剥动作词不得把词切成半截：「提醒」剥掉「提」只剩「醒」。
func TestTheVerbStripNeverBreaksAWordIntoHalf(t *testing.T) {
	if got := TabooObjectKeyword("提醒"); got != "提醒" {
		t.Fatalf("TabooObjectKeyword = %q, want %q", got, "提醒")
	}
}

// 剥掉代词之后得剩下一个**完整的词**：不是半截（「自」），也不是被拆开的
// （「分析自我」→「分析自」）。
func TestTheStrippedMeLeavesAWholeWord(t *testing.T) {
	if got := TabooObjectContent("自我"); got != "自我" {
		t.Fatalf("TabooObjectContent = %q, want %q", got, "自我")
	}
}

// 「我」在「自我」这种词里时，它不是受事，是词的一部分。
func TestTheMeInsideAWordIsNotStripped(t *testing.T) {
	cases := map[string]string{
		"分析自我":   "分析自我",
		"分析我们自己": "分析我们自己",
	}
	for in, want := range cases {
		if got := TabooObjectKeyword(in); got != want {
			t.Fatalf("TabooObjectKeyword(%q) = %q, want %q", in, got, want)
		}
	}
}

// 内容判定拿到的必须是**没被切坏**的那个词 —— 采集端与消费端看同一个词
// （§19.65：同一维度只有一把尺子）。
func TestTheContentCheckAndTheFoldSeeTheSameWord(t *testing.T) {
	if got := TabooObjectContent("提醒我"); got != "提醒" {
		t.Fatalf("TabooObjectContent = %q, want %q", got, "提醒")
	}
}

// 「我们」也是说话人自己：剥掉它得剩下那件事，不能剩下「们」。
func TestTheWePronounIsNotPartOfTheThing(t *testing.T) {
	if got := TabooObjectKeyword("问我们需求"); got != "需求" {
		t.Fatalf("TabooObjectKeyword = %q, want %q", got, "需求")
	}
}

// 两句话说的是同一件事（「提醒我」与「提醒」），折出来的词必须一样
// （§19.65：同一条结论不能看它从哪条路进来）。
func TestTheSpeakerPronounDoesNotSplitTheConclusion(t *testing.T) {
	withMe, c1 := newNegationTestCollector(t)
	c1.Analyze("以后别再提醒我了")
	plain, c2 := newNegationTestCollector(t)
	c2.Analyze("以后别再提醒了")
	withValues := tabooValues(t, withMe)
	plainValues := tabooValues(t, plain)
	if len(withValues) == 0 || len(plainValues) == 0 {
		t.Fatalf("有一句没记成雷区：「以后别再提醒我了」=%v，「以后别再提醒了」=%v",
			withValues, plainValues)
	}
	keywords := map[string]bool{}
	for _, v := range withValues {
		keywords[TabooObjectKeyword(v)] = true
	}
	for _, v := range plainValues {
		keywords[TabooObjectKeyword(v)] = true
	}
	if len(keywords) != 1 {
		t.Fatalf("两句话折出了不同的词：%v", keywords)
	}
	if !keywords["提醒"] {
		t.Fatalf("折出来的词里没有「提醒」：%v", keywords)
	}
}
