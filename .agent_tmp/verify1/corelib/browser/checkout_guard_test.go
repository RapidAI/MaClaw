package browser

import (
	"strings"
	"testing"
	"time"
)

func spendUnboundCheckoutConfirmationForTest(owner, pageText string) error {
	_, err := spendCheckoutConfirmation(owner, pageText, "", "")
	return err
}

func recordCheckoutApprovalAmountForTest(owner, userText, pageText string) (string, string, string, bool) {
	question := CheckoutConfirmQuestionForPage("提交订单", nil, pageText)
	approvalID := IssueCheckoutApprovalID(question)
	amount, ok := RecordCheckoutConfirmationForApproval(owner, userText, question, approvalID)
	return amount, CheckoutQuestionFingerprint(question), approvalID, ok
}

func recordCheckoutApprovalForTest(owner, userText, pageText string) (string, string, bool) {
	_, questionHash, approvalID, ok := recordCheckoutApprovalAmountForTest(owner, userText, pageText)
	return questionHash, approvalID, ok
}

func TestIsCheckoutControl(t *testing.T) {
	block := []string{"提交订单", "立即付款", "确认支付", "去付款", "Place your order", "Pay now", "Buy Now", " 提交 订单 "}
	for _, l := range block {
		if !IsCheckoutControl(l, "") && !IsCheckoutControl(normalizeCheckoutText(l), "") {
			t.Errorf("not blocked: %q", l)
		}
	}
	allow := []string{"加入购物车", "Add to Cart", "去结算", "结算(2)", "待付款", "支付方式", "查看物流", "Proceed to checkout", ""}
	for _, l := range allow {
		if IsCheckoutControl(l, "") {
			t.Errorf("wrongly blocked: %q", l)
		}
	}
	if !IsCheckoutControl("", "#submitOrderPC_1") && !IsCheckoutControl("", "input[name=placeYourOrder1]") {
		t.Error("selector markers not matched")
	}
	if !IsCheckoutControl("", "input[name=placeYourOrder1]") {
		t.Error("amazon place order selector")
	}
	if IsCheckoutControl("支付密码", "") || IsCheckoutControl("请输入密码", "") || IsCheckoutControl("password", "") {
		t.Error("a password field is not the pay button")
	}
	if !IsCheckoutControl("使用密码支付", "") {
		t.Error("a pay button that mentions a password still commits")
	}
	if !IsCheckoutControl("待付款去支付", "") || !IsCheckoutControl("结算并支付", "") {
		t.Error("a pay verb next to a safe phrase still commits")
	}
	if IsCheckoutControl("确认支付方式", "") {
		t.Error("confirming the payment method is not the pay button")
	}
	if !IsCheckoutControl("立即支付方式", "") || !IsCheckoutControl("支付方式", ".pay-btn") {
		t.Error("an immediate pay label or a pay selector still commits")
	}
	if IsCheckoutControl("立即查看支付方式", "") {
		t.Error("viewing the payment method is not the pay button")
	}
}

func TestIsCashierURL(t *testing.T) {
	yes := []string{
		"https://cashier.alipay.com/standard/lightpay/x.htm",
		"https://excashier.alipay.com/standard/auth.htm",
		"https://pay.jd.com/x", "https://cashier.jd.com/payment/pay.action", "https://payc.m.jd.com/",
		"https://wx.tenpay.com/cgi-bin/x", "https://www.amazon.com/gp/buy/spc/handlers/display.html",
		"https://www.amazon.co.jp/checkout/p/x", "https://www.paypal.com/checkoutnow?token=1",
	}
	no := []string{
		"https://cart.taobao.com/cart.htm", "https://cart.jd.com/cart_index", "https://www.amazon.com/gp/cart/view.html",
		"https://item.taobao.com/item.htm?id=1", "https://www.alipay.com/", "https://order.jd.com/center/list.action", "not a url",
	}
	for _, u := range yes {
		if !IsCashierURL(u) {
			t.Errorf("cashier missed: %s", u)
		}
	}
	for _, u := range no {
		if IsCashierURL(u) {
			t.Errorf("not a cashier: %s", u)
		}
	}
}

func TestCheckoutConfirmationBoundToAmount(t *testing.T) {
	base := time.Unix(1_700_000_000, 0)
	checkoutNow = func() time.Time { return base }
	defer func() { checkoutNow = time.Now }()
	owner := "u1"
	ClearCheckoutConfirmation(owner)

	page := "应付总额 ¥128.50"
	if err := spendUnboundCheckoutConfirmationForTest(owner, page); err == nil || !isPolicyDenied(err) {
		t.Fatal("no confirmation must block")
	}
	if _, _, _, ok := recordCheckoutApprovalAmountForTest(owner, "好的", page); ok {
		t.Fatal("plain ok is not a confirmation")
	}
	if _, _, _, ok := recordCheckoutApprovalAmountForTest(owner, "确认支付", page); ok {
		t.Fatal("confirmation without amount must not count")
	}
	amt, approvalHash, approvalID, ok := recordCheckoutApprovalAmountForTest(owner, "确认支付 ¥128.5", page)
	if !ok || amt != "128.50" {
		t.Fatalf("got %q %v", amt, ok)
	}
	if err := TakeCheckoutConfirmationForApproval("other", page, approvalHash, approvalID); err == nil {
		t.Fatal("confirmation leaked to another owner")
	}
	if err := TakeCheckoutConfirmationForApproval(owner, "应付总额 ¥139.00", approvalHash, approvalID); err == nil {
		t.Fatal("amount mismatch must block")
	}
	if err := TakeCheckoutConfirmationForApproval(owner, "实付款：￥128.50 元", approvalHash, approvalID); err != nil {
		t.Fatalf("matching amount refused: %v", err)
	}
	if err := TakeCheckoutConfirmationForApproval(owner, "实付款：￥128.50", approvalHash, approvalID); err == nil {
		t.Fatal("confirmation must be single-use")
	}
	_, approvalHash, approvalID, _ = recordCheckoutApprovalAmountForTest(owner, "confirm payment $1,299.00", "Order total: $1,299.00")
	checkoutNow = func() time.Time { return base.Add(CheckoutConfirmTTL + time.Second) }
	if err := TakeCheckoutConfirmationForApproval(owner, "Order total: $1,299.00", approvalHash, approvalID); err == nil {
		t.Fatal("expired confirmation accepted")
	}
}

func TestCheckoutConfirmationMustMatchPayableTotal(t *testing.T) {
	owner := "payable-owner"
	t.Cleanup(func() { ClearCheckoutConfirmation(owner) })
	page := "商品价 ¥11.74\n运费 ¥2.00\n应付总额 ¥9.98"
	_, approvalHash, approvalID, ok := recordCheckoutApprovalAmountForTest(owner, "确认支付 ¥11.74", page)
	if !ok {
		t.Fatal("record")
	}
	if err := TakeCheckoutConfirmationForApproval(owner, page, approvalHash, approvalID); err == nil || !isPolicyDenied(err) {
		t.Fatalf("strikethrough amount approved the order: %v", err)
	}
	if got, ok := PendingCheckoutConfirmation(owner); !ok || got != "11.74" {
		t.Fatalf("mismatch dropped the confirmation %q %v", got, ok)
	}
	ClearCheckoutConfirmation(owner)
	_, approvalHash, approvalID, ok = recordCheckoutApprovalAmountForTest(owner, "确认支付 ¥9.98", page)
	if !ok {
		t.Fatal("record payable")
	}
	if err := TakeCheckoutConfirmationForApproval(owner, page, approvalHash, approvalID); err != nil {
		t.Fatal(err)
	}
}

func TestCheckoutAmountRequiresMonetaryMeaning(t *testing.T) {
	owner := "amount-grammar-owner"
	t.Cleanup(func() { ClearCheckoutConfirmation(owner) })
	approvalPage := "应付总额 1.43"
	if amount, _, _, ok := recordCheckoutApprovalAmountForTest(owner, "确认支付 1.43", approvalPage); !ok || amount != "1.43" {
		t.Fatalf("bare decimal confirmation = %q %v", amount, ok)
	}
	ClearCheckoutConfirmation(owner)
	if _, _, _, ok := recordCheckoutApprovalAmountForTest(owner, "确认支付 3701476014238337", approvalPage); ok {
		t.Fatal("bare order id became a payment amount")
	}
	if _, _, _, ok := recordCheckoutApprovalAmountForTest(owner, "确认支付 20", approvalPage); ok {
		t.Fatal("ambiguous bare integer became a payment amount")
	}
	if amount, _, _, ok := recordCheckoutApprovalAmountForTest(owner, "确认支付 20元", approvalPage); !ok || amount != "20.00" {
		t.Fatalf("unit-marked integer confirmation = %q %v", amount, ok)
	}

	page := "订单号 3701476014238337\n数量 2\n合计 20\n商品价 ¥1.43"
	amounts := pageAmounts(page)
	if amounts["3701476014238337.00"] || amounts["2.00"] {
		t.Fatalf("order id or quantity became page amounts: %#v", amounts)
	}
	if !amounts["20.00"] || !amounts["1.43"] {
		t.Fatalf("monetary page amounts missing: %#v", amounts)
	}
}

func TestCheckoutExecutionPermitIsSessionBoundAndSingleUse(t *testing.T) {
	owner := "permit-owner"
	page := "应付总额 ¥9.98"
	t.Cleanup(func() { ClearCheckoutConfirmation(owner) })
	approvalHash, approvalID, ok := recordCheckoutApprovalForTest(owner, "确认支付 ¥9.98", page)
	if !ok {
		t.Fatal("record")
	}
	session := &BrowserAgentSession{OwnerID: owner}
	if err := session.consumeCheckoutForExecution(page); err == nil {
		t.Fatal("browser guard directly spent the owner-wide staging approval")
	}
	if _, ok := PendingCheckoutConfirmation(owner); !ok {
		t.Fatal("refusing direct browser spend consumed the staged approval")
	}
	if err := session.TakeCheckoutConfirmationForExecution(page, approvalHash, approvalID); err != nil {
		t.Fatal(err)
	}
	if _, ok := PendingCheckoutConfirmation(owner); ok {
		t.Fatal("execution permit left the original confirmation spendable")
	}
	if err := session.consumeCheckoutForExecution(page); err != nil {
		t.Fatalf("session permit did not admit its one browser commit: %v", err)
	}
	if err := session.consumeCheckoutForExecution(page); err == nil {
		t.Fatal("execution permit was reusable")
	}

	approvalHash, approvalID, ok = recordCheckoutApprovalForTest(owner, "确认支付 ¥9.98", page)
	if !ok {
		t.Fatal("record cross-session")
	}
	first := &BrowserAgentSession{OwnerID: owner}
	other := &BrowserAgentSession{OwnerID: owner}
	if err := first.TakeCheckoutConfirmationForExecution(page, approvalHash, approvalID); err != nil {
		t.Fatal(err)
	}
	if err := other.consumeCheckoutForExecution(page); err == nil {
		t.Fatal("session-bound permit leaked to another browser session")
	}

	mutated := &BrowserAgentSession{OwnerID: owner}
	mutated.grantCheckoutExecutionPermit("9.98", checkoutExecutionPermitTTL)
	mutated.invalidateCheckoutExecutionPermit()
	if err := mutated.consumeCheckoutForExecution(page); err == nil {
		t.Fatal("permit survived an intervening mutation")
	}
}

func TestCheckoutScriptNeverConsumesAnExecutionPermit(t *testing.T) {
	owner := "script-permit-owner"
	page := "应付总额 ¥9.98"
	session := &BrowserAgentSession{OwnerID: owner}
	session.grantCheckoutExecutionPermit("9.98", checkoutExecutionPermitTTL)
	err := session.guardCheckoutScript(`[...document.querySelectorAll('a')].find(a=>a.innerText.includes('提交订单')).click()`)
	if err == nil || !strings.Contains(err.Error(), "不能用页面脚本") {
		t.Fatalf("checkout script err=%v", err)
	}
	if err := session.consumeCheckoutForExecution(page); err != nil {
		t.Fatalf("script consumed the execution permit before refusing: %v", err)
	}
}

// Static analysis can no longer prove which element a script activates:
// an aliased click is indistinguishable from a form helper. The runtime
// commit guard in the page harness is the enforcement point now, so the
// static layer only refuses direct naming, cashier pages and Enter
// commits — ordinary form operations on the order page must pass.
func TestCheckoutScriptAliasedClickIsRuntimeGuardedNotStaticallyBanned(t *testing.T) {
	script := `const b=[...document.querySelectorAll('button')].find(x=>x.innerText.includes('提交订单')); b.click()`
	if pageScriptNamesCheckout(script) {
		t.Fatal("test script was directly named; aliasing case did not exercise the runtime guard path")
	}
	page := CheckoutPage{Context: "收货地址 应付总额 ¥9.98"}
	if checkoutScriptPaymentRisk(script, page, false, true) {
		t.Fatal("aliased activation is enforced by the runtime commit guard, not a static ban on all order-page scripts")
	}
	ordinary := `const b=document.querySelector('#invoice'); b.click()`
	if checkoutScriptPaymentRisk(ordinary, page, false, true) {
		t.Fatal("ordinary form operation on the order page was statically blocked")
	}
	// Direct naming stays statically refused, and cashier pages stay strict.
	if !checkoutScriptPaymentRisk(`click("提交订单")`, page, false, true) {
		t.Fatal("directly named commit click was not statically refused")
	}
	if !checkoutScriptPaymentRisk(ordinary, page, true, true) {
		t.Fatal("cashier page script was not statically refused")
	}
}

func TestCheckoutConfirmationIsBoundToTheExactApprovalQuestion(t *testing.T) {
	owner := "question-bound-owner"
	page := "应付总额 ¥9.98"
	questionA := CheckoutConfirmQuestionForPage("提交订单", nil, page)
	questionB := CheckoutConfirmQuestionForPage("立即支付", nil, page)
	if CheckoutQuestionFingerprint(questionA) == CheckoutQuestionFingerprint(questionB) {
		t.Fatal("distinct informed checkout questions collided")
	}
	t.Cleanup(func() { ClearCheckoutConfirmation(owner) })
	approvalID := IssueCheckoutApprovalID(questionA)
	if _, ok := RecordCheckoutConfirmationForApproval(owner, "确认支付 ¥9.98", questionA, approvalID); !ok {
		t.Fatal("record")
	}
	session := &BrowserAgentSession{OwnerID: owner}
	if err := session.TakeCheckoutConfirmationForExecution(page, CheckoutQuestionFingerprint(questionB), approvalID); err == nil {
		t.Fatal("approval for one checkout question spent on another")
	}
	if _, ok := PendingCheckoutConfirmation(owner); !ok {
		t.Fatal("mismatched spend consumed the approval")
	}
	if err := spendUnboundCheckoutConfirmationForTest(owner, page); err == nil {
		t.Fatal("question-bound approval escaped into the unbound legacy spend path")
	}
	if err := session.TakeCheckoutConfirmationForExecution(page, CheckoutQuestionFingerprint(questionA)); err == nil {
		t.Fatal("question fingerprint without its one-time ticket was accepted")
	}
	if err := session.TakeCheckoutConfirmationForExecution(page, CheckoutQuestionFingerprint(questionA), approvalID); err != nil {
		t.Fatalf("exact approval question was rejected: %v", err)
	}
	if _, ok := PendingCheckoutConfirmation(owner); ok {
		t.Fatal("exact approval was not single-use")
	}
}

func TestInformedCheckoutQuestionRequiresHostCheckoutSnapshot(t *testing.T) {
	if !InformedCheckoutQuestion(CheckoutConfirmQuestionForPage("提交订单", nil, "应付总额 1.43")) {
		t.Fatal("host checkout question rejected")
	}
	if InformedCheckoutQuestion("确认支付 1.43") || InformedCheckoutQuestion("普通问题：确认支付 1.43") {
		t.Fatal("bare payment text treated as an informed checkout snapshot")
	}
}

func TestCheckoutConfirmationRequiresAnApprovalTicket(t *testing.T) {
	owner := "ticket-required-owner"
	t.Cleanup(func() { ClearCheckoutConfirmation(owner) })
	question := CheckoutConfirmQuestionForPage("提交订单", nil, "应付总额 1.43")
	if _, ok := RecordCheckoutConfirmationForApproval(owner, "确认支付 1.43", question, ""); ok {
		t.Fatal("approval without its one-time ticket was recorded")
	}
	if _, ok := RecordCheckoutConfirmationForApproval(owner, "确认支付 1.43", "确认支付 1.43", newCheckoutApprovalID()); ok {
		t.Fatal("approval outside the informed checkout question was recorded")
	}
	if _, ok := RecordCheckoutConfirmationForApproval(owner, "确认支付 1.43", question, "model-forged-ticket"); ok {
		t.Fatal("a model-invented approval ticket was recorded")
	}
	if _, pending := PendingCheckoutConfirmation(owner); pending {
		t.Fatal("ticketless, forged, or uninformed text became a payment capability")
	}

	issued := IssueCheckoutApprovalID(question)
	if _, ok := RecordCheckoutConfirmationForApproval(owner, "确认支付 1.43", question, issued); !ok {
		t.Fatal("host-issued approval ticket was not recorded")
	}
	if _, ok := RecordCheckoutConfirmationForApproval(owner, "确认支付 1.43", question, "model-forged-ticket"); ok {
		t.Fatal("a model-invented approval ticket overwrote a live approval")
	}
	if amount, pending := PendingCheckoutConfirmation(owner); !pending || amount != "1.43" {
		t.Fatalf("forged ticket disturbed the live approval: amount=%q pending=%v", amount, pending)
	}
}

func TestPageScriptNamesCheckout(t *testing.T) {
	if !pageScriptNamesCheckout(`[...document.querySelectorAll('a')].find(a=>a.innerText.includes('提交订单')).click()`) {
		t.Fatal("script clicking 提交订单 not caught")
	}
	if pageScriptNamesCheckout(`document.querySelector('#J_LinkBasket').click() // 加入购物车`) {
		t.Fatal("add-to-cart script wrongly caught")
	}
	if !pageScriptNamesCheckout(`await click(".pay-btn")`) {
		t.Fatal("pay button selector not caught")
	}
	if !pageScriptNamesCheckout(`document.querySelector('.go-pay').click()`) {
		t.Fatal("go-pay selector not caught")
	}
	if pageScriptNamesCheckout(`await click("#J_LinkBasket")`) {
		t.Fatal("cart selector wrongly caught")
	}
	if pageScriptNamesCheckout(`await click("支付密码")`) {
		t.Fatal("clicking the password field is not the pay button")
	}
	if !pageScriptNamesCheckout(`await click("使用密码支付")`) {
		t.Fatal("a pay button that mentions a password must still be caught")
	}
	if pageScriptNamesCheckout(`await click("支付方式")`) || pageScriptNamesCheckout(`await click("待付款")`) || pageScriptNamesCheckout(`await click("支付宝账号")`) || pageScriptNamesCheckout(`await click("确认支付方式")`) {
		t.Fatal("a payment method, an unpaid order, or an account row is not the pay button")
	}
	if !pageScriptNamesCheckout(`await click("待付款去支付")`) || !pageScriptNamesCheckout(`await click("立即支付方式")`) || !pageScriptNamesCheckout("await click(\"提交 订单\")") {
		t.Fatal("a pay verb beside an unpaid-order or method label must be caught")
	}
	if pageScriptNamesCheckout("await click(\"支付方式\")\n// 立即刷新") {
		t.Fatal("立即 elsewhere must not turn the payment method into pay")
	}
	if !pageScriptNamesCheckout(`await click("支付方式"); await click("立即支付")`) {
		t.Fatal("a later pay click must still be caught")
	}
	if pageScriptNamesCheckout("var t=document.body.innerText; var has=t.includes('提交订单'); document.querySelector('#publish').click()") {
		t.Fatal("reading order text must not poison an unrelated publish click")
	}
	if pageScriptNamesCheckout(`var t=document.body.innerText.replace(/\s+/g,' ');
if(t.includes('提交订单')) console.log(t)
document.querySelector('#publish').click()`) {
		t.Fatal("a read-only checkout string in one statement must not poison another click")
	}
}

func TestCheckoutApprovalTicketCannotBeReplayedAfterSpend(t *testing.T) {
	owner := "owner-checkout-ticket-replay"
	ClearCheckoutConfirmation(owner)
	t.Cleanup(func() { ClearCheckoutConfirmation(owner) })
	page := "应付总额 ¥6.30"
	question := CheckoutConfirmQuestionForPage("提交订单", nil, page)
	approvalID := IssueCheckoutApprovalID(question)
	if _, ok := RecordCheckoutConfirmationForApproval(owner, "确认支付 6.30", question, approvalID); !ok {
		t.Fatal("initial approval was not recorded")
	}
	if err := TakeCheckoutConfirmationForApproval(owner, page, CheckoutQuestionFingerprint(question), approvalID); err != nil {
		t.Fatalf("initial approval did not spend: %v", err)
	}
	if _, ok := RecordCheckoutConfirmationForApproval(owner, "确认支付 6.30", question, approvalID); ok {
		t.Fatal("a duplicated answer replayed the spent approval ticket")
	}
	if _, ok := PendingCheckoutConfirmation(owner); ok {
		t.Fatal("ticket replay recreated a spendable capability")
	}
}
