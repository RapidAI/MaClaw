package hubbus

import (
	"context"
	"strings"
	"time"

	cb "github.com/RapidAI/CodeClaw/corelib/hubbus"
)

// DocGroupBridge emits document group federation events and fans out share
// notices only to active group members via LocalBus.EmitToScope.
type DocGroupBridge struct {
	bus *LocalBus
}

func NewDocGroupBridge(bus *LocalBus) *DocGroupBridge {
	return &DocGroupBridge{bus: bus}
}

func (b *DocGroupBridge) Invite(ctx context.Context, groupID, groupName string, from, to cb.BusAddress, actorContact, originURL, secret string) (cb.DeliveryAck, error) {
	return b.bus.Emit(ctx, cb.BusEnvelope{
		Topic:    cb.TopicDocGroup,
		Kind:     cb.KindDocGroupInvite,
		ScopeID:  strings.TrimSpace(groupID),
		From:     from,
		To:       to,
		Priority: cb.PriorityInteractive,
		Payload: cb.DocGroupEventPayload{
			GroupID:      strings.TrimSpace(groupID),
			GroupName:    groupName,
			Action:       "invite",
			ActorContact: actorContact,
			OriginURL:    strings.TrimSpace(originURL),
			Secret:       strings.TrimSpace(secret),
		},
	})
}

func (b *DocGroupBridge) PublishShare(ctx context.Context, groupID, docToken string, from cb.BusAddress, actorContact string) ([]cb.DeliveryAck, error) {
	return b.bus.EmitToScope(ctx, strings.TrimSpace(groupID), cb.BusEnvelope{
		Topic:    cb.TopicDocGroup,
		Kind:     cb.KindDocGroupSharePublish,
		ScopeID:  strings.TrimSpace(groupID),
		From:     from,
		Priority: cb.PriorityInteractive,
		Payload: cb.DocGroupEventPayload{
			GroupID:      strings.TrimSpace(groupID),
			DocToken:     docToken,
			Action:       "share_publish",
			ActorContact: actorContact,
		},
	})
}

func (b *DocGroupBridge) Revoke(ctx context.Context, groupID string, from, to cb.BusAddress, actorContact, originURL string) (cb.DeliveryAck, error) {
	return b.bus.Emit(ctx, cb.BusEnvelope{
		Topic:    cb.TopicDocGroup,
		Kind:     cb.KindDocGroupRevoke,
		ScopeID:  strings.TrimSpace(groupID),
		From:     from,
		To:       to,
		Priority: cb.PriorityControl,
		Payload: cb.DocGroupEventPayload{
			GroupID:      strings.TrimSpace(groupID),
			Action:       "revoke",
			ActorContact: actorContact,
			OriginURL:    strings.TrimSpace(originURL),
		},
	})
}

// RemoteControlBridge drives remote-control control-plane events over HubBus
// and requests short-lived stream tickets for the direct-first data plane.
type RemoteControlBridge struct {
	bus *LocalBus
}

func NewRemoteControlBridge(bus *LocalBus) *RemoteControlBridge {
	return &RemoteControlBridge{bus: bus}
}

// ValidateRemoteControlOutbound enforces content-level permission checks:
// a view-only grant may never request a control stream ticket or write action.
func ValidateRemoteControlOutbound(_ context.Context, authz cb.AuthzContext, env cb.BusEnvelope) error {
	p, ok := env.Payload.(cb.RemoteControlEventPayload)
	if !ok {
		return nil
	}
	wantPerm := strings.ToLower(strings.TrimSpace(p.Permission))
	if wantPerm == "control" {
		hasControl := false
		for _, perm := range authz.Permissions {
			if perm == "*" || perm == "control" {
				hasControl = true
				break
			}
		}
		if !hasControl {
			return cb.NewBusError(cb.ErrCodeAuthzDenied, "view-only grant cannot request control permission")
		}
	}
	return nil
}

func (b *RemoteControlBridge) Invite(ctx context.Context, grantID string, from, to cb.BusAddress, permission, targetMachineName, expiresAt, streamTicket, relayURL string) (cb.DeliveryAck, error) {
	return b.bus.Emit(ctx, cb.BusEnvelope{
		Topic:    cb.TopicRemoteControl,
		Kind:     cb.KindRCInvite,
		ScopeID:  strings.TrimSpace(grantID),
		From:     from,
		To:       to,
		Priority: cb.PriorityControl,
		Payload: cb.RemoteControlEventPayload{
			GrantID:           strings.TrimSpace(grantID),
			Permission:        strings.TrimSpace(permission),
			Action:            "invite",
			TargetMachineName: targetMachineName,
			ExpiresAt:         expiresAt,
			StreamTicket:      strings.TrimSpace(streamTicket),
			RelayURL:          strings.TrimSpace(relayURL),
		},
	})
}

func (b *RemoteControlBridge) RequestStreamTicket(ctx context.Context, grantID string, from, to cb.BusAddress, requestedPerm string, timeout time.Duration) (cb.BusResponse, error) {
	return b.bus.Request(ctx, cb.BusEnvelope{
		Topic:    cb.TopicRemoteControl,
		Kind:     cb.KindRCStreamTicket,
		ScopeID:  strings.TrimSpace(grantID),
		From:     from,
		To:       to,
		Priority: cb.PriorityControl,
		Payload: cb.RemoteControlEventPayload{
			GrantID:    strings.TrimSpace(grantID),
			Permission: strings.TrimSpace(requestedPerm),
			Action:     "stream_ticket",
		},
	}, timeout)
}

// AssetShareBridge emits cross-Hub knowledge/workspace/digital-asset share events.
type AssetShareBridge struct {
	bus *LocalBus
}

func NewAssetShareBridge(bus *LocalBus) *AssetShareBridge {
	return &AssetShareBridge{bus: bus}
}

func (b *AssetShareBridge) Grant(ctx context.Context, shareID, assetKind, assetID, title, visibilityScope, grantID, expiresAt string, from, to cb.BusAddress) (cb.DeliveryAck, error) {
	return b.bus.Emit(ctx, cb.BusEnvelope{
		Topic:    cb.TopicAssetShare,
		Kind:     cb.KindAssetShareGrant,
		ScopeID:  strings.TrimSpace(shareID),
		From:     from,
		To:       to,
		Priority: cb.PriorityInteractive,
		Payload: cb.AssetShareEventPayload{
			AssetKind:       assetKind,
			AssetID:         assetID,
			Title:           title,
			VisibilityScope: visibilityScope,
			GrantID:         grantID,
			ExpiresAt:       expiresAt,
		},
	})
}

func (b *AssetShareBridge) Revoke(ctx context.Context, shareID, assetKind, assetID string, from, to cb.BusAddress) (cb.DeliveryAck, error) {
	return b.bus.Emit(ctx, cb.BusEnvelope{
		Topic:    cb.TopicAssetShare,
		Kind:     cb.KindAssetShareRevoke,
		ScopeID:  strings.TrimSpace(shareID),
		From:     from,
		To:       to,
		Priority: cb.PriorityControl,
		Payload: cb.AssetShareEventPayload{
			AssetKind: assetKind,
			AssetID:   assetID,
		},
	})
}

// FileGrantBridge requests short-lived DataGrantTickets over HubBus control plane.
type FileGrantBridge struct {
	bus *LocalBus
}

func NewFileGrantBridge(bus *LocalBus) *FileGrantBridge {
	return &FileGrantBridge{bus: bus}
}

func (b *FileGrantBridge) RequestGrant(ctx context.Context, scopeID, assetKind, assetID string, from, to cb.BusAddress, timeout time.Duration) (cb.BusResponse, error) {
	return b.bus.Request(ctx, cb.BusEnvelope{
		Topic:    cb.TopicFile,
		Kind:     cb.KindFileGrantCreate,
		ScopeID:  strings.TrimSpace(scopeID),
		From:     from,
		To:       to,
		Priority: cb.PriorityInteractive,
		Payload: cb.FileGrantPayload{
			AssetKind: assetKind,
			AssetID:   assetID,
		},
	}, timeout)
}
