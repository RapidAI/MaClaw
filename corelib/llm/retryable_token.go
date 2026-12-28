package llm

import (
	"errors"
	"net/http"
	"strings"
)

// IsTransientTokenValidationError reports OAuth/access-token validation
// failures that are worth retrying with backoff (and a credential refresh).
//
// Providers (notably xAI OAuth) sometimes return HTTP 401/403
// "The OAuth2 access token could not be validated" during token rotation,
// clock skew, or a brief auth-service glitch. Permanent denials (no
// entitlement, wrong model, generic forbidden) stay non-retryable.
func IsTransientTokenValidationError(err error) bool {
	if err == nil {
		return false
	}
	var httpErr *HTTPStatusError
	if errors.As(err, &httpErr) && httpErr != nil {
		if !isRetryableTokenValidationStatus(httpErr.StatusCode) {
			return false
		}
		return tokenValidationTextLooksTransient(string(httpErr.Body))
	}
	return tokenValidationTextLooksTransient(err.Error())
}

func isRetryableTokenValidationStatus(status int) bool {
	return status == http.StatusUnauthorized || status == http.StatusForbidden
}

func tokenValidationTextLooksTransient(s string) bool {
	if strings.TrimSpace(s) == "" {
		return false
	}
	fields := extractLLMErrorFields([]byte(s))
	if tokenValidationLooksLikeRefreshFailure(s) || tokenValidationLooksLikeRefreshFailure(fields.Message) {
		return false
	}
	if tokenValidationCodeLooksTransient(fields.Code) || tokenValidationCodeLooksTransient(fields.Type) {
		return true
	}
	return tokenValidationMessageLooksTransient(fields.Message) || tokenValidationMessageLooksTransient(s)
}

func tokenValidationLooksLikeRefreshFailure(s string) bool {
	s = strings.ToLower(s)
	if !strings.Contains(s, "refresh token") && !strings.Contains(s, "refresh_token") {
		return false
	}
	return strings.Contains(s, "expired") || strings.Contains(s, "invalid_grant")
}

func tokenValidationCodeLooksTransient(code string) bool {
	switch strings.ToLower(strings.TrimSpace(code)) {
	case "invalid_token", "token_expired", "expired_token":
		return true
	default:
		return false
	}
}

func tokenValidationMessageLooksTransient(s string) bool {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return false
	}
	for _, phrase := range []string{
		"oauth2 access token could not be validated",
		"access token could not be validated",
		"token could not be validated",
		"could not validate the access token",
		"could not validate access token",
		"token has expired",
		"access token expired",
		"expired access token",
		"invalid access token",
	} {
		if strings.Contains(s, phrase) {
			return true
		}
	}
	return strings.Contains(s, "invalid_token") && !strings.Contains(s, "invalid_token_")
}

// IsOAuthAuthRetryError reports whether an error from an OAuth/SSO-backed LLM
// request warrants a single forced token refresh and immediate retry.
//
// Unlike IsTransientTokenValidationError (which is narrow so API-key providers
// do not blindly retry 401s), OAuth/SSO providers have a refresh_token that can
// recover from server-side early revocation, clock skew, or missing expires_in.
// Refresh-token failures (invalid_grant / expired refresh token) and known
// non-auth 401s (such as OpenCode Zen ModelError) are excluded.
func IsOAuthAuthRetryError(err error) bool {
	if err == nil {
		return false
	}
	if IsTransientTokenValidationError(err) {
		return true
	}
	var httpErr *HTTPStatusError
	if errors.As(err, &httpErr) && httpErr != nil {
		body := string(httpErr.Body)
		if tokenValidationLooksLikeRefreshFailure(body) || tokenValidationLooksLikeRefreshFailure(err.Error()) {
			return false
		}
		if httpErr.StatusCode == http.StatusUnauthorized {
			return !isNonAuth401Body(body)
		}
		if httpErr.StatusCode == http.StatusForbidden {
			return oauthForbiddenLooksLikeExpiredToken(body)
		}
		return false
	}
	var sc interface{ HTTPStatusCode() int }
	if errors.As(err, &sc) && sc != nil {
		text := err.Error()
		if tokenValidationLooksLikeRefreshFailure(text) {
			return false
		}
		if sc.HTTPStatusCode() == http.StatusUnauthorized {
			return !isNonAuth401Body(text)
		}
		if sc.HTTPStatusCode() == http.StatusForbidden {
			return oauthForbiddenLooksLikeExpiredToken(text)
		}
		return false
	}
	text := err.Error()
	if tokenValidationLooksLikeRefreshFailure(text) {
		return false
	}
	lower := strings.ToLower(text)
	if strings.Contains(lower, "http 401") ||
		strings.Contains(lower, "status 401") ||
		strings.Contains(lower, "status code 401") ||
		strings.Contains(lower, "401 unauthorized") ||
		strings.Contains(lower, "(401)") {
		return !isNonAuth401Body(text)
	}
	return oauthForbiddenLooksLikeExpiredToken(text)
}

func isNonAuth401Body(body string) bool {
	lower := strings.ToLower(body)
	return strings.Contains(lower, "modelerror") ||
		strings.Contains(lower, "model_not_found") ||
		strings.Contains(lower, "model not found")
}

func oauthForbiddenLooksLikeExpiredToken(s string) bool {
	lower := strings.ToLower(strings.TrimSpace(s))
	if lower == "" {
		return false
	}
	for _, marker := range []string{
		"token expired",
		"token is expired",
		"token invalid",
		"invalid token",
		"unauthenticated",
		"session expired",
		"login expired",
		"已过期",
		"登录已失效",
		"令牌无效",
		"认证失败",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}
