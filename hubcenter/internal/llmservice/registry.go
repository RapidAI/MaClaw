// Package llmservice implements the HubCenter LLM service management —
// provider configuration, service group routing, tenant authorization,
// and usage statistics.
package llmservice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/RapidAI/CodeClaw/corelib/llmpool"
	"github.com/RapidAI/CodeClaw/corelib/lobsterai"
	"github.com/RapidAI/CodeClaw/corelib/providerauth"
	"github.com/RapidAI/CodeClaw/corelib/qoder"
	"github.com/RapidAI/CodeClaw/corelib/trae"
	"github.com/RapidAI/CodeClaw/corelib/workbuddy"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/store"
)

// RegistrySettingKey is the system-settings key for the LLM provider registry.
// HA replicas must invalidate the in-memory registry cache when this key is applied.
const RegistrySettingKey = "llm_service_registry"

const DefaultComputeAgentID = "maclaw_official"
const DefaultComputeAgentName = "MaClaw官方"

const AccessPolicyFree = "free"
const AccessPolicyGrantRequired = "grant_required"

// ErrProviderNotFound is returned when a provider id is missing from the registry.
var ErrProviderNotFound = errors.New("provider not found")

// ErrNoUpstreamTestModel means every status-test candidate resolved to an
// empty name or a billing band such as auto or official-high.
var ErrNoUpstreamTestModel = errors.New("no upstream model configured for this route")

// ErrProviderInUse is returned when deleting a provider that is still
// referenced by one or more service groups and the caller did not request
// pruning those references.
var ErrProviderInUse = errors.New("provider in use")

// ComputeAgent represents an upstream compute reseller/agent used for settlement.
type ComputeAgent struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Contact     string    `json:"contact,omitempty"`
	Settlement  string    `json:"settlement,omitempty"`
	Description string    `json:"description,omitempty"`
	Enabled     bool      `json:"enabled"`
	CreatedAt   time.Time `json:"created_at,omitempty"`
	UpdatedAt   time.Time `json:"updated_at,omitempty"`
}

// Registry holds all LLM providers and service groups configured on HubCenter.
type Registry struct {
	Providers             []llmpool.ProviderConfig `json:"providers"`
	ProviderArrays        []llmpool.ProviderArray  `json:"provider_arrays,omitempty"`
	ServiceGroups         []llmpool.ServiceGroup   `json:"service_groups"`
	Agents                []ComputeAgent           `json:"agents,omitempty"`
	DefaultServiceGroupID string                   `json:"default_service_group_id,omitempty"`
	UpdatedAt             time.Time                `json:"updated_at,omitempty"`
}

// registrySnapshot is an immutable view of the persisted registry. Readers
// take the pointer with a single atomic load and never hold a lock; a
// refresh builds a new snapshot and replaces the pointer.
type registrySnapshot struct {
	reg        *Registry
	loadedAt   time.Time
	generation uint64
}

// Service manages the HubCenter LLM configuration and dispatching.
type Service struct {
	system          store.SystemSettingsRepository
	writeMu         sync.Mutex
	snapshot        atomic.Pointer[registrySnapshot]
	generation      atomic.Uint64
	mutationSeq     atomic.Uint64
	publishMu       sync.Mutex
	refreshGroup    singleflight.Group
	headLocal       string
	headPeers       []string
	adminKeyMu      sync.Mutex
	workBuddyMu     sync.Mutex
	workBuddyLogins map[string]*workBuddyLogin
	qoderMu         sync.Mutex
	qoderLogins     map[string]*qoderLogin
	traeMu          sync.Mutex
	traeLogins      map[string]*traeLogin
	lobsterAIMu     sync.Mutex
	lobsterAILogins map[string]*lobsterAILogin

	oauthOnce      sync.Once
	oauthLogins    *providerauth.LoginManager
	oauthGuard     *providerauth.RefreshGuard
	oauthKeepAlive sync.Once
}

const (
	registryCacheTTL = 30 * time.Second
	// registryStaleWindow is how long an expired snapshot may still be served
	// while a background refresh runs. Past this age a caller waits for a
	// real load so a successful invalidation or expiry cannot pin an old
	// registry indefinitely when storage writes are failing.
	registryStaleWindow = 2 * registryCacheTTL
	registryLoadTimeout = 10 * time.Second
)

func (s *Service) lockRegistryWrite() func() {
	if s == nil {
		return func() {}
	}
	s.writeMu.Lock()
	return s.writeMu.Unlock
}

// NewService creates a new LLM service manager.
func NewService(system store.SystemSettingsRepository) *Service {
	svc := &Service{system: system}
	svc.registerWorkBuddyPersister()
	svc.registerVendorPersisters()
	return svc
}

// LoadRegistry retrieves the current registry from the system settings store.
// The hot path is one atomic pointer load. An expired snapshot is still
// served for up to registryStaleWindow while a singleflight refresh runs in
// the background; only a cold cache or a snapshot older than that window
// blocks on storage. Mutating call sites use loadRegistryForWrite instead.
func (s *Service) LoadRegistry(ctx context.Context) (*Registry, error) {
	snap := s.snapshot.Load()
	if snap != nil {
		age := time.Since(snap.loadedAt)
		if age < registryCacheTTL {
			return snap.reg, nil
		}
		if age < registryStaleWindow {
			s.triggerRegistryRefresh()
			return snap.reg, nil
		}
	}
	return s.refreshRegistry(ctx, snap)
}

// loadRegistryForWrite backs the mutating call sites. It never serves the
// stale-while-revalidate window: a writer must clone a registry as of a
// completed refresh, otherwise a background refresh could publish newer
// state between this writer's stale read and its persist, and that persist
// would clobber the newer changes.
func (s *Service) loadRegistryForWrite(ctx context.Context) (*Registry, error) {
	if snap := s.snapshot.Load(); snap != nil && time.Since(snap.loadedAt) < registryCacheTTL {
		return snap.reg, nil
	}
	loaded, err := s.refreshRegistrySnapshot(ctx)
	if err != nil {
		return nil, err
	}
	return loaded.reg, nil
}

func (s *Service) triggerRegistryRefresh() {
	s.refreshGroup.DoChan("registry", func() (any, error) {
		loadCtx, cancel := context.WithTimeout(context.Background(), registryLoadTimeout)
		defer cancel()
		return s.loadRegistryFromStore(loadCtx)
	})
}

func (s *Service) refreshRegistry(ctx context.Context, stale *registrySnapshot) (*Registry, error) {
	loaded, err := s.refreshRegistrySnapshot(ctx)
	if err == nil {
		return loaded.reg, nil
	}
	if stale != nil && time.Since(stale.loadedAt) < registryStaleWindow {
		return stale.reg, nil
	}
	return nil, err
}

// refreshRegistrySnapshot loads through the singleflight group, returning a
// snapshot another waiter already published if it is fresher than what the
// caller saw.
func (s *Service) refreshRegistrySnapshot(ctx context.Context) (*registrySnapshot, error) {
	v, err, _ := s.refreshGroup.Do("registry", func() (any, error) {
		if cur := s.snapshot.Load(); cur != nil && time.Since(cur.loadedAt) < registryCacheTTL {
			return cur, nil
		}
		// Detach from the first caller's cancellation: every other coalesced
		// waiter shares this load and must not inherit its abort. Values
		// (tenant identity) are preserved, and the timeout bounds the load.
		base := context.Background()
		if ctx != nil {
			base = context.WithoutCancel(ctx)
		}
		loadCtx, cancel := context.WithTimeout(base, registryLoadTimeout)
		defer cancel()
		return s.loadRegistryFromStore(loadCtx)
	})
	if err != nil {
		return nil, err
	}
	return v.(*registrySnapshot), nil
}

func (s *Service) loadRegistryFromStore(ctx context.Context) (*registrySnapshot, error) {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		seq := s.mutationSeq.Load()
		raw, err := s.system.Get(ctx, RegistrySettingKey)
		if err != nil {
			return nil, fmt.Errorf("load llm registry: %w", err)
		}
		reg := &Registry{}
		if raw != "" {
			if err := json.Unmarshal([]byte(raw), reg); err != nil {
				return nil, fmt.Errorf("parse llm registry: %w", err)
			}
		}
		normalizeRegistry(reg)

		// Publishing under publishMu closes the race between a concurrent
		// InvalidateCache/SaveRegistry and this load: if the store changed
		// while we were reading, our snapshot is stale and must not overwrite
		// the newer state.
		s.publishMu.Lock()
		if s.mutationSeq.Load() != seq {
			current := s.snapshot.Load()
			s.publishMu.Unlock()
			if current != nil {
				return current, nil
			}
			lastErr = fmt.Errorf("registry changed while loading")
			continue
		}
		snap := &registrySnapshot{
			reg:        reg,
			loadedAt:   time.Now(),
			generation: s.generation.Add(1),
		}
		s.snapshot.Store(snap)
		s.publishMu.Unlock()
		return snap, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("registry changed while loading")
	}
	return nil, fmt.Errorf("load llm registry: %w", lastErr)
}

// SaveRegistry persists the registry to the system settings store.
func (s *Service) SaveRegistry(ctx context.Context, reg *Registry) error {
	defer s.lockRegistryWrite()()
	return s.persistRegistry(ctx, reg)
}

func (s *Service) persistRegistry(ctx context.Context, reg *Registry) error {
	if s == nil {
		return fmt.Errorf("llm service is required")
	}
	if reg == nil {
		return fmt.Errorf("registry is required")
	}
	toSave := cloneRegistry(reg)
	normalizeRegistry(toSave)
	// A blank key in this save must not erase a key already stored for the
	// same provider and auth kind. Copy and other registry rewrites clone the
	// in-memory row; if that row lost its secret, keep the stored one.
	preserveStoredProviderSecrets(ctx, s.system, toSave)
	toSave.UpdatedAt = time.Now().UTC()
	data, err := json.Marshal(toSave)
	if err != nil {
		return fmt.Errorf("marshal llm registry: %w", err)
	}
	if err := s.system.Set(ctx, RegistrySettingKey, string(data)); err != nil {
		return fmt.Errorf("save llm registry: %w", err)
	}
	s.publishRegistrySnapshot(toSave)
	return nil
}

// publishRegistrySnapshot replaces the live snapshot after a successful save.
// mutationSeq increments first so an in-flight load that read the previous
// value discards its result instead of publishing it over this one.
func (s *Service) publishRegistrySnapshot(reg *Registry) {
	s.publishMu.Lock()
	s.mutationSeq.Add(1)
	s.snapshot.Store(&registrySnapshot{
		reg:        reg,
		loadedAt:   time.Now(),
		generation: s.generation.Add(1),
	})
	s.publishMu.Unlock()
}

// fillProviderSecretFromStore copies the stored API key onto provider when the
// in-memory row lost it. The auth kind must still match, so a vendor switch
// that intentionally drops the old token is left alone.
func (s *Service) fillProviderSecretFromStore(ctx context.Context, provider llmpool.ProviderConfig) llmpool.ProviderConfig {
	if s == nil || strings.TrimSpace(provider.APIKey) != "" {
		return provider
	}
	prev, ok := s.storedProviderByID(ctx, provider.ID)
	if !ok || !sameHopAuthKind(prev.AuthKind, provider.AuthKind) {
		return provider
	}
	if key := strings.TrimSpace(prev.APIKey); key != "" {
		provider.APIKey = key
	}
	return provider
}

func (s *Service) storedProviderByID(ctx context.Context, id string) (llmpool.ProviderConfig, bool) {
	if s == nil || s.system == nil {
		return llmpool.ProviderConfig{}, false
	}
	raw, err := s.system.Get(ctx, RegistrySettingKey)
	if err != nil || strings.TrimSpace(raw) == "" {
		return llmpool.ProviderConfig{}, false
	}
	var prev Registry
	if err := json.Unmarshal([]byte(raw), &prev); err != nil {
		return llmpool.ProviderConfig{}, false
	}
	idx := providerIndex(&prev, id)
	if idx < 0 {
		return llmpool.ProviderConfig{}, false
	}
	return prev.Providers[idx], true
}

// preserveStoredProviderSecrets puts a previously stored API key back when this
// save would replace it with an empty one for the same auth kind.
func preserveStoredProviderSecrets(ctx context.Context, system store.SystemSettingsRepository, next *Registry) {
	if system == nil || next == nil {
		return
	}
	raw, err := system.Get(ctx, RegistrySettingKey)
	if err != nil || strings.TrimSpace(raw) == "" {
		return
	}
	var prev Registry
	if err := json.Unmarshal([]byte(raw), &prev); err != nil {
		return
	}
	byID := make(map[string]llmpool.ProviderConfig, len(prev.Providers))
	for _, provider := range prev.Providers {
		id := strings.ToLower(strings.TrimSpace(provider.ID))
		if id != "" {
			byID[id] = provider
		}
	}
	for i := range next.Providers {
		id := strings.ToLower(strings.TrimSpace(next.Providers[i].ID))
		old, ok := byID[id]
		if !ok || !sameHopAuthKind(old.AuthKind, next.Providers[i].AuthKind) {
			continue
		}
		if strings.TrimSpace(next.Providers[i].APIKey) == "" {
			if key := strings.TrimSpace(old.APIKey); key != "" {
				next.Providers[i].APIKey = key
			}
		}
	}
}

// MutateRegistry clones the current registry, applies fn, and persists only when
// fn reports a change. The write lock is held for the whole load-modify-save so
// callers cannot clobber a concurrent pause.
func (s *Service) MutateRegistry(ctx context.Context, fn func(*Registry) (bool, error)) error {
	if s == nil {
		return fmt.Errorf("llm service is required")
	}
	if fn == nil {
		return fmt.Errorf("registry mutator is required")
	}
	defer s.lockRegistryWrite()()
	reg, err := s.loadRegistryForWrite(ctx)
	if err != nil {
		return err
	}
	next := cloneRegistry(reg)
	changed, err := fn(next)
	if err != nil {
		return err
	}
	if !changed {
		return nil
	}
	return s.persistRegistry(ctx, next)
}

// Default queue wait timeout when a provider has MaxConcurrency > 0 but no
// explicit QueueTimeoutMS. MaxQueueWaiters is intentionally left alone:
// 0 means unlimited waiters in llmpool.ConcurrencyController (do not coerce).
const defaultProviderQueueTimeoutMS = 120000

func cloneRegistry(reg *Registry) *Registry {
	if reg == nil {
		return &Registry{}
	}
	next := *reg
	next.Providers = cloneProviderConfigs(reg.Providers)
	next.ProviderArrays = cloneProviderArrays(reg.ProviderArrays)
	next.ServiceGroups = cloneServiceGroups(reg.ServiceGroups)
	next.Agents = append([]ComputeAgent(nil), reg.Agents...)
	return &next
}

func cloneProviderConfigs(in []llmpool.ProviderConfig) []llmpool.ProviderConfig {
	if in == nil {
		return nil
	}
	out := make([]llmpool.ProviderConfig, len(in))
	for i, p := range in {
		out[i] = p
		out[i].Models = append([]string(nil), p.Models...)
		out[i].CapabilityTags = append([]string(nil), p.CapabilityTags...)
		out[i].AllowedNodeIDs = append([]string(nil), p.AllowedNodeIDs...)
		out[i].CreditMultiplierSchedule = cloneCreditWindows(p.CreditMultiplierSchedule)
		out[i].TokenBankAudiences = append([]llmpool.TokenBankAudience(nil), p.TokenBankAudiences...)
		out[i].TokenBankExtraKeys = append([]string(nil), p.TokenBankExtraKeys...)
		out[i].TokenBankShareWindow.Days = append([]int(nil), p.TokenBankShareWindow.Days...)
		out[i].ServeWindows = cloneShareWindows(p.ServeWindows)
		out[i].ModelMap = cloneStringMap(p.ModelMap)
		out[i].ExtraBody = cloneAnyMap(p.ExtraBody)
		out[i].DropFields = append([]string(nil), p.DropFields...)
		out[i].TokenPricing = p.TokenPricing.Clone()
	}
	return out
}

func cloneStringMap(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func cloneCreditWindows(in []llmpool.CreditMultiplierWindow) []llmpool.CreditMultiplierWindow {
	if in == nil {
		return nil
	}
	out := make([]llmpool.CreditMultiplierWindow, len(in))
	for i, w := range in {
		out[i] = w
		out[i].Days = append([]int(nil), w.Days...)
	}
	return out
}

func cloneShareWindows(in []llmpool.TokenBankShareWindow) []llmpool.TokenBankShareWindow {
	if in == nil {
		return nil
	}
	out := make([]llmpool.TokenBankShareWindow, len(in))
	for i, w := range in {
		out[i] = w
		out[i].Days = append([]int(nil), w.Days...)
	}
	return out
}

func cloneServiceGroups(in []llmpool.ServiceGroup) []llmpool.ServiceGroup {
	if in == nil {
		return nil
	}
	out := make([]llmpool.ServiceGroup, len(in))
	for i, g := range in {
		out[i] = g
		out[i].Routes = append([]llmpool.WorkloadRoute(nil), g.Routes...)
		out[i].ExposedModels = append([]string(nil), g.ExposedModels...)
		out[i].Models = cloneModelConfigs(g.Models)
	}
	return out
}

func cloneModelConfigs(in []llmpool.ModelConfig) []llmpool.ModelConfig {
	if in == nil {
		return nil
	}
	out := make([]llmpool.ModelConfig, len(in))
	for i, m := range in {
		out[i] = m
		out[i].ProviderIDs = append([]string(nil), m.ProviderIDs...)
		out[i].CapabilityTags = append([]string(nil), m.CapabilityTags...)
		out[i].ProviderConfigs = cloneModelProviderConfigs(m.ProviderConfigs)
	}
	return out
}

func cloneModelProviderConfigs(in []llmpool.ModelProviderConfig) []llmpool.ModelProviderConfig {
	if in == nil {
		return nil
	}
	out := make([]llmpool.ModelProviderConfig, len(in))
	for i, pc := range in {
		out[i] = pc
		out[i].CapabilityTags = append([]string(nil), pc.CapabilityTags...)
		// TokenPricing holds presence-aware pointers and a schedule slice; a
		// shallow copy would alias price memory between a write clone and the
		// shared snapshot served to concurrent readers.
		out[i].TokenPricing = pc.TokenPricing.Clone()
	}
	return out
}

func providerIndex(reg *Registry, id string) int {
	id = strings.TrimSpace(id)
	if reg == nil || id == "" {
		return -1
	}
	folded := -1
	for i, p := range reg.Providers {
		got := strings.TrimSpace(p.ID)
		if got == id {
			return i
		}
		if folded < 0 && strings.EqualFold(got, id) {
			folded = i
		}
	}
	return folded
}

func normalizeRegistry(reg *Registry) {
	if reg == nil {
		return
	}
	ensureDefaultComputeAgent(reg)
	for i := range reg.Providers {
		normalizeProviderGatewayLimits(&reg.Providers[i])
		normalizeProviderAccessScope(&reg.Providers[i])
		normalizeProviderAgentType(&reg.Providers[i])
		normalizeProviderAuth(&reg.Providers[i])
		canonicalizeProviderUpstreamOverrides(&reg.Providers[i])
		reg.Providers[i].NormalizeBilling()
	}
	normalizeProviderSequences(reg)
	for i := range reg.ServiceGroups {
		llmpool.EnsureOfficialDynamicTemplate(&reg.ServiceGroups[i])
		normalizeServiceGroupModels(&reg.ServiceGroups[i])
		normalizeServiceGroupAgent(reg, &reg.ServiceGroups[i])
		if !llmpool.IsDynamicKind(reg.ServiceGroups[i].Kind) {
			reg.ServiceGroups[i].Kind = ""
		}
	}
	sanitizeDefaultServiceGroupID(reg)
	normalizeProviderArrays(reg)
}

func catalogServiceGroupID(reg *Registry, id string) string {
	id = strings.TrimSpace(id)
	if reg == nil || id == "" || llmpool.IsHubOfficialServiceGroup(id) || sameServiceGroupID(id, ExternalComputePermissionServiceGroupID) {
		return ""
	}
	for i := range reg.ServiceGroups {
		got := strings.TrimSpace(reg.ServiceGroups[i].ID)
		if got == "" || !strings.EqualFold(got, id) || llmpool.IsHubOfficialServiceGroup(got) {
			continue
		}
		return got
	}
	return ""
}

func sanitizeDefaultServiceGroupID(reg *Registry) {
	if reg == nil {
		return
	}
	reg.DefaultServiceGroupID = catalogServiceGroupID(reg, reg.DefaultServiceGroupID)
}

func (s *Service) SetDefaultServiceGroup(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	return s.MutateRegistry(ctx, func(reg *Registry) (bool, error) {
		if id == "" {
			if strings.TrimSpace(reg.DefaultServiceGroupID) == "" {
				return false, nil
			}
			reg.DefaultServiceGroupID = ""
			return true, nil
		}
		got := catalogServiceGroupID(reg, id)
		if got == "" {
			return false, fmt.Errorf("service group %s not found", id)
		}
		if strings.EqualFold(strings.TrimSpace(reg.DefaultServiceGroupID), got) {
			return false, nil
		}
		reg.DefaultServiceGroupID = got
		return true, nil
	})
}

func normalizeProviderAccessScope(provider *llmpool.ProviderConfig) {
	if provider == nil {
		return
	}
	if strings.TrimSpace(provider.AllowedNodes) != "" {
		provider.AllowedNodeIDs = llmpool.ParseAllowedNodeList(provider.AllowedNodes)
	} else {
		provider.AllowedNodeIDs = llmpool.NormalizeAllowedNodeIDs(provider.AllowedNodeIDs)
	}
	provider.AllowedNodes = ""
}

// normalizeProviderAgentType trims the User-Agent and drops characters that
// cannot appear in an HTTP header field value. Only printable ASCII survives:
// Go would carry bytes above 0x7f, but upstreams routinely reject them. A
// longer value is cut to 128 characters.
func normalizeProviderAgentType(provider *llmpool.ProviderConfig) {
	if provider == nil {
		return
	}
	raw := strings.TrimSpace(provider.AgentType)
	if raw == "" {
		provider.AgentType = ""
		return
	}
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range raw {
		if r < 0x20 || r > 0x7e {
			continue
		}
		b.WriteRune(r)
	}
	out := strings.TrimSpace(b.String())
	runes := []rune(out)
	if len(runes) > 128 {
		out = string(runes[:128])
	}
	provider.AgentType = canonicalProviderAgentType(out)
}

// RequestAgentType is the User-Agent a dial or probe should send. It matches
// what a save would store, so a legacy value still in memory uses the same
// client name as the editor.
func RequestAgentType(raw string) string {
	provider := llmpool.ProviderConfig{AgentType: raw}
	normalizeProviderAgentType(&provider)
	return provider.AgentType
}

// canonicalProviderAgentType maps the editor's default and the legacy client
// names onto the value upstream actually sees. A custom string, including the
// lowercase "opencode" identity, is kept as typed.
func canonicalProviderAgentType(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "openclaw", "__custom__":
		return ""
	case "claude code", "claude-code/2.0.0", "claude code 2.0":
		return "claude code 2.0"
	case "tigerclaw", "qagent":
		return "QAgent"
	case "zcode":
		return "ZCode"
	case "codex":
		return "Codex"
	case "cline":
		return "Cline"
	case "roo code":
		return "Roo Code"
	case "kilo code":
		return "Kilo Code"
	case "cursor":
		return "Cursor"
	case "crush":
		return "Crush"
	case "goose":
		return "Goose"
	case "workbuddy", "codebuddy":
		return workbuddy.UserAgent
	case "qoder":
		return qoder.UserAgent
	case "trae":
		return traeChatUserAgent()
	case "lobsterai", "lobster":
		return lobsterai.UserAgent
	case "opencode":
		// The lowercase spelling is a separate wire identity. Any other
		// capitalization is the OpenCode preset.
		if strings.TrimSpace(raw) == "opencode" {
			return "opencode"
		}
		return "OpenCode"
	default:
		if ua, ok := canonicalVendorUserAgent(strings.TrimSpace(raw)); ok {
			return ua
		}
		return strings.TrimSpace(raw)
	}
}

// traeChatUserAgent is the User-Agent Trae chat and its model catalog send.
// Both realms currently share that client version.
func traeChatUserAgent() string {
	return trae.UserAgentPrefix + trae.CNProfile().ClientVersion
}

// canonicalVendorUserAgent rewrites a numbered build of a vendor client onto
// the User-Agent that client sends now. A custom string that only shares the
// prefix, such as "qoder/my-agent", stays as typed.
func canonicalVendorUserAgent(raw string) (string, bool) {
	lower := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case vendorVersionUA(lower, "workbuddy/", "cli/"):
		return workbuddy.UserAgent, true
	case vendorVersionUA(lower, "cli/", "codebuddy/"):
		return workbuddy.UserAgent, true
	case vendorVersionUA(lower, "qoder/", ""):
		return qoder.UserAgent, true
	case vendorVersionUA(lower, "trae/", ""):
		return traeChatUserAgent(), true
	case vendorVersionUA(lower, "lobsterai/", ""):
		return lobsterai.UserAgent, true
	default:
		return "", false
	}
}

// vendorVersionUA reports a "<prefix><version>" client id, or
// "<prefix><version> <marker><version>" when marker is set.
func vendorVersionUA(lower, prefix, marker string) bool {
	if prefix == "" || !strings.HasPrefix(lower, prefix) {
		return false
	}
	rest := lower[len(prefix):]
	if marker == "" {
		return dottedVersion(rest)
	}
	version, tail, ok := strings.Cut(rest, " ")
	if !ok || !dottedVersion(version) || !strings.HasPrefix(tail, marker) {
		return false
	}
	return dottedVersion(tail[len(marker):])
}

func dottedVersion(value string) bool {
	if value == "" {
		return false
	}
	sawDigit := false
	for i := 0; i < len(value); i++ {
		switch value[i] {
		case '.':
			if !sawDigit || i == len(value)-1 {
				return false
			}
			sawDigit = false
		case '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
			sawDigit = true
		default:
			return false
		}
	}
	return sawDigit
}

func normalizeProviderGatewayLimits(provider *llmpool.ProviderConfig) {
	if provider == nil {
		return
	}
	if provider.MaxConcurrency < 0 {
		provider.MaxConcurrency = 0
	}
	// MaxConcurrency <= 0 remains unlimited (no queue needed).
	if provider.MaxConcurrency <= 0 {
		return
	}
	// Only fill missing queue timeout. MaxQueueWaiters=0 must stay 0 so the
	// concurrency controller keeps an unbounded waiter list.
	if provider.QueueTimeoutMS <= 0 {
		provider.QueueTimeoutMS = defaultProviderQueueTimeoutMS
	}
}

// normalizeProviderServeWindows canonicalizes the provider's dial windows.
// A broken clock is rejected, not dropped: silently dropping a window would
// widen the provider's availability beyond the hours the operator asked for.
func normalizeProviderServeWindows(provider *llmpool.ProviderConfig) error {
	if provider == nil {
		return nil
	}
	windows, ok := llmpool.NormalizeServeWindows(provider.ServeWindows)
	if !ok {
		return fmt.Errorf("serve_windows must use HH:MM clock times (24:00 only as the end of the day) with days 0..6, 0=Sunday")
	}
	provider.ServeWindows = windows
	return nil
}

func normalizeProviderSequences(reg *Registry) {
	if reg == nil || len(reg.Providers) == 0 {
		return
	}
	for _, provider := range reg.Providers {
		if provider.Sequence > 0 {
			return
		}
	}
	for i := range reg.Providers {
		reg.Providers[i].Sequence = i + 1
	}
}

func nextProviderSequence(reg *Registry) int {
	max := 0
	if reg != nil {
		for _, provider := range reg.Providers {
			if provider.Sequence > max {
				max = provider.Sequence
			}
		}
	}
	return max + 1
}

func ensureDefaultComputeAgent(reg *Registry) {
	for i := range reg.Agents {
		if reg.Agents[i].ID == DefaultComputeAgentID {
			if reg.Agents[i].Name == "" {
				reg.Agents[i].Name = DefaultComputeAgentName
			}
			reg.Agents[i].Enabled = true
			return
		}
	}
	now := time.Now().UTC()
	reg.Agents = append([]ComputeAgent{{
		ID:          DefaultComputeAgentID,
		Name:        DefaultComputeAgentName,
		Description: "MaClaw official compute settlement account",
		Enabled:     true,
		CreatedAt:   now,
		UpdatedAt:   now,
	}}, reg.Agents...)
}

func normalizeServiceGroupAgent(reg *Registry, group *llmpool.ServiceGroup) {
	if group == nil {
		return
	}
	group.AccessPolicy = normalizeServiceGroupAccessPolicy(group.AccessPolicy)
	if group.AgentID == "" {
		group.AgentID = DefaultComputeAgentID
	}
	for _, agent := range reg.Agents {
		if agent.ID == group.AgentID {
			group.AgentName = agent.Name
			return
		}
	}
	group.AgentName = group.AgentID
}

func normalizeServiceGroupAccessPolicy(policy string) string {
	switch strings.ToLower(strings.TrimSpace(policy)) {
	case AccessPolicyGrantRequired:
		return AccessPolicyGrantRequired
	default:
		return AccessPolicyFree
	}
}

// RequiresGrantAccessPolicy reports whether a group bills card or grant credits.
func RequiresGrantAccessPolicy(policy string) bool {
	return normalizeServiceGroupAccessPolicy(policy) == AccessPolicyGrantRequired
}

func normalizeServiceGroupModels(group *llmpool.ServiceGroup) {
	if group == nil {
		return
	}
	for i := range group.Models {
		model := &group.Models[i]
		configs := modelProviderConfigs(*model)
		normalized := make([]llmpool.ModelProviderConfig, 0, len(configs))
		providerIDs := make([]string, 0, len(configs))
		seenProviderIDs := map[string]struct{}{}
		for _, pc := range configs {
			providerID := strings.TrimSpace(pc.ProviderID)
			if providerID == "" {
				continue
			}
			pc.ProviderID = providerID
			pc.Model = strings.TrimSpace(pc.Model)
			normalized = append(normalized, pc)
			if _, ok := seenProviderIDs[providerID]; !ok {
				providerIDs = append(providerIDs, providerID)
				seenProviderIDs[providerID] = struct{}{}
			}
		}
		model.ProviderConfigs = normalized
		model.ProviderIDs = providerIDs
		model.Name = strings.TrimSpace(model.Name)
		model.BillingMultiplier = llmpool.CapabilityBillingMultiplier(model.Name, model.BillingMultiplier)
	}
}

func validateServiceGroupProviderRoutes(reg *Registry, group llmpool.ServiceGroup) error {
	for _, model := range group.Models {
		seen := map[string]struct{}{}
		for _, pc := range modelProviderConfigs(model) {
			effective := pc.TokenPricing
			if idx := providerIndex(reg, pc.ProviderID); idx >= 0 {
				effective = llmpool.EffectiveRouteTokenPricing(pc, reg.Providers[idx])
			}
			if err := llmpool.ValidateRouteBilling(pc.BillingMode, effective); err != nil {
				return fmt.Errorf("model %q provider %q: %w", model.Name, pc.ProviderID, err)
			}
			providerID := strings.TrimSpace(pc.ProviderID)
			if providerID == "" {
				continue
			}
			key := providerID + "\x00" + effectiveProviderRouteModel(reg, pc)
			if _, ok := seen[key]; ok {
				modelName := strings.TrimSpace(model.Name)
				if modelName == "" {
					modelName = "auto"
				}
				upstreamModel := strings.TrimSpace(pc.Model)
				if upstreamModel == "" {
					upstreamModel = "(provider default)"
				}
				return fmt.Errorf("duplicate provider route in model %q: provider %q with upstream model %q", modelName, providerID, upstreamModel)
			}
			seen[key] = struct{}{}
		}
	}
	return nil
}

func effectiveProviderRouteModel(reg *Registry, pc llmpool.ModelProviderConfig) string {
	providerID := strings.TrimSpace(pc.ProviderID)
	model := strings.TrimSpace(pc.Model)
	if model != "" {
		return model
	}
	if reg == nil {
		return ""
	}
	for _, provider := range reg.Providers {
		if provider.ID == providerID && len(provider.Models) == 1 {
			return strings.TrimSpace(provider.Models[0])
		}
	}
	return ""
}

func modelProviderConfigs(model llmpool.ModelConfig) []llmpool.ModelProviderConfig {
	if len(model.ProviderConfigs) > 0 {
		return model.ProviderConfigs
	}
	configs := make([]llmpool.ModelProviderConfig, 0, len(model.ProviderIDs))
	for _, providerID := range model.ProviderIDs {
		providerID = strings.TrimSpace(providerID)
		if providerID == "" {
			continue
		}
		configs = append(configs, llmpool.ModelProviderConfig{ProviderID: providerID})
	}
	return configs
}

func findComputeAgent(reg *Registry, id string) *ComputeAgent {
	if id == "" {
		id = DefaultComputeAgentID
	}
	for i := range reg.Agents {
		if reg.Agents[i].ID == id {
			return &reg.Agents[i]
		}
	}
	return nil
}

func normalizeComputeAgentInput(agent *ComputeAgent) error {
	if agent == nil {
		return fmt.Errorf("agent is required")
	}
	agent.ID = strings.TrimSpace(agent.ID)
	agent.Name = strings.TrimSpace(agent.Name)
	agent.Contact = strings.TrimSpace(agent.Contact)
	agent.Settlement = strings.TrimSpace(agent.Settlement)
	agent.Description = strings.TrimSpace(agent.Description)
	if agent.ID == "" || agent.Name == "" {
		return fmt.Errorf("agent id and name are required")
	}
	for _, r := range agent.ID {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			continue
		}
		return fmt.Errorf("agent id can only contain letters, numbers, underscore, and hyphen")
	}
	return nil
}

// ListAgents returns configured upstream compute agents.
func (s *Service) ListAgents(ctx context.Context) ([]ComputeAgent, error) {
	reg, err := s.LoadRegistry(ctx)
	if err != nil {
		return nil, err
	}
	return append([]ComputeAgent(nil), reg.Agents...), nil
}

// AddAgent adds a compute agent.
func (s *Service) AddAgent(ctx context.Context, agent ComputeAgent) error {
	defer s.lockRegistryWrite()()
	reg, err := s.loadRegistryForWrite(ctx)
	if err != nil {
		return err
	}
	if err := normalizeComputeAgentInput(&agent); err != nil {
		return err
	}
	for _, existing := range reg.Agents {
		if existing.ID == agent.ID {
			return fmt.Errorf("agent %s already exists", agent.ID)
		}
	}
	now := time.Now().UTC()
	agent.Enabled = true
	agent.CreatedAt = now
	agent.UpdatedAt = now
	next := cloneRegistry(reg)
	next.Agents = append(next.Agents, agent)
	return s.persistRegistry(ctx, next)
}

// UpdateAgent updates a compute agent.
func (s *Service) UpdateAgent(ctx context.Context, agent ComputeAgent) error {
	defer s.lockRegistryWrite()()
	reg, err := s.loadRegistryForWrite(ctx)
	if err != nil {
		return err
	}
	if err := normalizeComputeAgentInput(&agent); err != nil {
		return err
	}
	for i, existing := range reg.Agents {
		if existing.ID == agent.ID {
			agent.CreatedAt = existing.CreatedAt
			agent.UpdatedAt = time.Now().UTC()
			if agent.ID == DefaultComputeAgentID {
				agent.Enabled = true
			}
			next := cloneRegistry(reg)
			next.Agents[i] = agent
			return s.persistRegistry(ctx, next)
		}
	}
	return fmt.Errorf("agent %s not found", agent.ID)
}

// DeleteAgent removes a compute agent if no service group depends on it.
func (s *Service) DeleteAgent(ctx context.Context, id string) error {
	defer s.lockRegistryWrite()()
	id = strings.TrimSpace(id)
	if id == DefaultComputeAgentID {
		return fmt.Errorf("default agent cannot be deleted")
	}
	reg, err := s.loadRegistryForWrite(ctx)
	if err != nil {
		return err
	}
	for _, group := range reg.ServiceGroups {
		if group.AgentID == id {
			return fmt.Errorf("agent %s is used by service group %s", id, group.ID)
		}
	}
	filtered := make([]ComputeAgent, 0, len(reg.Agents))
	for _, agent := range reg.Agents {
		if agent.ID != id {
			filtered = append(filtered, agent)
		}
	}
	if len(filtered) == len(reg.Agents) {
		return fmt.Errorf("agent %s not found", id)
	}
	next := cloneRegistry(reg)
	next.Agents = filtered
	return s.persistRegistry(ctx, next)
}

// InvalidateCache forces the next LoadRegistry to re-read from storage.
func (s *Service) InvalidateCache() {
	s.publishMu.Lock()
	s.mutationSeq.Add(1)
	s.snapshot.Store(nil)
	s.publishMu.Unlock()
}

// GetSystemSetting reads a raw value from system settings (for payment config etc).
func (s *Service) GetSystemSetting(ctx context.Context, key string) (string, error) {
	return s.system.Get(ctx, key)
}

// SetSystemSetting writes a raw value to system settings.
func (s *Service) SetSystemSetting(ctx context.Context, key, value string) error {
	return s.system.Set(ctx, key, value)
}

// ---------------------------------------------------------------------------
// Provider CRUD
// ---------------------------------------------------------------------------

// validateProviderDefaultBilling checks the provider-wide default token price.
// A provider without pricing is legal (routes then price themselves); a priced
// default must still be a valid paid shape (finite, non-negative, non-zero).
func validateProviderDefaultBilling(provider llmpool.ProviderConfig) error {
	if provider.TokenPricing.HasCreditPricing() {
		return llmpool.ValidateRouteBilling(llmpool.BillingModePaid, provider.TokenPricing)
	}
	return llmpool.ValidateRouteBilling(llmpool.BillingModeFree, provider.TokenPricing)
}

// AddProvider adds a new LLM provider to the registry.
func (s *Service) AddProvider(ctx context.Context, provider llmpool.ProviderConfig) error {
	defer s.lockRegistryWrite()()
	provider.ID = strings.TrimSpace(provider.ID)
	if provider.ID == "" {
		return fmt.Errorf("provider id required")
	}
	if err := validateProviderDefaultBilling(provider); err != nil {
		return err
	}
	reg, err := s.loadRegistryForWrite(ctx)
	if err != nil {
		return err
	}
	if providerIndex(reg, provider.ID) >= 0 {
		return fmt.Errorf("provider %s already exists", provider.ID)
	}
	joinedArrayID, joinErr := canonicalJoinArrayID(reg, provider.ArrayID, provider.ID)
	if joinErr != nil {
		return joinErr
	}
	provider.ArrayID = joinedArrayID
	provider.ArrayIndependent = false
	provider.NormalizeBilling()
	if err := normalizeProviderServeWindows(&provider); err != nil {
		return err
	}
	if provider.Sequence <= 0 {
		provider.Sequence = nextProviderSequence(reg)
	}
	if err := normalizeProviderUpstreamOverrides(&provider); err != nil {
		return err
	}
	next := cloneRegistry(reg)
	next.Providers = append(next.Providers, provider)
	return s.persistRegistry(ctx, next)
}

func mergeUnspecifiedProviderFields(existing, incoming llmpool.ProviderConfig) llmpool.ProviderConfig {
	incoming.ID = existing.ID
	incoming.Paused = existing.Paused
	if incoming.Sequence <= 0 {
		incoming.Sequence = existing.Sequence
	}
	if strings.TrimSpace(incoming.WireAPI) == "" {
		incoming.WireAPI = existing.WireAPI
	}
	// The editor always sends a User-Agent, including "openclaw" for the
	// default. An empty value was omitted by a partial update, so keep the
	// stored identity instead of falling back to openclaw.
	if strings.TrimSpace(incoming.AgentType) == "" {
		incoming.AgentType = existing.AgentType
	}
	if incoming.ResolutionTier == 0 {
		incoming.ResolutionTier = existing.ResolutionTier
	}
	if incoming.MaxQueueWaiters == 0 {
		incoming.MaxQueueWaiters = existing.MaxQueueWaiters
	}
	if incoming.QueueTimeoutMS == 0 {
		incoming.QueueTimeoutMS = existing.QueueTimeoutMS
	}
	if incoming.CircuitBreakerThreshold == 0 {
		incoming.CircuitBreakerThreshold = existing.CircuitBreakerThreshold
	}
	if incoming.CircuitBreakerCooldownMS == 0 {
		incoming.CircuitBreakerCooldownMS = existing.CircuitBreakerCooldownMS
	}
	if incoming.FailureBackoffBaseMS == 0 {
		incoming.FailureBackoffBaseMS = existing.FailureBackoffBaseMS
	}
	if incoming.FailureBackoffMaxMS == 0 {
		incoming.FailureBackoffMaxMS = existing.FailureBackoffMaxMS
	}
	if incoming.AllowedNodeIDs == nil {
		incoming.AllowedNodeIDs = append([]string(nil), existing.AllowedNodeIDs...)
	}
	// serve_windows written by the admin editor and the import API is a plain
	// list. A nil list was omitted by the caller, so keep the stored windows:
	// clearing them must be an explicit [] or the next import would reopen the
	// provider around the clock.
	if incoming.ServeWindows == nil {
		incoming.ServeWindows = cloneShareWindows(existing.ServeWindows)
	}
	if strings.TrimSpace(incoming.ArrayID) == "" {
		incoming.ArrayID = existing.ArrayID
	}
	if incoming.DispatchWeight == 0 {
		incoming.DispatchWeight = existing.DispatchWeight
	}
	if incoming.RequestsPerMinute == 0 {
		incoming.RequestsPerMinute = existing.RequestsPerMinute
	}
	if incoming.RequestsPerDay == 0 {
		incoming.RequestsPerDay = existing.RequestsPerDay
	}
	if incoming.RateLimitCooldownSec == 0 {
		incoming.RateLimitCooldownSec = existing.RateLimitCooldownSec
	}
	if incoming.ModelMap == nil {
		incoming.ModelMap = cloneStringMap(existing.ModelMap)
		retargetModelMap(incoming.ModelMap, existing.Models, incoming.Models)
	}
	// A nil extra body or drop list was omitted. {} and [] clear. An empty
	// priority was omitted, so an explicit "member" is what switches
	// downstream back to the default. Canonicalize after this merge.
	if incoming.ExtraBody == nil {
		incoming.ExtraBody = cloneAnyMap(existing.ExtraBody)
	}
	if strings.TrimSpace(incoming.ExtraBodyPriority) == "" {
		incoming.ExtraBodyPriority = existing.ExtraBodyPriority
	}
	if incoming.DropFields == nil {
		incoming.DropFields = append([]string(nil), existing.DropFields...)
	}
	// The provider editor and array move send the fields on the form. The
	// token-bank snapshot is not among them. A zero incoming value was omitted,
	// so keep the published share. Clearing it would dial a cheap-hour key all
	// day and turn a private share public. An explicit non-zero value still wins.
	if strings.TrimSpace(incoming.TokenBankOwnerUserID) == "" {
		incoming.TokenBankOwnerUserID = existing.TokenBankOwnerUserID
	}
	if strings.TrimSpace(incoming.TokenBankTier) == "" {
		incoming.TokenBankTier = existing.TokenBankTier
	}
	if incoming.TokenBankTierMultiplier == 0 {
		incoming.TokenBankTierMultiplier = existing.TokenBankTierMultiplier
	}
	if strings.TrimSpace(incoming.TokenBankShareDisplayName) == "" {
		incoming.TokenBankShareDisplayName = existing.TokenBankShareDisplayName
	}
	if strings.TrimSpace(incoming.TokenBankVisibility) == "" {
		incoming.TokenBankVisibility = existing.TokenBankVisibility
	}
	if incoming.TokenBankAudiences == nil {
		incoming.TokenBankAudiences = append([]llmpool.TokenBankAudience(nil), existing.TokenBankAudiences...)
	}
	if strings.TrimSpace(incoming.TokenBankCanaryUntil) == "" {
		incoming.TokenBankCanaryUntil = existing.TokenBankCanaryUntil
	}
	if incoming.TokenBankExtraKeys == nil {
		incoming.TokenBankExtraKeys = append([]string(nil), existing.TokenBankExtraKeys...)
	}
	if incoming.TokenBankShareWindow.Always() {
		incoming.TokenBankShareWindow = existing.TokenBankShareWindow
		incoming.TokenBankShareWindow.Days = append([]int(nil), existing.TokenBankShareWindow.Days...)
	}
	if incoming.MaxInputTokensPerRequest == 0 {
		incoming.MaxInputTokensPerRequest = existing.MaxInputTokensPerRequest
	}
	if incoming.MaxOutputTokensPerRequest == 0 {
		incoming.MaxOutputTokensPerRequest = existing.MaxOutputTokensPerRequest
	}
	return mergeVendorAuth(existing, mergeWorkBuddyAuth(existing, incoming))
}

// UpdateProvider updates an existing provider in the registry.
func (s *Service) UpdateProvider(ctx context.Context, provider llmpool.ProviderConfig) error {
	defer s.lockRegistryWrite()()
	if err := validateProviderDefaultBilling(provider); err != nil {
		return err
	}
	reg, err := s.loadRegistryForWrite(ctx)
	if err != nil {
		return err
	}
	idx := providerIndex(reg, provider.ID)
	if idx < 0 {
		return fmt.Errorf("%w: %s", ErrProviderNotFound, provider.ID)
	}
	existing := reg.Providers[idx]
	independent := provider.ArrayIndependent
	provider = mergeUnspecifiedProviderFields(existing, provider)
	provider.NormalizeBilling()
	if err := normalizeProviderServeWindows(&provider); err != nil {
		return err
	}
	if err := normalizeProviderUpstreamOverrides(&provider); err != nil {
		return err
	}
	provider.ArrayIndependent = false
	if independent {
		provider.ArrayID = independentProviderArrayID(reg, existing)
	}
	next := cloneRegistry(reg)
	next.Providers[idx] = provider
	if sameProviderArray(existing, provider) {
		publishProviderBillingToArray(next, provider.ID)
	}
	return s.persistRegistry(ctx, next)
}

// SetProviderPaused pauses or resumes dispatch to a provider without changing
// its credentials or routing configuration.
func (s *Service) SetProviderPaused(ctx context.Context, id string, paused bool) error {
	id = strings.TrimSpace(id)
	if s == nil || id == "" {
		return fmt.Errorf("provider id required")
	}
	defer s.lockRegistryWrite()()
	reg, err := s.loadRegistryForWrite(ctx)
	if err != nil {
		return err
	}
	idx := providerIndex(reg, id)
	if idx < 0 {
		return fmt.Errorf("%w: %s", ErrProviderNotFound, id)
	}
	if reg.Providers[idx].Paused == paused {
		return nil
	}
	next := cloneRegistry(reg)
	next.Providers[idx].Paused = paused
	return s.persistRegistry(ctx, next)
}

// SetProviderSequence sets the dispatch order for a provider. Smaller numbers
// are tried first; paused or failed providers are skipped.
func (s *Service) SetProviderSequence(ctx context.Context, id string, sequence int) error {
	return s.SetProviderSequences(ctx, map[string]int{strings.TrimSpace(id): sequence})
}

// SetProviderSequences applies many dispatch-order updates in one persist so a
// swap or reindex cannot land halfway.
func (s *Service) SetProviderSequences(ctx context.Context, sequences map[string]int) error {
	if len(sequences) == 0 {
		return fmt.Errorf("sequences required")
	}
	return s.MutateRegistry(ctx, func(reg *Registry) (bool, error) {
		changed := false
		for id, sequence := range sequences {
			id = strings.TrimSpace(id)
			if id == "" {
				return false, fmt.Errorf("provider id required")
			}
			if sequence < 1 {
				return false, fmt.Errorf("sequence must be >= 1")
			}
			idx := providerIndex(reg, id)
			if idx < 0 {
				return false, fmt.Errorf("%w: %s", ErrProviderNotFound, id)
			}
			if reg.Providers[idx].Sequence == sequence {
				continue
			}
			reg.Providers[idx].Sequence = sequence
			changed = true
		}
		return changed, nil
	})
}

// ListProviderBilling returns vendor time-of-use policies for configured providers.
func (s *Service) ListProviderBilling(ctx context.Context) []llmpool.ProviderBillingPolicy {
	if s == nil {
		return nil
	}
	reg, err := s.LoadRegistry(ctx)
	if err != nil || reg == nil {
		return nil
	}
	return llmpool.ProviderBillingPolicies(reg.Providers)
}

// DeleteProvider removes a provider from the registry. When the provider is
// still referenced by service groups, prune=false fails with ErrProviderInUse
// and the returned names list the binding groups; prune=true deletes the
// provider and strips its id from every service group's model ProviderIDs and
// ProviderConfigs, returning the names of the groups that were cleaned. The
// provider removal and group cleanup land in a single registry write. Models
// left without any provider are kept intact for the admin to fix.
func (s *Service) DeleteProvider(ctx context.Context, id string, prune bool) ([]string, error) {
	defer s.lockRegistryWrite()()
	reg, err := s.loadRegistryForWrite(ctx)
	if err != nil {
		return nil, err
	}
	idx := providerIndex(reg, id)
	if idx < 0 {
		return nil, fmt.Errorf("%w: %s", ErrProviderNotFound, strings.TrimSpace(id))
	}
	id = strings.TrimSpace(reg.Providers[idx].ID)
	arrayID := canonicalProviderArrayID(reg.Providers[idx])
	// A platform-owned array stays after its last member leaves. Dropping it
	// here would delete the array through the member endpoint.
	siblings := providerArraySiblingCount(reg, id)
	protected := providerArrayProtected(findProviderArray(reg, arrayID))
	if siblings > 0 || protected {
		filtered := make([]llmpool.ProviderConfig, 0, len(reg.Providers)-1)
		filtered = append(filtered, reg.Providers[:idx]...)
		filtered = append(filtered, reg.Providers[idx+1:]...)
		next := cloneRegistry(reg)
		next.Providers = filtered
		retargetProviderRoutes(next, id, arrayID)
		// A tier array stays on a model only while a remaining member can
		// answer it. Other members of the same array do not keep a model
		// this provider alone served.
		if IsTokenBankArray(arrayID) {
			pruneTokenBankArrayRoutes(next)
		}
		if err := s.persistRegistry(ctx, next); err != nil {
			return nil, err
		}
		return nil, nil
	}

	routeIDs := providerDeleteRouteIDs(reg, reg.Providers[idx])
	var referenced []llmpool.ServiceGroup
	for _, g := range reg.ServiceGroups {
		if groupReferencesRouteIDs(g, routeIDs) {
			referenced = append(referenced, g)
		}
	}
	if len(referenced) > 0 && !prune {
		return serviceGroupNames(referenced), fmt.Errorf("%w: %s", ErrProviderInUse, id)
	}

	filtered := make([]llmpool.ProviderConfig, 0, len(reg.Providers)-1)
	filtered = append(filtered, reg.Providers[:idx]...)
	filtered = append(filtered, reg.Providers[idx+1:]...)
	next := cloneRegistry(reg)
	next.Providers = filtered
	next.ProviderArrays = withoutProviderArray(next.ProviderArrays, canonicalProviderArrayID(reg.Providers[idx]))
	var pruned []string
	if prune {
		pruned = pruneProviderRouteIDs(next, routeIDs)
	}
	if err := s.persistRegistry(ctx, next); err != nil {
		return nil, err
	}
	return pruned, nil
}

// ProviderReferences returns the service groups that reference the provider in
// any model's ProviderIDs or ProviderConfigs. Returned groups are deep copies
// so callers cannot mutate the cached registry.
func (s *Service) ProviderReferences(ctx context.Context, id string) ([]llmpool.ServiceGroup, error) {
	reg, err := s.LoadRegistry(ctx)
	if err != nil {
		return nil, err
	}
	id = strings.TrimSpace(id)
	routeIDs := []string{id}
	if idx := providerIndex(reg, id); idx >= 0 && providerArraySiblingCount(reg, id) == 0 {
		routeIDs = providerDeleteRouteIDs(reg, reg.Providers[idx])
	}
	var matched []llmpool.ServiceGroup
	for _, g := range reg.ServiceGroups {
		if groupReferencesRouteIDs(g, routeIDs) {
			matched = append(matched, g)
		}
	}
	return cloneServiceGroups(matched), nil
}

func groupReferencesRouteIDs(g llmpool.ServiceGroup, ids []string) bool {
	for _, id := range ids {
		if groupReferencesProvider(g, strings.TrimSpace(id)) {
			return true
		}
	}
	return false
}

func pruneProviderRouteIDs(reg *Registry, ids []string) []string {
	var pruned []string
	seen := map[string]struct{}{}
	for _, id := range ids {
		for _, name := range pruneProviderFromGroups(reg, strings.TrimSpace(id)) {
			if _, ok := seen[name]; ok {
				continue
			}
			seen[name] = struct{}{}
			pruned = append(pruned, name)
		}
	}
	return pruned
}

// groupReferencesProvider reports whether the provider id appears in any of
// the group's model ProviderIDs or ProviderConfigs.
func groupReferencesProvider(g llmpool.ServiceGroup, id string) bool {
	if id == "" {
		return false
	}
	for _, m := range g.Models {
		for _, pid := range m.ProviderIDs {
			if strings.TrimSpace(pid) == id {
				return true
			}
		}
		for _, pc := range m.ProviderConfigs {
			if strings.TrimSpace(pc.ProviderID) == id {
				return true
			}
		}
	}
	return false
}

// pruneProviderFromGroups strips providerID from every service group's model
// ProviderIDs and ProviderConfigs in reg. Models left without any provider are
// kept intact for the admin to fix. Returns the names of groups that
// referenced the provider.
func pruneProviderFromGroups(reg *Registry, providerID string) []string {
	var pruned []string
	for i := range reg.ServiceGroups {
		g := &reg.ServiceGroups[i]
		changed := false
		for j := range g.Models {
			model := &g.Models[j]
			ids := make([]string, 0, len(model.ProviderIDs))
			for _, pid := range model.ProviderIDs {
				if strings.TrimSpace(pid) == providerID {
					changed = true
					continue
				}
				ids = append(ids, pid)
			}
			configs := make([]llmpool.ModelProviderConfig, 0, len(model.ProviderConfigs))
			for _, pc := range model.ProviderConfigs {
				if strings.TrimSpace(pc.ProviderID) == providerID {
					changed = true
					continue
				}
				configs = append(configs, pc)
			}
			if changed {
				model.ProviderIDs = ids
				model.ProviderConfigs = configs
			}
		}
		if changed {
			pruned = append(pruned, serviceGroupDisplayName(*g))
		}
	}
	return pruned
}

func serviceGroupNames(groups []llmpool.ServiceGroup) []string {
	names := make([]string, 0, len(groups))
	for _, g := range groups {
		names = append(names, serviceGroupDisplayName(g))
	}
	return names
}

func serviceGroupDisplayName(g llmpool.ServiceGroup) string {
	if name := strings.TrimSpace(g.Name); name != "" {
		return name
	}
	return strings.TrimSpace(g.ID)
}

// GetProvider returns a provider by ID. The provider is a deep copy: callers
// cannot mutate the cached registry through the returned slices or maps.
func (s *Service) GetProvider(ctx context.Context, id string) (*llmpool.ProviderConfig, error) {
	reg, err := s.LoadRegistry(ctx)
	if err != nil {
		return nil, err
	}
	idx := providerIndex(reg, id)
	if idx < 0 {
		return nil, nil
	}
	clones := cloneProviderConfigs(reg.Providers[idx : idx+1])
	return &clones[0], nil
}

// ProviderChatTestTarget resolves a saved provider or array id to the member
// and upstream model a status test should dial. routeModel is the name written
// on the service-group route. logicalModel is the client model, such as auto
// or official-high. Those names select a price. They are not upstream model ids.
// When both are empty, requestedModel is the provider Test Status selection.
// A nil provider and a nil error means the id is not a provider or an array.
// The walk uses the same member class production would dial, then keeps the
// first candidate whose resolved name is a concrete model. It dials once.
func (s *Service) ProviderChatTestTarget(ctx context.Context, providerID, routeModel, logicalModel, requestedModel string) (*llmpool.ProviderConfig, string, error) {
	if s == nil {
		return nil, "", fmt.Errorf("llm service is required")
	}
	reg, err := s.LoadRegistry(ctx)
	if err != nil {
		return nil, "", err
	}
	preferArray := strings.TrimSpace(routeModel) != "" || strings.TrimSpace(logicalModel) != ""
	filterModel := providerChatTestFilterModel(routeModel, logicalModel, requestedModel)
	candidates := providerChatTestCandidates(reg, providerID, preferArray, filterModel)
	var first *llmpool.ProviderConfig
	for _, member := range candidates {
		if member == nil {
			continue
		}
		cloned := cloneProviderConfigs([]llmpool.ProviderConfig{*member})
		existing := &cloned[0]
		if first == nil {
			first = existing
		}
		model := chatTestUpstreamModel(existing, routeModel, logicalModel, requestedModel)
		if model == "" || isBillingBandName(model) {
			continue
		}
		return existing, model, nil
	}
	if first == nil {
		return nil, "", nil
	}
	return first, "", ErrNoUpstreamTestModel
}

// ---------------------------------------------------------------------------
// Service Group CRUD
// ---------------------------------------------------------------------------

// AddServiceGroup adds a new service group.
func (s *Service) AddServiceGroup(ctx context.Context, group llmpool.ServiceGroup) error {
	defer s.lockRegistryWrite()()
	if group.ID == ExternalComputePermissionServiceGroupID {
		return fmt.Errorf("service group id %s is reserved", group.ID)
	}
	reg, err := s.loadRegistryForWrite(ctx)
	if err != nil {
		return err
	}
	if group.AgentID == "" {
		group.AgentID = DefaultComputeAgentID
	}
	llmpool.EnsureOfficialDynamicTemplate(&group)
	normalizeServiceGroupModels(&group)
	if err := validateServiceGroupProviderRoutes(reg, group); err != nil {
		return err
	}
	if err := llmpool.ValidateDynamicServiceGroup(&group); err != nil {
		return err
	}
	if findComputeAgent(reg, group.AgentID) == nil {
		return fmt.Errorf("agent %s not found", group.AgentID)
	}
	normalizeServiceGroupAgent(reg, &group)
	for _, g := range reg.ServiceGroups {
		if g.ID == group.ID {
			return fmt.Errorf("service group %s already exists", group.ID)
		}
	}
	next := cloneRegistry(reg)
	next.ServiceGroups = append(next.ServiceGroups, group)
	return s.persistRegistry(ctx, next)
}

// UpdateServiceGroup updates an existing service group.
func (s *Service) UpdateServiceGroup(ctx context.Context, group llmpool.ServiceGroup) error {
	defer s.lockRegistryWrite()()
	if group.ID == ExternalComputePermissionServiceGroupID {
		return fmt.Errorf("service group id %s is reserved", group.ID)
	}
	reg, err := s.loadRegistryForWrite(ctx)
	if err != nil {
		return err
	}
	if group.AgentID == "" {
		group.AgentID = DefaultComputeAgentID
	}
	llmpool.EnsureOfficialDynamicTemplate(&group)
	normalizeServiceGroupModels(&group)
	if err := validateServiceGroupProviderRoutes(reg, group); err != nil {
		return err
	}
	if err := llmpool.ValidateDynamicServiceGroup(&group); err != nil {
		return err
	}
	if findComputeAgent(reg, group.AgentID) == nil {
		return fmt.Errorf("agent %s not found", group.AgentID)
	}
	normalizeServiceGroupAgent(reg, &group)
	idx := -1
	for i, g := range reg.ServiceGroups {
		if g.ID == group.ID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return fmt.Errorf("service group %s not found", group.ID)
	}
	next := cloneRegistry(reg)
	next.ServiceGroups[idx] = group
	return s.persistRegistry(ctx, next)
}

// DeleteServiceGroup removes a service group.
func (s *Service) DeleteServiceGroup(ctx context.Context, id string) error {
	if llmpool.IsOfficialConventionGroupID(id) {
		return fmt.Errorf("MaClaw official group %s is system-generated and cannot be deleted", llmpool.OfficialGroupID)
	}
	defer s.lockRegistryWrite()()
	reg, err := s.loadRegistryForWrite(ctx)
	if err != nil {
		return err
	}
	filtered := make([]llmpool.ServiceGroup, 0, len(reg.ServiceGroups))
	for _, g := range reg.ServiceGroups {
		if g.ID != id {
			filtered = append(filtered, g)
		}
	}
	if len(filtered) == len(reg.ServiceGroups) {
		return fmt.Errorf("service group %s not found", id)
	}
	if def := catalogServiceGroupID(reg, reg.DefaultServiceGroupID); def != "" && strings.EqualFold(def, strings.TrimSpace(id)) {
		return fmt.Errorf("set another default service group before deleting %s", id)
	}
	next := cloneRegistry(reg)
	next.ServiceGroups = filtered
	return s.persistRegistry(ctx, next)
}

// FindServiceGroupForModel searches all service groups for a model and returns
// the matching group + model dispatch info for provider ordering. The group is
// a deep copy so callers cannot mutate the cached registry through it.
func (s *Service) FindServiceGroupForModel(ctx context.Context, serviceGroupID, modelName string) (*llmpool.ServiceGroup, *llmpool.DispatchModel, error) {
	reg, err := s.LoadRegistry(ctx)
	if err != nil {
		return nil, nil, err
	}
	for i, group := range reg.ServiceGroups {
		if serviceGroupID != "" && group.ID != serviceGroupID {
			continue
		}
		for j, model := range group.Models {
			if model.Name != modelName && modelName != "" {
				continue
			}
			cloned := cloneServiceGroups(reg.ServiceGroups[i : i+1])[0]
			return &cloned, buildDispatchModel(reg, &cloned.Models[j]), nil
		}
	}
	return nil, nil, fmt.Errorf("model %q not found in service group %q", modelName, serviceGroupID)
}

// ListAvailableModels returns all models across all service groups.
func (s *Service) ListAvailableModels(ctx context.Context) ([]string, error) {
	reg, err := s.LoadRegistry(ctx)
	if err != nil {
		return nil, err
	}
	seen := map[string]struct{}{}
	var models []string
	for _, group := range reg.ServiceGroups {
		for _, model := range group.Models {
			if _, ok := seen[model.Name]; !ok {
				seen[model.Name] = struct{}{}
				models = append(models, model.Name)
			}
		}
	}
	return models, nil
}

// ---------------------------------------------------------------------------
// internal helpers
// ---------------------------------------------------------------------------

func buildDispatchModel(reg *Registry, model *llmpool.ModelConfig) *llmpool.DispatchModel {
	dm := &llmpool.DispatchModel{
		Name:                      model.Name,
		CapabilityTags:            model.CapabilityTags,
		Priority:                  model.Priority,
		ResolutionTier:            model.ResolutionTier,
		CreditMultiplier:          model.CreditMultiplier,
		ProviderCapabilityTags:    map[string][]string{},
		ProviderPriorities:        map[string]int{},
		ProviderResolutionTiers:   map[string]int{},
		ProviderCreditMultipliers: map[string]float64{},
	}
	for _, pc := range modelProviderConfigs(*model) {
		providerID := strings.TrimSpace(pc.ProviderID)
		upstreamModel := strings.TrimSpace(pc.Model)
		if providerID == "" {
			continue
		}
		dm.ProviderIDs = append(dm.ProviderIDs, providerID)
		providerTags := routeProviderCapabilityTags(reg, providerID)
		tags := effectiveMemberCapabilityTags(model.CapabilityTags, providerTags, pc.CapabilityTags)
		dm.ProviderRoutes = append(dm.ProviderRoutes, llmpool.DispatchProviderRoute{
			ProviderID:       providerID,
			Model:            upstreamModel,
			CapabilityTags:   tags,
			Priority:         pc.Priority,
			ResolutionTier:   pc.ResolutionTier,
			CreditMultiplier: pc.CreditMultiplier,
			OriginalIndex:    len(dm.ProviderRoutes),
		})
		if len(tags) > 0 {
			dm.ProviderCapabilityTags[providerID] = tags
		}
		if pc.Priority != 0 {
			dm.ProviderPriorities[providerID] = pc.Priority
		}
		if pc.ResolutionTier != 0 {
			dm.ProviderResolutionTiers[providerID] = pc.ResolutionTier
		}
		if pc.CreditMultiplier > 0 {
			dm.ProviderCreditMultipliers[providerID] = pc.CreditMultiplier
		}
	}
	return dm
}

// groupWithMemberCapabilityTags returns a group whose empty route tag lists
// include the provider editor tags. Classification reads that copy and does
// not write it back. Route lists that are already set stay as written.
// Official tiers have one model per band, and that model still needs the
// member tags so an image can leave a band whose members cannot see.
func groupWithMemberCapabilityTags(reg *Registry, group *llmpool.ServiceGroup) *llmpool.ServiceGroup {
	if reg == nil || group == nil || !llmpool.IsDynamicKind(group.Kind) {
		return group
	}
	var cloned []llmpool.ModelConfig
	for i := range group.Models {
		configs := modelProviderConfigs(group.Models[i])
		var next []llmpool.ModelProviderConfig
		for j := range configs {
			if len(configs[j].CapabilityTags) > 0 {
				continue
			}
			providerTags := routeProviderCapabilityTags(reg, configs[j].ProviderID)
			if len(providerTags) == 0 {
				continue
			}
			if next == nil {
				next = append([]llmpool.ModelProviderConfig(nil), configs...)
			}
			next[j].CapabilityTags = providerTags
		}
		if next == nil {
			continue
		}
		if cloned == nil {
			cloned = append([]llmpool.ModelConfig(nil), group.Models...)
		}
		cloned[i].ProviderConfigs = next
	}
	if cloned == nil {
		return group
	}
	out := *group
	out.Models = cloned
	return &out
}
