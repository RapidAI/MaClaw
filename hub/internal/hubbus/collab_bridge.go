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
// Permissions defaults to "send,delegate" when empty; "send" is mandatory.
func (b *CollabBridge) Invite(ctx context.Context, collabID string, from, to cb.BusAddress, fromLabel string, permissions ...string) (cb.DeliveryAck, error) {
	permsRaw := ""
	if len(permissions) > 0 {
		permsRaw = permissions[0]
	}
	perms, ok := cb.NormalizeCollabPermissions(permsRaw)
	if !ok {
		return cb.DeliveryAck{Status: "denied", ErrorCode: cb.ErrCodeInvalidInput}, cb.NewBusError(cb.ErrCodeInvalidInput, "collaboration permissions must include send")
	}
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
			Permissions:  perms,
		},
	})
}

// Respond accepts, rejects, or ignores a pending collaboration invitation.
func (b *CollabBridge) Respond(ctx context.Context, collabID string, from, to cb.BusAddress, decision, sharedBotID, botName, botColor, botShape, fromLabel string, opts ...RespondOption) (cb.DeliveryAck, error) {
	p := cb.CollabMsgPayload{
		CollabAction: "respond",
		Decision:     strings.TrimSpace(decision),
		SharedBotID:  strings.TrimSpace(sharedBotID),
		BotName:      botName,
		BotColor:     botColor,
		BotShape:     botShape,
		FromLabel:    fromLabel,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&p)
		}
	}
	if p.Permissions != "" {
		norm, ok := cb.NormalizeCollabPermissions(p.Permissions)
		if !ok {
			return cb.DeliveryAck{Status: "denied", ErrorCode: cb.ErrCodeInvalidInput}, cb.NewBusError(cb.ErrCodeInvalidInput, "collaboration permissions must include send")
		}
		p.Permissions = norm
	} else {
		p.Permissions = "send,delegate"
	}
	return b.bus.Emit(ctx, cb.BusEnvelope{
		Topic:    cb.TopicCollab,
		Kind:     cb.KindCollabInviteRespond,
		ScopeID:  strings.TrimSpace(collabID),
		From:     from,
		To:       to,
		Priority: cb.PriorityInteractive,
		Payload:  p,
	})
}

// RespondOption customizes optional multi-bot and permission fields on Respond.
type RespondOption func(*cb.CollabMsgPayload)

// WithRespondPermissions sets the accepted permission string ("send" or "send,delegate").
func WithRespondPermissions(perms string) RespondOption {
	return func(p *cb.CollabMsgPayload) { p.Permissions = perms }
}

// WithRespondSharedBots sets the full multi-bot shared list.
func WithRespondSharedBots(bots []cb.CollabBotMeta) RespondOption {
	return func(p *cb.CollabMsgPayload) {
		p.SharedBots = bots
		if len(bots) > 0 && p.SharedBotID == "" {
			p.SharedBotID = bots[0].BotID
			p.BotName = bots[0].Name
			p.BotColor = bots[0].Color
			p.BotShape = bots[0].Shape
		}
	}
}

// SendMessage sends a collaboration chat message within an accepted scope.
func (b *CollabBridge) SendMessage(ctx context.Context, collabID, clientMsgID, replyTo string, from, to cb.BusAddress, fromLabel, text string, files ...cb.CollabFileRef) (cb.DeliveryAck, error) {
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
			Files:        files,
		},
	})
}

// Delegate sends a task delegation from an inviter to a shared remote bot.
// Requires "delegate" on sender and "delegate_target" on recipient.
func (b *CollabBridge) Delegate(ctx context.Context, collabID, clientMsgID, rootID, parentID string, hop int, from, to cb.BusAddress, fromLabel, orderText string, files ...cb.CollabFileRef) (cb.DeliveryAck, error) {
	return b.bus.Emit(ctx, cb.BusEnvelope{
		EnvelopeID: strings.TrimSpace(clientMsgID),
		Topic:      cb.TopicCollab,
		Kind:       cb.KindCollabDelegate,
		ScopeID:    strings.TrimSpace(collabID),
		From:       from,
		To:         to,
		ReplyTo:    strings.TrimSpace(parentID),
		Priority:   cb.PriorityInteractive,
		Payload: cb.CollabMsgPayload{
			CollabAction: "delegate",
			OrderText:    orderText,
			Text:         orderText,
			RootID:       strings.TrimSpace(rootID),
			ParentID:     strings.TrimSpace(parentID),
			Hop:          hop,
			FromLabel:    fromLabel,
			Files:        files,
		},
	})
}

// Report sends a structured status/result/progress report back within an accepted scope.
func (b *CollabBridge) Report(ctx context.Context, collabID, clientMsgID, replyTo, rootID string, hop int, from, to cb.BusAddress, fromLabel, topic, state, text string, expectsReply bool, files ...cb.CollabFileRef) (cb.DeliveryAck, error) {
	return b.bus.Emit(ctx, cb.BusEnvelope{
		EnvelopeID: strings.TrimSpace(clientMsgID),
		Topic:      cb.TopicCollab,
		Kind:       cb.KindCollabReport,
		ScopeID:    strings.TrimSpace(collabID),
		From:       from,
		To:         to,
		ReplyTo:    strings.TrimSpace(replyTo),
		Priority:   cb.PriorityInteractive,
		Payload: cb.CollabMsgPayload{
			CollabAction: "report",
			Topic:        strings.TrimSpace(topic),
			State:        strings.TrimSpace(state),
			Text:         text,
			RootID:       strings.TrimSpace(rootID),
			ParentID:     strings.TrimSpace(replyTo),
			Hop:          hop,
			ExpectsReply: expectsReply,
			FromLabel:    fromLabel,
			Files:        files,
		},
	})
}

// RoomSay delivers a group-room message to one cross-Hub shared bot under its collab ScopeID.
func (b *CollabBridge) RoomSay(ctx context.Context, collabID, clientMsgID, roomID, roomName, replyTo, rootID string, hop int, from, to cb.BusAddress, fromLabel, text string) (cb.DeliveryAck, error) {
	return b.bus.Emit(ctx, cb.BusEnvelope{
		EnvelopeID: strings.TrimSpace(clientMsgID),
		Topic:      cb.TopicCollab,
		Kind:       cb.KindCollabRoomSay,
		ScopeID:    strings.TrimSpace(collabID),
		From:       from,
		To:         to,
		ReplyTo:    strings.TrimSpace(replyTo),
		Priority:   cb.PriorityInteractive,
		Payload: cb.CollabMsgPayload{
			CollabAction: "room_say",
			RoomID:       strings.TrimSpace(roomID),
			RoomName:     strings.TrimSpace(roomName),
			Text:         text,
			RootID:       strings.TrimSpace(rootID),
			ParentID:     strings.TrimSpace(replyTo),
			Hop:          hop,
			FromLabel:    fromLabel,
		},
	})
}

// BotUpdated updates shared bots and/or collaboration permissions on an accepted scope.
func (b *CollabBridge) BotUpdated(ctx context.Context, collabID string, from, to cb.BusAddress, fromLabel, permissions string, sharedBots []cb.CollabBotMeta) (cb.DeliveryAck, error) {
	if permissions != "" {
		norm, ok := cb.NormalizeCollabPermissions(permissions)
		if !ok {
			return cb.DeliveryAck{Status: "denied", ErrorCode: cb.ErrCodeInvalidInput}, cb.NewBusError(cb.ErrCodeInvalidInput, "collaboration permissions must include send")
		}
		permissions = norm
	}
	return b.bus.Emit(ctx, cb.BusEnvelope{
		Topic:    cb.TopicCollab,
		Kind:     cb.KindCollabBotUpdated,
		ScopeID:  strings.TrimSpace(collabID),
		From:     from,
		To:       to,
		Priority: cb.PriorityControl,
		Payload: cb.CollabMsgPayload{
			CollabAction: "bot_updated",
			FromLabel:    fromLabel,
			Permissions:  permissions,
			SharedBots:   sharedBots,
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
