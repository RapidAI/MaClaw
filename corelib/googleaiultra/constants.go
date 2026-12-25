// Package googleaiultra implements Google AI Ultra OAuth 2.0 (PKCE + loopback
// callback + RFC 9449 DPoP-bound tokens) and helper constants for the Google
// Interactions per-user-quota API (v1beta/interactions:createPerUserQuota).
//
// The default OAuth client identity mirrors the desktop client pi ships for the
// Google AI Ultra plan (earendil-works/pi v1.11.0 client-identity.ts): an
// installed app's secret is public by design (RFC 8252 8.5), and loopback
// redirect + PKCE + DPoP protect the user's sign-in. Operators can override it
// per provider or through environment variables.
package googleaiultra

import (
	"os"
	"strings"
	"time"
)

const (
	// Name is the display name of the built-in Gemini Ultra provider.
	Name = "Gemini Ultra"

	// StoreID is the key used in corelib/oauth.CredentialStore.
	StoreID = "gemini-ultra"

	// Protocol is the wire protocol tag stored on MaclawLLMProvider.
	Protocol = "google_interactions"

	// APIBase is the default Generative Language API root.
	APIBase = "https://generativelanguage.googleapis.com/v1beta"

	// InteractionsCreatePath is appended to APIBase for per-user-quota calls.
	InteractionsCreatePath = "/interactions:createPerUserQuota"

	// AuthEndpoint is Google's OAuth 2.0 authorization endpoint.
	AuthEndpoint = "https://accounts.google.com/o/oauth2/v2/auth"

	// TokenEndpoint is Google's OAuth 2.0 token endpoint.
	TokenEndpoint = "https://oauth2.googleapis.com/token"

	// QuotaScope is the inference-only scope for Google AI Ultra per-user quota.
	QuotaScope = "https://www.googleapis.com/auth/generative-language.peruserquota"

	// Scope is the full OAuth scope list: OpenID identity (the ID token is
	// verified after the code exchange) plus the per-user-quota inference scope.
	Scope = "openid email profile " + QuotaScope

	// DefaultClientID and DefaultClientSecret are pi's Google "Desktop app"
	// OAuth client for the Google AI Ultra plan. Overridable by provider config
	// or environment variables.
	DefaultClientID     = "1023131902207-qip7ip8p3hl0hi4cptjkv2dkigkt03om.apps.googleusercontent.com"
	DefaultClientSecret = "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"

	// EnvClientID and EnvClientSecret override the built-in OAuth client.
	EnvClientID     = "MACLAW_GOOGLE_AI_ULTRA_CLIENT_ID"
	EnvClientSecret = "MACLAW_GOOGLE_AI_ULTRA_CLIENT_SECRET"

	// DefaultModel is the initial model selected for the Gemini Ultra preset.
	DefaultModel = "gemini-4-hydrogen"

	// ContextLength is the context window advertised for Gemini Ultra models.
	ContextLength = 1048576

	// MaxOutputTokens is the per-request output token ceiling for Gemini Ultra.
	MaxOutputTokens = 65536

	// CallbackPath is the loopback HTTP path receiving the OAuth callback.
	CallbackPath = "/oauth2callback"

	// defaultLoginLifetime is long enough to finish a plan upgrade checkout in
	// the browser (pi uses 10 minutes).
	defaultLoginLifetime = 10 * time.Minute
)

// DefaultModels returns a fresh copy of the fixed Gemini Ultra model list. The
// plan has no model-list endpoint, so the partner docs require this fixed list.
func DefaultModels() []string {
	return []string{
		"gemini-helium",
		"gemini-4-hydrogen",
		"gemini-4-neon",
		"gemini-4-carbon",
		"gemini-3.5-flash-lite",
	}
}

// LoginLifetime returns how long a browser callback listener stays open.
func LoginLifetime() time.Duration {
	return defaultLoginLifetime
}

// IsProviderName reports whether name refers to the Gemini Ultra preset.
func IsProviderName(name string) bool {
	trimmed := strings.TrimSpace(name)
	return strings.EqualFold(trimmed, Name) || strings.EqualFold(trimmed, "google-ai-ultra")
}

// IsInteractionsURL reports whether rawURL already targets an interactions
// per-user-quota endpoint.
func IsInteractionsURL(rawURL string) bool {
	lower := strings.ToLower(strings.TrimSpace(rawURL))
	return strings.Contains(lower, "/interactions:createperuserquota") ||
		strings.Contains(lower, "/interactions")
}

// Matches reports whether a provider name / protocol / URL belongs to Gemini Ultra.
func Matches(name, protocol, rawURL string) bool {
	if IsProviderName(name) {
		return true
	}
	p := strings.ToLower(strings.TrimSpace(protocol))
	if p == "google_interactions" || p == "google-interactions" {
		return true
	}
	return IsInteractionsURL(rawURL) && strings.Contains(strings.ToLower(rawURL), "googleapis.com")
}

// InteractionsEndpoint returns the normalized :createPerUserQuota endpoint URL
// for base. If base is empty, APIBase is used.
func InteractionsEndpoint(base string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(base), "/")
	if trimmed == "" {
		return APIBase + InteractionsCreatePath
	}
	lower := strings.ToLower(trimmed)
	if strings.HasSuffix(lower, ":createperuserquota") {
		return trimmed
	}
	if strings.HasSuffix(lower, "/interactions") {
		return trimmed + ":createPerUserQuota"
	}
	return trimmed + InteractionsCreatePath
}

// ResolveClientCredentials returns the effective client_id and client_secret,
// preferring provider config over environment variables over the built-in pi
// client. A secret is only used with the client ID it belongs to: a custom
// client ID never borrows the built-in client's secret, and a secret without
// its client ID is ignored.
func ResolveClientCredentials(configClientID, configClientSecret string) (string, string, error) {
	configID := strings.TrimSpace(configClientID)
	configSecret := strings.TrimSpace(configClientSecret)
	envID := strings.TrimSpace(os.Getenv(EnvClientID))
	envSecret := strings.TrimSpace(os.Getenv(EnvClientSecret))

	if configID != "" {
		secret := configSecret
		// Only the same client's env secret may complete a config client; a
		// secret belonging to a different env client is never borrowed.
		if secret == "" && envID == configID {
			secret = envSecret
		}
		if secret == "" && configID == DefaultClientID {
			secret = DefaultClientSecret
		}
		return configID, secret, nil
	}
	if envID != "" {
		secret := envSecret
		if secret == "" && envID == DefaultClientID {
			secret = DefaultClientSecret
		}
		return envID, secret, nil
	}
	// A secret without its client ID belongs to no known client; ignore it
	// rather than pairing it with the built-in desktop client.
	return DefaultClientID, DefaultClientSecret, nil
}
