package main

import (
	"context"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

// A reply that repeats, word for word, the message the person read just
// before says nothing new the second time.
//
// The person read the same "我这边卡在继续编译这一步：本机桌面工具本轮
// 被限制…" paragraph and the same "这件还不能确认已经完成…" round twice in
// a row (Bot 1, 2026-12-10). Nothing happened between the two copies: the
// host ran the turn again and the model said the same thing, so the second
// copy carried no fact the first one did not.
//
// The gate is about ADJACENT copies. A message from the person between the
// two answers breaks the pair: they asked again, so that answer is theirs
// to read. A sentence that happens to repeat later in the conversation is
// left alone.
func desktopTurnSettleSilenceRepeat(ctx context.Context, svc *agentservice.Service, scope agentruntime.Scope, run *agentservice.Run, receipt *agentservice.Message) {
	if svc == nil || run == nil || receipt == nil {
		return
	}
	if !desktopSilenceIsAdjacentRepeat(ctx, svc, scope, run, receipt) {
		return
	}
	// The person already read this sentence. The run keeps its receipt in
	// the ledger, but it has nothing new to say to the person.
	receipt.Content = ""
	if receipt.Metadata != nil {
		receipt.Metadata["send_to_user"] = ""
	}
}

// desktopSilenceIsAdjacentRepeat reports whether the receipt says exactly
// what the person read just before.
func desktopSilenceIsAdjacentRepeat(ctx context.Context, svc *agentservice.Service, scope agentruntime.Scope, run *agentservice.Run, receipt *agentservice.Message) bool {
	if svc == nil || run == nil || receipt == nil {
		return false
	}
	sentence := desktopVisibleSentence(receipt.Content, receipt.Metadata)
	if sentence == "" {
		return false
	}
	msgs, err := svc.ListMessages(ctx, agentservice.Principal{
		TenantID: strings.TrimSpace(scope.TenantID),
		UserID:   strings.TrimSpace(scope.UserID),
	}, scope.InstanceID, strings.TrimSpace(run.SessionID), agentservice.ListMessagesInput{})
	if err != nil {
		return false
	}
	return desktopSilenceIsAdjacentRepeatIn(msgs, run, receipt)
}

// desktopSilenceIsAdjacentRepeatIn is the same question asked of a list of
// messages.
func desktopSilenceIsAdjacentRepeatIn(msgs []agentservice.Message, run *agentservice.Run, receipt *agentservice.Message) bool {
	if run == nil || receipt == nil {
		return false
	}
	sentence := desktopVisibleSentence(receipt.Content, receipt.Metadata)
	if sentence == "" {
		return false
	}
	previous, isAssistant := desktopPreviousAssistantSentenceIn(msgs, run)
	return isAssistant && previous != "" && previous == sentence
}

// desktopVisibleSentence is what the person reads of one message.
//
// It is the text as it goes out, not a cleaned version of it: the host's
// own line ("这件还不能确认已经完成" against "做成了。") is part of what the
// person read, so two rounds that differ only in that line are not the
// same round.
func desktopVisibleSentence(content string, meta map[string]string) string {
	send := ""
	if meta != nil {
		send = strings.TrimSpace(meta["send_to_user"])
	}
	if send == "" {
		send = strings.TrimSpace(content)
	}
	return send
}

// desktopPreviousAssistantSentence is the sentence of the assistant message
// before this run's own, and whether there is one.
//
// The messages of this run are skipped: the receipt compares the person
// with the PREVIOUS answer, not with a part of the run being written.
func desktopPreviousAssistantSentence(ctx context.Context, svc *agentservice.Service, scope agentruntime.Scope, run *agentservice.Run) (string, bool) {
	if svc == nil || run == nil {
		return "", false
	}
	sessionID := strings.TrimSpace(run.SessionID)
	if sessionID == "" {
		return "", false
	}
	principal := agentservice.Principal{
		TenantID: strings.TrimSpace(scope.TenantID),
		UserID:   strings.TrimSpace(scope.UserID),
	}
	msgs, err := svc.ListMessages(ctx, principal, scope.InstanceID, sessionID, agentservice.ListMessagesInput{})
	if err != nil {
		return "", false
	}
	return desktopPreviousAssistantSentenceIn(msgs, run)
}

// desktopPreviousAssistantSentenceIn is the same question asked of a list
// of messages.
func desktopPreviousAssistantSentenceIn(msgs []agentservice.Message, run *agentservice.Run) (string, bool) {
	if run == nil {
		return "", false
	}
	for i := len(msgs) - 1; i >= 0; i-- {
		msg := msgs[i]
		if msg.ID != "" && strings.TrimSpace(msg.ID) == strings.TrimSpace(run.AssistantMessageID) {
			continue
		}
		if !run.StartedAt.IsZero() && !msg.CreatedAt.Before(run.StartedAt) {
			continue
		}
		if msg.Role != agentservice.MessageRoleAssistant {
			// The person spoke in between: this answer is the one they
			// asked for.
			return "", false
		}
		return desktopVisibleSentence(msg.Content, msg.Metadata), true
	}
	return "", false
}
