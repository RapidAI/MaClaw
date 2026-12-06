// Package botmailbox carries the redacted grant view and the privileged
// synchronization payload for mailboxes an owner explicitly lets the MBot
// team use. Secrets appear only in SyncRequest, never in Grant or View.
package botmailbox

import (
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/mailbox"
)

// Secret is one side of one mailbox credential while it is in transit from
// the owner's MaClaw GUI to that owner's MaClawSrv secret store.
type Secret struct {
	Side   string `json:"side"`
	Secret string `json:"secret"`
}

// SyncRequest is the privileged upsert body. It is intentionally shared by
// the GUI→Hub and Hub→MaClawSrv hops so neither hop invents a second secret
// envelope. Signatures are synced because send rendering is host-owned.
type SyncRequest struct {
	Account    mailbox.Account     `json:"account"`
	Signatures []mailbox.Signature `json:"signatures,omitempty"`
	Secrets    []Secret            `json:"secrets,omitempty"`
}

// Grant is the team-wide, redacted permission row stored on Hub.
type Grant struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Address    string `json:"address"`
	Enabled    bool   `json:"enabled"`
	CanReceive bool   `json:"can_receive"`
	CanSend    bool   `json:"can_send"`
	UpdatedAt  string `json:"updated_at,omitempty"`
}

// View is the redacted settings payload.
type View struct {
	Items   []Grant `json:"items"`
	Warning string  `json:"warning,omitempty"`
}

func GrantOf(account mailbox.Account, updatedAt string) Grant {
	return Grant{
		ID: strings.TrimSpace(account.ID), Name: strings.TrimSpace(account.Name), Address: strings.TrimSpace(account.Address),
		Enabled: account.Enabled, CanReceive: account.Inbound != nil, CanSend: account.Outbound != nil,
		UpdatedAt: strings.TrimSpace(updatedAt),
	}
}

func ValidSecretSide(side string) bool {
	return side == mailbox.SideInbound || side == mailbox.SideOutbound
}
