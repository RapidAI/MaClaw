package guiapp

import (
	"fmt"
	"sort"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/skill"
)

// autoSummaryDraftEvidence is what the recording proves about a learned
// draft, beyond what the draft says about itself.
type autoSummaryDraftEvidence struct {
	// RunnerStepsBefore counts the task steps the trajectory recorded, after
	// orchestration and observation calls were removed.
	RunnerStepsBefore int
	// RunnerStepsAfter counts the steps the GUI skill runner can execute.
	RunnerStepsAfter int
}

// autoSummaryAssessment is the quality gate's verdict on a learned draft.
type autoSummaryAssessment struct {
	Approved bool
	Score    int
	Reasons  []string
}

const (
	// autoSummaryApproveScore is how much verifiable evidence a learned draft
	// needs before it is published as an active skill.
	autoSummaryApproveScore = 2
	// autoSummaryMinRunnerShare is how much of the recorded procedure must
	// survive the runner filter. Below it the surviving steps are a fragment
	// of the task published under the whole task's name.
	autoSummaryMinRunnerShare = 0.6
	autoSummaryMaxSteps       = 30
	// autoSummaryMaxLiteralBytes rejects a step that embeds a whole document
	// or payload: it is one session's data, not a reusable instruction.
	autoSummaryMaxLiteralBytes = 800
	// autoSummaryMaxRequiredArgs rejects a recipe with so many inputs that a
	// later caller cannot fill them in reliably.
	autoSummaryMaxRequiredArgs     = 4
	autoSummaryMinDescriptionRunes = 4
)

// autoSummaryCoverageRejection reports why the steps that survived the runner
// filter are not the recorded procedure, or "" when they are.
func autoSummaryCoverageRejection(before, after int) string {
	if after == 0 {
		return "no runner-executable steps"
	}
	if before <= 0 || after >= before {
		return ""
	}
	if float64(after)/float64(before) < autoSummaryMinRunnerShare {
		return fmt.Sprintf("only %d of %d task steps are runnable by the skill runner; the surviving subset is not the recorded procedure", after, before)
	}
	return ""
}

// assessLearnedSkillDraft is the quality gate for a trajectory-learned skill.
// It judges only what can be verified without executing the draft: the
// recorded procedure, the parameter contract, the description, and the size
// of what would be published. A hard failure rejects the draft outright; the
// score then decides whether the remaining evidence is enough to publish.
//
// The former gate scored a hard-coded simulated success, so every draft that
// reached it was approved. This one can refuse.
func assessLearnedSkillDraft(draft *skill.SkillYAMLFile, ev autoSummaryDraftEvidence) autoSummaryAssessment {
	return assessLearnedSkillDraftCore(draft, ev, true)
}

// refuseLearnedSkillDraftBeforeBrief reports a draft the brief cannot rescue.
// The brief supplies a description and lifts inputs. It cannot add a step or
// bring back a dropped one, cannot shrink a literal or repair the placeholder
// contract, and lifting only adds a required argument, which can lower the
// score and never raise it. So every refusal but the description check holds
// after the brief as well: such a draft must not spend a model call.
func refuseLearnedSkillDraftBeforeBrief(draft *skill.SkillYAMLFile, ev autoSummaryDraftEvidence) (autoSummaryAssessment, bool) {
	assessment := assessLearnedSkillDraftCore(draft, ev, false)
	return assessment, !assessment.Approved
}

func assessLearnedSkillDraftCore(draft *skill.SkillYAMLFile, ev autoSummaryDraftEvidence, requireDescription bool) autoSummaryAssessment {
	assessment := autoSummaryAssessment{}
	if draft == nil {
		assessment.Reasons = append(assessment.Reasons, "draft is nil")
		return assessment
	}
	description := strings.TrimSpace(draft.Description)
	if requireDescription && (len([]rune(description)) < autoSummaryMinDescriptionRunes || !learnedSkillTextHasContent(description)) {
		assessment.Reasons = append(assessment.Reasons, "description says too little to name a task")
	}
	steps := len(draft.Steps)
	if steps == 0 {
		assessment.Reasons = append(assessment.Reasons, "no steps")
	} else if steps > autoSummaryMaxSteps {
		assessment.Reasons = append(assessment.Reasons, fmt.Sprintf("%d steps exceed the %d-step limit", steps, autoSummaryMaxSteps))
	}
	assessment.Reasons = append(assessment.Reasons, learnedSkillContractRejections(draft)...)
	assessment.Reasons = append(assessment.Reasons, learnedSkillCredentialRejections(draft)...)
	for i, step := range draft.Steps {
		if size := largestLearnedSkillLiteral(step.Params); size > autoSummaryMaxLiteralBytes {
			assessment.Reasons = append(assessment.Reasons, fmt.Sprintf("step[%d] embeds a %d-byte literal", i, size))
		}
	}
	if len(assessment.Reasons) > 0 {
		return assessment
	}

	multiStep := steps >= 2 && steps <= 12
	if multiStep {
		// A procedure, not one command and not a rigid long replay. A lone
		// command scores nothing else below, so it is never published: the
		// agent can run one command itself, and a one-step skill only crowds
		// every agent prompt.
		assessment.Score++
	}
	if ev.RunnerStepsBefore > 0 && ev.RunnerStepsAfter == ev.RunnerStepsBefore {
		// Nothing the session did was lost on the way to the runner.
		assessment.Score++
	}
	switch required := len(draft.RequiredArgs); {
	case required == 0 && multiStep:
		// Runs unattended: nothing for a later caller to get wrong.
		assessment.Score++
	case required > autoSummaryMaxRequiredArgs:
		assessment.Score--
	}
	if assessment.Score < autoSummaryApproveScore {
		assessment.Reasons = append(assessment.Reasons, fmt.Sprintf("quality score %d is below the approval threshold %d", assessment.Score, autoSummaryApproveScore))
		return assessment
	}
	assessment.Approved = true
	return assessment
}

// learnedSkillContractRejections checks the placeholder contract in both
// directions: every {{placeholder}} a step uses is declared, every declared
// argument is used, and a required argument says what to supply.
func learnedSkillContractRejections(draft *skill.SkillYAMLFile) []string {
	if draft == nil {
		return nil
	}
	used := map[string]struct{}{}
	for _, step := range draft.Steps {
		collectLearnedSkillPlaceholderNames(step.Params, used)
	}
	declared := map[string]bool{}
	for _, name := range draft.RequiredArgs {
		if name = strings.ToLower(strings.TrimSpace(name)); name != "" {
			declared[name] = true
		}
	}
	for _, param := range draft.Params {
		if name := strings.ToLower(strings.TrimSpace(param.Name)); name != "" {
			declared[name] = true
		}
	}
	var reasons []string
	for name := range used {
		if !declared[name] {
			reasons = append(reasons, fmt.Sprintf("placeholder {{%s}} is not declared as a parameter", name))
		}
	}
	for name := range declared {
		if _, ok := used[name]; !ok {
			reasons = append(reasons, fmt.Sprintf("declared argument %q is not used by any step", name))
		}
	}
	for _, param := range draft.Params {
		if param.Required && strings.TrimSpace(param.Description) == "" {
			reasons = append(reasons, fmt.Sprintf("required argument %q has no description", param.Name))
		}
	}
	sort.Strings(reasons)
	return reasons
}

// largestLearnedSkillLiteral returns the byte length of the longest string
// leaf in a step's parameters.
func largestLearnedSkillLiteral(value interface{}) int {
	switch v := value.(type) {
	case string:
		return len(v)
	case []string:
		largest := 0
		for _, item := range v {
			if len(item) > largest {
				largest = len(item)
			}
		}
		return largest
	case []interface{}:
		largest := 0
		for _, item := range v {
			if size := largestLearnedSkillLiteral(item); size > largest {
				largest = size
			}
		}
		return largest
	case []map[string]interface{}:
		largest := 0
		for _, item := range v {
			if size := largestLearnedSkillLiteral(item); size > largest {
				largest = size
			}
		}
		return largest
	case map[string]string:
		largest := 0
		for _, item := range v {
			if len(item) > largest {
				largest = len(item)
			}
		}
		return largest
	case map[string]interface{}:
		largest := 0
		for _, item := range v {
			if size := largestLearnedSkillLiteral(item); size > largest {
				largest = size
			}
		}
		return largest
	default:
		return 0
	}
}

// learnedSkillCredentialRejections names the steps that carry a credential.
//
// The pipeline reads the session the model produced, not the masked copy
// that reaches disk (redactTrajectorySession), so a password a command used
// is in the step literal. Operand binding has no class for it: a credential
// is not a path, a URL or an email. Published, it would sit in skill.yaml,
// be rendered to other agents, and be replayed against whatever a later run
// targets. Such a procedure is not a reusable skill — the credential has to
// come from the runner's own env or credential files, which a trajectory
// cannot supply — so the draft is refused. The detection is the host's own
// (redactCredentialText): labelled, flag-form and known credential values.
// A reason never carries the credential itself.
func learnedSkillCredentialRejections(draft *skill.SkillYAMLFile) []string {
	var reasons []string
	for i, step := range draft.Steps {
		if learnedSkillStepCarriesCredential(step.Params) {
			reasons = append(reasons, fmt.Sprintf("step[%d] embeds a credential", i))
		}
	}
	return reasons
}

func learnedSkillStepCarriesCredential(value interface{}) bool {
	switch v := value.(type) {
	case string:
		return v != "" && redactCredentialText(v) != v
	case []string:
		for _, item := range v {
			if item != "" && redactCredentialText(item) != item {
				return true
			}
		}
	case []interface{}:
		for _, item := range v {
			if learnedSkillStepCarriesCredential(item) {
				return true
			}
		}
	case []map[string]interface{}:
		for _, item := range v {
			if learnedSkillStepCarriesCredential(item) {
				return true
			}
		}
	case map[string]string:
		for key, leaf := range v {
			if leaf != "" && !strings.Contains(leaf, "{{") {
				if redactCredentialText(key+":"+leaf) != key+":"+leaf {
					return true
				}
			}
			if leaf != "" && redactCredentialText(leaf) != leaf {
				return true
			}
		}
	case map[string]interface{}:
		for key, item := range v {
			// An argument named as a credential is one whatever the tool
			// calls its fields. The key and the value are read together, so
			// the label rule sees the shape "password:value". A bound
			// placeholder is the runner asking for it, not a value.
			if leaf, ok := item.(string); ok && leaf != "" && !strings.Contains(leaf, "{{") {
				if redactCredentialText(key+":"+leaf) != key+":"+leaf {
					return true
				}
			}
			if learnedSkillStepCarriesCredential(item) {
				return true
			}
		}
	}
	return false
}
