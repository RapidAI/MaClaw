package hubbus

import (
	"context"
	"strings"

	cb "github.com/RapidAI/CodeClaw/corelib/hubbus"
)

// AgentShareBridge routes Agent Share lifecycle and token/model events through
// LocalBus so revocations and updates persist in hub_bus_outbox instead of
// relying on transient in-memory goroutine retries.
type AgentShareBridge struct {
	bus *LocalBus
}

// NewAgentShareBridge wraps bus for Agent Share event emission.
func NewAgentShareBridge(bus *LocalBus) *AgentShareBridge {
	return &AgentShareBridge{bus: bus}
}

// EmitTokenIssue durably sends a token_issue event to the consumer Hub.
func (b *AgentShareBridge) EmitTokenIssue(ctx context.Context, shareID string, from, to cb.BusAddress, providerName, tokenRef, note string, models []cb.AgentShareModel) (cb.DeliveryAck, error) {
	return b.bus.Emit(ctx, cb.BusEnvelope{
		Topic:    cb.TopicAgentShare,
		Kind:     cb.KindAgentShareTokenIssue,
		ScopeID:  strings.TrimSpace(shareID),
		From:     from,
		To:       to,
		Priority: cb.PriorityControl,
		Payload: cb.AgentShareEventPayload{
			ShareID:      strings.TrimSpace(shareID),
			EventType:    "token_issue",
			ProviderName: providerName,
			TokenRef:     tokenRef,
			Note:         note,
			Models:       models,
		},
	})
}

// EmitTokenRevoke durably sends a high-priority token_revoke event so revocations
// are never lost across Hub restarts or temporary network outages.
func (b *AgentShareBridge) EmitTokenRevoke(ctx context.Context, shareID string, from, to cb.BusAddress, note string) (cb.DeliveryAck, error) {
	return b.bus.Emit(ctx, cb.BusEnvelope{
		Topic:    cb.TopicAgentShare,
		Kind:     cb.KindAgentShareTokenRevoke,
		ScopeID:  strings.TrimSpace(shareID),
		From:     from,
		To:       to,
		Priority: cb.PriorityControl,
		Payload: cb.AgentShareEventPayload{
			ShareID:   strings.TrimSpace(shareID),
			EventType: "token_revoke",
			Note:      note,
		},
	})
}

// EmitModelsSync durably sends an updated exposed model list to the consumer Hub.
func (b *AgentShareBridge) EmitModelsSync(ctx context.Context, shareID string, from, to cb.BusAddress, providerName string, models []cb.AgentShareModel) (cb.DeliveryAck, error) {
	return b.bus.Emit(ctx, cb.BusEnvelope{
		Topic:    cb.TopicAgentShare,
		Kind:     cb.KindAgentShareModelsSync,
		ScopeID:  strings.TrimSpace(shareID),
		From:     from,
		To:       to,
		Priority: cb.PriorityInteractive,
		Payload: cb.AgentShareEventPayload{
			ShareID:      strings.TrimSpace(shareID),
			EventType:    "models_sync",
			ProviderName: providerName,
			Models:       models,
		},
	})
}
