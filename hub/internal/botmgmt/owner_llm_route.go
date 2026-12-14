package botmgmt

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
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
}

// IsOfficial reports whether the route is the MaClaw official service.
func (r *OwnerLLMRoute) IsOfficial() bool {
	return r != nil && r.Official
}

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
	if principal != nil {
		if route, routeErr := s.ownerLLMRouteFromSrv(ctx, rec, *principal, role); routeErr == nil && route != nil {
			return route, nil
		}
	}
	return s.ownerLLMRouteFromChoice(ctx, tenantID, hubUserID, role)
}

// ownerLLMRouteFromSrv reads the owner's model configuration from the
// MaClawSrv that runs their bots and resolves one role with the rules
// that machine applies.
func (s *Service) ownerLLMRouteFromSrv(ctx context.Context, rec record, principal ownerPrincipal, role string) (*OwnerLLMRoute, error) {
	path := "/api/v1/admin/tenants/" + url.PathEscape(principal.TenantID) + "/users/" + url.PathEscape(principal.UserID) + "/config"
	var current struct {
		AppConfig map[string]any `json:"app_config"`
	}
	if err := s.doAdmin(ctx, rec, http.MethodGet, path, nil, &current); err != nil {
		return nil, err
	}
	if len(current.AppConfig) == 0 {
		return nil, nil
	}
	raw, err := json.Marshal(current.AppConfig)
	if err != nil {
		return nil, err
	}
	var cfg corelib.AppConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, err
	}
	resolved, err := agentservice.ResolveLLMRole(cfg, role)
	if err != nil {
		return nil, err
	}
	return ownerLLMRouteFromConfig(cfg, resolved), nil
}

// ownerLLMRouteFromConfig describes the resolved model and marks the
// official route. A provider row the Hub wrote for the official service
// carries the hub flag; a name of "hub-llm" is the same thing.
func ownerLLMRouteFromConfig(cfg corelib.AppConfig, resolved corelib.MaclawLLMConfig) *OwnerLLMRoute {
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
	if override.Official {
		return &OwnerLLMRoute{Official: true}, nil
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
		return nil, nil
	}
	if ownerLLMRouteIsOfficialURL(route.URL) {
		route.Official = true
	}
	return route, nil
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
