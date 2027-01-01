package guiapp

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agentshare"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/RapidAI/CodeClaw/corelib/localrelay"
	"github.com/RapidAI/CodeClaw/guiapp/wruntime"
)

// AgentShareExposedModelDTO mirrors Hub's agent_share_exposed_models row.
type AgentShareExposedModelDTO struct {
	ShareID         string `json:"share_id,omitempty"`
	ExposedModelID  string `json:"exposed_model_id"`
	DisplayName     string `json:"display_name,omitempty"`
	IsDefault       bool   `json:"is_default"`
	SortOrder       int    `json:"sort_order"`
	SupportsVision  bool   `json:"supports_vision"`
	ContextLength   int    `json:"context_length"`
	MaxOutputTokens int    `json:"max_output_tokens"`
	Enabled         bool   `json:"enabled"`
}

// AgentShareRelationDTO mirrors Hub's agent_share_relations row.
type AgentShareRelationDTO struct {
	ID                string                      `json:"id"`
	ConsumerUserID    string                      `json:"consumer_user_id"`
	ConsumerContact   string                      `json:"consumer_contact"`
	ConsumerName      string                      `json:"consumer_name"`
	ConsumerMachineID string                      `json:"consumer_machine_id,omitempty"`
	ProviderUserID    string                      `json:"provider_user_id"`
	ProviderContact   string                      `json:"provider_contact"`
	ProviderName      string                      `json:"provider_name"`
	ProviderMachineID string                      `json:"provider_machine_id"`
	ProviderHubURL    string                      `json:"provider_hub_url,omitempty"`
	Note              string                      `json:"note"`
	Status            string                      `json:"status"`
	Token             string                      `json:"token,omitempty"`
	CreatedAt         int64                       `json:"created_at"`
	UpdatedAt         int64                       `json:"updated_at"`
	RespondedAt       int64                       `json:"responded_at"`
	PausedAt          int64                       `json:"paused_at"`
	RevokedAt         int64                       `json:"revoked_at"`
	RevokedBy         string                      `json:"revoked_by,omitempty"`
	Models            []AgentShareExposedModelDTO `json:"models,omitempty"`
}

// AgentShareProviderItemDTO combines Hub relation state with local model rules & usage snapshots
// for rendering the provider's Settings → Agent Share tab.
type AgentShareProviderItemDTO struct {
	Relation AgentShareRelationDTO      `json:"relation"`
	Rules    []agentshare.ModelRule     `json:"rules"`
	Usage    []agentshare.UsageSnapshot `json:"usage"`
}

var agentShareRuntime struct {
	mu      sync.Mutex
	store   *agentshare.LocalStore
	gateway *agentshare.Gateway
	dbPath  string
}

type agentShareSyncCall struct {
	done chan struct{}
	err  error
}

var agentShareSyncState struct {
	mu      sync.Mutex
	curCall *agentShareSyncCall

	lastConsumerWSUnixNano atomic.Int64
	hasActiveGrantsCached  atomic.Int32 // -1 unknown, 0 false, 1 true
}

func init() {
	agentShareSyncState.hasActiveGrantsCached.Store(-1)
}

func invalidateActiveAgentShareGrantsCache() {
	agentShareSyncState.hasActiveGrantsCached.Store(-1)
}

// hasActiveAgentShareGrants reports whether this machine has at least one active
// Agent Share provider grant so localrelay stays connected even when bot local access
// and MCP host are disabled. Avoids creating agent_share.db on machines that never used Agent Share.
func (a *App) hasActiveAgentShareGrants() bool {
	if cached := agentShareSyncState.hasActiveGrantsCached.Load(); cached >= 0 {
		return cached == 1
	}
	cfgPath, err := a.getConfigPath()
	if err != nil {
		return false
	}
	dbPath := filepath.Join(filepath.Dir(cfgPath), "agent_share.db")
	agentShareRuntime.mu.Lock()
	st := agentShareRuntime.store
	sameDB := st != nil && agentShareRuntime.dbPath == dbPath
	agentShareRuntime.mu.Unlock()
	if !sameDB {
		if _, statErr := os.Stat(dbPath); statErr != nil {
			agentShareSyncState.hasActiveGrantsCached.Store(0)
			return false
		}
		var openErr error
		st, _, openErr = a.ensureAgentShareRuntime()
		if openErr != nil || st == nil {
			return false
		}
	}
	active := st.HasActiveGrants(context.Background())
	if active {
		agentShareSyncState.hasActiveGrantsCached.Store(1)
	} else {
		agentShareSyncState.hasActiveGrantsCached.Store(0)
	}
	return active
}

func (a *App) ensureAgentShareRuntime() (*agentshare.LocalStore, *agentshare.Gateway, error) {
	cfgPath, err := a.getConfigPath()
	if err != nil {
		return nil, nil, err
	}
	dbPath := filepath.Join(filepath.Dir(cfgPath), "agent_share.db")

	agentShareRuntime.mu.Lock()
	defer agentShareRuntime.mu.Unlock()
	if agentShareRuntime.store != nil && agentShareRuntime.dbPath == dbPath {
		return agentShareRuntime.store, agentShareRuntime.gateway, nil
	}
	if agentShareRuntime.store != nil {
		_ = agentShareRuntime.store.Close()
		agentShareRuntime.store = nil
		agentShareRuntime.gateway = nil
	}
	st, err := agentshare.OpenLocalStore(dbPath)
	if err != nil {
		return nil, nil, err
	}
	gw := agentshare.NewGateway(st, a.resolveLocalProviderForAgentShare)
	agentShareRuntime.store = st
	agentShareRuntime.gateway = gw
	agentShareRuntime.dbPath = dbPath
	return st, gw, nil
}

// resolveLocalProviderForAgentShare resolves a local MaclawLLMProvider ID to a runnable config.
// AgentShare providers are explicitly excluded to prevent circular re-sharing.
func (a *App) resolveLocalProviderForAgentShare(localProviderID string) (corelib.MaclawLLMConfig, bool) {
	localProviderID = strings.TrimSpace(localProviderID)
	if localProviderID == "" {
		return corelib.MaclawLLMConfig{}, false
	}
	cfg, err := a.LoadConfig()
	if err != nil {
		return corelib.MaclawLLMConfig{}, false
	}
	for _, p := range cfg.MaclawLLMProviders {
		if p.IsAgentShare {
			continue
		}
		if strings.TrimSpace(p.ID) != localProviderID && strings.TrimSpace(p.Name) != localProviderID {
			continue
		}
		if strings.TrimSpace(p.URL) == "" && !p.IsHubService {
			continue
		}
		key := strings.TrimSpace(p.Key)
		if p.IsCodexSubscriptionOAuthProvider() && strings.TrimSpace(p.OAuthAccessToken) != "" {
			key = strings.TrimSpace(p.OAuthAccessToken)
		}
		model := strings.TrimSpace(p.Model)
		return corelib.MaclawLLMConfig{
			URL:             strings.TrimSpace(p.URL),
			Key:             key,
			Model:           model,
			Protocol:        strings.TrimSpace(p.Protocol),
			ContextLength:   p.ContextLength,
			TimeoutSec:      p.TimeoutSec,
			MaxOutputTokens: p.MaxOutputTokens,
			SupportsVision:  corelib.ProviderSupportsVisionForModel(p, model),
			AgentType:       p.AgentType,
			WireAPI:         p.WireAPI,
		}, true
	}
	return corelib.MaclawLLMConfig{}, false
}

// handleLocalRelayAgentShare is invoked by localrelay.Agent when Hub opens an OpAgentShareChat stream.
func (a *App) handleLocalRelayAgentShare(ctx context.Context, req localrelay.Request, stream net.Conn) error {
	_, gw, err := a.ensureAgentShareRuntime()
	if err != nil {
		return err
	}
	ctx = llm.WithRequestTrace(ctx, llm.RequestTrace{
		Caller:  "localrelay.agent_share_chat",
		OwnerID: strings.TrimSpace(req.ShareID),
	})
	return gw.HandleRelayStreamWithEncoding(ctx, req.ShareID, req.Size, req.Encoding, stream)
}

func (a *App) agentShareHubRequest(ctx context.Context, method, path string, body any, out any) error {
	cfg, err := a.LoadConfig()
	if err != nil {
		return err
	}
	hubURL := strings.TrimRight(strings.TrimSpace(cfg.RemoteHubURL), "/")
	if hubURL == "" {
		return errors.New("未配置 Hub 地址，无法使用 Agent Share")
	}
	var reqBody io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reqBody = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, hubURL+path, reqBody)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if tok := strings.TrimSpace(cfg.RemoteMachineToken); tok != "" && strings.TrimSpace(cfg.RemoteMachineID) != "" {
		req.Header.Set("X-Machine-ID", strings.TrimSpace(cfg.RemoteMachineID))
		req.Header.Set("X-Machine-Token", tok)
	}
	if vtok := strings.TrimSpace(cfg.RemoteViewerToken); vtok != "" {
		req.Header.Set("Authorization", "Bearer "+vtok)
	}
	resp, err := hubHTTPClientWithTimeout(15 * time.Second).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var errEnv struct {
			Message string `json:"message"`
			Error   string `json:"error"`
		}
		_ = json.Unmarshal(respBytes, &errEnv)
		msg := strings.TrimSpace(errEnv.Message)
		if msg == "" {
			msg = strings.TrimSpace(errEnv.Error)
		}
		if msg == "" {
			msg = fmt.Sprintf("Hub 返回 HTTP %d", resp.StatusCode)
		}
		return errors.New(msg)
	}
	if out != nil && len(respBytes) > 0 {
		return json.Unmarshal(respBytes, out)
	}
	return nil
}

// RequestAgentShare initiates a peer Agent Share request by email or phone number.
func (a *App) RequestAgentShare(contact, note string) (AgentShareRelationDTO, error) {
	contact = strings.TrimSpace(contact)
	if contact == "" {
		return AgentShareRelationDTO{}, errors.New("请输入对方的邮箱或手机号")
	}
	var resp struct {
		OK       bool                  `json:"ok"`
		Relation AgentShareRelationDTO `json:"relation"`
	}
	if err := a.agentShareHubRequest(context.Background(), http.MethodPost, "/api/v1/agent-share/requests", map[string]string{
		"contact": contact,
		"note":    strings.TrimSpace(note),
	}, &resp); err != nil {
		return AgentShareRelationDTO{}, err
	}
	_ = a.upsertConsumerAgentShareProvider(resp.Relation)
	a.emitEvent("llm-profiles-changed", map[string]any{"source": "agentshare", "share_id": resp.Relation.ID})
	a.emitEvent("agentshare:updated", resp.Relation)
	return resp.Relation, nil
}

// CreateSelfAgentShare creates (or reuses) an already-approved same-instance Agent Share
// without waiting for approval, so Cloud Agent and MBot can immediately reach intranet APIs
// through this machine's Hub/localrelay tunnel.
func (a *App) CreateSelfAgentShare(note string) (AgentShareRelationDTO, error) {
	var resp struct {
		OK       bool                  `json:"ok"`
		Relation AgentShareRelationDTO `json:"relation"`
	}
	if err := a.agentShareHubRequest(context.Background(), http.MethodPost, "/api/v1/agent-share/self", map[string]string{
		"note": strings.TrimSpace(note),
	}, &resp); err != nil {
		return AgentShareRelationDTO{}, err
	}
	if strings.TrimSpace(resp.Relation.ID) == "" {
		return AgentShareRelationDTO{}, errors.New("Hub 返回了空的本机 Agent Share 记录")
	}
	if st, _, err := a.ensureAgentShareRuntime(); err == nil {
		status := resp.Relation.Status
		if status == "" {
			status = agentshare.GrantStatusActive
		}
		_ = st.UpsertGrant(context.Background(), agentshare.LocalGrant{
			ShareID:        resp.Relation.ID,
			ConsumerUserID: resp.Relation.ConsumerUserID,
			ConsumerLabel:  "本机 (Self)",
			Status:         status,
		})
		invalidateActiveAgentShareGrantsCache()
	}
	a.startLocalRelay()
	nudgeLocalRelay()
	_ = a.upsertConsumerAgentShareProvider(resp.Relation)
	a.emitEvent("llm-profiles-changed", map[string]any{"source": "agentshare", "share_id": resp.Relation.ID})
	a.emitEvent("agentshare:updated", resp.Relation)
	return resp.Relation, nil
}

// CancelOrRemoveAgentShareConsumer cancels a pending request or unbinds an active/paused AgentShare provider.
func (a *App) CancelOrRemoveAgentShareConsumer(shareID string) error {
	shareID = strings.TrimSpace(shareID)
	if shareID == "" {
		return errors.New("share_id is required")
	}
	err := a.agentShareHubRequest(context.Background(), http.MethodDelete, "/api/v1/agent-share/consumed/"+url.PathEscape(shareID), nil, nil)
	// Always remove locally even if Hub already revoked it.
	_ = a.removeConsumerAgentShareProvider(shareID)
	a.emitEvent("llm-profiles-changed", map[string]any{"source": "agentshare", "share_id": shareID})
	a.emitEvent("agentshare:updated", map[string]any{"share_id": shareID, "status": "revoked"})
	return err
}

// SyncAgentShareConsumers reconciles local AgentShare MaclawLLMProviders against Hub's authoritative list.
// Concurrent calls share a single in-flight Hub HTTP request (singleflight) to avoid sync storms.
func (a *App) SyncAgentShareConsumers() error {
	agentShareSyncState.mu.Lock()
	if call := agentShareSyncState.curCall; call != nil {
		agentShareSyncState.mu.Unlock()
		<-call.done
		return call.err
	}
	call := &agentShareSyncCall{done: make(chan struct{})}
	agentShareSyncState.curCall = call
	agentShareSyncState.mu.Unlock()

	call.err = a.syncAgentShareConsumersOnce()

	agentShareSyncState.mu.Lock()
	agentShareSyncState.curCall = nil
	close(call.done)
	agentShareSyncState.mu.Unlock()
	return call.err
}

// syncAgentShareConsumersAfterNotification reconciles after a bell notification only when
// a real-time WS agent_share.status_changed event has not already synced state within the last 2s.
func (a *App) syncAgentShareConsumersAfterNotification() error {
	if last := agentShareSyncState.lastConsumerWSUnixNano.Load(); last > 0 {
		if time.Since(time.Unix(0, last)) < 2*time.Second {
			return nil
		}
	}
	return a.SyncAgentShareConsumers()
}

func (a *App) syncAgentShareConsumersOnce() error {
	var resp struct {
		OK    bool                    `json:"ok"`
		Items []AgentShareRelationDTO `json:"items"`
	}
	if err := a.agentShareHubRequest(context.Background(), http.MethodGet, "/api/v1/agent-share/consumed", nil, &resp); err != nil {
		log.Printf("[agent-share] SyncAgentShareConsumers hub request failed: %v", err)
		return err
	}
	cfg, err := a.LoadConfig()
	if err != nil {
		return err
	}
	hubURL := strings.TrimRight(strings.TrimSpace(cfg.RemoteHubURL), "/")
	localMachineID := strings.TrimSpace(cfg.RemoteMachineID)
	remoteByID := make(map[string]AgentShareRelationDTO, len(resp.Items))
	for _, item := range resp.Items {
		// Multi-instance isolation for same-account sharing:
		// skip shares owned by this instance ONLY when requested by a different machine.
		// Self-share (consumer_machine_id == provider_machine_id == localMachineID) is allowed
		// so Cloud Agent / MBot can reach intranet APIs via this machine's public Hub tunnel.
		if shouldSkipAsConsumer(localMachineID, item) {
			continue
		}
		remoteByID[item.ID] = item
	}

	changed := false
	savedKept := 0
	savedRemoved := 0
	err = a.PatchConfig(func(c *corelib.AppConfig) {
		changed = false
		savedKept = 0
		savedRemoved = 0
		kept := make([]corelib.MaclawLLMProvider, 0, len(c.MaclawLLMProviders)+len(resp.Items))
		seen := make(map[string]bool)
		removedIDs := make(map[string]bool)
		removedNames := make(map[string]bool)

		for _, p := range c.MaclawLLMProviders {
			if !p.IsAgentShare {
				kept = append(kept, p)
				continue
			}
			rel, exists := remoteByID[p.AgentShareID]
			if !exists || rel.Status == "revoked" || rel.Status == "rejected" {
				changed = true
				removedIDs[p.ID] = true
				removedNames[p.Name] = true
				continue
			}
			seen[rel.ID] = true
			updated := mergeAgentShareProvider(p, rel, hubURL, true)
			if !reflect.DeepEqual(updated, p) {
				changed = true
			}
			kept = append(kept, updated)
		}
		for _, rel := range resp.Items {
			if _, allowed := remoteByID[rel.ID]; !allowed {
				continue
			}
			if seen[rel.ID] || rel.Status == "revoked" || rel.Status == "rejected" {
				continue
			}
			kept = append(kept, buildAgentShareProvider(rel, hubURL))
			changed = true
		}

		if !changed {
			return
		}
		c.MaclawLLMProviders = kept
		cleanupDeletedProviderRefs(c, removedIDs, removedNames)
		savedKept = len(kept)
		savedRemoved = len(removedIDs)
	})
	if err != nil {
		return err
	}
	if !changed {
		return nil
	}
	log.Printf("[agent-share] SyncAgentShareConsumers: saved kept=%d removed=%d", savedKept, savedRemoved)
	a.emitEvent("llm-profiles-changed", map[string]any{"source": "agentshare"})
	a.emitEvent("agentshare:updated", map[string]any{"synced": true})
	return nil
}

// ListAgentShareProviderItems returns all incoming requests and accepted shares for the provider tab,
// merged with local SQLite model rules and 5h/day/month usage snapshots.
func (a *App) ListAgentShareProviderItems(statusFilter string) ([]AgentShareProviderItemDTO, error) {
	q := ""
	if strings.TrimSpace(statusFilter) != "" {
		q = "?status=" + url.QueryEscape(strings.TrimSpace(statusFilter))
	}
	var resp struct {
		OK    bool                    `json:"ok"`
		Items []AgentShareRelationDTO `json:"items"`
	}
	if err := a.agentShareHubRequest(context.Background(), http.MethodGet, "/api/v1/agent-share/requests"+q, nil, &resp); err != nil {
		return nil, err
	}
	st, _, err := a.ensureAgentShareRuntime()
	if err != nil {
		return nil, err
	}
	localMachineID := ""
	if cfg, cfgErr := a.LoadConfig(); cfgErr == nil {
		localMachineID = strings.TrimSpace(cfg.RemoteMachineID)
	}
	ctx := context.Background()
	filter := strings.ToLower(strings.TrimSpace(statusFilter))
	isFullSync := filter == "" || filter == "all"
	liveIDs := make(map[string]bool, len(resp.Items))
	out := make([]AgentShareProviderItemDTO, 0, len(resp.Items))
	for _, rel := range resp.Items {
		// Hide another machine's self-share from this machine's provider list and never
		// materialize a local SQLite grant for a share pinned to a different machine.
		foreignPinnedProvider := localMachineID != "" && rel.ProviderMachineID != "" && rel.ProviderMachineID != localMachineID
		if foreignPinnedProvider && isSelfAgentShare(rel) {
			if cur, _ := st.GetGrant(ctx, rel.ID); cur != nil {
				_ = st.DeleteGrant(ctx, rel.ID)
			}
			continue
		}
		if rel.Status == "revoked" {
			// Ensure provider-side instance/models are cleared even if the WS revoke event was missed while offline,
			// using GetGrant's negative cache to avoid redundant SQLite DELETE transactions on every UI refresh.
			if cur, _ := st.GetGrant(ctx, rel.ID); cur != nil {
				_ = st.DeleteGrant(ctx, rel.ID)
			}
			continue
		}
		if rel.Status == "rejected" {
			if cur, _ := st.GetGrant(ctx, rel.ID); cur != nil {
				_ = st.DeleteGrant(ctx, rel.ID)
			}
		} else if !foreignPinnedProvider {
			liveIDs[rel.ID] = true
		}
		var rules []agentshare.ModelRule
		var usages []agentshare.UsageSnapshot
		if (rel.Status == "active" || rel.Status == "paused") && !foreignPinnedProvider {
			_ = st.EnsureGrant(ctx, agentshare.LocalGrant{
				ShareID:        rel.ID,
				ConsumerUserID: rel.ConsumerUserID,
				ConsumerLabel:  resolveAgentShareLocalConsumerLabel(rel),
				Status:         rel.Status,
			})
			rules, _ = st.ListGrantModels(ctx, rel.ID)
			usages, _ = st.GetShareRulesUsage(ctx, rel.ID, rules)
		}
		out = append(out, AgentShareProviderItemDTO{
			Relation: rel,
			Rules:    rules,
			Usage:    usages,
		})
	}
	if isFullSync {
		if localIDs, lerr := st.ListGrantIDs(ctx); lerr == nil {
			for _, id := range localIDs {
				if !liveIDs[id] {
					_ = st.DeleteGrant(ctx, id)
				}
			}
		}
		invalidateActiveAgentShareGrantsCache()
	}
	return out, nil
}

// RespondAgentShareRequest handles accept / reject / ignore from the provider side.
func (a *App) RespondAgentShareRequest(shareID, action string) error {
	shareID = strings.TrimSpace(shareID)
	action = strings.ToLower(strings.TrimSpace(action))
	var resp struct {
		OK       bool                  `json:"ok"`
		Relation AgentShareRelationDTO `json:"relation"`
	}
	if err := a.agentShareHubRequest(context.Background(), http.MethodPost, "/api/v1/agent-share/requests/"+url.PathEscape(shareID)+"/respond", map[string]string{
		"action": action,
	}, &resp); err != nil {
		return err
	}
	if action == "accept" {
		if st, _, err := a.ensureAgentShareRuntime(); err == nil {
			_ = st.UpsertGrant(context.Background(), agentshare.LocalGrant{
				ShareID:        resp.Relation.ID,
				ConsumerUserID: resp.Relation.ConsumerUserID,
				ConsumerLabel:  resolveAgentShareLocalConsumerLabel(resp.Relation),
				Status:         agentshare.GrantStatusActive,
			})
			invalidateActiveAgentShareGrantsCache()
		}
		a.startLocalRelay()
		nudgeLocalRelay()
	}
	a.emitEvent("agentshare:updated", resp.Relation)
	return nil
}

// SaveAgentShareGrantModels saves ordered multi-provider/multi-model rules and independent
// 5h/daily/monthly token limits to local SQLite, and syncs the exposed model catalog to Hub.
func (a *App) SaveAgentShareGrantModels(shareID string, rules []agentshare.ModelRule) error {
	shareID = strings.TrimSpace(shareID)
	if shareID == "" {
		return errors.New("share_id is required")
	}
	st, gw, err := a.ensureAgentShareRuntime()
	if err != nil {
		return err
	}
	ctx := context.Background()
	if g, _ := st.GetGrant(ctx, shareID); g == nil {
		_ = st.UpsertGrant(ctx, agentshare.LocalGrant{
			ShareID: shareID,
			Status:  agentshare.GrantStatusActive,
		})
		invalidateActiveAgentShareGrantsCache()
	}
	if err := st.ReplaceGrantModels(ctx, shareID, rules); err != nil {
		return err
	}
	if gw != nil {
		gw.ClearShareCooldowns(ctx, shareID)
	}
	saved, err := st.ListGrantModels(ctx, shareID)
	if err != nil {
		return err
	}

	// Project deduplicated exposed model catalog (preserving default & priority order) to Hub.
	// Use GetMaclawLLMProviders() so built-in preset providers have their default ContextLength backfilled.
	provByKey := map[string]corelib.MaclawLLMProvider{}
	for _, p := range a.GetMaclawLLMProviders().Providers {
		if p.IsAgentShare {
			continue
		}
		if id := strings.TrimSpace(p.ID); id != "" {
			provByKey[id] = p
		}
		if name := strings.TrimSpace(p.Name); name != "" {
			provByKey[name] = p
		}
	}
	exposed := make([]AgentShareExposedModelDTO, 0, len(saved))
	indexByKey := map[string]int{}
	for i, r := range saved {
		prov, ok := provByKey[r.LocalProviderID]
		if !r.Enabled || !ok || strings.TrimSpace(r.ExposedModelID) == "" {
			continue
		}
		supportsVision := corelib.ProviderSupportsVisionForModel(prov, r.LocalModel)
		ctxLen, maxOut := prov.EffectiveLimitsForModel(r.LocalModel)
		key := strings.ToLower(strings.TrimSpace(r.ExposedModelID))
		if idx, exists := indexByKey[key]; exists {
			if r.IsDefault {
				exposed[idx].IsDefault = true
			}
			if supportsVision {
				exposed[idx].SupportsVision = true
			}
			if ctxLen > exposed[idx].ContextLength {
				exposed[idx].ContextLength = ctxLen
			}
			if maxOut > exposed[idx].MaxOutputTokens {
				exposed[idx].MaxOutputTokens = maxOut
			}
			continue
		}
		indexByKey[key] = len(exposed)
		exposed = append(exposed, AgentShareExposedModelDTO{
			ShareID:         shareID,
			ExposedModelID:  r.ExposedModelID,
			DisplayName:     r.ExposedModelID,
			IsDefault:       r.IsDefault,
			SortOrder:       i,
			SupportsVision:  supportsVision,
			ContextLength:   ctxLen,
			MaxOutputTokens: maxOut,
			Enabled:         true,
		})
	}
	if err := a.agentShareHubRequest(ctx, http.MethodPut, "/api/v1/agent-share/grants/"+url.PathEscape(shareID)+"/models", map[string]any{
		"models": exposed,
	}, nil); err != nil {
		return err
	}
	a.startLocalRelay()
	nudgeLocalRelay()
	a.emitEvent("agentshare:updated", map[string]any{"share_id": shareID, "models": exposed})
	return nil
}

// PauseAgentShareGrant pauses a share on both local SQLite and Hub (which notifies the peer).
func (a *App) PauseAgentShareGrant(shareID string) error {
	shareID = strings.TrimSpace(shareID)
	if err := a.agentShareHubRequest(context.Background(), http.MethodPost, "/api/v1/agent-share/grants/"+url.PathEscape(shareID)+"/pause", nil, nil); err != nil {
		return err
	}
	if st, _, err := a.ensureAgentShareRuntime(); err == nil {
		_ = st.SetGrantStatus(context.Background(), shareID, agentshare.GrantStatusPaused)
		invalidateActiveAgentShareGrantsCache()
	}
	a.emitEvent("agentshare:updated", map[string]any{"share_id": shareID, "status": "paused"})
	return nil
}

// ResumeAgentShareGrant resumes a paused share on both local SQLite and Hub.
func (a *App) ResumeAgentShareGrant(shareID string) error {
	shareID = strings.TrimSpace(shareID)
	if err := a.agentShareHubRequest(context.Background(), http.MethodPost, "/api/v1/agent-share/grants/"+url.PathEscape(shareID)+"/resume", nil, nil); err != nil {
		return err
	}
	if st, gw, err := a.ensureAgentShareRuntime(); err == nil {
		ctx := context.Background()
		_ = st.SetGrantStatus(ctx, shareID, agentshare.GrantStatusActive)
		invalidateActiveAgentShareGrantsCache()
		if gw != nil {
			gw.ClearShareCooldowns(ctx, shareID)
		}
	}
	a.startLocalRelay()
	nudgeLocalRelay()
	a.emitEvent("agentshare:updated", map[string]any{"share_id": shareID, "status": "active"})
	return nil
}

// DeleteAgentShareGrant deletes a share on Hub (notifying peer "Agent Share 已停用" and removing peer's provider)
// and deletes the local SQLite grant and model rules.
func (a *App) DeleteAgentShareGrant(shareID string) error {
	shareID = strings.TrimSpace(shareID)
	if err := a.agentShareHubRequest(context.Background(), http.MethodDelete, "/api/v1/agent-share/grants/"+url.PathEscape(shareID), nil, nil); err != nil {
		return err
	}
	if st, _, err := a.ensureAgentShareRuntime(); err == nil {
		_ = st.DeleteGrant(context.Background(), shareID)
		invalidateActiveAgentShareGrantsCache()
	}
	a.emitEvent("agentshare:updated", map[string]any{"share_id": shareID, "status": "revoked"})
	return nil
}

// GetAgentShareModelUsage returns current 5h/daily/monthly usage snapshots for all rules of shareID.
func (a *App) GetAgentShareModelUsage(shareID string) ([]agentshare.UsageSnapshot, error) {
	st, _, err := a.ensureAgentShareRuntime()
	if err != nil {
		return nil, err
	}
	ctx := context.Background()
	rules, err := st.ListGrantModels(ctx, shareID)
	if err != nil {
		return nil, err
	}
	return st.GetShareRulesUsage(ctx, shareID, rules)
}

// AgentShareUsageHistoryPageDTO holds one page of usage ledger entries.
type AgentShareUsageHistoryPageDTO struct {
	Items    []agentshare.UsageLedgerEntry `json:"items"`
	Total    int                           `json:"total"`
	Page     int                           `json:"page"`
	PageSize int                           `json:"page_size"`
}

// GetAgentShareUsageHistoryPage returns a paginated slice of request-level usage records (default 50 per page).
func (a *App) GetAgentShareUsageHistoryPage(shareID string, page, pageSize int) (AgentShareUsageHistoryPageDTO, error) {
	shareID = strings.TrimSpace(shareID)
	if page < 1 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 50
	} else if pageSize > 200 {
		pageSize = 200
	}
	if shareID == "" {
		return AgentShareUsageHistoryPageDTO{Items: []agentshare.UsageLedgerEntry{}, Page: page, PageSize: pageSize}, nil
	}
	st, _, err := a.ensureAgentShareRuntime()
	if err != nil {
		return AgentShareUsageHistoryPageDTO{}, err
	}
	items, total, err := st.ListShareUsageLedgerPage(context.Background(), shareID, page, pageSize)
	if err != nil {
		return AgentShareUsageHistoryPageDTO{}, err
	}
	if items == nil {
		items = []agentshare.UsageLedgerEntry{}
	}
	return AgentShareUsageHistoryPageDTO{
		Items:    items,
		Total:    total,
		Page:     page,
		PageSize: pageSize,
	}, nil
}

// ClearAgentShareUsageHistory deletes all recorded request-level usage rows for shareID.
func (a *App) ClearAgentShareUsageHistory(shareID string) (int64, error) {
	shareID = strings.TrimSpace(shareID)
	if shareID == "" {
		return 0, errors.New("share_id is required")
	}
	st, _, err := a.ensureAgentShareRuntime()
	if err != nil {
		return 0, err
	}
	deleted, err := st.ClearShareUsageLedger(context.Background(), shareID)
	if err != nil {
		return 0, err
	}
	a.emitEvent("agentshare:updated", map[string]any{"share_id": shareID, "usage_cleared": true})
	return deleted, nil
}

// ExportAgentShareUsageHistoryCSV opens a save dialog and exports all usage ledger rows for shareID as UTF-8 CSV.
// Returns the saved file path, or "" if the user cancels the dialog.
func (a *App) ExportAgentShareUsageHistoryCSV(shareID string) (string, error) {
	shareID = strings.TrimSpace(shareID)
	if shareID == "" {
		return "", errors.New("share_id is required")
	}
	st, _, err := a.ensureAgentShareRuntime()
	if err != nil {
		return "", err
	}
	entries, err := st.ListAllShareUsageLedger(context.Background(), shareID)
	if err != nil {
		return "", err
	}
	defaultName := fmt.Sprintf("agent-share-usage-%s-%s.csv", shareID, time.Now().Format("20060102-150405"))
	dest, err := runtime.SaveFileDialog(a.ctx, runtime.SaveDialogOptions{
		Title:           "Export Agent Share Usage History",
		DefaultFilename: defaultName,
		Filters: []runtime.FileFilter{
			{DisplayName: "CSV Files (*.csv)", Pattern: "*.csv"},
		},
	})
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(dest) == "" {
		return "", nil
	}
	var buf bytes.Buffer
	// Write UTF-8 BOM so Excel on Windows renders Chinese headers cleanly.
	buf.Write([]byte{0xEF, 0xBB, 0xBF})
	w := csv.NewWriter(&buf)
	_ = w.Write([]string{"Time", "Request ID", "Model", "Prompt Tokens", "Completion Tokens", "Total Tokens", "Estimated", "Status"})
	for _, row := range entries {
		ts := ""
		if row.CreatedAt > 0 {
			ts = time.UnixMilli(row.CreatedAt).Format("2006-01-02 15:04:05")
		}
		est := "false"
		if row.Estimated {
			est = "true"
		}
		_ = w.Write([]string{
			ts,
			csvSafeCell(row.RequestID),
			csvSafeCell(row.ExposedModelID),
			strconv.FormatInt(row.PromptTokens, 10),
			strconv.FormatInt(row.CompletionTokens, 10),
			strconv.FormatInt(row.TotalTokens, 10),
			est,
			csvSafeCell(row.Status),
		})
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return "", err
	}
	if err := os.WriteFile(dest, buf.Bytes(), 0o644); err != nil {
		return "", err
	}
	return dest, nil
}

// csvSafeCell prevents spreadsheet formula injection when CSV files are opened in Excel.
func csvSafeCell(s string) string {
	if s == "" {
		return s
	}
	switch s[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + s
	default:
		return s
	}
}

// GetAgentShareUsageByPeriod returns aggregated usage buckets for day, week, month, or year.
func (a *App) GetAgentShareUsageByPeriod(shareID, granularity string, limit int) ([]agentshare.UsagePeriodBucket, error) {
	shareID = strings.TrimSpace(shareID)
	if shareID == "" {
		return []agentshare.UsagePeriodBucket{}, nil
	}
	st, _, err := a.ensureAgentShareRuntime()
	if err != nil {
		return nil, err
	}
	buckets, err := st.GetShareUsageByPeriod(context.Background(), shareID, granularity, limit)
	if err != nil {
		return nil, err
	}
	if buckets == nil {
		return []agentshare.UsagePeriodBucket{}, nil
	}
	return buckets, nil
}

// GetAgentShareUsageHistory returns recent request-level usage records for a shared peer instance.
func (a *App) GetAgentShareUsageHistory(shareID string, limit int) ([]agentshare.UsageLedgerEntry, error) {
	shareID = strings.TrimSpace(shareID)
	if shareID == "" {
		return []agentshare.UsageLedgerEntry{}, nil
	}
	st, _, err := a.ensureAgentShareRuntime()
	if err != nil {
		return nil, err
	}
	entries, err := st.ListShareUsageLedger(context.Background(), shareID, limit)
	if err != nil {
		return nil, err
	}
	if entries == nil {
		return []agentshare.UsageLedgerEntry{}, nil
	}
	return entries, nil
}

// handleAgentShareStatusChanged processes real-time Hub WS agent_share.status_changed events.
func (a *App) handleAgentShareStatusChanged(payload json.RawMessage) {
	var ev struct {
		Role              string                      `json:"role"`
		ShareID           string                      `json:"share_id"`
		Status            string                      `json:"status"`
		ConsumerUserID    string                      `json:"consumer_user_id"`
		ConsumerContact   string                      `json:"consumer_contact"`
		ConsumerName      string                      `json:"consumer_name"`
		ConsumerMachineID string                      `json:"consumer_machine_id"`
		ProviderUserID    string                      `json:"provider_user_id"`
		ProviderContact   string                      `json:"provider_contact"`
		ProviderName      string                      `json:"provider_name"`
		ProviderMachineID string                      `json:"provider_machine_id"`
		ProviderHubURL    string                      `json:"provider_hub_url"`
		Token             string                      `json:"token"`
		Models            []AgentShareExposedModelDTO `json:"models"`
	}
	if err := json.Unmarshal(payload, &ev); err != nil {
		log.Printf("[agent-share] handleAgentShareStatusChanged unmarshal: %v", err)
		return
	}
	localMachineID := ""
	if cfg, err := a.LoadConfig(); err == nil {
		localMachineID = strings.TrimSpace(cfg.RemoteMachineID)
	}
	log.Printf("[agent-share] status_changed: share_id=%s role=%s status=%s local_machine=%s provider_machine=%s consumer_machine=%s",
		ev.ShareID, ev.Role, ev.Status, localMachineID, ev.ProviderMachineID, ev.ConsumerMachineID)
	rel := AgentShareRelationDTO{
		ID:                ev.ShareID,
		Status:            ev.Status,
		ConsumerUserID:    ev.ConsumerUserID,
		ConsumerContact:   ev.ConsumerContact,
		ConsumerName:      ev.ConsumerName,
		ConsumerMachineID: ev.ConsumerMachineID,
		ProviderUserID:    ev.ProviderUserID,
		ProviderContact:   ev.ProviderContact,
		ProviderName:      ev.ProviderName,
		ProviderMachineID: ev.ProviderMachineID,
		ProviderHubURL:    ev.ProviderHubURL,
		Token:             ev.Token,
		Models:            ev.Models,
	}
	role := strings.ToLower(strings.TrimSpace(ev.Role))
	if role == "provider" {
		// Multi-instance isolation: only update local grant if unpinned or pinned to this machine.
		if localMachineID != "" && ev.ProviderMachineID != "" && ev.ProviderMachineID != localMachineID {
			a.emitEvent("agentshare:updated", ev)
			return
		}
		if st, _, err := a.ensureAgentShareRuntime(); err == nil {
			switch ev.Status {
			case "revoked", "rejected":
				_ = st.DeleteGrant(context.Background(), ev.ShareID)
				invalidateActiveAgentShareGrantsCache()
			case "active", "paused":
				_ = st.EnsureGrant(context.Background(), agentshare.LocalGrant{
					ShareID:        ev.ShareID,
					ConsumerUserID: ev.ConsumerUserID,
					ConsumerLabel:  resolveAgentShareLocalConsumerLabel(rel),
					Status:         ev.Status,
				})
				invalidateActiveAgentShareGrantsCache()
			}
		}
		a.emitEvent("agentshare:updated", ev)
		return
	}
	// Consumer side: skip events meant for a different instance of the same account,
	// while allowing same-instance self-share (consumer_machine_id == provider_machine_id == localMachineID).
	if shouldSkipAsConsumer(localMachineID, rel) {
		return
	}
	// Consumer side (or legacy event without explicit role): update local MaclawLLMProvider list.
	switch ev.Status {
	case "revoked", "rejected":
		_ = a.removeConsumerAgentShareProvider(ev.ShareID)
		agentShareSyncState.lastConsumerWSUnixNano.Store(time.Now().UnixNano())
		a.emitEvent("llm-profiles-changed", map[string]any{"source": "agentshare", "share_id": ev.ShareID})
	case "active", "paused":
		_ = a.upsertConsumerAgentShareProvider(rel)
		agentShareSyncState.lastConsumerWSUnixNano.Store(time.Now().UnixNano())
		a.emitEvent("llm-profiles-changed", map[string]any{"source": "agentshare", "share_id": ev.ShareID})
	}
	a.emitEvent("agentshare:updated", ev)
}

// handleAgentShareModelsUpdated processes real-time Hub WS agent_share.models_updated events.
func (a *App) handleAgentShareModelsUpdated(payload json.RawMessage) {
	var ev struct {
		ShareID string                      `json:"share_id"`
		Models  []AgentShareExposedModelDTO `json:"models"`
	}
	if err := json.Unmarshal(payload, &ev); err != nil {
		return
	}
	changed := false
	_ = a.PatchConfig(func(cfg *corelib.AppConfig) {
		changed = false
		for i := range cfg.MaclawLLMProviders {
			p := &cfg.MaclawLLMProviders[i]
			if !p.IsAgentShare || p.AgentShareID != ev.ShareID {
				continue
			}
			applyExposedModelsToProvider(p, ev.Models)
			changed = true
		}
	})
	if changed {
		a.emitEvent("llm-profiles-changed", map[string]any{"source": "agentshare", "share_id": ev.ShareID})
		a.emitEvent("agentshare:updated", ev)
	}
}

func (a *App) upsertConsumerAgentShareProvider(rel AgentShareRelationDTO) error {
	if strings.TrimSpace(rel.ID) == "" {
		return nil
	}
	err := a.PatchConfig(func(cfg *corelib.AppConfig) {
		hubURL := strings.TrimRight(strings.TrimSpace(cfg.RemoteHubURL), "/")
		found := false
		for i := range cfg.MaclawLLMProviders {
			if cfg.MaclawLLMProviders[i].IsAgentShare && cfg.MaclawLLMProviders[i].AgentShareID == rel.ID {
				cfg.MaclawLLMProviders[i] = mergeAgentShareProvider(cfg.MaclawLLMProviders[i], rel, hubURL, rel.Models != nil)
				found = true
				break
			}
		}
		if !found {
			// Skip only when this instance is the provider for a DIFFERENT consumer machine.
			// Same-instance self-share is allowed so Cloud Agent / MBot can call intranet APIs via Hub.
			localMachineID := strings.TrimSpace(cfg.RemoteMachineID)
			if !shouldSkipAsConsumer(localMachineID, rel) {
				cfg.MaclawLLMProviders = append(cfg.MaclawLLMProviders, buildAgentShareProvider(rel, hubURL))
				log.Printf("[agent-share] upsertConsumerAgentShareProvider: appended id=%s status=%s total_providers=%d", rel.ID, rel.Status, len(cfg.MaclawLLMProviders))
			} else {
				log.Printf("[agent-share] upsertConsumerAgentShareProvider: skipped foreign-consumer provider id=%s local_machine=%s", rel.ID, localMachineID)
			}
		} else {
			log.Printf("[agent-share] upsertConsumerAgentShareProvider: updated id=%s status=%s", rel.ID, rel.Status)
		}
	})
	if err != nil {
		log.Printf("[agent-share] upsertConsumerAgentShareProvider: PatchConfig error: %v", err)
		return err
	}
	return nil
}

// preserveAgentShareProviders ensures a stale SaveMaclawLLMProviders snapshot
// cannot accidentally drop Agent Share entries or wipe their managed relay tokens.
func preserveAgentShareProviders(incoming, existing []corelib.MaclawLLMProvider) []corelib.MaclawLLMProvider {
	existingByShare := make(map[string]corelib.MaclawLLMProvider)
	for _, p := range existing {
		sid := strings.TrimSpace(p.AgentShareID)
		if p.IsAgentShare && sid != "" {
			existingByShare[sid] = p
		}
	}
	seen := make(map[string]bool)
	out := make([]corelib.MaclawLLMProvider, len(incoming))
	copy(out, incoming)
	for i := range out {
		sid := strings.TrimSpace(out[i].AgentShareID)
		if !out[i].IsAgentShare || sid == "" {
			continue
		}
		seen[sid] = true
		if prev, ok := existingByShare[sid]; ok {
			if strings.TrimSpace(out[i].Key) == "" && strings.TrimSpace(prev.Key) != "" {
				out[i].Key = prev.Key
			}
			if strings.TrimSpace(out[i].URL) == "" && strings.TrimSpace(prev.URL) != "" {
				out[i].URL = prev.URL
			}
			if strings.TrimSpace(out[i].AgentShareStatus) == "" && strings.TrimSpace(prev.AgentShareStatus) != "" {
				out[i].AgentShareStatus = prev.AgentShareStatus
			}
			if strings.TrimSpace(out[i].AgentSharePeerLabel) == "" && strings.TrimSpace(prev.AgentSharePeerLabel) != "" {
				out[i].AgentSharePeerLabel = prev.AgentSharePeerLabel
			}
			if strings.TrimSpace(out[i].AgentSharePeerUserID) == "" && strings.TrimSpace(prev.AgentSharePeerUserID) != "" {
				out[i].AgentSharePeerUserID = prev.AgentSharePeerUserID
			}
			if out[i].ContextLength <= 0 && prev.ContextLength > 0 {
				out[i].ContextLength = prev.ContextLength
			}
			if out[i].MaxOutputTokens <= 0 && prev.MaxOutputTokens > 0 {
				out[i].MaxOutputTokens = prev.MaxOutputTokens
			}
			if len(out[i].ModelLimits) == 0 && len(prev.ModelLimits) > 0 {
				out[i].ModelLimits = append([]corelib.ModelTokenLimits(nil), prev.ModelLimits...)
			}
		}
	}
	for _, p := range existing {
		sid := strings.TrimSpace(p.AgentShareID)
		if !p.IsAgentShare || sid == "" || seen[sid] {
			continue
		}
		out = append(out, p)
		seen[sid] = true
	}
	return out
}

func (a *App) removeConsumerAgentShareProvider(shareID string) error {
	return a.PatchConfig(func(cfg *corelib.AppConfig) {
		kept := make([]corelib.MaclawLLMProvider, 0, len(cfg.MaclawLLMProviders))
		removedIDs := map[string]bool{}
		removedNames := map[string]bool{}
		for _, p := range cfg.MaclawLLMProviders {
			if p.IsAgentShare && p.AgentShareID == shareID {
				removedIDs[p.ID] = true
				removedNames[p.Name] = true
				continue
			}
			kept = append(kept, p)
		}
		if len(removedIDs) == 0 && len(removedNames) == 0 {
			return
		}
		cfg.MaclawLLMProviders = kept
		cleanupDeletedProviderRefs(cfg, removedIDs, removedNames)
	})
}

// resolveAgentShareRelayBaseURL picks the direct ProviderHubURL for cross-Hub shares
// (cutting out the extra Consumer-Hub proxy hop and bandwidth), falling back to the
// local consumer hubURL for same-Hub shares or legacy payloads.
func resolveAgentShareRelayBaseURL(providerHubURL, consumerHubURL string) string {
	base := strings.TrimRight(strings.TrimSpace(providerHubURL), "/")
	if base != "" {
		if u, err := url.Parse(base); err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" {
			return base + "/api/v1/agent-share/v1"
		}
	}
	fallback := strings.TrimRight(strings.TrimSpace(consumerHubURL), "/")
	if fallback == "" {
		return ""
	}
	return fallback + "/api/v1/agent-share/v1"
}

// isSelfAgentShare reports whether a relation is a same-instance loopback share
// (used to bridge an intranet API through Hub/localrelay for Cloud Agent and MBot).
func isSelfAgentShare(rel AgentShareRelationDTO) bool {
	consumerMID := strings.TrimSpace(rel.ConsumerMachineID)
	providerMID := strings.TrimSpace(rel.ProviderMachineID)
	return consumerMID != "" && providerMID != "" && consumerMID == providerMID
}

// shouldSkipAsConsumer reports whether localMachineID must ignore rel on the consumer side.
// Cross-instance same-account shares are skipped on the provider machine (to preserve multi-instance
// isolation), while same-instance self-shares are kept on BOTH provider and consumer sides.
func shouldSkipAsConsumer(localMachineID string, rel AgentShareRelationDTO) bool {
	localMachineID = strings.TrimSpace(localMachineID)
	if localMachineID == "" {
		return false
	}
	consumerMID := strings.TrimSpace(rel.ConsumerMachineID)
	providerMID := strings.TrimSpace(rel.ProviderMachineID)
	isSameAccount := rel.ConsumerUserID != "" && rel.ConsumerUserID == rel.ProviderUserID
	if isSameAccount && consumerMID != "" && consumerMID != localMachineID {
		return true
	}
	if providerMID != "" && providerMID == localMachineID {
		return !isSameAccount || consumerMID == "" || consumerMID != localMachineID
	}
	return false
}

func resolveAgentShareLocalConsumerLabel(rel AgentShareRelationDTO) string {
	if isSelfAgentShare(rel) {
		return "本机 (Self)"
	}
	if label := strings.TrimSpace(rel.ConsumerName); label != "" {
		return label
	}
	return strings.TrimSpace(rel.ConsumerContact)
}

func resolveAgentSharePeerLabel(rel AgentShareRelationDTO) string {
	if isSelfAgentShare(rel) {
		return "本机 (Self)"
	}
	peerLabel := strings.TrimSpace(rel.ProviderName)
	if peerLabel == "" {
		peerLabel = strings.TrimSpace(rel.ProviderContact)
	}
	if peerLabel == "" {
		peerLabel = rel.ID
	}
	return peerLabel
}

func buildAgentShareProvider(rel AgentShareRelationDTO, hubURL string) corelib.MaclawLLMProvider {
	peerLabel := resolveAgentSharePeerLabel(rel)
	p := corelib.MaclawLLMProvider{
		ID:                   "agentshare:" + rel.ID,
		Name:                 "AgentShare - " + peerLabel,
		URL:                  resolveAgentShareRelayBaseURL(rel.ProviderHubURL, hubURL),
		Key:                  rel.Token,
		Protocol:             "openai",
		WireAPI:              "chat",
		IsAgentShare:         true,
		AgentShareID:         rel.ID,
		AgentSharePeerUserID: rel.ProviderUserID,
		AgentSharePeerLabel:  peerLabel,
		AgentShareStatus:     rel.Status,
		ConnectionTestPassed: rel.Status == "active",
	}
	applyExposedModelsToProvider(&p, rel.Models)
	return p
}

func mergeAgentShareProvider(existing corelib.MaclawLLMProvider, rel AgentShareRelationDTO, hubURL string, authoritativeModels bool) corelib.MaclawLLMProvider {
	existing.IsAgentShare = true
	existing.AgentShareID = rel.ID
	existing.AgentShareStatus = rel.Status
	existing.Protocol = "openai"
	existing.WireAPI = "chat"
	if targetURL := resolveAgentShareRelayBaseURL(rel.ProviderHubURL, hubURL); targetURL != "" {
		existing.URL = targetURL
	}
	if strings.TrimSpace(rel.Token) != "" {
		existing.Key = strings.TrimSpace(rel.Token)
	}
	if isSelfAgentShare(rel) {
		existing.AgentSharePeerLabel = "本机 (Self)"
		existing.Name = "AgentShare - 本机 (Self)"
	} else if strings.TrimSpace(rel.ProviderName) != "" {
		existing.AgentSharePeerLabel = strings.TrimSpace(rel.ProviderName)
	} else if strings.TrimSpace(rel.ProviderContact) != "" {
		existing.AgentSharePeerLabel = strings.TrimSpace(rel.ProviderContact)
	}
	existing.ConnectionTestPassed = rel.Status == "active"
	if authoritativeModels || len(rel.Models) > 0 {
		applyExposedModelsToProvider(&existing, rel.Models)
	}
	return existing
}

func applyExposedModelsToProvider(p *corelib.MaclawLLMProvider, models []AgentShareExposedModelDTO) {
	if p == nil {
		return
	}
	names := make([]string, 0, len(models))
	vision := make([]string, 0)
	limits := make([]corelib.ModelTokenLimits, 0, len(models))
	limitsByModel := make(map[string]corelib.ModelTokenLimits, len(models))
	defaultModel := ""
	firstCtx := 0
	firstMaxOut := 0
	for _, m := range models {
		id := strings.TrimSpace(m.ExposedModelID)
		if !m.Enabled || id == "" {
			continue
		}
		names = append(names, id)
		if m.SupportsVision {
			vision = append(vision, id)
		}
		if m.IsDefault && defaultModel == "" {
			defaultModel = id
		}
		if m.ContextLength > 0 && firstCtx == 0 {
			firstCtx = m.ContextLength
		}
		if m.MaxOutputTokens > 0 && firstMaxOut == 0 {
			firstMaxOut = m.MaxOutputTokens
		}
		if m.ContextLength > 0 || m.MaxOutputTokens > 0 {
			lim := corelib.ModelTokenLimits{
				Model:           id,
				ContextLength:   m.ContextLength,
				MaxOutputTokens: m.MaxOutputTokens,
			}
			limits = append(limits, lim)
			limitsByModel[strings.ToLower(id)] = lim
		}
	}
	p.Models = names
	p.VisionModels = vision
	p.SupportsVision = len(vision) > 0
	p.ModelLimits = limits
	if defaultModel != "" {
		p.Model = defaultModel
	} else if len(names) > 0 {
		// Keep current selection if still present, else fall back to first model.
		stillValid := false
		for _, n := range names {
			if n == p.Model {
				stillValid = true
				break
			}
		}
		if !stillValid {
			p.Model = names[0]
		}
	} else {
		p.Model = ""
	}
	// Sync provider-level ContextLength / MaxOutputTokens from the active/default model
	// (falling back to the first model carrying a non-zero limit).
	if sel, ok := limitsByModel[strings.ToLower(strings.TrimSpace(p.Model))]; ok {
		p.ContextLength = sel.ContextLength
		p.MaxOutputTokens = sel.MaxOutputTokens
		if p.ContextLength == 0 {
			p.ContextLength = firstCtx
		}
		if p.MaxOutputTokens == 0 {
			p.MaxOutputTokens = firstMaxOut
		}
	} else {
		p.ContextLength = firstCtx
		p.MaxOutputTokens = firstMaxOut
	}
}

func cleanupDeletedProviderRefs(cfg *corelib.AppConfig, removedIDs, removedNames map[string]bool) {
	if cfg == nil {
		return
	}
	if removedNames[cfg.MaclawLLMCurrentProvider] || removedIDs[cfg.MaclawLLMCurrentProvider] {
		cfg.MaclawLLMCurrentProvider = ""
		for _, p := range cfg.MaclawLLMProviders {
			if p.IsAgentShare && p.AgentShareStatus != "active" {
				continue
			}
			cfg.MaclawLLMCurrentProvider = p.Name
			break
		}
	}
	// Clear any role profile referencing the deleted provider.
	if cfg.MaclawLLMProfiles != nil {
		clearIfRemoved := func(prof *corelib.MaclawLLMProfile) {
			if prof == nil {
				return
			}
			if removedIDs[prof.ProviderID] || removedNames[prof.ProviderID] {
				prof.ProviderID = ""
				prof.Model = ""
			}
		}
		clearIfRemoved(&cfg.MaclawLLMProfiles.Assistant)
		clearIfRemoved(&cfg.MaclawLLMProfiles.Coding)
		clearIfRemoved(&cfg.MaclawLLMProfiles.CodingImplement)
		clearIfRemoved(&cfg.MaclawLLMProfiles.Caption)
		clearIfRemoved(cfg.MaclawLLMProfiles.Bubao)
		clearIfRemoved(cfg.MaclawLLMProfiles.Skydive)
		clearIfRemoved(cfg.MaclawLLMProfiles.MBot)
		clearIfRemoved(cfg.MaclawLLMProfiles.Cloud)
		clearIfRemoved(cfg.MaclawLLMProfiles.CloudChat)
		clearIfRemoved(cfg.MaclawLLMProfiles.CloudCodingReview)
		clearIfRemoved(cfg.MaclawLLMProfiles.CloudCodingImplement)
	}
}
