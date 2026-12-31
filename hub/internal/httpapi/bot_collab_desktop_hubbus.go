package httpapi

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	cb "github.com/RapidAI/CodeClaw/corelib/hubbus"
	"github.com/RapidAI/CodeClaw/corelib/mrdp"
	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
)

const (
	hubBusKindCollabDesktopGrantSync       = "collab.desktop_grant.sync"
	hubBusKindCollabDesktopViewRequest     = "collab.desktop_view.request"
	hubBusKindCollabDesktopTakeoverRequest = "collab.desktop_takeover.request"
	hubBusKindCollabDesktopDisconnect      = "collab.desktop_disconnect"
)

// emitCrossHubCollabDesktopGrantSync publishes a per-bot desktop grant update
// over HubBus TopicCollab so the peer Hub updates its view of desktop access.
func emitCrossHubCollabDesktopGrantSync(ctx context.Context, tenantID string, inv botmgmt.CollabInvite, botID, accessLevel string) error {
	if !inv.IsCrossHub() {
		return nil
	}
	bus, _ := currentCollabBridge()
	if bus == nil {
		return errors.New("HubBus 未启用，无法跨 Hub 同步协作桌面授权")
	}
	_, err := bus.Emit(ctx, cb.BusEnvelope{
		Topic:    cb.TopicCollab,
		Kind:     hubBusKindCollabDesktopGrantSync,
		ScopeID:  inv.ID,
		Priority: cb.PriorityInteractive,
		From:     cb.BusAddress{HubID: bus.SelfHubID(), TenantID: tenantID, UserID: inv.ToUserID},
		To:       cb.BusAddress{HubID: inv.FromHubID, TenantID: tenantID, UserID: inv.FromUserID},
		Payload: cb.CollabMsgPayload{
			CollabAction: "desktop_grant_sync",
			SharedBotID:  strings.TrimSpace(botID),
			Permissions:  strings.ToLower(strings.TrimSpace(accessLevel)),
		},
	})
	return err
}

// requestCrossHubCollabDesktopView routes a cross-Hub desktop view request
// through HubBus and issues a short-lived mrdp.DataGrantTicket (RoleObserver).
func requestCrossHubCollabDesktopView(ctx context.Context, tenantID string, inv botmgmt.CollabInvite, viewerUserID, botID string) (botmgmt.CollabDesktopViewResult, error) {
	bus, _ := currentCollabBridge()
	if bus == nil {
		return botmgmt.CollabDesktopViewResult{}, errors.New("HubBus 未启用，无法跨 Hub 查看协作桌面")
	}
	now := time.Now().UTC()
	ticket, err := mrdp.SignTicket(remoteControlStreamSecret(), mrdp.DataGrantTicket{
		TicketID:  inv.ID + ":" + strings.TrimSpace(botID),
		TenantID:  tenantID,
		UserID:    viewerUserID,
		DisplayID: strings.TrimSpace(botID),
		Role:      mrdp.RoleObserver,
		ExpUnixMS: now.Add(cb.DefaultDataGrantTTL).UnixMilli(),
	})
	if err != nil {
		return botmgmt.CollabDesktopViewResult{}, err
	}
	_, err = bus.Emit(ctx, cb.BusEnvelope{
		Topic:    cb.TopicCollab,
		Kind:     hubBusKindCollabDesktopViewRequest,
		ScopeID:  inv.ID,
		Priority: cb.PriorityInteractive,
		From:     cb.BusAddress{HubID: bus.SelfHubID(), TenantID: tenantID, UserID: viewerUserID},
		To:       cb.BusAddress{HubID: inv.ToHubID, TenantID: tenantID, UserID: inv.ToUserID, BotID: strings.TrimSpace(botID)},
		Payload: cb.CollabMsgPayload{
			CollabAction: "desktop_view",
			SharedBotID:  strings.TrimSpace(botID),
			State:        "view",
			Text:         ticket,
		},
	})
	if err != nil {
		return botmgmt.CollabDesktopViewResult{}, err
	}
	return botmgmt.CollabDesktopViewResult{
		Status:      "ready",
		DesktopKind: botmgmt.CollabDesktopKindLinuxIsolated,
		AccessLevel: botmgmt.CollabDesktopAccessView,
		NoVNCURL:    fmt.Sprintf("/api/v1/desktop-handoff/%s/h264.html?proto=mrdp2&view_only=1", ticket),
	}, nil
}

// requestCrossHubCollabDesktopTakeover routes a cross-Hub takeover action
// through HubBus and signs a short-lived mrdp.DataGrantTicket (RoleHuman).
func requestCrossHubCollabDesktopTakeover(ctx context.Context, tenantID string, inv botmgmt.CollabInvite, viewerUserID, viewerContact, botID, action string) (botmgmt.CollabDesktopTakeoverResult, error) {
	bus, _ := currentCollabBridge()
	if bus == nil {
		return botmgmt.CollabDesktopTakeoverResult{}, errors.New("HubBus 未启用，无法跨 Hub 接管协作桌面")
	}
	action = strings.ToLower(strings.TrimSpace(action))
	now := time.Now().UTC()
	var ticket string
	if action == "begin" || action == "heartbeat" {
		var err error
		ticket, err = mrdp.SignTicket(remoteControlStreamSecret(), mrdp.DataGrantTicket{
			TicketID:  inv.ID + ":" + strings.TrimSpace(botID),
			TenantID:  tenantID,
			UserID:    viewerUserID,
			DisplayID: strings.TrimSpace(botID),
			Role:      mrdp.RoleHuman,
			ExpUnixMS: now.Add(cb.DefaultDataGrantTTL).UnixMilli(),
		})
		if err != nil {
			return botmgmt.CollabDesktopTakeoverResult{}, err
		}
	}
	prio := cb.PriorityInteractive
	if action == "end" {
		prio = cb.PriorityControl
	}
	_, err := bus.Emit(ctx, cb.BusEnvelope{
		Topic:    cb.TopicCollab,
		Kind:     hubBusKindCollabDesktopTakeoverRequest,
		ScopeID:  inv.ID,
		Priority: prio,
		From:     cb.BusAddress{HubID: bus.SelfHubID(), TenantID: tenantID, UserID: viewerUserID},
		To:       cb.BusAddress{HubID: inv.ToHubID, TenantID: tenantID, UserID: inv.ToUserID, BotID: strings.TrimSpace(botID)},
		Payload: cb.CollabMsgPayload{
			CollabAction: "desktop_takeover",
			SharedBotID:  strings.TrimSpace(botID),
			FromLabel:    viewerContact,
			State:        action,
			Text:         ticket,
		},
	})
	if err != nil {
		return botmgmt.CollabDesktopTakeoverResult{}, err
	}
	res := botmgmt.CollabDesktopTakeoverResult{
		OK:          true,
		Action:      action,
		DesktopKind: botmgmt.CollabDesktopKindLinuxIsolated,
		Active:      action == "begin" || action == "heartbeat",
	}
	if ticket != "" {
		res.NoVNCURL = fmt.Sprintf("/api/v1/desktop-handoff/%s/h264.html?proto=mrdp2&view_only=0", ticket)
		res.LeaseExpiresAt = now.Add(cb.DefaultDataGrantTTL).Format(time.RFC3339)
	}
	return res, nil
}

// emitCrossHubCollabDesktopDisconnect sends a highest-priority (PriorityControl)
// disconnect envelope over HubBus so the peer Hub revokes DataGrantTicket and
// terminates active direct/relay streams immediately.
func emitCrossHubCollabDesktopDisconnect(ctx context.Context, tenantID string, inv botmgmt.CollabInvite, actorUserID, botID string) error {
	if !inv.IsCrossHub() {
		return nil
	}
	bus, _ := currentCollabBridge()
	if bus == nil {
		return nil
	}
	toHub, toUser := inv.ToHubID, inv.ToUserID
	if actorUserID == inv.ToUserID {
		toHub, toUser = inv.FromHubID, inv.FromUserID
	}
	_, err := bus.Emit(ctx, cb.BusEnvelope{
		Topic:    cb.TopicCollab,
		Kind:     hubBusKindCollabDesktopDisconnect,
		ScopeID:  inv.ID,
		Priority: cb.PriorityControl,
		From:     cb.BusAddress{HubID: bus.SelfHubID(), TenantID: tenantID, UserID: actorUserID},
		To:       cb.BusAddress{HubID: toHub, TenantID: tenantID, UserID: toUser, BotID: strings.TrimSpace(botID)},
		Payload: cb.CollabMsgPayload{
			CollabAction: "desktop_disconnect",
			SharedBotID:  strings.TrimSpace(botID),
			State:        "disconnect",
		},
	})
	return err
}
