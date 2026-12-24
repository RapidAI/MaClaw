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
	"算了":        true,
	"算了吧":       true,
	"不用了":       true,
	"不需要了":      true,
	"先不用了":      true,
	"先停":        true,
	"先停下":       true,
	"停一下":       true,
	"暂停":        true,
	"别做了":       true,
	"不做了":       true,
	"不做了别做了":    true,
	"算了不做了":     true,
	"nevermind": true,
	"cancel":    true,
	"stop":      true,
}

// pendingAnswerMaxRunes bounds a message that can be a plain answer. An
// answer to a question is short. A long paragraph is a new order that happens
// to arrive while a question is open.
const pendingAnswerMaxRunes = 120

// pendingAnswerRequestIntroducers ask for something FOR the person. 「帮我
// 查一下天气」 is a new job even while a question is open, and these words
// never appear in a sentence that reports what the person did or points at
// where the answer is.
//
// The front-only rule missed them: a request that carried its word in the
// middle of the sentence was read as the answer to the open question, and
// the request was dropped instead of opening a task (review 2026-12-13:
// 「另外帮我查一下天气」 became the answer to a Mac mini question).
var pendingAnswerRequestIntroducers = []string{
	"帮我", "给我", "替我", "请帮", "请给",
}

// pendingAnswerAdditionalPrefixes open a SECOND request: 「顺便把报告也做了」
// is another thing to do, not the answer to the question that is open.
//
// A prefix alone is not enough: 「另外地址发你了」 still answers the question.
// The prefix has to be followed by a verb that means work.
var pendingAnswerAdditionalPrefixes = []string{
	"顺便", "另外", "还有", "再有", "外加", "此外", "除了", "对了",
}

// pendingAnswerWorkVerbs are the verbs that mean WORK when one of the
// additional prefixes opens the sentence. The verbs that carry a value
// instead of work are left out on purpose: 「另外地址发给你了」 and
// 「顺便截图发我」 are answers, not orders.
var pendingAnswerWorkVerbs = []string{
	"把", "做", "查", "找", "写", "建", "装", "删", "改", "翻译", "整理",
	"生成", "下载", "上传", "配置", "启动", "打开", "关闭", "修", "跑", "画",
}

// pendingAnswerRequestPrefixes are the words a request can open with
// before the request itself.
//
// 「能不能帮我装一下」 asks for the same work as 「帮我装一下」, and
// 「现在查一下日志」 asks for the same work as 「查一下日志」. The word in
// front says nothing about what is asked for, so a request behind one
// of them is still a request.
//
// The list is closed on purpose. An open-ended rule would read the
// answers as orders as well, and an order read as an answer is the one
// mistake this table cannot make: the person asked for work and got a
// line that says the waiting work continues.
//
// 「顺便」 and 「另外」 are not in this list: the additional-prefix rule
// reads them, and it wants the verb that follows them before it calls
// the sentence a request.
var pendingAnswerRequestPrefixes = []string{
	"能不能", "可不可以", "可以", "现在", "马上", "立刻",
	"然后", "回头", "再", "还", "先", "你",
}

// pendingAnswerEnglishLeadWords are the words an English request can
// open with before the request itself. 「can you install the sdk」 asks
// for the same work as 「install the sdk」, and 「i need the sdk」 names
// the request in its second word.
var pendingAnswerEnglishLeadWords = map[string]bool{
	"i": true, "we": true, "you": true, "can": true, "could": true,
	"would": true, "will": true, "let": true, "lets": true,
}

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
// task is waiting without a recorded question, and then a bare confirmation
// is NOT an answer: it names no target, and the contract keeps a bare
// confirmation out of the task path. Such a message stays a chat line.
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
	if pendingAnswerOpensItsOwnSubject(core, workOrderFlat(trimmed)) {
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
	return "好的，明白啦，我接着往下处理。"
}

// pendingAnswerOpensItsOwnSubject reports whether a message asks for
// something new instead of answering the question that is open.
//
// The person can order something else while a question is open, and that
// order must not be swallowed by the question. What says so is the request
// vocabulary at the FRONT of the sentence: the sentence is addressed to the
// assistant as the one to act.
//
// The vocabulary is the one DetectWorkOrder reads — the same lists, in the
// same package, so the two tables cannot drift apart. Only the position
// differs: DetectWorkOrder looks for a marker anywhere (a fallback has to
// catch 「把安卓环境装好」), while this check counts a request that OPENS
// the sentence. 「已经存入知识库，你检索下」 reports what the person did
// and points the bot at it, so it stays an answer; 「查一下知识库里的
// Mac mini」 opens with a request and is a new job.
//
// The English words are matched as the first word of the sentence, the
// same way workOrderFlat keeps them apart from the rest of the text.
func pendingAnswerOpensItsOwnSubject(core string, flat string) bool {
	// The request can open with a word that says nothing about what is
	// asked for, so the front checks read the sentence behind it.
	front := trimPendingAnswerRequestPrefixes(core)
	for _, marker := range workOrderMarkers {
		if !strings.HasPrefix(front, marker) {
			continue
		}
		// A marker alone asks for nothing, the same contract
		// DetectWorkOrder keeps.
		if workOrderHasContentAfter(front[len(marker):]) {
			return true
		}
	}
	for _, verb := range workOrderVerbStarts {
		if !strings.HasPrefix(front, verb) {
			continue
		}
		if workOrderHasContentAfter(front[len(verb):]) {
			return true
		}
	}
	// 「去查一下」 is a request that opens with 去. The verb behind it is
	// the one that says what to do.
	if strings.HasPrefix(front, "去") {
		rest := front[len("去"):]
		for _, verb := range workOrderVerbStarts {
			if !strings.HasPrefix(rest, verb) {
				continue
			}
			if workOrderHasContentAfter(rest[len(verb):]) {
				return true
			}
		}
	}
	// A request that asks for something FOR the person is a new job
	// wherever it sits in the sentence. 「另外帮我查一下天气」 does not
	// open with a marker, but it names work that has to run, and the
	// contract keeps a real request from being swallowed by the question
	// that happens to be open.
	for _, introducer := range pendingAnswerRequestIntroducers {
		idx := strings.Index(core, introducer)
		if idx < 0 {
			continue
		}
		// A negated request is not a request: 「不用帮我查了」 takes the
		// word back, the same contract DetectWorkOrder keeps.
		if workOrderNegatedBefore(core[:idx]) {
			continue
		}
		if workOrderHasContentAfter(core[idx+len(introducer):]) {
			return true
		}
	}
	// 「顺便把报告也做了」 opens a second request. The prefix has to be
	// followed by a verb that means work, or the sentence is still an
	// answer: 「另外地址发你了」 answers the question.
	for _, prefix := range pendingAnswerAdditionalPrefixes {
		if !strings.HasPrefix(core, prefix) {
			continue
		}
		rest := core[len(prefix):]
		for _, verb := range pendingAnswerWorkVerbs {
			if !strings.Contains(rest, verb) {
				continue
			}
			return true
		}
	}
	// An English request can open with a function word: 「i need the sdk」
	// asks for the same work as 「need the sdk」. The request word has to
	// come before any other word, so a word that is neither a marker nor
	// a lead word ends the search.
	words := strings.Fields(flat)
	if len(words) < 2 {
		return false
	}
	for i, word := range words {
		if workOrderHasEnglishMarker(word) {
			return i+1 < len(words)
		}
		if !pendingAnswerEnglishLeadWords[word] {
			return false
		}
	}
	return false
}

// workOrderHasEnglishMarker reports whether a word is one of the English
// request markers.
func workOrderHasEnglishMarker(word string) bool {
	for _, marker := range workOrderEnglishMarkers {
		if word == marker {
			return true
		}
	}
	return false
}

// trimPendingAnswerRequestPrefixes drops the words a request can open
// with. The request itself still has to be found after them, so a
// message that is only a prefix stays a message.
func trimPendingAnswerRequestPrefixes(core string) string {
	for i := 0; i < 4; i++ {
		trimmed := ""
		for _, prefix := range pendingAnswerRequestPrefixes {
			if len(core) > len(prefix) && strings.HasPrefix(core, prefix) {
				trimmed = core[len(prefix):]
				break
			}
		}
		if trimmed == "" {
			return core
		}
		core = trimmed
	}
	return core
}
