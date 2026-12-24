package agentservice

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/botmailbox"
	"github.com/RapidAI/CodeClaw/corelib/mailbox"
)

func TestMailboxRelayFallbackOnOAuthConnectTimeout(t *testing.T) {
	dir := t.TempDir()
	principal := Principal{TenantID: "t1", UserID: "u1"}
	inst := Instance{ID: "inst_1"}
	acc := mailbox.Account{
		ID:       "mb18efc68832bd1224",
		Name:     "Gmail",
		Address:  "znsoft@gmail.com",
		Enabled:  true,
		Default:  true,
		Auth:     mailbox.AuthOAuth,
		Provider: "gmail",
		Inbound:  &mailbox.Endpoint{Host: "imap.gmail.com", Port: 993, Security: mailbox.SecurityTLS, Username: "znsoft@gmail.com"},
		Outbound: &mailbox.Endpoint{Host: "smtp.gmail.com", Port: 465, Security: mailbox.SecurityTLS, Username: "znsoft@gmail.com", FromAddress: "znsoft@gmail.com"},
	}
	acc.SecretRefInbound = mailbox.SecretRef(acc.ID, mailbox.SideInbound)
	acc.SecretRefOutbound = mailbox.SecretRef(acc.ID, mailbox.SideOutbound)

	// Expired OAuth token JSON so MaterializeForAccess attempts refresh.
	expiredSecret, _ := json.Marshal(map[string]any{
		"kind":          "oauth",
		"provider":      "gmail",
		"access_token":  "expired-tok",
		"refresh_token": "ref-tok",
		"expiry":        time.Now().Add(-2 * time.Hour).UTC().Format(time.RFC3339),
	})
	if err := WriteMailboxSecret(dir, principal.TenantID, principal.UserID, acc.ID, mailbox.SideInbound, string(expiredSecret)); err != nil {
		t.Fatal(err)
	}
	if err := WriteMailboxSecret(dir, principal.TenantID, principal.UserID, acc.ID, mailbox.SideOutbound, string(expiredSecret)); err != nil {
		t.Fatal(err)
	}

	// Simulate oauth2.googleapis.com unreachable on cloud MaClawSrv.
	clearMailboxOAuthConnectFailure("")
	t.Cleanup(func() { clearMailboxOAuthConnectFailure("") })
	refreshCalls := 0
	prevRefresh := mailboxRefreshSecret
	mailboxRefreshSecret = func(context.Context, string, func() (string, error), time.Time) (string, string, error) {
		refreshCalls++
		return "", "", &mailbox.ClassError{Class: "connect", Message: mailbox.MsgOAuthConnect}
	}
	t.Cleanup(func() { mailboxRefreshSecret = prevRefresh })

	var relayed []botmailbox.RelayRequest
	exec := &CoreAgentExecutor{
		MailboxSecretDir: dir,
		MailboxRelayFallback: func(ctx context.Context, p Principal, ins Instance, req botmailbox.RelayRequest) (botmailbox.RelayResponse, error) {
			relayed = append(relayed, req)
			switch req.Op {
			case "list":
				return botmailbox.RelayResponse{
					Summaries: []mailbox.MessageSummary{{UID: 42, Subject: "Hello via Relay", From: "a@example.com"}},
				}, nil
			case "send":
				return botmailbox.RelayResponse{}, nil
			default:
				return botmailbox.RelayResponse{}, nil
			}
		},
	}

	// Verify mailboxFileResolver returns pending sentinel on connect error when relay is enabled,
	// and caches the connect failure so the second side skips the 20s timeout immediately.
	sec, err := exec.mailboxSecrets(principal)(context.Background(), acc.SecretRefInbound)
	if err != nil {
		t.Fatalf("expected relay pending sentinel on connect error, got err: %v", err)
	}
	if sec != mailboxRelayPendingSecret {
		t.Fatalf("got secret %q, want %q", sec, mailboxRelayPendingSecret)
	}
	sec2, err := exec.mailboxSecrets(principal)(context.Background(), acc.SecretRefOutbound)
	if err != nil || sec2 != mailboxRelayPendingSecret {
		t.Fatalf("expected cooldown hit for outbound, got sec=%q err=%v", sec2, err)
	}
	if refreshCalls != 1 {
		t.Fatalf("expected 1 refresh attempt (cooldown skipped 2nd), got %d", refreshCalls)
	}

	// Verify relayFallbackMailboxPeer routes List and Send to MailboxRelayFallback when secret is pending.
	reader, sender := mailboxPeersFor(exec, principal, inst)
	items, err := reader.List(context.Background(), acc, mailboxRelayPendingSecret, "INBOX", 5)
	if err != nil {
		t.Fatalf("List via relay failed: %v", err)
	}
	if len(items) != 1 || items[0].Subject != "Hello via Relay" {
		t.Fatalf("unexpected List items: %+v", items)
	}
	if err := sender.Send(context.Background(), acc, mailboxRelayPendingSecret, mailbox.OutboundMessage{
		From: "znsoft@gmail.com", To: []string{"znsoft@163.com"}, Subject: "Hi", Text: "body",
	}); err != nil {
		t.Fatalf("Send via relay failed: %v", err)
	}
	if len(relayed) != 2 || relayed[0].Op != "list" || relayed[1].Op != "send" || relayed[1].AccountAddress != "znsoft@gmail.com" {
		t.Fatalf("unexpected relayed calls: %+v", relayed)
	}

	// Verify without MailboxRelayFallback, the same connect failure surfaces MsgOAuthConnect.
	execNoRelay := &CoreAgentExecutor{MailboxSecretDir: dir}
	_, err = execNoRelay.mailboxSecrets(principal)(context.Background(), acc.SecretRefInbound)
	if err == nil || !strings.Contains(err.Error(), mailbox.MsgOAuthConnect) {
		t.Fatalf("expected MsgOAuthConnect without relay, got: %v", err)
	}

	// Ensure Host.Send creates a confirmation card cleanly when relay is wired.
	host := exec.mailboxHost(context.Background(), ExecuteRequest{
		Principal: principal,
		Instance:  inst,
		Session:   Session{ID: "sess-1"},
		Config:    corelib.AppConfig{MailboxAccounts: []mailbox.Account{acc}},
	}, mailbox.NewTurnBudget())
	host.Secrets = func(context.Context, string) (string, error) { return mailboxRelayPendingSecret, nil }
	card := host.Send(context.Background(), map[string]interface{}{
		"action": "send", "to": []interface{}{"znsoft@163.com"}, "subject": "能力介绍", "text": "我可以帮你干活",
	})
	if !strings.Contains(card, "znsoft@163.com") {
		t.Fatalf("expected confirmation card, got: %s", card)
	}
	draft, ok := exec.mailboxDraftStore().Pending(memoryOwnerIDForPrincipal(principal), "sess-1")
	if !ok {
		t.Fatal("expected pending draft")
	}
	res, cls := host.Approve(context.Background(), draft.ID)
	if cls != "approved" || !strings.Contains(res, "邮件已发送") {
		t.Fatalf("expected approved send via relay, got cls=%q res=%q", cls, res)
	}
}
