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

// desktopStripSilentToken removes the silent token from a delivery, line by
// line, the way the commitment path removes it: a sentence with real
// content beside the token keeps that content. The second result says the
// whole delivery was the token: there is nothing to say.
func desktopStripSilentToken(text string) (string, bool) {
	lines := strings.Split(text, "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		if strings.TrimSpace(line) == desktopSilentToken {
			continue
		}
		kept = append(kept, line)
	}
	out := strings.TrimSpace(strings.Join(kept, "\n"))
	return out, out == ""
}

// desktopMonologueHostSentence is what a delivery says when the model's
// own reply was its working notes.
const desktopMonologueHostSentence = "这一轮我没有拿到可以汇报的结果。"

// desktopInternalMonologueStrong are the words that only mean something
// inside the host: a field of the message, a tool name, the host's own
// instruction to the model. A reply that names them is the model talking
// to itself, not to the person.
var desktopInternalMonologueStrong = []string{
	"send_to_user", "ask_user_question", "action=say", "action=deliver",
	"round instruction", "timer round", "watcher turn",
	"don't report", "do not report", "system prompt",
}

// desktopInternalMonologueWeak are the words that mean something inside the
// host only in company: one of them is a run's plumbing, two of them are
// a note to the model itself.
var desktopInternalMonologueWeak = []string{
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
	t := strings.TrimSpace(text)
	if t == "" {
		return false
	}
	if desktopContainsAny(t, desktopInternalMonologueStrong) {
		return true
	}
	n := 0
	for _, w := range desktopInternalMonologueWeak {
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
	// An empty delivery is the host's own decision (a round that says the
	// same as the previous one leaves nothing visible). The cause does not
	// resurrect it.
	if strings.TrimSpace(msg.Content) == "" {
		return
	}
	if strings.Contains(msg.Content, host) {
		return
	}
	if !desktopDeliveryNotDone(msg) {
		return
	}
	msg.Content = host + "\n" + msg.Content
	if msg.Metadata == nil {
		msg.Metadata = map[string]string{}
	}
	if send := strings.TrimSpace(msg.Metadata["send_to_user"]); send != "" && !strings.Contains(send, host) {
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
