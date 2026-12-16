package guiapp

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/codingagent"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	v2 "github.com/RapidAI/CodeClaw/corelib/workflow/v2"
)

func TestResolveCodingModelDistinctFlag(t *testing.T) {
	layers := []CodingModelLayer{{
		Name:   codingModelLayerTask,
		Review: codingModelSlot("p", "review-model", false),
		Coding: codingModelSlot("p", "coding-model", false),
	}}
	review := ResolveCodingModel(codingModelRoleReview, layers...)
	if !review.Distinct || review.Model != "review-model" {
		t.Fatalf("distinct pair review = %+v", review)
	}
	if got := ResolveCodingModel(codingModelRoleCoding, layers...); !got.Distinct || got.Model != "coding-model" {
		t.Fatalf("distinct pair coding = %+v", got)
	}

	same := []CodingModelLayer{{
		Name:   codingModelLayerTask,
		Review: codingModelSlot("p", "same-model", false),
		Coding: codingModelSlot("p", "SAME-MODEL", false),
	}}
	if got := ResolveCodingModel(codingModelRoleReview, same...); got.Distinct {
		t.Fatalf("case-insensitive same pair must not be distinct: %+v", got)
	}

	follow := []CodingModelLayer{{
		Name:   codingModelLayerTask,
		Review: codingModelSlot("p", "review-only", false),
	}}
	coding := ResolveCodingModel(codingModelRoleCoding, follow...)
	if !coding.Follows || coding.Distinct {
		t.Fatalf("follow must not be distinct: %+v", coding)
	}
	if got := ResolveCodingModel(codingModelRoleReview, follow...); got.Distinct {
		t.Fatalf("review with following coding must not be distinct: %+v", got)
	}
}

func TestCodingPlanSelfReviewBannerShowsVerdict(t *testing.T) {
	same := codingPlanSelfReviewOutcome{Verdict: codingReviewVerdictSelfCheck, SameModel: true, Model: "qwen"}
	if got := codingPlanSelfReviewBanner(same); !strings.Contains(got, "同款自审") {
		t.Fatalf("same-model banner = %q", got)
	}
	failed := codingPlanSelfReviewOutcome{Verdict: codingReviewVerdictIssues, Rounds: 3, Issues: 2, Model: "glm"}
	if got := codingPlanSelfReviewBanner(failed); !strings.Contains(got, "自审未通过") || !strings.Contains(got, "2") {
		t.Fatalf("failed banner = %q", got)
	}
	pass := codingPlanSelfReviewOutcome{Verdict: codingReviewVerdictPass, Model: "glm"}
	if got := codingPlanSelfReviewBanner(pass); got != "" {
		t.Fatalf("passing distinct review should have no banner: %q", got)
	}
}

func TestCodingWorkbenchPlanCarriesAndNormalizesKind(t *testing.T) {
	raw := "{\"steps\":[{\"title\":\"探查结构\",\"description\":\"只读查看仓库\",\"kind\":\"explore\",\"depends_on\":[]},{\"title\":\"实现功能\",\"description\":\"写代码\",\"kind\":\"implement\",\"depends_on\":[1]}]}"
	tasks := parseCodingWorkbenchPlan(raw)
	if len(tasks) != 2 || tasks[0].Kind != "explore" || tasks[1].Kind != "implement" {
		t.Fatalf("parsed kinds = %#v", tasks)
	}
	final := finalizeCodingWorkbenchTasks(tasks, "实现功能")
	final = softenExploreOnlyPlanDeps(final)
	if final[0].Kind != "explore" || final[1].Kind != "implement" {
		t.Fatalf("finalize/soften changed kinds: %q %q", final[0].Kind, final[1].Kind)
	}
	md := formatCodingPlanStepsMarkdown(final)
	if !strings.Contains(md, "类型: explore") || !strings.Contains(md, "类型: implement") {
		t.Fatalf("formatted plan missing kind lines:\n%s", md)
	}

	legacyRaw := "### T1: 探查项目结构\n描述: 只读了解目录\n### T2: 实现改动\n描述: 修改代码\n"
	legacy := parseCodingWorkbenchPlan(legacyRaw)
	legacy = softenExploreOnlyPlanDeps(finalizeCodingWorkbenchTasks(legacy, "需求"))
	if len(legacy) < 2 || legacy[0].Kind != "explore" || legacy[1].Kind != "implement" {
		t.Fatalf("legacy kinds were not written back: %#v", legacy)
	}
}

func TestCodingTaskKindReadOnlyClassification(t *testing.T) {
	if !codingTaskIsReadOnlyKind(&TaskItem{Kind: "explore"}) || !codingTaskIsReadOnlyKind(&TaskItem{Kind: "review"}) {
		t.Fatalf("explore/review must be read-only kinds")
	}
	if codingTaskIsReadOnlyKind(&TaskItem{Kind: "implement"}) || codingTaskIsReadOnlyKind(&TaskItem{}) {
		t.Fatalf("implement/empty must not be read-only kinds")
	}
	if got := codingTaskKind(&TaskItem{Kind: "bogus"}); got != "implement" {
		t.Fatalf("unknown kind = %q, want implement", got)
	}
}

func TestParseCodingFinalReview(t *testing.T) {
	verdict, issues, ok := parseCodingFinalReview("{\"verdict\":\"pass\",\"issues\":[]}")
	if !ok || verdict != codingagent.ReviewVerdictPass || len(issues) != 0 {
		t.Fatalf("pass parse = %q %d %v", verdict, len(issues), ok)
	}
	verdict, issues, ok = parseCodingFinalReview("{\"verdict\":\"pass\",\"issues\":[{\"target\":\"a.go\",\"change\":\"missing case\"}]}")
	if !ok || verdict != codingagent.ReviewVerdictIssues || len(issues) != 1 {
		t.Fatalf("issues parse = %q %d %v", verdict, len(issues), ok)
	}
	if verdict, _, ok := parseCodingFinalReview("not json"); ok || verdict != codingagent.ReviewVerdictUnreviewed {
		t.Fatalf("invalid parse = %q %v", verdict, ok)
	}
}

func TestCodingFinalReviewMaterialsUsesDiffAndBounds(t *testing.T) {
	materials := codingFinalReviewMaterials(
		&TaskItem{Index: 1, Title: "修登录", Description: "修好登录失败"},
		&CodingSubAgentResult{Summary: "改完登录", FilesModified: []string{"login.go"}, GitDiffSummary: "diff --git a/login.go"},
	)
	for _, want := range []string{"修登录", "login.go", "改完登录", "diff --git a/login.go"} {
		if !strings.Contains(materials, want) {
			t.Fatalf("materials missing %q:\n%s", want, materials)
		}
	}
}

func TestCodingRoleSnapshotUsesModelPairAndOwnerOrder(t *testing.T) {
	if got := codingSubAgentRoleLabel("", false); got != codingModelRoleCoding {
		t.Fatalf("unlocked fallback role = %q, want coding", got)
	}
	if got := codingSubAgentRoleLabel(codingReviewModelRoute, false); got != codingModelRoleReview {
		t.Fatalf("codingReviewModelRoute role = %q, want review", got)
	}
	if got := codingSubAgentRoleLabel("", true); got != codingModelRoleReview {
		t.Fatalf("locked review role = %q, want review", got)
	}
	// An explorer fallback runs on the coding pair and must not be labelled
	// review merely because its prompt role is explorer.
	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{role: codingRoleExplorer}}
	if role, _, _ := cb.codingRoleSnapshot(); role != codingModelRoleCoding {
		t.Fatalf("fallback explorer role = %q, want coding", role)
	}

	sub := &CodingSubAgent{
		permissionOwnerID: "perm",
		loopCtx: &LoopContext{
			UserID:  "user",
			Runtime: RuntimeContext{PolicyOwnerID: "policy"},
		},
	}
	if got := codingRoleSnapshotOwner(sub); got != "perm" {
		t.Fatalf("owner = %q, want permission owner", got)
	}
	sub.permissionOwnerID = ""
	if got := codingRoleSnapshotOwner(sub); got != "user" {
		t.Fatalf("owner = %q, want loop user", got)
	}
	sub.loopCtx.UserID = ""
	if got := codingRoleSnapshotOwner(sub); got != "policy" {
		t.Fatalf("owner = %q, want policy owner fallback", got)
	}
}

func TestCodingAdvisorRequestTraceAlwaysMarksReviewRole(t *testing.T) {
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{handler: &IMMessageHandler{}},
		llmRoundTrace: llm.RequestTrace{
			Caller:    "coding-subagent",
			OwnerID:   "owner-1",
			RequestID: "req-1",
			LoopID:    "loop-1",
			Iteration: 2,
			Role:      codingModelRoleCoding,
			Layer:     codingModelLayerTask,
		},
	}
	trace := cb.codingAdvisorRequestTrace()
	if trace.Caller != "coding-advisor" || trace.Role != codingModelRoleReview {
		t.Fatalf("advisor trace role/caller = %+v", trace)
	}
	if trace.Layer != "" {
		t.Fatalf("advisor layer without app = %q, want empty (not the round's coding layer)", trace.Layer)
	}
	if trace.OwnerID != "owner-1" || trace.RequestID != "req-1" || trace.LoopID != "loop-1" || trace.Iteration != 2 {
		t.Fatalf("advisor trace lost round identity: %+v", trace)
	}
}

func TestCodingPlanSelfReviewVerdictMapsOutcomes(t *testing.T) {
	cases := []struct {
		name                        string
		rounds                      int
		passed, same, parsed, clean bool
		want                        string
	}{
		{"no rounds", 0, false, false, false, false, codingReviewVerdictUnreviewed},
		{"same model pass", 1, true, true, true, true, codingReviewVerdictSelfCheck},
		{"distinct pass", 1, true, false, true, true, codingReviewVerdictPass},
		{"provider failure", 1, false, false, false, false, codingReviewVerdictUnreviewed},
		{"issues left", 2, false, false, true, false, codingReviewVerdictIssues},
		{"parsed clean without pass", 1, false, false, true, true, codingReviewVerdictNotPassed},
	}
	for _, tc := range cases {
		if got := codingPlanSelfReviewVerdict(tc.rounds, tc.passed, tc.same, tc.parsed, tc.clean); got != tc.want {
			t.Errorf("%s: verdict = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestCodingPlanTasksSameDetectsKindAndFiles(t *testing.T) {
	a := []*v2.TaskItem{{Title: "实现", Description: "改代码", Kind: "implement", Files: []string{"a.go"}}}
	b := []*v2.TaskItem{{Title: "实现", Description: "改代码", Kind: "implement", Files: []string{"a.go"}}}
	if !codingPlanTasksSame(a, b) {
		t.Fatal("identical tasks reported different")
	}
	b[0].Kind = "review"
	if codingPlanTasksSame(a, b) {
		t.Fatal("kind-only change was not detected")
	}
	b[0].Kind = "implement"
	b[0].Files = []string{"b.go"}
	if codingPlanTasksSame(a, b) {
		t.Fatal("files-only change was not detected")
	}
}

func TestApplyCodingFinalReviewRawAndSameModelNormalize(t *testing.T) {
	entry := codingagent.ReviewLedgerEntry{
		Trigger:      codingagent.ReviewTriggerFinalReview,
		TaskID:       "T1",
		SameModel:    true,
		Verdict:      codingagent.ReviewVerdictUnreviewed,
		ReviewerRole: codingModelRoleReview,
	}
	got := applyCodingFinalReviewRaw(entry, `{"verdict":"pass","issues":[]}`, 1500*time.Millisecond)
	if got.Verdict != codingagent.ReviewVerdictPass || got.DurationMS != 1500 {
		t.Fatalf("parsed entry = %+v", got)
	}
	if normalized := got.Normalize(); normalized.Verdict != codingagent.ReviewVerdictSelfCheck {
		t.Fatalf("same-model pass normalized to %q, want self_check", normalized.Verdict)
	}
	bad := applyCodingFinalReviewRaw(entry, "not json", 20*time.Millisecond)
	if bad.Verdict != codingagent.ReviewVerdictUnreviewed {
		t.Fatalf("invalid raw verdict = %q, want unreviewed", bad.Verdict)
	}
}

func TestLightweightRetrySleepHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if sleepLightweightRetry(ctx, time.Hour) {
		t.Fatal("cancelled context should abort the retry wait")
	}
	if !sleepLightweightRetry(context.Background(), time.Millisecond) {
		t.Fatal("open context should complete the retry wait")
	}
	if !sleepLightweightRetry(nil, 0) {
		t.Fatal("zero wait should return immediately")
	}
}
