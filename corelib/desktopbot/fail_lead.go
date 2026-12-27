package desktopbot

import "strings"

// The run-finish failure receipt: the lead MaClawSrv writes when a run stops
// on a blocker, and the opening words the Hub reads back to know that a
// sentence already carries such a receipt.
//
// The wording differs per blocker (2026-12-08: every failure used to open
// with the same 「这一步没能做成。」, which read like a form letter in front
// of the model's own explanation), so the Hub cannot look for one fixed
// phrase. Both sides take the openers from here — MaClawSrv writes its lead
// from them, the Hub reads them back — and MaClawSrv's test asserts that
// every lead it can write opens with one of them, so the wording and the
// detection cannot drift apart.

// The openings of the failure receipts. Each one is the first words of one
// lead; the rest of the sentence says what the person can do about it.
const (
	// FailureLeadLogin is the login wall: the page wants a person.
	FailureLeadLogin = "登录这关"
	// FailureLeadPaymentFailed is a payment the page says did not go through.
	FailureLeadPaymentFailed = "购物失败："
	// FailureLeadPaymentUnproven is a payment the page did not confirm.
	FailureLeadPaymentUnproven = "你确认过支付后"
	// FailureLeadPaymentCanceled is a payment the person stopped.
	FailureLeadPaymentCanceled = "这笔支付已按你的取消"
	// FailureLeadPayment is a payment that is still waiting.
	FailureLeadPayment = "支付这一步还没有完成"
	// FailureLeadPermission is a step that waits for the person's yes.
	FailureLeadPermission = "就差你确认一下"
	// FailureLeadMissingInfo is a step that waits for one missing fact.
	FailureLeadMissingInfo = "还差个信息"
	// FailureLeadMissingMore is a step that waits for several missing facts.
	FailureLeadMissingMore = "还差些信息"
	// FailureLeadAccount is a step that waits for the account to be named.
	FailureLeadAccount = "卡在账号上"
	// FailureLeadComputerHandoff is a computer the bot could not open and
	// handed to a person.
	FailureLeadComputerHandoff = "这台电脑我打不开"
	// FailureLeadComputer is a computer the bot could not open.
	FailureLeadComputer = "这台 Bot 的电脑"
	// FailureLeadResource is a step whose conditions are not met.
	FailureLeadResource = "条件还不具备"
	// FailureLeadSelfRemediated is a step the bot already tried to clear.
	FailureLeadSelfRemediated = "我自己试过处理"
	// FailureLeadGeneric is a failure with no classified blocker.
	FailureLeadGeneric = "这一步没能推进"
	// FailureLeadBlocker is the generic blocker lead (the blocker follows).
	FailureLeadBlocker = "卡在"
	// FailureLeadNotFinished is a run that ended unfinished.
	FailureLeadNotFinished = "这件我没做完"
	// FailureLeadNotDone is a run that failed to complete.
	FailureLeadNotDone = "这件我没做成"
)

// FailureLeadOpeners are the openings a failure receipt can have.
var FailureLeadOpeners = []string{
	FailureLeadLogin,
	FailureLeadPaymentFailed,
	FailureLeadPaymentUnproven,
	FailureLeadPaymentCanceled,
	FailureLeadPayment,
	FailureLeadPermission,
	FailureLeadMissingInfo,
	FailureLeadMissingMore,
	FailureLeadAccount,
	FailureLeadComputerHandoff,
	FailureLeadComputer,
	FailureLeadResource,
	FailureLeadSelfRemediated,
	FailureLeadGeneric,
	FailureLeadBlocker,
	FailureLeadNotFinished,
	FailureLeadNotDone,
}

// IsFailureLeadSentence reports that the sentence carries a run-finish
// receipt: a line that opens with one of the known leads.
//
// It reads the lines and matches the opening of a line, instead of looking
// for a phrase anywhere in the text. The model's own diagnosis is appended
// under the lead (MaClawSrv's desktopAppendFailureReport), and the lead is
// not always the first line — a payment that went through puts 「购物成功。」
// in front of it. A phrase anywhere in the text would also fire on the
// model's own words, which are the very thing this check must not judge:
// the model may write as short as 「首页没打开。」 and the status line still
// belongs in front of it.
func IsFailureLeadSentence(sentence string) bool {
	for _, line := range strings.Split(sentence, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		for _, opener := range FailureLeadOpeners {
			if strings.HasPrefix(line, opener) {
				return true
			}
		}
	}
	return false
}
