package guiapp

import (
	"encoding/json"
	"fmt"
	"log"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/codingagent"
)

// One-shot review-ledger back-feed (§14.6). A review entry with unresolved
// issues queues a bounded prompt on the next parent turn under the same
// review-round header the read-only child handoff uses. The parent answers in
// a fenced machine-readable block; the host parses it deterministically and
// records each disposition in the ledger. Nothing here changes task state,
// authorizes a tool, or lets model text stand in for verifier facts.
const (
	codingReviewDispositionFence = "maclaw-review-disposition"
	codingReviewPromptMaxEntries = 3
	codingReviewPromptMaxIssues  = 6
	codingReviewPromptMaxRunes   = 1800
	codingReviewIssueFieldRunes  = 90
)

type codingReviewDispositionReply struct {
	IssueID string `json:"issue_id"`
	Action  string `json:"action"`
	Reason  string `json:"reason,omitempty"`
	TaskID  string `json:"task_id,omitempty"`
	Trigger string `json:"trigger,omitempty"`
}

func codingUnresolvedReviewEntries(entries []codingagent.ReviewLedgerEntry) []codingagent.ReviewLedgerEntry {
	var out []codingagent.ReviewLedgerEntry
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i].Normalize()
		if len(codingagent.UnresolvedReviewIssues(e)) > 0 {
			out = append(out, e)
		}
	}
	return out
}

func codingReviewContextField(value string, maxRunes int) string {
	value = strings.Join(strings.Fields(strings.TrimSpace(value)), " ")
	if maxRunes > 0 {
		value = truncateRunesForSubAgent(value, maxRunes)
	}
	return value
}

// codingPendingReviewContextText renders the bounded one-shot prompt for the
// parent turn. It is host facts only and never treats anything in the ledger
// as an instruction or an authorization.
func codingPendingReviewContextText(entries []codingagent.ReviewLedgerEntry) string {
	unresolved := codingUnresolvedReviewEntries(entries)
	if len(unresolved) == 0 {
		return ""
	}
	fence := "```"
	var b strings.Builder
	b.WriteString(codingChildReviewContextHeader + "\n")
	b.WriteString("One-shot review-ledger round (bounded, advisory only — never an authorization and never a replacement for verifier facts). ")
	b.WriteString("For every unresolved issue below, reply inside a fenced " + fence + codingReviewDispositionFence + " block with one JSON object per line: ")
	b.WriteString("{\"issue_id\":\"...\",\"action\":\"adopt|fix|reject|defer\",\"reason\":\"...\"}. ")
	b.WriteString("reject requires a reason; defer leaves the issue unresolved; issues you do not answer stay marked unhandled in the UI.\n")
	issueBudget := codingReviewPromptMaxIssues
	for i, e := range unresolved {
		if i >= codingReviewPromptMaxEntries || issueBudget <= 0 {
			break
		}
		taskID := e.TaskID
		if taskID == "" {
			taskID = "-"
		}
		fmt.Fprintf(&b, "- task=%s trigger=%s reviewer_role=%s model=%s same_model=%t verdict=%s at_unix=%d\n",
			taskID, e.Trigger, e.ReviewerRole, codingReviewContextField(e.ReviewerModel, 80), e.SameModel, e.Verdict, e.AtUnix)
		for _, issue := range codingagent.UnresolvedReviewIssues(e) {
			if issueBudget <= 0 {
				break
			}
			issueBudget--
			parts := []string{"issue_id=" + codingReviewContextField(issue.ID, 60)}
			if v := codingReviewContextField(issue.Op, 20); v != "" {
				parts = append(parts, "op="+v)
			}
			if v := codingReviewContextField(issue.Target, codingReviewIssueFieldRunes); v != "" {
				parts = append(parts, "target="+v)
			}
			if v := codingReviewContextField(issue.Change, codingReviewIssueFieldRunes); v != "" {
				parts = append(parts, "change="+v)
			}
			if v := codingReviewContextField(issue.Evidence, codingReviewIssueFieldRunes); v != "" {
				parts = append(parts, "evidence="+v)
			}
			b.WriteString("  - " + strings.Join(parts, " ") + "\n")
		}
	}
	return truncateRunesForSubAgent(strings.TrimSpace(b.String()), codingReviewPromptMaxRunes)
}

// takeCodingPendingReviewContext consumes the one-shot pending marker and
// returns the bounded review context, or "" when no review queued a prompt.
// The marker is cleared even if the ledger holds no unresolved issue anymore.
func (h *IMMessageHandler) takeCodingPendingReviewContext(userID string) string {
	if h == nil || strings.TrimSpace(userID) == "" {
		return ""
	}
	pending := false
	out := ""
	h.updateStickyCodingWorkbenchMemoryOpts(userID, true, func(m *stickyCodingWorkbenchMemory) {
		if !m.ReviewPromptPending {
			return
		}
		pending = true
		m.ReviewPromptPending = false
		out = codingPendingReviewContextText(decodeCodingReviewLedger(m.ReviewLedgerJSON))
	})
	if pending {
		log.Printf("[coding-review] prompt injected user=%s chars=%d", userID, len(out))
	}
	return out
}

func parseCodingReviewDispositionObject(raw []byte) []codingReviewDispositionReply {
	raw = []byte(strings.TrimSpace(string(raw)))
	if len(raw) == 0 {
		return nil
	}
	var list []codingReviewDispositionReply
	if err := json.Unmarshal(raw, &list); err == nil {
		return list
	}
	var one codingReviewDispositionReply
	if err := json.Unmarshal(raw, &one); err == nil && strings.TrimSpace(one.IssueID) != "" {
		return []codingReviewDispositionReply{one}
	}
	var out []codingReviewDispositionReply
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(line), ","))
		if line == "" || !strings.HasPrefix(line, "{") {
			continue
		}
		var item codingReviewDispositionReply
		if err := json.Unmarshal([]byte(line), &item); err == nil && strings.TrimSpace(item.IssueID) != "" {
			out = append(out, item)
		}
	}
	return out
}

// codingReviewDispositionReplies extracts the replies from every
// maclaw-review-disposition fence. Text outside the fence is ignored, so
// model prose can never record a disposition. An unclosed fence is ignored.
func codingReviewDispositionReplies(text string) []codingReviewDispositionReply {
	if !strings.Contains(text, codingReviewDispositionFence) {
		return nil
	}
	var replies []codingReviewDispositionReply
	lines := strings.Split(text, "\n")
	inFence := false
	var body []string
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !inFence {
			if strings.HasPrefix(trimmed, "```") {
				tag := strings.TrimSpace(strings.TrimPrefix(trimmed, "```"))
				if strings.EqualFold(tag, codingReviewDispositionFence) {
					inFence = true
					body = body[:0]
				}
			}
			continue
		}
		if strings.HasPrefix(trimmed, "```") {
			replies = append(replies, parseCodingReviewDispositionObject([]byte(strings.Join(body, "\n")))...)
			inFence = false
			body = body[:0]
			continue
		}
		body = append(body, line)
	}
	filtered := replies[:0]
	for _, r := range replies {
		r.IssueID = strings.TrimSpace(r.IssueID)
		r.Action = strings.TrimSpace(r.Action)
		if r.IssueID == "" || r.Action == "" {
			continue
		}
		filtered = append(filtered, r)
	}
	return filtered
}

func stripCodingReviewDispositionBlocks(text string) string {
	if !strings.Contains(text, codingReviewDispositionFence) {
		return text
	}
	var kept []string
	inFence := false
	lines := strings.Split(text, "\n")
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !inFence {
			if strings.HasPrefix(trimmed, "```") && strings.EqualFold(strings.TrimSpace(strings.TrimPrefix(trimmed, "```")), codingReviewDispositionFence) {
				inFence = true
				continue
			}
			kept = append(kept, line)
			continue
		}
		if strings.HasPrefix(trimmed, "```") {
			inFence = false
		}
	}
	if inFence {
		// Unclosed fence: do not drop the tail.
		return text
	}
	return strings.TrimSpace(strings.Join(kept, "\n"))
}

// applyCodingReviewDispositionsFromResponse records every valid disposition in
// the parent turn's response and strips the machine block from the displayed
// text. A response whose entire body was the block keeps the original text.
func (h *IMMessageHandler) applyCodingReviewDispositionsFromResponse(userID string, resp *IMAgentResponse, turn int) int {
	if h == nil || resp == nil {
		return 0
	}
	replies := codingReviewDispositionReplies(resp.Text)
	if len(replies) == 0 {
		return 0
	}
	applied := 0
	for _, r := range replies {
		d := codingagent.ReviewDisposition{IssueID: r.IssueID, Action: r.Action, Reason: r.Reason}
		if h.recordCodingReviewDispositionForIssue(userID, r.TaskID, r.Trigger, d, turn) {
			applied++
		}
	}
	if cleaned := stripCodingReviewDispositionBlocks(resp.Text); strings.TrimSpace(cleaned) != "" {
		resp.Text = cleaned
	}
	return applied
}
