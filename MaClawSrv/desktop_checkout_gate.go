package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/browser"
	"github.com/RapidAI/CodeClaw/corelib/desktop/computeruse"
)

// desktopReadCheckoutPage is the live page. Tests replace it.
var desktopReadCheckoutPage = func(session *browser.BrowserAgentSession) browser.CheckoutPage {
	if session == nil {
		return browser.CheckoutPage{}
	}
	return session.ReadCheckoutPage()
}

// desktopCheckoutElementAt is the control under a coordinate click.
// Tests replace it. Production asks the browser, then the same screen
// text a publish click already reads.
var desktopCheckoutElementAt = func(ctx context.Context, scope agentruntime.Scope, session *browser.BrowserAgentSession, display string, x, y float64) (string, string) {
	if session != nil {
		if name, text := session.ReadCheckoutElement(x, y); name != "" || text != "" {
			return name, text
		}
	}
	return desktopCheckoutOCR(ctx, scope, display, x, y)
}

// desktopCheckoutOwner is the confirmation capability owner. It is the
// person rather than the bot's ::desk::bot suffix, but an isolated bot also
// binds the capability to its own instance: two bots for the same person must
// not be able to spend one another's payment approval.
func desktopCheckoutOwner(scope agentruntime.Scope) string {
	tenantID := strings.TrimSpace(scope.TenantID)
	userID := desktopOwnerUserID(scope.UserID)
	owner := ""
	switch {
	case tenantID == "" && userID == "":
		return ""
	case tenantID == "":
		owner = userID
	case userID == "":
		owner = tenantID
	default:
		owner = tenantID + ":" + userID
	}
	if desktopIsolatedBot(scope) {
		return browser.CheckoutOwnerForInstance(owner, scope.InstanceID)
	}
	return owner
}

// desktopHoldCheckout stops a click, an Enter, or an app step whose target
// is an order-submit or payment commit until the person has confirmed.
// The same decision covers every action type, so picking app_run instead of
// click does not skip it.
func desktopHoldCheckout(ctx context.Context, scope agentruntime.Scope, session *browser.BrowserAgentSession, display, action string, args map[string]any) (desktopCheckoutApproval, bool) {
	return desktopHoldCheckoutForExecution(ctx, scope, session, display, action, args, true)
}

// desktopHoldCheckoutForExecution is the checkout gate. browserExecution is
// true only when the action will be executed through BrowserAgentSession's
// own guarded methods; OS-level desktop input must not leave a live browser
// permit behind after the gate spends the person's approval.
func desktopHoldCheckoutForExecution(ctx context.Context, scope agentruntime.Scope, session *browser.BrowserAgentSession, display, action string, args map[string]any, browserExecution bool) (desktopCheckoutApproval, bool) {
	page := desktopReadCheckoutPage(session)
	targets := desktopCheckoutTargets(ctx, scope, session, display, action, args, page)
	if len(targets) == 0 {
		// The cashier surface must not depend on the model attempting the
		// right commit action. A run that reaches the cashier and then
		// wanders through bash/screenshot rounds otherwise never triggers
		// the handoff — the page sits open with money one click away and
		// the person is never told (observed: a JD run idled 150+ bash steps
		// on the cashier page without a prompt). Any action round that sees
		// a pending cashier page hands the desktop over, as long as no
		// payment episode already owns it.
		if desktopPaymentBoundaryAwaiting(page) && desktopPaymentEpisodeQuiet(scope) {
			if desktopAutoPayActive(scope) {
				desktopNoteAutoPayCashierReady(scope.RunID)
				return desktopCheckoutApproval{}, false
			}
			return desktopCheckoutApproval{Takeover: true}, true
		}
		return desktopCheckoutApproval{}, false
	}
	pre := browser.PreselectedCartItems(scope.RunID, page.Selected)
	owner := desktopCheckoutOwner(scope)
	// Amount binding uses visible page text only. URLs and focused-control
	// names carry ids and versions that are numbers but not prices.
	pageText := strings.TrimSpace(page.Context)
	for _, target := range targets {
		if browser.IsCartAdd(target.Name, target.Text) {
			browser.NoteRunCartAdd(scope.RunID, browser.CartItemFrom(page.Context, firstCheckoutLabel(target)))
		}
		if !target.Commits() {
			continue
		}
		if desktopPaymentCommitCanceled(scope) {
			return newDesktopCheckoutApproval(target, pre, pageText), true
		}
		if err := desktopCompositeCheckoutRefusal(action, args); err != nil {
			return desktopCheckoutApproval{Refusal: err}, true
		}
		if desktopAutoPayActive(scope) {
			if session != nil && browserExecution {
				session.GrantAutoPayExecutionPermit(pageText)
			}
			browser.NoteRunCheckoutCommit(scope.RunID)
			// Do NOT call desktopMarkPaymentCommitAuthorized here: auto-pay still
			// needs to execute shop_submit (and/or a follow-up cashier click) and
			// then shop_pay; marking the payment episode as verifying prematurely
			// causes desktopPaymentBuyRefusal to block shop_submit itself.
			// desktopShopPayAction marks the payment commit authorized once the
			// password has actually been submitted.
			return desktopCheckoutApproval{}, false
		}
		if browser.CheckoutReady(owner, pageText) {
			approvalHash := desktopPaymentApprovalHash(scope)
			approvalID := desktopPaymentApprovalID(scope)
			if approvalHash == "" || approvalID == "" {
				// A confirmation without this episode's question fingerprint and
				// one-time ticket is legacy ambiguity, not a payment capability.
				// Do not spend it; ask a fresh informed question instead.
				return newDesktopCheckoutApproval(target, pre, pageText), true
			}
			var err error
			if session != nil && browserExecution {
				err = session.TakeCheckoutConfirmationForExecution(pageText, approvalHash, approvalID)
			} else {
				err = browser.TakeCheckoutConfirmationForApproval(owner, pageText, approvalHash, approvalID)
			}
			if err != nil {
				return newDesktopCheckoutApproval(target, pre, pageText), true
			}
			// The commit goes through in this run: an order-success page from
			// here on can be this run's own evidence instead of history it
			// merely walked into. The typed amount confirmation is also the
			// payment episode's transition into verification.
			browser.NoteRunCheckoutCommit(scope.RunID)
			desktopMarkPaymentCommitAuthorized(scope)
			return desktopCheckoutApproval{}, false
		}
		return newDesktopCheckoutApproval(target, pre, pageText), true
	}
	return desktopCheckoutApproval{}, false
}

func firstCheckoutLabel(target browser.CheckoutTarget) string {
	label := strings.TrimSpace(target.Name)
	if label == "" {
		label = strings.TrimSpace(target.Text)
	}
	return label
}

type desktopCheckoutApproval struct {
	Question string
	Options  []string
	Refusal  error
	// Takeover is true when the commit itself moves money on a cashier page
	// (立即支付/付款, possibly followed by a bank password, OTP or scan). That
	// step belongs to the person, so the hold becomes a desktop handoff with
	// the takeover button instead of a typed confirmation the bot would spend
	// on a click it should never perform.
	Takeover bool
}

func newDesktopCheckoutApproval(target browser.CheckoutTarget, preselected []string, pageText string) desktopCheckoutApproval {
	takeover := desktopCashierPaymentCommit(target)
	if !takeover {
		// The control label alone misses JD's in-stock order page: its red
		// control is 立即支付 ¥34.50 rather than 提交订单, and shop_submit's
		// synthetic target always says 提交订单/支付 — so a typed confirmation
		// once let the bot click 立即支付 itself (bot_23cbe66792abd6a8
		// 2026-12-03 09:46). When the page facts say the only forward action
		// moves money, the commit is the person's step no matter what the
		// action called the control.
		takeover = desktopOrderPaymentBoundary(browser.CheckoutPage{URL: target.URL, Context: target.Context})
	}
	return desktopCheckoutApproval{
		Question: browser.CheckoutConfirmQuestionForPage(firstCheckoutLabel(target), preselected, pageText),
		Options:  browser.CheckoutConfirmOptions(pageText),
		Takeover: takeover,
	}
}

// desktopCashierPaymentCommit separates creating an order (提交订单: the bot
// may click it after the typed confirmation) from moving money (立即支付/去
// payment pages: the click can demand a bank password, OTP or a scan right
// after, none of which the bot may ever see or type). The person's own step
// starts there, so the gate hands the desktop over instead of asking for a
// typed confirmation.
func desktopCashierPaymentCommit(target browser.CheckoutTarget) bool {
	if browser.IsCashierURL(target.URL) {
		return true
	}
	label := strings.ToLower(strings.TrimSpace(target.Name + " " + target.Text))
	if label == "" {
		return false
	}
	for _, verb := range []string{"立即支付", "去支付", "去付款", "确认支付", "立即付款", "pay now", "paynow"} {
		if strings.Contains(label, verb) {
			return true
		}
	}
	return false
}

// desktopCashierAwaitingPayment reports a cashier page with payment still
// pending on it. Strict on purpose: the URL must be a real cashier host —
// an order-list row with a 去支付 button is not a handoff — and success or
// closed-trade text wins over pending text, so the post-payment page does
// not re-trigger the handoff the verification continuation is reading.
func desktopCashierAwaitingPayment(page browser.CheckoutPage) bool {
	if !browser.IsCashierURL(page.URL) {
		return false
	}
	return desktopPaymentPendingText(page.Context)
}

// desktopPaymentDoneText reports terminal payment-completed or closed-trade
// text. It always outranks pending/cashier text so post-payment pages never
// re-trigger a takeover.
func desktopPaymentDoneText(text string) bool {
	for _, done := range []string{"支付成功", "付款成功", "交易成功", "交易关闭", "订单已取消"} {
		if strings.Contains(text, done) {
			return true
		}
	}
	return false
}

// desktopPaymentPendingText reports payment-still-pending text, with success
// and closed-trade text winning over it: the post-payment page keeps the
// 立即支付 wording in recomendations and must not re-trigger the handoff the
// verification continuation is reading.
func desktopPaymentPendingText(text string) bool {
	if desktopPaymentDoneText(text) {
		return false
	}
	for _, pending := range []string{"待付款", "待支付", "立即支付", "去支付", "去付款", "确认支付", "立即付款", "支付密码", "扫码支付", "pay now"} {
		if strings.Contains(strings.ToLower(text), strings.ToLower(pending)) {
			return true
		}
	}
	return false
}

// desktopCashierPanelVisible reports an open payment/cashier panel whose
// funding sources are on screen even when the bottom commit button (e.g.
// 立即支付) is clipped below the viewport. Observed on JD bot5
// (run_35dda4c4, 2026-12-23): on a 1280x800 display JD's embedded JD Pay
// modal showed 支付安全保障中 + 京东支付 + 信用卡(1910) + 其他付款方式 + ¥33.90
// while the red pay button sat just below the fold, so screen-scan judged
// boundary=false for 8 minutes until the bot scrolled it into view.
// Requires BOTH a cashier/gateway header AND a concrete payment instrument
// so ordinary product pages mentioning 白条/分期 never false-trigger.
func desktopCashierPanelVisible(text string) bool {
	if desktopPaymentDoneText(text) {
		return false
	}
	// Post-payment / fulfilled order-detail pages often display the payment
	// method used (e.g. 京东支付 / 信用卡) alongside the paid total. Exclude
	// them so viewing a past order never triggers a payment takeover.
	for _, fulfilled := range []string{"待发货", "等待发货", "已发货", "待收货", "已签收", "已完成", "订单已完成", "已支付", "已付款"} {
		if strings.Contains(text, fulfilled) {
			return false
		}
	}
	hasHeader := false
	for _, hdr := range []string{"京东支付", "支付安全保障中", "支付宝收银台", "微信收银台", "收银台", "其他付款方式", "选择支付方式", "选择付款方式", "确认付款"} {
		if strings.Contains(text, hdr) {
			hasHeader = true
			break
		}
	}
	if !hasHeader {
		return false
	}
	for _, inst := range []string{"信用卡(", "信用卡（", "储蓄卡(", "储蓄卡（", "银行卡", "更多银行卡", "钱包余额", "账户余额", "先享后付", "不分期", "京东白条", "花呗", "微信支付", "支付宝", "扫码支付", "支付密码"} {
		if strings.Contains(text, inst) {
			return true
		}
	}
	return false
}

// desktopOrderPaymentBoundary reports an order page whose only forward action
// moves money. JD's in-stock order-submit page (trade.jd.com/shopping/order/
// getOrderInfo.action) carries no 提交订单 button at all — the red control is
// 立即支付 ¥34.50, so submitting there IS paying, and it is not a cashier
// host, so the cashier check above never saw it (bot3 run_96cc4efd sat on it
// for 20+ rounds with no handoff). The facts are the readback's combination:
// a payment verb inside an order context (payable total or shipping-address
// block). An order-LIST page is excluded by its several order numbers — its
// rows carry 去支付 too, but it has no single payable total/address block and
// paying there is not this run's pending boundary.
func desktopOrderPaymentBoundary(page browser.CheckoutPage) bool {
	if browser.IsCashierURL(page.URL) {
		// Already the cashier path's job; the order-context facts of a
		// cashier page are not what distinguishes it.
		return false
	}
	return desktopPaymentBoundaryRule(page.URL, page.Context)
}

// desktopPaymentVerbPresent reports a control on the page that moves money.
func desktopPaymentVerbPresent(text string) bool {
	lower := strings.ToLower(text)
	for _, verb := range []string{"立即支付", "去支付", "去付款", "确认支付", "立即付款", "pay now", "paynow"} {
		if strings.Contains(lower, strings.ToLower(verb)) {
			return true
		}
	}
	return false
}

// desktopPaymentBoundaryRule is THE payment-boundary rule, and both probes
// read it: a payment verb, a pending requirement, a money fact on the page,
// and no order-list rows.
//
// Two rules for the same page made the verdict depend on which probe read
// it. The DOM rule demanded a LABELLED total (应付总额 ¥34.50) while the
// screen rule accepted a bare amount (¥3.50), so the same checkout could be
// a boundary to one probe and not to the other — and the page probe's
// stricter verdict then silently overruled the screen the person was
// actually looking at (JD bot5 run_bce35ab2: the scan read 待付款 +
// 立即支付 off the screen, yet the boundary was judged false and the first
// handoff never fired). One rule, one verdict, for the same text.
func desktopPaymentBoundaryRule(pageURL, text string) bool {
	text = strings.TrimSpace(text)
	if text == "" || desktopPaymentDoneText(text) {
		return false
	}
	hasPayAction := desktopPaymentPendingText(text) && desktopPaymentVerbPresent(text)
	if !hasPayAction && !desktopCashierPanelVisible(text) {
		return false
	}
	rb := browser.ParseShopPage(pageURL, text)
	// The money fact is any of the three ways a page states it: a visible
	// currency amount (a cashier panel may show a bare ¥3.50 with no label
	// next to it), a labelled payable total, or a shipping-address block.
	// Dropping any of them would judge a real payment page as "not a
	// boundary" and let the bot work the cashier unattended.
	if !desktopScreenAmountRe.MatchString(text) && rb.PayableTotal == "" && rb.Address == "" {
		return false
	}
	// An order-LIST page is excluded: its rows carry 去支付 too, but paying
	// there is not this run's pending boundary (several order numbers, no
	// single payable total or address block).
	return len(rb.OrderIDs) < 2
}

// desktopPaymentBoundaryAwaiting is the proactive handoff surface: a real
// cashier page, or an order page whose only forward action is payment.
func desktopPaymentBoundaryAwaiting(page browser.CheckoutPage) bool {
	return desktopCashierAwaitingPayment(page) || desktopOrderPaymentBoundary(page)
}

// desktopScreenAmountRe is any currency amount on screen. Screen OCR cannot
// rely on label adjacency: JD's embedded cashier panel renders a bare
// ¥3.50 with no 应付总额 label next to it, so the readback's strict
// label-plus-amount extraction misses the very boundary a human sees at a
// glance (bot5 run_bce35ab2, 2026-12-03: scan read 待付款+立即支付 off the
// screen yet boundary judged false, the first handoff never fired, the
// person paid unguided, and the re-arm then asked the stale question).
var desktopScreenAmountRe = regexp.MustCompile(`(?:[¥￥€£₩]|US\$|HK\$|NT\$|\$)\s?\d[\d,]*(?:\.\d{1,2})?`)

// desktopScreenPaymentBoundary is the boundary rule for screen-OCR text.
// It is the SAME rule the page probe reads (desktopPaymentBoundaryRule): the
// screen is what the person is looking at, so one text must produce one
// verdict, whichever probe read it.
func desktopScreenPaymentBoundary(text string) bool {
	return desktopPaymentBoundaryRule("", text)
}

// desktopReviewDwellRounds is how many consecutive action rounds the model
// may sit on an unsubmitted order-review page before the host stops waiting
// for it to take the right path and asks the person itself. glm-5.3-flash
// sat 20+ rounds on JD's review page OCR-spelunking while readback's next
// field already named shop_submit (bot3 run_96cc4efd, 2026-12-03).
const desktopReviewDwellRounds = 4

var desktopReviewDwell sync.Map // run id -> consecutive unsubmitted review-page rounds

func desktopNoteReviewDwell(runID string) int {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return 0
	}
	n, _ := desktopReviewDwell.Load(runID)
	count, _ := n.(int)
	count++
	desktopReviewDwell.Store(runID, count)
	return count
}

func desktopResetReviewDwell(runID string) {
	desktopReviewDwell.Delete(strings.TrimSpace(runID))
}

// desktopOrderReviewAwaitingSubmit reports the unsubmitted order-review page
// whose commit is 提交订单 — creating the order, not moving money, so its
// escalation is the typed confirmation rather than a takeover. Payment-verb
// pages are the takeover path above and must never become a bot-clicked
// commit through this one.
func desktopOrderReviewAwaitingSubmit(page browser.CheckoutPage) bool {
	text := page.Context
	if strings.TrimSpace(text) == "" || browser.IsCashierURL(page.URL) {
		return false
	}
	lower := strings.ToLower(text)
	for _, verb := range []string{"立即支付", "去支付", "去付款", "确认支付", "立即付款", "pay now", "paynow"} {
		if strings.Contains(lower, strings.ToLower(verb)) {
			return false
		}
	}
	rb := browser.ParseShopPage(page.URL, text)
	if rb.Kind != "review" || !rb.SubmitControl {
		return false
	}
	switch rb.PaymentStatus {
	case "支付成功", "待发货", "下单成功", "订单已取消", "支付失败":
		return false
	}
	return true
}

// desktopAttachedBrowserSession is the browser already bound to this
// desktop, without attaching one: the proactive payment check runs on every
// action round, and attaching (which raises Chromium) is a side effect a
// bash round must not cause.
func desktopAttachedBrowserSession(scope agentruntime.Scope) *browser.BrowserAgentSession {
	userKey, err := desktopUserKey(scope)
	if err != nil {
		return nil
	}
	binding := desktopBindingFor(userKey)
	if binding == nil {
		return nil
	}
	binding.mu.Lock()
	session := binding.session
	binding.mu.Unlock()
	if session == nil || !desktopSessionConnected(session) {
		return nil
	}
	return session
}

// desktopProactivePaymentHold evaluates the payment boundary once per action
// round, before the action itself is examined. It exists because the commit
// gate only runs for browser/app actions: a model that falls into a bash
// OCR-spelunking loop never reaches it, and the cashier handoff stayed
// unfired for 150+ steps in the observed JD runs. Payment movement is never
// the bot's click, so any round that sees the boundary with no payment
// episode owning it hands the desktop over; a review page the model dwells
// on without submitting escalates to the typed confirmation question.
func desktopProactivePaymentHold(ctx context.Context, scope agentruntime.Scope) (desktopCheckoutApproval, bool) {
	page := desktopReadCheckoutPage(desktopAttachedBrowserSession(scope))
	hasPage := strings.TrimSpace(page.Context) != ""
	if !hasPage && !desktopSystemDialogHasScreen(scope) {
		return desktopCheckoutApproval{}, false
	}
	// Mechanical terminal evidence closes the episode whichever run observes
	// it and whether or not the model ever calls shop_readback: the person
	// pays with their own hands on their own channels, so host perception of
	// the outcome must not depend on the model choosing the verification
	// action. This runs before the quiet check because awaiting/verifying
	// episodes are exactly the ones the evidence closes.
	if hasPage {
		rb := browser.ParseShopPage(page.URL, page.Context)
		runID := strings.TrimSpace(scope.RunID)
		ep, hasEp := desktopPaymentEpisodeFor(scope)
		epState := ""
		if hasEp {
			epState = string(ep.State)
		}
		pageSig := desktopProactivePageSig(epState, page.URL, page.Context)
		samePage := runID != "" && desktopProactivePageAlreadyScanned(runID, pageSig)
		if !samePage {
			if hasEp && ep.State == desktopPaymentVerifying && ep.ContinuationRun == runID {
				rb = desktopNarrowOrderListToPurchase(scope, rb)
			}
			if state := desktopPaymentReadbackEvidence(rb); state != "" {
				desktopClosePaymentEpisode(scope, state, "proactive page scan payment_status")
				desktopNoteOrderReadback(scope, rb)
			} else {
				desktopObservePaymentReadback(scope, rb)
				if (!hasEp || ep.State != desktopPaymentSucceeded) {
					if after, ok := desktopPaymentEpisodeFor(scope); ok && after.State == desktopPaymentSucceeded {
						desktopNoteOrderReadback(scope, rb)
					}
				}
			}
			if runID != "" {
				desktopRememberProactivePageScan(runID, pageSig)
			}
		}
	}
	// Screen OCR/screenshot is the ground-truth net under the CDP scan: the
	// checkout can escape the attached tab into another window or an unmanaged
	// browser instance (JD bot5 run_2ea3168e, 2026-12-03), and then every
	// CDP guard is blind while the payment page fills the screen.
	screenText, screenPNG := desktopScreenScanCapture(ctx, scope)
	screenBoundary := false
	scanStatus := ""
	if strings.TrimSpace(screenText) != "" || len(screenPNG) > 0 {
		// LLM-first semantic classification: site- and language-agnostic
		// across any shopping platform or cashier UI. Cached per capture
		// timestamp so it runs at most once per fresh screen capture.
		if verdict := desktopScreenVisionVerdict(ctx, scope, screenText, screenPNG); verdict.OK {
			log.Printf("[screen-scan] llm-primary run=%s waiting=%v success=%v failed=%v sysdialog=%v",
				scope.RunID, verdict.Waiting, verdict.Success, verdict.Failed, verdict.SystemDialog)
			switch {
			case verdict.Success:
				scanStatus = "支付成功"
			case verdict.Failed:
				scanStatus = "支付失败"
			case verdict.Waiting:
				screenBoundary = true
			}
		} else if strings.TrimSpace(screenText) != "" {
			// Deterministic fallback when no LLM config is available (e.g.
			// unit tests) or the classifier call transiently failed.
			scanStatus = browser.ParseShopPage("", screenText).PaymentStatus
			screenBoundary = desktopScreenPaymentBoundary(screenText)
			log.Printf("[screen-scan] fallback run=%s text_len=%d payment_status=%q boundary=%v", scope.RunID, len(screenText), scanStatus, screenBoundary)
		}
	}
	if scanStatus != "" {
		desktopClosePaymentEpisode(scope, desktopPaymentReadbackEvidence(browser.ShopReadback{PaymentStatus: scanStatus}), "proactive screen scan payment_status")
		desktopRecordScreenPaymentNote(scope.RunID, scanStatus, screenText)
	}
	boundary := (hasPage && desktopPaymentBoundaryAwaiting(page)) || screenBoundary
	if desktopAutoPayActive(scope) {
		// Auto-pay was explicitly authorized for this shopping intent or
		// scheduled task: do not force a human takeover or review-dwell pause.
		// Terminal payment evidence above still closes the episode cleanly.
		// When the cashier/payment modal is already open, note it so the model
		// immediately calls shop_submit / shop_pay instead of idling on bash/OCR.
		if boundary {
			desktopNoteAutoPayCashierReady(scope.RunID)
		}
		desktopResetReviewDwell(scope.RunID)
		return desktopCheckoutApproval{}, false
	}
	if !desktopPaymentEpisodeQuiet(scope) {
		// The awaiting-manual suppression covers a person MID-takeover. When
		// they leave without paying — no success evidence above, the boundary
		// still up — the episode is stale: the run resumed and every round
		// the bot works the payment page freely while never re-prompting
		// (bot2 2026-12-03 13:48 takeover → user fiddled and left → 13:51
		// resume → the 立即支付 ¥54.92 page never re-asked). Re-arm the
		// handoff once the episode is past the verification grace and the
		// person is demonstrably gone.
		if boundary && desktopAbandonedManualTakeover(scope) {
			desktopResetReviewDwell(scope.RunID)
			return desktopCheckoutApproval{Takeover: true}, true
		}
		return desktopCheckoutApproval{}, false
	}
	if boundary {
		desktopResetReviewDwell(scope.RunID)
		return desktopCheckoutApproval{Takeover: true}, true
	}
	if hasPage && desktopOrderReviewAwaitingSubmit(page) {
		if desktopNoteReviewDwell(scope.RunID) >= desktopReviewDwellRounds {
			desktopResetReviewDwell(scope.RunID)
			target := browser.CheckoutTarget{
				Name: "提交订单", Context: page.Context, URL: page.URL, Submits: true,
			}
			pre := browser.PreselectedCartItems(scope.RunID, page.Selected)
			return newDesktopCheckoutApproval(target, pre, strings.TrimSpace(page.Context)), true
		}
		return desktopCheckoutApproval{}, false
	}
	desktopResetReviewDwell(scope.RunID)
	return desktopCheckoutApproval{}, false
}

// desktopPaymentEpisodeQuiet reports that no payment episode already owns
// the cashier surface: not awaiting the person's hand-back, not being
// verified, and not canceled. Firing again in those states would either
// duplicate the open handoff or steal the verification continuation's page.
// desktopTakeoverRearmGrace is how long an awaiting-manual episode must sit
// before an abandoned takeover may re-prompt. The successful path — pay, hand
// back, verify — reaches its evidence scan within a minute or two of the
// handoff, so a re-prompt inside the grace would interrupt honest
// verification; past it, a still-open boundary means the payment simply did
// not happen. The episode's UpdatedAt refreshes on every re-prompt, so the
// cadence is at most one prompt per grace window.
const desktopTakeoverRearmGrace = 3 * time.Minute

// desktopAbandonedManualTakeover reports an awaiting-manual episode whose
// takeover never happened: the episode is past the verification grace. The
// person-presence question does not need answering — while the takeover ask
// is open the run is suspended, so the mere fact that this round executes
// means the person answered or auto-resumed by leaving; either way the bot
// is active again and must not work the payment page unchallenged. The grace
// protects the honest path: pay, hand back, verify — the success evidence
// scan closes the episode long before it expires.
func desktopAbandonedManualTakeover(scope agentruntime.Scope) bool {
	episode, ok := desktopPaymentEpisodeFor(scope)
	if !ok || episode.State != desktopPaymentAwaitingUser || episode.UserStep != desktopPaymentStepManual {
		return false
	}
	return time.Since(episode.UpdatedAt) >= desktopTakeoverRearmGrace
}

// desktopPaymentAskOnCooldown reports that the person was asked for this
// payment moments ago and that ask is still open. The proactive path has had
// this grace window for a long time; the page-flag path had none, so every
// run that saw the payment page asked again for one step.
func desktopPaymentAskOnCooldown(scope agentruntime.Scope) bool {
	episode, ok := desktopPaymentEpisodeFor(scope)
	if !ok || episode.State != desktopPaymentAwaitingUser {
		return false
	}
	return time.Since(episode.UpdatedAt) < desktopTakeoverRearmGrace
}

func desktopPaymentEpisodeQuiet(scope agentruntime.Scope) bool {
	if desktopPaymentVerificationOpen(scope) || desktopPaymentCommitCanceled(scope) {
		return false
	}
	episode, ok := desktopPaymentEpisodeFor(scope)
	if !ok {
		return true
	}
	switch episode.State {
	case desktopPaymentAwaitingUser, desktopPaymentVerifying:
		return false
	}
	return true
}

func desktopCheckoutPause(scope agentruntime.Scope, approval desktopCheckoutApproval) (string, error) {
	if approval.Refusal != nil {
		return "", approval.Refusal
	}
	if desktopPaymentCommitCanceled(scope) {
		desktopNoteRunBlocker(scope.RunID, "payment_canceled")
		return "", errDesktopCheckoutCanceled
	}
	if desktopUnattended(scope.InstanceID) {
		return "", errDesktopCheckoutUnattended
	}
	// The person just changed the task; a pending supplement will reach the
	// model on the next iteration. Do not open a payment episode or ask them
	// to pay for an order they already replaced.
	if desktopSupplementPending(scope) {
		return desktopSupplementGuardNote, nil
	}
	if !desktopUnattended(scope.InstanceID) {
		if turnState, _ := desktopAutoPayTurnState(scope); turnState == "unset" {
			if site := desktopCurrentShoppingSite(scope, "probe", nil); site != "" {
				desktopSetInstanceShoppingIntent(scope.InstanceID, true)
				desktopSetInstanceShoppingSite(scope.InstanceID, site)
				if ask, ok := desktopAutoPayPrecheck(scope, "probe", nil); ok {
					return ask, nil
				}
			}
		}
	}
	if approval.Takeover {
		if episode, ok := desktopPaymentEpisodeFor(scope); ok && episode.State == desktopPaymentVerifying {
			return "", errDesktopCheckoutVerification
		}
		// Money movement is the person's own step: hand the desktop over with
		// the takeover button, exactly like the payment_confirm page-flag
		// path, instead of asking for a typed confirmation the bot would spend
		// on a click that can lead straight into a bank password, OTP or scan.
		// The episode must be a manual one even when a stale typed
		// authorization episode is still awaiting from an earlier attempt —
		// otherwise the hand-back inference treats the person's return as a
		// mere chat answer and never moves verification forward.
		desktopBeginManualPaymentEpisode(scope)
		noteDesktopPageNeed(scope, "page flags: payment_confirm")
		noteDesktopHandoffReason(scope.TenantID, scope.UserID, scope.InstanceID, "payment_confirm", scope.RunID)
		noteDesktopAttention(scope.TenantID, scope.UserID, scope.InstanceID, "payment_confirm", scope.RunID)
		noteDesktopResume(scope)
		desktopNoteRunBlocker(scope.RunID, "payment_confirm")
		return agent.AskUserResultMarker(&agent.AskUserRequest{
			Question:  "这一步是支付。请先点「人类接管」，在当前桌面的浏览器里核对订单和金额并完成支付；支付后再点「交还给 MBot」，MBot 会接着核验结果。",
			InputType: "text",
			Takeover:  true,
		}), nil
	}
	approvalID := browser.IssueCheckoutApprovalID(approval.Question)
	if approvalID == "" {
		return "", errDesktopCheckoutApprovalUnavailable
	}
	desktopRestartPaymentEpisode(scope)
	desktopNotePaymentApproval(scope, approval.Question, approvalID)
	// A typed amount confirmation is not a desktop takeover. Reserve the page
	// so no sibling bot can switch it, but leave keyboard control with the bot;
	// the person is only answering the authorization question in chat.
	noteDesktopHold(scope.TenantID, scope.UserID, scope.InstanceID)
	noteDesktopResume(scope)
	desktopNoteRunBlocker(scope.RunID, "payment_authorization")
	inputType := "text"
	if len(approval.Options) > 0 {
		inputType = "choice"
	}
	return agent.AskUserResultMarker(&agent.AskUserRequest{
		Question:  approval.Question,
		Context:   browser.CheckoutApprovalContext(approvalID),
		InputType: inputType,
		Options:   approval.Options,
	}), nil
}

type checkoutErr string

func (e checkoutErr) Error() string { return string(e) }

var errDesktopCheckoutApprovalUnavailable = checkoutErr("支付确认票据生成失败，已停止。请重试；系统不会在没有一次性票据时降级成裸金额授权。")

var errDesktopCheckoutUnattended = checkoutErr("这次是自动任务，没有人在对话里确认下单或付款。")
var errDesktopCheckoutCanceled = checkoutErr("用户已经明确取消这笔支付。不要继续提交订单或付款，直接报告已取消。")
var errDesktopCheckoutVerification = checkoutErr("这笔支付已经进入核验阶段：不要再点击支付/提交订单，也不要重新发起接管；请读取订单页或 action=shop_readback 核验结果。")
var errDesktopCheckoutComposite = checkoutErr("已在下单/支付前停下：支付提交必须是一个可核验的单步动作。请把脚本或批量步骤拆开，先完成其他页面修改并用 action=shop_readback 重新核对，然后调用一次 action=shop_submit 提交——不要 probe、不要 click、不要 script 提交控件。")

// desktopCompositeCheckoutRefusal refuses a payment commit hidden inside a
// composite action. A batch can mutate the order before the pay click, while a
// page script is arbitrary code; neither is the single inspectable action the
// person approved. Read-only verification can still be batched after the
// commit in a later, separate action.
func desktopCompositeCheckoutRefusal(action string, args map[string]any) error {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "type":
		raw, _ := args["text"].(string)
		if strings.Trim(raw, "\r\n") != "" {
			return errDesktopCheckoutComposite
		}
		return nil
	case "script", "skill_run":
		return errDesktopCheckoutComposite
	case "task_run":
		steps, err := desktopBrowserSteps(args["steps"])
		if err != nil || len(steps) != 1 {
			return errDesktopCheckoutComposite
		}
		switch strings.ToLower(strings.TrimSpace(steps[0].Action)) {
		case "click", "press":
			return nil
		}
		return errDesktopCheckoutComposite
	case "app_run", "computer":
		raw := args["steps"]
		if strings.EqualFold(action, "computer") {
			raw = desktopComputerActions(args)
		}
		steps, err := computeruse.ParseSteps(raw)
		if err != nil || len(steps) != 1 {
			return errDesktopCheckoutComposite
		}
		switch steps[0].Kind {
		case "click", "mouse_down":
			return nil
		case "key", "hold_key":
			if len(steps[0].Keys) == 1 {
				return nil
			}
		}
		return errDesktopCheckoutComposite
	}
	return nil
}

func desktopCheckoutTargets(ctx context.Context, scope agentruntime.Scope, session *browser.BrowserAgentSession, display, action string, args map[string]any, page browser.CheckoutPage) []browser.CheckoutTarget {
	action = strings.ToLower(strings.TrimSpace(action))
	switch action {
	case "shop_submit":
		// shop_submit exists only to activate the final submit-order/pay
		// control, so the action itself is the commit target. The browser-side
		// scan still verifies the control exists, and the one-shot permit it
		// consumes is amount-bound to this page.
		return []browser.CheckoutTarget{{
			Name: "提交订单/支付", Context: page.Context, URL: page.URL, Submits: true,
		}}
	case "click":
		return []browser.CheckoutTarget{desktopClickTarget(session, args, page)}
	case "press":
		return []browser.CheckoutTarget{{
			Name: page.Focused, Context: page.Context, URL: page.URL,
			Key: desktopArg(args, "key"), Submits: true,
		}}
	case "type":
		raw, _ := args["text"].(string)
		if !strings.ContainsAny(raw, "\r\n") {
			return nil
		}
		return []browser.CheckoutTarget{{
			Name: page.Focused, Context: page.Context, URL: page.URL,
			Key: "Return", Submits: true,
		}}
	case "script", "skill_run":
		script := desktopArg(args, "script")
		if script == "" {
			script = desktopArg(args, "name")
		}
		return []browser.CheckoutTarget{{Name: "页面脚本", Text: script, Context: page.Context, URL: page.URL, Submits: true}}
	case "navigate":
		// Typing an order-submit or cashier URL into navigate commits the
		// order without ever touching its button — JD's getOrderInfo.action
		// is the same endpoint the 提交订单 click posts to.
		if target, ok := browser.CheckoutCommitTarget(desktopArg(args, "url")); ok {
			return []browser.CheckoutTarget{target}
		}
		return nil
	case "task_run":
		return desktopTaskCheckoutTargets(session, args["steps"], page)
	case "app_run", "computer":
		raw := args["steps"]
		if action == "computer" {
			raw = desktopComputerActions(args)
		}
		return desktopAppCheckoutTargets(ctx, scope, session, display, raw, page)
	default:
		return nil
	}
}

func desktopClickTarget(session *browser.BrowserAgentSession, args map[string]any, page browser.CheckoutPage) browser.CheckoutTarget {
	text := desktopArg(args, "text")
	name := text
	role := ""
	if session != nil {
		if ref, err := session.ResolveRef(desktopArg(args, "snapshot_id"), desktopArg(args, "ref")); err == nil && ref != nil {
			if strings.TrimSpace(ref.Name) != "" {
				name = ref.Name
			}
			if strings.TrimSpace(ref.Text) != "" {
				text = ref.Text
			}
			role = ref.Role
		}
	}
	return browser.CheckoutTarget{
		Name: name, Text: text, Role: role,
		Context: page.Context, URL: page.URL, Submits: true,
	}
}

func desktopTaskCheckoutTargets(session *browser.BrowserAgentSession, raw any, page browser.CheckoutPage) []browser.CheckoutTarget {
	steps, err := desktopBrowserSteps(raw)
	if err != nil {
		return nil
	}
	var out []browser.CheckoutTarget
	for _, step := range steps {
		switch strings.ToLower(strings.TrimSpace(step.Action)) {
		case "click":
			target := desktopClickTarget(session, map[string]any{
				"text": step.Params["text"], "ref": step.Params["ref"], "snapshot_id": step.Params["snapshot_id"],
			}, page)
			if strings.TrimSpace(target.Name) == "" {
				target.Name = strings.TrimSpace(step.Params["name"])
			}
			out = append(out, target)
		case "press":
			key := step.Params["key"]
			if key == "" {
				key = step.Params["text"]
			}
			out = append(out, browser.CheckoutTarget{
				Name: page.Focused, Context: page.Context, URL: page.URL, Key: key, Submits: true,
			})
		case "type":
			if strings.ContainsAny(step.Params["text"], "\r\n") {
				out = append(out, browser.CheckoutTarget{
					Name: page.Focused, Context: page.Context, URL: page.URL, Key: "Return", Submits: true,
				})
			}
		}
	}
	return out
}

func desktopAppCheckoutTargets(ctx context.Context, scope agentruntime.Scope, session *browser.BrowserAgentSession, display string, raw any, page browser.CheckoutPage) []browser.CheckoutTarget {
	steps, err := computeruse.ParseSteps(raw)
	if err != nil {
		return nil
	}
	var out []browser.CheckoutTarget
	for _, step := range steps {
		switch step.Kind {
		case "click", "mouse_down":
			name, text := step.Name, step.Text
			if step.HasXY {
				if hitName, hitText := desktopCheckoutElementAt(ctx, scope, session, display, step.X, step.Y); hitName != "" || hitText != "" {
					name, text = hitName, hitText
				}
			}
			out = append(out, browser.CheckoutTarget{
				Name: name, Text: text, Context: page.Context, URL: page.URL, Submits: true,
			})
		case "key", "hold_key":
			for _, key := range step.Keys {
				out = append(out, browser.CheckoutTarget{
					Name: page.Focused, Context: page.Context, URL: page.URL, Key: key, Submits: true,
				})
			}
		case "type":
			// A type step in app_run sends the line and then Enter.
			out = append(out, browser.CheckoutTarget{
				Name: page.Focused, Context: page.Context, URL: page.URL, Key: "Return", Submits: true,
			})
		}
	}
	return out
}

// desktopCheckoutOCR reads the visible words under a coordinate click when
// the browser has no element there. The same screen read backs the publish
// guard. A missing reader means the point is not a labeled control.
func desktopCheckoutOCR(ctx context.Context, scope agentruntime.Scope, display string, x, y float64) (string, string) {
	if desktopOCRLines == nil {
		return "", ""
	}
	frame := desktopFrameFor(scope, display)
	_, opts := frame.get()
	shot, err := desktopGroundShot(ctx, scope, display, opts)
	if err != nil || len(shot.Data) == 0 {
		return "", ""
	}
	scale := shot.Scale
	if scale <= 0 {
		scale = 1
	}
	for _, p := range [][2]float64{{x, y}, {x * scale, y * scale}} {
		for _, line := range desktopOCRLines(ctx, shot.Data) {
			b := line.BBox
			if p[0] >= float64(b[0]-6) && p[0] <= float64(b[0]+b[2]+6) && p[1] >= float64(b[1]-6) && p[1] <= float64(b[1]+b[3]+6) {
				if strings.TrimSpace(line.Text) != "" {
					return line.Text, line.Text
				}
			}
		}
	}
	return "", ""
}

// desktopOrderSnapshots keeps the freshest order-page readback of a run that
// committed a payment itself, captured mechanically while the run was still
// operating the desktop. The finish path renders it even when the model never
// thought of summarizing: paying is a fact of the run, not of the model's
// memory. Site-agnostic: whatever ShopReadback could parse is what renders.
var desktopOrderSnapshots sync.Map // run id -> browser.ShopReadback

// desktopOrderScopedReadback reports whether a readback describes ONE
// order and may therefore be rendered as this purchase's details.
//
// The receipt states a fact about this purchase, not about the page the bot
// happened to be on. A cart is not an order at all: the account's cart can
// hold twenty unrelated products. An order list carries one row per past
// order, and its delivery address is priced like an item. The 2026-12-05
// JD receipt rendered that whole list - the order centre, order.jd.com -
// as the 「订单核对」 table of a single drink, so the person read 22
// products, plus an address row, as what they had bought.
//
// Only a readback that names one order, or that shows exactly one priced
// row and no other order, may be rendered. The confirm page of one
// purchase is the one multi-row page that may: it offers the submit
// control and carries no order status, no shipment and no paid order of
// its own.
func desktopOrderScopedReadback(rb browser.ShopReadback) bool {
	kind := strings.ToLower(strings.TrimSpace(rb.Kind))
	// A cart is not an order: it can hold twenty unrelated products. The
	// kind is only the parser's reading of the page, so the cart's own
	// affordance counts too: 去结算 is a cart's button, never an order's.
	if kind == "cart" || rb.CheckoutControl {
		return false
	}
	// The page names more than one order: its rows belong to several
	// orders, so no row of it is this purchase.
	if len(rb.OrderIDs) > 1 {
		return false
	}
	// The page names exactly one order: its rows are that order's items.
	if len(rb.OrderIDs) == 1 {
		return true
	}
	// No order id on the page. A single priced row can be one order's own
	// detail; several rows without an order id are a list of orders.
	if len(rb.Lines) == 1 {
		return true
	}
	// Several rows and no order id. They are this purchase's items only
	// on the confirm page of one purchase. An order list is read as a
	// confirm page - it carries the same 应付总额/收货 wording - so the
	// wording proves nothing. The page must offer the submit control and
	// carry no order status, no shipment and no paid order of its own:
	// on an order list those belong to one row, not to the page.
	if kind != "review" || !rb.SubmitControl {
		return false
	}
	return !desktopOrderReadbackHasOrderStatus(rb) && len(rb.Tracking) == 0 && !desktopOrderReadbackShowsPaidOrder(rb)
}

// desktopOrderReadbackHasOrderStatus reports that the page shows an order
// status next to its rows. The status words are the parser's own order
// list (待付款/待发货/交易成功/已签收/...), so a page carrying one is an
// order list or an order detail - never the confirm page of one purchase.
func desktopOrderReadbackHasOrderStatus(rb browser.ShopReadback) bool {
	for _, line := range rb.Lines {
		if strings.TrimSpace(line.Status) != "" {
			return true
		}
	}
	return false
}

// desktopOrderReadbackShowsPaidOrder reports that the page itself shows a
// committed purchase. The parser reads the page-level payment status from
// its own vocabulary (支付成功/待发货); the other words are what other
// shops write on the same page. On a page with several rows and no order
// id such a status belongs to one of the rows rather than to the page:
// that is the newest order of an order list, and it is how the
// 2026-12-05 receipt ended up rendering the whole list.
func desktopOrderReadbackShowsPaidOrder(rb browser.ShopReadback) bool {
	switch strings.TrimSpace(rb.PaymentStatus) {
	case "支付成功", "付款成功", "交易成功", "待发货", "等待发货":
		return true
	default:
		return false
	}
}

// desktopNarrowOrderListToPurchase reduces an order-LIST readback to the one
// order that belongs to this purchase.
//
// The order centre lists every past order of the account, so its rows are
// not this purchase's rows: the 2026-12-05 receipt rendered a whole order
// list as one drink, and the 2026-12-06 receipt of a paid drink carried no
// order number at all, because the page prints the 「订单号」 label and the
// number on two lines.
//
// The purchase is still identifiable. The payment episode remembers what
// this payment was for and when it started, and every order of the list
// carries its own time and its own items. Only a single matching order may
// be narrowed to; anything else keeps the page as it is, and an unnarrowed
// list stays refused by desktopOrderScopedReadback.
func desktopNarrowOrderListToPurchase(scope agentruntime.Scope, rb browser.ShopReadback) browser.ShopReadback {
	if len(rb.Orders) < 2 {
		return rb
	}
	episode, ok := desktopPaymentEpisodeFor(scope)
	if !ok {
		return rb
	}
	runID := strings.TrimSpace(scope.RunID)
	if episode.ContinuationRun == "" || episode.ContinuationRun != runID {
		// Only the run that owns the verification may claim one of the
		// account's orders as this purchase's.
		return rb
	}
	if len(episode.Items) == 0 {
		// The episode does not know what this payment was for. Without the
		// product there is no evidence that any order of the page is this
		// purchase, and an order of another shop would be claimed.
		return rb
	}
	candidates := make([]browser.ShopOrder, 0, len(rb.Orders))
	for _, order := range rb.Orders {
		for _, item := range episode.Items {
			if desktopOrderHasProduct(order, item.Title) {
				candidates = append(candidates, order)
				break
			}
		}
	}
	if len(candidates) > 0 {
		candidates = desktopOrderListWithinPaymentWindow(candidates, episode)
		if len(candidates) == 1 {
			return desktopBuildNarrowedOrder(rb, candidates[0])
		}
	}
	// Deterministic title/time matching failed (e.g. a new shopping site with
	// rephrased order titles or localized/relative timestamps). Ask the turn's
	// LLM to semantically match the single order; stay unnarrowed if none or
	// ambiguous.
	if idx, ok := desktopMatchOrderListLLM(scope, episode, rb.Orders); ok && idx >= 0 && idx < len(rb.Orders) {
		return desktopBuildNarrowedOrder(rb, rb.Orders[idx])
	}
	return rb
}

func desktopBuildNarrowedOrder(rb browser.ShopReadback, order browser.ShopOrder) browser.ShopReadback {
	out := rb
	out.Orders = []browser.ShopOrder{order}
	out.OrderIDs = nil
	if id := strings.TrimSpace(order.ID); id != "" {
		out.OrderIDs = []string{id}
	}
	out.Lines = order.Items
	out.Total = order.Total
	out.Address = order.Address
	out.ItemCount = order.ItemCount
	// The page's own payment status is the stronger fact: it survived the
	// multi-order rule, so it belongs to the page and not to one row.
	if strings.TrimSpace(out.PaymentStatus) == "" {
		out.PaymentStatus = order.PaymentStatus
	}
	// The page's own chrome belongs to the page, not to this order: a
	// 去结算 button or a submit control printed around the order list
	// must not make this one order look like a cart or a confirm page.
	out.CheckoutControl = false
	out.SubmitControl = false
	// The affordance belongs to this order, not to the page it came from.
	out.Next = browser.ShopOrderNext(out.PaymentStatus)
	return out
}

// desktopOrderHasProduct reports whether the order carries the product.
func desktopOrderHasProduct(order browser.ShopOrder, title string) bool {
	for _, item := range order.Items {
		if desktopSameShoppingTitle(item.Title, title) {
			return true
		}
	}
	return false
}

// desktopOrderListGrace is how much before the payment started an order
// may still be this purchase: the order can be created a moment before the
// payment step is held.
const desktopOrderListGrace = 15 * time.Minute

// desktopOrderListWindow is how long after the payment started an order may
// still be this purchase.
const desktopOrderListWindow = 24 * time.Hour

// desktopOrderListWithinPaymentWindow keeps the orders that could be this
// purchase: the payment episode's own time window. An order whose time
// cannot be read cannot be placed in that window, so a page whose orders
// carry no time is left alone rather than guessed.
func desktopOrderListWithinPaymentWindow(orders []browser.ShopOrder, episode desktopPaymentEpisode) []browser.ShopOrder {
	if episode.CreatedAt.IsZero() {
		return orders
	}
	loc := episode.CreatedAt.Location()
	readable := false
	for _, order := range orders {
		if _, ok := desktopOrderPlacedAt(order.Time, loc); ok {
			readable = true
			break
		}
	}
	if !readable {
		return orders
	}
	out := make([]browser.ShopOrder, 0, len(orders))
	for _, order := range orders {
		placed, ok := desktopOrderPlacedAt(order.Time, loc)
		if !ok {
			// No readable time is not evidence against: the order may
			// simply not print one.
			out = append(out, order)
			continue
		}
		if placed.Before(episode.CreatedAt.Add(-desktopOrderListGrace)) || placed.After(episode.CreatedAt.Add(desktopOrderListWindow)) {
			continue
		}
		out = append(out, order)
	}
	return out
}

// desktopOrderPlacedAt reads the time an order carries.
func desktopOrderPlacedAt(raw string, loc *time.Location) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	if loc == nil {
		loc = time.Local
	}
	for _, layout := range []string{"2006-01-02 15:04:05", "2006-01-02 15:04", "2006/01/02 15:04:05", "2006/01/02 15:04"} {
		if v, err := time.ParseInLocation(layout, raw, loc); err == nil {
			return v, true
		}
	}
	return time.Time{}, false
}

// desktopNoteOrderReadback keeps the structured action=shop_readback result.
// The model-facing JSON serialization is not reparsed as evidence: a script
// can print the same shape, but only this host call proves the browser was
// actually read.
func desktopNoteOrderReadback(scope agentruntime.Scope, rb browser.ShopReadback) {
	if !browser.RunHasCheckoutCommit(scope.RunID) || !desktopShopSnapshotUseful(rb) {
		return
	}
	if !desktopOrderScopedReadback(rb) {
		return
	}
	desktopOrderSnapshots.Store(strings.TrimSpace(scope.RunID), rb)
}

func desktopNoteOrderSnapshot(scope agentruntime.Scope, session *browser.BrowserAgentSession, text string) {
	if !browser.RunHasCheckoutCommit(scope.RunID) {
		return
	}
	if !strings.Contains(text, "order_success") || session == nil {
		return
	}
	live, err := session.ShopReadback()
	if err != nil {
		return
	}
	if !desktopOrderScopedReadback(live) {
		return
	}
	desktopOrderSnapshots.Store(strings.TrimSpace(scope.RunID), live)
}

func desktopShopSnapshotUseful(rb browser.ShopReadback) bool {
	return strings.TrimSpace(rb.PaymentStatus) != "" || strings.TrimSpace(rb.Address) != "" || strings.TrimSpace(rb.Total) != "" || len(rb.OrderIDs) > 0 || len(rb.Lines) > 0
}

var desktopProactivePageScanSeen sync.Map // runID -> last scanned page signature

func desktopProactivePageSig(epState, rawURL, pageText string) string {
	sum := sha256.Sum256([]byte(epState + "\x00" + strings.TrimSpace(rawURL) + "\x00" + strings.TrimSpace(pageText)))
	return hex.EncodeToString(sum[:8])
}

func desktopProactivePageAlreadyScanned(runID, sig string) bool {
	if runID == "" || sig == "" {
		return false
	}
	prev, ok := desktopProactivePageScanSeen.Load(runID)
	return ok && prev == sig
}

func desktopRememberProactivePageScan(runID, sig string) {
	if runID == "" || sig == "" {
		return
	}
	desktopProactivePageScanSeen.Store(runID, sig)
}

func desktopOrderSnapshotClear(runID string) {
	id := strings.TrimSpace(runID)
	desktopOrderSnapshots.Delete(id)
	desktopProactivePageScanSeen.Delete(id)
}

// desktopOrderLineIsAddress reports whether a priced row is the delivery
// address rather than a product. The address is a name, a street and a phone
// number; the phone number is the reliable part, because no product title
// carries a standalone eleven-digit run. A longer digit run (a SKU) is not a
// phone number, so the run must not continue on either side.
var desktopOrderPhoneRe = regexp.MustCompile(`(^|[^0-9])[0-9]{11}([^0-9]|$)`)

func desktopOrderLineIsAddress(row string) bool {
	return desktopOrderPhoneRe.MatchString(row)
}

// desktopOrderSummaryFor renders the captured readback as a compact Markdown
// table for the person. Empty when nothing was captured.
func desktopOrderSummaryFor(runID string) string {
	v, ok := desktopOrderSnapshots.Load(strings.TrimSpace(runID))
	if !ok {
		return ""
	}
	rb := v.(browser.ShopReadback)
	var b strings.Builder
	b.WriteString("\n订单核对：\n| 项目 | 内容 |\n| --- | --- |\n")
	if len(rb.OrderIDs) > 0 {
		b.WriteString("| 订单号 | " + strings.Join(rb.OrderIDs, "、") + " |\n")
	}
	if strings.TrimSpace(rb.PaymentStatus) != "" {
		b.WriteString("| 状态 | " + strings.TrimSpace(rb.PaymentStatus) + " |\n")
	}
	if strings.TrimSpace(rb.Address) != "" {
		b.WriteString("| 收货地址 | " + strings.TrimSpace(rb.Address) + " |\n")
	}
	// One row per product of THIS order. The delivery address is priced
	// like an item on many order pages, and the same product is sometimes
	// listed twice. Neither belongs in the receipt of this purchase.
	addr := strings.TrimSpace(rb.Address)
	seen := map[string]bool{}
	for _, line := range rb.Lines {
		row := strings.TrimSpace(line.Title)
		if row == "" {
			continue
		}
		if addr != "" && strings.Contains(row, addr) {
			continue
		}
		if desktopOrderLineIsAddress(row) {
			continue
		}
		key := row + "\x00" + strings.TrimSpace(line.Price) + "\x00" + strconv.Itoa(line.Qty)
		if seen[key] {
			continue
		}
		seen[key] = true
		if line.Qty > 0 {
			row += " ×" + strconv.Itoa(line.Qty)
		}
		if line.Price != "" {
			row += " " + line.Price
		}
		b.WriteString("| 商品 | " + row + " |\n")
	}
	if strings.TrimSpace(rb.Total) != "" {
		b.WriteString("| 总额 | " + strings.TrimSpace(rb.Total) + " |\n")
	}
	for _, tr := range rb.Tracking {
		if strings.TrimSpace(tr.Number) != "" {
			b.WriteString("| 物流 | " + strings.TrimSpace(tr.Number) + " |\n")
		}
	}
	return b.String()
}
