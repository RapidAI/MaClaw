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
var bareConfirmationPhrases = map[string]bool{
	// 确认
	"确认":   true,
	"确认了":  true,
	"确认好":  true,
	"确认吧":  true,
	"对的":   true,
	"对":    true,
	"好的":   true,
	"好吧":   true,
	"可以":   true,
	"行":    true,
	"行吧":   true,
	"嗯":    true,
	"嗯嗯":   true,
	"ok":   true,
	"okay": true,
	"yes":  true,
	"yep":  true,
	"sure": true,
	"同意":   true,
	"没问题":  true,
	// 继续
	"继续":        true,
	"继续吧":       true,
	"接着":        true,
	"接着吧":       true,
	"接着干":       true,
	"continue":  true,
	"goon":      true,
	"keepgoing": true,
	"carryon":   true,
}

// DetectBareConfirmation reports whether a message is only an agreement or
// a request to go on.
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
	if bareConfirmationPhrases[core] {
		return core, true
	}
	return "", false
}
