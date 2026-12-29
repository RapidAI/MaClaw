package providerauth

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"
)

const (
	// DefaultRefreshMargin proactively refreshes standard (1h+) OAuth tokens
	// when <= 15 minutes remain.
	DefaultRefreshMargin = 15 * time.Minute
	// ShortTTLRefreshMargin fits ~15-minute tokens (Kimi Code).
	ShortTTLRefreshMargin = 6 * time.Minute
	// MediumTTLRefreshMargin fits ~30-minute tokens (GitHub Copilot, DevEco).
	MediumTTLRefreshMargin = 8 * time.Minute
)

// Credential holds the normalized OAuth / account-login credential material for
// one managed LLM provider in Hub or HubCenter.
type Credential struct {
	AuthKind       string `json:"auth_kind"`
	Edition        string `json:"edition,omitempty"`
	AccessToken    string `json:"access_token,omitempty"`
	RawAccessToken string `json:"raw_access_token,omitempty"`
	RefreshToken   string `json:"refresh_token,omitempty"`
	ExpiresAt      int64  `json:"expires_at,omitempty"` // Unix seconds
	UserID         string `json:"user_id,omitempty"`
	EnterpriseID   string `json:"enterprise_id,omitempty"`
	Domain         string `json:"domain,omitempty"`
	MachineID      string `json:"machine_id,omitempty"`
	DeviceID       string `json:"device_id,omitempty"`
	SessionUUID    string `json:"session_uuid,omitempty"`
	FirstKeyfrom   string `json:"first_keyfrom,omitempty"`
	DPoPPrivateKey string `json:"dpop_private_key,omitempty"`
	DPoPNonce      string `json:"dpop_nonce,omitempty"`
	ClientID       string `json:"client_id,omitempty"`
	ClientSecret   string `json:"client_secret,omitempty"`
	Email          string `json:"email,omitempty"`
	DisplayName    string `json:"display_name,omitempty"`
}

// ManualInput allows an administrator to manually supply or override OAuth
// tokens and vendor metadata without going through an interactive browser flow.
type ManualInput struct {
	AuthKind       string `json:"auth_kind,omitempty"`
	Edition        string `json:"edition,omitempty"`
	AccessToken    string `json:"access_token,omitempty"`
	RefreshToken   string `json:"refresh_token,omitempty"`
	ExpiresAt      int64  `json:"expires_at,omitempty"`
	UserID         string `json:"user_id,omitempty"`
	EnterpriseID   string `json:"enterprise_id,omitempty"`
	Domain         string `json:"domain,omitempty"`
	MachineID      string `json:"machine_id,omitempty"`
	DeviceID       string `json:"device_id,omitempty"`
	SessionUUID    string `json:"session_uuid,omitempty"`
	FirstKeyfrom   string `json:"first_keyfrom,omitempty"`
	ClientID       string `json:"client_id,omitempty"`
	ClientSecret   string `json:"client_secret,omitempty"`
	DPoPPrivateKey string `json:"dpop_private_key,omitempty"`
	Email          string `json:"email,omitempty"`
}

// RedactedView is the admin-safe status summary of a Credential (never exposes secrets).
type RedactedView struct {
	AuthKind        string `json:"auth_kind"`
	Edition         string `json:"edition,omitempty"`
	HasAccessToken  bool   `json:"has_access_token"`
	HasRefreshToken bool   `json:"has_refresh_token"`
	ExpiresAt       int64  `json:"expires_at,omitempty"`
	AccountLabel    string `json:"account_label,omitempty"`
	SupportsRefresh bool   `json:"supports_refresh"`
}

// Clone returns a shallow copy of the credential.
func (c *Credential) Clone() *Credential {
	if c == nil {
		return nil
	}
	cp := *c
	return &cp
}

// Redacted returns an admin-safe status view with all secrets stripped.
func (c *Credential) Redacted() RedactedView {
	if c == nil {
		return RedactedView{AuthKind: AuthKindAPIKey}
	}
	kind := NormalizeAuthKind(c.AuthKind)
	label := strings.TrimSpace(c.Email)
	if label == "" {
		label = strings.TrimSpace(c.DisplayName)
	}
	if label == "" {
		label = strings.TrimSpace(c.UserID)
	}
	return RedactedView{
		AuthKind:        kind,
		Edition:         strings.TrimSpace(c.Edition),
		HasAccessToken:  strings.TrimSpace(c.EffectiveAccessToken()) != "",
		HasRefreshToken: c.HasRefreshMaterial(),
		ExpiresAt:       c.ExpiresAt,
		AccountLabel:    label,
		SupportsRefresh: SupportsAutoRefresh(kind),
	}
}

// EffectiveAccessToken returns the bearer/API token to attach on outbound calls.
func (c *Credential) EffectiveAccessToken() string {
	if c == nil {
		return ""
	}
	kind := NormalizeAuthKind(c.AuthKind)
	if (kind == AuthKindGitHubCopilot || kind == AuthKindOpenAIOAuth) && strings.TrimSpace(c.RawAccessToken) != "" {
		return strings.TrimSpace(c.RawAccessToken)
	}
	return strings.TrimSpace(c.AccessToken)
}

// RefreshMargin returns the proactive refresh window for the credential's provider.
func RefreshMargin(authKind string) time.Duration {
	switch NormalizeAuthKind(authKind) {
	case AuthKindKimiCode:
		return ShortTTLRefreshMargin
	case AuthKindGitHubCopilot, AuthKindDevEcoCode:
		return MediumTTLRefreshMargin
	default:
		return DefaultRefreshMargin
	}
}

// HasRefreshMaterial reports whether this credential can be refreshed without re-login.
func (c *Credential) HasRefreshMaterial() bool {
	if c == nil {
		return false
	}
	kind := NormalizeAuthKind(c.AuthKind)
	if !SupportsAutoRefresh(kind) {
		return false
	}
	if strings.TrimSpace(c.RefreshToken) != "" {
		return true
	}
	// GitHub Copilot can re-exchange a long-lived GitHub token stored in AccessToken.
	if kind == AuthKindGitHubCopilot && strings.TrimSpace(c.AccessToken) != "" {
		return true
	}
	return false
}

// IsExpiringWithin reports whether the credential is expired or will expire
// within margin of now. ExpiresAt == 0 means no expiry metadata is known.
func (c *Credential) IsExpiringWithin(now time.Time, margin time.Duration) bool {
	if c == nil || c.ExpiresAt <= 0 {
		return false
	}
	if margin < 0 {
		margin = 0
	}
	return now.Unix()+int64(margin.Seconds()) >= c.ExpiresAt
}

// NeedsRefresh reports whether this credential should be proactively refreshed now.
func (c *Credential) NeedsRefresh(now time.Time) bool {
	if c == nil || !c.HasRefreshMaterial() {
		return false
	}
	// If access token is empty but refresh token is present (e.g. admin pasted
	// only a refresh_token manually), trigger an immediate refresh.
	if strings.TrimSpace(c.EffectiveAccessToken()) == "" {
		return true
	}
	return c.IsExpiringWithin(now, RefreshMargin(c.AuthKind))
}

// RefreshFingerprint returns a stable hash of the refresh credential used to
// suppress repeated keep-alive retries after permanent auth errors until the
// operator supplies a new token.
func (c *Credential) RefreshFingerprint() string {
	if c == nil {
		return ""
	}
	raw := strings.TrimSpace(c.RefreshToken)
	if raw == "" && NormalizeAuthKind(c.AuthKind) == AuthKindGitHubCopilot {
		raw = strings.TrimSpace(c.AccessToken)
	}
	if raw == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:8])
}

// ApplyManualInput merges manually entered token fields onto an existing
// credential (or constructs a new one if base is nil). Blank fields keep the
// existing value when the AuthKind stays the same.
func ApplyManualInput(base *Credential, in ManualInput) *Credential {
	kind := NormalizeAuthKind(in.AuthKind)
	if kind == AuthKindAPIKey && base != nil && IsOAuthKind(base.AuthKind) && strings.TrimSpace(in.AuthKind) == "" {
		kind = NormalizeAuthKind(base.AuthKind)
	}
	var out Credential
	if base != nil && NormalizeAuthKind(base.AuthKind) == kind {
		out = *base
	}
	out.AuthKind = kind
	if v := strings.TrimSpace(in.Edition); v != "" {
		out.Edition = v
	}
	if v := strings.TrimSpace(in.AccessToken); v != "" {
		out.AccessToken = v
		if kind == AuthKindOpenAIOAuth {
			out.RawAccessToken = v
		}
		if kind == AuthKindGitHubCopilot && strings.TrimSpace(in.RefreshToken) == "" && strings.TrimSpace(out.RefreshToken) == "" {
			// Pasting a GitHub OAuth token into access_token seeds RefreshToken too.
			out.RefreshToken = v
		}
	}
	if v := strings.TrimSpace(in.RefreshToken); v != "" {
		out.RefreshToken = v
		if kind == AuthKindGitHubCopilot && strings.TrimSpace(out.AccessToken) == "" {
			out.AccessToken = v
		}
	}
	if in.ExpiresAt > 0 {
		out.ExpiresAt = in.ExpiresAt
	}
	if v := strings.TrimSpace(in.UserID); v != "" {
		out.UserID = v
	}
	if v := strings.TrimSpace(in.EnterpriseID); v != "" {
		out.EnterpriseID = v
	}
	if v := strings.TrimSpace(in.Domain); v != "" {
		out.Domain = v
	}
	if v := strings.TrimSpace(in.MachineID); v != "" {
		out.MachineID = v
	}
	if v := strings.TrimSpace(in.DeviceID); v != "" {
		out.DeviceID = v
	}
	if v := strings.TrimSpace(in.SessionUUID); v != "" {
		out.SessionUUID = v
	}
	if v := strings.TrimSpace(in.FirstKeyfrom); v != "" {
		out.FirstKeyfrom = v
	}
	if v := strings.TrimSpace(in.ClientID); v != "" {
		out.ClientID = v
	}
	if v := strings.TrimSpace(in.ClientSecret); v != "" {
		out.ClientSecret = v
	}
	if v := strings.TrimSpace(in.DPoPPrivateKey); v != "" {
		out.DPoPPrivateKey = v
	}
	if v := strings.TrimSpace(in.Email); v != "" {
		out.Email = v
	}
	return &out
}
