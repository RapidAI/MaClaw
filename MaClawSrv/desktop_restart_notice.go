package main

import (
	"context"
	"errors"
	"hash/fnv"
	"strconv"
	"strings"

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
	err = desktopSayToHub(ctx, body)
	if err != nil && desktopSaidAlready(err) {
		// Hub refused a line the person already read. The notice is done:
		// a failed delivery is not a reason to retry a sentence that is
		// already in the feed.
		return nil
	}
	return err
}

// desktopSaidAlready reports whether the hub refused the line because the
// person already read it. The hub's CODE is the contract: a rate-limited
// line (429) is a real failure and must not be swallowed as a finished
// notice, and the message text is only for logs.
func desktopSaidAlready(err error) bool {
	var api *desktopAPIError
	return errors.As(err, &api) && api.Code == "ALREADY_SAID"
}

// desktopSayToHub posts one say into the person's feed. The restart notice
// and the commitment notification share the transport, so the post lives in
// one place.
func desktopSayToHub(ctx context.Context, body map[string]any) error {
	return desktopCommitmentSayFunc(ctx, body)
}
