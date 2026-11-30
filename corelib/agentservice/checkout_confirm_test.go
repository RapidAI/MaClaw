package agentservice

import (
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/browser"
)

func TestUserMessageRecordsCheckoutConfirmation(t *testing.T) {
	p := Principal{TenantID: "t", UserID: "u-checkout"}
	owner := memoryOwnerIDForPrincipal(p)
	browser.ClearCheckoutConfirmation(owner)
	recordUserCheckoutConfirmation(ExecuteRequest{Principal: p, Message: Message{Content: "帮我把购物车结算一下"}})
	if _, ok := browser.PendingCheckoutConfirmation(owner); ok {
		t.Fatal("ordinary request must not confirm a payment")
	}
	recordUserCheckoutConfirmation(ExecuteRequest{Principal: p, Message: Message{Content: "确认支付 ¥99"}})
	if amt, ok := browser.PendingCheckoutConfirmation(owner); !ok || amt != "99.00" {
		t.Fatalf("got %q %v", amt, ok)
	}
	browser.ClearCheckoutConfirmation(owner)
}

// A hub-bound desktop bot's guard looks the confirmation up under the Hub
// person (hub_tenant_id:hub_user_id), not the MaClaw service principal, so the
// record must land under both owners.
func TestHubBotMessageRecordsCheckoutConfirmationForHubPerson(t *testing.T) {
	hubOwner := "tenant_default:u_hub_person"
	browser.ClearCheckoutConfirmation(hubOwner)
	t.Cleanup(func() { browser.ClearCheckoutConfirmation(hubOwner) })
	recordUserCheckoutConfirmation(ExecuteRequest{
		Principal: Principal{TenantID: "tenant_uuid", UserID: "user_uuid"},
		Instance:  Instance{Metadata: map[string]string{"hub_tenant_id": "tenant_default", "hub_user_id": "u_hub_person"}},
		Message:   Message{Content: "确认支付 ¥3.50"},
	})
	if amt, ok := browser.PendingCheckoutConfirmation(hubOwner); !ok || amt != "3.50" {
		t.Fatalf("hub person confirmation missing: %q %v", amt, ok)
	}
}
