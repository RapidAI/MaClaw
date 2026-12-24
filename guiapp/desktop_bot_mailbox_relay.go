package guiapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/botmailbox"
	"github.com/RapidAI/CodeClaw/corelib/mailbox"
	"github.com/RapidAI/CodeClaw/corelib/security"
)

// botMailboxRelayVerifyOverride lets unit tests verify relay dispatch without
// hitting a live Hub.
var botMailboxRelayVerifyOverride func(ctx context.Context, accountID, accountAddress string) error

func (a *App) verifyBotMailboxGranted(ctx context.Context, accountID, accountAddress string) error {
	if botMailboxRelayVerifyOverride != nil {
		return botMailboxRelayVerifyOverride(ctx, accountID, accountAddress)
	}
	var view botmailbox.View
	if err := a.desktopBotCall(ctx, http.MethodGet, "/api/v1/mailbox-permissions", nil, &view, 15*time.Second); err != nil {
		return fmt.Errorf("无法确认邮箱授权状态：%w", err)
	}
	wantID := strings.TrimSpace(accountID)
	wantAddr := strings.TrimSpace(accountAddress)
	for _, grant := range view.Items {
		if !grant.Enabled {
			continue
		}
		if wantID != "" && grant.ID == wantID {
			return nil
		}
		if wantAddr != "" && strings.EqualFold(strings.TrimSpace(grant.Address), wantAddr) {
			return nil
		}
	}
	return errors.New("该邮箱未授权给 MBot，无法通过本机中继访问")
}

func findLocalMailboxForRelay(accounts []mailbox.Account, accountID, accountAddress string) (mailbox.Account, bool) {
	wantID := strings.TrimSpace(accountID)
	wantAddr := strings.TrimSpace(accountAddress)
	if wantID != "" {
		for _, acc := range accounts {
			if acc.ID == wantID && acc.Enabled {
				return acc, true
			}
		}
	}
	if wantAddr != "" {
		for _, acc := range accounts {
			if acc.Enabled && strings.EqualFold(strings.TrimSpace(acc.Address), wantAddr) {
				return acc, true
			}
		}
	}
	return mailbox.Account{}, false
}

func encodeMailboxRelayError(err error) string {
	resp := botmailbox.RelayResponse{ErrorClass: "connect", ErrorMessage: err.Error()}
	var ce *mailbox.ClassError
	if errors.As(err, &ce) && ce != nil {
		if strings.TrimSpace(ce.Class) != "" {
			resp.ErrorClass = ce.Class
		}
		if strings.TrimSpace(ce.Message) != "" {
			resp.ErrorMessage = ce.Message
		}
	}
	raw, _ := json.Marshal(resp)
	return string(raw)
}

// localRelayMailbox executes one mailbox peer operation on this computer on
// behalf of a cloud bot when MaClawSrv cannot directly reach the mail or OAuth
// server. Access is gated by the owner's explicit Hub mailbox grant.
func (a *App) localRelayMailbox(ctx context.Context, argsJSON string) (string, error) {
	if a == nil {
		return "", errors.New("mailbox relay is unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var req botmailbox.RelayRequest
	if err := json.Unmarshal([]byte(strings.TrimSpace(argsJSON)), &req); err != nil {
		return "", fmt.Errorf("invalid mailbox relay request: %w", err)
	}
	if err := a.verifyBotMailboxGranted(ctx, req.AccountID, req.AccountAddress); err != nil {
		return "", err
	}
	cfg, err := a.LoadConfig()
	if err != nil {
		return "", err
	}
	account, ok := findLocalMailboxForRelay(cfg.MailboxAccounts, req.AccountID, req.AccountAddress)
	if !ok {
		return encodeMailboxRelayError(&mailbox.ClassError{Class: "not_found", Message: mailbox.MsgNotConfigured}), nil
	}
	side := mailbox.SideInbound
	ref := account.SecretRefInbound
	if req.Op == "send" {
		side = mailbox.SideOutbound
		ref = account.SecretRefOutbound
	}
	if strings.TrimSpace(ref) == "" {
		ref = mailbox.SecretRef(account.ID, side)
	}
	secret, err := a.mailboxSecret(ctx, ref)
	if err != nil {
		return encodeMailboxRelayError(err), nil
	}
	_, reader, sender := a.mailboxIO()
	deleter := mailboxToolDeleter
	if deleter == nil {
		deleter = mailbox.DeleterFromReader(reader)
	}

	var resp botmailbox.RelayResponse
	switch req.Op {
	case "list":
		if reader == nil {
			return encodeMailboxRelayError(&mailbox.ClassError{Class: "connect", Message: mailbox.MsgConnect}), nil
		}
		items, opErr := reader.List(ctx, account, secret, req.Box, req.Limit)
		if opErr != nil {
			return encodeMailboxRelayError(opErr), nil
		}
		resp.Summaries = items
	case "read":
		if reader == nil {
			return encodeMailboxRelayError(&mailbox.ClassError{Class: "connect", Message: mailbox.MsgConnect}), nil
		}
		body, opErr := reader.Read(ctx, account, secret, req.Box, req.UID, req.Offset)
		if opErr != nil {
			return encodeMailboxRelayError(opErr), nil
		}
		resp.Body = &body
	case "search":
		if reader == nil {
			return encodeMailboxRelayError(&mailbox.ClassError{Class: "connect", Message: mailbox.MsgConnect}), nil
		}
		items, opErr := reader.Search(ctx, account, secret, req.Box, req.Query, req.Limit)
		if opErr != nil {
			return encodeMailboxRelayError(opErr), nil
		}
		resp.Summaries = items
	case "attachment":
		if reader == nil {
			return encodeMailboxRelayError(&mailbox.ClassError{Class: "connect", Message: mailbox.MsgConnect}), nil
		}
		att, opErr := reader.Attachment(ctx, account, secret, req.Box, req.UID, req.Index)
		if opErr != nil {
			return encodeMailboxRelayError(opErr), nil
		}
		// fitMCPText caps OpMCP responses at 200KB; base64 expands raw bytes
		// by 4/3, so cap relayed attachments at 128KB to prevent JSON truncation.
		const maxRelayedAttachmentBytes = 128 << 10
		if len(att.Bytes) > maxRelayedAttachmentBytes {
			return encodeMailboxRelayError(&mailbox.ClassError{
				Class:   "too_large",
				Message: "附件超过本机中继单次传输上限（128KB），请在 MaClaw 桌面端直接下载",
			}), nil
		}
		resp.Attachment = &att
	case "send":
		if sender == nil {
			return encodeMailboxRelayError(&mailbox.ClassError{Class: "connect", Message: mailbox.MsgConnect}), nil
		}
		if req.Message == nil {
			return "", errors.New("mailbox relay send requires message")
		}
		if opErr := sender.Send(ctx, account, secret, *req.Message); opErr != nil {
			return encodeMailboxRelayError(opErr), nil
		}
		if auditLog := a.GetAuditLog(); auditLog != nil {
			_ = auditLog.Log(security.AuditEntry{
				Timestamp:    time.Now(),
				UserID:       "desktop-bot-relay",
				ToolName:     "mailbox_send",
				RiskLevel:    security.RiskHigh,
				PolicyAction: security.PolicyAllow,
				Result:       "ok",
				Arguments: map[string]interface{}{
					"account_id":      account.ID,
					"recipient_count": len(req.Message.To) + len(req.Message.Cc) + len(req.Message.Bcc),
					"via":             "local_relay",
				},
			})
		}
	case "organize":
		org, ok := reader.(mailbox.MailOrganizer)
		if !ok || org == nil {
			return encodeMailboxRelayError(&mailbox.ClassError{Class: "connect", Message: mailbox.MsgConnect}), nil
		}
		if req.Organize == nil {
			return "", errors.New("mailbox relay organize requires request")
		}
		n, opErr := org.Organize(ctx, account, secret, *req.Organize)
		if opErr != nil {
			return encodeMailboxRelayError(opErr), nil
		}
		resp.Count = n
	case "preview_delete":
		if deleter == nil {
			return encodeMailboxRelayError(&mailbox.ClassError{Class: "connect", Message: mailbox.MsgConnect}), nil
		}
		if req.DeleteRequest == nil {
			return "", errors.New("mailbox relay preview_delete requires request")
		}
		prev, opErr := deleter.PreviewDelete(ctx, account, secret, *req.DeleteRequest)
		if opErr != nil {
			return encodeMailboxRelayError(opErr), nil
		}
		resp.DeletePreview = &prev
	case "apply_delete":
		if deleter == nil {
			return encodeMailboxRelayError(&mailbox.ClassError{Class: "connect", Message: mailbox.MsgConnect}), nil
		}
		if req.DeletePlan == nil {
			return "", errors.New("mailbox relay apply_delete requires plan")
		}
		res, opErr := deleter.ApplyDelete(ctx, account, secret, *req.DeletePlan)
		if opErr != nil {
			return encodeMailboxRelayError(opErr), nil
		}
		if auditLog := a.GetAuditLog(); auditLog != nil {
			_ = auditLog.Log(security.AuditEntry{
				Timestamp:    time.Now(),
				UserID:       "desktop-bot-relay",
				ToolName:     "mailbox_delete",
				RiskLevel:    security.RiskHigh,
				PolicyAction: security.PolicyAllow,
				Result:       "ok",
				Arguments: map[string]interface{}{
					"account_id":    account.ID,
					"deleted_count": res.Moved + res.Purged,
					"via":           "local_relay",
				},
			})
		}
		resp.DeleteResult = &res
	default:
		return "", fmt.Errorf("unsupported mailbox relay op %q", req.Op)
	}
	raw, err := json.Marshal(resp)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}
