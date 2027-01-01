package guiapp

// 人层「协作节奏」接到排期句的钟点上（§9.3 路径二最后一行）。
//
// 排期句写死「每天早上 8:30」的时候，钟点跟用户什么时候在屏幕前没关系 ——
// 排期这件事最忌讳排在人不在的钟点上。
//
// 这一层**只改措辞**：推荐哪一类活、哪个项目、标题与依据一个字都不变；
// 协作节奏单独一条也不足以启用画像驱动那一层（D30 的门槛是「有内容才
// 启用」，内容指的是能指路的那些维度）。

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// 钟点跟着协作节奏走；认不出档位时照旧用默认那一档，一个字都不改。
func TestProfileRhythmMovesTheScheduleClock(t *testing.T) {
	hour, minute := bubaoProfileScheduleClock()
	cases := []struct {
		name   string
		rhythm []string
		prefix string
		shift  int
	}{
		{name: "没有节奏", rhythm: nil, prefix: "每天早上", shift: 0},
		{name: "认不出的取值", rhythm: []string{"回慢点没关系"}, prefix: "每天早上", shift: 0},
		{name: "上午", rhythm: []string{"上午"}, prefix: "每天早上", shift: 0},
		{name: "下午", rhythm: []string{"下午"}, prefix: "每天下午", shift: 6},
		{name: "晚上", rhythm: []string{"晚上"}, prefix: "每天晚上", shift: 12},
		{name: "周末", rhythm: []string{"周末"}, prefix: "每个周末", shift: 2},
		{name: "下班后", rhythm: []string{"下班后"}, prefix: "每天晚上", shift: 12},
		{name: "一整句", rhythm: []string{"习惯晚上写东西"}, prefix: "每天晚上", shift: 12},
	}
	for _, tc := range cases {
		want := fmt.Sprintf("%s %d:%02d，把我交待过的活汇总一次。", tc.prefix, (hour+tc.shift)%24, minute)
		if got := bubaoProfileScheduleSentence(tc.rhythm, ""); got != want {
			t.Fatalf("%s：排期句 = %q，want %q", tc.name, got, want)
		}
	}
}

// 认档取**最具体**的那一档：周末比晚上具体，晚上比下午具体。
//
// 取错档的后果是排在他不在的钟点上 —— 「上午别找我」排在早上是对的，
// 「习惯晚上写东西」排在晚上也是对的；两样都有时不能让「上午」把「晚上」
// 盖掉。
func TestProfileRhythmSlotPicksTheMostSpecific(t *testing.T) {
	hour, minute := bubaoProfileScheduleClock()
	cases := []struct {
		name   string
		rhythm []string
		shift  int
	}{
		{name: "晚上压过上午", rhythm: []string{"习惯晚上写东西", "上午别找我"}, shift: 12},
		{name: "上午压过下午", rhythm: []string{"下午找我", "上午别找我"}, shift: 6},
		{name: "周末压过晚上", rhythm: []string{"晚上", "周末"}, shift: 2},
		{name: "一句里的周末压过上午", rhythm: []string{"周末上午"}, shift: 2},
	}
	for _, tc := range cases {
		want := fmt.Sprintf("%d:%02d", (hour+tc.shift)%24, minute)
		got := bubaoProfileScheduleSentence(tc.rhythm, "")
		if !strings.Contains(got, want+"，") {
			t.Fatalf("%s：排期句 = %q，里面没有 %q", tc.name, got, want)
		}
	}
}

// 协作节奏只改措辞：推荐哪一类活、哪个项目、标题与依据一个字都不变。
func TestProfileRhythmOnlyChangesTheWording(t *testing.T) {
	profile := bubaoProfileBuild(testProfileProjects(), "")
	plain := bubaoProfileSuggestionsFromRulesWith(profile, bubaoProfileHumanTone{}, "")
	night := bubaoProfileSuggestionsFromRulesWith(profile, bubaoProfileHumanTone{Rhythm: []string{"晚上"}}, "")
	if len(plain) == 0 || len(plain) != len(night) {
		t.Fatalf("规则兜底条数应一致：plain=%d night=%d", len(plain), len(night))
	}
	if plain[0].Class != night[0].Class ||
		plain[0].ProjectPath != night[0].ProjectPath ||
		plain[0].ProjectName != night[0].ProjectName ||
		plain[0].Title != night[0].Title ||
		plain[0].Why != night[0].Why {
		t.Fatalf("协作节奏改了推荐本身：plain=%+v night=%+v", plain[0], night[0])
	}
	if plain[0].Prompt == night[0].Prompt {
		t.Fatalf("排期句该跟着协作节奏改：%q", plain[0].Prompt)
	}
	if !strings.Contains(night[0].Prompt, "每天晚上") {
		t.Fatalf("排期句没有落进晚上那一档：%q", night[0].Prompt)
	}
}

// 协作节奏**不放松任何一道守门**：改完的句子仍不是空壳、仍不漏机器词。
func TestProfileRhythmKeepsTheGuards(t *testing.T) {
	profile := bubaoProfileBuild(testProfileProjects(), "")
	night := bubaoProfileSuggestionsFromRulesWith(profile, bubaoProfileHumanTone{Rhythm: []string{"晚上"}}, "")
	if len(night) == 0 {
		t.Fatalf("规则兜底没有出建议：%+v", night)
	}
	blob := night[0].Title + " " + night[0].Why + " " + night[0].Prompt
	if bubaoProfileSuggestionStock(blob) {
		t.Fatalf("改完的句子是空壳：%q", blob)
	}
	if bubaoProfileLeaksInternals(blob) {
		t.Fatalf("改完的句子漏了机器词：%q", blob)
	}
}

// 协作节奏单独一条**不足以启用画像驱动那一层**（D30 的门槛）。
func TestProfileRhythmAloneDoesNotEnableTheProfileLayer(t *testing.T) {
	facts := bubaoProfileHumanFacts{Rhythm: []string{"晚上"}}
	if !facts.empty() {
		t.Fatal("只有协作节奏时不该算画像有内容")
	}
	if candidates := bubaoProfileProfileCandidates(bubaoProfileBuild(testProfileProjects(), ""), facts, ""); len(candidates) != 0 {
		t.Fatalf("只有协作节奏时不该出人层候选：%+v", candidates)
	}
}

// 欢迎页那张卡走的是同一套措辞（§9.3 路径二：不许只改一处）。
func TestProfileRhythmReachesTheWelcomeCard(t *testing.T) {
	profile := bubaoProfileBuild(testProfileProjects(), "")
	plain := bubaoProfileTaskCardsForProjects(profile, profile.Projects, "自动化流程", nil, bubaoProfileHumanTone{}, "")
	// 先确认这条用例本身成立：欢迎页确实有排期那一类的卡片。
	scheduled := 0
	for _, card := range plain {
		if strings.Contains(card.Prompt, bubaoProfileScheduleSentence(nil, "")) {
			scheduled++
		}
	}
	if scheduled == 0 {
		t.Fatalf("这条用例不成立：欢迎页没有排期那一类的卡片：%+v", plain)
	}

	cards := bubaoProfileTaskCardsForProjects(profile, profile.Projects, "自动化流程", nil, bubaoProfileHumanTone{Rhythm: []string{"晚上"}}, "")
	night := bubaoProfileScheduleSentence([]string{"晚上"}, "")
	scheduled = 0
	for _, card := range cards {
		if !strings.Contains(card.Prompt, night) {
			continue
		}
		scheduled++
	}
	if scheduled == 0 {
		t.Fatalf("欢迎页卡片的排期句没跟着协作节奏走：%+v", cards)
	}
}

// 欢迎页那张卡（层 1 画像驱动）真的带着协作节奏的钟点。
//
// 这一条走的是**对外入口**（App.ProfileTaskSuggestions），不是直接调内部
// 函数 —— 内部函数对了、入口没把措辞传下去，照样是坏的。
func TestProfileRhythmReachesTheWelcomeSuggestions(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "on")

	original := bubaoProfileProjectsSource
	bubaoProfileProjectsSource = func(a *App) ([]BubaoProfileProject, string) {
		return testProfileProjects(), ""
	}
	t.Cleanup(func() { bubaoProfileProjectsSource = original })

	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	ev := user.Evidence{Observation: "晚上", Timestamp: time.Now(), Source: "pattern"}
	if err := model.UpdateDimension(user.DimensionCollaborationRhythm, "晚上", ev); err != nil {
		t.Fatal(err)
	}
	// 层 1 要画像有内容才进：给一条能匹配上项目的主线。
	if err := model.UpdateDimension(user.DimensionCurrentGoals, "天气看板", ev); err != nil {
		t.Fatal(err)
	}

	result, err := app.ProfileTaskSuggestions()
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Suggestions) == 0 {
		t.Fatalf("欢迎页没有出卡片：%+v", result)
	}
	night := bubaoProfileScheduleSentence([]string{"晚上"}, "")
	found := false
	for _, card := range result.Suggestions {
		if strings.Contains(card.Prompt, night) {
			found = true
		}
	}
	if !found {
		t.Fatalf("欢迎页卡片的排期句没跟着协作节奏走：%+v", result.Suggestions)
	}
}

// 欢迎页层 2（画像在 Hub 上却读不到时用本机项目）那张卡也带着钟点。
func TestProfileRhythmReachesTheWelcomeProjectLayer(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "on")

	original := bubaoProfileProjectsSource
	bubaoProfileProjectsSource = func(a *App) ([]BubaoProfileProject, string) {
		return testProfileProjects(), ""
	}
	t.Cleanup(func() { bubaoProfileProjectsSource = original })

	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	ev := user.Evidence{Observation: "晚上", Timestamp: time.Now(), Source: "pattern"}
	if err := model.UpdateDimension(user.DimensionCollaborationRhythm, "晚上", ev); err != nil {
		t.Fatal(err)
	}

	result, err := app.ProfileTaskSuggestions()
	if err != nil {
		t.Fatal(err)
	}
	if result.Source != "project" {
		t.Fatalf("欢迎页没走到层 2：%+v", result)
	}
	night := bubaoProfileScheduleSentence([]string{"晚上"}, "")
	found := false
	for _, card := range result.Suggestions {
		if strings.Contains(card.Prompt, night) {
			found = true
		}
	}
	if !found {
		t.Fatalf("层 2 卡片的排期句没跟着协作节奏走：%+v", result.Suggestions)
	}
}

// 总开关罩住这一层：shadow / off 下画像**不影响推荐**（§18.1）。
func TestProfileRhythmStaysEmptyInShadowMode(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "shadow")

	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	ev := user.Evidence{Observation: "晚上", Timestamp: time.Now(), Source: "pattern"}
	if err := model.UpdateDimension(user.DimensionCollaborationRhythm, "晚上", ev); err != nil {
		t.Fatal(err)
	}

	if got := app.bubaoProfileHumanTone(); len(got.Rhythm) != 0 {
		t.Fatalf("shadow 下协作节奏不该影响文案: %v", got.Rhythm)
	}
}

// on 模式下这一层真的接上了：维度 → 人层事实 → 措辞。
func TestProfileRhythmReachesTheToneInOnMode(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "on")

	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	ev := user.Evidence{Observation: "晚上", Timestamp: time.Now(), Source: "pattern"}
	if err := model.UpdateDimension(user.DimensionCollaborationRhythm, "晚上", ev); err != nil {
		t.Fatal(err)
	}

	tone := app.bubaoProfileHumanTone()
	if len(tone.Rhythm) != 1 || tone.Rhythm[0] != "晚上" {
		t.Fatalf("on 模式下协作节奏没接到措辞上: %v", tone.Rhythm)
	}
}
