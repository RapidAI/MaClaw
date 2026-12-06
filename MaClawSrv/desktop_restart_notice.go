package main

import (
	"context"
	"fmt"
	"hash/fnv"
	"strconv"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

// installDesktopRestartNotice publishes the one line the person sees when a
// restart interrupts a task and the task continues by itself. The service
// writes that line into the session, but a session record is the durable
// receipt: the chat is the hub's say channel. Without this the person sees
// nothing until the continued task finally reports, and the restart looks
// like silence.
//
// The same hook carries the STOP line (the task cannot continue), so a
// restart always speaks exactly one line.
func installDesktopRestartNotice(svc *agentservice.Service) {
	if svc == nil {
		return
	}
	svc.RestartNoticeDeliverer = func(ctx context.Context, run agentservice.Run, attempt int, text string) error {
		return desktopRestartNoticeSay(ctx, svc, run, attempt, text)
	}
}

// restartNoticeKey is the chat-side identity of one restart line. It mirrors
// the session-side dedup identity (run, attempt, text): the same line,
// offered twice, lands on the same key and becomes one bubble, while a
// different interruption of the same run gets a key of its own.
func restartNoticeKey(runID string, attempt int, text string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(text))
	return "restart-notice:" + strings.TrimSpace(runID) + ":" + strconv.Itoa(attempt) + ":" + strconv.FormatUint(uint64(h.Sum32()), 16)
}

// desktopRestartNoticeSay posts one restart notice into the bot's chat. The
// key names the run, the attempt and the line, so a notice that is offered
// twice (the service retries a failed delivery) does not become a second
// bubble.
func desktopRestartNoticeSay(ctx context.Context, svc *agentservice.Service, run agentservice.Run, attempt int, text string) error {
	text = strings.TrimSpace(text)
	instanceID := strings.TrimSpace(run.InstanceID)
	if svc == nil || text == "" || instanceID == "" {
		return nil
	}
	inst, err := svc.GetInstance(ctx, agentservice.Principal{TenantID: run.TenantID, UserID: run.UserID}, instanceID)
	if err != nil {
		return err
	}
	user := strings.TrimSpace(inst.Metadata["hub_user_id"])
	if user == "" {
		// Not a Hub bot: the person has no feed to read a say in.
		return nil
	}
	body := map[string]any{
		"tenant_id":    strings.TrimSpace(inst.Metadata["hub_tenant_id"]),
		"user_id":      user,
		"instance_id":  instanceID,
		"room":         "",
		"text":         text,
		"message_kind": "outcome",
		"key":          restartNoticeKey(run.ID, attempt, text),
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var sayErr error
	switch {
	case desktopRemoteAssign != nil:
		_, sayErr = desktopRemoteAssign(cctx, "/api/v1/desktop-services/say", body)
	default:
		client := desktopHubClientFromEnv()
		if client == nil {
			return fmt.Errorf("Hub is not configured on this server")
		}
		out := map[string]any{}
		sayErr = client.post(cctx, "/api/v1/desktop-services/say", body, &out)
	}
	if sayErr != nil && (strings.Contains(sayErr.Error(), "ALREADY_SAID") || strings.Contains(sayErr.Error(), "409")) {
		// Hub refused a line the person already read. The notice is done:
		// a failed delivery is not a reason to retry a sentence that is
		// already in the feed.
		return nil
	}
	return sayErr
}
