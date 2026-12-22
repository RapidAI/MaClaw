package guiapp

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/embedding"
	"github.com/RapidAI/CodeClaw/corelib/fileutil"
	"github.com/RapidAI/CodeClaw/corelib/security"
	"github.com/RapidAI/CodeClaw/corelib/skill"
	"github.com/RapidAI/CodeClaw/corelib/tool"
)

// ComplexityResult holds the complexity analysis result for a TrajectorySession.
type ComplexityResult struct {
	Score         string // "worth_summarizing" | "too_simple"
	StepCount     int    // role="assistant" entries with non-nil ToolCalls
	ToolKindCount int    // unique tool names across all ToolCalls
	TurnCount     int    // total number of Entries
}

// AnalyzeComplexity analyzes the complexity of a TrajectorySession.
// Thresholds: StepCount >= 3 && ToolKindCount >= 2 && TurnCount >= 5 => "worth_summarizing",
// otherwise => "too_simple". nil/empty session returns "too_simple".
func AnalyzeComplexity(session *TrajectorySession) ComplexityResult {
	if session == nil || len(session.Entries) == 0 {
		return ComplexityResult{Score: "too_simple"}
	}

	stepCount := 0
	toolKinds := make(map[string]bool)
	turnCount := len(session.Entries)

	for _, entry := range session.Entries {
		if entry.Role == "assistant" && entry.ToolCalls != nil {
			stepCount++
			collectToolNameSet(entry.ToolCalls, toolKinds)
		}
	}

	result := ComplexityResult{
		StepCount:     stepCount,
		ToolKindCount: len(toolKinds),
		TurnCount:     turnCount,
	}

	if stepCount >= 3 && len(toolKinds) >= 2 && turnCount >= 5 {
		result.Score = "worth_summarizing"
	} else {
		result.Score = "too_simple"
	}

	return result
}

// collectToolNameSet extracts unique tool names from a ToolCalls interface{} value
// into the provided set. Accepts live []llm.ToolCall, JSON []interface{} maps,
// and other shapes handled by extractTrajectoryToolCalls.
func collectToolNameSet(toolCalls interface{}, names map[string]bool) {
	if names == nil {
		return
	}
	for _, tc := range extractTrajectoryToolCalls(toolCalls) {
		if tc.Name != "" {
			names[tc.Name] = true
		}
	}
}

// DraftSkill generates a Skill draft from a TrajectorySession by extracting
// tool_calls in time order, merging consecutive identical calls, and marking
// error steps. Returns error if no tool_calls are found.
func DraftSkill(session *TrajectorySession) (*skill.SkillYAMLFile, error) {
	if session == nil || len(session.Entries) == 0 {
		return nil, fmt.Errorf("no tool_calls found in session")
	}

	// Build result maps before extracting steps. A tool call is evidence for a
	// reusable recipe only when it completed successfully (or is a legacy entry
	// with no outcome metadata); failed/cancelled calls are observations for
	// diagnosis, not instructions to replay.
	toolResults := buildToolResultMap(session.Entries)
	toolOutcomes := buildAutoSummaryToolOutcomeMap(session.Entries)

	// Extract raw steps from all assistant entries with ToolCalls.
	var rawSteps []skill.SkillYAMLStep
	for _, entry := range session.Entries {
		if entry.Role != "assistant" || entry.ToolCalls == nil {
			continue
		}
		steps := extractStepsFromToolCalls(entry.ToolCalls, toolResults, toolOutcomes)
		rawSteps = append(rawSteps, steps...)
	}

	if len(rawSteps) == 0 {
		return nil, fmt.Errorf("no tool_calls found in session")
	}

	// A trajectory includes both the task work and the agent framework used to
	// orchestrate that work.  The latter must never become part of a learned
	// skill: e.g. recording manage_skill(run, name=X) inside X creates a
	// recursive definition and cannot run on the GUI skill runner.
	rawSteps = filterAutoSummaryOrchestrationSteps(rawSteps)
	if len(rawSteps) == 0 {
		return nil, fmt.Errorf("no reusable task steps found after excluding agent orchestration calls")
	}

	// Merge consecutive identical tool calls.
	mergedSteps := mergeConsecutiveSteps(rawSteps)

	// The recorded user message is the prompt the host sent. The skill's
	// identity is the task inside that prompt. Store a redacted gist: the raw
	// text is rendered into other agents' prompts as a capability line.
	description := redactLearnedSkillIntent(learnedSkillTaskFromHostPrompt(extractUserDescription(session)))
	if description == "" {
		// SessionID is the loop ID ("chat"), which would name and describe the
		// skill after the transport rather than the work. A host checklist
		// with no task left is the same absence.
		return nil, fmt.Errorf("no user request found to describe the skill")
	}

	// Session operands stay out of the procedure. The runner fills
	// {{placeholders}} from required_args on a later run; a literal path,
	// URL, or email would replay the session that produced the draft.
	boundSteps, params, requiredArgs, err := bindLearnedSkillOperands(mergedSteps)
	if err != nil {
		return nil, err
	}
	name := tool.GenerateSkillName(description)
	triggers := tool.ExtractTriggerKeywords(description)

	draft := &skill.SkillYAMLFile{
		Name:         name,
		Description:  description,
		Triggers:     triggers,
		Steps:        boundSteps,
		Params:       params,
		RequiredArgs: requiredArgs,
		Status:       "active",
		Source:       "learned",
		// Keep the skill in the pool it was learned from. Coding tasks share
		// what other coding tasks learned; a chat never contributes a
		// capability to a coding turn.
		ExperienceDomain: corelib.NormalizeSkillExperienceDomain(session.ExperienceDomain),
	}
	// Publication refuses a learned draft that cannot stop on a failed check.
	// Drafting itself still returns the recipe so callers can inspect it.
	if !learnedSkillHasExitCheck(draft) {
		log.Printf("[skill-auto-summary] draft %s has no exit-code check; publication will refuse it", draft.Name)
	}
	return draft, nil
}

// learnedSkillIntentMaxRunes bounds a learned skill's stored description.
// The description is rendered verbatim into other agents' prompts, so a whole
// paragraph of a past request would crowd out the current task.
const learnedSkillIntentMaxRunes = 60

var (
	learnedSkillURLRe     = regexp.MustCompile(`(?i)\b(?:https?|ftp|ssh|file)://\S+`)
	learnedSkillEmailRe   = regexp.MustCompile(`(?i)\b[\w.+-]+@[\w-]+(?:\.[\w-]+)+\b`)
	learnedSkillWinPathRe = regexp.MustCompile(
		`(?i)(?:\\\\[\w.-]+|[a-z]:)[\\/][^\s"'，。；：、）)\]】]*`)
	// Each directory segment must contain a letter so that dates such as
	// 2026/08/17 are not mistaken for paths.
	learnedSkillUnixPathRe   = regexp.MustCompile(`/(?:[\w.@+-]*[a-zA-Z_][\w.@+-]*/)+[\w.@+-]*`)
	learnedSkillQuotedRe     = regexp.MustCompile(`[“"「『]\s*[^”"」』]{4,}\s*[”"」』]`)
	learnedSkillWhitespaceRe = regexp.MustCompile(`\s+`)
)

// redactLearnedSkillIntent turns the first user message of a trajectory into a
// storable skill description. A raw request carries local paths, document
// titles, and contact details that have no bearing on the reusable procedure,
// and it survives into every prompt that lists installed skills. Strip the
// identifying parts and cap the length; the remaining gist is what keeps the
// skill matchable.
func redactLearnedSkillIntent(intent string) string {
	return redactLearnedSkillText(intent, learnedSkillIntentMaxRunes)
}

// redactLearnedSkillText is redactLearnedSkillIntent with a caller-chosen
// cap. Model-written text that precedes the intent gist (see skill_brief.go)
// gets more room but the same operand stripping: it is rendered into other
// agents' prompts exactly like the gist.
func redactLearnedSkillText(intent string, maxRunes int) string {
	s := strings.TrimSpace(intent)
	if s == "" {
		return ""
	}
	// The pipeline reads the session the model produced, not the masked copy
	// that reaches disk (redactTrajectorySession). A credential the user
	// typed into the request would otherwise become the skill's identity:
	// stored in skill.yaml, rendered into other agents' prompts, and sent to
	// the model with the brief. The same masking runs on the request of every
	// later session, so the same-task test still reads two writings of one
	// request alike.
	s = redactCredentialText(s)
	// The gist is the skill's identity and is rendered into other agents'
	// prompts. A spaced path is one operand under the same continuation a
	// command uses, so the tail cannot become a trigger. Quote-interior
	// expansion stays on commands: the words after a path are the task.
	// The document-title rule then removes a quoted title. Spans are taken
	// once; replacing from the end keeps the earlier indexes valid.
	spans := learnedSkillProseOperandSpans(s)
	for i := len(spans) - 1; i >= 0; i-- {
		span := spans[i]
		if span.start < 0 || span.end > len(s) || span.start >= span.end {
			continue
		}
		s = s[:span.start] + learnedSkillIntentRedaction(span.class) + s[span.end:]
	}
	s = learnedSkillQuotedRe.ReplaceAllString(s, "<文档>")
	s = strings.TrimSpace(learnedSkillWhitespaceRe.ReplaceAllString(s, " "))
	if maxRunes > 0 {
		if runes := []rune(s); len(runes) > maxRunes {
			s = strings.TrimSpace(string(runes[:maxRunes])) + "…"
		}
	}
	return s
}

func learnedSkillIntentRedaction(class string) string {
	switch class {
	case "url":
		return "<链接>"
	case "email":
		return "<邮箱>"
	default:
		return "<路径>"
	}
}

// buildToolResultMap builds a map from tool_call_id to the content string
// of the corresponding tool result entry. Trajectory uses role="tool_result"
// (legacy also used role="tool" for results in early drafts).
func buildToolResultMap(entries []TrajectoryEntry) map[string]string {
	results := make(map[string]string)
	for _, entry := range entries {
		if entry.ToolCallID == "" {
			continue
		}
		// role=tool with map content is a tool *call* (name+args), not a result.
		if entry.Role != "tool_result" && entry.Role != "tool" {
			continue
		}
		if entry.Role == "tool" {
			if _, isCall := entry.Content.(map[string]interface{}); isCall {
				continue
			}
		}
		switch s := entry.Content.(type) {
		case string:
			results[entry.ToolCallID] = s
		default:
			// Non-string results still useful for error-string detection via fmt.
			if entry.Content != nil {
				results[entry.ToolCallID] = fmt.Sprint(entry.Content)
			}
		}
	}
	return results
}

// buildAutoSummaryToolOutcomeMap records explicit terminal outcomes for tool
// results. Older trajectory files have no outcome, so callers retain their
// legacy content-based behavior for backward compatibility.
func buildAutoSummaryToolOutcomeMap(entries []TrajectoryEntry) map[string]string {
	outcomes := make(map[string]string)
	for _, entry := range entries {
		if entry.ToolCallID == "" || !trajectoryEntryIsToolResult(entry) {
			continue
		}
		if outcome := normalizeTrajectoryToolOutcome(entry.ToolOutcome); outcome != "" {
			outcomes[entry.ToolCallID] = outcome
		}
	}
	return outcomes
}

// extractStepsFromToolCalls converts a ToolCalls interface{} into SkillYAMLStep
// slice, checking each tool call's result for errors. Uses the same normalizer
// as trajectory recording so live []llm.ToolCall payloads are not dropped.
func extractStepsFromToolCalls(toolCalls interface{}, toolResults, toolOutcomes map[string]string) []skill.SkillYAMLStep {
	extracted := extractTrajectoryToolCalls(toolCalls)
	if len(extracted) == 0 {
		return nil
	}
	steps := make([]skill.SkillYAMLStep, 0, len(extracted))
	for _, tc := range extracted {
		if tc.Name == "" {
			continue
		}
		if outcome, found := toolOutcomes[tc.ID]; found && outcome != "succeeded" {
			continue
		}
		step := skill.SkillYAMLStep{
			Action: tc.Name,
			Params: parseToolArguments(tc.Args),
		}
		// Check if the tool result indicates an error.
		if tc.ID != "" {
			if content, found := toolResults[tc.ID]; found {
				if strings.HasPrefix(content, "[error]") || strings.HasPrefix(content, "[stderr]") {
					step.OnError = "skip"
				}
			}
		}
		steps = append(steps, step)
	}
	return steps
}

// parseToolArguments parses the "arguments" field from a tool call.
// It can be a JSON string or already a map. In-memory maps are deep-cloned so
// downstream step merging and operand binding never mutate the caller's session.
func parseToolArguments(args interface{}) map[string]interface{} {
	if args == nil {
		return map[string]interface{}{}
	}
	// Already a map (e.g. from in-memory construction).
	if m, ok := args.(map[string]interface{}); ok {
		return cloneAutoSummaryMap(m)
	}
	// JSON string (typical from LLM responses).
	if s, ok := args.(string); ok && s != "" {
		var m map[string]interface{}
		if err := json.Unmarshal([]byte(s), &m); err == nil && m != nil {
			return m
		}
	}
	return map[string]interface{}{}
}

func cloneAutoSummaryMap(src map[string]interface{}) map[string]interface{} {
	if len(src) == 0 {
		return map[string]interface{}{}
	}
	dst := make(map[string]interface{}, len(src))
	for k, v := range src {
		dst[k] = cloneAutoSummaryValue(v)
	}
	return dst
}

func cloneAutoSummaryValue(v interface{}) interface{} {
	switch val := v.(type) {
	case map[string]interface{}:
		return cloneAutoSummaryMap(val)
	case map[string]string:
		cp := make(map[string]string, len(val))
		for k, s := range val {
			cp[k] = s
		}
		return cp
	case []interface{}:
		cp := make([]interface{}, len(val))
		for i, item := range val {
			cp[i] = cloneAutoSummaryValue(item)
		}
		return cp
	case []string:
		cp := make([]string, len(val))
		copy(cp, val)
		return cp
	case []map[string]interface{}:
		cp := make([]map[string]interface{}, len(val))
		for i, item := range val {
			cp[i] = cloneAutoSummaryMap(item)
		}
		return cp
	default:
		return v
	}
}

// mergeConsecutiveSteps merges only consecutive calls with the same executable
// contract into a single step with _repeat_count in params. Calls such as
// ssh_read_file({path:a}) followed by ssh_read_file({path:b}) are distinct
// work, not retries: merging them would silently replay only the first path.
func mergeConsecutiveSteps(steps []skill.SkillYAMLStep) []skill.SkillYAMLStep {
	if len(steps) == 0 {
		return steps
	}
	var merged []skill.SkillYAMLStep
	i := 0
	for i < len(steps) {
		current := steps[i]
		count := 1
		for i+count < len(steps) && sameAutoSummaryMergeableStep(current, steps[i+count]) {
			// Propagate on_error="skip" if any in the group has it.
			if steps[i+count].OnError == "skip" {
				current.OnError = "skip"
			}
			count++
		}
		if count > 1 {
			if current.Params == nil {
				current.Params = make(map[string]interface{})
			}
			current.Params["_repeat_count"] = count
		}
		merged = append(merged, current)
		i += count
	}
	return merged
}

func sameAutoSummaryMergeableStep(left, right skill.SkillYAMLStep) bool {
	return skill.NormalizeStepActionName(left.Action) == skill.NormalizeStepActionName(right.Action) &&
		sameAutoSummaryParams(left.Params, right.Params)
}

// extractUserDescription returns the Content string from the first role="user"
// entry, or empty string if none found.
func extractUserDescription(session *TrajectorySession) string {
	for _, entry := range session.Entries {
		if entry.Role != "user" {
			continue
		}
		if s := trajectoryUserContentText(entry.Content); s != "" {
			return s
		}
	}
	return ""
}

// trajectoryUserContentText extracts plain text from user content that may be a
// string or multimodal content-block array (OpenAI/Anthropic style).
func trajectoryUserContentText(content interface{}) string {
	switch v := content.(type) {
	case string:
		return strings.TrimSpace(v)
	case []interface{}:
		var parts []string
		for _, raw := range v {
			m, ok := raw.(map[string]interface{})
			if !ok {
				continue
			}
			typ, _ := m["type"].(string)
			switch typ {
			case "text", "input_text":
				if t, ok := m["text"].(string); ok {
					if t = strings.TrimSpace(t); t != "" {
						parts = append(parts, t)
					}
				}
			}
		}
		return strings.TrimSpace(strings.Join(parts, "\n"))
	case []map[string]interface{}:
		var parts []string
		for _, m := range v {
			typ, _ := m["type"].(string)
			if typ == "text" || typ == "input_text" {
				if t, ok := m["text"].(string); ok {
					if t = strings.TrimSpace(t); t != "" {
						parts = append(parts, t)
					}
				}
			}
		}
		return strings.TrimSpace(strings.Join(parts, "\n"))
	default:
		return ""
	}
}

// filterAutoSummaryOrchestrationSteps removes steps that are not the task's
// procedure. Control-plane calls choose or install a skill. todo_write,
// ssh_read_file, and ssh_list_dir only observe the session that recorded them.
// The learned skill is the effect that remains. Keep the list explicit;
// every other action continues through the runner compatibility gate below.
func filterAutoSummaryOrchestrationSteps(steps []skill.SkillYAMLStep) []skill.SkillYAMLStep {
	if len(steps) == 0 {
		return nil
	}
	filtered := make([]skill.SkillYAMLStep, 0, len(steps))
	for _, step := range steps {
		if isAutoSummaryOrchestrationAction(step.Action) {
			continue
		}
		filtered = append(filtered, step)
	}
	return filtered
}

func isAutoSummaryOrchestrationAction(action string) bool {
	switch skill.NormalizeStepActionName(action) {
	case "manage_skill", "run_skill", "search_skill_hub", "install_skill_hub", "search_and_install_skill",
		"todo_write", "ssh_read_file", "ssh_list_dir":
		return true
	default:
		return false
	}
}

// filterAutoSummaryRunnerSteps adapts each extracted step to the GUI runner
// contract and drops steps the runner cannot execute. Steps that survive the
// runner's own normalization (python -> bash, shell aliases -> bash, mcp ->
// call_mcp_tool) are stored in their normalized form so the persisted draft is
// directly runnable; host-only tool calls (web_search, generate_pdf, ...) are
// evidence of work the host loop did, not instructions a runner can replay.
func filterAutoSummaryRunnerSteps(steps []skill.SkillYAMLStep) []skill.SkillYAMLStep {
	if len(steps) == 0 {
		return nil
	}
	filtered := make([]skill.SkillYAMLStep, 0, len(steps))
	for _, step := range steps {
		normalized := skill.NormalizeStepForRunnerCopy(corelib.NLSkillStep{
			Action:    step.Action,
			Params:    step.Params,
			OnError:   step.OnError,
			Name:      step.Name,
			Capture:   step.Capture,
			When:      step.When,
			Label:     step.Label,
			Condition: step.Condition,
		}, "")
		if err := skill.EnsureStepActionSupported(skill.RunnerBackendGUI, normalized.Action); err != nil {
			continue
		}
		step.Action = normalized.Action
		step.Params = normalized.Params
		step.OnError = normalized.OnError
		filtered = append(filtered, step)
	}
	return filtered
}

// validateAutoSummaryRunnerCompatibility stops invalid generated drafts before
// they can replace a similar learned skill or be registered. Auto summaries are
// produced by the GUI application, so GUI is the execution contract to verify.
func validateAutoSummaryRunnerCompatibility(draft *skill.SkillYAMLFile) error {
	if draft == nil {
		return &ValidationError{Reasons: []string{"draft must not be nil"}}
	}
	var reasons []string
	for i, step := range draft.Steps {
		action := skill.NormalizeStepActionName(step.Action)
		if isAutoSummaryOrchestrationAction(action) {
			reasons = append(reasons, fmt.Sprintf("step[%d] action %q is an agent orchestration action and cannot appear in a learned skill", i, action))
			continue
		}
		if err := skill.EnsureStepActionSupported(skill.RunnerBackendGUI, action); err != nil {
			reasons = append(reasons, fmt.Sprintf("step[%d] %v", i, err))
		}
	}
	if len(reasons) > 0 {
		return &ValidationError{Reasons: reasons}
	}
	return nil
}

// ValidationError holds all validation failure reasons.
type ValidationError struct {
	Reasons []string
}

// Error returns a joined string of all validation failure reasons.
func (e *ValidationError) Error() string {
	return strings.Join(e.Reasons, "; ")
}

// actionTokenMatch reports whether action equals needle or contains it as a
// snake/kebab token (avoids "run" matching "runtime", "api" matching "capital").
func actionTokenMatch(action, needle string) bool {
	if action == needle {
		return true
	}
	if strings.Contains(action, "_"+needle+"_") ||
		strings.HasPrefix(action, needle+"_") ||
		strings.HasSuffix(action, "_"+needle) {
		return true
	}
	if strings.Contains(action, "-"+needle+"-") ||
		strings.HasPrefix(action, needle+"-") ||
		strings.HasSuffix(action, "-"+needle) {
		return true
	}
	return false
}

// labelsForAction returns security labels for a single step action name.
func labelsForAction(action string) []string {
	action = strings.ToLower(strings.TrimSpace(action))
	if action == "" {
		return nil
	}
	var labels []string
	// Token match covers shell_exec / exec_cmd / run_terminal / run_shell via separators.
	if actionTokenMatch(action, "exec") || actionTokenMatch(action, "cmd") ||
		actionTokenMatch(action, "shell") || actionTokenMatch(action, "bash") ||
		actionTokenMatch(action, "powershell") || actionTokenMatch(action, "terminal") ||
		actionTokenMatch(action, "script") || actionTokenMatch(action, "run") {
		labels = append(labels, "shell_exec")
	}
	if actionTokenMatch(action, "http") || actionTokenMatch(action, "https") ||
		actionTokenMatch(action, "api") || actionTokenMatch(action, "fetch") ||
		actionTokenMatch(action, "request") || actionTokenMatch(action, "network") ||
		actionTokenMatch(action, "url") || actionTokenMatch(action, "curl") ||
		actionTokenMatch(action, "wget") {
		labels = append(labels, "network_access")
	}
	if actionTokenMatch(action, "file") || actionTokenMatch(action, "read") ||
		actionTokenMatch(action, "write") || actionTokenMatch(action, "open") ||
		actionTokenMatch(action, "save") || actionTokenMatch(action, "path") {
		labels = append(labels, "file_system_access")
	}
	// "query" alone is too broad (search_query); require db/sql context or exact.
	if actionTokenMatch(action, "db") || actionTokenMatch(action, "sql") ||
		actionTokenMatch(action, "database") || action == "query" {
		labels = append(labels, "database_access")
	}
	return labels
}

// inferSecurityLabels maps step actions to security labels.
// Matching is token-aware so benign names like "runtime_info" / "capital" are not
// mis-tagged as shell_exec / network_access. Result order is sorted for stable logs.
func inferSecurityLabels(steps []skill.SkillYAMLStep) []string {
	labelSet := make(map[string]bool)
	for _, step := range steps {
		for _, l := range labelsForAction(step.Action) {
			labelSet[l] = true
		}
	}
	if len(labelSet) == 0 {
		return nil
	}
	labels := make([]string, 0, len(labelSet))
	for l := range labelSet {
		labels = append(labels, l)
	}
	sort.Strings(labels)
	return labels
}

// maxSkillDescriptionBytes is the hard limit enforced by skill.yaml schema.
const maxSkillDescriptionBytes = 500

// maxAutoSummarySkillNameBytes mirrors ValidateSkillDraft's persisted name
// contract. Keep suffixing below this bound so a collision can be resolved
// rather than turning a valid generated draft into a later validation failure.
const maxAutoSummarySkillNameBytes = 60

// truncateSkillDescription shortens description to at most maxBytes, cutting on a
// UTF-8 rune boundary and appending an ellipsis when room allows.
func truncateSkillDescription(desc string, maxBytes int) string {
	if maxBytes <= 0 || len(desc) <= maxBytes {
		return desc
	}
	ellipsis := "…"
	limit := maxBytes
	if maxBytes > len(ellipsis) {
		limit = maxBytes - len(ellipsis)
	}
	n := 0
	for _, r := range desc {
		size := utf8.RuneLen(r)
		if size < 0 {
			size = 1
		}
		if n+size > limit {
			break
		}
		n += size
	}
	if n == 0 {
		// First rune alone exceeds the ellipsis budget: take as many full runes
		// as fit in maxBytes (never split a multi-byte code point).
		n = 0
		for _, r := range desc {
			size := utf8.RuneLen(r)
			if size < 0 {
				size = 1
			}
			if n+size > maxBytes {
				break
			}
			n += size
		}
		if n == 0 {
			return ""
		}
		return desc[:n]
	}
	if maxBytes-n >= len(ellipsis) {
		return desc[:n] + ellipsis
	}
	return desc[:n]
}

func stripStepsRequiringLabels(steps []skill.SkillYAMLStep, blocked []string) (kept []skill.SkillYAMLStep, removed int) {
	if len(blocked) == 0 {
		return steps, 0
	}
	blockSet := make(map[string]bool, len(blocked))
	for _, b := range blocked {
		blockSet[b] = true
	}
	kept = make([]skill.SkillYAMLStep, 0, len(steps))
	for _, step := range steps {
		deny := false
		for _, l := range labelsForAction(step.Action) {
			if blockSet[l] {
				deny = true
				break
			}
		}
		if deny {
			removed++
			continue
		}
		kept = append(kept, step)
	}
	return kept, removed
}

// deniedSecurityLabels returns labels the policy would reject for this skill.
// Evaluates every label (unlike CheckLabels fail-fast) so callers can sanitize.
// Mirrors CheckLabels semantics: Deny always denies; Ask denies only when askFn
// is set and returns false; nil askFn on Ask means allow.
func deniedSecurityLabels(checker *SecurityPolicyChecker, skillName string, labels []string) []string {
	if checker == nil || len(labels) == 0 {
		return nil
	}
	var denied []string
	for _, label := range labels {
		switch checker.getModeForLabel(label) {
		case SecurityDeny:
			denied = append(denied, label)
		case SecurityAsk:
			if checker.askFn != nil && !checker.askFn(label, skillName) {
				denied = append(denied, label)
			}
		}
	}
	return denied
}

// ValidateSkillDraft validates a Skill draft against structural rules and security policy.
// It collects ALL failure reasons and returns a ValidationError if any rule is violated.
// Soft fixes applied before hard failure:
//   - description longer than 500 bytes is truncated (not rejected)
//   - steps requiring security labels the user/policy denies are stripped first; only if
//     zero steps remain is validation failed (background auto-summary cannot pop UI)
//
// If the name conflicts with existingNames, a timestamp suffix is appended.
// Returns the (possibly modified) draft and nil error on success.
func ValidateSkillDraft(
	draft *skill.SkillYAMLFile,
	checker *SecurityPolicyChecker,
	existingNames map[string]bool,
) (*skill.SkillYAMLFile, error) {
	if draft == nil {
		return nil, &ValidationError{Reasons: []string{"draft must not be nil"}}
	}
	var reasons []string

	// Validate name.
	if strings.TrimSpace(draft.Name) == "" {
		reasons = append(reasons, "name must not be empty")
	} else if len(draft.Name) > 60 {
		reasons = append(reasons, "name must be <= 60 characters")
	}

	// Validate description — soft-truncate oversize drafts from LLM.
	if strings.TrimSpace(draft.Description) == "" {
		reasons = append(reasons, "description must not be empty")
	} else if len(draft.Description) > maxSkillDescriptionBytes {
		before := len(draft.Description)
		draft.Description = truncateSkillDescription(draft.Description, maxSkillDescriptionBytes)
		log.Printf("[skill-auto-summary] truncated description from %d to %d bytes for skill=%s",
			before, len(draft.Description), draft.Name)
	}

	// Validate triggers.
	if len(draft.Triggers) == 0 {
		reasons = append(reasons, "at least 1 trigger is required")
	}

	// Security policy FIRST: strip blocked-capability steps before counting /
	// validating actions so empty-action errors don't refer to steps we drop.
	if checker != nil && len(draft.Steps) > 0 {
		labels := inferSecurityLabels(draft.Steps)
		if len(labels) > 0 {
			denied := deniedSecurityLabels(checker, draft.Name, labels)
			if len(denied) > 0 {
				kept, removed := stripStepsRequiringLabels(draft.Steps, denied)
				if removed > 0 {
					log.Printf("[skill-auto-summary] stripped %d step(s) blocked by security labels %v for skill=%s (kept=%d)",
						removed, denied, draft.Name, len(kept))
					draft.Steps = kept
				}
				if len(draft.Steps) == 0 {
					reasons = append(reasons, fmt.Sprintf(
						"security policy: all steps require denied capabilities %v", denied))
				}
			}
		}
	}

	// Validate remaining steps (after security strip).
	if len(draft.Steps) == 0 {
		// Avoid duplicate "at least 1 step" when security already explained why.
		hasSecurityEmpty := false
		for _, r := range reasons {
			if strings.Contains(r, "security policy") {
				hasSecurityEmpty = true
				break
			}
		}
		if !hasSecurityEmpty {
			reasons = append(reasons, "at least 1 step is required")
		}
	} else {
		for i, step := range draft.Steps {
			if strings.TrimSpace(step.Action) == "" {
				reasons = append(reasons, fmt.Sprintf("step[%d] action must not be empty", i))
			}
		}
	}

	// If there are validation failures, return them all.
	if len(reasons) > 0 {
		return draft, &ValidationError{Reasons: reasons}
	}

	// Name dedup: if name conflicts with existing, append timestamp suffix
	// while keeping the resulting name within maxAutoSummarySkillNameBytes.
	if existingNames != nil && existingNames[draft.Name] {
		suffix := "_" + time.Now().Format("20060102150405")
		base := draft.Name
		if len(base)+len(suffix) > maxAutoSummarySkillNameBytes {
			base = strings.TrimRight(truncateUTF8Bytes(base, maxAutoSummarySkillNameBytes-len(suffix)), "_-")
			if base == "" {
				base = "skill"
			}
		}
		draft.Name = base + suffix
	}

	return draft, nil
}

// QualityGateResult holds the result of the quality gate evaluation.
type QualityGateResult struct {
	Status   string
	Score    int
	SkillDir string
	// Evidence names what the verdict rests on. A learned draft's verdict is
	// the pre-write assessment of the recorded session; the simulated
	// execution score of other sources leaves it empty.
	Evidence string
}

// qualityGateEvidenceTrajectory marks a gate verdict that rests on the
// recorded session. It is not a replay: nothing was executed for the gate.
const qualityGateEvidenceTrajectory = "trajectory"

// RunQualityGate writes a draft directly into the primary skills directory.
// It is retained for explicit callers and tests. Background auto-summary must
// instead use runQualityGateInDirectory with a staging directory, then publish
// through commitStagedSkillInstall so config, directory, index, audit and
// rollback share one durable transaction.
func RunQualityGate(draft *skill.SkillYAMLFile, tagGen *TagGenerator) (*QualityGateResult, error) {
	if draft == nil {
		return nil, fmt.Errorf("quality gate: draft is required")
	}
	if err := refuseLearnedSkillWithoutExitCheck(draft); err != nil {
		return nil, err
	}
	// 1. Get the base skills directory.
	baseDir, err := skill.PrimarySkillsDir()
	if err != nil {
		return nil, fmt.Errorf("quality gate: get skills dir: %w", err)
	}
	if err := os.MkdirAll(baseDir, 0o755); err != nil {
		return nil, fmt.Errorf("quality gate: create skills root: %w", err)
	}

	// 2. Reserve a new subdirectory named after the skill. A failed or colliding
	// draft must not leave a directory behind: future auto-summaries use the
	// directory name as part of their uniqueness contract.
	dirName := strings.TrimSpace(toKebabCase(draft.Name))
	if dirName == "" || dirName == "." || dirName == ".." || strings.ContainsAny(dirName, `/\`) {
		return nil, fmt.Errorf("quality gate: invalid skill directory name for %q", draft.Name)
	}
	skillDir := filepath.Join(baseDir, dirName)
	if err := os.Mkdir(skillDir, 0o755); err != nil {
		if os.IsExist(err) {
			return nil, fmt.Errorf("quality gate: skill directory already exists at %s", skillDir)
		}
		return nil, fmt.Errorf("quality gate: create skill dir: %w", err)
	}
	createdSkillDir := true
	defer func() {
		if createdSkillDir {
			if removeErr := os.RemoveAll(skillDir); removeErr != nil {
				log.Printf("[quality-gate] cleanup incomplete skill dir %s: %v", skillDir, removeErr)
			}
		}
	}()

	result, err := runQualityGateInDirectory(draft, tagGen, skillDir, autoSummaryDraftEvidence{})
	if err != nil {
		return nil, err
	}
	createdSkillDir = false
	return result, nil
}

// learnedSkillHasExitCheck reports whether a learned draft can fail closed.
// An explicit check command counts. Otherwise the last executable step must
// be bash that stops when it fails. OnError skip or continue does not.
func learnedSkillHasExitCheck(draft *skill.SkillYAMLFile) bool {
	if draft == nil {
		return false
	}
	if strings.TrimSpace(draft.Check) != "" {
		return true
	}
	var last *skill.SkillYAMLStep
	for i := range draft.Steps {
		if strings.TrimSpace(draft.Steps[i].Action) == "" {
			continue
		}
		last = &draft.Steps[i]
	}
	if last == nil {
		return false
	}
	normalized := skill.NormalizeStepForRunnerCopy(corelib.NLSkillStep{
		Action:  last.Action,
		Params:  last.Params,
		OnError: last.OnError,
	}, "")
	if skill.NormalizeStepActionName(normalized.Action) != "bash" {
		return false
	}
	if last.ContinueOnErr {
		return false
	}
	switch skill.NormalizeStepActionName(normalized.OnError) {
	case "continue", "skip":
		return false
	default:
		return true
	}
}

// refuseLearnedSkillWithoutExitCheck blocks publication of a learned draft
// that has no exit-code check. Other sources keep today's write path.
func refuseLearnedSkillWithoutExitCheck(draft *skill.SkillYAMLFile) error {
	if draft == nil || !strings.EqualFold(strings.TrimSpace(draft.Source), "learned") {
		return nil
	}
	if learnedSkillHasExitCheck(draft) {
		return nil
	}
	return fmt.Errorf("quality gate: learned skill has no exit-code check")
}

// runQualityGateInDirectory writes and evaluates a draft in an already-owned
// directory. The caller owns the directory lifecycle. It is deliberately
// separate from RunQualityGate so automatic producers can generate and scan a
// candidate while it is staged, never directly under the authoritative root.
//
// A learned draft is judged before anything is written (see
// assessLearnedSkillDraft). evidence is what the caller knows about how the
// draft was produced; a zero value means the draft is taken as complete.
func runQualityGateInDirectory(draft *skill.SkillYAMLFile, tagGen *TagGenerator, skillDir string, evidence autoSummaryDraftEvidence) (*QualityGateResult, error) {
	if draft == nil {
		return nil, fmt.Errorf("quality gate: draft is required")
	}
	if err := refuseLearnedSkillWithoutExitCheck(draft); err != nil {
		return nil, err
	}
	skillDir = strings.TrimSpace(skillDir)
	if skillDir == "" {
		return nil, fmt.Errorf("quality gate: skill directory is required")
	}
	if skillDefinitionExists(skillDir) {
		return nil, fmt.Errorf("quality gate: skill definition already exists at %s", skillDir)
	}
	var learned *autoSummaryAssessment
	if learnedSkillSource(draft.Source) {
		if evidence.RunnerStepsBefore == 0 && evidence.RunnerStepsAfter == 0 {
			evidence = autoSummaryDraftEvidence{RunnerStepsBefore: len(draft.Steps), RunnerStepsAfter: len(draft.Steps)}
		}
		verdict := assessLearnedSkillDraft(draft, evidence)
		if !verdict.Approved {
			return nil, &ValidationError{Reasons: verdict.Reasons}
		}
		learned = &verdict
	}

	// 1. Format the draft and write skill.yaml.
	data, err := skill.FormatSkillYAMLFile(draft)
	if err != nil {
		return nil, fmt.Errorf("quality gate: format skill.yaml: %w", err)
	}
	yamlPath := filepath.Join(skillDir, "skill.yaml")
	if err := fileutil.AtomicWriteFile(yamlPath, data, 0o644); err != nil {
		return nil, fmt.Errorf("quality gate: write skill.yaml: %w", err)
	}

	// 2-4. Generate tags (optional; failure is logged but not fatal).
	if tagGen != nil {
		meta, err := tagGen.GenerateTags(skillDir)
		if err != nil {
			log.Printf("[quality-gate] warning: GenerateTags failed for %s: %v", skillDir, err)
		} else {
			if err := tagGen.WriteBackToYAML(skillDir, meta); err != nil {
				log.Printf("[quality-gate] warning: WriteBackToYAML failed for %s: %v", skillDir, err)
			}
		}
	}

	// 5-7. A learned draft's verdict is the pre-write assessment. It rests on
	// the recorded session, and no replay of the candidate is claimed.
	if learned != nil {
		return &QualityGateResult{
			Status:   string(skillQualityGateStatusApproved),
			Score:    learned.Score,
			SkillDir: skillDir,
			Evidence: qualityGateEvidenceTrajectory,
		}, nil
	}

	// Other sources keep the legacy score of a simulated successful execution.
	result := SkillExecutionResult{
		Success:       true,
		OutputQuality: "basic",
	}
	score := EvaluateSkillExecution(&result)
	status := skillQualityGateStatusForScore(score)

	return &QualityGateResult{
		Status:   string(status),
		Score:    score,
		SkillDir: skillDir,
	}, nil
}

func skillDefinitionExists(skillDir string) bool {
	if strings.TrimSpace(skillDir) == "" {
		return false
	}
	if defPath, _ := findSkillDefinitionFile(skillDir); defPath != "" {
		return true
	}
	return findSkillMarkdownDocPath(skillDir) != ""
}

// maxProcessedAutoSummarySessions bounds the idempotency map. Sessions are
// keyed by owner|session id and one entry is added per processed session; the
// pipeline lives for the process lifetime, so the map needs an upper bound.
const maxProcessedAutoSummarySessions = 512

// SkillAutoSummaryPipeline orchestrates the end-to-end skill auto-summary
// flow: complexity analysis => draft => validate => quality gate => register.
type SkillAutoSummaryPipeline struct {
	tagGen    *TagGenerator
	checker   *SecurityPolicyChecker
	skillExec *SkillExecutor
	activity  *AgentActivityStore

	// namingLLM, when set and configured, generates a semantic skill name
	// from the task description and tool sequence. nil => heuristic naming.
	namingLLM skillNamingLLM

	// embedder, when set and loaded, compares the meaning of a new task
	// with installed learned skills. nil => task text identity only.
	embedder func() embedding.Embedder

	mu             sync.Mutex
	processed      map[string]bool // session_id => already processed (idempotent)
	processedOrder []string        // FIFO insertion order for deterministic eviction
}

func (p *SkillAutoSummaryPipeline) rememberProcessedLocked(sid string) {
	if p.processed == nil {
		p.processed = map[string]bool{}
	}
	if p.processed[sid] {
		return
	}
	for len(p.processed) >= maxProcessedAutoSummarySessions {
		if len(p.processedOrder) > 0 {
			old := p.processedOrder[0]
			p.processedOrder = p.processedOrder[1:]
			delete(p.processed, old)
			continue
		}
		// Fallback if tests pre-populated p.processed directly without processedOrder.
		for old := range p.processed {
			delete(p.processed, old)
			break
		}
	}
	p.processed[sid] = true
	p.processedOrder = append(p.processedOrder, sid)
}

// NewSkillAutoSummaryPipeline creates a new pipeline with all required dependencies.
func NewSkillAutoSummaryPipeline(
	tagGen *TagGenerator,
	checker *SecurityPolicyChecker,
	skillExec *SkillExecutor,
	activity *AgentActivityStore,
) *SkillAutoSummaryPipeline {
	return &SkillAutoSummaryPipeline{
		tagGen:    tagGen,
		checker:   checker,
		skillExec: skillExec,
		activity:  activity,
		processed: make(map[string]bool),
	}
}

// automaticMutationApp is the fail-closed policy boundary for trajectory
// summaries. Recording a trajectory is not by itself permission to publish an
// executable definition: the durable write re-reads the switch here (default
// on since 2026-12-19, an explicit false is the operator's opt-out), an
// unreadable config still blocks, and the process-wide kill switch always
// overrides.
func (p *SkillAutoSummaryPipeline) automaticMutationApp() (*App, error) {
	if p == nil || p.skillExec == nil || p.skillExec.app == nil {
		return nil, fmt.Errorf("skill auto-summary is not configured for durable mutation")
	}
	if skill.EvolutionEnvDisabled() {
		return nil, fmt.Errorf("automatic skill auto-summary mutation is disabled by environment")
	}
	cfg, err := p.skillExec.app.LoadConfig()
	if err != nil {
		return nil, fmt.Errorf("automatic skill auto-summary mutation blocked: load skill evolution config: %w", err)
	}
	if !cfg.IsSkillEvolutionEnabled() {
		return nil, fmt.Errorf("automatic skill auto-summary mutation is disabled")
	}
	return p.skillExec.app, nil
}

// WithNamingLLM attaches an optional LLM used to generate semantic skill
// names. Returns the pipeline for chaining.
func (p *SkillAutoSummaryPipeline) WithNamingLLM(l skillNamingLLM) *SkillAutoSummaryPipeline {
	if p == nil {
		return nil
	}
	p.namingLLM = l
	return p
}

// WithEmbedder attaches a lazy provider of the embedding model used for the
// same-task comparison. It is read on each use, so a model loaded or unloaded
// after startup takes effect without rebuilding the pipeline. Returns the
// pipeline for chaining.
func (p *SkillAutoSummaryPipeline) WithEmbedder(provider func() embedding.Embedder) *SkillAutoSummaryPipeline {
	if p == nil {
		return nil
	}
	p.embedder = provider
	return p
}

// autoSummarySessionKey identifies the conversation a draft was distilled
// from. SessionID alone is the agent loop ID, which is the literal "chat" for
// every foreground turn regardless of which task tab produced it: keying
// idempotency on it lets one tab suppress another's draft, and log lines
// cannot be attributed to a tab. UserID is the per-tab owner, so the pair is
// unique.
func autoSummarySessionKey(session *TrajectorySession) string {
	if session == nil {
		return ""
	}
	sid := strings.TrimSpace(session.SessionID)
	owner := strings.TrimSpace(session.UserID)
	if owner == "" {
		return sid
	}
	if sid == "" {
		return owner
	}
	return owner + "|" + sid
}

// RunPipeline executes the full skill auto-summary pipeline for a session.
// It is idempotent: repeated calls with the same session_id are skipped.
// Each stage is run sequentially; any failure aborts subsequent stages.
func (p *SkillAutoSummaryPipeline) RunPipeline(session *TrajectorySession) {
	if p == nil || session == nil {
		return
	}
	sid := autoSummarySessionKey(session)
	if !isAutoSummaryEligibleSession(session) {
		log.Printf("[skill-auto-summary] session=%s skipped due to terminal status=%q", sid, session.Status)
		return
	}
	if codingSubAgentSessionLacksEffectEvidence(session) {
		log.Printf("[skill-auto-summary] session=%s skipped: coding session produced no file/command effect (plan-only or read-only run teaches no executable recipe)", sid)
		return
	}

	// Idempotency check must check and mark in the same critical section
	// to prevent two goroutines from both passing the check.
	p.mu.Lock()
	if p.processed[sid] {
		p.mu.Unlock()
		log.Printf("[skill-auto-summary] session %s already processed, skipping", sid)
		return
	}
	p.rememberProcessedLocked(sid)
	p.mu.Unlock()

	// Ensure activity is cleared when pipeline exits (success or failure).
	defer p.clearActivity()

	// Update activity store to indicate summarizing is in progress.
	if p.activity != nil {
		p.activity.Update(&AgentActivity{
			Source:      "skill_summarizing",
			Task:        "Auto summarize Skill",
			LastSummary: "pipeline started",
		})
	}

	// Stage 1: AnalyzeComplexity
	complexity := AnalyzeComplexity(session)
	log.Printf("[skill-auto-summary] session=%s stage=AnalyzeComplexity result=%s steps=%d tools=%d turns=%d",
		sid, complexity.Score, complexity.StepCount, complexity.ToolKindCount, complexity.TurnCount)
	if complexity.Score == "too_simple" {
		log.Printf("[skill-auto-summary] session=%s too_simple, skipping", sid)
		return
	}

	// Stage 2: DraftSkill
	draft, err := DraftSkill(session)
	if err != nil {
		log.Printf("[skill-auto-summary] session=%s stage=DraftSkill error=%v", sid, err)
		return
	}
	log.Printf("[skill-auto-summary] session=%s stage=DraftSkill result=ok name=%s steps=%d",
		sid, draft.Name, len(draft.Steps))

	// A trajectory records host-loop tool calls (web_search, generate_pdf,
	// send_file, ...), but a learned skill is replayed by the GUI skill runner,
	// whose action vocabulary is much smaller. Rewrite each step the way the
	// runner would (python->bash, shell aliases->bash, ...) and drop the steps
	// that still have no runner-executable form. Keeping them produced dead
	// drafts that failed RunnerCompatibility validation on every turn.
	stepsBeforeRunnerFilter := len(draft.Steps)
	draft.Steps = filterAutoSummaryRunnerSteps(draft.Steps)
	if len(draft.Steps) == 0 {
		log.Printf("[skill-auto-summary] session=%s no runner-executable steps after adapting host tool calls, skipping", sid)
		return
	}
	// A draft that lost most of the session's steps is a fragment of the task
	// published under the whole task's name: it cannot produce what the task
	// asks for, so it fails on its first reuse.
	if reason := autoSummaryCoverageRejection(stepsBeforeRunnerFilter, len(draft.Steps)); reason != "" {
		log.Printf("[skill-auto-summary] session=%s skipped: %s", sid, reason)
		return
	}
	evidence := autoSummaryDraftEvidence{
		RunnerStepsBefore: stepsBeforeRunnerFilter,
		RunnerStepsAfter:  len(draft.Steps),
	}
	log.Printf("[skill-auto-summary] session=%s stage=RunnerCoverage kept=%d of=%d",
		sid, evidence.RunnerStepsAfter, evidence.RunnerStepsBefore)
	// Dropping a host-only step must not leave a required argument that no
	// remaining step consumes. The runner would then demand a value it cannot
	// place.
	pruneLearnedSkillUnusedContract(draft)

	// Validate before similarity matching or disk mutation. Previously a draft
	// could reach VersionedUpdate before its structure and security policy were
	// checked, allowing an invalid trajectory to replace a healthy learned skill.
	draft, err = ValidateSkillDraft(draft, p.checker, nil)
	if err != nil {
		log.Printf("[skill-auto-summary] session=%s stage=ValidateSkillDraft error=%v", sid, err)
		return
	}
	log.Printf("[skill-auto-summary] session=%s stage=ValidateSkillDraft result=ok name=%s",
		sid, draft.Name)

	// Reject incompatible drafts before similarity matching. In particular, this
	// must happen before VersionedUpdate so an invalid new trajectory can never
	// overwrite a previously runnable learned skill.
	if err := validateAutoSummaryRunnerCompatibility(draft); err != nil {
		log.Printf("[skill-auto-summary] session=%s stage=RunnerCompatibility error=%v", sid, err)
		return
	}
	log.Printf("[skill-auto-summary] session=%s stage=RunnerCompatibility result=ok runner=%s",
		sid, skill.RunnerBackendGUI)

	// All remaining stages can create or replace a durable definition. Do the
	// dynamic policy check immediately before that boundary rather than treating
	// trajectory logging as authorization. A disabled, missing, unreadable, or
	// kill-switched config produces no skill directory or config overlay.
	app, err := p.automaticMutationApp()
	if err != nil {
		log.Printf("[skill-auto-summary] session=%s durable mutation skipped: %v", sid, err)
		return
	}

	// Stage 2.5: the same task as an installed skill. No word list decides
	// this: the task text is compared for identity, then by the embedding
	// model, so a restated or translated task is still recognized. The
	// installed definition is kept (automatic replacement is still deferred)
	// and the re-derivation is recorded on it, which is the learning loop's
	// reuse signal.
	if existing := p.sameTaskSkill(sid, draft.Description, session.ExperienceDomain); existing != nil {
		p.noteRederivation(app, sid, existing, draft)
		return
	}

	// The quality gate runs before the model call as well as after it. A draft
	// it refuses here is refused after the brief too (see
	// refuseLearnedSkillDraftBeforeBrief), so the brief would be a model call
	// spent on a skill that is never published.
	if assessment, refused := refuseLearnedSkillDraftBeforeBrief(draft, evidence); refused {
		log.Printf("[skill-auto-summary] session=%s stage=QualityGate(before-brief) rejected score=%d reasons=%v",
			sid, assessment.Score, assessment.Reasons)
		return
	}

	// Stage 2.6: BriefSkill — one model call supplies the name, a description
	// of what the recorded steps are for, what to pass for each placeholder,
	// and which MCP arguments are this session's own input. It runs here,
	// after every deterministic gate that can refuse has passed, so no model
	// call is spent on a draft that would be refused anyway. Without a usable
	// brief the naming-only call remains; with no model at all the heuristic
	// draft is published as it is.
	// Runs only on the new-skill path: an installed skill keeps its name.
	// Without an embedding model the same-task question is asked in this
	// call: meaning is still judged by a model, not by shared words.
	if p.namingLLM != nil {
		candidates := p.skillBriefCandidates(session.ExperienceDomain)
		if brief, ok := requestSkillBrief(p.namingLLM, draft.Description, draft, candidates); ok {
			if existing := resolveSkillBriefSameTask(brief, candidates); existing != nil {
				log.Printf("[skill-auto-summary] session=%s stage=FindSimilarSkill(brief) result=matched existing=%s", sid, existing.Name)
				p.noteRederivation(app, sid, existing, draft)
				return
			}
			_, _, lifted := applySkillBrief(draft, brief, p.autoSummaryExistingSkillNames())
			log.Printf("[skill-auto-summary] session=%s stage=BriefSkill result=ok name=%s lifted=%v", sid, draft.Name, lifted)
		} else {
			existingNames := p.autoSummaryExistingSkillNames()
			name, usedLLM := GenerateSkillNameWithLLM(p.namingLLM, draft.Description, draft.Steps, existingNames)
			source := "fallback"
			if usedLLM {
				source = "llm"
			}
			log.Printf("[skill-auto-summary] session=%s stage=NameSkill result=%s name=%s", sid, source, name)
			draft.Name = name
		}
	}

	// Stage 3: the quality gate, again. The pass before the brief left out
	// the description check, which the brief may satisfy, and lifting an input
	// can lower the score. What is published is judged as a whole. The former
	// gate scored a hard-coded simulated success after the candidate had
	// already been written, so it approved every draft that reached it.
	assessment := assessLearnedSkillDraft(draft, evidence)
	if !assessment.Approved {
		log.Printf("[skill-auto-summary] session=%s stage=QualityGate rejected score=%d reasons=%v",
			sid, assessment.Score, assessment.Reasons)
		return
	}
	log.Printf("[skill-auto-summary] session=%s stage=QualityGate approved score=%d", sid, assessment.Score)

	// The heuristic fallback does not receive existing names, and the directory
	// on disk is normalized to kebab case. Reserve a unique name for every new
	// learned skill here; VersionedUpdate returned above intentionally retains
	// the matched skill identity instead.
	draft.Name = uniqueAutoSummarySkillName(draft.Name, p.autoSummaryExistingSkillNames())

	// Stage 3: ValidateSkillDraft again after optional LLM naming. The first
	// validation above protects existing skills from a bad draft; this final pass
	// verifies that an LLM-supplied name still satisfies the same contract before
	// a new skill reaches the quality gate.
	draft, err = ValidateSkillDraft(draft, p.checker, nil)
	if err != nil {
		log.Printf("[skill-auto-summary] session=%s stage=ValidateSkillDraft error=%v", sid, err)
		return
	}
	log.Printf("[skill-auto-summary] session=%s stage=ValidateSkillDraft result=ok name=%s",
		sid, draft.Name)
	if err := refuseLearnedSkillWithoutExitCheck(draft); err != nil {
		log.Printf("[skill-auto-summary] session=%s stage=ExitCheck error=%v", sid, err)
		return
	}
	if err := ensureSkillEvolutionMutationAdmission(app, draft.Name); err != nil {
		log.Printf("[skill-auto-summary] session=%s stage=MutationAdmission blocked=%v", sid, err)
		return
	}

	// Stage 4: write and scan a staging-only candidate. The final directory is
	// not touched until commitStagedSkillInstall has prepared compensation and
	// its config/index/final-audit transaction.
	safeStageSlug := strings.TrimSpace(toKebabCase(draft.Name))
	if safeStageSlug == "" || safeStageSlug == "." || safeStageSlug == ".." || strings.ContainsAny(safeStageSlug, `/\`) {
		safeStageSlug = "skill"
	}
	stagingName := fmt.Sprintf("auto-summary-%s-%d", safeStageSlug, time.Now().UnixNano())
	stagingRoot, err := app.skillStagingDir()
	if err != nil {
		log.Printf("[skill-auto-summary] session=%s stage=ResolveStagingRoot error=%v", sid, err)
		return
	}
	stagingDir, err := skill.PrepareStagingDirInRoot(stagingRoot, stagingName)
	if err != nil {
		log.Printf("[skill-auto-summary] session=%s stage=PrepareStaging error=%v", sid, err)
		return
	}
	stagingOwned := true
	defer func() {
		if stagingOwned {
			skill.CleanupStaging(stagingDir)
		}
	}()
	gateResult, err := runQualityGateInDirectory(draft, p.tagGen, stagingDir, evidence)
	if err != nil {
		log.Printf("[skill-auto-summary] session=%s stage=RunQualityGate error=%v", sid, err)
		return
	}
	log.Printf("[skill-auto-summary] session=%s stage=RunQualityGate result=%s score=%d dir=%s",
		sid, gateResult.Status, gateResult.Score, gateResult.SkillDir)

	// Stage 4.5: Parse the staged definition back into the exact runtime entry,
	// scan it with the non-interactive automatic policy, then publish it via the
	// same directory transaction used by marketplace installs.
	entry, err := loadImportedSkillEntry(stagingDir)
	if err != nil {
		log.Printf("[skill-auto-summary] session=%s stage=LoadStagedDefinition error=%v", sid, err)
		return
	}
	entry.Source = "learned"
	entry.TrustLevel = security.TrustLevelAgentCreated
	entry.SkillDir = stagingDir
	report, err := (experienceSkillStore{executor: p.skillExec}).scanBeforePersist(entry, "register")
	if err != nil {
		log.Printf("[skill-auto-summary] session=%s stage=SecurityAdmission error=%v", sid, err)
		return
	}
	// The setting may have changed while the candidate was staged. Recheck it
	// before the shared committer can publish the directory.
	if _, err := p.automaticMutationApp(); err != nil {
		log.Printf("[skill-auto-summary] session=%s stage=Commit blocked=%v", sid, err)
		return
	}
	if err := ensureSkillEvolutionMutationAdmission(app, draft.Name); err != nil {
		log.Printf("[skill-auto-summary] session=%s stage=Commit blocked=%v", sid, err)
		return
	}
	requestID := fmt.Sprintf("evo_auto_summary_%d", time.Now().UnixNano())
	if err := app.commitAutoSummaryStagedSkillInstall(context.Background(), entry, stagingDir, report, requestID, skillEvolutionConfigRevision(app)); err != nil {
		log.Printf("[skill-auto-summary] session=%s stage=Commit error=%v", sid, err)
		return
	}
	stagingOwned = false
	log.Printf("[skill-auto-summary] session=%s stage=Commit result=ok name=%s", sid, draft.Name)

	// Stage 5: Generation never uploads. The skill is
	// auto-uploaded only after it reaches skill_auto_upload_min_successes
	// successful real runs, via the run path (SkillRunner.tryAutoUpload).
	if normalizeSkillQualityGateStatus(gateResult.Status) == skillQualityGateStatusApproved {
		log.Printf("[skill-auto-summary] session=%s stage=Register result=ok name=%s (auto upload deferred until the success-run threshold is met)", sid, draft.Name)
	} else {
		log.Printf("[skill-auto-summary] session=%s stage=Register skipped (status=%s)", sid, gateResult.Status)
	}
}

// isAutoSummaryEligibleSession keeps failed or interrupted trajectories from
// teaching the system a recipe. Empty status is accepted for older on-disk
// trajectories that predate outcome recording.
func isAutoSummaryEligibleSession(session *TrajectorySession) bool {
	if session == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(session.Status)) {
	case "", "success", "succeeded":
		return true
	default:
		return false
	}
}

// codingSubAgentEffectToolNames are the coding tools whose invocation changes
// the workspace or runs a command. todo_write is deliberately absent: it is a
// control-plane checklist mutation, not task evidence.
var codingSubAgentEffectToolNames = map[string]struct{}{
	"write_file":                {},
	"edit_file":                 {},
	"edit_lines":                {},
	"bash":                      {},
	"download_file":             {},
	"ssh_write_file":            {},
	"ssh_edit_file":             {},
	"ssh_bash":                  {},
	codingSubAgentSpawnToolName: {},
	reportLocalizationToolName:  {},
}

// codingSubAgentSessionLacksEffectEvidence reports whether a coding_subagent
// session ran without any workspace mutation or command. Such a session (for
// example a plan-only turn on the read-only compatibility surface) must not
// teach a skill: the learned recipe would encode "inspect and stop" instead of
// an executable procedure.
func codingSubAgentSessionLacksEffectEvidence(session *TrajectorySession) bool {
	if session == nil || session.Kind != "coding_subagent" {
		return false
	}
	for _, entry := range session.Entries {
		if entry.Role != "tool" {
			continue
		}
		if _, ok := codingSubAgentEffectToolNames[strings.TrimSpace(entry.ToolName)]; ok {
			return false
		}
	}
	return true
}

func (p *SkillAutoSummaryPipeline) autoSummaryExistingSkillNames() map[string]bool {
	if p == nil || p.skillExec == nil {
		return nil
	}
	skills := p.skillExec.loadSkills()
	if len(skills) == 0 {
		return nil
	}
	names := make(map[string]bool, len(skills)*2)
	for _, entry := range skills {
		name := strings.TrimSpace(entry.Name)
		if name == "" {
			continue
		}
		names[name] = true
		names[toKebabCase(name)] = true
	}
	return names
}

func uniqueAutoSummarySkillName(name string, existing map[string]bool) string {
	if len(existing) == 0 {
		return name
	}
	base := strings.TrimSpace(name)
	if base == "" || (!existing[base] && !existing[toKebabCase(base)]) {
		return name
	}
	for suffix := 2; ; suffix++ {
		suffixText := "_" + strconv.Itoa(suffix)
		candidateBase := truncateUTF8Bytes(base, maxAutoSummarySkillNameBytes-len(suffixText))
		candidateBase = strings.TrimRight(candidateBase, "_-")
		if candidateBase == "" {
			// The original name has already passed ValidateSkillDraft, so this is
			// only reachable for an unusually small future name limit.
			candidateBase = "skill"
		}
		candidate := candidateBase + suffixText
		if !existing[candidate] && !existing[toKebabCase(candidate)] {
			return candidate
		}
	}
}

func truncateUTF8Bytes(value string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(value) <= maxBytes {
		return value
	}
	end := 0
	for _, r := range value {
		size := utf8.RuneLen(r)
		if size < 0 {
			size = 1
		}
		if end+size > maxBytes {
			break
		}
		end += size
	}
	return value[:end]
}

// clearActivity clears the skill_summarizing activity from the store.
func (p *SkillAutoSummaryPipeline) clearActivity() {
	if p != nil && p.activity != nil {
		p.activity.Clear("skill_summarizing")
	}
}

// sameTaskSkill returns the installed learned skill whose task the text
// states, or nil. It is the learning loop's same-task test, and it consults
// no word list.
//
// First the task text itself: a learned skill whose task text is this text
// is this task, whatever its status. That also keeps a quarantined recipe
// from being learned again under a new name. Then, when an embedding model
// is loaded, the meaning of the text: see findSameTaskLearnedSkillByVector.
// With neither an embedding model nor a chat model a restated task is not
// recognized, and the draft is published as a new skill.
func (p *SkillAutoSummaryPipeline) sameTaskSkill(sid, text, domain string) *corelib.NLSkillEntry {
	text = strings.TrimSpace(learnedSkillTaskFromHostPrompt(text))
	if p == nil || p.skillExec == nil || text == "" {
		return nil
	}
	skills := p.skillExec.loadSkills()
	folded := foldLearnedSkillTaskText(text)
	for i := range skills {
		if learnedSkillSource(skills[i].Source) && foldLearnedSkillTaskText(learnedSkillStoredRequest(skills[i].Description)) == folded {
			log.Printf("[skill-auto-summary] session=%s stage=FindSimilarSkill result=matched by task text existing=%s", sid, skills[i].Name)
			return &skills[i]
		}
	}
	emb := p.learningEmbedder()
	if emb == nil {
		log.Printf("[skill-auto-summary] session=%s stage=FindSimilarSkill result=unmatched (no embedding model; the same-task question goes to the model)", sid)
		return nil
	}
	existing := findSameTaskLearnedSkillByVector(p.skillExec, text, domain, emb)
	if existing == nil {
		log.Printf("[skill-auto-summary] session=%s stage=FindSimilarSkill result=unmatched by vector", sid)
	}
	return existing
}

// foldLearnedSkillTaskText makes two writings of one task comparable: case
// and whitespace do not distinguish tasks.
func foldLearnedSkillTaskText(text string) string {
	return strings.ToLower(strings.Join(strings.Fields(text), " "))
}

// learningEmbedder is the pipeline's embedding model, or nil when none is
// loaded.
func (p *SkillAutoSummaryPipeline) learningEmbedder() embedding.Embedder {
	if p == nil || p.embedder == nil {
		return nil
	}
	emb := p.embedder()
	if emb == nil || embedding.IsNoop(emb) {
		return nil
	}
	return emb
}

// skillBriefCandidates are the installed learned skills the model may name
// as the same task. It is empty when an embedding model answered that
// question already, so the brief stays small where it can.
func (p *SkillAutoSummaryPipeline) skillBriefCandidates(domain string) []corelib.NLSkillEntry {
	if p == nil || p.skillExec == nil || p.learningEmbedder() != nil {
		return nil
	}
	agentDomain := corelib.NormalizeSkillExperienceDomain(domain)
	var out []corelib.NLSkillEntry
	for _, entry := range p.skillExec.loadSkills() {
		if !learnedSkillSource(entry.Source) || strings.TrimSpace(entry.Name) == "" {
			continue
		}
		switch normalizeSkillEntryStatus(entry.Status) {
		case skillEntryStatusActive, skillEntryStatusUnknown:
		default:
			continue
		}
		view := admissionSkillView(entry)
		if agentDomain != corelib.SkillDomainUniversal && !corelib.SkillVisibleInExperienceDomain(view.ExperienceDomain, agentDomain) {
			continue
		}
		out = append(out, entry)
		if len(out) >= learnedSkillBriefMaxCandidates {
			break
		}
	}
	return out
}

// noteRederivation keeps the installed definition and records on it that a
// later session wanted its task again. This is where a learning used to be
// silently dropped: a similar trajectory logged "existing skill is better,
// skipping iteration" and returned, so the loop neither improved the skill
// nor noted that it had been wanted again.
func (p *SkillAutoSummaryPipeline) noteRederivation(app *App, sid string, existing *corelib.NLSkillEntry, draft *skill.SkillYAMLFile) {
	if shouldUpdateSkill(draft, existing) {
		// The former Versioner path rewrote YAML and then independently wrote
		// the config overlay. It did not cover both operations with the
		// directory publication transaction, so an index/audit failure could
		// leave an unregistered or partially updated definition. Do not turn a
		// successful trajectory into an implicit replacement until that path is
		// staged and committed as one transaction.
		log.Printf("[skill-auto-summary] session=%s stage=VersionedUpdate deferred: automatic replacement requires a reviewed staged transaction", sid)
	}
	app.recordLearnedSkillRederivation(existing.Name)
}

// shouldUpdateSkill permits automatic replacement only when the draft preserves
// the executable action plan and demonstrably removes recorded failures. A
// shorter trace is not evidence of an improvement: it may have omitted a
// required validation or deployment action. Structural optimizations that alter
// the plan should be proposed separately, not silently applied by auto-summary.
func shouldUpdateSkill(newDraft *skill.SkillYAMLFile, existing *corelib.NLSkillEntry) bool {
	if newDraft == nil || existing == nil || !sameAutoSummaryActionPlan(newDraft.Steps, existing.Steps) {
		return false
	}

	newSteps := len(newDraft.Steps)

	newErrors := 0
	for _, s := range newDraft.Steps {
		if s.OnError == "skip" {
			newErrors++
		}
	}
	oldErrors := 0
	for _, s := range existing.Steps {
		if s.OnError == "skip" || s.OnError == "continue" {
			oldErrors++
		}
	}

	return newSteps == len(existing.Steps) && newErrors < oldErrors
}

func sameAutoSummaryActionPlan(draftSteps []skill.SkillYAMLStep, existingSteps []corelib.NLSkillStep) bool {
	if len(draftSteps) == 0 || len(draftSteps) != len(existingSteps) {
		return false
	}
	for i := range draftSteps {
		if !sameAutoSummaryStepContract(draftSteps[i], existingSteps[i]) {
			return false
		}
	}
	return true
}

// sameAutoSummaryStepContract compares every execution-affecting field. An
// action name alone is insufficient: changing a command, path, repeat count,
// condition, timeout, poll, or loop can materially change a skill while still
// appearing to be a lower-error run. OnError is intentionally excluded: it is
// the observed-failure signal that this function is comparing. Names are
// display-only and deliberately excluded. Existing fallback steps are not
// generated by this pipeline, so refuse to auto-replace them rather than
// discard their recovery behavior.
func sameAutoSummaryStepContract(draft skill.SkillYAMLStep, existing corelib.NLSkillStep) bool {
	if skill.NormalizeStepActionName(draft.Action) != skill.NormalizeStepActionName(existing.Action) ||
		draft.Condition != existing.Condition ||
		draft.When != existing.When ||
		draft.Label != existing.Label ||
		existing.FallbackStep != nil ||
		!sameAutoSummaryParams(normalizeAutoSummaryParams(draft.Params, draft.TimeoutSeconds), normalizeAutoSummaryParams(existing.Params, 0)) ||
		!reflect.DeepEqual(normalizeAutoSummaryCapture(draft.Capture), normalizeAutoSummaryCapture(existing.Capture)) ||
		!sameAutoSummaryPoll(draft.Poll, existing.Poll) ||
		!sameAutoSummaryLoop(draft.Loop, existing.Loop) {
		return false
	}
	return true
}

// sameAutoSummaryParams compares JSON/YAML-derived values semantically. A
// live tool call represents numbers as float64, while a YAML round-trip may
// preserve them as int or uint; reflect.DeepEqual would reject an otherwise
// identical execution contract and prevent safe failure-only updates.
func sameAutoSummaryParams(left, right map[string]interface{}) bool {
	if len(left) == 0 || len(right) == 0 {
		return len(left) == 0 && len(right) == 0
	}
	if len(left) != len(right) {
		return false
	}
	for key, leftValue := range left {
		rightValue, ok := right[key]
		if !ok || !sameAutoSummaryValue(leftValue, rightValue) {
			return false
		}
	}
	return true
}

func sameAutoSummaryValue(left, right interface{}) bool {
	if leftNumber, ok := autoSummaryNumber(left); ok {
		rightNumber, rightOK := autoSummaryNumber(right)
		return rightOK && sameAutoSummaryNumber(leftNumber, rightNumber)
	}
	switch leftValue := left.(type) {
	case map[string]interface{}:
		rightValue, ok := right.(map[string]interface{})
		return ok && sameAutoSummaryParams(leftValue, rightValue)
	case []interface{}:
		rightValue, ok := right.([]interface{})
		if !ok || len(leftValue) != len(rightValue) {
			return false
		}
		for i := range leftValue {
			if !sameAutoSummaryValue(leftValue[i], rightValue[i]) {
				return false
			}
		}
		return true
	default:
		return reflect.DeepEqual(left, right)
	}
}

type autoSummaryNumericValue struct {
	isFloat  bool
	isSigned bool
	float    float64
	signed   int64
	unsigned uint64
}

func sameAutoSummaryNumber(left, right autoSummaryNumericValue) bool {
	if left.isFloat || right.isFloat {
		leftFloat, leftOK := left.asExactFloat()
		rightFloat, rightOK := right.asExactFloat()
		return leftOK && rightOK && leftFloat == rightFloat
	}
	if left.isSigned && left.signed < 0 || right.isSigned && right.signed < 0 {
		return left.isSigned && right.isSigned && left.signed == right.signed
	}
	return left.asUnsigned() == right.asUnsigned()
}

func (value autoSummaryNumericValue) asUnsigned() uint64 {
	if value.isSigned {
		return uint64(value.signed)
	}
	return value.unsigned
}

func (value autoSummaryNumericValue) asExactFloat() (float64, bool) {
	if value.isFloat {
		return value.float, !math.IsNaN(value.float) && !math.IsInf(value.float, 0)
	}
	const maxExactlyRepresentableInteger = uint64(1 << 53)
	if value.isSigned && value.signed < 0 {
		magnitude := uint64(-(value.signed + 1)) + 1
		if magnitude > maxExactlyRepresentableInteger {
			return 0, false
		}
		return float64(value.signed), true
	}
	unsigned := value.asUnsigned()
	if unsigned > maxExactlyRepresentableInteger {
		return 0, false
	}
	return float64(unsigned), true
}

func autoSummaryNumber(value interface{}) (autoSummaryNumericValue, bool) {
	switch number := value.(type) {
	case int:
		return autoSummaryNumericValue{isSigned: true, signed: int64(number)}, true
	case int8:
		return autoSummaryNumericValue{isSigned: true, signed: int64(number)}, true
	case int16:
		return autoSummaryNumericValue{isSigned: true, signed: int64(number)}, true
	case int32:
		return autoSummaryNumericValue{isSigned: true, signed: int64(number)}, true
	case int64:
		return autoSummaryNumericValue{isSigned: true, signed: number}, true
	case uint:
		return autoSummaryNumericValue{unsigned: uint64(number)}, true
	case uint8:
		return autoSummaryNumericValue{unsigned: uint64(number)}, true
	case uint16:
		return autoSummaryNumericValue{unsigned: uint64(number)}, true
	case uint32:
		return autoSummaryNumericValue{unsigned: uint64(number)}, true
	case uint64:
		return autoSummaryNumericValue{unsigned: number}, true
	case float32:
		return autoSummaryNumericValue{isFloat: true, float: float64(number)}, true
	case float64:
		return autoSummaryNumericValue{isFloat: true, float: number}, true
	default:
		return autoSummaryNumericValue{}, false
	}
}

func normalizeAutoSummaryParams(params map[string]interface{}, timeoutSeconds int) map[string]interface{} {
	if len(params) == 0 && timeoutSeconds <= 0 {
		return nil
	}
	normalized := make(map[string]interface{}, len(params)+1)
	for key, value := range params {
		normalized[key] = value
	}
	if timeoutSeconds > 0 {
		normalized["timeout"] = float64(timeoutSeconds)
	}
	return normalized
}

func normalizeAutoSummaryCapture(capture map[string]string) map[string]string {
	if len(capture) == 0 {
		return nil
	}
	return capture
}

func sameAutoSummaryPoll(draft *skill.SkillYAMLStepPoll, existing *corelib.StepPollConfig) bool {
	if draft == nil || existing == nil {
		return draft == nil && existing == nil
	}
	return draft.Interval == existing.Interval && draft.MaxAttempts == existing.MaxAttempts &&
		draft.UntilMatch == existing.UntilMatch && draft.UntilStatus == existing.UntilStatus
}

func sameAutoSummaryLoop(draft *skill.SkillYAMLStepLoop, existing *corelib.StepLoopConfig) bool {
	if draft == nil || existing == nil {
		return draft == nil && existing == nil
	}
	return draft.MaxIterations == existing.MaxIterations && draft.UntilStep == existing.UntilStep &&
		draft.UntilMatch == existing.UntilMatch && draft.OnFailStep == existing.OnFailStep
}
