package main

import (
	"regexp"
	"strings"
)

// A reply must not say files are attached unless an attach succeeded
// (papers 11-12 01:12: Bot 1's watcher turn could attach nothing; 11-11
// 22:12: the chat showed 「两个文件都附在这条消息里」 with no files). The check
// is the delivery result, not the model's word.
var desktopAttachClaimRe = regexp.MustCompile(`(?i)(附在(这条|本条|此)?(消息|回复)|已附上|附上了|随(这条)?(消息|回复)附|附件(里|中|已|在)|见附件|attached (to|in|with) (this|the) (message|reply)|see (the )?attach)`)

const desktopAttachCorrection = "（更正：这条消息实际没有带附件，文件留在电脑上，路径见上文。）"

// noDesktopAttachCorrection is the same claim fix without the computer: a
// computerless bot's undelivered file did not stay anywhere.
const noDesktopAttachCorrection = "（更正：这条消息实际没有带附件。）"

func correctDesktopAttachClaim(text string, attached int) string {
	return correctAttachClaim(text, attached, desktopAttachCorrection)
}

// desktopAlreadyPublishedCorrection is the claim fix for a file the person
// already has: this turn did not attach it again, so the reply must not say
// it did, but the file was not left on the computer either - it went out
// with an earlier published message of the same run.
const desktopAlreadyPublishedCorrection = "（更正：这条消息实际没有带附件；这个文件已经随前面一条消息发出去了。）"

// correctDesktopAttachClaimWithSlot keeps the correction honest when this
// turn's file was already published in an earlier message of the same run.
func correctDesktopAttachClaimWithSlot(text string, attached int, slot *desktopShotSlot) string {
	if attached > 0 || slot == nil {
		return correctDesktopAttachClaim(text, attached)
	}
	slot.mu.Lock()
	published := len(slot.publishedFiles) > 0
	slot.mu.Unlock()
	if !published {
		return correctDesktopAttachClaim(text, attached)
	}
	return correctAttachClaim(text, attached, desktopAlreadyPublishedCorrection)
}

func correctNoDesktopAttachClaim(text string, attached int) string {
	return correctAttachClaim(text, attached, noDesktopAttachCorrection)
}

func correctAttachClaim(text string, attached int, correction string) string {
	if attached > 0 || !desktopAttachClaimRe.MatchString(text) ||
		strings.Contains(text, desktopAttachCorrection) || strings.Contains(text, noDesktopAttachCorrection) {
		return text
	}
	return strings.TrimRight(text, "\n ") + "\n" + correction
}
