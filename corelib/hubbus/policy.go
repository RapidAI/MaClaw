package hubbus

import (
	"fmt"
	"strings"
	"sync/atomic"
	"time"
)

// PolicyRule represents one row of hub_bus_policies.
type PolicyRule struct {
	ID                 string `json:"id"`
	SrcHubID           string `json:"src_hub_id"`
	DstHubID           string `json:"dst_hub_id"`
	Topic              string `json:"topic"` // specific Topic or "*"
	Enabled            bool   `json:"enabled"`
	RequireMutualTrust bool   `json:"require_mutual_trust"`
	RateLimitPerMin    int    `json:"rate_limit_per_min"`
	MaxTTLSec          int    `json:"max_ttl_sec"`
	UpdatedAt          string `json:"updated_at"`
}

// ScopeRecord represents one row of hub_bus_scopes.
type ScopeRecord struct {
	ScopeID     string `json:"scope_id"`
	Topic       Topic  `json:"topic"`
	OwnerHubID  string `json:"owner_hub_id"`
	OwnerUserID string `json:"owner_user_id"`
	Status      string `json:"status"` // pending | accepted | revoked | expired
	ExpiresAt   string `json:"expires_at,omitempty"`
	UpdatedAt   string `json:"updated_at"`
}

// ScopeMember represents one row of hub_bus_scope_members.
type ScopeMember struct {
	ScopeID     string `json:"scope_id"`
	HubID       string `json:"hub_id"`
	UserID      string `json:"user_id"`
	BotID       string `json:"bot_id,omitempty"`
	Role        string `json:"role"`
	Permissions string `json:"permissions"` // comma-separated enum tokens
	Status      string `json:"status"`      // active | revoked
	UpdatedAt   string `json:"updated_at"`
}

// HasPermission reports whether the member has perm (or "*").
func (m ScopeMember) HasPermission(perm string) bool {
	perm = strings.TrimSpace(perm)
	if perm == "" {
		return true
	}
	for _, p := range strings.Split(m.Permissions, ",") {
		p = strings.TrimSpace(p)
		if p == "*" || p == perm {
			return true
		}
	}
	return false
}

// PolicySnapshot is an immutable RCU snapshot swapped atomically on updates.
type PolicySnapshot struct {
	PolicyVersion int64
	ScopeVersion  int64
	policies      map[string]PolicyRule
	scopes        map[string]ScopeRecord
	members       map[string][]ScopeMember
}

func policyKey(src, dst, topic string) string {
	return src + "\x00" + dst + "\x00" + topic
}

// BuildPolicySnapshot constructs an immutable PolicySnapshot from rows.
func BuildPolicySnapshot(policyVer, scopeVer int64, rules []PolicyRule, scopes []ScopeRecord, members []ScopeMember) *PolicySnapshot {
	snap := &PolicySnapshot{
		PolicyVersion: policyVer,
		ScopeVersion:  scopeVer,
		policies:      make(map[string]PolicyRule, len(rules)),
		scopes:        make(map[string]ScopeRecord, len(scopes)),
		members:       make(map[string][]ScopeMember),
	}
	for _, r := range rules {
		snap.policies[policyKey(strings.TrimSpace(r.SrcHubID), strings.TrimSpace(r.DstHubID), strings.TrimSpace(r.Topic))] = r
	}
	for _, sc := range scopes {
		snap.scopes[strings.TrimSpace(sc.ScopeID)] = sc
	}
	for _, m := range members {
		sid := strings.TrimSpace(m.ScopeID)
		snap.members[sid] = append(snap.members[sid], m)
	}
	return snap
}

// MatchScope returns the ScopeRecord for scopeID if present in the snapshot.
func (s *PolicySnapshot) MatchScope(scopeID string) (ScopeRecord, bool) {
	if s == nil {
		return ScopeRecord{}, false
	}
	sc, ok := s.scopes[strings.TrimSpace(scopeID)]
	return sc, ok
}

// MatchPolicy returns the winning policy rule using exact > (src,dst,*) > (*,*,topic) > (*,*,*).
func (s *PolicySnapshot) MatchPolicy(src, dst, topic string) (PolicyRule, bool) {
	if s == nil {
		return PolicyRule{}, false
	}
	candidates := [4]string{
		policyKey(src, dst, topic),
		policyKey(src, dst, "*"),
		policyKey("*", "*", topic),
		policyKey("*", "*", "*"),
	}
	for _, k := range candidates {
		if r, ok := s.policies[k]; ok {
			return r, true
		}
	}
	return PolicyRule{}, false
}

// PolicyEngine performs zero-DB-hit 4D authorization checks against an atomic snapshot.
type PolicyEngine struct {
	selfHubID string
	snap      atomic.Pointer[PolicySnapshot]
	specs     map[string]AuthzSpec
}

// NewPolicyEngine creates a PolicyEngine initialized with an empty fail-closed snapshot.
func NewPolicyEngine(selfHubID string) *PolicyEngine {
	pe := &PolicyEngine{
		selfHubID: strings.TrimSpace(selfHubID),
		specs:     DefaultAuthzSpecs(),
	}
	pe.snap.Store(BuildPolicySnapshot(0, 0, nil, nil, nil))
	return pe
}

// RegisterSpec registers or overrides the AuthzSpec for a specific kind.
func (e *PolicyEngine) RegisterSpec(kind string, spec AuthzSpec) {
	if e.specs == nil {
		e.specs = map[string]AuthzSpec{}
	}
	e.specs[kind] = spec
}

// Swap atomically replaces the immutable snapshot.
func (e *PolicyEngine) Swap(snap *PolicySnapshot) {
	if snap == nil {
		snap = BuildPolicySnapshot(0, 0, nil, nil, nil)
	}
	e.snap.Store(snap)
}

// Snapshot returns the current immutable snapshot.
func (e *PolicyEngine) Snapshot() *PolicySnapshot {
	return e.snap.Load()
}

// SpecFor returns the AuthzSpec for kind, defaulting to fail-closed accepted_member + hub policy.
func (e *PolicyEngine) SpecFor(kind string) AuthzSpec {
	if spec, ok := e.specs[kind]; ok {
		return spec
	}
	return AuthzSpec{
		ScopeReq:         ScopeAcceptedMember,
		RequireHubPolicy: true,
	}
}

// Check executes the 4D permission check: Topic/Kind x From x To x Scope/Content.
func (e *PolicyEngine) Check(env BusEnvelope, now time.Time) AuthzDecision {
	spec := e.SpecFor(env.Kind)
	snap := e.snap.Load()

	// 1. Center-only kinds cannot be spoofed by ordinary Hubs.
	if env.Topic == TopicCenterControl && env.From.HubID != HubCenterID {
		return AuthzDecision{Allowed: false, ErrorCode: ErrCodeAuthzDenied, Reason: "center_control requires hubcenter origin"}
	}
	if env.Topic == TopicBusSystem && env.From.HubID != HubCenterID {
		return AuthzDecision{Allowed: false, ErrorCode: ErrCodeAuthzDenied, Reason: "bus system events require hubcenter origin"}
	}

	// 2. TTL check.
	if !env.ExpiresAt().After(now) {
		return AuthzDecision{Allowed: false, ErrorCode: ErrCodeTTLExpired, Reason: "envelope expired"}
	}

	// 3. Cross-Hub policy & mutual trust check (only when crossing Hub boundaries).
	srcHub := strings.TrimSpace(env.From.HubID)
	dstHub := strings.TrimSpace(env.To.HubID)
	if srcHub == "" {
		srcHub = e.selfHubID
	}
	if dstHub == "" {
		dstHub = e.selfHubID
	}
	isCrossHub := srcHub != dstHub && srcHub != HubCenterID && dstHub != HubCenterID
	if isCrossHub && spec.RequireHubPolicy {
		rule, ok := snap.MatchPolicy(srcHub, dstHub, string(env.Topic))
		if !ok || !rule.Enabled {
			return AuthzDecision{
				Allowed:   false,
				ErrorCode: ErrCodePolicyDenied,
				Reason:    fmt.Sprintf("policy denied %s -> %s topic=%s", srcHub, dstHub, env.Topic),
			}
		}
		if rule.RequireMutualTrust {
			rev, revOK := snap.MatchPolicy(dstHub, srcHub, string(env.Topic))
			if !revOK || !rev.Enabled {
				return AuthzDecision{
					Allowed:   false,
					ErrorCode: ErrCodePolicyDenied,
					Reason:    fmt.Sprintf("mutual trust missing %s -> %s topic=%s", dstHub, srcHub, env.Topic),
				}
			}
		}
	}

	authz := AuthzContext{
		VerifiedActor: env.From,
		Target:        env.To,
		ScopeID:       strings.TrimSpace(env.ScopeID),
	}

	// 4. Five-state Scope lifecycle check.
	switch spec.ScopeReq {
	case ScopeNone:
		return AuthzDecision{Allowed: true, AuthzCtx: authz}
	case ScopeCreate:
		return AuthzDecision{Allowed: true, AuthzCtx: authz}
	case ScopePendingInvitee, ScopeAcceptedMember, ScopeRevoke:
		if authz.ScopeID == "" {
			return AuthzDecision{Allowed: false, ErrorCode: ErrCodeScopeDenied, Reason: "scope_id is required"}
		}
		sc, ok := snap.scopes[authz.ScopeID]
		if !ok {
			return AuthzDecision{Allowed: false, ErrorCode: ErrCodeScopeDenied, Reason: "scope not found"}
		}
		if sc.Status == ScopeStatusRevoked {
			return AuthzDecision{Allowed: false, ErrorCode: ErrCodeScopeRevoked, Reason: "scope revoked"}
		}
		if sc.Status == ScopeStatusExpired {
			return AuthzDecision{Allowed: false, ErrorCode: ErrCodeTTLExpired, Reason: "scope expired"}
		}
		members := snap.members[authz.ScopeID]
		fromMember, fromOK := findActiveMember(members, env.From, e.selfHubID)
		if spec.ScopeReq == ScopeRevoke {
			if sc.Status != ScopeStatusPending && sc.Status != ScopeStatusAccepted {
				return AuthzDecision{Allowed: false, ErrorCode: ErrCodeScopeDenied, Reason: "scope not revocable in state " + sc.Status}
			}
			isOwner := sc.OwnerHubID == srcHub && sc.OwnerUserID == env.From.UserID
			if !isOwner && !fromOK {
				return AuthzDecision{Allowed: false, ErrorCode: ErrCodeScopeDenied, Reason: "sender cannot revoke scope"}
			}
			if fromOK {
				authz.GrantRole = fromMember.Role
				authz.Permissions = splitPerms(fromMember.Permissions)
			} else {
				authz.GrantRole = "owner"
			}
			return AuthzDecision{Allowed: true, AuthzCtx: authz}
		}
		if spec.ScopeReq == ScopePendingInvitee {
			if sc.Status != ScopeStatusPending {
				return AuthzDecision{Allowed: false, ErrorCode: ErrCodeScopeDenied, Reason: "scope is not pending"}
			}
			if !fromOK || (fromMember.Role != "invitee" && fromMember.Role != "provider" && fromMember.Role != "target") {
				return AuthzDecision{Allowed: false, ErrorCode: ErrCodeScopeDenied, Reason: "sender is not pending invitee"}
			}
			authz.GrantRole = fromMember.Role
			authz.Permissions = splitPerms(fromMember.Permissions)
			return AuthzDecision{Allowed: true, AuthzCtx: authz}
		}
		// ScopeAcceptedMember
		if sc.Status != ScopeStatusAccepted {
			return AuthzDecision{Allowed: false, ErrorCode: ErrCodeScopeDenied, Reason: "scope is not accepted"}
		}
		if !fromOK {
			return AuthzDecision{Allowed: false, ErrorCode: ErrCodeScopeDenied, Reason: "sender is not active scope member"}
		}
		if !fromMember.HasPermission(spec.RequiredPermission) {
			return AuthzDecision{Allowed: false, ErrorCode: ErrCodeAuthzDenied, Reason: "missing permission " + spec.RequiredPermission}
		}
		toMember, toOK := findActiveMember(members, env.To, e.selfHubID)
		if !toOK {
			return AuthzDecision{Allowed: false, ErrorCode: ErrCodeScopeDenied, Reason: "recipient is not active scope member"}
		}
		if spec.TargetPermission != "" && !toMember.HasPermission(spec.TargetPermission) {
			return AuthzDecision{Allowed: false, ErrorCode: ErrCodeAuthzDenied, Reason: "recipient missing permission " + spec.TargetPermission}
		}
		authz.GrantRole = fromMember.Role
		authz.Permissions = splitPerms(fromMember.Permissions)
		return AuthzDecision{Allowed: true, AuthzCtx: authz}
	default:
		return AuthzDecision{Allowed: false, ErrorCode: ErrCodeAuthzDenied, Reason: "unknown scope requirement"}
	}
}

// ScopeMembersForFanOut returns all active members in scopeID excluding the sender.
func (e *PolicyEngine) ScopeMembersForFanOut(scopeID string, from BusAddress) []ScopeMember {
	snap := e.snap.Load()
	members := snap.members[strings.TrimSpace(scopeID)]
	out := make([]ScopeMember, 0, len(members))
	fromHub := strings.TrimSpace(from.HubID)
	if fromHub == "" {
		fromHub = e.selfHubID
	}
	for _, m := range members {
		if m.Status != MemberActive {
			continue
		}
		mHub := strings.TrimSpace(m.HubID)
		if mHub == "" {
			mHub = e.selfHubID
		}
		if mHub == fromHub && m.UserID == from.UserID && m.BotID == from.BotID {
			continue
		}
		out = append(out, m)
	}
	return out
}

func findActiveMember(members []ScopeMember, addr BusAddress, selfHubID string) (ScopeMember, bool) {
	wantHub := strings.TrimSpace(addr.HubID)
	if wantHub == "" {
		wantHub = selfHubID
	}
	wantBot := strings.TrimSpace(addr.BotID)
	var wildcard ScopeMember
	hasWildcard := false
	for _, m := range members {
		if m.Status != MemberActive {
			continue
		}
		mHub := strings.TrimSpace(m.HubID)
		if mHub == "" {
			mHub = selfHubID
		}
		if mHub != wantHub {
			continue
		}
		if m.UserID != "" && m.UserID != addr.UserID {
			continue
		}
		mBot := strings.TrimSpace(m.BotID)
		if wantBot != "" {
			// Exact BotID match always wins over a user-level wildcard row.
			if mBot == wantBot {
				return m, true
			}
			if mBot == "" && !hasWildcard {
				wildcard = m
				hasWildcard = true
			}
			continue
		}
		if mBot == "" {
			return m, true
		}
	}
	if hasWildcard {
		return wildcard, true
	}
	return ScopeMember{}, false
}

func splitPerms(raw string) []string {
	var out []string
	for _, p := range strings.Split(raw, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// DefaultAuthzSpecs returns the standard authorization specs for all registered kinds.
func DefaultAuthzSpecs() map[string]AuthzSpec {
	return map[string]AuthzSpec{
		// Collab
		KindCollabInvite:        {ScopeReq: ScopeCreate, RequireHubPolicy: true, UpdatesScope: true},
		KindCollabInviteRespond: {ScopeReq: ScopePendingInvitee, RequireHubPolicy: true, UpdatesScope: true},
		KindCollabRevoke:        {ScopeReq: ScopeRevoke, RequireHubPolicy: true, UpdatesScope: true},
		KindCollabMessage:       {ScopeReq: ScopeAcceptedMember, RequireHubPolicy: true, RequiredPermission: "send", TargetPermission: "send"},
		KindCollabDelegate:      {ScopeReq: ScopeAcceptedMember, RequireHubPolicy: true, RequiredPermission: "delegate", TargetPermission: "delegate_target"},
		KindCollabReport:        {ScopeReq: ScopeAcceptedMember, RequireHubPolicy: true, RequiredPermission: "send", TargetPermission: "send"},
		KindCollabRoomSay:       {ScopeReq: ScopeAcceptedMember, RequireHubPolicy: true, RequiredPermission: "send", TargetPermission: "send"},
		KindCollabBotUpdated:    {ScopeReq: ScopeAcceptedMember, RequireHubPolicy: true, RequiredPermission: "manage", TargetPermission: "manage", UpdatesScope: true},

		// DocGroup
		KindDocGroupInvite:       {ScopeReq: ScopeCreate, RequireHubPolicy: true, UpdatesScope: true},
		KindDocGroupDecision:     {ScopeReq: ScopePendingInvitee, RequireHubPolicy: true, UpdatesScope: true},
		KindDocGroupRevoke:       {ScopeReq: ScopeRevoke, RequireHubPolicy: true, UpdatesScope: true},
		KindDocGroupSharePublish: {ScopeReq: ScopeAcceptedMember, RequireHubPolicy: true, RequiredPermission: "publish"},
		KindDocGroupShareNotice:  {ScopeReq: ScopeAcceptedMember, RequireHubPolicy: true, RequiredPermission: "send"},
		KindDocGroupListShares:   {ScopeReq: ScopeAcceptedMember, RequireHubPolicy: true, RequiredPermission: "read"},

		// RemoteControl
		KindRCInvite:       {ScopeReq: ScopeCreate, RequireHubPolicy: true, UpdatesScope: true},
		KindRCDecision:     {ScopeReq: ScopePendingInvitee, RequireHubPolicy: true, UpdatesScope: true},
		KindRCRevoke:       {ScopeReq: ScopeRevoke, RequireHubPolicy: true, UpdatesScope: true},
		KindRCStatus:       {ScopeReq: ScopeAcceptedMember, RequireHubPolicy: true, RequiredPermission: "view"},
		KindRCStreamTicket: {ScopeReq: ScopeAcceptedMember, RequireHubPolicy: true, RequiredPermission: "view"},
		KindRCRelayPlan:    {ScopeReq: ScopeAcceptedMember, RequireHubPolicy: true, RequiredPermission: "view"},

		// AgentShare
		KindAgentShareRequest:     {ScopeReq: ScopeCreate, RequireHubPolicy: true, UpdatesScope: true},
		KindAgentShareDecision:    {ScopeReq: ScopePendingInvitee, RequireHubPolicy: true, UpdatesScope: true},
		KindAgentShareTokenIssue:  {ScopeReq: ScopeAcceptedMember, RequireHubPolicy: true, RequiredPermission: "provide"},
		KindAgentShareTokenRevoke: {ScopeReq: ScopeRevoke, RequireHubPolicy: true, UpdatesScope: true},
		KindAgentShareModelsSync:  {ScopeReq: ScopeAcceptedMember, RequireHubPolicy: true, RequiredPermission: "provide"},

		// AssetShare
		KindAssetShareGrant:   {ScopeReq: ScopeCreate, RequireHubPolicy: true, UpdatesScope: true},
		KindAssetShareRevoke:  {ScopeReq: ScopeRevoke, RequireHubPolicy: true, UpdatesScope: true},
		KindAssetShareUpdated: {ScopeReq: ScopeAcceptedMember, RequireHubPolicy: true, RequiredPermission: "publish"},

		// CenterControl (only from hubcenter)
		KindCenterUserExists:      {ScopeReq: ScopeNone, RequireHubPolicy: false},
		KindCenterSkillMarketAuth: {ScopeReq: ScopeNone, RequireHubPolicy: false},
		KindCenterUserExport:      {ScopeReq: ScopeNone, RequireHubPolicy: false},
		KindCenterUserImport:      {ScopeReq: ScopeNone, RequireHubPolicy: false},
		KindCenterUserDelete:      {ScopeReq: ScopeNone, RequireHubPolicy: false},

		// Authz & Feature & Notify
		KindAuthzGrant:        {ScopeReq: ScopeCreate, RequireHubPolicy: true, UpdatesScope: true},
		KindAuthzRevoke:       {ScopeReq: ScopeRevoke, RequireHubPolicy: true, UpdatesScope: true},
		KindAuthzCheck:        {ScopeReq: ScopeNone, RequireHubPolicy: true},
		KindFeaturePolicySync: {ScopeReq: ScopeNone, RequireHubPolicy: false},
		KindFeatureProbe:      {ScopeReq: ScopeNone, RequireHubPolicy: false},
		KindNotifyPush:        {ScopeReq: ScopeNone, RequireHubPolicy: true},
		KindNotifyRead:        {ScopeReq: ScopeNone, RequireHubPolicy: true},

		// File & Data Plane
		KindFileGrantCreate: {ScopeReq: ScopeAcceptedMember, RequireHubPolicy: true, RequiredPermission: "read"},
		KindFileGrantRevoke: {ScopeReq: ScopeRevoke, RequireHubPolicy: true},
		KindDataStreamOpen:  {ScopeReq: ScopeNone, RequireHubPolicy: false},

		// Directory & Bus System
		KindDirectoryResolve: {ScopeReq: ScopeNone, RequireHubPolicy: false},
		KindDeliveryFailed:   {ScopeReq: ScopeNone, RequireHubPolicy: false},
	}
}
