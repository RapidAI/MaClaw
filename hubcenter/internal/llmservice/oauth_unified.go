package llmservice

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/llmpool"
	"github.com/RapidAI/CodeClaw/corelib/providerauth"
)

var unifiedOAuthServiceRef struct {
	mu  sync.RWMutex
	svc *Service
}

func bindUnifiedOAuthService(s *Service) {
	if s == nil {
		return
	}
	unifiedOAuthServiceRef.mu.Lock()
	unifiedOAuthServiceRef.svc = s
	unifiedOAuthServiceRef.mu.Unlock()
}

func currentUnifiedOAuthService() *Service {
	unifiedOAuthServiceRef.mu.RLock()
	defer unifiedOAuthServiceRef.mu.RUnlock()
	return unifiedOAuthServiceRef.svc
}

func refreshUnifiedOAuthProvider(ctx context.Context, provider *llmpool.ProviderConfig) (*llmpool.ProviderConfig, bool) {
	if provider == nil || !isUnifiedOAuthKind(provider.AuthKind) {
		return provider, false
	}
	svc := currentUnifiedOAuthService()
	if svc == nil {
		return provider, false
	}
	updated, rotated, err := svc.RefreshProviderToken(ctx, provider.ID, false, "")
	if err != nil || updated == nil {
		return provider, false
	}
	return updated, rotated
}

func forceRefreshUnifiedOAuthProvider(ctx context.Context, provider *llmpool.ProviderConfig) (*llmpool.ProviderConfig, bool) {
	if provider == nil || !isUnifiedOAuthKind(provider.AuthKind) {
		return provider, false
	}
	svc := currentUnifiedOAuthService()
	if svc == nil {
		return provider, false
	}
	failedToken := ""
	if cred := ProviderToCredential(*provider); cred != nil {
		failedToken = cred.EffectiveAccessToken()
	}
	updated, rotated, err := svc.RefreshProviderToken(ctx, provider.ID, true, failedToken)
	if err != nil || updated == nil {
		return provider, false
	}
	return updated, rotated
}

func prepareUnifiedOAuthStream(ctx context.Context, baseClient *http.Client, provider *llmpool.ProviderConfig, _ string) (*http.Client, *llmpool.ProviderConfig, func(*http.Request)) {
	if provider == nil || !isUnifiedOAuthKind(provider.AuthKind) {
		return baseClient, provider, nil
	}
	refreshed, _ := refreshUnifiedOAuthProvider(ctx, provider)
	if refreshed != nil {
		provider = refreshed
	}
	cred := ProviderToCredential(*provider)
	if cred == nil {
		return baseClient, provider, nil
	}
	client := providerauth.PrepareHTTPClient(baseClient, *cred, provider.APIURL)
	proto := provider.Protocol
	c := *cred
	return client, provider, func(req *http.Request) {
		providerauth.ApplyAuthHeaders(req, c, proto)
	}
}

func (s *Service) initOAuthSupport() {
	if s == nil {
		return
	}
	s.oauthOnce.Do(func() {
		s.oauthLogins = providerauth.NewLoginManager()
		s.oauthGuard = &providerauth.RefreshGuard{}
	})
}

func (s *Service) oauthLoginManager() *providerauth.LoginManager {
	if s == nil {
		return nil
	}
	s.initOAuthSupport()
	return s.oauthLogins
}

func (s *Service) oauthRefreshGuard() *providerauth.RefreshGuard {
	if s == nil {
		return nil
	}
	s.initOAuthSupport()
	return s.oauthGuard
}

// StartOAuthLogin starts a unified OAuth / account-login session for any
// provider supported by corelib/providerauth.
func (s *Service) StartOAuthLogin(ctx context.Context, req providerauth.StartLoginRequest) (providerauth.LoginSessionView, error) {
	if s == nil {
		return providerauth.LoginSessionView{}, fmt.Errorf("llm service unavailable")
	}
	return s.oauthLoginManager().Start(ctx, req)
}

// OAuthLoginStatus returns the status of a unified login session.
func (s *Service) OAuthLoginStatus(sessionID string) (providerauth.LoginSessionView, error) {
	if s == nil {
		return providerauth.LoginSessionView{}, fmt.Errorf("llm service unavailable")
	}
	return s.oauthLoginManager().Status(sessionID)
}

// SubmitOAuthLoginCode submits a copy-pasted authorization code or callback URL.
func (s *Service) SubmitOAuthLoginCode(ctx context.Context, sessionID, rawInput string) (providerauth.LoginSessionView, error) {
	if s == nil {
		return providerauth.LoginSessionView{}, fmt.Errorf("llm service unavailable")
	}
	return s.oauthLoginManager().SubmitCode(ctx, sessionID, rawInput)
}

// CancelOAuthLogin cancels an in-progress unified login session.
func (s *Service) CancelOAuthLogin(sessionID string) {
	if s == nil {
		return
	}
	s.oauthLoginManager().Cancel(sessionID)
}

// ForgetOAuthLogin removes a completed login session after persistence.
func (s *Service) ForgetOAuthLogin(sessionID string) {
	if s == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	s.oauthLoginManager().Forget(sessionID)
}

// isUnifiedOAuthKind reports whether authKind is one of the unified OAuth kinds
// stored in the generic OAuth* fields of llmpool.ProviderConfig.
func isUnifiedOAuthKind(kind string) bool {
	switch providerauth.NormalizeAuthKind(kind) {
	case providerauth.AuthKindOpenAIOAuth,
		providerauth.AuthKindAnthropicOAuth,
		providerauth.AuthKindGitHubCopilot,
		providerauth.AuthKindXAIGrok,
		providerauth.AuthKindKimiCode,
		providerauth.AuthKindMiniMaxCode,
		providerauth.AuthKindDevEcoCode,
		providerauth.AuthKindGeminiUltra,
		providerauth.AuthKindDevin,
		providerauth.AuthKindZhipu:
		return true
	default:
		return false
	}
}

// ApplyOAuthLogin populates provider fields from a completed unified OAuth
// login session (OAuthSessionID) or validates manually entered OAuth tokens.
// It also supports WorkBuddy/Qoder/Trae/LobsterAI when started through the
// unified /oauth/login endpoint.
func (s *Service) ApplyOAuthLogin(provider *llmpool.ProviderConfig, requireOnCreate bool) error {
	if provider == nil {
		return nil
	}
	sessionID := strings.TrimSpace(provider.OAuthSessionID)
	kind := providerauth.NormalizeAuthKind(provider.AuthKind)

	if sessionID != "" {
		completed, err := s.oauthLoginManager().PeekCredential(sessionID)
		if err != nil {
			return err
		}
		if kind == providerauth.AuthKindAPIKey {
			kind = providerauth.NormalizeAuthKind(completed.Credential.AuthKind)
		}
		provider.AuthKind = kind
		ApplyCredentialToProvider(provider, completed.Credential)
		if strings.TrimSpace(provider.APIURL) == "" {
			provider.APIURL = strings.TrimSpace(completed.BaseURL)
		}
		if strings.TrimSpace(provider.Protocol) == "" {
			provider.Protocol = strings.TrimSpace(completed.Protocol)
		}
		if strings.TrimSpace(provider.WireAPI) == "" {
			provider.WireAPI = strings.TrimSpace(completed.WireAPI)
		}
		if len(provider.Models) == 0 && len(completed.Models) > 0 {
			provider.Models = append([]string(nil), completed.Models...)
		} else if len(provider.Models) == 0 && strings.TrimSpace(completed.DefaultModel) != "" {
			provider.Models = []string{completed.DefaultModel}
		}
		provider.OAuthSessionID = ""
		return nil
	}

	if !isUnifiedOAuthKind(kind) {
		return nil
	}
	provider.AuthKind = kind
	if preset, ok := providerauth.FindPreset("", kind, provider.OAuthEdition); ok {
		if strings.TrimSpace(provider.APIURL) == "" {
			provider.APIURL = preset.DefaultURL
		}
		if strings.TrimSpace(provider.Protocol) == "" {
			provider.Protocol = preset.Protocol
		}
		if strings.TrimSpace(provider.WireAPI) == "" && preset.WireAPI != "" {
			provider.WireAPI = preset.WireAPI
		}
	}
	// Support manual token entry: GitHub Copilot allows pasting token into APIKey.
	if kind == providerauth.AuthKindGitHubCopilot && strings.TrimSpace(provider.OAuthRefreshToken) == "" && strings.TrimSpace(provider.APIKey) != "" {
		provider.OAuthRefreshToken = strings.TrimSpace(provider.APIKey)
	}
	if requireOnCreate && strings.TrimSpace(provider.APIKey) == "" && strings.TrimSpace(provider.OAuthRefreshToken) == "" {
		return fmt.Errorf("oauth provider %s requires login or manual token", kind)
	}
	return nil
}

// ProviderToCredential extracts a providerauth.Credential from any OAuth-enabled
// llmpool.ProviderConfig (including legacy WorkBuddy/Qoder/Trae/LobsterAI rows).
func ProviderToCredential(p llmpool.ProviderConfig) *providerauth.Credential {
	kind := providerauth.NormalizeAuthKind(p.AuthKind)
	if !providerauth.IsOAuthKind(kind) {
		return nil
	}
	switch kind {
	case providerauth.AuthKindWorkBuddy:
		return &providerauth.Credential{
			AuthKind:       kind,
			Edition:        p.WorkBuddyEdition,
			AccessToken:    p.APIKey,
			RawAccessToken: p.APIKey,
			RefreshToken:   p.WorkBuddyRefreshToken,
			ExpiresAt:      p.WorkBuddyExpiresAt,
			UserID:         p.WorkBuddyUserID,
			EnterpriseID:   p.WorkBuddyEnterpriseID,
			Domain:         p.WorkBuddyDomain,
		}
	case providerauth.AuthKindQoder:
		return &providerauth.Credential{
			AuthKind:       kind,
			Edition:        p.QoderEdition,
			AccessToken:    p.APIKey,
			RawAccessToken: p.APIKey,
			RefreshToken:   p.QoderRefreshToken,
			ExpiresAt:      p.QoderExpiresAt,
			UserID:         p.QoderUserID,
			MachineID:      p.QoderMachineID,
		}
	case providerauth.AuthKindTrae:
		return &providerauth.Credential{
			AuthKind:       kind,
			Edition:        p.TraeEdition,
			AccessToken:    p.APIKey,
			RawAccessToken: p.APIKey,
			RefreshToken:   p.TraeRefreshToken,
			ExpiresAt:      p.TraeExpiresAt,
			UserID:         p.TraeUserID,
			MachineID:      p.TraeMachineID,
			DeviceID:       p.TraeDeviceID,
		}
	case providerauth.AuthKindLobsterAI:
		return &providerauth.Credential{
			AuthKind:       kind,
			AccessToken:    p.APIKey,
			RawAccessToken: p.APIKey,
			RefreshToken:   p.LobsterAIRefreshToken,
			ExpiresAt:      p.LobsterAIExpiresAt,
			UserID:         p.LobsterAIUserID,
			SessionUUID:    p.LobsterAISessionUUID,
			FirstKeyfrom:   p.LobsterAIFirstKeyfrom,
		}
	default:
		return &providerauth.Credential{
			AuthKind:       kind,
			Edition:        p.OAuthEdition,
			AccessToken:    p.APIKey,
			RawAccessToken: p.OAuthRawAccessToken,
			RefreshToken:   p.OAuthRefreshToken,
			ExpiresAt:      p.OAuthExpiresAt,
			UserID:         p.OAuthUserID,
			EnterpriseID:   p.OAuthEnterpriseID,
			Domain:         p.OAuthDomain,
			MachineID:      p.OAuthMachineID,
			DeviceID:       p.OAuthDeviceID,
			SessionUUID:    p.OAuthSessionUUID,
			FirstKeyfrom:   p.OAuthFirstKeyfrom,
			DPoPPrivateKey: p.OAuthDPoPPrivateKey,
			DPoPNonce:      p.OAuthDPoPNonce,
			ClientID:       p.OAuthClientID,
			ClientSecret:   p.OAuthClientSecret,
			Email:          p.OAuthEmail,
		}
	}
}

// ApplyCredentialToProvider writes a rotated or newly obtained Credential back
// onto llmpool.ProviderConfig.
func ApplyCredentialToProvider(p *llmpool.ProviderConfig, cred providerauth.Credential) {
	if p == nil {
		return
	}
	kind := providerauth.NormalizeAuthKind(cred.AuthKind)
	p.AuthKind = kind
	switch kind {
	case providerauth.AuthKindWorkBuddy:
		p.APIKey = cred.EffectiveAccessToken()
		p.WorkBuddyEdition = cred.Edition
		p.WorkBuddyRefreshToken = cred.RefreshToken
		p.WorkBuddyExpiresAt = cred.ExpiresAt
		p.WorkBuddyUserID = cred.UserID
		p.WorkBuddyEnterpriseID = cred.EnterpriseID
		p.WorkBuddyDomain = cred.Domain
	case providerauth.AuthKindQoder:
		p.APIKey = cred.EffectiveAccessToken()
		p.QoderEdition = cred.Edition
		p.QoderRefreshToken = cred.RefreshToken
		p.QoderExpiresAt = cred.ExpiresAt
		p.QoderUserID = cred.UserID
		p.QoderMachineID = cred.MachineID
	case providerauth.AuthKindTrae:
		p.APIKey = cred.EffectiveAccessToken()
		p.TraeEdition = cred.Edition
		p.TraeRefreshToken = cred.RefreshToken
		p.TraeExpiresAt = cred.ExpiresAt
		p.TraeUserID = cred.UserID
		p.TraeMachineID = cred.MachineID
		p.TraeDeviceID = cred.DeviceID
	case providerauth.AuthKindLobsterAI:
		p.APIKey = cred.EffectiveAccessToken()
		p.LobsterAIRefreshToken = cred.RefreshToken
		p.LobsterAIExpiresAt = cred.ExpiresAt
		p.LobsterAIUserID = cred.UserID
		p.LobsterAISessionUUID = cred.SessionUUID
		p.LobsterAIFirstKeyfrom = cred.FirstKeyfrom
	default:
		p.APIKey = cred.EffectiveAccessToken()
		p.OAuthEdition = cred.Edition
		p.OAuthRawAccessToken = cred.RawAccessToken
		p.OAuthRefreshToken = cred.RefreshToken
		p.OAuthExpiresAt = cred.ExpiresAt
		p.OAuthUserID = cred.UserID
		p.OAuthEnterpriseID = cred.EnterpriseID
		p.OAuthDomain = cred.Domain
		p.OAuthMachineID = cred.MachineID
		p.OAuthDeviceID = cred.DeviceID
		p.OAuthSessionUUID = cred.SessionUUID
		p.OAuthFirstKeyfrom = cred.FirstKeyfrom
		p.OAuthDPoPPrivateKey = cred.DPoPPrivateKey
		p.OAuthDPoPNonce = cred.DPoPNonce
		p.OAuthClientID = cred.ClientID
		p.OAuthClientSecret = cred.ClientSecret
		p.OAuthEmail = cred.Email
	}
}

// RefreshProviderToken refreshes a single OAuth provider in HubCenter's
// registry (serialized per provider ID) and persists rotated credentials.
func (s *Service) RefreshProviderToken(
	ctx context.Context,
	providerID string,
	force bool,
	failedAccessToken string,
) (*llmpool.ProviderConfig, bool, error) {
	if s == nil {
		return nil, false, fmt.Errorf("llm service unavailable")
	}
	providerID = strings.TrimSpace(providerID)
	existing, err := s.GetProvider(ctx, providerID)
	if err != nil {
		return nil, false, err
	}
	if existing == nil {
		return nil, false, ErrProviderNotFound
	}
	cred := ProviderToCredential(*existing)
	if cred == nil || !cred.HasRefreshMaterial() {
		return existing, false, nil
	}
	if !force && !cred.NeedsRefresh(time.Now()) {
		return existing, false, nil
	}
	updatedCred, rotated, err := s.oauthRefreshGuard().EnsureFresh(
		ctx,
		providerID,
		existing.APIURL,
		force,
		failedAccessToken,
		func(c context.Context) (*providerauth.Credential, error) {
			cur, loadErr := s.GetProvider(c, providerID)
			if loadErr != nil {
				return nil, loadErr
			}
			if cur == nil {
				return nil, ErrProviderNotFound
			}
			return ProviderToCredential(*cur), nil
		},
		func(c context.Context, rotatedCred providerauth.Credential) error {
			return s.persistProviderOAuthCredential(c, providerID, rotatedCred)
		},
	)
	if err != nil {
		return existing, false, err
	}
	cp := *existing
	if updatedCred != nil {
		ApplyCredentialToProvider(&cp, *updatedCred)
	}
	return &cp, rotated, nil
}

func (s *Service) persistProviderOAuthCredential(ctx context.Context, providerID string, cred providerauth.Credential) error {
	unlock := s.lockRegistryWrite()
	defer unlock()
	snap, err := s.loadRegistryFromStore(ctx)
	if err != nil {
		return err
	}
	reg := snap.reg
	if reg == nil {
		return ErrProviderNotFound
	}
	found := false
	for i := range reg.Providers {
		if reg.Providers[i].ID == providerID {
			ApplyCredentialToProvider(&reg.Providers[i], cred)
			found = true
			break
		}
	}
	if !found {
		return ErrProviderNotFound
	}
	return s.persistRegistry(ctx, reg)
}

// StartOAuthKeepAlive launches HubCenter's background OAuth keep-alive daemon
// that proactively refreshes expiring OAuth providers every 2 minutes.
func (s *Service) StartOAuthKeepAlive(ctx context.Context) {
	if s == nil {
		return
	}
	bindUnifiedOAuthService(s)
	if testing.Testing() {
		return
	}
	s.oauthKeepAlive.Do(func() {
		runner := providerauth.NewKeepAliveRunner("hubcenter-llm", s.oauthRefreshGuard())
		runner.ListTargets = func(c context.Context) ([]providerauth.KeepAliveTarget, error) {
			reg, err := s.LoadRegistry(c)
			if err != nil || reg == nil {
				return nil, err
			}
			var targets []providerauth.KeepAliveTarget
			for _, p := range reg.Providers {
				cred := ProviderToCredential(p)
				if cred == nil || !cred.HasRefreshMaterial() {
					continue
				}
				targets = append(targets, providerauth.KeepAliveTarget{
					Key:        p.ID,
					BaseURL:    p.APIURL,
					Credential: *cred,
				})
			}
			return targets, nil
		}
		runner.Load = func(c context.Context, key string) (*providerauth.Credential, error) {
			p, err := s.GetProvider(c, key)
			if err != nil || p == nil {
				return nil, err
			}
			return ProviderToCredential(*p), nil
		}
		runner.Save = func(c context.Context, key string, updated providerauth.Credential) error {
			return s.persistProviderOAuthCredential(c, key, updated)
		}
		runner.Start(ctx)
	})
}
