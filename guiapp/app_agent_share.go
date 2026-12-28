package guiapp

import (
	"bytes"
	"context"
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
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agentshare"
	"github.com/RapidAI/CodeClaw/corelib/localrelay"
)

// AgentShareExposedModelDTO mirrors Hub's agent_share_exposed_models row.
type AgentShareExposedModelDTO struct {
	ShareID        string `json:"share_id,omitempty"`
	ExposedModelID string `json:"exposed_model_id"`
	DisplayName    string `json:"display_name,omitempty"`
	IsDefault      bool   `json:"is_default"`
	SortOrder      int    `json:"sort_order"`
	SupportsVision bool   `json:"supports_vision"`
	ContextLength  int    `json:"context_length"`
	Enabled        bool   `json:"enabled"`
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
		return corelib.MaclawLLMConfig{
			URL:             strings.TrimSpace(p.URL),
			Key:             key,
			Model:           strings.TrimSpace(p.Model),
			Protocol:        strings.TrimSpace(p.Protocol),
			ContextLength:   p.ContextLength,
			TimeoutSec:      p.TimeoutSec,
			MaxOutputTokens: p.MaxOutputTokens,
			SupportsVision:  p.SupportsVision,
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
	return gw.HandleRelayStream(ctx, req.ShareID, req.Size, stream)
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
		// never treat this instance's own outgoing share as a consumed provider.
		if localMachineID != "" && item.ProviderMachineID != "" && item.ProviderMachineID == localMachineID {
			continue
		}
		if localMachineID != "" && item.ConsumerUserID != "" && item.ConsumerUserID == item.ProviderUserID &&
			item.ConsumerMachineID != "" && item.ConsumerMachineID != localMachineID {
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
	ctx := context.Background()
	filter := strings.ToLower(strings.TrimSpace(statusFilter))
	isFullSync := filter == "" || filter == "all"
	liveIDs := make(map[string]bool, len(resp.Items))
	out := make([]AgentShareProviderItemDTO, 0, len(resp.Items))
	for _, rel := range resp.Items {
		if rel.Status == "revoked" {
			// Ensure provider-side instance/models are cleared even if the WS revoke event was missed while offline.
			_ = st.DeleteGrant(ctx, rel.ID)
			continue
		}
		if rel.Status == "rejected" {
			_ = st.DeleteGrant(ctx, rel.ID)
		} else {
			liveIDs[rel.ID] = true
		}
		if rel.Status == "active" || rel.Status == "paused" {
			label := rel.ConsumerName
			if label == "" {
				label = rel.ConsumerContact
			}
			_ = st.EnsureGrant(ctx, agentshare.LocalGrant{
				ShareID:        rel.ID,
				ConsumerUserID: rel.ConsumerUserID,
				ConsumerLabel:  label,
				Status:         rel.Status,
			})
		}
		rules, _ := st.ListGrantModels(ctx, rel.ID)
		usages, _ := st.GetShareRulesUsage(ctx, rel.ID, rules)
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
			label := resp.Relation.ConsumerName
			if label == "" {
				label = resp.Relation.ConsumerContact
			}
			_ = st.UpsertGrant(context.Background(), agentshare.LocalGrant{
				ShareID:        resp.Relation.ID,
				ConsumerUserID: resp.Relation.ConsumerUserID,
				ConsumerLabel:  label,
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
	cfg, _ := a.LoadConfig()
	validProv := map[string]bool{}
	visionByProv := map[string]bool{}
	ctxByProv := map[string]int{}
	for _, p := range cfg.MaclawLLMProviders {
		if p.IsAgentShare {
			continue
		}
		validProv[p.ID] = true
		visionByProv[p.ID] = p.SupportsVision
		ctxByProv[p.ID] = p.ContextLength
	}
	exposed := make([]AgentShareExposedModelDTO, 0, len(saved))
	indexByKey := map[string]int{}
	for i, r := range saved {
		if !r.Enabled || !validProv[r.LocalProviderID] || strings.TrimSpace(r.ExposedModelID) == "" {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(r.ExposedModelID))
		if idx, exists := indexByKey[key]; exists {
			if r.IsDefault {
				exposed[idx].IsDefault = true
			}
			if visionByProv[r.LocalProviderID] {
				exposed[idx].SupportsVision = true
			}
			if ctxByProv[r.LocalProviderID] > exposed[idx].ContextLength {
				exposed[idx].ContextLength = ctxByProv[r.LocalProviderID]
			}
			continue
		}
		indexByKey[key] = len(exposed)
		exposed = append(exposed, AgentShareExposedModelDTO{
			ShareID:        shareID,
			ExposedModelID: r.ExposedModelID,
			DisplayName:    r.ExposedModelID,
			IsDefault:      r.IsDefault,
			SortOrder:      i,
			SupportsVision: visionByProv[r.LocalProviderID],
			ContextLength:  ctxByProv[r.LocalProviderID],
			Enabled:        true,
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
				label := ev.ConsumerName
				if label == "" {
					label = ev.ConsumerContact
				}
				_ = st.EnsureGrant(context.Background(), agentshare.LocalGrant{
					ShareID:        ev.ShareID,
					ConsumerUserID: ev.ConsumerUserID,
					ConsumerLabel:  label,
					Status:         ev.Status,
				})
				invalidateActiveAgentShareGrantsCache()
			}
		}
		a.emitEvent("agentshare:updated", ev)
		return
	}
	// Consumer side: skip events meant for a different instance of the same account.
	if localMachineID != "" && ev.ProviderMachineID != "" && ev.ProviderMachineID == localMachineID {
		return
	}
	if localMachineID != "" && ev.ConsumerUserID != "" && ev.ConsumerUserID == ev.ProviderUserID &&
		ev.ConsumerMachineID != "" && ev.ConsumerMachineID != localMachineID {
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
			// Only skip when this instance itself is the provider (multi-instance isolation).
			localMachineID := strings.TrimSpace(cfg.RemoteMachineID)
			isOwnProvider := localMachineID != "" && rel.ProviderMachineID != "" && rel.ProviderMachineID == localMachineID
			if !isOwnProvider {
				cfg.MaclawLLMProviders = append(cfg.MaclawLLMProviders, buildAgentShareProvider(rel, hubURL))
				log.Printf("[agent-share] upsertConsumerAgentShareProvider: appended id=%s status=%s total_providers=%d", rel.ID, rel.Status, len(cfg.MaclawLLMProviders))
			} else {
				log.Printf("[agent-share] upsertConsumerAgentShareProvider: skipped own provider id=%s local_machine=%s", rel.ID, localMachineID)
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

func buildAgentShareProvider(rel AgentShareRelationDTO, hubURL string) corelib.MaclawLLMProvider {
	peerLabel := strings.TrimSpace(rel.ProviderName)
	if peerLabel == "" {
		peerLabel = strings.TrimSpace(rel.ProviderContact)
	}
	if peerLabel == "" {
		peerLabel = rel.ID
	}
	p := corelib.MaclawLLMProvider{
		ID:                   "agentshare:" + rel.ID,
		Name:                 "AgentShare - " + peerLabel,
		URL:                  hubURL + "/api/v1/agent-share/v1",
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
	if hubURL != "" {
		existing.URL = hubURL + "/api/v1/agent-share/v1"
	}
	if strings.TrimSpace(rel.Token) != "" {
		existing.Key = strings.TrimSpace(rel.Token)
	}
	if strings.TrimSpace(rel.ProviderName) != "" {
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
	defaultModel := ""
	for _, m := range models {
		if !m.Enabled || strings.TrimSpace(m.ExposedModelID) == "" {
			continue
		}
		names = append(names, m.ExposedModelID)
		if m.SupportsVision {
			vision = append(vision, m.ExposedModelID)
		}
		if m.IsDefault && defaultModel == "" {
			defaultModel = m.ExposedModelID
		}
	}
	p.Models = names
	p.VisionModels = vision
	p.SupportsVision = len(vision) > 0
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
		clearIfRemoved(cfg.MaclawLLMProfiles.Cloud)
		clearIfRemoved(cfg.MaclawLLMProfiles.CloudChat)
		clearIfRemoved(cfg.MaclawLLMProfiles.CloudCodingReview)
		clearIfRemoved(cfg.MaclawLLMProfiles.CloudCodingImplement)
	}
}
