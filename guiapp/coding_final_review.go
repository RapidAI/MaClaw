package guiapp

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/codingagent"
	"github.com/RapidAI/CodeClaw/corelib/llm"
)

const codingFinalReviewTimeoutSec = 120

const (
	codingFinalReviewMaxMaterialFiles     = 60
	codingFinalReviewMaxMaterialPathRunes = 300
)

const codingFinalReviewSystemPrompt = "You are a read-only reviewer of finished coding work. Review the task contract, the changed files, the diff summary and the worker summary. Do not claim files were changed. Return JSON only.\n\n" +
	"Schema: {\"verdict\":\"pass\",\"issues\":[]}\n" +
	"Or {\"verdict\":\"issues\",\"issues\":[{\"op\":\"update|insert|delete\",\"target\":\"file or step\",\"change\":\"what is wrong or missing\",\"evidence\":\"observed fact from the materials\"}]}\n\n" +
	"Judge against the task contract and the user's request. Do not invent requirements the request never stated. Do not ask for extra process the request did not require. \"pass\" means nothing important is missing; if you list any issue, verdict must be \"issues\"."

func codingFinalReviewMaterials(task *TaskItem, result *CodingSubAgentResult) string {
	var b strings.Builder
	if task != nil {
		b.WriteString("Task:\n")
		b.WriteString(truncateRunesV2(strings.TrimSpace(task.Title), 300))
		b.WriteString("\n")
		b.WriteString(truncateRunesV2(strings.TrimSpace(task.Description), 2500))
		b.WriteString("\n")
	}
	if result != nil {
		if files := codingFinalReviewChangedFiles(result); len(files) > 0 {
			b.WriteString("\nChanged files:\n")
			for i, f := range files {
				if i >= codingFinalReviewMaxMaterialFiles {
					b.WriteString("- (more files omitted)\n")
					break
				}
				b.WriteString("- ")
				b.WriteString(truncateRunesV2(f, codingFinalReviewMaxMaterialPathRunes))
				b.WriteString("\n")
			}
		}
		if s := strings.TrimSpace(result.Summary); s != "" {
			b.WriteString("\nWorker summary:\n")
			b.WriteString(truncateRunesV2(s, 3000))
			b.WriteString("\n")
		}
		if d := strings.TrimSpace(result.GitDiffSummary); d != "" {
			b.WriteString("\nDiff summary:\n")
			b.WriteString(truncateRunesV2(d, 6000))
			b.WriteString("\n")
		}
		if v := strings.TrimSpace(result.VerificationSummary); v != "" {
			b.WriteString("\nVerification:\n")
			b.WriteString(truncateRunesV2(v, 1200))
			b.WriteString("\n")
		}
	}
	return strings.TrimSpace(b.String())
}

type codingFinalReviewPayload struct {
	Verdict string                    `json:"verdict"`
	Issues  []codingagent.ReviewIssue `json:"issues"`
}

func parseCodingFinalReview(raw string) (codingagent.ReviewVerdict, []codingagent.ReviewIssue, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return codingagent.ReviewVerdictUnreviewed, nil, false
	}
	payload, ok := codingDecodeLastJSONObject(raw, func(p codingFinalReviewPayload) bool {
		return strings.TrimSpace(p.Verdict) != "" || len(p.Issues) > 0
	})
	if !ok {
		return codingagent.ReviewVerdictUnreviewed, nil, false
	}
	verdict := strings.ToLower(strings.TrimSpace(payload.Verdict))
	switch verdict {
	case string(codingagent.ReviewVerdictPass), "ok", "yes", "approved":
		if len(payload.Issues) > 0 {
			return codingagent.ReviewVerdictIssues, payload.Issues, true
		}
		return codingagent.ReviewVerdictPass, nil, true
	case string(codingagent.ReviewVerdictIssues), "fail", "failed", "no":
		return codingagent.ReviewVerdictIssues, payload.Issues, true
	default:
		return codingagent.ReviewVerdictUnreviewed, payload.Issues, false
	}
}

// codingFinalReviewJob is the immutable snapshot of one post-turn review.
// The model call and ledger write run on a background goroutine: the review
// is advisory and must never delay the task's completed event or delivery.
type codingFinalReviewJob struct {
	handler    *IMMessageHandler
	userID     string
	cfg        corelib.MaclawLLMConfig
	layer      string
	entry      codingagent.ReviewLedgerEntry
	materials  string
	timeoutSec int
}

// codingFinalReviewLaunch starts a prepared review job. It is a variable only
// so tests can observe the hand-off without a live provider.
var codingFinalReviewLaunch = func(job *codingFinalReviewJob) {
	go job.run()
}

func (j *codingFinalReviewJob) run() {
	if j == nil || j.handler == nil {
		return
	}
	defer func() {
		if rec := recover(); rec != nil {
			log.Printf("[coding-review] final_review panic recovered: %v", rec)
		}
	}()
	model := strings.TrimSpace(j.cfg.Model)
	if strings.TrimSpace(j.cfg.URL) != "" && model != "" {
		log.Printf("[coding-role] task=%s kind=final_review role=review layer=%s model=%s same_model=%t caller=%q result=ok",
			j.entry.TaskID, j.layer, model, j.entry.SameModel, "coding-final-review")
	} else {
		log.Printf("[coding-role] task=%s kind=final_review role=review layer=%s model= same_model=%t caller=%q result=unavailable",
			j.entry.TaskID, j.layer, j.entry.SameModel, "coding-final-review")
	}
	started := time.Now()
	entry := j.entry
	raw := ""
	var usage codingLLMUsageTotals
	stopReason := codingagent.ReviewStopReasonUnavailable
	if strings.TrimSpace(j.cfg.URL) != "" && model != "" && j.materials != "" {
		// The shared budget is reserved when the background job actually
		// starts, after the trigger fired; a skip is recorded as
		// budget_exhausted instead of silently vanishing.
		if reason := j.handler.reserveCodingReviewCall(j.userID, entry.TaskID, codingagent.ReviewTriggerFinalReview, len([]rune(j.materials))); reason != "" {
			entry.Verdict = codingagent.ReviewVerdictBudgetExhausted
			entry.BudgetExhausted = true
			entry.BudgetReason = reason
			entry.StopReason = codingagent.ReviewStopReasonBudgetExhaust
			j.handler.appendCodingReviewLedger(j.userID, entry)
			log.Printf("[coding-review] final_review skipped task=%s reason=budget_exhausted(%s)", entry.TaskID, reason)
			return
		}
		ctx := llm.WithRequestTrace(context.Background(), llm.RequestTrace{
			Caller:  "coding-final-review",
			OwnerID: j.userID,
			Role:    codingModelRoleReview,
			Layer:   j.layer,
		})
		// Hard wall-clock budget (codingFinalReviewTimeoutSec = 120s): the
		// per-attempt ctx deadline cancels the backend read at the limit, so a
		// timed-out review never keeps spending tokens in the background.
		raw, usage, stopReason = j.handler.callLightweightLLMWithAttemptsCtxUsageHard(ctx, j.cfg, codingFinalReviewSystemPrompt, j.materials, j.timeoutSec, 1)
	}
	finalEntry := usage.applyToLedger(applyCodingFinalReviewRaw(entry, raw, time.Since(started)))
	if finalEntry.Verdict == codingagent.ReviewVerdictUnreviewed {
		// Record why the call produced no verdict: timeout/cancelled/upstream
		// error/empty response from the call, or parse_failed when the model
		// answered with text that was not the review JSON.
		finalEntry.StopReason = codingReviewParseStopReason(raw, stopReason)
	}
	j.handler.appendCodingReviewLedger(j.userID, finalEntry)
}

func applyCodingFinalReviewRaw(entry codingagent.ReviewLedgerEntry, raw string, elapsed time.Duration) codingagent.ReviewLedgerEntry {
	verdict, issues, parsed := parseCodingFinalReview(raw)
	entry.DurationMS = elapsed.Milliseconds()
	entry.Issues = issues
	if parsed {
		entry.Verdict = verdict
	} else {
		entry.Verdict = codingagent.ReviewVerdictUnreviewed
	}
	return entry
}

// maybeRunCodingFinalReview snapshots the bounded review materials and hands
// the model call to a background goroutine. It is default-on when coding and
// review use distinct models, and advisory: failures record "unreviewed" and
// never change the task outcome or delay delivery.
func (h *IMMessageHandler) maybeRunCodingFinalReview(userID string, task *TaskItem, result *CodingSubAgentResult, limiter *codingFinalReviewTurnLimiter) bool {
	if h == nil || task == nil || result == nil {
		return false
	}
	if !codingFinalReviewEnabled(h) {
		return false
	}
	if result.Status != TaskExecPassed {
		return false
	}
	taskLabel := "-"
	if n := taskDisplayNumber(task); n > 0 {
		taskLabel = fmt.Sprintf("T%d", n)
	}
	userID = strings.TrimSpace(userID)
	if !h.codingRolesDistinct(userID) {
		log.Printf("[coding-review] final_review skipped task=%s reason=same_model", taskLabel)
		return false
	}
	triggers, maxPerTurn := codingFinalReviewPolicy(h)
	decision := codingFinalReviewDecisionFor(task, result, triggers)
	if decision.SkipReason != "" {
		log.Printf("[coding-review] final_review skipped task=%s reason=%s", taskLabel, decision.SkipReason)
		return false
	}
	if limiter != nil && !limiter.reserve(maxPerTurn) {
		log.Printf("[coding-review] final_review skipped task=%s reason=per_turn_cap(%d)", taskLabel, maxPerTurn)
		return false
	}
	log.Printf("[coding-review] final_review trigger=%s task=%s", decision.Trigger, taskLabel)
	materials := codingFinalReviewMaterials(task, result)
	files := codingFinalReviewChangedFiles(result)
	entry := codingagent.ReviewLedgerEntry{
		TaskID:          taskLabel,
		Trigger:         codingagent.ReviewTriggerFinalReview,
		ReviewerRole:    codingModelRoleReview,
		SameModel:       false,
		MaterialsDigest: codingagent.ReviewMaterialsDigest(taskLabel, task.Title, task.Description, result.Summary, result.GitDiffSummary, strings.Join(files, "\n")),
		Verdict:         codingagent.ReviewVerdictUnreviewed,
	}
	job := &codingFinalReviewJob{
		handler:    h,
		userID:     userID,
		cfg:        h.codingPlanLLMConfigForSession(userID),
		layer:      h.codingRoleLayer(userID, codingModelRoleReview),
		entry:      entry,
		materials:  materials,
		timeoutSec: codingFinalReviewTimeoutSec,
	}
	job.entry.ReviewerModel = strings.TrimSpace(job.cfg.Model)
	codingFinalReviewLaunch(job)
	return true
}

func (r *SubAgentTaskRunner) maybeRunCodingFinalReview(task *TaskItem, result *CodingSubAgentResult) {
	if r == nil || r.handler == nil || task == nil || result == nil {
		return
	}
	userID := ""
	if r.loopCtx != nil {
		userID = strings.TrimSpace(r.loopCtx.UserID)
		if userID == "" {
			userID = strings.TrimSpace(r.loopCtx.Runtime.PolicyOwnerID)
		}
	}
	r.handler.maybeRunCodingFinalReview(userID, task, result, &r.finalReviewLimiter)
}
