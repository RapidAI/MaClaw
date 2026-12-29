package llmservice

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	corellm "github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/RapidAI/CodeClaw/corelib/llmpool"
)

// ---------------------------------------------------------------------------
// Built-in MaClaw Official constants
// ---------------------------------------------------------------------------

const (
	MaClawOfficialProviderID       = "maclaw_official"
	MaClawOfficialProviderName     = "MaClaw 官方"
	MaClawOfficialServiceGroupID   = llmpool.HubOfficialServiceGroupID
	MaClawOfficialServiceGroupName = "MaClaw 官方服务组"
	// MaClawOfficialServiceGroupDesc is the seed description AND the guard
	// string in isDefaultMaClawOfficialServiceGroup — one literal, two uses.
	// hub/web/admin/builtin-group-names.js localizes it at render time and its
	// sync test pins the spelling against this constant.
	MaClawOfficialServiceGroupDesc = "MaClaw 官方 LLM 服务，通过 HubCenter 提供算力"
)

// IsBuiltinProvider returns true for the MaClaw Official provider that routes
// through HubCenter instead of the local provider registry.
func IsBuiltinProvider(id string) bool {
	return strings.EqualFold(strings.TrimSpace(id), MaClawOfficialProviderID)
}

// HasBuiltinProviderRoute returns true if the registry contains at least one
// model service group with a model routed through a built-in provider.
// This is the single authoritative check for "built-in LLM service is configured
// in this registry" — used by both the admin API (service_available field) and
// any future readiness/health checks.
func HasBuiltinProviderRoute(reg *Registry) bool {
	if reg == nil {
		return false
	}
	for i := range reg.ModelServiceGroups {
		for j := range reg.ModelServiceGroups[i].Models {
			for _, pid := range reg.ModelServiceGroups[i].Models[j].ProviderIDs {
				if IsBuiltinProvider(pid) {
					return true
				}
			}
		}
	}
	return false
}

// IsBuiltinServiceGroup returns true for the default MaClaw Official service
// group. The group still follows normal service-group billing/access rules.
func IsBuiltinServiceGroup(id string) bool {
	return llmpool.IsHubOfficialServiceGroup(id)
}

// ---------------------------------------------------------------------------
// MaClaw Official Provider — forwards LLM requests to HubCenter
// ---------------------------------------------------------------------------

// MaClawProviderConfig holds the connection details for the MaClaw Official provider.
type MaClawProviderConfig struct {
	HubCenterURL string // bound HubCenter node URL
	HubID        string // this Hub's ID
	TenantID     string // current tenant
	MachineToken string // Hub's machine token for auth
	TimeoutSec   int    // upstream request timeout in seconds (default 600, min 300)
}

// MaClawProviderClient forwards LLM requests to HubCenter's LLM proxy.
type MaClawProviderClient struct {
	Config     MaClawProviderConfig
	HTTPClient *http.Client

	mu                 sync.RWMutex
	boundURL           string                        // preferred HubCenter URL for unpinned tenants
	candidateURLs      []string                      // ordered HubCenter failover candidates
	tenantBound        map[string]tenantPin          // tenantID -> owner HubCenter URL
	nodeURLs           map[string]string             // nodeID -> HubCenter URL
	ownerCooldown      map[string]time.Time          // owner URL -> pool-unhealthy skip expiry
	ownerExcluded      map[string]time.Time          // owner URL -> unreachable exclusion expiry
	ownerGateway       map[string]time.Time          // owner URL -> proxy 502/504 skip expiry
	ownerRelease       map[string]*ownerReleaseState // owner URL -> binding release state
	failureCount       int
	lastFailureAt      time.Time
	refreshCredentials func() (hubID, hubSecret string) // lazy refresh after registration
	requestGzipTargets sync.Map                        // normalized HubCenter URL -> struct{}
	stopCh             chan struct{}
	closeOnce          sync.Once
}

type tenantPin struct {
	URL      string
	PinnedAt time.Time
}

type ownerReleaseState struct {
	failTimes     []time.Time
	lastReleaseAt time.Time
	releasing     bool
}

const (
	officialTenantBoundCode    = "TENANT_BOUND_TO_NODE"
	officialRedirectNodeHeader = "X-MaClaw-Redirect-Node"
	officialRedirectURLHeader  = "X-MaClaw-Redirect-URL"
)

// officialTenantPinTTL matches HubCenter's LLM node binding lease.
var officialTenantPinTTL = 10 * time.Minute

// officialOwnerCooldown skips a just-failed owner so the next request
// does not wait out the full upstream timeout on a dead node.
var officialOwnerCooldown = 30 * time.Second

// officialNodeExcludeTTL is the sliding pool-exclusion duration for an owner
// node that just proved unreachable; every failure refreshes it.
var officialNodeExcludeTTL = 5 * time.Minute

// officialGatewayCooldown skips a HubCenter node whose reverse proxy returned
// a non-JSON 502/503/504. The node stays dialable after the window, and a
// successful chat clears it sooner. It is not an unreachable exclusion: the
// quality endpoint can still be healthy while the proxy cut the chat headers.
var officialGatewayCooldown = 2 * time.Minute

var officialOwnerReleaseThreshold = 3 // failures inside the window that trigger a binding release

var officialOwnerReleaseWindow = 10 * time.Minute

var officialOwnerReleaseCooldown = 5 * time.Minute // min interval between release attempts for one owner

// officialNodeRecoverProbeInterval is how often the background loop probes
// excluded owner nodes and re-admits the ones that recovered.
var officialNodeRecoverProbeInterval = 30 * time.Second

// officialOwnerProbeTimeout bounds the cheap reachability check before a
// 409 redirect hops to the bound owner. The real LLM POST still uses the
// full official timeout so healthy thinking responses are not cut short.
var officialOwnerProbeTimeout = 3 * time.Second

// officialAdminRequestTimeout bounds HubCenter GETs that must not inherit
// the 600s official LLM timeout (authorization and class-head pulls).
var officialAdminRequestTimeout = 10 * time.Second

const maxOfficialHubCenterAttempts = 8

// NewMaClawProviderClient creates a new MaClaw Official provider client.
func NewMaClawProviderClient(cfg MaClawProviderConfig) *MaClawProviderClient {
	// Default upstream timeout: 600s. DeepSeek V4 Flash thinking mode can spend
	// 60-180s in reasoning before producing any output; complex tasks need more.
	// Minimum recommended: 300s. Configurable via MaClawProviderConfig.TimeoutSec.
	timeout := 600
	if cfg.TimeoutSec > 0 {
		timeout = cfg.TimeoutSec
		if timeout < 300 {
			timeout = 300 // enforce minimum
		}
	}
	transport := newOfficialHubCenterTransport(defaultOfficialResponseHeaderTimeout)
	client := &http.Client{
		Timeout:   time.Duration(timeout) * time.Second,
		Transport: transport,
	}
	c := &MaClawProviderClient{
		Config:        cfg,
		HTTPClient:    client,
		boundURL:      cfg.HubCenterURL,
		candidateURLs: normalizeHubCenterURLs([]string{cfg.HubCenterURL}),
		tenantBound:   map[string]tenantPin{},
		nodeURLs:      map[string]string{},
		ownerCooldown: map[string]time.Time{},
		ownerExcluded: map[string]time.Time{},
		ownerGateway:  map[string]time.Time{},
		ownerRelease:  map[string]*ownerReleaseState{},
		stopCh:        make(chan struct{}),
	}
	interval := officialNodeRecoverProbeInterval
	if interval <= 0 {
		interval = 30 * time.Second
	}
	go c.recoverProbeLoop(interval)
	return c
}

// Close stops the background recovery probe loop. The client is process-lifetime
// in production; Close exists so tests do not leak goroutines.
func (c *MaClawProviderClient) Close() error {
	if c == nil {
		return nil
	}
	c.closeOnce.Do(func() {
		close(c.stopCh)
		c.mu.RLock()
		httpClient := c.HTTPClient
		c.mu.RUnlock()
		if httpClient != nil {
			if transport, ok := httpClient.Transport.(*http.Transport); ok && transport != nil && transport != defaultOfficialHubCenterTransport {
				if derived, loaded := officialStreamTransportCache.LoadAndDelete(transport); loaded {
					if dt, ok := derived.(*http.Transport); ok && dt != nil {
						dt.CloseIdleConnections()
					}
				}
				if derived, loaded := officialNonStreamTransportCache.LoadAndDelete(transport); loaded {
					if dt, ok := derived.(*http.Transport); ok && dt != nil {
						dt.CloseIdleConnections()
					}
				}
			}
		}
	})
	return nil
}

// recoverProbeLoop periodically re-probes excluded owner nodes and re-admits
// the ones that are reachable again, so a revived node does not stay out of
// the candidate pool until its sliding exclusion TTL expires. The interval is
// captured at construction so tests can adjust the package var safely.
func (c *MaClawProviderClient) recoverProbeLoop(interval time.Duration) {
	for {
		timer := time.NewTimer(interval)
		select {
		case <-c.stopCh:
			timer.Stop()
			return
		case <-timer.C:
		}
		c.probeExcludedOwners()
	}
}

// probeExcludedOwners snapshots the still-excluded owner nodes under the lock
// (no network I/O while locked) and probes each one outside the lock. A
// reachable node is re-admitted: its exclusion entry and accumulated release
// failure times are cleared. Unreachable nodes are left alone; the normal
// failure paths keep refreshing their exclusion. Nodes skipped only by the
// short pool-unhealthy cooldown are not probed here: reachability says nothing
// about pool health, and re-admitting them would defeat the soft skip.
func (c *MaClawProviderClient) probeExcludedOwners() {
	now := time.Now()
	// Purge residue first: expired exclusion/cooldown entries are only lazily
	// deleted when queried, so a node that left the candidate set would
	// otherwise linger in these maps (and in ownerRelease) forever.
	c.mu.Lock()
	for key, expiresAt := range c.ownerExcluded {
		if !expiresAt.IsZero() && !now.Before(expiresAt) {
			delete(c.ownerExcluded, key)
		}
	}
	for key, expiresAt := range c.ownerCooldown {
		if !expiresAt.IsZero() && !now.Before(expiresAt) {
			delete(c.ownerCooldown, key)
		}
	}
	for key, st := range c.ownerRelease {
		if st == nil || st.releasing || len(st.failTimes) != 0 || !st.lastReleaseAt.IsZero() {
			continue // in flight, still counting toward a threshold, or release history worth keeping
		}
		if _, ok := c.ownerExcluded[key]; ok {
			continue
		}
		if _, ok := c.ownerCooldown[key]; ok {
			continue
		}
		delete(c.ownerRelease, key)
	}
	c.mu.Unlock()
	c.mu.RLock()
	excluded := make([]string, 0, len(c.ownerExcluded))
	expiry := make(map[string]time.Time, len(c.ownerExcluded))
	for key, expiresAt := range c.ownerExcluded {
		if expiresAt.IsZero() || now.Before(expiresAt) {
			excluded = append(excluded, key)
			expiry[key] = expiresAt
		}
	}
	c.mu.RUnlock()
	for _, key := range excluded {
		if err := c.probeHubCenterReachable(context.Background(), key); err != nil {
			continue
		}
		// /api/client/quality stays green while nginx is still cutting chat
		// headers. Re-admit only after the chat route itself returns headers.
		if err := c.probeHubCenterChatHeaders(context.Background(), key); err != nil {
			log.Printf("[maclaw-provider] excluded hubcenter node %s answered quality but chat headers failed: %v", key, err)
			continue
		}
		c.mu.Lock()
		// Re-admit only when no failure refreshed the exclusion while we were
		// probing; deleting a freshly renewed entry would put a node that just
		// died again straight back into the candidate pool.
		if cur, ok := c.ownerExcluded[key]; !ok || cur.After(expiry[key]) {
			c.mu.Unlock()
			continue
		}
		delete(c.ownerExcluded, key)
		if st := c.ownerRelease[key]; st != nil {
			st.failTimes = nil
		}
		c.mu.Unlock()
		log.Printf("[maclaw-provider] excluded hubcenter node %s recovered; re-admitted to candidate pool", key)
	}
}

// ConfigSnapshot returns a copy of the provider config under the client lock.
func (c *MaClawProviderClient) ConfigSnapshot() MaClawProviderConfig {
	if c == nil {
		return MaClawProviderConfig{}
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.Config
}

// UpdateTimeout updates the HTTP client timeout at runtime (e.g. when admin saves settings).
// Replaces the HTTP client instance to avoid data races on the Timeout field.
func (c *MaClawProviderClient) UpdateTimeout(timeoutSec int) {
	if c == nil {
		return
	}
	if timeoutSec < 300 {
		timeoutSec = 300
	}
	c.mu.Lock()
	c.Config.TimeoutSec = timeoutSec
	var transport http.RoundTripper
	if c.HTTPClient != nil && c.HTTPClient.Transport != nil {
		transport = c.HTTPClient.Transport
	} else {
		transport = newOfficialHubCenterTransport(defaultOfficialResponseHeaderTimeout)
	}
	c.HTTPClient = &http.Client{
		Timeout:   time.Duration(timeoutSec) * time.Second,
		Transport: transport,
	}
	c.mu.Unlock()
}

func (c *MaClawProviderClient) ensureCredentials() (hubID, token string) {
	c.mu.RLock()
	hubID = c.Config.HubID
	token = c.Config.MachineToken
	refresh := c.refreshCredentials
	c.mu.RUnlock()

	if hubID != "" && token != "" {
		return hubID, token
	}
	if refresh == nil {
		return hubID, token
	}

	newID, newToken := refresh()
	if newID == "" || newToken == "" {
		return hubID, token
	}

	c.mu.Lock()
	c.Config.HubID = newID
	c.Config.MachineToken = newToken
	c.mu.Unlock()
	return newID, newToken
}

// OfficialForwardResult is a HubCenter proxy response plus billing metadata.
type OfficialForwardResult struct {
	Body             []byte
	StatusCode       int
	Header           http.Header
	CreditMultiplier float64
	ProviderID       string
	// NoUpstreamDispatch is true only when this client can prove it did not
	// send the quoted request to HubCenter. Hub uses it to release a sent
	// admission reservation without weakening protection for network-ambiguous
	// failures after http.Client.Do has begun.
	NoUpstreamDispatch bool
}

// OfficialPricingQuote is HubCenter's short-lived commitment to one concrete
// provider route and one resolved directional price. Token is transport-only:
// callers must never store it in a billing ledger or expose it to users.
type OfficialPricingQuote struct {
	Token                string                       `json:"token"`
	ProviderID           string                       `json:"provider_id"`
	UpstreamModel        string                       `json:"upstream_model"`
	ServiceGroupID       string                       `json:"service_group_id,omitempty"`
	Pricing              llmpool.ResolvedTokenPricing `json:"pricing"`
	PricingSource        string                       `json:"pricing_source,omitempty"`
	ProviderMultiplier   float64                      `json:"provider_multiplier"`
	CapabilityMultiplier float64                      `json:"capability_multiplier,omitempty"`
	ExpiresAt            time.Time                    `json:"expires_at"`
	targetURL            string
	bodyReuse            bool
	quotedDigest         string
	quotedBody           []byte
}

// QuotedBody returns the exact JSON payload bytes that produced this quote.
func (q OfficialPricingQuote) QuotedBody() []byte {
	return q.quotedBody
}

func (q OfficialPricingQuote) canReuseBodyFor(body []byte) (string, bool) {
	if !q.bodyReuse || q.quotedDigest == "" || len(body) == 0 {
		return "", false
	}
	if len(q.quotedBody) > 0 {
		if len(q.quotedBody) == len(body) && bytes.Equal(q.quotedBody, body) {
			return q.quotedDigest, true
		}
		return "", false
	}
	if officialBodyDigest(body) == q.quotedDigest {
		return q.quotedDigest, true
	}
	return "", false
}

func officialBodyDigest(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// OfficialBillingAttempt is HubCenter's authenticated reconciliation response.
// It contains only the final metering snapshot required to settle a previously
// sent Hub reservation; it intentionally excludes request/response content and
// the opaque quote token.
type OfficialBillingAttempt struct {
	StatusCode      int                          `json:"status_code"`
	ProviderID      string                       `json:"provider_id"`
	PricingSnapshot llmpool.TokenPricingSnapshot `json:"pricing_snapshot"`
	CompletedAt     time.Time                    `json:"completed_at"`
}

// OfficialUsageSummary is HubCenter's persisted aggregate for one Hub tenant
// and one calendar day. It intentionally mirrors metering facts only; Hub
// retains ownership of its user/group debit ledger and markups.
type OfficialUsageSummary struct {
	HubID             string  `json:"hub_id"`
	TenantID          string  `json:"tenant_id"`
	ServiceGroupID    string  `json:"service_group_id,omitempty"`
	Period            string  `json:"period"`
	PeriodStart       string  `json:"period_start"`
	InputTokens       int64   `json:"input_tokens"`
	OutputTokens      int64   `json:"output_tokens"`
	CachedInputTokens int64   `json:"cached_input_tokens"`
	CacheWriteTokens  int64   `json:"cache_write_tokens"`
	TotalCredits      float64 `json:"total_credits"`
	TotalRequests     int64   `json:"total_requests"`
	CacheHits         int64   `json:"cache_hits"`
	CacheHitRate      float64 `json:"cache_hit_rate"`
}

// OfficialUsageReconciliation is the machine-authenticated upstream usage
// fact used by the Hub Usage Stats reconciliation endpoint.
type OfficialUsageReconciliation struct {
	HubID         string                 `json:"hub_id"`
	TenantID      string                 `json:"tenant_id"`
	Date          string                 `json:"date"`
	Timezone      string                 `json:"timezone"`
	Upstream      OfficialUsageSummary   `json:"upstream"`
	ServiceGroups []OfficialUsageSummary `json:"service_groups,omitempty"`
}

// Forward sends an LLM request to HubCenter and returns the response.
func (c *MaClawProviderClient) Forward(ctx context.Context, body []byte, tenantID string, serviceGroupIDs ...string) ([]byte, int, error) {
	result, err := c.ForwardDetailed(ctx, body, tenantID, serviceGroupIDs...)
	return result.Body, result.StatusCode, err
}

// ForwardDetailed is Forward plus HubCenter billing headers.
func (c *MaClawProviderClient) ForwardDetailed(ctx context.Context, body []byte, tenantID string, serviceGroupIDs ...string) (OfficialForwardResult, error) {
	httpClient := c.httpClient()
	targets := c.orderedTargets(tenantID)
	if len(targets) == 0 {
		return OfficialForwardResult{}, fmt.Errorf("maclaw official provider: no HubCenter URL configured")
	}
	hubID, token := c.ensureCredentials()
	if hubID == "" || token == "" {
		return OfficialForwardResult{}, fmt.Errorf("maclaw official provider: hub not registered to HubCenter yet")
	}

	tried := make(map[string]struct{}, len(targets))
	gatewayRetried := make(map[string]struct{}, len(targets))
	var outcome officialGatewayOutcome
	var lastGateway bool
	var last OfficialForwardResult
	var lastErr error
	var requiredOwner, requiredNodeID string
	for attempts := 0; len(targets) > 0 && attempts < maxOfficialHubCenterAttempts; {
		target := targets[0]
		targets = targets[1:]
		key := normalizeHubCenterURLOne(target)
		if key == "" {
			continue
		}
		if _, ok := tried[key]; ok {
			continue
		}
		tried[key] = struct{}{}
		attempts++
		result, err := c.forwardTo(ctx, httpClient, target, body, hubID, token, tenantID, serviceGroupIDs...)
		last, lastErr = result, err
		if err == nil {
			if redirect, ok := parseHubCenterBindingRedirect(result.StatusCode, result.Body, result.Header); ok {
				next, owner, stop := c.applyBindingRedirect(ctx, tenantID, redirect, tried, targets)
				if errors.Is(stop, errGatewayOwnerHeld) {
					retry, gerr := c.adoptGatewayRedirect(ctx, redirect, owner, key, gatewayRetried, &outcome)
					if !retry {
						return OfficialForwardResult{}, gerr
					}
					delete(tried, key)
					targets = append([]string{target}, next...)
					requiredOwner, requiredNodeID = "", ""
					lastGateway = true
					continue
				}
				if stop != nil {
					ownerErr, released := c.failRequiredOwnerUnlessCanceled(ctx, redirect.NodeID, owner, stop)
					if released {
						targets = next
						lastGateway = false
						continue
					}
					return OfficialForwardResult{}, ownerErr
				}
				if owner != "" {
					requiredOwner = owner
					requiredNodeID = firstNonEmptyString(redirect.NodeID, requiredNodeID)
				}
				targets = next
				lastGateway = false
				continue
			}
			if hubCenterGatewayTimeout(result.StatusCode, result.Body) {
				requiredOwner, requiredNodeID = c.noteRequiredGatewayTimeout(ctx, key, requiredOwner, requiredNodeID, result.StatusCode, &outcome)
				lastGateway = true
				log.Printf("[maclaw-provider] LLM upstream gateway timeout hubcenter=%s status=%d; trying next candidate", target, result.StatusCode)
				continue
			}
		}
		if !shouldFailoverHubCenter(result.StatusCode, result.Body, err) {
			c.rememberSuccessfulTarget(tenantID, target)
			return result, nil
		}
		if requiredOwner != "" && sameHubCenterURL(key, requiredOwner) {
			ownerErr, released := c.failRequiredOwnerUnlessCanceled(ctx, requiredNodeID, requiredOwner, err)
			if released {
				lastGateway = false
				continue
			}
			return OfficialForwardResult{}, ownerErr
		}
		if hubCenterAllProvidersFailed(result.Body) {
			// The node's pool is sick, not the node itself: skip it for the
			// owner cooldown so subsequent requests go straight to a healthy
			// candidate instead of paying the pool's probe-wait again.
			c.markOwnerPoolUnhealthy(key)
		}
		lastGateway = false
		log.Printf("[maclaw-provider] LLM upstream failed hubcenter=%s status=%d err=%v; trying next candidate", target, result.StatusCode, err)
	}
	if lastGateway {
		if gerr := outcome.err(); gerr != nil {
			return OfficialForwardResult{}, gerr
		}
	}
	c.recordFailure()
	if last.StatusCode == http.StatusConflict {
		if redirect, ok := parseHubCenterBindingRedirect(last.StatusCode, last.Body, last.Header); ok {
			return OfficialForwardResult{}, bindingLoopFailure(redirect.NodeID, redirect.RedirectURL, lastErr)
		}
		if lastErr == nil {
			lastErr = fmt.Errorf("maclaw official: hubcenter HTTP %d", last.StatusCode)
		}
		return OfficialForwardResult{}, lastErr
	}
	return last, lastErr
}

// Quote requests a HubCenter route/price commitment. A successful quote must
// be consumed by ForwardDetailedWithQuote rather than the ordinary failover
// path, otherwise the final provider price could differ from Hub's admission
// check.
func (c *MaClawProviderClient) Quote(ctx context.Context, body []byte, tenantID string, serviceGroupIDs ...string) (OfficialPricingQuote, error) {
	httpClient := c.httpClient()
	targets := c.orderedTargets(tenantID)
	if len(targets) == 0 {
		return OfficialPricingQuote{}, fmt.Errorf("maclaw official provider: no HubCenter URL configured")
	}
	hubID, token := c.ensureCredentials()
	if hubID == "" || token == "" {
		return OfficialPricingQuote{}, fmt.Errorf("maclaw official provider: hub not registered to HubCenter yet")
	}
	var lastErr error
	for _, target := range targets {
		quote, status, err := c.quoteTo(ctx, httpClient, target, body, hubID, token, tenantID, serviceGroupIDs...)
		if err == nil && status >= 200 && status < 300 {
			quote.targetURL = target
			return quote, nil
		}
		if err != nil {
			lastErr = err
		} else {
			lastErr = fmt.Errorf("maclaw official: quote HTTP %d", status)
		}
		// Application errors must remain visible to Hub; only a transport error
		// can safely move the never-consumed quote request to another node.
		if err == nil {
			break
		}
	}
	return OfficialPricingQuote{}, lastErr
}

// BillingAttempt retrieves a final official billing snapshot after the original
// response became unavailable to Hub. It does not retry or replay upstream work.
func (c *MaClawProviderClient) BillingAttempt(ctx context.Context, tenantID, requestID string) (OfficialBillingAttempt, int, error) {
	httpClient := c.httpClient()
	targets := c.orderedTargets(tenantID)
	if len(targets) == 0 {
		return OfficialBillingAttempt{}, 0, fmt.Errorf("maclaw official provider: no HubCenter URL configured")
	}
	hubID, token := c.ensureCredentials()
	if hubID == "" || token == "" {
		return OfficialBillingAttempt{}, 0, fmt.Errorf("maclaw official provider: hub not registered to HubCenter yet")
	}
	var lastErr error
	for _, target := range targets {
		endpoint := strings.TrimRight(target, "/") + "/api/llm/v1/billing-attempts/" + url.PathEscape(strings.TrimSpace(requestID))
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return OfficialBillingAttempt{}, 0, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Hub-ID", hubID)
		req.Header.Set("X-Tenant-ID", tenantID)
		resp, err := httpClient.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		var payload struct {
			Attempt OfficialBillingAttempt `json:"attempt"`
		}
		decodeErr := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&payload)
		_ = resp.Body.Close()
		if resp.StatusCode >= 200 && resp.StatusCode < 300 && decodeErr == nil {
			return payload.Attempt, resp.StatusCode, nil
		}
		if decodeErr != nil {
			lastErr = fmt.Errorf("maclaw official: decode billing attempt: %w", decodeErr)
		} else {
			lastErr = fmt.Errorf("maclaw official: billing attempt HTTP %d", resp.StatusCode)
		}
		if resp.StatusCode < 500 {
			return OfficialBillingAttempt{}, resp.StatusCode, lastErr
		}
	}
	return OfficialBillingAttempt{}, 0, lastErr
}

// UsageReconciliation retrieves HubCenter's persisted usage for exactly one
// Hub/tenant/day. Provider traffic cards are global operational metrics and
// must not be used as a downstream billing reconciliation source.
func (c *MaClawProviderClient) UsageReconciliation(ctx context.Context, tenantID, date, timezone string) (OfficialUsageReconciliation, int, error) {
	httpClient := c.adminHTTPClient()
	targets := c.orderedTargets(tenantID)
	if len(targets) == 0 {
		return OfficialUsageReconciliation{}, 0, fmt.Errorf("maclaw official provider: no HubCenter URL configured")
	}
	hubID, token := c.ensureCredentials()
	if hubID == "" || token == "" {
		return OfficialUsageReconciliation{}, 0, fmt.Errorf("maclaw official provider: hub not registered to HubCenter yet")
	}
	var lastErr error
	for _, target := range targets {
		query := url.Values{}
		query.Set("date", strings.TrimSpace(date))
		query.Set("timezone", strings.TrimSpace(timezone))
		endpoint := strings.TrimRight(target, "/") + "/api/llm/v1/usage/reconciliation?" + query.Encode()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return OfficialUsageReconciliation{}, 0, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Hub-ID", hubID)
		req.Header.Set("X-Tenant-ID", tenantID)
		resp, err := httpClient.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		var payload struct {
			Reconciliation OfficialUsageReconciliation `json:"reconciliation"`
		}
		decodeErr := json.NewDecoder(io.LimitReader(resp.Body, 128<<10)).Decode(&payload)
		_ = resp.Body.Close()
		if resp.StatusCode >= http.StatusOK && resp.StatusCode < http.StatusMultipleChoices && decodeErr == nil {
			return payload.Reconciliation, resp.StatusCode, nil
		}
		if decodeErr != nil {
			lastErr = fmt.Errorf("maclaw official: decode usage reconciliation: %w", decodeErr)
		} else {
			lastErr = fmt.Errorf("maclaw official: usage reconciliation HTTP %d", resp.StatusCode)
		}
		if resp.StatusCode < http.StatusInternalServerError {
			return OfficialUsageReconciliation{}, resp.StatusCode, lastErr
		}
	}
	return OfficialUsageReconciliation{}, 0, lastErr
}

func (c *MaClawProviderClient) ForwardDetailedWithQuote(ctx context.Context, quote OfficialPricingQuote, body []byte, tenantID string, serviceGroupIDs ...string) (OfficialForwardResult, error) {
	if strings.TrimSpace(quote.Token) == "" || strings.TrimSpace(quote.targetURL) == "" || !quote.ExpiresAt.After(time.Now().UTC()) {
		return OfficialForwardResult{NoUpstreamDispatch: true}, fmt.Errorf("maclaw official provider: invalid or expired pricing quote")
	}
	hubID, token := c.ensureCredentials()
	if hubID == "" || token == "" {
		return OfficialForwardResult{NoUpstreamDispatch: true}, fmt.Errorf("maclaw official provider: hub not registered to HubCenter yet")
	}
	result, err := c.forwardToWithQuote(ctx, c.httpClient(), quote.targetURL, body, hubID, token, tenantID, quote, serviceGroupIDs...)
	if err == nil && hubCenterGatewayTimeout(result.StatusCode, result.Body) {
		// The quote digest covers the original body, so this path cannot turn
		// the call into SSE. Drop the quote and let the unquoted forward speak
		// SSE on a node whose proxy is still answering.
		c.noteGatewayTimeout(quote.targetURL)
		c.clearTenantPin(tenantID, quote.targetURL)
		log.Printf("[maclaw-provider] quoted hubcenter %s gateway status %d; abandoning quote", quote.targetURL, result.StatusCode)
		return c.ForwardDetailed(ctx, body, tenantID, serviceGroupIDs...)
	}
	if err == nil && result.StatusCode == http.StatusServiceUnavailable && hubCenterAllProvidersFailed(result.Body) {
		// The quoted node's pool is exhausted. The quote path pins to a single
		// node by design, so without this the same sick node would be quoted
		// and pinned again on the next request. Skip it for the owner cooldown
		// and drop any affinity pin pointing at it so the next quote comes
		// from a healthy candidate.
		c.markOwnerPoolUnhealthy(quote.targetURL)
		c.clearTenantPin(tenantID, quote.targetURL)
	} else if err != nil && !requestCanceled(ctx, err) {
		// Transport failure to the quoted node: same soft-skip, otherwise the
		// next quote would be pinned to an unreachable node again.
		c.markOwnerPoolUnhealthy(quote.targetURL)
		c.clearTenantPin(tenantID, quote.targetURL)
	}
	return result, err
}

// errGatewayOwnerHeld means the binding redirect points at a node whose proxy
// just cut a chat. The caller releases that lease and retries the node that
// returned 409 instead of reporting the owner unreachable.
var errGatewayOwnerHeld = errors.New("official hubcenter gateway timeout holds owner")

func gatewayTimeoutError(nodeID string, status int) error {
	nodeID = strings.TrimSpace(nodeID)
	if nodeID == "" {
		nodeID = "unknown"
	}
	if status == 0 {
		status = http.StatusGatewayTimeout
	}
	return fmt.Errorf("%w: tenant bound to node %s gateway status %d", corellm.ErrOfficialGatewayTimeout, nodeID, status)
}

// hubCenterGatewayTimeout reports a reverse-proxy cut. HubCenter's own JSON
// 5xx stays on the normal failover path so an application error is not
// retried as if the proxy had dropped the headers.
func hubCenterGatewayTimeout(status int, body []byte) bool {
	switch status {
	case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
	default:
		return false
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return true
	}
	return !json.Valid(trimmed)
}

// officialGatewayOutcome is the gateway failure this request should report
// when every candidate has been cut by a proxy. It is not an owner death.
type officialGatewayOutcome struct {
	saw    bool
	nodeID string
	status int
}

func (o *officialGatewayOutcome) note(nodeID string, status int) {
	if o == nil {
		return
	}
	o.saw = true
	nodeID = strings.TrimSpace(nodeID)
	if nodeID != "" && !strings.EqualFold(nodeID, "unknown") && !strings.Contains(nodeID, "://") && !strings.Contains(nodeID, ".") {
		o.nodeID = nodeID
	}
	if status != 0 {
		o.status = status
	}
}

func (o *officialGatewayOutcome) err() error {
	if o == nil || !o.saw {
		return nil
	}
	return gatewayTimeoutError(o.nodeID, o.status)
}

// noteRequiredGatewayTimeout records a proxy cut and, when this URL is the
// bound owner, drops the lease immediately. The owner is not excluded and the
// release-threshold counter is not incremented.
func (c *MaClawProviderClient) noteRequiredGatewayTimeout(ctx context.Context, key, requiredOwner, requiredNodeID string, status int, outcome *officialGatewayOutcome) (string, string) {
	c.noteGatewayTimeout(key)
	nodeID := strings.TrimSpace(requiredNodeID)
	if nodeID == "" {
		nodeID = c.nodeIDForURL(key)
	}
	if outcome != nil {
		outcome.note(nodeID, status)
	}
	if requiredOwner != "" && sameHubCenterURL(key, requiredOwner) {
		if nodeID != "" {
			c.releaseGatewayLease(ctx, nodeID, requiredOwner)
		}
		return "", ""
	}
	return requiredOwner, requiredNodeID
}

// adoptGatewayRedirect releases a lease the proxy timeout is still holding and
// retries the node that returned 409 once. A second 409, or a release that
// does not stick, becomes a gateway timeout instead of an unreachable owner.
func (c *MaClawProviderClient) adoptGatewayRedirect(ctx context.Context, redirect hubCenterBindingRedirect, owner, heldTarget string, retried map[string]struct{}, outcome *officialGatewayOutcome) (bool, error) {
	if outcome != nil {
		outcome.note(redirect.NodeID, http.StatusGatewayTimeout)
	}
	key := normalizeHubCenterURLOne(heldTarget)
	if key == "" {
		return false, gatewayTimeoutError(redirect.NodeID, http.StatusGatewayTimeout)
	}
	if _, done := retried[key]; done {
		return false, gatewayTimeoutError(redirect.NodeID, http.StatusGatewayTimeout)
	}
	if !c.releaseGatewayLease(ctx, redirect.NodeID, owner) {
		return false, gatewayTimeoutError(redirect.NodeID, http.StatusGatewayTimeout)
	}
	retried[key] = struct{}{}
	return true, nil
}

func (c *MaClawProviderClient) nodeIDForURL(rawURL string) string {
	key := normalizeHubCenterURLOne(rawURL)
	if c == nil || key == "" {
		return ""
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	for id, raw := range c.nodeURLs {
		if sameHubCenterURL(raw, key) {
			return strings.TrimSpace(id)
		}
	}
	return ""
}

// shouldFailoverHubCenter only treats failures before a HubCenter application
// response as node failures. A JSON 5xx is a real HubCenter/provider error and
// is returned unchanged: replaying it on another node can duplicate LLM usage
// or tool side effects. The exception is a HubCenter "all providers failed"
// error: it guarantees no upstream provider accepted the request on that node,
// so replaying it on another configured HubCenter node is usage-safe.
// Reverse-proxy HTML/text 5xx responses are likewise safe to retry.
// HTTP 429 is also safe: HubCenter (and upstream providers) reject the request
// before billing starts, so another HubCenter candidate may still have healthy
// keys/providers in the same service group.
func shouldFailoverHubCenter(status int, responseBody []byte, err error) bool {
	if err != nil || status == http.StatusConflict {
		return true
	}
	if status == http.StatusTooManyRequests {
		return true
	}
	if status < 500 {
		return false
	}
	trimmed := bytes.TrimSpace(responseBody)
	if !json.Valid(trimmed) {
		return true
	}
	return hubCenterAllProvidersFailed(trimmed)
}

// hubCenterAllProvidersFailed reports whether a HubCenter JSON error body means
// every provider route failed before any upstream accepted the request (as
// opposed to an upstream that failed mid-request after billing started).
func hubCenterAllProvidersFailed(responseBody []byte) bool {
	msg := string(responseBody)
	return strings.Contains(msg, "all providers failed") || strings.Contains(msg, "all stream providers failed")
}

func (c *MaClawProviderClient) observeTargetRequestEncoding(targetURL string, resp *http.Response) {
	if c == nil || resp == nil || !llmpool.HeaderSupportsGzipRequestEncoding(resp.Header) {
		return
	}
	if key := normalizeHubCenterURLOne(targetURL); key != "" {
		c.requestGzipTargets.Store(key, struct{}{})
	}
}

func (c *MaClawProviderClient) invalidateTargetRequestEncoding(targetURL string) {
	if c == nil {
		return
	}
	if key := normalizeHubCenterURLOne(targetURL); key != "" {
		c.requestGzipTargets.Delete(key)
	}
}

func (c *MaClawProviderClient) prepareTargetRequestBody(targetURL string, rawBody []byte) ([]byte, bool) {
	if c == nil || len(rawBody) == 0 {
		return rawBody, false
	}
	key := normalizeHubCenterURLOne(targetURL)
	if key == "" {
		return rawBody, false
	}
	if _, ok := c.requestGzipTargets.Load(key); !ok {
		return rawBody, false
	}
	return llmpool.CompressRequestBodyGzip(rawBody)
}

func (c *MaClawProviderClient) doTargetRequestWithGzipFallback(httpClient *http.Client, targetURL string, req *http.Request, rawBody []byte) (*http.Response, error) {
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	c.observeTargetRequestEncoding(targetURL, resp)
	if len(rawBody) > 0 &&
		strings.EqualFold(req.Header.Get("Content-Encoding"), "gzip") &&
		(resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnsupportedMediaType) &&
		!llmpool.HeaderSupportsGzipRequestEncoding(resp.Header) {
		if resp.Body != nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
		}
		c.invalidateTargetRequestEncoding(targetURL)
		retryReq := req.Clone(req.Context())
		retryReq.Header = req.Header.Clone()
		retryReq.Header.Del("Content-Encoding")
		retryReq.Body = io.NopCloser(bytes.NewReader(rawBody))
		retryReq.ContentLength = int64(len(rawBody))
		retryReq.GetBody = func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(rawBody)), nil
		}
		resp, err = httpClient.Do(retryReq)
		if err != nil {
			return nil, err
		}
		c.observeTargetRequestEncoding(targetURL, resp)
	}
	return resp, nil
}

func isQuoteBodyRequiredResponse(resp *http.Response) bool {
	return resp != nil &&
		resp.StatusCode == http.StatusPreconditionFailed &&
		strings.TrimSpace(resp.Header.Get(llmpool.QuoteBodyRequiredHeader)) == "1"
}

func (c *MaClawProviderClient) forwardTo(ctx context.Context, httpClient *http.Client, targetURL string, body []byte, hubID, token, tenantID string, serviceGroupIDs ...string) (OfficialForwardResult, error) {
	endpoint := strings.TrimRight(targetURL, "/") + "/api/llm/v1/chat/completions"
	// Unquoted official calls speak SSE so HubCenter can emit headers and
	// heartbeats before the model finishes. Hub folds the stream back into
	// the JSON document the desktop already expects. Quoted calls stay on
	// forwardToWithQuote and must not change the body.
	rawBody := officialStreamBody(body)
	wireBody, gzipped := c.prepareTargetRequestBody(targetURL, rawBody)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(wireBody))
	if err != nil {
		return OfficialForwardResult{}, fmt.Errorf("maclaw official: create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if gzipped {
		req.Header.Set("Content-Encoding", "gzip")
	}
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Hub-ID", hubID)
	req.Header.Set("X-Tenant-ID", tenantID)
	if serviceGroupID := firstNonEmptyServiceGroupID(serviceGroupIDs); serviceGroupID != "" {
		req.Header.Set("X-MaClaw-Service-Group-ID", serviceGroupID)
	}
	applyOfficialForwardMeta(req, ctx)
	resp, err := c.doTargetRequestWithGzipFallback(streamHTTPClientFrom(httpClient), targetURL, req, rawBody)
	if err != nil {
		return OfficialForwardResult{}, fmt.Errorf("maclaw official: forward failed: %w", err)
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	multiplier, providerID := officialForwardBilling(resp)
	header := mergeOfficialBillingTrailers(resp.Header, resp.Trailer)
	if err != nil {
		return OfficialForwardResult{Body: respBody, StatusCode: resp.StatusCode, Header: header, CreditMultiplier: multiplier, ProviderID: providerID}, fmt.Errorf("maclaw official: read response: %w", err)
	}
	if isOfficialEventStream(resp.Header.Get("Content-Type"), respBody) {
		aggregated, status, aggErr := aggregateOfficialEventStream(respBody)
		if aggErr != nil {
			return OfficialForwardResult{Body: respBody, StatusCode: resp.StatusCode, Header: header, CreditMultiplier: multiplier, ProviderID: providerID}, fmt.Errorf("maclaw official: aggregate stream: %w", aggErr)
		}
		header.Set("Content-Type", "application/json")
		return OfficialForwardResult{
			Body:             aggregated,
			StatusCode:       status,
			Header:           header,
			CreditMultiplier: multiplier,
			ProviderID:       providerID,
		}, nil
	}
	return OfficialForwardResult{
		Body:             respBody,
		StatusCode:       resp.StatusCode,
		Header:           header,
		CreditMultiplier: multiplier,
		ProviderID:       providerID,
	}, nil
}

func (c *MaClawProviderClient) forwardToWithQuote(ctx context.Context, httpClient *http.Client, targetURL string, body []byte, hubID, token, tenantID string, quote OfficialPricingQuote, serviceGroupIDs ...string) (OfficialForwardResult, error) {
	endpoint := strings.TrimRight(targetURL, "/") + "/api/llm/v1/chat/completions"
	nonStreamClient := nonStreamHTTPClientFrom(httpClient)
	send := func(reuseBody bool, digest string) (*http.Response, bool, error) {
		var (
			req     *http.Request
			err     error
			rawBody []byte
		)
		if reuseBody {
			req, err = http.NewRequestWithContext(ctx, http.MethodPost, endpoint, nil)
		} else {
			rawBody = body
			wireBody, gzipped := c.prepareTargetRequestBody(targetURL, rawBody)
			req, err = http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(wireBody))
			if err == nil && gzipped {
				req.Header.Set("Content-Encoding", "gzip")
			}
		}
		if err != nil {
			return nil, true, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Hub-ID", hubID)
		req.Header.Set("X-Tenant-ID", tenantID)
		req.Header.Set(llmpool.PricingQuoteHeader, quote.Token)
		if reuseBody {
			req.Header.Set(llmpool.QuoteBodyReuseHeader, "1")
			req.Header.Set(llmpool.RequestDigestHeader, digest)
		}
		if serviceGroupID := firstNonEmptyServiceGroupID(serviceGroupIDs); serviceGroupID != "" {
			req.Header.Set("X-MaClaw-Service-Group-ID", serviceGroupID)
		}
		applyOfficialForwardMeta(req, ctx)
		resp, doErr := c.doTargetRequestWithGzipFallback(nonStreamClient, targetURL, req, rawBody)
		return resp, false, doErr
	}

	digest, reuseBody := quote.canReuseBodyFor(body)
	resp, createFailed, err := send(reuseBody, digest)
	if err != nil {
		if createFailed {
			return OfficialForwardResult{NoUpstreamDispatch: true}, fmt.Errorf("maclaw official: create quoted request: %w", err)
		}
		return OfficialForwardResult{}, fmt.Errorf("maclaw official: quoted forward failed: %w", err)
	}
	if reuseBody && isQuoteBodyRequiredResponse(resp) {
		if resp.Body != nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
		}
		resp, createFailed, err = send(false, "")
		if err != nil {
			if createFailed {
				return OfficialForwardResult{NoUpstreamDispatch: true}, fmt.Errorf("maclaw official: create quoted request: %w", err)
			}
			return OfficialForwardResult{}, fmt.Errorf("maclaw official: quoted forward failed: %w", err)
		}
	}
	defer resp.Body.Close()
	respBody, readErr := io.ReadAll(resp.Body)
	multiplier, providerID := officialForwardBilling(resp)
	result := OfficialForwardResult{Body: respBody, StatusCode: resp.StatusCode, Header: resp.Header.Clone(), CreditMultiplier: multiplier, ProviderID: providerID}
	if readErr != nil {
		return result, fmt.Errorf("maclaw official: read quoted response: %w", readErr)
	}
	return result, nil
}

func (c *MaClawProviderClient) quoteTo(ctx context.Context, httpClient *http.Client, targetURL string, body []byte, hubID, token, tenantID string, serviceGroupIDs ...string) (OfficialPricingQuote, int, error) {
	endpoint := strings.TrimRight(targetURL, "/") + "/api/llm/v1/quotes"
	wireBody, gzipped := c.prepareTargetRequestBody(targetURL, body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(wireBody))
	if err != nil {
		return OfficialPricingQuote{}, 0, fmt.Errorf("maclaw official: create quote request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if gzipped {
		req.Header.Set("Content-Encoding", "gzip")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Hub-ID", hubID)
	req.Header.Set("X-Tenant-ID", tenantID)
	if serviceGroupID := firstNonEmptyServiceGroupID(serviceGroupIDs); serviceGroupID != "" {
		req.Header.Set("X-MaClaw-Service-Group-ID", serviceGroupID)
	}
	applyOfficialForwardMeta(req, ctx)
	resp, err := c.doTargetRequestWithGzipFallback(httpClient, targetURL, req, body)
	if err != nil {
		return OfficialPricingQuote{}, 0, fmt.Errorf("maclaw official: quote request failed: %w", err)
	}
	defer resp.Body.Close()
	var payload struct {
		Quote struct {
			ProviderID           string                       `json:"provider_id"`
			UpstreamModel        string                       `json:"upstream_model"`
			ServiceGroupID       string                       `json:"service_group_id,omitempty"`
			Pricing              llmpool.ResolvedTokenPricing `json:"pricing"`
			PricingSource        string                       `json:"pricing_source,omitempty"`
			ProviderMultiplier   float64                      `json:"provider_multiplier"`
			CapabilityMultiplier float64                      `json:"capability_multiplier"`
			ExpiresAt            time.Time                    `json:"expires_at"`
		} `json:"quote"`
		Token string `json:"token"`
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return OfficialPricingQuote{}, resp.StatusCode, nil
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&payload); err != nil {
		return OfficialPricingQuote{}, resp.StatusCode, fmt.Errorf("maclaw official: decode quote response: %w", err)
	}
	if strings.TrimSpace(payload.Token) == "" || strings.TrimSpace(payload.Quote.ProviderID) == "" || payload.Quote.ExpiresAt.IsZero() {
		return OfficialPricingQuote{}, resp.StatusCode, fmt.Errorf("maclaw official: malformed quote response")
	}
	bodyReuse := strings.TrimSpace(resp.Header.Get(llmpool.QuoteBodyReuseHeader)) == "1"
	var digest string
	var quotedBody []byte
	if bodyReuse && len(body) > 0 {
		digest = officialBodyDigest(body)
		quotedBody = body
	}
	return OfficialPricingQuote{
		Token:                payload.Token,
		ProviderID:           payload.Quote.ProviderID,
		UpstreamModel:        payload.Quote.UpstreamModel,
		ServiceGroupID:       strings.TrimSpace(payload.Quote.ServiceGroupID),
		Pricing:              payload.Quote.Pricing,
		PricingSource:        payload.Quote.PricingSource,
		ProviderMultiplier:   llmpool.NormalizeCreditMultiplier(payload.Quote.ProviderMultiplier),
		CapabilityMultiplier: payload.Quote.CapabilityMultiplier,
		ExpiresAt:            payload.Quote.ExpiresAt,
		bodyReuse:            bodyReuse,
		quotedDigest:         digest,
		quotedBody:           quotedBody,
	}, resp.StatusCode, nil
}

func mergeOfficialBillingTrailers(header, trailer http.Header) http.Header {
	out := http.Header{}
	if header != nil {
		out = header.Clone()
	}
	if trailer == nil {
		return out
	}
	for _, key := range []string{llmpool.CreditMultiplierHeader, llmpool.ProviderIDHeader, llmpool.TokenPricingSnapshotHeader} {
		if value := strings.TrimSpace(trailer.Get(key)); value != "" {
			out.Set(key, value)
		}
	}
	return out
}

func officialForwardBilling(resp *http.Response) (float64, string) {
	if resp == nil {
		return 0, ""
	}
	multiplier := creditMultiplierFromHeader(resp.Header)
	providerID := strings.TrimSpace(resp.Header.Get(llmpool.ProviderIDHeader))
	if v := creditMultiplierFromHeader(resp.Trailer); v > 0 {
		multiplier = v
	}
	if id := strings.TrimSpace(resp.Trailer.Get(llmpool.ProviderIDHeader)); id != "" {
		providerID = id
	}
	return multiplier, providerID
}

func creditMultiplierFromHeader(header http.Header) float64 {
	if header == nil {
		return 0
	}
	return llmpool.ParseCreditMultiplierHeader(header.Get(llmpool.CreditMultiplierHeader))
}

// SetHubCenterCandidates configures the cluster members used after a retryable
// upstream failure. The current bound URL is always tried first.
func (c *MaClawProviderClient) SetHubCenterCandidates(urls []string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.candidateURLs = normalizeHubCenterURLs(urls)
	c.mu.Unlock()
}

func normalizeHubCenterURLs(urls []string) []string {
	seen := make(map[string]struct{}, len(urls))
	out := make([]string, 0, len(urls))
	for _, raw := range urls {
		u := strings.TrimRight(strings.TrimSpace(raw), "/")
		if u == "" {
			continue
		}
		if _, ok := seen[u]; ok {
			continue
		}
		seen[u] = struct{}{}
		out = append(out, u)
	}
	return out
}

func orderedHubCenterURLs(current string, candidates []string) []string {
	return normalizeHubCenterURLs(append([]string{current}, candidates...))
}

func normalizeHubCenterURLOne(raw string) string {
	urls := normalizeHubCenterURLs([]string{raw})
	if len(urls) == 0 {
		return ""
	}
	return urls[0]
}

func (c *MaClawProviderClient) orderedTargets(tenantID string) []string {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	start := c.boundURL
	// Exclusion always wins over affinity: a pinned tenant must not be sent to
	// a node that is out of the pool, even if a pin somehow outlives it.
	if pinned := c.liveTenantPinLocked(strings.TrimSpace(tenantID), now); pinned != "" && !c.coolingDownLocked(pinned, now) && !c.excludedLocked(pinned, now) && !c.gatewayTimedOutLocked(pinned, now) {
		start = pinned
	}
	ordered := orderedHubCenterURLs(start, append([]string(nil), c.candidateURLs...))
	filtered := make([]string, 0, len(ordered))
	for _, raw := range ordered {
		if !c.coolingDownLocked(raw, now) && !c.excludedLocked(raw, now) && !c.gatewayTimedOutLocked(raw, now) {
			filtered = append(filtered, raw)
		}
	}
	if len(filtered) == 0 {
		return ordered
	}
	return filtered
}

func (c *MaClawProviderClient) rememberSuccessfulTarget(tenantID, rawURL string) {
	tenantID = strings.TrimSpace(tenantID)
	url := normalizeHubCenterURLOne(rawURL)
	if c == nil || url == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.tenantBound == nil {
		c.tenantBound = map[string]tenantPin{}
	}
	hadPin := c.liveTenantPinLocked(tenantID, time.Now()) != ""
	if tenantID != "" {
		c.tenantBound[tenantID] = tenantPin{URL: url, PinnedAt: time.Now()}
	}
	if c.ownerCooldown != nil {
		delete(c.ownerCooldown, url)
	}
	if c.ownerExcluded != nil {
		delete(c.ownerExcluded, url)
	}
	if c.ownerGateway != nil {
		delete(c.ownerGateway, url)
	}
	if !hadPin {
		c.boundURL = url
		c.failureCount = 0
	}
}

func tenantPinLive(pin tenantPin, now time.Time) bool {
	if pin.URL == "" || pin.PinnedAt.IsZero() {
		return false
	}
	if officialTenantPinTTL <= 0 {
		return true
	}
	return now.Sub(pin.PinnedAt) < officialTenantPinTTL
}

func (c *MaClawProviderClient) liveTenantPinLocked(tenantID string, now time.Time) string {
	if c == nil || c.tenantBound == nil || tenantID == "" {
		return ""
	}
	pin := c.tenantBound[tenantID]
	if !tenantPinLive(pin, now) {
		if pin.URL != "" {
			delete(c.tenantBound, tenantID)
		}
		return ""
	}
	return pin.URL
}

func (c *MaClawProviderClient) coolingDownLocked(rawURL string, now time.Time) bool {
	if c == nil || c.ownerCooldown == nil {
		return false
	}
	key := normalizeHubCenterURLOne(rawURL)
	if key == "" {
		return false
	}
	expiresAt, ok := c.ownerCooldown[key]
	if !ok || expiresAt.IsZero() {
		return false
	}
	if !now.Before(expiresAt) {
		delete(c.ownerCooldown, key)
		return false
	}
	return true
}

// excludedLocked reports whether rawURL is currently excluded from the
// candidate pool as an unreachable node. Expired entries are dropped lazily.
func (c *MaClawProviderClient) excludedLocked(rawURL string, now time.Time) bool {
	if c == nil || c.ownerExcluded == nil {
		return false
	}
	key := normalizeHubCenterURLOne(rawURL)
	if key == "" {
		return false
	}
	expiresAt, ok := c.ownerExcluded[key]
	if !ok || expiresAt.IsZero() {
		return false
	}
	if !now.Before(expiresAt) {
		delete(c.ownerExcluded, key)
		return false
	}
	return true
}

// gatewayTimedOutLocked reports whether rawURL recently returned a reverse-proxy
// 502/503/504. Expired entries are dropped lazily. Call with c.mu held.
func (c *MaClawProviderClient) gatewayTimedOutLocked(rawURL string, now time.Time) bool {
	if c == nil || c.ownerGateway == nil {
		return false
	}
	key := normalizeHubCenterURLOne(rawURL)
	if key == "" {
		return false
	}
	expiresAt, ok := c.ownerGateway[key]
	if !ok || expiresAt.IsZero() {
		return false
	}
	if !now.Before(expiresAt) {
		delete(c.ownerGateway, key)
		return false
	}
	return true
}

// noteGatewayTimeout skips a node whose proxy cut the chat before HubCenter
// wrote response headers. Pins move to another candidate. The node is not
// marked unreachable and its binding-release failure count is left alone.
func (c *MaClawProviderClient) noteGatewayTimeout(rawURL string) {
	url := normalizeHubCenterURLOne(rawURL)
	if c == nil || url == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ownerGateway == nil {
		c.ownerGateway = map[string]time.Time{}
	}
	now := time.Now()
	if officialGatewayCooldown > 0 {
		c.ownerGateway[url] = now.Add(officialGatewayCooldown)
	} else {
		delete(c.ownerGateway, url)
	}
	for id, pin := range c.tenantBound {
		if sameHubCenterURL(pin.URL, url) {
			delete(c.tenantBound, id)
		}
	}
	if !sameHubCenterURL(c.boundURL, url) {
		return
	}
	for _, cand := range c.candidateURLs {
		if cand == "" || sameHubCenterURL(cand, url) || c.coolingDownLocked(cand, now) || c.excludedLocked(cand, now) || c.gatewayTimedOutLocked(cand, now) {
			continue
		}
		c.boundURL = cand
		return
	}
}

// markOwnerPoolUnhealthy temporarily deprioritizes a HubCenter node whose
// provider pool just reported "all providers failed". Unlike
// markOwnerUnreachable it keeps tenant pins and the bound URL untouched: the
// node is only skipped until the owner cooldown expires, after which the next
// request probes it again and a success restores it as the preferred target.
func (c *MaClawProviderClient) markOwnerPoolUnhealthy(rawURL string) {
	url := normalizeHubCenterURLOne(rawURL)
	if c == nil || url == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ownerCooldown == nil {
		c.ownerCooldown = map[string]time.Time{}
	}
	if officialOwnerCooldown > 0 {
		c.ownerCooldown[url] = time.Now().Add(officialOwnerCooldown)
	}
}

// clearTenantPin drops an affinity pin pointing at rawURL so subsequent
// orderedTargets no longer prefer a node whose pool just proved exhausted.
// Pins exist for performance affinity only; clearing one never breaks
// HubCenter-enforced tenant bindings (those arrive as 409 redirects).
func (c *MaClawProviderClient) clearTenantPin(tenantID, rawURL string) {
	url := normalizeHubCenterURLOne(rawURL)
	if c == nil || url == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.tenantBound == nil {
		return
	}
	if tid := strings.TrimSpace(tenantID); tid != "" {
		if pin, ok := c.tenantBound[tid]; ok && sameHubCenterURL(pin.URL, url) {
			delete(c.tenantBound, tid)
		}
		return
	}
	for id, pin := range c.tenantBound {
		if sameHubCenterURL(pin.URL, url) {
			delete(c.tenantBound, id)
		}
	}
}

func (c *MaClawProviderClient) markOwnerUnreachable(rawURL string) {
	url := normalizeHubCenterURLOne(rawURL)
	if c == nil || url == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ownerExcluded == nil {
		c.ownerExcluded = map[string]time.Time{}
	}
	now := time.Now()
	if officialNodeExcludeTTL > 0 {
		c.ownerExcluded[url] = now.Add(officialNodeExcludeTTL)
	} else {
		delete(c.ownerExcluded, url)
	}
	for id, pin := range c.tenantBound {
		if sameHubCenterURL(pin.URL, url) {
			delete(c.tenantBound, id)
		}
	}
	if sameHubCenterURL(c.boundURL, url) {
		for _, cand := range c.candidateURLs {
			if cand == "" || sameHubCenterURL(cand, url) || c.coolingDownLocked(cand, now) || c.excludedLocked(cand, now) {
				continue
			}
			c.boundURL = cand
			break
		}
	}
}

func requestCanceled(ctx context.Context, err error) bool {
	if ctx != nil && ctx.Err() != nil {
		return true
	}
	return errors.Is(err, context.Canceled)
}

// failRequiredOwnerUnlessCanceled reports the bound owner as unreachable and,
// once enough failures accumulated, asks HubCenter to release this Hub's
// bindings on the dead owner node. The second return value is true when a
// release succeeded and the caller may continue the candidate loop.
func (c *MaClawProviderClient) failRequiredOwnerUnlessCanceled(ctx context.Context, nodeID, owner string, cause error) (error, bool) {
	if requestCanceled(ctx, cause) {
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err(), false
		}
		return cause, false
	}
	return c.failRequiredOwner(ctx, nodeID, owner, cause)
}

func (c *MaClawProviderClient) failRequiredOwner(ctx context.Context, nodeID, owner string, cause error) (error, bool) {
	c.markOwnerUnreachable(owner)
	c.recordFailure()
	released := false
	if c.noteOwnerFailure(owner) {
		log.Printf("[maclaw-provider] owner %s (node %s) reached %d unreachable failures within %s; requesting binding release",
			owner, nodeID, officialOwnerReleaseThreshold, officialOwnerReleaseWindow)
		released = c.releaseOwnerBinding(ctx, nodeID, owner)
	}
	if errors.Is(cause, corellm.ErrOfficialOwnerUnreachable) {
		return cause, released
	}
	return ownerUnreachableError(nodeID, owner, cause), released
}

// noteOwnerFailure records one owner-unreachable failure and reports whether
// the release threshold is met: at least officialOwnerReleaseThreshold failures
// inside officialOwnerReleaseWindow and no release attempt within
// officialOwnerReleaseCooldown.
func (c *MaClawProviderClient) noteOwnerFailure(owner string) bool {
	ownerKey := normalizeHubCenterURLOne(owner)
	if c == nil || ownerKey == "" || officialOwnerReleaseThreshold <= 0 {
		return false
	}
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ownerRelease == nil {
		c.ownerRelease = map[string]*ownerReleaseState{}
	}
	st := c.ownerRelease[ownerKey]
	if st == nil {
		st = &ownerReleaseState{}
		c.ownerRelease[ownerKey] = st
	}
	if officialOwnerReleaseWindow > 0 {
		cutoff := now.Add(-officialOwnerReleaseWindow)
		kept := st.failTimes[:0]
		for _, at := range st.failTimes {
			if at.After(cutoff) {
				kept = append(kept, at)
			}
		}
		st.failTimes = kept
	}
	st.failTimes = append(st.failTimes, now)
	if len(st.failTimes) < officialOwnerReleaseThreshold {
		return false
	}
	if officialOwnerReleaseCooldown > 0 && now.Sub(st.lastReleaseAt) < officialOwnerReleaseCooldown {
		return false
	}
	return !st.releasing
}

// releaseOwnerBinding asks a healthy HubCenter node to release this Hub's
// tenant bindings on the dead owner node. It reports true only when HubCenter
// confirmed the release. The caller's cancellation must not abort the release
// POST: it is a side effect we want to land even when the user request that
// discovered the dead owner goes away (callers short-circuit canceled requests
// before reaching this method).
func (c *MaClawProviderClient) releaseOwnerBinding(ctx context.Context, ownerNodeID, ownerURL string) bool {
	return c.releaseOwnerBindingMode(ctx, ownerNodeID, ownerURL, true)
}

// releaseGatewayLease tombstones the lease so another live node can answer
// this request. It does not exclude the owner: a proxy timeout is not proof
// the process is down.
func (c *MaClawProviderClient) releaseGatewayLease(ctx context.Context, ownerNodeID, ownerURL string) bool {
	return c.releaseOwnerBindingMode(ctx, ownerNodeID, ownerURL, false)
}

func (c *MaClawProviderClient) releaseOwnerBindingMode(ctx context.Context, ownerNodeID, ownerURL string, excludeAfter bool) bool {
	ownerKey := normalizeHubCenterURLOne(ownerURL)
	if c == nil || ownerKey == "" {
		return false
	}
	if ctx != nil {
		ctx = context.WithoutCancel(ctx)
	}
	c.mu.Lock()
	if c.ownerRelease == nil {
		c.ownerRelease = map[string]*ownerReleaseState{}
	}
	st := c.ownerRelease[ownerKey]
	if st == nil {
		st = &ownerReleaseState{}
		c.ownerRelease[ownerKey] = st
	}
	if st.releasing {
		c.mu.Unlock()
		return false
	}
	st.releasing = true
	c.mu.Unlock()

	released := false
	target := ""
	started := time.Now()
	defer func() {
		c.mu.Lock()
		st.releasing = false
		st.lastReleaseAt = time.Now()
		if released {
			st.failTimes = nil
			if c.ownerExcluded != nil {
				delete(c.ownerExcluded, ownerKey)
			}
		}
		c.mu.Unlock()
		if released && excludeAfter {
			c.markOwnerUnreachable(ownerURL)
			log.Printf("[maclaw-provider] released bindings on dead owner=%s node=%s via hubcenter=%s in %s", ownerKey, ownerNodeID, target, time.Since(started))
		} else if released {
			log.Printf("[maclaw-provider] released bindings after gateway timeout owner=%s node=%s via hubcenter=%s in %s", ownerKey, ownerNodeID, target, time.Since(started))
		} else if excludeAfter {
			log.Printf("[maclaw-provider] failed to release bindings on dead owner=%s node=%s after %s", ownerKey, ownerNodeID, time.Since(started))
		} else {
			log.Printf("[maclaw-provider] failed to release bindings after gateway timeout owner=%s node=%s after %s", ownerKey, ownerNodeID, time.Since(started))
		}
	}()

	hubID, token := c.ensureCredentials()
	if hubID == "" || token == "" {
		return false
	}
	httpClient := c.adminHTTPClient()
	body, err := json.Marshal(map[string]string{"node_id": strings.TrimSpace(ownerNodeID)})
	if err != nil {
		return false
	}
	attempts := 0
	for _, candidate := range c.orderedTargets("") {
		if attempts >= 2 {
			break
		}
		attempts++
		endpoint := strings.TrimRight(candidate, "/") + "/api/llm/v1/binding/release"
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			return false
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Hub-ID", hubID)
		resp, err := httpClient.Do(req)
		if err != nil {
			// ctx carries no cancellation here (see WithoutCancel above), so a
			// transport error only means this candidate is unreachable.
			continue
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusNotFound {
			// Old HubCenter without the release endpoint: another candidate may
			// still support it, so keep trying instead of giving up here.
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			continue
		}
		target = candidate
		released = true
		return true
	}
	return false
}

// TenantHubCenterURL returns the HubCenter URL pinned for this tenant, if any.
func (c *MaClawProviderClient) TenantHubCenterURL(tenantID string) string {
	if c == nil {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.liveTenantPinLocked(strings.TrimSpace(tenantID), time.Now())
}

// RememberNodeURL records a HubCenter node ID to base URL mapping.
func (c *MaClawProviderClient) RememberNodeURL(nodeID, rawURL string) {
	if c == nil {
		return
	}
	nodeID = strings.TrimSpace(nodeID)
	url := httpHubCenterURL(rawURL)
	if nodeID == "" || url == "" {
		return
	}
	c.mu.Lock()
	if c.nodeURLs == nil {
		c.nodeURLs = map[string]string{}
	}
	c.nodeURLs[nodeID] = url
	c.mu.Unlock()
}

type hubCenterBindingRedirect struct {
	NodeID      string
	RedirectURL string
}

func parseHubCenterBindingRedirect(status int, body []byte, header http.Header) (hubCenterBindingRedirect, bool) {
	if status != http.StatusConflict {
		return hubCenterBindingRedirect{}, false
	}
	out := hubCenterBindingRedirect{}
	code, message := "", ""
	var payload map[string]any
	if json.Unmarshal(body, &payload) == nil {
		out.NodeID = jsonMapString(payload, "node_id")
		out.RedirectURL = httpHubCenterURL(jsonMapString(payload, "redirect_url"))
		code = jsonMapString(payload, "code")
		message = firstNonEmptyString(jsonMapString(payload, "message"), jsonMapString(payload, "msg"))
		if errObj, ok := payload["error"].(map[string]any); ok {
			if out.NodeID == "" {
				out.NodeID = jsonMapString(errObj, "node_id")
			}
			if out.RedirectURL == "" {
				out.RedirectURL = httpHubCenterURL(jsonMapString(errObj, "redirect_url"))
			}
			if code == "" {
				code = jsonMapString(errObj, "code")
			}
			if message == "" {
				message = jsonMapString(errObj, "message")
			}
		}
	}
	if out.NodeID == "" {
		out.NodeID = parseBoundNodeID(message)
	}
	if out.NodeID == "" {
		out.NodeID = parseBoundNodeID(string(body))
	}
	bound := strings.EqualFold(code, officialTenantBoundCode) ||
		out.NodeID != "" ||
		strings.Contains(strings.ToLower(message), "bound to node") ||
		strings.Contains(strings.ToLower(string(body)), "bound to node")
	if !bound {
		return hubCenterBindingRedirect{}, false
	}
	if header != nil {
		if out.NodeID == "" {
			out.NodeID = strings.TrimSpace(header.Get(officialRedirectNodeHeader))
		}
		if out.RedirectURL == "" {
			out.RedirectURL = httpHubCenterURL(header.Get(officialRedirectURLHeader))
		}
		if out.RedirectURL == "" {
			out.RedirectURL = httpHubCenterURL(bindingRedirectBaseURL(header.Get("Location")))
		}
	}
	return out, true
}

func firstNonEmptyString(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func sameHubCenterURL(a, b string) bool {
	left := normalizeHubCenterURLOne(a)
	right := normalizeHubCenterURLOne(b)
	return left != "" && left == right
}

func httpHubCenterURL(raw string) string {
	u := normalizeHubCenterURLOne(raw)
	parsed, err := url.Parse(u)
	if err != nil || parsed.Host == "" {
		return ""
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return ""
	}
	if parsed.User != nil {
		return ""
	}
	return u
}

func bindingRedirectBaseURL(raw string) string {
	raw = strings.TrimSpace(raw)
	raw = strings.TrimSuffix(raw, "/api/llm/v1/chat/completions")
	return normalizeHubCenterURLOne(raw)
}

func parseBoundNodeID(msg string) string {
	const marker = "tenant bound to node "
	lower := strings.ToLower(msg)
	idx := strings.Index(lower, marker)
	if idx < 0 {
		return ""
	}
	rest := strings.TrimSpace(msg[idx+len(marker):])
	if rest == "" {
		return ""
	}
	end := len(rest)
	for i, r := range rest {
		if r == ',' || r == ' ' || r == ';' || r == '"' {
			end = i
			break
		}
	}
	return strings.TrimSpace(rest[:end])
}

func jsonMapString(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	s, _ := m[key].(string)
	return strings.TrimSpace(s)
}

func (c *MaClawProviderClient) resolveBindingRedirect(redirect hubCenterBindingRedirect) string {
	if url := httpHubCenterURL(redirect.RedirectURL); url != "" {
		c.RememberNodeURL(redirect.NodeID, url)
		return url
	}
	if strings.TrimSpace(redirect.NodeID) == "" {
		return ""
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return httpHubCenterURL(c.nodeURLs[strings.TrimSpace(redirect.NodeID)])
}

func (c *MaClawProviderClient) applyBindingRedirect(ctx context.Context, tenantID string, redirect hubCenterBindingRedirect, tried map[string]struct{}, targets []string) ([]string, string, error) {
	owner := c.resolveBindingRedirect(redirect)
	if owner == "" {
		log.Printf("[maclaw-provider] tenant %s bound to %s but owner URL is unknown", tenantID, redirect.NodeID)
		return targets, "", nil
	}
	ownerKey := normalizeHubCenterURLOne(owner)
	c.mu.Lock()
	now := time.Now()
	gatewayHeld := c.gatewayTimedOutLocked(ownerKey, now)
	cooling := c.coolingDownLocked(ownerKey, now) || c.excludedLocked(ownerKey, now)
	c.mu.Unlock()
	if gatewayHeld {
		return targets, owner, errGatewayOwnerHeld
	}
	if _, seen := tried[ownerKey]; seen || cooling {
		return targets, owner, ownerUnreachableError(redirect.NodeID, owner, nil)
	}
	if err := c.probeHubCenterReachable(ctx, owner); err != nil {
		log.Printf("[maclaw-provider] tenant %s bound to %s but owner %s failed probe: %v", tenantID, redirect.NodeID, owner, err)
		if requestCanceled(ctx, err) {
			if ctx != nil && ctx.Err() != nil {
				return targets, owner, ctx.Err()
			}
			return targets, owner, err
		}
		// Accounting (exclusion, failure count, threshold release) happens once
		// in failRequiredOwner at the call site; doing it here as well would
		// count a single dead-owner observation twice.
		return targets, owner, ownerUnreachableError(redirect.NodeID, owner, err)
	}
	log.Printf("[maclaw-provider] tenant %s bound to %s; redirecting official LLM to %s", tenantID, redirect.NodeID, owner)
	return append([]string{owner}, targets...), owner, nil
}

func (c *MaClawProviderClient) probeHubCenterReachable(ctx context.Context, baseURL string) error {
	baseURL = normalizeHubCenterURLOne(baseURL)
	if baseURL == "" {
		return fmt.Errorf("empty hubcenter url")
	}
	timeout := officialOwnerProbeTimeout
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	if ctx == nil {
		ctx = context.Background()
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, baseURL+"/api/client/quality", nil)
	if err != nil {
		return err
	}
	base := c.httpClient()
	probeClient := &http.Client{Timeout: timeout}
	if base != nil {
		probeClient.Transport = base.Transport
	}
	resp, err := probeClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	// Any HTTP response means the process accepted the connection. A 5xx on
	// /api/client/quality must not block the official LLM hop.
	return nil
}

// probeHubCenterChatHeaders posts an empty chat body and waits only for
// response headers. Quality staying green is not enough: nginx can still cut
// the chat route. Any status other than 502/504 means headers arrived. A
// transport error or those two proxy statuses keeps the node excluded.
func (c *MaClawProviderClient) probeHubCenterChatHeaders(ctx context.Context, baseURL string) error {
	baseURL = normalizeHubCenterURLOne(baseURL)
	if baseURL == "" {
		return fmt.Errorf("empty hubcenter url")
	}
	const timeout = 5 * time.Second
	if ctx == nil {
		ctx = context.Background()
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(probeCtx, http.MethodPost, baseURL+"/api/llm/v1/chat/completions", bytes.NewReader([]byte("{}")))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	base := c.httpClient()
	probeClient := &http.Client{Timeout: timeout}
	if base != nil {
		probeClient.Transport = base.Transport
	}
	resp, err := probeClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	if resp.StatusCode == http.StatusBadGateway || resp.StatusCode == http.StatusGatewayTimeout {
		return fmt.Errorf("chat headers status %d", resp.StatusCode)
	}
	return nil
}

func ownerUnreachableError(nodeID, owner string, err error) error {
	nodeID = strings.TrimSpace(nodeID)
	if nodeID == "" {
		nodeID = "unknown"
	}
	if strings.TrimSpace(owner) != "" || err != nil {
		log.Printf("[maclaw-provider] tenant bound to node %s owner=%s unreachable: %v", nodeID, owner, err)
	}
	return fmt.Errorf("%w: tenant bound to node %s but owner is unreachable", corellm.ErrOfficialOwnerUnreachable, nodeID)
}

func bindingLoopFailure(nodeID, owner string, lastErr error) error {
	if errors.Is(lastErr, corellm.ErrOfficialOwnerUnreachable) {
		return lastErr
	}
	return ownerUnreachableError(nodeID, owner, lastErr)
}

// ForwardStream sends an LLM streaming request to HubCenter. The caller must
// close the returned response body.
func (c *MaClawProviderClient) ForwardStream(ctx context.Context, body []byte, tenantID string, serviceGroupIDs ...string) (*http.Response, error) {
	baseClient := c.httpClient()
	targets := c.orderedTargets(tenantID)
	if len(targets) == 0 {
		return nil, fmt.Errorf("maclaw official provider: no HubCenter URL configured")
	}
	hubID, token := c.ensureCredentials()
	if hubID == "" || token == "" {
		return nil, fmt.Errorf("maclaw official provider: hub not registered to HubCenter yet")
	}

	httpClient := streamHTTPClientFrom(baseClient)
	tried := make(map[string]struct{}, len(targets))
	gatewayRetried := make(map[string]struct{}, len(targets))
	var outcome officialGatewayOutcome
	var lastGateway bool
	var lastErr error
	var requiredOwner, requiredNodeID string
	var sawBindingRedirect bool
	for attempts := 0; len(targets) > 0 && attempts < maxOfficialHubCenterAttempts; {
		target := targets[0]
		targets = targets[1:]
		key := normalizeHubCenterURLOne(target)
		if key == "" {
			continue
		}
		if _, ok := tried[key]; ok {
			continue
		}
		tried[key] = struct{}{}
		attempts++
		resp, err := c.forwardStreamTo(ctx, httpClient, target, body, hubID, token, tenantID, serviceGroupIDs...)
		if err != nil {
			if requiredOwner != "" && sameHubCenterURL(key, requiredOwner) {
				ownerErr, released := c.failRequiredOwnerUnlessCanceled(ctx, requiredNodeID, requiredOwner, err)
				if released {
					lastGateway = false
					continue
				}
				return nil, ownerErr
			}
			lastErr = err
			lastGateway = false
			log.Printf("[maclaw-provider] streaming LLM upstream failed hubcenter=%s err=%v; trying next candidate", target, err)
			continue
		}
		// Retrying is safe only before any stream bytes are returned to the caller.
		// Preserve an application JSON error for the caller; it may represent a
		// request that already reached the provider and must not be replayed.
		var failureBody []byte
		if resp.StatusCode == http.StatusConflict || resp.StatusCode >= 500 {
			failureBody, _ = io.ReadAll(resp.Body)
			resp.Body = io.NopCloser(bytes.NewReader(failureBody))
		}
		if redirect, ok := parseHubCenterBindingRedirect(resp.StatusCode, failureBody, resp.Header); ok {
			_ = resp.Body.Close()
			sawBindingRedirect = true
			next, owner, stop := c.applyBindingRedirect(ctx, tenantID, redirect, tried, targets)
			if errors.Is(stop, errGatewayOwnerHeld) {
				retry, gerr := c.adoptGatewayRedirect(ctx, redirect, owner, key, gatewayRetried, &outcome)
				if !retry {
					return nil, gerr
				}
				delete(tried, key)
				targets = append([]string{target}, next...)
				requiredOwner, requiredNodeID = "", ""
				lastGateway = true
				continue
			}
			if stop != nil {
				ownerErr, released := c.failRequiredOwnerUnlessCanceled(ctx, redirect.NodeID, owner, stop)
				if released {
					targets = next
					lastGateway = false
					continue
				}
				return nil, ownerErr
			}
			if owner != "" {
				requiredOwner = owner
				requiredNodeID = firstNonEmptyString(redirect.NodeID, requiredNodeID)
			}
			targets = next
			lastErr = fmt.Errorf("maclaw official: stream upstream HTTP %d", resp.StatusCode)
			lastGateway = false
			continue
		}
		if hubCenterGatewayTimeout(resp.StatusCode, failureBody) {
			_ = resp.Body.Close()
			requiredOwner, requiredNodeID = c.noteRequiredGatewayTimeout(ctx, key, requiredOwner, requiredNodeID, resp.StatusCode, &outcome)
			lastGateway = true
			lastErr = fmt.Errorf("maclaw official: stream upstream HTTP %d", resp.StatusCode)
			log.Printf("[maclaw-provider] streaming LLM upstream gateway timeout hubcenter=%s status=%d; trying next candidate", target, resp.StatusCode)
			continue
		}
		if shouldFailoverHubCenter(resp.StatusCode, failureBody, nil) {
			_ = resp.Body.Close()
			if requiredOwner != "" && sameHubCenterURL(key, requiredOwner) {
				ownerErr, released := c.failRequiredOwnerUnlessCanceled(ctx, requiredNodeID, requiredOwner, fmt.Errorf("HTTP %d", resp.StatusCode))
				if released {
					lastGateway = false
					continue
				}
				return nil, ownerErr
			}
			if hubCenterAllProvidersFailed(failureBody) {
				// Same soft-skip as the non-streaming path: a pool-wide failure
				// must not make every later request pay this node's probe-wait.
				c.markOwnerPoolUnhealthy(key)
			}
			lastErr = fmt.Errorf("maclaw official: stream upstream HTTP %d", resp.StatusCode)
			lastGateway = false
			log.Printf("[maclaw-provider] streaming LLM upstream failed hubcenter=%s status=%d; trying next candidate", target, resp.StatusCode)
			continue
		}
		c.rememberSuccessfulTarget(tenantID, target)
		return resp, nil
	}
	if lastGateway {
		if gerr := outcome.err(); gerr != nil {
			return nil, gerr
		}
	}
	c.recordFailure()
	if lastErr == nil {
		lastErr = fmt.Errorf("maclaw official: no HubCenter candidates available")
	}
	if sawBindingRedirect {
		return nil, bindingLoopFailure(requiredNodeID, requiredOwner, lastErr)
	}
	return nil, lastErr
}

// ForwardStreamWithQuote sends a pinned stream to the exact HubCenter node
// which issued the quote. Unlike the legacy streaming path it deliberately
// never retries another HubCenter node: a retry would no longer be guaranteed
// to use the quoted provider route and time-of-use price.
func (c *MaClawProviderClient) ForwardStreamWithQuote(ctx context.Context, quote OfficialPricingQuote, body []byte, tenantID string, serviceGroupIDs ...string) (*http.Response, error) {
	if strings.TrimSpace(quote.Token) == "" || strings.TrimSpace(quote.targetURL) == "" || !quote.ExpiresAt.After(time.Now().UTC()) {
		return nil, fmt.Errorf("maclaw official provider: invalid or expired pricing quote")
	}
	hubID, token := c.ensureCredentials()
	if hubID == "" || token == "" {
		return nil, fmt.Errorf("maclaw official provider: hub not registered to HubCenter yet")
	}
	resp, err := c.forwardStreamToWithQuote(ctx, streamHTTPClientFrom(c.httpClient()), quote.targetURL, body, hubID, token, tenantID, quote, serviceGroupIDs...)
	if err != nil {
		if !requestCanceled(ctx, err) {
			c.markOwnerPoolUnhealthy(quote.targetURL)
			c.clearTenantPin(tenantID, quote.targetURL)
		}
		return nil, err
	}
	if resp == nil {
		return nil, nil
	}
	if resp.StatusCode == http.StatusBadGateway || resp.StatusCode == http.StatusServiceUnavailable || resp.StatusCode == http.StatusGatewayTimeout {
		// A proxy page arrives before any stream bytes. Read enough to tell a
		// gateway cut from a JSON pool error, then either abandon the quote or
		// hand the original body back to the caller.
		failureBody, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
		if hubCenterGatewayTimeout(resp.StatusCode, failureBody) {
			_ = resp.Body.Close()
			c.noteGatewayTimeout(quote.targetURL)
			c.clearTenantPin(tenantID, quote.targetURL)
			log.Printf("[maclaw-provider] quoted stream hubcenter %s gateway status %d; abandoning quote", quote.targetURL, resp.StatusCode)
			return c.ForwardStream(ctx, body, tenantID, serviceGroupIDs...)
		}
		resp.Body = io.NopCloser(io.MultiReader(bytes.NewReader(failureBody), resp.Body))
		if resp.StatusCode == http.StatusServiceUnavailable && hubCenterAllProvidersFailed(failureBody) {
			c.markOwnerPoolUnhealthy(quote.targetURL)
			c.clearTenantPin(tenantID, quote.targetURL)
		}
	}
	return resp, nil
}

func (c *MaClawProviderClient) forwardStreamTo(ctx context.Context, httpClient *http.Client, targetURL string, body []byte, hubID, token, tenantID string, serviceGroupIDs ...string) (*http.Response, error) {
	endpoint := strings.TrimRight(targetURL, "/") + "/api/llm/v1/chat/completions"
	wireBody, gzipped := c.prepareTargetRequestBody(targetURL, body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(wireBody))
	if err != nil {
		return nil, fmt.Errorf("maclaw official: create stream request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if gzipped {
		req.Header.Set("Content-Encoding", "gzip")
	}
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Hub-ID", hubID)
	req.Header.Set("X-Tenant-ID", tenantID)
	if serviceGroupID := firstNonEmptyServiceGroupID(serviceGroupIDs); serviceGroupID != "" {
		req.Header.Set("X-MaClaw-Service-Group-ID", serviceGroupID)
	}
	applyOfficialForwardMeta(req, ctx)
	resp, err := c.doTargetRequestWithGzipFallback(httpClient, targetURL, req, body)
	if err != nil {
		return nil, fmt.Errorf("maclaw official: stream forward failed: %w", err)
	}
	return resp, nil
}

func (c *MaClawProviderClient) forwardStreamToWithQuote(ctx context.Context, httpClient *http.Client, targetURL string, body []byte, hubID, token, tenantID string, quote OfficialPricingQuote, serviceGroupIDs ...string) (*http.Response, error) {
	endpoint := strings.TrimRight(targetURL, "/") + "/api/llm/v1/chat/completions"
	send := func(reuseBody bool, digest string) (*http.Response, error) {
		var (
			req     *http.Request
			err     error
			rawBody []byte
		)
		if reuseBody {
			req, err = http.NewRequestWithContext(ctx, http.MethodPost, endpoint, nil)
		} else {
			rawBody = body
			wireBody, gzipped := c.prepareTargetRequestBody(targetURL, rawBody)
			req, err = http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(wireBody))
			if err == nil && gzipped {
				req.Header.Set("Content-Encoding", "gzip")
			}
		}
		if err != nil {
			return nil, fmt.Errorf("maclaw official: create quoted stream request: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept-Encoding", "identity")
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Hub-ID", hubID)
		req.Header.Set("X-Tenant-ID", tenantID)
		req.Header.Set(llmpool.PricingQuoteHeader, quote.Token)
		if reuseBody {
			req.Header.Set(llmpool.QuoteBodyReuseHeader, "1")
			req.Header.Set(llmpool.RequestDigestHeader, digest)
		}
		if serviceGroupID := firstNonEmptyServiceGroupID(serviceGroupIDs); serviceGroupID != "" {
			req.Header.Set("X-MaClaw-Service-Group-ID", serviceGroupID)
		}
		applyOfficialForwardMeta(req, ctx)
		resp, err := c.doTargetRequestWithGzipFallback(httpClient, targetURL, req, rawBody)
		if err != nil {
			return nil, fmt.Errorf("maclaw official: quoted stream forward failed: %w", err)
		}
		return resp, nil
	}

	digest, reuseBody := quote.canReuseBodyFor(body)
	resp, err := send(reuseBody, digest)
	if err != nil {
		return nil, err
	}
	if reuseBody && isQuoteBodyRequiredResponse(resp) {
		if resp.Body != nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
		}
		return send(false, "")
	}
	return resp, nil
}

func applyOfficialForwardMeta(req *http.Request, ctx context.Context) {
	if req == nil {
		return
	}
	meta := OfficialForwardMetaFrom(ctx)
	if requestID := strings.TrimSpace(meta.RequestID); requestID != "" {
		req.Header.Set("X-MaClaw-Request-ID", requestID)
	}
	if class := llmpool.NormalizeWorkloadClass(meta.WorkloadClass); llmpool.IsWorkloadClass(class) {
		req.Header.Set(llmpool.WorkloadClassHeader, class)
	}
	if resolved := strings.TrimSpace(meta.ResolvedModel); resolved != "" {
		req.Header.Set(llmpool.ResolvedModelHeader, resolved)
	}
	if clientModel := strings.TrimSpace(meta.ClientModel); clientModel != "" {
		req.Header.Set(llmpool.ClientModelHeader, clientModel)
	}
	if workflow := strings.TrimSpace(meta.WorkflowType); workflow != "" {
		req.Header.Set(llmpool.WorkflowTypeHeader, workflow)
	}
	if phase := strings.TrimSpace(meta.PhaseKind); phase != "" {
		req.Header.Set(llmpool.PhaseKindHeader, phase)
	}
	if task := strings.TrimSpace(meta.TaskType); task != "" {
		req.Header.Set(llmpool.TaskTypeHeader, task)
	}
	if session := strings.TrimSpace(meta.OpenCodeSession); session != "" {
		req.Header.Set(corelib.OpenCodeSessionHeader, session)
	}
}

func firstNonEmptyServiceGroupID(ids []string) string {
	for _, id := range ids {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

const defaultOfficialResponseHeaderTimeout = 120 * time.Second

// defaultOfficialHubCenterTransport is shared by fallback clients when no
// custom transport is attached, avoiding per-request Transport.Clone() calls
// that would destroy TCP/TLS/HTTP2 connection pooling.
var defaultOfficialHubCenterTransport = newOfficialHubCenterTransport(defaultOfficialResponseHeaderTimeout)

// officialStreamTransportCache caches cloned *http.Transport instances derived
// from caller-supplied transports that lacked a ResponseHeaderTimeout, so
// repeated streaming calls reuse pooled connections instead of cloning per call.
var officialStreamTransportCache sync.Map // map[*http.Transport]*http.Transport

// officialNonStreamTransportCache caches cloned *http.Transport instances with
// ResponseHeaderTimeout cleared for non-streaming quoted completions, so slow
// reasoning models (e.g. 120s-600s before HTTP headers) are bounded by
// http.Client.Timeout rather than the 120s streaming header timeout.
var officialNonStreamTransportCache sync.Map // map[*http.Transport]*http.Transport

func newOfficialHubCenterTransport(responseHeaderTimeout time.Duration) *http.Transport {
	if responseHeaderTimeout <= 0 {
		responseHeaderTimeout = defaultOfficialResponseHeaderTimeout
	}
	return &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          256,
		MaxIdleConnsPerHost:   64,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
		ResponseHeaderTimeout: responseHeaderTimeout,
		ReadBufferSize:        64 << 10,
		WriteBufferSize:       64 << 10,
	}
}

func (c *MaClawProviderClient) httpClient() *http.Client {
	if c == nil {
		return &http.Client{Timeout: 600 * time.Second, Transport: defaultOfficialHubCenterTransport}
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{Timeout: 600 * time.Second, Transport: defaultOfficialHubCenterTransport}
}

func (c *MaClawProviderClient) adminHTTPClient() *http.Client {
	base := c.httpClient()
	timeout := officialAdminRequestTimeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	client := &http.Client{Timeout: timeout, Transport: defaultOfficialHubCenterTransport}
	if base != nil && base.Transport != nil {
		client.Transport = base.Transport
	}
	return client
}

func (c *MaClawProviderClient) streamHTTPClient() *http.Client {
	base := c.httpClient()
	if c == nil || base == nil {
		return &http.Client{Transport: defaultOfficialHubCenterTransport}
	}
	return streamHTTPClientFrom(base)
}

func streamHTTPClientFrom(base *http.Client) *http.Client {
	// Streaming must never use a full-request Timeout (it would kill long SSE
	// responses). Always bound ResponseHeaderTimeout so hung upstreams fail fast.
	if base == nil {
		return &http.Client{Transport: defaultOfficialHubCenterTransport}
	}
	client := *base
	client.Timeout = 0
	if client.Transport == nil {
		// Unbounded base client (Timeout==0, Transport==nil): reuse the shared
		// pooled stream transport without mutating base.Transport.
		client.Transport = defaultOfficialHubCenterTransport
		return &client
	}
	// Preserve a custom transport when present, and reuse it directly when it
	// already bounds ResponseHeaderTimeout (the default for MaClawProviderClient)
	// so quotes, auth queries, and streams share one warm HTTP/2 connection pool.
	if transport, ok := client.Transport.(*http.Transport); ok && transport != nil {
		if transport.ResponseHeaderTimeout > 0 {
			return &client
		}
		if cached, ok := officialStreamTransportCache.Load(transport); ok {
			client.Transport = cached.(*http.Transport)
			return &client
		}
		clone := transport.Clone()
		clone.ResponseHeaderTimeout = defaultOfficialResponseHeaderTimeout
		actual, _ := officialStreamTransportCache.LoadOrStore(transport, clone)
		client.Transport = actual.(*http.Transport)
	}
	return &client
}

func nonStreamHTTPClientFrom(base *http.Client) *http.Client {
	if base == nil {
		return &http.Client{Timeout: 600 * time.Second, Transport: defaultOfficialHubCenterTransport}
	}
	transport, ok := base.Transport.(*http.Transport)
	if !ok || transport == nil || transport.ResponseHeaderTimeout <= 0 {
		return base
	}
	if base.Timeout > 0 && transport.ResponseHeaderTimeout >= base.Timeout {
		return base
	}
	client := *base
	if cached, ok := officialNonStreamTransportCache.Load(transport); ok {
		client.Transport = cached.(*http.Transport)
		return &client
	}
	clone := transport.Clone()
	clone.ResponseHeaderTimeout = 0
	actual, _ := officialNonStreamTransportCache.LoadOrStore(transport, clone)
	client.Transport = actual.(*http.Transport)
	return &client
}

// QueryAuthorization queries the tenant's LLM authorization status from HubCenter.
func (c *MaClawProviderClient) QueryAuthorization(ctx context.Context, tenantID string) (*TenantAuthorizationStatus, error) {
	targets := c.orderedTargets(tenantID)
	if len(targets) == 0 {
		return nil, fmt.Errorf("no HubCenter URL configured")
	}
	hubID, token := c.ensureCredentials()
	if hubID == "" || token == "" {
		return nil, fmt.Errorf("hub not registered to HubCenter yet")
	}
	httpClient := c.adminHTTPClient()
	var lastErr error
	tried := make(map[string]struct{}, len(targets))
	for _, targetURL := range targets {
		key := normalizeHubCenterURLOne(targetURL)
		if key == "" {
			continue
		}
		if _, ok := tried[key]; ok {
			continue
		}
		tried[key] = struct{}{}
		result, err := c.queryAuthorizationAt(ctx, httpClient, targetURL, hubID, token, tenantID)
		if err == nil {
			return result, nil
		}
		lastErr = err
		if !shouldFailoverAuthorization(err) {
			return nil, err
		}
		log.Printf("[maclaw-provider] QueryAuthorization failed hubcenter=%s err=%v; trying next candidate", targetURL, err)
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no HubCenter URL configured")
	}
	return nil, lastErr
}

func (c *MaClawProviderClient) queryAuthorizationAt(ctx context.Context, httpClient *http.Client, targetURL, hubID, token, tenantID string) (*TenantAuthorizationStatus, error) {
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	q := url.Values{}
	q.Set("hub_id", hubID)
	q.Set("tenant_id", tenantID)
	endpoint := fmt.Sprintf("%s/api/llm/v1/authorization?%s",
		strings.TrimRight(targetURL, "/"), q.Encode())

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Hub-ID", hubID)

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	c.observeTargetRequestEncoding(targetURL, resp)
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read authorization response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("authorization query failed (HTTP %d): %s", resp.StatusCode, string(body))
	}

	var result TenantAuthorizationStatus
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("parse authorization response: %w", err)
	}
	log.Printf("[maclaw-provider] QueryAuthorization OK: hub=%s tenant=%s allow_external=%v auths=%d",
		hubID, tenantID, result.AllowExternalProviders, len(result.Authorizations))
	return &result, nil
}

func shouldFailoverAuthorization(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	for _, code := range []string{"HTTP 400", "HTTP 401", "HTTP 403"} {
		if strings.Contains(msg, code) {
			return false
		}
	}
	return true
}

type PublishedOfficialHead struct {
	Published bool                        `json:"published"`
	Pipeline  string                      `json:"pipeline"`
	Head      *llmpool.ClassificationHead `json:"head,omitempty"`
}

func (c *MaClawProviderClient) PullPublishedOfficialHead(ctx context.Context) (*llmpool.ClassificationHead, error) {
	if c == nil {
		return nil, fmt.Errorf("maclaw client is nil")
	}
	c.mu.RLock()
	targetURL := c.boundURL
	c.mu.RUnlock()
	if targetURL == "" {
		return nil, fmt.Errorf("no HubCenter URL configured")
	}
	hubID, token := c.ensureCredentials()
	if hubID == "" || token == "" {
		return nil, fmt.Errorf("hub not registered to HubCenter yet")
	}
	q := url.Values{}
	q.Set("hub_id", hubID)
	endpoint := fmt.Sprintf("%s/api/llm/v1/official-class-head?%s", strings.TrimRight(targetURL, "/"), q.Encode())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Hub-ID", hubID)
	resp, err := c.adminHTTPClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("official class head pull failed (HTTP %d): %s", resp.StatusCode, string(body))
	}
	var published PublishedOfficialHead
	if err := json.Unmarshal(body, &published); err != nil {
		return nil, err
	}
	if !published.Published || published.Head == nil || !published.Head.Ready() {
		return nil, fmt.Errorf("official head is not published")
	}
	return published.Head, nil
}

// SetBoundURL updates the preferred HubCenter URL for unpinned tenants.
func (c *MaClawProviderClient) SetBoundURL(url string) {
	c.mu.Lock()
	c.boundURL = url
	c.failureCount = 0
	c.mu.Unlock()
}

// CurrentHubCenterURL returns the HubCenter URL currently used for forwarding.
func (c *MaClawProviderClient) CurrentHubCenterURL() string {
	if c == nil {
		return ""
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if strings.TrimSpace(c.boundURL) != "" {
		return c.boundURL
	}
	return c.Config.HubCenterURL
}

// SetRefreshCredentials sets the callback used to lazy-load hub credentials
// after registration completes (hub_id and hub_secret may be empty at init time).
func (c *MaClawProviderClient) SetRefreshCredentials(fn func() (string, string)) {
	c.mu.Lock()
	c.refreshCredentials = fn
	c.mu.Unlock()
}

// NeedsFailover returns true if the provider has accumulated enough failures
// to warrant switching to a different HubCenter node.
func (c *MaClawProviderClient) NeedsFailover() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.failureCount >= 3
}

func (c *MaClawProviderClient) recordFailure() {
	c.mu.Lock()
	c.failureCount++
	c.lastFailureAt = time.Now()
	c.mu.Unlock()
}

func (c *MaClawProviderClient) resetFailures() {
	c.mu.Lock()
	if c.failureCount > 0 {
		c.failureCount = 0
	}
	c.mu.Unlock()
}

// ---------------------------------------------------------------------------
// Authorization status (returned by HubCenter)
// ---------------------------------------------------------------------------

// TenantAuthorizationStatus is the response from HubCenter's authorization query.
type TenantAuthorizationStatus struct {
	HubID                  string                          `json:"hub_id"`
	TenantID               string                          `json:"tenant_id"`
	LookupTenantIDs        []string                        `json:"lookup_tenant_ids,omitempty"`
	AllowExternalProviders bool                            `json:"allow_external_providers"`
	Authorizations         []AuthorizationSummary          `json:"authorizations,omitempty"`
	ProviderBilling        []llmpool.ProviderBillingPolicy `json:"provider_billing,omitempty"`
}

// AuthorizationSummary mirrors HubCenter's tenant authorization summary.
type AuthorizationSummary struct {
	ID                     string  `json:"id"`
	HubID                  string  `json:"hub_id,omitempty"`
	TenantID               string  `json:"tenant_id,omitempty"`
	ServiceGroupID         string  `json:"service_group_id"`
	CreditsTotal           float64 `json:"credits_total"`
	CreditsUsed            float64 `json:"credits_used"`
	CreditsRemaining       float64 `json:"credits_remaining"`
	StartsAt               string  `json:"starts_at"`
	ExpiresAt              string  `json:"expires_at"`
	Status                 string  `json:"status"`
	Active                 bool    `json:"active"`
	AllowExternalProviders bool    `json:"allow_external_providers"`
	Source                 string  `json:"source"`
	CardOrderID            string  `json:"card_order_id,omitempty"`
}

// ---------------------------------------------------------------------------
// Registry injection helpers
// ---------------------------------------------------------------------------

// ComputeStoreURL builds the HubCenter compute store URL with tenant context
// for the "购买算力" button on the Hub admin panel.
func ComputeStoreURL(hubCenterURL, hubID, tenantID, adminEmail string) string {
	base := strings.TrimRight(hubCenterURL, "/")
	v := url.Values{}
	v.Set("hub_id", hubID)
	v.Set("tenant_id", tenantID)
	v.Set("email", adminEmail)
	return base + "/compute-store?" + v.Encode()
}

// EnsureBuiltinProvider ensures the MaClaw Official provider exists in the registry.
// Returns true if it was added (registry was modified).
func EnsureBuiltinProvider(reg *Registry) bool {
	for i := range reg.ModelServiceGroups {
		if strings.EqualFold(strings.TrimSpace(reg.ModelServiceGroups[i].ID), MaClawOfficialServiceGroupID) {
			return ensureBuiltinProviderServiceGroupPolicy(&reg.ModelServiceGroups[i])
		}
	}
	// Add the builtin service group
	reg.ModelServiceGroups = append([]ModelServiceGroup{{
		ID:           MaClawOfficialServiceGroupID,
		Name:         MaClawOfficialServiceGroupName,
		Description:  MaClawOfficialServiceGroupDesc,
		AccessPolicy: AccessPolicyGrantRequired,
		Models: []ModelServiceModel{
			{
				Name:        "auto",
				Description: "自动选择最佳模型",
				ProviderIDs: []string{MaClawOfficialProviderID},
			},
		},
	}}, reg.ModelServiceGroups...)
	return true
}

func ensureBuiltinProviderServiceGroupPolicy(group *ModelServiceGroup) bool {
	if group == nil {
		return false
	}
	if !isDefaultMaClawOfficialServiceGroup(*group) {
		return false
	}
	if NormalizeAccessPolicy(group.AccessPolicy) != AccessPolicyFree {
		return false
	}
	group.AccessPolicy = AccessPolicyGrantRequired
	return true
}

func isDefaultMaClawOfficialServiceGroup(group ModelServiceGroup) bool {
	if !strings.EqualFold(strings.TrimSpace(group.ID), MaClawOfficialServiceGroupID) {
		return false
	}
	if strings.TrimSpace(group.Description) != MaClawOfficialServiceGroupDesc {
		return false
	}
	if len(group.Models) != 1 {
		return false
	}
	model := group.Models[0]
	if strings.TrimSpace(model.Name) != "auto" {
		return false
	}
	if len(model.ProviderIDs) != 1 || !IsBuiltinProvider(model.ProviderIDs[0]) {
		return false
	}
	return true
}
