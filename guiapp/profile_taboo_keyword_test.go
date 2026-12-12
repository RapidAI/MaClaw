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
