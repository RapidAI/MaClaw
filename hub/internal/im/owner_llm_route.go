package im

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
)

// OwnerRoute is the model one owner role runs.
type OwnerRoute struct {
	// Config is the provider the role runs on.
	Config *HubLLMConfig
	// Official reports that the role runs on the MaClaw official service.
	// Only such a route may spend official quota.
	Official bool
	// CredentialMissing reports that the owner's model is a third-party
	// model whose credential could not be read. The call fails then: the
	// configuration says a third-party model runs, so the official
	// service is not part of the deal.
	CredentialMissing bool
}

// OwnerRouteResolver resolves the model one owner role runs.
//
// The Hub asks the owner's own MaClawSrv for the model that machine runs,
// so a model the owner configured is the model the Hub's server-side calls
// use as well. A nil result means the owner has no route of their own and
// the service route decides.
type OwnerRouteResolver func(ctx context.Context, userID, role string) *OwnerRoute

var (
	ownerRouteMu       sync.RWMutex
	ownerRouteResolver OwnerRouteResolver
	ownerRouteCache    = map[string]ownerRouteEntry{}
)

// ownerRouteCacheTTL is how long a resolved owner route is reused. The
// resolution reads the owner's MaClawSrv, so it is cached to keep that
// read off every message.
const ownerRouteCacheTTL = 60 * time.Second

type ownerRouteEntry struct {
	route *OwnerRoute
	at    time.Time
}

// SetOwnerRouteResolver installs the resolver and drops the cached routes.
func SetOwnerRouteResolver(fn OwnerRouteResolver) {
	ownerRouteMu.Lock()
	defer ownerRouteMu.Unlock()
	ownerRouteResolver = fn
	ownerRouteCache = map[string]ownerRouteEntry{}
}

// DefaultOwnerRouteResolver returns the installed resolver, or nil.
func DefaultOwnerRouteResolver() OwnerRouteResolver {
	ownerRouteMu.RLock()
	defer ownerRouteMu.RUnlock()
	return ownerRouteResolver
}

// ownerRouteFor returns the owner's own route for one role, or nil when the
// owner has none.
func ownerRouteFor(ctx context.Context, userID, role string) *OwnerRoute {
	resolver := DefaultOwnerRouteResolver()
	if resolver == nil {
		return nil
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return nil
	}
	key := TenantIDFromContext(ctx) + "|" + userID + "|" + strings.TrimSpace(role)
	now := time.Now()
	ownerRouteMu.RLock()
	entry, ok := ownerRouteCache[key]
	ownerRouteMu.RUnlock()
	if ok && now.Sub(entry.at) < ownerRouteCacheTTL {
		return entry.route
	}
	route := resolver(ctx, userID, role)
	ownerRouteMu.Lock()
	ownerRouteCache[key] = ownerRouteEntry{route: route, at: now}
	ownerRouteMu.Unlock()
	return route
}

// dropOwnerRouteFor forgets one cached route. A failed call uses it: the
// credential may have been rotated, and the next attempt must read the
// owner's current configuration.
func dropOwnerRouteFor(ctx context.Context, userID, role string) {
	key := TenantIDFromContext(ctx) + "|" + strings.TrimSpace(userID) + "|" + strings.TrimSpace(role)
	ownerRouteMu.Lock()
	delete(ownerRouteCache, key)
	ownerRouteMu.Unlock()
}

// doOwnerLLM runs one server-side IM call on the model the owner
// configured.
//
// The order is the owner's own model, then a third-party provider
// registered for the tenant, and only then the MaClaw official service.
// A configured third-party model means the official service is not part of
// the deal: a failed call is reported instead of quietly falling back to
// the official route, which would spend quota the owner never agreed to.
func doOwnerLLM(ctx context.Context, resolver *SystemLLMResolver, legacy *HubLLMConfig, messages []interface{}, client *http.Client, timeout time.Duration, userID, role string) (*agent.LLMSimpleResponse, error) {
	if client == nil {
		client = &http.Client{Timeout: timeout}
	}
	if route := ownerRouteFor(ctx, userID, role); route != nil {
		if route.CredentialMissing {
			// The owner configured a third-party model and the Hub could
			// not read its credential. Running the call somewhere else
			// would spend official quota the owner never agreed to.
			return nil, fmt.Errorf("the model the owner configured for this role has no readable credential")
		}
		if route.Config == nil {
			return doOfficialRoute(ctx, resolver, legacy, messages, client, timeout)
		}
		if !route.Official {
			resp, err := agent.DoSimpleLLMRequestContext(ctx, route.Config.ToMaclawLLMConfig(), messages, client, timeout)
			if err != nil {
				// The stored credential may be stale. Read the owner's current
				// configuration once more before giving up.
				dropOwnerRouteFor(ctx, userID, role)
				if fresh := ownerRouteFor(ctx, userID, role); fresh != nil && fresh.Config != nil && !fresh.Official {
					return agent.DoSimpleLLMRequestContext(ctx, fresh.Config.ToMaclawLLMConfig(), messages, client, timeout)
				}
			}
			return resp, err
		}
		// The owner chose the official route for this role: the official
		// service is part of the deal, so it serves the call and no
		// registered third-party provider steps in front of it.
		return doOfficialRoute(ctx, resolver, legacy, messages, client, timeout)
	}
	// The owner has no model of their own: a third-party provider registered
	// for the tenant decides, and only a tenant without one leaves the
	// official service in the deal.
	if resolver != nil {
		if local := resolver.ResolveHubLLMConfig(ctx); local != nil {
			// A third-party provider is registered for this tenant. Its
			// failure must not turn into an official call.
			return agent.DoSimpleLLMRequestContext(ctx, local.ToMaclawLLMConfig(), messages, client, timeout)
		}
	}
	return doOfficialRoute(ctx, resolver, legacy, messages, client, timeout)
}

// doOfficialRoute runs one server-side IM call on the MaClaw official route.
//
// It is the only place official quota is spent, so it is only reached when
// the configuration points at the official service. A failed official call
// may fall back to a configured third-party endpoint, never the other way
// around.
func doOfficialRoute(ctx context.Context, resolver *SystemLLMResolver, legacy *HubLLMConfig, messages []interface{}, client *http.Client, timeout time.Duration) (*agent.LLMSimpleResponse, error) {
	if resolver != nil && resolver.HasSystemFreeRoute(ctx) {
		resp, err := resolver.CallOfficial(ctx, messages, timeout)
		if err == nil {
			return resp, nil
		}
		if ctx != nil && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if legacy == nil || !legacy.Enabled || isOfficialHubURL(legacy.APIURL) {
			return nil, err
		}
		log.Printf("[im] official route failed, trying the configured third-party route: %v", err)
	}
	if legacy == nil || !legacy.Enabled {
		return nil, fmt.Errorf("LLM not configured")
	}
	if strings.TrimSpace(legacy.APIURL) == "" || strings.TrimSpace(legacy.APIKey) == "" {
		return nil, fmt.Errorf("LLM endpoint not configured")
	}
	return agent.DoSimpleLLMRequestContext(ctx, legacy.ToMaclawLLMConfig(), messages, client, timeout)
}

// isOfficialHubURL reports whether a URL is the Hub's own LLM endpoint.
func isOfficialHubURL(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Host == "" {
		return false
	}
	path := strings.TrimSuffix(parsed.Path, "/")
	return path == "/api/llm/v1" || strings.HasPrefix(path, "/api/llm/v1/")
}
