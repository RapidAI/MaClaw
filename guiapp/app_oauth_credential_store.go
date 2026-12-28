package guiapp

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
	"github.com/RapidAI/CodeClaw/corelib/kimicode"
	"github.com/RapidAI/CodeClaw/corelib/lobsterai"
	"github.com/RapidAI/CodeClaw/corelib/minimaxcode"
	"github.com/RapidAI/CodeClaw/corelib/oauth"
	"github.com/RapidAI/CodeClaw/corelib/qoder"
	"github.com/RapidAI/CodeClaw/corelib/trae"
	"github.com/RapidAI/CodeClaw/corelib/workbuddy"
)

// ─────────────────────────────────────────────────────────────────────────────
// Credential Store integration — bridging corelib/oauth.CredentialStore
// with the GUI App's provider system.
// ─────────────────────────────────────────────────────────────────────────────

// credentialStoreProviderID maps a MaclawLLMProvider name to the credential
// store's provider ID. This is the single mapping point.
func credentialStoreProviderID(provider corelib.MaclawLLMProvider) string {
	kind := normalizeMaclawLLMAuthTypeKind(provider.AuthType)
	switch {
	case provider.Name == "OpenAI" && kind.IsOAuth():
		return "openai"
	case provider.Name == "Anthropic" && kind.IsOAuth():
		return "anthropic"
	case provider.Name == "GitHub Copilot" && kind.IsOAuth():
		return "github-copilot"
	case provider.Name == "xAI-Grok" && kind.IsOAuth():
		return "xai-grok"
	case cursorcode.IsProviderName(provider.Name) && kind.IsOAuth():
		return cursorcode.StoreID
	case devecocode.IsProviderName(provider.Name) && kind.IsOAuth():
		return devecocode.StoreID
	case googleaiultra.IsProviderName(provider.Name) && kind.IsOAuth():
		return googleaiultra.StoreID
	case kimicode.IsProviderName(provider.Name) && kind.IsOAuth():
		return kimicode.StoreID
	case minimaxcode.IsProviderName(provider.Name) && kind.IsOAuth():
		if profile, ok := minimaxcode.ProfileByName(provider.Name); ok {
			return profile.StoreID
		}
		return ""
	case workbuddy.Matches(corelib.MaclawLLMConfig{ProviderName: provider.Name, URL: provider.URL}) && kind.IsOAuth():
		if profile, ok := workbuddy.ProfileByName(provider.Name); ok {
			return profile.StoreID
		}
		if profile, ok := workbuddy.ProfileByURL(provider.URL); ok {
			return profile.StoreID
		}
		return ""
	case provider.Name == qoder.NameCN && kind.IsOAuth():
		return qoder.StoreCN
	case provider.Name == qoder.NameGlobal && kind.IsOAuth():
		return qoder.StoreGlobal
	case trae.Matches(provider.Name, provider.URL) && kind.IsOAuth():
		if profile, ok := trae.ProfileByName(provider.Name); ok {
			return profile.StoreID
		}
		if profile, ok := trae.ProfileByChatHost(provider.URL); ok {
			return profile.StoreID
		}
		return ""
	case lobsterai.Matches(provider.Name, provider.URL) && kind.IsOAuth():
		return lobsterai.StoreID
	case provider.Name == codegenProviderName && provider.AuthType == "sso":
		return "codegen"
	default:
		return ""
	}
}

// migrateOAuthCredentialsOnStartup migrates OAuth credentials from config.json
// to the independent credential store. Only migrates if credential store
// doesn't already have the credential (idempotent).
func (a *App) migrateOAuthCredentialsOnStartup(config corelib.AppConfig) {
	if a.credentialStore == nil {
		return
	}

	var sources []oauth.MigrationSource
	for _, p := range config.MaclawLLMProviders {
		storeID := credentialStoreProviderID(p)
		if storeID == "" || p.Key == "" {
			continue
		}
		src := oauth.MigrationSource{
			ProviderID:     storeID,
			AccessToken:    p.Key,
			RawAccessToken: p.OAuthAccessToken,
			RefreshToken:   p.RefreshToken,
			ExpiresAt:      p.TokenExpiresAt,
		}
		kind := normalizeMaclawLLMAuthTypeKind(p.AuthType)
		if kind.IsOAuth() {
			src.Type = "oauth"
		} else {
			src.Type = "sso"
		}
		sources = append(sources, src)
	}

	if len(sources) == 0 {
		return
	}
	migrated := oauth.MigrateFromConfig(a.credentialStore, sources)
	if migrated > 0 {
		log.Printf("[credential-store] startup migration: migrated %d credential(s) from config.json", migrated)
	}
}

// ensureOAuthTokenViaStore checks if the current OAuth provider's token needs
// refresh and does so through the CredentialStore (serialized, no config.json
// contention). Falls back to the legacy path if credential store is nil.
//
// This is called from ensureOAuthToken (app_maclaw_llm.go).
func (a *App) ensureOAuthTokenViaStore(provider corelib.MaclawLLMProvider, providerIdx int) error {
	return a.ensureOAuthTokenViaStoreMaybeSyncForceMargin(context.Background(), provider, providerIdx, true, false, oauth.TokenRefreshMargin)
}

func (a *App) ensureOAuthTokenViaStoreWithMargin(ctx context.Context, provider corelib.MaclawLLMProvider, providerIdx int, margin time.Duration) error {
	return a.ensureOAuthTokenViaStoreMaybeSyncForceMargin(ctx, provider, providerIdx, true, false, margin)
}

func (a *App) ensureOAuthTokenViaStoreForced(ctx context.Context, provider corelib.MaclawLLMProvider, providerIdx int) error {
	return a.ensureOAuthTokenViaStoreMaybeSyncForceMargin(ctx, provider, providerIdx, true, true, oauth.TokenRefreshMargin)
}

func (a *App) ensureOAuthTokenViaStoreMaybeSync(provider corelib.MaclawLLMProvider, providerIdx int, syncConfig bool) error {
	return a.ensureOAuthTokenViaStoreMaybeSyncForceMargin(context.Background(), provider, providerIdx, syncConfig, false, oauth.TokenRefreshMargin)
}

func (a *App) ensureOAuthTokenViaStoreMaybeSyncForce(ctx context.Context, provider corelib.MaclawLLMProvider, providerIdx int, syncConfig, force bool) error {
	return a.ensureOAuthTokenViaStoreMaybeSyncForceMargin(ctx, provider, providerIdx, syncConfig, force, oauth.TokenRefreshMargin)
}

type failedOAuthAccessTokenCtxKey struct{}

func withFailedOAuthAccessToken(ctx context.Context, token string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return ctx
	}
	return context.WithValue(ctx, failedOAuthAccessTokenCtxKey{}, token)
}

func failedOAuthAccessTokenFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(failedOAuthAccessTokenCtxKey{}).(string)
	return strings.TrimSpace(v)
}

func (a *App) ensureOAuthTokenViaStoreMaybeSyncForceMargin(ctx context.Context, provider corelib.MaclawLLMProvider, providerIdx int, syncConfig, force bool, margin time.Duration) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if margin <= 0 {
		margin = oauth.TokenRefreshMargin
	}
	storeID := credentialStoreProviderID(provider)
	if storeID == "" || a.credentialStore == nil {
		return nil // not an OAuth provider or store not initialized
	}

	// Track whether sync is needed (avoid IO inside Modify's fn).
	var syncCred *oauth.StoredCredential

	err := a.credentialStore.Modify(storeID, func(old *oauth.StoredCredential) (*oauth.StoredCredential, error) {
		old = completeStoredOAuthCredential(old, provider)
		if old == nil {
			return nil, nil
		}

		if force {
			if failed := failedOAuthAccessTokenFromContext(ctx); failed != "" {
				current := strings.TrimSpace(old.AccessToken)
				if storeID == "github-copilot" && strings.TrimSpace(old.RawAccessToken) != "" {
					current = strings.TrimSpace(old.RawAccessToken)
				} else if storeID == "openai" && provider.IsCodexSubscriptionOAuthProvider() && strings.TrimSpace(old.RawAccessToken) != "" {
					current = strings.TrimSpace(old.RawAccessToken)
				}
				if current != "" && current != failed {
					// Another goroutine already rotated the credential while we
					// waited on Modify's lock; do not spend a single-use refresh
					// token a second time.
					return old, nil
				}
			}
		}

		if !force && !old.IsExpiringWithin(margin) {
			return old, nil
		}
		// GitHub Copilot re-exchanges the long-lived GitHub token stored in
		// AccessToken (and mirrored in RefreshToken); older store rows may
		// have AccessToken populated with RefreshToken blank.
		effectiveRefresh := strings.TrimSpace(old.RefreshToken)
		if storeID == "github-copilot" && effectiveRefresh == "" {
			effectiveRefresh = strings.TrimSpace(old.AccessToken)
		}
		if effectiveRefresh == "" {
			if force && !old.IsExpiringWithin(margin) {
				return old, nil
			}
			return old, fmt.Errorf("refresh_token is empty, please re-login (%s OAuth)", provider.Name)
		}

		// Dispatch refresh based on provider type
		var result *oauth.TokenResult
		var refreshErr error
		switch storeID {
		case "openai":
			cfg := oauth.DefaultConfig()
			result, refreshErr = oauth.RefreshAccessTokenCtx(ctx, cfg, old.RefreshToken)
		case "anthropic":
			result, refreshErr = oauth.RefreshAnthropicTokenCtx(ctx, old.RefreshToken)
		case "github-copilot":
			// GitHub Copilot: the "refresh" is re-exchanging the long-lived GitHub token
			// for a new short-lived Copilot API token.
			githubToken := oauthStoreFirstNonEmpty(old.AccessToken, old.RefreshToken)
			copilotResp, exchangeErr := oauth.ExchangeGitHubTokenForCopilotCtx(ctx, githubToken)
			if exchangeErr != nil {
				return old, fmt.Errorf("copilot token exchange failed: %w", exchangeErr)
			}
			updated := &oauth.StoredCredential{
				Type:           old.Type,
				AccessToken:    githubToken,       // GitHub token (long-lived)
				RawAccessToken: copilotResp.Token, // Copilot API token (short-lived)
				RefreshToken:   githubToken,
				ExpiresAt:      copilotResp.ExpiresAt,
			}
			syncCred = updated
			log.Printf("[credential-store] refreshed %s copilot token (expires_at=%d)", storeID, copilotResp.ExpiresAt)
			return updated, nil
		case "xai-grok":
			result, refreshErr = oauth.RefreshXAIToken(ctx, old.RefreshToken)
		case "codegen":
			result, refreshErr = oauth.RefreshCodeGenTokenCtx(ctx, old.RefreshToken, corelib.CodeGenClientName)
		case qoder.StoreCN, qoder.StoreGlobal:
			edition, found := qoder.ProfileByStoreID(storeID)
			if !found {
				return old, fmt.Errorf("unknown Qoder provider %s", storeID)
			}
			refreshed, refreshErr := qoder.Refresh(ctx, edition, old.RefreshToken, qoder.MachineID())
			if refreshErr != nil {
				return old, fmt.Errorf("token refresh failed: %w", refreshErr)
			}
			updated := &oauth.StoredCredential{
				Type:           old.Type,
				AccessToken:    refreshed.AccessToken,
				RawAccessToken: refreshed.AccessToken,
				// qoder.Refresh never returns an empty refresh token; it falls
				// back to the caller-provided one when the server reuses it.
				RefreshToken: refreshed.RefreshToken,
				ExpiresAt:    refreshed.ExpiresAt,
				UserID:       old.UserID,
				Email:        old.Email,
			}
			syncCred = updated
			log.Printf("[credential-store] refreshed %s token", storeID)
			return updated, nil
		case cursorcode.StoreID:
			refreshed, refreshErr := cursorcode.Refresh(ctx, old.RefreshToken)
			if refreshErr != nil {
				return old, fmt.Errorf("token refresh failed: %w", refreshErr)
			}
			updated := &oauth.StoredCredential{
				Type:           old.Type,
				AccessToken:    refreshed.AccessToken,
				RawAccessToken: refreshed.AccessToken,
				RefreshToken:   refreshed.RefreshToken,
				ExpiresAt:      refreshed.ExpiresAt,
			}
			syncCred = updated
			log.Printf("[credential-store] refreshed %s token", storeID)
			return updated, nil
		case devecocode.StoreID:
			// The saved refresh credential is the DevEco JWT; the server
			// mints a fresh short-lived access token from it.
			refreshed, refreshErr := devecocode.Refresh(ctx, old.RefreshToken)
			if refreshErr != nil {
				return old, fmt.Errorf("token refresh failed: %w", refreshErr)
			}
			updated := &oauth.StoredCredential{
				Type:           old.Type,
				AccessToken:    refreshed.AccessToken,
				RawAccessToken: refreshed.AccessToken,
				RefreshToken:   refreshed.RefreshToken,
				ExpiresAt:      refreshed.ExpiresAt,
				UserID:         old.UserID,
				Email:          old.Email,
			}
			syncCred = updated
			log.Printf("[credential-store] refreshed %s token", storeID)
			return updated, nil
		case googleaiultra.StoreID:
			// The refresh token is bound to the OAuth client that minted it;
			// the client saved at login wins over the provider row.
			clientID, clientSecret := geminiUltraRefreshClient(old, provider)
			refreshed, refreshErr := googleaiultra.Refresh(ctx, clientID, clientSecret, old.RefreshToken, old.DPoPPrivateKey, old.DPoPNonce)
			if refreshErr != nil {
				return old, fmt.Errorf("token refresh failed: %w", refreshErr)
			}
			if strings.TrimSpace(clientID) == "" {
				clientID = strings.TrimSpace(refreshed.ClientID)
			}
			if strings.TrimSpace(clientSecret) == "" {
				clientSecret = strings.TrimSpace(refreshed.ClientSecret)
			}
			scopes := refreshed.Scope
			if strings.TrimSpace(scopes) == "" {
				scopes = old.Scopes
			}
			updated := &oauth.StoredCredential{
				Type:           old.Type,
				AccessToken:    refreshed.AccessToken,
				RawAccessToken: refreshed.AccessToken,
				RefreshToken:   refreshed.RefreshToken,
				ExpiresAt:      time.Now().Unix() + int64(refreshed.ExpiresIn),
				DPoPPrivateKey: old.DPoPPrivateKey,
				DPoPNonce:      refreshed.DPoPNonce,
				ClientID:       clientID,
				ClientSecret:   clientSecret,
				Scopes:         scopes,
			}
			syncCred = updated
			log.Printf("[credential-store] refreshed %s token", storeID)
			return updated, nil
		case kimicode.StoreID:
			refreshed, refreshErr := kimicode.Refresh(ctx, old.RefreshToken, provider.URL)
			if refreshErr != nil {
				return old, fmt.Errorf("token refresh failed: %w", refreshErr)
			}
			result = kimiCodeTokenResult(refreshed)
		case minimaxcode.StoreIDCN, minimaxcode.StoreIDGlobal:
			profile, found := minimaxcode.ProfileByStoreID(storeID)
			if !found {
				return old, fmt.Errorf("unknown MiniMax Code provider %s", storeID)
			}
			refreshed, refreshErr := minimaxcode.Refresh(ctx, profile, old.RefreshToken)
			if refreshErr != nil {
				return old, fmt.Errorf("token refresh failed: %w", refreshErr)
			}
			result = minimaxCodeTokenResult(refreshed)
		case workbuddy.StoreChina, workbuddy.StoreGlobal:
			profile, found := workbuddy.ProfileByStoreID(storeID)
			if !found {
				return old, fmt.Errorf("unknown WorkBuddy provider %s", storeID)
			}
			refreshed, refreshErr := workbuddy.Refresh(ctx, profile, workbuddy.AccountCredential{
				AccessToken:  old.AccessToken,
				RefreshToken: old.RefreshToken,
				ExpiresAt:    old.ExpiresAt,
				Domain:       old.Domain,
				UserID:       old.UserID,
				EnterpriseID: old.EnterpriseID,
			}, llmOrEnvProxy)
			if refreshErr != nil {
				return old, fmt.Errorf("token refresh failed: %w", refreshErr)
			}
			updated := &oauth.StoredCredential{
				Type:           old.Type,
				AccessToken:    refreshed.AccessToken,
				RawAccessToken: refreshed.AccessToken,
				RefreshToken:   refreshed.RefreshToken,
				ExpiresAt:      refreshed.ExpiresAt,
				UserID:         old.UserID,
				EnterpriseID:   old.EnterpriseID,
				Domain:         old.Domain,
				Email:          old.Email,
			}
			if refreshed.Domain != "" {
				updated.Domain = refreshed.Domain
			}
			if refreshed.RefreshToken == "" {
				updated.RefreshToken = old.RefreshToken
			}
			syncCred = updated
			log.Printf("[credential-store] refreshed %s token", storeID)
			return updated, nil
		case trae.StoreCN, trae.StoreGlobal:
			edition, found := trae.ProfileByStoreID(storeID)
			if !found {
				return old, fmt.Errorf("unknown Trae provider %s", storeID)
			}
			refreshed, refreshErr := trae.Refresh(ctx, edition, old.RefreshToken, old.MachineID, old.DeviceID)
			if refreshErr != nil {
				return old, fmt.Errorf("token refresh failed: %w", refreshErr)
			}
			updated := &oauth.StoredCredential{
				Type:           old.Type,
				AccessToken:    refreshed.AccessToken,
				RawAccessToken: refreshed.AccessToken,
				// trae.Refresh keeps the caller-provided refresh token when the
				// server reuses it; persist both new values otherwise.
				RefreshToken: refreshed.RefreshToken,
				ExpiresAt:    refreshed.ExpiresAt,
				UserID:       oauthStoreFirstNonEmpty(refreshed.UserID, old.UserID),
				Email:        oauthStoreFirstNonEmpty(refreshed.DisplayName, old.Email),
				EnterpriseID: oauthStoreFirstNonEmpty(refreshed.EnterpriseID, old.EnterpriseID),
				// The device pair never rotates: it anchors the token family.
				MachineID: oauthStoreFirstNonEmpty(refreshed.MachineID, old.MachineID),
				DeviceID:  oauthStoreFirstNonEmpty(refreshed.DeviceID, old.DeviceID),
			}
			syncCred = updated
			log.Printf("[credential-store] refreshed %s token", storeID)
			return updated, nil
		case lobsterai.StoreID:
			refreshed, refreshErr := lobsterai.Refresh(ctx, old.RefreshToken, old.UUID, old.FirstKeyfrom, old.UserID)
			if refreshErr != nil {
				return old, fmt.Errorf("token refresh failed: %w", refreshErr)
			}
			updated := &oauth.StoredCredential{
				Type:           old.Type,
				AccessToken:    refreshed.AccessToken,
				RawAccessToken: refreshed.AccessToken,
				RefreshToken:   refreshed.RefreshToken,
				ExpiresAt:      refreshed.ExpiresAt,
				UserID:         oauthStoreFirstNonEmpty(refreshed.UserID, old.UserID),
				Email:          oauthStoreFirstNonEmpty(refreshed.Nickname, old.Email),
				UUID:           oauthStoreFirstNonEmpty(refreshed.UUID, old.UUID),
				FirstKeyfrom:   oauthStoreFirstNonEmpty(refreshed.FirstKeyfrom, old.FirstKeyfrom),
			}
			syncCred = updated
			log.Printf("[credential-store] refreshed %s token", storeID)
			return updated, nil
		default:
			return old, fmt.Errorf("unknown OAuth provider for refresh: %s", storeID)
		}

		if refreshErr != nil {
			return old, fmt.Errorf("token refresh failed: %w", refreshErr)
		}

		// Build updated credential
		updated := &oauth.StoredCredential{
			Type:           old.Type,
			AccessToken:    result.AccessToken,
			RawAccessToken: result.RawAccessToken,
			RefreshToken:   old.RefreshToken, // preserve old if new is empty
			ExpiresAt:      oauth.ResolveTokenExpiresAt(result),
		}
		if result.RefreshToken != "" {
			updated.RefreshToken = result.RefreshToken
		}
		if minimaxcode.IsStoreID(storeID) {
			updated.IssuedAt = nextMiniMaxGrantIssuedAt()
		}
		syncCred = updated
		log.Printf("[credential-store] refreshed %s token (expires_in=%d)", storeID, result.ExpiresIn)
		return updated, nil
	})

	// Sync back to config.json OUTSIDE of Modify (no lock nesting risk).
	// Test & Save skips this dual-write so it can keep the original provider
	// revision and persist the refreshed secret itself after a successful probe.
	if err == nil && syncCred != nil && syncConfig {
		a.syncCredentialToConfig(provider.Name, syncCred, providerIdx)
	}
	// A rotated Kimi Code pair must reach cloud instances before their pushed
	// token lapses; the delivery loop owns the push.
	if err == nil && syncCred != nil && storeID == kimicode.StoreID {
		a.kickCloudKimiTokenSync()
	}
	if err == nil && syncCred != nil && minimaxcode.IsStoreID(storeID) {
		a.kickCloudMiniMaxTokenSync()
	}
	// Any rotated OAuth grant may need to reach the owner's MBot config; the
	// loop re-saves the bot model settings only when a custom role actually
	// references the provider.
	if err == nil && syncCred != nil {
		a.kickDesktopBotOAuthSync()
	}
	return err
}

// oauthStoreFirstNonEmpty returns the first trimmed-non-empty value.
func oauthStoreFirstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// completeStoredOAuthCredential fills blank store fields from the provider
// snapshot. Test & Save hydrates the candidate from config first; an older
// store row that kept only an expired access token must still be able to use
// the config refresh token.
func completeStoredOAuthCredential(cred *oauth.StoredCredential, provider corelib.MaclawLLMProvider) *oauth.StoredCredential {
	existed := cred != nil
	if cred == nil {
		if strings.TrimSpace(provider.Key) == "" &&
			strings.TrimSpace(provider.OAuthAccessToken) == "" &&
			strings.TrimSpace(provider.RefreshToken) == "" {
			return nil
		}
		cred = &oauth.StoredCredential{Type: "oauth"}
	} else {
		copied := *cred
		cred = &copied
		if cred.Type == "" {
			cred.Type = "oauth"
		}
	}
	// A newer MiniMax Code login may already be in the provider record when
	// the credential file still holds the previous refresh token. Copy the
	// whole grant, including an empty refresh, so the next request does not
	// spend the token this login replaced.
	if existed && minimaxConfigGrantWins(provider, cred) {
		cred.AccessToken = strings.TrimSpace(provider.Key)
		cred.RawAccessToken = strings.TrimSpace(provider.OAuthAccessToken)
		cred.RefreshToken = strings.TrimSpace(provider.RefreshToken)
		cred.ExpiresAt = provider.TokenExpiresAt
		cred.IssuedAt = provider.OAuthIssuedAt
		return cred
	}
	if cred.AccessToken == "" {
		cred.AccessToken = strings.TrimSpace(provider.Key)
	}
	if cred.RawAccessToken == "" {
		cred.RawAccessToken = strings.TrimSpace(provider.OAuthAccessToken)
	}
	if cred.RefreshToken == "" {
		cred.RefreshToken = strings.TrimSpace(provider.RefreshToken)
	}
	// A stored ExpiresAt of 0 means "no expiry info" and is treated as valid.
	// Do not copy a stale config expiry onto an existing row; that would force
	// a refresh/re-login of a token the store still considers usable.
	if !existed && cred.ExpiresAt == 0 {
		cred.ExpiresAt = provider.TokenExpiresAt
	}
	return cred
}

// applyStoredOAuthCredential copies the credential-store secret onto a provider
// snapshot using the same field mapping as syncCredentialToConfig, so a later
// save writes the token the probe materialized rather than a stale config copy.
func (a *App) applyStoredOAuthCredential(provider corelib.MaclawLLMProvider) corelib.MaclawLLMProvider {
	storeID := credentialStoreProviderID(provider)
	if storeID == "" || a.credentialStore == nil {
		return provider
	}
	cred, err := a.credentialStore.Read(storeID)
	if err != nil || cred == nil {
		return provider
	}
	if minimaxConfigGrantWins(provider, cred) {
		return provider
	}
	if cred.AccessToken != "" {
		provider.Key = cred.AccessToken
	}
	if cred.RawAccessToken != "" {
		provider.OAuthAccessToken = cred.RawAccessToken
	}
	if cred.RefreshToken != "" {
		provider.RefreshToken = cred.RefreshToken
	}
	if cred.ExpiresAt != 0 {
		provider.TokenExpiresAt = cred.ExpiresAt
	}
	return provider
}

// syncCredentialToConfig writes the refreshed credential back to config.json
// for backward compatibility with TUI which still reads from config.json.
// This is a "dual write" during the migration period.
func (a *App) syncCredentialToConfig(providerName string, cred *oauth.StoredCredential, providerIdx int) {
	data := a.GetMaclawLLMProviders()
	if providerIdx >= len(data.Providers) {
		return
	}
	p := data.Providers[providerIdx]
	if p.Name != providerName {
		// Index shifted, find by name
		for i, pp := range data.Providers {
			if pp.Name == providerName && (normalizeMaclawLLMAuthTypeKind(pp.AuthType).IsOAuth() || pp.AuthType == "sso") {
				providerIdx = i
				p = pp
				break
			}
		}
	}
	p.Key = cred.AccessToken
	p.OAuthAccessToken = cred.RawAccessToken
	if cred.RefreshToken != "" {
		p.RefreshToken = cred.RefreshToken
	}
	p.TokenExpiresAt = cred.ExpiresAt
	if cred.IssuedAt != 0 {
		p.OAuthIssuedAt = cred.IssuedAt
	}
	data.Providers[providerIdx] = p
	if err := a.SaveMaclawLLMProviders(data.Providers, data.Current); err != nil {
		log.Printf("[credential-store] sync to config.json failed: %v", err)
	}
}

// resolveProviderKeyFromStore reads the access token from the credential store.
// Falls back to the provider's Key field if store has no entry.
func (a *App) resolveProviderKeyFromStore(provider corelib.MaclawLLMProvider) string {
	legacyCodexJWT := func() string {
		return provider.CodexSubscriptionOAuthToken()
	}
	if a.credentialStore == nil {
		if token := legacyCodexJWT(); token != "" {
			return token
		}
		return provider.Key
	}
	storeID := credentialStoreProviderID(provider)
	if storeID == "" {
		return provider.Key
	}

	// GitHub Copilot special handling: API calls use the short-lived Copilot token
	if storeID == "github-copilot" {
		if key := a.resolveGitHubCopilotKey(); key != "" {
			return key
		}
		return provider.Key
	}

	cred, err := a.credentialStore.Read(storeID)
	if err != nil || cred == nil {
		if token := legacyCodexJWT(); token != "" {
			return token
		}
		return provider.Key // fallback
	}
	if minimaxConfigGrantWins(provider, cred) {
		return strings.TrimSpace(provider.Key)
	}
	if storeID == "openai" && provider.IsCodexSubscriptionOAuthProvider() && cred.RawAccessToken != "" {
		// Older versions stored an exchanged sk- key in AccessToken. The ChatGPT
		// Codex backend requires the OAuth JWT retained in RawAccessToken.
		return cred.RawAccessToken
	}
	if storeID == "openai" && provider.IsCodexSubscriptionOAuthProvider() && strings.HasPrefix(cred.AccessToken, "sk-") {
		if token := legacyCodexJWT(); token != "" {
			return token
		}
	}
	return cred.AccessToken
}

// saveOAuthResultToStore saves a fresh OAuth login result to the credential store
// and syncs back to config.json for backward compatibility.
func (a *App) saveOAuthResultToStore(providerName string, result *oauth.TokenResult) {
	if a.credentialStore == nil {
		return
	}
	storeID := ""
	switch providerName {
	case "OpenAI":
		storeID = "openai"
	case "Anthropic":
		storeID = "anthropic"
	case "GitHub Copilot":
		storeID = "github-copilot"
	case "xAI-Grok":
		storeID = "xai-grok"
	case kimicode.Name:
		storeID = kimicode.StoreID
	case devecocode.Name:
		storeID = devecocode.StoreID
	case googleaiultra.Name:
		storeID = googleaiultra.StoreID
	case codegenProviderName:
		storeID = "codegen"
	default:
		return
	}

	cred := &oauth.StoredCredential{
		Type:           "oauth",
		AccessToken:    result.AccessToken,
		RawAccessToken: result.RawAccessToken,
		RefreshToken:   result.RefreshToken,
		ExpiresAt:      time.Now().Unix() + int64(result.ExpiresIn),
	}
	if err := a.credentialStore.Modify(storeID, func(_ *oauth.StoredCredential) (*oauth.StoredCredential, error) {
		return cred, nil
	}); err != nil {
		log.Printf("[credential-store] save %s OAuth result failed: %v", storeID, err)
	}
}
