package guiapp

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/intent"
	"github.com/RapidAI/CodeClaw/corelib/skill"
)

// Skill admission is how a complex task uses an installed skill without
// reopening the manage_skill gateway.
//
// The managed turn never shows the skill catalog, and a skill without a
// reviewed contract is quarantined, so the model cannot find or run one.
// The host therefore decides before the request:
//
//  1. On a complex task, score installed skills in this experience pool.
//     A match is used only when it is the right skill (its name or a trigger
//     is in the request) and it is complete (the runner can execute it, or it
//     is an agent-guided workflow with its instructions). A learned skill
//     whose steps still embed a session path, URL, or email is not complete:
//     those values are parameters, and the draft that failed to bind them is
//     not a skill. When the name and every trigger miss, one reusable learned
//     recipe can still match by its description embedding, unless the user
//     named a skill. A named miss stays on search and install.
//  2. A runnable match is published as a closed skill_* function. Its
//     parameters are that skill's parameter contract, so a required path is
//     required on the first call. The host keeps the skill identity.
//  3. An agent-guided match injects its instructions and the host tools those
//     instructions need. It is not a manage_skill run.
//  4. When nothing qualifies, a document or office turn stays on generate_pdf
//     or office. search_and_install_skill is listed only when the user asked
//     to find or install a skill. Remote mode closes the native tool until
//     that call runs, so a miss must not become a market install.
//
// Listing the tool is not use. The call authorizer accepts the admitted
// name, refuses the generic tools that would finish the task instead, and
// the loop reminds the model once if it stops without calling. After the
// admitted call has run, generic tools are available again. An agent-guided
// workflow keeps its file tools and keeps generate_pdf, office, and
// craft_tool closed for the turn.
//
// Lookups (weather, search, mail, a single file delete) are not complex
// tasks, so they neither bind a skill nor search the market. A trigger
// match on a host procedure is still the execution plan on a full
// non-operational surface: the markdown is the procedure, so the turn
// publishes the host file tools instead of binding the runner step or
// opening the market.

const (
	skillAdmissionMinScore = 10
	skillAdmissionMaxBound = 3
)

type skillAdmissionMode int

const (
	skillAdmissionNone skillAdmissionMode = iota
	skillAdmissionBound
	skillAdmissionGuided
	skillAdmissionRemote
)

type admittedSkillBinding struct {
	Alias         string
	Name          string
	StableID      string
	Version       string
	ContentDigest string
	Description   string
	// Params is the runner parameter contract: declared params completed
	// from placeholders and required_args. The admitted function schema is
	// this list.
	Params []corelib.NLSkillParam
	// DeclaredCaptures are output variables the skill's steps named.
	// An admitted skill with none keeps the one-reminder obligation.
	// A skill with any stays unfinished until a run assigns each one.
	DeclaredCaptures []string
}

type skillAdmissionDecision struct {
	Mode   skillAdmissionMode
	Bound  []admittedSkillBinding
	Guided []NLSkillDefinition
}

func (h *IMMessageHandler) skillAdmissionForTurn(ctx *LoopContext, userText string) skillAdmissionDecision {
	if h == nil || ctx != nil && (ctx.WorkflowAgentLoop || ctx.Platform == "ve_group_executor") {
		return skillAdmissionDecision{}
	}
	if goalContinuationPhase(userText) == "plan" {
		return skillAdmissionDecision{}
	}
	text := skillAdmissionTaskText(userText)
	if text == "" {
		return skillAdmissionDecision{}
	}
	if !complexSkillTask(ctx, text) {
		// The label is not a skill task. A trigger-matched host procedure
		// is still this turn's plan: the vision fallthrough that injected
		// its SKILL.md is one of these turns, and binding nothing there
		// left the model with a lookup tool and no executor.
		if guided := h.admitGuidedProcedureIdentity(ctx, text); len(guided) > 0 {
			log.Printf("[skill-admission] mode=guided task=%q skill=%s", truncateLogText(text, 60), guided[0].Name)
			return skillAdmissionDecision{Mode: skillAdmissionGuided, Guided: guided}
		}
		return skillAdmissionDecision{}
	}
	exec := h.getSkillExecutor()
	if exec == nil {
		return skillMarketDecision(ctx, text)
	}
	owner := ""
	if ctx != nil {
		owner = ctx.UserID
	}
	domain := h.skillExperienceDomainForOwner(owner)
	bound, guided := admitLocalSkills(exec, text, domain)
	// A named skill that is not installed has to be searched and installed.
	// Vector recall would force some other learned recipe and never reach
	// that search. Paraphrases that do not name a skill still use the vector.
	if len(guided) == 0 && len(bound) == 0 && !intent.ExplicitSkillInvocation(text) {
		if extra := admitLearnedSkillByVector(exec, text, domain, getSubAgentEmbedder(h)); extra != nil {
			bound = []admittedSkillBinding{*extra}
		}
	}
	switch {
	case len(guided) > 0:
		log.Printf("[skill-admission] mode=guided task=%q skill=%s", truncateLogText(text, 60), guided[0].Name)
		return skillAdmissionDecision{Mode: skillAdmissionGuided, Guided: guided}
	case len(bound) > 0:
		names := make([]string, len(bound))
		for i, item := range bound {
			names[i] = item.Name
		}
		log.Printf("[skill-admission] mode=bound task=%q skills=%s", truncateLogText(text, 60), strings.Join(names, ", "))
		return skillAdmissionDecision{Mode: skillAdmissionBound, Bound: bound}
	default:
		return skillMarketDecision(ctx, text)
	}
}

// skillMarketDecision installs from the market only when the user asked for a
// skill. Document generation and office already have generate_pdf and office;
// shell, coding, and file write already have bash and write_file. Remote mode
// blocks those tools until search_and_install_skill runs, so a local miss
// must stay on the native tool.
func skillMarketDecision(ctx *LoopContext, text string) skillAdmissionDecision {
	if skillMarketFallback(ctx, text) {
		log.Printf("[skill-admission] mode=remote task=%q", truncateLogText(text, 60))
		return skillAdmissionDecision{Mode: skillAdmissionRemote}
	}
	log.Printf("[skill-admission] mode=none task=%q reason=native-tool", truncateLogText(text, 60))
	return skillAdmissionDecision{}
}

// skillMarketFallback is an explicit request to find or install a skill.
// A document_generate or office label is not that request: generate_pdf and
// office are the tools for those labels. Opening the market here used to
// hide generate_pdf until an unrelated skill was installed.
func skillMarketFallback(_ *LoopContext, text string) bool {
	return isExplicitSkillCapabilitySearchRequest(text)
}

func complexSkillTask(ctx *LoopContext, userText string) bool {
	// Naming a skill, or asking to find or install one, is a market task
	// even when the label is ssh or a lookup.
	if isExplicitSkillCapabilitySearchRequest(userText) {
		return true
	}
	// The carried label can still say document_generate when this sentence
	// is only 继续 or a lookup. Those are not a request to install a skill.
	if skillSearchQueryIsBareContinuation(userText) || informationLookupQuery(userText) {
		return false
	}
	// The classifier already kept this short sentence on the open document.
	// That wave's tool is generate_pdf or office. Admitting a skill here
	// closes that tool until the skill or a market search runs, so the
	// follow-up never publishes the file the plan just authorized.
	if ctx != nil && ctx.Runtime.SemanticIntent != nil && semanticResidueDocumentSurfaceTurn(*ctx.Runtime.SemanticIntent, userText) {
		return false
	}
	if ctx == nil || !executionSurfaceIsFull(executionProfileFromLoop(ctx)) {
		return false
	}
	// This profile only puts the previous turn's tools back. It is not a
	// new procedure for the skill market.
	if operationalExecutionProfile(executionProfileFromLoop(ctx)) {
		return false
	}
	// No label is not evidence. A missing classifier used to open the market
	// for whatever sentence was on the full surface.
	if ctx.Runtime.SemanticIntent == nil {
		return false
	}
	return skillTaskLabel(ctx.Runtime.SemanticIntent.Primary)
}

// skillAdmissionTaskText is the task the prompt and the tool list both score.
// Image notes are not the request. An attached document body is not the user
// naming a skill, and it must not be sent to the skill market either.
func skillAdmissionTaskText(userText string) string {
	return strings.TrimSpace(agent.CompactQueryForEmbedding(semanticUserIntentText(userText)))
}

// skillTaskLabel is a local-skill bind, not a market install. A miss on
// document generation, office, shell, coding, bug fix, or file write keeps
// that label's own tool. Market install happens only when the user asks
// for a skill.
func skillTaskLabel(primary intent.IntentLabel) bool {
	switch primary {
	case intent.LabelDocumentGenerate, intent.LabelOffice, intent.LabelFileWrite, intent.LabelShellCommand,
		intent.LabelCoding, intent.LabelBugFix:
		return true
	default:
		return false
	}
}

// semanticLookupPlanningLabel is a label that can finish the turn by answering.
// An explicit skill request must not keep that plan: web_search would satisfy
// the classifier and the skill the user named would never run.
func semanticLookupPlanningLabel(label intent.IntentLabel) bool {
	switch label {
	case intent.LabelSearch, intent.LabelLiveData, intent.LabelLiveDataVisual, intent.LabelWebFetch, intent.LabelCurrentTime:
		return true
	default:
		return false
	}
}

// semanticExplicitSkillPlanningRewrite is the capability plan for a sentence
// that names a skill. A lookup label publishes web_search, and calling that
// tool is enough for the model to stop. Any other capability already on the
// verdict stays, including mailbox, knowledge write, and computer use; the
// lookup labels beside it are removed. A lookup-only verdict becomes shell,
// which is the capability an agent-guided workflow actually runs. Replacing
// those other capabilities with shell would drop the tools the sentence
// already asked for, and would undo the knowledge-write and mailbox-delete
// retargets that run before this one.
func semanticExplicitSkillPlanningRewrite(current *intent.ClassificationResult, userText string) *intent.ClassificationResult {
	if current == nil || !explicitSkillInvocationForProfile(userText) {
		return nil
	}
	kept := make([]intent.IntentLabel, 0, len(current.Labels()))
	hasLookup := false
	for _, label := range current.Labels() {
		if semanticLookupPlanningLabel(label) {
			hasLookup = true
			continue
		}
		if label.IsNonCapabilityLabel() {
			continue
		}
		kept = append(kept, label)
	}
	if len(kept) > 0 {
		if !hasLookup {
			return nil
		}
		out := *current
		out.Primary = kept[0]
		if len(kept) == 1 {
			out.Secondary = nil
		} else {
			out.Secondary = kept[1:]
		}
		out.ToolNames = nil
		return semanticExplicitSkillPlanningNote(&out)
	}
	if !hasLookup {
		return nil
	}
	if !imSemanticIntentIsManaged(*current) && !semanticLookupHalf(*current) {
		return nil
	}
	out := semanticLookupClassificationForPlanning(*current)
	out.Primary = intent.LabelShellCommand
	out.Secondary = nil
	out.ToolNames = nil
	out.WorkflowType = ""
	out.Degraded = false
	out.ControlPlaneFailure = false
	out.CreationOriented = false
	out.RunnerUp = ""
	out.RunnerUpScore = 0
	if out.Layer != 23 && out.Layer < 3 {
		out.Layer = 3
	}
	return semanticExplicitSkillPlanningNote(&out)
}

func semanticExplicitSkillPlanningNote(out *intent.ClassificationResult) *intent.ClassificationResult {
	if out == nil {
		return nil
	}
	const note = "explicit skill invocation planning"
	if out.Reason == "" {
		out.Reason = note
	} else if !strings.Contains(out.Reason, note) {
		out.Reason = strings.TrimSpace(out.Reason + "; " + note)
	}
	return out
}

// admitExplicitNamedSkill is the harness /name inject. The match is the
// skill the user named. A score against the rest of the sentence is not.
func admitExplicitNamedSkill(exec *SkillExecutor, userText, domain string) (NLSkillDefinition, bool) {
	if exec == nil || !intent.ExplicitSkillInvocation(userText) {
		return NLSkillDefinition{}, false
	}
	msg := strings.ToLower(strings.TrimSpace(userText))
	agentDomain := corelib.NormalizeSkillExperienceDomain(domain)
	var best NLSkillDefinition
	bestIdentityScore := 0
	bestTotalScore := 0
	found := false
	for _, entry := range exec.loadSkillsReadOnly() {
		if strings.TrimSpace(entry.Name) == "" {
			continue
		}
		view := admissionSkillView(entry)
		if agentDomain != corelib.SkillDomainUniversal && !corelib.SkillVisibleInExperienceDomain(view.ExperienceDomain, agentDomain) {
			continue
		}
		guided, runnable := skillCompleteForAdmission(entry)
		if !guided && !runnable {
			continue
		}
		totalScore, identity, identityScore := preferredLocalSkillScore(view, msg)
		if !identity || identityScore <= 0 {
			continue
		}
		if !found ||
			identityScore > bestIdentityScore ||
			(identityScore == bestIdentityScore && totalScore > bestTotalScore) ||
			(identityScore == bestIdentityScore && totalScore == bestTotalScore && strings.ToLower(view.Name) < strings.ToLower(best.Name)) {
			best = view
			bestIdentityScore = identityScore
			bestTotalScore = totalScore
			found = true
		}
	}
	return best, found
}

func admitLocalSkills(exec *SkillExecutor, userText, domain string) ([]admittedSkillBinding, []NLSkillDefinition) {
	if exec == nil {
		return nil, nil
	}
	msg := strings.ToLower(strings.TrimSpace(userText))
	if msg == "" {
		return nil, nil
	}
	// Score the loaded entries directly. List() also stats every skill
	// directory for app metadata this decision does not use, and a second
	// load can pair one skill's description with another skill's digest
	// when two entries share a name.
	entries := exec.loadSkillsReadOnly()
	agentDomain := corelib.NormalizeSkillExperienceDomain(domain)
	installIdentity := explicitSkillInstallIdentity(userText)
	type scored struct {
		def           NLSkillDefinition
		entry         corelib.NLSkillEntry
		score         int
		identityScore int
		guided        bool
	}
	var matches []scored
	considered := 0
	var hidden []string
	hiddenCount := 0
	for _, entry := range entries {
		if strings.TrimSpace(entry.Name) == "" {
			continue
		}
		considered++
		view := admissionSkillView(entry)
		if agentDomain != corelib.SkillDomainUniversal && !corelib.SkillVisibleInExperienceDomain(view.ExperienceDomain, agentDomain) {
			hiddenCount++
			if len(hidden) < experienceDomainLogSampleSize {
				hidden = append(hidden, strings.TrimSpace(entry.Name))
			}
			continue
		}
		// "安装 X skill" names the package to install. An unrelated local
		// workflow whose trigger is a generic word such as 安装 must not bind
		// before the identity-checked market search runs.
		if installIdentity != "" {
			_, localIdentity, _ := preferredLocalSkillScore(view, installIdentity)
			if !localIdentity {
				continue
			}
		}
		guided, runnable := skillCompleteForAdmission(entry)
		if !guided && !runnable {
			continue
		}
		score, identity, identityScore := preferredLocalSkillScore(view, msg)
		if !identity && score < skillAdmissionMinScore {
			continue
		}
		if score <= 0 {
			continue
		}
		matches = append(matches, scored{
			def: view, entry: entry, score: score, identityScore: identityScore, guided: guided,
		})
	}
	if hiddenCount > 0 {
		log.Printf("[skill-domain] hid %d/%d skill(s) outside the %q experience pool (e.g. %s)",
			hiddenCount, considered, agentDomain, strings.Join(hidden, ", "))
	}
	if len(matches) == 0 {
		return nil, nil
	}
	best := matches[0]
	for _, item := range matches[1:] {
		if skillMatchOutranks(item.identityScore, item.score, item.guided, best.identityScore, best.score, best.guided) ||
			(item.identityScore == best.identityScore && item.guided == best.guided && item.score == best.score &&
				strings.ToLower(item.def.Name) < strings.ToLower(best.def.Name)) {
			best = item
		}
	}
	// An agent-guided workflow is the execution plan. A weaker runnable
	// recipe must not run beside it or send the turn to the market.
	if best.guided {
		return nil, []NLSkillDefinition{best.def}
	}
	// The host already picked an identity weight. A weaker name, or a skill
	// that only shares document words, must not be offered as another skill_*
	// the model can call and count as having used the selected skill.
	floor := best.identityScore
	bound := make([]admittedSkillBinding, 0, skillAdmissionMaxBound)
	used := map[string]bool{}
	for len(bound) < skillAdmissionMaxBound {
		var pick *scored
		for i := range matches {
			item := &matches[i]
			nameKey := strings.ToLower(item.def.Name)
			if item.guided || item.identityScore != floor || used[nameKey] {
				continue
			}
			if pick == nil || item.score > pick.score ||
				(item.score == pick.score && nameKey < strings.ToLower(pick.def.Name)) {
				pick = item
			}
		}
		if pick == nil {
			break
		}
		used[strings.ToLower(pick.def.Name)] = true
		binding := admittedBindingForEntry(pick.entry)
		binding.Alias = skillAdmissionAlias(pick.entry, usedAliases(bound))
		bound = append(bound, binding)
	}
	return bound, nil
}

// admissionSkillView is the slice of an entry the scorer and the workflow
// prompt read. It is not the management-list projection.
func admissionSkillView(entry corelib.NLSkillEntry) NLSkillDefinition {
	triggers := entry.Triggers
	if triggers == nil {
		triggers = []string{}
	}
	steps := entry.Steps
	if steps == nil {
		steps = []corelib.NLSkillStep{}
	}
	return NLSkillDefinition{
		Name:             strings.TrimSpace(entry.Name),
		Description:      entry.Description,
		Triggers:         triggers,
		Steps:            steps,
		Status:           entry.Status,
		Source:           entry.Source,
		Type:             entry.Type,
		Content:          entry.Content,
		SkillDir:         entry.SkillDir,
		Params:           entry.Params,
		RequiredArgs:     entry.RequiredArgs,
		ExperienceDomain: corelib.NormalizeSkillExperienceDomain(entry.ExperienceDomain),
	}
}

func usedAliases(bound []admittedSkillBinding) map[string]bool {
	out := make(map[string]bool, len(bound))
	for _, item := range bound {
		out[item.Alias] = true
	}
	return out
}

func skillCompleteForAdmission(entry corelib.NLSkillEntry) (guided, runnable bool) {
	switch normalizeSkillEntryStatus(entry.Status) {
	case skillEntryStatusActive, skillEntryStatusUnknown:
	default:
		return false, false
	}
	// The markdown is the procedure. Classify that before the shell-browser
	// rejection. That rejection answers whether a bound runner step may
	// launch its own browser. A multi-script procedure is not that step,
	// even when one of its scripts imports a browser library. The runner
	// still refuses to execute the skill as a bound step.
	if skillHostProcedure(entry) {
		return true, false
	}
	if isShellBrowserAutomationSkillEntry(entry) {
		return false, false
	}
	if skill.IsAgentGuidedWorkflowSkill(&entry) && strings.TrimSpace(skill.AgentGuidedWorkflowInstructions(&entry)) != "" {
		return true, false
	}
	// A learned procedure that still names a session path, URL, or email has
	// no parameter for the runner to fill. It is the trace of one run.
	if learnedSkillMissingParameterContract(entry.Source, entry.Steps) {
		return false, false
	}
	if skill.IsKnowledgeSkillType(entry.Type) {
		return false, false
	}
	if skill.IsInstructionOnlySkillType(entry.Type) {
		return false, false
	}
	report := skill.AssessRunnerCompatibility(&entry, skill.RunnerBackendGUI)
	return false, report.Runnable && !report.AgentGuidedOnly
}

// admitGuidedProcedureIdentity is the execution plan for a full turn whose
// label did not open skill admission. It keeps only a guided match. A
// runnable recipe and the skill market stay closed: this path exists so a
// trigger-matched procedure is executed, not so a general turn grows a
// second program.
func (h *IMMessageHandler) admitGuidedProcedureIdentity(ctx *LoopContext, userText string) []NLSkillDefinition {
	if h == nil {
		return nil
	}
	text := skillAdmissionTaskText(userText)
	if text == "" {
		return nil
	}
	profile := executionProfileFromLoop(ctx)
	if !executionSurfaceIsFull(profile) || operationalExecutionProfile(profile) {
		return nil
	}
	exec := h.getSkillExecutor()
	if exec == nil {
		return nil
	}
	owner := ""
	if ctx != nil {
		owner = ctx.UserID
	}
	_, guided := admitLocalSkills(exec, text, h.skillExperienceDomainForOwner(owner))
	return guided
}

// skillHostProcedure reports that the installed markdown, not the runner
// program, is how this skill runs. At most one runner step cannot be a
// multi-script workflow. Two bash or sh fences in SKILL.md or README are
// that workflow. Learned traces and knowledge entries are not author
// procedures. This is not IsAgentGuidedWorkflowSkill: that heuristic is the
// imported multi-agent craft_tool adapter and must stay narrow.
//
// A browser library inside the skill's own scripts does not change this
// answer. The shell-browser rejection stays on the runner and on every
// surface that would bind the single step.
func skillHostProcedure(entry corelib.NLSkillEntry) bool {
	if len(entry.Steps) > 1 || learnedSkillSource(entry.Source) || skill.IsKnowledgeSkillType(entry.Type) {
		return false
	}
	// The installed markdown is the procedure. Cache the fence scan by the
	// file's size and mtime so a prompt and every later tool publish do not
	// read it again. A rewrite changes one of those and is read again.
	// An empty or missing file falls through to the entry body, which is
	// what an in-memory skill carries instead of a directory.
	if guided, ok := cachedSkillMarkdownHostProcedure(entry.SkillDir); ok {
		return guided
	}
	return skillMarkdownHostProcedure(strings.TrimSpace(entry.Content))
}

type skillMarkdownProcedureCacheEntry struct {
	path     string
	size     int64
	modNano  int64
	guided   bool
	cachedAt time.Time
}

const skillMarkdownProcedureCacheMaxEntries = 256

var (
	skillMarkdownProcedureCacheMu sync.Mutex
	skillMarkdownProcedureCache   = map[string]skillMarkdownProcedureCacheEntry{}
)

func storeSkillMarkdownProcedureCacheLocked(key string, ent skillMarkdownProcedureCacheEntry) {
	if _, exists := skillMarkdownProcedureCache[key]; !exists && len(skillMarkdownProcedureCache) >= skillMarkdownProcedureCacheMaxEntries {
		oldestKey := ""
		var oldest time.Time
		for k, cached := range skillMarkdownProcedureCache {
			if k == key {
				continue
			}
			if oldestKey == "" || cached.cachedAt.Before(oldest) || (cached.cachedAt.Equal(oldest) && k < oldestKey) {
				oldestKey, oldest = k, cached.cachedAt
			}
		}
		if oldestKey != "" {
			delete(skillMarkdownProcedureCache, oldestKey)
		}
	}
	skillMarkdownProcedureCache[key] = ent
}

func deleteSkillMarkdownProcedureCache(key string) {
	skillMarkdownProcedureCacheMu.Lock()
	delete(skillMarkdownProcedureCache, key)
	skillMarkdownProcedureCacheMu.Unlock()
}

func cachedSkillMarkdownHostProcedure(skillDir string) (guided bool, ok bool) {
	skillDir = strings.TrimSpace(skillDir)
	if skillDir == "" {
		return false, false
	}
	key := filepath.Clean(skillDir)
	skillMarkdownProcedureCacheMu.Lock()
	ent, hit := skillMarkdownProcedureCache[key]
	skillMarkdownProcedureCacheMu.Unlock()
	if hit {
		info, err := os.Stat(ent.path)
		if err == nil && !info.IsDir() && info.Size() == ent.size && info.ModTime().UnixNano() == ent.modNano {
			return ent.guided, true
		}
	}
	path := findSkillMarkdownDocPath(skillDir)
	if path == "" {
		if hit {
			deleteSkillMarkdownProcedureCache(key)
		}
		return false, false
	}
	f, err := os.Open(path)
	if err != nil {
		if hit {
			deleteSkillMarkdownProcedureCache(key)
		}
		return false, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		if hit {
			deleteSkillMarkdownProcedureCache(key)
		}
		return false, false
	}
	data, err := io.ReadAll(io.LimitReader(f, adoptedProcedureDocBytes))
	if err != nil {
		if hit {
			deleteSkillMarkdownProcedureCache(key)
		}
		return false, false
	}
	content := strings.TrimSpace(string(data))
	if content == "" {
		if hit {
			deleteSkillMarkdownProcedureCache(key)
		}
		return false, false
	}
	guided = skillMarkdownHostProcedure(content)
	skillMarkdownProcedureCacheMu.Lock()
	storeSkillMarkdownProcedureCacheLocked(key, skillMarkdownProcedureCacheEntry{
		path: path, size: info.Size(), modNano: info.ModTime().UnixNano(), guided: guided, cachedAt: time.Now(),
	})
	skillMarkdownProcedureCacheMu.Unlock()
	return guided, true
}

func skillMarkdownHostProcedure(content string) bool {
	fences := 0
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(strings.TrimRight(line, "\r"))
		if !strings.HasPrefix(trimmed, "```") {
			continue
		}
		lang := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(trimmed, "```")))
		if i := strings.IndexAny(lang, " \t"); i >= 0 {
			lang = lang[:i]
		}
		if lang != "bash" && lang != "sh" {
			continue
		}
		fences++
		if fences >= 2 {
			return true
		}
	}
	return false
}

func skillAdmissionAlias(entry corelib.NLSkillEntry, used map[string]bool) string {
	var b strings.Builder
	lastBreak := false
	for _, r := range strings.ToLower(strings.TrimSpace(entry.Name)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			lastBreak = false
		case unicode.Is(unicode.Han, r):
			// Keep the alias ASCII. A Han name is distinguished by the stable id.
		default:
			if b.Len() > 0 && !lastBreak {
				b.WriteByte('_')
				lastBreak = true
			}
		}
	}
	slug := strings.Trim(b.String(), "_")
	if slug == "" {
		slug = strings.TrimPrefix(agentservice.DynamicSkillStableID(entry), "legacy:")
		slug = strings.Map(func(r rune) rune {
			if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
				return r
			}
			return -1
		}, strings.ToLower(slug))
	}
	if slug == "" {
		slug = "run"
	}
	alias := "skill_" + slug
	if !used[alias] {
		return alias
	}
	for n := 2; ; n++ {
		next := fmt.Sprintf("%s_%d", alias, n)
		if !used[next] {
			return next
		}
	}
}

func skillAdmissionToolDefinition(binding admittedSkillBinding) map[string]interface{} {
	return skillRunToolDefinition(binding, "执行宿主已选定的本机 Skill「"+binding.Name+"」。这个函数只运行这一个 Skill，不要传 Skill 名称，不要再搜索或安装，也不要改叫 manage_skill。")
}

// discoveryPetitionSkillToolDefinition is the function a discovery petition
// put on the next request. The host did not select it. The admission
// description says the host did, and tells the model not to search again,
// which is how a planned web_search stayed closed after the catalog load.
func discoveryPetitionSkillToolDefinition(binding admittedSkillBinding) map[string]interface{} {
	return skillRunToolDefinition(binding, "运行本轮装载的本机 Skill「"+binding.Name+"」。这个函数只运行这一个 Skill，不要传 Skill 名称，也不要改叫 manage_skill。")
}

func skillRunToolDefinition(binding admittedSkillBinding, desc string) map[string]interface{} {
	if binding.Description != "" {
		desc += " " + truncateTraceText(binding.Description, 160)
	}
	// The function parameters are the skill's own contract. A required path
	// is required here, so the first call can supply it. A skill with no
	// parameters keeps a free-form args object.
	if schema := skill.ParamSchemaJSONObject(binding.Params); schema != nil {
		props, _ := schema["properties"].(map[string]interface{})
		required, _ := schema["required"].([]string)
		if len(props) > 0 {
			return toolDef(binding.Alias, desc, props, required)
		}
	}
	return toolDef(binding.Alias, desc, map[string]interface{}{
		"args": map[string]interface{}{
			"type":        "object",
			"description": "Skill 的业务参数。",
		},
	}, nil)
}

func skillRemoteSearchToolDefinition() map[string]interface{} {
	return toolDef("search_and_install_skill",
		"本机没有与当前任务匹配的完整 Skill。先调用这个工具，query 用当前任务原文。它会搜索、安装并运行最匹配的 Skill。不要先用 generate_pdf、office 或 bash 把任务做完，也不要改叫 manage_skill。天气、百科这类查询不要用这个工具。",
		map[string]interface{}{
			"query": map[string]interface{}{
				"type":        "string",
				"description": "当前任务原文。不要改写成搜索引擎问句。",
			},
		}, []string{"query"})
}

func (h *IMMessageHandler) appendAdmittedAgentGuidedSkillDocs(b *strings.Builder, userMessage string, loopCtx *LoopContext) {
	if h == nil || b == nil {
		return
	}
	if loopCtx != nil && loopCtx.Runtime.SemanticIntent != nil && intent.ClassificationIsModelDiscovery(*loopCtx.Runtime.SemanticIntent) {
		def, ok := admitExplicitNamedSkill(h.getSkillExecutor(), skillAdmissionTaskText(userMessage), h.skillExperienceDomainForOwner(loopCtx.UserID))
		if !ok && loopCtx.discoveryNamedSkillDoc != nil {
			def = *loopCtx.discoveryNamedSkillDoc
			ok = strings.TrimSpace(def.Name) != ""
		}
		if ok {
			content, docPath := skillDocFileForInjection(def)
			if content != "" {
				writeMatchedSkillDocs(b, []matchedKnowledgeSkill{{
					Name: def.Name, Content: content, DocPath: docPath, ParamSchema: buildParamSchemaForSkill(def), Score: 1, AgentGuided: true,
				}}, defaultKnowledgeSkillTokenBudget)
			}
		}
		return
	}
	decision := h.skillAdmissionForTurn(loopCtx, userMessage)
	if decision.Mode != skillAdmissionGuided || len(decision.Guided) == 0 {
		return
	}
	matched := make([]matchedKnowledgeSkill, 0, len(decision.Guided))
	for _, def := range decision.Guided {
		content, docPath := skillDocFileForInjection(def)
		if content == "" {
			continue
		}
		matched = append(matched, matchedKnowledgeSkill{
			Name: def.Name, Content: content, DocPath: docPath, ParamSchema: buildParamSchemaForSkill(def), Score: 1, AgentGuided: true,
		})
	}
	writeMatchedSkillDocs(b, matched, defaultKnowledgeSkillTokenBudget)
}

func (c *sharedAgentLoopCallbacks) clearSkillAdmission() {
	if c == nil {
		return
	}
	c.admittedSkillBindings = nil
	c.skillRemoteSearchOffered = false
	c.agentGuidedHostTools = false
	c.hostProcedureDir = ""
	// adoptedProcedureDir stays. It is the package this turn just installed.
	// republishAdoptedProcedure puts that directory back after this clear.
}

func (c *sharedAgentLoopCallbacks) publishAdmittedSkillTools(userText string) {
	if c == nil {
		return
	}
	defer c.republishAdoptedProcedure()
	// The package installed on this turn is the procedure. A managed turn
	// must not offer market search again. Discovery keeps its preset list;
	// craft_tool is closed at the call gate, not stripped from that list.
	if strings.TrimSpace(c.adoptedProcedureDir) != "" && !c.foregroundHandoffOnly() && !semanticSurfaceIsModelDiscovery(c.semanticSurface) {
		c.clearSkillAdmission()
		return
	}
	// A closed handoff lists only the chat controls. Putting a petitioned
	// skill back would reopen work tools the handoff just removed.
	if c.handler == nil || c.foregroundHandoffOnly() {
		if !semanticSurfaceIsModelDiscovery(c.semanticSurface) {
			c.clearSkillAdmission()
		}
		return
	}
	// A discovery petition already stored the one runnable skill it loaded.
	// The next request rebuilds the visible list from grants, then this puts
	// that same function back. Clearing the binding here is what made the
	// ack "下一请求可以调用这个名字" false.
	if semanticSurfaceIsModelDiscovery(c.semanticSurface) {
		c.republishDiscoveryPetitionedSkills()
		return
	}
	c.clearSkillAdmission()
	decision := c.handler.skillAdmissionForTurn(c.loopCtx, userText)
	var defs []map[string]interface{}
	switch decision.Mode {
	case skillAdmissionBound:
		c.admittedSkillBindings = make(map[string]admittedSkillBinding, len(decision.Bound))
		for _, binding := range decision.Bound {
			if binding.Alias == "" {
				continue
			}
			c.admittedSkillBindings[binding.Alias] = binding
			defs = append(defs, skillAdmissionToolDefinition(binding))
		}
	case skillAdmissionGuided:
		c.agentGuidedHostTools = true
		if len(decision.Guided) > 0 {
			c.hostProcedureDir = c.handler.hostProcedureDirectory(decision.Guided[0].Name)
		}
		defs = append(defs, c.handler.agentGuidedHostToolDefinitions()...)
	case skillAdmissionRemote:
		c.skillRemoteSearchOffered = true
		defs = append(defs, skillRemoteSearchToolDefinition())
	default:
		return
	}
	c.appendDiscoveredMCPDefs(defs)
}

// republishDiscoveryPetitionedSkills puts a runnable skill a discovery
// petition already admitted back on the list this request will send.
func (c *sharedAgentLoopCallbacks) republishDiscoveryPetitionedSkills() {
	if c == nil || len(c.admittedSkillBindings) == 0 {
		return
	}
	aliases := make([]string, 0, len(c.admittedSkillBindings))
	for alias := range c.admittedSkillBindings {
		aliases = append(aliases, alias)
	}
	sort.Strings(aliases)
	defs := make([]map[string]interface{}, 0, len(aliases))
	for _, alias := range aliases {
		binding := c.admittedSkillBindings[alias]
		if strings.TrimSpace(binding.Alias) == "" {
			continue
		}
		defs = append(defs, discoveryPetitionSkillToolDefinition(binding))
	}
	c.appendDiscoveredMCPDefs(defs)
}

// publishHostProcedureTools is the non-semantic request surface. The name
// router can be closed while the prompt still injected a matched procedure,
// and this surface must not grow bound skill_* aliases or a market search.
// A guided identity match publishes the host file tools that run that
// procedure. A full non-operational turn whose phase already selected an
// agent-guided procedure does too: a short continuation no longer contains
// the trigger, and a vision fallthrough has no name router to put the tools
// back. A light surface and an operational continuation keep their own list.
// Anything else clears admission, which is the previous contract.
func (c *sharedAgentLoopCallbacks) publishHostProcedureTools(userText string) {
	if c == nil {
		return
	}
	defer c.republishAdoptedProcedure()
	c.clearSkillAdmission()
	if c.handler == nil || c.foregroundHandoffOnly() {
		return
	}
	profile := executionProfileFromLoop(c.loopCtx)
	if !executionSurfaceIsFull(profile) || operationalExecutionProfile(profile) {
		return
	}
	guided := c.handler.admitGuidedProcedureIdentity(c.loopCtx, userText)
	if len(guided) == 0 && c.phase.SkillMode != skillPreferenceAgentGuided {
		return
	}
	c.agentGuidedHostTools = true
	c.hostProcedureDir = c.handler.hostProcedureDirectory(c.phase.PreferredSkillName)
	if c.hostProcedureDir == "" && len(guided) > 0 {
		c.hostProcedureDir = c.handler.hostProcedureDirectory(guided[0].Name)
	}
	c.appendDiscoveredMCPDefs(c.handler.agentGuidedHostToolDefinitions())
}

const adoptedProcedureDocBytes = 256 * 1024

const adoptedProcedurePromptMarkPrefix = "本轮已安装流程："

// republishAdoptedProcedure puts the just-installed instruction package back
// after clearSkillAdmission. A handoff stays closed. Discovery keeps the
// preset list and gains the host file tools.
func (c *sharedAgentLoopCallbacks) republishAdoptedProcedure() {
	if c == nil || strings.TrimSpace(c.adoptedProcedureDir) == "" || c.foregroundHandoffOnly() {
		return
	}
	c.agentGuidedHostTools = true
	c.hostProcedureDir = c.adoptedProcedureDir
	c.skillRemoteSearchOffered = false
	if c.handler != nil {
		c.appendDiscoveredMCPDefs(c.handler.agentGuidedHostToolDefinitions())
	}
}

// requestedSkillInstallIdentity reads the explicit package name from the same
// compact task text the admitted search uses, not an attachment body or host
// annotation that happened to mention an install sentence.
func (c *sharedAgentLoopCallbacks) requestedSkillInstallIdentity() string {
	if c == nil {
		return ""
	}
	return explicitSkillInstallIdentity(skillAdmissionTaskText(c.userText))
}

// adoptInstalledProcedureForRequest is the install-result gate. A named
// install must only pin the requested identity: adopting a different package
// closes search_and_install_skill and leaves the turn unable to recover from
// the mistake. Generic capability searches have no requested identity and keep
// the installing result as the procedure. A mismatch reports false so the
// caller returns a failure instead of telling the model to run the wrong skill.
func (c *sharedAgentLoopCallbacks) adoptInstalledProcedureForRequest(dir, name string) bool {
	identity := c.requestedSkillInstallIdentity()
	name = strings.TrimSpace(name)
	if identity != "" && (name == "" || !(&corelib.NLSkillEntry{Name: name}).MatchesName(identity)) {
		log.Printf("[skill-admission] installed procedure %q does not match requested skill %q; keeping the market search open", name, identity)
		return false
	}
	c.adoptInstalledProcedure(dir, name)
	return true
}

// adoptInstalledProcedure pins a just-installed SKILL.md as this turn's procedure.
// The directory has to exist and contain the document. A missing folder does
// not open host file tools.
func (c *sharedAgentLoopCallbacks) adoptInstalledProcedure(dir, name string) {
	if c == nil || c.foregroundHandoffOnly() {
		return
	}
	dir = strings.TrimSpace(dir)
	if dir == "" || !filepath.IsAbs(dir) {
		return
	}
	info, err := os.Stat(dir)
	if err != nil || info == nil || !info.IsDir() {
		return
	}
	if findSkillMarkdownDocPath(dir) == "" {
		return
	}
	c.adoptedProcedureDir = filepath.Clean(dir)
	c.adoptedProcedureName = strings.TrimSpace(name)
	c.republishAdoptedProcedure()
	c.ensureAdoptedProcedureDocs()
}

func (c *sharedAgentLoopCallbacks) adoptedProcedureReason() string {
	name := ""
	if c != nil {
		name = strings.TrimSpace(c.adoptedProcedureName)
	}
	if name == "" {
		name = "已安装的 Skill"
	}
	return name + " 已安装，是这一轮的流程。按使用文档用 bash、read_file、write_file、edit_file、list_directory 完成，不要改用 generate_pdf、office、craft_tool 或 search_and_install_skill。"
}

func (c *sharedAgentLoopCallbacks) ensureAdoptedProcedureDocs() {
	if c == nil || strings.TrimSpace(c.adoptedProcedureDir) == "" {
		return
	}
	mark := adoptedProcedurePromptMarkPrefix + c.adoptedProcedureDir
	if strings.Contains(c.systemPrompt, mark) {
		return
	}
	docPath := findSkillMarkdownDocPath(c.adoptedProcedureDir)
	content := readAdoptedProcedureDoc(docPath)
	if strings.TrimSpace(content) == "" {
		return
	}
	name := strings.TrimSpace(c.adoptedProcedureName)
	if name == "" {
		name = filepath.Base(c.adoptedProcedureDir)
	}
	var b strings.Builder
	b.WriteString("\n")
	b.WriteString(mark)
	b.WriteString("\n")
	writeMatchedSkillDocs(&b, []matchedKnowledgeSkill{{
		Name:        name,
		Content:     content,
		DocPath:     docPath,
		AgentGuided: true,
	}}, defaultKnowledgeSkillTokenBudget)
	c.systemPrompt += b.String()
}

func readAdoptedProcedureDoc(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		return ""
	}
	data, err := io.ReadAll(io.LimitReader(f, adoptedProcedureDocBytes))
	if err != nil || len(data) == 0 {
		return ""
	}
	if len(data) == adoptedProcedureDocBytes {
		for trimmed := 0; trimmed < utf8.UTFMax-1 && len(data) > 0; trimmed++ {
			r, size := utf8.DecodeLastRune(data)
			if r != utf8.RuneError || size != 1 {
				break
			}
			data = data[:len(data)-1]
		}
	}
	return strings.TrimSpace(string(data))
}

// hostProcedureDirectory is the absolute install directory of a host procedure.
// An imported workflow, a learned trace, and a missing directory are empty:
// those turns must not rewrite bash.
func (h *IMMessageHandler) hostProcedureDirectory(name string) string {
	name = strings.TrimSpace(name)
	if h == nil || name == "" {
		return ""
	}
	exec := h.getSkillExecutor()
	if exec == nil {
		return ""
	}
	for _, entry := range exec.loadSkillsReadOnly() {
		if strings.TrimSpace(entry.Name) != name {
			continue
		}
		if !skillHostProcedure(entry) {
			return ""
		}
		dir := strings.TrimSpace(entry.SkillDir)
		if dir == "" || !filepath.IsAbs(dir) {
			return ""
		}
		return filepath.Clean(dir)
	}
	return ""
}

func (h *IMMessageHandler) agentGuidedHostToolDefinitions() []map[string]interface{} {
	if h == nil || h.registry == nil {
		return nil
	}
	out := make([]map[string]interface{}, 0, len(agentGuidedHostToolNames))
	for _, name := range agentGuidedHostToolNames {
		registered, ok := h.registry.Get(name)
		if !ok || registered == nil || registered.Status != RegToolAvailable {
			continue
		}
		out = append(out, registeredToolToDef(*registered))
	}
	return out
}

func (c *sharedAgentLoopCallbacks) admittedSkillHostCall(name string) bool {
	if c == nil {
		return false
	}
	name = strings.TrimSpace(name)
	if _, ok := c.admittedSkillBindings[name]; ok {
		return true
	}
	if c.skillRemoteSearchOffered && name == "search_and_install_skill" {
		return true
	}
	if c.agentGuidedHostTools && isAgentGuidedHostToolName(name) {
		if c.semanticSurface != nil {
			if _, granted := c.semanticSurface.grants[name]; granted {
				// The semantic executor owns a name it already granted.
				// Visibility on a light prompt is skillAdmissionToolVisible.
				return false
			}
		}
		return true
	}
	return false
}

// skillAdmissionToolVisible is the prompt-profile view of an admitted skill.
// admittedSkillHostCall returns false for a guided file tool the planner
// already granted, so the semantic executor owns that call. The light
// allowlist would then hide bash and write_file. This predicate keeps those
// workflow tools callable. Bound and remote admission do not open them.
// generate_pdf stays a substitute.
func (c *sharedAgentLoopCallbacks) skillAdmissionToolVisible(name string) bool {
	if c == nil {
		return false
	}
	if c.admittedSkillHostCall(name) {
		return true
	}
	return c.skillAdmissionIsGuided() && isAgentGuidedHostToolName(name)
}

func (c *sharedAgentLoopCallbacks) executeAdmittedSkillHostCall(name, argsJSON string) (string, bool, bool) {
	if !c.admittedSkillHostCall(name) {
		return "", false, false
	}
	if c.handler == nil {
		return "[system rejected] skill runner is unavailable", true, false
	}
	name = strings.TrimSpace(name)
	if binding, ok := c.admittedSkillBindings[name]; ok {
		text, ran, dispatched := c.executeAdmittedSkillBinding(binding, argsJSON)
		if dispatched {
			c.admittedSkillSettled = true
		}
		return text, true, ran
	}
	if c.skillRemoteSearchOffered && name == "search_and_install_skill" {
		var args map[string]interface{}
		if strings.TrimSpace(argsJSON) != "" {
			_ = json.Unmarshal([]byte(argsJSON), &args)
		}
		if args == nil {
			args = map[string]interface{}{}
		}
		query, _ := args["query"].(string)
		if strings.TrimSpace(query) == "" {
			return "Missing query parameter.", true, false
		}
		// The host already decided which task has no local skill. A query
		// the model writes can be a lookup or a different job. Search the
		// admitted task. host_admitted lets that task past the wording
		// filter. A bare continuation or an information lookup is still
		// skipped, and the flag does not authorize the model's own string.
		if task := skillAdmissionTaskText(c.userText); task != "" {
			args["query"] = task
		}
		result := c.handler.executeSkillSearchInstallAdmitted(args, nil, true)
		if result.Success && !c.adoptInstalledProcedureForRequest(result.ProcedureDir, result.ProcedureName) {
			identity := c.requestedSkillInstallIdentity()
			result.Success = false
			result.Text = fmt.Sprintf("Installed Skill %q does not match requested skill %q; it was not adopted for this turn. Retry the exact package name.", result.ProcedureName, identity)
			return result.Text, true, false
		}
		c.admittedSkillSettled = true
		return result.Text, true, result.Success
	}
	text := c.executeToolWithoutSemanticSurface(name, argsJSON)
	rejected := skillHostResultRejected(text)
	if !rejected {
		c.admittedSkillSettled = true
	}
	return text, true, !rejected
}

// skillHostResultRejected reports a result the host refused before the tool
// did the work. A rejection quoted inside a file the tool actually read is
// not one of those, and must still count as using the workflow.
func skillHostResultRejected(text string) bool {
	trimmed := strings.TrimSpace(text)
	return strings.HasPrefix(trimmed, "[system rejected]") || strings.HasPrefix(trimmed, "Error")
}

func (c *sharedAgentLoopCallbacks) executeAdmittedSkillBinding(binding admittedSkillBinding, argsJSON string) (string, bool, bool) {
	if c == nil || c.handler == nil {
		return "[system rejected] skill runner is unavailable", false, false
	}
	exec := c.handler.getSkillExecutor()
	if exec == nil {
		return "[system rejected] skill runner is unavailable", false, false
	}
	arguments := map[string]interface{}{}
	if strings.TrimSpace(argsJSON) != "" {
		var parsed map[string]interface{}
		// JSON null unmarshals to a nil map without an error. Indexing it
		// panics, and it is not a skill argument object.
		if err := json.Unmarshal([]byte(argsJSON), &parsed); err != nil || parsed == nil {
			return "[system rejected] skill arguments are not an object", false, false
		}
		if nested, ok := parsed["args"].(map[string]interface{}); ok {
			arguments = nested
		} else {
			delete(parsed, "name")
			arguments = parsed
		}
	}
	output, captured, err := exec.executeBoundSkill(binding.StableID, binding.Name, binding.Version, binding.ContentDigest, arguments)
	if err != nil {
		if strings.TrimSpace(output) == "" {
			return err.Error(), false, true
		}
		return output + "\n" + err.Error(), false, true
	}
	c.noteAssignedSkillCaptures(binding, captured)
	if strings.TrimSpace(output) == "" {
		return "Skill " + binding.Name + " finished.", true, true
	}
	return output, true, true
}

func skillCaptureAssignmentKey(stableID, name string) string {
	return strings.TrimSpace(stableID) + "\n" + strings.TrimSpace(name)
}

// noteAssignedSkillCaptures records captures filled by a successful run.
// A non-empty value is assigned, and a blank one stays open. A skill that
// declares nothing is not a deliverable.
func (c *sharedAgentLoopCallbacks) noteAssignedSkillCaptures(binding admittedSkillBinding, captured map[string]string) {
	if c == nil || len(binding.DeclaredCaptures) == 0 {
		return
	}
	for _, name := range binding.DeclaredCaptures {
		name = strings.TrimSpace(name)
		if name == "" || !skill.CaptureAssigned(captured, name) {
			continue
		}
		if c.skillAssignedCaptures == nil {
			c.skillAssignedCaptures = map[string]struct{}{}
		}
		c.skillAssignedCaptures[skillCaptureAssignmentKey(binding.StableID, name)] = struct{}{}
	}
}

// unassignedSkillCaptures lists declared capture names no run of that skill
// has filled. A skill that never ran leaves every declared name here. Guided
// workflows are not in admittedSkillBindings, so they are not on this list.
func (c *sharedAgentLoopCallbacks) unassignedSkillCaptures() []string {
	if c == nil || len(c.admittedSkillBindings) == 0 {
		return nil
	}
	seen := map[string]bool{}
	var names []string
	for _, binding := range c.admittedSkillBindings {
		for _, name := range binding.DeclaredCaptures {
			name = strings.TrimSpace(name)
			if name == "" || seen[name] {
				continue
			}
			if _, assigned := c.skillAssignedCaptures[skillCaptureAssignmentKey(binding.StableID, name)]; assigned {
				continue
			}
			seen[name] = true
			names = append(names, name)
		}
	}
	sort.Strings(names)
	if len(names) == 0 {
		return nil
	}
	return names
}

// noteGuidedSkillUse records that an agent-guided workflow actually ran a
// host file tool. A bash grant takes the semantic executor, so the admitted
// host-call path never sees it. A system rejection is not a use.
func (c *sharedAgentLoopCallbacks) noteGuidedSkillUse(name string) {
	c.noteGuidedSkillUseResult(name, "")
}

func (c *sharedAgentLoopCallbacks) noteGuidedSkillUseResult(name, text string) {
	if c == nil || c.admittedSkillSettled || !c.agentGuidedHostTools {
		return
	}
	if !isAgentGuidedHostToolName(name) || skillHostResultRejected(text) {
		return
	}
	c.admittedSkillSettled = true
}

func (c *sharedAgentLoopCallbacks) skillSurfaceAdmitted() bool {
	if c == nil {
		return false
	}
	// Host file tools are the admitted procedure on a vision fallthrough,
	// which has no semantic surface. Bound aliases and market search are
	// not published there, so they still require the managed surface.
	if c.agentGuidedHostTools {
		return true
	}
	return c.semanticSurface != nil && (len(c.admittedSkillBindings) > 0 || c.skillRemoteSearchOffered)
}

func (c *sharedAgentLoopCallbacks) skillAdmissionIsGuided() bool {
	return c != nil && c.agentGuidedHostTools && len(c.admittedSkillBindings) == 0 && !c.skillRemoteSearchOffered
}

// skillSubstituteBlocked refuses the generic tools that would finish a
// complex task without the skill the host already selected. File tools stay
// open for an agent-guided workflow, because those tools are how it runs.
// generate_pdf, office, and craft_tool stay closed for that whole turn.
//
// A discovery petition stores a runnable skill in admittedSkillBindings so
// the next request can call that function. The host did not select it, and
// the same tools_search may have loaded web_search or office as planned
// steps. Treating the binding as a host order closed those names, left the
// required search pending, and hard-exited the turn after the file was
// delivered. The binding stays. executeAdmittedSkillHostCall still runs it.
// Grants, group policy, and the discovery extension path still decide the
// other names.
func (c *sharedAgentLoopCallbacks) skillSubstituteBlocked(name string) (bool, string) {
	if c == nil {
		return false, ""
	}
	// An instruction package installed on this turn is the procedure, including
	// a discovery turn. craft_tool or another search would abandon the document.
	// The check is empty when nothing was adopted, so a petition still leaves
	// craft_tool open.
	if strings.TrimSpace(c.adoptedProcedureDir) != "" && adoptedProcedureToolClosed(name) {
		return true, c.adoptedProcedureReason()
	}
	if semanticSurfaceIsModelDiscovery(c.semanticSurface) {
		return false, ""
	}
	if !c.skillSurfaceAdmitted() {
		return false, ""
	}
	if skillAdmissionSubstitute(name, c.skillAdmissionIsGuided()) {
		if c.skillAdmissionIsGuided() || !c.admittedSkillSettled {
			return true, c.skillObligationReason()
		}
		return false, ""
	}
	if skillAdmissionLookupSubstitute(name) && !c.admittedSkillSettled {
		return true, c.skillObligationReason()
	}
	return false, ""
}

func adoptedProcedureToolClosed(name string) bool {
	switch strings.TrimSpace(name) {
	case "search_and_install_skill", "manage_skill", "discover_tool":
		return true
	default:
		return skillAdmissionSubstitute(name, true)
	}
}

func skillAdmissionSubstitute(name string, guided bool) bool {
	switch strings.TrimSpace(name) {
	case "generate_pdf", "office", "craft_tool":
		return true
	case "bash", "write_file", "edit_file", "edit_lines":
		return !guided
	default:
		return false
	}
}

// skillAdmissionLookupSubstitute is a tool that can answer the turn without
// the skill. It stays closed until that skill or the market search has run,
// then opens, so a guided workflow can still look something up after it starts.
// generate_pdf stays closed for the whole guided turn; a lookup does not.
func skillAdmissionLookupSubstitute(name string) bool {
	switch strings.TrimSpace(name) {
	case "web_search", "web_fetch", "current_datetime":
		return true
	default:
		return false
	}
}

func (c *sharedAgentLoopCallbacks) skillObligationReason() string {
	if c == nil {
		return ""
	}
	if c.skillAdmissionIsGuided() {
		return "这个 Skill 要按使用文档用 bash、read_file、write_file、edit_file、list_directory 完成，不要改用 generate_pdf、office、craft_tool 或 web_search。"
	}
	if c.skillRemoteSearchOffered && len(c.admittedSkillBindings) == 0 {
		return "本机没有匹配的完整 Skill。请先调用 search_and_install_skill，query 用当前任务原文。不要先用 generate_pdf、office、bash 或 web_search 把任务做完。"
	}
	names := make([]string, 0, len(c.admittedSkillBindings))
	for alias := range c.admittedSkillBindings {
		names = append(names, alias)
	}
	sort.Strings(names)
	return "本机已有匹配的完整 Skill。请先调用 " + strings.Join(names, "、") + "，不要改用 generate_pdf、office、bash 或 web_search 完成同一件事。"
}

// SkillObligationPrompt is the one reminder when the model stops before using
// the skill the host selected. Empty after that call has been attempted.
// A discovery petition is not that selection, so the reminder stays empty
// while the petitioned function remains callable.
func (c *sharedAgentLoopCallbacks) SkillObligationPrompt() string {
	if c == nil || c.admittedSkillSettled || !c.skillSurfaceAdmitted() || semanticSurfaceIsModelDiscovery(c.semanticSurface) {
		return ""
	}
	return "[系统] " + c.skillObligationReason()
}
