package oauth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

// RefreshXAIToken refreshes an xAI OAuth token using the token endpoint
// currently advertised by xAI's OIDC discovery document.
func RefreshXAIToken(ctx context.Context, refreshToken string) (*TokenResult, error) {
	discovery, err := DiscoverOIDCEndpoints(ctx, XAIOAuthIssuer)
	if err != nil {
		return nil, err
	}
	cfg := XAIConfig()
	cfg.TokenEndpoint = discovery.TokenEndpoint
	return RefreshAccessTokenCtx(ctx, cfg, refreshToken)
}

// NeedsRefresh 检查 provider 的 access_token 是否即将过期。
// 如果 AuthType 为空或不是 "oauth"，返回 false（向后兼容）。
// 如果 TokenExpiresAt 为 0，返回 false（无过期信息）。
// 当前时间 + TokenRefreshMargin (5 min) >= TokenExpiresAt 时返回 true。
func NeedsRefresh(provider corelib.MaclawLLMProvider) bool {
	if !strings.EqualFold(strings.TrimSpace(provider.AuthType), "oauth") {
		return false
	}
	if provider.TokenExpiresAt == 0 {
		return false
	}
	return time.Now().Unix()+int64(TokenRefreshMargin.Seconds()) >= provider.TokenExpiresAt
}

// RefreshAccessToken 使用 refresh_token 获取新的 access_token。
// 直接返回 access_token 用于 Responses API，不做 token exchange。
func RefreshAccessToken(cfg Config, refreshToken string) (*TokenResult, error) {
	return RefreshAccessTokenCtx(context.Background(), cfg, refreshToken)
}

// RefreshAccessTokenCtx refreshes an OAuth credential while preserving caller
// cancellation and the existing short network timeout.
func RefreshAccessTokenCtx(ctx context.Context, cfg Config, refreshToken string) (*TokenResult, error) {
	data := url.Values{}
	data.Set("grant_type", "refresh_token")
	data.Set("refresh_token", refreshToken)
	data.Set("client_id", cfg.ClientID)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.TokenEndpoint, strings.NewReader(data.Encode()))
	if err != nil {
		return nil, fmt.Errorf("token refresh request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := httpClient().Do(req)
	if err != nil {
		return nil, annotateOAuthNetworkError("token refresh request failed", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return nil, fmt.Errorf("token refresh: failed to read response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		var errResp tokenResponse
		if json.Unmarshal(body, &errResp) == nil && errResp.Error != "" {
			return nil, fmt.Errorf("token refresh failed (HTTP %d): %s: %s",
				resp.StatusCode, errResp.Error, errResp.ErrorDesc)
		}
		return nil, fmt.Errorf("token refresh failed (HTTP %d): %s",
			resp.StatusCode, truncateBody(body, 512))
	}

	var tok tokenResponse
	if err := json.Unmarshal(body, &tok); err != nil {
		return nil, fmt.Errorf("token refresh: failed to parse response: %w", err)
	}

	if tok.AccessToken == "" {
		return nil, fmt.Errorf("token refresh: response missing access_token")
	}

	// Codex subscription endpoints authenticate with the refreshed OAuth JWT.
	// A token exchange yields a platform sk- key, which those endpoints reject.
	return &TokenResult{
		AccessToken:    tok.AccessToken,
		RawAccessToken: tok.AccessToken,
		RefreshToken:   tok.RefreshToken,
		ExpiresIn:      tok.ExpiresIn,
	}, nil
}

// ReplaceLoginCredential applies a newly issued login grant. A refresh
// response may omit refresh_token and still keep the previous one;
// ApplyTokenResult does that. A new login must not: the previous refresh
// belongs to the grant that was just replaced, and the credential store
// copies a blank stored refresh back from the provider on the next read.
func ReplaceLoginCredential(provider corelib.MaclawLLMProvider, result *TokenResult) corelib.MaclawLLMProvider {
	if result == nil {
		return provider
	}
	updated := ApplyTokenResult(provider, result)
	if strings.TrimSpace(result.RefreshToken) == "" {
		updated.RefreshToken = ""
	}
	return updated
}

// ExtractJWTExpiry decodes the exp claim (unix seconds) from a JWT access
// token. Returns 0 if the token is not a readable JWT or has no exp claim.
func ExtractJWTExpiry(token string) int64 {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 3 {
		return 0
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return 0
	}
	var claims struct {
		Exp int64 `json:"exp"`
	}
	if json.Unmarshal(payload, &claims) != nil || claims.Exp <= 0 {
		return 0
	}
	return claims.Exp
}

// ResolveTokenExpiresAt computes the unix expiry timestamp for a TokenResult.
// Uses now + ExpiresIn when positive, falls back to the JWT exp claim if
// present, and returns 0 when no expiry information is available.
func ResolveTokenExpiresAt(result *TokenResult) int64 {
	if result == nil {
		return 0
	}
	if result.ExpiresIn > 0 {
		return time.Now().Unix() + int64(result.ExpiresIn)
	}
	if exp := ExtractJWTExpiry(result.AccessToken); exp > 0 {
		return exp
	}
	if exp := ExtractJWTExpiry(result.RawAccessToken); exp > 0 {
		return exp
	}
	return 0
}

// ApplyTokenResult 将 TokenResult 应用到 provider 并返回更新后的副本。
// Key 和 OAuthAccessToken 都设为 access_token（Codex 订阅模式不区分）。
// RefreshToken 仅在非空时更新（保留旧值），TokenExpiresAt 设为 now + ExpiresIn
//（若 ExpiresIn <= 0 且 token 为 JWT 则回退解析 JWT exp）。
func ApplyTokenResult(provider corelib.MaclawLLMProvider, result *TokenResult) corelib.MaclawLLMProvider {
	provider.Key = result.AccessToken
	if result.RawAccessToken != "" {
		provider.OAuthAccessToken = result.RawAccessToken
	}
	if result.RefreshToken != "" {
		provider.RefreshToken = result.RefreshToken
	}
	if exp := ResolveTokenExpiresAt(result); exp > 0 {
		provider.TokenExpiresAt = exp
	} else {
		provider.TokenExpiresAt = time.Now().Unix() + int64(result.ExpiresIn)
	}

	// The token must never reach the log. A prefix is still a credential
	// — and the refresh path runs on every turn, so the log would carry a
	// fresh usable fragment each time. The length is enough to tell "the
	// provider sent a token" from "it sent nothing".
	log.Printf("[oauth] ApplyTokenResult: token_len=%d expires_in=%d expires_at=%d",
		len(result.AccessToken), result.ExpiresIn, provider.TokenExpiresAt)

	return provider
}

// EnsureValidToken 检查并在需要时刷新 token，返回更新后的 provider。
// 如果 AuthType 不是 "oauth"，直接返回原 provider。
// 如果 token 不需要刷新，直接返回原 provider。
// 如果 refresh_token 为空，返回错误提示重新登录。
// 刷新成功后调用 saveFn 持久化。
func EnsureValidToken(provider corelib.MaclawLLMProvider, cfg Config, saveFn func(corelib.MaclawLLMProvider) error) (corelib.MaclawLLMProvider, error) {
	return ensureValidToken(context.Background(), provider, cfg, saveFn, false)
}

// ForceRefreshToken refreshes an OAuth access token even when TokenExpiresAt
// still looks valid. Used after the provider rejected the current token.
func ForceRefreshToken(provider corelib.MaclawLLMProvider, cfg Config, saveFn func(corelib.MaclawLLMProvider) error) (corelib.MaclawLLMProvider, error) {
	return ForceRefreshTokenCtx(context.Background(), provider, cfg, saveFn)
}

// ForceRefreshTokenCtx is ForceRefreshToken with caller cancellation.
func ForceRefreshTokenCtx(ctx context.Context, provider corelib.MaclawLLMProvider, cfg Config, saveFn func(corelib.MaclawLLMProvider) error) (corelib.MaclawLLMProvider, error) {
	return ensureValidToken(ctx, provider, cfg, saveFn, true)
}

func shouldRefreshOAuthToken(provider corelib.MaclawLLMProvider, force bool) bool {
	if !strings.EqualFold(strings.TrimSpace(provider.AuthType), "oauth") {
		return false
	}
	if strings.TrimSpace(provider.RefreshToken) == "" {
		return false
	}
	return force || NeedsRefresh(provider)
}

func ensureValidToken(ctx context.Context, provider corelib.MaclawLLMProvider, cfg Config, saveFn func(corelib.MaclawLLMProvider) error, force bool) (corelib.MaclawLLMProvider, error) {
	if !strings.EqualFold(strings.TrimSpace(provider.AuthType), "oauth") {
		return provider, nil
	}
	if !shouldRefreshOAuthToken(provider, force) {
		if !force && NeedsRefresh(provider) && provider.RefreshToken == "" {
			return provider, fmt.Errorf("refresh_token is empty, please re-login")
		}
		return provider, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	result, err := RefreshAccessTokenCtx(ctx, cfg, provider.RefreshToken)
	if err != nil {
		return provider, fmt.Errorf("token refresh failed: %w", err)
	}

	provider = ApplyTokenResult(provider, result)

	if saveFn != nil {
		if err := saveFn(provider); err != nil {
			return provider, fmt.Errorf("failed to persist refreshed token: %w", err)
		}
	}

	return provider, nil
}
