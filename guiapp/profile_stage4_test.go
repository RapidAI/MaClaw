package guiapp

// 用户画像：推荐改造的验收（阶段四）。

import (
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/tool"
	"github.com/RapidAI/CodeClaw/corelib/user"
)

// stopProfileTestMemoryStore 释放测试里打开的内存库。
//
// Windows 上 archive.db 被占着时 TempDir 清理会失败 —— 这不是本次改动
// 带来的问题，但测试不该留一个删不掉的目录。
func stopProfileTestMemoryStore(app *App) {
	if app == nil {
		return
	}
	app.memoryStoreMu.Lock()
	if app.memoryStore != nil {
		app.memoryStore.Stop()
		app.memoryStore = nil
	}
	app.memoryStoreMu.Unlock()
}

// stage4Profile 是三份活：一件做完了、一件开了没收尾、一件冷掉了。
func stage4Profile() BubaoUserProfile {
	return BubaoUserProfile{
		ProjectCount: 3,
		Projects: []BubaoProfileProject{
			{Name: "报表工具", Path: "d:/work/report", LastActivity: "2026-12-10T09:00:00Z", HasOutput: true, Artifacts: []string{"report.md"}},
			{Name: "网页改版", Path: "d:/work/site", LastActivity: "2026-12-09T09:00:00Z"},
			{Name: "老账本", Path: "d:/work/ledger", LastActivity: "2026-11-01T09:00:00Z", Stale: true, HasOutput: true},
		},
	}
}

// 召回：五类都出候选，不再只出赢家那一类（§11.4）。
func TestProfileRecallCoversMoreThanTheWinningClass(t *testing.T) {
	profile := stage4Profile()
	pool := bubaoProfileRecallCandidates(profile, bubaoProfileHumanFacts{}, "")
	if len(pool) < 2 {
		t.Fatalf("pool = %d candidates", len(pool))
	}
	classes := map[string]bool{}
	for _, candidate := range pool {
		classes[candidate.Class] = true
	}
	if !classes[bubaoProfileClassFinish] || !classes[bubaoProfileClassCloseout] {
		t.Fatalf("pool classes = %v", classes)
	}
}

// 召回：雷区是硬过滤 —— 命中的候选根本不进池子（§11.5）。
func TestProfileRecallDropsTabooCandidates(t *testing.T) {
	profile := stage4Profile()
	facts := bubaoProfileHumanFacts{Taboos: []string{"报表工具"}}
	pool := bubaoProfileRecallCandidates(profile, facts, "")
	for _, candidate := range pool {
		if strings.Contains(candidate.ProjectName, "报表工具") {
			t.Fatalf("taboo candidate stayed in the pool: %+v", candidate)
		}
	}
}

// 排序：加分有界，且排序坏了就回到召回顺序（§11.5 / §11.6）。
func TestProfileBlendCandidatesAddsBoundedBonus(t *testing.T) {
	candidates := []bubaoProfileCandidate{
		{Key: "finish|a", Score: bubaoProfileScoreMachineWinner},
		{Key: "finish|b", Score: bubaoProfileScoreMachine},
		{Key: "profile|c", Score: bubaoProfileScoreProfileFocus},
	}
	blended := bubaoProfileBlendCandidates(candidates, []string{"profile|c", "finish|a", "finish|b"})
	if blended[0].Key != "profile|c" {
		t.Fatalf("ranked candidate did not win: %+v", blended)
	}
	if blended[0].Score > candidates[2].Score+bubaoProfileRerankBand {
		t.Fatalf("bonus exceeded the band: %v", blended[0].Score)
	}
	unchanged := bubaoProfileBlendCandidates(candidates, nil)
	if unchanged[0].Key != "finish|a" {
		t.Fatalf("recall order lost: %+v", unchanged)
	}
}

// 排序：返回长度对不上 / 有编出来的 id —— 一律不应用（§11.6）。
func TestProfileRerankRejectsUntrustedAnswer(t *testing.T) {
	candidates := []tool.CandidateSummary{{Name: "finish|a"}, {Name: "finish|b"}}
	if _, err := bubaoProfileParseRanking(`["finish|a","finish|zzz"]`, candidates, 2); err == nil {
		t.Fatal("unknown candidate id must not be applied")
	}
	if _, err := bubaoProfileParseRanking(`["finish|a","finish|a"]`, candidates, 2); err == nil {
		t.Fatal("duplicate candidate id must not be applied")
	}
	if _, err := bubaoProfileParseRanking(`[]`, candidates, 2); err == nil {
		t.Fatal("empty ranking must not be applied")
	}
	// 只排了一半：没提到的候选一个加分都拿不到，会被压到最后 —— 那是漏排，
	// 不是排序。
	if _, err := bubaoProfileParseRanking(`["finish|a"]`, candidates, 2); err == nil {
		t.Fatal("a partial ranking must not be applied")
	}
	ranked, err := bubaoProfileParseRanking(`["finish|b","finish|a"]`, candidates, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(ranked) != 2 || ranked[0] != "finish|b" {
		t.Fatalf("ranked = %v", ranked)
	}
}

// 守门放宽：类内按新排序取第一条（§11.9）。
func TestProfileFilterByOrderPicksTheRankedProject(t *testing.T) {
	profile := stage4Profile()
	suggestions := []BubaoProfileSuggestion{
		{Title: "把「报表工具」做出一个能看的结果", Why: "「报表工具」是最近还在动的那一个", Prompt: "在「报表工具」这个项目里，跑通一次。", ProjectName: "报表工具", ProjectPath: "d:/work/report"},
		{Title: "把「网页改版」收尾", Why: "「网页改版」开了没收尾", Prompt: "在「网页改版」这个项目里，跑通一次。", ProjectName: "网页改版", ProjectPath: "d:/work/site"},
	}
	order := []string{
		bubaoProfileCandidateKey(bubaoProfileClassFinish, BubaoProfileProject{Name: "网页改版", Path: "d:/work/site"}),
		bubaoProfileCandidateKey(bubaoProfileClassCloseout, BubaoProfileProject{Name: "老账本", Path: "d:/work/ledger"}),
		bubaoProfileCandidateKey(bubaoProfileClassRecentVisible, BubaoProfileProject{Name: "报表工具", Path: "d:/work/report"}),
	}
	kept := bubaoProfileFilterSuggestionsByOrder(suggestions, profile, order, bubaoProfileHumanGuards{})
	if len(kept) != 1 {
		t.Fatalf("kept = %d suggestions", len(kept))
	}
	if kept[0].ProjectName != "网页改版" {
		t.Fatalf("kept %q, want the ranked project", kept[0].ProjectName)
	}
	// 没有排序结果：逐字沿用旧逻辑（今天的行为一条不变）。
	legacy := bubaoProfileFilterSuggestions(suggestions, profile, bubaoProfileHumanGuards{})
	withEmptyOrder := bubaoProfileFilterSuggestionsByOrder(suggestions, profile, nil, bubaoProfileHumanGuards{})
	if len(withEmptyOrder) != len(legacy) {
		t.Fatalf("empty order changed the result: %d vs %d", len(withEmptyOrder), len(legacy))
	}
	if len(withEmptyOrder) == 1 && withEmptyOrder[0].ProjectName != legacy[0].ProjectName {
		t.Fatalf("empty order changed the winner: %q vs %q", withEmptyOrder[0].ProjectName, legacy[0].ProjectName)
	}
}

// 欢迎页推荐：三层兜底与总开关（§14.5 / §18.1）。
func TestProfileTaskSuggestionsRespectsKillSwitchAndProfile(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	defer stopProfileTestMemoryStore(app)

	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	ev := user.Evidence{Observation: "在写科研申报书", Timestamp: time.Now(), Source: "pattern"}
	if err := model.UpdateDimension("current_goals", "科研申报", ev); err != nil {
		t.Fatal(err)
	}
	if err := model.UpdateDimension("taboos", "竞品分析", ev); err != nil {
		t.Fatal(err)
	}

	// shadow：画像不影响推荐（固定表照旧，§18.1）。
	t.Setenv(user.ProfileModeEnvVar, "shadow")
	result, err := app.ProfileTaskSuggestions()
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Suggestions) != 0 || len(result.Blocked) != 0 {
		t.Fatalf("shadow mode drove the recommendation: %+v", result)
	}
	if len(result.Categories) != len(bubaoProfileTaskCategories) {
		t.Fatalf("categories = %v", result.Categories)
	}

	// on：类别按画像排序，雷区照实报给前端（§14.4）。
	t.Setenv(user.ProfileModeEnvVar, "on")
	result, err = app.ProfileTaskSuggestions()
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Categories) != len(bubaoProfileTaskCategories) {
		t.Fatalf("categories = %v", result.Categories)
	}
	if result.Categories[0] != "grant" {
		t.Fatalf("categories[0] = %q, want grant (the profile says 科研申报)", result.Categories[0])
	}
	if len(result.Blocked) != 1 || result.Blocked[0] != "竞品分析" {
		t.Fatalf("blocked = %v", result.Blocked)
	}
}

// 画像进了推荐之后，画像变了就要重做那张卡（摘要进复用键）。
func TestProfileFactsDigestFollowsTheProfile(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	// shadow：画像不影响推荐，卡不该因为画像变而重做。
	t.Setenv(user.ProfileModeEnvVar, "shadow")
	if digest := app.bubaoProfileFactsDigest(); digest != "" {
		t.Fatalf("shadow mode changed the card digest: %q", digest)
	}

	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	ev := user.Evidence{Observation: "在写申报书", Timestamp: time.Now(), Source: "pattern"}
	if err := model.UpdateDimension("current_goals", "科研申报", ev); err != nil {
		t.Fatal(err)
	}

	t.Setenv(user.ProfileModeEnvVar, "on")
	first := app.bubaoProfileFactsDigest()
	if first == "" {
		t.Fatal("on mode did not fold the profile into the card digest")
	}
	if err := model.UpdateDimension("current_goals", "数据分析", ev); err != nil {
		t.Fatal(err)
	}
	if second := app.bubaoProfileFactsDigest(); second == first {
		t.Fatalf("profile change did not change the digest: %q", second)
	}
}

// 欢迎页推荐：雷区命中类名时，那一类整类不发（§14.4）。
func TestProfileTaskSuggestionsExcludesBlockedCategory(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	defer stopProfileTestMemoryStore(app)

	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	ev := user.Evidence{Observation: "别再搞科研申报", Timestamp: time.Now(), Source: "pattern"}
	if err := model.UpdateDimension("taboos", "科研申报", ev); err != nil {
		t.Fatal(err)
	}

	t.Setenv(user.ProfileModeEnvVar, "on")
	result, err := app.ProfileTaskSuggestions()
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Excluded) != 1 || result.Excluded[0] != "grant" {
		t.Fatalf("excluded = %v", result.Excluded)
	}
}
