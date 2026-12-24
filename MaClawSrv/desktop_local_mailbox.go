package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/botmailbox"
)

// mailboxRelayFallbackViaHub executes one mailbox peer operation on the
// owner's online MaClaw GUI over local-relay (op=mcp_call, server=maclaw,
// tool=mailbox_relay) when MaClawSrv cannot directly reach the mail or OAuth
// server.
func mailboxRelayFallbackViaHub(ctx context.Context, principal agentservice.Principal, instance agentservice.Instance, req botmailbox.RelayRequest) (botmailbox.RelayResponse, error) {
	if !desktopHubConfigured() && !localRelayTestEnabled {
		return botmailbox.RelayResponse{}, fmt.Errorf("local relay is not configured on this server")
	}
	if strings.TrimSpace(instance.ID) == "" {
		return botmailbox.RelayResponse{}, fmt.Errorf("instance id is required for mailbox relay")
	}
	argsRaw, err := json.Marshal(req)
	if err != nil {
		return botmailbox.RelayResponse{}, err
	}
	body := map[string]any{
		"tenant_id":   strings.TrimSpace(principal.TenantID),
		"user_id":     strings.TrimSpace(principal.UserID),
		"instance_id": strings.TrimSpace(instance.ID),
		"op":          "mcp_call",
		"server":      mcpHostRelayServerName,
		"tool":        botmailbox.RelayToolName,
		"args":        string(argsRaw),
	}
	// Mailbox relay is non-interactive (already authorized via Hub grant), so
	// cap its timeout instead of inheriting the 12-minute approval window.
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
	}
	reply, err := localRelayPost(ctx, body)
	if err != nil {
		return botmailbox.RelayResponse{}, err
	}
	if !reply.OK {
		msg := strings.TrimSpace(reply.Error)
		if msg == "" {
			msg = "the person's computer refused the mailbox relay request"
		}
		return botmailbox.RelayResponse{}, fmt.Errorf("%s", msg)
	}
	var out botmailbox.RelayResponse
	if err := json.Unmarshal([]byte(strings.TrimSpace(reply.Text)), &out); err != nil {
		return botmailbox.RelayResponse{}, fmt.Errorf("invalid mailbox relay response: %w", err)
	}
	return out, nil
}
