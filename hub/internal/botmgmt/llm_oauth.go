package botmgmt

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/providerauth"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

// ResolvedTenantLLMProvider is the runtime upstream target resolved by Hub for
// a tenant's MBot provider, with fresh OAuth credentials ready for forwarding.
type ResolvedTenantLLMProvider struct {
	ID       string
	Name     string
	Protocol string
	WireAPI  string
	URL      string
	Model    string
	Key      string
	AuthKind string
	Edition  string
	Auth     *providerauth.Credential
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

// StartLLMLogin begins an OAuth / account-login session for adding or updating
// a tenant MBot LLM provider.
func (s *Service) StartLLMLogin(ctx context.Context, req providerauth.StartLoginRequest) (providerauth.LoginSessionView, error) {
	if s == nil {
		return providerauth.LoginSessionView{}, ErrSettingsUnavailable
	}
	return s.oauthLoginManager().Start(ctx, req)
}

// GetLLMLoginStatus returns the current status of an in-progress login session.
func (s *Service) GetLLMLoginStatus(sessionID string) (providerauth.LoginSessionView, error) {
	if s == nil {
		return providerauth.LoginSessionView{}, ErrSettingsUnavailable
	}
	return s.oauthLoginManager().Status(sessionID)
}

// SubmitLLMLoginCode submits a copy-pasted authorization code or callback URL.
func (s *Service) SubmitLLMLoginCode(ctx context.Context, sessionID, rawInput string) (providerauth.LoginSessionView, error) {
	if s == nil {
		return providerauth.LoginSessionView{}, ErrSettingsUnavailable
	}
	return s.oauthLoginManager().SubmitCode(ctx, sessionID, rawInput)
}

// CancelLLMLogin aborts an in-progress login session.
func (s *Service) CancelLLMLogin(sessionID string) {
	if s == nil {
		return
	}
	s.oauthLoginManager().Cancel(sessionID)
}

// RefreshLLMProviderNow forces an immediate token refresh for a tenant's OAuth
// MBot provider and persists the rotated credential.
func (s *Service) RefreshLLMProviderNow(ctx context.Context, tenantID, providerID string) (SettingsView, error) {
	if s == nil || s.System == nil {
		return SettingsView{}, ErrSettingsUnavailable
	}
	if _, err := s.ResolveTenantLLMProvider(ctx, tenantID, providerID, true, ""); err != nil {
		return SettingsView{}, err
	}
	return s.View(ctx, tenantID)
}

// ResolveTenantLLMProvider loads one tenant MBot LLM provider and ensures its
// OAuth access token is fresh (proactively within margin, or forcibly on 401
// with failedAccessToken deduplication). Rotated credentials are persisted
// atomically via mutateTenant.
func (s *Service) ResolveTenantLLMProvider(
	ctx context.Context,
	tenantID string,
	providerID string,
	forceRefresh bool,
	failedAccessToken string,
) (ResolvedTenantLLMProvider, error) {
	if s == nil || s.System == nil {
		return ResolvedTenantLLMProvider{}, ErrSettingsUnavailable
	}
	tenantID = store.NormalizeTenantID(tenantID)
	providerID = strings.TrimSpace(providerID)
	if providerID == "" {
		return ResolvedTenantLLMProvider{}, fmt.Errorf("%w: llm provider id is required", ErrInvalidInput)
	}

	item, found, err := s.findTenantLLMProvider(ctx, tenantID, providerID)
	if err != nil {
		return ResolvedTenantLLMProvider{}, err
	}
	if !found {
		return ResolvedTenantLLMProvider{}, fmt.Errorf("%w: llm provider %q not found", ErrNotFound, providerID)
	}

	if providerauth.IsOAuthKind(item.AuthKind) && item.Auth != nil && item.Auth.HasRefreshMaterial() {
		now := time.Now()
		if forceRefresh || item.Auth.NeedsRefresh(now) {
			guardKey := tenantID + ":" + providerID
			refreshed, _, refreshErr := s.oauthRefreshGuard().EnsureFresh(
				ctx,
				guardKey,
				item.URL,
				forceRefresh,
				failedAccessToken,
				func(c context.Context) (*providerauth.Credential, error) {
					cur, ok, loadErr := s.findTenantLLMProvider(c, tenantID, providerID)
					if loadErr != nil {
						return nil, loadErr
					}
					if !ok || cur.Auth == nil {
						return nil, fmt.Errorf("%w: llm provider %q not found", ErrNotFound, providerID)
					}
					return cur.Auth.Clone(), nil
				},
				func(c context.Context, updated providerauth.Credential) error {
					return s.persistTenantLLMProviderAuth(c, tenantID, providerID, updated)
				},
			)
			if refreshErr != nil {
				if forceRefresh || strings.TrimSpace(item.Auth.EffectiveAccessToken()) == "" {
					return ResolvedTenantLLMProvider{}, refreshErr
				}
			} else if refreshed != nil {
				item.Auth = refreshed
				item.Key = refreshed.EffectiveAccessToken()
			}
		}
	}

	key := strings.TrimSpace(item.Key)
	if item.Auth != nil && strings.TrimSpace(item.Auth.EffectiveAccessToken()) != "" {
		key = strings.TrimSpace(item.Auth.EffectiveAccessToken())
	}
	return ResolvedTenantLLMProvider{
		ID:       item.ID,
		Name:     item.Name,
		Protocol: item.Protocol,
		WireAPI:  item.WireAPI,
		URL:      item.URL,
		Model:    item.Model,
		Key:      key,
		AuthKind: providerauth.NormalizeAuthKind(item.AuthKind),
		Edition:  item.Edition,
		Auth:     item.Auth.Clone(),
	}, nil
}

func (s *Service) findTenantLLMProvider(ctx context.Context, tenantID, providerID string) (llmProvider, bool, error) {
	s.mu.RLock()
	rec, err := s.load(ctx, tenantID)
	s.mu.RUnlock()
	if err != nil {
		return llmProvider{}, false, err
	}
	for _, p := range rec.LLM.Providers {
		if p.ID == providerID {
			return p, true, nil
		}
	}
	return llmProvider{}, false, nil
}

func (s *Service) persistTenantLLMProviderAuth(ctx context.Context, tenantID, providerID string, updated providerauth.Credential) error {
	_, err := s.mutateTenant(ctx, tenantID, func(rec *record) error {
		for i := range rec.LLM.Providers {
			if rec.LLM.Providers[i].ID == providerID {
				cp := updated
				rec.LLM.Providers[i].Auth = &cp
				rec.LLM.Providers[i].Key = cp.EffectiveAccessToken()
				return nil
			}
		}
		return fmt.Errorf("%w: llm provider %q not found", ErrNotFound, providerID)
	})
	return err
}

// StartLLMOAuthKeepAlive launches the background keep-alive daemon that
// proactively refreshes expiring tenant MBot OAuth providers every 2 minutes.
func (s *Service) StartLLMOAuthKeepAlive(ctx context.Context) {
	if s == nil || s.System == nil || testing.Testing() {
		return
	}
	s.oauthKeepAlive.Do(func() {
		runner := providerauth.NewKeepAliveRunner("hub-bot-llm", s.oauthRefreshGuard())
		runner.ListTargets = func(c context.Context) ([]providerauth.KeepAliveTarget, error) {
			tenants := []string{store.DefaultTenantID}
			if s.Tenants != nil {
				if listed, err := s.Tenants(c); err == nil && len(listed) > 0 {
					tenants = listed
				}
			}
			var targets []providerauth.KeepAliveTarget
			for _, tid := range tenants {
				tid = store.NormalizeTenantID(tid)
				snap := s.llmSettingsSnapshot(c, tid)
				for _, p := range snap.Providers {
					if !providerauth.IsOAuthKind(p.AuthKind) || p.Auth == nil || !p.Auth.HasRefreshMaterial() {
						continue
					}
					targets = append(targets, providerauth.KeepAliveTarget{
						Key:        tid + ":" + p.ID,
						BaseURL:    p.URL,
						Credential: *p.Auth.Clone(),
					})
				}
			}
			return targets, nil
		}
		runner.Load = func(c context.Context, key string) (*providerauth.Credential, error) {
			tid, pid, ok := splitTenantProviderKey(key)
			if !ok {
				return nil, fmt.Errorf("invalid keepalive key %q", key)
			}
			p, found, err := s.findTenantLLMProvider(c, tid, pid)
			if err != nil || !found || p.Auth == nil {
				return nil, err
			}
			return p.Auth.Clone(), nil
		}
		runner.Save = func(c context.Context, key string, updated providerauth.Credential) error {
			tid, pid, ok := splitTenantProviderKey(key)
			if !ok {
				return fmt.Errorf("invalid keepalive key %q", key)
			}
			return s.persistTenantLLMProviderAuth(c, tid, pid, updated)
		}
		runner.Start(ctx)
	})
}

func splitTenantProviderKey(key string) (tenantID, providerID string, ok bool) {
	idx := strings.Index(key, ":")
	if idx <= 0 || idx+1 >= len(key) {
		return "", "", false
	}
	return key[:idx], key[idx+1:], true
}

// botProviderRelayURL returns the Hub relay base URL for a tenant MBot OAuth
// provider so MaClawSrv routes through Hub instead of holding raw OAuth tokens.
func botProviderRelayURL(hubLLMEndpoint, providerID string) string {
	base := strings.TrimRight(strings.TrimSpace(hubLLMEndpoint), "/")
	if base == "" || strings.TrimSpace(providerID) == "" {
		return ""
	}
	return base + "/bot-provider/" + url.PathEscape(strings.TrimSpace(providerID))
}
