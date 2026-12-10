package agentservice

import "strings"

// userAnswerText returns the person's own words for a host control-plane
// rail (checkout confirmation, mailbox confirmation).
//
// The turn text is not always what the person typed. A turn that answers a
// pending ask_user question, or that continues a durable commitment, carries
// the host's composed prompt instead: the question hint, the commitment
// spec, or both. Such a composed text never equals the answer, so a rail
// that compares it against the answer word can never be satisfied.
//
// The service keeps the admitted answer next to the composed text:
// RawUserContent is the exact text the person sent, and ResolvedUserContent
// is the host-canonical form of it (a button token such as "A" resolved to
// the option label it stands for). The rails read those, and fall back to
// the turn text for hosts that admit no answer of their own.
func userAnswerText(req ExecuteRequest) string {
	text := strings.TrimSpace(req.ResolvedUserContent)
	if text == "" {
		text = strings.TrimSpace(req.RawUserContent)
	}
	if text == "" {
		text = strings.TrimSpace(req.Message.Content)
	}
	return text
}
