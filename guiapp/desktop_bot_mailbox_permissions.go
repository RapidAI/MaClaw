package guiapp

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/botmailbox"
	"github.com/RapidAI/CodeClaw/corelib/mailbox"
)

// BotMailboxPermissionList is the MBot permission-page view. Local account
// rows come from this GUI; the granted bit is Hub's team-wide permission row.
// No secret or secret reference is included.
func (a *App) BotMailboxPermissionList() ([]map[string]interface{}, error) {
	if a == nil {
		return nil, errDesktopBotUnavailable
	}
	cfg, err := a.LoadConfig()
	if err != nil {
		return nil, err
	}
	var view botmailbox.View
	if err := a.desktopBotCall(context.Background(), http.MethodGet, "/api/v1/bots/mailbox-permissions", nil, &view, 20*time.Second); err != nil {
		return nil, err
	}
	grants := map[string]botmailbox.Grant{}
	for _, grant := range view.Items {
		grants[grant.ID] = grant
	}
	rows := make([]map[string]interface{}, 0, len(cfg.MailboxAccounts)+len(grants))
	seen := map[string]bool{}
	for _, account := range cfg.MailboxAccounts {
		grant, granted := grants[account.ID]
		seen[account.ID] = true
		rows = append(rows, botMailboxPermissionRow(account.ID, account.Name, account.Address, account.Enabled,
			account.Inbound != nil, account.Outbound != nil,
			a.mailboxHasSecret(account.ID, mailbox.SideInbound), a.mailboxHasSecret(account.ID, mailbox.SideOutbound),
			true, granted, grant.UpdatedAt))
	}
	// A cloud grant whose local mailbox was deleted remains visible so the
	// person can revoke it instead of leaving an orphaned cloud secret.
	for id, grant := range grants {
		if seen[id] {
			continue
		}
		rows = append(rows, botMailboxPermissionRow(id, grant.Name, grant.Address, grant.Enabled,
			grant.CanReceive, grant.CanSend, false, false, false, true, grant.UpdatedAt))
	}
	sort.Slice(rows, func(i, j int) bool {
		ni, _ := rows[i]["name"].(string)
		nj, _ := rows[j]["name"].(string)
		if ni == nj {
			idi, _ := rows[i]["id"].(string)
			idj, _ := rows[j]["id"].(string)
			return idi < idj
		}
		return ni < nj
	})
	return rows, nil
}

func botMailboxPermissionRow(id, name, address string, enabled, canReceive, canSend, hasInboundSecret, hasOutboundSecret, local, granted bool, updatedAt string) map[string]interface{} {
	return map[string]interface{}{
		"id": id, "name": name, "address": address, "enabled": enabled,
		"can_receive": canReceive, "can_send": canSend,
		"has_inbound_secret": hasInboundSecret, "has_outbound_secret": hasOutboundSecret,
		"local": local, "granted": granted, "updated_at": updatedAt,
	}
}

// SetBotMailboxPermission grants or revokes one local mailbox for the whole
// MBot team. Granting reads the already saved keyring secret only after the
// user explicitly asked for that mailbox to be shared with the cloud runtime.
func (a *App) SetBotMailboxPermission(id string, granted bool) ([]map[string]interface{}, error) {
	if a == nil {
		return nil, errDesktopBotUnavailable
	}
	id = strings.TrimSpace(id)
	if !mailbox.ValidID(id) {
		return nil, errors.New("邮箱标识无效")
	}
	path := "/api/v1/bots/mailbox-permissions/" + url.PathEscape(id)
	if !granted {
		if err := a.desktopBotCall(context.Background(), http.MethodDelete, path, nil, nil, 30*time.Second); err != nil {
			return nil, err
		}
		return a.BotMailboxPermissionList()
	}
	cfg, err := a.LoadConfig()
	if err != nil {
		return nil, err
	}
	var account mailbox.Account
	found := false
	for _, item := range cfg.MailboxAccounts {
		if item.ID == id {
			account = item
			found = true
			break
		}
	}
	if !found {
		return nil, errors.New("没有这个邮箱")
	}
	sync := botmailbox.SyncRequest{Account: account, Signatures: append([]mailbox.Signature(nil), cfg.MailboxSignatures...)}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if account.Inbound != nil {
		secret, err := a.mailboxSecret(ctx, mailbox.SecretRef(account.ID, mailbox.SideInbound))
		if err != nil || strings.TrimSpace(secret) == "" {
			return nil, errors.New(mailbox.MsgNoSecret)
		}
		sync.Secrets = append(sync.Secrets, botmailbox.Secret{Side: mailbox.SideInbound, Secret: secret})
	}
	if account.Outbound != nil {
		secret, err := a.mailboxSecret(ctx, mailbox.SecretRef(account.ID, mailbox.SideOutbound))
		if err != nil || strings.TrimSpace(secret) == "" {
			return nil, errors.New(mailbox.MsgNoSecret)
		}
		sync.Secrets = append(sync.Secrets, botmailbox.Secret{Side: mailbox.SideOutbound, Secret: secret})
	}
	var view botmailbox.View
	if err := a.desktopBotCall(context.Background(), http.MethodPut, path, sync, &view, 40*time.Second); err != nil {
		return nil, err
	}
	if strings.TrimSpace(view.Warning) != "" {
		return nil, errors.New(view.Warning)
	}
	return a.BotMailboxPermissionList()
}
