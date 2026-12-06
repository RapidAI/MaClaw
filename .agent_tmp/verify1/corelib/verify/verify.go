// Package verify grades host-produced evidence against acceptance criteria.
//
// The package is deliberately pure: it takes facts and criteria and returns
// coverage. It does not know what a goal is, what a commitment is, or what a
// database is, so the same grading serves the /goal verifying phase, the
// desktop-bot commitment lifecycle, and any other host that has to decide
// whether a completion claim is backed by something the host measured.
//
// The rule this package encodes: a model's own narration is never evidence.
// Only a fact the host produced -- a command exit code, a byte count, an HTTP
// status -- can cover a criterion, and a host measurement that refutes the
// effect contradicts it outright.
//
// The two hosts that use it disagree about where facts come from, so the
// package never produces them. A host that cannot measure a criterion emits no
// fact for it; a host that measured it and saw it fail emits a negative fact.
package verify

import (
	"strings"
)

// Fact kinds. The kind is machine-readable so a grader can tell a direct
// measurement from a weaker observation without parsing the summary text.
const (
	// KindCommandVerified is a command the host ran itself, which exited 0.
	KindCommandVerified = "command_verified"
	// KindCommandFailed is a command the host ran itself, which did not
	// succeed. It is a negative fact: it refutes the criterion it names.
	KindCommandFailed = "command_failed"
	// KindCommandUnverified is a command the host tried to run but could not
	// measure -- it never started, it timed out, or the tool was missing.
	// Uncertainty is not refutation: it never contradicts a criterion, it
	// only leaves it unmeasured.
	KindCommandUnverified = "command_unverified"
	// KindResponseDelivery is the deliverable itself. It is the accepted
	// evidence class for a pure-answer task, where the reply the user reads
	// IS the thing that was asked for.
	KindResponseDelivery = "response_delivery"
	// KindMeasurement is a host measurement of the run outcome that is not
	// attributed to one effect kind.
	KindMeasurement = "measurement"
	// KindHostObserved is a host observation of an external effect.
	KindHostObserved = "host_observed"
	// KindArtifactVerified is a host measurement that a specific artifact
	// exists on disk. It proves only the artifact it names.
	KindArtifactVerified = "artifact_verified"
)

// DirectKinds are the fact kinds that count as a direct host measurement.
// Everything else is inference grade: it may cover a criterion loosely, but it
// never earns the "verified" label.
//
// This is data rather than a switch so a new host can register its own kind
// without editing the grader.
var DirectKinds = map[string]bool{
	KindCommandVerified:  true,
	KindMeasurement:      true,
	KindHostObserved:     true,
	KindArtifactVerified: true,
}

// Coverage grades for one acceptance criterion.
const (
	// CoverageDirect means a direct host measurement covered the criterion.
	CoverageDirect = "direct"
	// CoverageInferred means weaker evidence covered the criterion: the
	// deliverable mentions it, or the host observed that something ran.
	CoverageInferred = "inferred"
	// CoverageNone means nothing covered the criterion.
	CoverageNone = "none"
	// CoverageContradicted means the host measured that the effect did not
	// happen. This is stronger than missing evidence.
	CoverageContradicted = "contradicted"
)

// Acceptance scopes. The scope is the one-word summary of a whole
// assessment; a host uses it to decide whether a completion claim may close.
const (
	// ScopeDirect means every criterion was covered by a direct measurement.
	ScopeDirect = "criterion_direct"
	// ScopeInferred means every criterion was covered, but at least one only
	// by inference.
	ScopeInferred = "criterion_inferred"
	// ScopeUncovered means at least one criterion was uncovered or refuted.
	ScopeUncovered = "criterion_uncovered"
	// ScopeNotCriterionSpecific means there were no criteria to judge.
	ScopeNotCriterionSpecific = "not_criterion_specific"
)

// Fact is one bounded host measurement.
//
// Summary must already be safe to show to the owner: arguments, tokens,
// cookies and page contents never belong here. Kind is machine-readable so a
// grader can tell a direct measurement from an inference.
type Fact struct {
	// Kind is the measurement kind, from the constants above.
	Kind string `json:"kind"`
	// Source names the host component that produced the measurement.
	Source string `json:"source"`
	// Criterion is the acceptance criterion this fact covers. A named fact
	// covers exactly that criterion; an unnamed fact covers a criterion only
	// through kind matching.
	Criterion string `json:"criterion,omitempty"`
	// Summary is a short description of what was measured.
	Summary string `json:"summary"`
}

// Criterion is one acceptance criterion and the fact kinds that can cover it.
type Criterion struct {
	// Text is the criterion as the user or the plan wrote it.
	Text string
	// ExpectedKinds lists the kinds that cover this criterion when the fact
	// does not name it. A criterion backed by a host-run command lists only
	// the command kind, so a delivery fact cannot stand in for a command
	// that never ran.
	ExpectedKinds []string
}

// Coverage is the per-criterion acceptance decision.
type Coverage struct {
	Criterion string `json:"criterion"`
	// ExpectedKinds are the kinds that would cover this criterion.
	ExpectedKinds []string `json:"expected_kinds,omitempty"`
	// Coverage is the grade: direct, inferred, none, or contradicted.
	Coverage string `json:"coverage"`
}

// DirectKind reports whether a kind counts as a direct host measurement.
func DirectKind(kind string) bool {
	return DirectKinds[strings.TrimSpace(kind)]
}

// NegativeKind reports whether a kind refutes its effect instead of
// confirming it.
func NegativeKind(kind string) bool {
	return strings.HasSuffix(strings.TrimSpace(kind), "_failed")
}

// Assess grades every criterion against the facts.
//
// The grader never invents coverage: a criterion whose effect cannot be
// matched to a fact is at best inferred, and a criterion the host measured as
// failed is contradicted no matter what else exists.
func Assess(criteria []Criterion, facts []Fact) []Coverage {
	out := make([]Coverage, 0, len(criteria))
	for _, criterion := range criteria {
		cov := Coverage{
			Criterion:     criterion.Text,
			ExpectedKinds: append([]string(nil), criterion.ExpectedKinds...),
		}
		contradicted := false
		covered := false
		inferred := false
		for _, fact := range facts {
			if !factCoversCriterion(fact, criterion) {
				continue
			}
			if NegativeKind(fact.Kind) {
				contradicted = true
				continue
			}
			if DirectKind(fact.Kind) {
				covered = true
				continue
			}
			inferred = true
		}
		switch {
		case contradicted:
			cov.Coverage = CoverageContradicted
		case covered:
			cov.Coverage = CoverageDirect
		case inferred:
			cov.Coverage = CoverageInferred
		default:
			cov.Coverage = CoverageNone
		}
		out = append(out, cov)
	}
	return out
}

// factCoversCriterion reports whether one fact speaks about this criterion.
//
// A fact that names its criterion belongs to that criterion alone. A fact
// without a name covers a criterion through kind matching. A negative fact
// only ever speaks about a criterion it names: "the command failed" without
// a criterion would otherwise refute every criterion of the same kind.
func factCoversCriterion(fact Fact, criterion Criterion) bool {
	if NegativeKind(fact.Kind) {
		name := strings.TrimSpace(fact.Criterion)
		return name != "" && name == strings.TrimSpace(criterion.Text)
	}
	if name := strings.TrimSpace(fact.Criterion); name != "" {
		return name == strings.TrimSpace(criterion.Text)
	}
	kind := strings.TrimSpace(fact.Kind)
	for _, expected := range criterion.ExpectedKinds {
		if strings.TrimSpace(expected) == kind {
			return true
		}
	}
	return false
}

// Scope summarizes a whole assessment into one acceptance scope.
func Scope(coverage []Coverage) string {
	if len(coverage) == 0 {
		return ScopeNotCriterionSpecific
	}
	scope := ScopeDirect
	for _, cov := range coverage {
		switch cov.Coverage {
		case CoverageNone, CoverageContradicted:
			return ScopeUncovered
		case CoverageInferred:
			scope = ScopeInferred
		}
	}
	return scope
}

// Gaps lists the criteria that are not covered.
//
// An inferred criterion is not a gap: the deliverable mentioning the
// criterion is weak evidence, but it is evidence, and a host that has no
// measurement for a criterion must not deadlock a goal that is otherwise
// done. A missing or refuted criterion is a gap.
func Gaps(coverage []Coverage) []string {
	var gaps []string
	for _, cov := range coverage {
		switch cov.Coverage {
		case CoverageNone, CoverageContradicted:
			gaps = append(gaps, cov.Criterion)
		}
	}
	return gaps
}

// Unverified lists the criteria that are covered by inference only. They are
// reported to the user as "not measured" without blocking completion.
func Unverified(coverage []Coverage) []string {
	var out []string
	for _, cov := range coverage {
		if cov.Coverage == CoverageInferred {
			out = append(out, cov.Criterion)
		}
	}
	return out
}

// AcceptsScope reports whether an acceptance scope may close a completion
// claim. Only an uncovered scope blocks.
func AcceptsScope(scope string) bool {
	return scope != ScopeUncovered
}
