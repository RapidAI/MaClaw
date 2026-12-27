package guiapp

import (
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/RapidAI/CodeClaw/corelib"
	v2 "github.com/RapidAI/CodeClaw/corelib/workflow/v2"
)

// codingFinalReviewSmallChangeMaxLines is the single-file change size at or
// below which a review is skipped. It only applies when the diff stat carries
// measured line counts; an observed touch with unknown counts is not small.
const codingFinalReviewSmallChangeMaxLines = 20

// codingFinalReviewLargeSingleFileMinLines is the measured single-file diff
// size (insertions + deletions) at or above which a non-doc code change
// triggers a final review even without bugfix keywords or multi-file spread.
const codingFinalReviewLargeSingleFileMinLines = 80

// codingFinalReviewDecision is the deterministic outcome of the trigger and
// skip rules: either a trigger id or a skip reason.
type codingFinalReviewDecision struct {
	Trigger    string
	SkipReason string
}

var codingFinalReviewDocsExts = map[string]bool{
	".md":       true,
	".markdown": true,
	".mdx":      true,
	".txt":      true,
	".rst":      true,
	".adoc":     true,
	".org":      true,
}

var codingFinalReviewBugfixRe = regexp.MustCompile("(?i)\\b(fix(es|ed|ing)?|bug(s|fix(es)?)?|hotfix|crash(es|ed)?|defect(s)?)\\b")

var codingFinalReviewBugfixWords = []string{"修复", "修正", "修好", "缺陷", "报错", "崩溃", "故障", "异常"}

// codingFinalReviewOptOutPhrases are the explicit "do not review" phrasings
// looked for in the task title and description. They are matched against the
// task text only; the raw user message is not inspected here.
var codingFinalReviewOptOutPhrases = []string{
	"不用复核", "不必复核", "无需复核", "不要复核", "跳过复核",
	"不用审查", "不必审查", "无需审查", "不要审查", "跳过审查",
	"skip review", "skip the review", "skip final review", "skip a review",
	"no review needed", "no final review", "no need to review",
	"don't review", "do not review", "without review",
}

var codingFinalReviewListItemRe = regexp.MustCompile("^(?:[-*•]|\\d{1,2}[.、)）]|[（(]\\d{1,2}[)）]|[①-⑳])\\s*\\S")

// codingFinalReviewChangedFiles returns the de-duplicated changed file list:
// files the write tools reported plus measured diff-stat paths (the same union
// the advisor diff scope uses). DiffStat is normally already scoped to the
// turn's files, but another result pipeline may carry a stat path only there or
// in a different path form, so the union dedupes by path equivalence.
func codingFinalReviewChangedFiles(result *CodingSubAgentResult) []string {
	if result == nil {
		return nil
	}
	seen := map[string]bool{}
	var files []string
	add := func(f string) {
		f = strings.TrimSpace(f)
		if f == "" || seen[f] {
			return
		}
		for _, existing := range files {
			if subAgentDiffEvidencePathsMatch(existing, f) {
				return
			}
		}
		seen[f] = true
		files = append(files, f)
	}
	for _, f := range result.FilesModified {
		add(f)
	}
	for _, f := range result.FilesCreated {
		add(f)
	}
	if result.DiffStat != nil {
		for _, stat := range result.DiffStat.FileStats {
			add(stat.Path)
		}
	}
	return files
}

// codingFinalReviewChangedLines sums the measured insertions and deletions.
// It reports false when any changed file has unknown counts, so an observed
// touch is never mistaken for a small measured change.
func codingFinalReviewChangedLines(result *CodingSubAgentResult) (int, bool) {
	if result == nil || result.DiffStat == nil || len(result.DiffStat.FileStats) == 0 {
		return 0, false
	}
	total := 0
	for _, stat := range result.DiffStat.FileStats {
		if !stat.HasCounts {
			return 0, false
		}
		total += stat.Insertions + stat.Deletions
	}
	return total, true
}

func codingFinalReviewDocsOnly(files []string) bool {
	if len(files) == 0 {
		return false
	}
	for _, f := range files {
		ext := strings.ToLower(filepath.Ext(strings.TrimSpace(f)))
		if ext == "" || !codingFinalReviewDocsExts[ext] {
			return false
		}
	}
	return true
}

func codingFinalReviewTaskText(task *TaskItem) string {
	if task == nil {
		return ""
	}
	return strings.TrimSpace(task.Title) + "\n" + strings.TrimSpace(task.Description)
}

// codingFinalReviewTaskIsReadOnly reports tasks that never modify the
// workspace by contract: inquiry requests and explore/review/verify steps.
func codingFinalReviewTaskIsReadOnly(task *TaskItem) bool {
	if task == nil {
		return false
	}
	if task.RequestKind == codingRequestInquiry {
		return true
	}
	if codingTaskIsReadOnlyKind(task) {
		return true
	}
	return v2.NormalizeTaskKind(task.Kind) == v2.TaskKindVerify
}

func codingFinalReviewUserOptedOut(task *TaskItem) bool {
	text := strings.ToLower(codingFinalReviewTaskText(task))
	if strings.TrimSpace(text) == "" {
		return false
	}
	for _, phrase := range codingFinalReviewOptOutPhrases {
		if strings.Contains(text, phrase) {
			return true
		}
	}
	return false
}

func codingFinalReviewLooksLikeBugfix(task *TaskItem) bool {
	text := codingFinalReviewTaskText(task)
	if strings.TrimSpace(text) == "" {
		return false
	}
	for _, word := range codingFinalReviewBugfixWords {
		if strings.Contains(text, word) {
			return true
		}
	}
	return codingFinalReviewBugfixRe.MatchString(text)
}

// codingFinalReviewRequirementItemCount counts list items in the task
// description plus non-empty acceptance criteria.
func codingFinalReviewRequirementItemCount(task *TaskItem) int {
	if task == nil {
		return 0
	}
	count := 0
	for _, line := range strings.Split(task.Description, "\n") {
		if codingFinalReviewListItemRe.MatchString(strings.TrimSpace(line)) {
			count++
		}
	}
	for _, item := range task.AcceptanceCriteria {
		if strings.TrimSpace(item) != "" {
			count++
		}
	}
	return count
}

// codingFinalReviewDecisionFor applies the skip rules first and then the
// configured triggers in order. It is deterministic and reads only the task
// contract and the recorded result.
func codingFinalReviewDecisionFor(task *TaskItem, result *CodingSubAgentResult, triggers []string) codingFinalReviewDecision {
	files := codingFinalReviewChangedFiles(result)
	if len(files) == 0 {
		return codingFinalReviewDecision{SkipReason: "no_diff"}
	}
	if codingFinalReviewTaskIsReadOnly(task) {
		return codingFinalReviewDecision{SkipReason: "read_only"}
	}
	if codingFinalReviewUserOptedOut(task) {
		return codingFinalReviewDecision{SkipReason: "user_opt_out"}
	}
	if codingFinalReviewDocsOnly(files) {
		return codingFinalReviewDecision{SkipReason: "docs_only"}
	}
	if len(files) == 1 {
		if lines, known := codingFinalReviewChangedLines(result); known && lines <= codingFinalReviewSmallChangeMaxLines {
			return codingFinalReviewDecision{SkipReason: "single_file_small"}
		}
	}
	multiFileEnabled := false
	for _, trigger := range triggers {
		switch strings.ToLower(strings.TrimSpace(trigger)) {
		case corelib.CodingFinalReviewTriggerMultiFile:
			multiFileEnabled = true
			if len(files) >= 2 {
				return codingFinalReviewDecision{Trigger: corelib.CodingFinalReviewTriggerMultiFile}
			}
		case corelib.CodingFinalReviewTriggerBugfix:
			if codingFinalReviewLooksLikeBugfix(task) {
				return codingFinalReviewDecision{Trigger: corelib.CodingFinalReviewTriggerBugfix}
			}
		case corelib.CodingFinalReviewTriggerRequirementMulti:
			if codingFinalReviewRequirementItemCount(task) >= 2 {
				return codingFinalReviewDecision{Trigger: corelib.CodingFinalReviewTriggerRequirementMulti}
			}
		}
	}
	if multiFileEnabled && len(files) == 1 {
		if lines, known := codingFinalReviewChangedLines(result); known && lines >= codingFinalReviewLargeSingleFileMinLines {
			return codingFinalReviewDecision{Trigger: "large_single_file"}
		}
	}
	return codingFinalReviewDecision{SkipReason: "no_trigger"}
}

// codingFinalReviewPolicy reads the trigger list and per-turn cap from the
// published config snapshot. A cold app falls back to the defaults.
func codingFinalReviewPolicy(h *IMMessageHandler) ([]string, int) {
	triggers := corelib.CodingFinalReviewValidTriggers()
	maxPerTurn := corelib.CodingFinalReviewMaxPerTurnDefault
	if h == nil || h.app == nil {
		return triggers, maxPerTurn
	}
	cfg := h.app.PeekConfig()
	if cfg == nil {
		return triggers, maxPerTurn
	}
	return cfg.CodingFinalReviewTriggerList(), cfg.CodingFinalReviewMaxPerTurnValue()
}

// codingFinalReviewTurnLimiter enforces the per-turn cap on host-triggered
// final reviews across both SubAgentTaskRunner and pure-coding workbench turns.
type codingFinalReviewTurnLimiter struct {
	mu       sync.Mutex
	launched int
}

func (l *codingFinalReviewTurnLimiter) reserve(maxPerTurn int) bool {
	if l == nil {
		return true
	}
	if maxPerTurn <= 0 {
		maxPerTurn = corelib.CodingFinalReviewMaxPerTurnDefault
	}
	if maxPerTurn > corelib.CodingFinalReviewMaxPerTurnLimit {
		maxPerTurn = corelib.CodingFinalReviewMaxPerTurnLimit
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.launched >= maxPerTurn {
		return false
	}
	l.launched++
	return true
}

func (l *codingFinalReviewTurnLimiter) count() int {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.launched
}

// reserveFinalReviewSlot claims one of this turn's final-review slots. The
// runner is created per turn, so the counter resets with each turn.
func (r *SubAgentTaskRunner) reserveFinalReviewSlot(maxPerTurn int) bool {
	if r == nil {
		return false
	}
	return r.finalReviewLimiter.reserve(maxPerTurn)
}
