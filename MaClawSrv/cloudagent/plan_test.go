package cloudagent

import (
	"encoding/json"
	"strings"
	"testing"
)

func testBook(t *testing.T) *book {
	t.Helper()
	b, err := openBook(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close() })
	return b
}

// A bare send carries no task id, and the pending gate is exactly the
// state where no turn is running — planPendingTask is the only lookup
// that can still route the gate answer to the task that parked it.
func TestPlanPendingTaskRoutesBareGateAnswer(t *testing.T) {
	b := testBook(t)
	if got := b.planPendingTask(); got != "" {
		t.Fatalf("empty book pending task = %q", got)
	}
	rec := &planRecord{
		State:   planStatePending,
		Request: "做一个页面",
		Steps:   []planStep{{Index: 1, Title: "搭骨架", Status: "pending"}},
	}
	if err := b.planSave("task_a", rec); err != nil {
		t.Fatal(err)
	}
	if err := b.planSave("task_b", &planRecord{State: planStateDone, Request: "旧任务"}); err != nil {
		t.Fatal(err)
	}
	if got := b.planPendingTask(); got != "task_a" {
		t.Fatalf("pending task = %q, want task_a", got)
	}
	rec.State = planStateApproved
	if err := b.planSave("task_a", rec); err != nil {
		t.Fatal(err)
	}
	if got := b.planPendingTask(); got != "" {
		t.Fatalf("decided plan still pending: %q", got)
	}
}

// A finished turn must not leave a stale pending row in a done plan: the
// running step passes and the untouched tail is skipped, not parked.
func TestSettlePlanSkipsUntouchedTail(t *testing.T) {
	b := testBook(t)
	rec := &planRecord{
		State: planStateRunning,
		Steps: []planStep{
			{Index: 1, Title: "一步", Status: "passed"},
			{Index: 2, Title: "二步", Status: "running"},
			{Index: 3, Title: "三步", Status: "pending"},
		},
	}
	if err := b.planSave("task_1", rec); err != nil {
		t.Fatal(err)
	}
	rt := &Runtime{}
	inst := &instance{book: b, meta: Spec{ID: "cag_t"}}
	rt.settlePlan(inst, "task_1", "req_1", false)

	got := b.planLoadOrNil("task_1")
	if got == nil || got.State != planStateDone {
		t.Fatalf("state = %+v", got)
	}
	want := []string{"passed", "passed", "skipped"}
	for i, step := range got.Steps {
		if step.Status != want[i] {
			t.Fatalf("step %d status = %q, want %q (%+v)", i, step.Status, want[i], got.Steps)
		}
	}
}

// A failed turn keeps the untouched tail pending — the steps were never
// attempted, and marking them skipped would claim otherwise.
func TestSettlePlanFailureKeepsPendingTail(t *testing.T) {
	b := testBook(t)
	rec := &planRecord{
		State: planStateRunning,
		Steps: []planStep{
			{Index: 1, Title: "一步", Status: "running"},
			{Index: 2, Title: "二步", Status: "pending"},
		},
	}
	if err := b.planSave("task_1", rec); err != nil {
		t.Fatal(err)
	}
	rt := &Runtime{}
	inst := &instance{book: b, meta: Spec{ID: "cag_t"}}
	rt.settlePlan(inst, "task_1", "req_1", true)

	got := b.planLoadOrNil("task_1")
	if got == nil || got.State != planStateFailed {
		t.Fatalf("state = %+v", got)
	}
	if got.Steps[0].Status != "failed" || got.Steps[1].Status != "pending" {
		t.Fatalf("steps = %+v", got.Steps)
	}
}

// A decided plan gate must disappear from the watch snapshot even when the
// execution turn is still queued; otherwise reopening the task resurrects the
// confirmation buttons the user already clicked.
func TestWorkbenchDecisionRetiresPlanTerminalInWatchSnapshot(t *testing.T) {
	b := testBook(t)
	rt := &Runtime{}
	inst := &instance{book: b, meta: Spec{ID: "cag_t"}}
	const taskID = "task_plan_snapshot"
	rt.publish(inst, taskID, "req_plan", "response", "我先把这次任务拆成了执行计划，确认后开始实施。", map[string]any{
		"terminal": planTerminal(taskID),
	})
	rt.publishWorkbench(inst, taskID, "", &planRecord{
		State:    planStateApproved,
		Request:  "做一个页面",
		Steps:    []planStep{{Index: 1, Title: "搭骨架", Status: "pending"}},
		Revision: 2,
	})
	raw, err := rt.watchSnapshot(inst, taskID)
	if err != nil {
		t.Fatal(err)
	}
	var snap struct {
		Terminal map[string]any `json:"terminal"`
	}
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatal(err)
	}
	if snap.Terminal != nil {
		t.Fatalf("plan terminal survived the gate decision: %s", raw)
	}
}

func TestMarkPlanStepRunningWritesBackFailedStep(t *testing.T) {
	rec := &planRecord{Steps: []planStep{
		{Index: 1, Title: "一步", Status: "failed"},
		{Index: 2, Title: "二步", Status: "pending"},
	}}
	markPlanStepRunning(rec)
	if rec.Steps[0].Status != "running" {
		t.Fatalf("failed step was not rearmed: %+v", rec.Steps)
	}
	if rec.Steps[1].Status != "pending" {
		t.Fatalf("tail moved too early: %+v", rec.Steps)
	}
}

func TestMarkPlanStepRunningKeepsPlanOrderOverLaterRunningRow(t *testing.T) {
	rec := &planRecord{Steps: []planStep{
		{Index: 1, Title: "一步", Status: "failed"},
		{Index: 2, Title: "二步", Status: "running"},
	}}
	if !markPlanStepRunning(rec) {
		t.Fatal("ordered rearm reported no change")
	}
	if rec.Steps[0].Status != "running" || rec.Steps[1].Status != "pending" {
		t.Fatalf("steps = %+v", rec.Steps)
	}
}

// A successful model turn does not make a plan done while one of its rows is
// still failed. That terminal inconsistency is exactly what the approval
// retry path otherwise has to clean up later.
func TestSettlePlanNeverDoneWithFailedStep(t *testing.T) {
	b := testBook(t)
	rec := &planRecord{
		State: planStateRunning,
		Steps: []planStep{
			{Index: 1, Title: "一步", Status: "failed"},
			{Index: 2, Title: "二步", Status: "running"},
			{Index: 3, Title: "三步", Status: "pending"},
		},
	}
	if err := b.planSave("task_1", rec); err != nil {
		t.Fatal(err)
	}
	rt := &Runtime{}
	inst := &instance{book: b, meta: Spec{ID: "cag_t"}}
	rt.settlePlan(inst, "task_1", "req_1", false)

	got := b.planLoadOrNil("task_1")
	if got == nil || got.State != planStateFailed {
		t.Fatalf("state = %+v", got)
	}
	want := []string{"failed", "passed", "pending"}
	for i, step := range got.Steps {
		if step.Status != want[i] {
			t.Fatalf("step %d status = %q, want %q (%+v)", i, step.Status, want[i], got.Steps)
		}
	}
}

// A pending gate is durable state, while the lane terminal is only process
// memory. After a restart the watch snapshot must rebuild the actions or the
// user cannot answer the gate from the reopened panel.
func TestWatchSnapshotRestoresPendingPlanTerminal(t *testing.T) {
	b := testBook(t)
	rt := &Runtime{}
	inst := &instance{book: b, meta: Spec{ID: "cag_t"}}
	const taskID = "task_pending_after_restart"
	if err := b.planSave(taskID, &planRecord{
		State:    planStatePending,
		Request:  "做一个页面",
		Steps:    []planStep{{Index: 1, Title: "搭骨架", Status: "pending"}},
		Revision: 1,
	}); err != nil {
		t.Fatal(err)
	}
	raw, err := rt.watchSnapshot(inst, taskID)
	if err != nil {
		t.Fatal(err)
	}
	var snap struct {
		Terminal map[string]any `json:"terminal"`
	}
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatal(err)
	}
	confirmation, _ := snap.Terminal["confirmation"].(map[string]any)
	if confirmation["id"] != "plan-approval;"+taskID {
		t.Fatalf("pending plan terminal missing after restart: %s", raw)
	}
}

func saveRunningPlan(t *testing.T, b *book, steps ...planStep) {
	t.Helper()
	for i := range steps {
		if steps[i].Index == 0 {
			steps[i].Index = i + 1
		}
		if steps[i].Status == "" {
			steps[i].Status = "pending"
		}
	}
	rec := &planRecord{State: planStateRunning, Request: "做一个页面", Steps: steps, Revision: 1}
	if err := b.planSave("task_plan", rec); err != nil {
		t.Fatal(err)
	}
}

func planStepStatusOf(rec *planRecord, index int) string {
	for _, step := range rec.Steps {
		if step.Index == index {
			return step.Status
		}
	}
	return ""
}

// update_plan_step declared an integer index, but models emit the shapes
// seen live: a numeric string, the plan's T label, a Chinese status word,
// or the prompt placeholder copied verbatim. The tool must follow the
// status to the plan cursor instead of failing the call, otherwise the
// operator's timeline fills with raw usage hints and the model retries the
// identical mistake.
func TestExecUpdatePlanStepAcceptsModelArgumentShapes(t *testing.T) {
	cases := []struct {
		name       string
		args       string
		wantStatus string
		wantIndex  int
	}{
		{"numeric string index", `{"index":"2","status":"running"}`, "running", 2},
		{"T-prefixed index", `{"index":"T2","status":"passed"}`, "passed", 2},
		{"chinese status word", `{"index":3,"status":"完成"}`, "passed", 3},
		{"status with punctuation", `{"index":2,"status":"running."}`, "running", 2},
		{"imperative status word", `{"index":3,"status":"pass"}`, "passed", 3},
		{"hyphenated status word", `{"index":2,"status":"in-progress"}`, "running", 2},
		{"step alias key", `{"step":2,"status":"failed"}`, "failed", 2},
		{"literal placeholder closes cursor", `{"index":"<步骤号>","status":"passed"}`, "passed", 1},
		{"status only closes running cursor", `{"status":"完成"}`, "passed", 1},
		// Zero-based numbering is a step-unit mistake, not "no step".
		{"zero index uses cursor", `{"index":0,"status":"passed"}`, "passed", 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b := testBook(t)
			rt := &Runtime{}
			inst := &instance{book: b, meta: Spec{ID: "cag_plan"}}
			saveRunningPlan(t, b,
				planStep{Title: "建页面", Status: "running"},
				planStep{Title: "写逻辑"},
				planStep{Title: "验收"},
			)

			result, failed := rt.execUpdatePlanStep(inst, "task_plan", "", tc.args)
			if failed {
				t.Fatalf("call failed: %q", result)
			}
			got := b.planLoadOrNil("task_plan")
			if status := planStepStatusOf(got, tc.wantIndex); status != tc.wantStatus {
				t.Fatalf("T%d status = %q, want %q (result %q)", tc.wantIndex, status, tc.wantStatus, result)
			}
		})
	}
}

func TestExecUpdatePlanStepStatusOnlyFollowsPlanCursor(t *testing.T) {
	cases := []struct {
		name       string
		args       string
		first      string
		wantStatus string
	}{
		// No running row: a status-only call arms the first open step.
		{"running arms next step", `{"status":"running"}`, "passed", "running"},
		// A model that reports a step done without first marking it running
		// still closes the first open step, not a fabricated index.
		{"passed settles next open step", `{"status":"passed"}`, "passed", "passed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b := testBook(t)
			rt := &Runtime{}
			inst := &instance{book: b, meta: Spec{ID: "cag_plan"}}
			saveRunningPlan(t, b,
				planStep{Title: "建页面", Status: tc.first},
				planStep{Title: "写逻辑", Status: "pending"},
				planStep{Title: "验收", Status: "pending"},
			)

			result, failed := rt.execUpdatePlanStep(inst, "task_plan", "", tc.args)
			if failed {
				t.Fatalf("call failed: %q", result)
			}
			if got := planStepStatusOf(b.planLoadOrNil("task_plan"), 2); got != tc.wantStatus {
				t.Fatalf("T2 = %q after status-only call, want %q", got, tc.wantStatus)
			}
		})
	}
}

func TestExecUpdatePlanStepReportsUnusableIndexWithRealSteps(t *testing.T) {
	b := testBook(t)
	rt := &Runtime{}
	inst := &instance{book: b, meta: Spec{ID: "cag_plan"}}
	saveRunningPlan(t, b,
		planStep{Title: "建页面", Status: "running"},
		planStep{Title: "写逻辑"},
	)

	result, failed := rt.execUpdatePlanStep(inst, "task_plan", "", `{"index":9,"status":"passed"}`)
	if !failed {
		t.Fatalf("out-of-range index was accepted: %q", result)
	}
	for _, want := range []string{"计划里没有 T9", "T1 建页面", "T2 写逻辑", `"index":1`} {
		if !strings.Contains(result, want) {
			t.Fatalf("hint %q missing %q", result, want)
		}
	}
	if strings.Contains(result, "<步骤号>") {
		t.Fatalf("hint still carries the copyable placeholder: %q", result)
	}
	// A rejected call must not move the plan cursor.
	rec := b.planLoadOrNil("task_plan")
	if got := planStepStatusOf(rec, 1); got != "running" {
		t.Fatalf("rejected call changed T1: %q", got)
	}
	if rec.Revision != 1 {
		t.Fatalf("rejected call bumped revision: %d", rec.Revision)
	}
}

// The reported loop: a weak model copies the prompt placeholder as index.
// Every call must still move the plan, so no failure hint is painted into
// the operator's timeline and no retry is spent on identical arguments.
func TestExecUpdatePlanStepPlaceholderSequenceKeepsPlanMoving(t *testing.T) {
	b := testBook(t)
	rt := &Runtime{}
	inst := &instance{book: b, meta: Spec{ID: "cag_plan"}}
	saveRunningPlan(t, b,
		planStep{Title: "建页面", Status: "running"},
		planStep{Title: "写逻辑"},
		planStep{Title: "验收"},
	)

	steps := []struct {
		args       string
		wantStatus map[int]string
	}{
		{`{"index":"<步骤号>","status":"running"}`, map[int]string{1: "running"}},
		{`{"index":"<步骤号>","status":"passed"}`, map[int]string{1: "passed"}},
		{`{"index":"<步骤号>","status":"running"}`, map[int]string{2: "running"}},
		{`{"index":"<步骤号>","status":"passed"}`, map[int]string{2: "passed"}},
	}
	for i, tc := range steps {
		if result, failed := rt.execUpdatePlanStep(inst, "task_plan", "", tc.args); failed {
			t.Fatalf("step %d failed: %q", i, result)
		}
		rec := b.planLoadOrNil("task_plan")
		for index, want := range tc.wantStatus {
			if got := planStepStatusOf(rec, index); got != want {
				t.Fatalf("step %d: T%d = %q, want %q", i, index, got, want)
			}
		}
	}
}

func TestExecUpdatePlanStepWithoutRunningPlan(t *testing.T) {
	b := testBook(t)
	rt := &Runtime{}
	inst := &instance{book: b, meta: Spec{ID: "cag_plan"}}

	result, failed := rt.execUpdatePlanStep(inst, "task_plan", "", `{"index":1,"status":"running"}`)
	if !failed || !strings.Contains(result, "当前没有正在执行的计划") {
		t.Fatalf("no-plan result = %q failed=%v", result, failed)
	}
}

func TestPlanStepUsageHintListsCursorlessPlan(t *testing.T) {
	// Every row settled while the record still says executing: no cursor is
	// left to infer, so the hint must name the plan instead of repeating a
	// placeholder the model would copy again.
	rec := &planRecord{State: planStateRunning, Steps: []planStep{
		{Index: 1, Title: "建页面", Status: "passed"},
		{Index: 2, Title: "写逻辑", Status: "passed"},
	}}

	hint := planStepUsageHint(rec)
	for _, want := range []string{"T1 建页面", "T2 写逻辑", `"index":1`, "status"} {
		if !strings.Contains(hint, want) {
			t.Fatalf("hint %q missing %q", hint, want)
		}
	}
	if strings.Contains(hint, "<步骤号>") {
		t.Fatalf("hint keeps a copyable placeholder: %q", hint)
	}
}

func TestPlanStepArgIndexShapes(t *testing.T) {
	cases := []struct {
		args string
		want int
	}{
		{`{"index":2}`, 2},
		{`{"index":"2"}`, 2},
		{`{"index":"T2"}`, 2},
		{`{"index":"第2步"}`, 2},
		{`{"step_index":3}`, 3},
		{`{"step":4}`, 4},
		{`{"index":"<步骤号>"}`, 0},
		{`{"index":"步骤号"}`, 0},
	}
	for _, tc := range cases {
		var args map[string]any
		if err := json.Unmarshal([]byte(tc.args), &args); err != nil {
			t.Fatalf("%s: %v", tc.args, err)
		}
		if got := planStepArgIndex(args); got != tc.want {
			t.Fatalf("planStepArgIndex(%s) = %d, want %d", tc.args, got, tc.want)
		}
	}
}

func TestCloudToolEventArgsShowsPlanStepForEveryAcceptedShape(t *testing.T) {
	cases := []struct {
		args string
		want string
	}{
		{`{"index":"2","status":"running"}`, "T2"},
		{`{"index":"T3","status":"running"}`, "T3"},
		{`{"step":4,"status":"running"}`, "T4"},
		{`{"index":"<步骤号>","status":"running"}`, ""},
	}
	for _, tc := range cases {
		event := cloudCodingEvent("tool_started", "running")
		cloudToolEventArgs(event, "update_plan_step", tc.args)
		if got, _ := event["target"].(string); got != tc.want {
			t.Fatalf("target for %s = %q, want %q", tc.args, got, tc.want)
		}
	}
}

func TestCodingPlanPromptNamesStepNumbersInWords(t *testing.T) {
	b := testBook(t)
	host := &agentHost{
		rt:     &Runtime{},
		task:   "task_plan",
		coding: true,
		inst:   &instance{dir: t.TempDir(), meta: Spec{ID: "cag_plan"}, book: b},
		plan:   &planRecord{Steps: []planStep{{Index: 1, Title: "建页面"}, {Index: 2, Title: "写逻辑"}}},
	}
	prompt := host.BuildSystemPrompt("做一个页面", false)
	// A copyable placeholder (in or out of a JSON example) is what models
	// echoed back as the index value. The instruction must name the mapping
	// in words instead.
	for _, banned := range []string{"<步骤号>", `"index":<`} {
		if strings.Contains(prompt, banned) {
			t.Fatalf("prompt still carries %q: %s", banned, prompt)
		}
	}
	if !strings.Contains(prompt, "T1 写 1") {
		t.Fatalf("prompt does not state the step-number mapping: %s", prompt)
	}
}

// A newer clean done record is only a duplicate-click fallback. It must not
// hide the newest actionable failed plan a bare approval can still retry.
func TestPlanGateTaskPrefersActionablePlanOverNewerTerminal(t *testing.T) {
	b := testBook(t)
	failed := &planRecord{
		State: planStateFailed,
		Steps: []planStep{{Index: 1, Title: "一步", Status: "failed"}},
	}
	done := &planRecord{
		State: planStateDone,
		Steps: []planStep{{Index: 1, Title: "一步", Status: "passed"}},
	}
	if err := b.planSave("task_failed", failed); err != nil {
		t.Fatal(err)
	}
	if err := b.planSave("task_done", done); err != nil {
		t.Fatal(err)
	}
	if _, err := b.db.Exec(`UPDATE plan_state SET updated_at = ? WHERE task_id = ?`, "2026-01-01T00:00:00.000000000Z", "task_failed"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.db.Exec(`UPDATE plan_state SET updated_at = ? WHERE task_id = ?`, "2026-01-02T00:00:00.000000000Z", "task_done"); err != nil {
		t.Fatal(err)
	}
	if got := b.planGateTask(); got != "task_failed" {
		t.Fatalf("gate task = %q, want task_failed", got)
	}
	if _, err := b.db.Exec(`DELETE FROM plan_state WHERE task_id = ?`, "task_failed"); err != nil {
		t.Fatal(err)
	}
	if got := b.planGateTask(); got != "task_done" {
		t.Fatalf("terminal fallback gate task = %q, want task_done", got)
	}
}
