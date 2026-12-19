package cloudagent

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/codingagent"
)

func TestCloudOutputReviewSwitchDefaultsOff(t *testing.T) {
	cases := []struct {
		value string
		want  bool
	}{
		{"", false}, {"off", false}, {"0", false}, {"false", false},
		{"on", true}, {"1", true}, {"TRUE", true}, {" yes ", true},
	}
	for _, tc := range cases {
		t.Setenv(cloudOutputReviewEnv, tc.value)
		if got := cloudOutputReviewEnabled(); got != tc.want {
			t.Fatalf("MACLAW_CLOUD_OUTPUT_REVIEW=%q enabled=%t, want %t", tc.value, got, tc.want)
		}
	}
}

func TestCloudOutputReviewContextCarriesMaterials(t *testing.T) {
	in := cloudOutputReviewInput{
		Goal:      "做一个页面并导出 PDF",
		PlanText:  "T1 搭骨架\nT2 导出 PDF",
		FinalText: "已实现并测试通过。",
		Created:   []string{"src/app.tsx"},
		Modified:  []string{"src/export.ts"},
		Changes: []codingagent.FinalAnswerFileChangeFact{
			{Path: "src/app.tsx", Created: true, Added: 40, HasCounts: true},
			{Path: "src/export.ts", Added: 5, Removed: 2, HasCounts: true},
		},
		Verification: []codingagent.FinalAnswerVerificationFact{
			{Command: "go test ./...", Succeeded: true, AfterFinalEdit: true},
			{Command: "npm test", Succeeded: false, AfterFinalEdit: false},
		},
	}
	got := cloudOutputReviewContext(in)
	for _, want := range []string{
		"用户请求：", "做一个页面并导出 PDF",
		"执行计划：", "T1 搭骨架",
		"本轮答复摘要：", "已实现并测试通过。",
		"改动文件：", "- 新建 src/app.tsx", "- 修改 src/export.ts",
		"Diff 概览：", "(+40 -0)", "(+5 -2)",
		"验证命令（宿主实测）：", "[通过] go test ./...", "[失败，但早于最终修改] npm test",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("review context missing %q:\n%s", want, got)
		}
	}
}

func TestCloudOutputReviewContextBoundsMaterials(t *testing.T) {
	in := cloudOutputReviewInput{Goal: "实现大批量导出"}
	for i := 0; i < 120; i++ {
		in.Created = append(in.Created, "src/"+strings.Repeat("very-long-directory-name/", 8)+"file-"+strings.Repeat("x", 200)+".tsx")
		in.Modified = append(in.Modified, "src/mod-"+strings.Repeat("y", 400)+".go")
		in.Changes = append(in.Changes, codingagent.FinalAnswerFileChangeFact{Path: "src/change-" + strings.Repeat("z", 400) + ".go", HasCounts: true, Added: 1})
		in.Verification = append(in.Verification, codingagent.FinalAnswerVerificationFact{Command: "go test ./" + strings.Repeat("a", 500), Succeeded: true, AfterFinalEdit: true})
	}
	got := cloudOutputReviewContext(in)
	if !strings.Contains(got, "（其余文件省略）") || !strings.Contains(got, "（其余验证省略）") {
		t.Fatalf("bounded context must mark omitted rows:\n%s", got)
	}
	if n := strings.Count(got, "- 新建 "); n > cloudOutputReviewMaxFileRows {
		t.Fatalf("created rows = %d, want <= %d", n, cloudOutputReviewMaxFileRows)
	}
	if n := strings.Count(got, "- [通过] "); n > cloudOutputReviewMaxVerifyRows {
		t.Fatalf("verification rows = %d, want <= %d", n, cloudOutputReviewMaxVerifyRows)
	}
	if strings.Contains(got, strings.Repeat("a", cloudOutputReviewMaxCommandRunes+10)) {
		t.Fatal("an overlong verification command was not clipped")
	}
	if strings.Contains(got, strings.Repeat("z", cloudOutputReviewMaxPathRunes+10)) {
		t.Fatal("an overlong change path was not clipped")
	}
}

func TestCloudOutputReviewSameModelNote(t *testing.T) {
	if got := cloudOutputReviewSameModelNote("materials", false); got != "materials" {
		t.Fatalf("independent review context changed: %q", got)
	}
	got := cloudOutputReviewSameModelNote("materials", true)
	if !strings.Contains(got, "单槽回落的自审") || !strings.Contains(got, "不计独立复核") {
		t.Fatalf("same-model note missing: %q", got)
	}
}

func TestCloudOutputReviewSkipsWhenNoFilesChanged(t *testing.T) {
	if reason := cloudOutputReviewSkipReason(cloudOutputReviewInput{Goal: "只回答问题"}); reason != "no_files_changed" {
		t.Fatalf("skip reason = %q", reason)
	}
	if reason := cloudOutputReviewSkipReason(cloudOutputReviewInput{Modified: []string{"a.go"}}); reason != "" {
		t.Fatalf("skip reason for a changed file = %q", reason)
	}
	// A host file-change fact the explicit list missed still counts.
	if reason := cloudOutputReviewSkipReason(cloudOutputReviewInput{
		Changes: []codingagent.FinalAnswerFileChangeFact{{Path: "src/b.ts"}},
	}); reason != "" {
		t.Fatalf("skip reason for a change fact = %q", reason)
	}
}

func captureCloudOutputReview(t *testing.T) *struct {
	childID string
	task    string
	context string
	policy  codingagent.ToolPolicy
} {
	t.Helper()
	previous := cloudOutputReviewLaunch
	captured := &struct {
		childID string
		task    string
		context string
		policy  codingagent.ToolPolicy
	}{}
	cloudOutputReviewLaunch = func(rt *Runtime, inst *instance, taskID, requestID, childID string, policy codingagent.ToolPolicy, task, contextText string) {
		captured.childID = childID
		captured.task = task
		captured.context = contextText
		captured.policy = policy
	}
	t.Cleanup(func() { cloudOutputReviewLaunch = previous })
	return captured
}

func TestMaybeLaunchCloudOutputReviewAdmitsReviewerChild(t *testing.T) {
	t.Setenv(cloudOutputReviewEnv, "on")
	rt := openRuntime(t)
	spec := putCoding(t, rt, "http://127.0.0.1:9")
	if err := rt.SaveLLM(spec.ID, CustomLLM{
		URL: "https://review.example/v1", Key: "k-review", Model: "review-model", Label: "review-provider",
		CodingImplement: &CustomLLM{
			URL: "https://impl.example/v1", Key: "k-impl", Model: "implement-model", Label: "implement-provider",
		},
	}); err != nil {
		t.Fatal(err)
	}
	inst, err := rt.instance(spec.ID)
	if err != nil {
		t.Fatal(err)
	}
	captured := captureCloudOutputReview(t)
	const taskID = "task_review"
	ok := rt.maybeLaunchCloudOutputReview(inst, taskID, "req_1", cloudOutputReviewInput{
		Goal:      "做一个页面",
		PlanText:  "T1 搭骨架",
		FinalText: "完成。",
		Modified:  []string{"src/app.tsx"},
	})
	if !ok {
		t.Fatal("an eligible finished turn did not admit an output reviewer")
	}
	if !strings.HasPrefix(captured.childID, "cor_") {
		t.Fatalf("child id = %q", captured.childID)
	}
	if captured.task != cloudOutputReviewTaskText {
		t.Fatalf("child task = %q", captured.task)
	}
	if !strings.Contains(captured.task, "只读复核") {
		t.Fatalf("child task must ask for a read-only review: %q", captured.task)
	}
	if !strings.Contains(captured.context, "做一个页面") || !strings.Contains(captured.context, "src/app.tsx") {
		t.Fatalf("child context missing materials: %q", captured.context)
	}
	if strings.Contains(captured.context, "单槽回落的自审") {
		t.Fatalf("two-slot instance must not be marked same-model: %q", captured.context)
	}
	if captured.policy.Allows("write_file") || !captured.policy.Allows("read_file") {
		t.Fatalf("reviewer policy = %+v", captured.policy)
	}
	var role, status string
	if err := inst.book.db.QueryRow("SELECT role, status FROM child_results WHERE child_id = ?", captured.childID).Scan(&role, &status); err != nil {
		t.Fatal(err)
	}
	if role != string(codingagent.RoleReviewer) || status != "admitted" {
		t.Fatalf("child row role=%q status=%q", role, status)
	}
	// While the child still runs, the next turn must not consume it as a
	// finished conclusion.
	if pending, err := inst.book.childPending(taskID); err != nil || len(pending) != 0 {
		t.Fatalf("running review handed to the next turn: %+v err=%v", pending, err)
	}
}

func TestMaybeLaunchCloudOutputReviewSameModelFallback(t *testing.T) {
	t.Setenv(cloudOutputReviewEnv, "on")
	rt := openRuntime(t)
	spec := putCoding(t, rt, "http://127.0.0.1:9")
	// Single-slot instance: no implement row, review serves every phase.
	if err := rt.SaveLLM(spec.ID, CustomLLM{
		URL: "https://same.example/v1", Key: "k", Model: "same-model", Label: "same-provider",
	}); err != nil {
		t.Fatal(err)
	}
	inst, err := rt.instance(spec.ID)
	if err != nil {
		t.Fatal(err)
	}
	captured := captureCloudOutputReview(t)
	if !rt.maybeLaunchCloudOutputReview(inst, "task_same", "req_same", cloudOutputReviewInput{
		Goal: "改一处", Created: []string{"src/a.ts"},
	}) {
		t.Fatal("single-slot fallback must still run the review")
	}
	if !strings.Contains(captured.context, "单槽回落的自审") {
		t.Fatalf("single-slot review must be marked self-check: %q", captured.context)
	}
}

func TestMaybeLaunchCloudOutputReviewGateOffAndNoFiles(t *testing.T) {
	rt := openRuntime(t)
	spec := putCoding(t, rt, "http://127.0.0.1:9")
	if err := rt.SaveLLM(spec.ID, CustomLLM{
		URL: "https://review.example/v1", Key: "k", Model: "review-model", Label: "review-provider",
	}); err != nil {
		t.Fatal(err)
	}
	inst, err := rt.instance(spec.ID)
	if err != nil {
		t.Fatal(err)
	}
	captured := captureCloudOutputReview(t)
	in := cloudOutputReviewInput{Goal: "做一个页面", Modified: []string{"src/a.ts"}}
	t.Setenv(cloudOutputReviewEnv, "")
	if rt.maybeLaunchCloudOutputReview(inst, "task_off", "req_off", in) {
		t.Fatal("default-off gate admitted a review")
	}
	t.Setenv(cloudOutputReviewEnv, "on")
	if rt.maybeLaunchCloudOutputReview(inst, "task_none", "req_none", cloudOutputReviewInput{Goal: "只回答"}) {
		t.Fatal("a turn without file changes admitted a review")
	}
	if captured.childID != "" {
		t.Fatalf("skipped calls still launched: %+v", captured)
	}
}
