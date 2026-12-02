package agentservice

import (
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/browser"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// recordUserCheckoutConfirmation lets the user's own message, and nothing
// the model writes, unlock one order-submit or payment click. The browser
// guard binds it to the amount visible on the page.
func recordUserCheckoutConfirmation(req ExecuteRequest) {
	text := strings.TrimSpace(req.ResolvedUserContent)
	if text == "" {
		text = strings.TrimSpace(req.RawUserContent)
	}
	if text == "" {
		text = strings.TrimSpace(req.Message.Content)
	}
	if text == "" {
		return
	}
	// A typed payment confirmation is meaningful only as the answer to the
	// host-generated checkout snapshot. Bare "confirm amount" text sent
	// outside that question is not an informed grant and must not become a
	// spendable capability.
	question := ""
	if strings.TrimSpace(req.Session.Metadata[sessionMetaPendingAskUser]) == "true" {
		candidate := strings.TrimSpace(req.Session.Metadata[sessionMetaPendingAskUserQuestion])
		if browser.InformedCheckoutQuestion(candidate) {
			question = candidate
		}
	}
	if question == "" {
		return
	}
	approvalID := browser.ParseCheckoutApprovalID(req.Session.Metadata[sessionMetaPendingAskUserContext])
	instanceID := ""
	if desktop.ValidBotID(strings.TrimSpace(req.Instance.Metadata["hub_desktop_bot"])) {
		instanceID = strings.TrimSpace(req.Instance.ID)
	}
	// A hub-bound desktop bot's checkout guard keys on the Hub person
	// (hub_tenant_id:hub_user_id), a different account from the MaClaw
	// service principal. Write exactly one canonical capability: duplicating
	// the grant under both identities would make one person answer spendable
	// twice, and cancellation would have to know to revoke both copies.
	owner := memoryOwnerIDForPrincipal(req.Principal)
	tenant, user := strings.TrimSpace(req.Instance.Metadata["hub_tenant_id"]), strings.TrimSpace(req.Instance.Metadata["hub_user_id"])
	if user != "" {
		if tenant != "" {
			user = tenant + ":" + user
		}
		owner = user
	}
	browser.RecordCheckoutConfirmationForApproval(browser.CheckoutOwnerForInstance(owner, instanceID), text, question, approvalID)
}
