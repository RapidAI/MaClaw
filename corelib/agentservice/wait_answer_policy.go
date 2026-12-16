package agentservice

import (
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
)

// Waiting-for-answer policy. A question a bot puts to a person is either:
//
//   - required (the default): the duty waits for the person's own words and
//     never answers itself. Payment, secrets, takeover, deletion, publishing
//     and every irreversible step always land here.
//   - defaultable: the bot explicitly named a safe, reversible option to
//     continue with, and the host applies it after a bounded grace window if
//     the person stays silent. The reply is recorded with a default
//     provenance and the person is told they can still change it.
//   - optional: an informational line; nothing is parked. The host never
//     blocks on it.
const (
	AnswerRequirementRequired    = "required"
	AnswerRequirementDefaultable = "defaultable"
	AnswerRequirementOptional    = "optional"

	// CommitmentAnswerDefaultReason is the wakeup that applies a defaultable
	// answer after the person did not reply in time.
	CommitmentAnswerDefaultReason = "answer_default"

	commitmentEventAnswerDefaultOffered = "answer_default_offered"
	commitmentEventAnswerDefaultApplied = "answer_default_applied"
	commitmentEventAnswerDefaultSkipped = "answer_default_skipped"

	// commitmentEventWaitClarifyIssued records an ambiguity clarification card
	// and the waiting tasks it could belong to (clarify_for). The card expires
	// after commitmentWaitClarifyTTL: a late click must not answer the task by
	// guess, and the original words go through normal intake instead.
	commitmentEventWaitClarifyIssued = "wait_clarify_issued"
	commitmentWaitClarifyTTL         = 30 * time.Minute
)

// commitmentDefaultAnswerAfter is the grace window a defaultable question
// waits before the default is applied. A question may override it with
// default_after_seconds, clamped to the bounds below.
var commitmentDefaultAnswerAfter = 10 * time.Minute

const (
	commitmentDefaultAnswerMinAfter = time.Minute
	commitmentDefaultAnswerMaxAfter = 24 * time.Hour
)

// NormalizeAnswerRequirement applies the host-side safety gate to a
// model-declared default. The model may only make a question defaultable by
// naming an option that already exists, and even then the host downgrades it
// to required for any question whose words touch the deny list, for secrets,
// takeover, handoff and multi-choice asks.
func NormalizeAnswerRequirement(inputType, question string, options []string, defaultOption string, takeover, handoff bool, secretName string, afterSeconds int) (string, string, time.Duration) {
	return NormalizeAnswerRequirementFor(inputType, question, options, "", defaultOption, takeover, handoff, secretName, afterSeconds)
}

// NormalizeAnswerRequirementFor is NormalizeAnswerRequirement with an
// optional requested requirement. "optional" is allowed only for a safe
// informational notice: payment, secrets, takeover, handoff, multi-choice
// and unsafe words always fall back to required so the person is asked.
func NormalizeAnswerRequirementFor(inputType, question string, options []string, requirement, defaultOption string, takeover, handoff bool, secretName string, afterSeconds int) (string, string, time.Duration) {
	after := commitmentDefaultAnswerAfter
	if afterSeconds > 0 {
		after = time.Duration(afterSeconds) * time.Second
	}
	if after < commitmentDefaultAnswerMinAfter {
		after = commitmentDefaultAnswerMinAfter
	}
	if after > commitmentDefaultAnswerMaxAfter {
		after = commitmentDefaultAnswerMaxAfter
	}
	rawRequirement := strings.ToLower(strings.TrimSpace(requirement))
	defaultOption = strings.TrimSpace(defaultOption)
	inputType = strings.ToLower(strings.TrimSpace(inputType))
	declined := func(reason string) (string, string, time.Duration) {
		if rawRequirement == AnswerRequirementOptional || rawRequirement == AnswerRequirementDefaultable || defaultOption != "" {
			requested := rawRequirement
			if requested == "" {
				requested = AnswerRequirementDefaultable
			}
			// A model's declaration can be stricter than the host gate,
			// never looser. Record why a defaultable or optional request
			// was downgraded so a surprising required card stays
			// diagnosable without logging the question or its options.
			log.Printf("[agent] answer requirement downgraded to required: requested=%s reason=%s input_type=%s", requested, reason, inputType)
		}
		return AnswerRequirementRequired, "", after
	}
	requirement = rawRequirement
	if requirement == AnswerRequirementOptional {
		if !agent.AskUserOptionalSafe(inputType, question, options, defaultOption, takeover, handoff, secretName) {
			return declined("optional_unsafe")
		}
		return AnswerRequirementOptional, "", after
	}
	if requirement == AnswerRequirementRequired {
		return AnswerRequirementRequired, "", after
	}
	if defaultOption == "" {
		return declined("missing_default")
	}
	if takeover || handoff || strings.TrimSpace(secretName) != "" {
		return declined("takeover_or_secret")
	}
	switch inputType {
	case "secret", "secret_fill", "multi_choice", "takeover":
		return declined("input_type")
	}
	if len(options) == 0 {
		return declined("no_options")
	}
	matched := ""
	for _, option := range options {
		if strings.TrimSpace(option) == defaultOption {
			matched = strings.TrimSpace(option)
			break
		}
	}
	if matched == "" {
		return declined("default_not_offered")
	}
	if !answerDefaultSafe(question, matched, options) {
		return declined("unsafe_words")
	}
	return AnswerRequirementDefaultable, matched, after
}

func answerDefaultSafe(question, defaultOption string, options []string) bool {
	return agent.AskUserAnswerDefaultSafe(question, defaultOption, options)
}

// AnswerRequirementOrDefault folds the empty value of old rows into the safe
// default: required.
func AnswerRequirementOrDefault(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case AnswerRequirementDefaultable:
		return AnswerRequirementDefaultable
	case AnswerRequirementOptional:
		return AnswerRequirementOptional
	default:
		return AnswerRequirementRequired
	}
}

// AnswerDefaultVisibleNote is the line shown with a defaultable question
// so the person knows the bot will continue with a safe option if they
// stay silent, and that the choice can still be corrected.
func AnswerDefaultVisibleNote(defaultAnswer string, after time.Duration) string {
	defaultAnswer = strings.TrimSpace(defaultAnswer)
	if defaultAnswer == "" {
		return ""
	}
	return "（如果一直没有回复，约 " + formatApproxWait(after) + "后我会按默认「" + defaultAnswer + "」继续；想改随时直接告诉我。）"
}

func formatApproxWait(d time.Duration) string {
	if d < time.Minute {
		d = time.Minute
	}
	mins := int((d + time.Minute - 1) / time.Minute)
	if mins < 60 {
		return strconv.Itoa(mins) + " 分钟"
	}
	hours := mins / 60
	rest := mins % 60
	if rest == 0 {
		return strconv.Itoa(hours) + " 小时"
	}
	return strconv.Itoa(hours) + " 小时 " + strconv.Itoa(rest) + " 分钟"
}

// parsePendingAskTime decodes unix seconds kept in session metadata.
func parsePendingAskTime(raw string) time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}
	}
	if unix, err := strconv.ParseInt(raw, 10, 64); err == nil && unix > 0 {
		return time.Unix(unix, 0).UTC()
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.UTC()
	}
	return time.Time{}
}
