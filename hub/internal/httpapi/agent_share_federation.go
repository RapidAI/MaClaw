package httpapi

import (
	"context"
	"errors"
	"strings"

	"github.com/RapidAI/CodeClaw/hub/internal/agentshare"
)

func agentShareSameOrigin(a, b string) bool {
	return strings.EqualFold(strings.TrimRight(strings.TrimSpace(a), "/"), strings.TrimRight(strings.TrimSpace(b), "/"))
}

func (h *agentShareHTTPHandler) relayEventToConsumerHub(ctx context.Context, rel *agentshare.Relation, event, plainToken string, models []agentshare.ExposedModel) {
	if rel == nil || rel.ConsumerHubURL == "" {
		return
	}
	origin := companionLocalOrigin()
	if origin != "" && agentShareSameOrigin(rel.ConsumerHubURL, origin) {
		return
	}
	dualRunAgentShareEvent(ctx, rel, event, rel.ConsumerHubURL, rel.ConsumerUserID, rel.ConsumerContact, plainToken, models)
}

func (h *agentShareHTTPHandler) relayEventToProviderHub(ctx context.Context, rel *agentshare.Relation, event string) {
	if rel == nil || rel.ProviderHubURL == "" {
		return
	}
	origin := companionLocalOrigin()
	if origin != "" && agentShareSameOrigin(rel.ProviderHubURL, origin) {
		return
	}
	dstUser := rel.ProviderContact
	if strings.TrimSpace(dstUser) == "" {
		dstUser = rel.ProviderUserID
	}
	dualRunAgentShareEvent(ctx, rel, event, rel.ProviderHubURL, dstUser, rel.ProviderContact, "", nil)
}

func (h *agentShareHTTPHandler) createFederatedRequest(ctx context.Context, tenantID, consumerUserID, contact, note string) (*agentshare.Relation, error) {
	home, ok := companionDiscoverHomeHub(ctx, contact)
	if !ok || strings.TrimSpace(home.BaseURL) == "" {
		return nil, agentshare.ErrUserNotFound
	}
	origin := companionLocalOrigin()
	if origin == "" {
		return nil, errors.New("本 Hub 尚未配置公网地址，无法跨 Hub 发起 Agent Share")
	}
	if agentShareSameOrigin(home.BaseURL, origin) {
		return nil, agentshare.ErrUserNotFound
	}
	rel, err := h.svc.CreateFederatedRequestOut(ctx, tenantID, consumerUserID, contact, note, origin, home.BaseURL, home.Tenant, "")
	if err != nil {
		return nil, err
	}
	dstHub := strings.TrimSpace(home.HubID)
	if dstHub == "" {
		dstHub = home.BaseURL
	}
	if berr := emitAgentShareRequestViaHubBus(ctx, rel, dstHub, contact); berr != nil {
		_, _ = h.svc.DeleteConsumed(context.Background(), tenantID, consumerUserID, rel.ID)
		return nil, berr
	}
	return rel, nil
}
