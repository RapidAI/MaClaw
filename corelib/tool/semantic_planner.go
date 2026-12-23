package tool

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// NeedPolarity prevents lexical matches from being treated as requests. A
// mention such as “don't take a screenshot” is Avoid, not Require.
type NeedPolarity string

const (
	NeedRequire  NeedPolarity = "require"
	NeedAvoid    NeedPolarity = "avoid"
	NeedInquire  NeedPolarity = "inquire"
	NeedSimulate NeedPolarity = "simulate"
)

type CapabilityNeed struct {
	ID          string
	Capability  CapabilityID
	Qualifiers  map[string]string
	Polarity    NeedPolarity
	Required    bool
	Confidence  float64
	EvidenceIDs []string
}

// GrantedNeedFromSelection projects one immutable planned selection onto the
// session-governed / continuity need record. NeedID wins; empty NeedID falls
// back to the selection identity so a host cannot invent a later replay key.
func GrantedNeedFromSelection(selection PlannedSelection) CapabilityNeed {
	need := CapabilityNeed{
		ID:         strings.TrimSpace(selection.NeedID),
		Capability: selection.FitProof.MatchedCapability,
		Qualifiers: map[string]string{},
		Polarity:   NeedRequire,
		// Optional is the obligation the planner accepted. A selection that
		// predates the bit stays required, which is what this projection
		// used to hard-code for every selection.
		Required:    !selection.Optional,
		EvidenceIDs: append([]string(nil), selection.EvidenceIDs...),
	}
	if len(need.EvidenceIDs) == 0 {
		need.EvidenceIDs = nil
	}
	for key, value := range selection.FitProof.QualifierBindings {
		need.Qualifiers[key] = value
	}
	if need.ID == "" {
		need.ID = strings.TrimSpace(selection.ID)
	}
	return need
}

// GrantedNeedsFromPlan projects planner-granted selections into capability
// needs. GUI session-governed persist, headless SessionGovernedTaskStore, and
// continuity open-need projection share this so a later continuation cannot
// drift which NeedID or qualifier set it replays.
func GrantedNeedsFromPlan(plan ToolPlan) []CapabilityNeed {
	if len(plan.Selections) == 0 {
		return nil
	}
	needs := make([]CapabilityNeed, 0, len(plan.Selections))
	for _, selection := range plan.Selections {
		needs = append(needs, GrantedNeedFromSelection(selection))
	}
	return needs
}

// CloneCapabilityNeed copies Qualifiers and EvidenceIDs so a persist/load
// cycle cannot share maps with the live plan.
func CloneCapabilityNeed(value CapabilityNeed) CapabilityNeed {
	result := value
	result.Qualifiers = CloneNeedQualifiers(value.Qualifiers)
	result.EvidenceIDs = append([]string(nil), value.EvidenceIDs...)
	return result
}

// CloneNeedQualifiers copies a qualifier map. Empty input yields nil so persist
// and planning keys cannot share a live map.
func CloneNeedQualifiers(values map[string]string) map[string]string {
	if len(values) == 0 {
		return nil
	}
	clone := make(map[string]string, len(values))
	for key, value := range values {
		clone[key] = value
	}
	return clone
}

// NeedQualifierKey is the stable identity of a qualifier map for sibling
// dedup. Keys are sorted; empty input yields the empty string.
func NeedQualifierKey(values map[string]string) string {
	if len(values) == 0 {
		return ""
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, strings.TrimSpace(key)+"="+strings.TrimSpace(values[key]))
	}
	return strings.Join(parts, "\x1f")
}

// CloneCapabilityNeeds copies a need slice. Empty input yields nil.
func CloneCapabilityNeeds(needs []CapabilityNeed) []CapabilityNeed {
	if len(needs) == 0 {
		return nil
	}
	out := make([]CapabilityNeed, 0, len(needs))
	for _, need := range needs {
		out = append(out, CloneCapabilityNeed(need))
	}
	return out
}

// CapabilityNeedsContain reports whether any granted need names capability.
// GUI document/audio ingress and headless reviewed-host NeedPresent scans
// share this so a host cannot miss a family the other would see.
func CapabilityNeedsContain(needs []CapabilityNeed, capability CapabilityID) bool {
	for _, need := range needs {
		if need.Capability == capability {
			return true
		}
	}
	return false
}

// CapabilityNeedsContainAny reports whether any granted need names one of
// capabilities. Empty capabilities yields false.
func CapabilityNeedsContainAny(needs []CapabilityNeed, capabilities ...CapabilityID) bool {
	for _, capability := range capabilities {
		if CapabilityNeedsContain(needs, capability) {
			return true
		}
	}
	return false
}

// GrantedNeedStillCovered reports whether a persisted need may still be
// replayed. A non-nil registry fail-closes on unknown capabilities; covered
// is the current rule-table identity set so a retired mapping cannot revive
// a grant.
func GrantedNeedStillCovered(need CapabilityNeed, covered map[CapabilityID]bool, registry *CapabilityRegistry) bool {
	if registry != nil {
		if _, ok := registry.Lookup(need.Capability); !ok {
			return false
		}
	}
	return covered[need.Capability]
}

// FilterGrantedNeedsStillCovered keeps granted needs that are still covered
// and clones them so replay cannot share maps with the live plan.
func FilterGrantedNeedsStillCovered(needs []CapabilityNeed, covered map[CapabilityID]bool, registry *CapabilityRegistry) []CapabilityNeed {
	kept := make([]CapabilityNeed, 0, len(needs))
	for _, need := range needs {
		if GrantedNeedStillCovered(need, covered, registry) {
			kept = append(kept, need)
		}
	}
	return CloneCapabilityNeeds(kept)
}

// CloneRoutingFact copies Attributes so policy/planning cannot share a live map.
func CloneRoutingFact(fact RoutingFact) RoutingFact {
	fact.Attributes = CloneNeedQualifiers(fact.Attributes)
	return fact
}

// CloneRoutingFacts copies a fact slice. Empty input yields nil.
func CloneRoutingFacts(facts []RoutingFact) []RoutingFact {
	if len(facts) == 0 {
		return nil
	}
	out := make([]RoutingFact, 0, len(facts))
	for _, fact := range facts {
		out = append(out, CloneRoutingFact(fact))
	}
	return out
}

// CloneRoutingConstraint copies Attributes so policy/planning cannot share a live map.
func CloneRoutingConstraint(constraint RoutingConstraint) RoutingConstraint {
	constraint.Attributes = CloneNeedQualifiers(constraint.Attributes)
	return constraint
}

// CloneRoutingConstraints copies a constraint slice. Empty input yields nil.
func CloneRoutingConstraints(constraints []RoutingConstraint) []RoutingConstraint {
	if len(constraints) == 0 {
		return nil
	}
	out := make([]RoutingConstraint, 0, len(constraints))
	for _, constraint := range constraints {
		out = append(out, CloneRoutingConstraint(constraint))
	}
	return out
}

type FactAuthority string

const (
	AuthorityUser    FactAuthority = "user_assertion"
	AuthorityChannel FactAuthority = "channel_adapter"
	AuthorityPolicy  FactAuthority = "policy"
	AuthorityRuntime FactAuthority = "runtime"
)

type RoutingFact struct {
	ID         string
	Kind       string
	Attributes map[string]string
	// Artifact binds an artifact_available fact to its complete, host-issued
	// provenance. Attributes remain useful diagnostic metadata, but are never
	// sufficient to authorize content consumption.
	Artifact   *ArtifactBinding
	Authority  FactAuthority
	ValidUntil time.Time
}

// RoutingConstraint only narrows what planning may do. It cannot name a tool
// to force it into the model surface.
type RoutingConstraint struct {
	ID         string
	Capability CapabilityID
	Effect     string // deny, require_confirmation, require_channel
	Attributes map[string]string
	Authority  FactAuthority
	ValidUntil time.Time
}

// PlanningBudget bounds how many required selections the planner may keep.
// Zero MaxSelections means unlimited. Required selections stay wave-closed:
// the limiter keeps a closed prefix or reports budget_exceeded /
// planning_budget_exceeded. Optional leftovers are filled one selection at a
// time and omitted, not unmet.
type PlanningBudget struct {
	MaxSelections   int
	MaxSchemaTokens int
}

// NewPlanningBudget clamps negative limits to zero so GUI and srv do not
// copy a second constructor. Zero still means unlimited at Plan time.
func NewPlanningBudget(maxSelections, maxSchemaTokens int) PlanningBudget {
	if maxSelections < 0 {
		maxSelections = 0
	}
	if maxSchemaTokens < 0 {
		maxSchemaTokens = 0
	}
	return PlanningBudget{MaxSelections: maxSelections, MaxSchemaTokens: maxSchemaTokens}
}

type RouteRequest struct {
	RootTaskID   string
	SessionID    string
	TurnID       string
	ChannelScope string
	Snapshot     ToolCatalogSnapshot
	Needs        []CapabilityNeed
	Facts        []RoutingFact
	Constraints  []RoutingConstraint
	// Pins narrow one capability to one installed dynamic provider the user
	// named. They are produced by the host from the turn text and never by the
	// model, and they relax no gate: a pinned provider that is not Ready is
	// not selectable, which is what makes the outcome explicit instead of a
	// silent substitution under a shared prompt name. See ProviderPin.
	Pins   []ProviderPin
	Budget PlanningBudget
	Now    time.Time
	// ReadyMCPMutationsOnPartialCatalog lets a Ready MCP provider run while
	// its kind coverage is still incomplete. The host sets it for an
	// installed server whose own tools/list finished. A sibling that is
	// still starting keeps the family watermark and must not hide this
	// call. The default leaves mutating providers fail-closed. A provider
	// that is not Ready stays ineligible either way.
	ReadyMCPMutationsOnPartialCatalog bool
}

type FitProof struct {
	NeedID             string
	ProviderBindingID  string
	MatchedCapability  CapabilityID
	QualifierBindings  map[string]string
	SnapshotGeneration uint64
	Digest             string
}

type PlannedSelection struct {
	ID                     string
	NeedID                 string
	AdapterName            string
	Provider               ProviderBinding
	ParameterAuthorization ParameterAuthorization
	Effects                []EffectClass
	FitProof               FitProof
	// RequiresConfirm is retained only as a compatibility projection for older
	// hosts. New execution code must use the explicit confirmation requirement
	// in Requires, which can be satisfied only by a trusted confirmation fact.
	RequiresConfirm bool
	ConfirmationID  string
	Phase           PlanPhase
	Requires        []string
	Consumes        []ArtifactContract
	Produces        []ArtifactContract
	// ArtifactDependencies binds every required consumed artifact to the
	// producing selection chosen by this immutable plan. Requires controls DAG
	// readiness; this separate edge prevents an executor from treating "any
	// newest matching artifact" in the invocation scope as the dependency.
	ArtifactDependencies []ArtifactDependency
	// EvidenceIDs is why this need was granted. The session residue is rebuilt
	// from selections, and an archetype companion has no id prefix of its own.
	// Dropping the evidence made that download or search the task.
	EvidenceIDs []string
	// Optional is the obligation the planner accepted from CapabilityNeed.Required.
	// Completion reads this bit. Re-resolving the classification does not
	// reproduce needs added after that resolve, and a missing id used to
	// fail closed as a required effect.
	Optional bool `json:",omitempty"`
	// Continuation is set only on the one sibling opened after a budgeted
	// family's published wave was spent. That node is the host's single
	// promise of another call. It is not a new budget: its result must not
	// promise a further call, and another ask must not append a second
	// continuation. Iterative local file writes leave this false; the next
	// edit is a new obligation, not a promise minted by the spent-budget note.
	Continuation bool `json:",omitempty"`
}

// IsLightPromptSafeSelection reports whether an already-planned selection may
// execute under a lightweight prompt profile. This is deliberately based on
// the immutable plan contract, never on an adapter name or opaque grant token.
// Any confirmation dependency or non-read-only declared effect requires the
// full policy path. Empty/unknown effect sets are rejected conservatively.
func IsLightPromptSafeSelection(selection PlannedSelection) bool {
	if selection.RequiresConfirm || strings.TrimSpace(selection.ConfirmationID) != "" {
		return false
	}
	for _, requirement := range selection.Requires {
		if strings.HasPrefix(strings.TrimSpace(requirement), "confirmation:") {
			return false
		}
	}
	return effectsAreReadOnly(selection.Effects)
}

// ArtifactDependency is a typed, immutable producer-to-consumer plan edge.
// ProducerSelection is empty only when the planner has accepted an already
// available trusted artifact fact. Such a fact still requires an exact
// ArtifactRef at execution time; it never authorizes a newest-wins lookup.
type ArtifactDependency struct {
	ProducerSelection string
	// ArtifactID is a trusted RouteState-projected reference for a reused
	// artifact. It is never supplied by the model. Exactly one of
	// ProducerSelection or ArtifactID is set.
	ArtifactID string
	// Artifact is required when ArtifactID names a pre-existing artifact. It
	// commits the plan to the source scope, producer and integrity digest, so a
	// consumer cannot turn an ID into a same-scope lookup primitive.
	Artifact ArtifactBinding
	Contract ArtifactContract
}

// ArtifactBinding is the immutable, payload-free provenance needed to consume
// an already-published artifact. It intentionally omits CreatedAt: publication
// time is diagnostic metadata and must not make a retried plan drift.
type ArtifactBinding struct {
	ID                string
	Kind              string
	MIMEType          string
	IntegrityDigest   string
	ProducerSelection string
	Scope             InvocationScope
}

func ArtifactBindingFromRef(ref ArtifactRef) ArtifactBinding {
	return ArtifactBinding{ID: ref.ID, Kind: ref.Kind, MIMEType: ref.MIMEType, IntegrityDigest: ref.IntegrityDigest, ProducerSelection: ref.ProducerSelection, Scope: ref.Scope}
}

func (binding ArtifactBinding) ArtifactRef() ArtifactRef {
	return ArtifactRef{ID: binding.ID, Kind: binding.Kind, MIMEType: binding.MIMEType, IntegrityDigest: binding.IntegrityDigest, ProducerSelection: binding.ProducerSelection, Scope: binding.Scope}
}

// PlanPhase separates the complete capability plan from the smaller current
// model surface. Delivery is never materialized before its ArtifactRef and
// confirmation dependencies are satisfied.
type PlanPhase string

const (
	PlanPhaseExecution PlanPhase = "execution"
	PlanPhaseDelivery  PlanPhase = "delivery"
)

type UnmetNeed struct {
	NeedID     string
	ReasonCode string
}

// UnmetIsAuthoringFault separates a rule that names something wrong from an
// environment that cannot serve something named correctly.
//
// The distinction only matters for optional needs. An optional need exists to
// say "take this capability if the host has it", so an absent provider or a
// policy denial is the answer working as intended and must not fail the turn.
// A capability the registry does not declare, or a need the descriptor
// rejects, is neither of those: it is a rule that could never be served on any
// host, and letting Required:false swallow it would turn optionality into a
// place for authoring mistakes to hide.
func UnmetIsAuthoringFault(reasonCode string) bool {
	switch reasonCode {
	case "unknown_capability", "invalid_capability_need":
		return true
	default:
		return false
	}
}

const (
	TraceStageSemantics       = "TP0"
	TraceStageFeasibility     = "TP1"
	TraceStageDependency      = "TP2"
	TraceStageOptimization    = "TP3"
	TraceStageMaterialization = "TP4"
	TraceStageBinding         = "TP5"
	TraceStageRecovery        = "TP6"
	TraceStageCatalog         = "TP7"
	TraceStageArtifact        = "TP8"
	TraceStageRendering       = "TP9"
)

// ToolDecision is one planner choice with a stable reason code. It is
// diagnostic metadata and is not part of SnapshotDigest / plan identity.
type ToolDecision struct {
	Stage      string
	Subject    string
	Event      string
	ReasonCode string
	NeedID     string
}

// TraceEvent is the ExplainTrace row for one TP0–TP4 observation.
type TraceEvent struct {
	Stage      string
	Subject    string
	Event      string
	ReasonCode string
}

// ExplainTrace records desensitised planner decisions for the current plan.
// It must not contain user text, paths, parameters, or provider secrets.
type ExplainTrace struct {
	PlanID         string
	SnapshotDigest string
	Events         []TraceEvent
}

// ToolPlan is a deterministic decision artifact. Rendering/execution only use
// its selections; they do not re-run name matching against a mutable catalog.
type ToolPlan struct {
	RootTaskID string
	ID         string
	// SnapshotDigest freezes every planner input that can influence the
	// decision. It is the compare-and-publish guard for RouteState revisions;
	// CatalogGeneration alone is intentionally insufficient.
	SnapshotDigest string
	// CatalogDigest identifies only the immutable provider inventory used by
	// this plan. SnapshotDigest remains the full plan-input identity (needs,
	// facts, constraints and budgets included).
	CatalogDigest     string
	CatalogGeneration uint64
	Selections        []PlannedSelection
	Unmet             []UnmetNeed
	// Omitted records optional needs the host could not serve. They are kept
	// out of Unmet because they must not fail the plan, and kept out of
	// silence because "the model was never offered this capability" is
	// something review and audit have to be able to see after the fact.
	Omitted []UnmetNeed
	// ObligationsRecorded means every selection's Optional bit is the
	// obligation the planner accepted. Completion must not re-resolve the
	// classification: that resolve does not include needs added or downgraded
	// after it, and a missing id fails closed as required.
	ObligationsRecorded bool
	Decisions           []ToolDecision
	Trace               ExplainTrace
}

// ReadySelections returns only the selections whose declared dependencies are
// already satisfied by trusted execution facts. It is intentionally independent
// from function-call order, allowing a host executor to enforce the plan DAG.
func (p ToolPlan) ReadySelections(satisfied map[string]bool) []PlannedSelection {
	ready := make([]PlannedSelection, 0, len(p.Selections))
	for _, selection := range p.Selections {
		allSatisfied := true
		for _, requirement := range selection.Requires {
			if !satisfied[requirement] {
				allSatisfied = false
				break
			}
		}
		if allSatisfied {
			ready = append(ready, clonePlannedSelection(selection))
		}
	}
	sort.Slice(ready, func(i, j int) bool { return ready[i].ID < ready[j].ID })
	return ready
}

// ConfirmationRequirementID returns the non-model-controlled DAG dependency
// for a selection's approval. It is scoped by ToolPlan.RootTaskID when a
// trusted confirmation fact is evaluated; the plain identifier is never an
// authorization token and may not be supplied as a tool argument.
func ConfirmationRequirementID(needID string) string {
	return "confirmation:" + strings.TrimSpace(needID)
}

// TrustedSatisfiedDependencies projects only trusted runtime/policy/channel
// facts into plan dependencies. User/LLM text and provider output cannot
// satisfy a confirmation requirement. The host must bind every confirmation
// fact to this root task and to the exact requirement ID before this method is
// called; facts without that binding are deliberately ignored.
func (p ToolPlan) TrustedSatisfiedDependencies(facts []RoutingFact, now time.Time) map[string]bool {
	satisfied := make(map[string]bool)
	if strings.TrimSpace(p.RootTaskID) == "" {
		return satisfied
	}
	// A trusted confirmation for a different logical requirement must not be
	// carried into this plan's dependency map. Besides avoiding misleading
	// traces, this prevents an unrelated confirmation fact from becoming a
	// future ready-node prerequisite after a replan or plan merge.
	requiredConfirmations := make(map[string]bool)
	for _, selection := range p.Selections {
		for _, requirement := range selection.Requires {
			if strings.HasPrefix(requirement, "confirmation:") {
				requiredConfirmations[requirement] = true
			}
		}
	}
	for _, fact := range facts {
		if fact.Authority != AuthorityRuntime && fact.Authority != AuthorityPolicy && fact.Authority != AuthorityChannel {
			continue
		}
		if !fact.ValidUntil.IsZero() && now.After(fact.ValidUntil) {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(fact.Kind), "confirmation_granted") {
			continue
		}
		if strings.TrimSpace(fact.Attributes["root_task_id"]) != p.RootTaskID {
			continue
		}
		requirement := strings.TrimSpace(fact.Attributes["confirmation_requirement"])
		if !requiredConfirmations[requirement] {
			continue
		}
		satisfied[requirement] = true
	}
	return satisfied
}

// ToolPlanner selects providers from governed capability contracts. Semantic
// extraction is deliberately outside this type: callers pass typed needs.
type ToolPlanner struct {
	registry *CapabilityRegistry
}

func NewToolPlanner(registry *CapabilityRegistry) *ToolPlanner {
	return &ToolPlanner{registry: registry}
}

func (p *ToolPlanner) Plan(req RouteRequest) (ToolPlan, error) {
	if p == nil || p.registry == nil {
		return ToolPlan{}, fmt.Errorf("tool planner requires a capability registry")
	}
	if req.Now.IsZero() {
		req.Now = time.Now().UTC()
	}
	if strings.TrimSpace(req.RootTaskID) == "" {
		return ToolPlan{}, fmt.Errorf("root task id is required")
	}
	if req.Snapshot.RegistryVersion != p.registry.Version() {
		return ToolPlan{}, fmt.Errorf("catalog registry version %q does not match planner registry %q", req.Snapshot.RegistryVersion, p.registry.Version())
	}
	catalogDigest, err := EffectiveCatalogSnapshotDigest(req.Snapshot)
	if err != nil {
		return ToolPlan{}, err
	}
	plan := ToolPlan{RootTaskID: req.RootTaskID, CatalogDigest: catalogDigest, CatalogGeneration: req.Snapshot.Generation}
	plan.SnapshotDigest = semanticRouteSnapshotDigest(req)
	plan.ID = "plan:" + plan.SnapshotDigest[:24]
	needs := append([]CapabilityNeed(nil), req.Needs...)
	sort.SliceStable(needs, func(i, j int) bool { return needs[i].ID < needs[j].ID })
	seenNeedIDs := make(map[string]struct{}, len(needs))
	for i := range needs {
		needs[i].ID = strings.TrimSpace(needs[i].ID)
		need := needs[i]
		if need.ID == "" {
			return ToolPlan{}, fmt.Errorf("capability need id is required")
		}
		if _, duplicate := seenNeedIDs[need.ID]; duplicate {
			return ToolPlan{}, fmt.Errorf("duplicate capability need id %q", need.ID)
		}
		seenNeedIDs[need.ID] = struct{}{}
		if need.Polarity == "" {
			need.Polarity = NeedRequire
			needs[i].Polarity = NeedRequire
		}
		if need.Polarity == NeedInquire {
			plan.Unmet = append(plan.Unmet, UnmetNeed{NeedID: need.ID, ReasonCode: "clarification_required"})
			continue
		}
		if need.Polarity != NeedRequire {
			continue
		}
		// An optional need is planned exactly like a required one and differs
		// only in what an unservable outcome means. Skipping it here instead
		// — which is what Required:false used to do — made "optional" and
		// "absent" the same thing, so the only expressible rule was one where
		// every capability must be present on every host. That is why a family
		// whose providers are conditionally attached could not be migrated: a
		// single withheld provider collapsed the whole turn.
		record := func(reasonCode string) {
			unmet := UnmetNeed{NeedID: need.ID, ReasonCode: reasonCode}
			if need.Required || UnmetIsAuthoringFault(reasonCode) {
				plan.Unmet = append(plan.Unmet, unmet)
				return
			}
			plan.Omitted = append(plan.Omitted, unmet)
		}
		descriptor, exists := p.registry.Lookup(need.Capability)
		if !exists || descriptor.Deprecated {
			record("unknown_capability")
			continue
		}
		if err := validateNeed(descriptor, need); err != nil {
			record("invalid_capability_need")
			continue
		}
		if constraintDeniesNeed(req.Constraints, need, req.Now) {
			record("policy_denied")
			continue
		}
		candidate, proof, requiresConfirm, ok := p.bestProvider(req, descriptor, need)
		if !ok {
			// The turn named an implementation for this capability. Report that
			// before any catalog-wide reason: the capability may be perfectly
			// well covered by a sibling, and falling through to
			// "no_feasible_provider" would tell the host to keep the turn
			// alive on the very substitution the user ruled out.
			if _, pinned := PinForCapability(req.Pins, need.Capability); pinned {
				record(UnmetReasonPinnedProviderUnavailable)
				continue
			}
			// No candidate from an incomplete/stale lifecycle snapshot does not
			// prove that this capability is infeasible. Preserve the distinction
			// so a caller can wait for its bounded refresh or ask for
			// clarification; it must never compensate by exposing a free
			// Skill/MCP gateway.
			if reason := req.Snapshot.Coverage.UnavailabilityReason(); reason != "" {
				record(reason)
				continue
			}
			// A finished negative observation stays in the snapshot with
			// Ready=false. The family can still be complete, so a healthy
			// sibling remains selectable, while a need that only the down
			// provider can serve is not reported as absent.
			if matchingUnreadyProvider(req, descriptor, need) {
				record(CatalogCoverageReasonNotReady)
				continue
			}
			record("no_feasible_provider")
			continue
		}
		selection := PlannedSelection{
			ID:                     "selection:" + need.ID,
			NeedID:                 need.ID,
			AdapterName:            candidate.AdapterName,
			Provider:               candidate.Binding,
			ParameterAuthorization: candidate.ParameterAuthorization,
			Effects:                append([]EffectClass(nil), candidate.Effects...),
			FitProof:               proof,
			RequiresConfirm:        requiresConfirm,
			Phase:                  planPhaseForCapability(need.Capability),
			Consumes:               append([]ArtifactContract(nil), candidate.Consumes...),
			Produces:               append([]ArtifactContract(nil), candidate.Produces...),
			EvidenceIDs:            append([]string(nil), need.EvidenceIDs...),
			Optional:               !need.Required,
		}
		if requiresConfirm {
			selection.ConfirmationID = ConfirmationRequirementID(need.ID)
			selection.Requires = append(selection.Requires, selection.ConfirmationID)
		}
		plan.Selections = append(plan.Selections, selection)
	}
	attachArtifactDependencies(&plan, req.Facts, req.Now)
	attachLookupGenerateDependencies(&plan, needs)
	attachScheduleDispatchDependencies(&plan)
	attachGenerateCurrentDeliverDependencies(&plan)
	attachGenerateMailboxSendDependencies(&plan)
	attachRenderCurrentVoiceDeliverDependencies(&plan)
	attachCaptureCurrentImageDeliverDependencies(&plan)
	attachLiveDataVisualDependencies(&plan, needs)
	applyPlanningBudget(&plan, req.Budget, needs)
	recordExplainTrace(&plan, needs)
	plan.ObligationsRecorded = true
	return plan, nil
}

// IsWebLookupCapability reports whether a need fetches public web evidence.
// Conversation reuse and tool-result provenance use this, not the clock:
// a prior web_search must not drop a required current_time leg.
func IsWebLookupCapability(capability CapabilityID) bool {
	id := strings.TrimSpace(string(capability))
	return strings.HasPrefix(id, "information.search.") || id == string(CapabilityInformationFetchWeb)
}

// IsLookupCapability reports whether a need produces evidence another
// selection may wait for. Search, fetch, and the clock are the after-edge
// lookup family: generate_pdf and live-data render bind to one successful
// invocation, not to the whole repeat ceiling.
func IsLookupCapability(capability CapabilityID) bool {
	id := strings.TrimSpace(string(capability))
	return IsWebLookupCapability(capability) || id == "information.current_time"
}

// AliasableLookupSelection reports a light-safe web-search selection whose
// query schema can share a stable model name. Fetch wants a URL and
// current_time takes no query; aliasing those would fail validation and
// consume the one-shot grant.
func AliasableLookupSelection(selection PlannedSelection) bool {
	if !IsLightPromptSafeSelection(selection) {
		return false
	}
	id := strings.TrimSpace(string(selection.FitProof.MatchedCapability))
	return strings.HasPrefix(id, "information.search.")
}

// SoleLiveLookupGrantName returns the unique live grant when it is an
// aliasable lookup. Zero, many, or a non-search live grant yields empty.
func SoleLiveLookupGrantName(plan ToolPlan, grants map[string]InvocationGrant) string {
	live := SoleLiveGrantName(grants)
	if live == "" {
		return ""
	}
	grant, ok := grants[live]
	if !ok {
		return ""
	}
	selection, ok := PlanSelectionByID(plan, grant.SelectionID)
	if !ok || !AliasableLookupSelection(selection) {
		return ""
	}
	return live
}

// IsDocumentGenerateFile reports the reviewed document-generation capability.
// Host skip filters and planner generate-after-lookup edges both use this.
func IsDocumentGenerateFile(capability CapabilityID) bool {
	return strings.EqualFold(strings.TrimSpace(string(capability)), "document.generate.file")
}

// IsDocumentRead reports the reviewed local-document-read capability.
// GUI trusted-document binding and headless reviewed document-read share this.
func IsDocumentRead(capability CapabilityID) bool {
	return strings.EqualFold(strings.TrimSpace(string(capability)), "document.read.local")
}

// BindDocumentReadFormat stamps the ingress format onto a document-read need.
// Other capabilities are returned unchanged so a host can map the helper over
// a mixed need list after UniqueTrustedInputCount.
func BindDocumentReadFormat(need CapabilityNeed, format string) CapabilityNeed {
	if !IsDocumentRead(need.Capability) {
		return need
	}
	need.Qualifiers = map[string]string{"format": strings.TrimSpace(format)}
	return need
}

// InTurnArtifactProducerPresent reports whether this turn already produces an
// artifact that current-channel deliver should consume instead of ingress.
// Document generate always counts; hosts pass extra producer capabilities
// (office write on GUI IM, audio/visual capture on headless).
func InTurnArtifactProducerPresent(needs []CapabilityNeed, extra ...CapabilityID) bool {
	for _, need := range needs {
		if IsDocumentGenerateFile(need.Capability) {
			return true
		}
	}
	return CapabilityNeedsContainAny(needs, extra...)
}

func isScheduleAdministerLocal(capability CapabilityID) bool {
	return strings.TrimSpace(string(capability)) == string(CapabilityScheduleAdministerLocal)
}

func isScheduleDispatchChannel(capability CapabilityID) bool {
	return strings.TrimSpace(string(capability)) == string(CapabilityScheduleDispatchChannel)
}

func isCurrentChannelFileDeliver(capability CapabilityID, qualifiers map[string]string) bool {
	if strings.TrimSpace(string(capability)) != "artifact.deliver.current_channel" {
		return false
	}
	format := strings.TrimSpace(qualifiers["format"])
	return format == "file" || format == ""
}

func isAudioRenderSpeech(capability CapabilityID) bool {
	return strings.TrimSpace(string(capability)) == "audio.render.speech"
}

func isCurrentChannelVoiceDeliver(capability CapabilityID, qualifiers map[string]string) bool {
	if strings.TrimSpace(string(capability)) != "artifact.deliver.current_channel" {
		return false
	}
	return strings.TrimSpace(qualifiers["format"]) == "voice"
}

func isVisualCaptureDesktop(capability CapabilityID) bool {
	return strings.TrimSpace(string(capability)) == "visual.capture.desktop"
}

func isVisualRenderLiveData(capability CapabilityID) bool {
	return strings.TrimSpace(string(capability)) == "visual.render.live_data"
}

func isCurrentChannelImageDeliver(capability CapabilityID, qualifiers map[string]string) bool {
	if strings.TrimSpace(string(capability)) != "artifact.deliver.current_channel" {
		return false
	}
	return strings.TrimSpace(qualifiers["format"]) == "image"
}

// familyBaseSelectionIDs returns one selection ID per repeat family among
// matching selections: the earliest remaining sibling. Ceiling siblings
// (id#02…) are an exposure budget, not extra after-edge obligations; if
// the historical base was omitted, the lowest remaining ID still unlocks
// the producer after one successful invocation.
func familyBaseSelectionIDs(selections []PlannedSelection, match func(PlannedSelection) bool) []string {
	best := make(map[string]string)
	for _, selection := range selections {
		if !match(selection) {
			continue
		}
		family := SelectionRepeatFamily(selection)
		if current, exists := best[family]; exists && current <= selection.ID {
			continue
		}
		best[family] = selection.ID
	}
	ids := make([]string, 0, len(best))
	for _, id := range best {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func requiredLookupBaseSelectionIDs(plan *ToolPlan, needs []CapabilityNeed) []string {
	if plan == nil {
		return nil
	}
	requiredFamilies := make(map[string]bool, len(needs))
	for _, need := range needs {
		if need.Required && IsLookupCapability(need.Capability) {
			requiredFamilies[RepeatFamilyKey(need.ID)] = true
		}
	}
	return familyBaseSelectionIDs(plan.Selections, func(selection PlannedSelection) bool {
		return IsLookupCapability(selection.FitProof.MatchedCapability) && requiredFamilies[SelectionRepeatFamily(selection)]
	})
}

func requireSelectionIDs(plan *ToolPlan, dependant func(PlannedSelection) bool, required []string) {
	if plan == nil || len(required) == 0 {
		return
	}
	for i := range plan.Selections {
		if !dependant(plan.Selections[i]) {
			continue
		}
		plan.Selections[i].Requires = appendUniqueRequirements(plan.Selections[i].Requires, required)
	}
}

// attachGenerateCurrentDeliverDependencies records a capability-level after
// edge: PDF generate must complete before current-channel file deliver so
// deliver consumes the published ArtifactRef. Echo-only turns have no
// generate selection and are unchanged. Repeat generate siblings are a
// ceiling; deliver waits for the family base, then consumes the latest
// artifact of that family.
func attachGenerateCurrentDeliverDependencies(plan *ToolPlan) {
	if plan == nil {
		return
	}
	requireSelectionIDs(plan, func(selection PlannedSelection) bool {
		return isCurrentChannelFileDeliver(selection.FitProof.MatchedCapability, selection.FitProof.QualifierBindings)
	}, familyBaseSelectionIDs(plan.Selections, func(selection PlannedSelection) bool {
		return IsDocumentGenerateFile(selection.FitProof.MatchedCapability)
	}))
}

// attachGenerateMailboxSendDependencies records the same kind of after edge
// for a mailbox send that shares the turn with a new PDF. The send tool can
// attach only a workspace file, and that file is named in the generate
// result. Listing both tools together lets the model send before the file
// exists. A send with no generate selection stays immediately ready.
func attachGenerateMailboxSendDependencies(plan *ToolPlan) {
	if plan == nil {
		return
	}
	requireSelectionIDs(plan, func(selection PlannedSelection) bool {
		return selection.FitProof.MatchedCapability == CapabilityMessageSendMailbox
	}, familyBaseSelectionIDs(plan.Selections, func(selection PlannedSelection) bool {
		return IsDocumentGenerateFile(selection.FitProof.MatchedCapability)
	}))
}

// attachRenderCurrentVoiceDeliverDependencies records a capability-level
// after edge: speech render must complete before current-channel voice
// deliver so deliver consumes the published ArtifactRef. Echo-only voice
// turns have no render selection and are unchanged. Image/file deliver
// are not wired to this edge.
func attachRenderCurrentVoiceDeliverDependencies(plan *ToolPlan) {
	if plan == nil {
		return
	}
	requireSelectionIDs(plan, func(selection PlannedSelection) bool {
		return isCurrentChannelVoiceDeliver(selection.FitProof.MatchedCapability, selection.FitProof.QualifierBindings)
	}, familyBaseSelectionIDs(plan.Selections, func(selection PlannedSelection) bool {
		return isAudioRenderSpeech(selection.FitProof.MatchedCapability)
	}))
}

// attachCaptureCurrentImageDeliverDependencies records a capability-level
// after edge: desktop capture must complete before current-channel image
// deliver so deliver consumes the published ArtifactRef. Echo-only image
// turns have no capture selection and are unchanged. File/voice deliver
// are not wired to this edge.
func attachCaptureCurrentImageDeliverDependencies(plan *ToolPlan) {
	if plan == nil {
		return
	}
	requireSelectionIDs(plan, func(selection PlannedSelection) bool {
		return isCurrentChannelImageDeliver(selection.FitProof.MatchedCapability, selection.FitProof.QualifierBindings)
	}, familyBaseSelectionIDs(plan.Selections, func(selection PlannedSelection) bool {
		return isVisualCaptureDesktop(selection.FitProof.MatchedCapability)
	}))
}

// attachLiveDataVisualDependencies closes the realtime image pipeline:
// trusted lookup facts -> host renderer -> current-channel image delivery.
// The renderer receives no model-controlled source, path, URL, or bytes; it
// consumes only host-recorded lookup evidence and publishes an ArtifactRef.
//
// Only the REQUIRED lookup family's base sibling gates the renderer,
// mirroring attachLookupGenerateDependencies. Optional offers and repeat
// ceiling siblings (declared MaxInvocations or a raised bundle budget)
// must not all complete before the renderer can run.
func attachLiveDataVisualDependencies(plan *ToolPlan, needs []CapabilityNeed) {
	if plan == nil {
		return
	}
	lookupIDs := requiredLookupBaseSelectionIDs(plan, needs)
	renderIDs := familyBaseSelectionIDs(plan.Selections, func(selection PlannedSelection) bool {
		return isVisualRenderLiveData(selection.FitProof.MatchedCapability)
	})
	if len(renderIDs) == 0 {
		return
	}
	requireSelectionIDs(plan, func(selection PlannedSelection) bool {
		return isVisualRenderLiveData(selection.FitProof.MatchedCapability)
	}, lookupIDs)
	requireSelectionIDs(plan, func(selection PlannedSelection) bool {
		return isCurrentChannelImageDeliver(selection.FitProof.MatchedCapability, selection.FitProof.QualifierBindings)
	}, renderIDs)
}

func appendUniqueRequirements(current, required []string) []string {
	seen := make(map[string]bool, len(current)+len(required))
	for _, requirement := range current {
		seen[requirement] = true
	}
	for _, requirement := range required {
		if !seen[requirement] {
			current = append(current, requirement)
			seen[requirement] = true
		}
	}
	sort.Strings(current)
	return current
}

// attachLookupGenerateDependencies wires a REQUIRED lookup as a prerequisite
// of document generation: a weather-style PDF must be rendered from fetched
// evidence, never from model memory. This is independent of artifact
// consume/produce matching. Hosts may omit the lookup need before Plan when
// the conversation already has same-topic facts; this edge then does not
// exist. An OPTIONAL lookup need (the deterministic composite companion a
// document-producing turn always carries) does not gate generation — it is an
// offer the model may use, and holding generate_pdf hostage to an uncalled
// optional search would dead-lock pure-content turns.
//
// Repeat siblings of a required lookup are an exposure ceiling, not extra
// prerequisites: the earliest remaining sibling of each required family is
// attached. Waiting for id#02…#05 dead-locks generate on unused refinements.
func attachLookupGenerateDependencies(plan *ToolPlan, needs []CapabilityNeed) {
	requireSelectionIDs(plan, func(selection PlannedSelection) bool {
		return IsDocumentGenerateFile(selection.FitProof.MatchedCapability)
	}, requiredLookupBaseSelectionIDs(plan, needs))
}

// attachScheduleDispatchDependencies records a capability-level after edge:
// local administer must complete before the independent dispatch selection
// registers a due-time delivery intent. Dispatch never writes Delivery onto
// the administer schema; the edge only orders host-owned work.
func attachScheduleDispatchDependencies(plan *ToolPlan) {
	if plan == nil {
		return
	}
	requireSelectionIDs(plan, func(selection PlannedSelection) bool {
		return isScheduleDispatchChannel(selection.FitProof.MatchedCapability)
	}, familyBaseSelectionIDs(plan.Selections, func(selection PlannedSelection) bool {
		return isScheduleAdministerLocal(selection.FitProof.MatchedCapability)
	}))
}

const reasonOptionalBudgetOmitted = "optional_budget_omitted"

// applyPlanningBudget keeps a closed required-wave prefix that fits
// MaxSelections, then fills leftover slots/tokens with optional selections
// one at a time. A later required wave that does not fit is budget_exceeded.
// If even the first required wave cannot fit, every remaining required
// selection is planning_budget_exceeded and optional is not filled. Unlimited
// budget still partitions so Selections start with required.
func applyPlanningBudget(plan *ToolPlan, budget PlanningBudget, needs []CapabilityNeed) {
	if plan == nil || len(plan.Selections) == 0 {
		return
	}
	required, optional := partitionRequiredOptionalSelections(plan.Selections, needs)
	if budget.MaxSelections <= 0 && budget.MaxSchemaTokens <= 0 {
		plan.Selections = append(required, optional...)
		return
	}
	kept := make([]PlannedSelection, 0, len(plan.Selections))
	if len(required) > 0 {
		waves := selectionDependencyWaves(required)
		if planningWaveExceedsBudget(nil, waves[0], budget) {
			plan.Selections = nil
			for _, wave := range waves {
				for _, selection := range wave {
					plan.Unmet = append(plan.Unmet, UnmetNeed{NeedID: selection.NeedID, ReasonCode: "planning_budget_exceeded"})
				}
			}
			omitOptionalBudgetOverflow(plan, optional)
			return
		}
		var dropped []PlannedSelection
		for i, wave := range waves {
			if planningWaveExceedsBudget(kept, wave, budget) {
				for _, rest := range waves[i:] {
					dropped = append(dropped, rest...)
				}
				break
			}
			kept = append(kept, wave...)
		}
		for _, selection := range dropped {
			plan.Unmet = append(plan.Unmet, UnmetNeed{NeedID: selection.NeedID, ReasonCode: "budget_exceeded"})
		}
	}
	keptIDs := make(map[string]bool, len(kept)+len(optional))
	for _, selection := range kept {
		keptIDs[selection.ID] = true
	}
	for _, wave := range selectionDependencyWaves(optional) {
		for _, selection := range wave {
			if optionalSelectionParentMissing(selection, keptIDs) || planningWaveExceedsBudget(kept, []PlannedSelection{selection}, budget) {
				plan.Omitted = append(plan.Omitted, UnmetNeed{NeedID: selection.NeedID, ReasonCode: reasonOptionalBudgetOmitted})
				continue
			}
			kept = append(kept, selection)
			keptIDs[selection.ID] = true
		}
	}
	plan.Selections = kept
}

func partitionRequiredOptionalSelections(selections []PlannedSelection, needs []CapabilityNeed) (required, optional []PlannedSelection) {
	requiredByNeed := make(map[string]bool, len(needs))
	known := make(map[string]bool, len(needs))
	for _, need := range needs {
		requiredByNeed[need.ID] = need.Required
		known[need.ID] = true
	}
	for _, selection := range selections {
		if !known[selection.NeedID] || requiredByNeed[selection.NeedID] {
			required = append(required, selection)
			continue
		}
		optional = append(optional, selection)
	}
	return required, optional
}

func optionalSelectionParentMissing(selection PlannedSelection, keptIDs map[string]bool) bool {
	for _, requirement := range selection.Requires {
		if strings.HasPrefix(requirement, "selection:") && !keptIDs[requirement] {
			return true
		}
	}
	return false
}

func omitOptionalBudgetOverflow(plan *ToolPlan, optional []PlannedSelection) {
	if plan == nil {
		return
	}
	for _, selection := range optional {
		plan.Omitted = append(plan.Omitted, UnmetNeed{NeedID: selection.NeedID, ReasonCode: reasonOptionalBudgetOmitted})
	}
}

func planningWaveExceedsBudget(kept, wave []PlannedSelection, budget PlanningBudget) bool {
	if budget.MaxSelections <= 0 && budget.MaxSchemaTokens <= 0 {
		return false
	}
	// Repeat-ceiling siblings share one family schema and are issued one at a
	// time. They must not consume a selection or schema slot of their own, or
	// a read-12 family crowds out the later required wave.
	haveFamilies, haveTokens := budgetChargeAgainst(nil, kept)
	addFamilies, addTokens := budgetChargeAgainst(kept, wave)
	if budget.MaxSelections > 0 && haveFamilies+addFamilies > budget.MaxSelections {
		return true
	}
	if budget.MaxSchemaTokens > 0 && haveTokens+addTokens > budget.MaxSchemaTokens {
		return true
	}
	return false
}

func plannedFamilyKey(selection PlannedSelection) string {
	return SelectionRepeatFamily(selection)
}

func selectionFamilySchemaTokens(selection PlannedSelection) int {
	total := 24
	total += 8 * len(selection.ParameterAuthorization.AllowedFields)
	if strings.TrimSpace(selection.ParameterAuthorization.Digest) != "" {
		total += 4
	}
	return total
}

// budgetChargeAgainst counts families in extra that are not already present in
// base. The token charge is one schema per new family.
func budgetChargeAgainst(base, extra []PlannedSelection) (families, tokens int) {
	seen := make(map[string]struct{}, len(base)+len(extra))
	for _, selection := range base {
		seen[plannedFamilyKey(selection)] = struct{}{}
	}
	for _, selection := range extra {
		key := plannedFamilyKey(selection)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		families++
		tokens += selectionFamilySchemaTokens(selection)
	}
	return families, tokens
}

// selectionSchemaTokenCost is a conservative, deterministic estimate of the
// CatalogRenderer projection for a selection set. It uses the already-bound
// parameter authorization, never provider descriptions or model text.
func selectionSchemaTokenCost(selections []PlannedSelection) int {
	total := 0
	for _, selection := range selections {
		total += 24
		total += 8 * len(selection.ParameterAuthorization.AllowedFields)
		if strings.TrimSpace(selection.ParameterAuthorization.Digest) != "" {
			total += 4
		}
	}
	return total
}

func selectionDependencyWaves(selections []PlannedSelection) [][]PlannedSelection {
	remaining := make(map[string]PlannedSelection, len(selections))
	for _, selection := range selections {
		remaining[selection.ID] = selection
	}
	waves := make([][]PlannedSelection, 0, len(selections))
	for len(remaining) > 0 {
		wave := make([]PlannedSelection, 0, len(remaining))
		for _, selection := range remaining {
			ready := true
			for _, requirement := range selection.Requires {
				if _, blocked := remaining[requirement]; blocked {
					ready = false
					break
				}
			}
			if ready {
				wave = append(wave, selection)
			}
		}
		if len(wave) == 0 {
			for _, selection := range remaining {
				wave = append(wave, selection)
			}
		}
		sort.Slice(wave, func(i, j int) bool { return wave[i].ID < wave[j].ID })
		waves = append(waves, wave)
		for _, selection := range wave {
			delete(remaining, selection.ID)
		}
	}
	return waves
}

func recordExplainTrace(plan *ToolPlan, needs []CapabilityNeed) {
	if plan == nil {
		return
	}
	decisions := make([]ToolDecision, 0, len(needs)+len(plan.Selections)+len(plan.Unmet))
	appendDecision := func(stage, subject, event, reason, needID string) {
		decisions = append(decisions, ToolDecision{
			Stage: stage, Subject: subject, Event: event, ReasonCode: reason, NeedID: needID,
		})
	}
	for _, need := range needs {
		polarity := need.Polarity
		if polarity == "" {
			polarity = NeedRequire
		}
		if polarity != NeedRequire {
			continue
		}
		reason := "need_required"
		if !need.Required {
			reason = "need_optional"
		}
		appendDecision(TraceStageSemantics, string(need.Capability), "recognized", reason, need.ID)
	}
	if plan.CatalogGeneration > 0 || strings.TrimSpace(plan.SnapshotDigest) != "" {
		appendDecision(TraceStageCatalog, "catalog", "frozen", "snapshot_bound", "")
	}
	for _, selection := range plan.Selections {
		appendDecision(TraceStageFeasibility, string(selection.FitProof.MatchedCapability), "selected", "provider_selected", selection.NeedID)
		appendDecision(TraceStageOptimization, string(selection.FitProof.MatchedCapability), "selected", "highest_quality_provider", selection.NeedID)
		appendDecision(TraceStageMaterialization, string(selection.FitProof.MatchedCapability), "selected", "selection_materialized", selection.NeedID)
		if strings.TrimSpace(selection.FitProof.ProviderBindingID) != "" || strings.TrimSpace(selection.Provider.Kind) != "" {
			appendDecision(TraceStageBinding, string(selection.FitProof.MatchedCapability), "bound", "fit_proof_bound", selection.NeedID)
		}
		if strings.TrimSpace(selection.ParameterAuthorization.Digest) != "" {
			appendDecision(TraceStageRendering, string(selection.FitProof.MatchedCapability), "projected", "canonical_schema_bound", selection.NeedID)
		}
		for _, requirement := range selection.Requires {
			appendDecision(TraceStageDependency, string(selection.FitProof.MatchedCapability), "depends", "after:"+requirement, selection.NeedID)
		}
		for range selection.ArtifactDependencies {
			appendDecision(TraceStageArtifact, string(selection.FitProof.MatchedCapability), "consumes", "artifact_bound", selection.NeedID)
		}
	}
	for _, unmet := range plan.Unmet {
		event := "unmet"
		if unmet.ReasonCode == "policy_denied" {
			event = "denied"
		}
		subject := unmet.NeedID
		for _, need := range needs {
			if need.ID == unmet.NeedID {
				subject = string(need.Capability)
				break
			}
		}
		appendDecision(TraceStageFeasibility, subject, event, unmet.ReasonCode, unmet.NeedID)
		appendDecision(TraceStageMaterialization, subject, event, unmet.ReasonCode, unmet.NeedID)
	}
	// Omitted optional needs get a feasibility row too. They did not fail the
	// plan, but "this host had nothing for that capability" is the reason the
	// model was never offered it, and that has to be answerable from the trace
	// rather than by re-deriving the host's wiring after the fact.
	for _, omitted := range plan.Omitted {
		subject := omitted.NeedID
		for _, need := range needs {
			if need.ID == omitted.NeedID {
				subject = string(need.Capability)
				break
			}
		}
		appendDecision(TraceStageFeasibility, subject, "omitted", omitted.ReasonCode, omitted.NeedID)
	}
	plan.Decisions = decisions
	events := make([]TraceEvent, 0, len(decisions))
	for _, decision := range decisions {
		events = append(events, TraceEvent{
			Stage: decision.Stage, Subject: decision.Subject, Event: decision.Event, ReasonCode: decision.ReasonCode,
		})
	}
	plan.Trace = ExplainTrace{PlanID: plan.ID, SnapshotDigest: plan.SnapshotDigest, Events: events}
}

func planPhaseForCapability(capability CapabilityID) PlanPhase {
	if strings.HasPrefix(string(capability), "artifact.deliver.") {
		return PlanPhaseDelivery
	}
	return PlanPhaseExecution
}

func attachArtifactDependencies(plan *ToolPlan, facts []RoutingFact, now time.Time) {
	if plan == nil {
		return
	}
	blocked := make(map[string]bool)
	recordBlocked := func(selection PlannedSelection) {
		if blocked[selection.ID] {
			return
		}
		blocked[selection.ID] = true
		entry := UnmetNeed{NeedID: selection.NeedID, ReasonCode: "artifact_dependency_missing"}
		if selection.Optional {
			plan.Omitted = append(plan.Omitted, entry)
			return
		}
		plan.Unmet = append(plan.Unmet, entry)
	}
	// Resolve dependencies to a fixed point so blocking an upstream producer
	// cascades to downstream consumers instead of leaving dangling edges.
	for {
		changed := false
		for i := range plan.Selections {
			selection := &plan.Selections[i]
			if blocked[selection.ID] {
				continue
			}
			for _, consumed := range selection.Consumes {
				if !consumed.Required {
					continue
				}
				producerID := ""
				for _, candidate := range plan.Selections {
					if blocked[candidate.ID] || candidate.ID == selection.ID || !producesArtifact(candidate.Produces, consumed) {
						continue
					}
					if producerID == "" || candidate.ID < producerID {
						producerID = candidate.ID
					}
				}
				if producerID != "" {
					continue
				}
				if _, ok := trustedArtifactDependency(facts, consumed, now); ok {
					continue
				}
				recordBlocked(*selection)
				changed = true
				break
			}
		}
		if !changed {
			break
		}
	}
	for i := range plan.Selections {
		selection := &plan.Selections[i]
		if blocked[selection.ID] {
			continue
		}
		for _, consumed := range selection.Consumes {
			if !consumed.Required {
				continue
			}
			producerID := ""
			for _, candidate := range plan.Selections {
				if blocked[candidate.ID] || candidate.ID == selection.ID || !producesArtifact(candidate.Produces, consumed) {
					continue
				}
				if producerID == "" || candidate.ID < producerID {
					producerID = candidate.ID
				}
			}
			if producerID != "" {
				selection.Requires = append(selection.Requires, producerID)
				selection.ArtifactDependencies = append(selection.ArtifactDependencies, ArtifactDependency{ProducerSelection: producerID, Contract: consumed})
				continue
			}
			if source, ok := trustedArtifactDependency(facts, consumed, now); ok {
				selection.ArtifactDependencies = append(selection.ArtifactDependencies, source)
				continue
			}
		}
		sort.Strings(selection.Requires)
		sort.Slice(selection.ArtifactDependencies, func(i, j int) bool {
			left, right := selection.ArtifactDependencies[i], selection.ArtifactDependencies[j]
			if left.ProducerSelection != right.ProducerSelection {
				return left.ProducerSelection < right.ProducerSelection
			}
			if left.ArtifactID != right.ArtifactID {
				return left.ArtifactID < right.ArtifactID
			}
			if left.Contract.Kind != right.Contract.Kind {
				return left.Contract.Kind < right.Contract.Kind
			}
			return left.Contract.MIMEType < right.Contract.MIMEType
		})
	}
	if len(blocked) == 0 {
		return
	}
	kept := plan.Selections[:0]
	for _, selection := range plan.Selections {
		if !blocked[selection.ID] {
			kept = append(kept, selection)
		}
	}
	plan.Selections = kept
}

func trustedArtifactDependency(facts []RoutingFact, consumed ArtifactContract, now time.Time) (ArtifactDependency, bool) {
	var source ArtifactDependency
	for _, fact := range facts {
		if fact.Authority != AuthorityRuntime && fact.Authority != AuthorityChannel {
			continue
		}
		if !fact.ValidUntil.IsZero() && now.After(fact.ValidUntil) {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(fact.Kind), "artifact_available") {
			continue
		}
		binding := fact.Artifact
		if binding == nil {
			// Compatibility facts remain usable for planning tests and older
			// trusted callers, but their resulting dependency is intentionally
			// incomplete and therefore rejected by durable RouteState/execution.
			// A host that wants a materialized surface must publish full binding.
			legacy := ArtifactBinding{ID: strings.TrimSpace(fact.Attributes["artifact_id"]), Kind: strings.TrimSpace(fact.Attributes["kind"]), MIMEType: strings.TrimSpace(fact.Attributes["mime_type"])}
			if legacy.ID == "" {
				continue
			}
			binding = &legacy
		}
		if !ArtifactBindingMatchesContract(*binding, consumed) {
			continue
		}
		candidate := ArtifactDependency{ArtifactID: binding.ID, Artifact: *binding, Contract: consumed}
		if source.ArtifactID != "" && (source.ArtifactID != candidate.ArtifactID || source.Artifact != candidate.Artifact) {
			return ArtifactDependency{}, false
		}
		source = candidate
	}
	return source, source.ArtifactID != ""
}

func producesArtifact(produced []ArtifactContract, consumed ArtifactContract) bool {
	for _, candidate := range produced {
		if ArtifactContractMatches(candidate, consumed) {
			return true
		}
	}
	return false
}

func sameArtifactContract(left, right ArtifactContract) bool {
	return strings.EqualFold(strings.TrimSpace(left.Kind), strings.TrimSpace(right.Kind)) &&
		strings.EqualFold(strings.TrimSpace(left.MIMEType), strings.TrimSpace(right.MIMEType)) &&
		left.Required == right.Required
}

func validArtifactBinding(binding ArtifactBinding) bool {
	if strings.TrimSpace(binding.ID) == "" || strings.TrimSpace(binding.Kind) == "" || strings.TrimSpace(binding.MIMEType) == "" || strings.TrimSpace(binding.IntegrityDigest) == "" || strings.TrimSpace(binding.ProducerSelection) == "" {
		return false
	}
	return ValidateArtifactScope(binding.Scope) == nil
}

func artifactBindingMatchesContract(binding ArtifactBinding, contract ArtifactContract) bool {
	return ArtifactBindingMatchesContract(binding, contract)
}

func canonicalArtifactBinding(binding ArtifactBinding) string {
	return strings.Join([]string{
		strings.TrimSpace(binding.ID), strings.ToLower(strings.TrimSpace(binding.Kind)), strings.ToLower(strings.TrimSpace(binding.MIMEType)),
		strings.TrimSpace(binding.IntegrityDigest), strings.TrimSpace(binding.ProducerSelection), binding.Scope.RootTaskID,
		binding.Scope.PlanID, binding.Scope.SessionID, binding.Scope.TurnID, binding.Scope.PrincipalID,
	}, "\x1e")
}

// validateToolPlanArtifactDependencies makes ArtifactDependency a real plan
// invariant rather than advisory metadata. A required consumer needs exactly
// one source edge per contract; that source is either an in-plan producer or
// one trusted pre-existing ArtifactRef, never a scope-wide artifact search.
func validateToolPlanArtifactDependencies(plan ToolPlan) error {
	selectionIDs := make(map[string]bool, len(plan.Selections))
	for _, selection := range plan.Selections {
		selectionIDs[selection.ID] = true
	}
	for _, selection := range plan.Selections {
		for _, consumed := range selection.Consumes {
			if !consumed.Required {
				continue
			}
			matches := 0
			for _, dependency := range selection.ArtifactDependencies {
				if sameArtifactContract(dependency.Contract, consumed) {
					matches++
				}
			}
			if matches != 1 {
				return fmt.Errorf("artifact_dependency_invalid")
			}
		}
		seen := make(map[string]bool, len(selection.ArtifactDependencies))
		for _, dependency := range selection.ArtifactDependencies {
			producer, artifactID := strings.TrimSpace(dependency.ProducerSelection), strings.TrimSpace(dependency.ArtifactID)
			if (producer == "" && artifactID == "") || (producer != "" && artifactID != "") || !dependency.Contract.Required {
				return fmt.Errorf("artifact_dependency_invalid")
			}
			if artifactID != "" && dependency.Artifact != (ArtifactBinding{}) && (!validArtifactBinding(dependency.Artifact) || dependency.Artifact.ID != artifactID || !artifactBindingMatchesContract(dependency.Artifact, dependency.Contract)) {
				return fmt.Errorf("artifact_dependency_invalid")
			}
			if producer != "" && dependency.Artifact != (ArtifactBinding{}) {
				return fmt.Errorf("artifact_dependency_invalid")
			}
			if producer != "" && (!selectionIDs[producer] || producer == selection.ID) {
				return fmt.Errorf("artifact_dependency_invalid")
			}
			if producer != "" {
				producerFound, requireFound := false, false
				for _, candidate := range plan.Selections {
					if candidate.ID != producer {
						continue
					}
					producerFound = producesArtifact(candidate.Produces, dependency.Contract)
					break
				}
				for _, requirement := range selection.Requires {
					if requirement == producer {
						requireFound = true
						break
					}
				}
				if !producerFound || !requireFound {
					return fmt.Errorf("artifact_dependency_invalid")
				}
			}
			contractFound := false
			for _, consumed := range selection.Consumes {
				if consumed.Required && sameArtifactContract(dependency.Contract, consumed) {
					contractFound = true
					break
				}
			}
			if !contractFound {
				return fmt.Errorf("artifact_dependency_invalid")
			}
			key := producer + "\x00" + artifactID + "\x00" + canonicalArtifactBinding(dependency.Artifact) + "\x00" + canonicalArtifacts([]ArtifactContract{dependency.Contract})
			if seen[key] {
				return fmt.Errorf("artifact_dependency_invalid")
			}
			seen[key] = true
		}
	}
	return nil
}

// ClonePlannedSelection returns a detached copy of one planned node.
// Petition expansion uses it to put a live parent selection back onto a
// child plan without sharing the parent's slices.
func ClonePlannedSelection(in PlannedSelection) PlannedSelection {
	return clonePlannedSelection(in)
}

func clonePlannedSelection(in PlannedSelection) PlannedSelection {
	out := in
	out.ConfirmationID = strings.TrimSpace(in.ConfirmationID)
	out.Effects = append([]EffectClass(nil), in.Effects...)
	out.Requires = append([]string(nil), in.Requires...)
	out.Consumes = append([]ArtifactContract(nil), in.Consumes...)
	out.Produces = append([]ArtifactContract(nil), in.Produces...)
	out.ArtifactDependencies = append([]ArtifactDependency(nil), in.ArtifactDependencies...)
	out.EvidenceIDs = append([]string(nil), in.EvidenceIDs...)
	for i := range out.ArtifactDependencies {
		out.ArtifactDependencies[i].Artifact = in.ArtifactDependencies[i].Artifact
	}
	out.FitProof.QualifierBindings = cloneStringMap(in.FitProof.QualifierBindings)
	return out
}

// validateNeed makes qualifier validation symmetric with catalog publication.
// A semantic extractor can preserve unrecognised text as evidence, but it
// cannot use an undeclared or incomplete qualifier to influence feasibility.
func validateNeed(descriptor CapabilityDescriptor, need CapabilityNeed) error {
	if strings.TrimSpace(string(need.Capability)) == "" {
		return fmt.Errorf("capability is required")
	}
	for qualifier, value := range need.Qualifiers {
		rule, ok := descriptor.Qualifiers[qualifier]
		if !ok {
			return fmt.Errorf("capability %q does not declare qualifier %q", descriptor.ID, qualifier)
		}
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("capability %q qualifier %q is empty", descriptor.ID, qualifier)
		}
		if len(rule.Values) > 0 && !containsFold(rule.Values, value) {
			return fmt.Errorf("capability %q qualifier %q value %q is not allowed", descriptor.ID, qualifier, value)
		}
	}
	for qualifier, rule := range descriptor.Qualifiers {
		if rule.Required && strings.TrimSpace(need.Qualifiers[qualifier]) == "" {
			return fmt.Errorf("capability %q requires qualifier %q", descriptor.ID, qualifier)
		}
	}
	return nil
}

func (p *ToolPlanner) bestProvider(req RouteRequest, descriptor CapabilityDescriptor, need CapabilityNeed) (ProviderSpec, FitProof, bool, bool) {
	candidates := append([]ProviderSpec(nil), req.Snapshot.Providers...)
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].Binding.StableID() < candidates[j].Binding.StableID() })
	pin, pinned := PinForCapability(req.Pins, need.Capability)
	var selected ProviderSpec
	selectedQuality := -1.0
	found := false
	for _, candidate := range candidates {
		// A pin removes every other implementation from this capability's
		// candidate set before any gate is applied. Quality is never consulted:
		// the point of naming an implementation is that a higher- or
		// lower-ranked sibling must not be substituted for it.
		if pinned && !pin.Matches(candidate.Binding) {
			continue
		}
		if !candidate.Classification.plannable() {
			// Fixed control-plane and quarantined entries are catalog coverage
			// records only; they must never become planner candidates even if a
			// hand-built snapshot bypassed the Publish gate.
			continue
		}
		if !providerLifecycleEligible(req, candidate) {
			continue
		}
		if len(candidate.ChannelScopes) > 0 && !containsFold(candidate.ChannelScopes, req.ChannelScope) {
			continue
		}
		if !effectsWithinCapability(candidate.Effects, descriptor.Effects) {
			continue
		}
		for _, provision := range candidate.Provides {
			if provision.Capability != need.Capability || !qualifiersMatch(need.Qualifiers, provision.Qualifiers) {
				continue
			}
			// Selection precedence is: (1) explicit trust tier, (2) declared
			// Quality within the same tier, (3) the pre-sorted immutable binding
			// identity as a deterministic tie-break. A trusted (approved) provider
			// therefore always wins over an unreviewed one even if the unreviewed
			// tool declares a higher Quality, so a future Quality bump on an
			// arbitrary install can never silently outrank a reviewed/host
			// implementation of the same capability.
			candidateRank := candidate.TrustTier.Rank()
			selectedRank := selected.TrustTier.Rank()
			if !found || candidateRank > selectedRank || (candidateRank == selectedRank && provision.Quality > selectedQuality) {
				selected, selectedQuality, found = candidate, provision.Quality, true
			}
		}
	}
	if !found {
		return ProviderSpec{}, FitProof{}, false, false
	}
	proof := FitProof{
		NeedID:             need.ID,
		ProviderBindingID:  selected.Binding.StableID(),
		MatchedCapability:  need.Capability,
		QualifierBindings:  cloneStringMap(need.Qualifiers),
		SnapshotGeneration: req.Snapshot.Generation,
	}
	proof.Digest = fitProofDigest(proof)
	return selected, proof, constraintRequiresConfirm(req.Constraints, need.Capability, req.Now), true
}

// providerLifecycleEligible decides whether one concrete provider may execute
// a candidate. Eligibility is per-provider, not per-kind: a partial or stale
// family inventory fails only the mutating providers that require complete,
// fresh coverage, never reads the whole kind down. Phase 4 removed the prior
// kind-level fail-closed that let a single negative observation collapse every
// sibling of the same kind. A read-only provider that observed positive
// (Ready) may still serve on an incomplete or stale-while-revalidate inventory;
// external and sensitive (mutating) candidates always require complete, fresh
// coverage, so the fail-closed guarantee for state-changing work is preserved.
func providerLifecycleEligible(req RouteRequest, candidate ProviderSpec) bool {
	if !candidate.Ready {
		return false
	}
	coverage := req.Snapshot.Coverage.ForProviderKind(candidate.Binding.Kind)
	switch coverage.State {
	case CatalogCoverageComplete:
		return candidate.ReadyUntil.IsZero() || !req.Now.After(candidate.ReadyUntil)
	case CatalogCoverageStale:
		if !effectsAreReadOnly(candidate.Effects) || coverage.StaleUntil.IsZero() || req.Now.After(coverage.StaleUntil) {
			return false
		}
		// A stale coverage record is the trusted declaration that this exact
		// published entry can be used while refresh is in progress. ReadyUntil
		// may already have elapsed; the bounded StaleUntil is the only allowed
		// extension and is never available to mutating providers.
		return true
	case CatalogCoverageIncomplete:
		// Phase 4: a partial inventory is no longer a basis for failing the
		// whole kind. A provider that observed positive (Ready) and is
		// read-only can still serve. A mutating provider stays fail-closed
		// unless the host set ReadyMCPMutationsOnPartialCatalog for an
		// installed MCP server whose own observation already succeeded.
		// ReadyUntil still bounds the call.
		if !effectsAreReadOnly(candidate.Effects) {
			if !req.ReadyMCPMutationsOnPartialCatalog || !strings.EqualFold(strings.TrimSpace(candidate.Binding.Kind), "mcp") {
				return false
			}
		}
		return candidate.ReadyUntil.IsZero() || !req.Now.After(candidate.ReadyUntil)
	default:
		return false
	}
}

func effectsAreReadOnly(effects []EffectClass) bool {
	return len(effects) == 1 && effects[0] == EffectReadOnly
}

// matchingUnreadyProvider reports a catalogued provider that matches the need
// but is not executable because its own observation finished negative.
// Incomplete family coverage is handled by UnavailabilityReason; this only
// applies once that coverage is closed.
func matchingUnreadyProvider(req RouteRequest, descriptor CapabilityDescriptor, need CapabilityNeed) bool {
	for _, candidate := range req.Snapshot.Providers {
		if candidate.Ready || !candidate.Classification.plannable() {
			continue
		}
		if len(candidate.ChannelScopes) > 0 && !containsFold(candidate.ChannelScopes, req.ChannelScope) {
			continue
		}
		if !effectsWithinCapability(candidate.Effects, descriptor.Effects) {
			continue
		}
		for _, provision := range candidate.Provides {
			if provision.Capability == need.Capability && qualifiersMatch(need.Qualifiers, provision.Qualifiers) {
				return true
			}
		}
	}
	return false
}

func qualifiersMatch(need, provision map[string]string) bool {
	for name, value := range need {
		if !strings.EqualFold(strings.TrimSpace(value), strings.TrimSpace(provision[name])) {
			return false
		}
	}
	return true
}

func effectsWithinCapability(provider, declared []EffectClass) bool {
	for _, effect := range provider {
		found := false
		for _, allowed := range declared {
			if effect == allowed {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func constraintDenies(constraints []RoutingConstraint, capability CapabilityID, now time.Time) bool {
	return constraintDeniesNeed(constraints, CapabilityNeed{Capability: capability}, now)
}

func constraintDeniesNeed(constraints []RoutingConstraint, need CapabilityNeed, now time.Time) bool {
	for _, constraint := range constraints {
		if constraint.Capability != need.Capability || constraint.Effect != "deny" || !trustedConstraintAuthority(constraint.Authority) {
			continue
		}
		if !constraint.ValidUntil.IsZero() && now.After(constraint.ValidUntil) {
			continue
		}
		if !constraintAttributesMatchNeed(constraint.Attributes, need.Qualifiers) {
			continue
		}
		return true
	}
	return false
}

// constraintAttributesMatchNeed treats empty attributes as a capability-wide
// deny. Non-empty attributes are qualifier filters, so format=file does not
// deny format=image on the same capability.
func constraintAttributesMatchNeed(attrs, qualifiers map[string]string) bool {
	if len(attrs) == 0 {
		return true
	}
	for key, value := range attrs {
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		if strings.TrimSpace(qualifiers[key]) != strings.TrimSpace(value) {
			return false
		}
	}
	return true
}

func constraintRequiresConfirm(constraints []RoutingConstraint, capability CapabilityID, now time.Time) bool {
	for _, constraint := range constraints {
		if constraint.Capability == capability && constraint.Effect == "require_confirmation" && trustedConstraintAuthority(constraint.Authority) && (constraint.ValidUntil.IsZero() || !now.After(constraint.ValidUntil)) {
			return true
		}
	}
	return false
}

func trustedConstraintAuthority(authority FactAuthority) bool {
	return authority == AuthorityPolicy || authority == AuthorityRuntime || authority == AuthorityChannel
}

func semanticPlanID(req RouteRequest) string {
	return "plan:" + semanticRouteSnapshotDigest(req)[:24]
}

// semanticRouteSnapshotDigest covers the full planner input vector. It is
// kept separate from the short plan ID so durable revision publication can
// compare the complete digest rather than a truncated display identity.
func semanticRouteSnapshotDigest(req RouteRequest) string {
	// Always derive the catalog component from immutable contents.  Plan calls
	// validate the optional stored claim first; this helper also remains safe
	// for diagnostic callers that construct a RouteRequest directly.
	catalogDigest := CatalogSnapshotDigest(req.Snapshot)
	// v3 adds the pin set. A pin changes which implementation a capability is
	// allowed to resolve to, so a pinned plan and an otherwise identical
	// unpinned plan are different routes and must not share an identity — the
	// route state store keys on PlanID and treats an equal digest as the same
	// route, which would let one of them resurrect the other's selections.
	parts := []string{"semantic-route-snapshot-v3", req.RootTaskID, req.SessionID, req.ChannelScope, req.Snapshot.RegistryVersion, fmt.Sprintf("%d", req.Snapshot.Generation), catalogDigest, req.TurnID,
		"coverage", string(req.Snapshot.Coverage.State), req.Snapshot.Coverage.ReasonCode, canonicalDigestTime(req.Snapshot.Coverage.StaleUntil),
	}
	families := append([]CatalogCoverageFamily(nil), req.Snapshot.Coverage.Families...)
	sort.Slice(families, func(i, j int) bool {
		return canonicalCatalogCoverageFamilyDigest(families[i]) < canonicalCatalogCoverageFamilyDigest(families[j])
	})
	for _, family := range families {
		// ObservedAt is intentionally excluded: it is diagnostic metadata, not
		// a change in the route's semantic meaning. The state/reason/window are
		// authorization-relevant and therefore part of the immutable identity.
		parts = append(parts, "coverage_family", canonicalCatalogCoverageFamilyDigest(family))
	}
	providers := append([]ProviderSpec(nil), req.Snapshot.Providers...)
	sort.Slice(providers, func(i, j int) bool {
		return canonicalProviderDigest(providers[i]) < canonicalProviderDigest(providers[j])
	})
	for _, provider := range providers {
		parts = append(parts, "provider", canonicalProviderDigest(provider))
	}
	needs := append([]CapabilityNeed(nil), req.Needs...)
	sort.Slice(needs, func(i, j int) bool {
		return canonicalNeedDigest(needs[i]) < canonicalNeedDigest(needs[j])
	})
	for _, need := range needs {
		parts = append(parts, "need", canonicalNeedDigest(need))
	}
	constraints := append([]RoutingConstraint(nil), req.Constraints...)
	sort.Slice(constraints, func(i, j int) bool {
		return canonicalConstraintDigest(constraints[i]) < canonicalConstraintDigest(constraints[j])
	})
	for _, constraint := range constraints {
		parts = append(parts, "constraint", canonicalConstraintDigest(constraint))
	}
	if req.Budget.MaxSelections > 0 {
		parts = append(parts, "budget", fmt.Sprintf("%d", req.Budget.MaxSelections))
	}
	if req.Budget.MaxSchemaTokens > 0 {
		parts = append(parts, "schema_budget", fmt.Sprintf("%d", req.Budget.MaxSchemaTokens))
	}
	facts := append([]RoutingFact(nil), req.Facts...)
	sort.Slice(facts, func(i, j int) bool {
		return canonicalFactDigest(facts[i]) < canonicalFactDigest(facts[j])
	})
	for _, fact := range facts {
		parts = append(parts, "fact", canonicalFactDigest(fact))
	}
	// Pins are host-authored narrowing constraints, so they belong to the
	// route's identity for the same reason constraints do. Invalid pins are
	// skipped rather than encoded: they are inert everywhere else, and
	// encoding one would make a typo change a plan's identity for no
	// behavioral reason. Sorted so the digest is order-independent, and
	// deduplicated because a repeated pin resolves exactly like a single one
	// (PinForCapability takes the first) and must not fork identity.
	pins := CloneProviderPins(req.Pins)
	sort.Slice(pins, func(i, j int) bool {
		if pins[i].Capability != pins[j].Capability {
			return pins[i].Capability < pins[j].Capability
		}
		if pins[i].Kind != pins[j].Kind {
			return pins[i].Kind < pins[j].Kind
		}
		return pins[i].ProviderID < pins[j].ProviderID
	})
	previous := ProviderPin{}
	for i, pin := range pins {
		if !pin.valid() {
			continue
		}
		if i > 0 && pin == previous {
			continue
		}
		parts = append(parts, "pin", canonicalPinDigest(pin))
		previous = pin
	}
	return SchemaDigest([]byte(canonicalDigestEncode(parts...)))
}

func canonicalPinDigest(pin ProviderPin) string {
	return canonicalDigestEncode(
		strings.TrimSpace(string(pin.Capability)),
		strings.TrimSpace(pin.Kind),
		strings.TrimSpace(pin.ProviderID),
	)
}

func canonicalNeedDigest(need CapabilityNeed) string {
	return canonicalDigestEncode(
		strings.TrimSpace(need.ID),
		strings.TrimSpace(string(need.Capability)),
		string(need.Polarity),
		fmt.Sprintf("%t", need.Required),
		canonicalDigestStringMap(need.Qualifiers),
	)
}

func canonicalConstraintDigest(constraint RoutingConstraint) string {
	return canonicalDigestEncode(
		strings.TrimSpace(constraint.ID),
		strings.TrimSpace(string(constraint.Capability)),
		strings.TrimSpace(constraint.Effect),
		string(constraint.Authority),
		canonicalDigestTime(constraint.ValidUntil),
		canonicalDigestStringMap(constraint.Attributes),
	)
}

func canonicalFactDigest(fact RoutingFact) string {
	artifact := ""
	if fact.Artifact != nil {
		artifact = canonicalArtifactBindingDigest(*fact.Artifact)
	}
	return canonicalDigestEncode(
		strings.TrimSpace(fact.ID),
		strings.TrimSpace(fact.Kind),
		string(fact.Authority),
		canonicalDigestTime(fact.ValidUntil),
		canonicalDigestStringMap(fact.Attributes),
		artifact,
	)
}

func canonicalArtifactBindingDigest(binding ArtifactBinding) string {
	return canonicalDigestEncode(
		strings.TrimSpace(binding.ID),
		strings.ToLower(strings.TrimSpace(binding.Kind)),
		strings.ToLower(strings.TrimSpace(binding.MIMEType)),
		strings.TrimSpace(binding.IntegrityDigest),
		strings.TrimSpace(binding.ProducerSelection),
		strings.TrimSpace(binding.Scope.RootTaskID),
		strings.TrimSpace(binding.Scope.PlanID),
		strings.TrimSpace(binding.Scope.SessionID),
		strings.TrimSpace(binding.Scope.TurnID),
		strings.TrimSpace(binding.Scope.PrincipalID),
		strings.TrimSpace(binding.Scope.ToolSnapshotID),
	)
}

func canonicalEffects(effects []EffectClass) string {
	values := make([]string, 0, len(effects))
	for _, effect := range effects {
		values = append(values, string(effect))
	}
	sort.Strings(values)
	return strings.Join(values, "\x1f")
}

func canonicalProvisions(provisions []CapabilityProvision) string {
	values := make([]string, 0, len(provisions))
	for _, provision := range provisions {
		values = append(values, strings.Join([]string{string(provision.Capability), canonicalStringMap(provision.Qualifiers), fmt.Sprintf("%.9g", provision.Quality)}, "\x1e"))
	}
	sort.Strings(values)
	return strings.Join(values, "\x1f")
}

func canonicalArtifacts(contracts []ArtifactContract) string {
	values := make([]string, 0, len(contracts))
	for _, contract := range contracts {
		values = append(values, strings.Join([]string{strings.ToLower(strings.TrimSpace(contract.Kind)), strings.ToLower(strings.TrimSpace(contract.MIMEType)), fmt.Sprintf("%t", contract.Required)}, "\x1e"))
	}
	sort.Strings(values)
	return strings.Join(values, "\x1f")
}

func canonicalArtifactDependencies(dependencies []ArtifactDependency) string {
	values := make([]string, 0, len(dependencies))
	for _, dependency := range dependencies {
		values = append(values, strings.Join([]string{
			strings.TrimSpace(dependency.ProducerSelection),
			strings.TrimSpace(dependency.ArtifactID),
			canonicalArtifactBinding(dependency.Artifact),
			strings.ToLower(strings.TrimSpace(dependency.Contract.Kind)),
			strings.ToLower(strings.TrimSpace(dependency.Contract.MIMEType)),
			fmt.Sprintf("%t", dependency.Contract.Required),
		}, "\x1e"))
	}
	sort.Strings(values)
	return strings.Join(values, "\x1f")
}

func canonicalStringMap(values map[string]string) string {
	if len(values) == 0 {
		return ""
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, key+"="+values[key])
	}
	return strings.Join(parts, "\x1f")
}

func fitProofDigest(proof FitProof) string {
	keys := make([]string, 0, len(proof.QualifierBindings))
	for key := range proof.QualifierBindings {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := []string{proof.NeedID, proof.ProviderBindingID, string(proof.MatchedCapability), fmt.Sprintf("%d", proof.SnapshotGeneration)}
	for _, key := range keys {
		parts = append(parts, key+"="+proof.QualifierBindings[key])
	}
	return SchemaDigest([]byte(strings.Join(parts, "\x00")))
}
