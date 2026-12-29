package remote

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
	"os"
	goruntime "runtime"
	"strings"
	"time"
)

// EnrollTimeout is the maximum time allowed for a single enrollment HTTP request.
const EnrollTimeout = 25 * time.Second

// EnrollConfig holds all inputs for the enrollment flow.
type EnrollConfig struct {
	Email            string // required
	VerificationCode string // optional email OTP; switches to verified enrollment endpoint
	// SkipEmailVerification is allowed only for an invitation-code registration
	// after the Hub has advertised that its tenant disabled email verification.
	SkipEmailVerification bool
	InvitationCode        string   // optional, for invitation-only hubs
	Mobile                string   // optional
	ClientID              string   // existing client_id; empty → auto-generate
	HubURL                string   // known hub URL; empty → resolve via HubCenter
	HubCenterURL          string   // explicit HubCenter URL; empty → use defaults
	HubCenterURLs         []string // additional HubCenter URLs from config
	MachineName           string   // e.g. hostname
	Platform              string   // "windows", "mac", "linux"
	Hostname              string
	Arch                  string // e.g. "amd64", "arm64"
	AppVersion            string
	HeartbeatSec          int
	TenantID              string // resolved tenant for a direct verified enrollment
	HubID                 string // resolved hub metadata for a direct verified enrollment
	DirectHub             bool   // keep HubURL even when an invitation code is present
}

// EnrollResult holds the output of a successful enrollment.
type EnrollResult struct {
	Status              string `json:"status"`
	TenantID            string `json:"tenant_id,omitempty"`
	TenantName          string `json:"tenant_name,omitempty"`
	Message             string `json:"message,omitempty"`
	Code                string `json:"code,omitempty"`
	UserID              string `json:"user_id,omitempty"`
	Email               string `json:"email,omitempty"`
	PhoneNumber         string `json:"phone_number,omitempty"`
	SN                  string `json:"sn,omitempty"`
	MachineID           string `json:"machine_id,omitempty"`
	MachineToken        string `json:"machine_token,omitempty"`
	ViewerToken         string `json:"viewer_token,omitempty"`
	ExpiresAt           string `json:"expires_at,omitempty"`
	VIPFlag             bool   `json:"vip_flag,omitempty"`
	ReboundExistingUser bool   `json:"rebound_existing_user,omitempty"`
	VEQuota             int    `json:"ve_quota,omitempty"` // Digital employee quota approved by HubCenter (0-10000)

	// Resolved metadata — not from the enroll response, filled by the client.
	HubID          string            // the hub_id selected by HubCenter resolve, when known
	HubClusterID   string            // logical cluster_id when resolved hub is a multi-node cluster
	HubURL         string            // the hub URL actually used for enrollment
	HubEndpoints   []ClusterEndpoint // all cluster endpoints returned by HubCenter resolve
	HubCenterURL   string            // the hub center URL that resolved the hub
	DiscoveredURLs []string          // all discovered hub center URLs (for persistence)
	ClientID       string            // the client_id used (may be newly generated)
}

// HubCenterResolveResult mirrors the JSON returned by POST /api/entry/resolve.
// Exported so both GUI and TUI can use the same type for hub listing.
type HubCenterResolveResult struct {
	Email        string                `json:"email"`
	Mode         string                `json:"mode"`
	DefaultHubID string                `json:"default_hub_id,omitempty"`
	Hubs         []HubCenterResolveHub `json:"hubs,omitempty"`
	Message      string                `json:"message,omitempty"`
}

// HubCenterResolveHub describes a single hub returned by the resolve endpoint.
type HubCenterResolveHub struct {
	HubID          string            `json:"hub_id"`
	ClusterID      string            `json:"cluster_id,omitempty"`
	TenantID       string            `json:"tenant_id,omitempty"`
	Name           string            `json:"name"`
	BaseURL        string            `json:"base_url"`
	Endpoints      []ClusterEndpoint `json:"endpoints,omitempty"`
	Visibility     string            `json:"visibility"`
	EnrollmentMode string            `json:"enrollment_mode"`
	Status         string            `json:"status"`
}

// EnrollmentClient performs the full HubCenter discovery → Hub resolve → Enroll flow.
// Both GUI and TUI share this implementation.
type EnrollmentClient struct {
	HTTPClient    *http.Client  // if nil, a verified-TLS client is created
	EnrollTimeout time.Duration // if zero, EnrollTimeout is used
}

// NewEnrollmentClient creates an EnrollmentClient with verified TLS and
// connection pooling shared with the other Hub clients.
func NewEnrollmentClient() *EnrollmentClient {
	return &EnrollmentClient{
		HTTPClient: NewHubHTTPClient(),
	}
}

// ResolveHubs queries HubCenter for available hubs matching the given email.
// This is the resolve-only path used by ListRemoteHubs. Enroll() calls this internally.
func (c *EnrollmentClient) ResolveHubs(ctx context.Context, email string, invitationCode string, hubCenterURL string, hubCenterURLs []string) (*HubCenterResolveResult, string, []string, error) {
	httpClient := c.httpClient()
	email = strings.TrimSpace(email)
	if email == "" {
		return nil, "", nil, fmt.Errorf("email is required")
	}

	urls := BuildCenterURLList(hubCenterURL, hubCenterURLs)
	if len(urls) == 0 {
		return nil, "", nil, fmt.Errorf("no hub center URLs configured")
	}

	preferredCenter := strings.TrimSpace(hubCenterURL)
	ordered := DiscoverHubCenterURLs(ctx, httpClient, urls, preferredCenter)
	if len(ordered) == 0 {
		ordered = SelectBestCenter(ctx, httpClient, urls, preferredCenter)
	}
	if len(ordered) == 0 {
		ordered = urls
	}

	payload := map[string]string{"email": email}
	if phone := normalizeResolvePhoneNumber(email); phone != "" {
		payload["phone_number"] = phone
	}
	if code := strings.ToUpper(strings.TrimSpace(invitationCode)); code != "" {
		payload["invitation_code"] = code
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, "", nil, err
	}

	var lastErr error
	for _, u := range ordered {
		resolveURL := strings.TrimRight(u, "/") + "/api/entry/resolve"
		resp, err := httpClient.Post(resolveURL, "application/json", bytes.NewReader(data))
		if err != nil {
			lastErr = fmt.Errorf("resolve via %s: %w", u, err)
			continue
		}

		var result HubCenterResolveResult
		decodeErr := DecodeHTTPJSONResponse(resp, &result, "hub center resolve")
		resp.Body.Close()
		if decodeErr != nil {
			lastErr = fmt.Errorf("decode response from %s: %w", u, decodeErr)
			continue
		}
		if resp.StatusCode >= 300 {
			msg := result.Message
			if msg == "" {
				msg = resp.Status
			}
			lastErr = fmt.Errorf("hub center %s: %s", u, msg)
			continue
		}

		return &result, u, ordered, nil
	}

	if lastErr != nil {
		return nil, "", nil, fmt.Errorf("all hub centers failed: %w", lastErr)
	}
	return nil, "", nil, fmt.Errorf("no reachable hub center")
}

func normalizeResolvePhoneNumber(value string) string {
	value = strings.TrimSpace(value)
	if value == "" || strings.Contains(value, "@") || strings.HasPrefix(strings.ToLower(value), "phone:") {
		return ""
	}
	var b strings.Builder
	for _, r := range value {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '+' || r == '-' || r == '.' || r == '(' || r == ')' || r == ' ' || r == '\t':
			continue
		default:
			return ""
		}
	}
	if b.Len() < 6 {
		return ""
	}
	return b.String()
}

// Enroll performs the full registration flow:
//  1. Discovery: find the best reachable HubCenter node
//  2. Resolve: query HubCenter for the hub matching the user's email
//  3. Enroll: register the machine with the selected hub
//
// The caller is responsible for persisting the result to config.
func (c *EnrollmentClient) Enroll(ctx context.Context, cfg EnrollConfig) (*EnrollResult, error) {
	start := time.Now()
	httpClient := c.httpClient()

	email := strings.TrimSpace(cfg.Email)
	if email == "" {
		return nil, fmt.Errorf("email is required")
	}

	// --- Step 1+2: Resolve hub URL ---
	hubURL := strings.TrimRight(strings.TrimSpace(cfg.HubURL), "/")
	var discoveredURLs []string
	var usedCenterURL string
	var resolvedClusterID string
	var resolvedEndpoints []ClusterEndpoint
	resolvedHubID := strings.TrimSpace(cfg.HubID)
	resolvedTenantID := strings.TrimSpace(cfg.TenantID) // tenant_id from invitation code routing

	// When an invitation code is provided, always resolve via HubCenter even if
	// a cached HubURL exists. The invitation code may target a different Hub than
	// the one previously cached (e.g. user was deleted from old Hub and re-invited
	// to a new one). HubCenter's invitation code routing ensures the request
	// reaches the correct Hub that issued the code.
	hasInvitationCode := strings.TrimSpace(cfg.InvitationCode) != ""
	if hubURL == "" || (hasInvitationCode && !cfg.DirectHub) {
		if hasInvitationCode && hubURL != "" {
			log.Printf("[enrollment] invitation code provided — ignoring cached hub_url=%s, resolving via HubCenter", hubURL)
		}
		log.Printf("[enrollment] resolving hub for email=%s", email)
		resolved, err := c.resolveHubURL(ctx, httpClient, email, cfg)
		if err != nil {
			// Only fall back to cached HubURL on network-level failures (all
			// HubCenter nodes unreachable). If HubCenter was reachable but
			// explicitly rejected the routing (e.g. INVITATION_CODE_NOT_ROUTED,
			// email blocked), falling back would bypass that rejection.
			isNetworkFailure := hasInvitationCode && hubURL != "" && isResolveNetworkError(err)
			if isNetworkFailure {
				log.Printf("[enrollment] resolve failed (network: %v) — falling back to cached hub_url=%s", err, hubURL)
			} else {
				return nil, fmt.Errorf("hub resolution failed: %w", err)
			}
		} else {
			hubURL = resolved.hubURL
			resolvedHubID = resolved.hubID
			resolvedClusterID = resolved.clusterID
			resolvedEndpoints = resolved.endpoints
			resolvedTenantID = resolved.tenantID
			discoveredURLs = resolved.discoveredURLs
			usedCenterURL = resolved.usedCenterURL
			log.Printf("[enrollment] resolved hub=%s cluster=%s endpoints=%d tenant=%s center=%s duration=%s", hubURL, resolvedClusterID, len(resolvedEndpoints), resolvedTenantID, usedCenterURL, time.Since(start))
		}
	}

	// --- Step 3: Ensure client_id (stable device key) ---
	// Prefer config, then OS-level durable store so reinstall / wiped app data
	// still maps to the same Hub machine_id (hash of user_id + client_id).
	clientID := strings.TrimSpace(cfg.ClientID)
	if clientID == "" {
		clientID = LoadOrCreateDeviceKey()
		prefix := clientID
		if len(prefix) > 8 {
			prefix = prefix[:8]
		}
		log.Printf("[enrollment] using durable device key client_id=%s...", prefix)
	} else {
		clientID = EnsureDeviceKey(clientID)
	}

	// --- Step 4: Build enroll request ---
	body := map[string]any{
		"email":        email,
		"machine_name": cfg.MachineName,
		"platform":     cfg.Platform,
		"hostname":     cfg.Hostname,
		"arch":         cfg.Arch,
		"app_version":  cfg.AppVersion,
		"client_id":    clientID,
	}
	heartbeat := cfg.HeartbeatSec
	if heartbeat <= 0 {
		heartbeat = 30
	} else if heartbeat < 5 {
		heartbeat = 5
	}
	body["heartbeat_interval_sec"] = heartbeat
	if code := strings.ToUpper(strings.TrimSpace(cfg.InvitationCode)); code != "" {
		body["invitation_code"] = code
	}
	if cfg.Mobile != "" {
		body["mobile"] = strings.TrimSpace(cfg.Mobile)
	}
	if cfg.VerificationCode != "" {
		body["verify_code"] = strings.TrimSpace(cfg.VerificationCode)
	}
	// When the hub was resolved via invitation code routing, pass the target
	// tenant_id so Hub's enrollment handler places the user in the correct tenant.
	if resolvedTenantID != "" {
		body["tenant_id"] = resolvedTenantID
	}

	data, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("marshal enroll request: %w", err)
	}

	// --- Step 5: Send enroll request (with automatic failover across Hub cluster endpoints) ---
	enrollPath := "/api/enroll/start"
	if strings.TrimSpace(cfg.VerificationCode) != "" {
		enrollPath = "/api/enroll/email/verify-and-start"
	} else if cfg.SkipEmailVerification && strings.TrimSpace(cfg.InvitationCode) != "" {
		enrollPath = "/api/enroll/email/start-with-invitation"
	}

	candidateHubURLs := buildEnrollCandidateHubURLs(hubURL, resolvedEndpoints)
	enrollTimeout := c.enrollTimeout()
	var (
		resp        *http.Response
		respBody    []byte
		usedHubURL  = hubURL
		lastCallErr error
	)
	for idx, candHub := range candidateHubURLs {
		enrollURL := strings.TrimRight(candHub, "/") + enrollPath
		enrollCtx, cancel := context.WithTimeout(ctx, enrollTimeout)
		log.Printf("[enrollment] POST %s", enrollURL)
		req, reqErr := http.NewRequestWithContext(enrollCtx, http.MethodPost, enrollURL, bytes.NewReader(data))
		if reqErr != nil {
			cancel()
			return nil, reqErr
		}
		req.Header.Set("Content-Type", "application/json")

		r, doErr := httpClient.Do(req)
		if doErr != nil {
			cancel()
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if errors.Is(doErr, context.DeadlineExceeded) || isTimeoutError(doErr) {
				lastCallErr = fmt.Errorf("registration timed out after %s", enrollTimeout)
			} else {
				lastCallErr = fmt.Errorf("enroll request failed: %w", doErr)
			}
			if idx+1 < len(candidateHubURLs) {
				log.Printf("[enrollment] hub %s failed (%v); failing over to sibling endpoint", candHub, lastCallErr)
				continue
			}
			return nil, lastCallErr
		}
		bodyBytes, readErr := io.ReadAll(r.Body)
		r.Body.Close()
		cancel()
		if readErr != nil {
			lastCallErr = fmt.Errorf("read enroll response: %w", readErr)
			if idx+1 < len(candidateHubURLs) {
				continue
			}
			return nil, lastCallErr
		}
		// Retry sibling cluster endpoint on 502/503/504 gateway/draining errors.
		if (r.StatusCode == http.StatusBadGateway || r.StatusCode == http.StatusServiceUnavailable || r.StatusCode == http.StatusGatewayTimeout) && idx+1 < len(candidateHubURLs) {
			log.Printf("[enrollment] hub %s returned HTTP %d; failing over to sibling endpoint", candHub, r.StatusCode)
			resp = r
			respBody = bodyBytes
			continue
		}
		resp = r
		respBody = bodyBytes
		usedHubURL = candHub
		break
	}
	if resp == nil {
		if lastCallErr != nil {
			return nil, lastCallErr
		}
		return nil, fmt.Errorf("no reachable hub endpoint")
	}
	hubURL = usedHubURL

	// --- Step 6: Parse response ---
	// Handle non-2xx responses first. Hub/proxy may return HTML or plain text
	// error pages (e.g. Nginx 502 "The server is temporarily unavailable")
	// that cannot be JSON-decoded.
	if resp.StatusCode >= 300 {
		// Try JSON first for structured error messages from the Hub itself.
		var errResp EnrollResult
		if DecodeJSONResponseBody(respBody, &errResp) == nil {
			if errResp.Code != "" {
				msg := errResp.Code + ": " + errResp.Message
				if errResp.ExpiresAt != "" {
					msg += " expires_at:" + errResp.ExpiresAt
				}
				return nil, fmt.Errorf("%s", msg)
			}
			if errResp.Message != "" {
				return nil, fmt.Errorf("%s", errResp.Message)
			}
		}
		// Non-JSON error: return user-friendly message instead of raw parse error.
		log.Printf("[enrollment] enroll HTTP %d non-JSON response: %s", resp.StatusCode, responsePreview(respBody))
		return nil, fmt.Errorf("registration service is temporarily unavailable (HTTP %d); please retry later", resp.StatusCode)
	}

	var enrollResp EnrollResult
	if err := DecodeJSONResponseBody(respBody, &enrollResp); err != nil {
		log.Printf("[enrollment] enroll 2xx but non-JSON response: %s", responsePreview(respBody))
		return nil, fmt.Errorf("registration service returned an unexpected response format; please retry later")
	}
	// Enrollment policy outcomes such as pending approval and manual binding are
	// returned as HTTP 2xx by the Hub, but they are not successful machine
	// activations. Never let callers persist an incomplete credential set or mark
	// onboarding complete for those responses.
	if strings.TrimSpace(enrollResp.MachineID) == "" || strings.TrimSpace(enrollResp.MachineToken) == "" {
		status := strings.TrimSpace(enrollResp.Status)
		if status == "" {
			status = "incomplete_enrollment"
		}
		code := strings.ToUpper(strings.ReplaceAll(status, "-", "_"))
		message := strings.TrimSpace(enrollResp.Message)
		if message == "" {
			message = "machine enrollment is not complete"
		}
		return nil, fmt.Errorf("%s: %s", code, message)
	}

	// Fill resolved metadata.
	enrollResp.HubID = resolvedHubID
	enrollResp.HubClusterID = resolvedClusterID
	enrollResp.HubURL = hubURL
	enrollResp.HubEndpoints = resolvedEndpoints
	// Never report a loopback address as the HubCenterURL — it would be
	// persisted to config and displayed in the "About" panel. Promote the
	// first public URL from discovered list instead.
	if usedCenterURL != "" && IsLoopbackURL(usedCenterURL) {
		promoted := ""
		for _, u := range discoveredURLs {
			if !IsLoopbackURL(u) {
				promoted = u
				break
			}
		}
		if promoted != "" {
			enrollResp.HubCenterURL = promoted
		} else {
			enrollResp.HubCenterURL = usedCenterURL // all loopback — preserve as-is (edge case)
		}
	} else {
		enrollResp.HubCenterURL = usedCenterURL
	}
	enrollResp.DiscoveredURLs = discoveredURLs
	enrollResp.ClientID = clientID

	// Validate VEQuota range — invalid/missing defaults to 0.
	if enrollResp.VEQuota < 0 || enrollResp.VEQuota > 10000 {
		log.Printf("[enrollment] ve_quota %d out of valid range [0,10000], defaulting to 0", enrollResp.VEQuota)
		enrollResp.VEQuota = 0
	}

	log.Printf("[enrollment] success machine_id=%s email=%s ve_quota=%d duration=%s", enrollResp.MachineID, enrollResp.Email, enrollResp.VEQuota, time.Since(start))
	return &enrollResp, nil
}

func buildEnrollCandidateHubURLs(primary string, endpoints []ClusterEndpoint) []string {
	seen := make(map[string]bool)
	var out []string
	add := func(u string) {
		u = strings.TrimRight(strings.TrimSpace(u), "/")
		if u != "" && !seen[u] {
			seen[u] = true
			out = append(out, u)
		}
	}
	add(primary)
	for _, ep := range endpoints {
		if ep.Routable {
			add(ep.BaseURL)
		}
	}
	return out
}

// resolveResult holds the output of hub center discovery + resolve.
type resolveResult struct {
	hubURL         string
	hubID          string
	clusterID      string
	endpoints      []ClusterEndpoint
	tenantID       string // tenant_id from invitation code routing (empty if not code-routed)
	usedCenterURL  string
	discoveredURLs []string
}

// resolveHubURL discovers the best HubCenter, then resolves the hub for the given email.
func (c *EnrollmentClient) resolveHubURL(ctx context.Context, httpClient *http.Client, email string, cfg EnrollConfig) (*resolveResult, error) {
	result, usedCenter, ordered, err := c.ResolveHubs(ctx, email, cfg.InvitationCode, cfg.HubCenterURL, cfg.HubCenterURLs)
	if err != nil {
		return nil, err
	}

	// Public registration must preserve HubCenter's generic default route.
	// A tenant-scoped entry may be present in the same response for an
	// invitation-only tenant, whose domain and mail policies must not leak into
	// registrations that supplied no invitation code. Invitation requests keep
	// their tenant-scoped routing.
	var hubURL, hubID, tenantID string
	if strings.TrimSpace(cfg.InvitationCode) == "" {
		hubURL, hubID, tenantID, err = PickDefaultRegistrationHubWithTenantAndID(*result)
	} else {
		hubURL, hubID, tenantID, err = PickRegistrationHubWithTenantAndID(*result)
	}
	if err != nil {
		return nil, err
	}

	var clusterID string
	var endpoints []ClusterEndpoint
	normHubURL := strings.TrimRight(strings.TrimSpace(hubURL), "/")
	for _, h := range result.Hubs {
		if (hubID != "" && h.HubID == hubID) || strings.TrimRight(strings.TrimSpace(h.BaseURL), "/") == normHubURL {
			clusterID = h.ClusterID
			if len(h.Endpoints) > 0 {
				endpoints = append([]ClusterEndpoint(nil), h.Endpoints...)
			}
			break
		}
	}

	return &resolveResult{
		hubURL:         hubURL,
		hubID:          hubID,
		clusterID:      clusterID,
		endpoints:      endpoints,
		tenantID:       tenantID,
		usedCenterURL:  usedCenter,
		discoveredURLs: ordered,
	}, nil
}

// PickBestHub selects the best hub URL from a resolve result.
// Priority: default_hub_id > first online hub > any hub (last resort).
// Hubs with non-online status are skipped as a defensive measure against
// stale snapshots on the HubCenter side.
func PickBestHub(result HubCenterResolveResult) (string, error) {
	url, _, err := PickBestHubWithTenant(result)
	return url, err
}

// PickBestHubWithTenant selects the best hub URL and its associated tenant_id.
// The tenant_id is non-empty when the hub was resolved via invitation code routing.
func PickBestHubWithTenant(result HubCenterResolveResult) (string, string, error) {
	url, _, tenantID, err := PickBestHubWithTenantAndID(result)
	return url, tenantID, err
}

// PickBestHubWithTenantAndID selects the best hub URL, hub_id, and tenant_id.
func PickBestHubWithTenantAndID(result HubCenterResolveResult) (string, string, string, error) {
	if len(result.Hubs) == 0 {
		msg := result.Message
		if msg == "" {
			msg = "no available hubs found"
		}
		return "", "", "", fmt.Errorf("%s", msg)
	}

	pick := func(hubs []HubCenterResolveHub, requireOnline bool, preferTenant bool) (string, string, string, bool) {
		for _, preferTenantID := range []bool{preferTenant, false} {
			for _, hub := range hubs {
				if strings.TrimSpace(hub.BaseURL) == "" {
					continue
				}
				if requireOnline && !isHubOnline(hub.Status) {
					continue
				}
				if preferTenantID && strings.TrimSpace(hub.TenantID) == "" {
					continue
				}
				return strings.TrimRight(hub.BaseURL, "/"), hub.HubID, hub.TenantID, true
			}
		}
		return "", "", "", false
	}
	// Prefer the default hub (if online).
	if result.DefaultHubID != "" {
		var defaultHubs []HubCenterResolveHub
		for _, hub := range result.Hubs {
			if hub.HubID == result.DefaultHubID {
				defaultHubs = append(defaultHubs, hub)
			}
		}
		if hubURL, hubID, tenantID, ok := pick(defaultHubs, true, true); ok {
			return hubURL, hubID, tenantID, nil
		}
	}

	// Fallback: first online hub with a non-empty BaseURL.
	if hubURL, hubID, tenantID, ok := pick(result.Hubs, true, true); ok {
		return hubURL, hubID, tenantID, nil
	}

	// Last resort: first hub with a non-empty BaseURL regardless of status.
	// This handles the case where HubCenter doesn't populate the Status field.
	if hubURL, hubID, tenantID, ok := pick(result.Hubs, false, true); ok {
		return hubURL, hubID, tenantID, nil
	}

	return "", "", "", fmt.Errorf("hub center did not return a usable hub url")
}

// PickRegistrationHubWithTenantAndID chooses the route used to create a new
// account when HubCenter has resolved an invitation code. A tenant-scoped
// route is more specific than HubCenter's generic default Hub, which is a
// fallback and can have different mail and signup settings. For registrations
// without an invitation code, use PickDefaultRegistrationHubWithTenantAndID.
func PickRegistrationHubWithTenantAndID(result HubCenterResolveResult) (string, string, string, error) {
	// HubCenter's default remains authoritative when it carries a concrete
	// tenant context (for example, after a user has explicitly selected one of
	// several tenant routes). Only a generic default is treated as a fallback
	// for onboarding.
	if defaultHubID := strings.TrimSpace(result.DefaultHubID); defaultHubID != "" {
		for _, hub := range result.Hubs {
			if strings.TrimSpace(hub.HubID) != defaultHubID || strings.TrimSpace(hub.BaseURL) == "" || strings.TrimSpace(hub.TenantID) == "" || !isHubOnline(hub.Status) {
				continue
			}
			return strings.TrimRight(hub.BaseURL, "/"), hub.HubID, hub.TenantID, nil
		}
	}

	for _, hub := range result.Hubs {
		if strings.TrimSpace(hub.BaseURL) == "" || strings.TrimSpace(hub.TenantID) == "" || !isHubOnline(hub.Status) {
			continue
		}
		return strings.TrimRight(hub.BaseURL, "/"), hub.HubID, hub.TenantID, nil
	}
	return PickBestHubWithTenantAndID(result)
}

// PickDefaultRegistrationHubWithTenantAndID chooses the HubCenter default
// route for a registration without an invitation code. The generic entry for
// default_hub_id deliberately carries an empty tenant_id: omitting tenant_id
// lets the Hub apply its configured default-tenant registration policy.
//
// Do not replace this with PickRegistrationHubWithTenantAndID. That selector
// is intentionally invitation-oriented and may choose a tenant whose domain
// restrictions do not apply to the Hub's public/default registration flow.
func PickDefaultRegistrationHubWithTenantAndID(result HubCenterResolveResult) (string, string, string, error) {
	if len(result.Hubs) == 0 {
		message := strings.TrimSpace(result.Message)
		if message == "" {
			message = "no available hubs found"
		}
		return "", "", "", fmt.Errorf("%s", message)
	}
	defaultHubID := strings.TrimSpace(result.DefaultHubID)
	if defaultHubID != "" {
		// Prefer the generic record, because it represents the Hub's default
		// tenant rather than an invitation-scoped tenant route.
		for _, hub := range result.Hubs {
			if strings.TrimSpace(hub.HubID) != defaultHubID || strings.TrimSpace(hub.BaseURL) == "" || strings.TrimSpace(hub.TenantID) != "" || !isHubOnline(hub.Status) {
				continue
			}
			return strings.TrimRight(hub.BaseURL, "/"), hub.HubID, "", nil
		}
		// Older HubCenters may return only one tenant-scoped record for their
		// default. It still identifies the Hub to contact, but it must never
		// select that tenant for an unauthenticated public registration.
		for _, hub := range result.Hubs {
			if strings.TrimSpace(hub.HubID) != defaultHubID || strings.TrimSpace(hub.BaseURL) == "" || !isHubOnline(hub.Status) {
				continue
			}
			return strings.TrimRight(hub.BaseURL, "/"), hub.HubID, "", nil
		}
	}
	// Some older HubCenters omit default_hub_id even though they still return a
	// public generic route alongside tenant-scoped routes. A public signup must
	// not select a restricted tenant merely because that entry appears first.
	for _, hub := range result.Hubs {
		if strings.TrimSpace(hub.BaseURL) == "" || strings.TrimSpace(hub.TenantID) != "" || !isHubOnline(hub.Status) {
			continue
		}
		return strings.TrimRight(hub.BaseURL, "/"), hub.HubID, "", nil
	}
	// If an older response has no generic route at all, retain the usable Hub
	// endpoint while deliberately omitting tenant_id. A tenant-scoped record is
	// routing metadata for invitations, not a public-signup tenant selection.
	for _, hub := range result.Hubs {
		if strings.TrimSpace(hub.BaseURL) == "" || !isHubOnline(hub.Status) {
			continue
		}
		return strings.TrimRight(hub.BaseURL, "/"), hub.HubID, "", nil
	}
	// Last-resort compatibility with stale HubCenter status snapshots.
	for _, hub := range result.Hubs {
		if strings.TrimSpace(hub.BaseURL) == "" {
			continue
		}
		return strings.TrimRight(hub.BaseURL, "/"), hub.HubID, "", nil
	}
	return "", "", "", fmt.Errorf("hub center did not return a usable hub url")
}

// isHubOnline returns true if the hub status indicates it's operational.
// Empty status is treated as online (backward compat with older HubCenter versions).
func isHubOnline(status string) bool {
	s := strings.ToLower(strings.TrimSpace(status))
	return s == "" || s == "online"
}

// BuildCenterURLList assembles a deduplicated list of HubCenter URLs to probe.
// Priority: explicit > saved list > built-in defaults.
func BuildCenterURLList(explicit string, saved []string) []string {
	seen := make(map[string]bool)
	var urls []string
	add := func(u string) {
		u = strings.TrimRight(strings.TrimSpace(u), "/")
		if u != "" && !seen[u] {
			seen[u] = true
			urls = append(urls, u)
		}
	}
	add(explicit)
	for _, u := range saved {
		add(u)
	}
	for _, u := range DefaultRemoteHubCenterURLs {
		add(u)
	}
	return urls
}

// BuildMachineProfile creates an EnrollConfig with machine-level defaults filled in.
// The caller should set Email, InvitationCode, and any config-derived fields
// (ClientID, HubURL, HubCenterURL, HubCenterURLs) after calling this.
func BuildMachineProfile(appVersion string) EnrollConfig {
	hostname, _ := os.Hostname()
	name := hostname
	if name == "" {
		name = "MaClaw"
	}
	return EnrollConfig{
		MachineName:  name,
		Platform:     NormalizedPlatform(),
		Hostname:     hostname,
		Arch:         goruntime.GOARCH,
		AppVersion:   appVersion,
		HeartbeatSec: 10,
	}
}

// NormalizedPlatform returns the platform string used in enrollment requests.
func NormalizedPlatform() string {
	switch goruntime.GOOS {
	case "windows":
		return "windows"
	case "darwin":
		return "mac"
	default:
		return "linux"
	}
}

func (c *EnrollmentClient) httpClient() *http.Client {
	if c != nil && c.HTTPClient != nil {
		return c.HTTPClient
	}
	return NewHubHTTPClient()
}

func (c *EnrollmentClient) enrollTimeout() time.Duration {
	if c != nil && c.EnrollTimeout > 0 {
		return c.EnrollTimeout
	}
	return EnrollTimeout
}

func isTimeoutError(err error) bool {
	if err == nil {
		return false
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	return false
}

// isResolveNetworkError returns true when the resolve failure is caused by
// network-level issues (all HubCenter nodes unreachable, DNS failure, timeout).
// Returns false when HubCenter was reachable but explicitly rejected the routing
// (invitation code not found, email blocked, no available hubs, etc.).
//
// Heuristic: ResolveHubs returns errors wrapping network failures with "resolve via"
// prefix or "all hub centers failed" / "no reachable hub center" messages.
// PickBestHubWithTenantAndID returns errors from HubCenter's response message
// (e.g. "INVITATION_CODE_NOT_ROUTED", "No available hubs found").
func isResolveNetworkError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	// Network-level failures from ResolveHubs retry loop.
	if strings.Contains(msg, "all hub centers failed") ||
		strings.Contains(msg, "no reachable hub center") ||
		strings.Contains(msg, "no hub center URLs configured") {
		return true
	}
	// Timeout / connection refused from underlying HTTP calls.
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	if isTimeoutError(err) {
		return true
	}
	return false
}
