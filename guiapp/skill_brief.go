package guiapp

import (
	"encoding/json"
	"fmt"
	"log"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/embedding"
	"github.com/RapidAI/CodeClaw/corelib/skill"
)

// skillBrief is what a model adds to a mechanically drafted learned skill: a
// name, a sentence saying what the recorded steps are for, what a later
// caller must supply for each placeholder, and which MCP arguments carry the
// session's own input. The draft stays the authority on WHAT runs; the brief
// only says what it is for and what varies. Without it the description is the
// first user message cut to 60 runes and a parameter is "path_1", which the
// agent cannot match to a later request or fill in.
//
// The request stays in the description as the skill's identity
// (joinLearnedSkillSummary): the sentence goes before it and never replaces
// it.
//
// Nothing here consults a word list. A list of keywords or generic fragments
// is tied to one language and misfires on the next, so every judgment about
// meaning (is this the same task, is this value an input) is made by a model:
// the embedding model or the chat model. The code only validates shape.
type skillBrief struct {
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Params      []skillBriefParam `json:"params"`
	// SameTaskSkill names a listed installed skill that performs the same
	// task as this draft. It is asked only when no embedding model is
	// available; with one, the vector comparison answers that first.
	SameTaskSkill string `json:"same_task_skill"`
	// Inputs point at MCP arguments that hold the session's own input and
	// should become parameters of the skill.
	Inputs []skillBriefInput `json:"inputs"`
}

type skillBriefParam struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

type skillBriefInput struct {
	Step        int    `json:"step"` // 1-based index of the step
	Key         string `json:"key"`  // dotted path to the argument, e.g. "arguments.query"
	Description string `json:"description"`
}

const (
	learnedSkillBriefDescriptionMaxRunes = 160
	learnedSkillBriefParamMaxRunes       = 80
	learnedSkillBriefTaskMaxRunes        = 200
	learnedSkillBriefStepValueMaxRunes   = 100
	// learnedSkillBriefCandidateClip bounds one installed skill's line in
	// the same-task question, and the candidate cap bounds the question. A
	// summarized skill's line carries a sentence and its request.
	learnedSkillBriefCandidateClip = 120
	learnedSkillBriefMaxCandidates = 30
)

// skillBriefSystemPrompt asks for ONE JSON object. The rules the code also
// enforces are the ones a model is most likely to break: session operands in
// the description, invented placeholders, and a description that promises
// more than the recorded steps do. The same-task question
// (skillBriefSameTaskRule) is added only when installed skills are listed.
const skillBriefSystemPrompt = `You write the catalog entry of a reusable skill for an AI agent.
The skill is a fixed list of steps recorded from one successful session. A later agent reads your text to decide whether to run the skill for a new request and what arguments to pass.
Return ONE JSON object and nothing else:
{"name": "<snake_case english name>", "description": "<one sentence>", "params": [{"name": "<placeholder name>", "description": "<what to supply>"}], "inputs": [{"step": 1, "key": "<argument path>", "description": "<what to supply>"}]}
Rules:
- name: 2 to 6 lowercase words joined by underscores, at most 40 characters, letters/digits/underscores only, no craft_ prefix.
- description: ONE sentence, at most 120 characters, in the language of the task. Say what the recorded steps accomplish and when to use the skill. Describe only what the steps do; never add a capability they do not have.
- Never copy a local file path, URL or email address from the session into your text; name it by its role (e.g. "a report file", "the target host").
- params: exactly one entry for every placeholder the skill declares, using that exact name. Say what a later caller must supply for it (at most 60 characters). Do not invent placeholders.
- inputs: an MCP step argument whose value is specific to this one session (what was asked for, written, sent or looked up) rather than a setting of the tool. Point at it as "arguments.<name>" and say what to supply. Leave inputs empty when every argument is a setting.`

// skillBriefSameTaskRule extends the response and the rules when the request
// lists installed skills for the same-task question.
const skillBriefSameTaskRule = `Add one more field to the object:
"same_task_skill": "" — a name from "Installed skills" ONLY when that skill performs the same task as the recorded steps (a different wording of one task is the same task; a related or broader task is not). When in doubt leave it empty.`

// requestSkillBrief asks the model for the brief of a drafted skill. Any
// failure (unconfigured, call error, unusable JSON) returns false and the
// caller keeps the deterministic draft. candidates are installed skills the
// model may name as the same task; empty skips that question.
func requestSkillBrief(llm skillNamingLLM, task string, draft *skill.SkillYAMLFile, candidates []corelib.NLSkillEntry) (skillBrief, bool) {
	if llm == nil || !llm.IsConfigured() || draft == nil {
		return skillBrief{}, false
	}
	resp, err := llm.ChatCall(buildSkillBriefMessages(task, draft, candidates))
	if err != nil {
		log.Printf("[skill-brief] LLM call failed, keeping the deterministic draft: %v", err)
		return skillBrief{}, false
	}
	brief, ok := parseSkillBrief(resp)
	if !ok {
		log.Printf("[skill-brief] unusable LLM brief %q, keeping the deterministic draft", truncateNameForLog(resp))
		return skillBrief{}, false
	}
	return brief, true
}

// buildSkillBriefMessages renders the task and the drafted steps. Session
// operands are already placeholders; the remaining literals are what the skill
// will publish anyway, and credentials are masked before they leave the
// process for this call.
func buildSkillBriefMessages(task string, draft *skill.SkillYAMLFile, candidates []corelib.NLSkillEntry) []map[string]string {
	var b strings.Builder
	b.WriteString("Task: ")
	b.WriteString(redactLearnedSkillText(task, learnedSkillBriefTaskMaxRunes))
	b.WriteString("\nRecorded steps:")
	for i, step := range draft.Steps {
		fmt.Fprintf(&b, "\n%d. %s %s", i+1, skill.NormalizeStepActionName(step.Action), renderSkillBriefStepParams(step.Params))
	}
	if len(draft.Params) > 0 {
		b.WriteString("\nDeclared placeholders:")
		for _, param := range draft.Params {
			fmt.Fprintf(&b, "\n- %s: %s", param.Name, param.Description)
		}
	}
	system := skillBriefSystemPrompt
	if len(candidates) > 0 {
		system += "\n" + skillBriefSameTaskRule
		b.WriteString("\nInstalled skills:")
		for _, entry := range candidates {
			fmt.Fprintf(&b, "\n- %s: %s", entry.Name, clipRunes(skillAdmissionPublishedDescription(entry.Source, entry.Description), learnedSkillBriefCandidateClip))
		}
	}
	return []map[string]string{
		{"role": "system", "content": system},
		{"role": "user", "content": b.String()},
	}
}

func renderSkillBriefStepParams(params map[string]interface{}) string {
	if len(params) == 0 {
		return ""
	}
	keys := make([]string, 0, len(params))
	for key := range params {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, key+"="+clipSkillBriefValue(params[key]))
	}
	return strings.Join(parts, " ")
}

func clipSkillBriefValue(value interface{}) string {
	var text string
	switch v := value.(type) {
	case string:
		text = v
	default:
		if raw, err := json.Marshal(v); err == nil {
			text = string(raw)
		} else {
			text = fmt.Sprint(v)
		}
	}
	text = redactCredentialText(text)
	runes := []rune(text)
	if len(runes) > learnedSkillBriefStepValueMaxRunes {
		return string(runes[:learnedSkillBriefStepValueMaxRunes]) + "…"
	}
	return text
}

// parseSkillBrief accepts a bare JSON object or one wrapped in a code fence,
// and ignores prose around it (including prose containing braces such as
// {{placeholder}}). Trailing commas and comments are not repaired: a brief the
// model could not serialize is not worth guessing at.
func parseSkillBrief(raw string) (skillBrief, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return skillBrief{}, false
	}
	isUsable := func(b skillBrief) bool {
		return strings.TrimSpace(b.Name) != "" || strings.TrimSpace(b.Description) != "" || len(b.Params) > 0 ||
			strings.TrimSpace(b.SameTaskSkill) != "" || len(b.Inputs) > 0
	}
	if strings.HasPrefix(raw, "{") {
		var brief skillBrief
		if err := json.Unmarshal([]byte(raw), &brief); err == nil {
			if isUsable(brief) {
				return brief, true
			}
			return skillBrief{}, false
		}
	}
	for offset := 0; offset < len(raw); {
		rel := strings.IndexByte(raw[offset:], '{')
		if rel < 0 {
			break
		}
		start := offset + rel
		dec := json.NewDecoder(strings.NewReader(raw[start:]))
		var brief skillBrief
		if err := dec.Decode(&brief); err == nil && isUsable(brief) {
			return brief, true
		}
		offset = start + 1
	}
	return skillBrief{}, false
}

// resolveSkillBriefSameTask returns the installed skill the model named as
// the same task, or nil when it named nothing or something that is not an
// installed candidate. The model's answer is only ever resolved against the
// list it was shown.
func resolveSkillBriefSameTask(brief skillBrief, candidates []corelib.NLSkillEntry) *corelib.NLSkillEntry {
	named := strings.TrimSpace(brief.SameTaskSkill)
	if named == "" {
		return nil
	}
	for i := range candidates {
		if strings.EqualFold(strings.TrimSpace(candidates[i].Name), named) {
			return &candidates[i]
		}
	}
	for i := range candidates {
		if candidates[i].MatchesName(named) {
			return &candidates[i]
		}
	}
	return nil
}

// applySkillBrief merges a brief into the draft. Each field is taken only when
// it survives the same checks a hand-written definition must pass, so a bad
// name or a description carrying a session operand leaves the deterministic
// value in place. Existing skill names are avoided the same way the
// naming-only path avoids them. It returns the placeholders that were lifted.
func applySkillBrief(draft *skill.SkillYAMLFile, brief skillBrief, existingNames map[string]bool) (nameUsed, descriptionUsed bool, lifted []string) {
	if draft == nil {
		return false, false, nil
	}
	if base, ok := sanitizeLLMSkillName(brief.Name); ok {
		draft.Name = resolveLearnedSkillName(base, existingNames)
		nameUsed = true
	}
	if description := usableSkillBriefText(brief.Description, learnedSkillBriefDescriptionMaxRunes); description != "" {
		// The sentence says what the steps are for. It goes before the request,
		// which stays in the description as the skill's identity: the same-task
		// test, the identity triggers and the admission vector read that request,
		// and a later session stating it again is still recognized with no model
		// involved. Replacing the description outright left those paths reading
		// a paraphrase, so the very request a skill was learned from could fail
		// to bring it back.
		draft.Description = joinLearnedSkillSummary(description, learnedSkillTaskFromHostPrompt(draft.Description))
		descriptionUsed = true
	}
	declared := map[string]int{}
	for i, param := range draft.Params {
		declared[strings.ToLower(strings.TrimSpace(param.Name))] = i
	}
	for _, param := range brief.Params {
		index, ok := declared[strings.ToLower(strings.TrimSpace(param.Name))]
		if !ok {
			continue
		}
		if description := usableSkillBriefText(param.Description, learnedSkillBriefParamMaxRunes); description != "" {
			draft.Params[index].Description = description
		}
	}
	return nameUsed, descriptionUsed, liftLearnedSkillInputs(draft, brief.Inputs)
}

var learnedSkillInputNameRe = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

// learnedSkillMCPArgumentObjects are the parameter keys under which an MCP
// step carries its tool's arguments.
var learnedSkillMCPArgumentObjects = []string{"arguments", "args", "input", "params"}

// liftLearnedSkillInputs turns the MCP arguments the model pointed at into
// required parameters and returns their placeholder names. Only a whole
// string value under an MCP step's arguments object is lifted, so a command
// string is never cut. A pointer that resolves to nothing, to a value that is
// already a placeholder, or to a step that is not an MCP call is ignored: the
// model's judgment is acted on only where the draft agrees on shape.
func liftLearnedSkillInputs(draft *skill.SkillYAMLFile, inputs []skillBriefInput) []string {
	if draft == nil {
		return nil
	}
	var lifted []string
	taken := map[string]bool{}
	for _, name := range draft.RequiredArgs {
		if n := strings.ToLower(strings.TrimSpace(name)); n != "" {
			taken[n] = true
		}
	}
	for _, param := range draft.Params {
		if n := strings.ToLower(strings.TrimSpace(param.Name)); n != "" {
			taken[n] = true
		}
	}
	for _, input := range inputs {
		if input.Step < 1 || input.Step > len(draft.Steps) {
			continue
		}
		index := input.Step - 1
		if skill.NormalizeStepActionName(draft.Steps[index].Action) != "call_mcp_tool" {
			continue
		}
		name, ok := liftLearnedSkillInputValue(draft.Steps[index].Params, input.Key, taken)
		if !ok {
			continue
		}
		description := usableSkillBriefText(input.Description, learnedSkillBriefParamMaxRunes)
		if description == "" {
			description = name + " passed to the MCP tool of step " + strconv.Itoa(input.Step)
		}
		draft.Params = append(draft.Params, skill.SkillYAMLParam{Name: name, Type: "string", Required: true, Description: description})
		draft.RequiredArgs = append(draft.RequiredArgs, name)
		lifted = append(lifted, name)
	}
	return lifted
}

// liftLearnedSkillInputValue follows a dotted key path from an MCP step's
// arguments object to a string leaf and replaces that leaf with a
// placeholder named after it.
func liftLearnedSkillInputValue(params map[string]interface{}, key string, taken map[string]bool) (string, bool) {
	segments := strings.Split(strings.TrimSpace(key), ".")
	if len(segments) < 2 {
		return "", false
	}
	segments[0] = strings.ToLower(strings.TrimSpace(segments[0]))
	if !containsString(learnedSkillMCPArgumentObjects, segments[0]) {
		return "", false
	}
	container := params
	for _, segment := range segments[:len(segments)-1] {
		next, ok := container[segment].(map[string]interface{})
		if !ok {
			return "", false
		}
		container = next
	}
	leaf := segments[len(segments)-1]
	value, ok := container[leaf].(string)
	if !ok || strings.TrimSpace(value) == "" || strings.Contains(value, "{{") {
		return "", false
	}
	name := learnedSkillInputName(leaf, taken)
	if name == "" {
		return "", false
	}
	container[leaf] = "{{" + name + "}}"
	taken[name] = true
	return name, true
}

// learnedSkillInputName derives a placeholder from the argument name. Empty
// when nothing usable remains or the name is taken by another placeholder;
// that value then stays literal rather than colliding.
func learnedSkillInputName(leaf string, taken map[string]bool) string {
	base := strings.ToLower(strings.TrimSpace(leaf))
	base = strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_':
			return r
		default:
			return '_'
		}
	}, base)
	base = strings.Trim(base, "_")
	if !learnedSkillInputNameRe.MatchString(base) {
		return ""
	}
	if !taken[base] {
		return base
	}
	for i := 2; i <= 9; i++ {
		candidate := base + "_" + strconv.Itoa(i)
		if !taken[candidate] {
			return candidate
		}
	}
	return ""
}

// usableSkillBriefText strips session operands and redaction-class text from
// model output and caps it. Empty when too little is left to say anything.
func usableSkillBriefText(text string, maxRunes int) string {
	text = redactLearnedSkillText(text, maxRunes)
	if !learnedSkillTextHasContent(text) {
		return ""
	}
	return text
}

var learnedSkillRedactionPlaceholderRe = regexp.MustCompile(`<[^<>\s]+>`)

// learnedSkillTextHasContent reports whether text says something: at least
// autoSummaryMinDescriptionRunes letters or digits remain once redaction
// placeholders are removed. It counts content and consults no word list; a
// list of "generic" words is tied to one language.
func learnedSkillTextHasContent(text string) bool {
	stripped := learnedSkillRedactionPlaceholderRe.ReplaceAllString(text, "")
	count := 0
	for _, r := range stripped {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			count++
		}
	}
	return count >= autoSummaryMinDescriptionRunes
}

// findSameTaskLearnedSkillByVector returns the installed learned skill whose
// task the text restates, judged by the embedding model. It shares the
// measured space of runtime skill admission (same query instruction, same
// document text, same accept line), so a wording the keywords do not share is
// still recognized, in any language the embedding model covers. Unlike
// admission it does not refuse on a near tie: when two installed skills both
// cover the task, the task is already covered.
func findSameTaskLearnedSkillByVector(exec *SkillExecutor, text, domain string, emb embedding.Embedder) *corelib.NLSkillEntry {
	if exec == nil || emb == nil || embedding.IsNoop(emb) {
		return nil
	}
	text = strings.TrimSpace(text)
	if len([]rune(text)) < 4 {
		return nil
	}
	// Prompt-disabled Qwen3 has no measured accept region (see admission).
	if embedding.EmbedderFamily(emb) == embedding.FamilyQwen3 && !skillAdmissionInstructed(emb) {
		return nil
	}
	agentDomain := corelib.NormalizeSkillExperienceDomain(domain)
	var cands []corelib.NLSkillEntry
	var docs []string
	for _, entry := range exec.loadSkills() {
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
		doc := skillAdmissionDocText(view.Description)
		if doc == "" {
			continue
		}
		cands = append(cands, entry)
		docs = append(docs, doc)
	}
	if len(cands) == 0 {
		return nil
	}
	query, vectors, ok := embedSkillAdmissionVectors(emb, text, docs)
	if !ok || len(query) == 0 || len(vectors) != len(cands) {
		return nil
	}
	best, bestRaw := -1, 0.0
	for i, vec := range vectors {
		raw := float64(cosine32(query, vec))
		if math.IsNaN(raw) || math.IsInf(raw, 0) {
			continue
		}
		if raw > bestRaw || (best >= 0 && raw == bestRaw && cands[i].Name < cands[best].Name) {
			best, bestRaw = i, raw
		}
	}
	if best < 0 || bestRaw-skillAdmissionVectorBaselineFor(emb) < skillAdmissionVectorMargin {
		return nil
	}
	log.Printf("[skill-auto-summary] same-task vector hit skill=%s cosine=%.3f", cands[best].Name, bestRaw)
	return &cands[best]
}

// skillLearningEmbedder is the embedding model the learning loop uses for
// meaning comparisons. Nil when none is loaded.
func (a *App) skillLearningEmbedder() embedding.Embedder {
	if a == nil || a.imHandler == nil || a.imHandler.interruptHandler == nil {
		return nil
	}
	emb := a.imHandler.interruptHandler.EmbedderForSubAgent()
	if emb == nil || embedding.IsNoop(emb) {
		return nil
	}
	return emb
}
