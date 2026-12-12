package desktopbot

import "strings"

// A pending answer is a task that asked the person something and is waiting
// for the reply. The person's next words belong to that question until the
// question is settled: they are the answer, not a new job.
//
// Why this table exists (2026-12-12): on hub3 the bot asked the person how
// to reach a Mac mini (A: give me the IP, B: open MaClaw on the mini, ...).
// The person answered in their own words — 「已经存入知识库，你检索下」 — and
// the card stayed on 「等待回复 / waiting for your answer」 forever while a
// SECOND task was opened for those words. The answer never reached the work
// it belonged to, and the person got a job they did not ask for.
//
// The decision model could have caught it, but it is the model that timed
// out on every message on that bot (srv 8s + late 5s, both exhausted), so
// the local fallback decided, and the local fallback did not know that a
// question was open.
//
// The rule is deliberately narrow, because the cost of getting it wrong is
// real:
//
//   - The message must not be a greeting, a status question, or a bare
//     confirmation. Those say nothing about the open question, and each has
//     its own table that already decides them.
//   - The message must not be a clear refusal to go on. 「算了」 and 「先停」
//     mean the person is not answering; they end the wait instead.
//   - The message must not name a NEW target on its own. A sentence that
//     opens with its own subject (「去做X」) is a new job even when a question
//     is open, because the person can order something else while waiting.
//
// Everything else — 「A」, 「我给你 IP 是 192.168.1.155」, 「已经存入知识库，
// 你检索下」, 「C，我告诉你网段」 — is the answer to the question that is open.
//
// Both sides read this one list — srv's intake fallback and Hub's fallback —
// so the two cannot drift apart, the same contract DetectSmallTalk keeps.
const (
	// PendingAnswerOption is a reply that picks one of the offered choices.
	PendingAnswerOption = "option"
	// PendingAnswerFacts is a reply that carries the facts the question asked
	// for.
	PendingAnswerFacts = "facts"
)

// pendingAnswerOptionLetters are the single letters an offered choice is
// usually labelled with. They are matched as the WHOLE message, so a letter
// inside a sentence never counts.
var pendingAnswerOptionLetters = map[string]bool{
	"a": true, "b": true, "c": true, "d": true, "e": true,
	"1": true, "2": true, "3": true, "4": true, "5": true,
}

// pendingAnswerRefusals end the wait instead of answering it.
//
// The list holds whole phrases only: the message, once punctuation and
// spaces are removed, has to be one of them. 「算了」 inside a longer
// sentence is not a refusal, because that sentence may still be the answer.
var pendingAnswerRefusals = map[string]bool{
	"算了":   true,
	"算了吧":  true,
	"不用了":  true,
	"不需要了": true,
	"先不用了": true,
	"先停":   true,
	"先停下":  true,
	"停一下":  true,
	"暂停":   true,
	"别做了":  true,
	"不做了":  true,
	"不做了别做了": true,
	"算了不做了": true,
	"nevermind": true,
	"cancel":  true,
	"stop":    true,
}

// pendingAnswerMaxRunes bounds a message that can be a plain answer. An
// answer to a question is short. A long paragraph is a new order that happens
// to arrive while a question is open.
const pendingAnswerMaxRunes = 120

// PendingAnswer is one detected reply to an open question.
type PendingAnswer struct {
	// Kind is one of the PendingAnswer constants.
	Kind string
	// Core is the message with punctuation and spaces removed.
	Core string
}

// DetectPendingAnswer reports whether a message is the answer to a question
// that is open and waiting for this person.
//
// It is local and exact, so it costs nothing and cannot time out. That
// matters for the same reason the other local tables matter: the decision
// model behind intake is the one that timed out in the field, and a reply
// that waited for it came back as a NEW task while the work it answered
// waited forever.
//
// openQuestion is the question the task is waiting on. It is empty when the
// task is waiting without a question, and then a bare confirmation still
// settles it: 「确认」 answers a permission question that was asked.
func DetectPendingAnswer(text string, openQuestion string) (PendingAnswer, bool) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return PendingAnswer{}, false
	}
	// The tables that claim a message says nothing come first. They are
	// exact, so a message they claim is never an answer to a question.
	if _, ok := DetectSmallTalk(trimmed); ok {
		return PendingAnswer{}, false
	}
	if _, ok := DetectStatusQuestion(trimmed); ok {
		return PendingAnswer{}, false
	}
	core := smallTalkCore(trimmed)
	if core == "" {
		return PendingAnswer{}, false
	}
	// A refusal ends the wait; it does not answer it. The person is not
	// giving the answer the task needs, and pretending otherwise would run
	// the work on a refusal.
	if pendingAnswerRefusals[core] {
		return PendingAnswer{}, false
	}
	// A bare confirmation is an answer when a question is open. 「确认」 with
	// nothing to confirm is a chat line, and that case is decided by
	// DetectBareConfirmation on the other side.
	if _, ok := DetectBareConfirmation(trimmed); ok {
		if strings.TrimSpace(openQuestion) == "" {
			return PendingAnswer{}, false
		}
		return PendingAnswer{Kind: PendingAnswerOption, Core: core}, true
	}
	// A single option letter picks one of the offered choices.
	if pendingAnswerOptionLetters[core] {
		return PendingAnswer{Kind: PendingAnswerOption, Core: core}, true
	}
	// A sentence that opens with its own subject is a new job. The person can
	// order something else while a question is open, and that order must not
	// be swallowed by the question.
	if pendingAnswerOpensItsOwnSubject(core) {
		return PendingAnswer{}, false
	}
	if r := []rune(core); len(r) > pendingAnswerMaxRunes {
		return PendingAnswer{}, false
	}
	return PendingAnswer{Kind: PendingAnswerFacts, Core: core}, true
}

// PendingAnswerReply is the line a reply to an open question gets.
//
// It says the answer was received and the work goes on. It must not read
// like a receipt for a NEW task (「收到，这就开始做」), because no task was
// started: the work that was already waiting for this answer continues.
func PendingAnswerReply() string {
	return "收到，按你说的继续。"
}

// pendingAnswerNewOrderMarks are the phrases that open a request for
// something NEW rather than an answer to the question that is open.
//
// 「帮我把文件删了」 asks for a job. 「已经存入知识库，你检索下」 reports
// what the person did and points the bot at it, which is an answer. The
// difference is who the sentence is addressed to: a request names the
// assistant as the one to act, an answer talks about what already happened.
//
// The list is the same request vocabulary DetectWorkOrder uses, so a
// sentence that names new work is never swallowed by an open question.
var pendingAnswerNewOrderMarks = []string{
	"帮我", "帮忙", "替我", "麻烦", "请你", "请帮", "请给",
	"我要", "我想", "我需要", "我想要", "我打算",
	"给我", "做一", "做一个", "写个", "写一个", "写份", "写段",
	"搭个", "画个", "开始做", "去做", "去把", "去弄", "去查",
}

// pendingAnswerOpensItsOwnSubject reports whether a message asks for
// something new instead of answering the question that is open.
//
// The person can order something else while a question is open, and that
// order must not be swallowed by the question. A request marker at the
// front of the sentence is what says so: the sentence is addressed to the
// assistant as the one to act.
//
// The check is narrow on purpose. A sentence that only reports and points
// (「已经存入知识库，你检索下」) has no request marker at its front, so it
// stays an answer.
func pendingAnswerOpensItsOwnSubject(core string) bool {
	for _, mark := range pendingAnswerNewOrderMarks {
		if !strings.HasPrefix(core, mark) {
			continue
		}
		rest := core[len(mark):]
		// A marker alone asks for nothing, the same contract
		// DetectWorkOrder keeps.
		if workOrderHasContentAfter(rest) {
			return true
		}
	}
	return false
}
