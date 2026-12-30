package hubbus

import (
	"context"
	"strings"

	cb "github.com/RapidAI/CodeClaw/corelib/hubbus"
)

// CollabBridge emits location-transparent collaboration events onto LocalBus.
// Intra-Hub targets execute via the zero-copy fast path; cross-Hub targets go
// through hub_bus_outbox and HubCenter with full 4D permission enforcement.
type CollabBridge struct {
	bus *LocalBus
}

// NewCollabBridge wraps bus for Bot collaboration operations.
func NewCollabBridge(bus *LocalBus) *CollabBridge {
	return &CollabBridge{bus: bus}
}

// Invite sends a collaboration invitation (ScopeCreate).
func (b *CollabBridge) Invite(ctx context.Context, collabID string, from, to cb.BusAddress, fromLabel string) (cb.DeliveryAck, error) {
	return b.bus.Emit(ctx, cb.BusEnvelope{
		Topic:    cb.TopicCollab,
		Kind:     cb.KindCollabInvite,
		ScopeID:  strings.TrimSpace(collabID),
		From:     from,
		To:       to,
		Priority: cb.PriorityInteractive,
		Payload: cb.CollabMsgPayload{
			CollabAction: "invite",
			FromLabel:    fromLabel,
		},
	})
}

// Respond accepts, rejects, or ignores a pending collaboration invitation.
func (b *CollabBridge) Respond(ctx context.Context, collabID string, from, to cb.BusAddress, decision, sharedBotID, botName, botColor, botShape, fromLabel string) (cb.DeliveryAck, error) {
	return b.bus.Emit(ctx, cb.BusEnvelope{
		Topic:    cb.TopicCollab,
		Kind:     cb.KindCollabInviteRespond,
		ScopeID:  strings.TrimSpace(collabID),
		From:     from,
		To:       to,
		Priority: cb.PriorityInteractive,
		Payload: cb.CollabMsgPayload{
			CollabAction: "respond",
			Decision:     strings.TrimSpace(decision),
			SharedBotID:  strings.TrimSpace(sharedBotID),
			BotName:      botName,
			BotColor:     botColor,
			BotShape:     botShape,
			FromLabel:    fromLabel,
		},
	})
}

// SendMessage sends a collaboration chat message within an accepted scope.
func (b *CollabBridge) SendMessage(ctx context.Context, collabID, clientMsgID, replyTo string, from, to cb.BusAddress, fromLabel, text string) (cb.DeliveryAck, error) {
	return b.bus.Emit(ctx, cb.BusEnvelope{
		EnvelopeID: strings.TrimSpace(clientMsgID),
		Topic:      cb.TopicCollab,
		Kind:       cb.KindCollabMessage,
		ScopeID:    strings.TrimSpace(collabID),
		From:       from,
		To:         to,
		ReplyTo:    strings.TrimSpace(replyTo),
		Priority:   cb.PriorityInteractive,
		Payload: cb.CollabMsgPayload{
			CollabAction: "message",
			FromLabel:    fromLabel,
			Text:         text,
		},
	})
}

// Revoke revokes a pending or accepted collaboration (PriorityControl).
func (b *CollabBridge) Revoke(ctx context.Context, collabID string, from, to cb.BusAddress, fromLabel string) (cb.DeliveryAck, error) {
	return b.bus.Emit(ctx, cb.BusEnvelope{
		Topic:    cb.TopicCollab,
		Kind:     cb.KindCollabRevoke,
		ScopeID:  strings.TrimSpace(collabID),
		From:     from,
		To:       to,
		Priority: cb.PriorityControl,
		Payload: cb.CollabMsgPayload{
			CollabAction: "revoke",
			FromLabel:    fromLabel,
		},
	})
}
