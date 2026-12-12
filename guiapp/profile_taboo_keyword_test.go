package guiapp

// 雷区折成关键词：折出来的那个词得**真的能挡住**用户说的那件事。
//
// 用户明说「以后别再给我弄那种周报了」：
//
//   - 采集面记下的是「给我弄那种周报」（触发词之后的原话 —— §19.10 的口径：
//     画像里存的仍是用户自己的话）；
//   - 匹配面折关键词时剥掉客套话与动作词 → 「那种周报」—— **指示词还在**。
//
// 「那种周报」这种词在候选文案里**永远不会出现**（候选写的是「做一份周报」
// 「周报工具」），于是这条长期禁令**一条候选都挡不住**：用户说过「别再发
// 周报」，卡上照样推周报类的活（§11.5：雷区是硬过滤，不是排在后面）。
//
// 同一族的第二个坑在尾部：「禁止用 Python 写」记成「用 Python 写」，折出来
// 是「Python 写」—— 候选文案写的是「用 Python 重构登录模块」「Python 服务」，
// 「Python 写」同样一条都匹配不上。
//
// 指类指示词（「那种 / 这种 / 这类」）指的是**那一类**，剥掉它剩下的就是那件
// 东西本身；指件指示词（「这个 / 那个」）指的是**某一件**，剥掉它剩下的常常
// 是个泛称（「这个项目」→「项目」会把整张推荐表清空），所以那类不剥。

import "testing"

// 折出来的关键词要是**那件事本身**，不是绕着它的一圈修饰词。
func TestProfileTabooKeywordReachesTheBannedThing(t *testing.T) {
	cases := map[string]string{
		"给我弄那种周报": "周报",
		"那种周报":        "周报",
		"用 Python 写":    "Python",
		"改用 Python":     "Python",
		"给我搞竞品分析":   "竞品分析",
	}
	for in, want := range cases {
		if got := bubaoProfileTabooKeyword(in); got != want {
			t.Errorf("bubaoProfileTabooKeyword(%q) = %q, want %q", in, got, want)
		}
	}
}

// 雷区是硬过滤：用户明说过的那件事，一条候选都不该剩下。
func TestProfileTabooDropsTheCandidatesAboutTheBannedThing(t *testing.T) {
	cases := []struct {
		taboo     string
		candidate bubaoProfileCandidate
	}{
		{"给我弄那种周报", bubaoProfileCandidate{Title: "做一份周报", ProjectName: "周报工具"}},
		{"用 Python 写", bubaoProfileCandidate{Title: "用 Python 重构登录模块", ProjectName: "Python 服务"}},
	}
	for _, tc := range cases {
		kept := bubaoProfileDropTabooCandidates(
			[]bubaoProfileCandidate{tc.candidate},
			bubaoProfileTabooKeywords([]string{tc.taboo}),
		)
		if len(kept) != 0 {
			t.Errorf("雷区 %q 没挡住候选 %+v", tc.taboo, tc.candidate)
		}
	}
}

// 折词那把尺子**不能把词切坏**。
//
// 切坏的词在候选文案里**永远不会出现** → 用户明说的长期禁令一条候选都
// 挡不住（§11.5：雷区是硬过滤），连整类过滤都会失效（「说明书」是
// 「知识文档」那一类的关键词，关键词被切坏 → 那一类照发）。
//
// 动作词常常是某个词的头：「说」+「明书」（说明书）、「发」+「用户中心的
// 改动」、「提」+「交需求」—— 剥第二个动作词就会把它们切坏。
func TestProfileTabooKeywordKeepsTheWordItself(t *testing.T) {
	cases := map[string]string{
		"发说明书":       "说明书",
		"整理文档":       "文档",
		"提问题":         "问题",
		"发用户中心的改动":   "用户中心的改动",
		"报告撰写":       "报告撰写",
		"搞写作":         "写作",
	}
	for in, want := range cases {
		if got := bubaoProfileTabooKeyword(in); got != want {
			t.Errorf("bubaoProfileTabooKeyword(%q) = %q, want %q", in, got, want)
		}
	}
}

// 词没被切坏 → 那一类才真的整类不发（§14.4 的「整类不发」）。
//
// 「以后别再发说明书」→ 关键词「说明书」→ 「知识文档」那一类的关键词表里
// 正有「说明书」→ 那一类一条都不发；项目名带这个词的也照样挡下来。
func TestProfileTabooStillExcludesTheCategoryAfterFolding(t *testing.T) {
	keywords := bubaoProfileTabooKeywords([]string{"发说明书"})
	excluded := bubaoProfileExcludedCategories(keywords)
	found := false
	for _, id := range excluded {
		if id == "knowledge" {
			found = true
		}
	}
	if !found {
		t.Fatalf("知识文档那一类没被整类排除：excluded=%v keywords=%v", excluded, keywords)
	}
	project := BubaoProfileProject{Name: "产品说明书", Path: "d:/work/shuomingshu"}
	if !bubaoProfileTaskProjectBlocked(project, keywords) {
		t.Fatalf("带「说明书」的项目没被挡下来：%+v", project)
	}
}
