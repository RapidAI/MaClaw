package guiapp

// 固定表条目也要能被画像提到前面（§14.6 的第一条候选来源）。
//
// 以前只有**类别顺序**的提升：画像说「科研申报」，科研申报那一类被排到
// 前面，但那一类里的固定条目还是按原顺序摆着 —— 命中的那一条没有被提到
// 前面。§14.6 的第一条候选来源要的是条目级别：「用户做科研 → grant 类的
// 「整理申报书」就上候选池」。
//
// 后端把「命中了哪一类的哪个关键词」交给前端，条目级别的提升由前端在固定
// 表本身上做 —— 那 18 条在前端（离线可用、一条不能少，D26），后端不复制
// 一份。

import (
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// profileFixedEntryEvidence 是一条人层证据。
func profileFixedEntryEvidence() user.Evidence {
	return user.Evidence{Observation: "用户明确纠正: 我是做科研申报的", Timestamp: time.Now(), Source: "conversation"}
}

// profileFixedEntryModel 造一个「科研申报」画像。
func profileFixedEntryModel(t *testing.T, app *App) {
	t.Helper()
	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	if err := model.UpdateDimension(user.DimensionDomainExpertise, "科研申报", profileFixedEntryEvidence()); err != nil {
		t.Fatal(err)
	}
}

// 画像说「科研申报」，那一类的命中词就得给出来 —— 前端拿它把命中的固定
// 条目提到那一类的前面（「搭建科研申报书框架」里有「科研申报」）。
func TestProfileHighlightsPointAtTheFixedEntries(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	defer stopProfileTestMemoryStore(app)

	t.Setenv(user.ProfileModeEnvVar, "on")
	profileFixedEntryModel(t, app)

	result, err := app.ProfileTaskSuggestions()
	if err != nil {
		t.Fatal(err)
	}
	keys := result.Highlights["grant"]
	if len(keys) == 0 {
		t.Fatalf("科研申报这一类没有命中词：%v", result.Highlights)
	}
	if !strings.Contains(strings.Join(keys, " "), "科研申报") {
		t.Fatalf("命中词 = %v，want 科研申报", keys)
	}
	if result.Categories[0] != "grant" {
		t.Fatalf("categories[0] = %q, want grant", result.Categories[0])
	}
}

// 命中词跟类别打分同一把尺子：排第一的类别里不能一条固定条目都没被提升。
func TestProfileHighlightsUseTheSameRulerAsTheCategoryOrder(t *testing.T) {
	values := []string{"科研申报", "数据分析", "写周报"}
	scores := bubaoProfileCategoryScores(values)
	highlights := bubaoProfileCategoryHighlights(values)
	for id, score := range scores {
		if score <= 0 {
			continue
		}
		if len(highlights[id]) == 0 {
			t.Fatalf("%s 得了分却没有命中词：%v", id, highlights)
		}
	}
	for id := range highlights {
		if scores[id] <= 0 {
			t.Fatalf("%s 有命中词却没得分：%v", id, highlights)
		}
	}
}

// 命中词不串类：「科研申报」只点亮科研申报那一类。
func TestProfileHighlightsDoNotLeakIntoOtherCategories(t *testing.T) {
	highlights := bubaoProfileCategoryHighlights([]string{"科研申报"})
	if len(highlights) != 1 {
		t.Fatalf("highlights = %v，want 只有 grant", highlights)
	}
	if _, ok := highlights["grant"]; !ok {
		t.Fatalf("highlights = %v，want grant", highlights)
	}
}

// 画像里没有东西时没有命中词（层 3 固定表照旧）。
func TestProfileHighlightsStayEmptyWithoutProfile(t *testing.T) {
	if got := bubaoProfileCategoryHighlights(nil); got != nil {
		t.Fatalf("highlights = %v，want 没有", got)
	}
	if got := bubaoProfileCategoryHighlights([]string{"  "}); got != nil {
		t.Fatalf("highlights = %v，want 没有", got)
	}
}

// shadow 下画像绝不影响推荐（§18.1）：命中词也不给，类别顺序也不动。
func TestProfileHighlightsStayEmptyInShadowMode(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	defer stopProfileTestMemoryStore(app)

	t.Setenv(user.ProfileModeEnvVar, "shadow")
	profileFixedEntryModel(t, app)

	result, err := app.ProfileTaskSuggestions()
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Highlights) != 0 {
		t.Fatalf("shadow 下不该给命中词：%v", result.Highlights)
	}
	if result.Categories[0] != "business" {
		t.Fatalf("shadow 下类别顺序不该动：%v", result.Categories)
	}
}

// 对照记录里看得见「本该把哪一类提到前面」——那是切 on 的核对面。
func TestProfileShadowRecordMentionsTheHighlight(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	defer stopProfileTestMemoryStore(app)

	t.Setenv(user.ProfileModeEnvVar, "shadow")
	profileFixedEntryModel(t, app)

	if _, err := app.ProfileTaskSuggestions(); err != nil {
		t.Fatal(err)
	}
	event, ok := user.LastShadowEvent(user.ShadowKindTaskSuggestions)
	if !ok {
		t.Fatal("shadow 下没有记下本该推哪几条")
	}
	if !strings.Contains(event.Payload, "科研申报") {
		t.Fatalf("对照记录 = %q，want 提到科研申报", event.Payload)
	}
}

// 重构没有动打分：同一组取值，分数跟以前一样（最长命中 + 完全相等加两分）。
func TestProfileCategoryScoresSurviveTheMatchRefactor(t *testing.T) {
	cases := []struct {
		values []string
		want   map[string]int
	}{
		{[]string{"科研申报"}, map[string]int{"grant": 6}},
		{[]string{"科研申报材料"}, map[string]int{"grant": 4}},
		{[]string{"整理文献"}, map[string]int{"research": 2}},
		{[]string{"数据分析"}, map[string]int{"data": 2}},
		{[]string{"数据分析", "科研申报"}, map[string]int{"data": 2, "grant": 6}},
	}
	for _, item := range cases {
		got := bubaoProfileCategoryScores(item.values)
		if len(got) != len(item.want) {
			t.Fatalf("scores(%v) = %v，want %v", item.values, got, item.want)
		}
		for id, want := range item.want {
			if got[id] != want {
				t.Fatalf("scores(%v)[%s] = %d，want %d", item.values, id, got[id], want)
			}
		}
	}
}
