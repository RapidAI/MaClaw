package botmgmt

import (
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

// MaClawSrv reports what a finished run's task really reached as
// task_outcome on the run's metadata and on its assistant message
// (corelib/agentservice TaskOutcome*). The run status stays "succeeded" for
// a run whose execution ended normally, so a "succeeded" run is only a
// finished run: every place here that tells the person or another bot that
// the work is done reads the outcome first. A finished run with no outcome,
// or an outcome this Hub does not know, is unverified. It is not done.
const desktopTaskOutcomeKey = "task_outcome"

const desktopUnverifiedSentence = "这件还不能确认已经完成，请以实际结果为准。"

// desktopTaskOutcome returns a known outcome or "" (an unknown value is
// treated as absent, never as done).
func desktopTaskOutcome(v string) string {
	switch v = strings.TrimSpace(v); v {
	case "done", "partial", "blocked", "not_submitted", "unconfirmed", "unverified", "awaiting_user", "running":
		return v
	}
	return ""
}

// desktopAsking is a turn that stopped to ask the person something.
func desktopAsking(meta map[string]string) bool {
	if meta == nil {
		return false
	}
	return strings.TrimSpace(meta["ask_user_question"]) != "" ||
		strings.TrimSpace(meta["ask_user_secret_name"]) != "" ||
		strings.TrimSpace(meta["send_to_user_kind"]) == "ask" ||
		strings.TrimSpace(meta["response_source"]) == "ask_user" ||
		desktopTaskChoiceLine(meta["ask_user_options_json"]) != "" ||
		strings.TrimSpace(meta["interaction_json"]) != ""
}

// desktopSettleOutcome is the outcome a finished run presents. Missing and
// unknown values are unverified, except a turn that is waiting on a question.
func desktopSettleOutcome(meta map[string]string) string {
	raw := ""
	if meta != nil {
		raw = meta[desktopTaskOutcomeKey]
	}
	if o := desktopTaskOutcome(raw); o != "" {
		return o
	}
	if desktopAsking(meta) {
		return ""
	}
	return "unverified"
}

// desktopOutcomeNotDone: the run finished but its task did not.
func desktopOutcomeNotDone(outcome string) bool {
	o := desktopTaskOutcome(outcome)
	return o != "" && o != "done"
}

// desktopRunOutcomeMeta is the message metadata with the run's outcome
// filled in when the message lacks it (a reply rebuilt after a restart).
func desktopRunOutcomeMeta(msgMeta, runMeta map[string]string) map[string]string {
	if desktopTaskOutcome(msgMeta[desktopTaskOutcomeKey]) != "" {
		return msgMeta
	}
	o := desktopTaskOutcome(runMeta[desktopTaskOutcomeKey])
	if o == "" {
		return msgMeta
	}
	out := make(map[string]string, len(msgMeta)+1)
	for k, v := range msgMeta {
		out[k] = v
	}
	out[desktopTaskOutcomeKey] = o
	return out
}

// desktopAskUserTakeoverKey is the metadata key MaClawSrv writes when this
// turn needs a human to take over the desktop. The value is "1" or "true".
// It is the structured bit: the client trusts it instead of guessing from the
// reply text.
const desktopAskUserTakeoverKey = "ask_user_takeover"

// desktopAskUserTakeover reads the takeover bit out of run or message
// metadata. Anything else (an empty value, a word the client does not know)
// is not a takeover.
func desktopAskUserTakeover(meta map[string]string) bool {
	if meta == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(meta[desktopAskUserTakeoverKey])) {
	case "1", "true", "yes":
		return true
	}
	return false
}

// desktopSettleMeta is the metadata a settle reads: the message's own
// metadata with the run's facts filled in where the message lacks them.
// The takeover bit comes from either side, so a reply that already knows a
// human has to take over keeps that knowledge even when the message that
// reports it was rebuilt after a restart.
func desktopSettleMeta(msgMeta, runMeta map[string]string) map[string]string {
	out := desktopRunOutcomeMeta(msgMeta, runMeta)
	if desktopAskUserTakeover(out) || !desktopAskUserTakeover(runMeta) {
		return out
	}
	merged := make(map[string]string, len(out)+1)
	for k, v := range out {
		merged[k] = v
	}
	merged[desktopAskUserTakeoverKey] = "1"
	return merged
}

// desktopMachineOriginMeta reports whether this round's input was
// written by the engine and not by the person. A machine round replies in
// the model's own words, and it never carries the command that produced it.
func desktopMachineOriginMeta(meta map[string]string) bool {
	if meta == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(meta["control_input"])) {
	case "1", "true", "yes":
		return true
	}
	return desktopServerRunMachineOrigin(meta["bot_origin"])
}

// desktopOutcomeStatusLine is the status word for a finished run whose
// task is not done ("" for done or unknown).
func desktopOutcomeStatusLine(outcome string, hant, en bool) string {
	type words struct{ zh, hant, en string }
	w, ok := map[string]words{
		"partial":       {"只做完了一部分，还没有完成。", "只做完了一部分，還沒有完成。", "Only part of it is done; it is not finished."},
		"blocked":       {"没有做成，已经停下。", "沒有做成，已經停下。", "It could not be done; the bot stopped."},
		"not_submitted": {"还没有提交，内容没有发出去。", "還沒有提交，內容沒有發出去。", "It was not submitted; nothing went out."},
		"unconfirmed":   {"提交了，但没能确认结果，请以页面上的实际状态为准。", "提交了，但沒能確認結果，請以頁面上的實際狀態為準。", "It was submitted, but the result could not be confirmed; check the page."},
		"unverified":    {desktopUnverifiedSentence, "這件還不能確認已經完成，請以實際結果為準。", "This is not confirmed finished; check the actual result."},
		"awaiting_user": {"还没做完，在等你回复。", "還沒做完，在等你回覆。", "Not finished; it is waiting for your answer."},
		"running":       {"后台任务还在跑，我会定时查看进度并告诉你。", "後台任務還在跑，我會定時查看進度並告訴你。", "A background job is still running; I will check in and tell you."},
	}[desktopTaskOutcome(outcome)]
	if !ok {
		return ""
	}
	switch {
	case en:
		return w.en
	case hant:
		return w.hant
	}
	return w.zh
}

// desktopSrvOutcomeLeads are the not-done lines MaClawSrv prepends in
// desktopOutcomeNotice. Hub's status line uses different wording for the
// same outcomes; both must be recognised so neither side stacks a second
// lead in front of one that is already there.
var desktopSrvOutcomeLeads = []string{
	"这件还没完全做成，只完成了一部分。",
	"这件没做成，我已经停下，没有再重复尝试。",
	"这件还没提交，内容没有发出去。",
	"提交后没能确认结果，我没有重复提交，请以页面上的实际状态为准。",
	desktopUnverifiedSentence,
	"这件还不能确认已经完成：",
	"后台任务还在跑，我会定时查看进度并告诉你。",
}

// desktopOutcomeAlreadyLed reports that sentence already opens with (or
// contains) Hub's status line or MaClawSrv's not-done lead for this outcome.
func desktopOutcomeAlreadyLed(outcome, sentence string) bool {
	sentence = strings.TrimSpace(sentence)
	if sentence == "" {
		return false
	}
	if line := desktopOutcomeStatusLine(outcome, false, false); line != "" && strings.Contains(sentence, line) {
		return true
	}
	for _, lead := range desktopSrvOutcomeLeads {
		if lead != "" && strings.Contains(sentence, lead) {
			return true
		}
	}
	return desktopbot.IsFailureLeadSentence(sentence)
}

// desktopOutcomePrefix puts Hub's not-done status line in front of text when
// the text does not already carry one. Used by reportDelegateRunEnd so a
// settle that already prepended the line is not stacked again.
func desktopOutcomePrefix(outcome, text string) string {
	text = strings.TrimSpace(text)
	line := desktopOutcomeStatusLine(outcome, false, false)
	if line == "" {
		return text
	}
	if text == "" {
		return line
	}
	if desktopOutcomeAlreadyLed(outcome, text) {
		return text
	}
	return line + " " + text
}

// desktopNoticeAttached reports the structured metadata marker written by
// MaClawSrv / agentservice when a terminal outcome notice has already been
// prepended to the reply, so Hub does not need to match natural-language text.
func desktopNoticeAttached(meta map[string]string) bool {
	if meta == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(meta["task_outcome_notice_attached"])) {
	case "1", "true", "yes":
		return true
	}
	return strings.TrimSpace(meta["commitment_verification_downgraded_from"]) != ""
}

// desktopOutcomeSentence puts the not-done line in front of the sentence the
// run spoke (send_to_user), so every client that shows only that sentence —
// older GUIs included — says the task is not finished. The run's own prose
// already carries MaClawSrv's line.
func desktopOutcomeSentence(outcome, sentence string, meta map[string]string) string {
	sentence = desktopbot.CleanUserText(strings.TrimSpace(sentence))
	if meta != nil {
		if question := desktopbot.CleanUserText(strings.TrimSpace(meta["ask_user_question"])); question != "" {
			sentence = question
		}
	}
	// A machine round speaks in the model's own words. The model was told
	// to say what changed, and this fixed line in front of its sentence
	// turned the message into a machine receipt (2026-12-06, 小模型训练).
	// The measured state stays on task_outcome for every host that reads
	// it. The command never travels with the sentence either.
	if desktopMachineOriginMeta(meta) {
		return desktopbot.StripCommandText(sentence)
	}
	line := desktopOutcomeStatusLine(outcome, false, false)
	if line == "" || sentence == "" || desktopNoticeAttached(meta) || desktopOutcomeAlreadyLed(outcome, sentence) {
		return sentence
	}
	// A run the bot continues by itself (outcome_next=improve, a follow-up
	// is already started) is not waiting for the person: the sentence says
	// what happened and that the bot retries on its own, so prepending a
	// "not done, waiting for your reply" line would contradict it.
	if meta != nil && strings.TrimSpace(meta["outcome_next"]) == "improve" {
		return sentence
	}
	// A run-finish sentence already opens with what happened ("登录这关
	// 卡住了…", "这台电脑没能打开…"), so the one-line not-done prepend only
	// repeats it. The old check was the literal 「没能做成」, which every
	// failure used to open with; the wording now differs per blocker
	// (2026-12-08), so the sentence is judged by the receipt's own opening
	// words instead. Those words live in corelib/desktopbot
	// (desktopbot.IsFailureLeadSentence) and MaClawSrv writes its lead from
	// the same list: the Hub used to keep its own phrase list here, and
	// every new blocker wording had to be copied into it by hand.
	return line + "\n" + sentence
}
