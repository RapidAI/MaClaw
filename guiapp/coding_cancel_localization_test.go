package guiapp

import (
	"path/filepath"
	"strings"
	"testing"

	v2 "github.com/RapidAI/CodeClaw/corelib/workflow/v2"
)

func withCodingExecLanguage(t *testing.T, lang string) {
	t.Helper()
	prev, _ := agentViewCurrentLang.Load().(string)
	agentViewCurrentLang.Store(lang)
	t.Cleanup(func() { agentViewCurrentLang.Store(prev) })
}

// The read-only note must follow the UI language; the zh-Hans/zh-Hant
// arguments used to repeat the English sentence.
func TestRepositoryInquiryNoteIsLocalized(t *testing.T) {
	results := []v2.TaskRunResult{{Status: v2.TaskPassed, Summary: "分析结果"}}

	withCodingExecLanguage(t, "zh-Hans")
	hans := formatCodingWorkbenchUserAnswer(codingRequestInquiry, results, false)
	if !strings.Contains(hans, "只读检查：未修改任何文件。") || strings.Contains(hans, "Read-only check") {
		t.Fatalf("zh-Hans inquiry note = %q", hans)
	}

	withCodingExecLanguage(t, "zh-Hant")
	hant := formatCodingWorkbenchUserAnswer(codingRequestInquiry, results, false)
	if !strings.Contains(hant, "唯讀檢查：未修改任何檔案。") || strings.Contains(hant, "Read-only check") {
		t.Fatalf("zh-Hant inquiry note = %q", hant)
	}
}

// A stopped step is shown as a localized stop, never as 任务运行错误 or the
// raw internal "cancelled" token.
func TestStoppedCodingStepHasLocalizedUserFinish(t *testing.T) {
	withCodingExecLanguage(t, "zh-Hans")
	stopped := v2.TaskRunResult{
		TaskIndex: 1,
		Title:     "review代码，找出问题",
		Status:    v2.TaskSkipped,
		Summary:   "任务已停止 T1，606 轮迭代，607 次工具调用",
		Error:     "cancelled",
	}
	shown := formatCodingAgentUserFinish([]v2.TaskRunResult{stopped}, false)
	if !strings.Contains(shown, "未完成便已停止。") {
		t.Fatalf("stopped finish lost its stop line: %q", shown)
	}
	for _, banned := range []string{"cancelled", "任务运行错误", "Skipped"} {
		if strings.Contains(shown, banned) {
			t.Fatalf("stopped finish leaked %q: %q", banned, shown)
		}
	}
	inquiry := formatCodingWorkbenchUserAnswer(codingRequestInquiry, []v2.TaskRunResult{stopped}, false)
	if !strings.Contains(inquiry, "只读检查：未修改任何文件。") {
		t.Fatalf("stopped inquiry answer lost the localized read-only note: %q", inquiry)
	}
	if strings.Contains(inquiry, "cancelled") {
		t.Fatalf("stopped inquiry answer leaked cancelled: %q", inquiry)
	}

	// A real model progress summary is still the step's result.
	withSummary := stopped
	withSummary.Summary = "已检查 corelib/agent 的取消路径，还剩两处需要确认。"
	if got := formatCodingAgentResultParagraph(withSummary); got != withSummary.Summary {
		t.Fatalf("stopped step dropped its real summary: %q", got)
	}
	// The runtime adapter's stock English cancel sentence is host copy, not
	// the model's progress. It must be suppressed like the Chinese fallback.
	adapter := v2.TaskRunResult{
		TaskIndex: 1,
		Title:     "review代码，找出问题",
		Status:    v2.TaskSkipped,
		Summary:   "Execution cancelled by user; no further tool work will be accepted.",
		Error:     "task_cancelled",
	}
	adapterShown := formatCodingAgentUserFinish([]v2.TaskRunResult{adapter}, false)
	for _, banned := range []string{"execution cancelled", "task_cancelled", "cancelled"} {
		if strings.Contains(strings.ToLower(adapterShown), banned) {
			t.Fatalf("adapter stop leaked %q: %q", banned, adapterShown)
		}
	}
	if !strings.Contains(adapterShown, "未完成便已停止。") {
		t.Fatalf("adapter stop lost the localized stop line: %q", adapterShown)
	}
	// Legacy failure shape with a cancel token is still a stop, not a failure.
	legacy := v2.TaskRunResult{Status: v2.TaskFailed, Summary: "任务运行错误 T1，606 轮迭代，607 次工具调用", Error: "cancelled"}
	if got := formatCodingAgentResultParagraph(legacy); got != "" {
		t.Fatalf("legacy cancelled failure paragraph = %q, want omitted", got)
	}
	// A multi-step stop with both legacy failed and skipped shapes must not
	// claim every step failed.
	multi := formatCodingAgentUserFinish([]v2.TaskRunResult{legacy, adapter}, false)
	for _, banned := range []string{"cancelled", "task_cancelled", "任务运行错误", "均失败"} {
		if strings.Contains(multi, banned) {
			t.Fatalf("multi-step stop leaked %q: %q", banned, multi)
		}
	}
	if !strings.Contains(multi, "已停止：完成 0/2 个步骤") {
		t.Fatalf("multi-step stop outcome = %q", multi)
	}
	if got := formatCodingAgentVisibleError("cancelled"); got == "cancelled" || got != "已停止。" {
		t.Fatalf("visible cancel error = %q", got)
	}
}

func TestCodingWorkbenchStepOutcomeMapsCancelToInterrupted(t *testing.T) {
	cases := []struct {
		result  *CodingSubAgentResult
		wantErr string
	}{
		{&CodingSubAgentResult{Status: TaskExecInterrupted, Error: "cancelled", Summary: "任务已停止 T1，606 轮迭代，607 次工具调用"}, "cancelled"},
		{&CodingSubAgentResult{Status: TaskExecFailed, Error: "cancelled", Summary: "任务运行错误 T1，606 轮迭代，607 次工具调用"}, "cancelled"},
		{&CodingSubAgentResult{Status: TaskExecInterrupted, Error: "task_cancelled", Summary: "Execution cancelled by user"}, "task_cancelled"},
		// An interrupted result with no error token still has to classify as
		// a stop, not as an ordinary skipped row with an unknown reason.
		{&CodingSubAgentResult{Status: TaskExecInterrupted}, "cancelled"},
	}
	for _, tc := range cases {
		status, stepStatus, _, resultErr := codingWorkbenchStepOutcome(tc.result)
		if status != v2.TaskSkipped || stepStatus != codingStepInterrupted {
			t.Fatalf("cancel result %+v mapped to status=%s step=%s err=%q", tc.result, status, stepStatus, resultErr)
		}
		if resultErr != tc.wantErr {
			t.Fatalf("cancel result err = %q, want %q (%+v)", resultErr, tc.wantErr, tc.result)
		}
	}
	// A crash/stale-attempt interrupt stays an open interrupted row, but it is
	// not a user stop: its recovery record must not be rewritten to "cancelled".
	recovery := &CodingSubAgentResult{
		Status:  TaskExecInterrupted,
		Summary: "Execution interrupted; read-only recovery probe required",
	}
	status, stepStatus, summary, resultErr := codingWorkbenchStepOutcome(recovery)
	if status != v2.TaskSkipped || stepStatus != codingStepInterrupted {
		t.Fatalf("recovery interrupt mapped to status=%s step=%s err=%q", status, stepStatus, resultErr)
	}
	if resultErr != "" || summary != recovery.Summary {
		t.Fatalf("recovery interrupt err=%q summary=%q, want the recovery record preserved", resultErr, summary)
	}
	runResult := v2.TaskRunResult{TaskIndex: 1, Status: status, Summary: summary, Error: resultErr}
	if codingRunResultCancelled(runResult) {
		t.Fatal("crash-recovery interrupted attempt was classified as a user cancel")
	}
	if got := localCodingTurnOutcome([]v2.TaskRunResult{runResult}, nil); got == "cancelled" {
		t.Fatalf("crash-recovery interrupted turn outcome = %q, want not cancelled", got)
	}
}

func TestLocalCodingTurnOutcomeRecordsResultCancellation(t *testing.T) {
	cancelled := v2.TaskRunResult{TaskIndex: 1, Status: v2.TaskSkipped, Error: "cancelled"}
	if got := localCodingTurnOutcome([]v2.TaskRunResult{cancelled}, nil); got != "cancelled" {
		t.Fatalf("result cancel outcome = %q, want cancelled", got)
	}
	// A failed step still outranks cancellation.
	failed := v2.TaskRunResult{TaskIndex: 1, Status: v2.TaskFailed, Error: "编译失败"}
	if got := localCodingTurnOutcome([]v2.TaskRunResult{failed, cancelled}, nil); got != "failed" {
		t.Fatalf("failed plus cancel outcome = %q, want failed", got)
	}
}

func TestStickyCarryDropsCancelledSummaryAndStoresCancelledOutcome(t *testing.T) {
	if got := stickyCodingCarrySummary("任务已停止 T1，606 轮迭代，607 次工具调用", "cancelled"); got != "" {
		t.Fatalf("stock stop summary carried forward: %q", got)
	}
	if got := stickyCodingCarrySummary("cancelled", "cancelled"); got != "" {
		t.Fatalf("cancel token carried forward: %q", got)
	}
	if got := stickyCodingCarrySummary("cancelled", ""); got != "" {
		t.Fatalf("bare cancel token without error carried forward: %q", got)
	}
	if got := stickyCodingCarrySummary("任务运行错误 T1，606 轮迭代，607 次工具调用", "cancelled"); got != "" {
		t.Fatalf("stock iteration fallback carried on cancel: %q", got)
	}
	if got := stickyCodingCarrySummary("Execution cancelled by user; no further tool work will be accepted.", "task_cancelled"); got != "" {
		t.Fatalf("stock English cancel summary carried forward: %q", got)
	}
	if got := stickyCodingCarrySummary("Execution cancelled by user; no further tool work will be accepted.", ""); got != "" {
		t.Fatalf("stock English cancel summary without error carried forward: %q", got)
	}
	if got := stickyCodingCarrySummary("任务已停止 T1，606 轮迭代，607 次工具调用", ""); got != "" {
		t.Fatalf("stock stop summary without error carried forward: %q", got)
	}
	progress := "已定位取消路径，下一步补测试。"
	if got := stickyCodingCarrySummary(progress, "cancelled"); got != progress {
		t.Fatalf("real progress summary dropped: %q", got)
	}

	projectPath := filepath.ToSlash(t.TempDir())
	owner := projectSessionOwnerID(projectPath)
	handler := &IMMessageHandler{}
	handler.recordStickyLocalCodingTurn(owner, projectPath, "review代码，找出问题", &CodingSubAgentResult{
		Status:  TaskExecInterrupted,
		Summary: "任务已停止 T1，606 轮迭代，607 次工具调用",
		Error:   "cancelled",
	}, "cancelled")
	mem := handler.getStickyCodingWorkbenchMemory(owner)
	if mem.LastOutcome != "cancelled" {
		t.Fatalf("stopped turn outcome = %q, want cancelled", mem.LastOutcome)
	}
	if strings.Contains(mem.LastSummary, "cancelled") || strings.Contains(mem.LastSummary, "任务运行错误") {
		t.Fatalf("stopped turn stored an error summary: %q", mem.LastSummary)
	}
}

func TestFallbackSummaryForInterruptedTask(t *testing.T) {
	got := fallbackSubAgentTaskSummary(TaskExecInterrupted, &TaskItem{Index: 1}, 606, 607)
	if !strings.HasPrefix(got, "任务已停止 T1") || !strings.Contains(got, "606 轮迭代") {
		t.Fatalf("interrupted fallback summary = %q", got)
	}
}

func TestCodingLoopCancelTokenClassification(t *testing.T) {
	for _, token := range []string{
		"cancelled", "cancelled during LLM retry", "canceled",
		"task_cancelled", "task_cancelled: stop requested",
		"context canceled", "context.Canceled",
		"cancelled\n\n已修改 1 个文件",
	} {
		if !codingLoopCancelToken(token) {
			t.Fatalf("%q was not classified as loop cancel", token)
		}
	}
	for _, text := range []string{
		"", "cancellation fee", "quality audit failed: cancel check",
		"context deadline exceeded", "任务运行错误 T1，300 轮迭代，322 次工具调用",
	} {
		if codingLoopCancelToken(text) {
			t.Fatalf("%q was misclassified as loop cancel", text)
		}
	}
}

func TestCodingFinishLocalizationCoversStepOutcomes(t *testing.T) {
	withCodingExecLanguage(t, "zh-Hans")
	cases := []struct {
		result v2.TaskRunResult
		want   string
	}{
		{v2.TaskRunResult{Title: "检查", Status: v2.TaskSkipped, Error: "编译失败"}, "已跳过 检查：编译失败"},
		{v2.TaskRunResult{Status: v2.TaskSkipped, Error: "编译失败"}, "已跳过 这一步：编译失败"},
		{v2.TaskRunResult{Status: v2.TaskSkipped}, "已跳过这一步。"},
		{v2.TaskRunResult{Title: "检查", Status: v2.TaskBlocked, Error: "依赖未完成"}, "未开始 检查：依赖未完成"},
		{v2.TaskRunResult{Status: v2.TaskBlocked}, "这一步还没有开始。"},
		{v2.TaskRunResult{Title: "检查", Status: v2.TaskFailed, Error: "编译失败"}, "检查未完成。\n\n编译失败"},
		{v2.TaskRunResult{Status: v2.TaskFailed, Error: "编译失败"}, "该步骤未完成。\n\n编译失败"},
		{v2.TaskRunResult{Title: "检查", Status: v2.TaskPassed}, "已完成 检查。"},
		{v2.TaskRunResult{Status: v2.TaskPassed}, "已完成。"},
	}
	for _, tc := range cases {
		if got := formatCodingAgentResultParagraph(tc.result); got != tc.want {
			t.Fatalf("paragraph(%+v) = %q, want %q", tc.result, got, tc.want)
		}
	}
	if got := formatCodingAgentVisibleError("coding SubAgent quality audit failed: 1 command(s) failed: go test -> break"); got != "`go test` 执行失败：break" {
		t.Fatalf("failed command = %q", got)
	}
	if got := formatCodingAgentFailedCommand(""); got != "命令执行失败。" {
		t.Fatalf("empty failed command = %q", got)
	}
	// Host file facts appended to a bare cancel token must not make the token
	// look like a model-written progress summary.
	stopped := formatCodingAgentResultParagraph(v2.TaskRunResult{
		Status:        v2.TaskSkipped,
		Summary:       "cancelled",
		Error:         "cancelled",
		FilesModified: []string{"a.go"},
	})
	if strings.Contains(strings.ToLower(stopped), "cancelled") {
		t.Fatalf("cancel token leaked with host file facts: %q", stopped)
	}
	if got := codingAgentStepResultHeading(v2.TaskRunResult{}, 1); got != "### 步骤 1" {
		t.Fatalf("untitled step heading = %q, want no English placeholder", got)
	}
	if got := codingAgentStepResultHeading(v2.TaskRunResult{TaskIndex: 2, Title: "检查"}, 1); got != "### 步骤 2：检查" {
		t.Fatalf("titled step heading = %q", got)
	}
}

// A crash or expired-attempt interrupt is an open recovery record, not a
// stop and not an ordinary skip. Its stock English runtime note must follow
// the UI language in the report, the visible error, and the sticky row.
func TestCrashRecoveryInterruptIsLocalizedAndNotCancel(t *testing.T) {
	withCodingExecLanguage(t, "en")
	recovery := &CodingSubAgentResult{
		Status:  TaskExecInterrupted,
		Summary: "Execution interrupted; read-only recovery probe required",
	}
	status, stepStatus, enSummary, resultErr := codingWorkbenchStepOutcome(recovery)
	if status != v2.TaskSkipped || stepStatus != codingStepInterrupted || resultErr != "" || enSummary != recovery.Summary {
		t.Fatalf("en recovery outcome = %s/%s %q %q", status, stepStatus, enSummary, resultErr)
	}

	withCodingExecLanguage(t, "zh-Hans")
	status, stepStatus, summary, resultErr := codingWorkbenchStepOutcome(recovery)
	if status != v2.TaskSkipped || stepStatus != codingStepInterrupted || resultErr != "" {
		t.Fatalf("zh recovery outcome = %s/%s %q", status, stepStatus, resultErr)
	}
	if summary != "执行被中断，需要先做只读恢复检查。" || strings.Contains(summary, "recovery probe") {
		t.Fatalf("zh recovery sticky summary = %q", summary)
	}
	runResult := v2.TaskRunResult{TaskIndex: 1, Status: status, Summary: recovery.Summary, Error: resultErr}
	if got := formatCodingAgentResultParagraph(runResult); got != "执行被中断，需要先做只读恢复检查。" {
		t.Fatalf("zh recovery paragraph = %q", got)
	}
	if got := formatCodingAgentVisibleError(recovery.Summary); got != "执行被中断，需要先做只读恢复检查。" {
		t.Fatalf("zh recovery visible error = %q", got)
	}
	if got := localCodingTurnOutcome([]v2.TaskRunResult{runResult}, nil); got != "interrupted" {
		t.Fatalf("recovery turn outcome = %q, want interrupted", got)
	}
	if codingRunResultCancelled(runResult) {
		t.Fatal("crash-recovery interrupt classified as user cancel")
	}
}

// A stop during executor leaves the runtime's recovery note as the attempt
// record. The stop path must hide it (the checklist row says cancelled), and
// sticky carry must not store it as the previous delivery.
func TestAdapterCancelDuringExecutorHidesRecoveryNote(t *testing.T) {
	withCodingExecLanguage(t, "zh-Hans")
	result := &CodingSubAgentResult{
		Status:  TaskExecInterrupted,
		Summary: "Execution interrupted; read-only recovery probe required",
		Error:   "execution cancelled; workspace requires read-only recovery probe",
	}
	status, stepStatus, stepSummary, resultErr := codingWorkbenchStepOutcome(result)
	if status != v2.TaskSkipped || stepStatus != codingStepInterrupted {
		t.Fatalf("adapter cancel outcome = %s/%s", status, stepStatus)
	}
	if stepSummary != "cancelled" {
		t.Fatalf("adapter cancel sticky summary = %q, want cancelled", stepSummary)
	}
	if !strings.Contains(resultErr, "cancelled") {
		t.Fatalf("adapter cancel kept wrong error: %q", resultErr)
	}
	runResult := v2.TaskRunResult{TaskIndex: 1, Title: "review", Status: status, Summary: result.Summary, Error: resultErr}
	shown := formatCodingAgentUserFinish([]v2.TaskRunResult{runResult}, false)
	if !strings.Contains(shown, "未完成便已停止。") {
		t.Fatalf("adapter cancel lost localized stop line: %q", shown)
	}
	for _, banned := range []string{"Execution interrupted", "recovery probe", "cancelled", "已跳过"} {
		if strings.Contains(shown, banned) {
			t.Fatalf("adapter cancel leaked %q: %q", banned, shown)
		}
	}
	if got := stickyCodingCarrySummary(result.Summary, result.Error); got != "" {
		t.Fatalf("adapter cancel carried recovery note forward: %q", got)
	}
	progress := "已定位取消路径，还剩两处需要确认。"
	if got := stickyCodingCarrySummary(progress, result.Error); got != progress {
		t.Fatalf("real progress dropped on cancel: %q", got)
	}
}

// The remote adapter reports the same crash/expired-attempt interrupt. It
// used to fall through to a failed row that stopped the plan and failed the
// turn; it must match the local open recovery row instead.
func TestRemoteInterruptedStepStaysOpenRecoveryRow(t *testing.T) {
	withCodingExecLanguage(t, "zh-Hans")
	step := &v2.TaskItem{Index: 1, Title: "实现"}
	result := &RemoteCodingSubAgentResult{
		Status:  "interrupted",
		Summary: "Execution interrupted; read-only recovery probe required",
	}
	rowStatus, rowSummary, childID := remoteCodingStickyStep(result)
	if rowStatus != codingStepInterrupted || childID != "" || rowSummary != "执行被中断，需要先做只读恢复检查。" {
		t.Fatalf("remote interrupted sticky = %s %q %q", rowStatus, rowSummary, childID)
	}
	runResult := remoteCodingStepToRunResult(step, result)
	if runResult.Status != v2.TaskSkipped || codingRunResultCancelled(runResult) {
		t.Fatalf("remote interrupted run result = %+v", runResult)
	}
	if got := formatCodingAgentResultParagraph(runResult); got != "执行被中断，需要先做只读恢复检查。" {
		t.Fatalf("remote interrupted paragraph = %q", got)
	}
	if got := remoteCodingDependentsAfterStop("interrupted", ""); got != "" {
		t.Fatalf("remote interrupted closed the tail: %q", got)
	}
	if remoteCodingTurnNeedsInterrupt(false, result) {
		t.Fatal("remote crash-recovery interrupt misclassified as user stop")
	}
}

// A replaced runtime data directory is the same recovery-interrupt family:
// its stock English error must be localized in the report and visible error,
// never carried forward as a delivery, and the turn verdict stays interrupted.
func TestRuntimeDataDirReplacedRecoveryIsLocalized(t *testing.T) {
	withCodingExecLanguage(t, "zh-Hans")
	msg := "coding runtime data directory was replaced; inspect workspace before continuation"
	if got := formatCodingAgentVisibleError(msg); got != "编程运行数据目录已更换，请先检查工作区再继续。" {
		t.Fatalf("zh data-dir error = %q", got)
	}
	if got := stickyCodingCarrySummary(msg, msg); got != "" {
		t.Fatalf("data-dir recovery carried forward: %q", got)
	}
	result := &CodingSubAgentResult{Status: TaskExecInterrupted, Summary: msg, Error: msg}
	status, stepStatus, summary, resultErr := codingWorkbenchStepOutcome(result)
	if status != v2.TaskSkipped || stepStatus != codingStepInterrupted || resultErr != msg {
		t.Fatalf("data-dir outcome = %s/%s %q", status, stepStatus, resultErr)
	}
	if summary != "执行被中断，需要先做只读恢复检查。" {
		t.Fatalf("data-dir sticky summary = %q", summary)
	}
	runResult := v2.TaskRunResult{TaskIndex: 1, Status: status, Summary: msg, Error: resultErr}
	got := formatCodingAgentResultParagraph(runResult)
	if !strings.Contains(got, "执行被中断，需要先做只读恢复检查。") || !strings.Contains(got, "编程运行数据目录已更换，请先检查工作区再继续。") {
		t.Fatalf("data-dir paragraph = %q", got)
	}
	if codingRunResultCancelled(runResult) {
		t.Fatal("data-dir recovery classified as user cancel")
	}
	if got := localCodingTurnOutcome([]v2.TaskRunResult{runResult}, nil); got != "interrupted" {
		t.Fatalf("data-dir turn outcome = %q, want interrupted", got)
	}
}

// A sentence that merely mentions a cancel word is not a user stop. The
// skipped/blocked/interrupted classifiers must require a real cancel marker.
func TestCancelClassificationRequiresCancelMarker(t *testing.T) {
	notCancel := "coding SubAgent quality audit failed: cancellation fee note"
	if codingRunResultCancelled(v2.TaskRunResult{Status: v2.TaskSkipped, Error: notCancel}) {
		t.Fatal("skipped result mentioning cancellation was classified as cancel")
	}
	if codingRunResultCancelled(v2.TaskRunResult{Status: v2.TaskBlocked, Error: notCancel}) {
		t.Fatal("blocked result mentioning cancellation was classified as cancel")
	}
	if codingResultCancelled(&CodingSubAgentResult{Status: TaskExecInterrupted, Error: notCancel}) {
		t.Fatal("interrupted result mentioning cancellation was classified as cancel")
	}
	for _, res := range []v2.TaskRunResult{
		{Status: v2.TaskSkipped, Error: "cancelled"},
		{Status: v2.TaskSkipped, Error: "task_cancelled: stop requested"},
		{Status: v2.TaskSkipped, Error: "context canceled"},
		{Status: v2.TaskBlocked, Error: "用户取消"},
	} {
		if !codingRunResultCancelled(res) {
			t.Fatalf("real cancel %+v was not classified", res)
		}
	}
}

func TestUnfinishedSlotCodingRuntimePrefixesAreLocalized(t *testing.T) {
	cases := []struct {
		lang, in, want string
	}{
		{"zh-Hans", "coding runtime interrupted; read-only recovery probe required: 已保存进度", "编程运行已中断，需要先做只读恢复检查。：已保存进度"},
		{"zh-Hant", "coding runtime interrupted; read-only recovery probe required", "編程運行已中斷，需要先做唯讀復原檢查。"},
		{"zh-Hans", "coding runtime task projection: 已完成 1/2", "编程运行任务投影：已完成 1/2"},
		{"en", "coding runtime interrupted; read-only recovery probe required: progress", "coding runtime interrupted; read-only recovery probe required: progress"},
	}
	for _, tc := range cases {
		if got := localizedUnfinishedSlotSummary(tc.in, tc.lang); got != tc.want {
			t.Fatalf("localizedUnfinishedSlotSummary(%q, %q) = %q, want %q", tc.in, tc.lang, got, tc.want)
		}
	}
}

// Remote wire results spell a user stop "cancelled" or "canceled". The
// run-result mapper only knew the double-l form, so "canceled" became a
// failure while the checklist row already said cancelled. An interrupted
// closed-attempt record carrying the cancel marker is the same user stop.
func TestRemoteCancelSpellingsAndInterruptedCancelRecord(t *testing.T) {
	withCodingExecLanguage(t, "zh-Hans")
	step := &v2.TaskItem{Index: 1, Title: "实现"}
	for _, status := range []string{"cancelled", "canceled"} {
		res := &RemoteCodingSubAgentResult{Status: status}
		rr := remoteCodingStepToRunResult(step, res)
		if rr.Status != v2.TaskSkipped || rr.Error != "cancelled" || !codingRunResultCancelled(rr) {
			t.Fatalf("%s run result = %+v, want cancelled skip", status, rr)
		}
		if got := formatCodingAgentResultParagraph(rr); got != "" {
			t.Fatalf("%s paragraph = %q, want omitted", status, got)
		}
		rowStatus, rowSummary, _ := remoteCodingStickyStep(res)
		if rowStatus != codingStepInterrupted || rowSummary != "cancelled" {
			t.Fatalf("%s sticky = %s %q", status, rowStatus, rowSummary)
		}
		if !remoteCodingTurnNeedsInterrupt(false, res) || !remoteResultCancelled(res) {
			t.Fatalf("%s was not classified as a user stop", status)
		}
	}

	cancelRecord := &RemoteCodingSubAgentResult{Status: "interrupted", Summary: "task_cancelled", Error: "task_cancelled"}
	rr := remoteCodingStepToRunResult(step, cancelRecord)
	if rr.Status != v2.TaskSkipped || !codingRunResultCancelled(rr) {
		t.Fatalf("interrupted cancel record run result = %+v", rr)
	}
	rowStatus, rowSummary, _ := remoteCodingStickyStep(cancelRecord)
	if rowStatus != codingStepInterrupted || rowSummary != "cancelled" {
		t.Fatalf("interrupted cancel record sticky = %s %q", rowStatus, rowSummary)
	}
	if !remoteCodingTurnNeedsInterrupt(false, cancelRecord) || !remoteResultCancelled(cancelRecord) {
		t.Fatal("interrupted cancel record was not classified as a user stop")
	}

	recovery := &RemoteCodingSubAgentResult{Status: "interrupted", Summary: "Execution interrupted; read-only recovery probe required", Error: "execution context ended; side effects require read-only recovery probe"}
	if remoteCodingResultIsCancel(recovery) || remoteCodingTurnNeedsInterrupt(false, recovery) {
		t.Fatal("recovery interrupt with uncertain side effects was classified as a user stop")
	}
	rowStatus, rowSummary, _ = remoteCodingStickyStep(recovery)
	if rowStatus != codingStepInterrupted || rowSummary != "执行被中断，需要先做只读恢复检查。" {
		t.Fatalf("recovery sticky = %s %q", rowStatus, rowSummary)
	}
	if rr := remoteCodingStepToRunResult(step, recovery); codingRunResultCancelled(rr) {
		t.Fatalf("recovery run result classified as cancel: %+v", rr)
	}
}

// A multi-step turn with a crash-recovery interrupt must not count that row
// as a finished skip: the header said "1 skipped" while the step paragraph
// asked for a read-only recovery probe and the turn verdict was interrupted.
func TestMultiStepRecoveryInterruptIsNotCountedAsSkipped(t *testing.T) {
	withCodingExecLanguage(t, "zh-Hans")
	results := []v2.TaskRunResult{
		{TaskIndex: 1, Title: "实现", Status: v2.TaskPassed, Summary: "已完成第一步。"},
		{TaskIndex: 2, Title: "验证", Status: v2.TaskSkipped, Summary: "Execution interrupted; read-only recovery probe required"},
	}
	shown := formatCodingAgentUserFinish(results, false)
	if !strings.Contains(shown, "完成 1/2 个步骤") || !strings.Contains(shown, "1 个中断待恢复") {
		t.Fatalf("multi-step recovery outcome = %q", shown)
	}
	for _, banned := range []string{"1 个跳过", "recovery probe", "Execution interrupted", "已跳过"} {
		if strings.Contains(shown, banned) {
			t.Fatalf("multi-step recovery leaked %q: %q", banned, shown)
		}
	}
	if !strings.Contains(shown, "执行被中断，需要先做只读恢复检查。") {
		t.Fatalf("multi-step recovery paragraph = %q", shown)
	}
	if got := localCodingTurnOutcome(results, nil); got != "interrupted" {
		t.Fatalf("multi-step recovery turn outcome = %q, want interrupted", got)
	}

	// A localized recovery summary (e.g. read back from display text) is still
	// a recovery record, never delivered progress.
	localized := v2.TaskRunResult{Status: v2.TaskSkipped, Summary: "执行被中断，需要先做只读恢复检查。"}
	if !codingAgentSummaryIsRecoveryFallback(localized.Summary) || !codingRunResultNeedsRecovery(localized) {
		t.Fatal("localized recovery summary was not classified as recovery")
	}
	if got := localCodingTurnOutcome([]v2.TaskRunResult{localized}, nil); got != "interrupted" {
		t.Fatalf("localized recovery turn outcome = %q, want interrupted", got)
	}
	if got := formatCodingAgentResultParagraph(localized); got != "执行被中断，需要先做只读恢复检查。" {
		t.Fatalf("localized recovery paragraph = %q", got)
	}

	// An ordinary skip keeps its skipped label.
	plain := formatCodingAgentUserFinish([]v2.TaskRunResult{
		{TaskIndex: 1, Status: v2.TaskPassed, Summary: "done"},
		{TaskIndex: 2, Status: v2.TaskSkipped, Summary: "skipped"},
	}, false)
	if !strings.Contains(plain, "1 个跳过") || strings.Contains(plain, "中断待恢复") {
		t.Fatalf("ordinary skip outcome = %q", plain)
	}
}

// A remote cancel or recovery interrupt delivers nothing. The remote turn
// writer used to replace the stored delivery with an internal
// "status=cancelled iterations=0" line that the next prompt then quoted.
func TestRemoteStopTurnDoesNotStoreInternalStatusSummary(t *testing.T) {
	withCodingExecLanguage(t, "zh-Hans")
	h := &IMMessageHandler{}
	owner := stickyTestUserID(t)
	h.recordStickyRemoteCodingTurn(owner, "deploy", &RemoteCodingSubAgentResult{Status: "success", Summary: "已部署完成。"}, "completed")
	stops := []*RemoteCodingSubAgentResult{
		{Status: "cancelled", Summary: "Execution cancelled by user; no further remote tool work will be accepted.", Error: "task_cancelled"},
		{Status: "interrupted", Summary: "Execution interrupted; read-only recovery probe required", Error: "execution context ended; side effects require read-only recovery probe"},
	}
	for _, res := range stops {
		h.recordStickyRemoteCodingTurn(owner, "deploy", res, "")
		mem := h.getStickyCodingWorkbenchMemory(owner)
		if mem.LastSummary != "已部署完成。" {
			t.Fatalf("%s overwrote previous delivery with %q", res.Status, mem.LastSummary)
		}
		if strings.Contains(mem.LastSummary, "status=") || strings.Contains(strings.ToLower(mem.LastSummary), "cancelled") || strings.Contains(mem.LastSummary, "interrupted") {
			t.Fatalf("%s stored internal status summary: %q", res.Status, mem.LastSummary)
		}
	}
}

// A stopped step stores the canonical "cancelled" token for classification,
// but the checklist row renders its summary verbatim. The display projection
// must translate that internal token, and the localized label must still
// classify as a user stop so the strip/annotation logic does not regress.
func TestStoppedChecklistStepNoteIsLocalized(t *testing.T) {
	withCodingExecLanguage(t, "zh-Hans")
	zh := codingWorkbenchStepsSnapshot([]codingWorkbenchStepStatus{{Index: 2, Title: "实现", Status: codingStepInterrupted, Summary: "cancelled"}})
	if len(zh) != 1 || zh[0].Summary != "已取消" {
		t.Fatalf("zh checklist cancel note = %+v", zh)
	}
	if strings.Contains(strings.ToLower(zh[0].Summary), "cancelled") {
		t.Fatalf("internal cancel token leaked into checklist note: %q", zh[0].Summary)
	}
	if !isCodingExecCancelError(zh[0].Summary) || !codingStepRoundStillOpen(zh[0]) {
		t.Fatalf("localized cancel note lost classification: %q", zh[0].Summary)
	}
	if status, stop := mcpExecutionFromWorkbench(zh); status != mcpStatusCancelled || stop == nil || stop.Class != mcpStopUser {
		t.Fatalf("localized cancel row stop = %s %+v", status, stop)
	}
	if got := codingWorkbenchStepsSnapshot([]codingWorkbenchStepStatus{{Index: 1, Status: codingStepFailed, Summary: "exit status 1"}}); len(got) != 1 || got[0].Summary != "exit status 1" {
		t.Fatalf("non-cancel note changed: %+v", got)
	}

	withCodingExecLanguage(t, "en")
	en := codingWorkbenchStepsSnapshot([]codingWorkbenchStepStatus{{Index: 2, Status: codingStepInterrupted, Summary: "cancelled"}})
	if len(en) != 1 || en[0].Summary != "Cancelled" {
		t.Fatalf("en checklist cancel note = %+v", en)
	}
	if !isCodingExecCancelError(en[0].Summary) {
		t.Fatalf("en cancel note lost classification: %q", en[0].Summary)
	}
}

// The multi-step outcome header counts a crashed step as interrupted rather
// than skipped; a user-stopped step must get the same treatment instead of
// being tallied as one more skipped row.
func TestMultiStepStopIsNotCountedAsSkipped(t *testing.T) {
	withCodingExecLanguage(t, "zh-Hans")
	results := []v2.TaskRunResult{
		{TaskIndex: 1, Title: "实现", Status: v2.TaskPassed, Summary: "已完成第一步。"},
		{TaskIndex: 2, Title: "验证", Status: v2.TaskSkipped, Error: "cancelled"},
	}
	shown := formatCodingAgentUserFinish(results, false)
	if !strings.Contains(shown, "已停止：完成 1/2 个步骤") || !strings.Contains(shown, "1 个已停止") {
		t.Fatalf("multi-step stop outcome = %q", shown)
	}
	if strings.Contains(shown, "跳过") {
		t.Fatalf("stopped step counted as skipped: %q", shown)
	}
	withCodingExecLanguage(t, "en")
	en := formatCodingAgentUserFinish(results, false)
	if !strings.Contains(en, "Stopped: finished 1 of 2 steps") || !strings.Contains(en, "1 stopped") {
		t.Fatalf("en multi-step stop outcome = %q", en)
	}
}

// A failed step that lists its touched files used to print the host's fixed
// English "Created ..."/"Updated ..." sentences inside a Chinese report.
func TestFailedStepTouchedFilesFollowUILanguage(t *testing.T) {
	result := v2.TaskRunResult{
		Status:       v2.TaskFailed,
		Summary:      "Completed: created hello_world.cpp and ran it.",
		Error:        "coding SubAgent quality audit failed: 1 command(s) failed: cl -> break",
		FilesCreated: []string{"hello_world.cpp"},
	}
	withCodingExecLanguage(t, "zh-Hans")
	zh := formatCodingAgentResultParagraph(result)
	if !strings.Contains(zh, "新增 hello_world.cpp。") || strings.Contains(zh, "Created hello_world.cpp.") {
		t.Fatalf("zh failed touched files = %q", zh)
	}
	if !strings.Contains(zh, "`cl` 执行失败：break") {
		t.Fatalf("zh failed error = %q", zh)
	}
	withCodingExecLanguage(t, "zh-Hant")
	hant := formatCodingAgentResultParagraph(result)
	if !strings.Contains(hant, "新增 hello_world.cpp。") || strings.Contains(hant, "Created hello_world.cpp.") {
		t.Fatalf("zh-Hant failed touched files = %q", hant)
	}
	withCodingExecLanguage(t, "en")
	en := formatCodingAgentResultParagraph(result)
	if !strings.Contains(en, "Created hello_world.cpp.") || !strings.Contains(en, "`cl` failed: break") {
		t.Fatalf("en failed touched files = %q", en)
	}
}

// An empty model summary leaves the host-fact table with no answer language
// to infer; its header used to be English in a Chinese UI.
func TestEmptySummaryHostFactsFollowUILanguage(t *testing.T) {
	result := v2.TaskRunResult{Status: v2.TaskPassed, FilesModified: []string{"pkg/fix.go"}}
	withCodingExecLanguage(t, "zh-Hans")
	zh := formatCodingAgentResultParagraph(result)
	if !strings.Contains(zh, "## 文件改动（1 个文件）") || strings.Contains(zh, "## File changes") {
		t.Fatalf("zh empty-summary host facts = %q", zh)
	}
	withCodingExecLanguage(t, "en")
	en := formatCodingAgentResultParagraph(result)
	if !strings.Contains(en, "## File changes (1 file)") {
		t.Fatalf("en empty-summary host facts = %q", en)
	}
}

// A legacy checklist snapshot can still hold the adapter's English recovery
// note as the step note; the display projection localizes it both ways.
func TestRecoveryChecklistStepNoteIsLocalized(t *testing.T) {
	withCodingExecLanguage(t, "zh-Hans")
	zh := codingWorkbenchStepsSnapshot([]codingWorkbenchStepStatus{{Index: 2, Title: "实现", Status: codingStepInterrupted, Summary: "Execution interrupted; read-only recovery probe required"}})
	if len(zh) != 1 || zh[0].Summary != "执行被中断，需要先做只读恢复检查。" {
		t.Fatalf("zh recovery checklist note = %+v", zh)
	}
	if strings.Contains(zh[0].Summary, "recovery probe") {
		t.Fatalf("recovery note leaked English: %q", zh[0].Summary)
	}
	withCodingExecLanguage(t, "en")
	en := codingWorkbenchStepsSnapshot([]codingWorkbenchStepStatus{{Index: 2, Status: codingStepInterrupted, Summary: "执行被中断，需要先做只读恢复检查。"}})
	if len(en) != 1 || en[0].Summary != "Execution interrupted; read-only recovery probe required" {
		t.Fatalf("en recovery checklist note = %+v", en)
	}
}
