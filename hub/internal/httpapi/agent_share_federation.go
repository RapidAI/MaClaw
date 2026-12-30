package httpapi

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/remote"
	"github.com/RapidAI/CodeClaw/hub/internal/agentshare"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

var agentShareFederationClient = func() *http.Client {
	client := remote.NewHubHTTPClient()
	client.Timeout = 15 * time.Second
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return client
}()

type agentShareFedRequest struct {
	ShareID          string                    `json:"share_id"`
	OriginHub        string                    `json:"origin_hub"`
	Secret           string                    `json:"secret"`
	ConsumerUserID   string                    `json:"consumer_user_id,omitempty"`
	ConsumerContact  string                    `json:"consumer_contact,omitempty"`
	ConsumerName     string                    `json:"consumer_name,omitempty"`
	ProviderContact  string                    `json:"provider_contact,omitempty"`
	ProviderUserID   string                    `json:"provider_user_id,omitempty"`
	ProviderName     string                    `json:"provider_name,omitempty"`
	ProviderTenantID string                    `json:"provider_tenant_id,omitempty"`
	Note             string                    `json:"note,omitempty"`
	Event            string                    `json:"event,omitempty"`
	Token            string                    `json:"token,omitempty"`
	Models           []agentshare.ExposedModel `json:"models,omitempty"`
}

func agentShareSameOrigin(a, b string) bool {
	return strings.EqualFold(strings.TrimRight(strings.TrimSpace(a), "/"), strings.TrimRight(strings.TrimSpace(b), "/"))
}

func agentShareFederationPost(ctx context.Context, endpoint string, payload any) ([]byte, error) {
	if err := companionFederationEndpoint(endpoint); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := agentShareFederationClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var failure struct {
			Message string `json:"message"`
			Error   string `json:"error"`
		}
		_ = json.Unmarshal(body, &failure)
		msg := strings.TrimSpace(failure.Message)
		if msg == "" {
			msg = strings.TrimSpace(failure.Error)
		}
		if msg == "" {
			msg = "对方 Hub 暂时无法处理 Agent Share 请求"
		}
		return nil, errors.New(msg)
	}
	return body, nil
}

func (h *agentShareHTTPHandler) relayEventToConsumerHub(ctx context.Context, rel *agentshare.Relation, event, plainToken string, models []agentshare.ExposedModel) {
	if rel == nil || rel.ConsumerHubURL == "" || rel.FederationSecret == "" {
		return
	}
	origin := companionLocalOrigin()
	if origin != "" && agentShareSameOrigin(rel.ConsumerHubURL, origin) {
		return
	}
	// Persist high-priority revokes/updates onto HubBus outbox so they survive
	// Hub restarts and outages longer than the legacy 4s HTTP retry.
	dualRunAgentShareEvent(ctx, rel, event, rel.ConsumerHubURL, rel.ConsumerUserID, models)
	if !legacyFederationEnabled() {
		return
	}
	endpoint := strings.TrimRight(rel.ConsumerHubURL, "/") + "/api/v1/agent-share/federation/events"
	payload := agentShareFedRequest{
		ShareID:         rel.ID,
		OriginHub:       origin,
		Secret:          rel.FederationSecret,
		Event:           event,
		ProviderUserID:  rel.ProviderUserID,
		ProviderName:    rel.ProviderName,
		ProviderContact: rel.ProviderContact,
		Token:           plainToken,
		Models:          models,
	}
	go func() {
		backoffs := []time.Duration{0, time.Second, 3 * time.Second}
		for attempt, wait := range backoffs {
			if wait > 0 {
				time.Sleep(wait)
			}
			bgCtx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			_, err := agentShareFederationPost(bgCtx, endpoint, payload)
			cancel()
			if err == nil {
				return
			}
			if attempt == len(backoffs)-1 {
				log.Printf("[agent-share-fed] relay event=%s share=%s to=%s failed after %d attempts: %v", event, rel.ID, endpoint, len(backoffs), err)
			}
		}
	}()
}

func (h *agentShareHTTPHandler) relayEventToProviderHub(ctx context.Context, rel *agentshare.Relation, event string) {
	if rel == nil || rel.ProviderHubURL == "" || rel.FederationSecret == "" {
		return
	}
	origin := companionLocalOrigin()
	if origin != "" && agentShareSameOrigin(rel.ProviderHubURL, origin) {
		return
	}
	dualRunAgentShareEvent(ctx, rel, event, rel.ProviderHubURL, rel.ProviderUserID, nil)
	if !legacyFederationEnabled() {
		return
	}
	endpoint := strings.TrimRight(rel.ProviderHubURL, "/") + "/api/v1/agent-share/federation/events"
	payload := agentShareFedRequest{
		ShareID:   rel.ID,
		OriginHub: origin,
		Secret:    rel.FederationSecret,
		Event:     event,
	}
	go func() {
		backoffs := []time.Duration{0, time.Second, 3 * time.Second}
		for attempt, wait := range backoffs {
			if wait > 0 {
				time.Sleep(wait)
			}
			bgCtx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			_, err := agentShareFederationPost(bgCtx, endpoint, payload)
			cancel()
			if err == nil {
				return
			}
			if attempt == len(backoffs)-1 {
				log.Printf("[agent-share-fed] relay event=%s share=%s to=%s failed after %d attempts: %v", event, rel.ID, endpoint, len(backoffs), err)
			}
		}
	}()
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
	secret, err := newCompanionReaderGrant()
	if err != nil {
		return nil, err
	}
	rel, err := h.svc.CreateFederatedRequestOut(ctx, tenantID, consumerUserID, contact, note, origin, home.BaseURL, home.Tenant, secret)
	if err != nil {
		return nil, err
	}
	if !legacyFederationEnabled() {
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
	endpoint := strings.TrimRight(home.BaseURL, "/") + "/api/v1/agent-share/federation/requests"
	raw, err := agentShareFederationPost(ctx, endpoint, agentShareFedRequest{
		ShareID:          rel.ID,
		OriginHub:        origin,
		Secret:           secret,
		ConsumerUserID:   rel.ConsumerUserID,
		ConsumerContact:  rel.ConsumerContact,
		ConsumerName:     rel.ConsumerName,
		ProviderContact:  contact,
		ProviderTenantID: home.Tenant,
		Note:             rel.Note,
	})
	if err != nil {
		_, _ = h.svc.DeleteConsumed(context.Background(), tenantID, consumerUserID, rel.ID)
		return nil, err
	}
	var resp struct {
		OK              bool   `json:"ok"`
		ProviderUserID  string `json:"provider_user_id"`
		ProviderName    string `json:"provider_name"`
		ProviderContact string `json:"provider_contact"`
	}
	if json.Unmarshal(raw, &resp) == nil && resp.ProviderUserID != "" {
		rel.ProviderUserID = resp.ProviderUserID
		if resp.ProviderName != "" {
			rel.ProviderName = resp.ProviderName
		}
		if resp.ProviderContact != "" {
			rel.ProviderContact = resp.ProviderContact
		}
		_ = h.svc.UpdateRelationPeerInfo(ctx, rel.ID, rel.ProviderUserID, rel.ProviderName, rel.ProviderContact)
	}
	return rel, nil
}

func (h *agentShareHTTPHandler) handleFederationRequest(w http.ResponseWriter, r *http.Request) {
	if !requireLegacyFederation(w) {
		return
	}
	defer r.Body.Close()
	var in agentShareFedRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "无效的跨 Hub Agent Share 请求")
		return
	}
	origin := companionHubBaseURL(in.OriginHub)
	in.Secret = strings.TrimSpace(in.Secret)
	if origin == "" || len(in.Secret) < 32 || !companionOriginIsTrusted(r.Context(), origin) {
		writeError(w, http.StatusForbidden, "FORBIDDEN", "无法确认 Agent Share 来源 Hub")
		return
	}
	if h.idSvc == nil {
		writeError(w, http.StatusServiceUnavailable, "UNAVAILABLE", "identity service unavailable")
		return
	}
	providerUserID := ""
	tenantID := store.NormalizeTenantID(in.ProviderTenantID)
	providerUserID = companionContactUserID(r.Context(), h.idSvc, tenantID, in.ProviderContact)
	if providerUserID == "" {
		providerUserID = companionContactUserIDAcrossTenants(r.Context(), h.idSvc, in.ProviderContact)
	}
	if providerUserID == "" {
		writeError(w, http.StatusNotFound, "USER_NOT_FOUND", "未找到对应邮箱或手机号的用户")
		return
	}
	providerInfo, _ := (agentShareUsers{identity: h.idSvc}).LookupByID(r.Context(), tenantID, providerUserID)
	providerContact := in.ProviderContact
	providerName := in.ProviderContact
	if providerInfo != nil {
		if providerInfo.Contact != "" {
			providerContact = providerInfo.Contact
		}
		if providerInfo.Name != "" {
			providerName = providerInfo.Name
		}
	}
	rel, err := h.svc.ReceiveFederatedRequest(r.Context(), agentshare.Relation{
		ID:               in.ShareID,
		TenantID:         tenantID,
		ConsumerUserID:   in.ConsumerUserID,
		ConsumerContact:  in.ConsumerContact,
		ConsumerName:     in.ConsumerName,
		ProviderUserID:   providerUserID,
		ProviderContact:  providerContact,
		ProviderName:     providerName,
		Note:             in.Note,
		ConsumerHubURL:   origin,
		ProviderHubURL:   companionLocalOrigin(),
		FederationSecret: in.Secret,
	})
	if err != nil {
		writeAgentShareError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"share_id":         rel.ID,
		"provider_user_id": rel.ProviderUserID,
		"provider_name":    rel.ProviderName,
		"provider_contact": rel.ProviderContact,
	})
}

func (h *agentShareHTTPHandler) handleFederationEvent(w http.ResponseWriter, r *http.Request) {
	if !requireLegacyFederation(w) {
		return
	}
	defer r.Body.Close()
	var in agentShareFedRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 512<<10)).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "无效的跨 Hub Agent Share 事件")
		return
	}
	origin := companionHubBaseURL(in.OriginHub)
	in.Secret = strings.TrimSpace(in.Secret)
	if origin == "" || len(in.Secret) < 32 || !companionOriginIsTrusted(r.Context(), origin) {
		writeError(w, http.StatusForbidden, "FORBIDDEN", "无法确认 Agent Share 来源 Hub")
		return
	}
	existing, err := h.svc.GetRelation(r.Context(), strings.TrimSpace(in.ShareID))
	if err != nil || existing == nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "Agent Share 记录不存在")
		return
	}
	if existing.FederationSecret == "" || subtle.ConstantTimeCompare([]byte(existing.FederationSecret), []byte(in.Secret)) != 1 {
		writeError(w, http.StatusForbidden, "FORBIDDEN", "Agent Share 联邦密钥不匹配")
		return
	}
	expectedOrigin := existing.ProviderHubURL
	if in.Event == "revoke_by_consumer" {
		expectedOrigin = existing.ConsumerHubURL
	}
	if expectedOrigin != "" && !agentShareSameOrigin(origin, expectedOrigin) {
		writeError(w, http.StatusForbidden, "FORBIDDEN", "Agent Share 来源 Hub 与关系不匹配")
		return
	}
	rel, err := h.svc.ApplyFederatedEvent(
		r.Context(),
		existing.ID,
		in.Event,
		in.ProviderUserID,
		in.ProviderName,
		in.ProviderContact,
		in.Token,
		in.Models,
	)
	if err != nil {
		writeAgentShareError(w, err)
		return
	}
	if in.Event == "pause" || in.Event == "revoke" || in.Event == "revoke_by_provider" || in.Event == "revoke_by_consumer" {
		h.cancelShareStreams(existing.ID)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": rel.Status})
}
