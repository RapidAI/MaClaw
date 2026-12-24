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

// desktopPaymentHandBackClaimTTL is the lease of a hub pre-claim. The
// continuation binds its run within seconds of being posted, so an unadopted
// claim older than this means the winning continuation never started (a
// crash or restart between the post and the run, or a release that never
// arrived). The claim then lapses instead of holding the episode hostage
// until the two-hour episode abandonment: the next hand-back signal may
// claim again, and a recovery turn may adopt the verification.
const desktopPaymentHandBackClaimTTL = 3 * time.Minute

// desktopPaymentHandBackClaimExpired reports a pre-claimed verification that
// no run ever bound. An adopted claim (ContinuationRun set) is not covered:
// the owning run may legitimately verify for minutes, and recovery from its
// crash is the adoption path, not a fresh claim.
func desktopPaymentHandBackClaimExpired(episode desktopPaymentEpisode, now time.Time) bool {
	return episode.State == desktopPaymentVerifying &&
		episode.HandBackClaim != "" &&
		episode.ContinuationRun == "" &&
		!episode.UpdatedAt.IsZero() &&
		!now.Before(episode.UpdatedAt.Add(desktopPaymentHandBackClaimTTL))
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
	HandBackClaim   string                     `json:"handback_claim,omitempty"`
	ApprovalHash    string                     `json:"approval_hash,omitempty"`
	ApprovalID      string                     `json:"approval_id,omitempty"`
	Evidence        string                     `json:"evidence,omitempty"`
	// Items is what this payment was for. The episode is the only state
	// that survives the hand-back run boundary, so the verification run
	// needs the product here to pick this purchase's order out of an
	// account's order list.
	Items     []desktopPaymentEpisodeItem `json:"items,omitempty"`
	CreatedAt time.Time                   `json:"created_at"`
	UpdatedAt time.Time                   `json:"updated_at"`
}

// desktopPaymentEpisodeItem is the product a payment episode was made for.
type desktopPaymentEpisodeItem struct {
	Title string `json:"title"`
	Price string `json:"price,omitempty"`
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
	// What this payment was for is recorded while the run that bought it
	// still knows it. A later transition (the hand-back, the settlement)
	// carries no product of its own and must not erase what is there.
	if len(episode.Items) == 0 {
		if items := desktopEpisodePurchaseItems(runID); len(items) > 0 {
			episode.Items = items
		}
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

// desktopEpisodePurchaseItems is what the run had committed when the
// payment step was opened: the products it bought, with their prices.
func desktopEpisodePurchaseItems(runID string) []desktopPaymentEpisodeItem {
	list := desktopBoughtExpectations(desktopPurchaseExpectations(runID))
	out := make([]desktopPaymentEpisodeItem, 0, len(list))
	for _, exp := range list {
		title := desktopCompactShoppingText(exp.Title)
		if !desktopLooksLikeProductTitle(title) {
			continue
		}
		out = append(out, desktopPaymentEpisodeItem{Title: title, Price: strings.TrimSpace(exp.Price)})
	}
	return out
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
	if ok {
		switch episode.State {
		case desktopPaymentAwaitingUser:
			if episode.UserStep != desktopPaymentStepAuthorization {
				return
			}
		case desktopPaymentVerifying:
			// Verifying is already the post-hand-back state. Residual cashier
			// chrome is the evidence surface verification must read, not proof
			// that the payment step has to be handed back again.
			return
		default:
			// A terminal episode from this run (or a passive revisit with no
			// new purchase in this run) is history and is not rewritten here.
			// When a brand-new shopping run has actively picked/bought a
			// product, start a fresh awaiting_user manual episode so
			// handoff-keepalive keeps the takeover alive and hand-back enters
			// post-payment verification cleanly.
			if runID == "" || runID == episode.OriginRunID || runID == episode.ContinuationRun ||
				len(desktopPurchaseExpectationList(runID)) == 0 {
				return
			}
		}
	}
	desktopStorePaymentEpisode(scope, desktopPaymentEpisode{
		State:       desktopPaymentAwaitingUser,
		UserStep:    desktopPaymentStepManual,
		OriginRunID: runID,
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

// desktopMarkPaymentHandBack is the awaiting_user → verifying transition and
// therefore the episode-level single-flight token for hand-back signals. It
// returns true only for the run that owns the transition. A signal that finds
// the episode already owned by a different verification run is a duplicate:
// callers must not end a takeover or spawn another continuation for it.
func desktopMarkPaymentHandBack(scope agentruntime.Scope) bool {
	desktopPaymentEpisodeMu.Lock()
	defer desktopPaymentEpisodeMu.Unlock()
	episode, ok := desktopPaymentEpisodeFor(scope)
	runID := strings.TrimSpace(scope.RunID)
	if !ok || runID == "" {
		return false
	}
	if episode.State != desktopPaymentAwaitingUser {
		return episode.State == desktopPaymentVerifying && episode.ContinuationRun == runID
	}
	episode.State = desktopPaymentVerifying
	episode.ContinuationRun = runID
	episode.HandBackClaim = ""
	episode.Confirmation = "desktop hand-back"
	episode.Evidence = ""
	// Verification is the same business transaction in a new runtime run. It
	// inherits the order/payment commitment so an order-success page is owned
	// evidence and the finish path can mechanically summarize what was bought.
	browser.NoteRunCheckoutCommit(episode.ContinuationRun)
	desktopStorePaymentEpisode(scope, episode)
	return true
}

// desktopRewindPaymentHandBack undoes a hand-back transition owned by this
// run when the physical takeover-end that had to follow it failed before any
// verification work ran. It is not a second lifecycle transition available to
// callers generally: only the owning run, before evidence/closure, may rewind
// so the next action can retry the hand-back cleanly.
func desktopRewindPaymentHandBack(scope agentruntime.Scope) bool {
	runID := strings.TrimSpace(scope.RunID)
	if runID == "" {
		return false
	}
	desktopPaymentEpisodeMu.Lock()
	defer desktopPaymentEpisodeMu.Unlock()
	episode, ok := desktopPaymentEpisodeFor(scope)
	if !ok || episode.State != desktopPaymentVerifying || episode.ContinuationRun != runID || episode.Evidence != "" {
		return false
	}
	episode.State = desktopPaymentAwaitingUser
	episode.ContinuationRun = ""
	episode.HandBackClaim = ""
	episode.Confirmation = ""
	browser.ClearRunCheckoutCommit(runID)
	desktopStorePaymentEpisode(scope, episode)
	return true
}

// desktopPaymentEpisodeActive reports the non-terminal part of the payment
// lifecycle. It is intentionally narrower than episode existence: terminal
// history must not block an unrelated login/captcha hand-back on the same
// desktop.
func desktopPaymentEpisodeActive(scope agentruntime.Scope) bool {
	episode, ok := desktopPaymentEpisodeFor(scope)
	return ok && (episode.State == desktopPaymentAwaitingUser || episode.State == desktopPaymentVerifying)
}

// desktopClaimPaymentHandBack atomically claims the awaiting_user → verifying
// transition before a hand-back continuation is spawned. The claim is keyed by
// the continuation's stable client message id, so retrying the same hub action
// is idempotent while a different hand-back fan-in path loses. Because the
// transition itself is the token, a typed-chat/inference hand-back that got
// there first also defeats later button/supervisor claims.
func desktopClaimPaymentHandBack(scope agentruntime.Scope, claim string) (claimed bool, episodeExists bool) {
	claim = strings.TrimSpace(claim)
	desktopPaymentEpisodeMu.Lock()
	defer desktopPaymentEpisodeMu.Unlock()
	episode, ok := desktopPaymentEpisodeFor(scope)
	if !ok {
		return false, false
	}
	if claim == "" {
		return false, true
	}
	switch episode.State {
	case desktopPaymentAwaitingUser:
		episode.State = desktopPaymentVerifying
		episode.ContinuationRun = ""
		episode.HandBackClaim = claim
		episode.Confirmation = "desktop hand-back"
		episode.Evidence = ""
		desktopStorePaymentEpisode(scope, episode)
		return true, true
	case desktopPaymentVerifying:
		if desktopPaymentHandBackClaimExpired(episode, time.Now()) {
			episode.HandBackClaim = claim
			episode.Confirmation = "desktop hand-back"
			episode.Evidence = ""
			desktopStorePaymentEpisode(scope, episode)
			return true, true
		}
		return episode.HandBackClaim != "" && episode.HandBackClaim == claim, true
	default:
		// Terminal history is not an active hand-back episode: it never
		// expires from the ledger, so treating it as one would swallow every
		// later non-payment hand-back on this desktop (a login, a captcha)
		// as a payment duplicate forever.
		return false, false
	}
}

// desktopReleasePaymentHandBackClaim rolls back a pre-claim whose continuation
// never reached MaClawSrv. It is deliberately narrow: once any run has adopted
// the episode the claim is no longer Hub's to withdraw.
func desktopReleasePaymentHandBackClaim(scope agentruntime.Scope, claim string) bool {
	claim = strings.TrimSpace(claim)
	if claim == "" {
		return false
	}
	desktopPaymentEpisodeMu.Lock()
	defer desktopPaymentEpisodeMu.Unlock()
	episode, ok := desktopPaymentEpisodeFor(scope)
	if !ok || episode.State != desktopPaymentVerifying || episode.HandBackClaim != claim || episode.ContinuationRun != "" {
		return false
	}
	episode.State = desktopPaymentAwaitingUser
	episode.HandBackClaim = ""
	episode.Confirmation = ""
	desktopStorePaymentEpisode(scope, episode)
	return true
}

// desktopAdoptPaymentHandBackClaim binds a pre-claimed verification episode to
// the runtime run that actually started. The hub claims the transition before
// spawning because that is the only point where duplicate fan-in can be
// refused; the run then adopts ownership through the same immutable claim key.
func desktopAdoptPaymentHandBackClaim(scope agentruntime.Scope, claim string) bool {
	claim = strings.TrimSpace(claim)
	runID := strings.TrimSpace(scope.RunID)
	if claim == "" || runID == "" {
		return false
	}
	desktopPaymentEpisodeMu.Lock()
	defer desktopPaymentEpisodeMu.Unlock()
	episode, ok := desktopPaymentEpisodeFor(scope)
	if !ok || episode.State != desktopPaymentVerifying || episode.HandBackClaim != claim {
		return false
	}
	if episode.ContinuationRun == runID {
		return true
	}
	if episode.ContinuationRun != "" {
		return false
	}
	episode.ContinuationRun = runID
	browser.NoteRunCheckoutCommit(runID)
	desktopStorePaymentEpisode(scope, episode)
	return true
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
		// Verification is already the post-confirmation/hand-back state. A
		// late typed amount answer from another fan-in path is stale control
		// input, not a new business transaction, and must not seize ownership.
		return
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
	// A hub pre-claim is an ownership fence until the claimed run binds itself
	// to the episode. A racing duplicate continuation must not adopt the
	// episode merely because prompt construction runs before the winner.
	if episode.HandBackClaim != "" && episode.ContinuationRun == "" && !desktopPaymentHandBackClaimExpired(episode, time.Now()) {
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
	// The episode is terminal: the handoff scene (protective takeover,
	// banner, keepalive wait) has outlived its reason. End it here from the
	// episode's own authority rather than relying on the hand-back control
	// chain alone — that chain is point-in-time and lossy, and a scene left
	// standing reads as "still waiting for you" after everything is done.
	desktopReleasePaymentHandoffScene(scope)
}

// desktopObservePaymentReadback is the typed evidence channel for
// action=shop_readback. The model-facing serialization of that readback is
// deliberately not evidence: a verification fact must come from the host's
// structured browser observation, not from text the action happened to print.
func desktopObservePaymentReadback(scope agentruntime.Scope, rb browser.ShopReadback) {
	if state := desktopPaymentReadbackEvidence(rb); state != "" {
		desktopClosePaymentEpisode(scope, state, "shop_readback payment_status")
		return
	}
	// Site-agnostic semantic fallback: new shopping sites use status wordings
	// outside the fixed vocabulary (e.g. "Order placed", "买家已付款", "商家已接单").
	// Only invoke when an episode is actively awaiting/verifying and the
	// readback is scoped to a single order with status/order evidence.
	if !desktopOrderScopedReadback(rb) {
		return
	}
	if strings.TrimSpace(rb.PaymentStatus) == "" && len(rb.OrderIDs) == 0 && !desktopOrderReadbackHasOrderStatus(rb) {
		return
	}
	episode, ok := desktopPaymentEpisodeFor(scope)
	if !ok {
		return
	}
	runID := strings.TrimSpace(scope.RunID)
	active := (episode.State == desktopPaymentVerifying && episode.ContinuationRun == runID) ||
		episode.State == desktopPaymentAwaitingUser
	if !active {
		return
	}
	if state, ok := desktopClassifyOrderPaymentStatus(scope, rb); ok && state != "" {
		desktopClosePaymentEpisode(scope, state, "shop_readback semantic payment_status")
	}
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
	runID = strings.TrimSpace(runID)
	desktopPaymentEpisodeMu.Lock()
	episode, key, ok := desktopPaymentEpisodeForRun(runID)
	if !ok || episode.State != desktopPaymentVerifying || episode.ContinuationRun != runID {
		desktopPaymentEpisodeMu.Unlock()
		return episode, false
	}
	episode.State = desktopPaymentUnverified
	episode.Evidence = "verification run ended without order/payment evidence"
	desktopStorePaymentEpisodeForKey(key, runID, episode)
	desktopPaymentEpisodeMu.Unlock()
	// The episode is terminal, so the handoff scene that exists for it must
	// end here too, exactly as desktopClosePaymentEpisode does on mechanical
	// evidence. Without this the payment_confirm takeover outlives the
	// unverified settlement and blocks the next turn's first step (JD bot2
	// run_138 settled 07:37:51, run_e93 opened 07:41:41 only to bounce off
	// the stale takeover into a timeout loop).
	if scope, ok := desktopRunScopeForID(runID); ok {
		desktopReleasePaymentHandoffScene(scope)
	}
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
	runID := strings.TrimSpace(scope.RunID)
	if status, seen := desktopScreenPaymentSuccessSeen(runID); seen {
		return "This run's screen already showed payment success (「" + status + "」). Do not buy, checkout, or submit again — navigate to the order list if you need the order number, then summarize the completed purchase for the user."
	}
	episode, ok := desktopPaymentEpisodeFor(scope)
	if !ok {
		return ""
	}
	switch {
	case episode.State == desktopPaymentCanceled && episode.ContinuationRun == runID:
		return "The person explicitly canceled this payment. Do not submit the order, pay, or pick another product in this run; finish by reporting that the purchase was canceled."
	case episode.State != desktopPaymentCanceled && episode.ContinuationRun != "" && episode.ContinuationRun == runID:
		if desktopAutoPayActive(scope) {
			return ""
		}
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
			return "PAYMENT STATE (kept outside the desktop): the person has already confirmed payment and handed the desktop back; this continuation is the verification phase of that payment episode. First verify the result on the already open page: wait or refresh if needed, call action=shop_readback on the order page (prefer action=shop_readback over bash/OCR loops so the host records mechanical evidence), and mechanically核对订单号、商品明细、数量、收货地址、实付金额和支付/发货状态. The desktop may have slept while waiting: the cashier page does not survive that, and even a restored one expires after about 30 minutes — neither means the order is gone. The order itself lives on the shop's server: if the payment page is missing, blank, expired, or the browser reopened to something else, navigate to the shop's order center (for JD: i.jd.com or order.jd.com, the 我的订单 list; never re-order) and call action=shop_readback there. A 待付款 order there means the person did not finish paying: report 支付结果未能核验 with the unpaid state instead of claiming success, and do not pay it yourself. Then finish with an explicit 购物成功/购物失败/支付结果未能核验 report. Do not search or buy again, do not hand the same payment step back again, and do not treat a residual payment_confirm flag as a new episode. Only a fresh submit-order/pay click opens a new confirmation episode. "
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
