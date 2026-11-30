package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

// desktop_commitment_say.go speaks durable commitment notifications to the
// person. The notification outbox is the durable record; the session message
// stream is only the receipt — nothing reads it for display. A wakeup or
// schedule turn has no chat response waiting for it either, so its result
// rides Hub's say channel like a long job's: ListBotSaid pulls it into the
// bot's own chat, and a closed GUI still sees it on the next open.

// desktopCommitmentSayFunc posts one say; tests replace it.
var desktopCommitmentSayFunc = func(ctx context.Context, body map[string]any) error {
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if desktopRemoteAssign != nil {
		_, err := desktopRemoteAssign(cctx, "/api/v1/desktop-services/say", body)
		return err
	}
	if client := desktopHubClientFromEnv(); client != nil {
		out := map[string]any{}
		return client.post(cctx, "/api/v1/desktop-services/say", body, &out)
	}
	return fmt.Errorf("Hub is not configured on this server")
}

// installDesktopCommitmentSay delivers commitment notifications that no
// relayed turn can carry: the outbox still owns durability and retry.
func installDesktopCommitmentSay(svc *agentservice.Service) {
	if svc == nil {
		return
	}
	svc.CommitmentNotificationDeliverer = func(ctx context.Context, n agentservice.NotificationOutbox, c agentservice.Commitment, sendToUser string) error {
		return desktopCommitmentNotifySay(ctx, svc, n, c, sendToUser)
	}
}

func desktopCommitmentNotifySay(ctx context.Context, svc *agentservice.Service, n agentservice.NotificationOutbox, c agentservice.Commitment, sendToUser string) error {
	sendToUser = strings.TrimSpace(sendToUser)
	if sendToUser == "" || svc == nil {
		return nil
	}
	instanceID := strings.TrimSpace(c.BotID)
	var payload struct {
		InstanceID string `json:"instance_id"`
	}
	_ = json.Unmarshal([]byte(n.Payload), &payload)
	if strings.TrimSpace(payload.InstanceID) != "" {
		instanceID = strings.TrimSpace(payload.InstanceID)
	}
	if instanceID == "" {
		return nil
	}
	inst, err := svc.GetInstance(ctx, agentservice.Principal{TenantID: c.TenantID, UserID: c.UserID}, instanceID)
	if err != nil {
		// A bot that is gone cannot speak. Retry only makes the outbox row
		// sit in backoff forever; drop the delivery like a non-Hub bot.
		return nil
	}
	user := strings.TrimSpace(inst.Metadata["hub_user_id"])
	if user == "" {
		// Not a Hub bot: the person has no feed to read a say in.
		return nil
	}
	body := map[string]any{
		"tenant_id":   strings.TrimSpace(inst.Metadata["hub_tenant_id"]),
		"user_id":     user,
		"instance_id": inst.ID,
		"room":        "",
		"text":        sendToUser,
		// n.ID is stable across outbox retries, so a re-delivered row lands
		// on the same note instead of repeating the bubble.
		"key": "commitment:" + n.ID,
	}
	if kind := desktopCommitmentSayKind(n.Kind); kind != "" {
		body["message_kind"] = kind
	}
	err = desktopCommitmentSayFunc(ctx, body)
	if err != nil && (strings.Contains(err.Error(), "ALREADY_SAID") || strings.Contains(err.Error(), "409")) {
		return nil
	}
	return err
}

// desktopCommitmentSayKind maps the outbox kind onto the speech kinds the
// Hub keeps on a say note.
func desktopCommitmentSayKind(kind string) string {
	switch strings.TrimSpace(kind) {
	case "final":
		return "outcome"
	case "waiting", "question", "blocker":
		return "needs_user"
	case "progress":
		return "process"
	default:
		return ""
	}
}
