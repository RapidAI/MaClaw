package botmgmt

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
	"github.com/RapidAI/CodeClaw/hub/internal/upstream"
)

// OwnerLLMRoute is the model one owner role runs.
//
// It is resolved with the rules the owner's own MaClawSrv applies (an
// explicit role pin first, the administrator pin after it), so a model the
// owner configured is the model that runs. Official reports that the role
// runs on the MaClaw official service: that route is the only one allowed
// to spend official quota.
type OwnerLLMRoute struct {
	ProviderName string
	ProviderID   string
	URL          string
	Key          string
	Model        string
	Protocol     string
	WireAPI      string
	AuthType     string
	Official     bool
	// CredentialMissing reports that the owner's model is a third-party
	// model whose credential the Hub could not read. The call has to fail
	// then: the configuration says a third-party model runs, so the
	// MaClaw official service is not part of the deal.
	CredentialMissing bool
}

// IsOfficial reports whether the route is the MaClaw official service.
func (r *OwnerLLMRoute) IsOfficial() bool {
	return r != nil && r.Official
}

// ownerLLMConfigTTL is how long a read owner configuration is reused. The
// read reaches the owner's MaClawSrv and carries the whole service state,
// so one read serves every role of that owner. An expiring OAuth grant is
// refreshed on every read, so this window does not shorten the grant's life.
const ownerLLMConfigTTL = 5 * time.Minute

// ownerLLMConfigTimeout bounds one read of the owner configuration. The
// call sits on a message path: a srv that cannot answer must not hold it.
const ownerLLMConfigTimeout = 12 * time.Second

type ownerLLMConfigEntry struct {
	cfg    corelib.AppConfig
	secret bool
	at     time.Time
}

var (
	ownerLLMConfigMu    sync.Mutex
	ownerLLMConfigCache = map[string]ownerLLMConfigEntry{}
)

// OwnerLLMRoute resolves the model one owner role runs.
//
// The live MaClawSrv configuration is the source: it carries the provider
// rows and the role pins that machine actually runs, including a credential
// the owner's machine has already refreshed. When that machine cannot be
// reached the stored choice is used instead, so a configured model is never
// dropped because the srv is offline.
func (s *Service) OwnerLLMRoute(ctx context.Context, tenantID, hubUserID, role string) (*OwnerLLMRoute, error) {
	if s == nil || s.System == nil {
		return nil, nil
	}
	hubUserID = strings.TrimSpace(hubUserID)
	if hubUserID == "" {
		return nil, nil
	}
	role = normalizeOwnerLLMRouteRole(role)

	s.mu.Lock()
	rec, err := s.load(ctx, tenantID)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	principal := findPrincipal(rec.Principals, hubUserID)
	if principal == nil {
		// The caller may carry the srv tenant while the account is filed
		// under the Hub tenant. The default tenant record is the other
		// place an owner account can live.
		if alt, altErr := s.load(ctx, store.DefaultTenantID); altErr == nil {
			if p := findPrincipal(alt.Principals, hubUserID); p != nil {
				rec, principal = alt, p
			}
		}
	}
	if principal != nil {
		if route, routeErr := s.ownerLLMRouteFromSrv(ctx, rec, *principal, role); routeErr == nil && route != nil {
			return route, nil
		} else if routeErr != nil {
			log.Printf("[owner-llm-route] could not read the owner configuration for user=%s role=%s: %v", hubUserID, role, routeErr)
		}
	}
	return s.ownerLLMRouteFromChoice(ctx, tenantID, hubUserID, role)
}

// ownerLLMRouteFromSrv reads the owner's model configuration from the
// MaClawSrv that runs their bots and resolves one role with the rules
// that machine applies.
func (s *Service) ownerLLMRouteFromSrv(ctx context.Context, rec record, principal ownerPrincipal, role string) (*OwnerLLMRoute, error) {
	cfg, secret, err := s.ownerLLMConfig(ctx, rec, principal)
	if err != nil {
		return nil, err
	}
	if len(cfg.MaclawLLMProviders) == 0 {
		return nil, nil
	}
	resolved, err := agentservice.ResolveLLMRole(cfg, role)
	if err != nil {
		return nil, err
	}
	return ownerLLMRouteFromConfig(cfg, resolved, secret), nil
}

// ownerLLMConfig reads the owner's configuration from that MaClawSrv.
//
// The plain configuration endpoint masks every secret, so it can say which
// model runs but not the credential that model runs on. The service export
// carries the credential and is the primary read; a srv that refuses the
// export still answers the plain endpoint, and the model is known then even
// though its credential is not.
func (s *Service) ownerLLMConfig(ctx context.Context, rec record, principal ownerPrincipal) (corelib.AppConfig, bool, error) {
	key := strings.TrimSpace(rec.BaseURL) + "|" + principal.TenantID + "|" + principal.UserID
	now := time.Now()
	ownerLLMConfigMu.Lock()
	entry, ok := ownerLLMConfigCache[key]
	ownerLLMConfigMu.Unlock()
	if ok && now.Sub(entry.at) < ownerLLMConfigTTL {
		return entry.cfg, entry.secret, nil
	}
	readCtx, cancel := context.WithTimeout(ctx, ownerLLMConfigTimeout)
	defer cancel()
	cfg, secret, err := s.readOwnerLLMConfig(readCtx, rec, principal)
	if err != nil {
		if ok && len(entry.cfg.MaclawLLMProviders) > 0 {
			// The srv could not answer this time. The last known
			// configuration still says which model runs, and a srv that
			// is briefly offline must not send the Hub back to the
			// official route.
			log.Printf("[owner-llm-route] serving the last known owner configuration for %s: %v", principal.UserID, err)
			return entry.cfg, entry.secret, nil
		}
		return corelib.AppConfig{}, false, err
	}
	ownerLLMConfigMu.Lock()
	if ownerLLMConfigCache == nil {
		ownerLLMConfigCache = map[string]ownerLLMConfigEntry{}
	}
	ownerLLMConfigCache[key] = ownerLLMConfigEntry{cfg: cfg, secret: secret, at: now}
	ownerLLMConfigMu.Unlock()
	return cfg, secret, nil
}

// readOwnerLLMConfig asks that srv for the owner's configuration.
func (s *Service) readOwnerLLMConfig(ctx context.Context, rec record, principal ownerPrincipal) (corelib.AppConfig, bool, error) {
	var exported struct {
		Users []struct {
			Config *struct {
				AppConfig map[string]any `json:"app_config"`
			} `json:"config"`
		} `json:"users"`
	}
	path := ownerLLMRouteExportPath(principal)
	exportErr := s.doAdmin(ctx, rec, http.MethodGet, path, nil, &exported)
	if exportErr == nil {
		for _, user := range exported.Users {
			if user.Config == nil || len(user.Config.AppConfig) == 0 {
				continue
			}
			cfg, err := ownerLLMAppConfig(user.Config.AppConfig)
			if err != nil {
				return corelib.AppConfig{}, false, err
			}
			return ownerLLMRefreshedConfig(ctx, cfg), true, nil
		}
	} else if !ownerLLMSrvAnswered(exportErr) {
		// The srv did not answer at all. The plain endpoint would fail the
		// same way, and asking twice only holds the message longer.
		return corelib.AppConfig{}, false, exportErr
	}
	// The export is refused or carries nothing: the plain endpoint still
	// says which model runs, and the credential stays out of reach. A srv
	// that could not be reached is not asked twice: the second read would
	// fail the same way.
	var current struct {
		AppConfig map[string]any `json:"app_config"`
	}
	if err := s.doAdmin(ctx, rec, http.MethodGet, ownerLLMRouteConfigPath(principal), nil, &current); err != nil {
		return corelib.AppConfig{}, false, err
	}
	cfg, err := ownerLLMAppConfig(current.AppConfig)
	if err != nil {
		return corelib.AppConfig{}, false, err
	}
	return ownerLLMRefreshedConfig(ctx, cfg), false, nil
}

// ownerLLMSrvAnswered reports that the srv answered the request. Only
// then is the plain configuration endpoint worth asking.
func ownerLLMSrvAnswered(err error) bool {
	var statusErr *upstream.StatusError
	return errors.As(err, &statusErr)
}

// ownerLLMRefreshedConfig refreshes an expiring OAuth grant in memory.
//
// The srv refreshes a grant when its own machine runs a turn. The Hub's
// calls are not that turn, so a grant that is about to expire is refreshed
// here instead: it is the owner's own provider row and the owner's own
// refresh token. The fresh token stays in memory, the srv keeps its copy.
func ownerLLMRefreshedConfig(ctx context.Context, cfg corelib.AppConfig) corelib.AppConfig {
	refreshed, err := agentservice.RefreshExpiringOAuthProviderTokens(ctx, cfg, nil)
	if err != nil {
		log.Printf("[owner-llm-route] could not refresh an expiring model grant: %v", err)
		return cfg
	}
	return refreshed
}

// ownerLLMAppConfig decodes the configuration the srv answered with.
func ownerLLMAppConfig(raw map[string]any) (corelib.AppConfig, error) {
	if len(raw) == 0 {
		return corelib.AppConfig{}, nil
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return corelib.AppConfig{}, err
	}
	var cfg corelib.AppConfig
	if err := json.Unmarshal(encoded, &cfg); err != nil {
		return corelib.AppConfig{}, err
	}
	return cfg, nil
}

// ownerLLMRouteFromConfig describes the resolved model and marks the
// official route. A provider row the Hub wrote for the official service
// carries the hub flag; a name of "hub-llm" is the same thing.
func ownerLLMRouteFromConfig(cfg corelib.AppConfig, resolved corelib.MaclawLLMConfig, secret bool) *OwnerLLMRoute {
	route := &OwnerLLMRoute{
		ProviderName: strings.TrimSpace(resolved.ProviderName),
		ProviderID:   strings.TrimSpace(resolved.ProviderID),
		URL:          strings.TrimSpace(resolved.URL),
		Key:          strings.TrimSpace(resolved.Key),
		Model:        strings.TrimSpace(resolved.Model),
		Protocol:     strings.TrimSpace(resolved.Protocol),
		WireAPI:      strings.TrimSpace(resolved.WireAPI),
		AuthType:     strings.TrimSpace(resolved.AuthType),
	}
	if route.URL == "" {
		return nil
	}
	for _, provider := range cfg.MaclawLLMProviders {
		if !corelib.MaclawLLMProviderNameEqual(provider.Name, resolved.ProviderName) {
			continue
		}
		if strings.TrimSpace(provider.ID) != "" {
			route.ProviderID = strings.TrimSpace(provider.ID)
		}
		if provider.IsHubService || strings.EqualFold(strings.TrimSpace(provider.Name), agentservice.OfficialHubLLMProviderName) {
			route.Official = true
		}
		break
	}
	if !route.Official && ownerLLMRouteIsOfficialURL(route.URL) {
		route.Official = true
	}
	if route.Official {
		return route
	}
	// A third-party model without a usable credential is still the owner's
	// model: the call fails instead of running somewhere else.
	if !secret || route.Key == "" || strings.HasPrefix(route.Key, "*") {
		route.CredentialMissing = true
		route.Key = ""
	}
	return route
}

// ownerLLMRouteFromChoice reads the owner's stored choice. It is the
// fallback for a srv that cannot be reached: the model the owner picked is
// known even when the machine that runs it is offline.
func (s *Service) ownerLLMRouteFromChoice(ctx context.Context, tenantID, hubUserID, role string) (*OwnerLLMRoute, error) {
	choice, _, err := s.persistedOwnerBotLLM(ctx, tenantID, hubUserID)
	if err != nil {
		return nil, err
	}
	override := ownerLLMRoleOverride(choice, role)
	if override == nil {
		return nil, nil
	}
	return ownerLLMRouteFromOverride(override), nil
}

// ownerLLMRouteFromOverride describes the model one stored role names.
//
// A role that names no model has no route: the official service is never
// assumed for it.
func ownerLLMRouteFromOverride(override *ownerLLMOverride) *OwnerLLMRoute {
	if override == nil {
		return nil
	}
	if override.Official {
		return &OwnerLLMRoute{Official: true}
	}
	route := &OwnerLLMRoute{
		ProviderName: strings.TrimSpace(override.Name),
		URL:          strings.TrimSpace(override.URL),
		Key:          strings.TrimSpace(override.Key),
		Model:        strings.TrimSpace(override.Model),
		Protocol:     strings.TrimSpace(override.Protocol),
		WireAPI:      strings.TrimSpace(override.WireAPI),
		AuthType:     strings.TrimSpace(override.AuthType),
	}
	if route.URL == "" {
		return nil
	}
	if ownerLLMRouteIsOfficialURL(route.URL) {
		route.Official = true
		return route
	}
	if route.Key == "" {
		route.CredentialMissing = true
	}
	return route
}

// ownerLLMRoleOverride returns the owner's stored row for one role.
func ownerLLMRoleOverride(choice ownerBotLLM, role string) *ownerLLMOverride {
	switch role {
	case agentservice.LLMRoleBackground:
		return choice.Background
	case agentservice.LLMRoleComputerUse:
		return choice.ComputerUse
	case agentservice.LLMRoleGrounder:
		return choice.Grounder
	case agentservice.LLMRoleDecision:
		return choice.Decision
	default:
		return choice.Foreground
	}
}

// normalizeOwnerLLMRouteRole maps a role name onto the one the owner stored.
func normalizeOwnerLLMRouteRole(role string) string {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case agentservice.LLMRoleBackground:
		return agentservice.LLMRoleBackground
	case agentservice.LLMRoleComputerUse:
		return agentservice.LLMRoleComputerUse
	case agentservice.LLMRoleGrounder:
		return agentservice.LLMRoleGrounder
	case agentservice.LLMRoleDecision:
		return agentservice.LLMRoleDecision
	default:
		return agentservice.LLMRoleForeground
	}
}

// ownerLLMRouteConfigPath is the owner's configuration on that srv.
func ownerLLMRouteConfigPath(principal ownerPrincipal) string {
	return "/api/v1/admin/tenants/" + url.PathEscape(principal.TenantID) + "/users/" + url.PathEscape(principal.UserID) + "/config"
}

// ownerLLMRouteExportPath is the service export that carries the owner's
// configuration with its credentials.
func ownerLLMRouteExportPath(principal ownerPrincipal) string {
	return "/api/v1/admin/export?tenant_id=" + url.QueryEscape(principal.TenantID) +
		"&user_id=" + url.QueryEscape(principal.UserID) +
		"&include_secrets=true&confirm=true&include_messages=false&include_runs=false&include_audit=false"
}

// ownerLLMRouteIsOfficialURL reports whether a URL is the Hub's own LLM
// endpoint. A provider that points there runs on the official service even
// when the row does not say so.
func ownerLLMRouteIsOfficialURL(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Host == "" {
		return false
	}
	path := strings.TrimSuffix(parsed.Path, "/")
	return path == "/api/llm/v1" || strings.HasPrefix(path, "/api/llm/v1/")
}
