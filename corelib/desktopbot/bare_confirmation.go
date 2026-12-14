package desktopbot

import "strings"

// A bare confirmation is only an agreement or a request to go on, with no
// order in it: 「确认」, 「好的」, 「继续」.
//
// It carries nothing to do, so it cannot start a task of its own. It is an
// answer to something the bot asked, or a request to pick a job back up.
//
// The list is narrow on purpose and the match is exact, like
// DetectSmallTalk's: the whole message, once punctuation and spaces are
// removed, has to be one of these words. "确认，开始吧" carries an order, so
// it is an order and must not be answered as a bare word.
//
// Why this table exists (2026-12-12): on hub3 the decision model read
// 「确认」 as new work, and the bot asked the person to install the Android
// build tools; the answer 「确认」 became a task named 「确认」, six times
// over, while the work it answered waited for it. A word that names no
// target cannot be a task, whatever the model says about it.
//
// The two categories answer different questions, so the person gets a
// different line for each: an agreement says nothing about what is
// running, a request to go on does.
const (
	// BareConfirmationAgree is an agreement with no target: 「确认」,
	// 「好的」, 「ok」.
	BareConfirmationAgree = "agree"
	// BareConfirmationContinue is a request to go on with nothing named:
	// 「继续」, 「接着」, "continue".
	BareConfirmationContinue = "continue"
)

// bareConfirmationPhrases is the whole list. The key is the message with
// punctuation and spaces removed and letters lowercased; the value is the
// category it belongs to.
var bareConfirmationPhrases = map[string]string{
	// an agreement
	"确认":   BareConfirmationAgree,
	"确认了":  BareConfirmationAgree,
	"确认好":  BareConfirmationAgree,
	"对的":   BareConfirmationAgree,
	"对":    BareConfirmationAgree,
	"好的":   BareConfirmationAgree,
	"好吧":   BareConfirmationAgree,
	"可以":   BareConfirmationAgree,
	"行":    BareConfirmationAgree,
	"行吧":   BareConfirmationAgree,
	"嗯":    BareConfirmationAgree,
	"嗯嗯":   BareConfirmationAgree,
	"ok":   BareConfirmationAgree,
	"okay": BareConfirmationAgree,
	"yes":  BareConfirmationAgree,
	"yep":  BareConfirmationAgree,
	"sure": BareConfirmationAgree,
	"同意":   BareConfirmationAgree,
	"没问题":  BareConfirmationAgree,

	// a request to go on
	"继续":        BareConfirmationContinue,
	"继续吧":       BareConfirmationContinue,
	"继续呀":       BareConfirmationContinue,
	"继续啊":       BareConfirmationContinue,
	"接着":        BareConfirmationContinue,
	"接着吧":       BareConfirmationContinue,
	"接着呀":       BareConfirmationContinue,
	"接着啊":       BareConfirmationContinue,
	"接着干":       BareConfirmationContinue,
	"continue":  BareConfirmationContinue,
	"goon":      BareConfirmationContinue,
	"keepgoing": BareConfirmationContinue,
	"carryon":   BareConfirmationContinue,
}

// DetectBareConfirmation reports whether a message is only an agreement or
// a request to go on, and which of the two it is.
//
// It is local and exact, so it costs nothing and cannot time out. That
// matters for the same reason the other local tables matter: the decision
// model behind intake is the one that timed out in the field, and a word
// that waited for it came back as a task with the person's own words as the
// order.
func DetectBareConfirmation(text string) (string, bool) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return "", false
	}
	core := smallTalkCore(trimmed)
	if core == "" {
		return "", false
	}
	if r := []rune(core); len(r) > 12 {
		return "", false
	}
	category, ok := bareConfirmationPhrases[core]
	if !ok {
		return "", false
	}
	return category, true
}

// BareConfirmationReply is the line a bare confirmation gets when it could
// not be routed to the work it belongs to.
//
// A request to go on gets the truth about the running work: there is
// nothing to continue. An agreement gets the general line: nothing was
// started, and the person is asked for the order once more.
//
// The text is empty when the message is not a bare confirmation, so the
// caller can use it as the whole check.
func BareConfirmationReply(text string) string {
	category, ok := DetectBareConfirmation(text)
	if !ok {
		return ""
	}
	if category == BareConfirmationContinue {
		return NothingRunningReply()
	}
	return UndecidedChatReply()
}
