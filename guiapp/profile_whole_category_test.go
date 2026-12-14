package guiapp

// 雷区说「整类不发」时，那一类一条都不发（§14.4 / §14.9）。
//
// 这一条以前跟类别打分**用的是两把尺子**：整类过滤比的是类别 Label
// （「经营分析」），类别打分比的是关键词表（「竞品分析」命中「竞品」）。
// 于是雷区写「竞品分析」时整类发不出去，而打分那一路还把这一类顶到
// 最前面 —— 用户说「别再给我搞竞品分析」，打开欢迎页还是一整页经营分析。

import "testing"

// 整类过滤跟类别打分同一把尺子：关键词表。
func TestProfileWholeCategoryExclusionUsesTheCategoryKeywords(t *testing.T) {
	// 雷区写「竞品分析」：命中「经营分析」那一类的关键词「竞品」→ 整类不发。
	excluded := bubaoProfileExcludedCategories([]string{"竞品分析"})
	if len(excluded) != 1 || excluded[0] != "business" {
		t.Fatalf("excluded = %v, want [business]", excluded)
	}
	// 雷区写类别名也照样整类不发。
	if got := bubaoProfileExcludedCategories([]string{"科研申报"}); len(got) != 1 || got[0] != "grant" {
		t.Fatalf("excluded = %v, want [grant]", got)
	}
	// 跟八类都不沾边的雷区不排除任何一类。
	if got := bubaoProfileExcludedCategories([]string{"PDF"}); len(got) != 0 {
		t.Fatalf("excluded = %v, want none", got)
	}
}
