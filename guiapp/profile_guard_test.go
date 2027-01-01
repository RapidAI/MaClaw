package guiapp

// 人层画像对**守门层**的影响（§9.6 / §10.5 / §11.5）。
//
// 雷区是硬过滤：画像说了不要再碰 Y，Y 就不能出现在推荐里 —— 哪怕候选池
// 空了、哪怕排序器没跑成。那道过滤原来只在**召回阶段**，而召回的结果只管
// 召回阶段：池子被清空时走旧事实表、排序没跑成时走旧守门，两条路上都没有
// 它 —— 用户说过「别再碰 Y」，卡上照样建议 Y。

import (
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// 雷区命中：守门层就该把这条建议丢掉。
//
// 两条路都要丢：排序没跑成（order 为空 → 旧守门）与排序跑成了（按 order
// 取第一条）。用例挑的是**赢的那一类**里的项目 —— 不挑的话旧守门会因为
// 「类别不对」把它丢掉，钉子就证明不了是雷区拦的。
func TestProfileTabooDropsTheSuggestionAtTheGate(t *testing.T) {
	profile := bubaoProfileBuild(testProfileProjects(), "")
	if got := bubaoProfileClassOf(profile); got != bubaoProfileClassSchedule {
		t.Fatalf("class = %q, want schedule", got)
	}
	guards := bubaoProfileHumanGuards{Taboos: []string{"天气看板"}}
	raw := `{
		"greeting": "你手上有 3 个项目。",
		"suggestions": [
			{"title": "把「天气看板」排成定时任务", "why": "go 这类活你反复在做", "prompt": "在「天气看板」里把重复的部分排成定时任务。", "project_path": "D:/work/weather", "class": "schedule"}
		]
	}`

	// 排序没跑成：order 为空，走旧守门。
	_, suggestions := parseBubaoProfileAnswerWithOrder(raw, profile, nil, guards)
	if len(suggestions) != 0 {
		t.Fatalf("雷区里的建议还在卡上（排序没跑成那条路）: %+v", suggestions)
	}

	// 没有雷区时它照旧留下 —— 钉子得证明是雷区拦的，不是别的东西。
	_, kept := parseBubaoProfileAnswerWithOrder(raw, profile, nil, bubaoProfileHumanGuards{})
	if len(kept) != 1 {
		t.Fatalf("没有雷区时建议被丢了: %+v", kept)
	}

	// 排序跑成了：按 order 取第一条，同样要丢。
	key := bubaoProfileCandidateKey(bubaoProfileClassSchedule, BubaoProfileProject{Name: "天气看板", Path: "D:/work/weather"})
	_, ranked := parseBubaoProfileAnswerWithOrder(raw, profile, []string{key}, guards)
	if len(ranked) != 0 {
		t.Fatalf("雷区里的建议还在卡上（排序跑成了那条路）: %+v", ranked)
	}
}

// 规则兜底那条路也要拦：模型没答上来时退回规则建议，而规则建议挑的正是
// 「赢的那一类里最近还在动的那个项目」—— 那正是用户说过「别再碰」的那个。
func TestProfileTabooDropsTheRulesFallback(t *testing.T) {
	profile := bubaoProfileBuild(testProfileProjects(), "")
	rules := bubaoProfileSuggestionsFromRules(profile)
	if len(rules) == 0 {
		t.Fatalf("rules = %+v, want at least one", rules)
	}
	kept := bubaoProfileDropTabooSuggestions(rules, profile, []string{"天气看板"})
	for _, s := range kept {
		if s.ProjectName == "天气看板" {
			t.Fatalf("规则兜底还在建议雷区里的项目: %+v", kept)
		}
	}
	if len(bubaoProfileDropTabooSuggestions(rules, profile, nil)) != len(rules) {
		t.Fatal("没有雷区时规则兜底被改动了")
	}
}

// shadow / off 下画像**不影响推荐**（§18.1）：守卫必须是空的 —— 那时今天
// 的建议一条都不许变。
func TestProfileGuardsStayEmptyInShadowMode(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "shadow")

	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	ev := user.Evidence{Observation: "别再搞竞品分析", Timestamp: time.Now(), Source: "pattern"}
	if err := model.UpdateDimension(user.DimensionTaboos, "竞品分析", ev); err != nil {
		t.Fatal(err)
	}
	if err := model.UpdateDimension(user.DimensionCommunicationStyle, "简短", ev); err != nil {
		t.Fatal(err)
	}

	guards := app.bubaoProfileHumanGuards()
	if len(guards.Taboos) != 0 {
		t.Fatalf("shadow 下雷区不该拦建议: %v", guards.Taboos)
	}
	if guards.BriefWhy {
		t.Fatal("shadow 下 Why 不该被剪短")
	}
}

// 人层「沟通方式 = 简短」时，M8 建议的 Why 行变短（§9.6）。
//
// 剪短**不许剪掉依据**：剪完要重新过一次接地检查，剪没了就保持原样。
func TestProfileBriefCommunicationShortensTheWhy(t *testing.T) {
	profile := bubaoProfileBuild(testProfileProjects(), "")
	long := "「天气看板」是最近还在动的那一个，这个季度还要把它的口径统一一遍，还要把指标看板补齐，还要把下个季度的计划写出来，还要把上线流程也理一遍"
	raw := `{
		"greeting": "你手上有 3 个项目。",
		"suggestions": [
			{"title": "把「天气看板」排成定时任务", "why": "` + long + `", "prompt": "在「天气看板」里把重复的部分排成定时任务。", "project_path": "D:/work/weather", "class": "schedule"}
		]
	}`

	_, plain := parseBubaoProfileAnswerWithOrder(raw, profile, nil, bubaoProfileHumanGuards{})
	if len(plain) != 1 {
		t.Fatalf("suggestions = %+v, want one", plain)
	}
	if plain[0].Why != long {
		t.Fatalf("Why 被改动了: %q", plain[0].Why)
	}

	_, brief := parseBubaoProfileAnswerWithOrder(raw, profile, nil, bubaoProfileHumanGuards{BriefWhy: true})
	if len(brief) != 1 {
		t.Fatalf("suggestions = %+v, want one", brief)
	}
	if len([]rune(brief[0].Why)) >= len([]rune(long)) {
		t.Fatalf("沟通方式=简短，但 Why 没有变短: %q", brief[0].Why)
	}
	if len([]rune(brief[0].Why)) > bubaoProfileBriefWhyMaxRunes {
		t.Fatalf("Why = %d 字，超过 %d: %q", len([]rune(brief[0].Why)), bubaoProfileBriefWhyMaxRunes, brief[0].Why)
	}
	// 剪短不许剪掉依据。
	project, ok := bubaoProfileProjectFor(brief[0], profile)
	if !ok {
		t.Fatal("剪短之后项目认不出来了")
	}
	if !bubaoProfileWhyGrounded(brief[0].Why, project, profile) {
		t.Fatalf("剪短之后 Why 没有依据了: %q", brief[0].Why)
	}
}

// 排序提示词里的示例 id 必须与真实候选同形。
//
// 原来的示例给的是**项目名**（"schedule|报表工具"），真实候选的 id 是
// 「类别|小写路径」（`bubaoProfileProjectKey`）—— 模型照着示例写，解析器
// 认不出来 → 整份排序作废 → 排序这一层从来没跑成。
func TestProfileRerankPromptShowsRealCandidateIds(t *testing.T) {
	prompt := bubaoProfileRerankSystemPrompt()
	key := bubaoProfileCandidateKey(bubaoProfileClassFinish, BubaoProfileProject{Name: "site", Path: "D:/work/site"})
	if !strings.Contains(prompt, key) {
		t.Fatalf("排序提示词里的示例不是真实候选 id（%q）:\n%s", key, prompt)
	}
	if strings.Contains(prompt, "报表工具") {
		t.Fatalf("排序提示词里的示例还在用项目名:\n%s", prompt)
	}
}
