package im

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

// OwnerRouteSet is every role one owner runs on.
//
// HasOfficial reports that the MaClaw official service takes part in this
// owner's configuration: at least one of their roles runs on it. An owner
// whose every role runs on a model of their own has no official service in
// their configuration, so a call on their behalf must not spend official
// quota.
type OwnerRouteSet struct {
	// Routes holds the route of every role that runs on a model.
	Routes map[string]*OwnerRoute
	// HasOfficial reports that at least one role runs on the MaClaw
	// official service.
	HasOfficial bool
}

// Route returns the route of one role, or nil when that role runs on no
// model of its own.
func (s *OwnerRouteSet) Route(role string) *OwnerRoute {
	if s == nil || s.Routes == nil {
		return nil
	}
	return s.Routes[normalizeOwnerRouteSetRole(role)]
}

// OwnerRouteSetResolver resolves the roles one owner runs on.
//
// It answers the same question OwnerRouteResolver answers for one role,
// for every role at once: the Hub needs to know whether the official
// service takes part in an owner's configuration before it serves a call
// on that owner's behalf.
type OwnerRouteSetResolver func(ctx context.Context, userID string) *OwnerRouteSet

var (
	ownerRouteSetMu       sync.RWMutex
	ownerRouteSetResolver OwnerRouteSetResolver
	ownerRouteSetCache    map[string]ownerRouteSetEntry
)

// ownerRouteSetCacheTTL is how long a resolved set is reused. The
// resolution reads the owner's MaClawSrv, so it is cached to keep that
// read off every request.
const ownerRouteSetCacheTTL = 60 * time.Second

type ownerRouteSetEntry struct {
	set *OwnerRouteSet
	at  time.Time
}

// SetOwnerRouteSetResolver installs the resolver and drops the cached sets.
func SetOwnerRouteSetResolver(fn OwnerRouteSetResolver) {
	ownerRouteSetMu.Lock()
	defer ownerRouteSetMu.Unlock()
	ownerRouteSetResolver = fn
	ownerRouteSetCache = map[string]ownerRouteSetEntry{}
}

// DefaultOwnerRouteSetResolver returns the installed resolver, or nil.
func DefaultOwnerRouteSetResolver() OwnerRouteSetResolver {
	ownerRouteSetMu.RLock()
	defer ownerRouteSetMu.RUnlock()
	return ownerRouteSetResolver
}

// OwnerRouteSetFor returns the roles one owner runs on, or nil when the
// Hub cannot say.
func OwnerRouteSetFor(ctx context.Context, userID string) *OwnerRouteSet {
	resolver := DefaultOwnerRouteSetResolver()
	if resolver == nil {
		return nil
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return nil
	}
	key := TenantIDFromContext(ctx) + "|" + userID
	now := time.Now()
	ownerRouteSetMu.RLock()
	entry, ok := ownerRouteSetCache[key]
	ownerRouteSetMu.RUnlock()
	if ok && now.Sub(entry.at) < ownerRouteSetCacheTTL {
		return entry.set
	}
	set := resolver(ctx, userID)
	ownerRouteSetMu.Lock()
	ownerRouteSetCache[key] = ownerRouteSetEntry{set: set, at: now}
	ownerRouteSetMu.Unlock()
	return set
}

// normalizeOwnerRouteSetRole maps a role name onto the one the owner
// stored.
func normalizeOwnerRouteSetRole(role string) string {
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
