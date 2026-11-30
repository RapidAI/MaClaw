package main

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/browser"
)

// A payment confirmation is an explicit episode, not an inference from a
// page string. The desktop ledger is its state store, so the lifecycle
// survives the hand-back run boundary in the same way as drafts and page
// state. One desktop has one latest episode:
//
//	awaiting_user → verifying → succeeded | failed | unverified
//	                     ↑________ explicit 核验支付结果 ________|
//
// awaiting_user is opened only by a payment/order commit decision. The
// person's hand-back is the explicit transition to verifying. Mechanical
// order/payment evidence closes verification. A verification that ends with
// no evidence closes as unverified instead of silently disappearing; it is
// reported as unknown rather than handed back again, and only the person's
// explicit recheck command reopens it. A fresh commit decision restarts the
// lifecycle as a new episode.
type desktopPaymentEpisodeState string

const (
	desktopPaymentAwaitingUser desktopPaymentEpisodeState = "awaiting_user"
	desktopPaymentVerifying    desktopPaymentEpisodeState = "verifying"
	desktopPaymentSucceeded    desktopPaymentEpisodeState = "succeeded"
	desktopPaymentFailed       desktopPaymentEpisodeState = "failed"
	desktopPaymentUnverified   desktopPaymentEpisodeState = "unverified"
)

type desktopPaymentEpisode struct {
	State           desktopPaymentEpisodeState `json:"state"`
	OriginRunID     string                     `json:"origin_run_id,omitempty"`
	ContinuationRun string                     `json:"continuation_run_id,omitempty"`
	Confirmation    string                     `json:"confirmation,omitempty"`
	Evidence        string                     `json:"evidence,omitempty"`
	CreatedAt       time.Time                  `json:"created_at"`
	UpdatedAt       time.Time                  `json:"updated_at"`
}

// Payment transitions are read-modify-write steps of one state machine. The
// file write is atomic; this mutex makes the transition itself atomic too
// when two bots of the same desktop finish a page observation together.
var desktopPaymentEpisodeMu sync.Mutex

func desktopPaymentEpisodePath(key string) string {
	sum := sha1.Sum([]byte(key))
	return filepath.Join(desktopLedgerDir(), hex.EncodeToString(sum[:10])+".payment.json")
}

func desktopReadPaymentEpisode(key string) (desktopPaymentEpisode, bool) {
	if strings.TrimSpace(key) == "" {
		return desktopPaymentEpisode{}, false
	}
	raw, err := os.ReadFile(desktopPaymentEpisodePath(key))
	if err != nil {
		return desktopPaymentEpisode{}, false
	}
	var episode desktopPaymentEpisode
	if err := json.Unmarshal(raw, &episode); err != nil {
		return desktopPaymentEpisode{}, false
	}
	switch episode.State {
	case desktopPaymentAwaitingUser, desktopPaymentVerifying, desktopPaymentSucceeded, desktopPaymentFailed, desktopPaymentUnverified:
	default:
		return desktopPaymentEpisode{}, false
	}
	if episode.UpdatedAt.IsZero() {
		return desktopPaymentEpisode{}, false
	}
	return episode, true
}

func desktopPaymentEpisodeFor(scope agentruntime.Scope) (desktopPaymentEpisode, bool) {
	return desktopReadPaymentEpisode(desktopLedgerKey(scope))
}

// desktopPaymentEpisodeForRun finds an episode through the ledger key indexed
// by its transitions. The run completion path only has the run id; the payment
// file remains the state store.
func desktopPaymentEpisodeForRun(runID string) (desktopPaymentEpisode, string, bool) {
	for _, key := range desktopLedgerKeysForRun(runID) {
		episode, ok := desktopReadPaymentEpisode(key)
		if ok {
			return episode, key, true
		}
	}
	return desktopPaymentEpisode{}, "", false
}

func desktopStorePaymentEpisode(scope agentruntime.Scope, episode desktopPaymentEpisode) {
	key := desktopLedgerKey(scope)
	if key == "" {
		return
	}
	desktopStorePaymentEpisodeForKey(key, scope.RunID, episode)
}

// desktopStorePaymentEpisodeForKey atomically replaces the current state. This
// is deliberately not an append-only ledger entry: unrelated page/draft events
// must not evict the payment lifecycle while verification is still open.
func desktopStorePaymentEpisodeForKey(key, runID string, episode desktopPaymentEpisode) {
	now := desktopLedgerNow()
	episode.UpdatedAt = now
	if episode.CreatedAt.IsZero() {
		episode.CreatedAt = now
	}
	body, err := json.Marshal(episode)
	if err != nil {
		return
	}
	path := desktopPaymentEpisodePath(key)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, body, 0o600); err != nil {
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return
	}
	if runID = strings.TrimSpace(runID); runID != "" {
		desktopLedgerRunKeys.Store(runID, key)
	}
}

// desktopBeginPaymentEpisode is the passive observation of a payment page.
// It is only a bootstrap safety net when this desktop has no payment episode
// at all. Once an episode exists, the same flag is an observation of that
// episode's page, not proof of a new payment attempt: a stale payment page is
// indistinguishable from a new one by this flag alone. Only an active
// order/payment commit decision may start another episode.
func desktopBeginPaymentEpisode(scope agentruntime.Scope) {
	desktopWritePaymentEpisode(scope, false)
}

// desktopRestartPaymentEpisode is an active commit attempt. Even when the
// current run is verifying an older payment, this click is a new payment
// decision and therefore a new user-confirmation episode.
func desktopRestartPaymentEpisode(scope agentruntime.Scope) {
	desktopWritePaymentEpisode(scope, true)
}

func desktopWritePaymentEpisode(scope agentruntime.Scope, restart bool) {
	desktopPaymentEpisodeMu.Lock()
	defer desktopPaymentEpisodeMu.Unlock()
	_, ok := desktopPaymentEpisodeFor(scope)
	runID := strings.TrimSpace(scope.RunID)
	if !restart && ok {
		return
	}
	desktopStorePaymentEpisode(scope, desktopPaymentEpisode{
		State:       desktopPaymentAwaitingUser,
		OriginRunID: runID,
	})
}

// desktopPaymentRecheckCommand is the explicit user event that reopens an
// unverified episode for verification. The final unverified receipt tells the
// person this exact command, so narrowing the state transition does not depend
// on guessing whether a fresh order-success page belongs to the old payment.
const desktopPaymentRecheckCommand = "核验支付结果"

func desktopPaymentRecheckMessage(content string) bool {
	content = strings.TrimSpace(content)
	content = strings.TrimRight(content, "。.!！")
	return content == desktopPaymentRecheckCommand
}

// desktopMarkPaymentRecheck is the explicit unverified → verifying transition.
// The rechecking run owns the same business transaction, so it inherits the
// checkout commitment before mechanical evidence is accepted.
func desktopMarkPaymentRecheck(scope agentruntime.Scope) bool {
	desktopPaymentEpisodeMu.Lock()
	defer desktopPaymentEpisodeMu.Unlock()
	episode, ok := desktopPaymentEpisodeFor(scope)
	runID := strings.TrimSpace(scope.RunID)
	if !ok || episode.State != desktopPaymentUnverified || runID == "" {
		return false
	}
	episode.State = desktopPaymentVerifying
	episode.ContinuationRun = runID
	episode.Confirmation = "payment recheck request"
	episode.Evidence = ""
	browser.NoteRunCheckoutCommit(runID)
	desktopStorePaymentEpisode(scope, episode)
	return true
}

// desktopMarkPaymentHandBack is the explicit user-confirmed transition. It is
// caused by the hand-back action itself, not inferred from the current page.
func desktopMarkPaymentHandBack(scope agentruntime.Scope) {
	desktopPaymentEpisodeMu.Lock()
	defer desktopPaymentEpisodeMu.Unlock()
	episode, ok := desktopPaymentEpisodeFor(scope)
	if !ok || episode.State != desktopPaymentAwaitingUser {
		return
	}
	episode.State = desktopPaymentVerifying
	episode.ContinuationRun = strings.TrimSpace(scope.RunID)
	episode.Confirmation = "desktop hand-back"
	episode.Evidence = ""
	// Verification is the same business transaction in a new runtime run. It
	// inherits the order/payment commitment so an order-success page is owned
	// evidence and the finish path can mechanically summarize what was bought.
	if episode.ContinuationRun != "" {
		browser.NoteRunCheckoutCommit(episode.ContinuationRun)
	}
	desktopStorePaymentEpisode(scope, episode)
}

// desktopMarkPaymentCommitAuthorized is the typed-confirmation path: the
// checkout guard has already matched the person's amount confirmation to this
// page, and the bot is about to make the commit itself. Verification therefore
// starts in the current run even though there is no desktop hand-back.
func desktopMarkPaymentCommitAuthorized(scope agentruntime.Scope) {
	desktopPaymentEpisodeMu.Lock()
	defer desktopPaymentEpisodeMu.Unlock()
	runID := strings.TrimSpace(scope.RunID)
	episode, ok := desktopPaymentEpisodeFor(scope)
	if !ok || (episode.State != desktopPaymentAwaitingUser && episode.State != desktopPaymentVerifying) {
		episode = desktopPaymentEpisode{State: desktopPaymentAwaitingUser, OriginRunID: runID}
	}
	if episode.State == desktopPaymentVerifying {
		if episode.ContinuationRun == runID {
			return
		}
		episode = desktopPaymentEpisode{State: desktopPaymentAwaitingUser, OriginRunID: runID}
	}
	episode.State = desktopPaymentVerifying
	episode.ContinuationRun = runID
	episode.Confirmation = "amount confirmation matched the checkout page"
	episode.Evidence = ""
	desktopStorePaymentEpisode(scope, episode)
}

// desktopAdoptPaymentVerification moves the verification owner to the active
// turn on the same desktop. The episode is a desktop-scoped business
// transaction, not a property of one runtime run: when verification pauses for
// another question and the person answers, the answering run must be allowed
// to finish that same verification instead of treating it as somebody else's
// stale page.
func desktopAdoptPaymentVerification(scope agentruntime.Scope) bool {
	desktopPaymentEpisodeMu.Lock()
	defer desktopPaymentEpisodeMu.Unlock()
	episode, ok := desktopPaymentEpisodeFor(scope)
	runID := strings.TrimSpace(scope.RunID)
	if !ok || episode.State != desktopPaymentVerifying || runID == "" || episode.ContinuationRun == runID {
		return false
	}
	episode.ContinuationRun = runID
	browser.NoteRunCheckoutCommit(runID)
	desktopStorePaymentEpisode(scope, episode)
	return true
}

// desktopPaymentNeedsUser reports that the desktop's latest episode is still
// awaiting the person. Verifying and terminal episodes are lifecycle states
// too: they must not fall through to the generic handoff path merely because
// the page still shows payment UI.
func desktopPaymentNeedsUser(scope agentruntime.Scope) bool {
	episode, ok := desktopPaymentEpisodeFor(scope)
	return ok && episode.State == desktopPaymentAwaitingUser
}

// desktopPaymentVerificationOpen reports that this run is the verification
// phase of the same episode. Its job is to prove success or failure; residual
// payment UI must not spawn another user-confirmation episode.
func desktopPaymentVerificationOpen(scope agentruntime.Scope) bool {
	episode, ok := desktopPaymentEpisodeFor(scope)
	return ok && episode.State == desktopPaymentVerifying && episode.ContinuationRun != "" && episode.ContinuationRun == strings.TrimSpace(scope.RunID)
}

func desktopPaymentReadbackEvidence(rb browser.ShopReadback) desktopPaymentEpisodeState {
	switch strings.TrimSpace(rb.PaymentStatus) {
	case "支付成功", "付款成功", "下单成功", "订单提交成功", "等待发货", "待发货", "交易成功":
		return desktopPaymentSucceeded
	case "支付失败", "付款失败", "订单已取消", "交易已取消", "交易关闭":
		return desktopPaymentFailed
	default:
		return ""
	}
}

// desktopClosePaymentEpisode closes only the verification run that owns the
// episode. Terminal states do not change because a later run happens to see
// familiar page text: a stale success page and fresh proof are not
// distinguishable without the explicit recheck transition above.
func desktopClosePaymentEpisode(scope agentruntime.Scope, state desktopPaymentEpisodeState, evidence string) {
	if state == "" {
		return
	}
	desktopPaymentEpisodeMu.Lock()
	defer desktopPaymentEpisodeMu.Unlock()
	episode, ok := desktopPaymentEpisodeFor(scope)
	if !ok {
		return
	}
	runID := strings.TrimSpace(scope.RunID)
	if episode.State != desktopPaymentVerifying || episode.ContinuationRun != runID {
		return
	}
	episode.State = state
	episode.Evidence = evidence
	desktopStorePaymentEpisode(scope, episode)
}

// desktopObservePaymentReadback is the typed evidence channel for
// action=shop_readback. The model-facing serialization of that readback is
// deliberately not evidence: a verification fact must come from the host's
// structured browser observation, not from text the action happened to print.
func desktopObservePaymentReadback(scope agentruntime.Scope, rb browser.ShopReadback) {
	desktopClosePaymentEpisode(scope, desktopPaymentReadbackEvidence(rb), "shop_readback payment_status")
}

// desktopObservePaymentPageFlags is the typed evidence channel for the
// browser's own page flags. It never scans model-controllable action output.
func desktopObservePaymentPageFlags(scope agentruntime.Scope, flags browser.BrowserPageFlags) {
	switch {
	case flags.OrderSuccess:
		desktopClosePaymentEpisode(scope, desktopPaymentSucceeded, "order_success page flag")
	case flags.PaymentFailed:
		desktopClosePaymentEpisode(scope, desktopPaymentFailed, "payment_failed page flag")
	}
}

// desktopPaymentEpisodeSettleRun is called when the verification run reaches
// its terminal receipt. No evidence is itself a terminal fact: the person is
// told the payment could not be mechanically verified, rather than being
// handed the same payment page again.
func desktopPaymentEpisodeSettleRun(runID string) (desktopPaymentEpisode, bool) {
	desktopPaymentEpisodeMu.Lock()
	defer desktopPaymentEpisodeMu.Unlock()
	episode, key, ok := desktopPaymentEpisodeForRun(runID)
	if !ok || episode.State != desktopPaymentVerifying || episode.ContinuationRun != strings.TrimSpace(runID) {
		return episode, false
	}
	episode.State = desktopPaymentUnverified
	episode.Evidence = "verification run ended without order/payment evidence"
	desktopStorePaymentEpisodeForKey(key, runID, episode)
	return episode, true
}

// desktopPaymentBuyRefusal mechanically refuses a fresh purchase inside a
// payment episode that already reached the person or verification. The
// episode owns the whole business transaction: an awaiting_user origin run
// must not commit a second order while the first is unanswered, and a
// verification continuation's only shopping job is reading the result back —
// re-buying to "see" a success page creates a second paid order (bot
// bot_ceb139c0 run_f5062af3 2026-12-01: verification closed succeeded, then
// the model called shop_buy again to re-purchase). A genuinely new purchase
// comes from a new turn with no continuation ownership, which this check
// leaves alone.
func desktopPaymentBuyRefusal(scope agentruntime.Scope) string {
	episode, ok := desktopPaymentEpisodeFor(scope)
	if !ok {
		return ""
	}
	runID := strings.TrimSpace(scope.RunID)
	switch {
	case episode.ContinuationRun != "" && episode.ContinuationRun == runID:
		return "This run is the verification phase of a payment the person already confirmed. Do not buy again and do not pick another product: read the order page or call action=shop_readback, then finish with the explicit 购物成功/购物失败/支付结果未能核验 report. A second order is not a substitute for verification."
	case episode.State == desktopPaymentAwaitingUser && episode.OriginRunID == runID:
		return "The order commit is already awaiting the person's payment confirmation. Do not click the buy bar again: that would start a second order. End this turn waiting for their hand-back."
	}
	return ""
}

// desktopPaymentEpisodePrompt is the lifecycle fact a continuation needs
// before its first action. Without it the model only discovered verification
// after accidentally touching the stale payment page again.
func desktopPaymentEpisodePrompt(scope agentruntime.Scope) string {
	episode, ok := desktopPaymentEpisodeFor(scope)
	if !ok {
		return ""
	}
	runID := strings.TrimSpace(scope.RunID)
	switch episode.State {
	case desktopPaymentVerifying:
		if episode.ContinuationRun == runID {
			return "PAYMENT STATE (kept outside the desktop): the person has already confirmed payment and handed the desktop back; this continuation is the verification phase of that payment episode. First verify the result on the already open page: wait or refresh if needed, read the order page or action=shop_readback, and mechanically核对订单号、商品明细、数量、收货地址、实付金额和支付/发货状态. Then finish with an explicit 购物成功/购物失败/支付结果未能核验 report. Do not search or buy again, do not hand the same payment step back again, and do not treat a residual payment_confirm flag as a new episode. Only a fresh submit-order/pay click opens a new confirmation episode. "
		}
		return "PAYMENT STATE (kept outside the desktop): another continuation is verifying the latest payment episode; do not treat its stale payment page as a new payment request. "
	case desktopPaymentAwaitingUser:
		return "PAYMENT STATE (kept outside the desktop): the latest order/payment commit is still awaiting the person's confirmation. Do not treat it as paid and do not start the purchase over. "
	case desktopPaymentSucceeded:
		return "PAYMENT STATE (kept outside the desktop): the latest payment episode is closed as succeeded. It is evidence for that purchase only, not for any new purchase. "
	case desktopPaymentFailed:
		return "PAYMENT STATE (kept outside the desktop): the latest payment episode is closed as failed. A retry must be a new order/payment confirmation episode. "
	case desktopPaymentUnverified:
		return "PAYMENT STATE (kept outside the desktop): the latest payment episode is closed as unverified. Do not claim it succeeded without fresh mechanical evidence. Only the person's explicit 「核验支付结果」 request reopens verification; a retry must be a new confirmation episode. "
	}
	return ""
}
