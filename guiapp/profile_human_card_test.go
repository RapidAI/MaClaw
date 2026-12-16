package guiapp

// 人层渲染成「卡」（§9.3 路径三 / D6 的 F1）。
//
// 人层维度是唯一真相源：M8 的习惯行改成从人层维度渲染出来的，而不是自己
// 另算一套。机层特有的内容（项目名、目录、活跃度、冷掉清单）仍然现算 ——
// 两条线合成一张卡（§9.4）。

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// profileHumanCardHas 说卡上有没有那一行。
func profileHumanCardHas(habits []string, want string) bool {
	return slices.Contains(habits, want)
}

// 人层渲染顶掉机层对应的那一行：同一件事卡上不说两遍。
func TestProfileHumanCardReplacesTheMachineLine(t *testing.T) {
	machine := []string{
		"你反复在做同一类活：写代码的活儿",
		"这几个项目里只有 0 个做出了东西（开了 2 个）",
		"你的产出清一色是文档（docx）",
		"「旧站点」冷了很久，一直没人接着管",
	}
	facts := bubaoProfileHumanFacts{
		WorkPatterns: []string{"反复做的同类活适合交出去"},
		Delivery:     []string{"产出清一色是文档"},
	}
	got := bubaoProfileHumanCardHabits(facts, machine, "")
	if !profileHumanCardHas(got, "反复做的同类活适合交出去") {
		t.Fatalf("人层的结论没上卡：%v", got)
	}
	if profileHumanCardHas(got, "你反复在做同一类活：写代码的活儿") {
		t.Fatalf("同一件事说了两遍：%v", got)
	}
	if !profileHumanCardHas(got, "你的产出清一色是文档") {
		t.Fatalf("产出形态没换成人层那句：%v", got)
	}
	if profileHumanCardHas(got, "你的产出清一色是文档（docx）") {
		t.Fatalf("产出形态还是机层那句：%v", got)
	}
	// 机层其余的行一个字不动（点名项目、说计数 —— 那是机层内容，§9.4）。
	if !profileHumanCardHas(got, "这几个项目里只有 0 个做出了东西（开了 2 个）") {
		t.Fatalf("机层的观测行被动到了：%v", got)
	}
	if !profileHumanCardHas(got, "「旧站点」冷了很久，一直没人接着管") {
		t.Fatalf("机层的冷掉清单被动到了：%v", got)
	}
	// 顶掉，不是多一行。
	if len(got) != len(machine) {
		t.Fatalf("习惯行数 = %d，want %d：%v", len(got), len(machine), got)
	}
}

// 机层没有那一条时，人层那条**补进去**：换个机器，本机还没攒够证据，
// 人层那条跨端结论照样该在卡上。
func TestProfileHumanCardAddsTheCrossDeviceConclusion(t *testing.T) {
	machine := []string{"你反复在做同一类活：写代码的活儿"}
	facts := bubaoProfileHumanFacts{Delivery: []string{"产出清一色是文档"}}
	got := bubaoProfileHumanCardHabits(facts, machine, "")
	if !profileHumanCardHas(got, "你的产出清一色是文档") {
		t.Fatalf("跨端结论没补上：%v", got)
	}
	if len(got) != len(machine)+1 {
		t.Fatalf("习惯行数 = %d，want %d：%v", len(got), len(machine)+1, got)
	}
}

// 两边说的不是一回事时，机层那句留着：本机的证据更新鲜，卡上不能出现
// 两句互相打架的话。
func TestProfileHumanCardKeepsTheMachineLineOnConflict(t *testing.T) {
	machine := []string{"你的产出清一色是文档（docx）"}
	facts := bubaoProfileHumanFacts{Delivery: []string{"产出以工程件为主"}}
	got := bubaoProfileHumanCardHabits(facts, machine, "")
	if !profileHumanCardHas(got, "你的产出清一色是文档（docx）") {
		t.Fatalf("两边说的不是一回事时该留机层那句：%v", got)
	}
	if profileHumanCardHas(got, "你的产出以工程件为主") {
		t.Fatalf("人层那句跟机层打架也上去了：%v", got)
	}
}

// 人层自己两条形态结论都写着（多值维度）：说不清是哪一条，不渲染。
//
// 机层**没有**产出那一行时这条才咬得住：人层自相矛盾又不渲染，卡上就
// 一句都不多（而不是随手挑一条）。
func TestProfileHumanCardSkipsAmbiguousHumanValues(t *testing.T) {
	machine := []string{"你反复在做同一类活：写代码的活儿"}
	facts := bubaoProfileHumanFacts{Delivery: []string{"产出清一色是文档", "产出以工程件为主"}}
	got := bubaoProfileHumanCardHabits(facts, machine, "")
	if len(got) != len(machine) {
		t.Fatalf("人层自相矛盾时不该渲染：%v", got)
	}
}

// 只认系统自己写下的那几句模式级措辞：用户自己写的偏好不进卡。
func TestProfileHumanCardIgnoresUserWrittenValues(t *testing.T) {
	machine := []string{"你反复在做同一类活：写代码的活儿", "你的产出清一色是文档（docx）"}
	facts := bubaoProfileHumanFacts{
		WorkPatterns: []string{"先跑通"},
		Delivery:     []string{"PDF", "Excel", "我的产出清一色是文档"},
	}
	got := bubaoProfileHumanCardHabits(facts, machine, "")
	if len(got) != len(machine) {
		t.Fatalf("用户自己写的话不该改卡：%v", got)
	}
	// 机层那两行一句都不许动（「我的产出清一色是文档」是用户自己的话，
	// 不是系统写下的那句结论 —— 认成它就是把用户的话当结论用）。
	for _, habit := range machine {
		if !profileHumanCardHas(got, habit) {
			t.Fatalf("用户自己写的话改了卡：%v", got)
		}
	}
	for _, habit := range got {
		if strings.Contains(habit, "先跑通") || strings.Contains(habit, "PDF") {
			t.Fatalf("用户自己写的话上卡了：%v", got)
		}
	}
}

// 总开关罩住这一层：shadow / off 下画像**不影响推荐**（§18.1）。
func TestProfileHumanCardStaysEmptyInShadowMode(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "shadow")

	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	ev := user.Evidence{Observation: "产出清一色是文档", Timestamp: time.Now(), Source: "pattern"}
	if err := model.UpdateDimension(user.DimensionDeliveryPreferences, "产出清一色是文档", ev); err != nil {
		t.Fatal(err)
	}

	profile := bubaoProfileBuild(testProfileProjects(), "")
	before := append([]string(nil), profile.Habits...)
	app.bubaoProfileApplyHumanCard(&profile)
	if len(profile.Habits) != len(before) {
		t.Fatalf("shadow 下画像不该改卡：%v", profile.Habits)
	}
	for i := range before {
		if profile.Habits[i] != before[i] {
			t.Fatalf("shadow 下画像不该改卡：%v", profile.Habits)
		}
	}
}

// on 模式下这一层真的接上了：维度 → 人层事实 → 卡上的习惯行。
func TestProfileHumanCardReachesTheCardInOnMode(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "on")

	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	ev := user.Evidence{Observation: "产出清一色是文档", Timestamp: time.Now(), Source: "pattern"}
	if err := model.UpdateDimension(user.DimensionDeliveryPreferences, "产出清一色是文档", ev); err != nil {
		t.Fatal(err)
	}

	profile := bubaoProfileBuild(testProfileProjects(), "")
	app.bubaoProfileApplyHumanCard(&profile)
	if !profileHumanCardHas(profile.Habits, "你的产出清一色是文档") {
		t.Fatalf("人层渲染没上卡：%v", profile.Habits)
	}
	// 事实表跟着重写：模型读的是事实表，不是习惯行本身。
	facts := strings.Join(profile.Facts, "\n")
	if !strings.Contains(facts, "你的产出清一色是文档") {
		t.Fatalf("事实表没跟着重写：%s", facts)
	}
}

// 卡片那一路真的渲染了：把接线掏掉，这条就红 —— 没有它，渲染函数写得再对
// 也只是没人调。
func TestBubaoProfileCardRendersTheHumanLayer(t *testing.T) {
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
	ev := user.Evidence{Observation: "产出清一色是文档", Timestamp: time.Now(), Source: "pattern"}
	if err := model.UpdateDimension(user.DimensionDeliveryPreferences, "产出清一色是文档", ev); err != nil {
		t.Fatal(err)
	}

	briefing, err := app.bubaoProfileBriefingNow()
	if err != nil {
		t.Fatal(err)
	}
	if briefing == nil {
		t.Fatal("card missing")
	}
	if !profileHumanCardHas(briefing.Profile.Habits, "你的产出清一色是文档") {
		t.Fatalf("card does not carry the human layer: %v", briefing.Profile.Habits)
	}
}

// 守门一条都没放松：人层渲染之后，规则建议的依据仍然接得上。
func TestProfileHumanCardKeepsTheGroundingGuard(t *testing.T) {
	profile := bubaoProfileBuild(testProfileProjects(), "")
	facts := bubaoProfileHumanFacts{
		WorkPatterns: []string{"反复做的同类活适合交出去"},
		Delivery:     []string{"产出清一色是文档"},
	}
	profile.Habits = bubaoProfileHumanCardHabits(facts, profile.Habits, "")
	profile.Facts = bubaoProfileFactLines(profile)
	for _, suggestion := range bubaoProfileSuggestionsFromRules(profile) {
		project, ok := bubaoProfileProjectFor(suggestion, profile)
		if !ok {
			t.Fatalf("建议落不到项目上：%+v", suggestion)
		}
		if !bubaoProfileWhyGrounded(suggestion.Why, project, profile) {
			t.Fatalf("人层渲染之后依据接不上了：%q", suggestion.Why)
		}
	}
}
