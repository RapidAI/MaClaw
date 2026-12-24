package browser

// Checkout hard stop. Clicking an order-submit or payment control, pressing
// Enter or Space that would submit one, opening a cashier page, or running a
// page script that names one is refused unless the user explicitly confirmed
// this purchase in their own message, with the amount. The confirmation is
// bound to the host-issued checkout question, its one-time approval ticket,
// and the amount visible at commit time; it is single-use and expires. Nothing
// the model writes can create one: only the host records it from the user's
// answer to that approval object.

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// CheckoutConfirmTTL is how long a user's purchase confirmation stays valid.
const CheckoutConfirmTTL = 10 * time.Minute

// MsgCheckoutBlocked is the refusal the model sees. It must ask the user.
const MsgCheckoutBlocked = "已在下单/支付前停下：这一步会提交订单或付款，必须由用户本人确认。请把商品、数量、收货地址和应付总额（含运费）告诉用户，并请用户回复「确认支付」加页面实际应付金额。不要自己点击，也不要换一种方式绕过。"

// checkoutNeedsPersonMessage is the refusal while the preview can show a card.
// The chat phrase remains the path when there is no preview.
func checkoutNeedsPersonMessage() string {
	if previewHandoffEnabled() {
		return "已在下单/支付前停下。不要自己点击。调用 browser(action=\"confirm_order\", item, shop, address, amount)，等用户在确认卡上确认后再 probe 并点击一次。不要在对话里索要支付密码。"
	}
	return MsgCheckoutBlocked
}

var checkoutLabelMarkers = []string{
	"提交订单", "确认订单并支付", "确认付款", "确认支付", "立即付款", "立即支付", "去付款", "去支付", "马上付款", "付款", "支付",
	"一键购买", "一键下单", "提交并支付",
	"place your order", "place order", "pay now", "confirm and pay", "complete purchase", "complete order",
	"submit order", "buy now", "confirm purchase", "proceed to pay", "checkout and pay",
}

// Labels that contain a marker but only open a page that still needs the
// final click, or are not purchases at all.
var checkoutLabelSafe = []string{
	"支付宝账号", "支付方式", "付款方式", "payment method", "支付设置", "待付款", "去结算", "结算",
}

// IsCheckoutControl reports an order-submit or payment control by its label
// or selector.
func IsCheckoutControl(label, selector string) bool {
	// A pay selector commits even when the visible name is 支付方式.
	if selectorHasCheckout(selector) {
		return true
	}
	return labelHasCheckoutMarker(prepareCheckoutLabel(label))
}

// selectorHasCheckout reports a CSS or id fragment that is the pay button
// even when the script never writes the visible label.
func selectorHasCheckout(selector string) bool {
	sel := strings.ToLower(selector)
	for _, m := range []string{"placeyourorder", "place-order", "placeorder", "submitorder", "submit-order", "go-pay", "gopay", "buy-now", "buynow", "pay-btn", "paybtn", "btn-pay"} {
		if strings.Contains(strings.ReplaceAll(sel, "_", "-"), m) || strings.Contains(sel, m) {
			return true
		}
	}
	return false
}

// IsCashierURL reports a payment page: Alipay, WeChat Pay, JD and Taobao
// cashiers, Amazon's final checkout, PayPal.
func IsCashierURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	path := strings.ToLower(u.Path)
	switch {
	case host == "alipay.com" || strings.HasSuffix(host, ".alipay.com"):
		return strings.HasPrefix(host, "cashier") || strings.HasPrefix(host, "mclient") || strings.HasPrefix(host, "excashier") || strings.Contains(path, "cashier") || strings.Contains(path, "standard/")
	case host == "wx.tenpay.com", host == "pay.weixin.qq.com":
		return true
	case strings.HasPrefix(host, "pay.") && (strings.HasSuffix(host, ".jd.com") || strings.HasSuffix(host, ".taobao.com") || strings.HasSuffix(host, ".tmall.com")):
		return true
	case strings.HasPrefix(host, "cashier.") || strings.HasPrefix(host, "payc.") || strings.HasPrefix(host, "pcashier."):
		return strings.HasSuffix(host, ".jd.com") || strings.HasSuffix(host, ".taobao.com") || strings.HasSuffix(host, ".tmall.com")
	case strings.Contains(host, "amazon."):
		return strings.HasPrefix(path, "/gp/buy/") || strings.HasPrefix(path, "/checkout/") || strings.Contains(path, "/spc/")
	case host == "paypal.com" || strings.HasSuffix(host, ".paypal.com"):
		return strings.HasPrefix(path, "/checkoutnow") || strings.HasPrefix(path, "/webapps/hermes") || strings.HasPrefix(path, "/pay")
	}
	return false
}

// stripCheckoutSafePhrases drops labels that only open a chooser or a
// cart. Longer ones go first so 去结算 does not leave 结算 behind.
func stripCheckoutSafePhrases(s string) string {
	phrases := append([]string(nil), checkoutLabelSafe...)
	sort.Slice(phrases, func(i, j int) bool {
		return len([]rune(phrases[i])) > len([]rune(phrases[j]))
	})
	for _, phrase := range phrases {
		s = strings.ReplaceAll(s, phrase, " ")
	}
	return s
}

// stripSecretPhrases removes password and code wording before the pay-button
// check. Longer phrases go first so 支付密码 does not leave a bare 支付.
func stripSecretPhrases(label string) string {
	for _, phrase := range []string{"支付密码", "请输入密码", "密码", "password", "passcode", "验证码"} {
		label = strings.ReplaceAll(label, phrase, " ")
	}
	return label
}

// pageScriptNamesCheckout reports a script that would click a checkout
// control: it names one of the labels or a cashier host.
func pageScriptNamesCheckout(script string) bool {
	// Judge the action statements, not the whole script text. A script may
	// read innerText or compare a status string containing 提交订单/支付;
	// that is observation, not a purchase click. Only the click/submit
	// statement's own target is evidence.
	for _, action := range checkoutScriptActionSnippets(script) {
		if labelHasCheckoutMarker(prepareCheckoutLabel(action)) {
			return true
		}
		if selectorHasCheckout(normalizeCheckoutText(action)) {
			return true
		}
	}
	return false
}

// checkoutScriptActionSnippets splits a page script into the statements that
// can activate something. State reads and comparisons are deliberately left
// out; a later unrelated click must not inherit their text.
func checkoutScriptActionSnippets(script string) []string {
	parts := strings.FieldsFunc(script, func(r rune) bool { return r == '\n' || r == '\r' || r == ';' })
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		lower := strings.ToLower(part)
		if part == "" {
			continue
		}
		if strings.Contains(lower, ".click") || strings.Contains(lower, "click(") || strings.Contains(lower, ".submit") || strings.Contains(lower, "requestsubmit") {
			out = append(out, part)
		}
	}
	return out
}

// prepareCheckoutLabel removes password wording and safe phrases. A pay
// marker that contains 立即 or 提交 is masked first, so 立即支付方式 keeps
// 立即支付 while 确认支付方式 does not.
func prepareCheckoutLabel(label string) string {
	s := stripSecretPhrases(normalizeCheckoutText(label))
	s, saved := maskCommitPayMarkers(s)
	s = stripCheckoutSafePhrases(s)
	return strings.TrimSpace(restoreCommitPayMarkers(s, saved))
}

func maskCommitPayMarkers(s string) (string, []string) {
	markers := make([]string, 0, 4)
	for _, m := range checkoutLabelMarkers {
		if strings.Contains(m, "立即") || strings.Contains(m, "提交") {
			markers = append(markers, m)
		}
	}
	sort.Slice(markers, func(i, j int) bool {
		return len([]rune(markers[i])) > len([]rune(markers[j]))
	})
	var saved []string
	for _, m := range markers {
		if !strings.Contains(s, m) {
			continue
		}
		saved = append(saved, m)
		s = strings.ReplaceAll(s, m, string(rune(0xE000+len(saved)-1)))
	}
	return s, saved
}

func restoreCommitPayMarkers(s string, saved []string) string {
	for i, m := range saved {
		s = strings.ReplaceAll(s, string(rune(0xE000+i)), m)
	}
	return s
}

func labelHasCheckoutMarker(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	compact := strings.ReplaceAll(s, " ", "")
	for _, m := range checkoutLabelMarkers {
		if strings.Contains(s, m) || strings.Contains(compact, strings.ReplaceAll(m, " ", "")) {
			return true
		}
	}
	return false
}

func normalizeCheckoutText(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

// --- confirmations ---

type checkoutExecutionPermit struct {
	amount  string
	autoPay bool
	expires time.Time
}

const checkoutExecutionPermitTTL = 30 * time.Second

// A confirmation-card approval authorizes the next commit in the browser
// session whose card the person approved. It keeps the user's approval TTL,
// but unlike the legacy owner-wide grant it cannot cross to another browser
// session or bot instance and is still consumed by the first commit.
const checkoutCardApprovalPermitTTL = CheckoutConfirmTTL

func (s *BrowserAgentSession) grantCheckoutExecutionPermit(amount string, ttl time.Duration) {
	if s == nil {
		return
	}
	amount = strings.TrimSpace(amount)
	if amount == "" || ttl <= 0 {
		return
	}
	s.mu.Lock()
	s.checkoutPermit = &checkoutExecutionPermit{amount: amount, expires: checkoutNow().Add(ttl)}
	s.mu.Unlock()
}

// GrantAutoPayExecutionPermit mints a short-lived, session-bound execution
// permit when the person has explicitly authorized auto-pay for this purchase
// or scheduled task. It is single-use and expires in 30 seconds.
func (s *BrowserAgentSession) GrantAutoPayExecutionPermit(pageText string) {
	if s == nil {
		return
	}
	amount := payableAmount(pageText)
	s.mu.Lock()
	s.checkoutPermit = &checkoutExecutionPermit{
		amount:  amount,
		autoPay: true,
		expires: checkoutNow().Add(checkoutExecutionPermitTTL),
	}
	s.mu.Unlock()
}

type checkoutConfirmation struct {
	amount       string // canonical, e.g. "128.50"
	questionHash string // exact informed-checkout question this approval answered
	approvalID   string // single checkout approval ticket carried in host metadata
	expires      time.Time
}

type checkoutApprovalIssue struct {
	questionHash string
	expires      time.Time
}

// Checkout approval tickets travel in hidden ask-user metadata. The person
// and the model see the amount question; the random ticket binds the answer
// to that one approval object instead of to reusable text.
const CheckoutApprovalContextPrefix = "checkout-approval;"

func newCheckoutApprovalID() string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return ""
	}
	return hex.EncodeToString(raw[:])
}

// IssueCheckoutApprovalID mints and registers the one host-issued ticket for
// one exact informed checkout question. Registration is the security boundary:
// a model-generated ask_user context can copy the prefix, but it cannot put a
// ticket into this host-side issuance ledger.
func IssueCheckoutApprovalID(question string) string {
	if !InformedCheckoutQuestion(question) {
		return ""
	}
	id := newCheckoutApprovalID()
	if id == "" {
		return ""
	}
	expires := checkoutNow().Add(CheckoutConfirmTTL)
	checkoutMu.Lock()
	checkoutIssuedApprovalIDs[id] = checkoutApprovalIssue{questionHash: CheckoutQuestionFingerprint(question), expires: expires}
	pruneCheckoutApprovalIDsLocked(checkoutNow())
	checkoutMu.Unlock()
	return id
}

func pruneCheckoutApprovalIDsLocked(now time.Time) {
	for id, issue := range checkoutIssuedApprovalIDs {
		if now.After(issue.expires) {
			delete(checkoutIssuedApprovalIDs, id)
		}
	}
	for id, expiry := range checkoutUsedApprovalIDs {
		if now.After(expiry) {
			delete(checkoutUsedApprovalIDs, id)
		}
	}
}

func CheckoutApprovalContext(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return ""
	}
	return CheckoutApprovalContextPrefix + id + ";"
}

func ParseCheckoutApprovalID(context string) string {
	rest, ok := strings.CutPrefix(strings.TrimSpace(context), CheckoutApprovalContextPrefix)
	if !ok {
		return ""
	}
	id, _, _ := strings.Cut(rest, ";")
	return strings.TrimSpace(id)
}

// CheckoutQuestionFingerprint binds a typed approval to the exact checkout
// question the host asked. The question carries the host-read amount and
// control snapshot; a same-looking amount in another conversation is not the
// same capability.
func CheckoutQuestionFingerprint(question string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(question)))
	return hex.EncodeToString(sum[:])
}

// InformedCheckoutQuestion reports whether question is the host-generated
// payment-authorization snapshot. Typed confirmations are only meaningful as
// answers to such a question; unsolicited "confirm amount" text is not an
// informed capability grant.
func InformedCheckoutQuestion(question string) bool {
	q := strings.TrimSpace(question)
	if !strings.Contains(q, "确认支付") {
		return false
	}
	return strings.Contains(q, "应付金额") || strings.Contains(q, "提交订单或付款")
}

var (
	checkoutMu    sync.Mutex
	checkoutStore = map[string]checkoutConfirmation{}
	// A ticket is burned when it first mints a capability, not only when that
	// capability is spent. Otherwise a duplicated answer to the still-open
	// ask could re-record the same approval after the first spend and replay
	// a supposedly single-use ticket.
	checkoutUsedApprovalIDs = map[string]time.Time{}
	// checkoutIssuedApprovalIDs is the host-side minting ledger. A ticket is a
	// capability only because the host issued it here for one exact question;
	// the same opaque string invented in model-controlled ask metadata is just
	// text and must never record an approval.
	checkoutIssuedApprovalIDs = map[string]checkoutApprovalIssue{}
	checkoutNow               = time.Now
)

var (
	checkoutApproveRe = regexp.MustCompile(`(?i)(确认支付|确认付款|确认下单|同意支付|confirm\s*(?:payment|purchase|order|pay))`)
	checkoutAmountRe  = regexp.MustCompile(`(\d{1,3}(?:,\d{3})+|\d+)(?:\.(\d{1,2}))?`)
)

// canonicalAmount turns "1,299" / "1299.5" / "¥1299.50" into "1299.50".
func canonicalAmount(intPart, frac string) string {
	intPart = strings.ReplaceAll(intPart, ",", "")
	intPart = strings.TrimLeft(intPart, "0")
	if intPart == "" {
		intPart = "0"
	}
	for len(frac) < 2 {
		frac += "0"
	}
	return intPart + "." + frac
}

// monetaryAmounts extracts numbers that are monetary in their own right:
// currency-marked or unit-marked numbers, plus bare decimals such as 1.43.
// Bare integers are deliberately not money. Order ids, quantities, years, and
// verification codes are integers too, and treating them as amounts makes the
// confirmation bind to the wrong number.
func monetaryAmounts(text string) []string {
	matches := checkoutAmountRe.FindAllStringSubmatchIndex(text, -1)
	if len(matches) == 0 {
		return nil
	}
	out := make([]string, 0, len(matches))
	for _, idx := range matches {
		if len(idx) < 6 || idx[2] < 0 {
			continue
		}
		intPart := text[idx[2]:idx[3]]
		frac := ""
		if idx[4] >= 0 {
			frac = text[idx[4]:idx[5]]
		}
		if frac == "" && !monetaryContext(text, idx[0], idx[1]) {
			continue
		}
		amount := canonicalAmount(intPart, frac)
		if amount != "0.00" {
			out = append(out, amount)
		}
	}
	return out
}

func monetaryContext(text string, start, end int) bool {
	before := strings.TrimSpace(text[:start])
	after := strings.TrimSpace(text[end:])
	lowerBefore := strings.ToLower(before)
	lowerAfter := strings.ToLower(after)
	for _, symbol := range []string{"¥", "￥", "$", "€", "£", "元"} {
		if strings.HasSuffix(before, symbol) || strings.HasPrefix(after, symbol) {
			return true
		}
	}
	for _, unit := range []string{"rmb", "cny", "usd"} {
		if strings.HasSuffix(lowerBefore, unit) || strings.HasPrefix(lowerAfter, unit) {
			return true
		}
	}
	return false
}

func firstMonetaryAmount(text string) (string, bool) {
	amounts := monetaryAmounts(text)
	if len(amounts) == 0 {
		return "", false
	}
	return amounts[0], true
}

func checkoutConfirmationAmount(userText string) (string, bool) {
	loc := checkoutApproveRe.FindStringIndex(userText)
	if loc != nil {
		if amount, ok := firstMonetaryAmount(userText[loc[1]:]); ok {
			return amount, true
		}
		return firstMonetaryAmount(userText[:loc[0]])
	}
	// Loose path: this text is only ever evaluated as the answer to the
	// already-bound approval question (exact informed question + one-time
	// host ticket), so the approval keyword adds little safety there — the
	// amount binding is the protection. Accept a bare amount with only
	// affirmative filler ("40.2", "40.2 确认", "对，40.2"). Anything carrying
	// real words — a question, hesitation, a complaint like 太贵了吧 — is not
	// a confirmation.
	amount, ok := firstMonetaryAmount(userText)
	if !ok {
		return "", false
	}
	rest := userText
	for _, filler := range []string{"确认支付", "确认", "支付", "付款", "对的", "是的", "好的", "可以", "就这个", "付吧", "嗯", "哦", "好", "对", "行", "ok", "OK", "Ok"} {
		rest = strings.ReplaceAll(rest, filler, " ")
	}
	rest = strings.TrimSpace(rest)
	rest = strings.Trim(rest, "0123456789.,，。、¥￥$ 	")
	if strings.TrimSpace(rest) != "" {
		return "", false
	}
	return amount, true
}

// CheckoutConfirmationMessage reports whether userText is an explicit
// approval with an amount. It does not store or spend a confirmation.
func CheckoutConfirmationMessage(userText string) bool {
	_, ok := checkoutConfirmationAmount(userText)
	return ok
}

// CheckoutOwnerForInstance binds a confirmation capability to one runtime
// instance when the caller is a multi-bot desktop. The printable key stays in
// the existing owner map; it is not a wire protocol or user-visible identity.
func CheckoutOwnerForInstance(owner, instanceID string) string {
	owner = strings.TrimSpace(owner)
	instanceID = strings.TrimSpace(instanceID)
	if owner == "" || instanceID == "" {
		return owner
	}
	return owner + "::instance::" + instanceID
}

// RecordCheckoutConfirmationForApproval records the answer to one host-issued
// approval object. There is deliberately no unbound recording entry point: an
// amount sentence outside the exact informed question and its one-time ticket
// is text, not a payment capability.
func RecordCheckoutConfirmationForApproval(owner, userText, question, approvalID string) (string, bool) {
	if strings.TrimSpace(owner) == "" || !InformedCheckoutQuestion(question) {
		return "", false
	}
	approvalID = strings.TrimSpace(approvalID)
	if approvalID == "" {
		return "", false
	}
	amount, ok := checkoutConfirmationAmount(userText)
	if !ok {
		return "", false
	}
	questionHash := CheckoutQuestionFingerprint(question)
	expires := checkoutNow().Add(CheckoutConfirmTTL)
	checkoutMu.Lock()
	now := checkoutNow()
	pruneCheckoutApprovalIDsLocked(now)
	issue, issued := checkoutIssuedApprovalIDs[approvalID]
	if !issued || now.After(issue.expires) || issue.questionHash != questionHash {
		checkoutMu.Unlock()
		return "", false
	}
	// The ticket is burned when it first mints a capability. A duplicated answer
	// to the still-open ask cannot replay it after the capability is spent.
	delete(checkoutIssuedApprovalIDs, approvalID)
	if _, used := checkoutUsedApprovalIDs[approvalID]; used {
		checkoutMu.Unlock()
		return "", false
	}
	checkoutUsedApprovalIDs[approvalID] = expires
	checkoutStore[strings.TrimSpace(owner)] = checkoutConfirmation{amount: amount, questionHash: questionHash, approvalID: approvalID, expires: expires}
	checkoutMu.Unlock()
	return amount, true
}

// ClearCheckoutConfirmation drops any pending confirmation for owner.
func ClearCheckoutConfirmation(owner string) {
	checkoutMu.Lock()
	delete(checkoutStore, strings.TrimSpace(owner))
	checkoutMu.Unlock()
}

// pageAmounts returns every canonical monetary amount in the page text. A
// payable marker supplies its own monetary context, so a labelled integer
// total such as “合计 20” is still an amount even though a bare integer elsewhere
// is not.
func pageAmounts(text string) map[string]bool {
	out := map[string]bool{}
	for _, amount := range monetaryAmounts(text) {
		out[amount] = true
	}
	if payable := payableAmount(text); payable != "" {
		out[payable] = true
	}
	return out
}

func validateCheckoutAmount(amount, pageText string) error {
	// A strikethrough price or a shipping fee is also on the page. The
	// confirmation has to be the payable total, or a smaller number that
	// happens to be visible would approve the whole order.
	if payable := payableAmount(pageText); payable != "" && payable != amount {
		return policyDenied("%s", fmt.Sprintf("已在下单/支付前停下：用户确认的金额 %s 不是页面应付总额 %s。请按应付总额重新确认。", amount, payable))
	}
	if !pageAmounts(pageText)[amount] {
		return policyDenied("%s", fmt.Sprintf("已在下单/支付前停下：用户确认的金额 %s 不在当前页面上，页面金额可能已变化。请把页面上的实际应付总额告诉用户并重新确认。", amount))
	}
	return nil
}

// spendCheckoutConfirmation spends the owner's confirmation if it is live and
// its amount is the page's payable amount. A mismatch keeps it (the user may
// still be on the cart page) but refuses this click.
func spendCheckoutConfirmation(owner, pageText, questionHash, approvalID string) (string, error) {
	owner = strings.TrimSpace(owner)
	if owner == "" {
		return "", policyDenied("%s", MsgCheckoutBlocked+"（缺少支付授权归属，已拒绝）")
	}
	checkoutMu.Lock()
	defer checkoutMu.Unlock()
	c, ok := checkoutStore[owner]
	if !ok {
		return "", policyDenied("%s", MsgCheckoutBlocked)
	}
	if checkoutNow().After(c.expires) {
		delete(checkoutStore, owner)
		return "", policyDenied("%s", MsgCheckoutBlocked+"（之前的确认已过期）")
	}
	expectedHash := strings.TrimSpace(questionHash)
	if expectedHash != "" && c.questionHash != expectedHash {
		return "", policyDenied("%s", MsgCheckoutBlocked+"（这笔确认不是当前支付问题的授权）")
	}
	if expectedHash == "" && c.questionHash != "" {
		return "", policyDenied("%s", MsgCheckoutBlocked+"（这笔确认只能用于它对应的支付问题）")
	}
	expectedID := strings.TrimSpace(approvalID)
	if expectedID != "" && c.approvalID != expectedID {
		return "", policyDenied("%s", MsgCheckoutBlocked+"（这笔确认不是当前支付票据的授权）")
	}
	if expectedID == "" && c.approvalID != "" {
		return "", policyDenied("%s", MsgCheckoutBlocked+"（这笔确认只能用于它对应的支付票据）")
	}
	if err := validateCheckoutAmount(c.amount, pageText); err != nil {
		return "", err
	}
	delete(checkoutStore, owner)
	return c.amount, nil
}

// TakeCheckoutConfirmationForApproval spends a confirmation only when it was
// recorded against the same informed checkout question fingerprint.
func TakeCheckoutConfirmationForApproval(owner, pageText, questionHash string, approvalID ...string) error {
	expectedID := ""
	if len(approvalID) > 0 {
		expectedID = approvalID[0]
	}
	if strings.TrimSpace(questionHash) == "" || strings.TrimSpace(expectedID) == "" {
		return policyDenied("%s", MsgCheckoutBlocked+"（缺少当前支付问题的授权票据）")
	}
	_, err := spendCheckoutConfirmation(owner, pageText, questionHash, expectedID)
	return err
}

// TakeCheckoutConfirmationForExecution spends the person's confirmation and
// leaves a short-lived, session-bound permit for the one browser action that
// the desktop gate has just authorized. This makes the desktop gate the single
// spending authority while the browser's own guard remains fail-closed.
func (s *BrowserAgentSession) TakeCheckoutConfirmationForExecution(pageText string, approvalKey ...string) error {
	expectedHash, expectedID := "", ""
	if len(approvalKey) > 0 {
		expectedHash = approvalKey[0]
	}
	if len(approvalKey) > 1 {
		expectedID = approvalKey[1]
	}
	if strings.TrimSpace(expectedHash) == "" || strings.TrimSpace(expectedID) == "" {
		return policyDenied("%s", MsgCheckoutBlocked+"（缺少当前支付问题的授权票据）")
	}
	amount, err := spendCheckoutConfirmation(s.ownerKey(), pageText, expectedHash, expectedID)
	if err != nil {
		return err
	}
	s.grantCheckoutExecutionPermit(amount, checkoutExecutionPermitTTL)
	return nil
}

func (s *BrowserAgentSession) consumeCheckoutForExecution(pageText string) error {
	if s != nil {
		s.mu.Lock()
		permit := s.checkoutPermit
		if permit != nil && checkoutNow().After(permit.expires) {
			s.checkoutPermit = nil
			permit = nil
		}
		if permit != nil {
			var err error
			if !permit.autoPay {
				err = validateCheckoutAmount(permit.amount, pageText)
			}
			if err == nil {
				s.checkoutPermit = nil
			}
			s.mu.Unlock()
			return err
		}
		s.mu.Unlock()
	}
	// The browser guard is not a second spending authority. A person-facing
	// approval is spent only by the desktop/confirmation gate, which then
	// mints the session-bound permit consumed above. Falling back to the
	// owner-wide staging record here would let a browser action bypass that
	// gate and its approval-ticket binding.
	return policyDenied("%s", MsgCheckoutBlocked+"（缺少这次浏览器会话的一次性支付执行许可）")
}

// invalidateCheckoutExecutionPermit drops a still-unspent permit when the
// model performs any other mutation first. The approval authorizes the next
// commit as presented, not an edit-then-pay sequence after the person has
// already reviewed the order snapshot.
func (s *BrowserAgentSession) invalidateCheckoutExecutionPermit() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.checkoutPermit = nil
	s.mu.Unlock()
}

// checkoutPageText reads the visible page text for amount binding.
func (s *BrowserAgentSession) checkoutPageText() string {
	if s == nil || s.session == nil {
		return ""
	}
	out, err := s.session.Eval(`(document.body && document.body.innerText || "").slice(0, 200000)`)
	if err != nil {
		return ""
	}
	return out
}

// SetCheckoutOwner names the person whose own message can confirm a purchase.
// A desktop browser session is keyed by the machine, not by that person.
func (s *BrowserAgentSession) SetCheckoutOwner(owner string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.checkoutOwner = strings.TrimSpace(owner)
	s.mu.Unlock()
}

func (s *BrowserAgentSession) ownerKey() string {
	if s == nil {
		return ""
	}
	s.mu.RLock()
	owner := s.checkoutOwner
	s.mu.RUnlock()
	if owner != "" {
		return owner
	}
	return s.OwnerID
}

// guardCheckoutClick refuses an unconfirmed checkout click.
func (s *BrowserAgentSession) guardCheckoutClick(ref *BrowserElementRef, selector, text string) error {
	label := text
	if ref != nil {
		label = strings.TrimSpace(ref.Name + " " + ref.Text + " " + text)
	}
	onCashier := false
	if s != nil && s.session != nil {
		if info, err := s.session.Info(); err == nil && info != nil {
			onCashier = IsCashierURL(info.URL)
		}
	}
	if !IsCheckoutControl(label, selector) && !(onCashier && label != "") {
		return nil
	}
	return s.stopForCheckout(s.consumeCheckoutForExecution(s.checkoutPageText()))
}

// guardCheckoutNavigate refuses opening a cashier page without confirmation.
func (s *BrowserAgentSession) guardCheckoutNavigate(target string) error {
	if !IsCashierURL(target) {
		return nil
	}
	return s.stopForCheckout(s.consumeCheckoutForExecution(s.checkoutPageText()))
}

// guardCheckoutPress refuses Enter or Space that would submit the order.
// The key is not sent. A confirmation that matches the payable total is spent
// and the key then goes through.
func (s *BrowserAgentSession) guardCheckoutPress(key string) error {
	if s == nil || (!checkoutKeySubmits(key) && !pressActivatesFocusedControl(key)) {
		return nil
	}
	if !checkoutPressWouldCommit(key, s.ReadCheckoutPage()) {
		return nil
	}
	return s.stopForCheckout(s.consumeCheckoutForExecution(s.checkoutPageText()))
}

// guardCheckoutScript refuses a script that names a checkout control, runs
// on a cashier page, or presses Enter or Space on the order.
func (s *BrowserAgentSession) guardCheckoutScript(script string) error {
	onCashier := false
	page := CheckoutPage{}
	if s != nil && s.session != nil {
		if info, err := s.session.Info(); err == nil && info != nil {
			onCashier = IsCashierURL(info.URL)
		}
		page = s.ReadCheckoutPage()
	}
	if !checkoutScriptPaymentRisk(script, page, onCashier, s != nil && s.session != nil) {
		return nil
	}
	// The commit control itself is already refused at the activation point
	// by the runtime guard, so this message is the model's only signal for
	// the correct path. It must name shop_submit: without it the model
	// retries the same script or falls back to bash probing (observed: four
	// refused scripts in a row, then minutes of shell flailing).
	return policyDenied("%s", "不能用页面脚本提交订单或付款。正确的路径：先完成其他页面修改并用 shop_readback 核对商品、数量、地址、金额，然后直接调用 action=shop_submit——它会自己找到并点击最终提交控件，无需用脚本、probe 或 click 寻找。")
}

func checkoutScriptPaymentRisk(script string, page CheckoutPage, onCashier, pageReadable bool) bool {
	if pageScriptNamesCheckout(script) || onCashier {
		return true
	}
	if !pageReadable {
		return false
	}
	return scriptPressCommits(script, page)
}

func pageScriptActivatesControl(script string) bool {
	lower := strings.ToLower(script)
	return strings.Contains(lower, ".click") || strings.Contains(lower, "click(") || strings.Contains(lower, ".submit") || strings.Contains(lower, "requestsubmit")
}

// scriptPressCommits reports a page-script press() that would submit the order.
// press("Enter") calls form.requestSubmit, so focus can be a field, not the button.
var pageScriptPressRe = regexp.MustCompile(`(?i)\bpress\s*\(\s*['"]([^'"]+)['"]`)

func scriptPressCommits(script string, page CheckoutPage) bool {
	for _, m := range pageScriptPressRe.FindAllStringSubmatch(script, -1) {
		key := strings.TrimSpace(m[1])
		if strings.TrimSpace(key) == "" && strings.Contains(m[1], " ") {
			key = "space"
		} else if strings.ContainsAny(key, " \t+") {
			continue
		}
		if checkoutScriptPressWouldCommit(key, page) {
			return true
		}
	}
	return false
}

// PendingCheckoutConfirmation reports the live confirmed amount for owner.
func PendingCheckoutConfirmation(owner string) (string, bool) {
	checkoutMu.Lock()
	defer checkoutMu.Unlock()
	c, ok := checkoutStore[strings.TrimSpace(owner)]
	if !ok || checkoutNow().After(c.expires) {
		return "", false
	}
	return c.amount, true
}
