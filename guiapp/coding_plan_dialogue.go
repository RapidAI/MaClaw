package guiapp

import (
	"context"
	"encoding/json"
	"log"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/codingagent"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	v2 "github.com/RapidAI/CodeClaw/corelib/workflow/v2"
)

// prepareCodingPlanDialogue intercepts a coding turn when the user wants to
// plan before development, or is already in that conversation.
//
// A non-nil stop is planning only: the caller returns it and must not dispatch
// writers. rewritten replaces userText when the user leaves planning to execute
// the original goal. allow is false for sessions that must not plan, such as
// remote maintenance.
func (h *IMMessageHandler) prepareCodingPlanDialogue(
	userID, userText, projectPath string,
	allow bool,
	onProgress func(string),
	onToken func(string),
) (string, *IMAgentResponse) {
	userText = strings.TrimSpace(userText)
	if h == nil || userID == "" || userText == "" || !allow {
		return userText, nil
	}
	if strings.HasPrefix(userText, codingPlanApproveExecuteMarker) {
		return userText, nil
	}
	if codingRequestLooksExplicitWorkspaceClear(userText) {
		return userText, nil
	}

	mem := h.getStickyCodingWorkbenchMemory(userID)
	if mem.PlanReviewRunning && !h.codingPlanReviewIsLive(userID) {
		h.updateStickyCodingWorkbenchMemory(userID, func(m *stickyCodingWorkbenchMemory) {
			m.PlanReviewRunning = false
		})
		mem.PlanReviewRunning = false
	}
	reviewLive := h.codingPlanReviewIsLive(userID)
	_, hasPending := h.loadStickyPendingCodingPlan(userID)
	inDialogue := mem.PlanDialogue
	// A host continuation is not the user confirming the plan. Letting it
	// through clears the pending plan and starts writing files.
	if isGoalSystemContinuation(userText) || isSessionRoundContinuation(userText) {
		if reviewLive || inDialogue || hasPending {
			log.Printf("[coding-plan] continuation held user=%s", userID)
			held := "规划还没确认，这一轮先不改文件。"
			if codingPlanDialogueMostlyASCII(mem.PlanDialogueBrief + mem.PendingPlanUserText) {
				held = "The plan is not confirmed yet, so this turn will not change files."
			}
			return userText, h.codingPlanDialogueResponse(onToken, held, nil)
		}
		return userText, nil
	}

	if inDialogue || hasPending {
		switch {
		case codingPlanDialogueCancels(userText):
			h.supersedeCodingPlanReview(userID)
			h.exitCodingPlanDialogue(userID, true)
			log.Printf("[coding-plan] dialogue cancelled user=%s", userID)
			return userText, h.codingPlanDialogueResponse(onToken, "已退出规划模式，没有改文件。要做的时候直接说任务即可。", nil)
		case codingPlanDialogueDirect(userText):
			goal := codingPlanJoinGoalAndNotes(h.codingPlanDialogueGoal(userID, userText), mem.PlanDialogueNotes)
			h.supersedeCodingPlanReview(userID)
			h.clearStickyPendingCodingPlan(userID)
			h.clearCodingPlanDialogue(userID)
			h.updateStickyCodingWorkbenchMemory(userID, func(m *stickyCodingWorkbenchMemory) {
				m.SkipNextPlan = true
				m.SkipPlanText = goal
			})
			log.Printf("[coding-plan] dialogue skipped user=%s", userID)
			if onProgress != nil {
				onProgress("已跳过规划，按原目标直接执行")
			}
			return goal, nil
		case codingPlanDialogueConfirms(userText) && hasPending && !reviewLive:
			if _, ok := h.promotePendingToApprovedCodingPlan(userID); ok {
				log.Printf("[coding-plan] dialogue confirmed user=%s", userID)
				if onProgress != nil {
					onProgress("已确认规划，开始实施")
				}
				return userText, nil
			}
		}
		// A follow-up while a plan is waiting is a change to that plan.
		// Letting it through rewrites the request ("改成图形界面版本") and
		// replaces the steps with a fresh two-step draft.
		if reviewLive {
			return userText, h.codingPlanReviewWait(onToken)
		}
		if hasPending {
			return userText, h.startCodingPlanReview(userID, projectPath, onToken, func(seq int64, tok func(string)) *IMAgentResponse {
				progress := onProgress
				if seq != 0 {
					progress = nil
				}
				return h.reviseStickyPendingCodingPlan(userID, userText, projectPath, seq, progress, tok)
			})
		}
	}
	if reviewLive {
		return userText, h.codingPlanReviewWait(onToken)
	}

	// Skip replays one exact request through the runner. That sentence often
	// still says "先规划". Only that replay stays out of planning; a different
	// message is a new turn.
	if mem.SkipNextPlan {
		skipped := strings.TrimSpace(mem.SkipPlanText)
		if skipped != "" && skipped == userText {
			return userText, nil
		}
		if skipped != "" {
			h.updateStickyCodingWorkbenchMemory(userID, func(m *stickyCodingWorkbenchMemory) {
				m.SkipNextPlan = false
				m.SkipPlanText = ""
			})
		}
	}

	if !inDialogue && !codingUserWantsPlanFirst(userText) {
		return userText, nil
	}
	h.updateStickyCodingWorkbenchMemory(userID, func(m *stickyCodingWorkbenchMemory) {
		m.PlanDialogue = true
		if strings.TrimSpace(m.PlanDialogueBrief) == "" {
			m.PlanDialogueBrief = userText
		}
	})
	return userText, h.startCodingPlanReview(userID, projectPath, onToken, func(seq int64, tok func(string)) *IMAgentResponse {
		progress := onProgress
		if seq != 0 {
			progress = nil
		}
		return h.runCodingPlanDialogueTurn(userID, userText, projectPath, seq, progress, tok)
	})
}

func (h *IMMessageHandler) codingPlanDialogueGoal(userID, fallback string) string {
	mem := h.getStickyCodingWorkbenchMemory(userID)
	if s := strings.TrimSpace(mem.PlanDialogueBrief); s != "" {
		return s
	}
	if s := strings.TrimSpace(mem.PendingPlanUserText); s != "" {
		return s
	}
	return strings.TrimSpace(fallback)
}

func (h *IMMessageHandler) clearCodingPlanDialogue(userID string) {
	if h == nil {
		return
	}
	h.updateStickyCodingWorkbenchMemory(userID, func(mem *stickyCodingWorkbenchMemory) {
		mem.PlanDialogue = false
		mem.PlanDialogueBrief = ""
		mem.PlanDialogueNotes = ""
	})
}

func (h *IMMessageHandler) exitCodingPlanDialogue(userID string, clearPlan bool) {
	// Reject and cancel both come through here. Bump the review seq before
	// clearing, or a review that is still writing puts the plan back.
	h.supersedeCodingPlanReview(userID)
	if clearPlan {
		h.clearStickyPendingCodingPlan(userID)
		h.clearStickyCodingExecutionPlan(userID)
		h.clearStickyCodingStepStatuses(userID)
	}
	h.clearCodingPlanDialogue(userID)
	h.emitCodingWorkbenchStepsUpdate(userID)
}

func (h *IMMessageHandler) supersedeCodingPlanReview(userID string) {
	if h == nil || strings.TrimSpace(userID) == "" {
		return
	}
	userID = stickyCodingMemoryKey(userID)
	h.planReviewLive.Delete(userID)
	h.updateStickyCodingWorkbenchMemory(userID, func(m *stickyCodingWorkbenchMemory) {
		m.PlanReviewSeq++
		m.PlanReviewRunning = false
	})
}

// codingPlanHasPendingApproval keeps a stored plan available as revision input
// without presenting that superseded draft as confirmable while review runs.
// The live registry, not the persisted running flag, distinguishes a real
// background review from state left behind by an application restart.
func (h *IMMessageHandler) codingPlanHasPendingApproval(userID string, mem stickyCodingWorkbenchMemory) bool {
	return strings.TrimSpace(mem.PendingPlanJSON) != "" && !h.codingPlanReviewIsLive(userID)
}

// codingPlanAwaitingUser is true while a plan is still being written or
// still waiting for the user. Goal and session continuations must not start
// the next coding turn in that window.
func (h *IMMessageHandler) codingPlanAwaitingUser(userID string) bool {
	if h == nil || strings.TrimSpace(userID) == "" {
		return false
	}
	if h.codingPlanReviewIsLive(userID) {
		return true
	}
	mem := h.getStickyCodingWorkbenchMemory(userID)
	if mem.PlanDialogue {
		return true
	}
	_, pending := h.loadStickyPendingCodingPlan(userID)
	return pending
}

func (h *IMMessageHandler) codingPlanReviewIsLive(userID string) bool {
	if h == nil {
		return false
	}
	userID = stickyCodingMemoryKey(userID)
	if userID == "" {
		return false
	}
	_, ok := h.planReviewLive.Load(userID)
	return ok
}

func (h *IMMessageHandler) codingPlanReviewWait(onToken func(string)) *IMAgentResponse {
	return h.codingPlanDialogueResponse(onToken, "规划还在后台评审，这句先不改方案。写完后可以提出异议或补充，也可以说取消规划。确认前不会改文件。", nil)
}

func (h *IMMessageHandler) beginCodingPlanReview(userID string) int64 {
	userID = stickyCodingMemoryKey(userID)
	if h == nil || userID == "" {
		return 0
	}
	var seq int64
	h.updateStickyCodingWorkbenchMemory(userID, func(m *stickyCodingWorkbenchMemory) {
		m.PlanReviewSeq++
		m.PlanReviewRunning = true
		seq = m.PlanReviewSeq
		// Store before the lock drops. A stale-flag heal that runs in the gap
		// used to see "running" with no live entry and clear this review.
		h.planReviewLive.Store(userID, seq)
	})
	return seq
}

const codingPlanReviewSupersededText = "这轮评审已被更新的请求取代。"

// updateIfCodingPlanReview applies fn only while reviewSeq is still the
// current review. reviewSeq 0 is the inline path and always applies.
// The check and the write share the sticky lock, so a cancel cannot land
// between them.
func (h *IMMessageHandler) updateIfCodingPlanReview(userID string, reviewSeq int64, fn func(*stickyCodingWorkbenchMemory)) bool {
	if h == nil || fn == nil || strings.TrimSpace(userID) == "" {
		return false
	}
	applied := false
	h.updateStickyCodingWorkbenchMemory(userID, func(m *stickyCodingWorkbenchMemory) {
		if reviewSeq != 0 && m.PlanReviewSeq != reviewSeq {
			return
		}
		fn(m)
		applied = true
	})
	return applied
}

// startCodingPlanReview runs draft, self-review, and fix on the existing AI
// background task when that session manager is available. The chat only hears
// that the review started. Tests and hosts without a manager run it inline.
func (h *IMMessageHandler) startCodingPlanReview(userID, projectPath string, onToken func(string), work func(seq int64, onToken func(string)) *IMAgentResponse) *IMAgentResponse {
	if h == nil || h.manager == nil || h.manager.app == nil || work == nil {
		if work == nil {
			return nil
		}
		return work(0, onToken)
	}
	seq := h.beginCodingPlanReview(userID)
	session := h.manager.CreateAIBackgroundSession("规划评审", projectPath, nil)
	if session == nil {
		h.supersedeCodingPlanReview(userID)
		return work(0, onToken)
	}
	h.emitCodingWorkbenchStepsUpdate(userID)
	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("[coding-plan] background review panic: %v", rec)
				h.failCodingPlanReview(userID, session.ID, seq, "规划评审中断了，方案没有定下来。可以再说一次要规划的内容。确认前不会改文件。")
			}
		}()
		resp := work(seq, nil)
		h.publishCodingPlanReview(userID, session.ID, seq, resp)
	}()
	note := "规划已转到后台评审：先写方案，自动评审并修改，通过后再交给你确认。确认前不会改文件。"
	return h.codingPlanDialogueResponse(onToken, note, nil)
}

func (h *IMMessageHandler) publishCodingPlanReview(userID, sessionID string, seq int64, resp *IMAgentResponse) {
	if h == nil || h.manager == nil {
		return
	}
	userID = stickyCodingMemoryKey(userID)
	if userID == "" {
		return
	}
	// Drop the running flag before the live entry. Clearing live first lets the
	// next message treat a finished review as a dead one and start another.
	kept := h.updateIfCodingPlanReview(userID, seq, func(m *stickyCodingWorkbenchMemory) {
		m.PlanReviewRunning = false
	})
	if cur, ok := h.planReviewLive.Load(userID); ok && cur == seq {
		h.planReviewLive.Delete(userID)
	}
	if !kept || h.getStickyCodingWorkbenchMemory(userID).PlanReviewSeq != seq {
		h.manager.UpdateBackgroundAISummary(sessionID, func(s *RemoteSession) {
			s.Status = SessionExited
			s.Summary.Status = SessionExited.String()
			s.Summary.WaitingForUser = false
			s.Summary.ProgressSummary = "评审已取消"
		})
		return
	}
	text := ""
	if resp != nil {
		text = strings.TrimSpace(resp.Text)
	}
	if h.getStickyCodingWorkbenchMemory(userID).PlanReviewSeq != seq {
		h.manager.UpdateBackgroundAISummary(sessionID, func(s *RemoteSession) {
			s.Status = SessionExited
			s.Summary.Status = SessionExited.String()
			s.Summary.WaitingForUser = false
			s.Summary.ProgressSummary = "评审已取消"
		})
		return
	}
	progress := "规划需要补充后再确认"
	if _, pending := h.loadStickyPendingCodingPlan(userID); pending {
		progress = "规划已自评，等待确认"
	}
	if text != "" {
		h.manager.AppendBackgroundAIOutput(sessionID, text)
		// The turn that started the review already returned the short ack.
		// This notice is the plan itself, in the same chat.
		emitCodingPlanReviewChat(h, userID, text)
	}
	h.manager.UpdateBackgroundAISummary(sessionID, func(s *RemoteSession) {
		s.Status = SessionWaitingInput
		s.Summary.Status = SessionWaitingInput.String()
		s.Summary.WaitingForUser = true
		s.Summary.ProgressSummary = progress
		s.Summary.LastResult = text
	})
	h.emitCodingWorkbenchStepsUpdate(userID)
}

// failCodingPlanReview closes a review that did not finish. The chat hears
// that, and the background session does not stay busy.
func (h *IMMessageHandler) failCodingPlanReview(userID, sessionID string, seq int64, text string) {
	if h == nil {
		return
	}
	userID = stickyCodingMemoryKey(userID)
	if userID == "" {
		return
	}
	kept := h.updateIfCodingPlanReview(userID, seq, func(m *stickyCodingWorkbenchMemory) {
		m.PlanReviewRunning = false
	})
	if cur, ok := h.planReviewLive.Load(userID); ok && cur == seq {
		h.planReviewLive.Delete(userID)
	}
	if !kept || (seq != 0 && h.getStickyCodingWorkbenchMemory(userID).PlanReviewSeq != seq) {
		if h.manager != nil && strings.TrimSpace(sessionID) != "" {
			h.manager.UpdateBackgroundAISummary(sessionID, func(s *RemoteSession) {
				s.Status = SessionExited
				s.Summary.Status = SessionExited.String()
				s.Summary.WaitingForUser = false
				s.Summary.ProgressSummary = "评审已取消"
			})
		}
		return
	}
	if h.manager != nil && strings.TrimSpace(sessionID) != "" {
		h.manager.UpdateBackgroundAISummary(sessionID, func(s *RemoteSession) {
			s.Status = SessionExited
			s.Summary.Status = SessionExited.String()
			s.Summary.WaitingForUser = false
			s.Summary.ProgressSummary = "评审中断"
		})
	}
	h.emitCodingWorkbenchStepsUpdate(userID)
	emitCodingPlanReviewChat(h, userID, text)
}

// emitCodingPlanReviewChat delivers a finished review to the coding chat.
// The background session still keeps a copy; the chat is where the user confirms.
var emitCodingPlanReviewChat = func(h *IMMessageHandler, userID, text string) {
	if h == nil || h.app == nil {
		return
	}
	text = strings.TrimSpace(text)
	userID = strings.TrimSpace(userID)
	if text == "" || userID == "" {
		return
	}
	h.app.emitAIContinuationEvent(AIContinuationEvent{
		RequestID:  "coding-plan-review-" + strconv.FormatInt(time.Now().UnixNano(), 10),
		SessionKey: userID,
		Kind:       "notice",
		Text:       text,
	})
}

// emitCodingChildReviewChat delivers an auto-resumed child-result review to
// the coding chat so the user sees the main task continued without a manual
// 「审阅子任务结果」 action. Kept as a var so tests can observe the payload.
var emitCodingChildReviewChat = func(h *IMMessageHandler, userID string, resp *IMAgentResponse) {
	if h == nil || h.app == nil || resp == nil {
		return
	}
	userID = stickyCodingMemoryKey(userID)
	if userID == "" {
		return
	}
	text := strings.TrimSpace(resp.Text)
	if text == "" {
		return
	}
	h.app.emitAIContinuationEvent(AIContinuationEvent{
		RequestID:  "coding-child-review-" + strconv.FormatInt(time.Now().UnixNano(), 10),
		SessionKey: userID,
		Kind:       "notice",
		Text:       text,
		Actions:    resp.Actions,
	})
}

const codingPlanSelfReviewMaxRounds = 3

const codingPlanSelfReviewSystemPrompt = `You review one coding plan before the user sees it. Return JSON only.

Schema: {"ok":true} when the plan is specific enough to build.
Or {"ok":false,"issues":[{"op":"insert|update|delete","target":"an existing step title or T-number","change":"work instructions for the step","files":["relative/path.go"]}]}

Judge the plan, not isolated words. Write change in the same language as the goal.
For update, change is appended verbatim to the step's instructions and a non-empty files list replaces the step's Files list. Use files to fix a wrong or incomplete Files list; never describe Files changes inside change.
Write change as direct instructions to the agent executing that step (what to implement or verify, with issue IDs and verification method when asked), NEVER meta-instructions about rewriting the plan or the step description itself (never phrases like "删除描述中残留的评审意见" or "将描述改为"). Keep change concise so it fits alongside the existing brief.
Delete only a step the plan itself makes redundant. Do not drop a step the goal still needs.
Step kind is a host role contract: explore steps run on a shell-free read-only explorer (read/search/list only — no builds, tests, compiler or toolchain checks); review steps are read-only but may run read-only diagnostic shell commands; implement and verify steps can edit files and run commands. If an explore step's description requires running commands, return an update issue that moves that work into a verify, implement or review step.
The host applies your issues and reviews that updated plan again. Return {"ok":true} only when nothing important is still missing. Actively check for hidden gaps rather than rubber-stamping: verify that risky changes have concrete verification or regression/benchmark gates (not just vague "test it"), that failure modes or edge cases implied by the goal are addressed, and that step order and file scope actually cover the goal. Do not repeat an issue the current plan already states.
Do not claim files were changed. No markdown.`

func (h *IMMessageHandler) codingPlanSelfReviewConfigured(userID string) bool {
	if h == nil {
		return false
	}
	cfg := h.codingPlanLLMConfigForSession(userID)
	return strings.TrimSpace(cfg.URL) != "" && strings.TrimSpace(cfg.Model) != ""
}

const (
	codingReviewVerdictPass       = "pass"
	codingReviewVerdictSelfCheck  = "self_check"
	codingReviewVerdictIssues     = "issues"
	codingReviewVerdictNotPassed  = "not_passed"
	codingReviewVerdictUnreviewed = "unreviewed"
	codingReviewVerdictSkipped    = "skipped"
	// codingReviewVerdictBudgetExhausted mirrors the ledger verdict: the
	// shared review budget refused the call, so no review ran.
	codingReviewVerdictBudgetExhausted = "budget_exhausted"
)

// codingPlanSelfReviewOutcome is one plan self-review's recorded verdict.
// Verdict is "pass" only when the review model is materially distinct from
// the coding model; a same-model pass is "self_check" and never counts as an
// independent review.
type codingPlanSelfReviewOutcome struct {
	Verdict    string
	Rounds     int
	Issues     int
	Model      string
	SameModel  bool
	DurationMS int64
}

func (o codingPlanSelfReviewOutcome) independentPass() bool {
	return o.Verdict == codingReviewVerdictPass
}

// notPassed reports a review that ran and did not pass. Unreviewed/skipped
// are not failures, they simply have no verdict to show.
func (o codingPlanSelfReviewOutcome) notPassed() bool {
	return o.Verdict == codingReviewVerdictIssues || o.Verdict == codingReviewVerdictNotPassed
}

// codingPlanSelfReviewVerdict maps the review loop's facts to a ledger
// verdict. A call that produced no parseable verdict (provider failure,
// timeout, cancellation) is unreviewed rather than a failed review; a review
// that ran and returned issues without settling is issues.
func codingPlanSelfReviewVerdict(rounds int, passed, sameModel, lastParsed, lastClean bool) string {
	switch {
	case rounds == 0:
		return codingReviewVerdictUnreviewed
	case passed && sameModel:
		// Invariant: the same model can never claim an independent pass.
		return codingReviewVerdictSelfCheck
	case passed:
		return codingReviewVerdictPass
	case !lastParsed:
		return codingReviewVerdictUnreviewed
	case !lastClean:
		return codingReviewVerdictIssues
	default:
		return codingReviewVerdictNotPassed
	}
}

func (h *IMMessageHandler) selfReviewCodingPlan(userID, goal, projectPath string, tasks []*v2.TaskItem, reviewSeq int64) ([]*v2.TaskItem, string) {
	reviewed, note, _ := h.selfReviewCodingPlanDetailed(userID, goal, projectPath, tasks, reviewSeq)
	return reviewed, note
}

func (h *IMMessageHandler) selfReviewCodingPlanDetailed(userID, goal, projectPath string, tasks []*v2.TaskItem, reviewSeq int64) ([]*v2.TaskItem, string, codingPlanSelfReviewOutcome) {
	outcome := codingPlanSelfReviewOutcome{Verdict: codingReviewVerdictSkipped}
	if h == nil || !h.codingPlanSelfReviewConfigured(userID) {
		return tasks, "", outcome
	}
	cfg := h.codingPlanLLMConfigForSession(userID)
	outcome.Model = strings.TrimSpace(cfg.Model)
	outcome.SameModel = !h.codingRolesDistinct(userID)
	started := time.Now()
	var reviewUsage codingLLMUsageTotals
	rounds := 0
	issues := 0
	var issueItems []codingagent.ReviewIssue
	lastParsed := false
	lastClean := false
	budgetReason := ""
	lastStopReason := ""
	lastRaw := ""
	reviewed, note, passed := reviewCodingPlanUntilClean(goal, tasks, codingPlanSelfReviewMaxRounds, func(current []*v2.TaskItem) (string, bool) {
		if reviewSeq != 0 && h.getStickyCodingWorkbenchMemory(userID).PlanReviewSeq != reviewSeq {
			return "", false
		}
		payloadRunes := len([]rune(goal)) + len([]rune(formatCodingPlanStepsFullMarkdown(current)))
		if reason := h.reserveCodingReviewCall(userID, codingPlanBudgetTaskID(goal, projectPath), codingagent.ReviewTriggerPlanSelfReview, payloadRunes); reason != "" {
			budgetReason = reason
			return "", false
		}
		rounds++
		raw, used, stopReason := h.callCodingPlanSelfReview(userID, goal, projectPath, current)
		lastRaw = raw
		lastStopReason = stopReason
		reviewUsage.merge(used)
		if okReview, roundIssues, parsed := parseCodingPlanSelfReview(raw); parsed {
			lastParsed = true
			lastClean = okReview && len(roundIssues) == 0
			issues += len(roundIssues)
			for _, issue := range roundIssues {
				issueItems = append(issueItems, codingagent.ReviewIssue{
					Op:     issue.Op,
					Target: issue.Target,
					Change: issue.Change,
				})
			}
		} else {
			lastParsed, lastClean = false, false
		}
		return raw, true
	})
	outcome.Rounds = rounds
	outcome.Issues = issues
	outcome.DurationMS = time.Since(started).Milliseconds()
	outcome.Verdict = codingPlanSelfReviewVerdict(rounds, passed, outcome.SameModel, lastParsed, lastClean)
	if budgetReason != "" && rounds == 0 {
		outcome.Verdict = codingReviewVerdictBudgetExhausted
	}
	if strings.TrimSpace(userID) != "" {
		h.updateIfCodingPlanReview(userID, reviewSeq, func(m *stickyCodingWorkbenchMemory) {
			m.PlanSelfReviewVerdict = outcome.Verdict
			m.PlanSelfReviewRounds = outcome.Rounds
			m.PlanSelfReviewIssues = outcome.Issues
			m.PlanSelfReviewModel = outcome.Model
			m.PlanSelfReviewSameModel = outcome.SameModel
			m.PlanSelfReviewDurationMS = outcome.DurationMS
			m.PlanSelfReviewAtUnix = time.Now().Unix()
			m.PlanSelfReviewNote = note
		})
	}
	if rounds > 0 {
		log.Printf("[coding-plan] self-review rounds=%d steps=%d passed=%t verdict=%s same_model=%t",
			rounds, len(reviewed), passed, outcome.Verdict, outcome.SameModel)
	}
	stopReason := lastStopReason
	if outcome.Verdict == codingReviewVerdictUnreviewed && rounds > 0 {
		// A review round ran but produced nothing usable: keep the call's own
		// stop reason, or mark an unparseable answer as parse_failed.
		stopReason = codingReviewParseStopReason(lastRaw, lastStopReason)
	}
	entry := codingagent.ReviewLedgerEntry{
		TaskID:          "coding-plan",
		Trigger:         codingagent.ReviewTriggerPlanSelfReview,
		ReviewerRole:    codingModelRoleReview,
		ReviewerModel:   outcome.Model,
		SameModel:       outcome.SameModel,
		DurationMS:      outcome.DurationMS,
		MaterialsDigest: codingagent.ReviewMaterialsDigest(goal, formatCodingPlanStepsFullMarkdown(reviewed)),
		Verdict:         codingagent.ReviewVerdict(outcome.Verdict),
		Issues:          issueItems,
		StopReason:      stopReason,
	}
	if budgetReason != "" {
		entry.BudgetExhausted = true
		entry.BudgetReason = budgetReason
		entry.StopReason = codingagent.ReviewStopReasonBudgetExhaust
	}
	h.appendCodingReviewLedgerWithBudgetKey(userID, codingPlanBudgetTaskID(goal, projectPath), reviewUsage.applyToLedger(entry))
	return reviewed, note, outcome
}

// reviewCodingPlanUntilClean reviews a plan, applies concrete issues, and
// reviews that updated plan again. The plan it returns is one a review just
// judged. A pass is {"ok":true} with no issues. review's false stop means the
// caller was cancelled. The loop also stops when a verdict cannot be parsed,
// a round does not change the plan, or applying another fix would leave no
// round to review it.
func reviewCodingPlanUntilClean(goal string, tasks []*v2.TaskItem, maxRounds int, review func([]*v2.TaskItem) (string, bool)) ([]*v2.TaskItem, string, bool) {
	if maxRounds < 1 {
		maxRounds = 1
	}
	if review == nil || len(tasks) == 0 {
		return tasks, "", false
	}
	// Confirm stores at most this many steps. Review that copy, so a passing
	// verdict cannot refer to a step the user never sees.
	if len(tasks) > codingWorkbenchPlanMaxTasks {
		tasks = append([]*v2.TaskItem(nil), tasks[:codingWorkbenchPlanMaxTasks]...)
	}
	current := tasks
	revised := false
	for round := 0; round < maxRounds; round++ {
		// Review the finalized plan the user will confirm. The stored copy stays
		// unchanged until a fix actually lands.
		judged := codingPlanForReview(goal, current)
		if len(judged) == 0 {
			return codingPlanSelfReviewStop(goal, current, revised)
		}
		raw, ok := review(judged)
		if !ok {
			return codingPlanSelfReviewStop(goal, current, revised)
		}
		okReview, issues, parsed := parseCodingPlanSelfReview(raw)
		if !parsed {
			return codingPlanSelfReviewStop(goal, current, revised)
		}
		if okReview && len(issues) == 0 {
			if revised {
				return current, codingPlanSelfReviewPassedNote(goal), true
			}
			return current, "", true
		}
		// The document the user confirms has to be this reviewed copy. A fix
		// applied on the last round would never be reviewed.
		if len(issues) == 0 || round+1 >= maxRounds {
			return codingPlanSelfReviewStop(goal, current, revised)
		}
		next := applyCodingPlanReviewIssues(judged, issues)
		if codingPlanTasksSame(judged, next) {
			return codingPlanSelfReviewStop(goal, current, revised)
		}
		current = next
		revised = true
	}
	return codingPlanSelfReviewStop(goal, current, revised)
}

func codingPlanForReview(goal string, tasks []*v2.TaskItem) []*v2.TaskItem {
	tasks = finalizeCodingWorkbenchTasks(tasks, goal)
	return softenExploreOnlyPlanDeps(tasks)
}

func codingPlanSelfReviewStop(goal string, tasks []*v2.TaskItem, revised bool) ([]*v2.TaskItem, string, bool) {
	if revised {
		return tasks, codingPlanSelfReviewChangedNote(goal), false
	}
	return tasks, "", false
}

func codingPlanSelfReviewChangedNote(goal string) string {
	if codingPlanDialogueMostlyASCII(goal) {
		return "Automatic review changed this draft."
	}
	return "自动评审改过这版。"
}

func codingPlanSelfReviewPassedNote(goal string) string {
	if codingPlanDialogueMostlyASCII(goal) {
		return "Automatic review changed this draft, and the follow-up review passed."
	}
	return "自动评审改过这版，复审已通过。"
}

func applyCodingPlanReviewIssues(tasks []*v2.TaskItem, issues []codingPlanReviewIssue) []*v2.TaskItem {
	next := cloneCodingWorkbenchTasks(tasks)
	// T2 means the step that is T2 now. Later issues in this batch must keep
	// that step after an insert shifts the numbers.
	issues = bindCodingPlanReviewTargets(tasks, issues)
	rejected := map[string]bool{}
	for _, issue := range issues {
		updated, dropped, applied := applyCodingPlanReviewIssue(next, issue)
		if !applied || !codingPlanKeepsTitlesExcept(tasks, updated, rejected, dropped) {
			continue
		}
		if dropped != "" {
			rejected[codingPlanDialogueCompact(dropped)] = true
		}
		next = updated
	}
	return next
}

func (h *IMMessageHandler) callCodingPlanSelfReview(userID, goal, projectPath string, tasks []*v2.TaskItem) (string, codingLLMUsageTotals, string) {
	if h == nil || len(tasks) == 0 {
		return "", codingLLMUsageTotals{}, codingagent.ReviewStopReasonUnavailable
	}
	cfg := h.codingPlanLLMConfigForSession(userID)
	if strings.TrimSpace(cfg.URL) == "" || strings.TrimSpace(cfg.Model) == "" {
		return "", codingLLMUsageTotals{}, codingagent.ReviewStopReasonUnavailable
	}
	var b strings.Builder
	b.WriteString("Goal:\n")
	b.WriteString(truncateRunesV2(goal, 2000))
	b.WriteString("\n\nPlan:\n")
	// Review the full briefs, not the 300-rune confirm-card cut: a mid-word cut
	// made the reviewer file issues about "truncated text" that never go away.
	b.WriteString(formatCodingPlanStepsFullMarkdown(tasks))
	if p := strings.TrimSpace(projectPath); p != "" {
		b.WriteString("\n\nProject path: ")
		b.WriteString(p)
	}
	layer := h.codingRoleLayer(userID, codingModelRoleReview)
	sameModel := !h.codingRolesDistinct(userID)
	log.Printf("[coding-role] task=- kind=plan role=review layer=%s model=%s same_model=%t caller=%q result=ok",
		layer, strings.TrimSpace(cfg.Model), sameModel, "coding-plan-self-review")
	ctx := llm.WithRequestTrace(context.Background(), llm.RequestTrace{
		Caller:  "coding-plan-self-review",
		OwnerID: strings.TrimSpace(userID),
		Role:    codingModelRoleReview,
		Layer:   layer,
	})
	// Hard 20s budget: a timed-out plan self-review cancels its backend read.
	raw, usage, stopReason := h.callLightweightLLMWithAttemptsCtxUsageHard(ctx, cfg, codingPlanSelfReviewSystemPrompt, b.String(), 20, 3)
	return raw, usage, stopReason
}

func codingPlanHasTitle(tasks []*v2.TaskItem, title string) bool {
	want := codingPlanDialogueCompact(title)
	if want == "" {
		return false
	}
	for _, task := range tasks {
		if task != nil && codingPlanDialogueCompact(task.Title) == want {
			return true
		}
	}
	return false
}

func codingPlanTextAlreadyStates(body, change string) bool {
	change = strings.TrimSpace(change)
	if change == "" {
		return false
	}
	want := codingPlanDialogueCompact(change)
	if want == "" {
		return false
	}
	if codingPlanDialogueCompact(body) == want {
		return true
	}
	for _, line := range strings.Split(body, "\n") {
		if codingPlanDialogueCompact(line) == want {
			return true
		}
	}
	return false
}

// codingPlanReviewChangeVisible reports whether the confirm card shows change.
// The card and the review prompt share planStepDescriptionForDisplay, which
// keeps 300 runes. A fix past that cut is not part of the plan the user confirms.
func codingPlanReviewChangeVisible(title, body, change string) bool {
	want := codingPlanDialogueCompact(change)
	if want == "" {
		return false
	}
	shown := planStepDescriptionForDisplay(body, title)
	if shown == "" {
		shown = strings.TrimSpace(title)
	}
	got := codingPlanDialogueCompact(shown)
	if got == "" {
		return false
	}
	if strings.Contains(got, want) {
		return true
	}
	// The change is longer than the card. The card is then the start of it.
	return strings.HasPrefix(want, got)
}

func parseCodingPlanSelfReview(raw string) (okReview bool, issues []codingPlanReviewIssue, parsed bool) {
	raw = strings.TrimSpace(raw)
	for raw != "" {
		i := strings.Index(raw, "{")
		if i < 0 {
			return false, nil, false
		}
		dec := json.NewDecoder(strings.NewReader(raw[i:]))
		var payload struct {
			OK     codingPlanReviewBool `json:"ok"`
			Issues json.RawMessage      `json:"issues"`
		}
		if err := dec.Decode(&payload); err != nil {
			raw = raw[i+1:]
			continue
		}
		off := int(dec.InputOffset())
		if off < 0 || off > len(raw[i:]) || !codingPlanReviewFragment(raw[i:i+off]) {
			raw = raw[i+1:]
			continue
		}
		decoded, ok := decodeCodingPlanReviewIssues(payload.Issues)
		if !ok {
			raw = raw[i+1:]
			continue
		}
		issues = make([]codingPlanReviewIssue, 0, len(decoded))
		for _, issue := range decoded {
			norm := issue.normalized()
			if norm.Op == "" && norm.Target == "" && norm.Change == "" && len(norm.Files) == 0 {
				continue
			}
			issues = append(issues, norm)
		}
		return bool(payload.OK), issues, true
	}
	return false, nil, false
}

func codingPlanReviewFragment(fragment string) bool {
	compact := strings.ToLower(fragment)
	return strings.Contains(compact, `"ok"`) || strings.Contains(compact, `"issues"`) || strings.Contains(compact, `"action"`) || strings.Contains(compact, `"op"`)
}

// codingPlanReviewBool accepts the JSON boolean and the string forms models
// actually return. An unknown value stays false so the issues can still apply.
type codingPlanReviewBool bool

func (b *codingPlanReviewBool) UnmarshalJSON(data []byte) error {
	switch strings.ToLower(strings.Trim(strings.TrimSpace(string(data)), `"`)) {
	case "true", "yes", "ok", "pass", "1":
		*b = true
	default:
		*b = false
	}
	return nil
}

func decodeCodingPlanReviewIssues(raw json.RawMessage) ([]codingPlanReviewIssue, bool) {
	text := strings.TrimSpace(string(raw))
	if text == "" || text == "null" {
		return nil, true
	}
	switch text[0] {
	case '[':
		var list []codingPlanReviewIssue
		if err := json.Unmarshal([]byte(text), &list); err != nil {
			return nil, false
		}
		return list, true
	case '{':
		var one codingPlanReviewIssue
		if err := json.Unmarshal([]byte(text), &one); err != nil {
			return nil, false
		}
		return []codingPlanReviewIssue{one}, true
	default:
		return nil, false
	}
}

type codingPlanReviewIssue struct {
	Op          string   `json:"op"`
	Action      string   `json:"action"`
	Target      string   `json:"target"`
	Title       string   `json:"title"`
	Step        string   `json:"step"`
	Change      string   `json:"change"`
	Description string   `json:"description"`
	Text        string   `json:"text"`
	Files       []string `json:"files"`
}

func (issue *codingPlanReviewIssue) UnmarshalJSON(data []byte) error {
	var raw struct {
		Op          string          `json:"op"`
		Action      string          `json:"action"`
		Target      string          `json:"target"`
		Title       string          `json:"title"`
		Step        string          `json:"step"`
		Change      string          `json:"change"`
		Description string          `json:"description"`
		Text        string          `json:"text"`
		Files       json.RawMessage `json:"files"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	issue.Op = raw.Op
	issue.Action = raw.Action
	issue.Target = raw.Target
	issue.Title = raw.Title
	issue.Step = raw.Step
	issue.Change = raw.Change
	issue.Description = raw.Description
	issue.Text = raw.Text
	issue.Files = decodeCodingReviewIssueFiles(raw.Files)
	return nil
}

func decodeCodingReviewIssueFiles(raw json.RawMessage) []string {
	text := strings.TrimSpace(string(raw))
	if text == "" || text == "null" {
		return nil
	}
	if text[0] == '[' {
		var list []string
		if err := json.Unmarshal([]byte(text), &list); err != nil {
			return nil
		}
		return cleanCodingReviewFiles(list)
	}
	var s string
	if err := json.Unmarshal([]byte(text), &s); err != nil {
		return nil
	}
	return cleanCodingReviewFiles(strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == '，' || r == '、' || r == ';' || r == '；' || r == '\n'
	}))
}

func cleanCodingReviewFiles(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		s = strings.Trim(strings.TrimSpace(s), "`")
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

func codingReviewFilesEqual(a, b []string) bool {
	return strings.Join(uniqueSortedSubAgentStrings(a), "\x00") == strings.Join(uniqueSortedSubAgentStrings(b), "\x00")
}

func (issue codingPlanReviewIssue) normalized() codingPlanReviewIssue {
	op := strings.ToLower(strings.TrimSpace(issue.Op))
	if op == "" {
		op = strings.ToLower(strings.TrimSpace(issue.Action))
	}
	switch op {
	case "add", "create", "append":
		op = "insert"
	case "edit", "modify", "change", "revise":
		op = "update"
	case "remove", "drop":
		op = "delete"
	}
	target := strings.TrimSpace(issue.Target)
	if target == "" {
		target = strings.TrimSpace(issue.Title)
	}
	if target == "" {
		target = strings.TrimSpace(issue.Step)
	}
	change := strings.TrimSpace(issue.Change)
	if change == "" {
		change = strings.TrimSpace(issue.Description)
	}
	if change == "" {
		change = strings.TrimSpace(issue.Text)
	}
	return codingPlanReviewIssue{Op: op, Target: target, Change: change, Files: cleanCodingReviewFiles(issue.Files)}
}

func applyCodingPlanReviewIssue(tasks []*v2.TaskItem, issue codingPlanReviewIssue) ([]*v2.TaskItem, string, bool) {
	issue = issue.normalized()
	op := issue.Op
	switch op {
	case "delete":
		idx := codingPlanStepByTarget(tasks, issue.Target)
		if idx < 0 || tasks[idx] == nil {
			return nil, "", false
		}
		return codingPlanDeleteReviewStep(tasks, idx+1)
	case "update":
		idx := codingPlanStepByTarget(tasks, issue.Target)
		change := strings.TrimSpace(issue.Change)
		if idx < 0 || tasks[idx] == nil || (change == "" && len(issue.Files) == 0) {
			return nil, "", false
		}
		if change == "" {
			if codingReviewFilesEqual(tasks[idx].Files, issue.Files) {
				return nil, "", false
			}
			next, ok := codingPlanUpdateReviewStep(tasks, idx+1, tasks[idx].Description)
			if !ok {
				return nil, "", false
			}
			next[idx].Files = append([]string(nil), issue.Files...)
			return next, "", true
		}
		bodyNow := codingPlanStepBody(tasks[idx].Description)
		if codingPlanTextAlreadyStates(bodyNow, change) {
			if len(issue.Files) == 0 || codingReviewFilesEqual(tasks[idx].Files, issue.Files) {
				return nil, "", false
			}
			next, ok := codingPlanUpdateReviewStep(tasks, idx+1, tasks[idx].Description)
			if !ok {
				return nil, "", false
			}
			next[idx].Files = append([]string(nil), issue.Files...)
			return next, "", true
		}
		title := tasks[idx].Title
		// Append when the confirm card will show it. A long step is cut at
		// 300 runes, so an append past that cut would execute unseen.
		body := strings.TrimSpace(bodyNow + "\n" + change)
		if !codingPlanReviewChangeVisible(title, body, change) {
			body = strings.TrimSpace(change + "\n" + bodyNow)
		}
		if !codingPlanReviewChangeVisible(title, body, change) {
			if len(issue.Files) == 0 || codingReviewFilesEqual(tasks[idx].Files, issue.Files) {
				return nil, "", false
			}
			next, ok := codingPlanUpdateReviewStep(tasks, idx+1, tasks[idx].Description)
			if !ok {
				return nil, "", false
			}
			next[idx].Files = append([]string(nil), issue.Files...)
			return next, "", true
		}
		next, ok := codingPlanUpdateReviewStep(tasks, idx+1, body)
		if ok && len(issue.Files) > 0 {
			next[idx].Files = append([]string(nil), issue.Files...)
		}
		return next, "", ok
	case "insert":
		change := strings.TrimSpace(issue.Change)
		if change == "" || len(tasks) >= codingWorkbenchPlanMaxTasks {
			return nil, "", false
		}
		title := truncateRunesV2(change, 24)
		if codingPlanHasTitle(tasks, title) {
			return nil, "", false
		}
		// An unnamed insert goes ahead of trailing verify steps. Appending it
		// would put new work after the plan already says it is done.
		index := 0
		if idx := codingPlanStepByTarget(tasks, issue.Target); idx >= 0 {
			index = idx + 1
		}
		next, ok := codingPlanInsertReviewStep(tasks, index, &v2.TaskItem{
			Title:       title,
			Description: change,
			Files:       append([]string(nil), issue.Files...),
		})
		return next, "", ok
	default:
		return nil, "", false
	}
}

func codingPlanRenumber(tasks []*v2.TaskItem) {
	for i, task := range tasks {
		if task != nil {
			task.Index = i + 1
		}
	}
}

func codingPlanUpdateReviewStep(tasks []*v2.TaskItem, index int, body string) ([]*v2.TaskItem, bool) {
	idx := index - 1
	if idx < 0 || idx >= len(tasks) || tasks[idx] == nil || strings.TrimSpace(body) == "" {
		return nil, false
	}
	cloned := cloneCodingWorkbenchTasks(tasks)
	cloned[idx].Description = strings.TrimSpace(body)
	codingPlanRenumber(cloned)
	return cloned, true
}

func codingPlanInsertReviewStep(tasks []*v2.TaskItem, index int, step *v2.TaskItem) ([]*v2.TaskItem, bool) {
	if step == nil || len(tasks) >= codingWorkbenchPlanMaxTasks {
		return nil, false
	}
	if strings.TrimSpace(step.Title) == "" && strings.TrimSpace(step.Description) == "" {
		return nil, false
	}
	cloned := cloneCodingWorkbenchTasks(tasks)
	idx := index - 1
	if idx < 0 || idx > len(cloned) {
		idx = codingPlanInsertAt(cloned)
	}
	// Existing deps name steps by their old numbers. A step inserted at p
	// shifts every later number up by one.
	p := idx + 1
	for _, task := range cloned {
		if task == nil {
			continue
		}
		for i, dep := range task.DependsOn {
			if dep >= p {
				task.DependsOn[i] = dep + 1
			}
		}
	}
	cloned = append(cloned, nil)
	copy(cloned[idx+1:], cloned[idx:])
	cloned[idx] = &v2.TaskItem{
		Title:       strings.TrimSpace(step.Title),
		Description: strings.TrimSpace(step.Description),
		Files:       append([]string(nil), step.Files...),
	}
	codingPlanRenumber(cloned)
	return cloned, true
}

func codingPlanDeleteReviewStep(tasks []*v2.TaskItem, index int) ([]*v2.TaskItem, string, bool) {
	idx := index - 1
	if idx < 0 || idx >= len(tasks) || tasks[idx] == nil || len(tasks) <= codingWorkbenchPlanMinTasks {
		return nil, "", false
	}
	title := strings.TrimSpace(tasks[idx].Title)
	cloned := cloneCodingWorkbenchTasks(tasks)
	cloned = append(cloned[:idx], cloned[idx+1:]...)
	removed := idx + 1
	for _, task := range cloned {
		if task == nil || len(task.DependsOn) == 0 {
			continue
		}
		kept := make([]int, 0, len(task.DependsOn))
		for _, dep := range task.DependsOn {
			switch {
			case dep == removed:
				continue
			case dep > removed:
				kept = append(kept, dep-1)
			default:
				kept = append(kept, dep)
			}
		}
		task.DependsOn = kept
	}
	codingPlanRenumber(cloned)
	return cloned, title, true
}

func codingPlanStepByTarget(tasks []*v2.TaskItem, target string) int {
	want := codingPlanDialogueCompact(target)
	if want == "" {
		return -1
	}
	exact := -1
	best := -1
	bestLen := 0
	for i, task := range tasks {
		if task == nil {
			continue
		}
		title := codingPlanDialogueCompact(task.Title)
		if title == "" {
			continue
		}
		if title == want {
			exact = i
			break
		}
		// A target may wrap the step title with extra words. A fragment of
		// the title must not edit a different step.
		if utf8.RuneCountInString(title) < 4 || !strings.Contains(want, title) {
			continue
		}
		n := utf8.RuneCountInString(title)
		if n > bestLen {
			best = i
			bestLen = n
		}
	}
	if exact >= 0 {
		return exact
	}
	if best >= 0 {
		return best
	}
	// The plan the model reviews is numbered T1, T2. A bare number is only
	// used when it does not name a step title.
	if n := codingPlanTargetStepNumber(target); n >= 1 && n <= len(tasks) && tasks[n-1] != nil {
		return n - 1
	}
	return -1
}

func bindCodingPlanReviewTargets(tasks []*v2.TaskItem, issues []codingPlanReviewIssue) []codingPlanReviewIssue {
	if len(issues) == 0 {
		return issues
	}
	out := make([]codingPlanReviewIssue, len(issues))
	for i, issue := range issues {
		issue = issue.normalized()
		if codingPlanTargetIsBareNumber(issue.Target) {
			if n := codingPlanTargetStepNumber(issue.Target); n >= 1 && n <= len(tasks) && tasks[n-1] != nil {
				if title := strings.TrimSpace(tasks[n-1].Title); title != "" {
					issue.Target = title
				}
			}
		}
		out[i] = issue
	}
	return out
}

func codingPlanTargetIsBareNumber(target string) bool {
	if codingPlanTargetStepNumber(target) < 1 {
		return false
	}
	s := strings.TrimSpace(target)
	switch {
	case strings.HasPrefix(s, "第"):
		s = strings.TrimPrefix(s, "第")
	case strings.HasPrefix(s, "T"), strings.HasPrefix(s, "t"):
		s = s[1:]
	default:
		return false
	}
	i := 0
	s = strings.TrimSpace(s)
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	rest := strings.Trim(strings.TrimSpace(s[i:]), ":：.。")
	switch strings.ToLower(strings.TrimSpace(rest)) {
	case "", "步", "step":
		return true
	default:
		return false
	}
}

func codingPlanTargetStepNumber(target string) int {
	s := strings.TrimSpace(target)
	switch {
	case strings.HasPrefix(s, "第"):
		s = strings.TrimPrefix(s, "第")
	case strings.HasPrefix(s, "T"), strings.HasPrefix(s, "t"):
		s = s[1:]
	default:
		return 0
	}
	n, ok := codingPlanLeadingStepNumber(strings.TrimSpace(s))
	if !ok || n < 1 {
		return 0
	}
	return n
}

func codingPlanKeepsTitlesExcept(original, proposed []*v2.TaskItem, alreadyDropped map[string]bool, dropped string) bool {
	allowed := map[string]bool{}
	for title, ok := range alreadyDropped {
		if ok {
			allowed[title] = true
		}
	}
	if dropped != "" {
		allowed[codingPlanDialogueCompact(dropped)] = true
	}
	for _, task := range original {
		if task == nil {
			continue
		}
		title := strings.TrimSpace(task.Title)
		key := codingPlanDialogueCompact(title)
		if title == "" || allowed[key] {
			continue
		}
		if !codingPlanProposedKeepsTitle(proposed, title) {
			return false
		}
	}
	return len(proposed) >= codingWorkbenchPlanMinTasks || len(original) < codingWorkbenchPlanMinTasks
}

func (h *IMMessageHandler) runCodingPlanDialogueTurn(userID, userText, projectPath string, reviewSeq int64, onProgress func(string), onToken func(string)) *IMAgentResponse {
	mem := h.getStickyCodingWorkbenchMemory(userID)
	brief := strings.TrimSpace(mem.PlanDialogueBrief)
	if brief == "" {
		brief = strings.TrimSpace(userText)
	}
	// A review cancelled while this turn was starting must not wipe the plan
	// that replaced it. Clear and reopen only while this seq is still current.
	entered := false
	if !h.updateIfCodingPlanReview(userID, reviewSeq, func(m *stickyCodingWorkbenchMemory) {
		if !m.PlanDialogue {
			entered = true
			m.PendingPlanJSON = ""
			m.PendingPlanMarkdown = ""
			m.PendingPlanUserText = ""
			m.ExecutionPlan = ""
			m.StepStatuses = nil
			m.PlanRunStarted = false
			m.DisplayedStepRound = 0
		}
		m.PlanDialogue = true
		if strings.TrimSpace(m.PlanDialogueBrief) == "" {
			m.PlanDialogueBrief = brief
		}
	}) {
		return h.codingPlanDialogueResponse(onToken, codingPlanReviewSupersededText, nil)
	}
	if entered {
		h.emitCodingWorkbenchStepsUpdate(userID)
	}
	if onProgress != nil {
		onProgress("规划模式：先和你确认方案，确认前不会改文件")
	}

	pending, _ := h.loadStickyPendingCodingPlan(userID)
	if len(pending.Tasks) >= codingWorkbenchPlanMinTasks && strings.TrimSpace(userText) != brief {
		return h.reviseStickyPendingCodingPlan(userID, userText, projectPath, reviewSeq, onProgress, onToken)
	}
	tasks, reply, asked := h.draftCodingPlanDialogue(userID, brief, userText, projectPath)
	if asked || len(tasks) < codingWorkbenchPlanMinTasks {
		note := strings.TrimSpace(reply)
		if note == "" {
			note = "想先规划再开发。请补充要做的功能、做到什么程度，以及有没有不能改的部分。"
			if codingPlanDialogueMostlyASCII(userText) {
				note = "This is a plan-first request. Say what to build, how far it should go, and what must not change."
			}
		}
		if !h.updateIfCodingPlanReview(userID, reviewSeq, func(m *stickyCodingWorkbenchMemory) {
			m.RequirementRestatement = truncateRunesForSubAgent(note, 400)
		}) {
			return h.codingPlanDialogueResponse(onToken, codingPlanReviewSupersededText, nil)
		}
		h.emitCodingWorkbenchStepsUpdate(userID)
		log.Printf("[coding-plan] dialogue asking user=%s", userID)
		return h.codingPlanDialogueResponse(onToken, note+"\n\n"+codingPlanDialogueFooter(userText), nil)
	}
	if strings.TrimSpace(reply) == "" {
		reply = "这是按当前目标起草的规划。可以直接补充修改，确认前不会改文件。"
	}
	goal := codingPlanDialogueSubstance(brief, userText)
	if goal != "" && goal != brief {
		if !h.updateIfCodingPlanReview(userID, reviewSeq, func(m *stickyCodingWorkbenchMemory) {
			m.PlanDialogueBrief = goal
		}) {
			return h.codingPlanDialogueResponse(onToken, codingPlanReviewSupersededText, nil)
		}
	}
	tasks, reviewNote := h.selfReviewCodingPlan(userID, goal, projectPath, tasks, reviewSeq)
	if reviewNote != "" {
		reply = strings.TrimSpace(reviewNote + "\n" + reply)
	}
	log.Printf("[coding-plan] dialogue proposed user=%s steps=%d", userID, len(tasks))
	return h.commitCodingPlanDraft(userID, goal, tasks, reply, reviewSeq, onToken)
}

// codingPlanDialogueSubstance is the goal worth planning. A bare "先规划"
// stays the brief until the user says what to build; that later sentence
// replaces it, so confirm and direct-execute do not run the filler.
func codingPlanDialogueSubstance(brief, latest string) string {
	brief = strings.TrimSpace(brief)
	latest = strings.TrimSpace(latest)
	switch {
	case latest == "" || latest == brief:
		return brief
	case brief == "" || codingPlanDialogueTooThin(brief):
		return latest
	case codingPlanDialogueTooThin(latest):
		return brief
	case strings.Contains(latest, brief):
		return latest
	default:
		return brief + "\n" + latest
	}
}

func codingPlanTasksSame(a, b []*v2.TaskItem) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		at, bt := a[i], b[i]
		if at == nil || bt == nil {
			if at != bt {
				return false
			}
			continue
		}
		if strings.TrimSpace(at.Title) != strings.TrimSpace(bt.Title) {
			return false
		}
		if codingPlanStepBody(at.Description) != codingPlanStepBody(bt.Description) {
			return false
		}
		if v2.NormalizeTaskKind(at.Kind) != v2.NormalizeTaskKind(bt.Kind) {
			return false
		}
		if strings.Join(uniqueSortedSubAgentStrings(at.Files), "\x00") != strings.Join(uniqueSortedSubAgentStrings(bt.Files), "\x00") {
			return false
		}
	}
	return true
}

func (h *IMMessageHandler) rememberCodingPlanRevision(userID, feedback string, reviewSeq int64) {
	feedback = strings.TrimSpace(feedback)
	if h == nil || userID == "" || feedback == "" {
		return
	}
	feedback = truncateRunesV2(feedback, 300)
	key := codingPlanDialogueCompact(feedback)
	h.updateIfCodingPlanReview(userID, reviewSeq, func(m *stickyCodingWorkbenchMemory) {
		var kept []string
		for _, line := range strings.Split(m.PlanDialogueNotes, "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			if codingPlanDialogueCompact(line) == key {
				return
			}
			kept = append(kept, line)
		}
		kept = append(kept, feedback)
		if len(kept) > 8 {
			kept = kept[len(kept)-8:]
		}
		m.PlanDialogueNotes = strings.Join(kept, "\n")
	})
}

func codingPlanJoinGoalAndNotes(goal, notes string) string {
	goal = strings.TrimSpace(goal)
	goalKey := codingPlanDialogueCompact(goal)
	var lines []string
	seen := map[string]bool{}
	for _, line := range strings.Split(notes, "\n") {
		line = strings.TrimSpace(line)
		key := codingPlanDialogueCompact(line)
		if key == "" || seen[key] {
			continue
		}
		if goalKey != "" && strings.Contains(goalKey, key) {
			continue
		}
		seen[key] = true
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return goal
	}
	if goal == "" {
		return strings.Join(lines, "\n")
	}
	return goal + "\n\n补充要求：\n" + strings.Join(lines, "\n")
}

const codingPlanRevisionSystemPrompt = `You edit one existing coding plan. The user is changing that plan before any file is written. Return JSON only.

Prefer a patch: {"action":"patch","op":"insert|update|delete","index":1,"title":"...","description":"...","kind":"explore|implement|verify|review","reply":"..."}
index is 1-based. Use 0 when the host should pick the position.
insert adds one step. update rewrites that step. delete removes that step.
Do not renumber the other steps and do not drop a step the user did not reject.

A full replacement is allowed only when every current step title remains: {"action":"propose","reply":"...","steps":[{"title":"...","description":"...","kind":"explore|implement|verify|review","files":["relative/path"]}]}
reply names what changed, in the reply language fixed by the system prompt. Do not claim files were changed.`

// reviseStickyPendingCodingPlan folds a follow-up into the plan that is
// already waiting for confirmation. The original goal stays the goal.
func (h *IMMessageHandler) reviseStickyPendingCodingPlan(userID, userText, projectPath string, reviewSeq int64, onProgress func(string), onToken func(string)) *IMAgentResponse {
	pending, ok := h.loadStickyPendingCodingPlan(userID)
	if !ok || len(pending.Tasks) < codingWorkbenchPlanMinTasks {
		return h.runCodingPlanDialogueTurn(userID, userText, projectPath, reviewSeq, onProgress, onToken)
	}
	brief := strings.TrimSpace(pending.UserText)
	if brief == "" {
		brief = h.codingPlanDialogueGoal(userID, userText)
	}
	if !h.updateIfCodingPlanReview(userID, reviewSeq, func(m *stickyCodingWorkbenchMemory) {
		m.PlanDialogue = true
		if strings.TrimSpace(m.PlanDialogueBrief) == "" {
			m.PlanDialogueBrief = brief
		}
	}) {
		return h.codingPlanDialogueResponse(onToken, codingPlanReviewSupersededText, nil)
	}
	if onProgress != nil {
		onProgress("规划模式：正在把你的补充写进当前方案，确认前不会改文件")
	}

	tasks, reply := h.draftCodingPlanRevision(userID, brief, userText, projectPath, pending)
	if len(tasks) < codingWorkbenchPlanMinTasks {
		tasks, reply = patchCodingPlan(pending.Tasks, userText)
	}
	tasks, reviewNote := h.selfReviewCodingPlan(userID, brief, projectPath, tasks, reviewSeq)
	if reviewNote != "" {
		reply = strings.TrimSpace(reviewNote + "\n" + reply)
	}
	if !codingPlanTasksSame(pending.Tasks, tasks) {
		h.rememberCodingPlanRevision(userID, userText, reviewSeq)
	}
	log.Printf("[coding-plan] dialogue revised user=%s steps=%d", userID, len(tasks))
	return h.commitCodingPlanDraft(userID, brief, tasks, reply, reviewSeq, onToken)
}

// commitCodingPlanDraft stores a plan and shows it for confirmation. Step
// descriptions stay the step itself: the execution planner's "overall request"
// footer would copy the whole prompt into every step and make the next edit
// look like a new task.
func (h *IMMessageHandler) commitCodingPlanDraft(userID, brief string, tasks []*v2.TaskItem, note string, reviewSeq int64, onToken func(string)) *IMAgentResponse {
	tasks = finalizeCodingWorkbenchTasks(tasks, brief)
	// Review judges this softened dependency graph. Finalizing again would
	// chain explore steps the review had already cleared, and the user would
	// confirm a different plan.
	tasks = softenExploreOnlyPlanDeps(tasks)
	for _, task := range tasks {
		if task != nil {
			task.Description = codingPlanStepBody(task.Description)
		}
	}
	if len(tasks) > codingWorkbenchPlanMaxTasks {
		tasks = tasks[:codingWorkbenchPlanMaxTasks]
	}
	if len(tasks) == 0 {
		return h.codingPlanDialogueResponse(onToken, "这轮评审没有形成可确认的步骤。", nil)
	}
	note = strings.TrimSpace(note)
	if note == "" {
		note = "规划已更新。确认前不会改文件。"
	}
	coverageBanner := ""
	if len(tasks) >= codingWorkbenchPlanMinTasks && codingPlanCoverageCheckEnabled(h) {
		covered, banner := h.applyCodingPlanCoverageCheck(userID, brief, projectPathFromSessionOwnerID(userID), tasks)
		if len(covered) >= codingWorkbenchPlanMinTasks {
			tasks = covered
		}
		coverageBanner = banner
	}
	markdown := formatCodingWorkbenchPlanMarkdown(brief, tasks)
	if coverageBanner != "" {
		markdown = coverageBanner + "\n\n" + markdown
	}
	steps := codingWorkbenchStepsFromTasks(tasks, codingStepPending)
	if len(steps) > 0 {
		projected := make([]codingWorkbenchStepStatus, len(steps))
		copy(projected, steps)
		for i := range projected {
			projected[i].Summary = codingStepChecklistNote(projected[i].Summary)
		}
		steps = projected
	}
	pending := codingWorkbenchPendingPlan{
		UserText:  strings.TrimSpace(brief),
		Markdown:  strings.TrimSpace(markdown),
		Tasks:     cloneCodingWorkbenchTasks(tasks),
		CreatedAt: time.Now().Unix(),
	}
	raw, err := json.Marshal(pending)
	if err != nil {
		return h.codingPlanDialogueResponse(onToken, "这轮评审没有写成可确认的方案。", nil)
	}
	// The seq check and the write share one update. A cancel that lands between
	// them used to clear the plan and then let this commit put it back.
	stored := false
	h.updateStickyCodingWorkbenchMemory(userID, func(m *stickyCodingWorkbenchMemory) {
		if reviewSeq != 0 && m.PlanReviewSeq != reviewSeq {
			return
		}
		m.PendingPlanJSON = string(raw)
		m.PendingPlanMarkdown = pending.Markdown
		m.PendingPlanUserText = pending.UserText
		if ep := persistedExecutionPlanMarkdown(brief, pending.Markdown, tasks); ep != "" {
			m.ExecutionPlan = ep
		}
		m.StepStatuses = steps
		m.DisplayedStepRound = 0
		m.RequirementRestatement = truncateRunesForSubAgent(note, 400)
		stored = true
	})
	if !stored {
		return h.codingPlanDialogueResponse(onToken, codingPlanReviewSupersededText, nil)
	}
	h.emitCodingWorkbenchStepsUpdate(userID)
	body := note + "\n\n" + formatPendingPlanApprovalText(markdown, len(tasks)) + "\n\n" + codingPlanDialogueFooter(brief)
	return h.codingPlanDialogueResponse(onToken, body, codingPlanApproveActions())
}

func (h *IMMessageHandler) draftCodingPlanRevision(userID, brief, latest, projectPath string, pending codingWorkbenchPendingPlan) ([]*v2.TaskItem, string) {
	if tasks := extractUserProvidedCodingPlan(latest); len(tasks) >= codingWorkbenchPlanMinTasks {
		return tasks, "已换成你写出的步骤。"
	}
	if !codingPlanFeedbackIsEdit(pending.Tasks, latest) {
		return cloneCodingWorkbenchTasks(pending.Tasks), "没有改方案。要调整的话直接说加上、改成或去掉哪一步。"
	}
	// A short add, refine, or delete is a local patch. Waiting on a model here
	// is what turned "需要有图形界面" into a replacement plan.
	if codingPlanHostPatchConfident(pending.Tasks, latest) {
		return patchCodingPlan(pending.Tasks, latest)
	}
	if raw := h.callCodingPlanRevisionModel(userID, brief, latest, projectPath, pending.Markdown); raw != "" {
		if op, index, patch, reply, ok := parseCodingPlanPatch(raw); ok && codingPlanModelOpAgrees(pending.Tasks, op, index, patch, latest) {
			index = codingPlanResolveOpIndex(pending.Tasks, op, index, latest)
			if tasks, summary, applied := applyCodingPlanOp(pending.Tasks, op, index, patch); applied {
				if strings.TrimSpace(reply) != "" {
					summary = reply
				}
				return tasks, summary
			}
		}
		if tasks, reply, asked, ok := parseCodingPlanDialogue(raw); ok && !asked && len(tasks) >= codingWorkbenchPlanMinTasks {
			if !codingPlanRevisionDropsSteps(pending.Tasks, tasks, latest) {
				if strings.TrimSpace(reply) == "" {
					reply = "已按你的补充更新规划。"
				}
				return tasks, reply
			}
			log.Printf("[coding-plan] rejected revision that dropped current steps")
		}
	}
	return patchCodingPlan(pending.Tasks, latest)
}

// codingPlanHostPatchConfident reports an edit the local patch can apply
// without a model: a named step to change or remove, or one short new step.
func codingPlanHostPatchConfident(tasks []*v2.TaskItem, feedback string) bool {
	feedback = strings.TrimSpace(feedback)
	if feedback == "" || utf8.RuneCountInString(feedback) > 48 {
		return false
	}
	return codingPlanFeedbackIsEdit(tasks, feedback)
}

// codingPlanFeedbackIsEdit is a change to the current steps. A question about
// the plan is not a new step, and neither is a short remark that names nothing.
func codingPlanFeedbackIsEdit(tasks []*v2.TaskItem, feedback string) bool {
	if len(extractUserProvidedCodingPlan(feedback)) >= codingWorkbenchPlanMinTasks {
		return true
	}
	if codingPlanMatchingStep(tasks, feedback) >= 0 || codingPlanFeedbackHasChangeCue(feedback) {
		return true
	}
	if codingPlanFeedbackIsQuestion(feedback) {
		return false
	}
	return utf8.RuneCountInString(codingPlanFeedbackFocus(feedback)) >= 4
}

// codingPlanModelOpAgrees rejects a model patch that does not match the
// user's sentence. A delete is accepted only for a removal of the named step.
func codingPlanModelOpAgrees(tasks []*v2.TaskItem, op string, index int, patch *v2.TaskItem, feedback string) bool {
	focus := codingPlanFeedbackFocus(feedback)
	switch strings.ToLower(strings.TrimSpace(op)) {
	case "delete":
		if !codingPlanFeedbackRemoves(feedback) {
			return false
		}
		idx := codingPlanResolveOpIndex(tasks, op, index, feedback) - 1
		return idx >= 0 && idx < len(tasks) && codingPlanStepMatchesFocus(tasks[idx], focus)
	case "update":
		if patch == nil {
			return false
		}
		blob := codingPlanDialogueCompact(patch.Title + patch.Description)
		return focus != "" && (strings.Contains(blob, focus) || strings.Contains(codingPlanDialogueCompact(feedback), codingPlanDialogueCompact(patch.Title)))
	case "insert":
		if codingPlanFeedbackRemoves(feedback) || patch == nil || codingPlanMatchingStep(tasks, feedback) >= 0 {
			return false
		}
		title := codingPlanDialogueCompact(patch.Title)
		blob := codingPlanDialogueCompact(patch.Title + patch.Description)
		if focus == "" {
			return title != ""
		}
		return strings.Contains(blob, focus) || (title != "" && strings.Contains(focus, title))
	default:
		return false
	}
}

func codingPlanResolveOpIndex(tasks []*v2.TaskItem, op string, index int, feedback string) int {
	if index > 0 || (op != "delete" && op != "update") {
		return index
	}
	if idx := codingPlanMatchingStep(tasks, feedback); idx >= 0 {
		return idx + 1
	}
	return index
}

// codingPlanRevisionDropsSteps reports a replacement that lost a current step
// the user did not ask to remove. Mentioning the new request is not enough.
func codingPlanRevisionDropsSteps(current, proposed []*v2.TaskItem, feedback string) bool {
	if len(proposed) == 0 {
		return true
	}
	removeFocus := ""
	if codingPlanFeedbackRemoves(feedback) {
		removeFocus = codingPlanFeedbackFocus(feedback)
	}
	for _, task := range current {
		if task == nil {
			continue
		}
		title := strings.TrimSpace(task.Title)
		if title == "" {
			continue
		}
		if removeFocus != "" && strings.Contains(codingPlanDialogueCompact(title), removeFocus) {
			continue
		}
		if !codingPlanProposedKeepsTitle(proposed, title) {
			return true
		}
	}
	return false
}

func codingPlanProposedKeepsTitle(proposed []*v2.TaskItem, title string) bool {
	want := codingPlanDialogueCompact(title)
	if want == "" {
		return true
	}
	for _, task := range proposed {
		if task == nil {
			continue
		}
		blob := codingPlanDialogueCompact(task.Title)
		if strings.Contains(blob, want) {
			return true
		}
	}
	return false
}

// patchCodingPlan applies one user message as an edit of the current steps.
// A removal deletes the named step. A refinement rewrites the step it names.
// Anything else is inserted once, ahead of the closing verify step.
func patchCodingPlan(tasks []*v2.TaskItem, feedback string) ([]*v2.TaskItem, string) {
	feedback = strings.TrimSpace(feedback)
	if feedback == "" || len(tasks) == 0 {
		return cloneCodingWorkbenchTasks(tasks), "规划没有变化。"
	}
	if codingPlanFeedbackRemoves(feedback) {
		if idx := codingPlanMatchingStep(tasks, feedback); idx >= 0 {
			title := strings.TrimSpace(tasks[idx].Title)
			if next, summary, ok := applyCodingPlanOp(tasks, "delete", idx+1, nil); ok {
				return next, summary
			}
			next, _, ok := applyCodingPlanOp(tasks, "update", idx+1, &v2.TaskItem{
				Title:       title,
				Description: codingPlanStepBody(tasks[idx].Description) + "\n本步取消：" + feedback,
			})
			if !ok {
				return cloneCodingWorkbenchTasks(tasks), "步骤不能再少，也没能改掉「" + title + "」。"
			}
			return next, "步骤不能再少，已在「" + title + "」标成取消。"
		}
		if codingPlanFeedbackHardRemove(feedback) {
			name := codingPlanFeedbackFocus(feedback)
			if name == "" {
				name = feedback
			}
			return cloneCodingWorkbenchTasks(tasks), "当前步骤里没有和「" + name + "」对应的一步，没有删步骤。"
		}
	}
	if idx := codingPlanMatchingStep(tasks, feedback); idx >= 0 {
		title := strings.TrimSpace(tasks[idx].Title)
		body := codingPlanStepBody(tasks[idx].Description)
		if strings.Contains(body, feedback) {
			return cloneCodingWorkbenchTasks(tasks), "「" + title + "」里已经有这项。"
		}
		next, summary, ok := applyCodingPlanOp(tasks, "update", idx+1, &v2.TaskItem{
			Title:       title,
			Description: strings.TrimSpace(body + "\n" + feedback),
		})
		if ok {
			return next, summary
		}
	}
	step := &v2.TaskItem{
		Title:       codingPlanChangeTitle(feedback),
		Description: feedback,
	}
	if next, summary, ok := applyCodingPlanOp(tasks, "insert", 0, step); ok {
		return next, summary
	}
	return codingPlanFoldFeedback(tasks, feedback)
}

// codingPlanFoldFeedback keeps a change when the plan is already at the step
// cap, by writing it into the last implementation step.
func codingPlanFoldFeedback(tasks []*v2.TaskItem, feedback string) ([]*v2.TaskItem, string) {
	idx := codingPlanInsertAt(tasks) - 1
	if idx < 0 {
		idx = len(tasks) - 1
	}
	if idx < 0 || idx >= len(tasks) || tasks[idx] == nil {
		return cloneCodingWorkbenchTasks(tasks), "规划已有 " + strconv.Itoa(len(tasks)) + " 步，这条补充没有写进去。"
	}
	title := strings.TrimSpace(tasks[idx].Title)
	body := codingPlanStepBody(tasks[idx].Description)
	if strings.Contains(body, feedback) {
		return cloneCodingWorkbenchTasks(tasks), "「" + title + "」里已经有这项。"
	}
	next, _, ok := applyCodingPlanOp(tasks, "update", idx+1, &v2.TaskItem{
		Title:       title,
		Description: strings.TrimSpace(body + "\n" + feedback),
	})
	if !ok {
		return cloneCodingWorkbenchTasks(tasks), "规划已有 " + strconv.Itoa(len(tasks)) + " 步，这条补充没有写进去。"
	}
	return next, "规划已有 " + strconv.Itoa(len(tasks)) + " 步，已把补充写进「" + title + "」。"
}

// applyCodingPlanOp is the only way a plan grows, shrinks, or changes a step.
// index is 1-based. 0 lets insert choose the slot ahead of trailing verify steps.
func applyCodingPlanOp(tasks []*v2.TaskItem, op string, index int, patch *v2.TaskItem) ([]*v2.TaskItem, string, bool) {
	cloned := cloneCodingWorkbenchTasks(tasks)
	for _, task := range cloned {
		if task == nil {
			continue
		}
		task.Description = codingPlanStepBody(task.Description)
		task.DependsOn = nil
	}
	switch strings.ToLower(strings.TrimSpace(op)) {
	case "delete":
		idx := index - 1
		if idx < 0 || idx >= len(cloned) || cloned[idx] == nil {
			return nil, "", false
		}
		if len(cloned) <= codingWorkbenchPlanMinTasks {
			return nil, "", false
		}
		title := strings.TrimSpace(cloned[idx].Title)
		cloned = append(cloned[:idx], cloned[idx+1:]...)
		reindexCodingPlan(cloned)
		return cloned, "已去掉「" + title + "」。", true
	case "update":
		idx := index - 1
		if idx < 0 || idx >= len(cloned) || cloned[idx] == nil || patch == nil {
			return nil, "", false
		}
		if title := strings.TrimSpace(patch.Title); title != "" && codingPlanTitleKeepsIdentity(cloned[idx].Title, title) {
			cloned[idx].Title = title
		}
		if desc := strings.TrimSpace(patch.Description); desc != "" {
			cloned[idx].Description = desc
		}
		if len(patch.Files) > 0 {
			cloned[idx].Files = append([]string(nil), patch.Files...)
		}
		if kind := v2.NormalizeTaskKind(patch.Kind); kind != "" {
			cloned[idx].Kind = kind
		}
		reindexCodingPlan(cloned)
		return cloned, "已更新「" + strings.TrimSpace(cloned[idx].Title) + "」。", true
	case "insert":
		if patch == nil || (strings.TrimSpace(patch.Title) == "" && strings.TrimSpace(patch.Description) == "") {
			return nil, "", false
		}
		if len(cloned) >= codingWorkbenchPlanMaxTasks {
			return nil, "", false
		}
		if strings.TrimSpace(patch.Title) == "" {
			patch.Title = truncateRunesV2(patch.Description, 24)
		}
		idx := index - 1
		if idx < 0 || idx > len(cloned) {
			idx = codingPlanInsertAt(cloned)
		}
		cloned = append(cloned, nil)
		copy(cloned[idx+1:], cloned[idx:])
		cloned[idx] = &v2.TaskItem{
			Title:       strings.TrimSpace(patch.Title),
			Description: strings.TrimSpace(patch.Description),
			Kind:        v2.NormalizeTaskKind(patch.Kind),
			Files:       append([]string(nil), patch.Files...),
		}
		reindexCodingPlan(cloned)
		return cloned, "已加入「" + strings.TrimSpace(patch.Title) + "」。", true
	default:
		return nil, "", false
	}
}

func reindexCodingPlan(tasks []*v2.TaskItem) {
	for i, task := range tasks {
		if task != nil {
			task.Index = i + 1
			task.DependsOn = nil
		}
	}
}

func codingPlanInsertAt(tasks []*v2.TaskItem) int {
	i := len(tasks)
	for i > 0 && codingPlanStepLooksLikeVerify(tasks[i-1]) {
		i--
	}
	if i == 0 {
		return len(tasks)
	}
	return i
}

func codingPlanMatchingStep(tasks []*v2.TaskItem, feedback string) int {
	focus := codingPlanFeedbackFocus(feedback)
	if utf8.RuneCountInString(focus) < 2 {
		return -1
	}
	best := -1
	bestLen := 0
	for i, task := range tasks {
		if task == nil || !codingPlanStepMatchesFocus(task, focus) {
			continue
		}
		n := utf8.RuneCountInString(codingPlanDialogueCompact(task.Title))
		if n > bestLen {
			best = i
			bestLen = n
		}
	}
	if best >= 0 {
		return best
	}
	return codingPlanSegmentStep(tasks, focus)
}

// codingPlanSegmentStep matches "验证要覆盖表单提交失败" to a step titled
// "构建并验证": the sentence starts with one piece of that title. The piece
// has to be unique, so "结束时保存分数" does not attach to "自撞结束".
func codingPlanSegmentStep(tasks []*v2.TaskItem, focus string) int {
	if utf8.RuneCountInString(focus) < 4 {
		return -1
	}
	best := -1
	bestLen := 0
	tied := false
	for i, task := range tasks {
		if task == nil {
			continue
		}
		for _, seg := range codingPlanTitleSegments(task.Title) {
			// "build" is a prefix of "build the installer" once spaces are
			// removed. A short Latin fragment must not capture that sentence.
			if codingPlanSegmentIsLatin(seg) && utf8.RuneCountInString(seg) < 6 {
				continue
			}
			if !strings.HasPrefix(focus, seg) {
				continue
			}
			n := utf8.RuneCountInString(seg)
			switch {
			case n > bestLen:
				best = i
				bestLen = n
				tied = false
			case n == bestLen && i != best:
				tied = true
			}
		}
	}
	if tied {
		return -1
	}
	return best
}

func codingPlanTitleSegments(title string) []string {
	parts := strings.FieldsFunc(title, func(r rune) bool {
		switch r {
		case '、', '，', ',', '。', '和', '与', '并', '及', '/', '|':
			return true
		default:
			return unicode.IsSpace(r)
		}
	})
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = codingPlanDialogueCompact(part)
		if utf8.RuneCountInString(part) >= 2 {
			out = append(out, part)
		}
	}
	return out
}

func codingPlanSegmentIsLatin(seg string) bool {
	if seg == "" {
		return false
	}
	for _, r := range seg {
		if r > 127 {
			return false
		}
	}
	return true
}

// codingPlanStepMatchesFocus matches the step title only. Descriptions repeat
// the original goal, and a goal that mentions "测试" would capture every later
// edit about tests.
func codingPlanStepMatchesFocus(task *v2.TaskItem, focus string) bool {
	if task == nil || focus == "" {
		return false
	}
	title := codingPlanDialogueCompact(task.Title)
	if title == "" {
		return false
	}
	if strings.Contains(title, focus) {
		return true
	}
	// "图形界面用 SDL" and "试一下图形界面" both refine a step titled 图形界面.
	// A two-character title such as "实现" must not capture a longer new request.
	if utf8.RuneCountInString(title) < 4 || !strings.Contains(focus, title) {
		return false
	}
	extra := utf8.RuneCountInString(focus) - utf8.RuneCountInString(title)
	return extra >= 0 && extra <= 8
}

func codingPlanTitleKeepsIdentity(current, next string) bool {
	oldTitle := codingPlanDialogueCompact(current)
	newTitle := codingPlanDialogueCompact(next)
	if oldTitle == "" || newTitle == "" {
		return true
	}
	return strings.Contains(newTitle, oldTitle) || strings.Contains(oldTitle, newTitle)
}

func codingPlanChangeTitle(feedback string) string {
	text := strings.TrimSpace(codingPlanStripEnglishCues(feedback))
	for _, marker := range []string{"不要", "去掉", "删除", "取消", "不用", "需要有", "需要", "加上", "增加", "改成", "改为", "添加", "帮我", "一下"} {
		text = strings.ReplaceAll(text, marker, "")
	}
	text = strings.TrimSpace(text)
	for {
		trimmed := strings.TrimSpace(text)
		for _, marker := range []string{"把", "将", "请"} {
			trimmed = strings.TrimPrefix(trimmed, marker)
		}
		trimmed = strings.TrimSpace(trimmed)
		if trimmed == text {
			break
		}
		text = trimmed
	}
	if utf8.RuneCountInString(text) >= 2 {
		return truncateRunesV2(text, 24)
	}
	return truncateRunesV2(strings.TrimSpace(feedback), 24)
}

func codingPlanStepBody(desc string) string {
	if i := strings.Index(strings.ToLower(desc), "\n\n## overall request"); i >= 0 {
		desc = desc[:i]
	}
	desc = strings.TrimSpace(desc)
	for _, tail := range []string{"确认前不写文件。", "确认前不写文件"} {
		if strings.HasSuffix(desc, tail) {
			desc = strings.TrimSpace(strings.TrimSuffix(desc, tail))
			desc = strings.TrimRight(desc, "。.")
		}
	}
	return strings.TrimSpace(desc)
}

func codingPlanStepLooksLikeVerify(task *v2.TaskItem) bool {
	if task == nil {
		return false
	}
	title := strings.TrimSpace(task.Title)
	for _, marker := range []string{"测试", "验证", "构建", "编译", "说明", "文档"} {
		if strings.Contains(title, marker) {
			return true
		}
	}
	return codingPlanLatinTitleIsClosing(title)
}

// codingPlanLatinTitleIsClosing is a trailing check such as "Build and verify"
// or "Run tests". "Build the installer" names a feature, and "contest" only
// happens to contain the letters "test".
func codingPlanLatinTitleIsClosing(title string) bool {
	closing := map[string]bool{
		"readme": true, "test": true, "tests": true, "build": true, "verify": true, "verification": true,
	}
	skip := map[string]bool{
		"and": true, "the": true, "a": true, "an": true, "to": true, "run": true, "running": true,
	}
	sawClosing := false
	for _, field := range strings.Fields(strings.ToLower(title)) {
		field = strings.Trim(field, ".,!?;:\"'")
		if field == "" || skip[field] {
			continue
		}
		if closing[field] {
			sawClosing = true
			continue
		}
		return false
	}
	return sawClosing
}

func codingPlanFeedbackRemoves(feedback string) bool {
	if !codingPlanFeedbackHasMarker(feedback, []string{"不要", "去掉", "删除", "取消", "不用", "remove", "drop", "without"}) {
		return false
	}
	// "需要图形界面，不用只做控制台" is a new scope, not a request to delete a step.
	return !codingPlanFeedbackHasMarker(feedback, []string{"需要", "加上", "增加", "改成", "改为", "添加"})
}

func codingPlanFeedbackHardRemove(feedback string) bool {
	return codingPlanFeedbackRemoves(feedback) && codingPlanFeedbackHasMarker(feedback, []string{"不要", "去掉", "删除", "取消", "remove", "drop"})
}

func codingPlanFeedbackHasChangeCue(feedback string) bool {
	return codingPlanFeedbackHasMarker(feedback, []string{
		"不要", "去掉", "删除", "取消", "不用", "需要", "加上", "增加", "改成", "改为", "添加",
		"remove", "drop", "without", "add",
	})
}

func codingPlanFeedbackIsQuestion(feedback string) bool {
	if strings.ContainsAny(feedback, "?？") {
		return true
	}
	compact := codingPlanDialogueCompact(feedback)
	for _, marker := range []string{
		"为什么", "為何", "怎么", "怎麼", "如何", "怎么样", "怎麼樣",
		"是什么", "是什麼", "什么意思", "什麼意思", "有几", "有幾",
	} {
		if strings.Contains(compact, marker) {
			return true
		}
	}
	if codingPlanFeedbackHasMarker(feedback, []string{"why", "how", "what"}) {
		return true
	}
	return strings.HasSuffix(compact, "吗") || strings.HasSuffix(compact, "嗎") || strings.HasSuffix(compact, "么") || strings.HasSuffix(compact, "呢")
}

func codingPlanFeedbackHasMarker(feedback string, markers []string) bool {
	compact := codingPlanDialogueCompact(feedback)
	for _, marker := range markers {
		if marker == "" {
			continue
		}
		if marker[0] < 128 {
			if codingPlanHasLatinWord(feedback, marker) {
				return true
			}
			continue
		}
		if strings.Contains(compact, marker) {
			return true
		}
	}
	return false
}

func codingPlanHasLatinWord(feedback, word string) bool {
	for _, field := range strings.Fields(strings.ToLower(feedback)) {
		field = strings.Trim(field, ".,!?;:\"'")
		if field == word {
			return true
		}
	}
	return false
}

func codingPlanFeedbackFocus(feedback string) string {
	compact := codingPlanDialogueCompact(codingPlanStripEnglishCues(feedback))
	for _, marker := range []string{"不要", "去掉", "删除", "取消", "不用", "需要有", "需要", "加上", "增加", "改成", "改为", "添加", "帮我", "一下"} {
		compact = strings.ReplaceAll(compact, marker, "")
	}
	for {
		trimmed := compact
		for _, marker := range []string{"把", "将", "请"} {
			trimmed = strings.TrimPrefix(trimmed, marker)
		}
		if trimmed == compact {
			break
		}
		compact = trimmed
	}
	return compact
}

func codingPlanStripEnglishCues(feedback string) string {
	drop := map[string]bool{
		"add": true, "need": true, "needs": true, "please": true,
		"remove": true, "drop": true, "without": true, "change": true,
		"a": true, "an": true, "the": true,
	}
	var kept []string
	for _, field := range strings.Fields(feedback) {
		word := strings.Trim(strings.ToLower(field), ".,!?;:\"'")
		if drop[word] {
			continue
		}
		kept = append(kept, field)
	}
	if len(kept) == 0 {
		return feedback
	}
	return strings.Join(kept, " ")
}

func (h *IMMessageHandler) callCodingPlanRevisionModel(userID, brief, latest, projectPath, currentMarkdown string) string {
	if h == nil {
		return ""
	}
	cfg := h.codingPlanLLMConfigForSession(userID)
	if strings.TrimSpace(cfg.URL) == "" || strings.TrimSpace(cfg.Model) == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString("Original request:\n")
	b.WriteString(truncateRunesV2(brief, 2000))
	b.WriteString("\n\nCurrent plan:\n")
	b.WriteString(truncateRunesV2(currentMarkdown, 2500))
	b.WriteString("\n\nChange requested:\n")
	b.WriteString(truncateRunesV2(latest, 2000))
	if p := strings.TrimSpace(projectPath); p != "" {
		b.WriteString("\n\nProject path: ")
		b.WriteString(p)
	}
	systemPrompt := agent.AppendResponseLanguageRules(codingPlanRevisionSystemPrompt, h.promptResponseLanguage(nil))
	layer := h.codingRoleLayer(userID, codingModelRoleReview)
	log.Printf("[coding-role] task=- kind=plan role=review layer=%s model=%s same_model=%t caller=%q result=ok",
		layer, strings.TrimSpace(cfg.Model), !h.codingRolesDistinct(userID), "coding-plan-revision")
	revisionCtx := llm.WithRequestTrace(context.Background(), llm.RequestTrace{
		Caller:  "coding-plan-revision",
		OwnerID: strings.TrimSpace(userID),
		Role:    codingModelRoleReview,
		Layer:   layer,
	})
	return h.callLightweightLLMWithAttemptsCtx(revisionCtx, cfg, systemPrompt, b.String(), 45, 3)
}

func (h *IMMessageHandler) draftCodingPlanDialogue(userID, brief, latest, projectPath string) ([]*v2.TaskItem, string, bool) {
	if tasks := extractUserProvidedCodingPlan(latest); len(tasks) >= codingWorkbenchPlanMinTasks {
		return tasks, "已按你列出的步骤起草。", false
	}
	goal := codingPlanDialogueSubstance(brief, latest)
	// A bare "先规划" has nothing to break into steps. Ask before inventing a product.
	if codingPlanDialogueTooThin(goal) && !codingRequestLooksModeratelyComplex(goal) {
		return nil, "", true
	}
	// Same planner the workbench uses for a multi-step execution plan. A second
	// dialogue model here only produced a rival draft.
	if _, tasks := h.planCodingWorkbenchTasks(userID, goal, projectPath, h.getStickyCodingWorkbenchMemory(userID)); len(tasks) >= codingWorkbenchPlanMinTasks {
		if codingPlanDialogueMostlyASCII(goal) {
			return tasks, "The goal is split into steps you can confirm.", false
		}
		return tasks, "已按目标拆成可确认的步骤。", false
	}
	if codingPlanDialogueMostlyASCII(goal) {
		return hostCodingPlanScaffold(goal), "The model did not return steps, so this draft follows the goal. You can edit it directly.", false
	}
	return hostCodingPlanScaffold(goal), "模型没有返回步骤，已按目标起草一版，你可以直接改。", false
}

func hostCodingPlanScaffold(goal string) []*v2.TaskItem {
	goal = strings.TrimSpace(goal)
	short := truncateRunesV2(goal, 80)
	if codingPlanDialogueMostlyASCII(goal) {
		return []*v2.TaskItem{
			{Index: 1, Title: "Confirm the scope", Description: "Read the related code and name the files to change and the behavior to keep. Goal: " + short},
			{Index: 2, Title: "Implement the goal", Description: "Implement this goal: " + short + ". Do not add features that were not asked for."},
			{Index: 3, Title: "Build and verify", Description: "Build and run, and check that the requested behavior works."},
		}
	}
	return []*v2.TaskItem{
		{Index: 1, Title: "确认改动范围", Description: "阅读相关代码，确定要改的文件和必须保留的行为。目标：" + short},
		{Index: 2, Title: "按目标实现", Description: "实现这个目标：" + short + "。不扩大到没提到的功能。"},
		{Index: 3, Title: "构建并验证", Description: "构建并运行，确认目标行为成立。"},
	}
}

type codingPlanDialogueJSON struct {
	Action string                        `json:"action"`
	Reply  string                        `json:"reply"`
	Steps  []codingWorkbenchPlanStepJSON `json:"steps"`
}

func parseCodingPlanPatch(raw string) (op string, index int, patch *v2.TaskItem, reply string, ok bool) {
	raw = strings.TrimSpace(raw)
	if i := strings.Index(raw, "{"); i >= 0 {
		if j := strings.LastIndex(raw, "}"); j > i {
			raw = raw[i : j+1]
		}
	}
	var payload struct {
		Action      string   `json:"action"`
		Op          string   `json:"op"`
		Index       int      `json:"index"`
		Title       string   `json:"title"`
		Description string   `json:"description"`
		Kind        string   `json:"kind"`
		Reply       string   `json:"reply"`
		Files       []string `json:"files"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return "", 0, nil, "", false
	}
	op = strings.ToLower(strings.TrimSpace(payload.Op))
	action := strings.ToLower(strings.TrimSpace(payload.Action))
	if action != "" && action != "patch" {
		return "", 0, nil, "", false
	}
	switch op {
	case "insert", "update", "delete":
	default:
		return "", 0, nil, "", false
	}
	return op, payload.Index, &v2.TaskItem{
		Title:       strings.TrimSpace(payload.Title),
		Description: strings.TrimSpace(payload.Description),
		Kind:        v2.NormalizeTaskKind(payload.Kind),
		Files:       payload.Files,
	}, strings.TrimSpace(payload.Reply), true
}

func parseCodingPlanDialogue(raw string) ([]*v2.TaskItem, string, bool, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, "", false, false
	}
	if i := strings.Index(raw, "{"); i >= 0 {
		if j := strings.LastIndex(raw, "}"); j > i {
			raw = raw[i : j+1]
		}
	}
	var payload codingPlanDialogueJSON
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return nil, "", false, false
	}
	reply := strings.TrimSpace(payload.Reply)
	switch strings.ToLower(strings.TrimSpace(payload.Action)) {
	case "ask":
		return nil, reply, true, true
	case "propose":
		tasks := stepsJSONToTasks(payload.Steps)
		return tasks, reply, false, true
	default:
		return nil, "", false, false
	}
}

func (h *IMMessageHandler) codingPlanDialogueResponse(onToken func(string), text string, actions []IMResponseAction) *IMAgentResponse {
	text = strings.TrimSpace(text)
	if onToken != nil && text != "" {
		onToken("\n\n" + text)
	}
	return &IMAgentResponse{Text: text, Actions: actions}
}

func codingPlanDialogueFooter(userText string) string {
	if codingPlanDialogueMostlyASCII(userText) {
		return "The plan was self-reviewed before it reached you. Object or add detail and it will be replanned. Nothing is written until you confirm."
	}
	return "这版已先自动评审。可以提出异议或补充，随后会重新规划。确认前不会改文件。"
}

func codingPlanDialogueMostlyASCII(text string) bool {
	letters := 0
	nonASCII := 0
	for _, r := range text {
		if r > 127 && unicode.IsLetter(r) {
			nonASCII++
		}
		if unicode.IsLetter(r) {
			letters++
		}
	}
	return letters > 0 && nonASCII == 0
}

// codingUserWantsPlanFirst reports an explicit "plan, then build" intent.
// Complexity alone does not qualify: that path already has its own gate.
func codingUserWantsPlanFirst(text string) bool {
	text = strings.TrimSpace(text)
	if text == "" || codingPlanDialogueIsModeQuestion(text) {
		return false
	}
	compact := codingPlanDialogueCompact(text)
	for _, marker := range []string{
		"先规划", "先規劃", "规划模式", "規劃模式", "规划一下", "規劃一下",
		"先设计", "先設計", "先出方案", "先出计划", "先出計劃",
		"先出开发文档", "先写开发文档", "先寫開發文檔", "先写设计文档", "先寫設計文檔",
		"确认后再开发", "确认后再写", "确认后再做", "确认后再开工", "确认后再实现",
		"確認後再開發", "確認後再寫", "確認後再做", "確認後再開工",
		"先别写代码", "先不要写代码", "先别改代码", "先不要改代码",
		"先別寫程式", "先不要寫程式",
		"先定方案", "先讨论方案", "先討論方案",
		"planfirst", "designfirst", "planbefore", "beforecoding", "beforeyoucode",
		"dontcodeyet", "donotcodeyet", "writeaplan", "draftaplan",
	} {
		if strings.Contains(compact, marker) {
			return true
		}
	}
	lower := strings.ToLower(text)
	for _, phrase := range []string{
		"plan first", "design first", "plan before", "before coding", "before you code",
		"don't code yet", "do not code yet", "write a plan", "draft a plan",
	} {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	return false
}

func codingPlanDialogueIsModeQuestion(text string) bool {
	if utf8.RuneCountInString(strings.TrimSpace(text)) > 18 {
		return false
	}
	compact := codingPlanDialogueCompact(text)
	if !strings.Contains(compact, "规划") && !strings.Contains(compact, "規劃") && !strings.Contains(compact, "plan") {
		return false
	}
	for _, marker := range []string{"是什么", "是什麼", "怎么用", "怎麼用", "如何", "whatis", "howdoes", "howdo"} {
		if strings.Contains(compact, marker) {
			return true
		}
	}
	return false
}

func codingPlanDialogueTooThin(text string) bool {
	compact := codingPlanDialogueCompact(text)
	for _, marker := range []string{
		"先规划", "先規劃", "规划模式", "規劃模式", "规划一下", "規劃一下",
		"先设计", "先設計", "planfirst", "designfirst",
	} {
		compact = strings.ReplaceAll(compact, marker, "")
	}
	return utf8.RuneCountInString(strings.TrimSpace(compact)) < 8
}

func codingPlanDialogueConfirms(text string) bool {
	switch codingPlanDialogueCompact(text) {
	case "确认", "確認", "确认计划", "確認計畫", "确认方案", "確認方案",
		"就按这个", "就按這個", "按这个做", "按這個做", "按这个方案", "按這個方案",
		"开始", "開始", "开始实施", "開始實施", "开工", "開工", "批准",
		"approve", "start", "lgtm", "goahead":
		return true
	default:
		return false
	}
}

func codingPlanDialogueDirect(text string) bool {
	compact := codingPlanDialogueCompact(text)
	if compact == "" || codingPlanDialogueHoldsForApprove(compact) {
		return false
	}
	// A start order can name the gate it is refusing. "直接开工，不要等
	// /plan approve" is still "start now", not a revision of the draft.
	// The length cap only applies when the order does not name that gate,
	// so a long implementation request cannot skip planning by mentioning
	// "直接做" in passing.
	if codingPlanDialogueNamesApproveWait(compact) {
		return codingPlanDialogueHasStartOrder(compact)
	}
	if utf8.RuneCountInString(compact) > 24 {
		return false
	}
	return codingPlanDialogueHasStartOrder(compact)
}

func codingPlanDialogueHasStartOrder(compact string) bool {
	for _, marker := range []string{
		"直接做", "直接执行", "直接執行", "直接开工", "直接開工",
		"不用规划", "不用規劃", "跳过规划", "跳過規劃",
		"justdoit", "skipplan", "skiptheplan", "donotwait", "dontwait",
	} {
		if strings.Contains(compact, marker) {
			return true
		}
	}
	return false
}

func codingPlanDialogueNamesApproveWait(compact string) bool {
	return strings.Contains(compact, "planapprove")
}

func codingPlanDialogueHoldsForApprove(compact string) bool {
	for _, marker := range []string{"等批准", "等确认", "等確認", "先确认", "先確認", "waitforapprove"} {
		if codingPlanDialogueAffirms(compact, marker) {
			return true
		}
	}
	return false
}

func codingPlanDialogueAffirms(compact, marker string) bool {
	from := 0
	for from <= len(compact) {
		rel := strings.Index(compact[from:], marker)
		if rel < 0 {
			return false
		}
		at := from + rel
		if !codingPlanDialogueNegated(compact[:at]) {
			return true
		}
		from = at + len(marker)
	}
	return false
}

func codingPlanDialogueNegated(prefix string) bool {
	for _, neg := range []string{"不要", "不用", "无需", "無需", "别", "別", "dont", "donot", "not"} {
		if strings.HasSuffix(prefix, neg) {
			return true
		}
	}
	return false
}

func codingPlanDialogueCancels(text string) bool {
	compact := codingPlanDialogueCompact(text)
	if compact == "" || utf8.RuneCountInString(compact) > 16 {
		return false
	}
	for _, marker := range []string{"取消规划", "取消規劃", "退出规划", "退出規劃", "取消方案", "cancelplan"} {
		if strings.Contains(compact, marker) {
			return true
		}
	}
	return false
}

func codingPlanDialogueCompact(text string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(text)) {
		if unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}
