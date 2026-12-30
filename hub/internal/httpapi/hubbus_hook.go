package httpapi

import (
	"context"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	cb "github.com/RapidAI/CodeClaw/corelib/hubbus"
	"github.com/RapidAI/CodeClaw/hub/internal/agentshare"
	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/hubbus"
	"github.com/RapidAI/CodeClaw/hub/internal/remotecontrol"
)

var legacyFederationOverride atomic.Pointer[bool]

// SetLegacyFederationEnabled overrides whether legacy direct-HTTP cross-Hub
// federation control endpoints remain active. When disabled, control-plane
// federation routes return 410 Gone and outbound events flow solely via HubBus.
func SetLegacyFederationEnabled(enabled bool) {
	v := enabled
	legacyFederationOverride.Store(&v)
}

func ResetLegacyFederationOverride() {
	legacyFederationOverride.Store(nil)
}

func legacyFederationEnabled() bool {
	if p := legacyFederationOverride.Load(); p != nil {
		return *p
	}
	raw := strings.ToLower(strings.TrimSpace(os.Getenv("MACLAW_HUB_LEGACY_FEDERATION")))
	switch raw {
	case "1", "true", "on", "enabled":
		return true
	default:
		return false
	}
}

func requireLegacyFederation(w http.ResponseWriter) bool {
	if legacyFederationEnabled() {
		return true
	}
	writeError(w, http.StatusGone, "LEGACY_FEDERATION_DISABLED", "旧的跨 Hub 直连 HTTP 联邦接口已下线，请通过 HubBus 消息总线通信")
	return false
}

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
	remoteControlSvc *remotecontrol.Service
	remoteControlID  *auth.IdentityService
}{}

func registerHubBusAgentShareService(svc *agentshare.Service) {
	httpHubBus.Lock()
	httpHubBus.agentShareSvc = svc
	httpHubBus.Unlock()
}

func registerHubBusRemoteControlService(svc *remotecontrol.Service, id *auth.IdentityService) {
	httpHubBus.Lock()
	httpHubBus.remoteControlSvc = svc
	httpHubBus.remoteControlID = id
	httpHubBus.Unlock()
}

// HandleHubBusAgentShareEvent dispatches inbound cross-Hub Agent Share events
// from HubBus directly into the local agentshare.Service.
func HandleHubBusAgentShareEvent(ctx context.Context, _ cb.AuthzContext, env cb.BusEnvelope) (cb.BusResponse, error) {
	httpHubBus.RLock()
	svc := httpHubBus.agentShareSvc
	httpHubBus.RUnlock()
	if svc == nil {
		return cb.BusResponse{OK: true}, nil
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
	event := ""
	switch env.Kind {
	case cb.KindAgentShareTokenIssue:
		event = "accept"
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
	for _, m := range p.Models {
		models = append(models, agentshare.ExposedModel{
			ExposedModelID: m.ModelID,
			DisplayName:    m.DisplayName,
		})
	}
	if _, err := svc.ApplyFederatedEvent(ctx, shareID, event, env.From.UserID, p.ProviderName, "", p.TokenRef, models); err != nil {
		return cb.BusResponse{OK: false, ErrorMsg: err.Error()}, err
	}
	return cb.BusResponse{OK: true}, nil
}

// HandleHubBusRemoteControlEvent dispatches inbound cross-Hub remote-control
// invites from HubBus into remotecontrol.Service.
func HandleHubBusRemoteControlEvent(ctx context.Context, _ cb.AuthzContext, env cb.BusEnvelope) (cb.BusResponse, error) {
	httpHubBus.RLock()
	svc := httpHubBus.remoteControlSvc
	idSvc := httpHubBus.remoteControlID
	httpHubBus.RUnlock()
	if svc == nil || idSvc == nil {
		return cb.BusResponse{OK: true}, nil
	}
	p, ok := env.Payload.(cb.RemoteControlEventPayload)
	if !ok || env.Kind != cb.KindRCInvite {
		return cb.BusResponse{OK: true}, nil
	}
	grantID := strings.TrimSpace(p.GrantID)
	if grantID == "" {
		grantID = strings.TrimSpace(env.ScopeID)
	}
	targetUserID := companionContactUserIDAcrossTenants(ctx, idSvc, env.To.UserID)
	if targetUserID == "" || grantID == "" {
		return cb.BusResponse{OK: true}, nil
	}
	now := time.Now().UTC()
	expiresAt := now.Add(7 * 24 * time.Hour)
	if parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(p.ExpiresAt)); err == nil {
		expiresAt = parsed.UTC()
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
		ControllerHub:         env.From.HubID,
		TargetHub:             env.To.HubID,
		CreatedAt:             now,
		ExpiresAt:             expiresAt,
		UpdatedAt:             now,
	}); err != nil {
		return cb.BusResponse{OK: false, ErrorMsg: err.Error()}, err
	}
	return cb.BusResponse{OK: true}, nil
}

// HandleHubBusDocGroupEvent handles inbound cross-Hub document-group events.
func HandleHubBusDocGroupEvent(_ context.Context, _ cb.AuthzContext, env cb.BusEnvelope) (cb.BusResponse, error) {
	p, ok := env.Payload.(cb.DocGroupEventPayload)
	if !ok {
		return cb.BusResponse{OK: true}, nil
	}
	log.Printf("[hubbus-docgroup] kind=%s group=%s from=%s/%s to=%s action=%s", env.Kind, p.GroupID, env.From.HubID, env.From.UserID, env.To.UserID, p.Action)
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
}

func currentAgentShareBridge() (*hubbus.LocalBus, *hubbus.AgentShareBridge) {
	httpHubBus.RLock()
	defer httpHubBus.RUnlock()
	return httpHubBus.bus, httpHubBus.agentShare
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

// dualRunAgentShareEvent persists a durable Agent Share event into HubBus outbox
// alongside the legacy HTTP relay so revocations and model updates survive
// Hub restarts and transient network outages.
func dualRunAgentShareEvent(ctx context.Context, rel *agentshare.Relation, event, dstHubURL, dstUserID string, models []agentshare.ExposedModel) {
	bus, bridge := currentAgentShareBridge()
	if bus == nil || bridge == nil || rel == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	dstHubID := resolveLogicalHubID(ctx, dstHubURL, dstUserID)
	if dstHubID == "" {
		return
	}
	from := cb.BusAddress{HubID: bus.SelfHubID(), UserID: rel.ProviderUserID}
	to := cb.BusAddress{HubID: dstHubID, UserID: dstUserID}
	var err error
	switch strings.ToLower(strings.TrimSpace(event)) {
	case "revoke", "pause":
		_, err = bridge.EmitTokenRevoke(ctx, rel.ID, from, to, event)
	case "models_updated":
		exposed := make([]cb.AgentShareModel, 0, len(models))
		for _, m := range models {
			exposed = append(exposed, cb.AgentShareModel{ModelID: m.ExposedModelID, DisplayName: m.DisplayName})
		}
		_, err = bridge.EmitModelsSync(ctx, rel.ID, from, to, rel.ProviderName, exposed)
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
// (reusing hub_user_links) when a user is not present on the local Hub, and emits
// a durable cross-Hub collab.invite envelope over HubBus.
func trySendCrossHubCollabInvite(ctx context.Context, tenantID, fromUserID, fromContact, contact string) (map[string]any, bool, error) {
	bus, collab := currentCollabBridge()
	if bus == nil || collab == nil {
		return nil, false, nil
	}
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
	collabID := cb.NewID("collab_")
	ack, err := collab.Invite(ctx, collabID,
		cb.BusAddress{HubID: bus.SelfHubID(), TenantID: tenantID, UserID: fromUserID},
		target.Address,
		fromContact,
	)
	if err != nil {
		return nil, true, err
	}
	return map[string]any{
		"id":           collabID,
		"from_user_id": fromUserID,
		"from_contact": fromContact,
		"to_user_id":   target.Address.UserID,
		"to_contact":   contact,
		"to_hub_id":    target.Address.HubID,
		"status":       "pending",
		"cross_hub":    true,
		"delivery":     ack.Status,
	}, true, nil
}

// dualRunRemoteControlInvite persists a federated remote-control invite into
// HubBus outbox using the resolved logical destination hub_id.
func dualRunRemoteControlInvite(ctx context.Context, grant remotecontrol.Grant, dstHubID, targetContact string) {
	httpHubBus.RLock()
	bus, rc := httpHubBus.bus, httpHubBus.rc
	httpHubBus.RUnlock()
	if bus == nil || rc == nil {
		return
	}
	dstHubID = strings.TrimSpace(dstHubID)
	if dstHubID == "" {
		return
	}
	_, err := rc.Invite(ctx, grant.ID,
		cb.BusAddress{HubID: bus.SelfHubID(), TenantID: grant.TenantID, UserID: grant.ControllerUserID, MachineID: grant.ControllerMachineID},
		cb.BusAddress{HubID: dstHubID, UserID: targetContact},
		grant.Permission,
		grant.ControllerMachineName,
		grant.ExpiresAt.UTC().Format(time.RFC3339),
	)
	if err != nil {
		log.Printf("[hubbus-dualrun] rc.invite grant=%s dst=%s skipped: %v", grant.ID, dstHubID, err)
	}
}

// dualRunDocGroupEvent persists document-group invite/revoke events into HubBus outbox.
func dualRunDocGroupEvent(ctx context.Context, action, groupID, groupName, ownerUserID, ownerLabel, dstHubID, targetContact string) {
	httpHubBus.RLock()
	bus, dg := httpHubBus.bus, httpHubBus.docGroup
	httpHubBus.RUnlock()
	if bus == nil || dg == nil {
		return
	}
	resolved := resolveLogicalHubID(ctx, dstHubID, targetContact)
	if resolved == "" {
		return
	}
	dstHubID = resolved
	from := cb.BusAddress{HubID: bus.SelfHubID(), UserID: ownerUserID}
	to := cb.BusAddress{HubID: dstHubID, UserID: targetContact}
	var err error
	switch action {
	case "invite":
		_, err = dg.Invite(ctx, groupID, groupName, from, to, ownerLabel)
	case "revoke":
		_, err = dg.Revoke(ctx, groupID, from, to, ownerLabel)
	}
	if err != nil {
		log.Printf("[hubbus-dualrun] doc_group.%s group=%s dst=%s skipped: %v", action, groupID, dstHubID, err)
	}
}
