package botmgmt

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/providerauth"
)

// ownerBotLLM is the one model choice for one owner's bots.
// Mode default leaves every role to the service (the Hub route, or the
// provider and role pins an administrator configured). Mode custom stores
// the four role rows and is the only source MaClawSrv consults for that user.
type ownerBotLLM struct {
	Mode        string            `json:"mode"`
	Foreground  *ownerLLMOverride `json:"foreground,omitempty"`
	Background  *ownerLLMOverride `json:"background,omitempty"`
	ComputerUse *ownerLLMOverride `json:"computer_use,omitempty"`
	Grounder    *ownerLLMOverride `json:"grounder,omitempty"`
	// Decision is the model that decides what a message MEANS. It is a
	// role of its own because that question is asked on every message and
	// has to come back fast. Unset means the decision follows the
	// foreground model, which is what every bot did before this role
	// existed.
	Decision *ownerLLMOverride `json:"decision,omitempty"`
	// Local is the four-stage model a locally installed desktop runs.
	// Switching Mode does not clear it: default and custom are the cloud choice.
	Local *localStageLLM `json:"local,omitempty"`
}

// localStageLLM is the four stages for a local MaClawSrv. Each role is set.
// Official uses the Hub route and stores no provider credential.
type localStageLLM struct {
	Foreground  *ownerLLMOverride `json:"foreground,omitempty"`
	Background  *ownerLLMOverride `json:"background,omitempty"`
	ComputerUse *ownerLLMOverride `json:"computer_use,omitempty"`
	Grounder    *ownerLLMOverride `json:"grounder,omitempty"`
	// Decision is the model that decides what a message means on this
	// desktop. Unset means the decision follows the foreground model.
	Decision *ownerLLMOverride `json:"decision,omitempty"`
}

// persistedOwnerBotLLM returns the stored choice, migrating a legacy
// single-provider override the first time this owner is read.
func (s *Service) persistedOwnerBotLLM(ctx context.Context, tenantID, hubUserID string) (ownerBotLLM, bool, error) {
	if s == nil || s.System == nil {
		return ownerBotLLM{}, false, ErrSettingsUnavailable
	}
	hubUserID = strings.TrimSpace(hubUserID)
	if hubUserID == "" {
		return ownerBotLLM{}, false, fmt.Errorf("%w: hub user id is required", ErrInvalidInput)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		return ownerBotLLM{}, false, err
	}
	if migrateOwnerBotLLM(&rec, hubUserID) {
		if err := s.save(ctx, tenantID, rec); err != nil {
			return ownerBotLLM{}, false, err
		}
	}
	_, stored := ownerBotLLMEntry(rec, hubUserID)
	return ownerBotLLMOf(rec, hubUserID), stored, nil
}

func ownerBotLLMEntry(rec record, hubUserID string) (*ownerBotLLM, bool) {
	if rec.OwnerBotLLMs == nil {
		return nil, false
	}
	choice := rec.OwnerBotLLMs[strings.TrimSpace(hubUserID)]
	return choice, choice != nil
}

// migrateOwnerBotLLM copies a legacy single-provider override into the role
// rows when this owner has no role choice yet. Foreground, background and
// computer use take that provider and model; the grounder stays unused.
// An owner who already has role rows keeps them, and the leftover override
// is dropped so the two cannot diverge.
// changed reports that the record should be saved.
func migrateOwnerBotLLM(rec *record, hubUserID string) bool {
	if rec == nil {
		return false
	}
	hubUserID = strings.TrimSpace(hubUserID)
	if hubUserID == "" {
		return false
	}
	if rec.OwnerBotLLMs != nil {
		if _, ok := rec.OwnerBotLLMs[hubUserID]; ok {
			return dropOwnerLLMOverride(rec, hubUserID)
		}
	}
	override := effectiveOwnerLLMOverride(*rec, hubUserID)
	if override == nil {
		// Nothing was stored. Leave the map empty so a later first save is
		// the thing that creates the row, and drop an incomplete override
		// that would otherwise keep looking like a choice.
		return dropOwnerLLMOverride(rec, hubUserID)
	}
	choice := ownerBotLLM{
		Mode:        corelib.MaclawGoLLMModeCustom,
		Foreground:  cloneOwnerLLMOverride(override),
		Background:  cloneOwnerLLMOverride(override),
		ComputerUse: cloneOwnerLLMOverride(override),
	}
	storeOwnerBotLLM(rec, hubUserID, choice)
	return true
}

func dropOwnerLLMOverride(rec *record, hubUserID string) bool {
	if rec.OwnerLLMOverrides == nil {
		return false
	}
	if _, ok := rec.OwnerLLMOverrides[hubUserID]; !ok {
		return false
	}
	delete(rec.OwnerLLMOverrides, hubUserID)
	if len(rec.OwnerLLMOverrides) == 0 {
		rec.OwnerLLMOverrides = nil
	}
	return true
}

func storeOwnerBotLLM(rec *record, hubUserID string, choice ownerBotLLM) {
	if rec.OwnerBotLLMs == nil {
		rec.OwnerBotLLMs = map[string]*ownerBotLLM{}
	}
	stored := cloneOwnerBotLLM(choice)
	rec.OwnerBotLLMs[hubUserID] = &stored
	dropOwnerLLMOverride(rec, hubUserID)
}

func ownerBotLLMOf(rec record, hubUserID string) ownerBotLLM {
	hubUserID = strings.TrimSpace(hubUserID)
	if rec.OwnerBotLLMs != nil {
		if choice := rec.OwnerBotLLMs[hubUserID]; choice != nil {
			return cloneOwnerBotLLM(*choice)
		}
	}
	if override := effectiveOwnerLLMOverride(rec, hubUserID); override != nil {
		return ownerBotLLM{
			Mode:        corelib.MaclawGoLLMModeCustom,
			Foreground:  cloneOwnerLLMOverride(override),
			Background:  cloneOwnerLLMOverride(override),
			ComputerUse: cloneOwnerLLMOverride(override),
		}
	}
	return ownerBotLLM{Mode: corelib.MaclawGoLLMModeDefault}
}

func ownerBotLLMIsCustom(rec record, hubUserID string) bool {
	return ownerBotLLMOf(rec, hubUserID).Mode == corelib.MaclawGoLLMModeCustom
}

func cloneOwnerBotLLM(in ownerBotLLM) ownerBotLLM {
	local := cloneLocalStages(in.Local)
	mode := strings.ToLower(strings.TrimSpace(in.Mode))
	if mode != corelib.MaclawGoLLMModeCustom {
		return ownerBotLLM{Mode: corelib.MaclawGoLLMModeDefault, Local: local}
	}
	return ownerBotLLM{
		Mode:        corelib.MaclawGoLLMModeCustom,
		Foreground:  cloneOwnerLLMOverride(in.Foreground),
		Background:  cloneOwnerLLMOverride(in.Background),
		ComputerUse: cloneOwnerLLMOverride(in.ComputerUse),
		Grounder:    cloneOwnerLLMOverride(in.Grounder),
		Decision:    cloneOwnerLLMOverride(in.Decision),
		Local:       local,
	}
}

func cloneLocalStages(in *localStageLLM) *localStageLLM {
	if in == nil {
		return nil
	}
	return &localStageLLM{
		Foreground:  cloneOwnerLLMOverride(in.Foreground),
		Background:  cloneOwnerLLMOverride(in.Background),
		ComputerUse: cloneOwnerLLMOverride(in.ComputerUse),
		Grounder:    cloneOwnerLLMOverride(in.Grounder),
		Decision:    cloneOwnerLLMOverride(in.Decision),
	}
}

func cloneOwnerLLMOverride(in *ownerLLMOverride) *ownerLLMOverride {
	if in == nil {
		return nil
	}
	cp := *in
	return &cp
}

func (choice ownerBotLLM) view(stored bool) PrincipalLLMView {
	if choice.Mode != corelib.MaclawGoLLMModeCustom {
		view := PrincipalLLMView{Mode: corelib.MaclawGoLLMModeDefault, Choice: corelib.MaclawGoLLMModeDefault, Stored: stored}
		view.LocalRoles = localRolesView(choice.Local)
		return view
	}
	roles := &PrincipalLLMRolesView{
		Foreground:  roleView(choice.Foreground, false),
		Background:  roleView(choice.Background, false),
		ComputerUse: roleView(choice.ComputerUse, false),
		Grounder:    roleView(choice.Grounder, true),
		Decision:    roleView(choice.Decision, false),
	}
	view := PrincipalLLMView{
		Mode: corelib.MaclawGoLLMModeCustom, Choice: corelib.MaclawGoLLMModeCustom,
		Roles: roles, Stored: stored, LocalRoles: localRolesView(choice.Local),
	}
	// Older GUIs read one provider. A concrete provider is selectable. An
	// official foreground is the Hub route, which that dialog cannot pick, so
	// the legacy fields say default while Choice keeps the real mode.
	if concrete := firstConcreteRole(choice); concrete != nil && (choice.Foreground == nil || !choice.Foreground.Official) {
		view.Name = concrete.Name
		view.URL = concrete.URL
		view.Model = concrete.Model
		view.KeySet = strings.TrimSpace(concrete.Key) != ""
		return view
	}
	view.Mode = corelib.MaclawGoLLMModeDefault
	return view
}

func localRolesView(stages *localStageLLM) *PrincipalLLMRolesView {
	if stages == nil {
		return nil
	}
	return &PrincipalLLMRolesView{
		Foreground:  roleView(stages.Foreground, false),
		Background:  roleView(stages.Background, false),
		ComputerUse: roleView(stages.ComputerUse, false),
		Grounder:    roleView(stages.Grounder, false),
		Decision:    roleView(stages.Decision, false),
	}
}

// effectiveServiceRoles is the model each role uses when the owner does not
// pin it. Names and models only; the provider key stays in the settings record.
func effectiveServiceRoles(settings llmSettings) *PrincipalLLMRolesView {
	roles := llmRolesView(settings.Roles)
	return &PrincipalLLMRolesView{
		Foreground:  effectiveServiceRole(settings, roles.Foreground, false),
		Background:  effectiveServiceRole(settings, roles.Background, false),
		ComputerUse: effectiveServiceRole(settings, roles.ComputerUse, false),
		Grounder:    effectiveServiceRole(settings, roles.Grounder, true),
		Decision:    effectiveServiceRole(settings, roles.Decision, false),
	}
}

func effectiveServiceRole(settings llmSettings, role LLMRoleAssignment, grounder bool) PrincipalLLMRoleView {
	mode := strings.ToLower(strings.TrimSpace(role.Mode))
	if grounder && (mode == "" || mode == corelib.MaclawHubBotRoleUnused) {
		return PrincipalLLMRoleView{Unused: true}
	}
	if mode == corelib.MaclawHubBotRolePin {
		view := serviceProviderView(settings, role.Provider)
		// A per-role model override replaces the provider's default in what
		// the owner sees, matching what a turn actually runs.
		if view.Official || isBotDefaultServiceGroup(role.Provider) {
			view.Model = botLLMModel
			return view
		}
		if model := strings.TrimSpace(role.Model); model != "" {
			view.Model = model
		}
		return view
	}
	if selected, ok := selectedBotLLMProvider(settings); ok {
		return PrincipalLLMRoleView{Name: selected.Name, Model: selected.Model}
	}
	return PrincipalLLMRoleView{Official: true, Model: botLLMModel}
}

func serviceProviderView(settings llmSettings, id string) PrincipalLLMRoleView {
	name := roleProviderName(settings, id)
	if name == botLLMProviderName || isBotDefaultServiceGroup(id) {
		return PrincipalLLMRoleView{Official: true, Model: botLLMModel}
	}
	for _, item := range settings.Providers {
		if item.ID == strings.TrimSpace(id) || corelib.MaclawLLMProviderNameEqual(item.Name, name) {
			return PrincipalLLMRoleView{Name: item.Name, Model: item.Model}
		}
	}
	return PrincipalLLMRoleView{Name: name}
}

// resolvedBotLLMProvider returns the provider name configured for this owner's
// bots' foreground role (their own foreground choice when custom and not
// inheriting, otherwise the service's effective foreground provider).
// Credentials are never returned.
func resolvedBotLLMProvider(rec record, userID string) (name string, official bool) {
	choice := ownerBotLLMOf(rec, userID)
	if choice.Mode == corelib.MaclawGoLLMModeCustom && choice.Foreground != nil {
		if choice.Foreground.Official {
			return "", true
		}
		if n := strings.TrimSpace(choice.Foreground.Name); n != "" {
			return n, false
		}
	}
	effective := effectiveServiceRoles(rec.LLM)
	if effective != nil {
		if effective.Foreground.Official {
			return "", true
		}
		if n := strings.TrimSpace(effective.Foreground.Name); n != "" {
			return n, false
		}
	}
	return "", false
}

func firstConcreteRole(choice ownerBotLLM) *ownerLLMOverride {
	for _, role := range []*ownerLLMOverride{choice.Foreground, choice.Background, choice.ComputerUse, choice.Grounder} {
		if role == nil || role.Official || strings.TrimSpace(role.Name) == "" {
			continue
		}
		return role
	}
	return nil
}

func roleView(role *ownerLLMOverride, grounder bool) PrincipalLLMRoleView {
	if role == nil || (role.Official && strings.TrimSpace(role.Model) == "") || (!role.Official && strings.TrimSpace(role.Name) == "") {
		if grounder {
			return PrincipalLLMRoleView{Unused: true}
		}
		return PrincipalLLMRoleView{Inherit: true}
	}
	if role.Official {
		return PrincipalLLMRoleView{Official: true, Model: strings.TrimSpace(role.Model), KeySet: true}
	}
	return PrincipalLLMRoleView{
		Name:     role.Name,
		URL:      role.URL,
		Model:    role.Model,
		Protocol: role.Protocol,
		WireAPI:  role.WireAPI,
		KeySet:   strings.TrimSpace(role.Key) != "",
	}
}

// normalizeOwnerBotLLM turns one save into the stored choice.
// A body without Roles is the older single-provider endpoint.
func normalizeOwnerBotLLM(in PrincipalLLMInput, prev ownerBotLLM) (ownerBotLLM, error) {
	mode := strings.ToLower(strings.TrimSpace(in.Mode))
	switch mode {
	case "", "default", "system":
		return withLocalStages(ownerBotLLM{Mode: corelib.MaclawGoLLMModeDefault}, in, prev)
	case "custom", "provider":
	default:
		return ownerBotLLM{}, fmt.Errorf("%w: llm mode must be default or custom", ErrInvalidInput)
	}
	if in.Roles == nil {
		one, err := normalizeCustomProvider(in, prev, prev.Foreground)
		if err != nil {
			return ownerBotLLM{}, err
		}
		return withLocalStages(ownerBotLLM{
			Mode:        corelib.MaclawGoLLMModeCustom,
			Foreground:  cloneOwnerLLMOverride(one),
			Background:  cloneOwnerLLMOverride(one),
			ComputerUse: cloneOwnerLLMOverride(one),
		}, in, prev)
	}
	fg, err := normalizeOwnerLLMRole("foreground", in.Roles.Foreground, prev, false)
	if err != nil {
		return ownerBotLLM{}, err
	}
	bg, err := normalizeOwnerLLMRole("background", in.Roles.Background, prev, false)
	if err != nil {
		return ownerBotLLM{}, err
	}
	cu, err := normalizeOwnerLLMRole("computer_use", in.Roles.ComputerUse, prev, false)
	if err != nil {
		return ownerBotLLM{}, err
	}
	gr, err := normalizeOwnerLLMRole("grounder", in.Roles.Grounder, prev, true)
	if err != nil {
		return ownerBotLLM{}, err
	}
	de, err := normalizeOwnerLLMRole("decision", decisionRoleInput(in.Roles.Decision), prev, false)
	if err != nil {
		return ownerBotLLM{}, err
	}
	if err := consistentRoleProviders(fg, bg, cu, gr, de); err != nil {
		return ownerBotLLM{}, err
	}
	return withLocalStages(ownerBotLLM{
		Mode:        corelib.MaclawGoLLMModeCustom,
		Foreground:  fg,
		Background:  bg,
		ComputerUse: cu,
		Grounder:    gr,
		Decision:    de,
	}, in, prev)
}

// withLocalStages keeps the cloud choice and the local four-stage choice apart.
// A save that omits local_roles leaves the stored local stages in place.
func withLocalStages(choice ownerBotLLM, in PrincipalLLMInput, prev ownerBotLLM) (ownerBotLLM, error) {
	if in.LocalRoles == nil {
		choice.Local = cloneLocalStages(prev.Local)
		return choice, nil
	}
	// Local stages are written to the user's own srv, which does not receive
	// the tenant catalog, so a local provider may reuse a tenant provider's name.
	local, err := normalizeLocalStages(*in.LocalRoles, prev)
	if err != nil {
		return ownerBotLLM{}, err
	}
	choice.Local = local
	return choice, nil
}

func normalizeLocalStages(in PrincipalLLMRolesInput, prev ownerBotLLM) (*localStageLLM, error) {
	base := ownerBotLLM{}
	if prev.Local != nil {
		base.Foreground = prev.Local.Foreground
		base.Background = prev.Local.Background
		base.ComputerUse = prev.Local.ComputerUse
		base.Grounder = prev.Local.Grounder
		base.Decision = prev.Local.Decision
	}
	fg, err := normalizeOwnerLLMRole("foreground", localStageInput(in.Foreground), base, false)
	if err != nil {
		return nil, err
	}
	bg, err := normalizeOwnerLLMRole("background", localStageInput(in.Background), base, false)
	if err != nil {
		return nil, err
	}
	cu, err := normalizeOwnerLLMRole("computer_use", localStageInput(in.ComputerUse), base, false)
	if err != nil {
		return nil, err
	}
	gr, err := normalizeOwnerLLMRole("grounder", localStageInput(in.Grounder), base, false)
	if err != nil {
		return nil, err
	}
	// The decision is optional here: unset means it follows the foreground
	// model on this desktop, which is what every local bot did before.
	de, err := normalizeOwnerLLMRole("decision", decisionRoleInput(in.Decision), base, false)
	if err != nil {
		return nil, err
	}
	if fg == nil || bg == nil || cu == nil || gr == nil {
		return nil, fmt.Errorf("%w: local desktop models must all be set", ErrInvalidInput)
	}
	if err := consistentRoleProviders(fg, bg, cu, gr, de); err != nil {
		return nil, err
	}
	return &localStageLLM{Foreground: fg, Background: bg, ComputerUse: cu, Grounder: gr, Decision: de}, nil
}

// decisionRoleInput reads the owner's decision row. Unused is a grounding-only
// option, so a decision that asks for it means "no decision model": the
// decision follows the foreground role instead of failing the whole save.
func decisionRoleInput(in PrincipalLLMRoleInput) PrincipalLLMRoleInput {
	in.Unused = false
	return in
}

func localStageInput(in PrincipalLLMRoleInput) PrincipalLLMRoleInput {
	in.Unused = false
	in.Inherit = false
	if in.Official && strings.TrimSpace(in.Model) == "" {
		in.Model = botLLMModel
	}
	return in
}

// localRuntimeChoice is what a local MaClawSrv runs. A stage that was never
// saved uses MaClaw official.
func localRuntimeChoice(choice ownerBotLLM) ownerBotLLM {
	stage := func(role *ownerLLMOverride) *ownerLLMOverride {
		if role == nil || (!role.Official && strings.TrimSpace(role.Name) == "") {
			return &ownerLLMOverride{Official: true, Model: botLLMModel}
		}
		if role.Official && strings.TrimSpace(role.Model) == "" {
			cp := *role
			cp.Model = botLLMModel
			return &cp
		}
		return role
	}
	var local *localStageLLM
	if choice.Local != nil {
		local = choice.Local
	}
	out := ownerBotLLM{Mode: corelib.MaclawGoLLMModeCustom}
	if local == nil {
		out.Foreground = stage(nil)
		out.Background = stage(nil)
		out.ComputerUse = stage(nil)
		out.Grounder = stage(nil)
		return out
	}
	out.Foreground = stage(local.Foreground)
	out.Background = stage(local.Background)
	out.ComputerUse = stage(local.ComputerUse)
	out.Grounder = stage(local.Grounder)
	// An unset decision stays unset: the decision follows the foreground
	// model instead of being pinned to the official route.
	out.Decision = local.Decision
	return out
}

func normalizeOwnerLLMRole(role string, in PrincipalLLMRoleInput, prev ownerBotLLM, grounder bool) (*ownerLLMOverride, error) {
	if in.Inherit || in.Unused || (grounder && !in.Official && strings.TrimSpace(in.Name) == "" && strings.TrimSpace(in.Model) == "") {
		if !grounder && in.Unused {
			return nil, fmt.Errorf("%w: only the grounding model can be unused", ErrInvalidInput)
		}
		return nil, nil
	}
	if !grounder && strings.TrimSpace(in.Name) == "" && !in.Official && strings.TrimSpace(in.Model) == "" {
		return nil, nil
	}
	if in.Official {
		model := strings.TrimSpace(in.Model)
		if model == "" || len(model) > 128 || strings.ContainsAny(model, "\r\n") {
			return nil, fmt.Errorf("%w: llm provider model is required", ErrInvalidInput)
		}
		return &ownerLLMOverride{Official: true, Model: model}, nil
	}
	one, err := normalizeCustomProvider(PrincipalLLMInput{
		Mode: "custom", Name: in.Name, URL: in.URL, Key: in.Key, Model: in.Model,
		Protocol: in.Protocol, WireAPI: in.WireAPI,
		AuthType: in.AuthType, RefreshToken: in.RefreshToken, TokenExpiresAt: in.TokenExpiresAt,
	}, prev, roleOverride(prev, role))
	if err != nil {
		return nil, err
	}
	return one, nil
}

func roleOverride(choice ownerBotLLM, role string) *ownerLLMOverride {
	switch role {
	case "background":
		return choice.Background
	case "computer_use":
		return choice.ComputerUse
	case "grounder":
		return choice.Grounder
	case "decision":
		return choice.Decision
	default:
		return choice.Foreground
	}
}

// storedProviderKey is a key Hub already holds for this provider name on any
// role. A later save can move that provider between roles without sending the
// key again.
func storedProviderKey(choice ownerBotLLM, name string) string {
	for _, role := range []*ownerLLMOverride{choice.Foreground, choice.Background, choice.ComputerUse, choice.Grounder, choice.Decision} {
		if role == nil || role.Official || !corelib.MaclawLLMProviderNameEqual(role.Name, name) {
			continue
		}
		if key := strings.TrimSpace(role.Key); key != "" {
			return key
		}
	}
	return ""
}

func consistentRoleProviders(roles ...*ownerLLMOverride) error {
	seen := map[string]*ownerLLMOverride{}
	for _, role := range roles {
		if role == nil || role.Official {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(role.Name))
		prev, ok := seen[key]
		if !ok {
			seen[key] = role
			continue
		}
		if prev.URL != role.URL || prev.Key != role.Key || prev.Protocol != role.Protocol || prev.WireAPI != role.WireAPI ||
			prev.AuthType != role.AuthType || prev.RefreshToken != role.RefreshToken || prev.TokenExpiresAt != role.TokenExpiresAt {
			return fmt.Errorf("%w: llm provider %s is inconsistent across roles", ErrInvalidInput, role.Name)
		}
	}
	return nil
}

func ownerBotLLMStamp(choice ownerBotLLM) string {
	if choice.Mode != corelib.MaclawGoLLMModeCustom {
		return ""
	}
	hash := sha256.New()
	for _, role := range []*ownerLLMOverride{choice.Foreground, choice.Background, choice.ComputerUse, choice.Grounder, choice.Decision} {
		_, _ = io.WriteString(hash, principalLLMStamp(role)+"\n")
	}
	return hex.EncodeToString(hash.Sum(nil))
}

// localDesktopLLMStamp names the four stages a local MaClawSrv actually runs.
// It stays off the cloud stamp: the two destinations are written separately.
func localDesktopLLMStamp(choice ownerBotLLM) string {
	runtime := localRuntimeChoice(choice)
	hash := sha256.New()
	for _, role := range []*ownerLLMOverride{runtime.Foreground, runtime.Background, runtime.ComputerUse, runtime.Grounder, runtime.Decision} {
		_, _ = io.WriteString(hash, principalLLMStamp(role)+"\n")
	}
	return hex.EncodeToString(hash.Sum(nil))
}

// roleProfilePin is the MaClawSrv maclaw_llm_profiles entry for one custom role.
// The id is the legacy name id so it matches the provider row this push writes
// even when that row has no separate durable id.
func roleProfilePin(role *ownerLLMOverride) map[string]any {
	name := botLLMProviderName
	model := ""
	if role != nil {
		model = strings.TrimSpace(role.Model)
		if !role.Official && strings.TrimSpace(role.Name) != "" {
			name = strings.TrimSpace(role.Name)
		}
	}
	return map[string]any{
		"inherit_hub": false,
		"provider_id": corelib.MaclawLLMLegacyProviderID(name),
		"model":       model,
	}
}

func customRoleProfiles(existing any, choice ownerBotLLM) map[string]any {
	profiles := map[string]any{}
	if raw, ok := existing.(map[string]any); ok {
		for key, value := range raw {
			profiles[key] = value
		}
	}
	setRolePin(profiles, "foreground", choice.Foreground)
	setRolePin(profiles, "background", choice.Background)
	setRolePin(profiles, "computer_use", choice.ComputerUse)
	setRolePin(profiles, "grounder", choice.Grounder)
	setRolePin(profiles, "decision", choice.Decision)
	return profiles
}

// dropUnresolvedProfiles removes pins that name a provider this push did not
// write. A previous cloud push can leave an administrator provider id in an
// unrelated profile; that provider and its key are no longer on this machine.
func dropUnresolvedProfiles(profiles map[string]any, providers []map[string]any) map[string]any {
	known := map[string]struct{}{}
	for _, entry := range providers {
		if id, _ := entry["id"].(string); strings.TrimSpace(id) != "" {
			known[strings.TrimSpace(id)] = struct{}{}
		}
		if name, _ := entry["name"].(string); strings.TrimSpace(name) != "" {
			known[corelib.MaclawLLMLegacyProviderID(name)] = struct{}{}
		}
	}
	for key, value := range profiles {
		pin, ok := value.(map[string]any)
		if !ok {
			continue
		}
		id, _ := pin["provider_id"].(string)
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := known[id]; !ok {
			delete(profiles, key)
		}
	}
	return profiles
}

func setRolePin(profiles map[string]any, key string, role *ownerLLMOverride) {
	if role == nil {
		delete(profiles, key)
		return
	}
	profiles[key] = roleProfilePin(role)
}

func clearRoleProfiles(app map[string]any) {
	raw, ok := app["maclaw_llm_profiles"].(map[string]any)
	if !ok || raw == nil {
		return
	}
	next := map[string]any{}
	for key, value := range raw {
		next[key] = value
	}
	delete(next, "foreground")
	delete(next, "background")
	delete(next, "computer_use")
	delete(next, "grounder")
	delete(next, "decision")
	if len(next) == 0 {
		delete(app, "maclaw_llm_profiles")
		return
	}
	app["maclaw_llm_profiles"] = next
}

// choiceForPush copies choice so a custom provider whose name already names a
// row in existing is written under a different name. The stored choice keeps
// the name the GUI shows. MaClawSrv returns the first name match, and a role
// pin also matches the legacy id of that name, so reusing the tenant name
// would run the role on the tenant key.
func choiceForPush(choice ownerBotLLM, existing []map[string]any) ownerBotLLM {
	have := make([]string, 0, len(existing)+4)
	for _, entry := range existing {
		if name, _ := entry["name"].(string); strings.TrimSpace(name) != "" {
			have = append(have, strings.TrimSpace(name))
		}
	}
	assigned := map[string]string{}
	rewrite := func(role *ownerLLMOverride) *ownerLLMOverride {
		if role == nil || role.Official || strings.TrimSpace(role.Name) == "" {
			return role
		}
		key := strings.ToLower(strings.TrimSpace(role.Name))
		wire, ok := assigned[key]
		if !ok {
			wire = uniqueOwnerProviderName(role.Name, have)
			assigned[key] = wire
			have = append(have, wire)
		}
		if wire == strings.TrimSpace(role.Name) {
			return role
		}
		cp := *role
		cp.Name = wire
		return &cp
	}
	out := choice
	out.Foreground = rewrite(choice.Foreground)
	out.Background = rewrite(choice.Background)
	out.ComputerUse = rewrite(choice.ComputerUse)
	out.Grounder = rewrite(choice.Grounder)
	out.Decision = rewrite(choice.Decision)
	return out
}

const ownerProviderNameMaxRunes = 64

// uniqueOwnerProviderName keeps the display name when it is free. A taken
// name, including a Zhipu alias of one, gets a stable suffix. The result
// stays inside the catalog's rune cap. A candidate that is already in have
// is not returned: append would skip that row and the role pin would bind
// the earlier key.
func uniqueOwnerProviderName(name string, have []string) string {
	name = strings.TrimSpace(name)
	if candidate, ok := freeOwnerProviderName(name, have); ok {
		return candidate
	}
	for n := 1; n < ownerProviderNameMaxRunes; n++ {
		if candidate, ok := freeOwnerProviderName(fitOwnerProviderName(name, ownerProviderSuffix(n)), have); ok {
			return candidate
		}
	}
	// Numbered suffixes were all occupied. Walk digests of the display name
	// until one is free. The seed does not include have, so provider order
	// does not change the wire name. A 16-hex digest is not a reserved name
	// and fits the rune cap, and have is finite, so this finds one.
	sum := sha256.Sum256([]byte(strings.ToLower(name)))
	for n := 0; ; n++ {
		sum = sha256.Sum256(append(sum[:], byte(n), byte(n>>8)))
		if candidate, ok := freeOwnerProviderName(hex.EncodeToString(sum[:8]), have); ok {
			return candidate
		}
	}
}

func ownerProviderSuffix(n int) string {
	if n <= 1 {
		return " · owner"
	}
	return fmt.Sprintf(" · owner %d", n)
}

func freeOwnerProviderName(candidate string, have []string) (string, bool) {
	candidate = strings.TrimSpace(candidate)
	if candidate == "" || utf8.RuneCountInString(candidate) > ownerProviderNameMaxRunes || providerNameTaken(candidate, have) {
		return "", false
	}
	return candidate, true
}

func fitOwnerProviderName(name, suffix string) string {
	room := ownerProviderNameMaxRunes - utf8.RuneCountInString(suffix)
	if room < 1 {
		runes := []rune(suffix)
		if len(runes) > ownerProviderNameMaxRunes {
			runes = runes[:ownerProviderNameMaxRunes]
		}
		return string(runes)
	}
	runes := []rune(name)
	if len(runes) > room {
		runes = runes[:room]
	}
	return strings.TrimRight(string(runes), " ") + suffix
}

func providerNameTaken(name string, have []string) bool {
	if reservedBotLLMName(name) {
		return true
	}
	for _, item := range have {
		if corelib.MaclawLLMProviderNameEqual(item, name) {
			return true
		}
	}
	return false
}

func appendCustomRoleProviders(providers []map[string]any, choice ownerBotLLM) []map[string]any {
	have := make([]string, 0, len(providers)+4)
	for _, entry := range providers {
		if name, _ := entry["name"].(string); strings.TrimSpace(name) != "" {
			have = append(have, strings.TrimSpace(name))
		}
	}
	for _, role := range []*ownerLLMOverride{choice.Foreground, choice.Background, choice.ComputerUse, choice.Grounder, choice.Decision} {
		if role == nil || role.Official {
			continue
		}
		// Same match MaClawSrv uses. A second row whose name only differs by
		// case or a Zhipu alias would lose: lookup returns the first one.
		if providerNameTaken(role.Name, have) {
			continue
		}
		have = append(have, strings.TrimSpace(role.Name))
		entry := map[string]any{
			"id":       corelib.MaclawLLMLegacyProviderID(role.Name),
			"name":     role.Name,
			"url":      role.URL,
			"key":      role.Key,
			"model":    role.Model,
			"protocol": role.Protocol,
		}
		if strings.TrimSpace(role.WireAPI) != "" {
			entry["wire_api"] = role.WireAPI
		}
		// The OAuth grant rides with the row: MaclawSrv reads these json names
		// straight into MaclawLLMProvider and refreshes the grant near expiry.
		if strings.TrimSpace(role.AuthType) != "" {
			entry["auth_type"] = role.AuthType
		}
		if strings.TrimSpace(role.RefreshToken) != "" {
			entry["refresh_token"] = role.RefreshToken
		}
		if role.TokenExpiresAt > 0 {
			entry["token_expires_at"] = role.TokenExpiresAt
		}
		providers = append(providers, entry)
	}
	return providers
}

func applyServiceBotLLMFlat(app map[string]any, settings llmSettings, endpoint, viewerToken string) {
	selected, custom := selectedBotLLMProvider(settings)
	if custom {
		targetURL := selected.URL
		targetKey := selected.Key
		targetProto := selected.Protocol
		if providerauth.NeedsHubRelay(selected.AuthKind, selected.URL) && strings.TrimSpace(endpoint) != "" && strings.TrimSpace(viewerToken) != "" {
			targetURL = botProviderRelayURL(endpoint, selected.ID)
			targetKey = viewerToken
			targetProto = "openai"
		}
		app["maclaw_llm_url"] = targetURL
		app["maclaw_llm_key"] = targetKey
		// The foreground role is the default route: its pinned model, when
		// one is set, must also be what the flat fallback runs, so a stale
		// role pin falls back to the same model instead of the provider's
		// default.
		model := selected.Model
		if settings.Roles.Foreground.Mode == corelib.MaclawHubBotRolePin {
			if override := strings.TrimSpace(settings.Roles.Foreground.Model); override != "" {
				model = override
			}
		}
		app["maclaw_llm_model"] = model
		app["maclaw_llm_protocol"] = targetProto
		app["maclaw_llm_current_provider"] = selected.Name
		return
	}
	app["maclaw_llm_url"] = endpoint
	app["maclaw_llm_key"] = viewerToken
	app["maclaw_llm_model"] = botLLMModel
	delete(app, "maclaw_llm_protocol")
	app["maclaw_llm_current_provider"] = botLLMProviderName
}

// ownerFlatRouteFollowsOwnProvider reports whether the flat route has to
// run on the owner's own provider.
//
// The flat route is the one every path that does not resolve a role reads:
// the assistant turn, the intent tree, the reply rewrite. An owner who chose
// their own model for the foreground role must not have those paths run on
// the MaClaw official service: their configuration says the official service
// is not part of the deal. A role left unset follows the service, so the
// service route stays in place for them.
func ownerFlatRouteFollowsOwnProvider(choice ownerBotLLM) bool {
	if !strings.EqualFold(strings.TrimSpace(choice.Mode), corelib.MaclawGoLLMModeCustom) {
		return false
	}
	fg := choice.Foreground
	if fg == nil || fg.Official {
		return false
	}
	return strings.TrimSpace(fg.URL) != "" && strings.TrimSpace(fg.Key) != "" && strings.TrimSpace(fg.Model) != ""
}

// ownerConfigKeepsOfficialRow reports whether the MaClawSrv keeps the
// official Hub row in its provider list.
//
// The official row is the MaClaw service route. It is in that list for two
// reasons: a role the owner left unset follows the service, and a model
// call that fails fails over to the next configured provider. An owner whose
// models are all their own says the official service is not part of the
// deal, so that row must not be there. A failover would call it, the
// service would answer with a quota refusal, and the turn would keep going
// on a model the owner never chose.
func ownerConfigKeepsOfficialRow(choice ownerBotLLM) bool {
	if !strings.EqualFold(strings.TrimSpace(choice.Mode), corelib.MaclawGoLLMModeCustom) {
		return true
	}
	// A role the owner left unset follows the service, and the service
	// route is the official one.
	if choice.Foreground == nil || choice.Background == nil || choice.ComputerUse == nil {
		return true
	}
	for _, role := range []*ownerLLMOverride{choice.Foreground, choice.Background, choice.ComputerUse, choice.Grounder, choice.Decision} {
		if role != nil && role.Official {
			return true
		}
	}
	return false
}

func applyCustomFlat(app map[string]any, choice ownerBotLLM, endpoint, viewerToken string) {
	fg := choice.Foreground
	if fg == nil || fg.Official {
		model := botLLMModel
		if fg != nil && strings.TrimSpace(fg.Model) != "" {
			model = strings.TrimSpace(fg.Model)
		}
		app["maclaw_llm_url"] = endpoint
		app["maclaw_llm_key"] = viewerToken
		app["maclaw_llm_model"] = model
		delete(app, "maclaw_llm_protocol")
		app["maclaw_llm_current_provider"] = botLLMProviderName
		return
	}
	app["maclaw_llm_url"] = fg.URL
	app["maclaw_llm_key"] = fg.Key
	app["maclaw_llm_model"] = fg.Model
	app["maclaw_llm_protocol"] = fg.Protocol
	app["maclaw_llm_current_provider"] = fg.Name
}
