package guiapp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/botmailbox"
	"github.com/RapidAI/CodeClaw/corelib/mailbox"
)

type stubMailboxRelaySender struct {
	sent []mailbox.OutboundMessage
}

func (s *stubMailboxRelaySender) Send(_ context.Context, _ mailbox.Account, _ string, msg mailbox.OutboundMessage) error {
	s.sent = append(s.sent, msg)
	return nil
}

func TestLocalRelayMailboxEnforcesGrantAndSendsByAddressFallback(t *testing.T) {
	prevVerify := botMailboxRelayVerifyOverride
	prevSender := mailboxToolSender
	t.Cleanup(func() {
		botMailboxRelayVerifyOverride = prevVerify
		mailboxToolSender = prevSender
	})

	sender := &stubMailboxRelaySender{}
	mailboxToolSender = sender
	_ = installFakeMailboxKeyring(t)

	app := newDatabaseProfileTestApp(t)
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	ref := mailbox.SecretRef("mb18f422d6bcf65b54", mailbox.SideOutbound)
	cfg.MailboxAccounts = []mailbox.Account{{
		ID:                "mb18f422d6bcf65b54",
		Name:              "Gmail",
		Address:           "znsoft@gmail.com",
		Enabled:           true,
		SecretRefOutbound: ref,
		Outbound:          &mailbox.Endpoint{Host: "smtp.gmail.com", Port: 465, Security: mailbox.SecurityTLS, Username: "znsoft@gmail.com"},
	}}
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	item, err := mailbox.ParseSecretRef(ref)
	if err != nil {
		t.Fatalf("ParseSecretRef(%q): %v", ref, err)
	}
	if err := putMailboxKeyring(mailbox.KeyringService, item, "app-secret"); err != nil {
		t.Fatal(err)
	}

	// 1. Denied when not granted on Hub.
	botMailboxRelayVerifyOverride = func(context.Context, string, string) error {
		return errors.New("该邮箱未授权给 MBot")
	}
	reqJSON, _ := json.Marshal(botmailbox.RelayRequest{
		Op:             "send",
		AccountID:      "mb18efc68832bd1224",
		AccountAddress: "znsoft@gmail.com",
		Message:        &mailbox.OutboundMessage{From: "znsoft@gmail.com", To: []string{"znsoft@163.com"}, Subject: "Hi", Text: "Body"},
	})
	if _, err := app.localRelayMCPHost(context.Background(), botmailbox.RelayToolName, string(reqJSON)); err == nil || !strings.Contains(err.Error(), "未授权") {
		t.Fatalf("expected ungranted rejection, got: %v", err)
	}

	// 2. Allowed when granted on Hub — even with MCP task service OFF and
	// cloud ID (mb18efc68832bd1224) differing from local ID (mb18f422d6bcf65b54)
	// because address matches!
	botMailboxRelayVerifyOverride = func(context.Context, string, string) error { return nil }
	out, err := app.localRelayMCPHost(context.Background(), botmailbox.RelayToolName, string(reqJSON))
	if err != nil {
		t.Fatalf("localRelayMCPHost(mailbox_relay) failed: %v", err)
	}
	var resp botmailbox.RelayResponse
	if err := json.Unmarshal([]byte(out), &resp); err != nil {
		t.Fatalf("unmarshal response %q: %v", out, err)
	}
	if resp.ErrorMessage != "" {
		t.Fatalf("unexpected relay error: %+v", resp)
	}
	if len(sender.sent) != 1 || sender.sent[0].Subject != "Hi" {
		t.Fatalf("expected 1 sent message, got: %+v", sender.sent)
	}
}
