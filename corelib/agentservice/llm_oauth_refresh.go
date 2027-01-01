package agentservice

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/cursorcode"
	"github.com/RapidAI/CodeClaw/corelib/devecocode"
	"github.com/RapidAI/CodeClaw/corelib/googleaiultra"
	"github.com/RapidAI/CodeClaw/corelib/keyedlock"
	"github.com/RapidAI/CodeClaw/corelib/kimicode"
	"github.com/RapidAI/CodeClaw/corelib/lobsterai"
	"github.com/RapidAI/CodeClaw/corelib/minimaxcode"
	"github.com/RapidAI/CodeClaw/corelib/oauth"
	"github.com/RapidAI/CodeClaw/corelib/qoder"
	"github.com/RapidAI/CodeClaw/corelib/trae"
	"github.com/RapidAI/CodeClaw/corelib/workbuddy"
)

// oauthRefreshLocks serializes per-provider OAuth/SSO token refreshes across
// concurrent turns and mid-run 401 retries so single-use rotating refresh
// tokens (MiniMax Code, Kimi Code, Qoder, Trae, etc.) are never double-spent.
var oauthRefreshLocks keyedlock.Table

// refreshProviderTokenForTurn is the test seam for OAuth/SSO token refresh.
var refreshProviderTokenForTurn = refreshAllOAuthProviderToken

func oauthRefreshLock(provider corelib.MaclawLLMProvider) func() {
	key := strings.ToLower(strings.TrimSpace(provider.Name))
	return oauthRefreshLocks.Lock(key)
}

func oauthRefreshLockForPrincipal(p Principal, provider corelib.MaclawLLMProvider) func() {
	key := strings.TrimSpace(p.TenantID) + "\x00" + strings.TrimSpace(p.UserID) + "\x00" + strings.ToLower(strings.TrimSpace(provider.Name))
	return oauthRefreshLocks.Lock(key)
}

func providerNeedsOAuthOrSSORefresh(provider corelib.MaclawLLMProvider) bool {
	if provider.IsHubService {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(provider.AuthType), "sso") {
		return strings.EqualFold(strings.TrimSpace(provider.Name), "CodeGen") && oauth.NeedsRefreshCodeGen(provider)
	}
	return oauth.NeedsRefresh(provider)
}

func providerSupportsOAuthOrSSORefresh(provider corelib.MaclawLLMProvider) bool {
	if provider.IsHubService || strings.TrimSpace(provider.RefreshToken) == "" {
		return false
	}
	authType := strings.TrimSpace(provider.AuthType)
	if strings.EqualFold(authType, "oauth") {
		return true
	}
	return strings.EqualFold(authType, "sso") && strings.EqualFold(strings.TrimSpace(provider.Name), "CodeGen")
}

// refreshAllOAuthProviderToken refreshes ANY OAuth/SSO LLM provider supported
// by MaClaw when its grant is due for refresh. Callers forcing a reactive 401
// refresh pass a probe copy with TokenExpiresAt = 1.
func refreshAllOAuthProviderToken(ctx context.Context, provider corelib.MaclawLLMProvider) (corelib.MaclawLLMProvider, bool, error) {
	if !providerNeedsOAuthOrSSORefresh(provider) {
		return provider, false, nil
	}
	refreshToken := strings.TrimSpace(provider.RefreshToken)
	if refreshToken == "" {
		return provider, false, fmt.Errorf("provider %s oauth token expired but refresh_token is empty, please re-login", strings.TrimSpace(provider.Name))
	}
	if ctx == nil {
		ctx = context.Background()
	}
	llmCfg := corelib.MaclawLLMConfig{ProviderName: provider.Name, URL: provider.URL, AuthType: provider.AuthType}

	// 1. CodeGen SSO
	if strings.EqualFold(strings.TrimSpace(provider.AuthType), "sso") && strings.EqualFold(strings.TrimSpace(provider.Name), "CodeGen") {
		res, err := oauth.RefreshCodeGenTokenCtx(ctx, refreshToken, provider.UserAgent())
		if err != nil {
			return provider, false, err
		}
		return stampRefreshedProvider(oauth.ApplyTokenResult(provider, res)), true, nil
	}
	// 2. Kimi Code
	if kimicode.Matches(llmCfg) {
		tok, err := kimicode.Refresh(ctx, refreshToken, provider.URL)
		if err != nil {
			return provider, false, err
		}
		return stampRefreshedProvider(oauth.ApplyTokenResult(provider, &oauth.TokenResult{
			AccessToken:  tok.AccessToken,
			RefreshToken: tok.RefreshToken,
			ExpiresIn:    tok.ExpiresIn,
		})), true, nil
	}
	// 3. MiniMax Code (国际版 & 国内版)
	if profile, ok := minimaxcode.ProfileFor(provider.Name, provider.URL); ok && minimaxcode.Matches(llmCfg) {
		tok, err := minimaxcode.Refresh(ctx, profile, refreshToken)
		if err != nil {
			return provider, false, err
		}
		return stampRefreshedProvider(oauth.ApplyTokenResult(provider, &oauth.TokenResult{
			AccessToken:  tok.AccessToken,
			RefreshToken: tok.RefreshToken,
			ExpiresIn:    tok.ExpiresIn,
		})), true, nil
	}
	// 4. DevEco Code
	if devecocode.Matches(provider.Name, provider.URL) {
		tok, err := devecocode.Refresh(ctx, refreshToken)
		if err != nil {
			return provider, false, err
		}
		return applyVendorOAuthToken(provider, tok.AccessToken, tok.RefreshToken, tok.ExpiresAt)
	}
	// 5. Google AI Ultra / Gemini Ultra
	if googleaiultra.Matches(provider.Name, provider.Protocol, provider.URL) {
		clientID, clientSecret, _ := googleaiultra.ResolveClientCredentials(provider.OAuthClientID, provider.OAuthClientSecret)
		tok, err := googleaiultra.Refresh(ctx, clientID, clientSecret, refreshToken, "", "")
		if err != nil {
			return provider, false, err
		}
		return stampRefreshedProvider(oauth.ApplyTokenResult(provider, &oauth.TokenResult{
			AccessToken:  tok.AccessToken,
			RefreshToken: tok.RefreshToken,
			ExpiresIn:    tok.ExpiresIn,
		})), true, nil
	}
	// 6. WorkBuddy
	wbProfile, wbOK := workbuddy.ProfileByName(provider.Name)
	if !wbOK {
		wbProfile, wbOK = workbuddy.ProfileByURL(provider.URL)
	}
	if wbOK {
		tok, err := workbuddy.Refresh(ctx, wbProfile, workbuddy.AccountCredential{
			AccessToken:  provider.Key,
			RefreshToken: refreshToken,
			ExpiresAt:    provider.TokenExpiresAt,
		}, nil)
		if err != nil {
			return provider, false, err
		}
		return applyVendorOAuthToken(provider, tok.AccessToken, tok.RefreshToken, tok.ExpiresAt)
	}
	// 7. Cursor
	if cursorcode.IsProviderName(provider.Name) {
		tok, err := cursorcode.Refresh(ctx, refreshToken)
		if err != nil {
			return provider, false, err
		}
		return applyVendorOAuthToken(provider, tok.AccessToken, tok.RefreshToken, tok.ExpiresAt)
	}
	// 8. Qoder
	if profile, ok := qoder.ProfileByName(provider.Name); ok {
		tok, err := qoder.Refresh(ctx, profile, refreshToken, qoder.MachineID())
		if err != nil {
			return provider, false, err
		}
		return applyVendorOAuthToken(provider, tok.AccessToken, tok.RefreshToken, tok.ExpiresAt)
	}
	// 9. Trae
	traeProfile, traeOK := trae.ProfileByName(provider.Name)
	if !traeOK {
		traeProfile, traeOK = trae.ProfileByChatHost(provider.URL)
	}
	if traeOK {
		tok, err := trae.Refresh(ctx, traeProfile, refreshToken, "", "")
		if err != nil {
			return provider, false, err
		}
		if tok == nil {
			return provider, false, fmt.Errorf("provider %s oauth refresh returned empty response", traeProfile.Name)
		}
		return applyVendorOAuthToken(provider, tok.AccessToken, tok.RefreshToken, tok.ExpiresAt)
	}
	// 10. LobsterAI
	if lobsterai.Matches(provider.Name, provider.URL) {
		tok, err := lobsterai.Refresh(ctx, refreshToken, "", "", "")
		if err != nil {
			return provider, false, err
		}
		if tok == nil {
			return provider, false, fmt.Errorf("provider %s oauth refresh returned empty response", lobsterai.Name)
		}
		return applyVendorOAuthToken(provider, tok.AccessToken, tok.RefreshToken, tok.ExpiresAt)
	}
	// 11. xAI-Grok / Anthropic / OpenAI (and any other standard OAuth provider)
	if next, refreshed, err := oauth.RefreshProviderTokenForTurn(ctx, provider); err == nil {
		if refreshed {
			return stampRefreshedProvider(next), true, nil
		}
		return next, false, nil
	} else if strings.EqualFold(strings.TrimSpace(provider.Name), "xAI-Grok") ||
		strings.EqualFold(strings.TrimSpace(provider.Name), "Anthropic") ||
		strings.EqualFold(strings.TrimSpace(provider.Name), "OpenAI") {
		return provider, false, err
	}
	// Fallback for any custom OAuth provider using the standard OAuth2 refresh flow.
	res, err := oauth.RefreshAccessTokenCtx(ctx, oauth.DefaultConfig(), refreshToken)
	if err != nil {
		return provider, false, err
	}
	return stampRefreshedProvider(oauth.ApplyTokenResult(provider, res)), true, nil
}

func applyVendorOAuthToken(provider corelib.MaclawLLMProvider, accessToken, refreshToken string, expiresAt int64) (corelib.MaclawLLMProvider, bool, error) {
	accessToken = strings.TrimSpace(accessToken)
	if accessToken == "" {
		return provider, false, fmt.Errorf("provider %s oauth refresh returned empty access_token", strings.TrimSpace(provider.Name))
	}
	provider.Key = accessToken
	provider.OAuthAccessToken = accessToken
	if rt := strings.TrimSpace(refreshToken); rt != "" {
		provider.RefreshToken = rt
	}
	if expiresAt > 0 {
		provider.TokenExpiresAt = expiresAt
	}
	return stampRefreshedProvider(provider), true, nil
}

func stampRefreshedProvider(provider corelib.MaclawLLMProvider) corelib.MaclawLLMProvider {
	provider.OAuthIssuedAt = time.Now().UnixMilli()
	return provider
}

// RefreshExpiringOAuthProviderTokens refreshes the OAuth/SSO provider rows of
// cfg that are at or past the refresh margin and hands the updated config to
// save. Rows that do not need a refresh are left alone, and a refresh failure
// only logs so the turn proceeds on the token it has.
func RefreshExpiringOAuthProviderTokens(ctx context.Context, cfg corelib.AppConfig, save func(corelib.AppConfig) error) (corelib.AppConfig, error) {
	changed := false
	updated := cfg
	updated.MaclawLLMProviders = append([]corelib.MaclawLLMProvider(nil), cfg.MaclawLLMProviders...)
	for i := range updated.MaclawLLMProviders {
		provider := updated.MaclawLLMProviders[i]
		if !providerNeedsOAuthOrSSORefresh(provider) {
			continue
		}
		unlockRefresh := oauthRefreshLock(provider)
		next, refreshed, refreshErr := refreshProviderTokenForTurn(ctx, provider)
		unlockRefresh()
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

// RefreshTurnOAuthTokens refreshes expiring OAuth/SSO provider rows of this
// principal's config before a turn resolves its role and persists the new
// grant. Inside the per-principal/provider lock it re-reads the latest stored
// row (double-checked locking) so concurrent turns never double-spend a
// single-use rotating refresh token.
func (s *Service) RefreshTurnOAuthTokens(ctx context.Context, p Principal, cfg corelib.AppConfig) (corelib.AppConfig, error) {
	if s == nil || s.store == nil {
		return cfg, nil
	}
	changed := false
	updated := cfg
	updated.MaclawLLMProviders = append([]corelib.MaclawLLMProvider(nil), cfg.MaclawLLMProviders...)
	for i := range updated.MaclawLLMProviders {
		provider := updated.MaclawLLMProviders[i]
		if !providerNeedsOAuthOrSSORefresh(provider) {
			continue
		}
		unlock := oauthRefreshLockForPrincipal(p, provider)
		// Double-check against the persisted store inside the lock so a
		// concurrent turn that just rotated a single-use refresh token is
		// adopted directly instead of re-spending the old refresh token.
		latestRow := provider
		if stored, err := s.getOrLoadRawUserConfig(p.TenantID, p.UserID); err == nil {
			if found, ok := findProviderRowByName(stored.AppConfig.MaclawLLMProviders, provider.Name); ok {
				latestRow = found
			}
		}
		if !providerNeedsOAuthOrSSORefresh(latestRow) {
			unlock()
			if strings.TrimSpace(latestRow.Key) != "" && strings.TrimSpace(latestRow.Key) != strings.TrimSpace(provider.Key) {
				updated.MaclawLLMProviders[i] = latestRow
				changed = true
			}
			continue
		}
		next, refreshed, refreshErr := refreshProviderTokenForTurn(ctx, latestRow)
		if refreshErr != nil {
			unlock()
			log.Printf("[llm-oauth] refresh for %s failed: %v", strings.TrimSpace(latestRow.Name), refreshErr)
			continue
		}
		if refreshed {
			updated.MaclawLLMProviders[i] = next
			changed = true
			if saveErr := s.persistSingleRefreshedOAuthRow(p, next); saveErr != nil {
				unlock()
				log.Printf("[llm-oauth] persist refreshed token for %s failed: %v", strings.TrimSpace(next.Name), saveErr)
				return updated, saveErr
			}
		}
		unlock()
	}
	if !changed {
		return cfg, nil
	}
	return updated, nil
}

// persistSingleRefreshedOAuthRow updates ONLY the refreshed provider row in
// the persisted UserConfig so refreshing one provider can never roll back
// concurrent token rotations on other providers.
func (s *Service) persistSingleRefreshedOAuthRow(p Principal, row corelib.MaclawLLMProvider) error {
	current, err := s.getOrLoadRawUserConfig(p.TenantID, p.UserID)
	if err != nil && err != ErrUserConfigNotFound {
		return err
	}
	base := current.AppConfig
	next := base
	next.MaclawLLMProviders = append([]corelib.MaclawLLMProvider(nil), base.MaclawLLMProviders...)
	replaced := false
	for i := range next.MaclawLLMProviders {
		if strings.EqualFold(strings.TrimSpace(next.MaclawLLMProviders[i].Name), strings.TrimSpace(row.Name)) {
			next.MaclawLLMProviders[i] = row
			replaced = true
			break
		}
	}
	if !replaced {
		next.MaclawLLMProviders = append(next.MaclawLLMProviders, row)
	}
	merged := normalizeLLMConfigForSave(base, mergeSecretPreserving(base, next))
	stored := UserConfig{TenantID: p.TenantID, UserID: p.UserID, AppConfig: merged, UpdatedAt: s.now()}
	if err := s.store.SaveUserConfig(stored); err != nil {
		return err
	}
	return saveUserConfigToFile(s.userConfigPath(p.TenantID, p.UserID), stored)
}

func findProviderRowByName(rows []corelib.MaclawLLMProvider, name string) (corelib.MaclawLLMProvider, bool) {
	target := strings.TrimSpace(name)
	for _, row := range rows {
		if strings.EqualFold(strings.TrimSpace(row.Name), target) {
			return row, true
		}
	}
	return corelib.MaclawLLMProvider{}, false
}

// ReloadOrRefreshLLMAuth recovers an in-flight agent loop whose bearer token
// was rotated or expired mid-run (HTTP 401/403). First it reloads the latest
// persisted UserConfig so tokens already rotated by a sibling turn or pushed
// by the desktop client are adopted immediately without hitting the upstream
// OAuth endpoint. When the persisted key is still unchanged, it acquires the
// per-principal/provider lock, re-checks the store, and executes a forced
// server-side OAuth/SSO refresh for ANY supported OAuth/SSO provider.
func (s *Service) ReloadOrRefreshLLMAuth(ctx context.Context, p Principal, current corelib.MaclawLLMConfig, msgMeta, instMeta map[string]string) (corelib.MaclawLLMConfig, bool) {
	if s == nil || s.store == nil {
		return corelib.MaclawLLMConfig{}, false
	}
	prevKey := strings.TrimSpace(current.Key)
	latest, err := s.getOrLoadRawUserConfig(p.TenantID, p.UserID)
	if err != nil {
		return corelib.MaclawLLMConfig{}, false
	}
	if next, err := resolveTurnLLMConfigWithGroup(latest.AppConfig, msgMeta, instMeta); err == nil {
		if k := strings.TrimSpace(next.Key); k != "" && k != prevKey {
			log.Printf("[llm-oauth] adopted rotated llm credential from store for %s/%s provider=%s", p.TenantID, p.UserID, strings.TrimSpace(next.ProviderName))
			return next, true
		}
	}
	refreshed, didRefresh := s.forceRefreshOAuthProvider(ctx, p, latest.AppConfig, strings.TrimSpace(current.ProviderName), prevKey)
	if !didRefresh {
		return corelib.MaclawLLMConfig{}, false
	}
	if next, err := resolveTurnLLMConfigWithGroup(refreshed, msgMeta, instMeta); err == nil {
		if k := strings.TrimSpace(next.Key); k != "" && k != prevKey {
			log.Printf("[llm-oauth] rotated llm credential via reactive oauth refresh for %s/%s provider=%s", p.TenantID, p.UserID, strings.TrimSpace(next.ProviderName))
			return next, true
		}
	}
	return corelib.MaclawLLMConfig{}, false
}

func (s *Service) forceRefreshOAuthProvider(ctx context.Context, p Principal, cfg corelib.AppConfig, providerName, prevKey string) (corelib.AppConfig, bool) {
	for _, prov := range cfg.MaclawLLMProviders {
		if providerName != "" && !strings.EqualFold(strings.TrimSpace(prov.Name), providerName) {
			continue
		}
		if !providerSupportsOAuthOrSSORefresh(prov) {
			continue
		}
		return s.forceRefreshSingleOAuthProviderLocked(ctx, p, cfg, prov, prevKey)
	}
	return cfg, false
}

func (s *Service) forceRefreshSingleOAuthProviderLocked(ctx context.Context, p Principal, cfg corelib.AppConfig, prov corelib.MaclawLLMProvider, prevKey string) (corelib.AppConfig, bool) {
	unlock := oauthRefreshLockForPrincipal(p, prov)
	defer unlock()
	// Double-check inside the lock: a sibling goroutine may have just
	// rotated this provider's token while we waited for the lock.
	latestCfg := cfg
	latestRow := prov
	if stored, err := s.getOrLoadRawUserConfig(p.TenantID, p.UserID); err == nil {
		latestCfg = stored.AppConfig
		if found, ok := findProviderRowByName(stored.AppConfig.MaclawLLMProviders, prov.Name); ok {
			latestRow = found
			if k := strings.TrimSpace(found.Key); k != "" && k != prevKey {
				return latestCfg, true
			}
		}
	}
	probe := latestRow
	probe.TokenExpiresAt = 1
	next, refreshed, refreshErr := refreshProviderTokenForTurn(ctx, probe)
	if refreshErr != nil {
		log.Printf("[llm-oauth] reactive refresh for %s failed: %v", strings.TrimSpace(latestRow.Name), refreshErr)
		return latestCfg, false
	}
	if !refreshed {
		return latestCfg, false
	}
	if saveErr := s.persistSingleRefreshedOAuthRow(p, next); saveErr != nil {
		log.Printf("[llm-oauth] reactive mid-run oauth refresh for %s/%s persist failed: %v", p.TenantID, p.UserID, saveErr)
	}
	updated := latestCfg
	updated.MaclawLLMProviders = append([]corelib.MaclawLLMProvider(nil), latestCfg.MaclawLLMProviders...)
	for i := range updated.MaclawLLMProviders {
		if strings.EqualFold(strings.TrimSpace(updated.MaclawLLMProviders[i].Name), strings.TrimSpace(next.Name)) {
			updated.MaclawLLMProviders[i] = next
			break
		}
	}
	return updated, true
}

func resolveTurnLLMConfigWithGroup(cfg corelib.AppConfig, msgMeta, instMeta map[string]string) (corelib.MaclawLLMConfig, error) {
	llmCfg, err := ResolveTurnLLMRole(cfg, msgMeta, instMeta)
	if err != nil {
		return corelib.MaclawLLMConfig{}, err
	}
	return applyHubBotLLMServiceGroup(llmCfg, instMeta), nil
}
