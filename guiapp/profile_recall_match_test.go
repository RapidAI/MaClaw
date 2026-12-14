package guiapp

// 画像取值 → 项目名/标签 的匹配：汉字不能被当成「词内字符」。
//
// §19.68：采集端 `corelib/user/evidence.go` 的 `isWordBoundaryChar` 只认
// ASCII 字母/数字/下划线（汉字算**边界**），消费端 `bubaoProfileWordRune`
// 却用 `unicode.IsLetter` —— 汉字也是 letter。于是**紧挨汉字的拉丁取值
// 永远匹配不上**：
//
//   - 画像写着「VS Code」、项目叫「用VS Code重构登录模块」→ 匹配失败：人层
//     拿画像里的工具偏好去找项目，一个都找不到；
//   - 雷区写着「Java」、候选文案写着「用Java重构登录模块」→ 硬过滤**漏放**
//     —— 用户说过「不要再碰 Java」，卡上照样推 Java 的活（§11.5）。
//
// 这条匹配函数以前**一条用例都没有**（全仓 grep 没有命中）—— 它一直没被
// 发现就是这么来的。

import "testing"

func TestProfileValueMatchesLatinTextNextToChinese(t *testing.T) {
	cases := []struct {
		text  string
		value string
		want  bool
		why   string
	}{
		{"用VS Code重构登录模块", "VS Code", true, "取值带空格也要能命中"},
		{"用Go语言重构登录模块", "Go", true, "汉字紧挨着取值，取值要能命中"},
		{"用PyTorch训练推荐模型", "PyTorch", true, "同上"},
		{"用Java把登录那块收拾一下", "Java", true, "同上"},
		{"改用Java吧", "Java", true, "取值夹在中文中间也要能命中"},
		{"用C语言写了个小工具", "C", true, "单字母取值也要能命中"},
		{"VS Code", "VS Code", true, "取值本身就是边界"},
		{"Google Drive 同步", "Go", false, "Go 不该命中 Google"},
		{"用Golang写的服务", "Go", false, "Go 不该命中 Golang"},
	}
	for _, c := range cases {
		if got := bubaoProfileTextHasValue(c.text, c.value); got != c.want {
			t.Errorf("bubaoProfileTextHasValue(%q, %q) = %v, want %v（%s）", c.text, c.value, got, c.want, c.why)
		}
	}
}

// 人层拿画像里的工具偏好去找项目：项目名是中文时也要找得到。
func TestProfileToolValueFindsTheProjectNamedInChinese(t *testing.T) {
	profile := BubaoUserProfile{
		ProjectCount: 2,
		Projects: []BubaoProfileProject{
			{Name: "用VS Code重构登录模块", Path: "D:/p/a"},
			{Name: "Google Drive 同步", Path: "D:/p/b"},
		},
	}
	matched := bubaoProfileProjectsMatching(profile, "VS Code")
	if len(matched) != 1 || matched[0].Path != "D:/p/a" {
		t.Fatalf("画像里的工具偏好没找到那个项目：%+v", matched)
	}
}

// 雷区是硬过滤：候选文案里紧挨汉字的拉丁取值也要被拦下。
func TestProfileTabooDropsALatinValueNextToChinese(t *testing.T) {
	candidates := []bubaoProfileCandidate{
		{
			Key:         "profile:D:/p/a",
			Class:       "profile",
			Source:      "profile",
			ProjectPath: "D:/p/a",
			ProjectName: "用Java重构登录模块",
			Title:       "重构登录模块",
			Why:         "用Java把登录那块收拾一下",
			Prompt:      "用Java重构登录模块",
		},
		{
			Key:         "profile:D:/p/b",
			Class:       "profile",
			Source:      "profile",
			ProjectPath: "D:/p/b",
			ProjectName: "周报整理",
			Title:       "整理周报",
			Why:         "把上周的进度收一收",
			Prompt:      "整理周报",
		},
	}
	kept := bubaoProfileDropTabooCandidates(candidates, []string{"Java"})
	if len(kept) != 1 || kept[0].ProjectPath != "D:/p/b" {
		t.Fatalf("雷区没拦住中文语境里的 Java 候选：%+v", kept)
	}
}

func TestProfileValueMatchesMixedChineseLatinWordBoundaryAndSymbols(t *testing.T) {
	cases := []struct {
		text  string
		value string
		want  bool
		why   string
	}{
		{"Django 后端服务", "Go 后端", false, "中英混排取值左侧仍是拉丁词边界，Go 后端不该命中 Django 后端"},
		{"用Go 后端写服务", "Go 后端", true, "中文紧挨拉丁词边界应命中"},
		{"用 Google 写文档", "用 Go", false, "中英混排取值右侧仍是拉丁词边界，用 Go 不该命中 用 Google"},
		{"用 Go 写后端", "用 Go", true, "右侧为空格边界应命中"},
		{"C++20 引擎重构", "C++", true, "符号结尾的 C++ 应能命中 C++20"},
		{"重构登录 C#", "C#", true, "符号结尾的 C# 应正常命中"},
	}
	for _, c := range cases {
		if got := bubaoProfileTextHasValue(c.text, c.value); got != c.want {
			t.Errorf("bubaoProfileTextHasValue(%q, %q) = %v, want %v（%s）", c.text, c.value, got, c.want, c.why)
		}
	}
}
