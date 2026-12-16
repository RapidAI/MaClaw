package guiapp

// 人层「办事偏好」接到建议文案上（§10.5 第三行）。
//
// 偏好「先跑通」时，**文档类项目**的建议改成「跑通一次」；偏好「先写清楚」
// 时反过来。两句话都是现成的（`bubaoProfileHandVerb` 原来那两句），不新造文案。

import (
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// 办事偏好能反过来改文案；没有偏好时老规矩一条不变。
func TestProfileWorkPatternFlipsTheHandVerb(t *testing.T) {
	doc := bubaoProfileBuild([]BubaoProfileProject{{
		Name: "报表", Path: "D:/work/report", HasOutput: true,
		Artifacts: []string{"report.pdf"}, LastActivity: "2026-12-09T00:00:00Z",
	}}, "")
	code := bubaoProfileBuild([]BubaoProfileProject{{
		Name: "服务", Path: "D:/work/svc", HasOutput: true,
		Artifacts: []string{"main.go"}, LastActivity: "2026-12-09T00:00:00Z",
	}}, "")

	// 老规矩：文档类用「整理手头的材料」，其余「跑通一次」。
	if got := bubaoProfileSuggestionsFromRules(doc); len(got) != 1 || !strings.Contains(got[0].Prompt, "整理手头的材料") {
		t.Fatalf("文档类项目默认文案 = %+v", got)
	}
	if got := bubaoProfileSuggestionsFromRules(code); len(got) != 1 || !strings.Contains(got[0].Prompt, "跑通一次") {
		t.Fatalf("工程类项目默认文案 = %+v", got)
	}

	// 偏好「先跑通」：文档类也改成「跑通一次」。
	runFirst := bubaoProfileSuggestionsFromRulesWith(doc, bubaoProfileHumanTone{WorkPatterns: []string{"先跑通"}}, "")
	if len(runFirst) != 1 || !strings.Contains(runFirst[0].Prompt, "跑通一次") {
		t.Fatalf("偏好先跑通时文档类文案 = %+v", runFirst)
	}
	if strings.Contains(runFirst[0].Prompt, "整理手头的材料") {
		t.Fatalf("偏好先跑通时还在用整理材料的说法: %s", runFirst[0].Prompt)
	}

	// 偏好「先写清楚」：反过来 —— 工程类也改成「整理手头的材料」。
	writeFirst := bubaoProfileSuggestionsFromRulesWith(code, bubaoProfileHumanTone{WorkPatterns: []string{"先写文档"}}, "")
	if len(writeFirst) != 1 || !strings.Contains(writeFirst[0].Prompt, "整理手头的材料") {
		t.Fatalf("偏好先写清楚时工程类文案 = %+v", writeFirst)
	}
	if strings.Contains(writeFirst[0].Prompt, "跑通一次") {
		t.Fatalf("偏好先写清楚时还在用跑通一次的说法: %s", writeFirst[0].Prompt)
	}

	// 两档都认不清时按老规矩。
	other := bubaoProfileSuggestionsFromRulesWith(doc, bubaoProfileHumanTone{WorkPatterns: []string{"自己动手", "别问我"}}, "")
	if len(other) != 1 || !strings.Contains(other[0].Prompt, "整理手头的材料") {
		t.Fatalf("认不出档位时文案 = %+v", other)
	}
}

// 分档认得准：「先跑再补文档」是「先跑通」，不是「先写清楚」。
func TestProfileWorkPatternGrading(t *testing.T) {
	if !bubaoProfilePrefersRunFirst([]string{"先跑再补文档"}) {
		t.Fatal("「先跑再补文档」没有被认成先跑通")
	}
	if bubaoProfilePrefersWriteFirst([]string{"先跑再补文档"}) {
		t.Fatal("「先跑再补文档」被认成了先写清楚")
	}
	if !bubaoProfilePrefersWriteFirst([]string{"先写文档"}) {
		t.Fatal("「先写文档」没有被认成先写清楚")
	}
	if bubaoProfilePrefersRunFirst([]string{"先写文档"}) {
		t.Fatal("「先写文档」被认成了先跑通")
	}
	if bubaoProfilePrefersRunFirst([]string{"自己动手", "一步步来", "别问我"}) {
		t.Fatal("与两档都无关的说法被认成了先跑通")
	}
}

// shadow / off 下画像**不影响推荐**（§18.1）：办事偏好那时是空的，文案照旧。
func TestProfileWorkPatternsStayEmptyInShadowMode(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "shadow")

	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	ev := user.Evidence{Observation: "先跑通", Timestamp: time.Now(), Source: "pattern"}
	if err := model.UpdateDimension(user.DimensionWorkPatterns, "先跑通", ev); err != nil {
		t.Fatal(err)
	}

	if got := app.bubaoProfileHumanTone(); len(got.WorkPatterns) != 0 {
		t.Fatalf("shadow 下办事偏好不该影响文案: %v", got.WorkPatterns)
	}
}
