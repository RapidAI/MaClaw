package guiapp

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/codingagent"
	"github.com/RapidAI/CodeClaw/corelib/llm"
)

const codingFinalReviewTimeoutSec = 120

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
		if len(result.FilesModified)+len(result.FilesCreated) > 0 {
			b.WriteString("\nChanged files:\n")
			seen := map[string]bool{}
			count := 0
			for _, f := range append(append([]string(nil), result.FilesModified...), result.FilesCreated...) {
				f = strings.TrimSpace(f)
				if f == "" || seen[f] {
					continue
				}
				seen[f] = true
				if count >= 60 {
					b.WriteString("- (more files omitted)\n")
					break
				}
				b.WriteString("- ")
				b.WriteString(f)
				b.WriteString("\n")
				count++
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
	i := strings.Index(raw, "{")
	j := strings.LastIndex(raw, "}")
	if i < 0 || j <= i {
		return codingagent.ReviewVerdictUnreviewed, nil, false
	}
	var payload codingFinalReviewPayload
	if err := json.Unmarshal([]byte(raw[i:j+1]), &payload); err != nil {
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
	raw := ""
	var usage codingLLMUsageTotals
	if strings.TrimSpace(j.cfg.URL) != "" && model != "" && j.materials != "" {
		ctx := llm.WithRequestTrace(context.Background(), llm.RequestTrace{
			Caller:  "coding-final-review",
			OwnerID: j.userID,
			Role:    codingModelRoleReview,
			Layer:   j.layer,
		})
		raw, usage = j.handler.callLightweightLLMOnceWithContextUsage(ctx, j.cfg, codingFinalReviewSystemPrompt, j.materials, j.timeoutSec)
	}
	finalEntry := usage.applyToLedger(applyCodingFinalReviewRaw(j.entry, raw, time.Since(started)))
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
// the model call to a background goroutine. It is a gray feature (default
// off) and advisory: failures record "unreviewed" and never change the task
// outcome or delay delivery.
func (r *SubAgentTaskRunner) maybeRunCodingFinalReview(task *TaskItem, result *CodingSubAgentResult) {
	if r == nil || r.handler == nil || task == nil || result == nil {
		return
	}
	if !codingFinalReviewEnabled(r.handler) {
		return
	}
	if result.Status != TaskExecPassed {
		return
	}
	if len(result.FilesModified) == 0 && len(result.FilesCreated) == 0 {
		return
	}
	userID := ""
	if r.loopCtx != nil {
		userID = strings.TrimSpace(r.loopCtx.UserID)
		if userID == "" {
			userID = strings.TrimSpace(r.loopCtx.Runtime.PolicyOwnerID)
		}
	}
	taskLabel := "-"
	if n := taskDisplayNumber(task); n > 0 {
		taskLabel = fmt.Sprintf("T%d", n)
	}
	materials := codingFinalReviewMaterials(task, result)
	files := append(append([]string(nil), result.FilesModified...), result.FilesCreated...)
	entry := codingagent.ReviewLedgerEntry{
		TaskID:          taskLabel,
		Trigger:         codingagent.ReviewTriggerFinalReview,
		ReviewerRole:    codingModelRoleReview,
		SameModel:       !r.handler.codingRolesDistinct(userID),
		MaterialsDigest: codingagent.ReviewMaterialsDigest(taskLabel, task.Title, task.Description, result.Summary, result.GitDiffSummary, strings.Join(files, "\n")),
		Verdict:         codingagent.ReviewVerdictUnreviewed,
	}
	job := &codingFinalReviewJob{
		handler:    r.handler,
		userID:     userID,
		cfg:        r.handler.codingPlanLLMConfigForSession(userID),
		layer:      r.handler.codingRoleLayer(userID, codingModelRoleReview),
		entry:      entry,
		materials:  materials,
		timeoutSec: codingFinalReviewTimeoutSec,
	}
	job.entry.ReviewerModel = strings.TrimSpace(job.cfg.Model)
	codingFinalReviewLaunch(job)
}
