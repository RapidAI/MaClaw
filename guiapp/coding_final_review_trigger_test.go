package guiapp

import (
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

func TestCodingFinalReviewDecisionForTriggersAndSkips(t *testing.T) {
	defaultTriggers := corelib.CodingFinalReviewValidTriggers()
	twoFiles := func(names ...string) *CodingSubAgentResult {
		return &CodingSubAgentResult{Status: TaskExecPassed, FilesModified: names}
	}
	smallSingle := &CodingSubAgentResult{
		Status:        TaskExecPassed,
		FilesModified: []string{"a.go"},
		DiffStat: &SubAgentDiffStat{FilesChanged: 1, FileStats: []SubAgentFileDiffStat{
			{Path: "a.go", Insertions: 10, Deletions: 5, HasCounts: true},
		}},
	}
	smallSingleDiff := &SubAgentDiffStat{FilesChanged: 1, FileStats: []SubAgentFileDiffStat{
		{Path: "a.go", Insertions: 10, Deletions: 5, HasCounts: true},
	}}
	bigSingle := &CodingSubAgentResult{
		Status:        TaskExecPassed,
		FilesModified: []string{"a.go"},
		DiffStat: &SubAgentDiffStat{FilesChanged: 1, FileStats: []SubAgentFileDiffStat{
			{Path: "a.go", Insertions: 20, Deletions: 5, HasCounts: true},
		}},
	}
	cases := []struct {
		name     string
		task     *TaskItem
		result   *CodingSubAgentResult
		triggers []string
		wantTrig string
		wantSkip string
	}{
		{"no changed files", &TaskItem{Title: "改接口"}, &CodingSubAgentResult{Status: TaskExecPassed}, defaultTriggers, "", "no_diff"},
		{"duplicate paths count once", &TaskItem{Title: "实现功能"}, &CodingSubAgentResult{Status: TaskExecPassed, FilesModified: []string{"a.go"}, FilesCreated: []string{"a.go"}, DiffStat: smallSingleDiff}, defaultTriggers, "", "single_file_small"},
		{"multi file", &TaskItem{Title: "实现导出"}, twoFiles("a.go", "b.go"), defaultTriggers, "multi_file", ""},
		{"multi file wins in canonical order", &TaskItem{Title: "修复崩溃", Description: "改两个文件"}, twoFiles("a.go", "b.go"), defaultTriggers, "multi_file", ""},
		{"bugfix large single file", &TaskItem{Title: "修复登录崩溃"}, bigSingle, defaultTriggers, "bugfix", ""},
		{"bugfix english", &TaskItem{Title: "Fix parser crash"}, bigSingle, defaultTriggers, "bugfix", ""},
		{"bugfix disabled by triggers", &TaskItem{Title: "修复登录崩溃"}, bigSingle, []string{corelib.CodingFinalReviewTriggerMultiFile}, "", "no_trigger"},
		{"single file small skip", &TaskItem{Title: "修复登录崩溃"}, smallSingle, defaultTriggers, "", "single_file_small"},
		{"single file unknown counts", &TaskItem{Title: "实现功能"}, &CodingSubAgentResult{Status: TaskExecPassed, FilesModified: []string{"a.go"}, DiffStat: &SubAgentDiffStat{FilesChanged: 1, FileStats: []SubAgentFileDiffStat{{Path: "a.go"}}}}, defaultTriggers, "", "no_trigger"},
		{"no trigger", &TaskItem{Title: "调整布局", Description: "改个名字"}, bigSingle, defaultTriggers, "", "no_trigger"},
		{"requirement multi from list", &TaskItem{Title: "实现导出", Description: "需要：\n- 导出 CSV\n- 导出 JSON"}, bigSingle, defaultTriggers, "requirement_multi", ""},
		{"requirement multi from acceptance", &TaskItem{Title: "实现导出", Description: "改导出", AcceptanceCriteria: []string{"CSV 可下载", "JSON 可下载"}}, bigSingle, defaultTriggers, "requirement_multi", ""},
		{"docs only skip", &TaskItem{Title: "修复文档"}, twoFiles("README.md", "docs/guide.md"), defaultTriggers, "", "docs_only"},
		{"read only inquiry", &TaskItem{Title: "这是哪", RequestKind: codingRequestInquiry}, twoFiles("a.go", "b.go"), defaultTriggers, "", "read_only"},
		{"read only review kind", &TaskItem{Title: "复核改动", Kind: "review"}, twoFiles("a.go", "b.go"), defaultTriggers, "", "read_only"},
		{"read only verify kind", &TaskItem{Title: "跑验证", Kind: "verify"}, twoFiles("a.go", "b.go"), defaultTriggers, "", "read_only"},
		{"user opt out zh", &TaskItem{Title: "重构导出", Description: "改完就行，不用复核"}, twoFiles("a.go", "b.go"), defaultTriggers, "", "user_opt_out"},
		{"user opt out en", &TaskItem{Title: "Refactor export", Description: "Please skip review for this one"}, twoFiles("a.go", "b.go"), defaultTriggers, "", "user_opt_out"},
		{"trigger subset only", &TaskItem{Title: "修复登录崩溃"}, bigSingle, []string{corelib.CodingFinalReviewTriggerMultiFile}, "", "no_trigger"},
		{"stat-only deleted file triggers bugfix", &TaskItem{Title: "修复旧模块崩溃"}, &CodingSubAgentResult{Status: TaskExecPassed, DiffStat: &SubAgentDiffStat{FilesChanged: 1, FileStats: []SubAgentFileDiffStat{{Path: "legacy.go", Deletions: 30, Deleted: true, HasCounts: true}}}}, defaultTriggers, "bugfix", ""},
		{"stat-only two files trigger multi_file", &TaskItem{Title: "调整布局"}, &CodingSubAgentResult{Status: TaskExecPassed, DiffStat: &SubAgentDiffStat{FilesChanged: 2, FileStats: []SubAgentFileDiffStat{{Path: "a.go", HasCounts: true}, {Path: "b.go", HasCounts: true}}}}, defaultTriggers, "multi_file", ""},
		{"diff stat adds a second file so not single_file_small", &TaskItem{Title: "实现功能"}, &CodingSubAgentResult{Status: TaskExecPassed, FilesModified: []string{"a.go"}, DiffStat: &SubAgentDiffStat{FilesChanged: 2, FileStats: []SubAgentFileDiffStat{{Path: "a.go", Insertions: 10, Deletions: 5, HasCounts: true}, {Path: "b.go", Insertions: 1, HasCounts: true}}}}, defaultTriggers, "multi_file", ""},
		{"same file in diff stat with another path form counts once", &TaskItem{Title: "实现功能"}, &CodingSubAgentResult{Status: TaskExecPassed, FilesModified: []string{"a.go"}, DiffStat: &SubAgentDiffStat{FilesChanged: 1, FileStats: []SubAgentFileDiffStat{{Path: "/proj/a.go", Insertions: 10, Deletions: 5, HasCounts: true}}}}, defaultTriggers, "", "single_file_small"},
		{"large single file code change triggers review", &TaskItem{Title: "继续提升vulkan推理性能", Description: "优化算子融合"}, &CodingSubAgentResult{Status: TaskExecPassed, FilesModified: []string{"src/backend/vulkan.rs"}, DiffStat: &SubAgentDiffStat{FilesChanged: 1, FileStats: []SubAgentFileDiffStat{{Path: "src/backend/vulkan.rs", Insertions: 75, Deletions: 25, HasCounts: true}}}}, defaultTriggers, "large_single_file", ""},
		{"large single file docs change still skipped", &TaskItem{Title: "补充性能文档"}, &CodingSubAgentResult{Status: TaskExecPassed, FilesModified: []string{"docs/perf.md"}, DiffStat: &SubAgentDiffStat{FilesChanged: 1, FileStats: []SubAgentFileDiffStat{{Path: "docs/perf.md", Insertions: 120, Deletions: 10, HasCounts: true}}}}, defaultTriggers, "", "docs_only"},
		{"large single file skipped when multi_file trigger disabled", &TaskItem{Title: "优化算子"}, &CodingSubAgentResult{Status: TaskExecPassed, FilesModified: []string{"src/backend/vulkan.rs"}, DiffStat: &SubAgentDiffStat{FilesChanged: 1, FileStats: []SubAgentFileDiffStat{{Path: "src/backend/vulkan.rs", Insertions: 90, Deletions: 10, HasCounts: true}}}}, []string{corelib.CodingFinalReviewTriggerBugfix}, "", "no_trigger"},
	}
	for _, tc := range cases {
		got := codingFinalReviewDecisionFor(tc.task, tc.result, tc.triggers)
		if got.Trigger != tc.wantTrig || got.SkipReason != tc.wantSkip {
			t.Errorf("%s: decision = %+v, want trigger=%q skip=%q", tc.name, got, tc.wantTrig, tc.wantSkip)
		}
	}
}

func TestCodingFinalReviewRespectsSwitchSkipRulesAndPerTurnCap(t *testing.T) {
	prevLaunch := codingFinalReviewLaunch
	launched := 0
	codingFinalReviewLaunch = func(job *codingFinalReviewJob) { launched++ }
	t.Cleanup(func() { codingFinalReviewLaunch = prevLaunch })

	app := newTaskLLMTestApp(t)
	h := &IMMessageHandler{app: app}
	runner := func() *SubAgentTaskRunner {
		return &SubAgentTaskRunner{handler: h, loopCtx: &LoopContext{UserID: "u-final-review"}}
	}
	task := &TaskItem{DisplayNumber: 1, Title: "实现导出", Description: "改两个文件"}
	multi := &CodingSubAgentResult{Status: TaskExecPassed, FilesModified: []string{"a.go", "b.go"}, Summary: "done"}

	// Default-on, but skipped automatically when coding and review use the same model.
	runner().maybeRunCodingFinalReview(task, multi)
	if launched != 0 {
		t.Fatalf("same-model final review launched %d, want 0", launched)
	}
	// Configure distinct review and coding models so final review can run.
	saveCodingProfiles(t, app,
		corelib.MaclawLLMProfile{ProviderID: "local", Model: "review-model"},
		corelib.MaclawLLMProfile{ProviderID: "local", Model: "coding-model"},
	)
	// Explicit opt-out disables final review even with distinct models.
	if _, err := app.PatchConfigFields(map[string]interface{}{"coding_final_review_enabled": false}); err != nil {
		t.Fatalf("disable final review: %v", err)
	}
	runner().maybeRunCodingFinalReview(task, multi)
	if launched != 0 {
		t.Fatalf("opted-out final review launched %d, want 0", launched)
	}
	if _, err := app.PatchConfigFields(map[string]interface{}{"coding_final_review_enabled": true}); err != nil {
		t.Fatalf("enable final review: %v", err)
	}
	// Skip rules still apply when the switch is on.
	runner().maybeRunCodingFinalReview(&TaskItem{DisplayNumber: 2, Title: "查询代码", RequestKind: codingRequestInquiry}, multi)
	runner().maybeRunCodingFinalReview(&TaskItem{DisplayNumber: 3, Title: "更新文档"}, &CodingSubAgentResult{Status: TaskExecPassed, FilesModified: []string{"README.md", "docs/a.md"}})
	runner().maybeRunCodingFinalReview(&TaskItem{DisplayNumber: 4, Title: "重构导出", Description: "无需复核"}, multi)
	if launched != 0 {
		t.Fatalf("skip rules launched %d reviews, want 0", launched)
	}
	// A matching turn launches one review and the default per-turn cap is 1.
	r := runner()
	r.maybeRunCodingFinalReview(task, multi)
	r.maybeRunCodingFinalReview(task, multi)
	if launched != 1 {
		t.Fatalf("launched %d reviews in one turn, want 1 (default cap)", launched)
	}
	// Raising the cap lets a fresh turn launch up to 2.
	if _, err := app.PatchConfigFields(map[string]interface{}{"coding_final_review_max_per_turn": 2}); err != nil {
		t.Fatalf("raise cap: %v", err)
	}
	r2 := runner()
	r2.maybeRunCodingFinalReview(task, multi)
	r2.maybeRunCodingFinalReview(task, multi)
	r2.maybeRunCodingFinalReview(task, multi)
	if launched != 3 {
		t.Fatalf("launched %d total reviews, want 3 after cap=2", launched)
	}
}

func TestPatchConfigFieldsValidatesCodingFinalReviewTriggersAndCap(t *testing.T) {
	app := newProjectSearchTestApp(t)

	cfg, err := app.PatchConfigFields(map[string]interface{}{"coding_final_review_triggers": " Bugfix , multi_file,bugfix "})
	if err != nil {
		t.Fatalf("valid triggers: %v", err)
	}
	if got := strings.Join(cfg.CodingFinalReviewTriggerList(), ","); got != "multi_file,bugfix" {
		t.Fatalf("normalized triggers = %q, want multi_file,bugfix", got)
	}
	for _, bad := range []interface{}{"nope", "", " , ", "bugfix,unknown"} {
		if _, err := app.PatchConfigFields(map[string]interface{}{"coding_final_review_triggers": bad}); err == nil {
			t.Fatalf("triggers %v must be rejected", bad)
		}
	}
	if _, err := app.PatchConfigFields(map[string]interface{}{"coding_final_review_triggers": 7}); err == nil {
		t.Fatal("non-string triggers must be rejected")
	}
	cfg, err = app.PatchConfigFields(map[string]interface{}{"coding_final_review_max_per_turn": 2})
	if err != nil {
		t.Fatalf("valid cap: %v", err)
	}
	if got := cfg.CodingFinalReviewMaxPerTurnValue(); got != 2 {
		t.Fatalf("cap = %d, want 2", got)
	}
	for _, bad := range []interface{}{0, -1, 11} {
		if _, err := app.PatchConfigFields(map[string]interface{}{"coding_final_review_max_per_turn": bad}); err == nil {
			t.Fatalf("cap %v must be rejected", bad)
		}
	}
	if _, err := app.PatchConfigFields(map[string]interface{}{"coding_final_review_max_per_turn": "two"}); err == nil {
		t.Fatal("non-number cap must be rejected")
	}
	// Rejected patches leave the stored values untouched.
	reloaded, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if got := strings.Join(reloaded.CodingFinalReviewTriggerList(), ","); got != "multi_file,bugfix" {
		t.Fatalf("rejected patch changed triggers to %q", got)
	}
	if got := reloaded.CodingFinalReviewMaxPerTurnValue(); got != 2 {
		t.Fatalf("rejected patch changed cap to %d, want 2", got)
	}
}

func TestReserveFinalReviewSlotIsConcurrencySafe(t *testing.T) {
	r := &SubAgentTaskRunner{}
	var wg sync.WaitGroup
	var admitted int32
	for i := 0; i < 24; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if r.reserveFinalReviewSlot(3) {
				atomic.AddInt32(&admitted, 1)
			}
		}()
	}
	wg.Wait()
	if admitted != 3 {
		t.Fatalf("admitted %d, want 3", admitted)
	}
}

func TestHandlerMaybeRunCodingFinalReviewUsesReviewModelAndLimiter(t *testing.T) {
	prevLaunch := codingFinalReviewLaunch
	var jobs []*codingFinalReviewJob
	codingFinalReviewLaunch = func(job *codingFinalReviewJob) { jobs = append(jobs, job) }
	t.Cleanup(func() { codingFinalReviewLaunch = prevLaunch })

	app := newTaskLLMTestApp(t)
	saveCodingProfiles(t, app,
		corelib.MaclawLLMProfile{ProviderID: "local", Model: "review-model"},
		corelib.MaclawLLMProfile{ProviderID: "local", Model: "coding-model"},
	)
	if _, err := app.PatchConfigFields(map[string]interface{}{"coding_final_review_enabled": true}); err != nil {
		t.Fatalf("enable final review: %v", err)
	}
	h := &IMMessageHandler{app: app}
	limiter := &codingFinalReviewTurnLimiter{}

	// Large single-file optimization (e.g. Vulkan backend rewrite) triggers final review on the review model.
	largeSingle := &CodingSubAgentResult{
		Status:        TaskExecPassed,
		FilesModified: []string{"src/backend/vulkan.rs"},
		Summary:       "fused matvec kernel",
		DiffStat: &SubAgentDiffStat{
			FilesChanged: 1,
			FileStats:    []SubAgentFileDiffStat{{Path: "src/backend/vulkan.rs", Insertions: 85, Deletions: 15, HasCounts: true}},
		},
	}
	task := &TaskItem{Index: 1, Title: "继续提升vulkan推理性能", Description: "优化算子融合"}
	if ok := h.maybeRunCodingFinalReview("u-pure-coding", task, largeSingle, limiter); !ok {
		t.Fatal("expected large single-file pure-coding result to launch final review")
	}
	if len(jobs) != 1 {
		t.Fatalf("launched %d jobs, want 1", len(jobs))
	}
	if jobs[0].cfg.Model != "review-model" || jobs[0].entry.ReviewerModel != "review-model" || jobs[0].entry.TaskID != "T1" {
		t.Fatalf("unexpected final review job: model=%q reviewer=%q task=%q", jobs[0].cfg.Model, jobs[0].entry.ReviewerModel, jobs[0].entry.TaskID)
	}
	// Second call in the same turn is capped by the shared limiter (default cap=1).
	if ok := h.maybeRunCodingFinalReview("u-pure-coding", task, largeSingle, limiter); ok {
		t.Fatal("second call in the same turn must be capped by limiter")
	}
	if limiter.count() != 1 {
		t.Fatalf("limiter count = %d, want 1", limiter.count())
	}
}
