package agentservice

import (
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/browser"
)

func checkoutPendingSession(question string) Session {
	return Session{Metadata: map[string]string{
		sessionMetaPendingAskUser:         "true",
		sessionMetaPendingAskUserQuestion: question,
		sessionMetaPendingAskUserContext:  browser.CheckoutApprovalContext(browser.IssueCheckoutApprovalID(question)),
	}}
}

func TestUserMessageRecordsCheckoutConfirmation(t *testing.T) {
	p := Principal{TenantID: "t", UserID: "u-checkout"}
	owner := memoryOwnerIDForPrincipal(p)
	browser.ClearCheckoutConfirmation(owner)
	recordUserCheckoutConfirmation(ExecuteRequest{Principal: p, Message: Message{Content: "帮我把购物车结算一下"}})
	if _, ok := browser.PendingCheckoutConfirmation(owner); ok {
		t.Fatal("ordinary request must not confirm a payment")
	}
	recordUserCheckoutConfirmation(ExecuteRequest{Principal: p, Message: Message{Content: "确认支付 ¥99"}})
	if _, ok := browser.PendingCheckoutConfirmation(owner); ok {
		t.Fatal("unsolicited payment text must not become an informed capability")
	}
	question := browser.CheckoutConfirmQuestionForPage("提交订单", nil, "应付总额 ¥99")
	recordUserCheckoutConfirmation(ExecuteRequest{Principal: p, Session: checkoutPendingSession(question), Message: Message{Content: "确认支付 ¥99"}})
	if amt, ok := browser.PendingCheckoutConfirmation(owner); !ok || amt != "99.00" {
		t.Fatalf("got %q %v", amt, ok)
	}
	browser.ClearCheckoutConfirmation(owner)
}

// A hub-bound desktop bot's guard looks the confirmation up under the Hub
// person (hub_tenant_id:hub_user_id), not the MaClaw service principal. The
// grant must have that one canonical owner rather than a second copy.
func TestHubBotMessageRecordsCheckoutConfirmationForHubPerson(t *testing.T) {
	hubOwner := "tenant_default:u_hub_person"
	browser.ClearCheckoutConfirmation(hubOwner)
	t.Cleanup(func() { browser.ClearCheckoutConfirmation(hubOwner) })
	recordUserCheckoutConfirmation(ExecuteRequest{
		Principal: Principal{TenantID: "tenant_uuid", UserID: "user_uuid"},
		Instance:  Instance{Metadata: map[string]string{"hub_tenant_id": "tenant_default", "hub_user_id": "u_hub_person"}},
		Session:   checkoutPendingSession(browser.CheckoutConfirmQuestionForPage("提交订单", nil, "应付总额 ¥3.50")),
		Message:   Message{Content: "确认支付 ¥3.50"},
	})
	if amt, ok := browser.PendingCheckoutConfirmation(hubOwner); !ok || amt != "3.50" {
		t.Fatalf("hub person confirmation missing: %q %v", amt, ok)
	}
	serviceOwner := memoryOwnerIDForPrincipal(Principal{TenantID: "tenant_uuid", UserID: "user_uuid"})
	if _, ok := browser.PendingCheckoutConfirmation(serviceOwner); ok {
		t.Fatal("one approval was duplicated as a second service-principal capability")
	}
}

// A pending ask-user answer is wrapped for the model with the assistant's
// original question. That question itself contains an example confirmation
// amount, so the approval rail must read the admitted user text rather than
// the wrapped effective prompt; otherwise it records the example amount.
func TestPendingAskAnswerRecordsRawCheckoutConfirmation(t *testing.T) {
	p := Principal{TenantID: "t", UserID: "u-checkout-raw"}
	owner := memoryOwnerIDForPrincipal(p)
	browser.ClearCheckoutConfirmation(owner)
	t.Cleanup(func() { browser.ClearCheckoutConfirmation(owner) })

	raw := "确认支付  1.43"
	question := browser.CheckoutConfirmQuestion("页面脚本", nil)
	wrapped := agent.FormatPendingAskUserAnswerHint(question, raw, "")
	recordUserCheckoutConfirmation(ExecuteRequest{
		Principal:      p,
		Session:        checkoutPendingSession(question),
		Message:        Message{Content: wrapped},
		RawUserContent: raw,
	})
	if amt, ok := browser.PendingCheckoutConfirmation(owner); !ok || amt != "1.43" {
		t.Fatalf("raw user confirmation amount = %q %v, want 1.43", amt, ok)
	}
}

func TestResolvedStructuredCheckoutChoiceRecordsConfirmation(t *testing.T) {
	p := Principal{TenantID: "t", UserID: "u-checkout-choice"}
	owner := memoryOwnerIDForPrincipal(p)
	browser.ClearCheckoutConfirmation(owner)
	t.Cleanup(func() { browser.ClearCheckoutConfirmation(owner) })
	recordUserCheckoutConfirmation(ExecuteRequest{
		Principal:           p,
		Session:             checkoutPendingSession(browser.CheckoutConfirmQuestionForPage("提交订单", nil, "应付总额 1.43")),
		Message:             Message{Content: "wrapped answer"},
		RawUserContent:      "1",
		ResolvedUserContent: "确认支付 1.43",
	})
	if amt, ok := browser.PendingCheckoutConfirmation(owner); !ok || amt != "1.43" {
		t.Fatalf("structured choice confirmation=%q %v", amt, ok)
	}
}

func TestIsolatedHubBotCheckoutConfirmationIsInstanceBound(t *testing.T) {
	hubOwner := "tenant_default:u_scoped_person"
	scoped := browser.CheckoutOwnerForInstance(hubOwner, "inst-bot-1")
	browser.ClearCheckoutConfirmation(hubOwner)
	browser.ClearCheckoutConfirmation(scoped)
	t.Cleanup(func() {
		browser.ClearCheckoutConfirmation(hubOwner)
		browser.ClearCheckoutConfirmation(scoped)
	})
	recordUserCheckoutConfirmation(ExecuteRequest{
		Principal: Principal{TenantID: "tenant_uuid", UserID: "user_uuid"},
		Instance: Instance{
			ID: "inst-bot-1",
			Metadata: map[string]string{
				"hub_tenant_id":   "tenant_default",
				"hub_user_id":     "u_scoped_person",
				"hub_desktop_bot": "bot_1",
			},
		},
		Session: checkoutPendingSession(browser.CheckoutConfirmQuestionForPage("提交订单", nil, "应付总额 ¥3.50")),
		Message: Message{Content: "确认支付 ¥3.50"},
	})
	if _, ok := browser.PendingCheckoutConfirmation(hubOwner); ok {
		t.Fatal("isolated bot confirmation leaked to the person-wide owner")
	}
	if amt, ok := browser.PendingCheckoutConfirmation(scoped); !ok || amt != "3.50" {
		t.Fatalf("instance-scoped confirmation=%q %v", amt, ok)
	}
}

func TestCheckoutConfirmationCarriesHiddenApprovalTicket(t *testing.T) {
	p := Principal{TenantID: "t", UserID: "u-checkout-ticket"}
	owner := memoryOwnerIDForPrincipal(p)
	browser.ClearCheckoutConfirmation(owner)
	t.Cleanup(func() { browser.ClearCheckoutConfirmation(owner) })
	page := "应付总额 ¥4.20"
	question := browser.CheckoutConfirmQuestionForPage("提交订单", nil, page)
	sess := checkoutPendingSession(question)
	validTicket := browser.ParseCheckoutApprovalID(sess.Metadata[sessionMetaPendingAskUserContext])
	otherTicket := browser.IssueCheckoutApprovalID(question)
	if validTicket == "" || otherTicket == "" || validTicket == otherTicket {
		t.Fatalf("test tickets invalid: valid=%q other=%q", validTicket, otherTicket)
	}
	recordUserCheckoutConfirmation(ExecuteRequest{
		Principal: p,
		Session:   sess,
		Message:   Message{Content: "确认支付 4.20"},
	})
	hash := browser.CheckoutQuestionFingerprint(question)
	if err := browser.TakeCheckoutConfirmationForApproval(owner, page, hash, otherTicket); err == nil {
		t.Fatal("approval ticket mismatch was spendable")
	}
	if _, ok := browser.PendingCheckoutConfirmation(owner); !ok {
		t.Fatal("ticket mismatch consumed the approval")
	}
	if err := browser.TakeCheckoutConfirmationForApproval(owner, page, hash, validTicket); err != nil {
		t.Fatalf("correct approval ticket rejected: %v", err)
	}
}
