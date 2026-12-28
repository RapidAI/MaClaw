package guiapp

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib/codingagent"
	v2 "github.com/RapidAI/CodeClaw/corelib/workflow/v2"
)

func formatCodingAgentUserFinish(results []v2.TaskRunResult, cancelled bool) string {
	cancelled = cancelled || codingResultsCancelled(results)
	if len(results) == 0 {
		if cancelled {
			return codingExecText("Stopped before any coding step ran.", "在任何编程步骤运行前已停止。", "在任何編程步驟運行前已停止。")
		}
		return ""
	}
	parts := make([]string, 0, len(results)+2)
	multiStep := len(results) > 1
	if multiStep {
		parts = append(parts, codingAgentMultiStepOutcomeLine(results, cancelled))
	} else if cancelled && results[0].Status != v2.TaskPassed {
		parts = append(parts, codingExecText("Stopped before finishing.", "未完成便已停止。", "未完成便已停止。"))
	}
	for i, result := range results {
		if paragraph := formatCodingAgentResultParagraph(result); paragraph != "" {
			if multiStep {
				paragraph = codingAgentStepResultHeading(result, i+1) + "\n\n" + paragraph
			}
			parts = append(parts, paragraph)
		}
	}
	return strings.Join(parts, "\n\n")
}

func codingAgentMultiStepOutcomeLine(results []v2.TaskRunResult, cancelled bool) string {
	passed, failed, skipped, blocked, interrupted, stopped := 0, 0, 0, 0, 0, 0
	for _, result := range results {
		if codingRunResultCancelled(result) {
			// A stopped step is not an ordinary skip: the header used to
			// report the user's stop as one more skipped row.
			stopped++
			continue
		}
		if codingRunResultNeedsRecovery(result) {
			// A crash/expired-attempt interrupt is an open recovery record,
			// not a finished skip; the header must match the step paragraph
			// and the interrupted turn verdict.
			interrupted++
			continue
		}
		switch result.Status {
		case v2.TaskPassed:
			passed++
		case v2.TaskFailed:
			failed++
		case v2.TaskSkipped:
			skipped++
		case v2.TaskBlocked:
			blocked++
		}
	}
	total := len(results)
	if passed == total {
		return fmt.Sprintf(codingExecText(
			"Finished all %d steps.",
			"已完成全部 %d 个步骤。",
			"已完成全部 %d 個步驟。",
		), total)
	}
	if failed == total {
		return fmt.Sprintf(codingExecText(
			"Not finished: all %d steps failed.",
			"未完成：%d 个步骤均失败。",
			"未完成：%d 個步驟均失敗。",
		), total)
	}
	details := make([]string, 0, 4)
	if failed > 0 {
		details = append(details, fmt.Sprintf(codingExecText("%d failed", "%d 个失败", "%d 個失敗"), failed))
	}
	if interrupted > 0 {
		details = append(details, fmt.Sprintf(codingExecText("%d interrupted", "%d 个中断待恢复", "%d 個中斷待恢復"), interrupted))
	}
	if stopped > 0 {
		details = append(details, fmt.Sprintf(codingExecText("%d stopped", "%d 个已停止", "%d 個已停止"), stopped))
	}
	if skipped > 0 {
		details = append(details, fmt.Sprintf(codingExecText("%d skipped", "%d 个跳过", "%d 個跳過"), skipped))
	}
	if blocked > 0 {
		details = append(details, fmt.Sprintf(codingExecText("%d not started", "%d 个未开始", "%d 個未開始"), blocked))
	}
	detail := ""
	if len(details) > 0 {
		detail = "; " + strings.Join(details, "; ")
	}
	if cancelled {
		return fmt.Sprintf(codingExecText(
			"Stopped: finished %d of %d steps%s.",
			"已停止：完成 %d/%d 个步骤%s。",
			"已停止：完成 %d/%d 個步驟%s。",
		), passed, total, detail)
	}
	return fmt.Sprintf(codingExecText(
		"Finished %d of %d steps%s.",
		"完成 %d/%d 个步骤%s。",
		"完成 %d/%d 個步驟%s。",
	), passed, total, detail)
}

func codingAgentStepResultHeading(result v2.TaskRunResult, ordinal int) string {
	number := result.TaskIndex
	if number <= 0 {
		number = ordinal
	}
	title := codingAgentResultTitle(result.Title)
	if !codingAgentResultUntitled(title) {
		return fmt.Sprintf(codingExecText("### Step %d: %s", "### 步骤 %d：%s", "### 步驟 %d：%s"), number, title)
	}
	return fmt.Sprintf(codingExecText("### Step %d", "### 步骤 %d", "### 步驟 %d"), number)
}

// codingExecLanguageIsChinese reports a Chinese UI locale (zh-Hans/zh-Hant).
func codingExecLanguageIsChinese() bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(codingExecCurrentLang())), "zh")
}

func formatCodingAgentResultParagraph(result v2.TaskRunResult) string {
	summary := stripCodingAgentAuditSections(result.Summary)
	if strings.TrimSpace(summary) == "" {
		// An empty summary gives the host-fact renderer no answer language to
		// infer from; use the UI locale so a stopped/failed step's file and
		// verification facts do not come out in the other language.
		summary = codingagent.AppendFinalAnswerHostFactsWithFileChangesLang(summary, result.FilesCreated, result.FilesModified, codingTaskRunFileChangeFacts(result.FileChanges), codingTaskRunVerificationFacts(result.CommandsRun), codingExecLanguageIsChinese())
	} else {
		summary = codingagent.AppendFinalAnswerHostFactsWithFileChanges(summary, result.FilesCreated, result.FilesModified, codingTaskRunFileChangeFacts(result.FileChanges), codingTaskRunVerificationFacts(result.CommandsRun))
	}
	err := formatCodingAgentVisibleError(result.Error)
	title := codingAgentResultTitle(result.Title)
	files := formatCodingAgentTouchedFiles(result.FilesCreated, result.FilesModified)
	if codingRunResultCancelled(result) {
		// A stop is not a failed delivery: never surface the internal cancel
		// token ("cancelled"), the stock "任务运行错误" fallback, or the
		// runtime's crash-recovery note. Real model progress text still reads
		// as the step's result.
		if summary != "" && !codingAgentSummaryIsCancelFallback(summary) && !codingAgentSummaryIsIterationFallback(summary) && !codingAgentSummaryIsRecoveryFallback(summary) {
			return summary
		}
		return ""
	}
	switch result.Status {
	case v2.TaskFailed:
		if codingGoalTurnStillOpen(result.Error) {
			// The host keeps this step open and arms the next goal turn
			// itself. The budget handoff used to be shown here even though no
			// budget was spent, and it asked the person to send the message
			// the host was already about to send. Keep the turn's own progress
			// text; say nothing about limits.
			if summary != "" && !codingAgentSummaryIsIterationFallback(summary) {
				return summary
			}
			return codingGoalStepContinuesParagraph()
		}
		if codingLoopMutationStalled(result.Error) {
			note := codingMutationStalledParagraph(result.Error)
			if summary != "" && !codingAgentSummaryIsIterationFallback(summary) && !codingAgentSummaryLooksSuccessful(summary) {
				return summary + "\n\n" + note
			}
			return note
		}
		if codingLoopExplorationStalled(result.Error) {
			note := codingExplorationStalledParagraph(result.Error)
			if summary != "" && !codingAgentSummaryIsIterationFallback(summary) && !codingAgentSummaryLooksSuccessful(summary) {
				return summary + "\n\n" + note
			}
			return note
		}
		if codingLoopIterationExhausted(result.Error) {
			limit := codingIterationLimitParagraph()
			if summary != "" && !codingAgentSummaryIsIterationFallback(summary) && !codingAgentSummaryLooksSuccessful(summary) {
				return summary + "\n\n" + limit
			}
			return limit
		}
		if err != "" && codingAgentSummaryLooksSuccessful(summary) {
			if files != "" {
				return files + "\n\n" + err
			}
			return err
		}
		if summary != "" {
			if err != "" && !strings.Contains(summary, err) && !strings.Contains(summary, result.Error) &&
				!(strings.Contains(summary, "step verify FAIL:") && strings.HasPrefix(strings.TrimSpace(result.Error), "step verification failed:")) {
				return summary + "\n\n" + err
			}
			return summary
		}
		if files != "" && err != "" {
			return files + "\n\n" + err
		}
		if codingAgentResultUntitled(title) {
			title = codingExecText("Untitled task", "该步骤", "該步驟")
		}
		if err != "" {
			return fmt.Sprintf(codingExecText("%s did not finish.\n\n%s", "%s未完成。\n\n%s", "%s未完成。\n\n%s"), title, err)
		}
		return fmt.Sprintf(codingExecText("%s did not finish.", "%s未完成。", "%s未完成。"), title)
	case v2.TaskSkipped:
		if mcpSkipIsReviewHandoff(result.Error) || mcpSkipIsReviewHandoff(summary) || mcpSkipIsReviewHandoff(err) {
			return mcpReviewHandoffErrorText
		}
		if codingAgentSummaryIsRecoveryFallback(summary) || codingAgentSummaryIsRecoveryFallback(result.Error) {
			// A crash or expired-attempt interrupt is not an ordinary skip.
			// Say what the workspace needs instead of leaking the runtime's
			// English recovery note or the generic "已跳过" wording.
			recovery := codingInterruptedRecoveryText()
			if err != "" && err != recovery {
				return recovery + "\n\n" + err
			}
			return recovery
		}
		if err != "" {
			// A workspace-probe failure is already one sentence. Prefixing the
			// phase title repeats the objective and brings "Skipped" back.
			if strings.HasPrefix(err, "工作区检查失败") {
				return err
			}
			if codingAgentResultUntitled(title) {
				title = codingExecText("Untitled task", "这一步", "這一步")
			}
			return fmt.Sprintf(codingExecText("Skipped %s: %s", "已跳过 %s：%s", "已跳過 %s：%s"), title, err)
		}
		if summary != "" {
			return summary
		}
		if codingAgentResultUntitled(title) {
			return codingExecText("Skipped Untitled task.", "已跳过这一步。", "已跳過這一步。")
		}
		return fmt.Sprintf(codingExecText("Skipped %s.", "已跳过 %s。", "已跳過 %s。"), title)
	case v2.TaskBlocked:
		// A blocked step never ran; the report must not call it skipped or
		// finished. The dependency reason tells the user why it is open.
		if err != "" {
			if codingAgentResultUntitled(title) {
				title = codingExecText("Untitled task", "这一步", "這一步")
			}
			return fmt.Sprintf(codingExecText("Not started %s: %s", "未开始 %s：%s", "未開始 %s：%s"), title, err)
		}
		if codingAgentResultUntitled(title) {
			return codingExecText("Not started Untitled task.", "这一步还没有开始。", "這一步還沒有開始。")
		}
		return fmt.Sprintf(codingExecText("Not started %s.", "未开始 %s。", "未開始 %s。"), title)
	default:
		if summary != "" {
			return summary
		}
		if files != "" {
			return files
		}
		if codingAgentResultUntitled(title) {
			return codingExecText("Finished Untitled task.", "已完成。", "已完成。")
		}
		return fmt.Sprintf(codingExecText("Finished %s.", "已完成 %s。", "已完成 %s。"), title)
	}
}

// codingWorkbenchStickyCarry is what the next turn reads as the previous
// delivery. The user already saw every finished step. Sticky memory used to
// keep only the last executor Summary, so a later turn had to rediscover the
// earlier steps from the tree. The carry is those step paragraphs, not the
// chat wrapper around them (the read-only note, the finished-count line).
// A single step whose visible paragraph is that summary stays unchanged.
// The stored text has no recovery marker: the next prompt would treat the
// marker as a missing measurement.
func codingWorkbenchStickyCarry(results []v2.TaskRunResult, lastStep string) string {
	lastStep = strings.TrimSpace(lastStep)
	steps := codingWorkbenchCarrySteps(results)
	if len(steps) == 0 {
		return lastStep
	}
	if len(steps) == 1 {
		one := steps[0]
		strippedLast := strings.TrimSpace(strings.ReplaceAll(stripCodingAgentAuditSections(lastStep), codingSubAgentRecoveryMarker, ""))
		if lastStep != "" && (one == lastStep || one == strippedLast) {
			return lastStep
		}
		if utf8.RuneCountInString(one) <= codingSubAgentModelSummaryMaxRunes {
			return one
		}
		// The verify line and the latest numbers sit at the end.
		return truncateRunesV2Tail(one, codingSubAgentModelSummaryMaxRunes)
	}
	return codingFitStepCarry(steps, codingSubAgentModelSummaryMaxRunes)
}

func codingWorkbenchCarrySteps(results []v2.TaskRunResult) []string {
	steps := make([]string, 0, len(results))
	for _, result := range results {
		// A skip or block notice is host bookkeeping. Keeping it as the
		// protected tail pushes out the step that actually ran. A stopped
		// step delivered nothing either.
		if result.Status == v2.TaskSkipped || result.Status == v2.TaskBlocked || codingRunResultCancelled(result) {
			continue
		}
		paragraph := strings.TrimSpace(strings.ReplaceAll(formatCodingAgentResultParagraph(result), codingSubAgentRecoveryMarker, ""))
		// The host limit sentence is not a delivery. Storing it alone replaces
		// the previous turn's results with "send another message".
		if paragraph == "" || paragraph == codingIterationLimitParagraph() || paragraph == codingGoalStepContinuesParagraph() {
			continue
		}
		steps = append(steps, paragraph)
	}
	return steps
}

// codingFitStepCarry keeps the latest step whole inside the summary cap.
// Earlier steps are packed from the newest backward, so a long first step
// does not crowd out a later measurement. A step that only partly fits keeps
// its ending. When the latest step itself exceeds the cap, its ending stays
// and half the cap remains for the earlier steps. The cut is a hard rune
// trim and does not add a recovery marker.
func codingFitStepCarry(steps []string, max int) string {
	if max <= 0 || len(steps) == 0 {
		return ""
	}
	tail := steps[len(steps)-1]
	if len(steps) == 1 {
		return truncateRunesV2Tail(tail, max)
	}
	sep := "\n\n"
	sepN := utf8.RuneCountInString(sep)
	tailN := utf8.RuneCountInString(tail)
	// A tail that fills the cap, or leaves no room for the separator, used to
	// be stored alone. The earlier measurement then disappeared.
	if tailN >= max || max-tailN-sepN < 1 {
		return codingFitOversizedTail(steps, max)
	}
	budget := max - tailN - sepN
	earlier := steps[:len(steps)-1]
	picked := make([]string, len(earlier))
	used := 0
	for i := len(earlier) - 1; i >= 0; i-- {
		step := earlier[i]
		gap := 0
		if used > 0 {
			gap = sepN
		}
		need := gap + utf8.RuneCountInString(step)
		if used+need <= budget {
			picked[i] = step
			used += need
			continue
		}
		room := budget - used - gap
		if room > 0 {
			picked[i] = truncateRunesV2Tail(step, room)
		}
		break
	}
	var b strings.Builder
	for _, part := range picked {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteString(sep)
		}
		b.WriteString(part)
	}
	head := strings.TrimSpace(b.String())
	if head == "" {
		return tail
	}
	return head + sep + tail
}

// codingFitOversizedTail keeps the ending of a last step that does not fit
// in the cap, and still leaves room for the earlier deliveries. Giving the
// whole cap to that step would drop a measurement the next turn needs.
func codingFitOversizedTail(steps []string, max int) string {
	tail := steps[len(steps)-1]
	sep := "\n\n"
	sepN := utf8.RuneCountInString(sep)
	older := codingFitStepCarry(steps[:len(steps)-1], max/2)
	if older == "" {
		return truncateRunesV2Tail(tail, max)
	}
	room := max - utf8.RuneCountInString(older) - sepN
	if room < 1 {
		return truncateRunesV2Tail(tail, max)
	}
	return older + sep + truncateRunesV2Tail(tail, room)
}

func truncateRunesV2Tail(s string, max int) string {
	if max <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= max {
		return strings.TrimSpace(s)
	}
	return strings.TrimSpace(string(runes[len(runes)-max:]))
}

// codingRoundConclusion makes the streamed finish name the blocker the
// checklist still holds. A review wait is not a skip and not a failure.
// A real failed step stays in the text, and so does the open review.
// "Stopped before finishing." is left as the goal bar reads it.
func codingRoundConclusion(report string, steps []codingWorkbenchStepStatus) string {
	report = strings.TrimSpace(report)
	failed := false
	review := false
	for _, st := range steps {
		switch strings.TrimSpace(st.Status) {
		case codingStepFailed, codingStepVerifyFail:
			failed = true
		}
		if codingPlanStepIsReviewHandoff(st) || strings.TrimSpace(st.BlockReason) == "等待子任务审阅" {
			review = true
		}
	}
	if review || failed {
		// A review-only tally's "still failed" is not a failed step. A real
		// failure keeps that count. Skip lines that only restate a review or
		// a prior step are not the blocker, with or without that failure.
		report = codingDropReviewSkipTally(report, review && !failed)
	}
	notes := []string(nil)
	if failed {
		notes = codingRoundOpenFailureNotes(steps)
		genericCovered := strings.Contains(report, "still failed") || strings.Contains(report, "did not finish")
		for _, note := range notes {
			if note == "" || strings.Contains(report, note) {
				continue
			}
			if genericCovered && codingRoundNoteIsGenericFailure(note) {
				continue
			}
			report = codingAppendRoundParagraph(report, note)
		}
	}
	if review && !strings.Contains(report, mcpReviewHandoffErrorText) && !strings.Contains(report, "等待子任务审阅") {
		report = codingAppendRoundParagraph(report, mcpReviewHandoffErrorText)
	}
	// Only notes that are actually in the text can lead. A generic
	// "did not finish" line that the tally already covers was not added.
	leadNotes := make([]string, 0, len(notes))
	for _, note := range notes {
		if note != "" && strings.Contains(report, note) {
			leadNotes = append(leadNotes, note)
		}
	}
	return codingLeadRoundBlocker(report, failed, review, leadNotes)
}

func codingAppendRoundParagraph(report, paragraph string) string {
	paragraph = strings.TrimSpace(paragraph)
	if paragraph == "" {
		return strings.TrimSpace(report)
	}
	report = strings.TrimSpace(report)
	if report == "" {
		return paragraph
	}
	return report + "\n\n" + paragraph
}

// codingLeadRoundBlocker puts the open blocker in the first paragraph.
// A step's own failure summary leads. The "still failed" count stays after
// that summary. A generic "did not finish" note does not replace the count.
// "Stopped before finishing." stays first: the goal bar reads that sentence.
func codingLeadRoundBlocker(report string, failed, review bool, notes []string) string {
	report = strings.TrimSpace(report)
	if report == "" || (!failed && !review) {
		return report
	}
	parts := codingRoundParagraphs(report)
	if len(parts) == 0 {
		return report
	}
	if strings.Contains(parts[0], "Stopped before finishing.") {
		return report
	}
	var leads []string
	if failed {
		if codingOpeningNamesFailure(parts[0], notes) {
			return report
		}
		leads = notes
	} else {
		if strings.Contains(parts[0], mcpReviewHandoffErrorText) || strings.Contains(parts[0], "等待子任务审阅") {
			return report
		}
		leads = []string{mcpReviewHandoffErrorText}
	}
	return codingMoveParagraphsFirst(parts, leads)
}

// codingOpeningNamesFailure reports whether the first paragraph already
// states the blocker. A count such as "still failed" does not name a step
// whose own summary is still later in the text.
func codingOpeningNamesFailure(opening string, notes []string) bool {
	named := false
	for _, note := range notes {
		if note == "" {
			continue
		}
		if strings.Contains(opening, note) {
			named = true
			continue
		}
		if !codingRoundNoteIsGenericFailure(note) {
			return false
		}
	}
	if named {
		return true
	}
	return strings.Contains(opening, "still failed") || strings.Contains(opening, "did not finish")
}

func codingRoundNoteIsGenericFailure(note string) bool {
	note = strings.TrimSpace(note)
	return note == "A step did not finish." || strings.HasSuffix(note, " did not finish.")
}

func codingRoundParagraphs(report string) []string {
	raw := strings.Split(report, "\n\n")
	parts := make([]string, 0, len(raw))
	for _, part := range raw {
		part = strings.TrimSpace(part)
		if part != "" {
			parts = append(parts, part)
		}
	}
	return parts
}

func codingMoveParagraphsFirst(parts, leads []string) string {
	lead := make(map[string]bool, len(leads))
	for _, item := range leads {
		item = strings.TrimSpace(item)
		if item != "" {
			lead[item] = true
		}
	}
	front := make([]string, 0, len(leads))
	rest := make([]string, 0, len(parts))
	seen := make(map[string]bool, len(leads))
	for _, part := range parts {
		if lead[part] {
			if !seen[part] {
				front = append(front, part)
				seen[part] = true
			}
			continue
		}
		rest = append(rest, part)
	}
	for _, item := range leads {
		item = strings.TrimSpace(item)
		if item == "" || seen[item] {
			continue
		}
		front = append(front, item)
		seen[item] = true
	}
	return strings.TrimSpace(strings.Join(append(front, rest...), "\n\n"))
}

// codingRoundOpenFailureNotes is the failure the checklist still holds when
// this round's own tally only described the steps it executed.
func codingRoundOpenFailureNotes(steps []codingWorkbenchStepStatus) []string {
	notes := make([]string, 0, 1)
	for _, st := range steps {
		switch strings.TrimSpace(st.Status) {
		case codingStepFailed, codingStepVerifyFail:
		default:
			continue
		}
		note := strings.TrimSpace(st.Summary)
		if note == "" {
			title := strings.TrimSpace(st.Title)
			if title == "" && st.Index > 0 {
				title = fmt.Sprintf("T%d", st.Index)
			}
			if title == "" {
				note = "A step did not finish."
			} else {
				note = title + " did not finish."
			}
		}
		notes = append(notes, note)
	}
	return notes
}

func codingDropReviewSkipTally(report string, dropFailureTally bool) string {
	parts := strings.Split(report, "\n\n")
	kept := make([]string, 0, len(parts))
	for _, part := range parts {
		trim := strings.TrimSpace(part)
		if trim == "" {
			continue
		}
		if dropFailureTally && strings.Contains(trim, "still failed") {
			continue
		}
		if strings.HasPrefix(trim, "Skipped ") || trim == "Skipped this step." {
			if strings.Contains(trim, mcpReviewHandoffErrorText) || strings.Contains(trim, "prior step") || strings.Contains(trim, "等待子任务审阅") || strings.Contains(strings.ToLower(trim), "waiting_child") {
				continue
			}
		}
		kept = append(kept, trim)
	}
	return strings.Join(kept, "\n\n")
}

func formatCodingWorkbenchUserAnswer(kind codingRequestKind, results []v2.TaskRunResult, cancelled bool) string {
	finish := strings.TrimSpace(formatCodingAgentUserFinish(results, cancelled))
	if kind != codingRequestInquiry {
		return finish
	}
	note := codingExecText("Read-only check: no files were modified.", "只读检查：未修改任何文件。", "唯讀檢查：未修改任何檔案。")
	if finish == "" {
		return note
	}
	if strings.Contains(finish, note) {
		return finish
	}
	return finish + "\n\n" + note
}

func codingAgentFinishNeedsToken(finish string, _ *CodingSubAgentResult, _ []v2.TaskRunResult, _ bool) bool {
	// Mid-turn model tokens go to the collapsed thinking pane. The visible
	// answer is this finish text, even when it matches Summary.
	return strings.TrimSpace(finish) != ""
}

func emitCodingAgentFinishToken(onToken func(string), report string, results []v2.TaskRunResult, cancelled bool) {
	if onToken == nil || !codingAgentFinishNeedsToken(report, nil, results, cancelled) {
		return
	}
	onToken("\n\n" + report)
}

// codingRunResultCancelled reports a plan-step result that records a stop
// rather than a failure. Mirrors codingResultCancelled for the run-result
// shape used by the finish formatter and sticky outcome.
func codingRunResultCancelled(result v2.TaskRunResult) bool {
	errText := strings.TrimSpace(result.Error)
	switch result.Status {
	case v2.TaskSkipped, v2.TaskBlocked:
		return isCodingExecCancelError(errText)
	case v2.TaskFailed:
		return codingLoopCancelToken(errText)
	default:
		return false
	}
}

func codingResultsCancelled(results []v2.TaskRunResult) bool {
	for _, result := range results {
		if codingRunResultCancelled(result) {
			return true
		}
	}
	return false
}

// codingRunResultNeedsRecovery reports a skipped row that is an open
// crash/expired-attempt recovery record rather than an ordinary skip.
func codingRunResultNeedsRecovery(result v2.TaskRunResult) bool {
	if result.Status != v2.TaskSkipped || codingRunResultCancelled(result) {
		return false
	}
	return codingAgentSummaryIsRecoveryFallback(result.Summary) || codingAgentSummaryIsRecoveryFallback(result.Error)
}

// codingAgentSummaryIsCancelFallback reports the stock stop summary the host
// synthesizes when the model returned no final text.
func codingAgentSummaryIsCancelFallback(summary string) bool {
	summary = strings.TrimSpace(summary)
	if summary == "" || codingLoopCancelToken(summary) {
		return true
	}
	lower := strings.ToLower(summary)
	if strings.HasPrefix(lower, "execution cancelled by user") || strings.HasPrefix(lower, "execution canceled by user") {
		return true
	}
	return strings.HasPrefix(summary, "任务已停止") || strings.HasPrefix(summary, "任务已中断")
}

// codingAgentSummaryIsRecoveryFallback reports the runtime adapter's stock
// crash/stale-attempt interrupt note ("read-only recovery probe required").
// It is host bookkeeping, not model progress, and must be localized at the
// display boundary rather than shown as the adapter's English sentence.
func codingAgentSummaryIsRecoveryFallback(summary string) bool {
	lower := strings.ToLower(strings.TrimSpace(summary))
	if lower == "" {
		return false
	}
	if strings.Contains(lower, "read-only recovery probe") ||
		strings.Contains(lower, "recovery probe required") ||
		strings.Contains(lower, "coding runtime data directory was replaced") {
		return true
	}
	// Display localization must not turn a host recovery record into prose
	// that later classification reads as the model's delivered progress.
	return strings.Contains(summary, "只读恢复检查") || strings.Contains(summary, "唯讀復原檢查")
}

// codingInterruptedRecoveryText is the localized recovery instruction for a
// crash or expired-attempt interrupt. The English branch keeps the runtime
// adapter's exact sentence so English behavior and classification stay intact.
func codingInterruptedRecoveryText() string {
	return codingExecText(
		"Execution interrupted; read-only recovery probe required",
		"执行被中断，需要先做只读恢复检查。",
		"執行被中斷，需要先做唯讀復原檢查。",
	)
}

func codingAgentSummaryIsIterationFallback(summary string) bool {
	summary = strings.TrimSpace(summary)
	return strings.HasPrefix(summary, "任务运行错误") ||
		strings.Contains(strings.ToLower(summary), "max iterations reached") ||
		summary == codingGoalStepContinuesParagraph()
}

func codingIterationLimitParagraph() string {
	return codingExecText(
		"This round hit the iteration limit. Send another message to continue.",
		"这一轮到了迭代上限。再发一条消息可以接着做。",
		"這一輪到了迭代上限。再發一條消息可以接著做。",
	)
}

func codingLoopMutationStalled(errText string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(errText)), codingMutationStalledErrorPrefix)
}

func codingLoopExplorationStalled(errText string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(errText)), codingExplorationStalledErrorPrefix)
}

func codingExplorationStalledIterations(errText string) int {
	lower := strings.ToLower(strings.TrimSpace(errText))
	const marker = "saturated after "
	idx := strings.Index(lower, marker)
	if idx < 0 {
		return 0
	}
	rest := lower[idx+len(marker):]
	n := 0
	for i := 0; i < len(rest); i++ {
		ch := rest[i]
		if ch < '0' || ch > '9' {
			break
		}
		n = n*10 + int(ch-'0')
	}
	return n
}

func codingExplorationStalledParagraph(errText string) string {
	if n := codingExplorationStalledIterations(errText); n > 0 {
		return fmt.Sprintf(
			codingExecText(
				"Stopped after %d read-only exploration iterations without new progress; automatic continuation was paused by the exploration stall guard. Review the findings above or narrow the scope before continuing.",
				"只读探查在共执行 %d 次迭代后未产生新进展，自动续轮已被探索停滞保护暂停。请查看上方已收集结论，或缩小范围后再继续。",
				"唯讀探查在共執行 %d 次迭代後未產生新進展，自動續輪已被探索停滯保護暫停。請查看上方已收集結論，或縮小範圍後再繼續。",
			),
			n,
		)
	}
	return codingExecText(
		"Stopped because read-only exploration saturated; automatic continuation was paused by the exploration stall guard. Review the findings above or narrow the scope before continuing.",
		"只读探查已饱和且未产生新进展，自动续轮已被探索停滞保护暂停。请查看上方已收集结论，或缩小范围后再继续。",
		"唯讀探查已飽和且未產生新進展，自動續輪已被探索停滯保護暫停。請查看上方已收集結論，或縮小範圍後再繼續。",
	)
}

func codingMutationStalledIterations(errText string) int {
	lower := strings.ToLower(strings.TrimSpace(errText))
	const marker = "no workspace mutation in "
	idx := strings.Index(lower, marker)
	if idx < 0 {
		return 0
	}
	rest := lower[idx+len(marker):]
	n := 0
	for i := 0; i < len(rest); i++ {
		ch := rest[i]
		if ch < '0' || ch > '9' {
			break
		}
		n = n*10 + int(ch-'0')
	}
	return n
}

func codingMutationStalledParagraph(errText string) string {
	if n := codingMutationStalledIterations(errText); n > 0 {
		return fmt.Sprintf(
			codingExecText(
				"Stopped after %d iterations with no file changes; automatic continuation was paused by the stall guard. Narrow the scope or confirm the next decision before continuing.",
				"已连续 %d 次迭代未修改任何文件，自动续轮已被停滞保护暂停。请缩小修改范围或确认下一步决策后再继续。",
				"已連續 %d 次迭代未修改任何檔案，自動續輪已被停滯保護暫停。請縮小修改範圍或確認下一步決策後再繼續。",
			),
			n,
		)
	}
	return codingExecText(
		"Stopped because no files were changed; automatic continuation was paused by the stall guard. Narrow the scope or confirm the next decision before continuing.",
		"由于连续未修改任何文件，自动续轮已被停滞保护暂停。请缩小修改范围或确认下一步决策后再继续。",
		"由於連續未修改任何檔案，自動續輪已被停滯保護暫停。請縮小修改範圍或確認下一步決策後再繼續。",
	)
}

// codingGoalStepContinuesParagraph is the whole answer for a goal turn whose
// step the host keeps open. It is host bookkeeping, not work, so the sticky
// carry must not store it as the turn's result.
func codingGoalStepContinuesParagraph() string {
	return codingExecText(
		"This step continues in the next round.",
		"这一步还没交付，系统会继续推进。",
		"這一步還沒交付，系統會繼續推進。",
	)
}

// codingWorkbenchResultsForReport drops an iteration-cap handoff from the
// visible answer once the next round is already queued. A real failure in
// the same turn stays.
func codingWorkbenchResultsForReport(results []v2.TaskRunResult, continuing bool) []v2.TaskRunResult {
	kept := make([]v2.TaskRunResult, 0, len(results))
	for _, result := range results {
		if strings.TrimSpace(string(result.Status)) == "" {
			continue
		}
		if continuing && result.Status == v2.TaskFailed && codingLoopIterationExhausted(result.Error) {
			continue
		}
		kept = append(kept, result)
	}
	return kept
}

// codingAgentResultUntitled reports whether the step has no real title.
// codingAgentResultTitle maps an empty title to the English placeholder
// "Untitled task"; step-outcome paragraphs keep the English wording and swap
// in a localized step reference for Chinese UIs so "Untitled task" never
// leaks into a translated report.
func codingAgentResultUntitled(title string) bool {
	title = strings.TrimSpace(title)
	return title == "" || title == "Untitled task"
}

func codingAgentResultTitle(title string) string {
	title = strings.TrimSpace(title)
	if isGoalSystemContinuation(title) {
		return goalContinuationDisplayTitle(title)
	}
	return strings.TrimSpace(compactSubAgentTaskTitle(title))
}

func formatCodingAgentVisibleError(err string) string {
	err = strings.TrimSpace(compactSubAgentErrorSummary(err))
	if err == "" {
		return ""
	}
	if condensed := condenseGitWorkspaceProbeError(err); condensed != "" {
		return condensed
	}
	stripped := stripCodingAgentAuditErrorPrefix(err)
	if detail, ok := codingAgentFailedCommandDetail(stripped); ok {
		return formatCodingAgentFailedCommand(detail)
	}
	if stripped == "" {
		return codingExecText("Checks did not pass.", "检查未通过。", "檢查未通過。")
	}
	if codingLoopCancelToken(stripped) {
		return codingExecText("Stopped.", "已停止。", "已停止。")
	}
	if strings.Contains(strings.ToLower(stripped), "coding runtime data directory was replaced") {
		return codingExecText(
			"The coding runtime data directory was replaced. Inspect the workspace before continuing.",
			"编程运行数据目录已更换，请先检查工作区再继续。",
			"編程運行資料目錄已更換，請先檢查工作區再繼續。",
		)
	}
	if codingAgentSummaryIsRecoveryFallback(stripped) {
		return codingInterruptedRecoveryText()
	}
	return stripped
}

// condenseGitWorkspaceProbeError replaces a git status dump (the phase
// contract plus one warning per unreadable directory) with one sentence.
func condenseGitWorkspaceProbeError(err string) string {
	// Only the probe's own error. A later command that says "Permission denied"
	// or "could not open directory" is a real step failure and must stay.
	if !strings.Contains(err, "read-only git status") {
		return ""
	}
	if strings.Contains(err, "could not open directory") || strings.Contains(err, "Permission denied") || strings.Contains(err, "unable to access") {
		return "工作区检查失败：git 无法读取工作目录中的部分文件夹，这一步没有开始。"
	}
	line := err
	if i := strings.IndexAny(line, "\r\n"); i >= 0 {
		line = strings.TrimSpace(line[:i])
	}
	return capGoalPromptRunes(line, 180)
}

func stripCodingAgentAuditErrorPrefix(err string) string {
	lower := strings.ToLower(strings.TrimSpace(err))
	err = strings.TrimSpace(err)
	for _, prefix := range []string{
		"coding subagent quality audit failed: ",
		"coding subagent quality audit failed",
		"quality audit failed: ",
		"quality audit failed",
	} {
		if strings.HasPrefix(lower, prefix) {
			return strings.TrimSpace(err[len(prefix):])
		}
	}
	return err
}

func codingAgentFailedCommandDetail(err string) (string, bool) {
	lower := strings.ToLower(err)
	const marker = "command(s) failed:"
	idx := strings.Index(lower, marker)
	if idx < 0 {
		return "", false
	}
	detail := strings.TrimSpace(err[idx+len(marker):])
	if detail == "" {
		return "", false
	}
	return detail, true
}

func formatCodingAgentFailedCommand(detail string) string {
	cmd, diag, found := strings.Cut(detail, " -> ")
	cmd = strings.TrimSpace(cmd)
	diag = strings.TrimSpace(diag)
	if cmd == "" {
		return codingExecText("A command failed.", "命令执行失败。", "命令執行失敗。")
	}
	if found && diag != "" {
		return fmt.Sprintf(codingExecText("`%s` failed: %s", "`%s` 执行失败：%s", "`%s` 執行失敗：%s"), cmd, diag)
	}
	return fmt.Sprintf(codingExecText("`%s` failed.", "`%s` 执行失败。", "`%s` 執行失敗。"), cmd)
}

func codingTaskRunFileChangeFacts(changes []v2.TaskFileChange) []codingagent.FinalAnswerFileChangeFact {
	if len(changes) == 0 {
		return nil
	}
	out := make([]codingagent.FinalAnswerFileChangeFact, 0, len(changes))
	for _, change := range changes {
		path := strings.TrimSpace(change.Path)
		if path == "" {
			continue
		}
		out = append(out, codingagent.FinalAnswerFileChangeFact{
			Path:      path,
			Created:   change.Created,
			Deleted:   change.Deleted,
			Added:     change.Added,
			Removed:   change.Removed,
			HasCounts: change.HasCounts,
		})
	}
	return out
}

func codingSubAgentTaskFileChanges(stat *SubAgentDiffStat, filesCreated []string) []v2.TaskFileChange {
	if stat == nil || len(stat.FileStats) == 0 {
		return nil
	}
	out := make([]v2.TaskFileChange, 0, len(stat.FileStats))
	for _, file := range stat.FileStats {
		path := strings.TrimSpace(file.Path)
		if path == "" {
			continue
		}
		created := false
		for _, createdPath := range filesCreated {
			if subAgentDiffEvidencePathsMatch(path, createdPath) {
				created = true
				break
			}
		}
		out = append(out, v2.TaskFileChange{
			Path:      path,
			Created:   created,
			Deleted:   file.Deleted,
			Added:     file.Insertions,
			Removed:   file.Deletions,
			HasCounts: file.HasCounts,
		})
	}
	return out
}

func stripCodingAgentAuditSections(text string) string {
	return codingagent.StripFinalAnswerAuditSections(text)
}

func formatCodingSubAgentUserAnswer(result *CodingSubAgentResult) string {
	if result == nil {
		return ""
	}
	return formatCodingAgentResultParagraph(v2.TaskRunResult{
		Status:        taskExecStatusToRunResult(result.Status),
		Summary:       result.Summary,
		Error:         result.Error,
		FilesCreated:  result.FilesCreated,
		FilesModified: result.FilesModified,
		FileChanges:   codingSubAgentTaskFileChanges(result.DiffStat, result.FilesCreated),
		CommandsRun:   codingSubAgentVerificationEvidence(result.CommandsRun, result.lastEditSeq),
	})
}

// codingFailedStepSummary is the text a failed step keeps. An empty model
// answer leaves the interruption on Error. A success-shaped summary is not
// that failure. The checklist and the finish both read this text.
func codingFailedStepSummary(summary, errText string) string {
	summary = strings.TrimSpace(summary)
	if strings.TrimSpace(errText) == "" {
		return summary
	}
	visible := strings.TrimSpace(formatCodingAgentVisibleError(errText))
	if visible == "" {
		return summary
	}
	note := codingStepChecklistNote(summary)
	if note == "" || codingAgentSummaryLooksSuccessful(note) || codingAgentSummaryLooksSuccessful(summary) {
		return visible
	}
	return summary
}

func codingAgentSummaryLooksSuccessful(summary string) bool {
	summary = strings.TrimSpace(summary)
	if summary == "" {
		return false
	}
	lower := strings.ToLower(summary)
	cleaned := lower
	for _, zeroPhrase := range []string{
		"0 failed",
		"0 failures",
		"0 error",
		"0 errors",
		"no failures",
		"no errors",
		"\u65e0\u5931\u8d25",
		"\u65e0\u9519\u8bef",
	} {
		cleaned = strings.ReplaceAll(cleaned, zeroPhrase, "")
	}
	if strings.Contains(cleaned, "fail") ||
		strings.Contains(cleaned, "error") ||
		strings.Contains(cleaned, "incomplete") ||
		strings.Contains(cleaned, "\u5931\u8d25") ||
		strings.Contains(cleaned, "\u672a\u5b8c\u6210") ||
		strings.Contains(cleaned, "\u9519\u8bef") ||
		strings.Contains(cleaned, "\u65e0\u6cd5") {
		return false
	}
	return strings.Contains(lower, "success") ||
		strings.Contains(lower, "passed") ||
		strings.Contains(lower, "compiled") ||
		strings.Contains(lower, "complete") ||
		strings.Contains(summary, "\u6210\u529f") ||
		strings.Contains(summary, "\u5df2\u5b8c\u6210") ||
		strings.Contains(summary, "\u7f16\u8bd1\u901a\u8fc7") ||
		strings.Contains(summary, "\u7f16\u8bd1\u8fd0\u884c")
}

func codingTaskRunVerificationFacts(commands []v2.TaskCommandRun) []codingagent.FinalAnswerVerificationFact {
	if len(commands) == 0 {
		return nil
	}
	out := make([]codingagent.FinalAnswerVerificationFact, 0, len(commands))
	for _, cmd := range commands {
		out = append(out, codingagent.FinalAnswerVerificationFact{
			Command:        cmd.Command,
			Succeeded:      cmd.Succeeded,
			AfterFinalEdit: cmd.AfterFinalEdit,
		})
	}
	return out
}

// codingSubAgentVerificationEvidence projects the bounded command audit into
// workflow result facts. Only verifier-shaped commands are exported; reads,
// probes and implementation commands remain internal audit detail.
func codingSubAgentVerificationEvidence(commands []CodingSubAgentCommandResult, lastEditSeq uint64) []v2.TaskCommandRun {
	if len(commands) == 0 {
		return nil
	}
	out := make([]v2.TaskCommandRun, 0, len(commands))
	for _, cmd := range commands {
		if !isSubAgentVerificationCommand(cmd.Command) {
			continue
		}
		afterFinalEdit := lastEditSeq == 0 || (cmd.seq > 0 && cmd.seq >= lastEditSeq)
		out = append(out, v2.TaskCommandRun{
			Command:        strings.TrimSpace(cmd.Command),
			WorkingDir:     strings.TrimSpace(cmd.WorkingDir),
			Summary:        strings.Join(strings.Fields(cmd.Summary), " "),
			Succeeded:      cmd.Succeeded,
			AfterFinalEdit: afterFinalEdit,
		})
	}
	if len(out) > 4 {
		out = out[len(out)-4:]
	}
	return out
}

func formatCodingAgentTouchedFiles(created, modified []string) string {
	created = uniqueSortedSubAgentStrings(created)
	modified = uniqueSortedSubAgentStrings(modified)
	if len(created) == 0 && len(modified) == 0 {
		return ""
	}
	parts := make([]string, 0, 2)
	if len(created) > 0 {
		parts = append(parts, fmt.Sprintf(codingExecText("Created %s.", "新增 %s。", "新增 %s。"), compactSubAgentFileList(created, codingSubAgentFileChangeSummaryMax)))
	}
	if existing := codingAgentExistingModifiedFiles(modified, created); len(existing) > 0 {
		parts = append(parts, fmt.Sprintf(codingExecText("Updated %s.", "更新 %s。", "更新 %s。"), compactSubAgentFileList(existing, codingSubAgentFileChangeSummaryMax)))
	}
	return strings.Join(parts, " ")
}

func codingAgentExistingModifiedFiles(modified, created []string) []string {
	createdSet := make(map[string]bool, len(created))
	for _, path := range created {
		createdSet[path] = true
	}
	var existing []string
	for _, path := range modified {
		if !createdSet[path] {
			existing = append(existing, path)
		}
	}
	return existing
}

func formatCodingAgentRunnerFinish(o *TaskExecutionOrchestrator, notes []string) string {
	if o == nil {
		return strings.Join(codingAgentRunnerNotes(notes), "\n\n")
	}
	finish := strings.TrimSpace(o.FinalReport())
	extra := codingAgentRunnerNotes(notes)
	if finish == "" {
		return strings.Join(extra, "\n\n")
	}
	var unseen []string
	for _, note := range extra {
		if !strings.Contains(finish, note) {
			unseen = append(unseen, note)
		}
	}
	if len(unseen) == 0 {
		return finish
	}
	return finish + "\n\n" + strings.Join(unseen, "\n\n")
}

func codingAgentRunnerNotes(notes []string) []string {
	out := make([]string, 0, len(notes))
	for _, note := range notes {
		note = strings.TrimSpace(note)
		if note == "" || !codingAgentRunnerNoteVisible(note) {
			continue
		}
		out = append(out, note)
	}
	return out
}

func codingAgentRunnerNoteVisible(note string) bool {
	lower := strings.ToLower(note)
	return strings.Contains(lower, "stopped after") ||
		strings.Contains(lower, "cancelled") ||
		// Transient provider pause ("paused to avoid retry storms") is a
		// user-actionable stop reason and must survive into the final report.
		strings.Contains(lower, "paused") ||
		strings.Contains(lower, "deadlock") ||
		strings.Contains(lower, "no runnable") ||
		strings.Contains(lower, "blocked by")
}

func taskItemsToCodingAgentResults(tasks []*TaskItem) []v2.TaskRunResult {
	results := make([]v2.TaskRunResult, 0, len(tasks))
	for _, task := range tasks {
		if task == nil {
			continue
		}
		results = append(results, v2.TaskRunResult{
			TaskIndex:     taskDisplayNumber(task),
			Title:         compactSubAgentTaskTitle(task.Title),
			Status:        taskExecStatusToRunResult(task.Status),
			Summary:       task.ResultSummary,
			Error:         task.ErrorSummary,
			FilesCreated:  append([]string{}, task.ActualCreatedFiles...),
			FilesModified: append([]string{}, task.ActualFiles...),
		})
	}
	return results
}

func remoteCodingStepToRunResult(step *v2.TaskItem, result *RemoteCodingSubAgentResult) v2.TaskRunResult {
	rr := v2.TaskRunResult{}
	if step != nil {
		rr.TaskIndex = step.Index
		rr.Title = compactSubAgentTaskTitle(step.Title)
	}
	if result == nil {
		rr.Status = v2.TaskFailed
		rr.Error = "nil result"
		return rr
	}
	switch result.Status {
	case "success":
		rr.Status = v2.TaskPassed
	case "cancelled", "canceled":
		// Both wire spellings are the same user stop; "canceled" used to fall
		// through to TaskFailed and turn a stop into a failure.
		rr.Status = v2.TaskSkipped
		rr.Error = strings.TrimSpace(result.Error)
		if rr.Error == "" {
			rr.Error = "cancelled"
		}
	case "interrupted":
		// A crash/expired-attempt interrupt is an open recovery record, not
		// a failed step and not a user stop. Keep its own error fact; the
		// recovery note is localized at display time.
		rr.Status = v2.TaskSkipped
		rr.Error = strings.TrimSpace(result.Error)
	case "waiting_child":
		rr.Status = v2.TaskSkipped
		rr.RuntimeHandoff = true
		rr.Error = result.Error
	case "waiting_approval":
		// Scope approval has not started the work. A failed row would close
		// the plan and skip the tail. Keep a resumable confirmation skip.
		rr.Status = v2.TaskSkipped
		rr.Error = strings.TrimSpace(result.Error)
		if rr.Error == "" {
			rr.Error = "scope_approval_required"
		}
	default:
		rr.Status = v2.TaskFailed
		rr.Error = result.Error
	}
	if result.RuntimeHandoff || rr.RuntimeHandoff {
		rr.Status = v2.TaskSkipped
		rr.RuntimeHandoff = true
		reason, _ := mcpHandoffReason(rr.Error, true)
		rr.Error = reason
	}
	rr.Summary = result.Summary
	rr.FilesCreated = append([]string{}, result.FilesCreated...)
	rr.FilesModified = append([]string{}, result.FilesModified...)
	rr.FileChanges = codingSubAgentTaskFileChanges(result.DiffStat, result.FilesCreated)
	rr.CommandsRun = codingSubAgentVerificationEvidence(result.CommandsRun, result.lastEditSeq)
	rr.RuntimeTaskID = result.RuntimeTaskID
	rr.Children = cloneChildTaskViews(result.Children)
	return rr
}

// remoteCodingStickyStep is the checklist row for one remote plan step.
// The runner result stays skipped. The row matches a local handoff:
// waiting_review, plus the child this review is about. A later step must
// not store the handoff sentence as its own error. That sentence is how a
// step is recognized as the handoff, so a dependent would never reopen.
func remoteCodingStickyStep(result *RemoteCodingSubAgentResult) (stepStatus, summary, childID string) {
	stepStatus = codingStepFailed
	if result == nil {
		return codingStepFailed, "nil result", ""
	}
	summary = strings.TrimSpace(result.Summary)
	if result.Status == "success" {
		stepStatus = codingStepPassed
	}
	if result.RuntimeHandoff || strings.EqualFold(strings.TrimSpace(result.Status), "waiting_child") || mcpSkipIsReviewHandoff(result.Error) {
		stepStatus = mcpStepWaiting
		summary = mcpReviewHandoffErrorText
	}
	if stepStatus == codingStepFailed && (strings.EqualFold(strings.TrimSpace(result.Status), "waiting_approval") || mcpSkipIsApprovalWait(result.Error)) {
		stepStatus = mcpStatusNeedsConfirmation
		summary = mcpApprovalWaitErrorText
	}
	if stepStatus == codingStepFailed && (codingLoopIterationExhausted(result.Error) || codingLoopMutationStalled(result.Error) || codingLoopExplorationStalled(result.Error)) {
		stepStatus = codingStepPaused
		summary = stickyCodingCarrySummary(result.Summary, result.Error)
	}
	if stepStatus == codingStepFailed && strings.EqualFold(strings.TrimSpace(result.Status), "interrupted") {
		// Same open interrupted row as a local crash-recovery interrupt. A
		// stock recovery note is localized; a real attempt record stays.
		stepStatus = codingStepInterrupted
		if summary == "" || codingAgentSummaryIsRecoveryFallback(summary) {
			summary = codingInterruptedRecoveryText()
		}
	}
	// The run result for this status is a cancel skip. The checklist must
	// use the same row, or the workbench reports a program failure while
	// the task query reports a user stop. A review handoff keeps its row:
	// the run result prefers that handoff over the cancel spelling.
	if stepStatus != mcpStepWaiting && remoteCodingResultIsCancel(result) {
		stepStatus = codingStepInterrupted
		summary = "cancelled"
	} else if stepStatus == codingStepFailed {
		summary = codingFailedStepSummary(summary, result.Error)
	}
	if len(result.Children) > 0 {
		childID = strings.TrimSpace(result.Children[0].TaskID)
	}
	return stepStatus, summary, childID
}

// remoteCodingResultIsUserCancel is the remote step status that the run
// result stores as a cancel skip. Both spellings show up on the wire.
func remoteCodingResultIsUserCancel(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "cancelled", "canceled":
		return true
	default:
		return false
	}
}

// remoteCodingResultIsCancel covers both the explicit cancel status and an
// interrupted closed-attempt record whose error carries the cancel marker
// (the remote twin of the local TaskExecInterrupted + "task_cancelled" shape).
func remoteCodingResultIsCancel(result *RemoteCodingSubAgentResult) bool {
	if result == nil {
		return false
	}
	if remoteCodingResultIsUserCancel(result.Status) {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(result.Status), "interrupted") && isCodingExecCancelError(result.Error)
}

// remoteCodingDependentsAfterStop is the note for steps that did not start
// after this one. A user cancel leaves them pending so the turn can record
// interrupted; a prior-step skip would count them done. An iteration cap
// leaves them for the next round. A real failure still records the skip.
func remoteCodingDependentsAfterStop(status, errText string) string {
	if remoteCodingHostSuccess(status) || remoteCodingResultIsUserCancel(status) || codingLoopIterationExhausted(errText) || codingLoopMutationStalled(errText) || codingLoopExplorationStalled(errText) {
		return ""
	}
	// A crash/expired-attempt interrupt leaves the tail pending, exactly like
	// a local recovery interrupt. A prior-step skip would close those rows.
	if strings.EqualFold(strings.TrimSpace(status), "interrupted") {
		return ""
	}
	// A scope-approval pause has not failed the step. Later rows stay open
	// so approval can resume them; a prior-step skip would count them done.
	if strings.EqualFold(strings.TrimSpace(status), "waiting_approval") || mcpSkipIsApprovalWait(errText) {
		return ""
	}
	return "blocked: prior step failed"
}

// remoteCodingTurnNeedsInterrupt reports a turn whose still-open rows are a
// user stop. The loop flag covers a cancel noticed between steps. The result
// status covers a step that already returned cancelled.
func remoteCodingTurnNeedsInterrupt(loopCancelled bool, result *RemoteCodingSubAgentResult) bool {
	if loopCancelled {
		return true
	}
	return remoteCodingResultIsCancel(result)
}

func appendCodingWorkbenchSkippedResults(results []v2.TaskRunResult, tasks []*v2.TaskItem, steps []codingWorkbenchStepStatus) []v2.TaskRunResult {
	seen := make(map[int]bool, len(results))
	for _, result := range results {
		seen[result.TaskIndex] = true
	}
	statusByIndex := make(map[int]codingWorkbenchStepStatus, len(steps))
	for _, step := range steps {
		statusByIndex[step.Index] = step
	}
	for _, task := range tasks {
		if task == nil || seen[task.Index] {
			continue
		}
		st := statusByIndex[task.Index]
		// Pending and running steps are still open. Only a step the plan
		// actually finished as skipped or blocked belongs in the report. An
		// iteration cap used to leave the rest pending and this loop then
		// called that a failure.
		if st.Status != codingStepSkipped && st.Status != codingStepBlocked {
			continue
		}
		summary := strings.TrimSpace(st.Summary)
		err := summary
		status := v2.TaskSkipped
		if st.Status == codingStepBlocked {
			status = v2.TaskBlocked
			if err == "" {
				err = "blocked: prior step failed"
			}
		} else if err == "" {
			err = "skipped: prior step failed"
		}
		results = append(results, v2.TaskRunResult{
			TaskIndex: task.Index,
			Title:     compactSubAgentTaskTitle(task.Title),
			Status:    status,
			Summary:   summary,
			Error:     err,
		})
	}
	return results
}

func taskExecStatusToRunResult(status TaskExecStatus) v2.TaskRunStatus {
	switch status {
	case TaskExecFailed:
		return v2.TaskFailed
	case TaskExecSkipped:
		return v2.TaskSkipped
	case TaskExecBlocked:
		// A dependency-blocked task never ran. Projecting it as skipped would
		// report open work as finished; the runner already uses TaskBlocked.
		return v2.TaskBlocked
	case TaskExecPassed:
		return v2.TaskPassed
	default:
		return v2.TaskSkipped
	}
}
