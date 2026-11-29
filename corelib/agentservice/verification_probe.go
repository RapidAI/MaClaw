package agentservice

import "strings"

// VerificationProbeSpec is the model-declared, host-executed verification
// probe. The model proposes; the host grades. Effect must reconcile against
// an acceptance criterion's effect kind and Target must appear in that
// criterion's text, or the probe measures something unrelated and is void.
type VerificationProbeSpec struct {
	Effect string `json:"effect"`
	Target string `json:"target"`
	Probe  string `json:"probe"`
}

// probeShellMetaChars are the composition operators that would let a probe
// perform the very effect it claims to observe (“./deploy.sh && echo ok”).
// Genuine observation probes — command -v, test -f, ls, cat, curl -I,
// pip show — never need shell composition, so rejecting these characters
// destroys the probe-is-the-effect attack surface at negligible cost.
const probeShellMetaChars = "&|;><`$(){}[]\n\r"

// ProbeCommandShapeOk reports whether the probe is a single composition-free
// command. It is a necessary condition, not a proof of read-onlyness; the
// design accepts that residual risk because exit-code grading still forces
// the probe to actually observe state.
func ProbeCommandShapeOk(probe string) bool {
	probe = strings.TrimSpace(probe)
	if probe == "" || len(probe) > 300 {
		return false
	}
	return !strings.ContainsAny(probe, probeShellMetaChars)
}

// probeEffectKinds are the effect families a probe may claim. They mirror
// criterionEffectGroups minus the strict publish/payment pair: those already
// have platform-grade measurement and a shell probe is never sufficient for
// an irreversible effect.
var probeEffectKinds = map[string]bool{
	"install": true, "deploy": true, "download": true, "delete": true,
	"submit": true, "upload": true, "message_sent": true,
}

// ReconcileProbeSpec validates a declared probe against the acceptance
// criteria it claims to verify. Returns the direct fact kind the probe can
// produce when valid, or "" when the probe is void: unknown effect family,
// shell composition in the command, or no criterion both carrying the effect
// and naming the target.
func ReconcileProbeSpec(spec VerificationProbeSpec, coverage []CriterionCoverage) string {
	effect := strings.ToLower(strings.TrimSpace(spec.Effect))
	target := strings.TrimSpace(spec.Target)
	if !probeEffectKinds[effect] || target == "" || !ProbeCommandShapeOk(spec.Probe) {
		return ""
	}
	kind := effect + "_verified"
	if effect == "message_sent" {
		kind = "message_sent_confirmed"
	}
	for _, cov := range coverage {
		matched := false
		for _, expected := range cov.ExpectedKinds {
			if expected == kind {
				matched = true
				break
			}
		}
		if matched && strings.Contains(cov.Criterion, target) {
			return kind
		}
	}
	return ""
}

// GradeProbeResult converts a finished probe execution into the fact it
// certifies. Exit 0 is the host-measured positive: the probe really observed
// the state. Non-zero is negative evidence — the strongest signal in the
// system, because the probe specification forced the observation to happen.
// Execution errors and timeouts are neither: the probe never measured, and
// uncertainty must not be recorded as refutation.
func GradeProbeResult(kind, probeOutput string, exitCode int, timedOut, execError bool) *VerificationFact {
	if kind == "" || timedOut || execError {
		return nil
	}
	summary := clipVerificationEvidence("probe: "+probeOutput, 180)
	if exitCode == 0 {
		return &VerificationFact{Kind: kind, Source: "verification_probe", Summary: summary}
	}
	base := strings.TrimSuffix(kind, "_verified")
	base = strings.TrimSuffix(base, "_confirmed")
	return &VerificationFact{Kind: base + "_failed", Source: "verification_probe", Summary: summary}
}
