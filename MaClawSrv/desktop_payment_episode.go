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
//	      └──────── explicit cancellation ───────→ canceled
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
	desktopPaymentCanceled     desktopPaymentEpisodeState = "canceled"
)

// desktopPaymentEpisodeAbandonAfter is how long an episode may wait for
// the person before it stops owning the desktop. The episode file has no
// expiry of its own and nothing sweeps it, so without an age rule an
// abandoned episode keeps the proactive handoff off for good and keeps
// telling every later run that a payment is still waiting.
const desktopPaymentEpisodeAbandonAfter = 2 * time.Hour

// desktopPaymentEpisodeAbandoned reports an episode that waited long enough
// to count as abandoned. Only a waiting episode can be abandoned: a closed
// one is history, not an open question.
func desktopPaymentEpisodeAbandoned(episode desktopPaymentEpisode, now time.Time) bool {
	switch episode.State {
	case desktopPaymentAwaitingUser, desktopPaymentVerifying:
	default:
		return false
	}
	if episode.UpdatedAt.IsZero() {
		return true
	}
	return !now.Before(episode.UpdatedAt.Add(desktopPaymentEpisodeAbandonAfter))
}

type desktopPaymentUserStep string

const (
	// authorization means the person only has to approve the bot's commit in
	// chat. No payment has happened merely because that answer arrived.
	desktopPaymentStepAuthorization desktopPaymentUserStep = "authorization"
	// manual means the person must perform the payment or verification on the
	// desktop. Only an explicit hand-back, or evidence that the desktop is no
	// longer human-held, may move this kind of episode into verification.
	desktopPaymentStepManual desktopPaymentUserStep = "manual"
)

type desktopPaymentEpisode struct {
	State           desktopPaymentEpisodeState `json:"state"`
	UserStep        desktopPaymentUserStep     `json:"user_step,omitempty"`
	OriginRunID     string                     `json:"origin_run_id,omitempty"`
	ContinuationRun string                     `json:"continuation_run_id,omitempty"`
	Confirmation    string                     `json:"confirmation,omitempty"`
	ApprovalHash    string                     `json:"approval_hash,omitempty"`
	ApprovalID      string                     `json:"approval_id,omitempty"`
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
	case desktopPaymentAwaitingUser, desktopPaymentVerifying, desktopPaymentSucceeded, desktopPaymentFailed, desktopPaymentUnverified, desktopPaymentCanceled:
	default:
		return desktopPaymentEpisode{}, false
	}
	if episode.UpdatedAt.IsZero() {
		return desktopPaymentEpisode{}, false
	}
	// An episode nobody answered for long enough has stopped owning the
	// desktop. It is read as absent: the proactive handoff may fire again,
	// a later run is not told a payment is still waiting, and a fresh
	// commit decision may open a new episode.
	if desktopPaymentEpisodeAbandoned(episode, time.Now()) {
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

// desktopBeginManualPaymentEpisode writes or rewrites the awaiting episode as
// a manual desktop-payment step. Unlike the passive begin it also replaces a
// stale awaiting episode: a payment boundary never asks for the typed
// bot-click authorization, so an earlier authorization episode on the same
// surface was the wrong mode, and leaving it would keep the hand-back
// inference treating the person's return as a chat answer.
func desktopBeginManualPaymentEpisode(scope agentruntime.Scope) {
	desktopPaymentEpisodeMu.Lock()
	defer desktopPaymentEpisodeMu.Unlock()
	episode, ok := desktopPaymentEpisodeFor(scope)
	runID := strings.TrimSpace(scope.RunID)
	evidence := ""
	if ok {
		switch episode.State {
		case desktopPaymentAwaitingUser:
			if episode.UserStep != desktopPaymentStepAuthorization {
				return
			}
		case desktopPaymentVerifying:
			// The payment never completed: the page still asks for the
			// money. Verification has no evidence to protect, and leaving
			// the episode verifying would make the hand-back inference
			// treat the person's SECOND return as a chat answer — the
			// verification would never move forward and the person would
			// be asked to pay again by a run that cannot see why.
			evidence = episode.Evidence
		default:
			// A terminal episode is history. It is not rewritten here.
			return
		}
	}
	desktopStorePaymentEpisode(scope, desktopPaymentEpisode{
		State:       desktopPaymentAwaitingUser,
		UserStep:    desktopPaymentStepManual,
		OriginRunID: runID,
		Evidence:    evidence,
	})
}

func desktopWritePaymentEpisode(scope agentruntime.Scope, restart bool) {
	desktopPaymentEpisodeMu.Lock()
	defer desktopPaymentEpisodeMu.Unlock()
	_, ok := desktopPaymentEpisodeFor(scope)
	runID := strings.TrimSpace(scope.RunID)
	if !restart && ok {
		return
	}
	step := desktopPaymentStepManual
	if restart {
		step = desktopPaymentStepAuthorization
	}
	desktopStorePaymentEpisode(scope, desktopPaymentEpisode{
		State:       desktopPaymentAwaitingUser,
		UserStep:    step,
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

// desktopPaymentCancelMessage is the explicit negative checkout answer. It is
// deliberately exact or tightly prefixed: a sentence that merely mentions a
// cancellation ("看看能不能取消") is not a control event.
func desktopPaymentCancelMessage(content string) bool {
	content = strings.ToLower(strings.TrimSpace(content))
	content = strings.TrimRight(content, "。.!！")
	content = strings.Join(strings.Fields(content), " ")
	switch content {
	case "取消", "取消支付", "取消付款", "取消下单", "取消订单", "不买了", "cancel", "cancel payment", "cancel order":
		return true
	}
	for _, prefix := range []string{"取消支付，", "取消支付,", "取消付款，", "取消付款,", "取消下单，", "取消下单,", "不买了，", "不买了,"} {
		if strings.HasPrefix(content, prefix) {
			return true
		}
	}
	return false
}

// desktopCancelPaymentEpisode is the awaiting_user → canceled transition.
// It clears any unconsumed amount confirmation so cancel cannot leave a live
// spending capability behind for a later page. The cancellation run owns the
// terminal episode only for that turn; a genuinely new purchase in a later
// turn can still start a fresh episode.
func desktopCancelPaymentEpisode(scope agentruntime.Scope) bool {
	desktopPaymentEpisodeMu.Lock()
	defer desktopPaymentEpisodeMu.Unlock()
	episode, ok := desktopPaymentEpisodeFor(scope)
	runID := strings.TrimSpace(scope.RunID)
	if !ok || episode.State != desktopPaymentAwaitingUser || runID == "" {
		return false
	}
	episode.State = desktopPaymentCanceled
	episode.UserStep = ""
	episode.ContinuationRun = runID
	episode.Confirmation = "person canceled payment"
	episode.Evidence = ""
	browser.ClearCheckoutConfirmation(desktopCheckoutOwner(scope))
	desktopStorePaymentEpisode(scope, episode)
	return true
}

func desktopPaymentCommitCanceled(scope agentruntime.Scope) bool {
	episode, ok := desktopPaymentEpisodeFor(scope)
	return ok && episode.State == desktopPaymentCanceled && episode.ContinuationRun == strings.TrimSpace(scope.RunID)
}

// desktopNotePaymentApproval pins the exact informed checkout question and
// its one-time ticket to the awaiting episode. The later amount confirmation
// is spendable only against both bindings.
func desktopNotePaymentApproval(scope agentruntime.Scope, question, approvalID string) {
	hash := browser.CheckoutQuestionFingerprint(question)
	if hash == "" && strings.TrimSpace(approvalID) == "" {
		return
	}
	desktopPaymentEpisodeMu.Lock()
	defer desktopPaymentEpisodeMu.Unlock()
	episode, ok := desktopPaymentEpisodeFor(scope)
	if !ok || episode.State != desktopPaymentAwaitingUser || episode.OriginRunID != strings.TrimSpace(scope.RunID) {
		return
	}
	episode.ApprovalHash = hash
	episode.ApprovalID = strings.TrimSpace(approvalID)
	desktopStorePaymentEpisode(scope, episode)
}

func desktopPaymentApprovalHash(scope agentruntime.Scope) string {
	episode, ok := desktopPaymentEpisodeFor(scope)
	if !ok || episode.State != desktopPaymentAwaitingUser {
		return ""
	}
	return strings.TrimSpace(episode.ApprovalHash)
}

func desktopPaymentApprovalID(scope agentruntime.Scope) string {
	episode, ok := desktopPaymentEpisodeFor(scope)
	if !ok || episode.State != desktopPaymentAwaitingUser {
		return ""
	}
	return strings.TrimSpace(episode.ApprovalID)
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

// desktopPaymentAwaitingManualAction reports an awaiting episode whose user
// step is a manual desktop payment/verification. Episodes written before the
// user-step split have no mode; treating them as manual is conservative
// because they can only move forward on explicit completion evidence.
func desktopPaymentAwaitingManualAction(scope agentruntime.Scope) bool {
	episode, ok := desktopPaymentEpisodeFor(scope)
	return ok && episode.State == desktopPaymentAwaitingUser && episode.UserStep != desktopPaymentStepAuthorization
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
	switch {
	case episode.State == desktopPaymentVerifying && episode.ContinuationRun == runID:
		// The owning verification run closes its own episode.
	case episode.State == desktopPaymentAwaitingUser:
		// Mechanical terminal evidence while the episode still awaits the
		// person closes it too. The hand-back protocol chain (button label,
		// takeover-end reaching the display, the desktop no longer held) is
		// fragile exactly when the person pays on a phone or hands back by
		// typing chat text; the success page in the bot's own active tab is
		// far stronger evidence than any of those control events.
		// (JD bot1 run_83dbd165, 2026-12-03: paid and handed back, but the
		// takeover flag never cleared, verification never ran, and the bot
		// re-asked for a takeover instead of reporting the result.)
		// The success page has to belong to this episode: another run's
		// 「支付成功」 may be an older order's page. That check is not made
		// here on purpose: the honest path (the person paid, the hand-back
		// chain did not close) needs exactly this evidence from whichever
		// run noticed it, and the run that owns the episode is often not the
		// one still looking at the page. An older order's success page closing
		// a newer episode is still an open design problem; it is not fixed by
		// narrowing this branch.
	default:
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
	case episode.State == desktopPaymentCanceled && episode.ContinuationRun == runID:
		return "The person explicitly canceled this payment. Do not submit the order, pay, or pick another product in this run; finish by reporting that the purchase was canceled."
	case episode.State != desktopPaymentCanceled && episode.ContinuationRun != "" && episode.ContinuationRun == runID:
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
			return "PAYMENT STATE (kept outside the desktop): the person has already confirmed payment and handed the desktop back; this continuation is the verification phase of that payment episode. First verify the result on the already open page: wait or refresh if needed, read the order page or action=shop_readback, and mechanically核对订单号、商品明细、数量、收货地址、实付金额和支付/发货状态. The desktop may have slept while waiting: the cashier page does not survive that, and even a restored one expires after about 30 minutes — neither means the order is gone. The order itself lives on the shop's server: if the payment page is missing, blank, expired, or the browser reopened to something else, navigate to the shop's order center (for JD: i.jd.com or order.jd.com, the 我的订单 list; never re-order) and read that order's status there. A 待付款 order there means the person did not finish paying: report 支付结果未能核验 with the unpaid state instead of claiming success, and do not pay it yourself. Then finish with an explicit 购物成功/购物失败/支付结果未能核验 report. Do not search or buy again, do not hand the same payment step back again, and do not treat a residual payment_confirm flag as a new episode. Only a fresh submit-order/pay click opens a new confirmation episode. "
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
	case desktopPaymentCanceled:
		if episode.ContinuationRun == runID {
			return "PAYMENT STATE (kept outside the desktop): the person explicitly canceled this payment episode. Do not submit, pay, or restart the purchase in this cancellation run; finish by reporting the cancellation. "
		}
		return "PAYMENT STATE (kept outside the desktop): the latest payment episode was canceled by the person. A new purchase must be a fresh user request and a fresh confirmation episode. "
	}
	return ""
}
