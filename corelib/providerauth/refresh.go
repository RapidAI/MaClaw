package providerauth

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/devecocode"
	"github.com/RapidAI/CodeClaw/corelib/googleaiultra"
	"github.com/RapidAI/CodeClaw/corelib/kimicode"
	"github.com/RapidAI/CodeClaw/corelib/lobsterai"
	"github.com/RapidAI/CodeClaw/corelib/minimaxcode"
	"github.com/RapidAI/CodeClaw/corelib/oauth"
	"github.com/RapidAI/CodeClaw/corelib/qoder"
	"github.com/RapidAI/CodeClaw/corelib/trae"
	"github.com/RapidAI/CodeClaw/corelib/workbuddy"
)

// Refresh performs a single upstream token refresh for cred and returns the
// rotated Credential. Callers should serialize per-provider calls via
// RefreshGuard so concurrent requests never double-spend single-use refresh tokens.
func Refresh(ctx context.Context, cred Credential, baseURL string) (Credential, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	kind := NormalizeAuthKind(cred.AuthKind)
	if !SupportsAutoRefresh(kind) {
		return cred, fmt.Errorf("provider auth kind %q does not support token refresh", kind)
	}
	refreshToken := strings.TrimSpace(cred.RefreshToken)
	if kind == AuthKindGitHubCopilot && refreshToken == "" {
		refreshToken = strings.TrimSpace(cred.AccessToken)
	}
	if refreshToken == "" {
		return cred, fmt.Errorf("provider %s has no refresh_token; please re-login or enter a refresh token", kind)
	}

	out := cred
	out.AuthKind = kind

	switch kind {
	case AuthKindOpenAIOAuth:
		res, err := oauth.RefreshAccessTokenCtx(ctx, oauth.DefaultConfig(), refreshToken)
		if err != nil {
			return cred, fmt.Errorf("openai oauth refresh: %w", err)
		}
		applyOAuthTokenResult(&out, res)
		return out, nil

	case AuthKindAnthropicOAuth:
		res, err := oauth.RefreshAnthropicTokenCtx(ctx, refreshToken)
		if err != nil {
			return cred, fmt.Errorf("anthropic oauth refresh: %w", err)
		}
		applyOAuthTokenResult(&out, res)
		return out, nil

	case AuthKindGitHubCopilot:
		githubToken := firstNonEmpty(cred.RefreshToken, cred.AccessToken)
		resp, err := oauth.ExchangeGitHubTokenForCopilotCtx(ctx, githubToken)
		if err != nil {
			return cred, fmt.Errorf("github copilot token exchange: %w", err)
		}
		out.AccessToken = githubToken
		out.RefreshToken = githubToken
		out.RawAccessToken = strings.TrimSpace(resp.Token)
		out.ExpiresAt = resp.ExpiresAt
		return out, nil

	case AuthKindXAIGrok:
		res, err := oauth.RefreshXAIToken(ctx, refreshToken)
		if err != nil {
			return cred, fmt.Errorf("xai-grok oauth refresh: %w", err)
		}
		applyOAuthTokenResult(&out, res)
		return out, nil

	case AuthKindKimiCode:
		tok, err := kimicode.Refresh(ctx, refreshToken, firstNonEmpty(baseURL, kimicode.DefaultBaseURL))
		if err != nil {
			return cred, fmt.Errorf("kimi-code refresh: %w", err)
		}
		out.AccessToken = strings.TrimSpace(tok.AccessToken)
		out.RawAccessToken = out.AccessToken
		if rt := strings.TrimSpace(tok.RefreshToken); rt != "" {
			out.RefreshToken = rt
		}
		if tok.ExpiresIn > 0 {
			out.ExpiresAt = time.Now().Unix() + int64(tok.ExpiresIn)
		}
		return out, nil

	case AuthKindMiniMaxCode:
		profile := minimaxProfileForEdition(cred.Edition, baseURL)
		tok, err := minimaxcode.Refresh(ctx, profile, refreshToken)
		if err != nil {
			return cred, fmt.Errorf("minimax-code refresh: %w", err)
		}
		out.AccessToken = strings.TrimSpace(tok.AccessToken)
		out.RawAccessToken = out.AccessToken
		if rt := strings.TrimSpace(tok.RefreshToken); rt != "" {
			out.RefreshToken = rt
		}
		if tok.ExpiresIn > 0 {
			out.ExpiresAt = time.Now().Unix() + int64(tok.ExpiresIn)
		}
		return out, nil

	case AuthKindWorkBuddy:
		profile := workbuddyProfileForEdition(cred.Edition, baseURL)
		refreshed, err := workbuddy.Refresh(ctx, profile, workbuddy.AccountCredential{
			AccessToken:  cred.AccessToken,
			RefreshToken: refreshToken,
			ExpiresAt:    cred.ExpiresAt,
			Domain:       cred.Domain,
			UserID:       cred.UserID,
			EnterpriseID: cred.EnterpriseID,
		}, nil)
		if err != nil {
			return cred, fmt.Errorf("workbuddy refresh: %w", err)
		}
		out.AccessToken = strings.TrimSpace(refreshed.AccessToken)
		out.RawAccessToken = out.AccessToken
		if rt := strings.TrimSpace(refreshed.RefreshToken); rt != "" {
			out.RefreshToken = rt
		}
		if refreshed.ExpiresAt > 0 {
			out.ExpiresAt = refreshed.ExpiresAt
		}
		if d := strings.TrimSpace(refreshed.Domain); d != "" {
			out.Domain = d
		}
		return out, nil

	case AuthKindQoder:
		profile := qoderProfileForEdition(cred.Edition, baseURL)
		machineID := firstNonEmpty(cred.MachineID, qoder.MachineID())
		refreshed, err := qoder.Refresh(ctx, profile, refreshToken, machineID)
		if err != nil {
			return cred, fmt.Errorf("qoder refresh: %w", err)
		}
		out.AccessToken = strings.TrimSpace(refreshed.AccessToken)
		out.RawAccessToken = out.AccessToken
		if rt := strings.TrimSpace(refreshed.RefreshToken); rt != "" {
			out.RefreshToken = rt
		}
		if refreshed.ExpiresAt > 0 {
			out.ExpiresAt = refreshed.ExpiresAt
		}
		out.MachineID = machineID
		return out, nil

	case AuthKindTrae:
		profile := traeProfileForEdition(cred.Edition, baseURL)
		refreshed, err := trae.Refresh(ctx, profile, refreshToken, cred.MachineID, cred.DeviceID)
		if err != nil {
			return cred, fmt.Errorf("trae refresh: %w", err)
		}
		out.AccessToken = strings.TrimSpace(refreshed.AccessToken)
		out.RawAccessToken = out.AccessToken
		if rt := strings.TrimSpace(refreshed.RefreshToken); rt != "" {
			out.RefreshToken = rt
		}
		if refreshed.ExpiresAt > 0 {
			out.ExpiresAt = refreshed.ExpiresAt
		}
		out.UserID = firstNonEmpty(refreshed.UserID, cred.UserID)
		out.DisplayName = firstNonEmpty(refreshed.DisplayName, cred.DisplayName)
		out.EnterpriseID = firstNonEmpty(refreshed.EnterpriseID, cred.EnterpriseID)
		out.MachineID = firstNonEmpty(refreshed.MachineID, cred.MachineID)
		out.DeviceID = firstNonEmpty(refreshed.DeviceID, cred.DeviceID)
		return out, nil

	case AuthKindLobsterAI:
		refreshed, err := lobsterai.Refresh(ctx, refreshToken, cred.SessionUUID, cred.FirstKeyfrom, cred.UserID)
		if err != nil {
			return cred, fmt.Errorf("lobsterai refresh: %w", err)
		}
		out.AccessToken = strings.TrimSpace(refreshed.AccessToken)
		out.RawAccessToken = out.AccessToken
		if rt := strings.TrimSpace(refreshed.RefreshToken); rt != "" {
			out.RefreshToken = rt
		}
		if refreshed.ExpiresAt > 0 {
			out.ExpiresAt = refreshed.ExpiresAt
		}
		out.UserID = firstNonEmpty(refreshed.UserID, cred.UserID)
		out.DisplayName = firstNonEmpty(refreshed.Nickname, cred.DisplayName)
		out.SessionUUID = firstNonEmpty(refreshed.UUID, cred.SessionUUID)
		out.FirstKeyfrom = firstNonEmpty(refreshed.FirstKeyfrom, cred.FirstKeyfrom)
		return out, nil

	case AuthKindDevEcoCode:
		refreshed, err := devecocode.Refresh(ctx, refreshToken)
		if err != nil {
			return cred, fmt.Errorf("deveco-code refresh: %w", err)
		}
		out.AccessToken = strings.TrimSpace(refreshed.AccessToken)
		out.RawAccessToken = out.AccessToken
		if rt := strings.TrimSpace(refreshed.RefreshToken); rt != "" {
			out.RefreshToken = rt
		}
		if refreshed.ExpiresAt > 0 {
			out.ExpiresAt = refreshed.ExpiresAt
		}
		return out, nil

	case AuthKindGeminiUltra:
		refreshed, err := googleaiultra.Refresh(ctx, cred.ClientID, cred.ClientSecret, refreshToken, cred.DPoPPrivateKey, cred.DPoPNonce)
		if err != nil {
			return cred, fmt.Errorf("gemini-ultra refresh: %w", err)
		}
		out.AccessToken = strings.TrimSpace(refreshed.AccessToken)
		out.RawAccessToken = out.AccessToken
		if rt := strings.TrimSpace(refreshed.RefreshToken); rt != "" {
			out.RefreshToken = rt
		}
		if refreshed.ExpiresIn > 0 {
			out.ExpiresAt = time.Now().Unix() + int64(refreshed.ExpiresIn)
		}
		out.DPoPNonce = firstNonEmpty(refreshed.DPoPNonce, cred.DPoPNonce)
		out.ClientID = firstNonEmpty(cred.ClientID, refreshed.ClientID)
		out.ClientSecret = firstNonEmpty(cred.ClientSecret, refreshed.ClientSecret)
		return out, nil

	default:
		return cred, fmt.Errorf("unsupported refresh auth_kind %q", kind)
	}
}

func applyOAuthTokenResult(out *Credential, res *oauth.TokenResult) {
	if out == nil || res == nil {
		return
	}
	if at := strings.TrimSpace(res.AccessToken); at != "" {
		out.AccessToken = at
	}
	if rat := strings.TrimSpace(res.RawAccessToken); rat != "" {
		out.RawAccessToken = rat
	} else if out.AccessToken != "" {
		out.RawAccessToken = out.AccessToken
	}
	if rt := strings.TrimSpace(res.RefreshToken); rt != "" {
		out.RefreshToken = rt
	}
	if exp := oauth.ResolveTokenExpiresAt(res); exp > 0 {
		out.ExpiresAt = exp
	}
}

// RefreshGuard serializes token refreshes per logical provider key so
// concurrent requests or keep-alive sweeps never double-spend single-use
// refresh tokens.
type RefreshGuard struct {
	locks sync.Map // key -> *sync.Mutex
}

// Lock acquires the per-key mutex and returns an unlock function.
func (g *RefreshGuard) Lock(key string) func() {
	v, _ := g.locks.LoadOrStore(key, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// EnsureFresh locks key, reloads the latest credential via load, and refreshes
// it if needed (or if force is true and the reloaded token still matches
// failedAccessToken). When rotated, save persists the new credential.
func (g *RefreshGuard) EnsureFresh(
	ctx context.Context,
	key string,
	baseURL string,
	force bool,
	failedAccessToken string,
	load func(context.Context) (*Credential, error),
	save func(context.Context, Credential) error,
) (*Credential, bool, error) {
	unlock := g.Lock(key)
	defer unlock()

	cred, err := load(ctx)
	if err != nil || cred == nil {
		return cred, false, err
	}
	if !cred.HasRefreshMaterial() {
		return cred, false, nil
	}
	now := time.Now()
	if force {
		failed := strings.TrimSpace(failedAccessToken)
		current := strings.TrimSpace(cred.EffectiveAccessToken())
		if failed != "" && current != "" && current != failed {
			// Another goroutine already rotated the token while we waited.
			return cred, true, nil
		}
	} else if !cred.NeedsRefresh(now) {
		return cred, false, nil
	}

	refreshed, err := Refresh(ctx, *cred, baseURL)
	if err != nil {
		return cred, false, err
	}
	if save != nil {
		if err := save(ctx, refreshed); err != nil {
			return &refreshed, true, err
		}
	}
	return &refreshed, true, nil
}

func minimaxProfileForEdition(edition, baseURL string) minimaxcode.Profile {
	ed := strings.ToLower(strings.TrimSpace(edition))
	if ed == "global" || ed == "intl" || ed == "international" {
		return minimaxcode.Global()
	}
	if ed == "cn" || ed == "china" {
		return minimaxcode.CN()
	}
	if strings.Contains(strings.ToLower(baseURL), "minimax.io") {
		return minimaxcode.Global()
	}
	return minimaxcode.CN()
}

func workbuddyProfileForEdition(edition, baseURL string) workbuddy.Profile {
	if p, ok := workbuddy.ProfileByEdition(edition); ok {
		return p
	}
	if p, ok := workbuddy.ProfileByURL(baseURL); ok {
		return p
	}
	return workbuddy.ChinaProfile()
}

func qoderProfileForEdition(edition, baseURL string) qoder.Profile {
	if p, ok := qoder.ProfileByEdition(edition); ok {
		return p
	}
	if strings.Contains(strings.ToLower(baseURL), "qoder.sh") || strings.Contains(strings.ToLower(baseURL), "global") {
		return qoder.GlobalProfile()
	}
	return qoder.CNProfile()
}

func traeProfileForEdition(edition, baseURL string) trae.Profile {
	if p, ok := trae.ProfileByEdition(edition); ok {
		return p
	}
	if p, ok := trae.ProfileByChatHost(baseURL); ok {
		return p
	}
	return trae.CNProfile()
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
