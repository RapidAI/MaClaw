package main

import (
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

// desktopSilentToken is the word a watcher turn uses to say "nothing new
// to report". It is a machine word: the person must never read it.
//
// The commitment path filters it (corelib/agentservice/service_commitments.go)
// and the host's own long-job watcher filters it
// (MaClawSrv/desktop_longjob_follow.go). The main receipt path did not:
// a round whose reply was the token wrote "NO_UPDATE" into the person's
// chat (Bot 1, 2026-12-10: the person read 「NO_UPDATE」, and then
// 「这件还不能确认已经完成，请以实际结果为准。\nNO_UPDATE」).
const desktopSilentToken = "NO_UPDATE"

// desktopIsSilentTokenLine reports whether a line is only the machine silent
// token, tolerating light formatting a model sometimes wraps it in (backticks,
// bold markers, quotes, or trailing sentence punctuation).
func desktopIsSilentTokenLine(line string) bool {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return false
	}
	trimmed = strings.Trim(trimmed, "`*_\"'“”‘’()（）[]【】.。!！ ")
	return trimmed == desktopSilentToken
}

// desktopStripSilentToken removes the silent token from a delivery, line by
// line, the way the commitment path removes it: a sentence with real
// content beside the token keeps that content. The second result says the
// whole delivery was the token: there is nothing to say.
func desktopStripSilentToken(text string) (string, bool) {
	lines := strings.Split(text, "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		if desktopIsSilentTokenLine(line) {
			continue
		}
		kept = append(kept, line)
	}
	out := strings.TrimSpace(strings.Join(kept, "\n"))
	return out, out == ""
}

// desktopMonologueHostSentence is what a delivery says when the model's
// own reply was its working notes.
const desktopMonologueHostSentence = "这一轮没有能给你看的结果。"

// desktopInternalMonologueHost are the phrases that only exist inside the
// host: the instructions the host gives the model, and the host's own
// names for its machinery. A message to the person never contains them,
// so one of them is enough to know the reply is the model talking to
// itself.
var desktopInternalMonologueHost = []string{
	"round instruction", "timer round", "watcher turn",
	"don't report", "do not report", "system prompt",
}

// desktopInternalMonologueTool are the names of the host's fields and
// tools. A reply may name one of them and still be talking to the person
// ("我用 send_to_user 把文件发给你了"), so one of them is not enough.
var desktopInternalMonologueTool = []string{
	"send_to_user", "ask_user_question", "action=say", "action=deliver",
	"job_", "run_id", "session_key", "request_id", "tool_call", "tool result",
}

// desktopInternalMonologue reports whether a reply is the model's own
// working notes about the host's machinery.
//
// Bot 1, 2026-12-10: a message that quoted send_to_user, the timer round
// instruction, a job id and "don't report, wait for next round" was
// delivered to the person as if it were an answer. The notes are the
// model's own; the person must never read them.
func desktopInternalMonologue(text string) bool {
	// The marks are lower case: a reply that shouts a field name is still
	// the model's own notes.
	t := strings.ToLower(strings.TrimSpace(text))
	if t == "" {
		return false
	}
	// One host phrase is enough: the model quoting the host's instruction
	// is talking to itself, not to the person.
	for _, w := range desktopInternalMonologueHost {
		if strings.Contains(t, w) {
			return true
		}
	}
	// Two tool names are enough: the reply is about the machinery. One is
	// not: "我用 send_to_user 把文件发给你了" is a message to the person
	// that happens to name a tool, and reading it as a monologue would
	// replace a real result with the host's "there was nothing to show
	// you" — that is lying to the person.
	n := 0
	for _, w := range desktopInternalMonologueTool {
		if strings.Contains(t, w) {
			n++
		}
	}
	return n >= 2
}

// desktopApplyDeliveryGuards runs the host's own checks over a delivery
// before it reaches the person: the silent token is removed, the model's
// own notes are not delivered, and the host's account of the cause
// replaces the model's where the two disagree.
func desktopApplyDeliveryGuards(runID string, msg *agentservice.Message) {
	if msg == nil {
		return
	}
	msg.Content = desktopGuardDeliveryText(runID, msg.Content)
	if msg.Metadata != nil {
		if send := strings.TrimSpace(msg.Metadata["send_to_user"]); send != "" {
			msg.Metadata["send_to_user"] = desktopGuardDeliveryText(runID, send)
		}
	}
	desktopApplyCauseSentence(runID, msg)
}

// desktopApplyCauseSentence puts the host's own account of the cause in
// front of a delivery that did not finish.
//
// The host knows why the step stopped; the model's account of it was the
// model's own, and it used to be the only account there was. A receipt that
// says "中途出了问题" leaves the person with the model's guess instead
// (Bot 1, 2026-12-10: the person was told the desktop tool was
// restricted, while the host knew the person was using the desktop).
func desktopApplyCauseSentence(runID string, msg *agentservice.Message) {
	code, _ := desktopReasonCodeOf(runID)
	host := desktopReasonSentence(code)
	if host == "" || msg == nil {
		return
	}
	if !desktopDeliveryNotDone(msg) {
		return
	}
	content := strings.TrimSpace(msg.Content)
	send := ""
	if msg.Metadata != nil {
		send = strings.TrimSpace(msg.Metadata["send_to_user"])
	}
	// An empty delivery is the host's own decision (a round that says the
	// same as the previous one leaves nothing visible). The cause does not
	// resurrect it.
	if content == "" && send == "" {
		return
	}
	// The person reads send_to_user; Content is the run's record. The
	// host's account of the cause belongs in the field they read, so both
	// fields get it — each one only once, because the guards run twice on
	// some paths and a field that already carries the cause must not
	// carry it twice.
	if content != "" && !strings.Contains(content, host) {
		msg.Content = host + "\n" + msg.Content
	}
	if send != "" && !strings.Contains(send, host) {
		if msg.Metadata == nil {
			msg.Metadata = map[string]string{}
		}
		msg.Metadata["send_to_user"] = host + "\n" + send
	}
}

// desktopDeliveryNotDone reports whether a delivery says the task did not
// finish. The cause belongs in front of such a delivery and nowhere else.
func desktopDeliveryNotDone(msg *agentservice.Message) bool {
	if msg == nil {
		return false
	}
	outcome := ""
	if msg.Metadata != nil {
		outcome = strings.TrimSpace(msg.Metadata[agentservice.TaskOutcomeKey])
	}
	switch outcome {
	case agentservice.TaskOutcomeBlocked, agentservice.TaskOutcomePartial,
		agentservice.TaskOutcomeNotSubmitted, agentservice.TaskOutcomeUnconfirmed,
		agentservice.TaskOutcomeUnverified, agentservice.TaskOutcomeAwaitingUser:
		return true
	}
	return desktopOutcomeSaysNotDone.MatchString(msg.Content)
}

// desktopGuardDeliveryText is one delivery, guarded.
func desktopGuardDeliveryText(runID, text string) string {
	if strings.TrimSpace(text) == "" {
		return text
	}
	cleaned, silent := desktopStripSilentToken(text)
	if silent {
		return ""
	}
	text = cleaned
	if desktopInternalMonologue(text) {
		return desktopMonologueHostSentence
	}
	return desktopReasonRewriteDelivery(runID, text)
}
