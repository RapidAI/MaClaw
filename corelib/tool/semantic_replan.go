package tool

import (
	"fmt"
	"strings"
)

// ReplanFailureEligible is the closed lifecycle vocabulary for a single
// binding-invalidated child revision. Schema rejection, unknown external
// effects and awaiting receipts are intentionally excluded.
func ReplanFailureEligible(reasonCode string) bool {
	reasonCode = strings.TrimSpace(strings.ToLower(reasonCode))
	return reasonCode == "dynamic_binding_stale" ||
		strings.HasSuffix(reasonCode, "_binding_stale") ||
		strings.HasSuffix(reasonCode, "_bound_execution_unavailable")
}

func childRevisionTurnID(prefix, parentTurnID, discriminator string) string {
	return prefix + ":" + SchemaDigest([]byte(strings.TrimSpace(parentTurnID) + ":" + strings.TrimSpace(discriminator)))[:24]
}

// ReplanTurnID names a binding-recovery child turn. GUI IM replan and
// headless ReplanAfterBindingFailure share this so journal lineage cannot
// collide across hosts.
func ReplanTurnID(parentTurnID string, attempt uint8) string {
	return childRevisionTurnID("replan", parentTurnID, fmt.Sprintf("%d", attempt))
}

// PetitionTurnID names a petition-expansion child turn. It is distinct from
// ReplanTurnID so a petition cannot consume the failure-replan attempt budget.
func PetitionTurnID(parentTurnID, label string) string {
	return childRevisionTurnID("petition", parentTurnID, label)
}

// SelectionIsDynamic reports whether a planned provider is a Skill, MCP, or
// go_module binding. Only those selections may be replaced on a restricted child.
func SelectionIsDynamic(selection PlannedSelection) bool {
	switch strings.ToLower(strings.TrimSpace(selection.Provider.Kind)) {
	case "mcp", "skill", "plugin":
		return true
	default:
		return false
	}
}

// ValidateReplanSubset requires the child to keep the parent RootTaskID and
// the same need/effect/qualifier/phase/confirmation/parameter authority.
func ValidateReplanSubset(parent, child ToolPlan) error {
	if strings.TrimSpace(parent.RootTaskID) == "" || parent.RootTaskID != child.RootTaskID {
		return fmt.Errorf("semantic replan root task mismatch")
	}
	parentByNeed, ok := SelectionsByNeed(parent.Selections)
	if !ok {
		return fmt.Errorf("semantic replan parent needs are not unique")
	}
	childByNeed, ok := SelectionsByNeed(child.Selections)
	if !ok {
		return fmt.Errorf("semantic replan child needs are not unique")
	}
	for needID, selection := range childByNeed {
		prior, ok := parentByNeed[needID]
		if !ok || !sameReplanSelectionAuthority(prior, selection) {
			return fmt.Errorf("semantic replan expands authority")
		}
	}
	if len(childByNeed) != len(parentByNeed) || len(child.Unmet) > 0 {
		return fmt.Errorf("semantic replan does not preserve governed needs")
	}
	return nil
}

// ReplanIsBindingOnlyReplacement admits the one narrow difference 11.3
// allows: a selected dynamic implementation may change after its binding
// became stale. Need, effect, artifact and parameter authority may not grow.
func ReplanIsBindingOnlyReplacement(parent, child ToolPlan) bool {
	if strings.TrimSpace(parent.RootTaskID) == "" || parent.RootTaskID != child.RootTaskID || len(parent.Selections) != len(child.Selections) || len(child.Unmet) > 0 {
		return false
	}
	parentByNeed, ok := SelectionsByNeed(parent.Selections)
	if !ok {
		return false
	}
	childByNeed, ok := SelectionsByNeed(child.Selections)
	if !ok || len(childByNeed) != len(parentByNeed) {
		return false
	}
	for needID, replacement := range childByNeed {
		prior, ok := parentByNeed[needID]
		if !ok {
			return false
		}
		if SelectionAuthorityEqual(prior, replacement) {
			continue
		}
		if !SelectionIsDynamic(prior) || !sameReplanSelectionAuthorityIgnoringProvider(prior, replacement) {
			return false
		}
	}
	return true
}

// SelectionsByNeed makes the need identity a one-to-one correspondence
// across revisions. A count comparison alone is insufficient: a child could
// otherwise repeat one valid need while silently omitting another one.
// Replan subset checks and petition expansion share this so they cannot
// disagree on whether two plans name the same needs.
func SelectionsByNeed(selections []PlannedSelection) (map[string]PlannedSelection, bool) {
	byNeed := make(map[string]PlannedSelection, len(selections))
	for _, selection := range selections {
		needID := strings.TrimSpace(selection.NeedID)
		if needID == "" {
			return nil, false
		}
		if _, exists := byNeed[needID]; exists {
			return nil, false
		}
		byNeed[needID] = selection
	}
	return byNeed, true
}

func sameReplanSelectionAuthorityIgnoringProvider(parent, child PlannedSelection) bool {
	return parent.NeedID == child.NeedID &&
		parent.Phase == child.Phase &&
		parent.RequiresConfirm == child.RequiresConfirm &&
		parent.ConfirmationID == child.ConfirmationID &&
		replanParametersDoNotExpand(parent.ParameterAuthorization, child.ParameterAuthorization) &&
		parent.FitProof.MatchedCapability == child.FitProof.MatchedCapability &&
		QualifiersEqual(parent.FitProof.QualifierBindings, child.FitProof.QualifierBindings) &&
		EffectsEqual(parent.Effects, child.Effects) &&
		ArtifactContractsEqual(parent.Consumes, child.Consumes) &&
		ArtifactContractsEqual(parent.Produces, child.Produces)
}

func replanParametersDoNotExpand(parent, child ParameterAuthorization) bool {
	if parent.CanonicalizerVer == "" || parent.CanonicalizerVer != child.CanonicalizerVer {
		return false
	}
	return authorizedReferencesSubset(parent.AllowedFields, child.AllowedFields) &&
		authorizedReferencesSubset(parent.AllowedTargets, child.AllowedTargets) &&
		authorizedReferencesSubset(parent.AllowedArtifactIDs, child.AllowedArtifactIDs)
}

func authorizedReferencesSubset(parent, child []string) bool {
	allowed := make(map[string]struct{}, len(parent))
	for _, value := range parent {
		allowed[value] = struct{}{}
	}
	for _, value := range child {
		if _, ok := allowed[value]; !ok {
			return false
		}
	}
	return true
}

func sameReplanSelectionAuthority(parent, child PlannedSelection) bool {
	return SelectionAuthorityEqual(parent, child)
}

// SelectionAuthorityEqual reports whether parent and child keep the same
// need/effect/qualifier/parameter authority, including the selected provider.
func SelectionAuthorityEqual(parent, child PlannedSelection) bool {
	return parent.NeedID == child.NeedID &&
		parent.AdapterName == child.AdapterName &&
		parent.Provider.StableID() == child.Provider.StableID() &&
		parent.FitProof.ProviderBindingID == child.FitProof.ProviderBindingID &&
		parent.Phase == child.Phase &&
		parent.RequiresConfirm == child.RequiresConfirm &&
		parent.ConfirmationID == child.ConfirmationID &&
		parameterAuthorizationsEqual(parent.ParameterAuthorization, child.ParameterAuthorization) &&
		parent.FitProof.MatchedCapability == child.FitProof.MatchedCapability &&
		QualifiersEqual(parent.FitProof.QualifierBindings, child.FitProof.QualifierBindings) &&
		EffectsEqual(parent.Effects, child.Effects) &&
		ArtifactContractsEqual(parent.Consumes, child.Consumes) &&
		ArtifactContractsEqual(parent.Produces, child.Produces)
}

// SelectionAuthorityEqualIgnoringProvider is the binding-replacement
// comparison: need, effect, artifact and parameter authority stay, the
// selected dynamic implementation may change.
func SelectionAuthorityEqualIgnoringProvider(parent, child PlannedSelection) bool {
	return sameReplanSelectionAuthorityIgnoringProvider(parent, child)
}

// SelectionAuthorityDrift names the authority fields a child re-plan changed.
// The provider binding is intentionally absent: a refreshed implementation is
// allowed. An empty string means the child kept the parent's authority.
func SelectionAuthorityDrift(parent, child PlannedSelection) string {
	var parts []string
	if parent.NeedID != child.NeedID {
		parts = append(parts, "need "+parent.NeedID+" -> "+child.NeedID)
	}
	if parent.Phase != child.Phase {
		parts = append(parts, "phase "+string(parent.Phase)+" -> "+string(child.Phase))
	}
	if parent.RequiresConfirm != child.RequiresConfirm {
		parts = append(parts, fmt.Sprintf("confirm %v -> %v", parent.RequiresConfirm, child.RequiresConfirm))
	}
	if parent.ConfirmationID != child.ConfirmationID {
		parts = append(parts, "confirmation "+parent.ConfirmationID+" -> "+child.ConfirmationID)
	}
	if !replanParametersDoNotExpand(parent.ParameterAuthorization, child.ParameterAuthorization) {
		parts = append(parts, fmt.Sprintf("params ver %s/%s fields %v -> %v targets %v -> %v artifacts %v -> %v",
			parent.ParameterAuthorization.CanonicalizerVer, child.ParameterAuthorization.CanonicalizerVer,
			parent.ParameterAuthorization.AllowedFields, child.ParameterAuthorization.AllowedFields,
			parent.ParameterAuthorization.AllowedTargets, child.ParameterAuthorization.AllowedTargets,
			parent.ParameterAuthorization.AllowedArtifactIDs, child.ParameterAuthorization.AllowedArtifactIDs))
	}
	if parent.FitProof.MatchedCapability != child.FitProof.MatchedCapability {
		parts = append(parts, "capability "+string(parent.FitProof.MatchedCapability)+" -> "+string(child.FitProof.MatchedCapability))
	}
	if !QualifiersEqual(parent.FitProof.QualifierBindings, child.FitProof.QualifierBindings) {
		parts = append(parts, fmt.Sprintf("qualifiers %v -> %v", parent.FitProof.QualifierBindings, child.FitProof.QualifierBindings))
	}
	if !EffectsEqual(parent.Effects, child.Effects) {
		parts = append(parts, fmt.Sprintf("effects %v -> %v", parent.Effects, child.Effects))
	}
	if !ArtifactContractsEqual(parent.Consumes, child.Consumes) {
		parts = append(parts, fmt.Sprintf("consumes %v -> %v", parent.Consumes, child.Consumes))
	}
	if !ArtifactContractsEqual(parent.Produces, child.Produces) {
		parts = append(parts, fmt.Sprintf("produces %v -> %v", parent.Produces, child.Produces))
	}
	return strings.Join(parts, "; ")
}

// QualifiersEqual reports whether two qualifier maps carry the same keys and
// values. GUI petition expansion and replan authority use this one comparison.
func QualifiersEqual(left, right map[string]string) bool {
	if len(left) != len(right) {
		return false
	}
	for key, value := range left {
		other, ok := right[key]
		if !ok || other != value {
			return false
		}
	}
	return true
}

func sameReplanQualifiers(left, right map[string]string) bool {
	return QualifiersEqual(left, right)
}

// EffectsEqual reports whether two effect lists carry the same multiset.
// GUI petition expansion and replan authority use this one comparison.
func EffectsEqual(left, right []EffectClass) bool {
	if len(left) != len(right) {
		return false
	}
	seen := make(map[EffectClass]int, len(left))
	for _, value := range left {
		seen[value]++
	}
	for _, value := range right {
		seen[value]--
	}
	for _, count := range seen {
		if count != 0 {
			return false
		}
	}
	return true
}

func sameReplanEffects(left, right []EffectClass) bool {
	return EffectsEqual(left, right)
}

// ArtifactContractsEqual reports whether two artifact-contract lists carry
// the same kind/MIME/required multiset.
func ArtifactContractsEqual(left, right []ArtifactContract) bool {
	if len(left) != len(right) {
		return false
	}
	seen := make(map[string]int, len(left))
	for _, value := range left {
		seen[value.Kind+"\x00"+value.MIMEType+fmt.Sprintf("\x00%t", value.Required)]++
	}
	for _, value := range right {
		seen[value.Kind+"\x00"+value.MIMEType+fmt.Sprintf("\x00%t", value.Required)]--
	}
	for _, count := range seen {
		if count != 0 {
			return false
		}
	}
	return true
}
