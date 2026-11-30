package agentservice

import (
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/browser"
)

// recordUserCheckoutConfirmation lets the user's own message, and nothing
// the model writes, unlock one order-submit or payment click. The browser
// guard binds it to the amount visible on the page.
func recordUserCheckoutConfirmation(req ExecuteRequest) {
	text := strings.TrimSpace(req.Message.Content)
	if text == "" {
		return
	}
	browser.RecordCheckoutConfirmation(memoryOwnerIDForPrincipal(req.Principal), text)
	// A hub-bound desktop bot's checkout guard keys on the Hub person
	// (hub_tenant_id:hub_user_id), a different account from the MaClaw
	// service principal. Record under that owner too or the person's
	// 确认支付 is stored where the guard never looks.
	tenant, user := strings.TrimSpace(req.Instance.Metadata["hub_tenant_id"]), strings.TrimSpace(req.Instance.Metadata["hub_user_id"])
	if user != "" {
		if tenant != "" {
			user = tenant + ":" + user
		}
		browser.RecordCheckoutConfirmation(user, text)
	}
}
