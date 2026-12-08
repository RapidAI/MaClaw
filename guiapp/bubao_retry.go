package guiapp

import (
	"context"
	"log"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib"
)

// 布宝的任务重试。
//
// 任务异常失败（失败、停滞）之后，布宝不能只说一句「失败了」就撒手：它自己
// 再试几轮，把能修的修了。次数用完仍然不成，才向用户报告，并且请用户亲自
// 接管 —— 到那一步，用户手里的信息比布宝多，机器再猜下去只是烧时间。
//
// 三条规矩贯穿下面每一步：
//
//   - 中间过程不汇报。用户不该为了一个还没放弃的任务一直盯着屏幕。
//   - 同一轮只重试一次。轮询每十秒一次，不去重的话一条命令会发十遍。
//   - 命令没送出去就不算一轮。次数是给用户看的账，账不能凭空多一笔。

const (
	// bubaoRetryGracePolls is how many polls the watcher waits before it
	// spends the retry budget on the SAME failure again.
	//
	// A retry that took effect shows up as a new round (a new run) or as the
	// task running again — neither re-triggers the retry. Only a failure that
	// has not changed at all after the grace means the command never landed:
	// the budget is spent again so the user is not left staring at silence.
	//
	// The poll runs every ten seconds, so this is about half a minute.
	bubaoRetryGracePolls = 3
)

// bubaoRetryLimitFn reads the effective retry limit. Tests replace it so the
// suite never depends on the user's real config file.
var bubaoRetryLimitFn = func(a *App) int {
	if a == nil {
		return 0
	}
	cfg := a.PeekConfig()
	if cfg == nil {
		// Cold start: no snapshot has been published yet. Read the file once.
		loaded, err := a.LoadConfig()
		if err != nil {
			return corelib.DefaultBubaoRetryLimit
		}
		cfg = &loaded
	}
	limit := corelib.BubaoRetryLimitValue(*cfg)
	if limit < 0 {
		return 0
	}
	if limit > corelib.MaxBubaoRetryLimit {
		return corelib.MaxBubaoRetryLimit
	}
	return limit
}

// bubaoWatchRetry handles an abnormal failure: retry the task a few times,
// and when the rounds run out, report the problem and ask the user to take
// over.
//
// It returns true when this round is handled here — the user hears nothing
// about an intermediate retry. False means the caller should report the round
// as it stands.
func (a *App) bubaoWatchRetry(path string, view mcpTaskView, reason string) bool {
	if a == nil {
		return false
	}
	entry := bubaoWatchEntryFor(path)
	if entry == nil {
		return false
	}
	limit := bubaoRetryLimitFn(a)
	if limit <= 0 {
		// The user turned the automatic retry off: say the failure straight
		// away instead of deciding for them.
		return false
	}
	attempts := bubaoWatchRetries(path)
	if attempts >= limit {
		// The rounds are used up. Report the problem and ask the user to
		// take over — once per round, no more.
		if !bubaoWatchClaim(entry, view, bubaoReasonTakeover) {
			return true
		}
		a.emitBubaoTaskStatus(view, bubaoReasonTakeover, bubaoRetryDetail(attempts))
		return true
	}
	// One retry per round. The poll runs every ten seconds: without this the
	// same command would go out again and again.
	claimed, epoch := bubaoWatchRetryClaim(entry, view, reason)
	if !claimed {
		// Already retried this round, or a retry is still on its way. The
		// middle of an attempt is not news.
		return true
	}
	// The command is written by a model, and a slow model must not hold up
	// the other tasks: the retry runs off the poll.
	go a.bubaoRunRetry(path, view, reason, epoch)
	return true
}

// bubaoRunRetry writes and sends one retry command.
//
// sent says whether the command actually went out. A command that never
// arrived is not a round: the count the user sees has to be true.
func (a *App) bubaoRunRetry(path string, view mcpTaskView, reason string, epoch int) {
	sent := false
	// 在途的标记一定要摘下来：这面旗子卡住，这项任务后面的重试就全哑了。
	defer func() { bubaoWatchFinishRetry(path, sent, epoch) }()
	command := a.bubaoRetryCommand(path, view, reason)
	if strings.TrimSpace(command) == "" {
		// Nothing to say to the task: the failure still has to reach the user.
		a.bubaoWatchReportFailure(path, view)
		return
	}
	if err := a.bubaoImproveSend(path, command); err != nil {
		log.Printf("[bubao] retry send failed path=%s err=%v", path, err)
		// The command never went out: it is not a round. But the user still
		// has to hear that the task failed.
		a.bubaoWatchReportFailure(path, view)
		return
	}
	sent = true
}

// bubaoWatchReportFailure 把这一轮失败报给用户。
//
// 重试没能带走这一轮（命令是空的，或者根本没送出去）：用户得知道。
// 汇报按轮次去重，同一轮只报一次。
func (a *App) bubaoWatchReportFailure(path string, view mcpTaskView) {
	if reported, ok := a.bubaoWatchVerdict(path, view); ok {
		a.emitBubaoTaskStatus(view, reported, nil)
	}
}

// bubaoRetryCommand writes the instruction for one retry.
//
// A recorded requirement is the yardstick: with it, the judge can say what is
// actually missing and write a command that hits it. Without one — or when
// the judge itself is down — the fixed instruction still carries the failure
// back into the task, which beats staring at a dead run.
func (a *App) bubaoRetryCommand(path string, view mcpTaskView, reason string) string {
	goal := bubaoWatchGoalFor(path)
	if goal != "" {
		ctx, cancel := context.WithTimeout(context.Background(), bubaoImproveTimeout)
		defer cancel()
		result := strings.TrimSpace(view.Text)
		if result == "" {
			result = strings.TrimSpace(view.Error)
		}
		verdict, err := a.bubaoImproveJudge(ctx, bubaoImproveRequest{
			Goal:     goal,
			Result:   result,
			Failed:   true,
			Attempts: bubaoWatchRetries(path),
			TaskName: strings.TrimSpace(view.Name),
		})
		if err != nil {
			// The judge is down or throttled: fall back to the fixed
			// instruction below. Failing to judge is not a reason to give
			// up on the task.
			log.Printf("[bubao] retry judge failed path=%s err=%v", path, err)
		} else if command := strings.TrimSpace(verdict.Command); command != "" {
			return command
		}
	}
	return bubaoRetryFallbackCommand(view, reason)
}

// bubaoRetryFallbackCommand is the fixed retry instruction.
//
// It names the failure and asks for the task to be finished. It does not
// pretend to know the requirement: a task that knows why it died can usually
// pick itself up again.
func bubaoRetryFallbackCommand(view mcpTaskView, reason string) string {
	detail := strings.TrimSpace(view.Error)
	if detail == "" {
		detail = strings.TrimSpace(view.Text)
	}
	detail = clipBubaoRunes(detail, bubaoImproveResultMaxRunes)
	head := "上一轮失败了。请先看清楚失败的原因，解决掉，再把这项任务做完。"
	if reason == bubaoReasonStalled {
		head = "上一轮长时间没有进展，已经停下了。请先弄清楚卡在哪里，解决掉，再把这项任务做完。"
	}
	if detail == "" {
		// 没有可引用的失败原因：只说该做什么，别在命令尾巴上留一个空格。
		return clipBubaoRunes(head, bubaoImproveCommandMaxRunes)
	}
	return clipBubaoRunes(head+"失败原因："+detail, bubaoImproveCommandMaxRunes)
}

// bubaoWatchOccurrence names this one failure.
//
// The same failure is the same reason, the same round and the same result. A
// new round or a new error is a new failure, and deserves its own retry.
func bubaoWatchOccurrence(view mcpTaskView, reason string) string {
	return reason + "|" + bubaoWatchRunID(view) + "|" + bubaoWatchResultPrint(view)
}

// bubaoWatchRetryClaim takes the right to retry this failure.
//
// It returns false when a retry is already on its way, or when this exact
// failure was just retried and the grace has not run out yet. The second
// return value is the failure streak the claim belongs to: a retry that
// lands after that streak was reset belongs to a failure that no longer
// exists, and must not land on the fresh count.
//
// The claim, the comparison and the flag live in one lock: split them and two
// polls can both decide they are first.
func bubaoWatchRetryClaim(entry *bubaoWatchEntry, view mcpTaskView, reason string) (bool, int) {
	if entry == nil {
		return false, 0
	}
	occurrence := bubaoWatchOccurrence(view, reason)
	bubaoWatch.Lock()
	defer bubaoWatch.Unlock()
	if entry.retryInFlight {
		return false, entry.retryEpoch
	}
	if entry.retryOccurrence == occurrence {
		// 同一处失败又出现了：上一条命令还没把任务挪动。先给它一点时间。
		entry.retrySeen++
		if entry.retrySeen <= bubaoRetryGracePolls {
			return false, entry.retryEpoch
		}
		// 宽限期过了：这条命令没有起作用。再花一次预算，
		// 免得用户一直等在沉默里。
		entry.retrySeen = 0
		entry.retryInFlight = true
		return true, entry.retryEpoch
	}
	// 新的一处失败：重试它。
	entry.retryOccurrence = occurrence
	entry.retrySeen = 0
	entry.retryInFlight = true
	return true, entry.retryEpoch
}

// bubaoWatchFinishRetry closes out one retry attempt.
//
// sent says whether the command actually went out. A command that never
// arrived is not a round: the count the user sees has to be true.
//
// epoch is the failure streak this attempt belongs to. When the task got
// there in the meantime that streak was reset, and this attempt belongs to a
// failure that no longer exists: it must not land on the fresh count.
func bubaoWatchFinishRetry(path string, sent bool, epoch int) {
	entry := bubaoWatchEntryFor(path)
	if entry == nil {
		return
	}
	bubaoWatch.Lock()
	defer bubaoWatch.Unlock()
	if entry.retryEpoch != epoch {
		// 这一串失败已经作废了（在途的重试落在任务跑成之后）：
		// 这一笔不算，在途的标记也不能碰 —— 那可能是新一轮的。
		return
	}
	entry.retryInFlight = false
	if !sent {
		return
	}
	entry.retries++
}

// bubaoWatchRetryEpoch reads the number of the current failure streak.
func bubaoWatchRetryEpoch(path string) int {
	entry := bubaoWatchEntryFor(path)
	if entry == nil {
		return 0
	}
	bubaoWatch.Lock()
	defer bubaoWatch.Unlock()
	return entry.retryEpoch
}

// bubaoWatchRetries says how many retries already went out for this task.
func bubaoWatchRetries(path string) int {
	entry := bubaoWatchEntryFor(path)
	if entry == nil {
		return 0
	}
	bubaoWatch.Lock()
	defer bubaoWatch.Unlock()
	return entry.retries
}

// bubaoWatchResetRetries forgets the failure streak.
//
// The task got there in the end: the next failure starts a new streak, and
// the retry budget is whole again.
func bubaoWatchResetRetries(path string) {
	entry := bubaoWatchEntryFor(path)
	if entry == nil {
		return
	}
	bubaoWatch.Lock()
	defer bubaoWatch.Unlock()
	entry.retries = 0
	entry.retryOccurrence = ""
	entry.retrySeen = 0
	// 换了一串失败：在途的那条重试作废，它落地时不能再算进新的账里。
	entry.retryEpoch++
	entry.retryInFlight = false
}

// bubaoRetryDetail is what the takeover report carries: how many rounds were
// tried.
//
// It carries the retries only. The improvement history belongs to another
// line of work — those rounds never happened here, and passing them on would
// tell the user about work nobody did.
func bubaoRetryDetail(attempts int) map[string]any {
	return map[string]any{"attempts": attempts}
}
