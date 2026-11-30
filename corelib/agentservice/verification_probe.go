package agentservice

import (
	"encoding/json"
	"strings"

	"gopkg.in/yaml.v3"
)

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
	if kind == "" || timedOut || execError || probeObserverMissing(probeOutput) {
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

// probeObserverMissing recognizes the shell's own diagnostic for an absent
// probe binary. That is an execution error in the verifier, not negative
// evidence about the user's artifact: without this distinction a missing
// pdftotext on the desktop "refuted" an already delivered PDF and demoted the
// outcome to unverified.
func probeObserverMissing(result string) bool {
	for _, line := range strings.Split(result, "\n") {
		line = strings.ToLower(strings.TrimSpace(line))
		if line == "" {
			continue
		}
		shell := strings.HasPrefix(line, "bash:") || strings.HasPrefix(line, "sh:") ||
			strings.HasPrefix(line, "zsh:") || strings.Contains(line, "/bin/sh:") || strings.Contains(line, "/bin/bash:")
		if shell && strings.Contains(line, ": command not found") {
			return true
		}
	}
	return false
}

// VerificationProbeToolName is the synthetic tool.result event name for
// host-executed probes. The measured-pool sink keys on this exact name; the
// name is intentionally absent from model-facing tool inventory.
const VerificationProbeToolName = "verification_probe"

type verificationProbeResponseDoc struct {
	Verify []VerificationProbeSpec `yaml:"verify"`
}

// ParseVerificationProbeSpecs extracts the model's verify declaration. The
// declaration is YAML because the model already writes it reliably in plans;
// parsing stays deliberately narrow. Leading prose and a markdown fence are
// tolerated, but once a non-indented line follows the verify block the probe
// section ends, so trailing explanation cannot become a probe.
func ParseVerificationProbeSpecs(text string) []VerificationProbeSpec {
	t := strings.TrimSpace(text)
	if t == "" {
		return nil
	}
	lines := strings.Split(t, "\n")
	if len(lines) > 0 && strings.HasPrefix(strings.TrimSpace(lines[0]), "```") {
		lines = lines[1:]
		if n := len(lines); n > 0 && strings.HasPrefix(strings.TrimSpace(lines[n-1]), "```") {
			lines = lines[:n-1]
		}
	}
	start := -1
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "verify:") {
			start = i
			break
		}
	}
	if start < 0 {
		return nil
	}
	end := len(lines)
	for i := start + 1; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if trimmed == "" {
			continue
		}
		if !strings.HasPrefix(lines[i], " ") && !strings.HasPrefix(lines[i], "\t") {
			end = i
			break
		}
	}
	var doc verificationProbeResponseDoc
	if err := yaml.Unmarshal([]byte(strings.Join(lines[start:end], "\n")), &doc); err != nil {
		return nil
	}
	out := make([]VerificationProbeSpec, 0, len(doc.Verify))
	for _, spec := range doc.Verify {
		spec.Effect = strings.TrimSpace(spec.Effect)
		spec.Target = strings.TrimSpace(spec.Target)
		spec.Probe = strings.TrimSpace(spec.Probe)
		if spec.Effect != "" || spec.Target != "" || spec.Probe != "" {
			out = append(out, spec)
		}
	}
	return out
}

// verificationProbeExecutionEvent is the machine-readable payload embedded in
// a verification_probe tool result. Output is evidence text, not a model
// claim; Kind is the reconciled direct fact kind, empty when the declaration
// was rejected before execution.
type verificationProbeExecutionEvent struct {
	Effect        string `json:"effect"`
	Target        string `json:"target"`
	Probe         string `json:"probe"`
	Kind          string `json:"kind"`
	Output        string `json:"output"`
	ExitCode      int    `json:"exit_code"`
	TimedOut      bool   `json:"timed_out"`
	ExecError     bool   `json:"exec_error"`
	InvalidReason string `json:"invalid_reason,omitempty"`
}

func marshalVerificationProbeExecutionEvent(event verificationProbeExecutionEvent) string {
	data, err := json.Marshal(event)
	if err != nil {
		return "{}"
	}
	return string(data)
}

func verificationProbeFactFromEventPayload(payload map[string]any) *VerificationFact {
	if payload == nil {
		return nil
	}
	name, _ := payload["name"].(string)
	name = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(name)), "core:")
	if name != VerificationProbeToolName {
		return nil
	}
	result, _ := payload["result"].(string)
	var event verificationProbeExecutionEvent
	if err := json.Unmarshal([]byte(result), &event); err != nil {
		return nil
	}
	if strings.TrimSpace(event.Kind) == "" {
		return nil
	}
	return GradeProbeResult(event.Kind, event.Output, event.ExitCode, event.TimedOut, event.ExecError)
}
