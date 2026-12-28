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

var agentShareProxyClient = func() *http.Client {
	client := remote.NewHubHTTPClient()
	client.Timeout = 10 * time.Minute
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
	req.Header.Set("Accept-Encoding", "identity")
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

// proxyOpenAIToProviderHub forwards OpenAI /v1/* calls from the consumer's Hub to the
// provider's Hub, streaming SSE chunks back without buffering or holding provider keys.
func (h *agentShareHTTPHandler) proxyOpenAIToProviderHub(w http.ResponseWriter, r *http.Request, rel *agentshare.Relation, path string) bool {
	if rel == nil || strings.TrimSpace(rel.ProviderHubURL) == "" {
		return false
	}
	origin := companionLocalOrigin()
	if origin != "" && agentShareSameOrigin(rel.ProviderHubURL, origin) {
		return false
	}
	targetURL := strings.TrimRight(rel.ProviderHubURL, "/") + path
	if err := companionFederationEndpoint(targetURL); err != nil {
		writeOpenAIError(w, http.StatusBadGateway, "api_error", "agent_share_invalid_peer_hub", "对方 Hub 地址无效")
		return true
	}
	proxyCtx, proxyCancel := context.WithCancel(r.Context())
	defer proxyCancel()
	unregister := h.registerStream(rel.ID, proxyCancel)
	defer unregister()

	var bodyReader io.Reader
	if r.Body != nil {
		bodyReader = io.LimitReader(r.Body, 16<<20)
	}
	req, err := http.NewRequestWithContext(proxyCtx, r.Method, targetURL, bodyReader)
	if err != nil {
		writeOpenAIError(w, http.StatusBadGateway, "api_error", "agent_share_proxy_error", "构建跨 Hub 转发请求失败")
		return true
	}
	if authz := r.Header.Get("Authorization"); authz != "" {
		req.Header.Set("Authorization", authz)
	}
	if ct := r.Header.Get("Content-Type"); ct != "" {
		req.Header.Set("Content-Type", ct)
	}
	// Disable intermediary gzip buffering so SSE chunks stream through without added latency.
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := agentShareProxyClient.Do(req)
	if err != nil {
		writeOpenAIError(w, http.StatusBadGateway, "api_error", "agent_share_peer_hub_unreachable", "无法连接对方 Hub 转发 Agent Share 请求")
		return true
	}
	defer resp.Body.Close()

	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	if rm := resp.Header.Get("X-AgentShare-Resolved-Model"); rm != "" {
		w.Header().Set("X-AgentShare-Resolved-Model", rm)
	}
	isSSE := strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream")
	if isSSE {
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
	}
	w.WriteHeader(resp.StatusCode)

	bufPtr := agentShareCopyBufPool.Get().(*[]byte)
	defer agentShareCopyBufPool.Put(bufPtr)
	buf := *bufPtr

	if !isSSE {
		_, _ = io.CopyBuffer(w, resp.Body, buf)
		return true
	}
	flusher, canFlush := w.(http.Flusher)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return true
			}
			if canFlush {
				flusher.Flush()
			}
		}
		if rerr != nil {
			return true
		}
	}
}
