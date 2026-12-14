package agentservice

import (
	"context"
	"log"
	"strings"
	"sync"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/oauth"
)

// oauthRefreshLocks serializes the per-turn OAuth refresh per provider name.
// Concurrent turns share one refresh token; the supported set keeps a
// non-rotating refresh token, so overlapping refreshes are safe but wasteful
// — one at a time is enough.
var oauthRefreshLocks = struct {
	sync.Mutex
	byProvider map[string]*sync.Mutex
}{byProvider: map[string]*sync.Mutex{}}

// refreshProviderTokenForTurn is the test seam for the oauth dispatch.
var refreshProviderTokenForTurn = oauth.RefreshProviderTokenForTurn

func oauthRefreshLock(provider corelib.MaclawLLMProvider) *sync.Mutex {
	key := strings.ToLower(strings.TrimSpace(provider.Name))
	oauthRefreshLocks.Lock()
	defer oauthRefreshLocks.Unlock()
	mu, ok := oauthRefreshLocks.byProvider[key]
	if !ok {
		mu = &sync.Mutex{}
		oauthRefreshLocks.byProvider[key] = mu
	}
	return mu
}

// RefreshExpiringOAuthProviderTokens refreshes the OAuth provider rows of cfg
// that are at or past the refresh margin and hands the updated config to save.
// Rows that do not need a refresh (no oauth type, no expiry info, still fresh)
// are left alone, and a refresh failure only logs: the turn proceeds on the
// token it has, and the next turn tries again. The returned config carries the
// fresh rows even when save failed, so the turn itself uses the new token.
func RefreshExpiringOAuthProviderTokens(ctx context.Context, cfg corelib.AppConfig, save func(corelib.AppConfig) error) (corelib.AppConfig, error) {
	changed := false
	updated := cfg
	for i := range updated.MaclawLLMProviders {
		provider := updated.MaclawLLMProviders[i]
		// The official hub route re-issues its viewer token on its own; a
		// refresh here would only fight it.
		if provider.IsHubService {
			continue
		}
		if !oauth.NeedsRefresh(provider) {
			continue
		}
		mu := oauthRefreshLock(provider)
		mu.Lock()
		next, refreshed, refreshErr := refreshProviderTokenForTurn(ctx, provider)
		mu.Unlock()
		if refreshErr != nil {
			log.Printf("[llm-oauth] refresh for %s failed: %v", strings.TrimSpace(provider.Name), refreshErr)
			continue
		}
		if refreshed {
			updated.MaclawLLMProviders[i] = next
			changed = true
		}
	}
	if !changed {
		return cfg, nil
	}
	if save != nil {
		if saveErr := save(updated); saveErr != nil {
			log.Printf("[llm-oauth] persist refreshed token failed: %v", saveErr)
			return updated, saveErr
		}
	}
	return updated, nil
}

// RefreshTurnOAuthTokens refreshes expiring OAuth provider rows of this
// principal's config before a turn resolves its role and persists the new
// grant. Persisting here intentionally does NOT clear dynamic capability
// contracts: the endpoint and routing are unchanged, only the bearer token
// rotated, and a refresh happens routinely (a few times a day for a
// short-lived grant).
func (s *Service) RefreshTurnOAuthTokens(ctx context.Context, p Principal, cfg corelib.AppConfig) (corelib.AppConfig, error) {
	if s == nil || s.store == nil {
		return cfg, nil
	}
	return RefreshExpiringOAuthProviderTokens(ctx, cfg, func(next corelib.AppConfig) error {
		current, err := s.getOrLoadRawUserConfig(p.TenantID, p.UserID)
		if err != nil && err != ErrUserConfigNotFound {
			return err
		}
		base := current.AppConfig
		merged := normalizeLLMConfigForSave(base, mergeSecretPreserving(base, next))
		stored := UserConfig{TenantID: p.TenantID, UserID: p.UserID, AppConfig: merged, UpdatedAt: s.now()}
		if err := s.store.SaveUserConfig(stored); err != nil {
			return err
		}
		return saveUserConfigToFile(s.userConfigPath(p.TenantID, p.UserID), stored)
	})
}
