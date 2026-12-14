package botmgmt

import (
	"context"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

// ownerLLMRouteRoles are the roles an owner's model configuration can name.
var ownerLLMRouteRoles = []string{
	agentservice.LLMRoleForeground,
	agentservice.LLMRoleBackground,
	agentservice.LLMRoleComputerUse,
	agentservice.LLMRoleGrounder,
	agentservice.LLMRoleDecision,
}

// OwnerLLMRouteSet is every role one owner runs on.
//
// It answers the question the Hub's own server-side calls need: does the
// MaClaw official service take part in this owner's configuration at all?
// An owner whose every role runs on a model of their own has no official
// service in their configuration, and no call on their behalf may spend
// official quota.
type OwnerLLMRouteSet struct {
	// Routes holds the route of every role that runs on a model.
	Routes map[string]*OwnerLLMRoute
	// HasOfficial reports that at least one role runs on the MaClaw
	// official service.
	HasOfficial bool
}

// Route returns the route of one role, or nil when that role runs on no
// model at all.
func (s *OwnerLLMRouteSet) Route(role string) *OwnerLLMRoute {
	if s == nil || s.Routes == nil {
		return nil
	}
	return s.Routes[normalizeOwnerLLMRouteRole(role)]
}

// OwnerLLMRouteSet resolves every role of one owner in one read of the
// owner's configuration.
//
// The live MaClawSrv configuration is the source, the same one
// OwnerLLMRoute reads: it carries the provider rows and the role pins that
// machine runs. A machine that cannot be reached falls back to the stored
// choice, and a role the stored choice does not name stays unknown: an
// unknown role may be the official service, so nothing is rerouted on a
// guess.
func (s *Service) OwnerLLMRouteSet(ctx context.Context, tenantID, hubUserID string) (*OwnerLLMRouteSet, error) {
	if s == nil || s.System == nil {
		return nil, nil
	}
	hubUserID = strings.TrimSpace(hubUserID)
	if hubUserID == "" {
		return nil, nil
	}

	s.mu.Lock()
	rec, err := s.load(ctx, tenantID)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	principal := findPrincipal(rec.Principals, hubUserID)
	if principal == nil {
		if alt, altErr := s.load(ctx, store.DefaultTenantID); altErr == nil {
			if p := findPrincipal(alt.Principals, hubUserID); p != nil {
				rec, principal = alt, p
			}
		}
	}
	if principal == nil {
		return nil, nil
	}

	set := &OwnerLLMRouteSet{Routes: map[string]*OwnerLLMRoute{}}
	cfg, secret, cfgErr := s.ownerLLMConfig(ctx, rec, *principal)
	if cfgErr != nil || len(cfg.MaclawLLMProviders) == 0 {
		return s.ownerLLMRouteSetFromChoice(ctx, tenantID, hubUserID, set)
	}
	for _, role := range ownerLLMRouteRoles {
		resolved, err := agentservice.ResolveLLMRole(cfg, role)
		if err != nil {
			// A role that is not configured runs on no model, so it takes
			// no part in the official service.
			continue
		}
		route := ownerLLMRouteFromConfig(cfg, resolved, secret)
		if route == nil {
			continue
		}
		set.Routes[role] = route
		if route.Official {
			set.HasOfficial = true
		}
	}
	return set, nil
}

// ownerLLMRouteSetFromChoice fills the set from the stored choice when the
// owner's machine cannot be read.
func (s *Service) ownerLLMRouteSetFromChoice(ctx context.Context, tenantID, hubUserID string, set *OwnerLLMRouteSet) (*OwnerLLMRouteSet, error) {
	choice, _, err := s.persistedOwnerBotLLM(ctx, tenantID, hubUserID)
	if err != nil {
		return nil, err
	}
	for _, role := range ownerLLMRouteRoles {
		override := ownerLLMRoleOverride(choice, role)
		if override == nil {
			// The stored choice does not name this role. It may be the
			// official service, so the official service stays in the deal
			// until that is ruled out.
			set.HasOfficial = true
			continue
		}
		route := ownerLLMRouteFromOverride(override)
		if route == nil {
			set.HasOfficial = true
			continue
		}
		set.Routes[role] = route
		if route.Official {
			set.HasOfficial = true
		}
	}
	return set, nil
}
