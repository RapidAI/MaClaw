package agentservice

import (
	"encoding/json"
	"strings"
)

// Host verification facts are runtime-produced evidence, not the model's
// narrative. They travel through run/message metadata as JSON because the
// run metadata contract is intentionally transport-neutral string pairs.
const (
	VerificationFactsKey                = "verification_facts"
	VerificationEvidenceClassKey        = "verification_evidence_class"
	TaskOutcomeEvidenceKey              = "task_outcome_evidence"
	CommitmentVerificationEvidenceKey   = "commitment_verification_evidence"
	CommitmentUnverifiedReasonKey       = "commitment_unverified_reason"
	CommitmentVerificationDowngradedKey = "commitment_verification_downgraded_from"

	VerificationEvidenceHostObserved     = "host_observed"
	VerificationEvidenceHostInferred     = "host_inferred"
	VerificationEvidenceResponseDelivery = "response_delivery"
	VerificationEvidenceUnscoped         = "unscoped_host_evidence"
	VerificationEvidenceNone             = "none"
)

// VerificationFact is one bounded host fact. Summary must already be safe to
// show to the owner; args, tokens, cookies and page contents must never be put
// here. Kind is machine-readable so later verifiers can distinguish a direct
// measurement from an inference based on successful steps.
type VerificationFact struct {
	Kind    string `json:"kind"`
	Source  string `json:"source"`
	Summary string `json:"summary"`
}

// CommitmentVerificationInput is the evidence assessment committed with the
// terminal run projection. Evidence may be non-empty even when it is weaker
// than a direct measurement; EvidenceClass preserves that distinction instead
// of flattening every receipt into the same level of proof.
type CommitmentVerificationInput struct {
	Evidence         string
	EvidenceClass    string
	Facts            []string
	UnverifiedReason string
}

func MarshalVerificationFacts(facts []VerificationFact) string {
	clean := make([]VerificationFact, 0, len(facts))
	for _, fact := range facts {
		fact.Kind = strings.TrimSpace(fact.Kind)
		fact.Source = strings.TrimSpace(fact.Source)
		fact.Summary = strings.TrimSpace(fact.Summary)
		if fact.Kind == "" || fact.Summary == "" {
			continue
		}
		if fact.Source == "" {
			fact.Source = "host"
		}
		clean = append(clean, fact)
		if len(clean) >= 12 {
			break
		}
	}
	if len(clean) == 0 {
		return ""
	}
	raw, err := json.Marshal(clean)
	if err != nil {
		return ""
	}
	return string(raw)
}

func parseVerificationFacts(raw string) []VerificationFact {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var facts []VerificationFact
	if err := json.Unmarshal([]byte(raw), &facts); err == nil {
		out := make([]VerificationFact, 0, len(facts))
		for _, fact := range facts {
			fact.Kind = strings.TrimSpace(fact.Kind)
			fact.Source = strings.TrimSpace(fact.Source)
			fact.Summary = strings.TrimSpace(fact.Summary)
			if fact.Kind != "" && fact.Summary != "" {
				out = append(out, fact)
			}
		}
		return out
	}
	var lines []string
	if err := json.Unmarshal([]byte(raw), &lines); err == nil {
		out := make([]VerificationFact, 0, len(lines))
		for _, line := range lines {
			line = strings.TrimSpace(line)
			if line != "" {
				out = append(out, VerificationFact{Kind: "host_fact", Source: "host", Summary: line})
			}
		}
		return out
	}
	return nil
}

func directVerificationFactKind(kind string) bool {
	switch strings.TrimSpace(kind) {
	case "publish_confirmed", "payment_confirmed", "measurement", "longjob_metric", "artifact_verified", "command_verified", "host_observed":
		return true
	default:
		return false
	}
}

func clipVerificationEvidence(v string, maxRunes int) string {
	v = strings.TrimSpace(v)
	if maxRunes <= 0 {
		maxRunes = 500
	}
	if r := []rune(v); len(r) > maxRunes {
		return string(r[:maxRunes])
	}
	return v
}

func verificationFactLines(facts []VerificationFact) []string {
	out := make([]string, 0, len(facts))
	for _, fact := range facts {
		line := strings.TrimSpace(fact.Kind + ": " + fact.Summary)
		if line == ": " || line == "" {
			continue
		}
		out = append(out, clipVerificationEvidence(line, 180))
		if len(out) >= 8 {
			break
		}
	}
	return out
}

func summarizeVerificationFacts(facts []VerificationFact) string {
	return clipVerificationEvidence(strings.Join(verificationFactLines(facts), "；"), 500)
}

func verificationFactsAllInferred(facts []VerificationFact) bool {
	if len(facts) == 0 {
		return false
	}
	for _, fact := range facts {
		if directVerificationFactKind(fact.Kind) {
			return false
		}
	}
	return true
}

func strongHostOutcomeEvidence(evidence string) bool {
	evidence = strings.TrimSpace(evidence)
	if evidence == "" {
		return false
	}
	lower := strings.ToLower(evidence)
	return strings.HasPrefix(lower, "verified post:") ||
		strings.Contains(lower, "verified by measurement") ||
		strings.Contains(evidence, "已测得 ") ||
		strings.Contains(lower, "confirmed by host") ||
		strings.Contains(lower, "host verified")
}

var commitmentExternalActionTokens = []string{
	"发布", "发表", "发到", "发给", "发送给", "发邮件", "邮件", "短信",
	"下载", "安装", "部署", "支付", "付款", "下单", "购买", "删除", "提交", "上传",
	"publish", "post ", "email", "download", "install", "deploy", "pay", "payment", "order", "purchase", "delete", "submit", "upload",
}

var commitmentNegationTokens = []string{"不要", "别", "不得", "禁止", "无需", "不准", "不能", "do not", "don't", "never"}

func tokenOccurrenceNegated(lower, token string, pos int) bool {
	for _, neg := range commitmentNegationTokens {
		searchStart := pos - 48
		if searchStart < 0 {
			searchStart = 0
		}
		prefix := lower[searchStart:pos]
		if strings.Contains(prefix, neg) {
			return true
		}
	}
	return false
}

func commitmentClauseRequiresExternalAction(clause string) bool {
	lower := strings.ToLower(strings.TrimSpace(clause))
	if lower == "" {
		return false
	}
	for _, token := range commitmentExternalActionTokens {
		token = strings.ToLower(token)
		start := 0
		for {
			idx := strings.Index(lower[start:], token)
			if idx < 0 {
				break
			}
			pos := start + idx
			// “发给我/发送给我” is ordinary response delivery, not an external
			// send. The same words with another recipient remain external.
			if (token == "发给" || token == "发送给") && strings.HasPrefix(lower[pos+len(token):], "我") {
				start = pos + len(token)
				continue
			}
			if !tokenOccurrenceNegated(lower, token, pos) {
				return true
			}
			start = pos + len(token)
		}
	}
	return false
}

// commitmentRequiresExternalEvidence is deliberately narrow. A pure answer is
// verified by durable response delivery, while a request that names an
// external effect needs runtime evidence. Negated constraints such as
// “不要发布” are requirements too, but they do not by themselves prove that an
// external publish had to happen.
func commitmentRequiresExternalEvidence(c Commitment) bool {
	text := strings.TrimSpace(c.OriginalRequest + "\n" + c.CurrentSpec)
	for _, clause := range splitCommitmentRequirementClauses(text) {
		if commitmentClauseRequiresExternalAction(clause) {
			return true
		}
	}
	return false
}

func metadataVerificationFacts(run *Run) []VerificationFact {
	if run == nil || run.Metadata == nil {
		return nil
	}
	return parseVerificationFacts(run.Metadata[VerificationFactsKey])
}

func assessCommitmentVerification(run *Run, c Commitment, externalRequired bool) CommitmentVerificationInput {
	if run == nil {
		return CommitmentVerificationInput{EvidenceClass: VerificationEvidenceNone, UnverifiedReason: "run missing for commitment verification"}
	}
	// A host-measured outcome line outranks inference-only step facts. Some
	// desktop goals are directly measured without producing a publish/payment/
	// metric artifact, so the strong outcome evidence must not be hidden by the
	// fallback desktop_steps_succeeded fact.
	if run.Metadata != nil {
		if evidence := strings.TrimSpace(run.Metadata[TaskOutcomeEvidenceKey]); strongHostOutcomeEvidence(evidence) {
			return CommitmentVerificationInput{
				Evidence:      clipVerificationEvidence(evidence, 500),
				EvidenceClass: VerificationEvidenceHostObserved,
				Facts:         []string{clipVerificationEvidence(evidence, 180)},
			}
		}
	}
	facts := metadataVerificationFacts(run)
	if len(facts) > 0 {
		class := VerificationEvidenceHostObserved
		if verificationFactsAllInferred(facts) {
			class = VerificationEvidenceHostInferred
		}
		return CommitmentVerificationInput{
			Evidence:      summarizeVerificationFacts(facts),
			EvidenceClass: class,
			Facts:         verificationFactLines(facts),
		}
	}
	if !externalRequired && strings.TrimSpace(run.AssistantMessageID) != "" {
		evidence := "assistant response persisted: " + strings.TrimSpace(run.AssistantMessageID)
		return CommitmentVerificationInput{
			Evidence:      evidence,
			EvidenceClass: VerificationEvidenceResponseDelivery,
			Facts:         []string{evidence},
		}
	}
	reason := "completion claim has no host verification facts; model or executor narrative is not acceptance evidence"
	if externalRequired {
		reason = "external-effect completion claim has no host verification facts; model or executor narrative is not acceptance evidence"
	}
	return CommitmentVerificationInput{EvidenceClass: VerificationEvidenceNone, UnverifiedReason: reason}
}

func verificationEvidenceAccepted(class string) bool {
	switch strings.TrimSpace(class) {
	case VerificationEvidenceHostObserved, VerificationEvidenceHostInferred, VerificationEvidenceResponseDelivery:
		return true
	default:
		return false
	}
}

func cleanVerificationFactLines(facts []string) []string {
	out := make([]string, 0, len(facts))
	for _, fact := range facts {
		fact = clipVerificationEvidence(fact, 180)
		if fact != "" {
			out = append(out, fact)
		}
		if len(out) >= 8 {
			break
		}
	}
	return out
}

func commitmentVerificationJSON(source string, input CommitmentVerificationInput, checkedAt int64) string {
	source = strings.TrimSpace(source)
	if source == "" {
		source = "run_receipt"
	}
	class := strings.TrimSpace(input.EvidenceClass)
	if class == "" {
		class = VerificationEvidenceNone
		if strings.TrimSpace(input.Evidence) != "" {
			class = VerificationEvidenceUnscoped
		}
	}
	acceptanceScope := "not_criterion_specific"
	if class == VerificationEvidenceResponseDelivery {
		acceptanceScope = "response_delivery_only"
	} else if class == VerificationEvidenceNone {
		acceptanceScope = "unverified"
	}
	payload := map[string]any{
		"source":            source,
		"evidence":          strings.TrimSpace(input.Evidence),
		"evidence_class":    class,
		"acceptance_scope":  acceptanceScope,
		"facts":             cleanVerificationFactLines(input.Facts),
		"unverified_reason": strings.TrimSpace(input.UnverifiedReason),
		"checked_at":        checkedAt,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return `{"source":"run_receipt","evidence":"","evidence_class":"none","facts":[],"unverified_reason":"verification encoding failed","checked_at":0}`
	}
	return string(raw)
}
