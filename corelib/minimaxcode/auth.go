// Package minimaxcode implements MiniMax Code's public device-code login.
// The flow is the RFC 8628 grant published for the mcode client
// (client_id mcode-public): PKCE, a browser approval, then a poll.
// Access tokens last about an hour. The refresh token rotates and is
// single-use; a second spend is invalid_grant and signs the account out.
package minimaxcode

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/oauth"
)

const (
	// NameCN is the mainland provider label shown in 服务商管理.
	NameCN = "MiniMax Code"
	// NameGlobal is the international provider label.
	NameGlobal = "MiniMax Code 国际版"
	// StoreIDCN is the credential-store key for the mainland login.
	StoreIDCN = "minimax-code"
	// StoreIDGlobal is the credential-store key for the international login.
	StoreIDGlobal = "minimax-code-global"
	// APIBaseCN is the mainland Anthropic Messages root. The SDK appends
	// /v1/messages, which lands on .../llm/v1/messages.
	APIBaseCN = "https://agent.minimax.cn/mavis/api/v1/llm"
	// APIBaseGlobal is the international Anthropic Messages root.
	APIBaseGlobal = "https://agent.minimax.io/mavis/api/v1/llm"
	// AccountCN is the mainland device-authorization host.
	AccountCN = "https://account.minimax.cn"
	// AccountGlobal is the international device-authorization host.
	AccountGlobal = "https://account.minimax.io"

	// ClientID is MiniMax Code's public device-flow client. It has no secret.
	ClientID = "mcode-public"
	// Scope is the agent scope the device grant requests.
	Scope = "agent.default"
	// Audience is the agent backend the token is issued for.
	Audience = "agent-backend"

	// DefaultModel is the managed coding model used before a catalog fetch.
	// It is the head of the delivered catalog order, so a row that never
	// fetched still starts on a model the service currently offers.
	DefaultModel = "MiniMax-M4"
	// ContextLength is the window of DefaultModel. The other catalog models
	// are larger; the combobox does not change the provider window per model,
	// so the preset stays at the smaller safe value.
	ContextLength = 400000

	deviceGrant          = "urn:ietf:params:oauth:grant-type:device_code"
	defaultPollInterval  = 5
	defaultLoginLifetime = 10 * time.Minute
	maxLoginLifetime     = 15 * time.Minute
	defaultTokenTTL      = 3600
	refreshAttempts      = 3
)

// minPollInterval and maxPollInterval bound a device-code poll. The server
// reports seconds or milliseconds; a mistaken unit must not sleep for an hour.
// Tests shrink the floor.
var (
	minPollInterval   = time.Second
	maxPollInterval   = 15 * time.Second
	refreshRetryDelay = time.Second
)

// ErrExpired means the device code timed out before the user approved it.
var ErrExpired = errors.New("授权已过期，请重新登录")

// ErrDenied means the user rejected the device authorization.
var ErrDenied = errors.New("授权被拒绝")

// Profile is one MiniMax Code site. CN and Global tokens are not interchangeable.
type Profile struct {
	Name     string
	StoreID  string
	Account  string
	APIBase  string
	RegionCN bool
}

// CN is the mainland MiniMax Code site.
func CN() Profile {
	return Profile{Name: NameCN, StoreID: StoreIDCN, Account: AccountCN, APIBase: APIBaseCN, RegionCN: true}
}

// Global is the international MiniMax Code site.
func Global() Profile {
	return Profile{Name: NameGlobal, StoreID: StoreIDGlobal, Account: AccountGlobal, APIBase: APIBaseGlobal}
}

// Models is the preset catalog. GET {messages-base}/v1/models is not routed
// (503 direct_route_not_configured). ModelsEndpoint is the catalog beside
// /llm; callers keep this list when that route does not answer.
//
// The list mirrors the delivered catalog and its order, so a route that is
// down still offers the models the service currently lists instead of a
// roster that has already been retired.
func Models() []string {
	return []string{"MiniMax-M4", "MiniMax-M3.1-Flash", "MiniMax-M3"}
}

// ProfileByName returns the built-in site for a provider label.
func ProfileByName(name string) (Profile, bool) {
	switch strings.TrimSpace(name) {
	case NameCN:
		return CN(), true
	case NameGlobal:
		return Global(), true
	default:
		return Profile{}, false
	}
}

// ProfileByStoreID returns the site for a credential-store key.
func ProfileByStoreID(id string) (Profile, bool) {
	switch strings.TrimSpace(id) {
	case StoreIDCN:
		return CN(), true
	case StoreIDGlobal:
		return Global(), true
	default:
		return Profile{}, false
	}
}

// IsStoreID reports whether id is a MiniMax Code credential-store key.
func IsStoreID(id string) bool {
	_, ok := ProfileByStoreID(id)
	return ok
}

// ProfileFor picks the site from the provider label, then from a saved API URL.
func ProfileFor(name, rawURL string) (Profile, bool) {
	if profile, ok := ProfileByName(name); ok {
		return profile, true
	}
	switch endpointHost(rawURL) {
	case "agent.minimax.cn", "account.minimax.cn":
		return CN(), true
	case "agent.minimax.io", "account.minimax.io":
		return Global(), true
	default:
		return Profile{}, false
	}
}

// IsProviderName reports whether name is a built-in MiniMax Code provider.
func IsProviderName(name string) bool {
	_, ok := ProfileByName(name)
	return ok
}

// IsCodingEndpoint reports whether rawURL is a MiniMax Code agent API.
// The API-key MiniMax host (api.minimaxi.com) is not this product.
func IsCodingEndpoint(rawURL string) bool {
	switch endpointHost(rawURL) {
	case "agent.minimax.cn", "agent.minimax.io":
	default:
		return false
	}
	return strings.Contains(strings.ToLower(rawURL), "/mavis/api/v1/llm")
}

// Matches reports whether cfg is a MiniMax Code OAuth session.
func Matches(cfg corelib.MaclawLLMConfig) bool {
	if !strings.EqualFold(strings.TrimSpace(cfg.AuthType), "oauth") {
		return false
	}
	if IsProviderName(cfg.ProviderName) {
		return true
	}
	return IsCodingEndpoint(cfg.URL)
}

// DeviceAuthorization is one pending browser login.
type DeviceAuthorization struct {
	UserCode                string
	DeviceCode              string
	PollByUserCode          bool
	Verifier                string
	VerificationURI         string
	VerificationURIComplete string
	ExpiresIn               int
	Interval                int
}

// Token is a MiniMax Code access credential. RefreshToken rotates on refresh.
// An empty RefreshToken means the server reused the caller's token.
type Token struct {
	AccessToken  string
	RefreshToken string
	ExpiresIn    int
}

// MaxLoginLifetime is the backstop for a device login whose server window is
// not known yet, including the initial device-code request.
func MaxLoginLifetime() time.Duration {
	return maxLoginLifetime
}

// LoginLifetime is how long a device approval may stay pending.
// The server-reported window is kept, bounded to a minute through 15 minutes.
func LoginLifetime(expiresIn int) time.Duration {
	if expiresIn <= 0 {
		return defaultLoginLifetime
	}
	lifetime := time.Duration(expiresIn) * time.Second
	if lifetime > maxLoginLifetime {
		return maxLoginLifetime
	}
	if lifetime < time.Minute {
		return time.Minute
	}
	return lifetime
}

// RequestDeviceAuthorization starts a browser login against profile.
func RequestDeviceAuthorization(ctx context.Context, profile Profile) (DeviceAuthorization, error) {
	verifier, challenge, err := newPKCE()
	if err != nil {
		return DeviceAuthorization{}, err
	}
	status, payload, err := postForm(ctx, accountOrigin(profile)+"/oauth2/device/code", url.Values{
		"client_id":             {ClientID},
		"scope":                 {Scope},
		"audience":              {Audience},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
	})
	if err != nil {
		return DeviceAuthorization{}, err
	}
	if status >= 300 && status < 400 {
		return DeviceAuthorization{}, errors.New("授权服务把请求转到了其它站点")
	}
	if status != http.StatusOK || stringField(payload, "error") != "" {
		return DeviceAuthorization{}, fmt.Errorf("申请设备码失败 (HTTP %d)", status)
	}
	auth, err := deviceFromPayload(payload, verifier, time.Now())
	if err != nil {
		return DeviceAuthorization{}, err
	}
	return auth, nil
}

// PollUntilAuthorized polls until the browser approval finishes, the code
// expires, or ctx is cancelled. The first poll waits one interval, matching
// the server's requested spacing. Transport and 5xx failures retry a few
// times; invalid_grant does not.
func PollUntilAuthorized(ctx context.Context, profile Profile, auth DeviceAuthorization) (Token, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	interval := time.Duration(auth.Interval) * time.Second
	if interval < minPollInterval {
		interval = minPollInterval
	}
	if interval > maxPollInterval {
		interval = maxPollInterval
	}
	deadline := time.Now().Add(time.Duration(auth.ExpiresIn) * time.Second)
	if auth.ExpiresIn <= 0 {
		deadline = time.Now().Add(defaultLoginLifetime)
	}
	failures := 0
	for {
		if err := ctx.Err(); err != nil {
			return Token{}, err
		}
		if !time.Now().Before(deadline) {
			return Token{}, ErrExpired
		}
		if err := waitDuration(ctx, interval); err != nil {
			return Token{}, err
		}
		if !time.Now().Before(deadline) {
			return Token{}, ErrExpired
		}
		token, kind, err := pollOnce(ctx, profile, auth)
		if err != nil {
			var terminal terminalError
			if errors.As(err, &terminal) {
				return Token{}, err
			}
			failures++
			if failures > 3 {
				return Token{}, err
			}
			continue
		}
		failures = 0
		switch kind {
		case pollSuccess:
			return token, nil
		case pollExpired:
			return Token{}, ErrExpired
		case pollDenied:
			return Token{}, ErrDenied
		case pollSlowDown:
			interval += 5 * time.Second
			if interval > maxPollInterval {
				interval = maxPollInterval
			}
		}
	}
}

// Refresh exchanges a refresh token for a new access token. MiniMax Code
// rotates the refresh token. Callers must persist RefreshToken when it is
// non-empty, and must not spend the previous token again. A 2xx that is not
// a usable token, invalid_grant, and every other 4xx stop immediately.
// Transport errors and 5xx retry at most twice; a lost 5xx body can still
// invalidate the login.
func Refresh(ctx context.Context, profile Profile, refreshToken string) (Token, error) {
	refreshToken = strings.TrimSpace(refreshToken)
	if refreshToken == "" {
		return Token{}, errors.New("refresh_token 为空，请重新登录")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var lastErr error
	for attempt := 0; attempt < refreshAttempts; attempt++ {
		if attempt > 0 {
			if err := waitDuration(ctx, refreshRetryDelay); err != nil {
				return Token{}, err
			}
		}
		status, payload, err := postForm(ctx, accountOrigin(profile)+"/oauth2/token", url.Values{
			"grant_type":    {"refresh_token"},
			"refresh_token": {refreshToken},
			"client_id":     {ClientID},
			"scope":         {Scope},
			"audience":      {Audience},
		})
		if err != nil {
			// A response already came back. Retrying would spend the same
			// single-use refresh token again: 4xx is a rejection, 3xx may
			// have been accepted on the other host, and a 2xx we could not
			// read may already have rotated the grant.
			if status >= 200 && status < 500 {
				return Token{}, refreshResponseError(status, err)
			}
			lastErr = err
			continue
		}
		if status >= 300 && status < 400 {
			return Token{}, errors.New("授权服务把请求转到了其它站点")
		}
		code := stringField(payload, "error")
		// Any 2xx that is not a usable token stops here. The grant may
		// already have rotated; a second post of the same refresh token is
		// what signs the account out.
		if status >= 200 && status < 300 {
			if code == "" && stringField(payload, "access_token") != "" && !baseRespFailed(payload) {
				return tokenFromPayload(payload, refreshToken, time.Now())
			}
			return Token{}, errors.New("刷新登录已失效，请重新登录")
		}
		// invalid_grant means this refresh token was already spent. Retrying
		// it cannot mint a new one, and a second spend is what signs the
		// account out when the first response was lost.
		if code == "invalid_grant" || status == http.StatusBadRequest || status == http.StatusUnauthorized || status == http.StatusForbidden {
			return Token{}, errors.New("刷新登录已失效，请重新登录")
		}
		if status >= 400 && status < 500 {
			return Token{}, fmt.Errorf("刷新登录失败 (HTTP %d)", status)
		}
		lastErr = fmt.Errorf("刷新登录失败 (HTTP %d)", status)
	}
	if lastErr == nil {
		lastErr = errors.New("刷新登录失败")
	}
	return Token{}, lastErr
}

// refreshResponseError classifies a refresh response that must not be retried.
func refreshResponseError(status int, err error) error {
	if status >= 300 && status < 400 {
		return errors.New("授权服务把请求转到了其它站点")
	}
	if status >= 400 && status < 500 {
		return errors.New("刷新登录已失效，请重新登录")
	}
	return err
}

// IsApprovalURL reports whether raw is a browser URL we can open for approval.
// Public pages must be HTTPS on a MiniMax host. Plain HTTP is only accepted on loopback.
func IsApprovalURL(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Host == "" || parsed.User != nil {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	switch strings.ToLower(parsed.Scheme) {
	case "https":
		return approvalHost(host)
	case "http":
		switch host {
		case "localhost", "127.0.0.1", "::1":
			return true
		default:
			return false
		}
	default:
		return false
	}
}

func approvalHost(host string) bool {
	switch host {
	case "account.minimax.cn", "account.minimax.io", "account.minimaxi.com",
		"www.minimax.cn", "www.minimaxi.com",
		"platform.minimax.io", "platform.minimaxi.com",
		"minimax.cn", "minimax.io", "minimaxi.com":
		return true
	}
	return strings.HasSuffix(host, ".minimax.cn") ||
		strings.HasSuffix(host, ".minimax.io") ||
		strings.HasSuffix(host, ".minimaxi.com")
}

type pollKind int

const (
	pollPending pollKind = iota
	pollSuccess
	pollSlowDown
	pollExpired
	pollDenied
)

type terminalError struct {
	error
}

func (e terminalError) Unwrap() error { return e.error }

func deviceFromPayload(payload map[string]any, verifier string, now time.Time) (DeviceAuthorization, error) {
	userCode := stringField(payload, "user_code")
	deviceCode := stringField(payload, "device_code")
	uri := stringField(payload, "verification_uri")
	if uri == "" {
		uri = stringField(payload, "verification_url")
	}
	complete := stringField(payload, "verification_uri_complete")
	expiredIn, hasExpired := positiveNumber(payload, "expired_in")
	byUser := deviceCode == "" && userCode != "" && hasExpired
	if userCode == "" || uri == "" && complete == "" || (deviceCode == "" && !byUser) {
		return DeviceAuthorization{}, errors.New("设备码响应缺少 user_code 或验证地址")
	}
	expires := 0
	if n, ok := positiveNumber(payload, "expires_in"); ok {
		expires = remainingSeconds(n, now)
	} else if hasExpired {
		expires = remainingSeconds(expiredIn, now)
	}
	if expires <= 0 {
		expires = int(defaultLoginLifetime / time.Second)
	}
	intervalRaw, hasInterval := positiveNumber(payload, "interval")
	interval := defaultPollInterval
	if hasInterval {
		interval = pollIntervalSeconds(intervalRaw, byUser)
	}
	if complete == "" {
		complete = uri
	}
	return DeviceAuthorization{
		UserCode:                userCode,
		DeviceCode:              deviceCode,
		PollByUserCode:          byUser,
		Verifier:                verifier,
		VerificationURI:         uri,
		VerificationURIComplete: complete,
		ExpiresIn:               expires,
		Interval:                interval,
	}, nil
}

func pollOnce(ctx context.Context, profile Profile, auth DeviceAuthorization) (Token, pollKind, error) {
	form := url.Values{
		"grant_type":    {deviceGrant},
		"client_id":     {ClientID},
		"code_verifier": {auth.Verifier},
	}
	if auth.PollByUserCode {
		form.Set("user_code", auth.UserCode)
	} else {
		form.Set("device_code", auth.DeviceCode)
	}
	status, payload, err := postForm(ctx, accountOrigin(profile)+"/oauth2/token", form)
	if err != nil {
		return Token{}, pollPending, err
	}
	if status >= 300 && status < 400 {
		return Token{}, pollPending, terminalError{errors.New("授权服务把请求转到了其它站点")}
	}
	if status == http.StatusTooManyRequests || status >= 500 || status == http.StatusRequestTimeout {
		return Token{}, pollPending, fmt.Errorf("轮询授权失败 (HTTP %d)", status)
	}
	code := stringField(payload, "error")
	state := stringField(payload, "status")
	switch {
	case code == "authorization_pending" || state == "pending":
		return Token{}, pollPending, nil
	case code == "slow_down" || state == "slow_down":
		return Token{}, pollSlowDown, nil
	case code == "access_denied" || state == "denied" || state == "access_denied":
		return Token{}, pollDenied, nil
	case code == "expired_token" || state == "expired" || state == "expired_token":
		return Token{}, pollExpired, nil
	}
	if code == "invalid_grant" || code == "invalid_client" || code == "unauthorized_client" {
		return Token{}, pollPending, terminalError{errors.New("授权已失效，请重新登录")}
	}
	if status == http.StatusOK && code == "" && stringField(payload, "access_token") != "" && !baseRespFailed(payload) {
		token, err := tokenFromPayload(payload, "", time.Now())
		if err != nil {
			return Token{}, pollPending, terminalError{err}
		}
		return token, pollSuccess, nil
	}
	if baseRespFailed(payload) {
		return Token{}, pollPending, terminalError{fmt.Errorf("轮询授权失败 (HTTP %d)", status)}
	}
	if status >= 400 && status < 500 {
		return Token{}, pollPending, terminalError{fmt.Errorf("轮询授权失败 (HTTP %d)", status)}
	}
	return Token{}, pollPending, fmt.Errorf("轮询授权失败 (HTTP %d)", status)
}

func tokenFromPayload(payload map[string]any, previousRefresh string, now time.Time) (Token, error) {
	access := stringField(payload, "access_token")
	if access == "" {
		return Token{}, errors.New("授权响应缺少 access_token")
	}
	refresh := stringField(payload, "refresh_token")
	if refresh == "" {
		refresh = strings.TrimSpace(previousRefresh)
	}
	expires := defaultTokenTTL
	if n, ok := positiveNumber(payload, "expires_in"); ok {
		expires = tokenTTLSeconds(n, now)
	} else if n, ok := positiveNumber(payload, "expired_in"); ok {
		expires = tokenTTLSeconds(n, now)
	}
	if expires <= 0 {
		expires = defaultTokenTTL
	}
	return Token{AccessToken: access, RefreshToken: refresh, ExpiresIn: expires}, nil
}

// tokenTTLSeconds converts a server lifetime. A real short duration is kept.
// Only a clock-skewed absolute timestamp (remaining <= 0) becomes 60 seconds,
// so the next request refreshes instead of treating the login as immortal.
func tokenTTLSeconds(n int64, now time.Time) int {
	if n >= 1_000_000_000 {
		sec := remainingSeconds(n, now)
		if sec <= 0 {
			return 60
		}
		return sec
	}
	if n <= 0 {
		return defaultTokenTTL
	}
	return int(n)
}

// remainingSeconds converts a duration, an absolute unix second, or an
// absolute unix millisecond into seconds from now.
func remainingSeconds(n int64, now time.Time) int {
	switch {
	case n >= 1_000_000_000_000:
		sec := int((n - now.UnixMilli() + 999) / 1000)
		return sec
	case n >= 1_000_000_000:
		return int(n - now.Unix())
	default:
		return int(n)
	}
}

func pollIntervalSeconds(raw int64, byUser bool) int {
	ms := raw * 1000
	if byUser {
		ms = raw
	}
	if ms <= 0 {
		ms = int64(defaultPollInterval) * 1000
	}
	sec := int((ms + 999) / 1000)
	if sec < 1 {
		sec = 1
	}
	if sec > int(maxPollInterval/time.Second) {
		sec = int(maxPollInterval / time.Second)
	}
	return sec
}

func baseRespFailed(payload map[string]any) bool {
	raw, ok := payload["base_resp"]
	if !ok || raw == nil {
		return false
	}
	body, ok := raw.(map[string]any)
	if !ok {
		return false
	}
	code, ok := positiveNumber(body, "status_code")
	return ok && code != 0
}

func newPKCE() (verifier, challenge string, err error) {
	raw := make([]byte, 32)
	if _, err = rand.Read(raw); err != nil {
		return "", "", fmt.Errorf("生成登录校验失败: %w", err)
	}
	verifier = base64.RawURLEncoding.EncodeToString(raw)
	sum := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	return verifier, challenge, nil
}

// accountOrigin is the OAuth host. MINIMAX_CODE_ACCOUNT_HOST replaces it in
// tests so a refresh never has to reach the public account server.
func accountOrigin(profile Profile) string {
	if host := strings.TrimRight(strings.TrimSpace(os.Getenv("MINIMAX_CODE_ACCOUNT_HOST")), "/"); host != "" {
		return host
	}
	return strings.TrimRight(profile.Account, "/")
}

func postForm(ctx context.Context, endpoint string, form url.Values) (int, map[string]any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return 0, nil, fmt.Errorf("创建授权请求失败: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := oauth.DoNoFollow(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return resp.StatusCode, nil, fmt.Errorf("读取授权响应失败: %w", err)
	}
	payload := map[string]any{}
	if len(strings.TrimSpace(string(body))) > 0 {
		if err := json.Unmarshal(body, &payload); err != nil {
			return resp.StatusCode, nil, fmt.Errorf("授权响应不是 JSON")
		}
	}
	return resp.StatusCode, payload, nil
}

func waitDuration(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func endpointHost(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	return strings.ToLower(parsed.Hostname())
}

func stringField(payload map[string]any, key string) string {
	value, _ := payload[key].(string)
	return strings.TrimSpace(value)
}

func positiveNumber(payload map[string]any, key string) (int64, bool) {
	switch value := payload[key].(type) {
	case float64:
		if value > 0 {
			return int64(value), true
		}
	case json.Number:
		parsed, err := value.Int64()
		if err == nil && parsed > 0 {
			return parsed, true
		}
	case string:
		parsed, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
		if err == nil && parsed > 0 {
			return parsed, true
		}
	}
	return 0, false
}
