package botmgmt

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

const (
	CompatPolicyStrict            = "strict"
	CompatPolicyCompatibleAuto    = "compatible_auto"
	CompatPolicyCompatibleConfirm = "compatible_confirm"

	MatchLevelDirect     = "direct"
	MatchLevelExact      = "exact"
	MatchLevelCompatible = "compatible"
	MatchLevelRFPAwarded = "rfp_awarded"

	HealthStateHealthy     = "healthy"
	HealthStateDegraded    = "degraded"
	HealthStateAuthBlocked = "auth_blocked"
	HealthStateOffline     = "offline"

	DefaultMaxDelegationHops = 3
	DefaultMaxMatchTopK      = 3
)

var (
	// ErrNoMatchingCollaborator reports that no eligible collaborator matched
	// the requested hard constraints under the active compatibility policy.
	ErrNoMatchingCollaborator = errors.New("no matching collaborator")
	// ErrDelegationLoopDetected reports that a delegation exceeded max hops or
	// would cycle back to an already-visited bot in the chain.
	ErrDelegationLoopDetected = errors.New("delegation loop or hop limit exceeded")
	// ErrCollaboratorConfirmRequired reports that only compatible (degraded)
	// candidates exist and the caller requested explicit confirmation first.
	ErrCollaboratorConfirmRequired = errors.New("compatible collaborator requires confirmation")
)

// CollabTagReq is one structured capability tag constraint (e.g. runtime=flutter
// or auth_scope=github:workflow).
type CollabTagReq struct {
	Kind  string `json:"kind"`
	Name  string `json:"name"`
	Scope string `json:"scope,omitempty"`
}

// CollabRequirements declares structured capability constraints for automatic
// collaborator matching without relying on natural-language keyword parsing.
type CollabRequirements struct {
	MustOS             string         `json:"must_os,omitempty"`              // android | ios | linux | windows | macos | any_desktop
	MustFormFactor     string         `json:"must_form_factor,omitempty"`     // tablet | phone | desktop | headless (never downgraded)
	PreferFormFactor   string         `json:"prefer_form_factor,omitempty"`   // tablet | phone | desktop | headless (downgradable)
	MustGUI            bool           `json:"must_gui,omitempty"`
	MustBrowser        bool           `json:"must_browser,omitempty"`
	MustTags           []CollabTagReq `json:"must_tags,omitempty"`
	PreferTags         []CollabTagReq `json:"prefer_tags,omitempty"`
	AllowSharedDesktop bool           `json:"allow_shared_desktop,omitempty"` // default false: prefer isolated
	AllowCollabBots    bool           `json:"allow_collab_bots,omitempty"`    // default false: privacy boundary
	CompatPolicy       string         `json:"compat_policy,omitempty"`        // strict | compatible_auto (default) | compatible_confirm
	DynamicCheck       string         `json:"dynamic_check,omitempty"`        // optional dynamic probe -> triggers Phase 2 RFP
}

// MatchedCandidate is one ranked candidate returned by MatchCollaborator.
type MatchedCandidate struct {
	BotID        string `json:"bot_id"`
	Name         string `json:"name"`
	ScopeKind    string `json:"scope_kind"` // own_cloud | own_local | collab_guest
	CollabID     string `json:"collab_id,omitempty"`
	RemoteHubID  string `json:"remote_hub_id,omitempty"`
	OSFamily     string `json:"os_family"`
	FormFactor   string `json:"form_factor"`
	DesktopMode  string `json:"desktop_mode"`
	DesktopType  string `json:"desktop_type"`
	MatchLevel   string `json:"match_level"` // exact | compatible
	Substitution string `json:"substitution,omitempty"`
	Score        int    `json:"score"`
	HealthState  string `json:"health_state"`
	ActiveRuns   int    `json:"active_runs"`
	QueuedRuns   int    `json:"queued_runs"`
}

// MatchCollaboratorResult is the structured outcome of MatchCollaborator.
type MatchCollaboratorResult struct {
	Candidates   []MatchedCandidate `json:"candidates,omitempty"`
	NeedsConfirm bool               `json:"needs_confirm,omitempty"`
	NeedsRFP     bool               `json:"needs_rfp,omitempty"`
	GapReason    string             `json:"gap_reason,omitempty"`
	Alternatives []MatchedCandidate `json:"alternatives,omitempty"`
}

func (s *Service) collabMatchRepo() store.BotCollabMatchRepository {
	if s == nil || s.System == nil {
		return nil
	}
	if p, ok := s.System.(store.BotCollabMatchRepositoryProvider); ok {
		return p.BotCollabMatchRepository()
	}
	return nil
}

// normalizeCompatPolicy canonicalizes the compatibility policy enum.
func normalizeCompatPolicy(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case CompatPolicyStrict:
		return CompatPolicyStrict
	case CompatPolicyCompatibleConfirm:
		return CompatPolicyCompatibleConfirm
	default:
		return CompatPolicyCompatibleAuto
	}
}

// canonicalDesktopOSAndForm maps MaClaw's canonical desktop_type + desktop_mode
// into orthogonal (os_family, form_factor, has_gui, has_browser) attributes.
func canonicalDesktopOSAndForm(desktopType, desktopMode string) (osFamily, formFactor string, hasGUI, hasBrowser bool) {
	mode := strings.ToLower(strings.TrimSpace(desktopMode))
	kind := strings.ToLower(strings.TrimSpace(desktopType))
	if mode == "none" {
		return "none", "headless", false, false
	}
	switch kind {
	case desktop.BotDesktopTypeAndroidTablet:
		return "android", "tablet", true, true
	case desktop.BotDesktopTypeAndroidPhone:
		return "android", "phone", true, true
	case desktop.BotDesktopTypeWindows:
		return "windows", "desktop", true, true
	case desktop.BotDesktopTypeMacOS, "darwin":
		return "macos", "desktop", true, true
	case "ios":
		return "ios", "phone", true, true
	default:
		return "linux", "desktop", true, true
	}
}

// canonicalLocalDeviceOSAndForm maps a local node device string into
// (os_family, form_factor, has_gui, has_browser).
func canonicalLocalDeviceOSAndForm(device string) (osFamily, formFactor string, hasGUI, hasBrowser bool) {
	d := strings.ToLower(strings.TrimSpace(device))
	switch {
	case d == "android_tablet" || d == "tablet":
		return "android", "tablet", true, true
	case d == "android_phone" || d == "android" || d == "phone":
		return "android", "phone", true, true
	case d == "ios" || d == "iphone":
		return "ios", "phone", true, true
	case d == "ipad":
		return "ios", "tablet", true, true
	case d == "windows" || d == "win":
		return "windows", "desktop", true, true
	case d == "macos" || d == "mac" || d == "darwin":
		return "macos", "desktop", true, true
	default:
		return "linux", "desktop", true, true
	}
}

// Fingerprint computes a deterministic hex fingerprint for idempotent
// requirement-based delegation deduplication.
func (r CollabRequirements) Fingerprint(fromBotID, order string) string {
	var b strings.Builder
	b.WriteString(strings.TrimSpace(fromBotID))
	b.WriteByte('|')
	b.WriteString(strings.ToLower(strings.TrimSpace(r.MustOS)))
	b.WriteByte('|')
	b.WriteString(strings.ToLower(strings.TrimSpace(r.MustFormFactor)))
	b.WriteByte('|')
	b.WriteString(strings.ToLower(strings.TrimSpace(r.PreferFormFactor)))
	b.WriteByte('|')
	fmt.Fprintf(&b, "%t|%t|%t|%t|%s|%s|",
		r.MustGUI, r.MustBrowser, r.AllowSharedDesktop, r.AllowCollabBots,
		normalizeCompatPolicy(r.CompatPolicy), strings.TrimSpace(r.DynamicCheck))
	tags := append([]CollabTagReq(nil), r.MustTags...)
	sort.Slice(tags, func(i, j int) bool {
		if tags[i].Kind != tags[j].Kind {
			return tags[i].Kind < tags[j].Kind
		}
		if tags[i].Name != tags[j].Name {
			return tags[i].Name < tags[j].Name
		}
		return tags[i].Scope < tags[j].Scope
	})
	for _, t := range tags {
		b.WriteString(strings.ToLower(strings.TrimSpace(t.Kind)))
		b.WriteByte(':')
		b.WriteString(strings.ToLower(strings.TrimSpace(t.Name)))
		b.WriteByte(':')
		b.WriteString(strings.ToLower(strings.TrimSpace(t.Scope)))
		b.WriteByte(',')
	}
	b.WriteByte('|')
	b.WriteString(strings.TrimSpace(order))
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:12])
}

// UpsertBotCapabilityTag persists one structured capability tag for a bot.
func (s *Service) UpsertBotCapabilityTag(ctx context.Context, tenantID, remoteHubID, botID, kind, name, scope, visibility string) error {
	repo := s.collabMatchRepo()
	if repo == nil {
		return nil
	}
	if strings.TrimSpace(botID) == "" || strings.TrimSpace(kind) == "" || strings.TrimSpace(name) == "" {
		return ErrInvalidInput
	}
	vis := strings.ToLower(strings.TrimSpace(visibility))
	if vis != "collab" {
		vis = "owner"
	}
	// Privacy guard: auth_scope is owner-private unless explicitly marked collab.
	return repo.UpsertCapabilityTag(ctx, store.BotCapabilityTagRow{
		TenantID:    strings.TrimSpace(tenantID),
		RemoteHubID: strings.TrimSpace(remoteHubID),
		BotID:       strings.TrimSpace(botID),
		TagKind:     strings.ToLower(strings.TrimSpace(kind)),
		TagName:     strings.ToLower(strings.TrimSpace(name)),
		TagScope:    strings.ToLower(strings.TrimSpace(scope)),
		Visibility:  vis,
		VerifiedAt:  s.now().UTC().Unix(),
	})
}

// syncAndBuildCapabilityProfiles builds live capability profiles for all bots
// visible to ownerUserID (own cloud bots, own local bots, and accepted collab
// guest bots) and persists them to SQLite when the repository is available.
func (s *Service) syncAndBuildCapabilityProfiles(ctx context.Context, tenantID, ownerUserID string, rec record) ([]store.BotCapabilityProfileRow, map[string]string) {
	nowUnix := s.now().UTC().Unix()
	repo := s.collabMatchRepo()
	existingByKey := map[string]store.BotCapabilityProfileRow{}
	if repo != nil {
		if stored, err := repo.ListCapabilityProfiles(ctx, tenantID, ownerUserID); err == nil {
			for _, row := range stored {
				key := row.ScopeKind + "\x00" + row.CollabID + "\x00" + row.BotID
				existingByKey[key] = row
			}
		}
	}

	profiles := make([]store.BotCapabilityProfileRow, 0, len(rec.Bots)+len(rec.LocalBots)+4)
	names := map[string]string{}

	for _, b := range botsOwnedBy(rec.Bots, ownerUserID) {
		mode := strings.TrimSpace(b.DesktopMode)
		if mode == "" {
			mode = "shared"
		}
		osFam, form, hasGUI, hasBrowser := canonicalDesktopOSAndForm(b.DesktopType, mode)
		active, queued := s.liveBotLoad(tenantID, ownerUserID, b.ID)
		online := true
		if mode != "none" && strings.TrimSpace(b.NodeID) != "" && s.LanDesktopAvailable != nil {
			online = s.LanDesktopAvailable(ctx, tenantID, b.NodeID)
		}
		health := HealthStateHealthy
		if prev, ok := existingByKey["own_cloud\x00\x00"+b.ID]; ok && (prev.HealthState == HealthStateAuthBlocked || prev.HealthState == HealthStateDegraded) {
			health = prev.HealthState
		}
		if !online {
			health = HealthStateOffline
		}
		row := store.BotCapabilityProfileRow{
			TenantID:    tenantID,
			BotID:       b.ID,
			OwnerUserID: ownerUserID,
			ScopeKind:   "own_cloud",
			OSFamily:    osFam,
			FormFactor:  form,
			DesktopMode: mode,
			DesktopType: strings.TrimSpace(b.DesktopType),
			HasGUI:      hasGUI,
			HasBrowser:  hasBrowser,
			Online:      online,
			ActiveRuns:  active,
			QueuedRuns:  queued,
			HealthState: health,
			UpdatedAt:   nowUnix,
		}
		profiles = append(profiles, row)
		names[b.ID] = b.Name
		if repo != nil {
			if prev, exists := existingByKey["own_cloud\x00\x00"+b.ID]; !exists || capabilityProfileChanged(prev, row) {
				_ = repo.UpsertCapabilityProfile(ctx, row)
			}
		}
	}

	for _, b := range rec.LocalBots {
		if strings.TrimSpace(b.Owner) != ownerUserID {
			continue
		}
		osFam, form, hasGUI, hasBrowser := canonicalLocalDeviceOSAndForm(b.Device)
		active, queued := s.liveBotLoad(tenantID, ownerUserID, b.ID)
		health := HealthStateHealthy
		if prev, ok := existingByKey["own_local\x00\x00"+b.ID]; ok && (prev.HealthState == HealthStateAuthBlocked || prev.HealthState == HealthStateDegraded || prev.HealthState == HealthStateOffline) {
			health = prev.HealthState
		}
		online := health != HealthStateOffline
		row := store.BotCapabilityProfileRow{
			TenantID:    tenantID,
			BotID:       b.ID,
			OwnerUserID: ownerUserID,
			ScopeKind:   "own_local",
			OSFamily:    osFam,
			FormFactor:  form,
			DesktopMode: "isolated",
			DesktopType: strings.TrimSpace(b.Device),
			HasGUI:      hasGUI,
			HasBrowser:  hasBrowser,
			Online:      online,
			ActiveRuns:  active,
			QueuedRuns:  queued,
			HealthState: health,
			UpdatedAt:   nowUnix,
		}
		profiles = append(profiles, row)
		names[b.ID] = b.Name
		if repo != nil {
			if prev, exists := existingByKey["own_local\x00\x00"+b.ID]; !exists || capabilityProfileChanged(prev, row) {
				_ = repo.UpsertCapabilityProfile(ctx, row)
			}
		}
	}

	for _, inv := range rec.Collabs {
		if inv == nil || inv.Status != CollabAccepted || strings.TrimSpace(inv.FromUserID) != ownerUserID {
			continue
		}
		for _, g := range collabGuestBots(rec, inv) {
			mode := strings.TrimSpace(g.DesktopMode)
			if mode == "" {
				mode = "none"
			}
			osFam, form, hasGUI, hasBrowser := canonicalDesktopOSAndForm(g.DesktopKind, mode)
			row := store.BotCapabilityProfileRow{
				TenantID:    tenantID,
				BotID:       g.BotID,
				OwnerUserID: ownerUserID,
				ScopeKind:   "collab_guest",
				CollabID:    inv.ID,
				RemoteHubID: strings.TrimSpace(inv.ToHubID),
				OSFamily:    osFam,
				FormFactor:  form,
				DesktopMode: mode,
				DesktopType: strings.TrimSpace(g.DesktopKind),
				HasGUI:      hasGUI,
				HasBrowser:  hasBrowser,
				Online:      true,
				HealthState: HealthStateHealthy,
				UpdatedAt:   nowUnix,
			}
			// Preserve cross-Hub synced liveness/load/health when present.
			if prev, ok := existingByKey["collab_guest\x00"+inv.ID+"\x00"+g.BotID]; ok && prev.UpdatedAt > 0 {
				row.Online = prev.Online
				row.ActiveRuns = prev.ActiveRuns
				row.QueuedRuns = prev.QueuedRuns
				if prev.HealthState != "" {
					row.HealthState = prev.HealthState
				}
				if prev.Arch != "" {
					row.Arch = prev.Arch
				}
			}
			profiles = append(profiles, row)
			names[g.BotID] = firstNonEmptyString(g.Alias, g.BotID)
			if repo != nil {
				if prev, exists := existingByKey["collab_guest\x00"+inv.ID+"\x00"+g.BotID]; !exists || capabilityProfileChanged(prev, row) {
					_ = repo.UpsertCapabilityProfile(ctx, row)
				}
			}
		}
	}

	return profiles, names
}

// liveBotLoad returns (activeRuns, queuedRuns) for a bot from in-memory admit
// and queue state without performing network calls.
func (s *Service) liveBotLoad(tenantID, userID, botID string) (int, int) {
	if s == nil {
		return 0, 0
	}
	prefix := desktopAdmitKey(tenantID, userID, botID, "")
	s.mu.RLock()
	var states []*desktopAdmitState
	for key, st := range s.desktopAdmits {
		if st == nil || !strings.HasPrefix(key, prefix) {
			continue
		}
		states = append(states, st)
	}
	queued := len(s.desktopQueues[desktopQueueKey(tenantID, userID, botID)])
	s.mu.RUnlock()
	active := 0
	for _, st := range states {
		st.mu.Lock()
		done := st.done
		st.mu.Unlock()
		if !done {
			active++
		}
	}
	return active, queued
}

// SetBotHealthState updates a bot's health_state in bot_capability_profiles
// (e.g. "auth_blocked", "degraded", "healthy", "offline").
func (s *Service) SetBotHealthState(ctx context.Context, tenantID, ownerUserID, botID, health string) error {
	repo := s.collabMatchRepo()
	if repo == nil {
		return nil
	}
	profiles, err := repo.ListCapabilityProfiles(ctx, tenantID, ownerUserID)
	if err != nil {
		return err
	}
	for _, p := range profiles {
		if p.BotID == strings.TrimSpace(botID) {
			p.HealthState = strings.TrimSpace(health)
			p.Online = p.HealthState != HealthStateOffline
			p.UpdatedAt = s.now().UTC().Unix()
			return repo.UpsertCapabilityProfile(ctx, p)
		}
	}
	return nil
}

// MatchCollaborator deterministically matches eligible bots for fromBotID
// against structured requirements, applying hard constraints, the explicit
// directed compatibility matrix, loop/hop guards, privacy boundaries, and load
// scoring. Returns up to DefaultMaxMatchTopK ranked candidates.
func (s *Service) MatchCollaborator(ctx context.Context, tenantID, ownerUserID, fromBotID, rootNoteID string, req CollabRequirements) (MatchCollaboratorResult, error) {
	if s == nil {
		return MatchCollaboratorResult{}, ErrSettingsUnavailable
	}
	ownerUserID = strings.TrimSpace(ownerUserID)
	fromBotID = strings.TrimSpace(fromBotID)
	if ownerUserID == "" || fromBotID == "" {
		return MatchCollaboratorResult{}, ErrInvalidInput
	}

	// Enforce delegation loop & hop count guard.
	visited := map[string]bool{fromBotID: true}
	repo := s.collabMatchRepo()
	if repo != nil && strings.TrimSpace(rootNoteID) != "" {
		chain, err := repo.ListDelegationChain(ctx, strings.TrimSpace(rootNoteID))
		if err != nil {
			return MatchCollaboratorResult{}, err
		}
		if len(chain) >= DefaultMaxDelegationHops {
			return MatchCollaboratorResult{}, ErrDelegationLoopDetected
		}
		for _, id := range chain {
			visited[strings.TrimSpace(id)] = true
		}
	}

	s.mu.Lock()
	rec, err := s.loadForUser(ctx, tenantID, ownerUserID)
	s.mu.Unlock()
	if err != nil {
		return MatchCollaboratorResult{}, err
	}

	profiles, names := s.syncAndBuildCapabilityProfiles(ctx, tenantID, ownerUserID, rec)
	botIDs := make([]string, 0, len(profiles))
	for _, p := range profiles {
		botIDs = append(botIDs, p.BotID)
	}

	ownTagsByBot := map[string][]store.BotCapabilityTagRow{}
	collabTagsByBot := map[string][]store.BotCapabilityTagRow{}
	if repo != nil && len(botIDs) > 0 && (len(req.MustTags) > 0 || len(req.PreferTags) > 0) {
		if rows, err := repo.ListCapabilityTags(ctx, tenantID, botIDs, true); err == nil {
			for _, row := range rows {
				ownTagsByBot[row.BotID] = append(ownTagsByBot[row.BotID], row)
				if row.Visibility == "collab" {
					collabTagsByBot[row.BotID] = append(collabTagsByBot[row.BotID], row)
				}
			}
		}
	}

	policy := normalizeCompatPolicy(req.CompatPolicy)
	var exactList []MatchedCandidate
	var compatList []MatchedCandidate

	for _, p := range profiles {
		if visited[p.BotID] {
			continue
		}
		// Privacy boundary: exclude collab_guest bots unless explicitly allowed.
		if p.ScopeKind == "collab_guest" && !req.AllowCollabBots {
			continue
		}
		// Health & liveness gate: never route to offline or auth-blocked bots.
		if !p.Online || p.HealthState == HealthStateOffline || p.HealthState == HealthStateAuthBlocked {
			continue
		}
		tags := ownTagsByBot[p.BotID]
		if p.ScopeKind == "collab_guest" {
			tags = collabTagsByBot[p.BotID]
		}
		level, sub, prefHits, ok := evaluateCapabilityCompatibility(req, p, tags)
		if !ok {
			continue
		}
		cand := MatchedCandidate{
			BotID:        p.BotID,
			Name:         firstNonEmptyString(names[p.BotID], p.BotID),
			ScopeKind:    p.ScopeKind,
			CollabID:     p.CollabID,
			RemoteHubID:  p.RemoteHubID,
			OSFamily:     p.OSFamily,
			FormFactor:   p.FormFactor,
			DesktopMode:  p.DesktopMode,
			DesktopType:  p.DesktopType,
			MatchLevel:   level,
			Substitution: sub,
			Score:        scoreMatchedCandidate(level, p, prefHits),
			HealthState:  p.HealthState,
			ActiveRuns:   p.ActiveRuns,
			QueuedRuns:   p.QueuedRuns,
		}
		if level == MatchLevelExact {
			exactList = append(exactList, cand)
		} else {
			compatList = append(compatList, cand)
		}
	}

	sortCandidates := func(list []MatchedCandidate) {
		sort.Slice(list, func(i, j int) bool {
			if list[i].Score != list[j].Score {
				return list[i].Score > list[j].Score
			}
			return list[i].BotID < list[j].BotID
		})
	}
	sortCandidates(exactList)
	sortCandidates(compatList)

	trimTopK := func(list []MatchedCandidate) []MatchedCandidate {
		if len(list) > DefaultMaxMatchTopK {
			return list[:DefaultMaxMatchTopK]
		}
		return list
	}

	// Dynamic check triggers Phase 2 controlled RFP over Top-K pre-screened candidates.
	if strings.TrimSpace(req.DynamicCheck) != "" {
		combined := append(append([]MatchedCandidate(nil), exactList...), compatList...)
		sortCandidates(combined)
		top := trimTopK(combined)
		if len(top) == 0 {
			return MatchCollaboratorResult{GapReason: buildGapReason(req, nil)}, nil
		}
		return MatchCollaboratorResult{Candidates: top, NeedsRFP: true}, nil
	}

	if len(exactList) > 0 {
		combined := append(append([]MatchedCandidate(nil), exactList...), compatList...)
		return MatchCollaboratorResult{Candidates: trimTopK(combined)}, nil
	}

	if len(compatList) > 0 {
		topCompat := trimTopK(compatList)
		switch policy {
		case CompatPolicyStrict:
			return MatchCollaboratorResult{
				GapReason:    buildGapReason(req, topCompat),
				Alternatives: topCompat,
			}, nil
		case CompatPolicyCompatibleConfirm:
			return MatchCollaboratorResult{
				NeedsConfirm: true,
				GapReason:    buildGapReason(req, topCompat),
				Alternatives: topCompat,
			}, nil
		default: // compatible_auto
			return MatchCollaboratorResult{Candidates: topCompat}, nil
		}
	}

	return MatchCollaboratorResult{GapReason: buildGapReason(req, nil)}, nil
}

// evaluateCapabilityCompatibility applies the explicit directed compatibility
// matrix and returns (matchLevel, substitutionSummary, preferTagHits, ok).
func evaluateCapabilityCompatibility(req CollabRequirements, p store.BotCapabilityProfileRow, tags []store.BotCapabilityTagRow) (string, string, int, bool) {
	mustOS := strings.ToLower(strings.TrimSpace(req.MustOS))
	mustForm := strings.ToLower(strings.TrimSpace(req.MustFormFactor))
	preferForm := strings.ToLower(strings.TrimSpace(req.PreferFormFactor))
	var subs []string
	level := MatchLevelExact

	// 1. GUI / Browser hard requirements.
	if req.MustGUI && !p.HasGUI {
		return "", "", 0, false
	}
	if req.MustBrowser && !p.HasBrowser {
		return "", "", 0, false
	}

	// 2. Desktop isolation gate: shared desktop is only compatible when allowed.
	if p.DesktopMode == "shared" && !req.AllowSharedDesktop && (req.MustGUI || req.MustBrowser || mustOS != "") {
		return "", "", 0, false
	}
	if p.DesktopMode == "shared" && req.AllowSharedDesktop {
		level = MatchLevelCompatible
		subs = append(subs, "desktop_mode:isolated->shared")
	}

	// 3. OS compatibility (cross-OS never auto-downgrades unless must_os == "any_desktop").
	if mustOS != "" {
		switch mustOS {
		case "any_desktop":
			if p.OSFamily != "linux" && p.OSFamily != "windows" && p.OSFamily != "macos" {
				return "", "", 0, false
			}
		default:
			if p.OSFamily != mustOS {
				return "", "", 0, false
			}
		}
	}

	// 4. Form-factor hard constraint (never downgraded).
	if mustForm != "" && p.FormFactor != mustForm {
		return "", "", 0, false
	}

	// 5. Form-factor soft preference with explicit directed compatibility rules.
	if preferForm != "" && p.FormFactor != preferForm {
		sub, compat := formFactorCompatible(p.OSFamily, preferForm, p.FormFactor, req.MustGUI, req.MustBrowser)
		if !compat {
			return "", "", 0, false
		}
		level = MatchLevelCompatible
		subs = append(subs, sub)
	}

	// 6. Hard capability tags (auth_scope / runtime / tool / device): never downgraded.
	for _, want := range req.MustTags {
		if !hasCapabilityTag(tags, want) {
			return "", "", 0, false
		}
	}

	// 7. Soft preference tags (bonus score only).
	prefHits := 0
	for _, want := range req.PreferTags {
		if hasCapabilityTag(tags, want) {
			prefHits++
		}
	}

	return level, strings.Join(subs, "; "), prefHits, true
}

func formFactorCompatible(osFamily, requested, actual string, mustGUI, mustBrowser bool) (string, bool) {
	if requested == actual {
		return "", true
	}
	// Android tablet <-> phone compatibility (same OS, screen form-factor caveat).
	if osFamily == "android" && ((requested == "tablet" && actual == "phone") || (requested == "phone" && actual == "tablet")) {
		return fmt.Sprintf("form_factor:%s->%s", requested, actual), true
	}
	// Desktop -> headless is compatible only when GUI and browser are not required.
	if requested == "desktop" && actual == "headless" && !mustGUI && !mustBrowser {
		return "form_factor:desktop->headless", true
	}
	return "", false
}

func hasCapabilityTag(tags []store.BotCapabilityTagRow, want CollabTagReq) bool {
	wk := strings.ToLower(strings.TrimSpace(want.Kind))
	wn := strings.ToLower(strings.TrimSpace(want.Name))
	ws := strings.ToLower(strings.TrimSpace(want.Scope))
	for _, t := range tags {
		if strings.ToLower(strings.TrimSpace(t.TagKind)) != wk || strings.ToLower(strings.TrimSpace(t.TagName)) != wn {
			continue
		}
		if ws == "" {
			return true
		}
		ts := strings.ToLower(strings.TrimSpace(t.TagScope))
		if ts == ws {
			return true
		}
		// Comma-separated scope list (e.g. "repo,workflow") satisfies single scope "workflow".
		for _, part := range strings.Split(ts, ",") {
			if strings.TrimSpace(part) == ws {
				return true
			}
		}
	}
	return false
}

func scoreMatchedCandidate(level string, p store.BotCapabilityProfileRow, prefHits int) int {
	score := 0
	if level == MatchLevelExact {
		score += 300
	} else {
		score += 150
	}
	if p.HealthState == HealthStateHealthy {
		score += 100
	} else if p.HealthState == HealthStateDegraded {
		score += 20
	}
	if p.ActiveRuns == 0 && p.QueuedRuns == 0 {
		score += 80
	} else {
		score -= p.ActiveRuns*25 + p.QueuedRuns*15
	}
	if p.DesktopMode == "isolated" {
		score += 30
	}
	if p.ScopeKind != "collab_guest" {
		score += 20
	}
	score += prefHits * 10
	return score
}

func buildGapReason(req CollabRequirements, alternatives []MatchedCandidate) string {
	var parts []string
	if v := strings.TrimSpace(req.MustOS); v != "" {
		parts = append(parts, "os="+v)
	}
	if v := strings.TrimSpace(req.MustFormFactor); v != "" {
		parts = append(parts, "form_factor="+v)
	} else if v := strings.TrimSpace(req.PreferFormFactor); v != "" {
		parts = append(parts, "prefer_form_factor="+v)
	}
	for _, t := range req.MustTags {
		s := t.Kind + ":" + t.Name
		if strings.TrimSpace(t.Scope) != "" {
			s += "(" + t.Scope + ")"
		}
		parts = append(parts, s)
	}
	need := strings.Join(parts, ", ")
	if need == "" {
		need = "requested capabilities"
	}
	if len(alternatives) > 0 {
		altNames := make([]string, 0, len(alternatives))
		for _, a := range alternatives {
			altNames = append(altNames, fmt.Sprintf("%s(%s/%s, %s)", a.Name, a.OSFamily, a.FormFactor, a.Substitution))
		}
		return fmt.Sprintf("no exact collaborator for [%s]; compatible alternatives: %s", need, strings.Join(altNames, ", "))
	}
	return fmt.Sprintf("no eligible collaborator matches [%s]", need)
}

func capabilityProfileChanged(prev, next store.BotCapabilityProfileRow) bool {
	return prev.OwnerUserID != next.OwnerUserID ||
		prev.RemoteHubID != next.RemoteHubID ||
		prev.OSFamily != next.OSFamily ||
		prev.FormFactor != next.FormFactor ||
		prev.DesktopMode != next.DesktopMode ||
		prev.DesktopType != next.DesktopType ||
		prev.Arch != next.Arch ||
		prev.HasGUI != next.HasGUI ||
		prev.HasBrowser != next.HasBrowser ||
		prev.Online != next.Online ||
		prev.ActiveRuns != next.ActiveRuns ||
		prev.QueuedRuns != next.QueuedRuns ||
		prev.HealthState != next.HealthState
}
