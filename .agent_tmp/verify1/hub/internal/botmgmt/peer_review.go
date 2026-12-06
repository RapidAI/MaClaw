package botmgmt

import (
	"os"
	"regexp"
	"strings"
)

// Peer review (S4). A delegate whose task publishes or pays gets a
// reviewer automatically: another teammate when there is one, else the
// main bot. When the worker reports completed, the reviewer is asked to
// check it (accept_result / return_result) and the assignment reads
// awaiting_review until then. The main bot may also name a reviewer on any
// delegate. MACLAW_PEER_REVIEW=off turns the automatic part off.

// peerReviewTask is generic intent wording, not any site's logic.
var peerReviewTask = regexp.MustCompile(`(?i)(发布|发表|发帖|发文|上架|\bpublish(ed|es|ing)?\b|\bpost\s+(it|to|on)\b|付款|支付|下单|购买|结账|\bpayments?\b|\bpay\b|\bcheckout\b|\bpurchase(d|s|ing)?\b|\btransfer\s+money\b|转账)`)

// peerReviewTaskMatches reports whether the wording asks for a publish or
// payment action. A bare keyword is not enough when it sits in a negated or
// explanatory context ("本包名此前未发布过", "do not publish"): that is a
// fact or a guardrail, not the act the team must review.
func peerReviewTaskMatches(task string) bool {
	matches := peerReviewTask.FindAllStringIndex(task, -1)
	for _, loc := range matches {
		if !peerReviewNegatedContext(task[:loc[0]]) {
			return true
		}
	}
	return false
}

func peerReviewNegatedContext(prefix string) bool {
	p := strings.TrimSpace(prefix)
	if p == "" {
		return false
	}
	for _, neg := range []string{"未", "未曾", "不曾", "没有", "没", "无", "无需", "无须", "不需要", "不用", "不必", "不应该", "不应", "不", "不会", "不能", "不可", "不准", "禁止", "不要", "不得", "别", "勿", "请勿", "绝不", "并非", "不是"} {
		if strings.HasSuffix(p, neg) {
			return true
		}
	}
	lower := strings.ToLower(strings.TrimRight(p, " \t\r\n,.，。;；:：-—"))
	for _, neg := range []string{"do not", "don't", "never", "must not", "without", "no", "do not need to", "no need to", "not required to", "without needing to"} {
		if strings.HasSuffix(lower, neg) {
			return true
		}
	}
	return false
}

func peerReviewAuto() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("MACLAW_PEER_REVIEW"))) {
	case "off", "0", "false", "no":
		return false
	}
	return assignmentsEnabled()
}

// assignmentReviewer picks the reviewer of a new delegate: the one the main
// bot named, else (for publish/payment tasks) another teammate, else the
// main bot itself. "" is no review.
var assignmentReviewer = func(rec record, userID, from, target, task, named string) string {
	if !assignmentsEnabled() {
		return ""
	}
	if named = resolveParticipant(rec, userID, strings.TrimSpace(named)); named != "" && named != target && botOwned(rec.Bots, userID, named) {
		return named
	}
	if !peerReviewAuto() || !peerReviewTaskMatches(task) {
		return ""
	}
	// A peer teammate reviews before the main bot does. The main bot is the
	// fallback for a two-bot team, not the first candidate merely because it
	// is usually the oldest bot in the owner's list.
	primary := primaryBotID(rec, userID)
	fallback := ""
	for _, b := range botsOwnedBy(rec.Bots, userID) {
		if b.ID == target || b.ID == from {
			continue
		}
		if b.ID == primary {
			fallback = b.ID
			continue
		}
		return b.ID
	}
	if fallback != "" {
		return fallback
	}
	return from
}

// owningDelegate walks a note's causation back to its delegate.
func owningDelegate(notes []BotCrossNote, n BotCrossNote) *BotCrossNote {
	id := firstNonEmptyString(n.AnswerTo, n.ReplyTo, n.ParentID)
	for hop := 0; id != "" && hop <= assignmentHopLimit; hop++ {
		p := findCrossNote(notes, id)
		if p == nil {
			return nil
		}
		if p.Kind == "delegate" {
			return p
		}
		id = firstNonEmptyString(p.AnswerTo, p.ReplyTo, p.ParentID)
	}
	return nil
}

// requestPeerReviewLocked asks a delegate's peer reviewer to check a
// completed result. The main bot reviews from its own mailbox already.
func (s *Service) requestPeerReviewLocked(rec *record, userID string, result BotCrossNote) {
	if !assignmentsEnabled() || !(result.State == "completed" || result.State == "" && result.Topic == "done") {
		return
	}
	d := owningDelegate(rec.CrossNotes, result)
	if d == nil || d.Reviewer == "" || d.Reviewer == d.From || d.Reviewer == result.From {
		return
	}
	task := firstNonEmptyString(d.Order, d.Text)
	if r := []rune(task); len(r) > 300 {
		task = string(r[:300])
	}
	_, _, _ = s.reportLockedPreservingTarget(rec, userID, result.From, BotCrossNote{
		Target: d.Reviewer, Topic: "question",
		Text:      "请审核 / please review assignment=" + d.ID + "\n任务 / task: " + task + "\n结果 / result: " + result.Text + "\n核对产物后用 action=accept_result 或 action=return_result (assignment_id=" + d.ID + ", note=原因)。",
		Artifacts: result.Artifacts, Files: result.Files, ReplyTo: result.ID, Key: "review-" + result.ID,
	})
}
