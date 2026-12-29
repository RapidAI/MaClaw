package llmservice

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	corellm "github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/RapidAI/CodeClaw/corelib/llmpool"
	"github.com/RapidAI/CodeClaw/corelib/providerauth"
)

var proxyDebugSecretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(authorization\s*[:=]\s*bearer\s+)[^\s,"'}]+`),
	regexp.MustCompile(`(?i)((?:"|')?[\w-]*(?:api[_-]?key|access[_-]?token|accessToken|refresh[_-]?token|refreshToken|secret|password)[\w-]*(?:"|')?\s*[:=]\s*(?:"|')?)[^"',\s}]+`),
}

const proxySystemFreeAliasServiceGroupID = "system-free"

var proxyComputeFallbackServiceGroupIDs = []string{"redeem", "maclaw-official"}

var proxyServiceGroupAliasLogLast atomic.Int64

func logProxyServiceGroupAliasResolution(requestedGroupID, matchedGroupID, model, hubID, tenantID string) {
	now := time.Now().UnixNano()
	last := proxyServiceGroupAliasLogLast.Load()
	if now-last < int64(time.Minute) {
		return
	}
	if !proxyServiceGroupAliasLogLast.CompareAndSwap(last, now) {
		return
	}
	log.Printf("[llm-proxy] resolved service_group alias requested=%s matched=%s model=%s hub=%s tenant=%s", requestedGroupID, matchedGroupID, model, hubID, tenantID)
}

// ProxyConfig holds runtime dependencies for the LLM proxy.
type ProxyConfig struct {
	Service     *Service
	AuthChecker *AuthorizationChecker
	Cache       *llmpool.Cache
	Concurrency *llmpool.ConcurrencyController
	Resilience  *llmpool.ResilienceController
	Usage       llmpool.UsageRecorder
	HTTPClient  *http.Client
	NodeID      string // current HubCenter node ID for binding checks

	// TokenBank settles the owner's earning when the provider that answered is
	// one of their shared models (§5). Nil disables Token Bank settlement
	// entirely, which is what a deployment without the feature configured
	// should do — the hook is a no-op rather than a wiring error.
	TokenBank TokenBankSettler

	// CheckBinding validates that this node is the bound node for the tenant.
	// Returns (allowed, redirectNodeID). If nil, binding checks are skipped.
	CheckBinding func(ctx context.Context, hubID, tenantID string) (allowed bool, redirectNodeID string)

	// ReleaseBinding tombstones this hub's leases on a (presumably dead)
	// HubCenter node so tenants can rebind immediately. If nil, the release
	// endpoint reports zero releases (node has no HA binding manager).
	ReleaseBinding func(ctx context.Context, hubID, nodeID string) (int, error)

	// VerifyHubSecret authenticates the hub before ReleaseBinding may run.
	VerifyHubSecret func(ctx context.Context, hubID, rawSecret string) error

	// LookupNodeURL maps a HubCenter node ID to its client-facing base URL.
	// Used to populate 409 redirect_url so Hub can jump to the tenant owner.
	LookupNodeURL func(nodeID string) string

	// LookupAccessPeer maps a cluster node ID to its HA transport URL.
	LookupAccessPeer func(nodeID string) (internalURL string, reachable bool, rttMs int64)
	// SignPeerRequest authenticates an internal HA hop to another node.
	SignPeerRequest func(*http.Request) error
	// ClusterSecret is sent as Bearer on HA hops when configured.
	ClusterSecret func() string
	// ListAccessNodes returns cluster nodes for the provider access-scope UI.
	ListAccessNodes func() []AccessNodeView

	// Quotes pins one Hub-issued official request to a single HubCenter route
	// and the provider's resolved time-of-use price. Nil keeps compatibility for
	// direct/internal callers, while the public HTTP endpoint fails closed when
	// a supplied quote is invalid.
	Quotes *ProxyQuoteStore
	// Attempts retains the final, non-sensitive billing fact for quoted official
	// requests. Hub uses it only to settle an already-sent reservation after a
	// response/trailer was lost in transit.
	Attempts *ProxyBillingAttemptStore
}

const proxyQuoteTTL = 2 * time.Minute

const proxyBillingAttemptTTL = 30 * time.Minute

// A completed upstream call must remain reconcilable even if the client has
// already disconnected and canceled its HTTP request context.
const proxyBillingAttemptPersistenceTimeout = 5 * time.Second

// ProxyBillingAttempt is the authenticated reconciliation fact for one
// completed official attempt. It deliberately excludes quote tokens, prompts,
// completions and provider credentials.
type ProxyBillingAttempt struct {
	HubID           string                       `json:"hub_id"`
	TenantID        string                       `json:"tenant_id"`
	RequestID       string                       `json:"request_id"`
	StatusCode      int                          `json:"status_code"`
	ProviderID      string                       `json:"provider_id"`
	PricingSnapshot llmpool.TokenPricingSnapshot `json:"pricing_snapshot"`
	CompletedAt     time.Time                    `json:"completed_at"`
}

// ProxyBillingAttemptRepository keeps reconciliation facts available across a
// HubCenter restart. Records are deliberately first-write-wins: the Hub's sent
// reservation can only be settled from the first completed upstream attempt.
// Implementations must not apply a time-based retention policy unless Hub has
// acknowledged that the corresponding reservation was settled.
type ProxyBillingAttemptRepository interface {
	RecordProxyBillingAttempt(ctx context.Context, attempt ProxyBillingAttempt) (inserted bool, err error)
	GetProxyBillingAttempt(ctx context.Context, hubID, tenantID, requestID string) (ProxyBillingAttempt, bool, error)
}

type ProxyBillingAttemptStore struct {
	mu         sync.Mutex
	items      map[string]ProxyBillingAttempt
	repository ProxyBillingAttemptRepository
	batcher    *BillingWriteBatcher
	lastSweep  time.Time
}

func NewProxyBillingAttemptStore(repository ...ProxyBillingAttemptRepository) *ProxyBillingAttemptStore {
	var durable ProxyBillingAttemptRepository
	if len(repository) > 0 {
		durable = repository[0]
	}
	return &ProxyBillingAttemptStore{items: make(map[string]ProxyBillingAttempt), repository: durable}
}

// SetBillingWriteBatcher routes attempt inserts through the shared batcher so
// they commit in the same transaction as concurrent usage records.
func (s *ProxyBillingAttemptStore) SetBillingWriteBatcher(batcher *BillingWriteBatcher) {
	if s == nil {
		return
	}
	s.batcher = batcher
}

func proxyBillingAttemptKey(hubID, tenantID, requestID string) string {
	return strings.ToLower(strings.TrimSpace(hubID)) + "\x00" + strings.ToLower(strings.TrimSpace(tenantID)) + "\x00" + strings.TrimSpace(requestID)
}

func validProxyBillingAttempt(attempt ProxyBillingAttempt) bool {
	return strings.TrimSpace(attempt.HubID) != "" && strings.TrimSpace(attempt.TenantID) != "" &&
		strings.TrimSpace(attempt.RequestID) != "" && strings.TrimSpace(attempt.ProviderID) != "" && !attempt.CompletedAt.IsZero()
}

// RecordContext durably records the immutable attempt before retaining the
// short-lived in-process cache. Callers must surface an error: swallowing it
// after the upstream request completed would make a lost response impossible
// for Hub to reconcile after this process restarts.
func (s *ProxyBillingAttemptStore) RecordContext(ctx context.Context, attempt ProxyBillingAttempt) error {
	if s == nil || strings.TrimSpace(attempt.HubID) == "" || strings.TrimSpace(attempt.TenantID) == "" || strings.TrimSpace(attempt.RequestID) == "" || strings.TrimSpace(attempt.ProviderID) == "" || attempt.CompletedAt.IsZero() {
		return nil
	}
	if s.repository != nil || s.batcher != nil {
		var (
			inserted bool
			err      error
		)
		if s.batcher != nil {
			inserted, err = s.batcher.writeAttempt(attempt)
		} else {
			inserted, err = s.repository.RecordProxyBillingAttempt(ctx, attempt)
		}
		if err != nil {
			return err
		}
		if !inserted && s.repository != nil {
			// A prior process (or a duplicate request) already owns the immutable
			// fact. Cache that canonical value rather than the new candidate.
			stored, ok, err := s.repository.GetProxyBillingAttempt(ctx, attempt.HubID, attempt.TenantID, attempt.RequestID)
			if err != nil {
				return err
			}
			if ok {
				attempt = stored
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	if now.Sub(s.lastSweep) >= proxyBillingAttemptTTL/2 {
		for key, item := range s.items {
			if !item.CompletedAt.Add(proxyBillingAttemptTTL).After(now) {
				delete(s.items, key)
			}
		}
		s.lastSweep = now
	}
	// A billing attempt is the final, HubCenter-authenticated reconciliation
	// fact for one Hub request ID. Keep the first completed attempt so a retry
	// or an accidental duplicate execution can never rewrite the amount that
	// Hub uses to settle its already-sent reservation.
	key := proxyBillingAttemptKey(attempt.HubID, attempt.TenantID, attempt.RequestID)
	if _, exists := s.items[key]; exists {
		return nil
	}
	s.items[key] = attempt
	return nil
}

// Record is retained for direct and test callers which do not have a request
// context. Production proxy paths use RecordContext and log persistence errors.
func (s *ProxyBillingAttemptStore) Record(attempt ProxyBillingAttempt) {
	_ = s.RecordContext(context.Background(), attempt)
}

func (s *ProxyBillingAttemptStore) Get(hubID, tenantID, requestID string) (ProxyBillingAttempt, bool) {
	attempt, ok, _ := s.GetContext(context.Background(), hubID, tenantID, requestID)
	return attempt, ok
}

func (s *ProxyBillingAttemptStore) GetContext(ctx context.Context, hubID, tenantID, requestID string) (ProxyBillingAttempt, bool, error) {
	if s == nil {
		return ProxyBillingAttempt{}, false, nil
	}
	s.mu.Lock()
	key := proxyBillingAttemptKey(hubID, tenantID, requestID)
	attempt, ok := s.items[key]
	if ok && attempt.CompletedAt.Add(proxyBillingAttemptTTL).After(time.Now().UTC()) {
		s.mu.Unlock()
		return attempt, true, nil
	}
	if ok {
		delete(s.items, key)
	}
	s.mu.Unlock()
	if s.repository == nil {
		return ProxyBillingAttempt{}, false, nil
	}
	attempt, ok, err := s.repository.GetProxyBillingAttempt(ctx, hubID, tenantID, requestID)
	if err != nil || !ok {
		return ProxyBillingAttempt{}, ok, err
	}
	if !validProxyBillingAttempt(attempt) {
		return ProxyBillingAttempt{}, false, fmt.Errorf("durable billing attempt is invalid")
	}
	s.mu.Lock()
	s.items[key] = attempt
	s.mu.Unlock()
	return attempt, true, nil
}

// ProxyQuote is a HubCenter-owned, short-lived dispatch commitment. The token
// authorizing it is opaque and lives only in ProxyQuoteStore; this public
// snapshot is safe to return to Hub for admission control and audit.
type ProxyQuote struct {
	Token         string `json:"-"`
	RequestDigest string `json:"-"`
	Claimed       bool   `json:"-"`
	// cachedRawBody / cachedBody are process-local, never serialized, and
	// released immediately on Claim or TTL sweep so /chat/completions can reuse
	// the payload already uploaded to /quotes without re-uploading or re-parsing.
	cachedRawBody []byte
	cachedBody    map[string]any
	// MemberID is the token-bank member this quote priced. Empty for an
	// ordinary provider. The claim dials this member first. If that member
	// fails before any business bytes reach the client, another provider may
	// finish the request and is billed at its own price.
	MemberID             string                       `json:"member_id,omitempty"`
	HubID                string                       `json:"hub_id"`
	TenantID             string                       `json:"tenant_id"`
	RequestID            string                       `json:"request_id"`
	ServiceGroupID       string                       `json:"service_group_id"`
	LogicalModel         string                       `json:"logical_model"`
	ProviderID           string                       `json:"provider_id"`
	UpstreamModel        string                       `json:"upstream_model"`
	Pricing              llmpool.ResolvedTokenPricing `json:"pricing"`
	PricingSource        string                       `json:"pricing_source,omitempty"`
	ProviderMultiplier   float64                      `json:"provider_multiplier"`
	CapabilityMultiplier float64                      `json:"capability_multiplier,omitempty"`
	ExpiresAt            time.Time                    `json:"expires_at"`
}

const (
	defaultProxyQuoteMaxCachedBytes     int64 = 64 << 20 // 64 MiB total across in-flight quotes
	defaultProxyQuoteMaxSingleBodyBytes int64 = 8 << 20  // 8 MiB per single quote
)

// ProxyQuoteStore is intentionally process-local: HubCenter node binding
// already routes a tenant to one owner. A quote is never regenerated from a
// token; missing, expired, mismatched, or already-claimed quotes are rejected.
type ProxyQuoteStore struct {
	mu                 sync.Mutex
	items              map[string]ProxyQuote
	lastSweep          time.Time
	cachedBodyBytes    int64
	maxCachedBodyBytes int64
}

func NewProxyQuoteStore() *ProxyQuoteStore {
	return &ProxyQuoteStore{
		items:              make(map[string]ProxyQuote),
		maxCachedBodyBytes: defaultProxyQuoteMaxCachedBytes,
	}
}

func (s *ProxyQuoteStore) Put(quote ProxyQuote) (ProxyQuote, error) {
	if s == nil {
		return ProxyQuote{}, fmt.Errorf("pricing quotes are not configured")
	}
	if strings.TrimSpace(quote.HubID) == "" || strings.TrimSpace(quote.TenantID) == "" ||
		strings.TrimSpace(quote.RequestID) == "" || strings.TrimSpace(quote.ProviderID) == "" ||
		strings.TrimSpace(quote.LogicalModel) == "" || strings.TrimSpace(quote.RequestDigest) == "" || quote.ExpiresAt.IsZero() {
		return ProxyQuote{}, fmt.Errorf("invalid pricing quote")
	}
	if strings.TrimSpace(quote.PricingSource) == "" {
		quote.PricingSource = llmpool.PricingSourceProvider
	}
	if quote.PricingSource != llmpool.PricingSourceProvider && quote.PricingSource != llmpool.PricingSourceServiceGroupOverride {
		return ProxyQuote{}, fmt.Errorf("invalid pricing quote source")
	}
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return ProxyQuote{}, fmt.Errorf("generate pricing quote token: %w", err)
	}
	quote.Token = fmt.Sprintf("q_%x", buf)
	quote.ExpiresAt = quote.ExpiresAt.UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	sweepExpired := func() {
		for token, item := range s.items {
			if !item.ExpiresAt.After(now) {
				s.cachedBodyBytes -= int64(len(item.cachedRawBody))
				delete(s.items, token)
			}
		}
		if s.cachedBodyBytes < 0 {
			s.cachedBodyBytes = 0
		}
		s.lastSweep = now
	}
	if now.Sub(s.lastSweep) >= proxyQuoteTTL/2 {
		sweepExpired()
	}
	if len(quote.cachedRawBody) > 0 {
		limit := s.maxCachedBodyBytes
		if limit <= 0 {
			limit = defaultProxyQuoteMaxCachedBytes
		}
		size := int64(len(quote.cachedRawBody))
		if size <= defaultProxyQuoteMaxSingleBodyBytes && s.cachedBodyBytes+size > limit {
			// Reclaim expired quote bodies immediately under memory pressure.
			sweepExpired()
		}
		if size <= defaultProxyQuoteMaxSingleBodyBytes && s.cachedBodyBytes+size <= limit {
			s.cachedBodyBytes += size
		} else {
			quote.cachedRawBody = nil
			quote.cachedBody = nil
		}
	}
	s.items[quote.Token] = quote
	out := quote
	out.cachedRawBody = nil
	out.cachedBody = nil
	return out, nil
}

// HasCachedBody reports whether token currently holds a reusable request body.
func (s *ProxyQuoteStore) HasCachedBody(token string) bool {
	if s == nil || strings.TrimSpace(token) == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	item, ok := s.items[strings.TrimSpace(token)]
	return ok && len(item.cachedRawBody) > 0 && item.cachedBody != nil
}

// Claim atomically validates and consumes a quote before an upstream attempt
// can start. Consumption is intentionally irreversible: after a connection
// failure HubCenter cannot safely tell whether the provider received work, so
// allowing the same token again could duplicate a billable or side-effecting
// upstream request. Hub reconciles a lost response through the billing-attempt
// endpoint instead.
func (s *ProxyQuoteStore) Claim(token, hubID, tenantID, requestID, requestDigest string) (ProxyQuote, bool) {
	if s == nil || strings.TrimSpace(token) == "" {
		return ProxyQuote{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	key := strings.TrimSpace(token)
	quote, ok := s.items[key]
	if !ok || !quote.ExpiresAt.After(time.Now().UTC()) {
		if ok {
			s.cachedBodyBytes -= int64(len(quote.cachedRawBody))
			if s.cachedBodyBytes < 0 {
				s.cachedBodyBytes = 0
			}
		}
		delete(s.items, key)
		return ProxyQuote{}, false
	}
	if !strings.EqualFold(strings.TrimSpace(quote.HubID), strings.TrimSpace(hubID)) ||
		!strings.EqualFold(strings.TrimSpace(quote.TenantID), strings.TrimSpace(tenantID)) ||
		!strings.EqualFold(strings.TrimSpace(quote.RequestID), strings.TrimSpace(requestID)) ||
		!strings.EqualFold(strings.TrimSpace(quote.RequestDigest), strings.TrimSpace(requestDigest)) {
		return ProxyQuote{}, false
	}
	s.cachedBodyBytes -= int64(len(quote.cachedRawBody))
	if s.cachedBodyBytes < 0 {
		s.cachedBodyBytes = 0
	}
	delete(s.items, key)
	quote.cachedRawBody = nil
	quote.cachedBody = nil
	quote.Claimed = true
	return quote, true
}

// ClaimReusingBody validates and consumes a quote while returning the request
// body previously cached during /api/llm/v1/quotes. If the quote matches the
// caller's digest and identity but its cached body was not retained (for
// example under memory pressure), the quote is left unconsumed and
// bodyMissing=true is returned so Hub can resend the same quote with the full
// request body.
func (s *ProxyQuoteStore) ClaimReusingBody(token, hubID, tenantID, requestID, requestDigest string) (quote ProxyQuote, rawBody []byte, parsedBody map[string]any, bodyMissing bool, ok bool) {
	if s == nil || strings.TrimSpace(token) == "" || strings.TrimSpace(requestDigest) == "" {
		return ProxyQuote{}, nil, nil, false, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	key := strings.TrimSpace(token)
	item, exists := s.items[key]
	if !exists || !item.ExpiresAt.After(time.Now().UTC()) {
		if exists {
			s.cachedBodyBytes -= int64(len(item.cachedRawBody))
			if s.cachedBodyBytes < 0 {
				s.cachedBodyBytes = 0
			}
		}
		delete(s.items, key)
		return ProxyQuote{}, nil, nil, false, false
	}
	if !strings.EqualFold(strings.TrimSpace(item.HubID), strings.TrimSpace(hubID)) ||
		!strings.EqualFold(strings.TrimSpace(item.TenantID), strings.TrimSpace(tenantID)) ||
		!strings.EqualFold(strings.TrimSpace(item.RequestID), strings.TrimSpace(requestID)) ||
		!strings.EqualFold(strings.TrimSpace(item.RequestDigest), strings.TrimSpace(requestDigest)) {
		return ProxyQuote{}, nil, nil, false, false
	}
	if len(item.cachedRawBody) == 0 || item.cachedBody == nil {
		return ProxyQuote{}, nil, nil, true, false
	}
	rawBody = item.cachedRawBody
	parsedBody = item.cachedBody
	s.cachedBodyBytes -= int64(len(rawBody))
	if s.cachedBodyBytes < 0 {
		s.cachedBodyBytes = 0
	}
	delete(s.items, key)
	item.cachedRawBody = nil
	item.cachedBody = nil
	item.Claimed = true
	return item, rawBody, parsedBody, false, true
}

// proxyRequestDigest binds an opaque quote to the exact JSON payload that was
// priced. It is held only in HubCenter memory and is never returned to Hub or
// written to the billing-attempt record.
func proxyRequestDigest(body []byte) string {
	sum := sha256.Sum256(body)
	return fmt.Sprintf("%x", sum[:])
}

const TenantBoundErrorCode = "TENANT_BOUND_TO_NODE"

const (
	RedirectNodeHeader = "X-MaClaw-Redirect-Node"
	RedirectURLHeader  = "X-MaClaw-Redirect-URL"
)

// TenantBoundError tells Hub this tenant's official LLM lease lives on another node.
type TenantBoundError struct {
	NodeID      string
	RedirectURL string
}

func (e *TenantBoundError) Error() string {
	if e == nil {
		return "tenant bound to another node, please redirect"
	}
	nodeID := strings.TrimSpace(e.NodeID)
	if nodeID == "" {
		nodeID = "unknown"
	}
	if url := strings.TrimSpace(e.RedirectURL); url != "" {
		return fmt.Sprintf("tenant bound to node %s, please redirect to %s", nodeID, url)
	}
	return fmt.Sprintf("tenant bound to node %s, please redirect", nodeID)
}

func newTenantBoundError(cfg *ProxyConfig, nodeID string) error {
	nodeID = strings.TrimSpace(nodeID)
	redirectURL := ""
	if cfg != nil && cfg.LookupNodeURL != nil && nodeID != "" {
		redirectURL = clientFacingRedirectURL(cfg.LookupNodeURL(nodeID))
	}
	return &TenantBoundError{NodeID: nodeID, RedirectURL: redirectURL}
}

func clientFacingRedirectURL(raw string) string {
	u := strings.TrimRight(strings.TrimSpace(raw), "/")
	parsed, err := url.Parse(u)
	if err != nil || parsed.Host == "" || parsed.User != nil {
		return ""
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return ""
	}
	return u
}

func rejectIfTenantBound(ctx context.Context, cfg *ProxyConfig, hubID, tenantID string) error {
	if cfg == nil || cfg.CheckBinding == nil {
		return nil
	}
	allowed, redirectNode := cfg.CheckBinding(ctx, hubID, tenantID)
	if allowed {
		return nil
	}
	return newTenantBoundError(cfg, redirectNode)
}

func asTenantBoundError(err error) *TenantBoundError {
	var bound *TenantBoundError
	if errors.As(err, &bound) {
		return bound
	}
	return nil
}

// ProxyRequest holds the parsed incoming LLM proxy request.
type ProxyRequest struct {
	HubID           string
	TenantID        string
	RequestID       string
	ServiceGroupID  string
	Header          http.Header
	Body            map[string]any
	RawBody         []byte
	Model           string
	StartedAt       time.Time
	WorkloadClass   string
	ClassSource     string
	RuleClass       string
	RuleSource      string
	HeadClass       string
	HeadMaxP        float64
	HeadPassthrough bool
	// Quote is populated after an opaque HubCenter quote token is verified. Its
	// route and time-of-use price stay fixed for the entire upstream attempt.
	Quote *ProxyQuote
	// requestedStream captures the client's stream flag before the proxy strips
	// it for the forced non-streaming upstream call, so cache logs keep it.
	requestedStream bool
}

// ProxyResponse holds the result of a proxied LLM request.
type ProxyResponse struct {
	StatusCode       int
	Body             []byte
	ProviderID       string
	InputTokens      int64
	OutputTokens     int64
	CacheHit         bool
	CreditMultiplier float64
	PricingSnapshot  *llmpool.TokenPricingSnapshot
}

type ProxyStreamWriter interface {
	io.Writer
	Flush()
}

// HandleProxyRequest processes an incoming LLM proxy request from a Hub.
// Flow: auth -> cache check -> provider dispatch -> forward -> record usage -> cache write.
func HandleProxyRequest(ctx context.Context, cfg *ProxyConfig, req *ProxyRequest) (*ProxyResponse, error) {
	if cfg == nil || cfg.Service == nil || cfg.AuthChecker == nil {
		return nil, fmt.Errorf("proxy not configured")
	}
	if req == nil {
		return nil, fmt.Errorf("proxy request is required")
	}
	if req.Body == nil {
		return nil, fmt.Errorf("proxy request body is required")
	}
	startedAt := proxyRequestStartedAt(req)
	ctx = WithUsageContext(ctx, req.HubID, req.TenantID)
	ctx = withOpenCodeSessionContext(ctx, req)

	// 1. Extract model from request body
	model := strings.TrimSpace(req.Model)
	if model == "" {
		if m, ok := req.Body["model"].(string); ok {
			model = strings.TrimSpace(m)
		}
	}
	if model == "" {
		return nil, fmt.Errorf("model not specified in request")
	}
	if canon := llmpool.CanonicalClientModel(model); llmpool.IsOfficialTierName(canon) {
		model = canon
	}
	requestedModel := model

	req.requestedStream, _ = req.Body["stream"].(bool)

	// Force non-streaming: HubCenter proxy returns complete responses.
	// Hub-side handles client-facing SSE streaming independently.
	delete(req.Body, "stream")
	delete(req.Body, "stream_options")

	// 2. Find service group + dispatch model for this model
	// Try to find which service group contains this model
	reg, err := cfg.Service.LoadRegistry(ctx)
	if err != nil {
		return nil, fmt.Errorf("load registry: %w", err)
	}

	matchedGroup, dispatchModel := matchProxyServiceGroupModel(reg, strings.TrimSpace(req.ServiceGroupID), model)
	if matchedGroup == nil {
		return nil, fmt.Errorf("model %q not available on this HubCenter", model)
	}
	model, matchedGroup, dispatchModel = applyProxyWorkloadRouting(req, cfg, reg, matchedGroup, dispatchModel, model)
	if matchedGroup == nil || dispatchModel == nil {
		return nil, fmt.Errorf("model %q not available on this HubCenter", model)
	}
	req.Model = model
	if req.Body != nil && strings.TrimSpace(model) != "" {
		req.Body["model"] = model
	}
	if requestedGroupID := strings.TrimSpace(req.ServiceGroupID); requestedGroupID != "" && !strings.EqualFold(requestedGroupID, strings.TrimSpace(matchedGroup.ID)) {
		logProxyServiceGroupAliasResolution(requestedGroupID, matchedGroup.ID, model, req.HubID, req.TenantID)
	}

	// 3. Check tenant authorization only when this service group requires a card/grant.
	// A pinned official tier is dispatched on the maclaw-official pool, but the
	// card that pays is the same compute grant auto uses.
	grant, err := authorizeProxyServiceGroup(ctx, cfg, req, reg, matchedGroup)
	if err != nil {
		return nil, err
	}
	auth := grant.auth
	requiresGrant := grant.requiresGrant
	billingGroupID := grant.billingGroupID

	// 3.5 Check node binding (HA anti-double-spend)
	if err := rejectIfTenantBound(ctx, cfg, req.HubID, req.TenantID); err != nil {
		return nil, err
	}

	// 4. Check cache unless it belongs to a missing or paused provider, or to
	// a private token-bank member this hub/tenant may not use. The entry is
	// shared across tenants, so a hit must apply the same audience rule as dial.
	if cfg.Cache != nil && req.Quote != nil {
		logHubCenterPromptCacheEvent(req, matchedGroup.ID, "skip", false, "", "", model, "quote", 0)
	}
	if cfg.Cache != nil && req.Quote == nil {
		cacheKey, skipReason := buildServiceGroupPromptCacheKey(matchedGroup.ID, model, req.Body)
		if cacheKey == "" && skipReason != "" {
			logHubCenterPromptCacheEvent(req, matchedGroup.ID, "skip", false, "", "", model, skipReason, 0)
		}
		if cacheKey != "" {
			cached, cacheErr := cfg.Cache.Get(ctx, cacheKey)
			if cached != nil && cacheErr == nil {
				if storeDecision := corelib.LLMPromptCacheShouldStore(cached.Payload, http.StatusOK); !storeDecision.Store {
					// Never serve a poisoned legacy entry (error object, tool-call
					// envelope or empty choices); evict it and refill upstream.
					_ = cfg.Cache.Delete(ctx, cacheKey)
					logHubCenterPromptCacheEvent(req, matchedGroup.ID, "miss", false, cacheKey, cached.ProviderID, model, "invalid_cached_response:"+storeDecision.Reason, 0)
				} else if provider := findProvider(reg, cached.ProviderID); provider != nil && !provider.Paused && tokenBankCachedMemberAllowed(provider, req) {
					// The stored id is the member that produced the payload.
					// Callers still see the array when this member belongs to one.
					responseProviderID := canonicalProviderArrayID(*provider)
					// Record cache hit usage (no credits deducted)
					if cfg.Usage != nil {
						if err := cfg.Usage.RecordUsage(ctx, &llmpool.UsageRecord{
							RequestID:        req.RequestID,
							ProviderID:       cached.ProviderID,
							Model:            model,
							ServiceGroupID:   billingGroupID,
							WorkloadClass:    req.WorkloadClass,
							ClassSource:      req.ClassSource,
							Preview:          llmpool.RequestTextPreview(req.Body, 200),
							CacheUsageSource: "local_cache",
							CacheHit:         true,
							Timestamp:        time.Now().UTC(),
						}); err != nil {
							log.Printf("[llm-proxy] WARN: record cache-hit usage failed provider=%s model=%s: %v", cached.ProviderID, model, err)
						}
					}
					// A cache hit costs the consumer nothing, so the owner is paid
					// nothing (anti-inversion clamps to zero) — even though the
					// price book would have priced the model. The usage row is
					// still written so the owner can see that their model answered,
					// and net_clamped marks it as a zero rather than a missing
					// record. §5 calls this out as a deliberate consequence of
					// free routes, not a bug. Settlement is keyed by the member id.
					settleTokenBankUsageForProvider(ctx, cfg, req, cached.ProviderID, model, TokenBankSettlementInput{}, 0, nil)
					recordProxyClassHeadSample(cfg, req, matchedGroup.ID)
					logHubCenterPromptCacheEvent(req, matchedGroup.ID, "hit", true, cacheKey, cached.ProviderID, model, "", len(cached.Payload))
					return &ProxyResponse{
						StatusCode:       http.StatusOK,
						Body:             stripProxyResponseUsage(cached.Payload),
						ProviderID:       responseProviderID,
						CacheHit:         true,
						CreditMultiplier: proxyCacheHitCreditMultiplier(reg, dispatchModel, cached.ProviderID, startedAt),
					}, nil
				} else {
					logHubCenterPromptCacheEvent(req, matchedGroup.ID, "miss", false, cacheKey, cached.ProviderID, model, "cached_provider_unavailable", 0)
				}
			} else {
				reason := "miss"
				if cacheErr != nil {
					reason = "cache_get_error"
				}
				logHubCenterPromptCacheEvent(req, matchedGroup.ID, "miss", false, cacheKey, "", model, reason, 0)
			}
		}
	}

	// 5. Same-multiplier providers share an equal-weight WRR pool. Other
	// multipliers and score bands stay failover-only. Unnamed extras stay
	// after primaries and WRR among themselves by vendor multiplier.
	orderedRoutes, quoteErr := proxyOrderedRoutesForRequest(cfg, reg, req, matchedGroup, dispatchModel, model, acceptLiveProvider, startedAt, false)
	if quoteErr != nil {
		return nil, quoteErr
	}
	if len(orderedRoutes) == 0 {
		return nil, fmt.Errorf("no providers configured for model %q", model)
	}

	// 6. Try providers in order (with concurrency + resilience).
	// Index loop so a 429 can append other same-group providers mid-request.
	var lastErr error
	gate := newProviderAttemptGate()
	// Bound the total time spent waiting for in-flight half-open probes across
	// all routes of this request, so a full outage fails after one budget
	// instead of one wait period per provider in the failover chain.
	gateCtx, cancelGateWait := context.WithTimeout(ctx, defaultProxyCircuitProbeWait)
	defer cancelGateWait()
	triedArrays := map[string]struct{}{}
	quoteFailoverUsed := false
	for i := 0; i < len(orderedRoutes); i++ {
		route := orderedRoutes[i]
		if logicalProviderSeen(triedArrays, reg, route.ProviderID, route.Model) {
			continue
		}
		noteLogicalProvider(triedArrays, reg, route.ProviderID, route.Model)
		logicalID, profile, members := tokenBankRouteMembers(reg, route.ProviderID, acceptLiveProvider, model, req, true)
		if len(members) == 0 {
			if id := quotedTokenBankMemberID(req); id != "" {
				// A dial that already failed keeps that error. Replacing it
				// with "not available" hides a 429 from the member the quote
				// priced when a later route does not contain that member.
				if lastErr == nil {
					lastErr = fmt.Errorf("quoted token bank member %s is not available", id)
				}
				continue
			}
			if arrayRouteModelPaused(reg, route.ProviderID, acceptLiveProvider, model) {
				lastErr = fmt.Errorf("provider %s is paused", route.ProviderID)
			} else if arrayRouteCooling(reg, route.ProviderID, acceptLiveProvider) {
				if lastErr == nil {
					lastErr = fmt.Errorf("provider %s is cooling down after upstream failures", route.ProviderID)
				}
			} else if arrayRouteQuotaBlocked(reg, route.ProviderID, acceptLiveProvider) {
				lastErr = fmt.Errorf("provider %s members are over their request quota", route.ProviderID)
			} else if arrayRouteShareWindowClosed(reg, route.ProviderID, acceptLiveProvider, model, req.HubID, req.TenantID) {
				// A later closed sibling must not replace an upstream failure
				// from a member that was actually dialed.
				if lastErr == nil {
					lastErr = fmt.Errorf("provider %s is outside its share window", route.ProviderID)
				}
			} else if arrayRouteServeWindowClosed(reg, route.ProviderID, model) {
				if lastErr == nil {
					lastErr = fmt.Errorf("provider %s is outside its serve window", route.ProviderID)
				}
			} else {
				lastErr = fmt.Errorf("provider %s referenced in model but not found in registry", route.ProviderID)
			}
			continue
		}
		if profile == nil {
			copied := *members[0]
			profile = &copied
		}
		// The array is one logical provider. Billing and the response id stay on
		// the array. Usage is stored on the member that answered so each
		// upstream shows its own traffic.
		provider := profile
		providerID := logicalID
		logicalModel, routeDispatch := proxyRouteDispatch(reg, matchedGroup, route, model, dispatchModel)
		upstreamModel := proxyUpstreamModelForRoute(route, profile, logicalModel)
		var resp *providerForwardResponse
		var fwdErr error
		var served *llmpool.ProviderConfig
		servedModel := ""
		arrayRateLimited := false
		arrayMemberCount := len(providerArrayMemberIDs(reg, logicalID))
		egress := egressProvider
		if arrayMemberCount > 1 {
			egress = egressArrayMember
		}
		for mi, member := range members {
			skip, claimed := false, false
			if member != nil {
				skip, claimed = arrayMemberDialGate(member.ID)
			}
			if skip {
				if lastErr == nil {
					lastErr = fmt.Errorf("provider %s is cooling down after upstream failures", member.ID)
				}
				continue
			}
			if until, blocked := memberQuotaBlocked(member, time.Now()); blocked {
				if claimed {
					releaseArrayMemberProbe(member.ID)
				}
				lastErr = memberQuotaError(member, until)
				continue
			}
			fresh, err := gate.before(gateCtx, cfg, member)
			if err != nil {
				if claimed {
					releaseArrayMemberProbe(member.ID)
				}
				lastErr = err
				continue
			}
			release, acqErr := acquireProxyConcurrency(cfg, member)
			if acqErr != nil {
				if claimed {
					releaseArrayMemberProbe(member.ID)
				}
				if shouldAbortResilienceProbe(fresh, mi < len(members)-1 || hasLaterRouteForProvider(orderedRoutes, i, member.ID)) {
					proxyAbortResilienceProbe(cfg, member.ID)
				}
				lastErr = fmt.Errorf("provider %s is at concurrency limit %d", member.ID, member.MaxConcurrency)
				continue
			}
			lease, until, blocked := admitMemberQuota(member, time.Now())
			if blocked {
				release()
				if claimed {
					releaseArrayMemberProbe(member.ID)
				}
				lastErr = memberQuotaError(member, until)
				continue
			}
			attemptModel := memberUpstreamModel(member, route.Model, logicalModel, "")
			if attemptModel == "" {
				release()
				releaseMemberQuota(lease)
				if claimed {
					releaseArrayMemberProbe(member.ID)
				}
				lastErr = fmt.Errorf("provider %s has no upstream model configured for %s", member.ID, logicalModel)
				log.Printf("[llm-proxy] provider array %s member %s has no upstream model (logical=%s request=%s)", logicalID, member.ID, logicalModel, req.RequestID)
				continue
			}
			attemptStarted := time.Now()
			resp, fwdErr = func() (*providerForwardResponse, error) {
				defer release()
				return egress(ctx, cfg, member, req.Body, attemptModel, requestedModel)
			}()
			if tokenBankCapErr(fwdErr) {
				releaseMemberQuota(lease)
				if claimed {
					releaseArrayMemberProbe(member.ID)
				}
				return nil, fwdErr
			}
			if proxyCanceledWithoutUpstreamSuccess(ctx, fwdErr, resp) {
				if resp == nil {
					releaseMemberQuota(lease)
				}
				if claimed {
					releaseArrayMemberProbe(member.ID)
				}
				proxyAbortResilienceProbe(cfg, member.ID)
				return nil, ctx.Err()
			}
			noteMemberAttempt(member.ID, memberForwardStatus(resp), time.Since(attemptStarted), RedactProviderSecrets(memberForwardError(member, resp, fwdErr), member), "")
			if fwdErr != nil || resp == nil || shouldRetryProxyProviderFailure(resp.StatusCode, resp.Body) {
				statusCode := 0
				if resp != nil {
					statusCode = resp.StatusCode
				}
				pauseFailedArrayMember(arrayMemberCount, member, statusCode)
				if fwdErr != nil {
					logged := trimMemberError(RedactProviderSecrets(fwdErr.Error(), member))
					log.Printf("[llm-proxy] provider array %s member %s transport failure: %s (logical=%s upstream=%s request=%s)", logicalID, member.ID, logged, logicalModel, attemptModel, req.RequestID)
					lastErr = fmt.Errorf("provider %s failed for logical model %s upstream model %s: %w", member.ID, logicalModel, attemptModel, redactConfiguredError(member, fwdErr))
				} else if resp == nil {
					lastErr = fmt.Errorf("provider %s failed for logical model %s upstream model %s: empty response", member.ID, logicalModel, attemptModel)
				} else {
					snippet := proxyMemberErrorSnippet(member, resp.Body)
					log.Printf("[llm-proxy] provider array %s member %s attempt failed: HTTP %d%s (logical=%s upstream=%s request=%s)", logicalID, member.ID, resp.StatusCode, snippet, logicalModel, attemptModel, req.RequestID)
					lastErr = fmt.Errorf("provider %s failed for logical model %s upstream model %s: HTTP %d%s", member.ID, logicalModel, attemptModel, resp.StatusCode, snippet)
				}
				if resp != nil && isProxyRateLimitStatus(resp.StatusCode) {
					proxyOnProviderRateLimited(cfg, gate, member, lastErr)
					arrayRateLimited = true
				} else if !hasLaterRouteForProvider(orderedRoutes, i, member.ID) {
					proxyRecordResilienceFailure(cfg, member)
				}
				continue
			}
			served = member
			servedModel = attemptModel
			break
		}
		if served == nil {
			if !quoteFailoverUsed && req.Quote != nil {
				quoteFailoverUsed = true
				saved := *req.Quote
				req.Quote = nil
				orderedRoutes = appendUndeliveredQuoteRoutes(cfg, reg, req, matchedGroup, model, orderedRoutes, &saved, false)
				if quotePinnedArrayHasSiblings(reg, &saved) {
					forgetLogicalProvider(triedArrays, reg, saved.ProviderID, route.Model)
				}
			}
			if arrayRateLimited {
				orderedRoutes = proxyAppendSameGroupRateLimitRoutes(orderedRoutes, reg, matchedGroup, logicalModel, reqWorkloadClass(req), acceptLiveProvider, req.Body)
			}
			continue
		}

		// Success. Circuit state follows the member that answered; callers still
		// see the logical array id.
		if cfg.Resilience != nil {
			cfg.Resilience.RecordSuccess(served.ID)
		}
		clearArrayMemberPause(served.ID)

		if resp.StatusCode >= http.StatusBadRequest {
			if servedModel == "" {
				servedModel = upstreamModel
			}
			log.Printf("[llm-proxy] provider array %s member %s attempt returned: HTTP %d%s (logical=%s upstream=%s request=%s)", logicalID, served.ID, resp.StatusCode, proxyMemberErrorSnippet(served, resp.Body), logicalModel, servedModel, req.RequestID)
			return &ProxyResponse{
				StatusCode: resp.StatusCode,
				Body:       []byte(RedactProviderSecrets(string(resp.Body), served)),
				ProviderID: providerID,
				CacheHit:   false,
			}, nil
		}

		// Parse token usage from response
		inputTokens, outputTokens, cachedInputTokens, cacheWriteTokens, cacheReadObserved, cacheWriteObserved, respBody := proxyResponseUsageWithCacheFallback(req.Body, resp.Body)
		resp.Body = respBody
		noteMemberTokens(served.ID, inputTokens, outputTokens)

		// Directional provider pricing is frozen at request start and marked up
		// once by the service-group route.  The legacy vendor multiplier path is
		// retained only for routes which have not configured token pricing.
		// A token-bank tier bills the member that answered. Members of one tier
		// do not share a price, and the array profile is only the first record.
		billProvider := provider
		if served != nil && IsTokenBankMemberID(served.ID) {
			billProvider = served
			upstreamModel = proxyUpstreamModelForRoute(route, billProvider, logicalModel)
		}
		credits, multiplier, pricingSnapshot := proxyRequestBillingCredits(req, matchedGroup, billProvider, routeDispatch, route, providerID, upstreamModel, inputTokens, outputTokens, cachedInputTokens, cacheWriteTokens, nil)

		// Deduct credits
		var deductions []CreditDeduction
		if credits > 0 && requiresGrant && auth != nil {
			var err error
			deductions, err = cfg.AuthChecker.DeductCreditsForServiceGroup(ctx, req.HubID, req.TenantID, billingGroupID, credits)
			if err != nil {
				// Log but don't fail: tokens already consumed upstream.
				// Reconciliation can fix this from usage records.
				log.Printf("[llm-proxy] WARN: credits deduction failed auth=%s group=%s credits=%.2f: %v", auth.ID, billingGroupID, credits, err)
			}
		}
		recordCredits := credits
		if requiresGrant {
			recordCredits = totalDeductionCredits(deductions)
		}

		// Record usage
		usageProviderID := providerID
		if served != nil {
			if id := providerIDKey(served.ID); id != "" {
				usageProviderID = id
			}
		}
		if cfg.Usage != nil {
			if err := cfg.Usage.RecordUsage(ctx, &llmpool.UsageRecord{
				RequestID:         req.RequestID,
				ProviderID:        usageProviderID,
				Model:             logicalModel,
				ServiceGroupID:    billingGroupID,
				WorkloadClass:     req.WorkloadClass,
				ClassSource:       req.ClassSource,
				Preview:           llmpool.RequestTextPreview(req.Body, 200),
				InputTokens:       inputTokens,
				OutputTokens:      outputTokens,
				CachedInputTokens: cachedInputTokens,
				CacheWriteTokens:  cacheWriteTokens,
				CacheUsageSource:  proxyCacheUsageSourceObserved(cacheReadObserved, cacheWriteObserved, cachedInputTokens, cacheWriteTokens),
				UsageAnomaly:      proxyCacheUsageAnomaly(inputTokens, cachedInputTokens, cacheWriteTokens),
				PricingSource:     proxyPricingSource(pricingSnapshot),
				Credits:           recordCredits,
				CacheHit:          false,
				AuthID:            deductionAuthIDs(deductions),
				Timestamp:         time.Now().UTC(),
			}); err != nil {
				log.Printf("[llm-proxy] WARN: record usage failed provider=%s model=%s request=%s: %v", providerID, logicalModel, req.RequestID, err)
			}
		}
		// The owner is paid from the same credit figure the consumer was billed.
		// recordCredits (not credits) is passed because a grant-backed route
		// records what was actually deducted, and paying the owner more than the
		// platform collected is exactly what anti-inversion forbids.
		settleMemberID := ""
		if served != nil {
			settleMemberID = served.ID
		}
		settleTokenBankUsageForProvider(ctx, cfg, req, tokenBankSettlementProviderID(providerID, settleMemberID), logicalModel, TokenBankSettlementInput{
			InputTokens:       inputTokens,
			OutputTokens:      outputTokens,
			CachedInputTokens: cachedInputTokens,
			CacheWriteTokens:  cacheWriteTokens,
		}, llmpool.CreditsToMicrocredits(recordCredits), served)
		recordProxyClassHeadSample(cfg, req, matchedGroup.ID)

		// Write to cache under the member that answered. findProvider only
		// searches providers, so an entry stored as the array id never hits
		// and the same request is paid again upstream. A direct provider's id
		// is already that member id. The id is kept as written: a token-bank
		// member id is case-sensitive. An older entry that still names the
		// array misses until this write replaces it.
		cacheProviderID := providerID
		if served != nil {
			if id := strings.TrimSpace(served.ID); id != "" {
				cacheProviderID = id
			}
		}
		if cfg.Cache != nil && resp.StatusCode == http.StatusOK {
			// The read path builds the key from the request-level model, before a
			// route resolves its logical/quality tier. Use the same model here so
			// an official-tier or quality fallback route cannot write entries
			// under a key the next identical request will never look up.
			if cacheKey, _ := buildServiceGroupPromptCacheKey(matchedGroup.ID, model, req.Body); cacheKey != "" {
				if store := corelib.LLMPromptCacheShouldStore(resp.Body, resp.StatusCode); !store.Store {
					logHubCenterPromptCacheEvent(req, matchedGroup.ID, "store_skipped", false, cacheKey, cacheProviderID, logicalModel, store.Reason, len(resp.Body))
				} else {
					now := time.Now().UTC()
					expiresAt := now.Add(hubCenterPromptCacheTTL)
					if putErr := cfg.Cache.Put(ctx, &llmpool.CacheEntry{
						CacheKey:   cacheKey,
						ProviderID: cacheProviderID,
						Model:      logicalModel,
						Kind:       "full",
						Payload:    resp.Body,
						CreatedAt:  now,
						AccessedAt: now,
						ExpiresAt:  &expiresAt,
					}); putErr != nil {
						logHubCenterPromptCacheEvent(req, matchedGroup.ID, "store_failed", false, cacheKey, cacheProviderID, logicalModel, putErr.Error(), 0)
					} else {
						logHubCenterPromptCacheEvent(req, matchedGroup.ID, "stored", false, cacheKey, cacheProviderID, logicalModel, "", len(resp.Body))
					}
				}
			}
		}

		response := &ProxyResponse{
			StatusCode:       resp.StatusCode,
			Body:             resp.Body,
			ProviderID:       providerID,
			InputTokens:      inputTokens,
			OutputTokens:     outputTokens,
			CacheHit:         false,
			CreditMultiplier: multiplier,
			PricingSnapshot:  pricingSnapshot,
		}
		if err := recordProxyBillingAttempt(cfg, req, response); err != nil {
			// The provider has already consumed the request. Returning an error
			// before Hub receives the response would unnecessarily turn a complete
			// request into an ambiguous transport outcome, so retain availability
			// while making the durability failure explicit in logs/metrics.
			log.Printf("[llm-proxy] ERROR: persist billing reconciliation attempt hub=%s tenant=%s request=%s: %v", req.HubID, req.TenantID, req.RequestID, err)
		}
		return response, nil
	}

	// All providers failed
	log.Printf("[llm-proxy] all providers failed for model=%s service_group=%s hub=%s tenant=%s request=%s lastErr=%s", model, matchedGroup.ID, req.HubID, req.TenantID, req.RequestID, trimMemberError(lastErr.Error()))
	if lastErr != nil {
		return nil, fmt.Errorf("all providers failed, last error: %w", lastErr)
	}
	return nil, fmt.Errorf("no available providers for model %q", model)
}

func persistProxyBillingAttempt(cfg *ProxyConfig, attempt ProxyBillingAttempt) error {
	if cfg == nil || cfg.Attempts == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), proxyBillingAttemptPersistenceTimeout)
	defer cancel()
	return cfg.Attempts.RecordContext(ctx, attempt)
}

func recordProxyBillingAttempt(cfg *ProxyConfig, req *ProxyRequest, response *ProxyResponse) error {
	if cfg == nil || cfg.Attempts == nil || req == nil || response == nil || response.PricingSnapshot == nil || response.StatusCode >= http.StatusBadRequest {
		return nil
	}
	return persistProxyBillingAttempt(cfg, ProxyBillingAttempt{
		HubID:           req.HubID,
		TenantID:        req.TenantID,
		RequestID:       req.RequestID,
		StatusCode:      response.StatusCode,
		ProviderID:      response.ProviderID,
		PricingSnapshot: *response.PricingSnapshot,
		CompletedAt:     time.Now().UTC(),
	})
}

func proxyTokenPricingSnapshot(group *llmpool.ServiceGroup, provider *llmpool.ProviderConfig, providerID, upstreamModel string, inputTokens, outputTokens int64, startedAt time.Time) *llmpool.TokenPricingSnapshot {
	_, route, ok := findGroupProviderConfig(group, providerID, upstreamModel)
	if !ok {
		return nil
	}
	if llmpool.NormalizeBillingMode(route.BillingMode) == llmpool.BillingModeFree {
		return nil
	}
	effective := route.TokenPricing
	if provider != nil {
		effective = llmpool.EffectiveRouteTokenPricing(route, *provider)
	}
	pricing, ok := llmpool.ResolveTokenPricing(effective, startedAt)
	if !ok {
		return nil
	}
	providerMultiplier := 1.0
	if provider != nil {
		providerMultiplier = llmpool.ResolveCreditMultiplier(provider.BillingPolicy(), startedAt)
	}
	return &llmpool.TokenPricingSnapshot{
		ProviderID:         strings.TrimSpace(providerID),
		UpstreamModel:      strings.TrimSpace(upstreamModel),
		Pricing:            pricing,
		PricingSource:      proxyTokenPricingSource(group, provider, providerID, upstreamModel),
		ProviderMultiplier: providerMultiplier,
		InputTokens:        inputTokens,
		OutputTokens:       outputTokens,
	}
}

func proxyTokenPricingSource(group *llmpool.ServiceGroup, provider *llmpool.ProviderConfig, providerID, upstreamModel string) string {
	_, route, ok := findGroupProviderConfig(group, providerID, upstreamModel)
	if !ok {
		return llmpool.PricingSourceProvider
	}
	var base llmpool.ProviderConfig
	if provider != nil {
		base = *provider
	}
	return llmpool.EffectiveRouteTokenPricingSource(route, base)
}

func proxyRequestTokenPricingSnapshot(req *ProxyRequest, group *llmpool.ServiceGroup, provider *llmpool.ProviderConfig, providerID, upstreamModel string, inputTokens, outputTokens int64, startedAt time.Time) *llmpool.TokenPricingSnapshot {
	if pricing := proxyResolvedRequestTokenPricing(req, group, provider, providerID, upstreamModel, startedAt); pricing != nil {
		return &llmpool.TokenPricingSnapshot{
			ProviderID:         strings.TrimSpace(providerID),
			UpstreamModel:      strings.TrimSpace(upstreamModel),
			Pricing:            *pricing,
			PricingSource:      proxyTokenPricingSource(group, provider, providerID, upstreamModel),
			ProviderMultiplier: proxyProviderMultiplierForRequest(req, provider, providerID, startedAt),
			InputTokens:        inputTokens,
			OutputTokens:       outputTokens,
		}
	}
	return nil
}

func proxyResolvedRequestTokenPricing(req *ProxyRequest, group *llmpool.ServiceGroup, provider *llmpool.ProviderConfig, providerID, upstreamModel string, startedAt time.Time) *llmpool.ResolvedTokenPricing {
	if pricing := proxyQuotePricingForRequest(req, providerID, upstreamModel); pricing != nil {
		return pricing
	}
	snapshot := proxyTokenPricingSnapshot(group, provider, providerID, upstreamModel, 0, 0, startedAt)
	if snapshot == nil {
		return nil
	}
	pricing := snapshot.Pricing
	return &pricing
}

// proxyRequestBillingCredits is the single direct-HubCenter billing path. A
// configured directional price belongs to the provider; the route multiplier
// belongs to the service group and is applied exactly once. Provider legacy
// multipliers remain available only for legacy routes without directional
// pricing, so migrating a provider cannot accidentally double-charge users.
func proxyRequestBillingCredits(req *ProxyRequest, group *llmpool.ServiceGroup, provider *llmpool.ProviderConfig, model *llmpool.DispatchModel, route llmpool.DispatchProviderRoute, providerID, upstreamModel string, inputTokens, outputTokens, cachedInputTokens, cacheWriteTokens int64, frozenPricing *llmpool.ResolvedTokenPricing) (credits, displayMultiplier float64, snapshot *llmpool.TokenPricingSnapshot) {
	startedAt := proxyRequestStartedAt(req)
	// An explicit free route is terminal. It must never fall through to the
	// legacy tokens × multiplier path merely because it intentionally has no
	// directional price configured.
	if proxyRouteBillingMode(group, providerID, upstreamModel) == llmpool.BillingModeFree {
		return 0, 1, nil
	}
	if frozenPricing != nil {
		snapshot = &llmpool.TokenPricingSnapshot{
			ProviderID:         strings.TrimSpace(providerID),
			UpstreamModel:      strings.TrimSpace(upstreamModel),
			Pricing:            *frozenPricing,
			PricingSource:      proxyTokenPricingSource(group, provider, providerID, upstreamModel),
			ProviderMultiplier: proxyProviderMultiplierForRequest(req, provider, providerID, startedAt),
			InputTokens:        inputTokens,
			OutputTokens:       outputTokens,
			CachedInputTokens:  cachedInputTokens,
			CacheWriteTokens:   cacheWriteTokens,
		}
	} else {
		snapshot = proxyRequestTokenPricingSnapshot(req, group, provider, providerID, upstreamModel, inputTokens, outputTokens, startedAt)
	}
	if snapshot != nil {
		snapshot.InputTokens = inputTokens
		snapshot.OutputTokens = outputTokens
		snapshot.CachedInputTokens = cachedInputTokens
		snapshot.CacheWriteTokens = cacheWriteTokens
		// Directional pricing is the provider's base price. Its time-of-use
		// multiplier and the route markup are both part of the final debit.
		displayMultiplier = llmpool.CombineCreditMultipliers(snapshot.ProviderMultiplier, proxyCreditMultiplierForRoute(model, route))
		// An explicit successful response with all usage legs at zero is not a
		// billable request. Do not apply the per-request minimum to empty usage;
		// reservation settlement will release any admission hold.
		if inputTokens <= 0 && outputTokens <= 0 && cachedInputTokens <= 0 && cacheWriteTokens <= 0 {
			return 0, displayMultiplier, snapshot
		}
		if microcredits, ok := llmpool.EstimateTokenPricingMicrocreditsWithCache(inputTokens, outputTokens, cachedInputTokens, cacheWriteTokens, snapshot.Pricing, displayMultiplier); ok {
			return llmpool.MicrocreditsToCredits(microcredits), displayMultiplier, snapshot
		}
		// A snapshot is only produced from validated pricing. Keep a defensive
		// fallback so a malformed in-memory configuration cannot skip billing.
		input := float64(maxProxyTokenCount(inputTokens)) * snapshot.Pricing.InputCreditsPer10K * displayMultiplier / defaultProxyTokensPerCredit
		output := float64(maxProxyTokenCount(outputTokens)) * snapshot.Pricing.OutputCreditsPer10K * displayMultiplier / defaultProxyTokensPerCredit
		credits = input + output
		if minimum := snapshot.Pricing.MinimumRequestCredits * displayMultiplier; credits < minimum {
			credits = minimum
		}
		return roundProxyCredits(credits), displayMultiplier, snapshot
	}

	displayMultiplier = proxyEffectiveCreditMultiplier(provider, model, route, startedAt)
	if inputTokens <= 0 && outputTokens <= 0 && cachedInputTokens <= 0 && cacheWriteTokens <= 0 {
		return 0, displayMultiplier, nil
	}
	// The operator debit stays on the legacy tokens-per-credit formula. The
	// snapshot is the same price expressed as directional rates, so Hub can
	// settle the end user when the response trailer does not survive the proxy.
	snapshot = proxyLegacyOfficialPricingSnapshot(provider, providerID, upstreamModel, inputTokens, outputTokens, cachedInputTokens, cacheWriteTokens, startedAt)
	return estimateProxyCreditsWithFloor(inputTokens+outputTokens, displayMultiplier), displayMultiplier, snapshot
}

// legacyOfficialTokenPricing is the directional form of the historical
// tokens-per-credit settlement: one Credit per 10,000 tokens on every leg.
// Cache Read and Cache Write use the same rate so a cache split does not
// change the total. An unset cache rate would fall back to one tenth of the
// input price and undercharge the end user relative to the operator debit.
func legacyOfficialTokenPricing() llmpool.TokenPricing {
	cacheRate := 1.0
	cacheWriteRate := 1.0
	return llmpool.TokenPricing{
		InputCreditsPer10K:      1,
		OutputCreditsPer10K:     1,
		CacheReadCreditsPer10K:  &cacheRate,
		CacheWriteCreditsPer10K: &cacheWriteRate,
		MinimumRequestCredits:   minimumProxyRequestCredits,
		Version:                 "cache-v1",
	}
}

// proxyLegacyOfficialPricingSnapshot freezes that legacy price for a route
// that is not explicitly free and has no directional Credits configuration.
// Token-bank tier arrays and many of their members only carry a multiplier.
// HubCenter still debits the operator card, but a nil snapshot makes the
// quote endpoint reject the request and leaves no billing attempt. Hub then
// records the call at zero Credits because nginx 1.14 does not forward the
// SSE pricing trailer.
func proxyLegacyOfficialPricingSnapshot(provider *llmpool.ProviderConfig, providerID, upstreamModel string, inputTokens, outputTokens, cachedInputTokens, cacheWriteTokens int64, startedAt time.Time) *llmpool.TokenPricingSnapshot {
	pricing, ok := llmpool.ResolveTokenPricing(legacyOfficialTokenPricing(), startedAt)
	if !ok {
		return nil
	}
	vendor := 1.0
	if provider != nil {
		vendor = llmpool.ResolveCreditMultiplier(provider.BillingPolicy(), startedAt)
	}
	return &llmpool.TokenPricingSnapshot{
		ProviderID:         strings.TrimSpace(providerID),
		UpstreamModel:      strings.TrimSpace(upstreamModel),
		Pricing:            pricing,
		PricingSource:      llmpool.PricingSourceProvider,
		ProviderMultiplier: vendor,
		InputTokens:        inputTokens,
		OutputTokens:       outputTokens,
		CachedInputTokens:  cachedInputTokens,
		CacheWriteTokens:   cacheWriteTokens,
	}
}

// proxyProviderMultiplierForRequest freezes a quoted provider's resolved
// HubCenter multiplier for the entire request. Direct requests resolve it at
// their request start, which is the same ownership boundary as token pricing.
func proxyProviderMultiplierForRequest(req *ProxyRequest, provider *llmpool.ProviderConfig, providerID string, startedAt time.Time) float64 {
	if req != nil && req.Quote != nil && strings.EqualFold(strings.TrimSpace(req.Quote.ProviderID), strings.TrimSpace(providerID)) {
		return llmpool.NormalizeCreditMultiplier(req.Quote.ProviderMultiplier)
	}
	if provider != nil {
		return llmpool.ResolveCreditMultiplier(provider.BillingPolicy(), startedAt)
	}
	return 1
}

func proxyRouteBillingMode(group *llmpool.ServiceGroup, providerID, upstreamModel string) string {
	_, route, ok := findGroupProviderConfig(group, providerID, upstreamModel)
	if !ok {
		return ""
	}
	return llmpool.NormalizeBillingMode(route.BillingMode)
}

func maxProxyTokenCount(value int64) int64 {
	if value < 0 {
		return 0
	}
	return value
}

func proxyQuotePricingForRequest(req *ProxyRequest, providerID, upstreamModel string) *llmpool.ResolvedTokenPricing {
	if req == nil || req.Quote == nil {
		return nil
	}
	quote := req.Quote
	if !strings.EqualFold(strings.TrimSpace(quote.ProviderID), strings.TrimSpace(providerID)) {
		return nil
	}
	if !strings.EqualFold(strings.TrimSpace(quote.UpstreamModel), strings.TrimSpace(upstreamModel)) {
		return nil
	}
	pricing := quote.Pricing
	return &pricing
}

// proxyOrderedRoutesForRequest permits no fallback when Hub supplied a valid
// quote. That is essential while the quoted provider can still answer:
// retrying a different provider after Hub admitted a fixed price would make
// the final charge non-deterministic. A retryable failure that has not
// reached the client drops the pin and continues; the provider that actually
// finishes is billed at its own price. See appendUndeliveredQuoteRoutes.
func proxyOrderedRoutesForRequest(cfg *ProxyConfig, reg *Registry, req *ProxyRequest, group *llmpool.ServiceGroup, model *llmpool.DispatchModel, logicalModel string, accept func(*llmpool.ProviderConfig) bool, startedAt time.Time, stream bool) ([]llmpool.DispatchProviderRoute, error) {
	if req == nil || req.Quote == nil {
		return orderProxyDispatchRoutesWithBody(cfg, reg, group, logicalModel, reqWorkloadClass(req), llmpool.OrderScoredProviderRoutes(req.Body, model), accept, startedAt, stream, req.Body), nil
	}
	quote := req.Quote
	// Claim validates expiry before consuming the opaque token. Once claimed,
	// the route and price are immutable for that one in-flight request, so do
	// not reject it merely because the short admission TTL passes while HubCenter
	// is parsing or preparing the dispatch. Direct/internal callers that did not
	// claim a quote retain the expiry validation below.
	if (!quote.Claimed && !quote.ExpiresAt.After(time.Now().UTC())) || !strings.EqualFold(quote.HubID, req.HubID) || !strings.EqualFold(quote.TenantID, req.TenantID) ||
		!strings.EqualFold(quote.RequestID, req.RequestID) || !strings.EqualFold(quote.LogicalModel, logicalModel) ||
		!strings.EqualFold(quote.ServiceGroupID, group.ID) {
		return nil, fmt.Errorf("pricing quote does not match this request")
	}
	for _, route := range llmpool.OrderScoredProviderRoutes(req.Body, model) {
		logicalID, profile, members := lookupProviderArray(reg, route.Route.ProviderID, accept)
		if strings.EqualFold(route.Route.ProviderID, quote.ProviderID) && strings.EqualFold(proxyUpstreamModelForRoute(route.Route, profile, logicalModel), quote.UpstreamModel) {
			if logicalID == "" || len(members) == 0 {
				return nil, fmt.Errorf("quoted provider %s is not available", quote.ProviderID)
			}
			return []llmpool.DispatchProviderRoute{route.Route}, nil
		}
	}
	return nil, fmt.Errorf("quoted provider route is no longer configured")
}

func HandleProxyStreamRequest(ctx context.Context, cfg *ProxyConfig, req *ProxyRequest, dst ProxyStreamWriter) error {
	if dst == nil {
		return fmt.Errorf("stream writer is required")
	}
	ctx = WithUsageContext(ctx, req.HubID, req.TenantID)
	ctx = withOpenCodeSessionContext(ctx, req)
	dispatches, err := prepareProxyStreamDispatches(ctx, cfg, req)
	if err != nil {
		return err
	}
	_, err = handleProxyStreamDispatches(ctx, cfg, req, dst, dispatches)
	return err
}

func handleProxyStreamDispatches(ctx context.Context, cfg *ProxyConfig, req *ProxyRequest, dst ProxyStreamWriter, dispatches []*proxyDispatch) (*proxyDispatch, error) {
	var lastErr error
	gate := newProviderAttemptGate()
	// Bound the total time spent waiting for in-flight half-open probes across
	// all dispatches of this request (same budget as the non-streaming path).
	gateCtx, cancelGateWait := context.WithTimeout(ctx, defaultProxyCircuitProbeWait)
	defer cancelGateWait()
	quoteFailoverUsed := false
	for i := 0; i < len(dispatches); i++ {
		dispatch := dispatches[i]
		if dispatch == nil || dispatch.provider == nil {
			continue
		}
		members := dispatch.arrayMembers
		if len(members) == 0 {
			members = []*llmpool.ProviderConfig{dispatch.provider}
		}
		logicalID := strings.TrimSpace(dispatch.logicalProviderID)
		if logicalID == "" {
			logicalID = dispatch.provider.ID
		}
		responseModel := strings.TrimSpace(dispatch.responseModel)
		if responseModel == "" {
			responseModel = dispatch.model
		}
		arrayRateLimited := false
		for mi, member := range members {
			skip, claimed := false, false
			if member != nil {
				skip, claimed = arrayMemberDialGate(member.ID)
			}
			if skip {
				if lastErr == nil {
					lastErr = fmt.Errorf("provider %s is cooling down after upstream failures", member.ID)
				}
				continue
			}
			if until, blocked := memberQuotaBlocked(member, time.Now()); blocked {
				if claimed {
					releaseArrayMemberProbe(member.ID)
				}
				lastErr = memberQuotaError(member, until)
				continue
			}
			fresh, err := gate.before(gateCtx, cfg, member)
			if err != nil {
				if claimed {
					releaseArrayMemberProbe(member.ID)
				}
				lastErr = err
				continue
			}
			release, acqErr := acquireProxyConcurrency(cfg, member)
			if acqErr != nil {
				if claimed {
					releaseArrayMemberProbe(member.ID)
				}
				if shouldAbortResilienceProbe(fresh, mi < len(members)-1 || hasLaterDispatchForProvider(dispatches, i, member.ID)) {
					proxyAbortResilienceProbe(cfg, member.ID)
				}
				lastErr = fmt.Errorf("provider %s is at concurrency limit %d", member.ID, member.MaxConcurrency)
				continue
			}
			lease, until, blocked := admitMemberQuota(member, time.Now())
			if blocked {
				release()
				if claimed {
					releaseArrayMemberProbe(member.ID)
				}
				lastErr = memberQuotaError(member, until)
				continue
			}
			attemptModel := memberUpstreamModel(member, dispatch.route.Model, dispatch.model, "")
			if attemptModel == "" {
				release()
				releaseMemberQuota(lease)
				if claimed {
					releaseArrayMemberProbe(member.ID)
				}
				lastErr = fmt.Errorf("stream provider %s has no upstream model configured for %s", member.ID, dispatch.model)
				log.Printf("[llm-proxy] stream provider array %s member %s has no upstream model (logical=%s request=%s)", logicalID, member.ID, dispatch.model, req.RequestID)
				continue
			}
			attemptStarted := time.Now()
			result, err := func() (*providerStreamResult, error) {
				defer release()
				return egressProviderStream(ctx, cfg, member, req.Body, attemptModel, responseModel, dst)
			}()
			if tokenBankCapErr(err) {
				releaseMemberQuota(lease)
				if claimed {
					releaseArrayMemberProbe(member.ID)
				}
				return nil, err
			}
			if err != nil {
				if proxyCanceledWithoutStreamSuccess(ctx, result) {
					if result == nil || result.statusCode == 0 {
						releaseMemberQuota(lease)
					}
					if claimed {
						releaseArrayMemberProbe(member.ID)
					}
					proxyAbortResilienceProbe(cfg, member.ID)
					return nil, ctx.Err()
				}
				noteMemberAttempt(member.ID, 0, time.Since(attemptStarted), RedactProviderSecrets(err.Error(), member), "")
				pauseFailedArrayMember(dispatch.arrayMemberCount, member, 0)
				logged := trimMemberError(RedactProviderSecrets(err.Error(), member))
				log.Printf("[llm-proxy] stream provider array %s member %s transport failure: %s (logical=%s upstream=%s request=%s)", logicalID, member.ID, logged, dispatch.model, attemptModel, req.RequestID)
				if !hasLaterDispatchForProvider(dispatches, i, member.ID) {
					proxyRecordResilienceFailure(cfg, member)
				}
				lastErr = fmt.Errorf("stream provider %s failed for logical model %s upstream model %s: %w", member.ID, dispatch.model, attemptModel, redactConfiguredError(member, err))
				// wroteBusinessStream means the attempt was already handed to
				// the client. An uncommitted partial stays off the wire and is
				// not billed, so the next provider can still finish the request.
				if result != nil && result.wroteBusinessStream {
					recordProxyStreamUsage(ctx, cfg, req, dispatch, logicalID, member.ID, result, member)
					noteMemberTokens(member.ID, dispatch.billingInputTokens, dispatch.billingOutputTokens)
					return dispatch, lastErr
				}
				continue
			}
			if result == nil {
				pauseFailedArrayMember(dispatch.arrayMemberCount, member, 0)
				noteMemberAttempt(member.ID, 0, time.Since(attemptStarted), RedactProviderSecrets("empty response", member), "")
				lastErr = fmt.Errorf("stream provider %s failed for logical model %s upstream model %s: empty response", member.ID, dispatch.model, attemptModel)
				if !hasLaterDispatchForProvider(dispatches, i, member.ID) {
					proxyRecordResilienceFailure(cfg, member)
				}
				continue
			}
			if result.statusCode >= http.StatusBadRequest {
				snippet := proxyMemberErrorSnippet(member, result.errorBody)
				noteMemberAttempt(member.ID, result.statusCode, time.Since(attemptStarted), RedactProviderSecrets(fmt.Sprintf("HTTP %d%s", result.statusCode, snippet), member), "")
				lastErr = fmt.Errorf("stream provider %s failed for logical model %s upstream model %s: HTTP %d%s", member.ID, dispatch.model, attemptModel, result.statusCode, snippet)
				if shouldRetryProxyProviderFailure(result.statusCode, result.errorBody) {
					pauseFailedArrayMember(dispatch.arrayMemberCount, member, result.statusCode)
					log.Printf("[llm-proxy] stream provider array %s member %s attempt failed: HTTP %d%s (logical=%s upstream=%s request=%s)", logicalID, member.ID, result.statusCode, snippet, dispatch.model, attemptModel, req.RequestID)
					if proxyCanceledWithoutStreamSuccess(ctx, result) {
						proxyAbortResilienceProbe(cfg, member.ID)
						return nil, ctx.Err()
					}
					if isProxyRateLimitStatus(result.statusCode) {
						proxyOnProviderRateLimited(cfg, gate, member, lastErr)
						arrayRateLimited = true
					} else if !hasLaterDispatchForProvider(dispatches, i, member.ID) {
						proxyRecordResilienceFailure(cfg, member)
					}
					continue
				}
				if cfg.Resilience != nil {
					cfg.Resilience.RecordSuccess(member.ID)
				}
				clearArrayMemberPause(member.ID)
				log.Printf("[llm-proxy] stream provider array %s member %s attempt returned: HTTP %d%s (logical=%s upstream=%s request=%s)", logicalID, member.ID, result.statusCode, snippet, dispatch.model, attemptModel, req.RequestID)
				return nil, lastErr
			}
			if cfg.Resilience != nil {
				cfg.Resilience.RecordSuccess(member.ID)
			}
			clearArrayMemberPause(member.ID)
			noteMemberAttempt(member.ID, result.statusCode, time.Since(attemptStarted), "", "")
			recordProxyStreamUsage(ctx, cfg, req, dispatch, logicalID, member.ID, result, member)
			noteMemberTokens(member.ID, dispatch.billingInputTokens, dispatch.billingOutputTokens)
			return dispatch, nil
		}
		if !quoteFailoverUsed && req.Quote != nil {
			quoteFailoverUsed = true
			saved := *req.Quote
			req.Quote = nil
			dispatches = appendUndeliveredQuoteDispatches(ctx, cfg, req, dispatches, dispatch, &saved)
		}
		if arrayRateLimited {
			dispatches = proxyAppendSameGroupRateLimitDispatches(ctx, cfg, req, dispatches, dispatch, true)
		}
	}
	if lastErr != nil {
		log.Printf("[llm-proxy] all stream providers failed for model=%s hub=%s tenant=%s request=%s lastErr=%s", req.Model, req.HubID, req.TenantID, req.RequestID, trimMemberError(lastErr.Error()))
		return nil, fmt.Errorf("all stream providers failed, last error: %w", lastErr)
	}
	return nil, fmt.Errorf("no stream-capable providers available")
}

func recordProxyStreamUsage(ctx context.Context, cfg *ProxyConfig, req *ProxyRequest, dispatch *proxyDispatch, providerID, servedMemberID string, result *providerStreamResult, served *llmpool.ProviderConfig) {
	if cfg == nil || req == nil || dispatch == nil || result == nil {
		return
	}
	inputTokens, outputTokens := result.inputTokens, result.outputTokens
	if !result.inputTokensObserved || !result.outputTokensObserved {
		estimatedInput, estimatedOutput := estimateProxyTokenUsage(req.Body, []byte(result.outputText))
		if !result.inputTokensObserved {
			inputTokens = estimatedInput
		}
		if !result.outputTokensObserved {
			outputTokens = estimatedOutput
		}
	}
	// The HTTP handler emits the pricing snapshot only after this function
	// returns, so persist the final measured usage on the winning dispatch for
	// its response trailer. It is request-local and never reused.
	dispatch.billingInputTokens = inputTokens
	dispatch.billingOutputTokens = outputTokens
	dispatch.billingCachedInputTokens = result.cachedInputTokens
	dispatch.billingCacheWriteTokens = result.cacheWriteTokens
	// The trailer and the debit both have to name the member that answered.
	// Freezing the array profile's price would charge one share for another's
	// tokens whenever the tier rotated.
	if served != nil && IsTokenBankMemberID(served.ID) {
		dispatch.provider = served
		if req.Quote == nil {
			dispatch.pricing = proxyResolvedRequestTokenPricing(req, dispatch.matchedGroup, served, proxyDispatchLogicalID(dispatch), proxyUpstreamModelForRoute(dispatch.route, served, dispatch.model), proxyRequestStartedAt(req))
		}
	}
	upstreamModel := proxyUpstreamModelForRoute(dispatch.route, dispatch.provider, dispatch.model)
	credits, _, billedSnapshot := proxyRequestBillingCredits(req, dispatch.matchedGroup, dispatch.provider, dispatch.dispatchModel, dispatch.route, providerID, upstreamModel, inputTokens, outputTokens, result.cachedInputTokens, result.cacheWriteTokens, dispatch.pricing)
	// The trailer is written after this function returns, and it reads
	// dispatch.pricing rather than the snapshot just billed. Keep that field
	// aligned with the debit: a resolved directional price must stay, and a
	// multiplier-only route publishes the legacy rates billing just returned.
	if dispatch.pricing == nil && billedSnapshot != nil {
		copied := billedSnapshot.Pricing
		dispatch.pricing = &copied
	}

	var deductions []CreditDeduction
	billingGroupID := dispatch.billingGroupID
	if billingGroupID == "" && dispatch.matchedGroup != nil {
		billingGroupID = dispatch.matchedGroup.ID
	}
	if credits > 0 && dispatch.requiresGrant && dispatch.auth != nil && cfg.AuthChecker != nil {
		var deductErr error
		deductions, deductErr = cfg.AuthChecker.DeductCreditsForServiceGroup(ctx, req.HubID, req.TenantID, billingGroupID, credits)
		if deductErr != nil {
			log.Printf("[llm-proxy] WARN: stream credits deduction failed auth=%s group=%s credits=%.2f: %v", dispatch.auth.ID, billingGroupID, credits, deductErr)
		}
	}
	recordCredits := credits
	if dispatch.requiresGrant {
		recordCredits = totalDeductionCredits(deductions)
	}
	groupID := billingGroupID
	if groupID == "" && dispatch.matchedGroup != nil {
		groupID = dispatch.matchedGroup.ID
	}
	dispatchGroupID := groupID
	if dispatch.matchedGroup != nil && strings.TrimSpace(dispatch.matchedGroup.ID) != "" {
		dispatchGroupID = dispatch.matchedGroup.ID
	}
	settledSnapshot := proxyDispatchTokenPricingSnapshot(req, dispatch, upstreamModel)
	usageProviderID := providerIDKey(servedMemberID)
	if usageProviderID == "" {
		usageProviderID = providerID
	}
	if cfg.Usage != nil {
		if err := cfg.Usage.RecordUsage(ctx, &llmpool.UsageRecord{
			RequestID:         req.RequestID,
			ProviderID:        usageProviderID,
			Model:             dispatch.model,
			ServiceGroupID:    groupID,
			WorkloadClass:     req.WorkloadClass,
			ClassSource:       req.ClassSource,
			Preview:           llmpool.RequestTextPreview(req.Body, 200),
			InputTokens:       inputTokens,
			OutputTokens:      outputTokens,
			CachedInputTokens: result.cachedInputTokens,
			CacheWriteTokens:  result.cacheWriteTokens,
			CacheUsageSource:  proxyCacheUsageSourceObserved(result.cacheReadObserved, result.cacheWriteObserved, result.cachedInputTokens, result.cacheWriteTokens),
			UsageAnomaly:      proxyCacheUsageAnomaly(inputTokens, result.cachedInputTokens, result.cacheWriteTokens),
			PricingSource:     proxyPricingSource(settledSnapshot),
			Credits:           recordCredits,
			CacheHit:          false,
			AuthID:            deductionAuthIDs(deductions),
			Timestamp:         time.Now().UTC(),
		}); err != nil {
			log.Printf("[llm-proxy] WARN: record stream usage failed provider=%s model=%s request=%s: %v", providerID, dispatch.model, req.RequestID, err)
		}
	}
	// A streamed response settles on exactly the same terms as a buffered one.
	// The measured counts are the ones already persisted on the dispatch for
	// the response trailer, so the owner's payout and the consumer's bill are
	// computed from one measurement, not two.
	settleTokenBankUsageForProvider(ctx, cfg, req, tokenBankSettlementProviderID(providerID, servedMemberID), dispatch.model, TokenBankSettlementInput{
		InputTokens:       inputTokens,
		OutputTokens:      outputTokens,
		CachedInputTokens: result.cachedInputTokens,
		CacheWriteTokens:  result.cacheWriteTokens,
	}, llmpool.CreditsToMicrocredits(recordCredits), served)
	recordProxyClassHeadSample(cfg, req, dispatchGroupID)
	if cfg.Attempts != nil {
		if settledSnapshot != nil {
			if err := persistProxyBillingAttempt(cfg, ProxyBillingAttempt{HubID: req.HubID, TenantID: req.TenantID, RequestID: req.RequestID, StatusCode: http.StatusOK, ProviderID: providerID, PricingSnapshot: *settledSnapshot, CompletedAt: time.Now().UTC()}); err != nil {
				// A streamed response may already have exposed business events, so do
				// not manufacture a second response. Log the durable-fact failure for
				// the operator instead.
				log.Printf("[llm-proxy] ERROR: persist stream billing reconciliation attempt hub=%s tenant=%s request=%s: %v", req.HubID, req.TenantID, req.RequestID, err)
			}
		}
	}
}

func prepareProxyStreamDispatches(ctx context.Context, cfg *ProxyConfig, req *ProxyRequest) ([]*proxyDispatch, error) {
	dispatches, err := prepareProxyDispatches(ctx, cfg, req, acceptLiveStreamProvider, true, true)
	if err != nil {
		if strings.Contains(err.Error(), "no available providers") && !strings.Contains(err.Error(), "paused") {
			return nil, fmt.Errorf("no stream-capable providers available")
		}
		return nil, err
	}
	return dispatches, nil
}

type proxyDispatch struct {
	model                    string
	responseModel            string
	matchedGroup             *llmpool.ServiceGroup
	dispatchModel            *llmpool.DispatchModel
	route                    llmpool.DispatchProviderRoute
	provider                 *llmpool.ProviderConfig
	logicalProviderID        string
	arrayMembers             []*llmpool.ProviderConfig
	arrayMemberCount         int
	auth                     *TenantAuthorization
	requiresGrant            bool
	billingGroupID           string
	billingInputTokens       int64
	billingOutputTokens      int64
	billingCachedInputTokens int64
	billingCacheWriteTokens  int64
	pricing                  *llmpool.ResolvedTokenPricing
}

func proxyDispatchLogicalID(dispatch *proxyDispatch) string {
	if dispatch == nil {
		return ""
	}
	if id := strings.TrimSpace(dispatch.logicalProviderID); id != "" {
		return id
	}
	if dispatch.provider != nil {
		return strings.TrimSpace(dispatch.provider.ID)
	}
	return ""
}

func prepareProxyDispatch(ctx context.Context, cfg *ProxyConfig, req *ProxyRequest) (*proxyDispatch, error) {
	return prepareProxyQuoteDispatch(ctx, cfg, req, false)
}

func prepareProxyQuoteDispatch(ctx context.Context, cfg *ProxyConfig, req *ProxyRequest, stream bool) (*proxyDispatch, error) {
	accept := acceptLiveProvider
	if stream {
		accept = acceptLiveStreamProvider
	}
	dispatches, err := prepareProxyDispatches(ctx, cfg, req, accept, stream, false)
	if err != nil {
		return nil, err
	}
	if len(dispatches) == 0 {
		return nil, fmt.Errorf("no available providers for model %q", strings.TrimSpace(req.Model))
	}
	return dispatches[0], nil
}

func prepareProxyDispatches(ctx context.Context, cfg *ProxyConfig, req *ProxyRequest, accept func(*llmpool.ProviderConfig) bool, stream, rotate bool) ([]*proxyDispatch, error) {
	if cfg == nil || cfg.Service == nil || cfg.AuthChecker == nil {
		return nil, fmt.Errorf("proxy not configured")
	}
	if req == nil {
		return nil, fmt.Errorf("proxy request is required")
	}
	if req.Body == nil {
		return nil, fmt.Errorf("proxy request body is required")
	}
	if accept == nil {
		accept = acceptLiveProvider
	}
	ctx = WithUsageContext(ctx, req.HubID, req.TenantID)

	model := strings.TrimSpace(req.Model)
	if model == "" {
		if m, ok := req.Body["model"].(string); ok {
			model = strings.TrimSpace(m)
		}
	}
	if model == "" {
		return nil, fmt.Errorf("model not specified in request")
	}
	if canon := llmpool.CanonicalClientModel(model); llmpool.IsOfficialTierName(canon) {
		model = canon
	}
	requestedModel := model

	reg, err := cfg.Service.LoadRegistry(ctx)
	if err != nil {
		return nil, fmt.Errorf("load registry: %w", err)
	}
	matchedGroup, dispatchModel := matchProxyServiceGroupModel(reg, strings.TrimSpace(req.ServiceGroupID), model)
	if matchedGroup == nil {
		return nil, fmt.Errorf("model %q not available on this HubCenter", model)
	}
	model, matchedGroup, dispatchModel = applyProxyWorkloadRouting(req, cfg, reg, matchedGroup, dispatchModel, model)
	if matchedGroup == nil || dispatchModel == nil {
		return nil, fmt.Errorf("model %q not available on this HubCenter", model)
	}
	req.Model = model
	if req.Body != nil && strings.TrimSpace(model) != "" {
		req.Body["model"] = model
	}
	if requestedGroupID := strings.TrimSpace(req.ServiceGroupID); requestedGroupID != "" && !strings.EqualFold(requestedGroupID, strings.TrimSpace(matchedGroup.ID)) {
		logProxyServiceGroupAliasResolution(requestedGroupID, matchedGroup.ID, model, req.HubID, req.TenantID)
	}

	grant, err := authorizeProxyServiceGroup(ctx, cfg, req, reg, matchedGroup)
	if err != nil {
		return nil, err
	}
	auth := grant.auth
	requiresGrant := grant.requiresGrant
	billingGroupID := grant.billingGroupID
	if err := rejectIfTenantBound(ctx, cfg, req.HubID, req.TenantID); err != nil {
		return nil, err
	}

	orderedRoutes, quoteErr := proxyOrderedRoutesForRequest(cfg, reg, req, matchedGroup, dispatchModel, model, accept, proxyRequestStartedAt(req), stream)
	if quoteErr != nil {
		return nil, quoteErr
	}
	if len(orderedRoutes) == 0 {
		return nil, fmt.Errorf("no providers configured for model %q", model)
	}
	dispatches := make([]*proxyDispatch, 0, len(orderedRoutes))
	sawPaused := false
	sawCooling := false
	sawQuota := false
	sawWindow := false
	sawServeWindow := false
	triedArrays := map[string]struct{}{}
	for _, route := range orderedRoutes {
		if logicalProviderSeen(triedArrays, reg, route.ProviderID, route.Model) {
			continue
		}
		noteLogicalProvider(triedArrays, reg, route.ProviderID, route.Model)
		logicalID, profile, members := tokenBankRouteMembers(reg, route.ProviderID, accept, model, req, rotate)
		if len(members) == 0 {
			if arrayRouteModelPaused(reg, route.ProviderID, accept, model) {
				sawPaused = true
			} else if arrayRouteCooling(reg, route.ProviderID, accept) {
				sawCooling = true
			} else if arrayRouteQuotaBlocked(reg, route.ProviderID, accept) {
				sawQuota = true
			} else if arrayRouteShareWindowClosed(reg, route.ProviderID, accept, model, req.HubID, req.TenantID) {
				sawWindow = true
			} else if arrayRouteServeWindowClosed(reg, route.ProviderID, model) {
				sawServeWindow = true
			}
			continue
		}
		if profile == nil {
			copied := *members[0]
			profile = &copied
		}
		responseModel := requestedModel
		if responseModel == "" {
			responseModel = model
		}
		logicalModel, routeDispatch := proxyRouteDispatch(reg, matchedGroup, route, model, dispatchModel)
		upstreamModel := proxyUpstreamModelForRoute(route, profile, logicalModel)
		pricing := proxyResolvedRequestTokenPricing(req, matchedGroup, profile, logicalID, upstreamModel, proxyRequestStartedAt(req))
		dispatches = append(dispatches, &proxyDispatch{
			model:             logicalModel,
			responseModel:     responseModel,
			matchedGroup:      matchedGroup,
			dispatchModel:     routeDispatch,
			route:             route,
			provider:          profile,
			logicalProviderID: logicalID,
			arrayMembers:      members,
			arrayMemberCount:  len(providerArrayMemberIDs(reg, logicalID)),
			auth:              auth,
			requiresGrant:     requiresGrant,
			billingGroupID:    billingGroupID,
			pricing:           pricing,
		})
	}
	if len(dispatches) == 0 {
		if id := quotedTokenBankMemberID(req); id != "" {
			return nil, fmt.Errorf("quoted token bank member %s is not available", id)
		}
		if sawPaused {
			return nil, fmt.Errorf("no available providers for model %q: paused", model)
		}
		if sawCooling {
			return nil, fmt.Errorf("no available providers for model %q: cooling down", model)
		}
		if sawQuota {
			return nil, fmt.Errorf("no available providers for model %q: over request quota", model)
		}
		if sawWindow {
			return nil, fmt.Errorf("no available providers for model %q: outside share window", model)
		}
		if sawServeWindow {
			return nil, fmt.Errorf("no available providers for model %q: outside serve window", model)
		}
		return nil, fmt.Errorf("no available providers for model %q", model)
	}
	return dispatches, nil
}

type providerStreamResult struct {
	statusCode            int
	errorBody             []byte
	inputTokens           int64
	outputTokens          int64
	cachedInputTokens     int64
	cacheWriteTokens      int64
	cacheReadObserved     bool
	cacheWriteObserved    bool
	inputTokensObserved   bool
	outputTokensObserved  bool
	outputText            string
	outputTextBuilder     strings.Builder
	wroteStream           bool
	wroteBusinessStream   bool
	estimatedUsageWritten bool
}

func (r *providerStreamResult) appendOutputText(text string) {
	if text == "" {
		return
	}
	r.outputTextBuilder.WriteString(text)
	r.outputText = r.outputTextBuilder.String()
}

func streamProviderToWriter(ctx context.Context, client *http.Client, provider *llmpool.ProviderConfig, body map[string]any, upstreamModel, responseModel string, dst ProxyStreamWriter) (*providerStreamResult, error) {
	if provider == nil {
		return nil, fmt.Errorf("provider is required")
	}
	if !providerSupportsProxyStreaming(provider) {
		return nil, fmt.Errorf("provider %s does not support direct stream proxy", provider.ID)
	}
	reqBody := make(map[string]any, len(body)+2)
	for k, v := range body {
		reqBody[k] = v
	}
	reqBody["model"] = upstreamModel
	reqBody["stream"] = true
	delete(reqBody, "provider")
	delete(reqBody, "model_provider")
	sanitizeProxyStreamOptions(reqBody)
	// Ensure max_tokens is present for the upstream provider. The client may
	// have set it, but if not (or if it was stripped), enforce a generous default
	// so the backend model doesn't use a low internal default that truncates
	// tool call arguments. This is the authoritative "last chance" enforcement
	// before the request hits the actual LLM API.
	// Devin Cascade already defaults an omitted budget to 128000. Writing 65536
	// here would cut that budget and disagree with the non-stream path, which
	// leaves the field unset. A member output cap still applies below.
	if !devinMatches(provider) {
		if _, hasMax := reqBody["max_tokens"]; !hasMax {
			if _, hasMaxComp := reqBody["max_completion_tokens"]; !hasMaxComp {
				reqBody["max_tokens"] = 65536
			}
		}
	}
	if err := applyTokenBankRequestCaps(provider, reqBody); err != nil {
		return nil, err
	}
	// Client-stated reasoning intent must reach the upstream in its own
	// spelling: Agnes only honors reasoning_effort and silently ignores the
	// DeepSeek-style thinking object. Auto (no control in the body) stays
	// untouched. (Mirrors the non-stream path in
	// corelib/openai_compat_forward.go sanitizeOpenAICompatForwardBody.)
	upstreamCfg := corelib.MaclawLLMConfig{
		URL:   provider.APIURL,
		Model: upstreamModel,
	}
	corelib.RetargetReasoningControlsForUpstream(upstreamCfg, reqBody, corelib.ReasoningAPIChat)
	// DeepSeek V4+ on a native endpoint gets an explicit thinking object when
	// the client omitted one. AMD does not: that host rejects the object.
	// Finish turns a caller-supplied thinking value into reasoning_effort.
	corelib.AddAutoDeepSeekThinkingObject(upstreamCfg, reqBody)
	corelib.FinishOpenAIChatReasoningControls(upstreamCfg, reqBody)
	if provider != nil {
		// extra_body can replace a budget the cap already lowered. Clamp the
		// fields that remain. A drop_fields entry can still remove one.
		corelib.FinishMemberUpstreamBody(corelib.MaclawLLMConfig{
			MemberExtraBody:         provider.ExtraBody,
			MemberExtraBodyPriority: provider.ExtraBodyPriority,
			MemberDropFields:        provider.DropFields,
			MemberOutputTokenCap:    provider.MaxOutputTokensPerRequest,
		}, reqBody)
	}
	openCodePlan, openCodePlanned, err := planOpenCodeStream(provider, reqBody, upstreamModel)
	if err != nil {
		return nil, err
	}
	if openCodePlanned && openCodePlan.responses {
		return streamOpenCodeResponses(ctx, client, openCodePlan.cfg, reqBody, responseModel, dst)
	}

	var data []byte
	var cfg corelib.MaclawLLMConfig
	if openCodePlanned {
		data = openCodePlan.payload
		cfg = corelib.BindOpenCodeSessionID(ctx, openCodePlan.cfg)
	} else {
		data, err = json.Marshal(reqBody)
		if err != nil {
			return nil, fmt.Errorf("marshal stream request: %w", err)
		}
		cfg = corelib.LLMEndpointProvider{
			APIURL:             provider.APIURL,
			APIKey:             provider.APIKey,
			Model:              upstreamModel,
			Protocol:           provider.Protocol,
			WireAPI:            provider.WireAPI,
			AgentType:          RequestAgentType(provider.AgentType),
			UpstreamTimeoutSec: provider.UpstreamTimeoutSec,
			ExtraBody:          provider.ExtraBody,
			ExtraBodyPriority:  provider.ExtraBodyPriority,
			DropFields:         provider.DropFields,
		}.MaclawLLMConfig()
		cfg = corelib.BindOpenCodeSessionID(ctx, cfg)
	}
	baseStreamClient := proxyStreamingHTTPClient(client, cfg)
	client = baseStreamClient
	var decorateWorkBuddy func(*http.Request)
	client, provider, decorateWorkBuddy = prepareWorkBuddyStream(ctx, client, provider, upstreamModel)
	var decorateQoder func(*http.Request)
	client, provider, decorateQoder = prepareQoderStream(ctx, client, provider, upstreamModel)
	var decorateTrae func(*http.Request)
	client, provider, decorateTrae = prepareTraeStream(ctx, client, provider, upstreamModel)
	var decorateLobsterAI func(*http.Request)
	client, provider, decorateLobsterAI = prepareLobsterAIStream(ctx, client, provider, upstreamModel)
	var decorateUnifiedOAuth func(*http.Request)
	client, provider, decorateUnifiedOAuth = prepareUnifiedOAuthStream(ctx, client, provider, upstreamModel)
	client = prepareDevinStream(client, provider)
	endpointURL := provider.APIURL
	if wb, ok := workBuddyMaclawConfig(provider, upstreamModel); ok && strings.TrimSpace(wb.URL) != "" {
		endpointURL = wb.URL
	}
	if qd, ok := qoderMaclawConfig(provider, upstreamModel); ok && strings.TrimSpace(qd.URL) != "" {
		endpointURL = qd.URL
	}
	if tr, ok := traeMaclawConfig(provider, upstreamModel); ok && strings.TrimSpace(tr.URL) != "" {
		endpointURL = tr.URL
	}
	if lb, ok := lobsterAIMaclawConfig(provider, upstreamModel); ok && strings.TrimSpace(lb.URL) != "" {
		endpointURL = lb.URL
	}
	endpoint := openCodePlan.endpoint
	if !openCodePlanned {
		endpoint = corellm.BuildOpenAIChatCompletionsEndpoint(corelib.NormalizeGLMCodingPlanOpenAIBaseURL(endpointURL, cfg.UserAgent()))
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("build stream request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	if strings.TrimSpace(provider.APIKey) != "" {
		httpReq.Header.Set("Authorization", "Bearer "+strings.TrimSpace(provider.APIKey))
	}
	if ua := cfg.UserAgent(); strings.TrimSpace(ua) != "" {
		httpReq.Header.Set("User-Agent", ua)
	}
	corelib.SetCodeGenClientNameHeaderIfNeededWithName(httpReq, cfg.UserAgent())
	corelib.ApplyOpenCodeSessionHeader(httpReq, cfg)
	if decorateWorkBuddy != nil {
		decorateWorkBuddy(httpReq)
	}
	if decorateQoder != nil {
		decorateQoder(httpReq)
	}
	if decorateTrae != nil {
		decorateTrae(httpReq)
	}
	if decorateLobsterAI != nil {
		decorateLobsterAI(httpReq)
	}
	if decorateUnifiedOAuth != nil {
		decorateUnifiedOAuth(httpReq)
	}
	if openCodePlanned && corelib.OpenCodeZenAgentModel(openCodeZenFreeWireModel(data, upstreamModel)) && corellm.OpenCodeFreeDirectTransport(client) {
		if streamed, ok, err := streamOpenCodeFreeClient(ctx, data, responseModel, upstreamModel, provider.APIKey, body, dst, nil); ok {
			return streamed, err
		}
	}

	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized {
		var (
			refreshed *llmpool.ProviderConfig
			rotated   bool
			prepare   func(context.Context, *http.Client, *llmpool.ProviderConfig, string) (*http.Client, *llmpool.ProviderConfig, func(*http.Request))
		)
		switch strings.TrimSpace(provider.AuthKind) {
		case llmpool.ProviderAuthWorkBuddy:
			refreshed, rotated = forceRefreshWorkBuddyProvider(ctx, provider)
			prepare = prepareWorkBuddyStream
		case llmpool.ProviderAuthQoder:
			refreshed, rotated = forceRefreshQoderProvider(ctx, provider)
			prepare = prepareQoderStream
		case llmpool.ProviderAuthTrae:
			refreshed, rotated = forceRefreshTraeProvider(ctx, provider)
			prepare = prepareTraeStream
		case llmpool.ProviderAuthLobsterAI:
			refreshed, rotated = forceRefreshLobsterAIProvider(ctx, provider)
			prepare = prepareLobsterAIStream
		default:
			if isUnifiedOAuthKind(provider.AuthKind) {
				refreshed, rotated = forceRefreshUnifiedOAuthProvider(ctx, provider)
				prepare = prepareUnifiedOAuthStream
			}
		}
		if rotated && refreshed != nil && prepare != nil {
			retryReq, reqErr := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(data))
			if reqErr == nil {
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
				_ = resp.Body.Close()
				var retryDecorate func(*http.Request)
				retryClient, retryProvider, retryDecorate := prepare(ctx, baseStreamClient, refreshed, upstreamModel)
				provider = retryProvider
				retryReq.Header = httpReq.Header.Clone()
				if strings.TrimSpace(provider.APIKey) != "" {
					retryReq.Header.Set("Authorization", "Bearer "+strings.TrimSpace(provider.APIKey))
				}
				if retryDecorate != nil {
					retryDecorate(retryReq)
				}
				resp, err = retryClient.Do(retryReq)
				if err != nil {
					return nil, err
				}
			}
		}
	}
	defer resp.Body.Close()
	result := &providerStreamResult{statusCode: resp.StatusCode}
	if resp.StatusCode >= http.StatusBadRequest {
		result.errorBody, _ = io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		if streamed, ok, err := streamOpenCodeFreeClient(ctx, data, responseModel, upstreamModel, provider.APIKey, body, dst, result.errorBody); ok {
			return streamed, err
		}
		return result, nil
	}
	if devinMatches(provider) {
		if msg, failed := devinStreamOpenFailure(resp); failed {
			result.statusCode = http.StatusBadGateway
			result.errorBody = msg
			return result, nil
		}
	}
	if err := proxyProviderSSE(resp.Body, dst, responseModel, result, body); err != nil {
		return result, err
	}
	if !result.wroteBusinessStream {
		return result, fmt.Errorf("upstream stream ended before business data")
	}
	return result, nil
}

type proxyStreamingClientKey struct {
	base    *http.Client
	timeout time.Duration
}

var proxyStreamingClientCache sync.Map

func proxyStreamingHTTPClient(base *http.Client, cfg corelib.MaclawLLMConfig) *http.Client {
	headerTimeout := time.Duration(cfg.EffectiveTimeoutSec()) * time.Second
	if headerTimeout <= 0 {
		headerTimeout = time.Duration(corelib.DefaultLLMTimeoutSec) * time.Second
	}
	// Key on the caller's base pointer before substituting a fallback: a
	// freshly allocated fallback would otherwise miss the cache on every call
	// and leak one entry (and one connection pool) per request.
	key := proxyStreamingClientKey{base: base, timeout: headerTimeout}
	if cached, ok := proxyStreamingClientCache.Load(key); ok {
		return cached.(*http.Client)
	}
	resolvedBase := base
	if resolvedBase == nil {
		resolvedBase = corelib.NewLLMEndpointHTTPClient(cfg)
	}
	streamClient := *resolvedBase
	streamClient.Timeout = 0
	if transport, ok := resolvedBase.Transport.(*http.Transport); ok && transport != nil {
		clone := transport.Clone()
		// The base transport's header timeout is tuned for non-streaming
		// calls; a streaming provider may legitimately take longer to emit
		// its first response header, so apply the provider's timeout.
		clone.ResponseHeaderTimeout = headerTimeout
		// Streaming responses must not be held back by transparent gzip
		// buffering; request SSE verbatim.
		clone.DisableCompression = true
		streamClient.Transport = clone
	} else if resolvedBase.Transport == nil {
		if transport, ok := http.DefaultTransport.(*http.Transport); ok && transport != nil {
			clone := transport.Clone()
			clone.ResponseHeaderTimeout = headerTimeout
			streamClient.Transport = clone
		}
	}
	client := &streamClient
	actual, _ := proxyStreamingClientCache.LoadOrStore(key, client)
	return actual.(*http.Client)
}

func providerSupportsProxyStreaming(provider *llmpool.ProviderConfig) bool {
	if provider == nil {
		return false
	}
	if !strings.EqualFold(strings.TrimSpace(provider.Protocol), "") && !strings.EqualFold(strings.TrimSpace(provider.Protocol), "openai") {
		return false
	}
	wire := corelib.NormalizeLLMProviderWireAPI(provider.WireAPI)
	return wire == "chat"
}

func sanitizeProxyStreamOptions(body map[string]any) {
	if body == nil {
		return
	}
	if raw, ok := body["stream_options"]; ok {
		if options, ok := raw.(map[string]any); ok {
			options["include_usage"] = true
			return
		}
	}
	body["stream_options"] = map[string]any{"include_usage": true}
}

// proxyAttemptBuffer holds one upstream attempt. Business SSE reaches the
// client only after that attempt finishes cleanly, so a cut or an error
// event can move on to the next provider. Heartbeats stay on the real
// client writer and are not part of this buffer.
type proxyAttemptBuffer struct {
	buf bytes.Buffer
}

func (b *proxyAttemptBuffer) Write(p []byte) (int, error) {
	if b == nil {
		return 0, io.ErrClosedPipe
	}
	return b.buf.Write(p)
}

func (b *proxyAttemptBuffer) Flush() {}

func (b *proxyAttemptBuffer) commit(dst ProxyStreamWriter) error {
	if b == nil || b.buf.Len() == 0 {
		return nil
	}
	if dst == nil {
		return io.ErrClosedPipe
	}
	if _, err := dst.Write(b.buf.Bytes()); err != nil {
		return err
	}
	dst.Flush()
	return nil
}

// abandonUncommittedProxyStream drops the "bytes already reached the client"
// flags after a failed attempt. Token counters stay on this result only; the
// caller must not bill it.
func abandonUncommittedProxyStream(result *providerStreamResult) {
	if result == nil {
		return
	}
	result.wroteBusinessStream = false
	result.wroteStream = false
}

func proxyProviderSSE(src io.Reader, dst ProxyStreamWriter, responseModel string, result *providerStreamResult, reqBody map[string]any) (err error) {
	attempt := &proxyAttemptBuffer{}
	defer func() {
		if err != nil {
			abandonUncommittedProxyStream(result)
			return
		}
		if commitErr := attempt.commit(dst); commitErr != nil {
			err = commitErr
		}
	}()
	return writeProxyProviderSSE(src, attempt, responseModel, result, reqBody)
}

func writeProxyProviderSSE(src io.Reader, dst ProxyStreamWriter, responseModel string, result *providerStreamResult, reqBody map[string]any) error {
	scanner := bufio.NewScanner(src)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	event := make([]string, 0, 4)
	// [DONE] after business data finishes this attempt. A later read error or
	// error event must not discard that answer and switch providers.
	streamCompleted := false
	flushEvent := func() error {
		if len(event) == 0 {
			return nil
		}
		if !proxySSEEventHasNonEmptyData(event) {
			event = event[:0]
			return nil
		}
		eventType := proxySSEEventType(event)
		dataLines := proxySSEDataLines(event)
		combinedData := proxySSECombinedData(dataLines)
		if combinedData == "[DONE]" {
			if !result.wroteBusinessStream {
				event = event[:0]
				return nil
			}
			if err := proxyStreamWriteEstimatedUsageIfNeeded(dst, reqBody, result, responseModel); err != nil {
				return err
			}
			if _, err := io.WriteString(dst, "data: [DONE]\n\n"); err != nil {
				return err
			}
			result.wroteStream = true
			dst.Flush()
			event = event[:0]
			streamCompleted = true
			return nil
		}
		// Multiple data lines are one payload only when they form one JSON
		// value. A trailing data: [DONE] is not part of that value. A finished
		// chunk beside an empty data line, a non-JSON payload, or another
		// JSON value stays separate, so those neighbors are not glued into a
		// body the client drops.
		payloadLines, doneCount := splitTrailingSSEDone(dataLines)
		payloadText := proxySSECombinedData(payloadLines)
		if len(payloadLines) > 1 && json.Valid([]byte(payloadText)) {
			for _, line := range event {
				trimmed := strings.TrimSpace(line)
				if strings.HasPrefix(trimmed, "data:") || strings.HasPrefix(trimmed, ":") {
					continue
				}
				if _, err := io.WriteString(dst, line+"\n"); err != nil {
					return err
				}
			}
			forwardData := payloadText
			if processed, err := proxyStreamProcessData([]byte(payloadText), eventType, responseModel, result, true); err != nil {
				event = event[:0]
				return err
			} else if processed != nil {
				forwardData = string(processed)
			}
			if _, err := io.WriteString(dst, "data: "+forwardData+"\n\n"); err != nil {
				return err
			}
			result.wroteStream = true
			result.wroteBusinessStream = true
			dst.Flush()
			event = event[:0]
			if doneCount > 0 {
				if err := proxyStreamWriteEstimatedUsageIfNeeded(dst, reqBody, result, responseModel); err != nil {
					return err
				}
				if _, err := io.WriteString(dst, "data: [DONE]\n\n"); err != nil {
					return err
				}
				dst.Flush()
				streamCompleted = true
			}
			return nil
		}
		sawDone := false
		for _, line := range event {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "data:") {
				data := strings.TrimSpace(strings.TrimPrefix(trimmed, "data:"))
				if data == "[DONE]" {
					if !result.wroteBusinessStream {
						continue
					}
					if err := proxyStreamWriteEstimatedUsageIfNeeded(dst, reqBody, result, responseModel); err != nil {
						return err
					}
					if _, err := io.WriteString(dst, line+"\n"); err != nil {
						return err
					}
					result.wroteStream = true
					sawDone = true
					continue
				}
				forwardLine := line
				if data != "" {
					processed, err := proxyStreamProcessData([]byte(data), eventType, responseModel, result, true)
					if err != nil {
						event = event[:0]
						return err
					}
					if processed != nil {
						forwardLine = "data: " + string(processed)
					}
				}
				if _, err := io.WriteString(dst, forwardLine+"\n"); err != nil {
					return err
				}
				result.wroteStream = true
				result.wroteBusinessStream = true
				continue
			}
			if strings.HasPrefix(trimmed, ":") {
				continue
			}
			if _, err := io.WriteString(dst, line+"\n"); err != nil {
				return err
			}
		}
		if _, err := io.WriteString(dst, "\n"); err != nil {
			return err
		}
		dst.Flush()
		event = event[:0]
		if sawDone {
			streamCompleted = true
		}
		return nil
	}
	for scanner.Scan() {
		line := scanner.Text()
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			if err := flushEvent(); err != nil {
				return err
			}
			if streamCompleted {
				return nil
			}
			continue
		}
		event = append(event, line)
	}
	if err := flushEvent(); err != nil {
		return err
	}
	if streamCompleted {
		return nil
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if result != nil && result.wroteBusinessStream {
		if err := proxyStreamWriteEstimatedUsageIfNeeded(dst, reqBody, result, responseModel); err != nil {
			return err
		}
	}
	dst.Flush()
	return nil
}

func proxySSEEventHasNonEmptyData(event []string) bool {
	for _, line := range event {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "data:") && strings.TrimSpace(strings.TrimPrefix(trimmed, "data:")) != "" {
			return true
		}
	}
	return false
}

func proxySSEEventType(event []string) string {
	for _, line := range event {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "event:") {
			return strings.ToLower(strings.TrimSpace(strings.TrimPrefix(trimmed, "event:")))
		}
	}
	return ""
}

func proxySSEDataLines(event []string) []string {
	dataLines := make([]string, 0, len(event))
	for _, line := range event {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "data:") {
			dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(trimmed, "data:")))
		}
	}
	return dataLines
}

func proxySSECombinedData(dataLines []string) string {
	if len(dataLines) == 0 {
		return ""
	}
	if len(dataLines) == 1 {
		return dataLines[0]
	}
	return strings.Join(dataLines, "\n")
}

// splitTrailingSSEDone separates a suffix of data: [DONE] markers from the
// payload lines. A marker in the middle stays in the payload so two events
// are not joined across it.
func splitTrailingSSEDone(lines []string) (payload []string, done int) {
	end := len(lines)
	for end > 0 && lines[end-1] == "[DONE]" {
		end--
	}
	return lines[:end], len(lines) - end
}

func proxyStreamErrorFromData(eventType string, data []byte) error {
	_, err := proxyStreamProcessData(data, eventType, "", nil, true)
	return err
}

func proxyStreamProcessData(data []byte, eventType, responseModel string, result *providerStreamResult, checkStreamError bool) ([]byte, error) {
	var payload map[string]any
	if err := json.Unmarshal(data, &payload); err != nil {
		if checkStreamError && strings.EqualFold(eventType, "error") && strings.TrimSpace(string(data)) != "" {
			return nil, fmt.Errorf("upstream stream error: %s", strings.TrimSpace(string(data)))
		}
		return nil, nil
	}
	if checkStreamError {
		if text, ok := markedDevinStreamError(payload); ok {
			return nil, fmt.Errorf("upstream stream error: %s", text)
		}
		if streamErr := proxyStreamErrorFromPayload(eventType, payload); streamErr != nil {
			return nil, streamErr
		}
	}
	if strings.TrimSpace(responseModel) != "" {
		payload["model"] = responseModel
	}
	if result == nil {
		patched, err := json.Marshal(payload)
		if err != nil {
			return nil, nil
		}
		return patched, nil
	}
	if usage, _ := payload["usage"].(map[string]any); usage != nil {
		fields := corelib.ParseLLMUsageFields(usage)
		if fields.InputObserved {
			result.inputTokens = fields.Input
			result.inputTokensObserved = true
			rewriteProxyUsageToken(usage, "prompt_tokens", "input_tokens", fields.Input)
		}
		if fields.OutputObserved {
			result.outputTokens = fields.Output
			result.outputTokensObserved = true
			rewriteProxyUsageToken(usage, "completion_tokens", "output_tokens", fields.Output)
		}
		if (fields.InputObserved || fields.OutputObserved) && hasProxyUsageKey(usage, "total_tokens") {
			usage["total_tokens"] = fields.Input + fields.Output
		}
		// Usage can be emitted in more than one SSE event. Preserve the last
		// provider-reported value, but do not overwrite it with zero merely
		// because an intermediate event omitted cache details. Explicit zero is
		// still a measured value and therefore marks the source as observed.
		if fields.CachedObserved {
			result.cachedInputTokens = fields.Cached
			result.cacheReadObserved = true
		}
		if fields.WrittenObserved {
			result.cacheWriteTokens = fields.Written
			result.cacheWriteObserved = true
		}
	}
	result.appendOutputText(proxyStreamChunkText(payload))
	patched, err := json.Marshal(payload)
	if err != nil {
		return nil, nil
	}
	return patched, nil
}

func proxyStreamErrorFromPayload(eventType string, payload map[string]any) error {
	rawErr, ok := payload["error"]
	if (!ok || rawErr == nil) && proxyStreamPayloadLooksLikeTopLevelError(payload) {
		return fmt.Errorf("upstream stream error: %s", strings.TrimSpace(payload["message"].(string)))
	}
	if (!ok || rawErr == nil) && !strings.EqualFold(eventType, "error") {
		return nil
	}
	if message, ok := rawErr.(string); ok && strings.TrimSpace(message) != "" {
		return fmt.Errorf("upstream stream error: %s", strings.TrimSpace(message))
	}
	if errObj, ok := rawErr.(map[string]any); ok {
		if message, ok := errObj["message"].(string); ok && strings.TrimSpace(message) != "" {
			return fmt.Errorf("upstream stream error: %s", strings.TrimSpace(message))
		}
	}
	if message, ok := payload["message"].(string); ok && strings.TrimSpace(message) != "" {
		if strings.EqualFold(eventType, "error") || proxyStreamPayloadLooksLikeTopLevelError(payload) {
			return fmt.Errorf("upstream stream error: %s", strings.TrimSpace(message))
		}
	}
	return fmt.Errorf("upstream stream error")
}

func proxyStreamPayloadLooksLikeTopLevelError(payload map[string]any) bool {
	if payload == nil {
		return false
	}
	if _, ok := payload["choices"]; ok {
		return false
	}
	if _, ok := payload["object"]; ok {
		return false
	}
	code, hasCode := payload["code"].(string)
	if !hasCode || strings.TrimSpace(code) == "" {
		return false
	}
	message, hasMessage := payload["message"].(string)
	return hasMessage && strings.TrimSpace(message) != ""
}

func proxyStreamPatchAndMeasureData(data []byte, responseModel string, result *providerStreamResult) ([]byte, error) {
	return proxyStreamProcessData(data, "", responseModel, result, false)
}

func rewriteProxyUsageToken(usage map[string]any, primary, alias string, value int64) {
	if usage == nil {
		return
	}
	if _, ok := usage[primary]; ok {
		usage[primary] = value
	}
	if _, ok := usage[alias]; ok {
		usage[alias] = value
	}
}

func hasProxyUsageKey(usage map[string]any, key string) bool {
	if usage == nil {
		return false
	}
	_, ok := usage[key]
	return ok
}

func proxyStreamWriteEstimatedUsageIfNeeded(dst ProxyStreamWriter, reqBody map[string]any, result *providerStreamResult, responseModel string) error {
	if dst == nil || result == nil || result.estimatedUsageWritten {
		return nil
	}
	if result.inputTokensObserved && result.outputTokensObserved {
		return nil
	}
	estimatedInput, estimatedOutput := estimateProxyTokenUsage(reqBody, []byte(result.outputText))
	if !result.inputTokensObserved {
		result.inputTokens = estimatedInput
	}
	if !result.outputTokensObserved {
		result.outputTokens = estimatedOutput
	}
	if result.inputTokens == 0 && result.outputTokens == 0 {
		return nil
	}
	if !result.inputTokensObserved {
		result.inputTokensObserved = true
	}
	if !result.outputTokensObserved {
		result.outputTokensObserved = true
	}
	payload := map[string]any{
		"object":  "chat.completion.chunk",
		"choices": []any{},
		"usage": map[string]any{
			"prompt_tokens":     result.inputTokens,
			"completion_tokens": result.outputTokens,
			"total_tokens":      result.inputTokens + result.outputTokens,
			"estimated":         true,
		},
	}
	if model := strings.TrimSpace(responseModel); model != "" {
		payload["model"] = model
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if _, err := io.WriteString(dst, "data: "+string(data)+"\n\n"); err != nil {
		return err
	}
	result.estimatedUsageWritten = true
	result.wroteStream = true
	dst.Flush()
	return nil
}

func proxyStreamChunkText(payload map[string]any) string {
	var text strings.Builder
	choices, _ := payload["choices"].([]any)
	for _, item := range choices {
		choice, _ := item.(map[string]any)
		if choice == nil {
			continue
		}
		delta, _ := choice["delta"].(map[string]any)
		if delta != nil {
			text.WriteString(flattenProxyText(delta["content"]))
			text.WriteString(flattenProxyText(delta["reasoning_content"]))
			text.WriteString(flattenProxyText(delta["tool_calls"]))
			text.WriteString(flattenProxyText(delta["function_call"]))
		}
		text.WriteString(flattenProxyText(choice["text"]))
	}
	return text.String()
}

// proxyMemberErrorSnippet is the logged upstream excerpt with that member's
// configured keys removed before the text is shortened.
func proxyMemberErrorSnippet(member *llmpool.ProviderConfig, body []byte) string {
	return proxyProviderErrorSnippet([]byte(RedactProviderSecrets(string(body), member)))
}

func proxyProviderErrorSnippet(body []byte) string {
	text := strings.ToValidUTF8(string(body), "\ufffd")
	text = strings.Join(strings.Fields(strings.TrimSpace(text)), " ")
	text = proxyRedactDebugSecrets(text)
	if text == "" {
		return ""
	}
	if len([]rune(text)) > 500 {
		text = string([]rune(text)[:497]) + "..."
	}
	return ": " + text
}

func proxyRedactDebugSecrets(text string) string {
	for _, pattern := range proxyDebugSecretPatterns {
		text = pattern.ReplaceAllString(text, "${1}[redacted]")
	}
	return text
}

func acceptLiveProvider(provider *llmpool.ProviderConfig) bool {
	// ServeWindows is a dial gate like Paused: a provider outside its windows
	// stays configured but dispatch skips it, so a time-limited free tier is
	// not dialed at night and its siblings take the traffic instead.
	return provider != nil && !provider.Paused && llmpool.ServeWindowsAllows(provider.ServeWindows, time.Now())
}

func acceptLiveStreamProvider(provider *llmpool.ProviderConfig) bool {
	return acceptLiveProvider(provider) && providerSupportsProxyStreaming(provider)
}

func acquireProxyConcurrency(cfg *ProxyConfig, provider *llmpool.ProviderConfig) (func(), error) {
	if cfg == nil || cfg.Concurrency == nil || provider == nil {
		return func() {}, nil
	}
	release, err := cfg.Concurrency.TryAcquire(provider.ID, provider.MaxConcurrency)
	if err != nil {
		return nil, err
	}
	if release == nil {
		return func() {}, nil
	}
	return release, nil
}

type providerAttemptGate struct {
	admitted map[string]struct{}
	blocked  map[string]error
}

func newProviderAttemptGate() *providerAttemptGate {
	return &providerAttemptGate{
		admitted: map[string]struct{}{},
		blocked:  map[string]error{},
	}
}

func (g *providerAttemptGate) block(providerID string, err error) {
	if g == nil || err == nil {
		return
	}
	id := providerIDKey(providerID)
	if id == "" {
		return
	}
	if g.blocked == nil {
		g.blocked = map[string]error{}
	}
	g.blocked[id] = err
}

func (g *providerAttemptGate) before(ctx context.Context, cfg *ProxyConfig, provider *llmpool.ProviderConfig) (fresh bool, err error) {
	if g == nil {
		return false, proxyBeforeAttempt(ctx, cfg, provider)
	}
	if provider == nil {
		return false, fmt.Errorf("provider is required")
	}
	id := providerIDKey(provider.ID)
	if id == "" {
		return false, fmt.Errorf("provider id required")
	}
	if blocked := g.blocked[id]; blocked != nil {
		return false, blocked
	}
	if _, ok := g.admitted[id]; ok {
		return false, nil
	}
	if err := proxyBeforeAttempt(ctx, cfg, provider); err != nil {
		g.blocked[id] = err
		return false, err
	}
	g.admitted[id] = struct{}{}
	return true, nil
}

func shouldAbortResilienceProbe(fresh, hasLater bool) bool {
	return fresh || !hasLater
}

func proxyCanceledWithoutUpstreamSuccess(ctx context.Context, fwdErr error, resp *providerForwardResponse) bool {
	if ctx == nil || ctx.Err() == nil {
		return false
	}
	if fwdErr != nil || resp == nil {
		return true
	}
	return shouldRetryProxyProviderFailure(resp.StatusCode, resp.Body)
}

func proxyCanceledWithoutStreamSuccess(ctx context.Context, result *providerStreamResult) bool {
	if ctx == nil || ctx.Err() == nil {
		return false
	}
	if result != nil && result.wroteBusinessStream {
		return false
	}
	return true
}

const (
	defaultProxyCircuitThreshold = 2
	defaultProxyCircuitBaseMS    = 10_000
	defaultProxyCircuitMaxMS     = 300_000
	// How long a dispatch may wait for an in-flight half-open probe to settle
	// before skipping the provider. Prevents instantaneous pool-wide 503s
	// while a recovering provider's probe request is still upstream.
	defaultProxyCircuitProbeWait = 15 * time.Second
	// One 429 should take that upstream out of the same-group WRR pool long
	// enough for other members to absorb traffic. Matches corelib LLM failover.
	proxyRateLimitCooldownMS = 60_000
)

func proxyBeforeAttempt(ctx context.Context, cfg *ProxyConfig, provider *llmpool.ProviderConfig) error {
	if cfg == nil || cfg.Resilience == nil || provider == nil {
		return nil
	}
	return cfg.Resilience.BeforeAttemptWithProbeWait(ctx, provider.ID, proxyCircuitThreshold(provider), proxyCircuitBaseMS(provider), defaultProxyCircuitProbeWait)
}

func memberForwardStatus(resp *providerForwardResponse) int {
	if resp == nil {
		return 0
	}
	return resp.StatusCode
}

func memberForwardError(member *llmpool.ProviderConfig, resp *providerForwardResponse, fwdErr error) string {
	if fwdErr != nil {
		return fwdErr.Error()
	}
	if resp == nil {
		return "empty response"
	}
	if resp.StatusCode >= http.StatusBadRequest {
		// Redact before the 500-rune cut. Shortening first can leave a key prefix
		// that no longer matches the configured secret.
		return fmt.Sprintf("HTTP %d%s", resp.StatusCode, proxyMemberErrorSnippet(member, resp.Body))
	}
	return ""
}

func pauseFailedArrayMember(memberCount int, member *llmpool.ProviderConfig, statusCode int) {
	if memberCount <= 1 || member == nil {
		return
	}
	pause := arrayMemberFailurePause
	if member.CircuitBreakerCooldownMS > 0 {
		pause = time.Duration(member.CircuitBreakerCooldownMS) * time.Millisecond
	}
	if isProxyRateLimitStatus(statusCode) {
		pause = memberRateLimitPause(member)
	}
	pauseArrayMember(member.ID, pause)
}

func proxyRecordResilienceFailure(cfg *ProxyConfig, provider *llmpool.ProviderConfig) {
	if cfg == nil || cfg.Resilience == nil || provider == nil {
		return
	}
	cfg.Resilience.RecordFailureBackoff(provider.ID, proxyCircuitThreshold(provider), proxyCircuitBaseMS(provider), proxyCircuitMaxMS(provider))
}

func proxyOnProviderRateLimited(cfg *ProxyConfig, gate *providerAttemptGate, provider *llmpool.ProviderConfig, err error) {
	if provider == nil {
		return
	}
	if err == nil {
		err = fmt.Errorf("provider %s is rate limited", strings.TrimSpace(provider.ID))
	}
	proxyRecordRateLimit(cfg, provider)
	if gate != nil {
		gate.block(provider.ID, err)
	}
	log.Printf("[llm-proxy] provider %s rate-limited (HTTP 429), failing over to other same-group providers", provider.ID)
}

func proxyRecordRateLimit(cfg *ProxyConfig, provider *llmpool.ProviderConfig) {
	if cfg == nil || cfg.Resilience == nil || provider == nil {
		return
	}
	threshold := proxyCircuitThreshold(provider)
	cooldownMS := int(memberRateLimitPause(provider) / time.Millisecond)
	if provider == nil || provider.RateLimitCooldownSec <= 0 {
		if base := proxyCircuitBaseMS(provider); base > cooldownMS {
			cooldownMS = base
		}
	}
	maxMS := proxyCircuitMaxMS(provider)
	if cooldownMS > maxMS {
		maxMS = cooldownMS
	}
	// RecordFailureBackoff only opens the circuit once consecFailures reaches
	// the provider threshold (default 2). A single 429 must still take this
	// upstream out of WRR so the next quote/request prefers a sibling.
	for i := 0; i < threshold; i++ {
		if cfg.Resilience.Snapshot(provider.ID, threshold).State == "open" {
			return
		}
		cfg.Resilience.RecordFailureBackoff(provider.ID, threshold, cooldownMS, maxMS)
	}
}

func proxyAbortResilienceProbe(cfg *ProxyConfig, providerID string) {
	if cfg == nil || cfg.Resilience == nil {
		return
	}
	cfg.Resilience.AbortProbe(providerID)
}

func proxyCircuitThreshold(provider *llmpool.ProviderConfig) int {
	if provider == nil || provider.CircuitBreakerThreshold <= 0 {
		return defaultProxyCircuitThreshold
	}
	return provider.CircuitBreakerThreshold
}

func proxyCircuitBaseMS(provider *llmpool.ProviderConfig) int {
	if provider == nil {
		return defaultProxyCircuitBaseMS
	}
	if provider.CircuitBreakerCooldownMS > 0 {
		return provider.CircuitBreakerCooldownMS
	}
	if provider.FailureBackoffBaseMS > 0 {
		return provider.FailureBackoffBaseMS
	}
	return defaultProxyCircuitBaseMS
}

func proxyCircuitMaxMS(provider *llmpool.ProviderConfig) int {
	if provider == nil || provider.FailureBackoffMaxMS <= 0 {
		return defaultProxyCircuitMaxMS
	}
	return provider.FailureBackoffMaxMS
}

var proxyDispatchWRR = llmpool.NewWRRScheduler()

func reqWorkloadClass(req *ProxyRequest) string {
	if req == nil {
		return ""
	}
	return strings.TrimSpace(req.WorkloadClass)
}

func orderProxyDispatchRoutes(cfg *ProxyConfig, reg *Registry, group *llmpool.ServiceGroup, logicalModel, class string, scored []llmpool.ScoredProviderRoute, accept func(*llmpool.ProviderConfig) bool, startedAt time.Time, stream bool) []llmpool.DispatchProviderRoute {
	return orderProxyDispatchRoutesWithBody(cfg, reg, group, logicalModel, class, scored, accept, startedAt, stream, nil)
}

func orderProxyDispatchRoutesWithBody(cfg *ProxyConfig, reg *Registry, group *llmpool.ServiceGroup, logicalModel, class string, scored []llmpool.ScoredProviderRoute, accept func(*llmpool.ProviderConfig) bool, startedAt time.Time, stream bool, body map[string]any) []llmpool.DispatchProviderRoute {
	if accept == nil {
		accept = acceptLiveProvider
	}
	if startedAt.IsZero() {
		startedAt = time.Now()
	}
	primary := balanceProxyScoredRoutes(cfg, reg, scored, accept, startedAt, proxyDispatchPool(group, logicalModel, stream))
	extras := sameModelOfficialFailoverRoutes(reg, group, extraLiveServiceGroupFailoverRoutes(reg, group, logicalModel, primary, accept), logicalModel)
	out := append([]llmpool.DispatchProviderRoute(nil), primary...)
	if len(extras) > 0 {
		// Extras stay after every primary band. Same vendor-multiplier extras
		// WRR in their own pool; borrowed score/tier/route markup from other
		// models must not split that equal-weight group.
		out = append(out, balanceProxyExtraRoutes(cfg, reg, extras, accept, startedAt, proxyExtraDispatchPool(group, logicalModel, stream))...)
	}
	// Official high/mid/low siblings are a quality chain, not an equal-cost
	// band. Keep them after WRR extras so mid is always tried before low.
	return appendOfficialTierAvailabilityRoutes(reg, out, group, logicalModel, class, accept, body)
}

func balanceProxyScoredRoutes(cfg *ProxyConfig, reg *Registry, scored []llmpool.ScoredProviderRoute, accept func(*llmpool.ProviderConfig) bool, startedAt time.Time, pool string) []llmpool.DispatchProviderRoute {
	if len(scored) == 0 {
		return nil
	}
	candidates := make([]llmpool.BalanceCandidate, 0, len(scored))
	for _, item := range scored {
		meta, _ := proxyDispatchMeta(reg, item.Route.ProviderID)
		candidates = append(candidates, llmpool.BalanceCandidate{
			Route:               item.Route,
			Score:               item.Score,
			ResolutionTier:      item.ResolutionTier,
			EffectiveMultiplier: llmpool.EffectiveRouteMultiplier(meta, item.Route, startedAt),
			Sequence:            meta.Sequence,
			MaxConcurrency:      meta.MaxConcurrency,
			SkipWRR:             proxyLogicalRouteSkipWRR(cfg, reg, item.Route.ProviderID, accept),
		})
	}
	return balancedRoutes(proxyDispatchWRR, pool, candidates)
}

func balanceProxyExtraRoutes(cfg *ProxyConfig, reg *Registry, extras []llmpool.DispatchProviderRoute, accept func(*llmpool.ProviderConfig) bool, startedAt time.Time, pool string) []llmpool.DispatchProviderRoute {
	if len(extras) == 0 {
		return nil
	}
	candidates := make([]llmpool.BalanceCandidate, 0, len(extras))
	for _, route := range extras {
		meta, _ := proxyDispatchMeta(reg, route.ProviderID)
		candidates = append(candidates, llmpool.BalanceCandidate{
			Route:               route,
			EffectiveMultiplier: llmpool.ResolveCreditMultiplier(meta.Billing, startedAt),
			Sequence:            meta.Sequence,
			MaxConcurrency:      meta.MaxConcurrency,
			SkipWRR:             proxyLogicalRouteSkipWRR(cfg, reg, route.ProviderID, accept),
		})
	}
	return balancedRoutes(proxyDispatchWRR, pool, candidates)
}

func proxyDispatchMeta(reg *Registry, providerID string) (llmpool.ProviderDispatchMeta, *llmpool.ProviderConfig) {
	// Route ids name arrays. The provider record with that id may have left,
	// or the array id may not be a provider id at all.
	_, profile, members := lookupProviderArray(reg, providerID, func(*llmpool.ProviderConfig) bool { return true })
	provider := profile
	if len(members) > 0 {
		provider = members[0]
	}
	if provider == nil {
		provider = findProvider(reg, providerID)
	}
	if provider == nil {
		return llmpool.ProviderDispatchMeta{}, nil
	}
	return llmpool.MetaFromProvider(*provider), provider
}

func proxyLogicalRouteSkipWRR(cfg *ProxyConfig, reg *Registry, providerID string, accept func(*llmpool.ProviderConfig) bool) bool {
	_, _, members := lookupProviderArray(reg, providerID, accept)
	if len(members) == 0 {
		return true
	}
	for _, member := range members {
		if member == nil || arrayMemberCooling(member.ID) {
			continue
		}
		if !proxyRouteSkipWRR(cfg, member, accept) {
			return false
		}
	}
	return true
}

func proxyRouteSkipWRR(cfg *ProxyConfig, provider *llmpool.ProviderConfig, accept func(*llmpool.ProviderConfig) bool) bool {
	if accept == nil {
		accept = acceptLiveProvider
	}
	return provider == nil || !accept(provider) || providerCircuitOpen(cfg, provider)
}

func balancedRoutes(sched *llmpool.WRRScheduler, pool string, candidates []llmpool.BalanceCandidate) []llmpool.DispatchProviderRoute {
	balanced := llmpool.BalanceProviderRoutes(sched, pool, candidates)
	out := make([]llmpool.DispatchProviderRoute, 0, len(balanced))
	for _, item := range balanced {
		out = append(out, item.Route)
	}
	return out
}

func proxyDispatchPool(group *llmpool.ServiceGroup, logicalModel string, stream bool) string {
	pool := strings.TrimSpace(logicalModel)
	if group != nil {
		if id := strings.TrimSpace(group.ID); id != "" {
			if pool == "" {
				pool = id
			} else {
				pool = id + "\x1e" + pool
			}
		}
	}
	// Stream accept excludes non-SSE providers from WRR. Keep that membership
	// in its own pool so mixed stream/non-stream traffic does not reset LB.
	if stream {
		if pool == "" {
			return "stream"
		}
		return pool + "\x1estream"
	}
	return pool
}

func proxyExtraDispatchPool(group *llmpool.ServiceGroup, logicalModel string, stream bool) string {
	pool := proxyDispatchPool(group, logicalModel, stream)
	if pool == "" {
		return "extra"
	}
	return pool + "\x1eextra"
}

func providerCircuitOpen(cfg *ProxyConfig, provider *llmpool.ProviderConfig) bool {
	if cfg == nil || cfg.Resilience == nil || provider == nil {
		return false
	}
	return cfg.Resilience.Snapshot(provider.ID, proxyCircuitThreshold(provider)).State == "open"
}

func logicalProviderKeys(reg *Registry, providerID string) []string {
	var keys []string
	if key := providerIDKey(providerID); key != "" {
		keys = append(keys, key)
	}
	if reg != nil {
		if key := providerIDKey(resolveProviderArrayID(reg, providerID)); key != "" && (len(keys) == 0 || keys[0] != key) {
			keys = append(keys, key)
		}
	}
	return keys
}

func logicalProviderSeen(seen map[string]struct{}, reg *Registry, providerID, model string) bool {
	if seen == nil {
		return false
	}
	model = strings.ToLower(strings.TrimSpace(model))
	for _, key := range logicalProviderKeys(reg, providerID) {
		if _, ok := seen[key+"\x00"+model]; ok {
			return true
		}
	}
	return false
}

func logicalProviderNoted(seen map[string]struct{}, reg *Registry, providerID string) bool {
	if seen == nil {
		return false
	}
	for _, key := range logicalProviderKeys(reg, providerID) {
		if _, ok := seen[key]; ok {
			return true
		}
	}
	return false
}

func noteLogicalProvider(seen map[string]struct{}, reg *Registry, providerID, model string) {
	if seen == nil {
		return
	}
	model = strings.ToLower(strings.TrimSpace(model))
	for _, key := range logicalProviderKeys(reg, providerID) {
		seen[key] = struct{}{}
		seen[key+"\x00"+model] = struct{}{}
	}
}

func forgetLogicalProvider(seen map[string]struct{}, reg *Registry, providerID, model string) {
	if seen == nil {
		return
	}
	model = strings.ToLower(strings.TrimSpace(model))
	for _, key := range logicalProviderKeys(reg, providerID) {
		delete(seen, key)
		delete(seen, key+"\x00"+model)
	}
}

// failoverRouteProvider resolves a failover candidate id the same way a
// dispatch route is dialed: a standalone provider id, or an array id whose
// live members answer it. findProvider only knows standalone records, so an
// array id such as opencode-1 or deepseek found nothing and was dropped from
// every failover list. logicalID is what route.ProviderID must carry;
// profile is the live member that supplies model and billing metadata.
func failoverRouteProvider(reg *Registry, providerID string, accept func(*llmpool.ProviderConfig) bool) (string, *llmpool.ProviderConfig, bool) {
	providerID = strings.TrimSpace(providerID)
	if reg == nil || providerID == "" {
		return "", nil, false
	}
	if accept == nil {
		accept = acceptLiveProvider
	}
	logicalID, profile, members := lookupProviderArray(reg, providerID, accept)
	if len(members) == 0 {
		return "", nil, false
	}
	if profile == nil || !accept(profile) {
		profile = members[0]
	}
	if logicalID == "" {
		logicalID = strings.TrimSpace(profile.ID)
	}
	if logicalID == "" {
		return "", nil, false
	}
	return logicalID, profile, true
}

// failoverRouteProfile is failoverRouteProvider without the live gate: model
// resolution for sibling comparisons must see a paused provider's catalog too.
func failoverRouteProfile(reg *Registry, providerID string) *llmpool.ProviderConfig {
	_, profile, _ := lookupProviderArray(reg, providerID, func(*llmpool.ProviderConfig) bool { return true })
	return profile
}

// failoverRouteProfileTags returns profile carrying the capability tags of the
// array members egress can dial, matching buildDispatchModel. One member's
// tags can miss a capability a sibling advertises: opencode-1 lists opencode-2
// first while opencode-2-copy carries vision.
func failoverRouteProfileTags(reg *Registry, logicalID string, provider *llmpool.ProviderConfig) *llmpool.ProviderConfig {
	if provider == nil {
		return nil
	}
	tags := routeProviderCapabilityTags(reg, logicalID)
	if len(tags) == 0 {
		return provider
	}
	copied := *provider
	copied.CapabilityTags = unionCapabilityTags(provider.CapabilityTags, tags)
	return &copied
}

func extraLiveServiceGroupFailoverRoutes(reg *Registry, group *llmpool.ServiceGroup, logicalModel string, routes []llmpool.DispatchProviderRoute, accept func(*llmpool.ProviderConfig) bool) []llmpool.DispatchProviderRoute {
	if accept == nil {
		accept = acceptLiveProvider
	}
	seen := map[string]struct{}{}
	for _, route := range routes {
		noteLogicalProvider(seen, reg, route.ProviderID, route.Model)
	}
	var extras []llmpool.DispatchProviderRoute
	inGroupOnly := officialQualityScopedLogicalModel(group, logicalModel)
	routeReg := reg
	var providerIDs []string
	if inGroupOnly {
		routeReg = nil
		providerIDs = serviceGroupModelProviderIDs(group, logicalModel)
	} else {
		providerIDs = liveFailoverProviderIDs(reg, group, accept)
	}
	for _, providerID := range providerIDs {
		if providerIDKey(providerID) == "" {
			continue
		}
		if logicalProviderNoted(seen, reg, providerID) {
			continue
		}
		logicalID, provider, ok := failoverRouteProvider(reg, providerID, accept)
		if !ok {
			continue
		}
		noteLogicalProvider(seen, reg, logicalID, "")
		failoverRoutes := buildServiceGroupFailoverRoutes(routeReg, reg, group, logicalID, provider, logicalModel)
		if len(failoverRoutes) == 0 {
			continue
		}
		for _, route := range failoverRoutes {
			route.OriginalIndex = len(routes) + len(extras)
			extras = append(extras, route)
		}
	}
	return extras
}

func liveFailoverProviderIDs(reg *Registry, group *llmpool.ServiceGroup, accept func(*llmpool.ProviderConfig) bool) []string {
	if accept == nil {
		accept = acceptLiveProvider
	}
	var ids []string
	seen := map[string]struct{}{}
	add := func(providerID string) {
		logicalID, _, ok := failoverRouteProvider(reg, providerID, accept)
		if !ok {
			return
		}
		key := providerIDKey(logicalID)
		if key == "" {
			return
		}
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		ids = append(ids, logicalID)
	}
	addFromGroup := func(g *llmpool.ServiceGroup) {
		if g == nil {
			return
		}
		for _, model := range g.Models {
			for _, pc := range modelProviderConfigs(model) {
				add(pc.ProviderID)
			}
		}
	}
	addFromGroup(group)
	agentID := ""
	if group != nil {
		agentID = strings.TrimSpace(group.AgentID)
	}
	if reg != nil && agentID != "" {
		for i := range reg.ServiceGroups {
			g := &reg.ServiceGroups[i]
			if !strings.EqualFold(strings.TrimSpace(g.AgentID), agentID) {
				continue
			}
			addFromGroup(g)
		}
	}
	if reg != nil {
		for i := range reg.Providers {
			add(reg.Providers[i].ID)
		}
	}
	return ids
}

func buildServiceGroupFailoverRoutes(routeReg, lookupReg *Registry, group *llmpool.ServiceGroup, providerID string, provider *llmpool.ProviderConfig, logicalModel string) []llmpool.DispatchProviderRoute {
	id := strings.TrimSpace(providerID)
	if id == "" && provider != nil {
		id = strings.TrimSpace(provider.ID)
	}
	logicalModel = strings.TrimSpace(logicalModel)
	var out []llmpool.DispatchProviderRoute
	seen := map[string]struct{}{}
	add := func(route llmpool.DispatchProviderRoute) {
		route.ProviderID = id
		upstream := strings.ToLower(strings.TrimSpace(route.Model))
		if upstream == "" {
			upstream = strings.ToLower(logicalModel)
			route.Model = logicalModel
		}
		if upstream == "" || id == "" {
			return
		}
		if _, ok := seen[upstream]; ok {
			return
		}
		seen[upstream] = struct{}{}
		out = append(out, route)
	}
	addFromGroup := func(g *llmpool.ServiceGroup) {
		if g == nil {
			return
		}
		official := llmpool.NormalizeOfficialTier(logicalModel)
		for _, model := range g.Models {
			name := strings.TrimSpace(model.Name)
			if official != "" && !strings.EqualFold(name, official) && llmpool.CanonicalClientModel(name) != official {
				continue
			}
			for _, pc := range modelProviderConfigs(model) {
				if !strings.EqualFold(strings.TrimSpace(pc.ProviderID), id) {
					continue
				}
				route := llmpool.DispatchProviderRoute{ProviderID: id, Model: strings.TrimSpace(pc.Model)}
				copyFailoverRoutePolicy(&route, failoverRouteProfileTags(lookupReg, id, provider), model.CapabilityTags, pc)
				route.Model = proxyUpstreamModelForRoute(route, provider, strings.TrimSpace(model.Name))
				add(route)
			}
		}
	}

	knownModels := providerModelSet(provider)
	if logicalModel != "" && (len(knownModels) == 0 || hasFoldedKey(knownModels, logicalModel)) {
		route := llmpool.DispatchProviderRoute{ProviderID: id, Model: logicalModel}
		if name, pc, ok := findGroupProviderConfig(group, id, logicalModel); ok {
			var modelTags []string
			if matched := findGroupModelConfig(group, name); matched != nil {
				modelTags = matched.CapabilityTags
			}
			copyFailoverRoutePolicy(&route, failoverRouteProfileTags(lookupReg, id, provider), modelTags, pc)
			if model := strings.TrimSpace(pc.Model); model != "" {
				route.Model = model
			} else {
				route.Model = logicalModel
			}
		}
		add(route)
	}
	addFromGroup(group)
	if routeReg != nil {
		for i := range routeReg.ServiceGroups {
			g := &routeReg.ServiceGroups[i]
			if group != nil && strings.EqualFold(strings.TrimSpace(g.ID), strings.TrimSpace(group.ID)) {
				continue
			}
			addFromGroup(g)
		}
	}
	if len(out) == 0 {
		route := llmpool.DispatchProviderRoute{ProviderID: id}
		route.Model = proxyUpstreamModelForRoute(route, provider, logicalModel)
		add(route)
	}
	return out
}

func officialQualityScopedLogicalModel(group *llmpool.ServiceGroup, logicalModel string) bool {
	if llmpool.NormalizeOfficialTier(logicalModel) != "" {
		return true
	}
	return llmpool.NormalizeQuality(llmpool.QualityForModel(group, logicalModel)) != ""
}

func sameModelOfficialFailoverRoutes(reg *Registry, group *llmpool.ServiceGroup, routes []llmpool.DispatchProviderRoute, logicalModel string) []llmpool.DispatchProviderRoute {
	selected := llmpool.NormalizeOfficialTier(logicalModel)
	if selected == "" {
		selected = llmpool.OfficialTierForQuality(llmpool.QualityForModel(group, logicalModel))
	}
	if selected == "" || len(routes) == 0 {
		return routes
	}
	siblingKeys := officialSiblingUpstreamKeys(reg, group, selected)
	out := make([]llmpool.DispatchProviderRoute, 0, len(routes))
	for _, route := range routes {
		if officialFailoverRouteIsSibling(route, selected, siblingKeys) {
			continue
		}
		out = append(out, route)
	}
	return out
}

func officialFailoverRouteIsSibling(route llmpool.DispatchProviderRoute, selected string, siblingKeys map[string]struct{}) bool {
	if tier := llmpool.NormalizeOfficialTier(route.Model); tier != "" && !strings.EqualFold(tier, selected) {
		return true
	}
	_, ok := siblingKeys[providerRouteKey(route.ProviderID, route.Model)]
	return ok
}

func officialSiblingUpstreamKeys(reg *Registry, group *llmpool.ServiceGroup, selected string) map[string]struct{} {
	keys := map[string]struct{}{}
	if group == nil {
		return keys
	}
	add := func(providerID, model string) {
		if key := providerRouteKey(providerID, model); key != "" {
			keys[key] = struct{}{}
		}
	}
	for _, quality := range []string{llmpool.QualityHigh, llmpool.QualityMid, llmpool.QualityLow} {
		tier := llmpool.OfficialTierForQuality(quality)
		if tier == "" || strings.EqualFold(tier, selected) {
			continue
		}
		model := findGroupModelConfig(group, tier)
		if model == nil {
			continue
		}
		for _, pc := range modelProviderConfigs(*model) {
			providerID := strings.TrimSpace(pc.ProviderID)
			upstream := strings.TrimSpace(pc.Model)
			if upstream == "" {
				upstream = tier
			}
			add(providerID, upstream)
			add(providerID, tier)
			route := llmpool.DispatchProviderRoute{ProviderID: providerID, Model: strings.TrimSpace(pc.Model)}
			add(providerID, proxyUpstreamModelForRoute(route, failoverRouteProfile(reg, providerID), tier))
		}
	}
	// A provider the selected tier itself lists is not a sibling of it. The
	// same vendor can serve two tiers with the same upstream model (agnes-3.0-flash
	// sits on official-mid and official-low); without this subtraction the
	// selected tier's own route was dropped as if it belonged to another tier,
	// and a failed quote had no same-group fallback left.
	if selectedModel := findGroupModelConfig(group, selected); selectedModel != nil {
		for _, pc := range modelProviderConfigs(*selectedModel) {
			providerID := strings.TrimSpace(pc.ProviderID)
			route := llmpool.DispatchProviderRoute{ProviderID: providerID, Model: strings.TrimSpace(pc.Model)}
			for _, candidate := range []string{
				strings.TrimSpace(pc.Model),
				selected,
				proxyUpstreamModelForRoute(route, failoverRouteProfile(reg, providerID), selected),
			} {
				if key := providerRouteKey(providerID, candidate); key != "" {
					delete(keys, key)
				}
			}
		}
	}
	return keys
}

func appendOfficialTierAvailabilityRoutes(reg *Registry, dst []llmpool.DispatchProviderRoute, group *llmpool.ServiceGroup, logicalModel, class string, accept func(*llmpool.ProviderConfig) bool, body map[string]any) []llmpool.DispatchProviderRoute {
	if group == nil {
		return dst
	}
	quality := llmpool.QualityForModel(group, logicalModel)
	chain := llmpool.QualityAvailabilityChain(quality, class)
	if len(chain) == 0 {
		return dst
	}
	if accept == nil {
		accept = acceptLiveProvider
	}
	// An image stays off a band that cannot see when another band this
	// request is allowed to use can see. Plan and design omit low, so a
	// seeing low model does not remove mid. A long transcript does not
	// fail over onto low either; low still counts, so a request already
	// on a seeing low tier does not pick up a blind band. No vision tag
	// on an allowed band keeps the normal chain, including for a long
	// text request. A nil body does too.
	seeing := visionFailoverBands(reg, group, logicalModel, chain, body)
	holdLow := seeing != nil && llmpool.RequestHasLongContext(body)
	seen := map[string]struct{}{}
	providers := map[string]struct{}{}
	mark := func(routes []llmpool.DispatchProviderRoute) {
		for _, route := range routes {
			if pkey := providerIDKey(route.ProviderID); pkey != "" {
				providers[pkey] = struct{}{}
			}
			model := strings.TrimSpace(route.Model)
			if model == "" {
				model = proxyUpstreamModelForRoute(route, failoverRouteProfile(reg, route.ProviderID), logicalModel)
			}
			key := providerRouteKey(route.ProviderID, model)
			if key != "" {
				seen[key] = struct{}{}
			}
		}
	}
	mark(dst)
	for _, band := range chain {
		if seeing != nil {
			if _, ok := seeing[band]; !ok {
				continue
			}
		}
		if holdLow && band == llmpool.QualityLow {
			continue
		}
		tier := llmpool.OfficialTierForQuality(band)
		if tier == "" || strings.EqualFold(tier, logicalModel) {
			continue
		}
		model := findGroupModelConfig(group, tier)
		if model == nil {
			continue
		}
		for _, pc := range modelProviderConfigs(*model) {
			logicalID, provider, ok := failoverRouteProvider(reg, pc.ProviderID, accept)
			if !ok {
				continue
			}
			configuredModel := strings.TrimSpace(pc.Model)
			// A route naming no concrete upstream model dials the same member
			// models as this array's route in the band the request started on.
			// Retrying it under another tier only repeats the provider and can
			// bill the upper tier for the same model. An explicit pc.Model
			// remains a distinct route.
			if configuredModel == "" {
				if _, present := providers[providerIDKey(logicalID)]; present {
					continue
				}
			}
			route := llmpool.DispatchProviderRoute{ProviderID: logicalID, Model: configuredModel}
			copyFailoverRoutePolicy(&route, failoverRouteProfileTags(reg, logicalID, provider), model.CapabilityTags, pc)
			if upstream := strings.TrimSpace(proxyUpstreamModelForRoute(route, provider, tier)); upstream != "" {
				route.Model = upstream
			} else if strings.TrimSpace(route.Model) == "" {
				route.Model = tier
			}
			key := providerRouteKey(route.ProviderID, route.Model)
			if key == "" {
				continue
			}
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			if pkey := providerIDKey(logicalID); pkey != "" {
				providers[pkey] = struct{}{}
			}
			route.OriginalIndex = len(dst)
			dst = append(dst, route)
		}
	}
	return dst
}

// visionFailoverBands is the set of official qualities whose own tier can see
// this image. Nil means the caller keeps the full quality chain: the body has
// no image, or no model this request is allowed to use can see. An empty map
// means some allowed model can see, but none of the official tiers can, so no
// official extra is added. Allowed bands are the availability chain. The
// current model counts as well when it can see, so a plan request already on
// a seeing low tier does not fail over onto a blind mid. A vision tag on a
// model with no providers does not count. A tag on a model outside those
// bands does not count: climb will not select it, and plan or design will
// not use low. Tag resolution matches L1, including route lists that are
// already set and are not refilled from members.
func visionFailoverBands(reg *Registry, group *llmpool.ServiceGroup, logicalModel string, chain []string, body map[string]any) map[string]struct{} {
	if group == nil || !llmpool.RequestHasVisionContent(body) {
		return nil
	}
	scored := groupWithMemberCapabilityTags(reg, group)
	if !routableModelHasUsableTag(scored, logicalModel, chain, "vision") {
		return nil
	}
	seeing := map[string]struct{}{}
	for _, band := range []string{llmpool.QualityLow, llmpool.QualityMid, llmpool.QualityHigh} {
		tier := llmpool.OfficialTierForQuality(band)
		if tier == "" || !llmpool.ModelHasUsableTag(scored, tier, "vision") {
			continue
		}
		seeing[band] = struct{}{}
	}
	return seeing
}

// routableModelHasUsableTag reports a dialable model that advertises tag and
// sits in a band this request may use. The availability chain is that set.
// When the current model itself can see, its band counts too, including a
// low tier that plan or design would otherwise omit.
func routableModelHasUsableTag(group *llmpool.ServiceGroup, logicalModel string, chain []string, tag string) bool {
	if group == nil {
		return false
	}
	allowed := map[string]struct{}{}
	for _, band := range chain {
		band = llmpool.NormalizeQuality(band)
		if band != "" {
			allowed[band] = struct{}{}
		}
	}
	if llmpool.ModelHasUsableTag(group, logicalModel, tag) {
		if band := llmpool.QualityForModel(group, logicalModel); band != "" {
			allowed[band] = struct{}{}
		}
	}
	if len(allowed) == 0 {
		return false
	}
	for i := range group.Models {
		name := strings.TrimSpace(group.Models[i].Name)
		band := llmpool.QualityForModel(group, name)
		if _, ok := allowed[band]; !ok {
			continue
		}
		if llmpool.ModelHasUsableTag(group, name, tag) {
			return true
		}
	}
	return false
}

func providerRouteKey(providerID, model string) string {
	providerID = strings.ToLower(strings.TrimSpace(providerID))
	model = strings.ToLower(strings.TrimSpace(model))
	if providerID == "" || model == "" {
		return ""
	}
	return providerID + "\x1e" + model
}

func findGroupModelConfig(group *llmpool.ServiceGroup, name string) *llmpool.ModelConfig {
	if group == nil {
		return nil
	}
	name = strings.TrimSpace(name)
	for i := range group.Models {
		if strings.EqualFold(strings.TrimSpace(group.Models[i].Name), name) {
			return &group.Models[i]
		}
	}
	return nil
}

func providerModelSet(provider *llmpool.ProviderConfig) map[string]struct{} {
	if provider == nil || len(provider.Models) == 0 {
		return nil
	}
	out := map[string]struct{}{}
	for _, model := range provider.Models {
		model = strings.ToLower(strings.TrimSpace(model))
		if model == "" {
			continue
		}
		out[model] = struct{}{}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func hasFoldedKey(set map[string]struct{}, name string) bool {
	_, ok := set[strings.ToLower(strings.TrimSpace(name))]
	return ok
}

func providerIDKey(id string) string {
	return strings.ToLower(strings.TrimSpace(id))
}

func hasLaterRouteForProvider(routes []llmpool.DispatchProviderRoute, index int, providerID string) bool {
	providerID = strings.TrimSpace(providerID)
	if providerID == "" || index+1 >= len(routes) {
		return false
	}
	for _, route := range routes[index+1:] {
		if strings.EqualFold(strings.TrimSpace(route.ProviderID), providerID) {
			return true
		}
	}
	return false
}

func hasLaterDispatchForProvider(dispatches []*proxyDispatch, index int, providerID string) bool {
	providerID = strings.TrimSpace(providerID)
	if providerID == "" || index+1 >= len(dispatches) {
		return false
	}
	for _, dispatch := range dispatches[index+1:] {
		if dispatch != nil && dispatch.provider != nil && strings.EqualFold(strings.TrimSpace(dispatch.provider.ID), providerID) {
			return true
		}
	}
	return false
}

func findGroupProviderConfig(group *llmpool.ServiceGroup, providerID, preferModel string) (string, llmpool.ModelProviderConfig, bool) {
	providerID = strings.TrimSpace(providerID)
	preferModel = strings.TrimSpace(preferModel)
	if group == nil || providerID == "" {
		return "", llmpool.ModelProviderConfig{}, false
	}
	var fallbackName string
	var fallback llmpool.ModelProviderConfig
	hasFallback := false
	for _, model := range group.Models {
		for _, pc := range modelProviderConfigs(model) {
			if !strings.EqualFold(strings.TrimSpace(pc.ProviderID), providerID) {
				continue
			}
			name := strings.TrimSpace(model.Name)
			if preferModel != "" {
				if strings.EqualFold(name, preferModel) || strings.EqualFold(strings.TrimSpace(pc.Model), preferModel) {
					return name, pc, true
				}
				continue
			}
			if !hasFallback {
				fallbackName = name
				fallback = pc
				hasFallback = true
			}
		}
	}
	if preferModel != "" {
		return "", llmpool.ModelProviderConfig{}, false
	}
	return fallbackName, fallback, hasFallback
}

func copyFailoverRoutePolicy(route *llmpool.DispatchProviderRoute, provider *llmpool.ProviderConfig, modelTags []string, pc llmpool.ModelProviderConfig) {
	if route == nil {
		return
	}
	var providerTags []string
	if provider != nil {
		providerTags = provider.CapabilityTags
	}
	route.CapabilityTags = effectiveMemberCapabilityTags(modelTags, providerTags, pc.CapabilityTags)
	route.Priority = pc.Priority
	route.ResolutionTier = pc.ResolutionTier
	route.CreditMultiplier = pc.CreditMultiplier
}

func recordProxyClassHeadSample(cfg *ProxyConfig, req *ProxyRequest, groupID string) {
	if cfg == nil || cfg.Service == nil || req == nil || req.HeadPassthrough {
		return
	}
	ruleClass := strings.TrimSpace(req.RuleClass)
	if ruleClass == "" {
		ruleClass = req.WorkloadClass
	}
	ruleSource := strings.TrimSpace(req.RuleSource)
	if ruleSource == "" {
		ruleSource = req.ClassSource
	}
	preview := llmpool.LatestUserPreview(req.Body, 400)
	if strings.TrimSpace(preview) == "" {
		return
	}
	cfg.Service.RecordOfficialClassHeadSample(preview, ruleClass, ruleSource, req.HeadClass, req.HeadMaxP, groupID, req.HeadPassthrough)
}

func applyProxyWorkloadRouting(req *ProxyRequest, cfg *ProxyConfig, reg *Registry, group *llmpool.ServiceGroup, dispatchModel *llmpool.DispatchModel, model string) (string, *llmpool.ServiceGroup, *llmpool.DispatchModel) {
	if req == nil || group == nil {
		return model, group, dispatchModel
	}
	var runtime *llmpool.HeadRuntime
	if cfg != nil && cfg.Service != nil {
		runtime = cfg.Service.HeadRuntimeForGroup(strings.TrimSpace(group.ID), strings.TrimSpace(req.TenantID))
	}
	header := req.Header
	scoreGroup := group
	// A rewritten official tier still needs member tags when the user picked
	// auto. Hub does not have those tags, so the climb has to happen here.
	if llmpool.IsAutoModel(model) || (llmpool.ClientHeaderSelectsAuto(header) && llmpool.IsOfficialTierName(llmpool.CanonicalClientModel(model))) {
		scoreGroup = groupWithMemberCapabilityTags(reg, group)
	}
	dec := llmpool.ClassifyAndRouteWithHead(header, req.Body, scoreGroup, model, runtime)
	req.WorkloadClass = dec.Class
	req.ClassSource = dec.Source
	req.RuleClass = dec.RuleClass
	req.RuleSource = dec.RuleSource
	req.HeadClass = dec.HeadClass
	req.HeadMaxP = dec.HeadMaxP
	req.HeadPassthrough = dec.Passthrough
	if req.WorkloadClass == "" {
		req.WorkloadClass = llmpool.WorkloadUnclassified
	}
	resolved := strings.TrimSpace(dec.ResolvedModel)
	if resolved == "" {
		resolved = strings.TrimSpace(model)
	}
	if next := matchProxyResolvedModel(reg, group, resolved); next != nil {
		return resolved, group, next
	}
	if mismatchedOfficialDispatch(dispatchModel, resolved) {
		// A direct low pin can use auto's providers when the group has no low
		// row. A higher band, and auto's own result, must not.
		if pinnedLowUsesAutoRoutes(model, resolved, dispatchModel) {
			return resolved, group, dispatchModel
		}
		return resolved, group, nil
	}
	return resolved, group, dispatchModel
}

func pinnedLowUsesAutoRoutes(requested, resolved string, dispatch *llmpool.DispatchModel) bool {
	if dispatch == nil || len(dispatch.ProviderRoutes) == 0 || !llmpool.IsAutoModel(dispatch.Name) {
		return false
	}
	if llmpool.CanonicalClientModel(requested) != llmpool.OfficialTierLow {
		return false
	}
	return llmpool.CanonicalClientModel(resolved) == llmpool.OfficialTierLow
}

func mismatchedOfficialDispatch(dispatch *llmpool.DispatchModel, logicalModel string) bool {
	if dispatch == nil {
		return false
	}
	logicalCanon := llmpool.CanonicalClientModel(logicalModel)
	dispatchCanon := llmpool.CanonicalClientModel(dispatch.Name)
	if llmpool.IsAutoModel(dispatch.Name) && llmpool.IsOfficialTierName(logicalCanon) {
		return true
	}
	if !llmpool.IsOfficialTierName(dispatchCanon) {
		return false
	}
	if llmpool.IsAutoModel(logicalModel) {
		return true
	}
	if !llmpool.IsOfficialTierName(logicalCanon) {
		return false
	}
	return !strings.EqualFold(dispatchCanon, logicalCanon)
}

func matchProxyServiceGroupModel(reg *Registry, serviceGroupID, model string) (*llmpool.ServiceGroup, *llmpool.DispatchModel) {
	if reg == nil {
		return nil, nil
	}
	serviceGroupID = strings.TrimSpace(serviceGroupID)
	model = strings.TrimSpace(model)
	if isProxyOfficialHubEntry(serviceGroupID) {
		return matchProxyOfficialComputeFallback(reg, model)
	}
	if serviceGroupID != "" {
		for i := range reg.ServiceGroups {
			group := &reg.ServiceGroups[i]
			if !isProxyCatalogServiceGroup(group) {
				continue
			}
			if !strings.EqualFold(strings.TrimSpace(group.ID), serviceGroupID) {
				continue
			}
			if dispatchModel := matchProxyGroupModel(reg, group, model); dispatchModel != nil {
				return group, dispatchModel
			}
			if llmpool.NormalizeOfficialTier(model) != "" {
				if dispatchModel := matchProxyGroupModel(reg, group, "auto"); dispatchModel != nil && llmpool.IsAutoModel(dispatchModel.Name) {
					return group, dispatchModel
				}
				return group, nil
			}
			if fallback, dispatchModel := matchProxyConfiguredDefault(reg, model); fallback != nil {
				return fallback, dispatchModel
			}
			return matchProxyHubEntryFallback(reg, serviceGroupID, model)
		}
		if fallback, dispatchModel := matchProxyConfiguredDefault(reg, model); fallback != nil {
			return fallback, dispatchModel
		}
		return matchProxyHubEntryFallback(reg, serviceGroupID, model)
	}
	for i := range reg.ServiceGroups {
		group := &reg.ServiceGroups[i]
		if !isProxyCatalogServiceGroup(group) {
			continue
		}
		if dispatchModel := matchProxyGroupModel(reg, group, model); dispatchModel != nil {
			return group, dispatchModel
		}
	}
	return nil, nil
}

func matchProxyResolvedModel(reg *Registry, group *llmpool.ServiceGroup, model string) *llmpool.DispatchModel {
	next := matchProxyGroupModel(reg, group, model)
	if next == nil {
		return nil
	}
	// matchProxyGroupModel maps auto onto Models[0] in dynamic groups. That
	// placeholder must not become the dispatch for a quality-tier request.
	if llmpool.IsAutoModel(model) && !llmpool.IsAutoModel(next.Name) {
		return nil
	}
	return next
}

func matchProxyGroupModel(reg *Registry, group *llmpool.ServiceGroup, model string) *llmpool.DispatchModel {
	if group == nil {
		return nil
	}
	for j := range group.Models {
		if strings.EqualFold(strings.TrimSpace(group.Models[j].Name), strings.TrimSpace(model)) {
			return buildDispatchModel(reg, &group.Models[j])
		}
	}
	if canon := llmpool.CanonicalClientModel(model); llmpool.IsOfficialTierName(canon) {
		for j := range group.Models {
			if llmpool.CanonicalClientModel(group.Models[j].Name) == canon {
				return buildDispatchModel(reg, &group.Models[j])
			}
		}
	}
	if llmpool.IsAutoModel(model) && llmpool.IsDynamicKind(group.Kind) {
		for j := range group.Models {
			if llmpool.IsAutoModel(group.Models[j].Name) {
				return buildDispatchModel(reg, &group.Models[j])
			}
		}
		if len(group.Models) > 0 {
			return buildDispatchModel(reg, &group.Models[0])
		}
	}
	return nil
}

func matchProxyHubEntryFallback(reg *Registry, serviceGroupID, model string) (*llmpool.ServiceGroup, *llmpool.DispatchModel) {
	if !isProxySystemFreeAlias(serviceGroupID) {
		return nil, nil
	}
	if group, dispatchModel := matchProxyServiceGroupModelByAccessPolicy(reg, model, AccessPolicyFree); group != nil {
		return group, dispatchModel
	}
	return matchProxyOfficialComputeFallback(reg, model)
}

func matchProxyConfiguredDefault(reg *Registry, model string) (*llmpool.ServiceGroup, *llmpool.DispatchModel) {
	if reg == nil {
		return nil, nil
	}
	id := catalogServiceGroupID(reg, reg.DefaultServiceGroupID)
	if id == "" {
		return nil, nil
	}
	return matchProxyServiceGroupModelByID(reg, id, model)
}

func matchProxyOfficialComputeFallback(reg *Registry, model string) (*llmpool.ServiceGroup, *llmpool.DispatchModel) {
	// Official Hub traffic bills a compute card. Skip a misconfigured free
	// redeem / maclaw-official group instead of treating it as paid compute.
	if group, dispatchModel := matchProxyConfiguredDefault(reg, model); serviceGroupRequiresGrant(group) {
		return group, dispatchModel
	}
	for _, fallbackID := range proxyComputeFallbackServiceGroupIDs {
		group, dispatchModel := matchProxyServiceGroupModelByID(reg, fallbackID, model)
		if !serviceGroupRequiresGrant(group) {
			continue
		}
		return group, dispatchModel
	}
	return matchProxyServiceGroupModelByAccessPolicy(reg, model, AccessPolicyGrantRequired)
}

func matchProxyServiceGroupModelByID(reg *Registry, serviceGroupID, model string) (*llmpool.ServiceGroup, *llmpool.DispatchModel) {
	serviceGroupID = strings.TrimSpace(serviceGroupID)
	for i := range reg.ServiceGroups {
		group := &reg.ServiceGroups[i]
		if !strings.EqualFold(strings.TrimSpace(group.ID), serviceGroupID) {
			continue
		}
		if dispatchModel := matchProxyGroupModel(reg, group, model); dispatchModel != nil {
			return group, dispatchModel
		}
		return nil, nil
	}
	return nil, nil
}

func matchProxyServiceGroupModelByAccessPolicy(reg *Registry, model, accessPolicy string) (*llmpool.ServiceGroup, *llmpool.DispatchModel) {
	for i := range reg.ServiceGroups {
		group := &reg.ServiceGroups[i]
		if !isProxyCatalogServiceGroup(group) {
			continue
		}
		if normalizeServiceGroupAccessPolicy(group.AccessPolicy) != accessPolicy {
			continue
		}
		if dispatchModel := matchProxyGroupModel(reg, group, model); dispatchModel != nil {
			return group, dispatchModel
		}
	}
	return nil, nil
}

func isProxySystemFreeAlias(serviceGroupID string) bool {
	return strings.EqualFold(strings.TrimSpace(serviceGroupID), proxySystemFreeAliasServiceGroupID)
}

func isProxyOfficialHubEntry(serviceGroupID string) bool {
	return llmpool.IsHubOfficialServiceGroup(serviceGroupID)
}

func isProxyCatalogServiceGroup(group *llmpool.ServiceGroup) bool {
	return group != nil && !isProxyOfficialHubEntry(group.ID)
}

func serviceGroupRequiresGrant(group *llmpool.ServiceGroup) bool {
	return group != nil && normalizeServiceGroupAccessPolicy(group.AccessPolicy) == AccessPolicyGrantRequired
}

// proxyGrant is the card that pays for one proxied request.
// BillingGroupID is that card's service group. A pinned official tier is
// dispatched on the maclaw-official pool, which is not itself the tenant's
// compute card. Auto already bills the card by entering through the Hub
// official entry; the pin must use the same card.
type proxyGrant struct {
	auth           *TenantAuthorization
	requiresGrant  bool
	billingGroupID string
}

func authorizeProxyServiceGroup(ctx context.Context, cfg *ProxyConfig, req *ProxyRequest, reg *Registry, matched *llmpool.ServiceGroup) (proxyGrant, error) {
	grant := proxyGrant{}
	if matched != nil {
		grant.billingGroupID = strings.TrimSpace(matched.ID)
	}
	if !serviceGroupRequiresGrant(matched) {
		return grant, nil
	}
	if cfg == nil || cfg.AuthChecker == nil || req == nil {
		return proxyGrant{}, fmt.Errorf("authorization denied: proxy not configured")
	}
	grant.requiresGrant = true
	auth, err := cfg.AuthChecker.CheckAccess(ctx, req.HubID, req.TenantID, matched.ID)
	if err == nil {
		grant.auth = auth
		return grant, nil
	}
	// Only a quality pin shares auto's card. A concrete model on the official
	// pool still needs that pool's own grant.
	if !llmpool.IsOfficialTierName(req.Model) {
		return proxyGrant{}, fmt.Errorf("authorization denied: %w", err)
	}
	card := proxyOfficialComputeGrantGroup(reg, matched)
	if card == nil {
		return proxyGrant{}, fmt.Errorf("authorization denied: %w", err)
	}
	cardAuth, cardErr := cfg.AuthChecker.CheckAccess(ctx, req.HubID, req.TenantID, card.ID)
	if cardErr != nil {
		if !strings.Contains(cardErr.Error(), "no active authorization") {
			return proxyGrant{}, fmt.Errorf("authorization denied: %w", cardErr)
		}
		return proxyGrant{}, fmt.Errorf("authorization denied: %w", err)
	}
	log.Printf("[llm-proxy] official pool %s billed to compute grant group=%s hub=%s tenant=%s model=%s", matched.ID, card.ID, req.HubID, req.TenantID, strings.TrimSpace(req.Model))
	grant.auth = cardAuth
	grant.billingGroupID = strings.TrimSpace(card.ID)
	return grant, nil
}

// proxyOfficialComputeGrantGroup is the group auto bills when Hub sends the
// official entry. It is empty when that group is the official pool itself.
func proxyOfficialComputeGrantGroup(reg *Registry, pool *llmpool.ServiceGroup) *llmpool.ServiceGroup {
	if reg == nil || pool == nil || !llmpool.IsOfficialConventionGroupID(pool.ID) {
		return nil
	}
	card, _ := matchProxyOfficialComputeFallback(reg, "auto")
	if card == nil || strings.EqualFold(strings.TrimSpace(card.ID), strings.TrimSpace(pool.ID)) {
		return nil
	}
	if !serviceGroupRequiresGrant(card) {
		return nil
	}
	return card
}

func shouldRetryProxyProviderStatus(statusCode int) bool {
	return shouldRetryProxyProviderFailure(statusCode, nil)
}

// shouldRetryProxyProviderFailure reports that this member did not accept the
// request, so the array should pause it, log the failure, and try the next
// member. When every member fails this way, the route loop continues to the
// next route. A 400 is included only when the body says the model is missing;
// other 400s are the caller's request and are returned as-is.
func shouldRetryProxyProviderFailure(statusCode int, body []byte) bool {
	if statusCode == http.StatusPaymentRequired || proxyUpstreamRejectedModel(statusCode, body) {
		return true
	}
	return statusCode >= 500 ||
		statusCode == http.StatusNotFound ||
		statusCode == http.StatusUnprocessableEntity ||
		statusCode == http.StatusUnauthorized ||
		statusCode == http.StatusForbidden ||
		isProxyRateLimitStatus(statusCode)
}

func proxyUpstreamRejectedModel(statusCode int, body []byte) bool {
	if statusCode != http.StatusBadRequest || len(body) == 0 {
		return false
	}
	text := strings.ToLower(string(body))
	if strings.Contains(text, "模型不存在") || strings.Contains(text, "模型未找到") || strings.Contains(text, "无此模型") {
		return true
	}
	if !strings.Contains(text, "model") {
		return false
	}
	for _, phrase := range []string{
		"not found",
		"does not exist",
		"doesn't exist",
		"unknown model",
		"no such model",
		"invalid model",
		"model_not_found",
		"model not supported",
		"model is not supported",
		"model not available",
		"model is not available",
		"model unavailable",
		"no available model",
	} {
		if strings.Contains(text, phrase) {
			return true
		}
	}
	return false
}

func isProxyRateLimitStatus(statusCode int) bool {
	return statusCode == http.StatusTooManyRequests
}

// sameGroupRateLimitFailoverRoutes lists other live providers configured on the
// same service group. Quoted requests pin a single route for billing; a 429 is
// the exception because that upstream did not consume the request.
func sameGroupRateLimitFailoverRoutes(reg *Registry, group *llmpool.ServiceGroup, logicalModel string, seen map[string]struct{}, accept func(*llmpool.ProviderConfig) bool) []llmpool.DispatchProviderRoute {
	if group == nil {
		return nil
	}
	if accept == nil {
		accept = acceptLiveProvider
	}
	added := map[string]struct{}{}
	for key := range seen {
		if key = providerIDKey(key); key != "" {
			added[key] = struct{}{}
		}
	}
	var extras []llmpool.DispatchProviderRoute
	addProvider := func(providerID string) {
		logicalID, provider, ok := failoverRouteProvider(reg, providerID, accept)
		if !ok {
			return
		}
		key := providerIDKey(logicalID)
		if key == "" {
			return
		}
		if _, ok := added[key]; ok {
			return
		}
		added[key] = struct{}{}
		// nil route registry keeps failover inside this service group; the
		// lookup registry still resolves array member tags and models.
		extras = append(extras, buildServiceGroupFailoverRoutes(nil, reg, group, logicalID, provider, logicalModel)...)
	}
	providerIDs := serviceGroupModelProviderIDs(group, logicalModel)
	if !officialQualityScopedLogicalModel(group, logicalModel) {
		providerIDs = nil
		for _, model := range group.Models {
			for _, pc := range modelProviderConfigs(model) {
				providerIDs = append(providerIDs, pc.ProviderID)
			}
		}
	}
	for _, providerID := range providerIDs {
		addProvider(providerID)
	}
	return extras
}

func serviceGroupModelProviderIDs(group *llmpool.ServiceGroup, logicalModel string) []string {
	model := findGroupModelConfig(group, logicalModel)
	if model == nil {
		return nil
	}
	var ids []string
	seen := map[string]struct{}{}
	for _, pc := range modelProviderConfigs(*model) {
		key := providerIDKey(pc.ProviderID)
		if key == "" {
			continue
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		ids = append(ids, strings.TrimSpace(pc.ProviderID))
	}
	return ids
}

func proxyAppendSameGroupRateLimitRoutes(ordered []llmpool.DispatchProviderRoute, reg *Registry, group *llmpool.ServiceGroup, logicalModel, class string, accept func(*llmpool.ProviderConfig) bool, body map[string]any) []llmpool.DispatchProviderRoute {
	seen := map[string]struct{}{}
	for _, route := range ordered {
		if key := providerIDKey(route.ProviderID); key != "" {
			seen[key] = struct{}{}
		}
	}
	extras := sameModelOfficialFailoverRoutes(reg, group, sameGroupRateLimitFailoverRoutes(reg, group, logicalModel, seen, accept), logicalModel)
	out := append([]llmpool.DispatchProviderRoute(nil), ordered...)
	if len(extras) > 0 {
		out = append(out, extras...)
	}
	next := appendOfficialTierAvailabilityRoutes(reg, out, group, logicalModel, class, accept, body)
	if len(next) == len(ordered) {
		return ordered
	}
	groupID := ""
	if group != nil {
		groupID = strings.TrimSpace(group.ID)
	}
	log.Printf("[llm-proxy] 429 failover appending %d same-group provider routes model=%s group=%s", len(next)-len(ordered), logicalModel, groupID)
	return next
}

// quotePinnedArrayHasSiblings reports that the quote priced one member of a
// multi-member array. The other members can still answer this request.
func quotePinnedArrayHasSiblings(reg *Registry, quote *ProxyQuote) bool {
	if reg == nil || quote == nil || strings.TrimSpace(quote.MemberID) == "" {
		return false
	}
	return len(providerArrayMemberIDs(reg, quote.ProviderID)) > 1
}

// appendUndeliveredQuoteRoutes adds the providers an unquoted request would
// dial after the quoted provider failed before any business bytes were sent.
// Routes already attempted are skipped, except a quoted array that still has
// sibling members: that array is appended once so the other members can run.
// The extra list is the same set orderProxyDispatchRoutes would append, but
// it is not passed through the WRR balancer, so this request does not take a
// turn. The caller clears req.Quote first so the provider that finishes is
// billed at its own price. Official high/mid/low still follows the quality
// chain, so a lower tier can finish the call when the quoted tier cannot.
func appendUndeliveredQuoteRoutes(cfg *ProxyConfig, reg *Registry, req *ProxyRequest, group *llmpool.ServiceGroup, logicalModel string, current []llmpool.DispatchProviderRoute, saved *ProxyQuote, stream bool) []llmpool.DispatchProviderRoute {
	if cfg == nil || reg == nil || req == nil || group == nil || saved == nil {
		return current
	}
	accept := acceptLiveProvider
	if stream {
		accept = acceptLiveStreamProvider
	}
	var pinned llmpool.DispatchProviderRoute
	pinnedOK := false
	for _, route := range current {
		key := providerIDKey(route.ProviderID)
		if key == "" {
			continue
		}
		if !pinnedOK && key == providerIDKey(saved.ProviderID) {
			pinned = route
			pinnedOK = true
		}
	}
	// Keep the attempted list stable for the extra-provider walk. Appending
	// the array first must not make that walk treat the sibling retry as a
	// provider that has already been listed.
	attempted := current
	added := 0
	if pinnedOK && quotePinnedArrayHasSiblings(reg, saved) {
		current = append(current, pinned)
		added++
	}
	extras := sameModelOfficialFailoverRoutes(reg, group, extraLiveServiceGroupFailoverRoutes(reg, group, logicalModel, attempted, accept), logicalModel)
	if len(extras) > 0 {
		current = append(current, extras...)
		added += len(extras)
	}
	beforeTiers := len(current)
	current = appendOfficialTierAvailabilityRoutes(reg, current, group, logicalModel, reqWorkloadClass(req), accept, req.Body)
	added += len(current) - beforeTiers
	if added > 0 {
		log.Printf("[llm-proxy] quoted upstream failed before delivery; switching providers model=%s group=%s request=%s added=%d", logicalModel, strings.TrimSpace(group.ID), req.RequestID, added)
	}
	return current
}

func appendUndeliveredQuoteDispatches(ctx context.Context, cfg *ProxyConfig, req *ProxyRequest, dispatches []*proxyDispatch, seed *proxyDispatch, saved *ProxyQuote) []*proxyDispatch {
	if cfg == nil || cfg.Service == nil || req == nil || seed == nil || seed.matchedGroup == nil || saved == nil {
		return dispatches
	}
	reg, err := cfg.Service.LoadRegistry(ctx)
	if err != nil || reg == nil {
		return dispatches
	}
	routes := make([]llmpool.DispatchProviderRoute, 0, len(dispatches))
	for _, dispatch := range dispatches {
		if dispatch != nil {
			routes = append(routes, dispatch.route)
		}
	}
	before := len(routes)
	combined := appendUndeliveredQuoteRoutes(cfg, reg, req, seed.matchedGroup, seed.model, routes, saved, true)
	if len(combined) <= before {
		return dispatches
	}
	startedAt := proxyRequestStartedAt(req)
	for _, route := range combined[before:] {
		logicalID, profile, members := tokenBankRouteMembers(reg, route.ProviderID, acceptLiveStreamProvider, seed.model, req, true)
		if len(members) == 0 || profile == nil {
			continue
		}
		logicalModel, routeDispatch := proxyRouteDispatch(reg, seed.matchedGroup, route, seed.model, seed.dispatchModel)
		upstreamModel := proxyUpstreamModelForRoute(route, profile, logicalModel)
		dispatches = append(dispatches, &proxyDispatch{
			model:             logicalModel,
			responseModel:     seed.responseModel,
			matchedGroup:      seed.matchedGroup,
			dispatchModel:     routeDispatch,
			route:             route,
			provider:          profile,
			logicalProviderID: logicalID,
			arrayMembers:      members,
			arrayMemberCount:  len(providerArrayMemberIDs(reg, logicalID)),
			auth:              seed.auth,
			requiresGrant:     seed.requiresGrant,
			billingGroupID:    seed.billingGroupID,
			pricing:           proxyResolvedRequestTokenPricing(req, seed.matchedGroup, profile, logicalID, upstreamModel, startedAt),
		})
	}
	return dispatches
}

func proxyAppendSameGroupRateLimitDispatches(ctx context.Context, cfg *ProxyConfig, req *ProxyRequest, dispatches []*proxyDispatch, seed *proxyDispatch, stream bool) []*proxyDispatch {
	if cfg == nil || cfg.Service == nil || seed == nil || seed.matchedGroup == nil {
		return dispatches
	}
	reg, err := cfg.Service.LoadRegistry(ctx)
	if err != nil || reg == nil {
		return dispatches
	}
	seen := map[string]struct{}{}
	for _, dispatch := range dispatches {
		if dispatch == nil {
			continue
		}
		id := strings.TrimSpace(dispatch.logicalProviderID)
		if id == "" && dispatch.provider != nil {
			id = dispatch.provider.ID
		}
		if key := providerIDKey(id); key != "" {
			seen[key] = struct{}{}
		}
	}
	accept := acceptLiveProvider
	if stream {
		accept = acceptLiveStreamProvider
	}
	ordered := make([]llmpool.DispatchProviderRoute, 0, len(dispatches))
	for _, dispatch := range dispatches {
		if dispatch != nil {
			ordered = append(ordered, dispatch.route)
		}
	}
	extras := sameModelOfficialFailoverRoutes(reg, seed.matchedGroup, sameGroupRateLimitFailoverRoutes(reg, seed.matchedGroup, seed.model, seen, accept), seed.model)
	combined := append(append([]llmpool.DispatchProviderRoute(nil), ordered...), extras...)
	var requestBody map[string]any
	if req != nil {
		requestBody = req.Body
	}
	combined = appendOfficialTierAvailabilityRoutes(reg, combined, seed.matchedGroup, seed.model, reqWorkloadClass(req), accept, requestBody)
	if len(combined) <= len(ordered) {
		return dispatches
	}
	startedAt := proxyRequestStartedAt(req)
	for _, route := range combined[len(ordered):] {
		// The same selector as the first dial. A quoted token-bank member is
		// not replaced by another share after a 429: that share has its own price.
		logicalID, profile, members := tokenBankRouteMembers(reg, route.ProviderID, accept, seed.model, req, true)
		if len(members) == 0 || profile == nil {
			continue
		}
		logicalModel, routeDispatch := proxyRouteDispatch(reg, seed.matchedGroup, route, seed.model, seed.dispatchModel)
		upstreamModel := proxyUpstreamModelForRoute(route, profile, logicalModel)
		dispatches = append(dispatches, &proxyDispatch{
			model:             logicalModel,
			responseModel:     seed.responseModel,
			matchedGroup:      seed.matchedGroup,
			dispatchModel:     routeDispatch,
			route:             route,
			provider:          profile,
			logicalProviderID: logicalID,
			arrayMembers:      members,
			arrayMemberCount:  len(providerArrayMemberIDs(reg, logicalID)),
			auth:              seed.auth,
			requiresGrant:     seed.requiresGrant,
			billingGroupID:    seed.billingGroupID,
			pricing:           proxyResolvedRequestTokenPricing(req, seed.matchedGroup, profile, logicalID, upstreamModel, startedAt),
		})
	}
	groupID := strings.TrimSpace(seed.matchedGroup.ID)
	log.Printf("[llm-proxy] 429 stream failover appending %d same-group provider routes model=%s group=%s", len(combined)-len(ordered), seed.model, groupID)
	return dispatches
}

// ---------------------------------------------------------------------------
// internal helpers
// ---------------------------------------------------------------------------

func findProvider(reg *Registry, id string) *llmpool.ProviderConfig {
	if reg == nil {
		return nil
	}
	idx := providerIndex(reg, id)
	if idx < 0 {
		return nil
	}
	got := reg.Providers[idx]
	return &got
}

type providerForwardResponse struct {
	StatusCode int
	Body       []byte
}

func proxyRouteDispatch(reg *Registry, group *llmpool.ServiceGroup, route llmpool.DispatchProviderRoute, fallback string, dispatch *llmpool.DispatchModel) (string, *llmpool.DispatchModel) {
	logical := officialLogicalModelForRoute(reg, group, route, fallback)
	if next := matchProxyResolvedModel(reg, group, logical); next != nil {
		return logical, next
	}
	return logical, dispatch
}

func officialLogicalModelForRoute(reg *Registry, group *llmpool.ServiceGroup, route llmpool.DispatchProviderRoute, fallback string) string {
	if tier := llmpool.NormalizeOfficialTier(route.Model); tier != "" {
		return tier
	}
	if group == nil {
		return fallback
	}
	if officialRouteMatchesTier(reg, group, route, fallback) {
		if tier := llmpool.NormalizeOfficialTier(fallback); tier != "" {
			return tier
		}
		return fallback
	}
	quality := llmpool.QualityForOfficialTier(fallback)
	if quality == "" {
		quality = llmpool.NormalizeQuality(fallback)
	}
	for _, band := range llmpool.QualityAvailabilityChain(quality, "") {
		tier := llmpool.OfficialTierForQuality(band)
		if tier == "" || strings.EqualFold(tier, fallback) {
			continue
		}
		if officialRouteMatchesTier(reg, group, route, tier) {
			return tier
		}
	}
	return fallback
}

func officialRouteMatchesTier(reg *Registry, group *llmpool.ServiceGroup, route llmpool.DispatchProviderRoute, logicalModel string) bool {
	tier := llmpool.NormalizeOfficialTier(logicalModel)
	if tier == "" || group == nil {
		return false
	}
	model := findGroupModelConfig(group, tier)
	if model == nil {
		return false
	}
	for _, pc := range modelProviderConfigs(*model) {
		if !strings.EqualFold(strings.TrimSpace(pc.ProviderID), strings.TrimSpace(route.ProviderID)) {
			continue
		}
		candidate := llmpool.DispatchProviderRoute{ProviderID: strings.TrimSpace(pc.ProviderID), Model: strings.TrimSpace(pc.Model)}
		upstream := strings.TrimSpace(proxyUpstreamModelForRoute(candidate, failoverRouteProfile(reg, pc.ProviderID), tier))
		if upstream == "" {
			upstream = tier
		}
		if strings.EqualFold(upstream, strings.TrimSpace(route.Model)) {
			return true
		}
	}
	return false
}

func proxyUpstreamModelForRoute(route llmpool.DispatchProviderRoute, provider *llmpool.ProviderConfig, logicalModel string) string {
	if route.Model != "" {
		return route.Model
	}
	// A token-bank member dials the model in its id. That name is not the
	// service-group route when the caller asked for a billing band. Pricing
	// and the quote are attached to official-mid/high/low. Looking the route
	// up by hy3 misses it, and the quote is rejected for having no price.
	if served, ok := tokenBankServedModel(provider); ok {
		logicalModel = strings.TrimSpace(logicalModel)
		if logicalModel == "" || strings.EqualFold(served, logicalModel) || isBillingBandName(logicalModel) {
			if isBillingBandName(logicalModel) && !strings.EqualFold(served, logicalModel) {
				return logicalModel
			}
			return served
		}
	}
	if provider != nil {
		switch len(provider.Models) {
		case 1:
			return provider.Models[0]
		default:
			for _, m := range provider.Models {
				if m == logicalModel {
					return logicalModel
				}
			}
		}
	}
	return logicalModel
}

func forwardToProvider(ctx context.Context, client *http.Client, provider *llmpool.ProviderConfig, body map[string]any, upstreamModel, responseModel string) (*providerForwardResponse, error) {
	return forwardToProviderAttempts(ctx, client, provider, body, upstreamModel, responseModel, true)
}

func forwardToProviderAttempts(ctx context.Context, client *http.Client, provider *llmpool.ProviderConfig, body map[string]any, upstreamModel, responseModel string, retry bool) (*providerForwardResponse, error) {
	if provider == nil {
		return nil, fmt.Errorf("provider is required")
	}
	if err := applyTokenBankRequestCaps(provider, body); err != nil {
		return nil, err
	}
	if resp, handled, err := tryForwardWorkBuddy(ctx, client, provider, body, upstreamModel, responseModel, retry); handled || err != nil {
		return resp, err
	}
	if resp, handled, err := tryForwardQoder(ctx, client, provider, body, upstreamModel, responseModel, retry); handled || err != nil {
		return resp, err
	}
	if resp, handled, err := tryForwardTrae(ctx, client, provider, body, upstreamModel, responseModel, retry); handled || err != nil {
		return resp, err
	}
	if resp, handled, err := tryForwardLobsterAI(ctx, client, provider, body, upstreamModel, responseModel, retry); handled || err != nil {
		return resp, err
	}
	if resp, handled, err := tryForwardOpenCode(ctx, client, provider, body, upstreamModel, responseModel, retry); handled || err != nil {
		return resp, err
	}
	if resp, handled, err := tryForwardDevin(ctx, client, provider, body, upstreamModel, responseModel, retry); handled || err != nil {
		return resp, err
	}
	baseClient := client
	if isUnifiedOAuthKind(provider.AuthKind) {
		if refreshed, _ := refreshUnifiedOAuthProvider(ctx, provider); refreshed != nil {
			provider = refreshed
		}
		if cred := ProviderToCredential(*provider); cred != nil {
			client = providerauth.WrapClientWithAuth(baseClient, *cred, provider.Protocol, provider.APIURL)
		}
	}
	endpointProvider := corelib.LLMEndpointProvider{
		ID:                        provider.ID,
		Name:                      provider.Name,
		APIURL:                    provider.APIURL,
		APIKey:                    provider.APIKey,
		Model:                     upstreamModel,
		Protocol:                  provider.Protocol,
		WireAPI:                   provider.WireAPI,
		AgentType:                 RequestAgentType(provider.AgentType),
		UpstreamTimeoutSec:        provider.UpstreamTimeoutSec,
		MaxConcurrency:            provider.MaxConcurrency,
		MaxQueueWaiters:           provider.MaxQueueWaiters,
		QueueTimeoutMS:            provider.QueueTimeoutMS,
		CircuitBreakerThreshold:   provider.CircuitBreakerThreshold,
		CircuitBreakerCooldownMS:  provider.CircuitBreakerCooldownMS,
		FailureBackoffBaseMS:      provider.FailureBackoffBaseMS,
		FailureBackoffMaxMS:       provider.FailureBackoffMaxMS,
		ExtraBody:                 provider.ExtraBody,
		ExtraBodyPriority:         provider.ExtraBodyPriority,
		DropFields:                provider.DropFields,
		MaxOutputTokensPerRequest: provider.MaxOutputTokensPerRequest,
	}
	doAttempt := func(p *llmpool.ProviderConfig, c *http.Client) ([]byte, int, error) {
		ep := endpointProvider
		ep.APIKey = p.APIKey
		if retry {
			return corelib.ForwardLLMEndpointProviderRequest(ctx, ep, body, c, responseModel)
		}
		fwd := make(map[string]any, len(body))
		for k, v := range body {
			fwd[k] = v
		}
		llmCfg := corelib.BindOpenCodeSessionID(ctx, ep.MaclawLLMConfig())
		return corelib.ForwardOpenAICompatRequest(ctx, llmCfg, fwd, c, responseModel)
	}
	respBody, statusCode, err := doAttempt(provider, client)
	if statusCode == http.StatusUnauthorized && isUnifiedOAuthKind(provider.AuthKind) {
		if refreshed, rotated := forceRefreshUnifiedOAuthProvider(ctx, provider); rotated && refreshed != nil {
			provider = refreshed
			retryClient := baseClient
			if cred := ProviderToCredential(*provider); cred != nil {
				retryClient = providerauth.WrapClientWithAuth(baseClient, *cred, provider.Protocol, provider.APIURL)
			}
			respBody, statusCode, err = doAttempt(provider, retryClient)
		}
	}
	if err != nil {
		if statusCode >= 400 && statusCode <= 599 {
			if len(respBody) == 0 {
				respBody = []byte(err.Error())
			}
			return &providerForwardResponse{StatusCode: statusCode, Body: respBody}, nil
		}
		return nil, fmt.Errorf("forward to %s: %w", provider.ID, err)
	}
	return &providerForwardResponse{
		StatusCode: statusCode,
		Body:       respBody,
	}, nil
}

func extractTokenUsage(respBody []byte) (inputTokens, outputTokens int64) {
	stat := corelib.ParseLLMResponseUsage(respBody)
	return stat.InputTokens, stat.OutputTokens
}

func proxyResponseUsageWithFallback(reqBody map[string]any, respBody []byte) (inputTokens, outputTokens int64, patchedBody []byte) {
	patchedBody = respBody
	var payload map[string]any
	if err := json.Unmarshal(respBody, &payload); err == nil {
		if usage, _ := payload["usage"].(map[string]any); usage != nil {
			inputTokens, outputTokens, inputObserved, outputObserved := extractTokenUsageFromMapWithPresence(usage)
			// An upstream's explicit zero is a measured fact, not an absent
			// field. Never replace it with a local estimate.
			if inputObserved && outputObserved {
				return inputTokens, outputTokens, patchedBody
			}
			estimatedInput, estimatedOutput := estimateProxyTokenUsage(reqBody, respBody)
			if !inputObserved {
				inputTokens = estimatedInput
			}
			if !outputObserved {
				outputTokens = estimatedOutput
			}
			return inputTokens, outputTokens, completeProxyResponseUsage(respBody, inputTokens, outputTokens)
		}
	}

	estimatedInput, estimatedOutput := estimateProxyTokenUsage(reqBody, respBody)
	if estimatedInput > 0 || estimatedOutput > 0 {
		patchedBody = ensureProxyResponseUsage(respBody, estimatedInput, estimatedOutput)
	}
	return estimatedInput, estimatedOutput, patchedBody
}

func proxyResponseUsageWithCacheFallback(reqBody map[string]any, respBody []byte) (inputTokens, outputTokens, cachedInputTokens, cacheWriteTokens int64, cacheReadObserved, cacheWriteObserved bool, patchedBody []byte) {
	patchedBody = respBody
	var payload map[string]any
	if json.Unmarshal(respBody, &payload) == nil {
		if usage, _ := payload["usage"].(map[string]any); usage != nil {
			fields := corelib.ParseLLMUsageFields(usage)
			inputTokens, outputTokens = fields.Input, fields.Output
			cachedInputTokens, cacheWriteTokens = fields.Cached, fields.Written
			cacheReadObserved, cacheWriteObserved = fields.CachedObserved, fields.WrittenObserved
			if fields.InputObserved && fields.OutputObserved {
				return
			}
			estimatedInput, estimatedOutput := estimateProxyTokenUsage(reqBody, respBody)
			if !fields.InputObserved {
				inputTokens = estimatedInput
			}
			if !fields.OutputObserved {
				outputTokens = estimatedOutput
			}
			patchedBody = completeProxyResponseUsage(respBody, inputTokens, outputTokens)
			return
		}
	}
	inputTokens, outputTokens, patchedBody = proxyResponseUsageWithFallback(reqBody, respBody)
	return
}

func proxyCacheUsageSourceObserved(cachedPresent, writtenPresent bool, cached, written int64) string {
	if cachedPresent || writtenPresent || cached > 0 || written > 0 {
		return "provider_reported"
	}
	return "unavailable"
}

func proxyPricingSource(snapshot *llmpool.TokenPricingSnapshot) string {
	if snapshot == nil {
		return ""
	}
	return strings.TrimSpace(snapshot.PricingSource)
}

func proxyCacheUsageAnomaly(input, cached, written int64) string {
	if cached > input || written > input-cached {
		return "cache_tokens_exceed_input"
	}
	return ""
}

func estimateProxyTokenUsage(reqBody map[string]any, respBody []byte) (inputTokens, outputTokens int64) {
	if reqBody != nil {
		for _, key := range []string{"messages", "input", "instructions", "tools", "tool_choice", "response_format"} {
			if value, ok := reqBody[key]; ok {
				inputTokens += estimateProxyRequestTokens(key, value)
			}
		}
	}
	outputTokens = estimateProxyResponseTokens(respBody)
	return inputTokens, outputTokens
}

func estimateProxyRequestTokens(key string, v any) int64 {
	switch key {
	case "tools", "tool_choice", "response_format":
		return estimateProxyJSONTokens(v)
	default:
		return estimateProxyAnyTokens(v)
	}
}

func estimateProxyAnyTokens(v any) int64 {
	if text := strings.TrimSpace(flattenProxyText(v)); text != "" {
		return int64(corelib.EstimateTextTokens(text))
	}
	return estimateProxyJSONTokens(v)
}

func estimateProxyJSONTokens(v any) int64 {
	data, err := json.Marshal(v)
	if err != nil {
		return 0
	}
	return int64(corelib.EstimateTextTokens(string(data)))
}

func estimateProxyResponseTokens(respBody []byte) int64 {
	var payload map[string]any
	if err := json.Unmarshal(respBody, &payload); err != nil {
		return int64(corelib.EstimateTextTokens(string(respBody)))
	}
	var text strings.Builder
	appendPart := func(part string) {
		part = strings.TrimSpace(part)
		if part == "" {
			return
		}
		text.WriteString(part)
		text.WriteByte('\n')
	}
	if choices, ok := payload["choices"].([]any); ok {
		for _, item := range choices {
			choice, _ := item.(map[string]any)
			message, _ := choice["message"].(map[string]any)
			appendPart(flattenProxyText(message["content"]))
			appendPart(flattenProxyText(message["tool_calls"]))
			appendPart(flattenProxyText(message["function_call"]))
			appendPart(flattenProxyText(choice["text"]))
		}
	}
	appendPart(flattenProxyText(payload["output"]))
	if text.Len() == 0 {
		if data, err := json.Marshal(payload); err == nil {
			return int64(corelib.EstimateTextTokens(string(data)))
		}
	}
	return int64(corelib.EstimateTextTokens(text.String()))
}

func flattenProxyText(v any) string {
	switch val := v.(type) {
	case nil:
		return ""
	case string:
		return val
	case []any:
		parts := make([]string, 0, len(val))
		for _, item := range val {
			parts = append(parts, flattenProxyText(item))
		}
		return strings.Join(parts, " ")
	case map[string]any:
		parts := make([]string, 0, len(val))
		for _, key := range []string{"text", "content", "input", "output", "input_text", "output_text", "arguments", "name", "description", "function", "parameters", "schema"} {
			parts = append(parts, flattenProxyText(val[key]))
		}
		return strings.Join(parts, " ")
	default:
		return ""
	}
}

func completeProxyResponseUsage(respBody []byte, inputTokens, outputTokens int64) []byte {
	var payload map[string]any
	if err := json.Unmarshal(respBody, &payload); err != nil {
		return respBody
	}
	usage, _ := payload["usage"].(map[string]any)
	if usage == nil {
		return ensureProxyResponseUsage(respBody, inputTokens, outputTokens)
	}
	fields := corelib.ParseLLMUsageFields(usage)
	if !fields.InputObserved {
		usage["prompt_tokens"] = inputTokens
	}
	if !fields.OutputObserved {
		usage["completion_tokens"] = outputTokens
	}
	if !fields.TotalObserved {
		usage["total_tokens"] = inputTokens + outputTokens
	}
	usage["estimated"] = true
	data, err := json.Marshal(payload)
	if err != nil {
		return respBody
	}
	return data
}

func ensureProxyResponseUsage(respBody []byte, inputTokens, outputTokens int64) []byte {
	var payload map[string]any
	if err := json.Unmarshal(respBody, &payload); err != nil {
		return respBody
	}
	if usage, ok := payload["usage"].(map[string]any); ok {
		fields := corelib.ParseLLMUsageFields(usage)
		if fields.InputObserved && fields.OutputObserved {
			return respBody
		}
	}
	payload["usage"] = map[string]any{
		"prompt_tokens":     inputTokens,
		"completion_tokens": outputTokens,
		"total_tokens":      inputTokens + outputTokens,
		"estimated":         true,
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return respBody
	}
	return data
}

func stripProxyResponseUsage(respBody []byte) []byte {
	var payload map[string]any
	if err := json.Unmarshal(respBody, &payload); err != nil {
		return respBody
	}
	if _, ok := payload["usage"]; !ok {
		return respBody
	}
	delete(payload, "usage")
	data, err := json.Marshal(payload)
	if err != nil {
		return respBody
	}
	return data
}

// extractTokenUsageFromMapWithPresence retains the distinction between an
// upstream's explicit zero and a missing directional value. Explicit zero is
// authoritative and must not be replaced by a local token estimate.
func extractTokenUsageFromMapWithPresence(usage map[string]any) (inputTokens, outputTokens int64, inputObserved, outputObserved bool) {
	fields := corelib.ParseLLMUsageFields(usage)
	return fields.Input, fields.Output, fields.InputObserved, fields.OutputObserved
}

func extractCacheTokenUsageWithPresence(usage map[string]any) (cached, written int64, cachedPresent, writtenPresent bool) {
	fields := corelib.ParseLLMUsageFields(usage)
	return fields.Cached, fields.Written, fields.CachedObserved, fields.WrittenObserved
}

func buildCacheKey(model string, body map[string]any) string {
	return buildServiceGroupCacheKey("", model, body)
}

// hubCenterPromptCacheTTL keeps in-memory entries from being served forever
// on a long-lived HubCenter. It follows the shared corelib default so desktop,
// Hub and HubCenter expire cached answers on the same schedule.
var hubCenterPromptCacheTTL = time.Duration(corelib.DefaultLLMPromptCacheConfig().TTLSeconds) * time.Second

func hubCenterPromptCacheOptions() corelib.LLMPromptCacheOptions {
	return corelib.LLMPromptCacheOptions{
		Enabled:                      true,
		NormalizeDeterministicParams: true,
		IgnoreModelField:             false,
		IgnoreUserField:              true,
		IgnoreMetadataField:          true,
	}
}

func buildServiceGroupCacheKey(serviceGroupID, model string, body map[string]any) string {
	key, _ := buildServiceGroupPromptCacheKey(serviceGroupID, model, body)
	return key
}

// buildServiceGroupPromptCacheKey returns the cache key plus the bypass reason
// when the request is not cacheable. The reason feeds the shared [llm_cache]
// status log so bypass causes can be counted without duplicating the rules.
func buildServiceGroupPromptCacheKey(serviceGroupID, model string, body map[string]any) (string, string) {
	if len(body) == 0 {
		return "", "empty_body"
	}
	opts := hubCenterPromptCacheOptions()
	// Use the same cacheability rules and body normalization as Hub and the
	// desktop cache so a request either side considers non-deterministic is
	// never served from a previous response here. An empty key means bypass.
	if decision := corelib.LLMPromptCacheable(body, opts); !decision.Cacheable {
		return "", decision.Reason
	}
	normalized := corelib.NormalizeLLMPromptCacheBody(body, opts)
	normalized["model"] = model
	if serviceGroupID != "" {
		normalized["service_group_id"] = serviceGroupID
	}
	data, err := json.Marshal(normalized)
	if err != nil {
		return "", "marshal_error"
	}
	h := fmt.Sprintf("%x", sha256Bytes(data))
	if serviceGroupID != "" {
		return "llm:" + serviceGroupID + ":" + model + ":" + h[:16], ""
	}
	return "llm:" + model + ":" + h[:16], ""
}

func proxyRequestStreaming(req *ProxyRequest) bool {
	if req == nil {
		return false
	}
	if req.requestedStream {
		return true
	}
	if req.Body != nil {
		streaming, _ := req.Body["stream"].(bool)
		return streaming
	}
	return false
}

func logHubCenterPromptCacheEvent(req *ProxyRequest, groupID, event string, hit bool, key, provider, model, reason string, size int) {
	if req == nil {
		return
	}
	streaming := proxyRequestStreaming(req)
	corelib.LogLLMPromptCacheEvent(corelib.LLMPromptCacheLogEvent{
		Component:      "hubcenter",
		Event:          event,
		Hit:            hit,
		Protocol:       "openai",
		Provider:       provider,
		Model:          model,
		RequestedModel: strings.TrimSpace(req.Model),
		Group:          groupID,
		Tenant:         req.TenantID,
		RequestID:      req.RequestID,
		Key:            key,
		Reason:         reason,
		Streaming:      streaming,
		Bytes:          size,
	})
}

func sha256Bytes(data []byte) [32]byte {
	return sha256.Sum256(data)
}

func proxyCreditMultiplier(model *llmpool.DispatchModel, providerID string) float64 {
	if model == nil {
		return 1
	}
	if model.ProviderCreditMultipliers != nil {
		if m, ok := model.ProviderCreditMultipliers[providerID]; ok && m > 0 {
			return m
		}
	}
	if model.CreditMultiplier > 0 {
		return model.CreditMultiplier
	}
	return 1
}

func proxyCreditMultiplierForRoute(model *llmpool.DispatchModel, route llmpool.DispatchProviderRoute) float64 {
	if route.CreditMultiplier > 0 {
		return route.CreditMultiplier
	}
	if model != nil && len(model.ProviderRoutes) > 0 {
		if model.CreditMultiplier > 0 {
			return model.CreditMultiplier
		}
		return 1
	}
	return proxyCreditMultiplier(model, route.ProviderID)
}

func proxyRequestStartedAt(req *ProxyRequest) time.Time {
	if req != nil && !req.StartedAt.IsZero() {
		return req.StartedAt
	}
	return time.Now()
}

func proxyEffectiveCreditMultiplier(provider *llmpool.ProviderConfig, model *llmpool.DispatchModel, route llmpool.DispatchProviderRoute, startedAt time.Time) float64 {
	vendor := 1.0
	if provider != nil {
		vendor = llmpool.ResolveCreditMultiplier(provider.BillingPolicy(), startedAt)
	}
	return llmpool.CombineCreditMultipliers(vendor, proxyCreditMultiplierForRoute(model, route))
}

// proxyDispatchCreditMultiplier returns the combined provider time-of-use and
// service-group route multiplier that applies to a completed dispatch. A
// quoted request must use the value frozen in its quote, rather than resolve a
// provider schedule again while producing the response trailer.
func proxyDispatchCreditMultiplier(req *ProxyRequest, dispatch *proxyDispatch, startedAt time.Time) float64 {
	if dispatch == nil {
		return 0
	}
	providerID := proxyDispatchLogicalID(dispatch)
	if dispatch.matchedGroup != nil && proxyRouteBillingMode(dispatch.matchedGroup, providerID, proxyUpstreamModelForRoute(dispatch.route, dispatch.provider, dispatch.model)) == llmpool.BillingModeFree {
		return 1
	}
	providerMultiplier := proxyProviderMultiplierForRequest(req, dispatch.provider, providerID, startedAt)
	return llmpool.CombineCreditMultipliers(providerMultiplier, proxyCreditMultiplierForRoute(dispatch.dispatchModel, dispatch.route))
}

func proxyCacheHitCreditMultiplier(reg *Registry, model *llmpool.DispatchModel, providerID string, startedAt time.Time) float64 {
	provider := findProvider(reg, providerID)
	if provider == nil {
		return 0
	}
	// The vendor rate stays on the member. Service-group routes name the
	// array, so the markup is read from that array id when the member has one.
	routeID := canonicalProviderArrayID(*provider)
	return proxyEffectiveCreditMultiplier(provider, model, proxyRouteForProvider(model, routeID), startedAt)
}

func proxyRouteForProvider(model *llmpool.DispatchModel, providerID string) llmpool.DispatchProviderRoute {
	providerID = strings.TrimSpace(providerID)
	if model != nil {
		for _, route := range model.ProviderRoutes {
			if strings.EqualFold(strings.TrimSpace(route.ProviderID), providerID) {
				return route
			}
		}
	}
	return llmpool.DispatchProviderRoute{ProviderID: providerID}
}

func proxySharedCreditMultiplier(req *ProxyRequest, dispatches []*proxyDispatch, startedAt time.Time) (float64, bool) {
	var shared float64
	found := false
	for _, dispatch := range dispatches {
		if dispatch == nil || dispatch.provider == nil {
			continue
		}
		multiplier := proxyDispatchCreditMultiplier(req, dispatch, startedAt)
		if !found {
			shared, found = multiplier, true
			continue
		}
		if multiplier != shared {
			return 0, false
		}
	}
	return shared, found
}

const (
	defaultProxyTokensPerCredit = 10000
	minimumProxyRequestCredits  = 0.1
)

func estimateProxyCreditsWithFloor(tokens int64, multiplier float64) float64 {
	credits := estimateProxyCredits(tokens, multiplier)
	if credits < minimumProxyRequestCredits {
		return minimumProxyRequestCredits
	}
	return credits
}

func estimateProxyCredits(tokens int64, multiplier float64) float64 {
	if tokens <= 0 {
		return 0
	}
	multiplier = llmpool.NormalizeCreditMultiplier(multiplier)
	return roundProxyCredits((float64(tokens) * multiplier) / defaultProxyTokensPerCredit)
}

func roundProxyCredits(v float64) float64 {
	return math.Round(v*1000) / 1000
}

func deductionAuthIDs(deductions []CreditDeduction) string {
	if len(deductions) == 0 {
		return ""
	}
	ids := make([]string, 0, len(deductions))
	for _, deduction := range deductions {
		id := strings.TrimSpace(deduction.AuthID)
		if id != "" {
			ids = append(ids, id)
		}
	}
	return strings.Join(ids, ",")
}

func totalDeductionCredits(deductions []CreditDeduction) float64 {
	total := 0.0
	for _, deduction := range deductions {
		if deduction.Credits > 0 {
			total += deduction.Credits
		}
	}
	return roundProxyCredits(total)
}
