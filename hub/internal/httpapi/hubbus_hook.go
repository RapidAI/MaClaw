package httpapi

import (
	"context"
	"log"
	"strings"
	"sync"
	"time"

	cb "github.com/RapidAI/CodeClaw/corelib/hubbus"
	"github.com/RapidAI/CodeClaw/hub/internal/agentshare"
	"github.com/RapidAI/CodeClaw/hub/internal/hubbus"
	"github.com/RapidAI/CodeClaw/hub/internal/remotecontrol"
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
}{}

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
	dstHubID := strings.TrimSpace(dstHubURL)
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
	dstHubID = strings.TrimSpace(dstHubID)
	if dstHubID == "" {
		return
	}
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
