package httpapi

import (
	"context"
	"errors"
	"log"
	"strings"
	"sync"
	"time"

	cb "github.com/RapidAI/CodeClaw/corelib/hubbus"
	"github.com/RapidAI/CodeClaw/hub/internal/agentshare"
	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
	"github.com/RapidAI/CodeClaw/hub/internal/hubbus"
	"github.com/RapidAI/CodeClaw/hub/internal/rdprelaymgr"
	"github.com/RapidAI/CodeClaw/hub/internal/remotecontrol"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

var httpHubBus = struct {
	sync.RWMutex
	bus        *hubbus.LocalBus
	agentShare *hubbus.AgentShareBridge
	collab     *hubbus.CollabBridge
	docGroup   *hubbus.DocGroupBridge
	rc         *hubbus.RemoteControlBridge
	assetShare *hubbus.AssetShareBridge
	fileGrant  *hubbus.FileGrantBridge

	agentShareSvc    *agentshare.Service
	agentShareID     *auth.IdentityService
	agentShareCancel func(string)
	remoteControlSvc *remotecontrol.Service
	remoteControlID  *auth.IdentityService
	rdpRelayMgr      *rdprelaymgr.Service
	collabSvc        *botmgmt.Service
	collabID         *auth.IdentityService
}{}

func registerHubBusAgentShareService(svc *agentshare.Service, id *auth.IdentityService, cancelStreams func(string)) {
	httpHubBus.Lock()
	httpHubBus.agentShareSvc = svc
	httpHubBus.agentShareID = id
	httpHubBus.agentShareCancel = cancelStreams
	httpHubBus.Unlock()
}

func registerHubBusRemoteControlService(svc *remotecontrol.Service, id *auth.IdentityService) {
	httpHubBus.Lock()
	httpHubBus.remoteControlSvc = svc
	httpHubBus.remoteControlID = id
	httpHubBus.Unlock()
}

func registerHubBusRDPRelayMgr(mgr *rdprelaymgr.Service) {
	httpHubBus.Lock()
	httpHubBus.rdpRelayMgr = mgr
	httpHubBus.Unlock()
}

func registerHubBusCollabService(svc *botmgmt.Service, id *auth.IdentityService) {
	httpHubBus.Lock()
	httpHubBus.collabSvc = svc
	httpHubBus.collabID = id
	httpHubBus.Unlock()
}

// HandleHubBusAgentShareEvent dispatches inbound cross-Hub Agent Share events
// from HubBus directly into the local agentshare.Service.
func HandleHubBusAgentShareEvent(ctx context.Context, _ cb.AuthzContext, env cb.BusEnvelope) (cb.BusResponse, error) {
	httpHubBus.RLock()
	svc := httpHubBus.agentShareSvc
	idSvc := httpHubBus.agentShareID
	cancelStreams := httpHubBus.agentShareCancel
	httpHubBus.RUnlock()
	if svc == nil {
		err := cb.NewBusError(cb.ErrCodeNoExecutor, "agent_share service unavailable")
		return cb.BusResponse{OK: false, ErrorCode: cb.ErrCodeNoExecutor, ErrorMsg: err.Error()}, err
	}
	p, ok := env.Payload.(cb.AgentShareEventPayload)
	if !ok {
		return cb.BusResponse{OK: true}, nil
	}
	shareID := strings.TrimSpace(p.ShareID)
	if shareID == "" {
		shareID = strings.TrimSpace(env.ScopeID)
	}
	if shareID == "" {
		return cb.BusResponse{OK: true}, nil
	}
	if env.Kind == cb.KindAgentShareRequest {
		if idSvc == nil {
			return cb.BusResponse{OK: false, ErrorCode: cb.ErrCodeNoExecutor, ErrorMsg: "identity service unavailable"}, nil
		}
		tenantID := store.NormalizeTenantID(env.To.TenantID)
		providerUserID := companionContactUserID(ctx, idSvc, tenantID, env.To.UserID)
		if providerUserID == "" {
			providerUserID = companionContactUserIDAcrossTenants(ctx, idSvc, env.To.UserID)
		}
		if providerUserID == "" {
			return cb.BusResponse{OK: false, ErrorCode: cb.ErrCodeTargetUnknown, ErrorMsg: "provider user not found"}, nil
		}
		// Preserve env.To.UserID as ProviderContact so outbound HubBus replies
		// match the exact invitee UserID registered in the HubBus Scope ledger.
		providerContact := strings.TrimSpace(env.To.UserID)
		providerName := providerContact
		if info, _ := (agentShareUsers{identity: idSvc}).LookupByID(ctx, tenantID, providerUserID); info != nil {
			if providerContact == "" && info.Contact != "" {
				providerContact = info.Contact
			}
			if info.Name != "" {
				providerName = info.Name
			}
		}
		consumerHub := strings.TrimSpace(env.From.HubID)
		if consumerHub == "" {
			consumerHub = strings.TrimSpace(p.DirectURL)
		}
		providerHub := companionLocalOrigin()
		if providerHub == "" {
			providerHub = strings.TrimSpace(env.To.HubID)
		}
		if _, err := svc.ReceiveFederatedRequest(ctx, agentshare.Relation{
			ID:              shareID,
			TenantID:        tenantID,
			ConsumerUserID:  env.From.UserID,
			ConsumerContact: env.From.UserID,
			ConsumerName:    p.ProviderName,
			ProviderUserID:  providerUserID,
			ProviderContact: providerContact,
			ProviderName:    providerName,
			Note:            p.Note,
			ConsumerHubURL:  consumerHub,
			ProviderHubURL:  providerHub,
		}); err != nil {
			return cb.BusResponse{OK: false, ErrorMsg: err.Error()}, err
		}
		return cb.BusResponse{OK: true}, nil
	}
	event := ""
	switch env.Kind {
	case cb.KindAgentShareDecision:
		act := strings.ToLower(strings.TrimSpace(p.EventType))
		if act == "" {
			act = strings.ToLower(strings.TrimSpace(p.Note))
		}
		switch act {
		case "reject", "rejected":
			event = "reject"
		default:
			event = "accept"
		}
	case cb.KindAgentShareTokenIssue:
		if strings.EqualFold(strings.TrimSpace(p.Note), "resume") {
			event = "resume"
		} else {
			event = "accept"
		}
	case cb.KindAgentShareTokenRevoke:
		switch strings.ToLower(strings.TrimSpace(p.Note)) {
		case "pause":
			event = "pause"
		case "revoke_by_consumer":
			event = "revoke_by_consumer"
		default:
			event = "revoke"
		}
	case cb.KindAgentShareModelsSync:
		event = "models_updated"
	default:
		return cb.BusResponse{OK: true}, nil
	}
	models := make([]agentshare.ExposedModel, 0, len(p.Models))
	for i, m := range p.Models {
		models = append(models, agentshare.ExposedModel{
			ExposedModelID: m.ModelID,
			DisplayName:    m.DisplayName,
			IsDefault:      i == 0,
			SortOrder:      i,
			Enabled:        true,
		})
	}
	providerUserID := env.From.UserID
	providerName := p.ProviderName
	if event == "revoke_by_consumer" {
		// Never overwrite rel.ProviderUserID with the consumer's sender ID.
		providerUserID = ""
		providerName = ""
	}
	if _, err := svc.ApplyFederatedEvent(ctx, shareID, event, providerUserID, providerName, "", p.TokenRef, models); err != nil {
		return cb.BusResponse{OK: false, ErrorMsg: err.Error()}, err
	}
	if cancelStreams != nil && (event == "pause" || event == "revoke" || event == "revoke_by_provider" || event == "revoke_by_consumer") {
		cancelStreams(shareID)
	}
	return cb.BusResponse{OK: true}, nil
}

// HandleHubBusRemoteControlEvent dispatches inbound cross-Hub remote-control
// invites, decisions, and revocations from HubBus into remotecontrol.Service.
func HandleHubBusRemoteControlEvent(ctx context.Context, _ cb.AuthzContext, env cb.BusEnvelope) (cb.BusResponse, error) {
	httpHubBus.RLock()
	svc := httpHubBus.remoteControlSvc
	idSvc := httpHubBus.remoteControlID
	httpHubBus.RUnlock()
	if svc == nil || idSvc == nil {
		err := cb.NewBusError(cb.ErrCodeNoExecutor, "remote_control service unavailable")
		return cb.BusResponse{OK: false, ErrorCode: cb.ErrCodeNoExecutor, ErrorMsg: err.Error()}, err
	}
	p, ok := env.Payload.(cb.RemoteControlEventPayload)
	if !ok {
		return cb.BusResponse{OK: true}, nil
	}
	grantID := strings.TrimSpace(p.GrantID)
	if grantID == "" {
		grantID = strings.TrimSpace(env.ScopeID)
	}
	if grantID == "" {
		return cb.BusResponse{OK: true}, nil
	}
	switch env.Kind {
	case cb.KindRCInvite:
		targetUserID := companionContactUserIDAcrossTenants(ctx, idSvc, env.To.UserID)
		if targetUserID == "" {
			return cb.BusResponse{OK: false, ErrorCode: cb.ErrCodeTargetUnknown, ErrorMsg: "target user not found"}, nil
		}
		now := time.Now().UTC()
		expiresAt := now.Add(7 * 24 * time.Hour)
		if parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(p.ExpiresAt)); err == nil {
			expiresAt = parsed.UTC()
		}
		controllerHub := companionHubBaseURL(p.RelayURL)
		if controllerHub == "" {
			controllerHub = strings.TrimSpace(env.From.HubID)
		}
		targetHub := companionLocalOrigin()
		if targetHub == "" {
			targetHub = strings.TrimSpace(env.To.HubID)
		}
		if err := svc.ImportFederatedInvite(ctx, remotecontrol.Grant{
			ID:                    grantID,
			TenantID:              env.From.TenantID,
			ControllerUserID:      env.From.UserID,
			ControllerMachineID:   env.From.MachineID,
			ControllerMachineName: p.TargetMachineName,
			TargetUserID:          targetUserID,
			TargetAccount:         env.To.UserID,
			Permission:            p.Permission,
			ControllerHub:         controllerHub,
			TargetHub:             targetHub,
			FederationSecret:      strings.TrimSpace(p.StreamTicket),
			CreatedAt:             now,
			ExpiresAt:             expiresAt,
			UpdatedAt:             now,
		}); err != nil {
			return cb.BusResponse{OK: false, ErrorMsg: err.Error()}, err
		}
		return cb.BusResponse{OK: true}, nil
	case cb.KindRCDecision, cb.KindRCRevoke:
		secret := strings.TrimSpace(p.StreamTicket)
		action := strings.ToLower(strings.TrimSpace(p.Action))
		if env.Kind == cb.KindRCRevoke || action == "revoke" {
			fromController := strings.EqualFold(strings.TrimSpace(p.Action), "revoke_by_controller")
			if err := svc.RevokeFederated(ctx, grantID, secret, fromController); err != nil {
				return cb.BusResponse{OK: false, ErrorMsg: err.Error()}, err
			}
			return cb.BusResponse{OK: true}, nil
		}
		if action == "accept" {
			if _, err := svc.AcceptFederated(ctx, grantID, secret, env.From.MachineID, p.TargetMachineName, p.Permission); err != nil {
				return cb.BusResponse{OK: false, ErrorMsg: err.Error()}, err
			}
			return cb.BusResponse{OK: true}, nil
		}
		if action == "decline" || action == "reject" {
			if err := svc.RejectFederated(ctx, grantID, secret); err != nil {
				return cb.BusResponse{OK: false, ErrorMsg: err.Error()}, err
			}
			return cb.BusResponse{OK: true}, nil
		}
		return cb.BusResponse{OK: true}, nil
	case cb.KindRCRelayPlan:
		httpHubBus.RLock()
		mgr := httpHubBus.rdpRelayMgr
		httpHubBus.RUnlock()
		if mgr == nil {
			return cb.BusResponse{OK: true}, nil
		}
		targetUserID := companionContactUserIDAcrossTenants(ctx, idSvc, env.To.UserID)
		if targetUserID == "" {
			targetUserID = strings.TrimSpace(env.To.UserID)
		}
		if targetUserID == "" {
			return cb.BusResponse{OK: true}, nil
		}
		tenantID := store.NormalizeTenantID(env.To.TenantID)
		cand, found, err := mgr.PlanUserPrivateCandidate(ctx, tenantID, targetUserID, grantID, p.Permission)
		if err != nil {
			return cb.BusResponse{OK: false, ErrorMsg: err.Error()}, err
		}
		if !found {
			return cb.BusResponse{OK: true}, nil
		}
		return cb.BusResponse{
			OK: true,
			Payload: cb.RemoteControlEventPayload{
				GrantID:       grantID,
				Permission:    cand.Permission,
				RelayURL:      cand.RelayURL,
				RelayName:     cand.RelayName,
				TLSCertSHA256: cand.TLSCertSHA256,
				RoomID:        cand.RoomID,
				StreamTicket:  cand.ViewerTicket,
				HostTicket:    cand.HostTicket,
			},
		}, nil
	default:
		return cb.BusResponse{OK: true}, nil
	}
}

// HandleHubBusDocGroupEvent persists inbound cross-Hub document-group invite
// and revoke events directly into companionRemoteInvites.
func HandleHubBusDocGroupEvent(ctx context.Context, _ cb.AuthzContext, env cb.BusEnvelope) (cb.BusResponse, error) {
	p, ok := env.Payload.(cb.DocGroupEventPayload)
	if !ok {
		return cb.BusResponse{OK: true}, nil
	}
	groupID := strings.TrimSpace(p.GroupID)
	if groupID == "" {
		groupID = strings.TrimSpace(env.ScopeID)
	}
	contact := strings.TrimSpace(env.To.UserID)
	origin := companionHubBaseURL(p.OriginURL)
	if origin == "" {
		origin = strings.TrimSpace(env.From.HubID)
	}
	if groupID == "" || contact == "" || origin == "" {
		return cb.BusResponse{OK: true}, nil
	}
	loadCompanionRemoteInvites()
	key := companionRemoteInviteKey(origin, groupID, contact)
	if companionHubBaseURL(origin) == "" {
		key = origin + "|" + groupID + "|" + contact
	}
	switch env.Kind {
	case cb.KindDocGroupInvite:
		userID := ""
		if idSvc := companionFederationIdentity(); idSvc != nil {
			userID = companionContactUserIDAcrossTenants(ctx, idSvc, contact)
		}
		owner := strings.TrimSpace(p.ActorContact)
		if owner == "" {
			owner = "一位用户"
		}
		companionRemoteInvites.Lock()
		invite := companionRemoteInvites.items[key]
		invite.GroupID = groupID
		invite.Name = p.GroupName
		invite.Owner = owner
		invite.Contact = contact
		invite.OriginHub = origin
		if sec := strings.TrimSpace(p.Secret); sec != "" {
			invite.Secret = sec
		}
		if invite.Status != "accepted" {
			invite.Status = "pending"
			invite.Muted = false
		}
		if userID != "" {
			invite.UserID = userID
		}
		if invite.InvitedAt.IsZero() {
			invite.InvitedAt = time.Now().UTC()
		}
		companionRemoteInvites.items[key] = invite
		err := persistCompanionRemoteInvitesLocked()
		companionRemoteInvites.Unlock()
		if err != nil {
			return cb.BusResponse{OK: false, ErrorMsg: err.Error()}, err
		}
		if invite.UserID != "" {
			companionRemoteSnapForget(invite.UserID, invite.GroupID)
		}
		if invite.Status == "pending" && invite.UserID != "" {
			if notifier := companionGroupInviteNotifierFor(); notifier != nil {
				noticeID := notifier.notifyInvite(ctx, companionDocGroup{
					ID:         groupID,
					Name:       p.GroupName,
					OwnerLabel: owner,
				}, contact, invite.UserID)
				if noticeID != "" {
					companionStoreRemoteNotice(key, noticeID)
				}
			}
		}
	case cb.KindDocGroupRevoke:
		companionRemoteInvites.Lock()
		var removed []companionRemoteInvite
		if prev, exists := companionRemoteInvites.items[key]; exists {
			removed = append(removed, prev)
			delete(companionRemoteInvites.items, key)
		}
		if hubID := strings.TrimSpace(env.From.HubID); hubID != "" && hubID != origin {
			altKey := hubID + "|" + groupID + "|" + contact
			if prev, exists := companionRemoteInvites.items[altKey]; exists {
				removed = append(removed, prev)
				delete(companionRemoteInvites.items, altKey)
			}
		}
		err := persistCompanionRemoteInvitesLocked()
		companionRemoteInvites.Unlock()
		if err != nil {
			return cb.BusResponse{OK: false, ErrorMsg: err.Error()}, err
		}
		for _, prev := range removed {
			if prev.UserID != "" {
				companionRemoteSnapForget(prev.UserID, prev.GroupID)
			}
			if prev.NotificationID != "" {
				if notifier := companionGroupInviteNotifierFor(); notifier != nil {
					notifier.revokeInvites(ctx, prev.NotificationID)
				}
			}
		}
	default:
		log.Printf("[hubbus-docgroup] kind=%s group=%s from=%s/%s to=%s action=%s", env.Kind, groupID, origin, env.From.UserID, contact, p.Action)
	}
	return cb.BusResponse{OK: true}, nil
}

// HandleHubBusCollabEvent persists inbound cross-Hub Bot collaboration events
// into botmgmt.Service when available.
func HandleHubBusCollabEvent(ctx context.Context, _ cb.AuthzContext, env cb.BusEnvelope) (cb.BusResponse, error) {
	httpHubBus.RLock()
	svc := httpHubBus.collabSvc
	idSvc := httpHubBus.collabID
	httpHubBus.RUnlock()
	p, ok := env.Payload.(cb.CollabMsgPayload)
	if !ok {
		return cb.BusResponse{OK: true}, nil
	}
	if svc == nil {
		err := cb.NewBusError(cb.ErrCodeNoExecutor, "collab service unavailable")
		return cb.BusResponse{OK: false, ErrorCode: cb.ErrCodeNoExecutor, ErrorMsg: err.Error()}, err
	}
	tenantID := store.NormalizeTenantID(env.To.TenantID)
	toUserID := strings.TrimSpace(env.To.UserID)
	if idSvc != nil {
		resolved := companionContactUserID(ctx, idSvc, tenantID, toUserID)
		if resolved == "" {
			resolved = companionContactUserIDAcrossTenants(ctx, idSvc, toUserID)
		}
		if resolved != "" {
			toUserID = resolved
		}
	}
	switch env.Kind {
	case cb.KindCollabInvite:
		fromContact := strings.TrimSpace(p.FromLabel)
		if fromContact == "" {
			fromContact = env.From.UserID
		}
		perms := cb.CollabPermissionSlice(p.Permissions)
		if _, err := svc.CreateCrossHubCollabInvite(ctx, tenantID, env.ScopeID, env.From.HubID, env.From.UserID, fromContact, env.To.HubID, toUserID, env.To.UserID, perms); err != nil {
			return cb.BusResponse{OK: false, ErrorMsg: err.Error()}, err
		}
	case cb.KindCollabInviteRespond:
		var botIDs []string
		for _, b := range p.EffectiveSharedBots() {
			if strings.TrimSpace(b.BotID) != "" {
				botIDs = append(botIDs, strings.TrimSpace(b.BotID))
			}
		}
		perms := cb.CollabPermissionSlice(p.Permissions)
		if _, err := svc.ApplyInboundCrossHubRespond(ctx, tenantID, env.ScopeID, p.Decision, perms, botIDs); err != nil {
			return cb.BusResponse{OK: false, ErrorMsg: err.Error()}, err
		}
	case cb.KindCollabBotUpdated:
		var botIDs []string
		for _, b := range p.EffectiveSharedBots() {
			if strings.TrimSpace(b.BotID) != "" {
				botIDs = append(botIDs, strings.TrimSpace(b.BotID))
			}
		}
		var perms []string
		if strings.TrimSpace(p.Permissions) != "" {
			perms = cb.CollabPermissionSlice(p.Permissions)
		}
		fromInvitee := false
		if inv, gerr := svc.GetCollabInvite(ctx, tenantID, env.ScopeID); gerr == nil {
			fromInvitee = inv.ToUserID == env.From.UserID && (inv.ToHubID == "" || inv.ToHubID == env.From.HubID)
		}
		if _, err := svc.ApplyInboundCrossHubBotUpdated(ctx, tenantID, env.ScopeID, perms, botIDs, fromInvitee); err != nil {
			return cb.BusResponse{OK: false, ErrorMsg: err.Error()}, err
		}
	case cb.KindCollabRevoke:
		if err := svc.DeleteCrossHubCollabInvite(ctx, tenantID, env.ScopeID); err != nil {
			return cb.BusResponse{OK: false, ErrorMsg: err.Error()}, err
		}
	case cb.KindCollabMessage:
		if _, _, err := svc.ApplyInboundCrossHubNote(ctx, tenantID, env.ScopeID, toUserID, env.From.BotID, env.To.BotID, p.FromLabel, p.Text, env.EnvelopeID, env.ReplyTo, "collab", "", true); err != nil {
			return cb.BusResponse{OK: false, ErrorMsg: err.Error()}, err
		}
	case cb.KindCollabDelegate:
		if p.Hop > 32 {
			err := cb.NewBusError(cb.ErrCodeAuthzDenied, "collaboration_hop_limit")
			return cb.BusResponse{OK: false, ErrorCode: cb.ErrCodeAuthzDenied, ErrorMsg: err.Error()}, err
		}
		text := strings.TrimSpace(p.OrderText)
		if text == "" {
			text = p.Text
		}
		if _, _, err := svc.ApplyInboundCrossHubNote(ctx, tenantID, env.ScopeID, toUserID, env.From.BotID, env.To.BotID, p.FromLabel, text, env.EnvelopeID, env.ReplyTo, "collab", "queued", true); err != nil {
			return cb.BusResponse{OK: false, ErrorMsg: err.Error()}, err
		}
	case cb.KindCollabReport:
		wake := strings.TrimSpace(p.Topic) != "progress"
		if _, _, err := svc.ApplyInboundCrossHubNote(ctx, tenantID, env.ScopeID, toUserID, env.From.BotID, env.To.BotID, p.FromLabel, p.Text, env.EnvelopeID, env.ReplyTo, "collab", p.State, wake); err != nil {
			return cb.BusResponse{OK: false, ErrorMsg: err.Error()}, err
		}
	case cb.KindCollabRoomSay:
		if _, _, err := svc.ApplyInboundCrossHubNote(ctx, tenantID, env.ScopeID, toUserID, env.From.BotID, env.To.BotID, p.FromLabel, p.Text, env.EnvelopeID, env.ReplyTo, "collab", "", true); err != nil {
			return cb.BusResponse{OK: false, ErrorMsg: err.Error()}, err
		}
	default:
		log.Printf("[hubbus-collab] kind=%s scope=%s from=%s/%s to=%s/%s text_len=%d", env.Kind, env.ScopeID, env.From.HubID, env.From.UserID, env.To.HubID, env.To.UserID, len(p.Text))
	}
	return cb.BusResponse{OK: true}, nil
}

// ConfigureHubBus wires the Hub-local message bus into httpapi handlers for
// zero-churn dual-run migration of legacy direct-federation endpoints.
func ConfigureHubBus(bus *hubbus.LocalBus) {
	httpHubBus.Lock()
	defer httpHubBus.Unlock()
	httpHubBus.bus = bus
	if bus == nil {
		httpHubBus.agentShare = nil
		httpHubBus.collab = nil
		httpHubBus.docGroup = nil
		httpHubBus.rc = nil
		httpHubBus.assetShare = nil
		httpHubBus.fileGrant = nil
		return
	}
	httpHubBus.agentShare = hubbus.NewAgentShareBridge(bus)
	httpHubBus.collab = hubbus.NewCollabBridge(bus)
	httpHubBus.docGroup = hubbus.NewDocGroupBridge(bus)
	httpHubBus.rc = hubbus.NewRemoteControlBridge(bus)
	httpHubBus.assetShare = hubbus.NewAssetShareBridge(bus)
	httpHubBus.fileGrant = hubbus.NewFileGrantBridge(bus)
	botmgmt.RegisterCrossHubCollabReportHook(func(ctx context.Context, tenantID string, inv botmgmt.CollabInvite, fromBotID, toBotID, fromLabel, replyTo, topic, state, text string) {
		b, c := currentCollabBridge()
		if b == nil || c == nil {
			return
		}
		fromHub := b.SelfHubID()
		toHub := inv.FromHubID
		toUser := inv.FromUserID
		fromUser := inv.ToUserID
		if strings.TrimSpace(toHub) == "" || toHub == fromHub {
			toHub = inv.ToHubID
			toUser = inv.ToUserID
			fromUser = inv.FromUserID
		}
		_, err := c.Report(ctx, inv.ID, cb.NewID("env_"), replyTo, replyTo, 1,
			cb.BusAddress{HubID: fromHub, TenantID: tenantID, UserID: fromUser, BotID: fromBotID},
			cb.BusAddress{HubID: toHub, TenantID: tenantID, UserID: toUser, BotID: toBotID},
			fromLabel, topic, state, text, topic == "question")
		if err != nil {
			log.Printf("[hubbus-collab] report emit failed scope=%s err=%v", inv.ID, err)
		}
	})
	botmgmt.RegisterCrossHubRoomSayHook(func(ctx context.Context, tenantID string, inv botmgmt.CollabInvite, senderUserID, targetBotID, roomID, roomName, msgID, text string) {
		b, c := currentCollabBridge()
		if b == nil || c == nil {
			return
		}
		_, err := c.RoomSay(ctx, inv.ID, cb.NewID("env_"), roomID, roomName, msgID, msgID, 1,
			cb.BusAddress{HubID: b.SelfHubID(), TenantID: tenantID, UserID: senderUserID},
			cb.BusAddress{HubID: inv.ToHubID, TenantID: tenantID, UserID: inv.ToUserID, BotID: targetBotID},
			inv.FromContact, text,
		)
		if err != nil {
			log.Printf("[hubbus-collab] room_say emit failed scope=%s room=%s err=%v", inv.ID, roomID, err)
		}
	})
	botmgmt.RegisterRemoteCollabBotsLookupHook(func(ctx context.Context, collabID string) []botmgmt.CollabBot {
		b, _ := currentCollabBridge()
		if b == nil || b.Store() == nil {
			return nil
		}
		rows, err := b.Store().ListRemoteBots(ctx, collabID)
		if err != nil || len(rows) == 0 {
			return nil
		}
		out := make([]botmgmt.CollabBot, 0, len(rows))
		for _, r := range rows {
			name := strings.TrimSpace(r.Name)
			if name == "" {
				name = r.BotID
			}
			alias := name
			if strings.TrimSpace(r.OwnerContact) != "" {
				alias = name + "#" + strings.TrimSpace(r.OwnerContact)
			}
			out = append(out, botmgmt.CollabBot{
				BotID:       r.BotID,
				Name:        name,
				Alias:       alias,
				PseudoID:    r.CollabID + ":" + r.BotID,
				InviteID:    r.CollabID,
				OwnerUserID: r.OwnerUserID,
				Contact:     r.OwnerContact,
				Color:       r.Color,
				Shape:       r.Shape,
			})
		}
		return out
	})
}

func currentAgentShareBridge() (*hubbus.LocalBus, *hubbus.AgentShareBridge) {
	httpHubBus.RLock()
	defer httpHubBus.RUnlock()
	return httpHubBus.bus, httpHubBus.agentShare
}

// resolveScopePeerHubID returns the remote peer's logical hub_id from the
// local HubBus Scope ledger, avoiding network discovery when replying on an
// established Scope whose stored hub field is an HTTP URL.
func resolveScopePeerHubID(bus *hubbus.LocalBus, scopeID string) string {
	if bus == nil || strings.TrimSpace(scopeID) == "" {
		return ""
	}
	pe := bus.PolicyEngine()
	if pe == nil {
		return ""
	}
	selfHub := strings.TrimSpace(bus.SelfHubID())
	for _, m := range pe.ScopeMembersForFanOut(scopeID, cb.BusAddress{HubID: selfHub}) {
		h := strings.TrimSpace(m.HubID)
		if h != "" && h != selfHub {
			return h
		}
	}
	return ""
}

// resolveLogicalHubID maps a raw hub ID or hub URL to a logical hub_id using
// companionDiscoverHomeHub when a URL is passed.
func resolveLogicalHubID(ctx context.Context, rawHubOrURL, contact string) string {
	raw := strings.TrimSpace(rawHubOrURL)
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		return raw
	}
	if contact != "" {
		if home, ok := companionDiscoverHomeHub(ctx, contact); ok && strings.TrimSpace(home.HubID) != "" {
			return strings.TrimSpace(home.HubID)
		}
	}
	return ""
}

func resolveLogicalHubIDForScope(ctx context.Context, bus *hubbus.LocalBus, scopeID, rawHubOrURL, contact string) string {
	raw := strings.TrimSpace(rawHubOrURL)
	if raw != "" && !strings.Contains(raw, "://") {
		return raw
	}
	if peer := resolveScopePeerHubID(bus, scopeID); peer != "" {
		return peer
	}
	return resolveLogicalHubID(ctx, raw, contact)
}

// emitAgentShareRequestViaHubBus emits a durable agent_share.request envelope onto HubBus.
func emitAgentShareRequestViaHubBus(ctx context.Context, rel *agentshare.Relation, dstHubOrURL, providerContact string) error {
	bus, _ := currentAgentShareBridge()
	if bus == nil {
		return errors.New("HubBus 未启用，无法跨 Hub 发起 Agent Share")
	}
	if rel == nil {
		return errors.New("agent share relation is nil")
	}
	dstHubID := resolveLogicalHubID(ctx, dstHubOrURL, providerContact)
	if dstHubID == "" {
		return errors.New("无法解析目标 Hub ID，无法跨 Hub 发起 Agent Share")
	}
	_, err := bus.Emit(ctx, cb.BusEnvelope{
		Topic:    cb.TopicAgentShare,
		Kind:     cb.KindAgentShareRequest,
		ScopeID:  rel.ID,
		From:     cb.BusAddress{HubID: bus.SelfHubID(), TenantID: rel.TenantID, UserID: rel.ConsumerUserID},
		To:       cb.BusAddress{HubID: dstHubID, UserID: providerContact},
		Priority: cb.PriorityControl,
		Payload: cb.AgentShareEventPayload{
			ShareID:      rel.ID,
			EventType:    "request",
			ProviderName: rel.ConsumerName,
			DirectURL:    companionLocalOrigin(),
			Note:         rel.Note,
		},
	})
	return err
}

// emitRemoteControlDecisionViaHubBus emits a durable rc.decision / rc.revoke envelope onto HubBus.
func emitRemoteControlDecisionViaHubBus(ctx context.Context, grant remotecontrol.Grant, dstHubOrURL, action string, fromController bool) error {
	httpHubBus.RLock()
	bus := httpHubBus.bus
	httpHubBus.RUnlock()
	if bus == nil {
		return errors.New("HubBus 未启用，无法同步跨 Hub 远控状态")
	}
	lookupContact := ""
	if fromController {
		lookupContact = grant.TargetAccount
	}
	dstHubID := resolveLogicalHubIDForScope(ctx, bus, grant.ID, dstHubOrURL, lookupContact)
	if dstHubID == "" {
		return errors.New("无法解析对端 Hub ID，无法同步跨 Hub 远控状态")
	}
	kind := cb.KindRCDecision
	act := strings.ToLower(strings.TrimSpace(action))
	if act == "revoke" {
		kind = cb.KindRCRevoke
		if fromController {
			act = "revoke_by_controller"
		}
	}
	targetFromUserID := strings.TrimSpace(grant.TargetAccount)
	if targetFromUserID == "" {
		targetFromUserID = grant.TargetUserID
	}
	from := cb.BusAddress{HubID: bus.SelfHubID(), TenantID: grant.TenantID, UserID: targetFromUserID, MachineID: grant.TargetMachineID}
	to := cb.BusAddress{HubID: dstHubID, UserID: grant.ControllerUserID, MachineID: grant.ControllerMachineID}
	if fromController {
		from = cb.BusAddress{HubID: bus.SelfHubID(), TenantID: grant.TenantID, UserID: grant.ControllerUserID, MachineID: grant.ControllerMachineID}
		to = cb.BusAddress{HubID: dstHubID, UserID: grant.TargetAccount}
	}
	_, err := bus.Emit(ctx, cb.BusEnvelope{
		Topic:    cb.TopicRemoteControl,
		Kind:     kind,
		ScopeID:  grant.ID,
		From:     from,
		To:       to,
		Priority: cb.PriorityControl,
		Payload: cb.RemoteControlEventPayload{
			GrantID:           grant.ID,
			Permission:        grant.Permission,
			Action:            act,
			TargetMachineName: grant.TargetMachineName,
			StreamTicket:      strings.TrimSpace(grant.FederationSecret),
		},
	})
	return err
}

// requestRemotePrivateRelayViaHubBus asks the peer Hub over HubBus for the target
// user's primary private relay candidate (signed locally by the peer Hub so
// register passwords and K_ticket never cross Hub boundaries).
func requestRemotePrivateRelayViaHubBus(ctx context.Context, grant remotecontrol.Grant) (rdprelaymgr.RouteCandidate, bool) {
	httpHubBus.RLock()
	bus := httpHubBus.bus
	httpHubBus.RUnlock()
	if bus == nil {
		return rdprelaymgr.RouteCandidate{}, false
	}
	dstHubID := resolveLogicalHubIDForScope(ctx, bus, grant.ID, grant.TargetHub, grant.TargetAccount)
	if dstHubID == "" || dstHubID == bus.SelfHubID() {
		return rdprelaymgr.RouteCandidate{}, false
	}
	resp, err := bus.Request(ctx, cb.BusEnvelope{
		Topic:    cb.TopicRemoteControl,
		Kind:     cb.KindRCRelayPlan,
		ScopeID:  grant.ID,
		From:     cb.BusAddress{HubID: bus.SelfHubID(), TenantID: grant.TenantID, UserID: grant.ControllerUserID, MachineID: grant.ControllerMachineID},
		To:       cb.BusAddress{HubID: dstHubID, UserID: grant.TargetAccount},
		Priority: cb.PriorityControl,
		Payload: cb.RemoteControlEventPayload{
			GrantID:    grant.ID,
			Permission: grant.Permission,
		},
	}, 4*time.Second)
	if err != nil || !resp.OK {
		log.Printf("[rdprelay-hubbus] remote plan skipped grant=%s dst=%s err=%v", grant.ID, dstHubID, err)
		return rdprelaymgr.RouteCandidate{}, false
	}
	p, ok := resp.Payload.(cb.RemoteControlEventPayload)
	if !ok || strings.TrimSpace(p.RelayURL) == "" || strings.TrimSpace(p.RoomID) == "" || strings.TrimSpace(p.StreamTicket) == "" || strings.TrimSpace(p.HostTicket) == "" {
		return rdprelaymgr.RouteCandidate{}, false
	}
	log.Printf("[rdprelay-hubbus] got peer private relay grant=%s dst=%s relay=%s room=%s", grant.ID, dstHubID, p.RelayName, p.RoomID)
	return rdprelaymgr.RouteCandidate{
		Mode:          "private_relay",
		RelayName:     p.RelayName,
		RelayURL:      p.RelayURL,
		TLSCertSHA256: p.TLSCertSHA256,
		RoomID:        p.RoomID,
		ViewerTicket:  p.StreamTicket,
		HostTicket:    p.HostTicket,
		Permission:    p.Permission,
	}, true
}

// dualRunAgentShareEvent persists a durable Agent Share event into HubBus outbox
// so lifecycle decisions, tokens, revocations, and model updates survive Hub
// restarts and transient network outages.
func dualRunAgentShareEvent(ctx context.Context, rel *agentshare.Relation, event, dstHubURL, dstUserID, dstContact, plainToken string, models []agentshare.ExposedModel) {
	bus, bridge := currentAgentShareBridge()
	if bus == nil || bridge == nil || rel == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	lookupContact := strings.TrimSpace(dstContact)
	if lookupContact == "" {
		lookupContact = dstUserID
	}
	dstHubID := resolveLogicalHubIDForScope(ctx, bus, rel.ID, dstHubURL, lookupContact)
	if dstHubID == "" {
		return
	}
	ev := strings.ToLower(strings.TrimSpace(event))
	var fromUserID string
	if ev == "revoke_by_consumer" {
		fromUserID = rel.ConsumerUserID
	} else {
		// Match the invitee UserID registered in HubBus Scope (ProviderContact when set).
		fromUserID = strings.TrimSpace(rel.ProviderContact)
		if fromUserID == "" {
			fromUserID = rel.ProviderUserID
		}
	}
	from := cb.BusAddress{HubID: bus.SelfHubID(), TenantID: rel.TenantID, UserID: fromUserID}
	to := cb.BusAddress{HubID: dstHubID, UserID: dstUserID}
	toExposed := func(in []agentshare.ExposedModel) []cb.AgentShareModel {
		if len(in) == 0 {
			return nil
		}
		out := make([]cb.AgentShareModel, 0, len(in))
		for _, m := range in {
			if !m.Enabled {
				continue
			}
			out = append(out, cb.AgentShareModel{ModelID: m.ExposedModelID, DisplayName: m.DisplayName})
		}
		return out
	}
	var err error
	switch ev {
	case "accept":
		directURL := companionLocalOrigin()
		if directURL == "" {
			directURL = strings.TrimSpace(rel.ProviderHubURL)
		}
		_, err = bridge.EmitDecision(ctx, rel.ID, from, to, "accept", rel.ProviderName, plainToken, directURL, toExposed(models))
	case "reject":
		_, err = bridge.EmitDecision(ctx, rel.ID, from, to, "reject", rel.ProviderName, "", "", nil)
	case "resume":
		_, err = bridge.EmitTokenIssue(ctx, rel.ID, from, to, rel.ProviderName, plainToken, "resume", nil)
	case "revoke", "revoke_by_provider", "revoke_by_consumer", "pause":
		_, err = bridge.EmitTokenRevoke(ctx, rel.ID, from, to, ev)
	case "models_updated":
		_, err = bridge.EmitModelsSync(ctx, rel.ID, from, to, rel.ProviderName, toExposed(models))
	default:
		return
	}
	if err != nil {
		log.Printf("[hubbus-dualrun] agent_share event=%s share=%s skipped: %v", event, rel.ID, err)
	}
}

func currentCollabBridge() (*hubbus.LocalBus, *hubbus.CollabBridge) {
	httpHubBus.RLock()
	defer httpHubBus.RUnlock()
	return httpHubBus.bus, httpHubBus.collab
}

// trySendCrossHubCollabInvite resolves contact via HubCenter's directory.resolve
// (reusing hub_user_links) when a user is not present on the local Hub, persists
// the invitation locally with the shared ScopeID, and emits a durable cross-Hub
// collab.invite envelope over HubBus.
func trySendCrossHubCollabInvite(ctx context.Context, tenantID, fromUserID, fromContact, contact string, perms ...string) (map[string]any, bool, error) {
	bus, collab := currentCollabBridge()
	if bus == nil || collab == nil {
		return nil, false, nil
	}
	httpHubBus.RLock()
	svc := httpHubBus.collabSvc
	httpHubBus.RUnlock()

	resp, err := bus.Request(ctx, cb.BusEnvelope{
		Topic: cb.TopicDirectory,
		Kind:  cb.KindDirectoryResolve,
		From:  cb.BusAddress{HubID: bus.SelfHubID(), TenantID: tenantID, UserID: fromUserID},
		To:    cb.BusAddress{HubID: cb.HubCenterID},
		Payload: cb.DirectoryResolvePayload{
			Contact: contact,
		},
	}, 5*time.Second)
	if err != nil || !resp.OK {
		return nil, false, err
	}
	dp, ok := resp.Payload.(cb.DirectoryResolvePayload)
	if !ok || len(dp.Candidates) == 0 {
		return nil, false, nil
	}
	if len(dp.Candidates) > 1 {
		return map[string]any{
			"ambiguous":  true,
			"contact":    contact,
			"candidates": dp.Candidates,
		}, true, nil
	}
	target := dp.Candidates[0]
	if strings.TrimSpace(target.Address.HubID) == "" || target.Address.IsLocal(bus.SelfHubID()) {
		return nil, false, nil
	}
	permsRaw := "send,delegate"
	if len(perms) > 0 && strings.TrimSpace(perms[0]) != "" {
		norm, ok := cb.NormalizeCollabPermissions(perms[0])
		if !ok {
			return nil, true, cb.NewBusError(cb.ErrCodeInvalidInput, "collaboration permissions must include send")
		}
		permsRaw = norm
	}
	collabID := cb.NewID("collab_")
	if svc != nil {
		if _, lerr := svc.CreateCrossHubCollabInvite(ctx, tenantID, collabID, bus.SelfHubID(), fromUserID, fromContact, target.Address.HubID, target.Address.UserID, contact, cb.CollabPermissionSlice(permsRaw)); lerr != nil {
			return nil, true, lerr
		}
	}
	ack, err := collab.Invite(ctx, collabID,
		cb.BusAddress{HubID: bus.SelfHubID(), TenantID: tenantID, UserID: fromUserID},
		target.Address,
		fromContact,
		permsRaw,
	)
	if err != nil {
		if svc != nil {
			_ = svc.DeleteCrossHubCollabInvite(ctx, tenantID, collabID)
		}
		return nil, true, err
	}
	return map[string]any{
		"id":           collabID,
		"from_user_id": fromUserID,
		"from_contact": fromContact,
		"from_hub_id":  bus.SelfHubID(),
		"to_user_id":   target.Address.UserID,
		"to_contact":   contact,
		"to_hub_id":    target.Address.HubID,
		"status":       "pending",
		"permissions":  cb.CollabPermissionSlice(permsRaw),
		"cross_hub":    true,
		"delivery":     ack.Status,
	}, true, nil
}

// emitCrossHubCollabRespond emits collab.invite_respond (or collab.bot_updated when already accepted).
func emitCrossHubCollabRespond(ctx context.Context, tenantID string, inv botmgmt.CollabInvite, decision string, perms []string, bots []cb.CollabBotMeta, wasAccepted bool) error {
	if !inv.IsCrossHub() {
		return nil
	}
	bus, collab := currentCollabBridge()
	if bus == nil || collab == nil {
		return errors.New("HubBus 未启用，无法跨 Hub 同步协作响应")
	}
	permsRaw := strings.Join(perms, ",")
	if permsRaw == "" {
		permsRaw = strings.Join(inv.Permissions, ",")
	}
	from := cb.BusAddress{HubID: bus.SelfHubID(), TenantID: tenantID, UserID: inv.ToUserID}
	to := cb.BusAddress{HubID: inv.FromHubID, TenantID: tenantID, UserID: inv.FromUserID}
	if wasAccepted {
		d := strings.ToLower(strings.TrimSpace(decision))
		if d != "accept" && d != "accepted" && d != "update" {
			return nil
		}
		_, err := collab.BotUpdated(ctx, inv.ID, from, to, inv.ToContact, permsRaw, bots)
		return err
	}
	var firstID, firstName, firstColor, firstShape string
	if len(bots) > 0 {
		firstID, firstName, firstColor, firstShape = bots[0].BotID, bots[0].Name, bots[0].Color, bots[0].Shape
	}
	_, err := collab.Respond(ctx, inv.ID, from, to, decision, firstID, firstName, firstColor, firstShape, inv.ToContact,
		hubbus.WithRespondPermissions(permsRaw),
		hubbus.WithRespondSharedBots(bots),
	)
	return err
}

// emitCrossHubCollabRevoke emits collab.revoke to the peer Hub.
func emitCrossHubCollabRevoke(ctx context.Context, tenantID string, inv botmgmt.CollabInvite, actorUserID string) error {
	if !inv.IsCrossHub() {
		return nil
	}
	bus, collab := currentCollabBridge()
	if bus == nil || collab == nil {
		return nil
	}
	toHub := inv.ToHubID
	toUser := inv.ToUserID
	if actorUserID == inv.ToUserID {
		toHub = inv.FromHubID
		toUser = inv.FromUserID
	}
	_, err := collab.Revoke(ctx, inv.ID,
		cb.BusAddress{HubID: bus.SelfHubID(), TenantID: tenantID, UserID: actorUserID},
		cb.BusAddress{HubID: toHub, TenantID: tenantID, UserID: toUser},
		actorUserID,
	)
	return err
}

// emitCrossHubCollabPermissionsUpdated syncs updated collaboration permissions to the peer Hub.
func emitCrossHubCollabPermissionsUpdated(ctx context.Context, tenantID string, inv botmgmt.CollabInvite, actorUserID string, perms []string) error {
	if !inv.IsCrossHub() {
		return nil
	}
	bus, collab := currentCollabBridge()
	if bus == nil || collab == nil {
		return errors.New("HubBus 未启用，无法跨 Hub 同步协作权限")
	}
	permsRaw := strings.Join(perms, ",")
	toHub, toUser, fromLabel := inv.ToHubID, inv.ToUserID, inv.FromContact
	if actorUserID == inv.ToUserID {
		toHub, toUser, fromLabel = inv.FromHubID, inv.FromUserID, inv.ToContact
	}
	_, err := collab.BotUpdated(ctx, inv.ID,
		cb.BusAddress{HubID: bus.SelfHubID(), TenantID: tenantID, UserID: actorUserID},
		cb.BusAddress{HubID: toHub, TenantID: tenantID, UserID: toUser},
		fromLabel, permsRaw, nil,
	)
	return err
}

// emitCrossHubCollabMessage emits a clean collab.message over HubBus (with optional
// TopicFile grant references) and writes the local outbound mirror.
func emitCrossHubCollabMessage(ctx context.Context, svc *botmgmt.Service, tenantID string, inv botmgmt.CollabInvite, senderUserID, fromBotID, toBotID, text, clientMsgID string, mailFiles ...botmgmt.BotMailFile) (botmgmt.BotCrossNote, error) {
	bus, collab := currentCollabBridge()
	if bus == nil || collab == nil {
		return botmgmt.BotCrossNote{}, errors.New("HubBus 未启用，无法跨 Hub 发送协作消息")
	}
	envID := strings.TrimSpace(clientMsgID)
	if envID == "" {
		envID = cb.NewID("env_")
	}
	toHub := inv.ToHubID
	toUser := inv.ToUserID
	fromLabel := inv.FromContact
	if senderUserID == inv.ToUserID {
		toHub = inv.FromHubID
		toUser = inv.FromUserID
		fromLabel = inv.ToContact
	}
	var refs []cb.CollabFileRef
	if len(mailFiles) > 0 {
		exp := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
		refs = make([]cb.CollabFileRef, 0, len(mailFiles))
		for _, f := range mailFiles {
			if strings.TrimSpace(f.Name) == "" {
				continue
			}
			refs = append(refs, cb.CollabFileRef{
				GrantID:   cb.NewID("fg_"),
				FileName:  f.Name,
				Mime:      f.MIME,
				SizeBytes: int64(f.Size),
				SHA256:    f.SHA,
				ExpiresAt: exp,
			})
		}
	}
	if _, err := collab.SendMessage(ctx, inv.ID, envID, "",
		cb.BusAddress{HubID: bus.SelfHubID(), TenantID: tenantID, UserID: senderUserID, BotID: fromBotID},
		cb.BusAddress{HubID: toHub, TenantID: tenantID, UserID: toUser, BotID: toBotID},
		fromLabel, botmgmt.CollabDisplayText(text), refs...,
	); err != nil {
		return botmgmt.BotCrossNote{}, err
	}
	return svc.RecordOutboundCrossHubNote(ctx, tenantID, inv.ID, senderUserID, fromBotID, toBotID, fromLabel, text, envID, "", "sent", mailFiles...)
}

// dualRunRemoteControlInvite persists a federated remote-control invite into
// HubBus outbox using the resolved logical destination hub_id.
func dualRunRemoteControlInvite(ctx context.Context, grant remotecontrol.Grant, dstHubID, targetContact string) error {
	httpHubBus.RLock()
	bus, rc := httpHubBus.bus, httpHubBus.rc
	httpHubBus.RUnlock()
	if bus == nil || rc == nil {
		return errors.New("HubBus 未启用，无法跨 Hub 发起远控邀请")
	}
	dstHubID = resolveLogicalHubID(ctx, dstHubID, targetContact)
	if dstHubID == "" {
		return errors.New("无法解析目标 Hub ID，无法跨 Hub 发起远控邀请")
	}
	relayURL := strings.TrimSpace(grant.ControllerHub)
	if relayURL == "" {
		relayURL = companionLocalOrigin()
	}
	_, err := rc.Invite(ctx, grant.ID,
		cb.BusAddress{HubID: bus.SelfHubID(), TenantID: grant.TenantID, UserID: grant.ControllerUserID, MachineID: grant.ControllerMachineID},
		cb.BusAddress{HubID: dstHubID, UserID: targetContact},
		grant.Permission,
		grant.ControllerMachineName,
		grant.ExpiresAt.UTC().Format(time.RFC3339),
		grant.FederationSecret,
		relayURL,
	)
	if err != nil {
		log.Printf("[hubbus-dualrun] rc.invite grant=%s dst=%s skipped: %v", grant.ID, dstHubID, err)
		return err
	}
	return nil
}

// dualRunDocGroupEvent persists document-group invite/revoke events into HubBus outbox.
func dualRunDocGroupEvent(ctx context.Context, action, groupID, groupName, ownerUserID, ownerLabel, dstHubID, targetContact, originURL, secret string) {
	httpHubBus.RLock()
	bus, dg := httpHubBus.bus, httpHubBus.docGroup
	httpHubBus.RUnlock()
	if bus == nil || dg == nil {
		return
	}
	resolved := resolveLogicalHubIDForScope(ctx, bus, groupID, dstHubID, targetContact)
	if resolved == "" {
		return
	}
	dstHubID = resolved
	ownerUserID = strings.TrimSpace(ownerUserID)
	if ownerUserID == "" && action == "revoke" {
		if pe := bus.PolicyEngine(); pe != nil {
			if sc, ok := pe.Snapshot().MatchScope(groupID); ok {
				ownerUserID = strings.TrimSpace(sc.OwnerUserID)
			}
		}
	}
	originURL = strings.TrimSpace(originURL)
	if originURL == "" {
		originURL = companionLocalOrigin()
	}
	from := cb.BusAddress{HubID: bus.SelfHubID(), UserID: ownerUserID}
	to := cb.BusAddress{HubID: dstHubID, UserID: targetContact}
	var err error
	switch action {
	case "invite":
		_, err = dg.Invite(ctx, groupID, groupName, from, to, ownerLabel, originURL, secret)
	case "revoke":
		_, err = dg.Revoke(ctx, groupID, from, to, ownerLabel, originURL)
	}
	if err != nil {
		log.Printf("[hubbus-dualrun] doc_group.%s group=%s dst=%s skipped: %v", action, groupID, dstHubID, err)
	}
}
