package guiapp

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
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
	// Coding is the base: a review-only layer never feeds it, so the coding
	// role falls through to the next layer (here: nothing configured).
	coding := ResolveCodingModel(codingModelRoleCoding, follow...)
	if coding.Follows || coding.Distinct || coding.Provider != "" {
		t.Fatalf("review-only layer must not feed coding: %+v", coding)
	}
	if got := ResolveCodingModel(codingModelRoleReview, follow...); got.Distinct {
		t.Fatalf("review with following coding must not be distinct: %+v", got)
	}

	// Review defaults to coding: a coding-only layer makes review follow it,
	// and a follow is never distinct.
	codingOnly := []CodingModelLayer{{
		Name:   codingModelLayerTask,
		Coding: codingModelSlot("p", "coding-model", false),
	}}
	reviewFollow := ResolveCodingModel(codingModelRoleReview, codingOnly...)
	if !reviewFollow.Follows || reviewFollow.Model != "coding-model" {
		t.Fatalf("review must follow the coding base: %+v", reviewFollow)
	}
	if reviewFollow.Distinct {
		t.Fatalf("review following coding must not be distinct: %+v", reviewFollow)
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
	budget := codingPlanSelfReviewOutcome{Verdict: codingReviewVerdictBudgetExhausted}
	if got := codingPlanSelfReviewBanner(budget); !strings.Contains(got, "预算") || !strings.Contains(got, "不阻塞") {
		t.Fatalf("budget-exhausted banner = %q", got)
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
	// A trailing explanation that itself contains a closing brace must not
	// break the slice and record a valid verdict as parse_failed.
	verdict, issues, ok = parseCodingFinalReview("{\"verdict\":\"pass\",\"issues\":[]}\n说明：结论见 {上面的对象}")
	if !ok || verdict != codingagent.ReviewVerdictPass || len(issues) != 0 {
		t.Fatalf("trailing-brace parse = %q %d %v", verdict, len(issues), ok)
	}
	// An echoed schema example must not shadow the real answer after it.
	verdict, issues, ok = parseCodingFinalReview("格式：{\"verdict\":\"pass\",\"issues\":[]}\n最终：{\"verdict\":\"issues\",\"issues\":[{\"target\":\"b.go\",\"change\":\"missing test\"}]}")
	if !ok || verdict != codingagent.ReviewVerdictIssues || len(issues) != 1 {
		t.Fatalf("example-first parse = %q %d %v", verdict, len(issues), ok)
	}
}

func TestCodingFinalReviewMaterialsUsesDiffAndBounds(t *testing.T) {
	longPath := strings.Repeat("x", 400) + ".go"
	materials := codingFinalReviewMaterials(
		&TaskItem{Index: 1, Title: "修登录", Description: "修好登录失败"},
		&CodingSubAgentResult{
			Summary:        "改完登录",
			FilesModified:  []string{"login.go"},
			GitDiffSummary: "diff --git a/login.go",
			DiffStat: &SubAgentDiffStat{FilesChanged: 2, FileStats: []SubAgentFileDiffStat{
				{Path: "login.go", Insertions: 5, HasCounts: true},
				{Path: "deleted.go", Deletions: 40, Deleted: true, HasCounts: true},
				{Path: longPath, Insertions: 1, HasCounts: true},
			}},
		},
	)
	for _, want := range []string{"修登录", "login.go", "deleted.go", longPath[:codingFinalReviewMaxMaterialPathRunes], "改完登录", "diff --git a/login.go"} {
		if !strings.Contains(materials, want) {
			t.Fatalf("materials missing %q:\n%s", want, materials)
		}
	}
	if strings.Contains(materials, longPath) {
		t.Fatalf("materials must clip long file paths:\n%s", materials)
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

func TestCodingAdvisorLedgerEntryVerdicts(t *testing.T) {
	cb := &codingSubAgentCallbacks{task: &TaskItem{Index: 2, Title: "实现"}}
	cfg := corelib.MaclawLLMConfig{Model: " m "}
	if got := codingAdvisorLedgerEntry(cb, cfg, true, time.Now(), "payload", nil); got.Verdict != codingagent.ReviewVerdictSelfCheck || got.TaskID != "T2" || got.ReviewerModel != "m" || got.Trigger != codingagent.ReviewTriggerAdvisor || got.ReviewerRole != codingModelRoleReview {
		t.Fatalf("same-model entry = %+v", got)
	}
	if got := codingAdvisorLedgerEntry(cb, cfg, false, time.Now(), "payload", nil); got.Verdict != codingagent.ReviewVerdictAdvised {
		t.Fatalf("distinct advisor entry = %+v", got)
	}
	if got := codingAdvisorLedgerEntry(cb, cfg, true, time.Now(), "payload", errors.New("timeout")); got.Verdict != codingagent.ReviewVerdictUnreviewed {
		t.Fatalf("failed advisor entry = %+v", got)
	}
}

func TestCodingAdvisorConsultRecordsReviewLedger(t *testing.T) {
	stub := codingAdvisorStubServer(t, "建议先补测试", 0)
	cb := codingAdvisorTestCallbacks(t, stub, "review-model")
	cb.subagent.permissionOwnerID = "owner-advisor"
	result := cb.executeConsultAdvisor(`{"question":"核对实现"}`)
	if result.Outcome != codingToolOutcomeSuccess {
		t.Fatalf("advisor result = %#v", result)
	}
	entries := cb.subagent.handler.codingReviewLedgerEntries("owner-advisor")
	if len(entries) != 1 {
		t.Fatalf("advisor ledger entries = %+v", entries)
	}
	e := entries[0]
	if e.Trigger != codingagent.ReviewTriggerAdvisor || e.ReviewerRole != codingModelRoleReview || e.ReviewerModel != "review-model" || e.Verdict != codingagent.ReviewVerdictAdvised || e.SameModel || e.TaskID != "T1" {
		t.Fatalf("advisor ledger entry = %+v", e)
	}
	if e.DurationMS < 0 || e.MaterialsDigest == "" {
		t.Fatalf("advisor ledger metadata = %+v", e)
	}
}

func TestParseCodingPlanCoverageAndBanner(t *testing.T) {
	raw := "```json\n{\"items\":[{\"requirement\":\"增加导出按钮\",\"step\":\"T2\",\"gap\":\"\"},{\"requirement\":\"导出失败提示\",\"step\":\"\",\"gap\":\"没有错误提示步骤\"}]}\n```"
	res, ok := parseCodingPlanCoverage(raw)
	if !ok {
		t.Fatal("coverage json did not parse")
	}
	gaps := codingPlanCoverageGaps(res)
	if len(gaps) != 1 || gaps[0].Requirement != "导出失败提示" {
		t.Fatalf("gaps = %+v", gaps)
	}
	banner := codingPlanCoverageBanner(res, "coding-model", false, false, false)
	for _, want := range []string{"需求覆盖核对", "coding-model", "T2", "增加导出按钮", "导出失败提示", "没有错误提示步骤"} {
		if !strings.Contains(banner, want) {
			t.Fatalf("banner missing %q:\n%s", want, banner)
		}
	}
	same := codingPlanCoverageBanner(res, "m", true, true, false)
	if !strings.Contains(same, "同款仅 lint") || !strings.Contains(same, "重写 1 次") {
		t.Fatalf("same-model rewritten banner = %q", same)
	}
	unchecked := codingPlanCoverageBanner(codingPlanCoverageResult{}, "", false, false, true)
	if !strings.Contains(unchecked, "coverage_unchecked") || !strings.Contains(unchecked, "不阻塞") {
		t.Fatalf("unchecked banner = %q", unchecked)
	}
	if _, ok := parseCodingPlanCoverage("not json"); ok {
		t.Fatal("invalid coverage json must not parse")
	}
	// An echoed example before the answer and a trailing note containing a
	// brace must still resolve to the real coverage table.
	tolerant := "格式：{\"items\":[{\"requirement\":\"示例\",\"step\":\"T1\"}]}\n最终：{\"items\":[{\"requirement\":\"增加导出按钮\",\"step\":\"T2\"}]}\n备注：见 {最终列表}"
	if got, ok := parseCodingPlanCoverage(tolerant); !ok || len(got.Items) != 1 || got.Items[0].Requirement != "增加导出按钮" {
		t.Fatalf("tolerant coverage parse = %+v ok=%v", got.Items, ok)
	}
	feedback := codingPlanCoverageFeedback(gaps)
	if !strings.Contains(feedback, "导出失败提示") || !strings.Contains(feedback, "没有错误提示步骤") {
		t.Fatalf("coverage feedback = %q", feedback)
	}
}

func coverageTestTasks() []*v2.TaskItem {
	return []*v2.TaskItem{
		{Index: 1, Title: "实现导出", Description: "加导出按钮", Kind: "implement", Files: []string{"export.go"}},
		{Index: 2, Title: "验证导出", Description: "跑测试", Kind: "verify", Files: []string{"export_test.go"}},
	}
}

func TestApplyCodingPlanCoverageCheckRewritesOnceAndRecordsLedger(t *testing.T) {
	app := newProjectSearchTestApp(t)
	if _, err := app.PatchConfigFields(map[string]interface{}{"coding_plan_coverage_check_enabled": true}); err != nil {
		t.Fatalf("PatchConfigFields: %v", err)
	}
	h := &IMMessageHandler{app: app}
	prevCall := codingPlanCoverageModelCall
	prevRewrite := codingPlanCoverageRewrite
	t.Cleanup(func() {
		codingPlanCoverageModelCall = prevCall
		codingPlanCoverageRewrite = prevRewrite
	})
	codingPlanCoverageModelCall = func(*IMMessageHandler, string, string, string) (string, corelib.MaclawLLMConfig) {
		return `{"items":[{"requirement":"实现导出按钮","step":"T1","gap":""},{"requirement":"导出失败要提示","step":"","gap":"缺少错误提示"}]}`, corelib.MaclawLLMConfig{URL: "https://coding.example/v1", Model: "coding-model"}
	}
	rewriteCalls := 0
	codingPlanCoverageRewrite = func(_ *IMMessageHandler, _, _, _, _ string, feedback string, tasks []*v2.TaskItem) ([]*v2.TaskItem, bool) {
		rewriteCalls++
		if !strings.Contains(feedback, "缺少错误提示") {
			t.Fatalf("rewrite feedback = %q", feedback)
		}
		out := cloneCodingWorkbenchTasks(tasks)
		out = append(out, &v2.TaskItem{Index: 3, Title: "补充错误提示", Description: "导出失败时给出提示", Kind: "implement", Files: []string{"export.go"}})
		return out, true
	}
	got, banner := h.applyCodingPlanCoverageCheck("coverage-user", "实现导出按钮，导出失败要提示", "", coverageTestTasks())
	if len(got) != 3 || rewriteCalls != 1 {
		t.Fatalf("rewrite result tasks=%d calls=%d", len(got), rewriteCalls)
	}
	if !strings.Contains(banner, "导出失败要提示") || !strings.Contains(banner, "重写 1 次") {
		t.Fatalf("coverage banner = %q", banner)
	}
	entries := h.codingReviewLedgerEntries("coverage-user")
	if len(entries) != 1 {
		t.Fatalf("coverage ledger entries = %+v", entries)
	}
	e := entries[0]
	if e.Trigger != codingagent.ReviewTriggerRequirementCoverage || e.ReviewerRole != codingModelRoleCoding || e.ReviewerModel != "coding-model" || e.Verdict != codingagent.ReviewVerdictIssues || len(e.Issues) != 1 {
		t.Fatalf("coverage ledger entry = %+v", e)
	}
}

func TestApplyCodingPlanCoverageCheckUnavailableIsNonBlocking(t *testing.T) {
	app := newProjectSearchTestApp(t)
	if _, err := app.PatchConfigFields(map[string]interface{}{"coding_plan_coverage_check_enabled": true}); err != nil {
		t.Fatalf("PatchConfigFields: %v", err)
	}
	h := &IMMessageHandler{app: app}
	prevCall := codingPlanCoverageModelCall
	t.Cleanup(func() { codingPlanCoverageModelCall = prevCall })
	codingPlanCoverageModelCall = func(*IMMessageHandler, string, string, string) (string, corelib.MaclawLLMConfig) {
		return "", corelib.MaclawLLMConfig{Model: "coding-model"}
	}
	tasks := coverageTestTasks()
	got, banner := h.applyCodingPlanCoverageCheck("coverage-user-2", "实现导出", "", tasks)
	if len(got) != len(tasks) || !strings.Contains(banner, "coverage_unchecked") {
		t.Fatalf("unavailable coverage result tasks=%d banner=%q", len(got), banner)
	}
	entries := h.codingReviewLedgerEntries("coverage-user-2")
	if len(entries) != 1 || entries[0].Verdict != codingagent.ReviewVerdictUnreviewed || entries[0].Trigger != codingagent.ReviewTriggerRequirementCoverage {
		t.Fatalf("unavailable coverage ledger = %+v", entries)
	}
}
func TestRunCurrentTaskFallbackToReviewSlotOnTransientProviderError(t *testing.T) {
	orch := NewTaskExecutionOrchestrator()
	orch.MaxRetries = 1
	orch.Activate([]*TaskItem{{Index: 0, Title: "实现导出", Kind: "implement"}}, "", "", "/project", "")
	runner := &SubAgentTaskRunner{
		handler:      &IMMessageHandler{},
		orchestrator: orch,
		loopCtx:      &LoopContext{UserID: "owner-fallback"},
		cfg:          corelib.MaclawLLMConfig{URL: "https://coding.example/v1", Model: "coding-model"},
	}
	prevHook := subAgentFallbackConfigHook
	prevRunner := runTaskWithSubAgent
	t.Cleanup(func() {
		subAgentFallbackConfigHook = prevHook
		runTaskWithSubAgent = prevRunner
	})
	subAgentFallbackConfigHook = func(_ *IMMessageHandler, ownerID, fromRole string, current corelib.MaclawLLMConfig) (string, corelib.MaclawLLMConfig, bool) {
		if ownerID != "owner-fallback" || fromRole != codingModelRoleCoding || current.Model != "coding-model" {
			t.Errorf("fallback lookup owner=%q from=%q current=%q", ownerID, fromRole, current.Model)
		}
		return codingModelRoleReview, corelib.MaclawLLMConfig{URL: "https://review.example/v1", Model: "review-model"}, true
	}
	var models []string
	runTaskWithSubAgent = func(handler *IMMessageHandler, cfg corelib.MaclawLLMConfig, httpClient *http.Client, task *TaskItem, projectPath, reqCtx, designCtx string, prevOutputs []string, loopCtx *LoopContext, onToken func(string), onProgress func(string)) *CodingSubAgentResult {
		models = append(models, cfg.Model)
		if len(models) == 1 {
			return &CodingSubAgentResult{Status: TaskExecFailed, Error: "LLM call failed: HTTP 503: service unavailable"}
		}
		return &CodingSubAgentResult{Status: TaskExecPassed, Summary: "fallback ok"}
	}
	summary, passed := runner.RunCurrentTask(nil, nil)
	if !passed || len(models) != 2 || models[0] != "coding-model" || models[1] != "review-model" {
		t.Fatalf("fallback passed=%v models=%v summary=%q", passed, models, summary)
	}
	if got := orch.Tasks[0]; got.Status != TaskExecPassed || got.RetryCount != 0 || !strings.Contains(got.ResultSummary, "Fallback") {
		t.Fatalf("fallback task = %#v", got)
	}
	if !strings.Contains(summary, "Fallback") {
		t.Fatalf("fallback report = %q", summary)
	}
}

func TestRunCurrentTaskReadOnlyFallbackUsesRoleLabel(t *testing.T) {
	orch := NewTaskExecutionOrchestrator()
	orch.MaxRetries = 1
	orch.Activate([]*TaskItem{{Index: 0, Title: "盘点 SDK 结构", Kind: "explore"}}, "", "", "/project", "")
	runner := &SubAgentTaskRunner{
		orchestrator: orch,
		loopCtx:      &LoopContext{UserID: "owner-fallback"},
		cfg:          corelib.MaclawLLMConfig{URL: "https://review.example/v1", Model: "review-model"},
	}
	prevHook := subAgentFallbackConfigHook
	prevRunner := runTaskWithSubAgent
	t.Cleanup(func() {
		subAgentFallbackConfigHook = prevHook
		runTaskWithSubAgent = prevRunner
	})
	subAgentFallbackConfigHook = func(_ *IMMessageHandler, ownerID, fromRole string, current corelib.MaclawLLMConfig) (string, corelib.MaclawLLMConfig, bool) {
		if ownerID != "owner-fallback" || fromRole != codingModelRoleReview || current.Model != "review-model" {
			t.Errorf("fallback lookup owner=%q from=%q current=%q", ownerID, fromRole, current.Model)
		}
		return codingModelRoleCoding, corelib.MaclawLLMConfig{URL: "https://coding.example/v1", Model: "coding-model"}, true
	}
	var models []string
	runTaskWithSubAgent = func(handler *IMMessageHandler, cfg corelib.MaclawLLMConfig, httpClient *http.Client, task *TaskItem, projectPath, reqCtx, designCtx string, prevOutputs []string, loopCtx *LoopContext, onToken func(string), onProgress func(string)) *CodingSubAgentResult {
		models = append(models, cfg.Model)
		if len(models) == 1 {
			return &CodingSubAgentResult{Status: TaskExecFailed, Error: "LLM call failed: HTTP 503: service unavailable"}
		}
		return &CodingSubAgentResult{Status: TaskExecPassed, Summary: "explore fallback ok"}
	}
	summary, passed := runner.RunCurrentTask(nil, nil)
	if !passed || len(models) != 2 || models[0] != "review-model" || models[1] != "coding-model" {
		t.Fatalf("read-only fallback passed=%v models=%v summary=%q", passed, models, summary)
	}
	if !strings.Contains(summary, "Fallback") {
		t.Fatalf("read-only fallback report = %q", summary)
	}
}

func TestRunCurrentTaskNoFallbackWhenTransientFailureTouchedWorkspace(t *testing.T) {
	orch := NewTaskExecutionOrchestrator()
	orch.MaxRetries = 1
	orch.Activate([]*TaskItem{{Index: 0, Title: "实现导出", Kind: "implement"}}, "", "", "/project", "")
	runner := &SubAgentTaskRunner{
		orchestrator: orch,
		loopCtx:      &LoopContext{UserID: "owner-fallback"},
		cfg:          corelib.MaclawLLMConfig{URL: "https://coding.example/v1", Model: "coding-model"},
	}
	prevHook := subAgentFallbackConfigHook
	prevRunner := runTaskWithSubAgent
	t.Cleanup(func() {
		subAgentFallbackConfigHook = prevHook
		runTaskWithSubAgent = prevRunner
	})
	subAgentFallbackConfigHook = func(*IMMessageHandler, string, string, corelib.MaclawLLMConfig) (string, corelib.MaclawLLMConfig, bool) {
		t.Fatal("fallback lookup must not run after a side effect")
		return "", corelib.MaclawLLMConfig{}, false
	}
	calls := 0
	runTaskWithSubAgent = func(handler *IMMessageHandler, cfg corelib.MaclawLLMConfig, httpClient *http.Client, task *TaskItem, projectPath, reqCtx, designCtx string, prevOutputs []string, loopCtx *LoopContext, onToken func(string), onProgress func(string)) *CodingSubAgentResult {
		calls++
		return &CodingSubAgentResult{Status: TaskExecFailed, Error: "LLM call failed: HTTP 503: service unavailable", FilesModified: []string{"a.go"}}
	}
	_, passed := runner.RunCurrentTask(nil, nil)
	if passed || calls != 1 {
		t.Fatalf("side-effect failure passed=%v calls=%d", passed, calls)
	}
	if got := orch.Tasks[0]; got.Status != TaskExecInterrupted || got.RetryCount != 0 {
		t.Fatalf("side-effect failure task = %#v", got)
	}
}

func TestRecordCodingReviewDispositionUpdatesLedger(t *testing.T) {
	app := newProjectSearchTestApp(t)
	h := &IMMessageHandler{app: app}
	userID := "disposition-user:" + time.Now().Format("150405.000000000")
	h.appendCodingReviewLedger(userID, codingagent.ReviewLedgerEntry{
		Trigger:       codingagent.ReviewTriggerFinalReview,
		TaskID:        "T1",
		ReviewerModel: "review-model",
		Verdict:       codingagent.ReviewVerdictIssues,
		Issues:        []codingagent.ReviewIssue{{ID: "T1-r1", Target: "a.go", Change: "补测试"}},
	})
	if sum := h.codingReviewLedgerSummary(userID); sum.UnresolvedIssues != 1 {
		t.Fatalf("initial unresolved = %d", sum.UnresolvedIssues)
	}
	if !h.recordCodingReviewDisposition(userID, "T1", codingagent.ReviewTriggerFinalReview, codingagent.ReviewDisposition{
		IssueID: "T1-r1", Action: "fixed", Reason: "已补测试",
	}, 2) {
		t.Fatal("disposition was not recorded")
	}
	entries := h.codingReviewLedgerEntries(userID)
	if len(entries) != 1 || len(entries[0].Disposition) != 1 {
		t.Fatalf("entries after disposition = %+v", entries)
	}
	d := entries[0].Disposition[0]
	if d.Action != codingagent.ReviewDispositionFix || d.ByTurn != 2 || d.Reason != "已补测试" {
		t.Fatalf("disposition = %+v", d)
	}
	if sum := h.codingReviewLedgerSummary(userID); sum.UnresolvedIssues != 0 || sum.IssuesAdopted != 1 {
		t.Fatalf("summary after disposition = %+v", sum)
	}
	if h.recordCodingReviewDisposition(userID, "", "", codingagent.ReviewDisposition{IssueID: "T1-r1", Action: "adopt"}, 3) {
		t.Fatal("an empty task/trigger selector must be rejected")
	}
	if h.recordCodingReviewDisposition(userID, "T1", codingagent.ReviewTriggerFinalReview, codingagent.ReviewDisposition{
		IssueID: "unknown", Action: "adopt",
	}, 3) {
		t.Fatal("unknown issue id must be rejected")
	}
	if h.recordCodingReviewDisposition(userID, "T1", codingagent.ReviewTriggerFinalReview, codingagent.ReviewDisposition{
		IssueID: "T1-r1", Action: "reject",
	}, 3) {
		t.Fatal("reject without a reason must be rejected")
	}
}
func TestFallbackOwnerIDPrefersPolicyOwner(t *testing.T) {
	runner := &SubAgentTaskRunner{loopCtx: &LoopContext{
		UserID:  "user-owner",
		Runtime: RuntimeContext{PolicyOwnerID: "policy-owner"},
	}}
	if got := runner.fallbackOwnerID(); got != "policy-owner" {
		t.Fatalf("fallback owner = %q, want policy owner", got)
	}
	runner.loopCtx.Runtime.PolicyOwnerID = ""
	if got := runner.fallbackOwnerID(); got != "user-owner" {
		t.Fatalf("fallback owner = %q, want user owner", got)
	}
}

func TestRunCodingPlanCoverageRewriteUsesPlanModelAndPreservesSteps(t *testing.T) {
	prevModel := codingPlanCoverageRewriteModelCall
	prevRewrite := codingPlanCoverageRewrite
	t.Cleanup(func() {
		codingPlanCoverageRewriteModelCall = prevModel
		codingPlanCoverageRewrite = prevRewrite
	})
	codingPlanCoverageRewrite = nil
	tasks := coverageTestTasks()
	planMarkdown := formatCodingWorkbenchPlanMarkdown("实现导出按钮，导出失败要提示", tasks)
	feedback := codingPlanCoverageFeedback([]codingPlanCoverageItem{{Requirement: "导出失败要提示", Gap: "缺少错误提示"}})
	gotFeedback := ""
	codingPlanCoverageRewriteModelCall = func(_ *IMMessageHandler, _, goal, _, plan, fb string) string {
		if !strings.Contains(plan, "实现导出") || !strings.Contains(goal, "导出失败要提示") {
			t.Errorf("rewrite payload goal=%q plan=%q", goal, plan)
		}
		gotFeedback = fb
		return `{"steps":[{"title":"实现导出","description":"加导出按钮","kind":"implement","files":["export.go"]},{"title":"验证导出","description":"跑测试","kind":"verify","files":["export_test.go"]},{"title":"补充错误提示","description":"导出失败时给出提示","kind":"implement","files":["export.go"]}]}`
	}
	revised, ok, _ := runCodingPlanCoverageRewrite(&IMMessageHandler{}, "coverage-rewrite-user", "实现导出按钮，导出失败要提示", "", planMarkdown, feedback, tasks)
	if !ok || len(revised) != 3 || gotFeedback != feedback {
		t.Fatalf("coverage rewrite ok=%v tasks=%d feedback=%q", ok, len(revised), gotFeedback)
	}
	dropped := false
	codingPlanCoverageRewriteModelCall = func(_ *IMMessageHandler, _, _, _, _, _ string) string {
		return `{"steps":[{"title":"实现导出","description":"加导出按钮","kind":"implement"},{"title":"补充错误提示","description":"导出失败时给出提示","kind":"implement"}]}`
	}
	if same, ok, _ := runCodingPlanCoverageRewrite(&IMMessageHandler{}, "coverage-rewrite-user", "实现导出按钮，导出失败要提示", "", planMarkdown, feedback, tasks); ok {
		dropped = true
		_ = same
	}
	if dropped {
		t.Fatal("rewrite that drops an existing step must be rejected")
	}
}

func TestCodingReviewParseStopReasonClassifiesUnparsedAnswers(t *testing.T) {
	cases := []struct{ raw, stop, want string }{
		{"", codingagent.ReviewStopReasonTimeout, codingagent.ReviewStopReasonTimeout},
		{"partial text", codingagent.ReviewStopReasonTimeout, codingagent.ReviewStopReasonTimeout},
		{"", codingagent.ReviewStopReasonEmptyResponse, codingagent.ReviewStopReasonEmptyResponse},
		{"not json", "", codingagent.ReviewStopReasonParseFailed},
		{"{\"verdict\":\"maybe\"}", "", codingagent.ReviewStopReasonParseFailed},
		{"", "", codingagent.ReviewStopReasonEmptyResponse},
	}
	for _, tc := range cases {
		if got := codingReviewParseStopReason(tc.raw, tc.stop); got != tc.want {
			t.Errorf("parseStopReason(raw=%q stop=%q) = %q, want %q", tc.raw, tc.stop, got, tc.want)
		}
	}
}

func TestCodingLightweightHardCallEmptyContentRecordsEmptyResponse(t *testing.T) {
	stub := codingAdvisorStubServer(t, "", 0)
	h := &IMMessageHandler{client: stub.server.Client()}
	cfg := corelib.MaclawLLMConfig{URL: stub.server.URL, Model: "review-model", Protocol: "openai"}
	raw, _, stop := h.callLightweightLLMWithAttemptsCtxUsageHard(context.Background(), cfg, "sys", "user", 5, 1)
	if strings.TrimSpace(raw) != "" || stop != codingagent.ReviewStopReasonEmptyResponse {
		t.Fatalf("empty provider content = raw %q stop %q, want empty_response", raw, stop)
	}
}

func TestCodingLightweightHardCallTimeoutDoesNotRetry(t *testing.T) {
	// A response slower than the per-call wall clock: the first attempt times
	// out, and the hard budget must be honored instead of being retried into
	// twice its documented length (20s/45s caps would become 40s/90s).
	stub := codingAdvisorStubServer(t, "迟到的回答", 3*time.Second)
	h := &IMMessageHandler{client: stub.server.Client()}
	cfg := corelib.MaclawLLMConfig{URL: stub.server.URL, Model: "review-model", Protocol: "openai"}
	start := time.Now()
	raw, _, stop := h.callLightweightLLMWithAttemptsCtxUsageHard(context.Background(), cfg, "sys", "user", 1, 3)
	if strings.TrimSpace(raw) != "" || stop != codingagent.ReviewStopReasonTimeout {
		t.Fatalf("hard timeout = raw %q stop %q, want timeout", raw, stop)
	}
	if bodies := stub.requestBodies(); len(bodies) != 1 {
		t.Fatalf("hard timeout sent %d requests, want 1 (no retry past the wall clock)", len(bodies))
	}
	if elapsed := time.Since(start); elapsed > 2500*time.Millisecond {
		t.Fatalf("hard timeout took %s, want the 1s wall clock honored without retry", elapsed)
	}
}

func TestCodingFinalReviewRecordsParseFailedAndEmptyResponse(t *testing.T) {
	cases := []struct{ name, content, wantStop string }{
		{"unparsed answer", "not json", codingagent.ReviewStopReasonParseFailed},
		{"empty answer", "", codingagent.ReviewStopReasonEmptyResponse},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stub := codingAdvisorStubServer(t, tc.content, 0)
			cb := codingAdvisorTestCallbacks(t, stub, "review-model")
			h := cb.subagent.handler
			t.Cleanup(h.resetCodingReviewBudgets)
			userID := cb.codingAdvisorOwnerID()
			job := &codingFinalReviewJob{
				handler: h,
				userID:  userID,
				cfg:     corelib.MaclawLLMConfig{URL: stub.server.URL, Model: "review-model", Protocol: "openai"},
				layer:   "task",
				entry: codingagent.ReviewLedgerEntry{
					TaskID:        codingAdvisorTaskLabel(cb),
					Trigger:       codingagent.ReviewTriggerFinalReview,
					ReviewerRole:  codingModelRoleReview,
					ReviewerModel: "review-model",
					Verdict:       codingagent.ReviewVerdictUnreviewed,
				},
				materials:  "Task:\n修复保存崩溃",
				timeoutSec: codingFinalReviewTimeoutSec,
			}
			job.run()
			entries := h.codingReviewLedgerEntries(userID)
			if len(entries) == 0 {
				t.Fatal("no final review ledger entry recorded")
			}
			last := entries[len(entries)-1]
			if last.Trigger != codingagent.ReviewTriggerFinalReview || last.Verdict != codingagent.ReviewVerdictUnreviewed || last.StopReason != tc.wantStop {
				t.Fatalf("final review unreviewed ledger = %+v, want stop %q", last, tc.wantStop)
			}
		})
	}
}
