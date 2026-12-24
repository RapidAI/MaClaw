package botmailbox

import "github.com/RapidAI/CodeClaw/corelib/mailbox"

// RelayToolName is the internal local-relay MCP tool name on server "maclaw"
// used by MaClawSrv to relay mailbox operations through the owner's online
// MaClaw GUI when the cloud runtime cannot directly reach the mail or OAuth
// server (for example Gmail OAuth/IMAP from a server without Google access).
const RelayToolName = "mailbox_relay"

// RelayRequest carries one mailbox peer operation from MaClawSrv to the
// owner's MaClaw GUI over local-relay. No secret or token travels here; the
// GUI reads its own keyring after verifying the mailbox is granted to MBot.
type RelayRequest struct {
	Op             string                   `json:"op"`
	AccountID      string                   `json:"account_id"`
	AccountAddress string                   `json:"account_address,omitempty"`
	Box            string                   `json:"box,omitempty"`
	Limit          int                      `json:"limit,omitempty"`
	UID            uint32                   `json:"uid,omitempty"`
	Offset         int                      `json:"offset,omitempty"`
	Query          string                   `json:"query,omitempty"`
	Index          int                      `json:"index,omitempty"`
	Message        *mailbox.OutboundMessage `json:"message,omitempty"`
	Organize       *mailbox.OrganizeRequest `json:"organize,omitempty"`
	DeleteRequest  *mailbox.DeleteRequest   `json:"delete_request,omitempty"`
	DeletePlan     *mailbox.DeletePlan      `json:"delete_plan,omitempty"`
}

// RelayResponse carries the typed result of one relayed mailbox operation.
type RelayResponse struct {
	Summaries     []mailbox.MessageSummary `json:"summaries,omitempty"`
	Body          *mailbox.Body            `json:"body,omitempty"`
	Attachment    *mailbox.Attachment      `json:"attachment,omitempty"`
	Count         int                      `json:"count,omitempty"`
	DeletePreview *mailbox.DeletePreview   `json:"delete_preview,omitempty"`
	DeleteResult  *mailbox.DeleteResult    `json:"delete_result,omitempty"`
	ErrorClass    string                   `json:"error_class,omitempty"`
	ErrorMessage  string                   `json:"error_message,omitempty"`
}
