package guiapp

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	v2 "github.com/RapidAI/CodeClaw/corelib/workflow/v2"
)

const (
	codingWorkbenchPlanMaxTasks = 6
	codingWorkbenchPlanMinTasks = 2
	// Six steps with full briefs (up to 1500 runes each) plus files/deps fit
	// under this ceiling without cutting off the trailing steps.
	codingWorkbenchExecutionPlanPersistRunes = 20000
	// Per-step brief ceiling in the persisted ExecutionPlan. The confirm card
	// stays at 300 runes; ExecutionPlan is re-parsed on resume and must carry
	// the real task body, not just the first line that fit on the card.
	codingPlanExecutionStepDescriptionRunes = 1500
)

// codingRequestKind is the user-facing level of work expected from a coding
// environment.  It deliberately describes the request, not whether the
// workspace happens to be local or reached through SSH: both environments must
// make the same decision before they start spending time on a workflow.
type codingRequestKind string

const (
	codingRequestInquiry        codingRequestKind = "inquiry"
	codingRequestOperational    codingRequestKind = "operational"
	codingRequestImplementation codingRequestKind = "implementation"
)

// codingOperationalAcceptance is the evidence contract for an operational turn.
// The classifier sets it once. Empty and launch keep the project run/build
// gate. Command means the work is a host action, so a successful non-probe
// command is the evidence. Scoring must not infer this from the user text.
type codingOperationalAcceptance string

const (
	codingOperationalAcceptanceLaunch  codingOperationalAcceptance = "launch"
	codingOperationalAcceptanceCommand codingOperationalAcceptance = "command"
)

func isValidCodingRequestKind(kind codingRequestKind) bool {
	switch kind {
	case codingRequestInquiry, codingRequestOperational, codingRequestImplementation:
		return true
	default:
		return false
	}
}

// codingRequestDecision is produced by a compact model classification before a
// coding turn starts.  It is intentionally intent-based: we do not infer a
// destructive execution mode from a phrase such as "build" or "test".
type codingRequestDecision struct {
	Kind      codingRequestKind `json:"kind"`
	NeedsPlan bool              `json:"needs_plan"`
	// Acceptance is meaningful only for operational. The quality gate reads it
	// and does not re-read the request. Omitted or unknown values stay launch,
	// so a missing field never grants the looser host-command contract.
	Acceptance codingOperationalAcceptance `json:"acceptance,omitempty"`
}

// approvedCodingPlanDecision is intentionally not model-classified: a plan can
// only reach approval after an implementation turn established a concrete set
// of write-capable steps. Reclassifying its original text at execution time
// could incorrectly narrow the tool surface for work the user just approved.
func approvedCodingPlanDecision() codingRequestDecision {
	return codingRequestDecision{Kind: codingRequestImplementation, NeedsPlan: true}
}

// normalizeCodingRequestDecision validates a propagated decision and enforces
// the invariant that only implementation work may have a planning boundary.
func normalizeCodingRequestDecision(decision codingRequestDecision) (codingRequestDecision, bool) {
	// The schema tokens are lowercase. A padded or capitalized token is the
	// same decision. Dropping it would publish the implementation echo.
	decision.Kind = codingRequestKind(strings.ToLower(strings.TrimSpace(string(decision.Kind))))
	switch decision.Kind {
	case codingRequestInquiry:
		decision.NeedsPlan = false
		decision.Acceptance = ""
		return decision, true
	case codingRequestOperational:
		decision.NeedsPlan = false
		decision.Acceptance = normalizeCodingOperationalAcceptance(decision.Acceptance)
		return decision, true
	case codingRequestImplementation:
		decision.Acceptance = ""
		return decision, true
	default:
		return codingRequestDecision{}, false
	}
}

// normalizeCodingOperationalAcceptance refuses anything other than the host
// command contract. A malformed acceptance must not loosen the launch gate.
func normalizeCodingOperationalAcceptance(raw codingOperationalAcceptance) codingOperationalAcceptance {
	switch codingOperationalAcceptance(strings.ToLower(strings.TrimSpace(string(raw)))) {
	case codingOperationalAcceptanceCommand:
		return codingOperationalAcceptanceCommand
	default:
		return codingOperationalAcceptanceLaunch
	}
}

const codingRequestClassifierSystemPrompt = `Classify the user's coding-workbench request by intent. Return JSON only.

Schema: {"kind":"inquiry|operational|implementation","needs_plan":true|false,"acceptance":"launch|command"}

inquiry: the user wants explanation, inspection, location, or an answer. It is read-only: never run commands or change files. Omit acceptance.
operational: the user wants work that may run commands but must not change project source files. Set acceptance to the evidence contract for that work:
- launch: run, build, test, or demonstrate an existing project.
- command: a host action that is not a project launch, such as installing or removing a package or tool, or checking server or host status.
implementation: the user asks to modify, create, fix, refactor, delete, or clear workspace files. Clearing or emptying the current project directory is implementation, never operational. Omit acceptance.
needs_plan is true for an implementation request that is more than one local edit: several files, a feature plus tests, UI plus logic, a richer rewrite, or more than one distinct deliverable. One-line typo, rename, or comment-only fixes stay needs_plan=false. Inquiry and operational always use needs_plan=false.
Questions about how a command works are inquiry, even when they mention build, test, run, or compile. Asking to run, build, test, or demonstrate the project is operational with acceptance launch. Asking to run a host tool, install or remove a package, or check the machine is operational with acceptance command. The verb alone does not choose the contract; judge what the user wants done.
When a "Session context:" block is provided, interpret the current user message in light of the ongoing session goal and previous turn. A follow-up that supplies missing information, constraints, corrections, or instructions needed to continue an active build, operational, or implementation task is NOT inquiry: classify it as operational (with the appropriate acceptance) if it only needs commands, or implementation if it may also change workspace files or repository state. Only classify such a follow-up as inquiry when the user is clearly asking for an explanation, inspection, location, or answer without asking to proceed or act.
When kind is operational, acceptance is required. When kind is not operational, omit acceptance. An omitted acceptance is treated as launch and does not cover a host action.
Do not infer intent from isolated words; judge the complete request.`

func formatCodingRequestClassifierInput(userText string, mem stickyCodingWorkbenchMemory) string {
	userText = strings.TrimSpace(userText)
	goal := strings.TrimSpace(mem.SessionPlan)
	prevUser := strings.TrimSpace(mem.LastUserText)
	prevSummary := strings.TrimSpace(mem.LastSummary)
	if goal == "" && prevUser == "" && prevSummary == "" {
		return userText
	}
	var b strings.Builder
	b.WriteString("Session context:\n")
	if mem.TurnCount > 0 {
		fmt.Fprintf(&b, "Turn: %d\n", mem.TurnCount+1)
	}
	if goal != "" {
		fmt.Fprintf(&b, "Session goal: %s\n", truncateRunesV2(goal, 240))
	}
	if prevUser != "" && prevUser != goal {
		fmt.Fprintf(&b, "Previous user message: %s\n", truncateRunesV2(prevUser, 240))
	}
	if prevSummary != "" {
		fmt.Fprintf(&b, "Previous turn summary: %s\n", truncateRunesV2(prevSummary, 400))
	}
	b.WriteString("\nCurrent user message:\n")
	b.WriteString(userText)
	return b.String()
}

func (h *IMMessageHandler) resolveCodingRequestDecision(userID, userText string) codingRequestDecision {
	// An explicit workspace wipe is file mutation. Do not let the lightweight
	// classifier call it operational and send the agent to run an existing binary.
	if codingRequestLooksExplicitWorkspaceClear(normalizeCodingWorkspaceClearText(userText)) {
		return codingRequestDecision{Kind: codingRequestImplementation, NeedsPlan: false}
	}
	fallback := codingRequestDecision{
		Kind:      codingRequestImplementation,
		NeedsPlan: codingRequestNeedsPlanFallback(userText) || codingRequestLooksModeratelyComplex(userText),
	}
	if h == nil || h.client == nil || strings.TrimSpace(userText) == "" {
		return fallback
	}
	// A marker such as 图形界面 or 重写 also appears in questions. Do not skip
	// the classifier and force an implementation plan from those words.
	// applyCodingRequestPlanFloor still raises NeedsPlan when the judgment
	// itself is implementation.
	cfg := h.codingLightweightConfigForSession(userID)
	if strings.TrimSpace(cfg.URL) == "" || strings.TrimSpace(cfg.Model) == "" {
		return fallback
	}
	classifierInput := formatCodingRequestClassifierInput(userText, h.getStickyCodingWorkbenchMemory(userID))
	if decision, ok := parseCodingRequestDecision(h.callLightweightLLMOnce(cfg, codingRequestClassifierSystemPrompt, classifierInput, 15)); ok {
		return applyCodingRequestPlanFloor(decision, userText)
	}
	// A missing or malformed classifier answer must never grant a looser mode.
	// Defaulting to implementation preserves normal review/safety boundaries.
	return fallback
}

func applyCodingRequestPlanFloor(decision codingRequestDecision, userText string) codingRequestDecision {
	if decision.Kind == codingRequestImplementation && codingRequestLooksModeratelyComplex(userText) {
		decision.NeedsPlan = true
	}
	return decision
}

func codingSessionHasImplementationTrajectory(mem stickyCodingWorkbenchMemory) bool {
	return codingSessionHasWrittenPath(mem.FilesModified) || codingSessionHasWrittenPath(mem.FilesCreated)
}

func codingSessionHasWrittenPath(paths []string) bool {
	for _, path := range paths {
		if strings.TrimSpace(path) != "" {
			return true
		}
	}
	return false
}

// applyCodingSessionImplementationPosture keeps the implementation tool
// contract for a session that has already written project files. The
// classifier sees only the latest utterance, so a follow-up in that session
// is labeled inquiry and the host then removes ssh_write_file, ssh_edit_file,
// and ordinary shell. The session record is the authority for that contract,
// not the wording of the new message. Operational turns stay operational: a
// run or build still must not be retargeted at source edits. A session with
// no written files, including one that only has a plan, can still be inquiry.
func applyCodingSessionImplementationPosture(decision codingRequestDecision, mem stickyCodingWorkbenchMemory) codingRequestDecision {
	if decision.Kind != codingRequestInquiry || !codingSessionHasImplementationTrajectory(mem) {
		return decision
	}
	decision.Kind = codingRequestImplementation
	decision.NeedsPlan = false
	decision.Acceptance = ""
	return decision
}

// codingSessionWriteContractNote is attached to an implementation turn whose
// session already wrote project files. The previous turn summary is carried
// forward verbatim, and a rejected inquiry used to describe that rejection as
// the environment. This note is the current tool contract.
const codingSessionWriteContractNote = "会话写合同：本会话已经写过项目文件。本轮可以使用 ssh_write_file、ssh_edit_file 和普通 ssh_bash，包括复合命令、git，以及运行已有构建结果。上一轮如果把环境说成只读，那只是当时的询问结果，不是当前限制。"

func codingSessionWriteContractContext(kind codingRequestKind, mem stickyCodingWorkbenchMemory) string {
	if kind != codingRequestImplementation || !codingSessionHasImplementationTrajectory(mem) {
		return ""
	}
	return codingSessionWriteContractNote
}

func codingRequestLooksModeratelyComplex(userText string) bool {
	text := strings.ToLower(strings.TrimSpace(userText))
	if text == "" || codingRequestLooksExplicitWorkspaceClear(userText) {
		return false
	}
	if numberedStepCount(userText) >= codingWorkbenchPlanMinTasks {
		return true
	}
	compact := strings.Map(func(r rune) rune {
		if r == ' ' || r == '\t' || r == '\n' {
			return -1
		}
		return r
	}, text)
	for _, marker := range []string{
		"然后", "並且", "并且", "同时", "同時", "以及", "再加上",
		"加测试", "加測試", "写测试", "寫測試", "andtest", "withtest", "unittests",
		"豪华", "豪華", "完整功能", "端到端", "end-to-end", "endtoend",
		"多文件", "多个文件", "severalfiles", "implementand", "实现并", "實現並",
		"图形界面", "图形版", "圖形界面", "界面版", "重写", "重寫", "rewrite",
		"移植到", "portto", "win32", "gdi",
	} {
		if strings.Contains(compact, marker) {
			return true
		}
	}
	if strings.Contains(text, "and then") || strings.Contains(text, "plus test") || strings.Contains(text, "with tests") {
		return true
	}
	return false
}

// parseCodingRequestDecision reads the classifier document. A strict
// unmarshal into codingRequestDecision drops the decision when a weak
// model writes null, a stringly bool, or 0/1, or echoes the schema and
// then the real object. The host would then publish the implementation
// echo. This keeps the decision the model returned. It does not read the
// user's words, and it does not treat any other word as true.
func parseCodingRequestDecision(raw string) (codingRequestDecision, bool) {
	raw = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), "\uFEFF"))
	if raw == "" {
		return codingRequestDecision{}, false
	}
	if span, ok := codingDecisionBraceSpan(raw); ok {
		decision, parsed, valid := decodeCodingRequestDecisionDocument(span)
		if parsed {
			// One JSON document is the decision. A nested object must not
			// replace a kind this document already stated.
			if !valid {
				return codingRequestDecision{}, false
			}
			return decision, true
		}
	}
	// The first-to-last span is not one document. Keep the last object
	// that normalizes, so a leading schema echo does not hide the answer
	// and a trailing echo does not erase it.
	var last codingRequestDecision
	found := false
	for _, obj := range codingDecisionJSONObjects(raw) {
		decision, parsed, valid := decodeCodingRequestDecisionDocument(obj)
		if parsed && valid {
			last = decision
			found = true
		}
	}
	if !found {
		return codingRequestDecision{}, false
	}
	return last, true
}

// codingRequestDecisionDocument leaves needs_plan and acceptance raw.
// Unmarshaling those fields straight into bool and string rejects null,
// "true", and 1, and that rejection used to discard the whole document.
type codingRequestDecisionDocument struct {
	Kind       string          `json:"kind"`
	NeedsPlan  json.RawMessage `json:"needs_plan"`
	Acceptance json.RawMessage `json:"acceptance"`
}

// decodeCodingRequestDecisionDocument reports whether raw is one JSON
// document and whether that document is a known decision. A comma sitting
// immediately before } or ] is still that document; encoding/json rejects
// it and the host would otherwise publish the implementation echo.
func decodeCodingRequestDecisionDocument(raw string) (decision codingRequestDecision, parsed bool, valid bool) {
	decision, parsed, valid = decodeCodingRequestDecisionObject(raw)
	if parsed {
		return decision, parsed, valid
	}
	relaxed := relaxTrailingCommas(raw)
	if relaxed == raw {
		return codingRequestDecision{}, false, false
	}
	return decodeCodingRequestDecisionObject(relaxed)
}

func decodeCodingRequestDecisionObject(raw string) (decision codingRequestDecision, parsed bool, valid bool) {
	var doc codingRequestDecisionDocument
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return codingRequestDecision{}, false, false
	}
	decision, valid = normalizeCodingRequestDecision(codingRequestDecision{
		Kind:       codingRequestKind(doc.Kind),
		NeedsPlan:  codingDecisionBool(doc.NeedsPlan),
		Acceptance: codingOperationalAcceptance(codingDecisionString(doc.Acceptance)),
	})
	return decision, true, valid
}

// codingDecisionBool accepts a JSON bool, the numbers 0 and 1, and the
// strings true/false/0/1 in either case. Anything else, including null
// and words such as yes, stays false so a bad plan flag cannot widen
// the turn. Inquiry and operational still force the flag off later.
func codingDecisionBool(raw json.RawMessage) bool {
	text := strings.TrimSpace(string(raw))
	if text == "" || text == "null" {
		return false
	}
	var flag bool
	if err := json.Unmarshal([]byte(text), &flag); err == nil {
		return flag
	}
	var number float64
	if err := json.Unmarshal([]byte(text), &number); err == nil {
		return number == 1
	}
	var word string
	if err := json.Unmarshal([]byte(text), &word); err == nil {
		switch strings.ToLower(strings.TrimSpace(word)) {
		case "true", "1":
			return true
		default:
			return false
		}
	}
	return false
}

// codingDecisionString accepts a JSON string. Null, a missing field, and
// any other JSON type are empty. Operational empty stays launch.
func codingDecisionString(raw json.RawMessage) string {
	text := strings.TrimSpace(string(raw))
	if text == "" || text == "null" {
		return ""
	}
	var word string
	if err := json.Unmarshal([]byte(text), &word); err != nil {
		return ""
	}
	return strings.TrimSpace(word)
}

func codingDecisionBraceSpan(raw string) (string, bool) {
	i := strings.Index(raw, "{")
	if i < 0 {
		return "", false
	}
	j := strings.LastIndex(raw, "}")
	if j <= i {
		return "", false
	}
	return raw[i : j+1], true
}

// codingDecisionJSONObjects returns every balanced object. Braces inside
// strings are not objects. A schema echo and the real answer are separate
// objects when the model writes both.
func codingDecisionJSONObjects(raw string) []string {
	var out []string
	depth := 0
	start := -1
	inString := false
	escape := false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if inString {
			if escape {
				escape = false
				continue
			}
			if c == '\\' {
				escape = true
				continue
			}
			if c == '"' {
				inString = false
			}
			continue
		}
		switch c {
		case '"':
			inString = true
		case '{':
			if depth == 0 {
				start = i
			}
			depth++
		case '}':
			if depth == 0 {
				continue
			}
			depth--
			if depth == 0 && start >= 0 {
				out = append(out, raw[start:i+1])
				start = -1
			}
		}
	}
	return out
}

// codingRequestNeedsPlanFallback is intentionally structural. It is used only
// when the lightweight classifier is unavailable; it never promotes a request
// to a more permissive read-only or operational mode based on keywords.
//
// It deliberately does not infer plan complexity from the message's wording.
// Planning is a potentially surprising confirmation boundary, so under a
// classifier outage only an explicit multi-step structure warrants one.
func codingRequestNeedsPlanFallback(userText string) bool {
	return numberedStepCount(strings.TrimSpace(userText)) >= codingWorkbenchPlanMinTasks
}

// isCodingInquiryTool / filterCodingInquiryTools keep the implementation
// agents from silently turning a question into a mutation.  The allow-list is
// intentionally small but includes CodeGraph-aware navigation and the normal
// read/search primitives.  It is used for both local and remote workbenches.
func isCodingInquiryTool(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "list_directory", "glob", "read_file", "search_files", "search_file", "bash", "ssh", "ocr_recognize",
		"ssh_read_file", "ssh_list_dir", "ssh_bash", "ssh_check_task",
		codeNavigationToolName, codeSearchToolName, "coding_knowledge_search", "knowledge_search", "knowledge_image_search", "memory_search",
		"data_ontology_readiness", "data_ontology_search_terms", "data_ontology_get_term",
		"data_ontology_check_answerable", "data_ontology_ask":
		return true
	default:
		return false
	}
}

// isGoalPlanPhaseTool is the read surface for a host goal plan turn.
// The phase contract forbids workspace mutation, so bash and file writes
// stay off the list; goal is appended by the caller after this filter.
func isGoalPlanPhaseTool(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "list_directory", "glob", "ripgrep", "read_file", "search_files", "search_file", "ocr_recognize",
		codeNavigationToolName, codeSearchToolName, "coding_knowledge_search", "knowledge_search", "knowledge_image_search", "memory_search",
		"ssh_read_file", "ssh_list_dir",
		"data_ontology_readiness", "data_ontology_search_terms", "data_ontology_get_term",
		"data_ontology_check_answerable", "data_ontology_ask":
		return true
	default:
		return false
	}
}

func filterGoalPlanPhaseTools(tools []map[string]interface{}) []map[string]interface{} {
	out := make([]map[string]interface{}, 0, len(tools))
	for _, tool := range tools {
		fn, _ := tool["function"].(map[string]interface{})
		name, _ := fn["name"].(string)
		if isGoalPlanPhaseTool(name) {
			out = append(out, tool)
		}
	}
	return narrowCodingOCROutputPathForReadOnly(out)
}

func filterCodingInquiryTools(tools []map[string]interface{}) []map[string]interface{} {
	out := make([]map[string]interface{}, 0, len(tools))
	for _, tool := range tools {
		fn, _ := tool["function"].(map[string]interface{})
		name, _ := fn["name"].(string)
		if isCodingInquiryTool(name) {
			out = append(out, tool)
		}
	}
	return narrowCodingOCROutputPathForReadOnly(out)
}

// isCodingOperationalTool is the local counterpart of the remote operational
// allow-list. A run/build/demo turn may inspect the existing project and run a
// command, but it must not silently grow into an implementation or planning
// workflow merely because it is executed locally.
func isCodingOperationalTool(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "glob", "ripgrep", "read_file", "list_directory", "bash", "ssh", "ocr_recognize", codeNavigationToolName, codeSearchToolName,
		"coding_knowledge_search", "knowledge_search", "knowledge_image_search", "memory_search",
		"data_ontology_readiness", "data_ontology_search_terms", "data_ontology_get_term",
		"data_ontology_check_answerable", "data_ontology_ask",
		codingAcceptanceBriefToolName:
		return true
	default:
		return false
	}
}

func filterCodingOperationalTools(tools []map[string]interface{}) []map[string]interface{} {
	out := make([]map[string]interface{}, 0, len(tools))
	for _, tool := range tools {
		fn, _ := tool["function"].(map[string]interface{})
		name, _ := fn["name"].(string)
		if isCodingOperationalTool(name) {
			out = append(out, tool)
		}
	}
	return narrowCodingOCROutputPathForReadOnly(out)
}

func isRemoteCodingInquiryTool(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "ssh_read_file", "ssh_list_dir", "ssh_bash", "ssh_check_task", codeNavigationToolName,
		"coding_knowledge_search", "knowledge_search", "knowledge_image_search", "memory_search",
		"data_ontology_readiness", "data_ontology_search_terms", "data_ontology_get_term",
		"data_ontology_check_answerable", "data_ontology_ask":
		return true
	default:
		return false
	}
}

// codingCommandJudgedForHost returns the text the local Windows host will
// parse. PowerShell honors single quotes. cmd.exe does not, and
// windowsCodingCmdLine is the string that host actually hands to cmd.exe.
// Dropping those single quotes lets the existing gates see the & and |
// commands cmd would run. A line that stays on PowerShell is returned as-is,
// including a single-quoted pattern such as git diff 'std::vector'.
func codingCommandJudgedForHost(command string) string {
	cmdLine, ok := windowsCodingCmdLine(command)
	if !ok {
		return command
	}
	exposed := codingCmdExposeSingleQuotes(cmdLine)
	if exposed == cmdLine {
		return command
	}
	return exposed
}

// codingCmdExposeSingleQuotes removes single quotes that sit outside double
// quotes. cmd.exe treats those marks as ordinary characters, so the text they
// appeared to quote is parsed as syntax. Double quotes stay: cmd honors them.
func codingCmdExposeSingleQuotes(command string) string {
	var b strings.Builder
	b.Grow(len(command))
	inDouble := false
	for i := 0; i < len(command); i++ {
		ch := command[i]
		if inDouble {
			b.WriteByte(ch)
			if ch == '"' {
				inDouble = false
			}
			continue
		}
		switch ch {
		case '"':
			inDouble = true
			b.WriteByte(ch)
		case '\'':
		default:
			b.WriteByte(ch)
		}
	}
	return b.String()
}

// codingCmdPercentExpansion reports a cmd.exe %NAME% or %NAME:modifier%
// substitution. cmd expands it before parsing & and |, including inside double
// quotes, so a value that contains & is a second command. A space or tab stops
// a bare name, which keeps %H and "%H %s" literal. After a colon the modifier
// runs through spaces until the closing %, which is how %EVIL:~0, 80% still
// expands. %% has an empty name. A newline ends the modifier. PowerShell does
// not reparse %NAME%.
func codingCmdPercentExpansion(command string) bool {
	for i := 0; i < len(command); i++ {
		if command[i] != '%' {
			continue
		}
		j := i + 1
		for j < len(command) {
			ch := command[j]
			if ch == '%' || ch == ':' || ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' {
				break
			}
			j++
		}
		if j == i+1 || j >= len(command) {
			continue
		}
		switch command[j] {
		case '%':
			return true
		case ':':
			k := j + 1
			for k < len(command) && command[k] != '%' && command[k] != '\r' && command[k] != '\n' {
				k++
			}
			if k < len(command) && command[k] == '%' {
				return true
			}
		}
	}
	return false
}

// rejectCodingInquiryShellCommand provides the second half of the read-only
// inquiry boundary.  Keeping bash/ssh_bash available is useful for CodeGraph,
// git history, and targeted searches, but the tool allow-list alone cannot
// make an arbitrary shell command safe.  This deliberately permits a compact
// inspection vocabulary — repository files and read-only host status — and
// rejects wrappers, builds, tests, package managers, redirects, and every
// command that could mutate the workspace.
func rejectCodingInquiryShellCommand(command string) string {
	command = strings.TrimSpace(command)
	if command == "" {
		return "a repository inquiry shell command must not be empty"
	}
	// Newline is a statement separator in both PowerShell and bash. The
	// segment parser collapses it to a space, so
	// "Get-ChildItem\nRemove-Item x" would be read as one allowed listing
	// and the delete would still run. Check each statement on its own.
	// A trailing backslash is not a continuation here: PowerShell uses it
	// as a path separator, and joining the next line would hide it.
	switch statements := codingInquiryShellStatements(command); len(statements) {
	case 0:
		return ""
	case 1:
		command = statements[0]
	default:
		for _, statement := range statements {
			if msg := rejectCodingInquiryShellCommand(statement); msg != "" {
				return msg
			}
		}
		return ""
	}
	if codingInquiryShellCommandHasOutputRedirect(command) {
		return "shell output redirection is unavailable for a read-only repository inquiry"
	}
	// $( ${ ` <( expand in bash, and in PowerShell outside single quotes.
	// A single-quoted pattern such as Select-String -Pattern '$(' is literal.
	if codingInquiryShellExpansion(command) {
		return "shell expansion is unavailable for a read-only repository inquiry"
	}
	_, segments := normalizeShellCommandSegments(command)
	if len(segments) == 0 {
		return "the shell command is unavailable for a read-only repository inquiry"
	}
	// Where-Object, Select-Object, Format-* and PowerShell's sort alias execute
	// a script block. The segment parser trims braces, so this looks at the
	// original text. Braces and $_ inside quotes are patterns, not blocks:
	// Get-ChildItem -Filter '*.{cs,go}' and Select-String -Pattern '{'.
	script := codingInquiryPowerShellScript(command)
	for _, segment := range segments {
		// The allowlist strips NAME=value, env, and cross-env before it
		// looks at the program. That hides PATH, GIT_EXTERNAL_DIFF, and
		// GIT_PAGER from the check, so the prefix is judged on its own.
		if codingInquiryEnvOverride(segment) {
			return "environment overrides are unavailable for a read-only repository inquiry"
		}
		// Basename checks treat /tmp/git as git and /tmp/time as the time
		// prefix. The program that actually starts would be the path.
		if codingInquiryQualifiedCommand(segment) {
			return "path-qualified commands are unavailable for a read-only repository inquiry"
		}
		stripped := stripVerificationCommandPrefixes(segment)
		if script && len(stripped) > 0 && codingInquiryScriptBlockHost(commandNameBase(stripped[0])) {
			return "powershell script blocks are unavailable for a read-only repository inquiry"
		}
		if !codingInquiryShellSegmentAllowed(segment) {
			return fmt.Sprintf("a repository inquiry runs only read-only inspection commands without approval: %s", command)
		}
	}
	return ""
}

// codingInquiryEnvOverride reports a prefix that changes the environment of
// an otherwise allowed command. time and timeout are skipped the same way
// the allowlist skips them; the assignment after `timeout 5` still counts.
// A run/build request may set ordinary variables. An inquiry may not, because
// the report claims the command only read the repository.
func codingInquiryEnvOverride(segment []string) bool {
	for i := 0; i < len(segment); i++ {
		raw := normalizeShellExecutableToken(normalizeShellCommandToken(segment[i]))
		if raw == "" {
			continue
		}
		if isShellEnvAssignment(raw) {
			return true
		}
		switch commandNameBase(raw) {
		case "env", "cross-env", "cross-env-shell":
			return true
		case "time":
			continue
		case "timeout", "gtimeout":
			return codingInquiryEnvOverride(stripTimeoutCommandPrefix(segment[i+1:]))
		default:
			return false
		}
	}
	return false
}

// codingInquiryQualifiedCommand reports a program token that is not a bare
// name. time and timeout may precede the real program, and a path in either
// place is still some other executable. Arguments are not inspected: git -C
// E:\repo status stays a bare git.
func codingInquiryQualifiedCommand(segment []string) bool {
	for i := 0; i < len(segment); i++ {
		raw := normalizeShellExecutableToken(normalizeShellCommandToken(segment[i]))
		if raw == "" {
			continue
		}
		if codingInquiryPathQualified(raw) {
			return true
		}
		switch commandNameBase(raw) {
		case "time":
			continue
		case "timeout", "gtimeout":
			return codingInquiryQualifiedCommand(stripTimeoutCommandPrefix(segment[i+1:]))
		default:
			return false
		}
	}
	return false
}

func codingInquiryPathQualified(token string) bool {
	token = strings.TrimSpace(token)
	if token == "" {
		return false
	}
	if strings.HasPrefix(token, ".") {
		return true
	}
	return strings.ContainsAny(token, `/\:`)
}

// codingInquiryShellStatements splits on unquoted newlines. Comment-only
// lines are dropped. A newline inside quotes stays in the statement.
func codingInquiryShellStatements(command string) []string {
	var statements []string
	var b strings.Builder
	var quote byte
	flush := func() {
		line := strings.TrimSpace(b.String())
		b.Reset()
		if line == "" || strings.HasPrefix(line, "#") {
			return
		}
		statements = append(statements, line)
	}
	for i := 0; i < len(command); i++ {
		ch := command[i]
		if quote != 0 {
			b.WriteByte(ch)
			if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '\'', '"':
			quote = ch
			b.WriteByte(ch)
		case '\n', '\r':
			if ch == '\r' && i+1 < len(command) && command[i+1] == '\n' {
				i++
			}
			flush()
		default:
			b.WriteByte(ch)
		}
	}
	flush()
	return statements
}

// codingInquiryShellExpansion reports command substitution, process
// substitution, or a PowerShell/bash escape that is still active. Single
// quotes suppress all of them. Double quotes still expand $( ${ and backticks.
func codingInquiryShellExpansion(command string) bool {
	var quote byte
	for i := 0; i < len(command); i++ {
		ch := command[i]
		switch quote {
		case '\'':
			if ch == '\'' && i+1 < len(command) && command[i+1] == '\'' {
				i++
				continue
			}
			if ch == '\'' {
				quote = 0
			}
			continue
		case '"':
			if codingInquiryExpansionAt(command, i) {
				return true
			}
			if ch == '"' {
				quote = 0
			}
			continue
		}
		switch ch {
		case '\'', '"':
			quote = ch
		default:
			if codingInquiryExpansionAt(command, i) {
				return true
			}
		}
	}
	return false
}

func codingInquiryExpansionAt(command string, i int) bool {
	rest := command[i:]
	return strings.HasPrefix(rest, "$(") || strings.HasPrefix(rest, "${") || strings.HasPrefix(rest, "<(") || strings.HasPrefix(rest, "`")
}

// codingInquiryPowerShellScript reports an unquoted PowerShell script block.
// $_ inside double quotes still expands, so that form counts too. Single-quoted
// text is literal and stays available for filters and search patterns.
func codingInquiryPowerShellScript(command string) bool {
	var quote byte
	for i := 0; i < len(command); i++ {
		ch := command[i]
		if quote == '"' && ch == '$' && i+1 < len(command) && command[i+1] == '_' {
			return true
		}
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '\'', '"':
			quote = ch
		case '{', '}':
			return true
		case '$':
			if i+1 < len(command) && command[i+1] == '_' {
				return true
			}
		}
	}
	return false
}

// codingInquiryScriptBlockHost is a command PowerShell will invoke a block on.
// sort stays in the Unix inspection list below; on this host it is Sort-Object.
func codingInquiryScriptBlockHost(cmd string) bool {
	if codingInquiryPowerShellCommands[cmd] {
		return true
	}
	return cmd == "sort"
}

// codingInquiryPowerShellCommands are the read-only PowerShell cmdlets that
// correspond to the Unix inspection vocabulary. The bash tool on Windows is
// powershell.exe, so Get-ChildItem / Select-Object are the forms an inquiry
// actually emits. Names are lowercase because the segment parser folds case.
// Mutating cmdlets (Remove-Item, Set-Content, Out-File, ForEach-Object,
// Invoke-Expression) stay absent.
var codingInquiryPowerShellCommands = map[string]bool{
	"get-childitem": true, "gci": true,
	"get-item": true, "gi": true,
	"get-content": true, "gc": true,
	"get-location": true, "gl": true,
	"get-command": true, "gcm": true,
	"test-path":     true,
	"resolve-path":  true,
	"select-object": true, "select": true,
	"select-string": true, "sls": true,
	"sort-object":    true,
	"measure-object": true, "measure": true,
	"group-object": true,
	"where-object": true, "where": true,
	"format-table": true, "ft": true,
	"format-list": true, "fl": true,
	"format-wide": true, "fw": true,
	"out-string": true,
	"?":          true,
}

func codingInquiryShellCommandHasOutputRedirect(command string) bool {
	for _, raw := range shellCommandFields(command) {
		token := strings.TrimSpace(normalizeShellCommandToken(raw))
		if token == "" || token == "2>&1" || token == "1>&2" || token == "2>&2" {
			continue
		}
		if strings.Contains(token, ">") {
			return true
		}
	}
	return false
}

func codingInquiryShellSegmentAllowed(segment []string) bool {
	segment = stripVerificationCommandPrefixes(segment)
	if len(segment) == 0 {
		return false
	}
	cmd := commandNameBase(segment[0])
	args := segment[1:]
	if codingInquiryPowerShellCommands[cmd] {
		return true
	}
	switch cmd {
	case "ls", "dir", "pwd", "cat", "head", "tail", "grep", "egrep", "fgrep", "findstr",
		"wc", "uniq", "cut", "tr", "stat", "file", "readlink", "realpath", "basename", "dirname",
		"which", "type", "uname", "id", "whoami", "nproc", "getconf", "arch", "du":
		return true
	case "tree":
		// GNU tree -o/--output writes the listing to a file. Windows tree /F
		// does not use that flag.
		return codingInquiryTreeReadOnly(args)
	case "hostname":
		// A positional name, -b/--boot, and -F/--file set the hostname.
		// -f and -F arrive as the same short flag, so both stay closed;
		// --fqdn is the read-only spelling.
		return codingInquiryHostnameReadOnly(args)
	case "rg":
		// --pre runs a command on every file. --pretty and --pre-glob do not.
		return !codingInquiryRgRunsCommand(args)
	case "ack", "ag":
		// --pager=COMMAND pipes matches through an arbitrary program.
		// --nopager only selects the printer.
		return !codingInquiryForcedPager(args)
	case "sort":
		// GNU sort -o/--output writes a file. Sort-Object parameters such as
		// -Property stay available; they are not a one-letter -o.
		return codingInquirySortReadOnly(args)
	// Host-status programs. The plain forms only print state. Forms that
	// repeat, sync, follow, or write are checked below: free -s and free -c,
	// df --sync, vmstat/iostat/mpstat with a delay and no count, netstat -c,
	// findmnt --poll, top without a batch iteration, and ss --kill / --events /
	// --diag. dmesg -c/-n, sensors -s, pidstat -e, mount, ip, and sar -o stay
	// out: they clear, set, exec, or write.
	case "uptime", "ps", "pstree", "pgrep",
		"lscpu", "lsmem", "lsblk", "lsmod", "lspci", "lsusb",
		"w", "who":
		return true
	case "df":
		return codingInquiryDFReadOnly(args)
	case "free":
		return codingInquiryFreeExits(args)
	case "vmstat":
		return codingInquiryRepeatSamplesExit(codingInquirySampleVM, args)
	case "iostat":
		return codingInquiryRepeatSamplesExit(codingInquirySampleIO, args)
	case "mpstat":
		return codingInquiryRepeatSamplesExit(codingInquirySampleMP, args)
	case "netstat":
		return !codingInquiryNetstatContinuous(args)
	case "findmnt":
		return codingInquiryFindmntExits(args)
	case "top":
		return codingInquiryTopBatchExits(args)
	case "ss":
		// Kill closes sockets, -E follows events, and -D writes a diag file.
		// The gate lowercases first, so those short flags arrive as -k, -e,
		// and -d. The read-only names of those letters are refused with them.
		return !codingInquirySSUnsafe(args)
	case "find":
		// The high-risk gate already treats -fprint*/-fls as writes. The
		// inquiry copy of that list had stopped at -delete/-exec/-ok, so
		// `find . -fprint0 files.list` created a file with no redirect.
		return !hasFindWritePrimary(strings.Join(append([]string{"find"}, args...), " "))
	case "test", "[":
		return true
	case "command":
		return len(args) >= 2 && (args[0] == "-v" || args[0] == "-V")
	case "git":
		return codingInquiryGitSubcommandAllowed(args)
	case "codegraph", "codegraph.cmd":
		return len(args) > 0 && (strings.EqualFold(args[0], "explore") || strings.EqualFold(args[0], "node"))
	default:
		return false
	}
}

// codingInquirySSUnsafe reports ss forms that close sockets, follow events, or
// write a diag file. getopt_long accepts a unique abbreviation, so --k is
// --kill, --ev is --events, and --di is --diag. --ex is --extended and --dc
// is --dccp; those stay prints. Short e and d are refused with E and D
// because this gate has already lowercased the command.
func codingInquirySSUnsafe(args []string) bool {
	for _, raw := range args {
		arg := strings.TrimSpace(normalizeShellCommandToken(raw))
		if arg == "" || arg == "--" {
			continue
		}
		lower := strings.ToLower(arg)
		name := codingInquiryLongName(lower)
		if codingInquiryLongExtends(name, "--kill") ||
			codingInquiryLongExtends(name, "--events") ||
			codingInquiryLongExtends(name, "--diag") {
			return true
		}
		if strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") && strings.ContainsAny(arg, "dekDEK") {
			return true
		}
	}
	return false
}

const (
	// A status inquiry may take a short finite sample. A delay with no count
	// repeats until the remote wait kills it.
	codingInquirySampleCountMax  = 30
	codingInquirySampleWindowMax = 120
)

type codingInquirySampleKind int

const (
	codingInquirySampleVM codingInquirySampleKind = iota
	codingInquirySampleIO
	codingInquirySampleMP
)

// codingInquiryRepeatSamplesExit allows one report, or delay+count that ends.
// vmstat and iostat treat a positive delay without a count as continuous.
// A lone 0 is the since-boot one-shot for iostat and mpstat: iostat forces
// its count to 1 when the interval is 0, and mpstat exits before the sample
// loop. vmstat rejects a delay below 1. iostat device names stay in front of
// the trailing interval.
func codingInquiryRepeatSamplesExit(kind codingInquirySampleKind, args []string) bool {
	head, nums, ok := codingInquirySamplePositionals(kind, args)
	if !ok {
		return false
	}
	if kind != codingInquirySampleIO && len(head) > 0 {
		return false
	}
	// -N <node> and -n (NUMA, no value) collapse after case folding. Any
	// integer after that flag might be an unbounded interval, so refuse it.
	if kind == codingInquirySampleMP && codingInquiryHasExactFlag(args, "-n", "--node") && len(head)+len(nums) > 0 {
		return false
	}
	switch len(nums) {
	case 0:
		return true
	case 1:
		return nums[0] == 0 && kind != codingInquirySampleVM
	default:
		return codingInquirySampleWindowOK(nums[0], nums[1])
	}
}

func codingInquirySampleWindowOK(interval, count int) bool {
	if count < 1 || count > codingInquirySampleCountMax || interval < 0 {
		return false
	}
	if interval == 0 || interval > codingInquirySampleWindowMax {
		return interval == 0
	}
	return interval*count <= codingInquirySampleWindowMax
}

// codingInquirySamplePositionals splits flag values from the trailing interval
// and count. A non-numeric token left over is a device name for iostat and a
// rejection for vmstat/mpstat. The command text is already lowercased.
func codingInquirySamplePositionals(kind codingInquirySampleKind, args []string) (head []string, nums []int, ok bool) {
	var positionals []string
	for i := 0; i < len(args); i++ {
		arg := strings.TrimSpace(normalizeShellCommandToken(args[i]))
		if arg == "" || arg == "--" {
			continue
		}
		if !strings.HasPrefix(arg, "-") {
			positionals = append(positionals, arg)
			continue
		}
		name, _, inline := codingInquiryFlagParts(arg)
		if inline {
			continue
		}
		if codingInquirySampleFlagTakesValue(kind, name) && i+1 < len(args) {
			i++
			continue
		}
		if kind == codingInquirySampleIO && name == "-p" && i+1 < len(args) {
			next := strings.TrimSpace(normalizeShellCommandToken(args[i+1]))
			if _, isNum := codingInquiryNonNegInt(next); next != "" && !isNum {
				i++
			}
		}
	}
	i := len(positionals)
	for i > 0 && len(nums) < 2 {
		n, isNum := codingInquiryNonNegInt(positionals[i-1])
		if !isNum {
			break
		}
		nums = append([]int{n}, nums...)
		i--
	}
	for _, token := range positionals[:i] {
		if _, isNum := codingInquiryNonNegInt(token); isNum {
			return nil, nil, false
		}
	}
	return positionals[:i], nums, true
}

func codingInquirySampleFlagTakesValue(kind codingInquirySampleKind, name string) bool {
	switch kind {
	case codingInquirySampleVM:
		// --u / --un are --unit, and --p / --pa are --partition. No other
		// vmstat long option shares those prefixes. -S folds into -s, so a
		// separate unit argument stays on the positional path.
		return name == "-p" ||
			codingInquiryLongExtends(name, "--partition") ||
			codingInquiryLongExtends(name, "--unit")
	case codingInquirySampleIO:
		switch name {
		case "-o", "--output", "-g", "--group", "-j", "-f", "--dec":
			return true
		default:
			return false
		}
	case codingInquirySampleMP:
		// -P and -I. -N and the no-value -n flag fold together, so -n is not
		// treated as taking a value; see codingInquiryRepeatSamplesExit.
		switch name {
		case "-p", "-i", "-o", "--dec":
			return true
		default:
			return false
		}
	default:
		return false
	}
}

// codingInquiryLongName is the --option word without an inline "=value".
// A short flag returns "" so it cannot match a long option by accident.
func codingInquiryLongName(arg string) string {
	if !strings.HasPrefix(arg, "--") {
		return ""
	}
	if eq := strings.IndexByte(arg, '='); eq > 0 {
		return arg[:eq]
	}
	return arg
}

// codingInquiryLongExtends reports whether name is full or a getopt_long
// abbreviation of full. "--" itself is too short to be an abbreviation.
func codingInquiryLongExtends(name, full string) bool {
	return len(name) >= 3 && strings.HasPrefix(full, name)
}

// codingInquiryLongMatch returns the single long option that name abbreviates.
// An ambiguous prefix matches nothing, which is how getopt_long rejects it.
func codingInquiryLongMatch(name string, options []string) string {
	if len(name) < 3 || !strings.HasPrefix(name, "--") {
		return ""
	}
	found := ""
	for _, opt := range options {
		if strings.HasPrefix(opt, name) {
			if found != "" {
				return ""
			}
			found = opt
		}
	}
	return found
}

// codingInquiryDFReadOnly rejects df --sync, including --sy. That flag calls
// sync(2). df --si is a unit selector and stays allowed; it is not a prefix
// of --sync. --no-sync is the default and is not a prefix either.
func codingInquiryDFReadOnly(args []string) bool {
	for _, raw := range args {
		arg := strings.TrimSpace(normalizeShellCommandToken(raw))
		if arg == "--" {
			break
		}
		if codingInquiryLongExtends(codingInquiryLongName(arg), "--sync") {
			return false
		}
	}
	return true
}

func codingInquiryFlagParts(arg string) (name, value string, inline bool) {
	if strings.HasPrefix(arg, "--") {
		if eq := strings.IndexByte(arg, '='); eq > 0 {
			return arg[:eq], arg[eq+1:], true
		}
	}
	return arg, "", false
}

func codingInquiryNonNegInt(token string) (int, bool) {
	if token == "" || token[0] < '0' || token[0] > '9' {
		return 0, false
	}
	n, err := strconv.Atoi(token)
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

// codingInquiryFreeExits allows one free report. -s repeats until -c stops
// it. -c without -s still repeats: procps free turns on the same repeat loop
// and sleeps its default of one second. A missing delay uses that default.
func codingInquiryFreeExits(args []string) bool {
	seconds := false
	delay, delayKnown := 0, false
	count := -1
	for i := 0; i < len(args); i++ {
		arg := strings.TrimSpace(normalizeShellCommandToken(args[i]))
		if arg == "" || arg == "--" {
			continue
		}
		switch {
		case strings.HasPrefix(arg, "--"):
			name, value, inline := codingInquiryFlagParts(arg)
			switch {
			case codingInquiryLongExtends(name, "--seconds"):
				// --si is a unit flag, not seconds. --sec is --seconds.
				seconds = true
				if inline {
					if n, ok := codingInquiryDelaySeconds(value); ok {
						delay, delayKnown = n, true
					}
				} else if i+1 < len(args) {
					if n, ok := codingInquiryDelaySeconds(strings.TrimSpace(normalizeShellCommandToken(args[i+1]))); ok {
						delay, delayKnown = n, true
						i++
					}
				}
			case codingInquiryLongExtends(name, "--count"):
				if inline {
					if n, ok := codingInquiryNonNegInt(value); ok {
						count = n
					}
				} else if i+1 < len(args) {
					if n, ok := codingInquiryNonNegInt(strings.TrimSpace(normalizeShellCommandToken(args[i+1]))); ok {
						count = n
						i++
					}
				}
			}
		case arg == "-s":
			seconds = true
			if i+1 < len(args) {
				if n, ok := codingInquiryDelaySeconds(strings.TrimSpace(normalizeShellCommandToken(args[i+1]))); ok {
					delay, delayKnown = n, true
					i++
				}
			}
		case arg == "-c":
			if i+1 < len(args) {
				if n, ok := codingInquiryNonNegInt(strings.TrimSpace(normalizeShellCommandToken(args[i+1]))); ok {
					count = n
					i++
				}
			}
		case strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--"):
			body := arg[1:]
			for j := 0; j < len(body); j++ {
				switch body[j] {
				case 's':
					seconds = true
					rest := body[j+1:]
					if rest == "" && i+1 < len(args) {
						next := strings.TrimSpace(normalizeShellCommandToken(args[i+1]))
						if n, ok := codingInquiryDelaySeconds(next); ok {
							delay, delayKnown = n, true
							i++
						}
					} else if n, ok := codingInquiryDelaySeconds(rest); ok {
						delay, delayKnown = n, true
					}
					j = len(body)
				case 'c':
					rest := body[j+1:]
					if rest == "" && i+1 < len(args) {
						if n, ok := codingInquiryNonNegInt(strings.TrimSpace(normalizeShellCommandToken(args[i+1]))); ok {
							count = n
							i++
						}
					} else if n, ok := codingInquiryNonNegInt(rest); ok {
						count = n
					}
					j = len(body)
				}
			}
		}
	}
	if !seconds && count < 0 {
		return true
	}
	// A missing delay, a count with no -s, or a fractional delay still has
	// to fit the sample window. The ceiling of a fraction is what that
	// check sees. procps free uses one second when -s is absent.
	if !delayKnown {
		delay = 1
	}
	return codingInquirySampleWindowOK(delay, count)
}

func codingInquiryDelaySeconds(token string) (int, bool) {
	if n, ok := codingInquiryNonNegInt(token); ok {
		return n, true
	}
	if !codingInquiryFloatToken(token) {
		return 0, false
	}
	whole := 0
	for _, r := range token {
		if r == '.' {
			break
		}
		whole = whole*10 + int(r-'0')
	}
	return whole + 1, true
}

func codingInquiryHasExactFlag(args []string, names ...string) bool {
	for _, raw := range args {
		arg := strings.TrimSpace(normalizeShellCommandToken(raw))
		name, _, _ := codingInquiryFlagParts(arg)
		for _, want := range names {
			if name == want {
				return true
			}
		}
	}
	return false
}

func codingInquiryFloatToken(token string) bool {
	token = strings.TrimSpace(normalizeShellCommandToken(token))
	if token == "" || token[0] < '0' || token[0] > '9' {
		return false
	}
	dot := false
	for _, r := range token {
		switch {
		case r >= '0' && r <= '9':
		case r == '.' && !dot:
			dot = true
		default:
			return false
		}
	}
	return dot
}

func codingInquiryNetstatContinuous(args []string) bool {
	for _, raw := range args {
		arg := strings.TrimSpace(normalizeShellCommandToken(raw))
		if arg == "" || arg == "--" {
			continue
		}
		lower := strings.ToLower(arg)
		// --cont is --continuous. A short cluster containing c is the same flag.
		if codingInquiryLongExtends(codingInquiryLongName(lower), "--continuous") {
			return true
		}
		// -c is netstat's continuous flag. No other short flag uses c.
		if strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") && strings.ContainsAny(arg, "Cc") {
			return true
		}
	}
	return false
}

// codingInquiryFindmntExits rejects --poll. The gate lowercases -P (pairs,
// which prints once) together with -p (poll), so both are refused.
func codingInquiryFindmntExits(args []string) bool {
	for _, raw := range args {
		arg := strings.TrimSpace(normalizeShellCommandToken(raw))
		if arg == "" || arg == "--" {
			continue
		}
		lower := strings.ToLower(arg)
		// --po / --pol are --poll. --pairs does not share that prefix.
		if codingInquiryLongExtends(codingInquiryLongName(lower), "--poll") {
			return false
		}
		if strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") && strings.ContainsAny(arg, "Pp") {
			return false
		}
	}
	return true
}

// codingInquiryTopLongNames are procps top's long options. --batch is the
// unique abbreviation of --batch-mode. A shared prefix such as --s matches
// more than one entry, so the lookup rejects it.
var codingInquiryTopLongNames = []string{
	"--accum-time-toggle",
	"--apply-defaults",
	"--batch-mode",
	"--cmdline-toggle",
	"--delay",
	"--filter-any-user",
	"--filter-only-euser",
	"--help",
	"--idle-toggle",
	"--iterations",
	"--list-fields",
	"--pid",
	"--scale-summary-mem",
	"--scale-task-mem",
	"--secure-mode",
	"--single-cpu-toggle",
	"--sort-override",
	"--threads-show",
	"--version",
	"--width",
}

// codingInquiryTopBatchExits allows the one-shot batch forms. Bare top and
// top -b do not exit. procps reads -bn1 as -b -n 1, and -n=1 the same as -n 1.
func codingInquiryTopBatchExits(args []string) bool {
	batch := false
	iterations := -1
	setIterations := func(token string) bool {
		token = strings.TrimPrefix(strings.TrimSpace(normalizeShellCommandToken(token)), "=")
		n, ok := codingInquiryNonNegInt(token)
		if !ok || n < 1 || n > 3 {
			return false
		}
		iterations = n
		return true
	}
	for i := 0; i < len(args); i++ {
		arg := strings.TrimSpace(normalizeShellCommandToken(args[i]))
		if arg == "" || arg == "--" {
			continue
		}
		if strings.HasPrefix(arg, "--") {
			name, value, inline := codingInquiryFlagParts(arg)
			switch codingInquiryLongMatch(name, codingInquiryTopLongNames) {
			case "--batch-mode":
				batch = true
			case "--iterations":
				token := value
				if !inline {
					if i+1 >= len(args) {
						return false
					}
					token = args[i+1]
					i++
				}
				if !setIterations(token) {
					return false
				}
			case "--delay", "--scale-summary-mem", "--scale-task-mem", "--sort-override",
				"--pid", "--filter-any-user", "--filter-only-euser", "--width":
				// Required arguments are consumed only when they do not look
				// like another flag. A flag-shaped argument makes top exit
				// with an error, and leaving it in place keeps -n visible.
				if !inline && i+1 < len(args) && !strings.HasPrefix(strings.TrimSpace(normalizeShellCommandToken(args[i+1])), "-") {
					i++
				}
			case "--accum-time-toggle", "--apply-defaults", "--cmdline-toggle", "--threads-show",
				"--help", "--idle-toggle", "--list-fields", "--secure-mode", "--single-cpu-toggle",
				"--version":
			default:
				return false
			}
			continue
		}
		switch {
		case arg == "-b":
			batch = true
		case arg == "-n":
			if i+1 >= len(args) || !setIterations(args[i+1]) {
				return false
			}
			i++
		case strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--"):
			body := arg[1:]
			for j := 0; j < len(body); j++ {
				switch body[j] {
				case 'b':
					batch = true
				case 'n':
					rest := body[j+1:]
					if rest == "" {
						if i+1 >= len(args) || !setIterations(args[i+1]) {
							return false
						}
						i++
					} else if !setIterations(rest) {
						return false
					}
					j = len(body)
				case 'd', 'p', 'u', 'o', 'w', 'e':
					// These take a value. The rest of this cluster is that
					// value; otherwise the next argv is, when it is not a flag.
					if j == len(body)-1 && i+1 < len(args) && !strings.HasPrefix(strings.TrimSpace(normalizeShellCommandToken(args[i+1])), "-") {
						i++
					}
					j = len(body)
				}
			}
		default:
			return false
		}
	}
	return batch && iterations >= 1
}

// gitReadOnlySubcommands only ever report repository state, whatever arguments
// they are given, so they need no further inspection.  Some of them (ls-remote)
// contact a remote, which is still a read: it cannot change local or remote
// refs.
var gitReadOnlySubcommands = map[string]bool{
	"status": true, "diff": true, "log": true, "show": true, "ls-files": true,
	"rev-parse": true, "blame": true, "grep": true, "cat-file": true,
	"ls-remote": true, "ls-tree": true, "rev-list": true, "describe": true,
	"shortlog": true, "whatchanged": true, "diff-tree": true, "diff-index": true,
	"for-each-ref": true, "merge-base": true, "name-rev": true, "check-ignore": true,
	"count-objects": true, "verify-commit": true, "verify-tag": true, "annotate": true,
	"show-ref": true, "show-branch": true,
}

// codingInquiryGitSubcommand returns the git subcommand (the first non-flag
// token) together with the arguments that follow it.
func codingInquiryGitSubcommand(args []string) (string, []string) {
	for i := 0; i < len(args); i++ {
		arg := strings.TrimSpace(normalizeShellCommandToken(args[i]))
		if arg == "" {
			continue
		}
		// -C <path> is chdir. The gate lowercases first, so the path would
		// otherwise be read as the subcommand. A key=value operand is config,
		// not a directory, and stays in place for the injection check.
		if value, skip, ok := gitLoweredCOperand(arg, args, i); ok && !strings.Contains(value, "=") {
			i += skip
			continue
		}
		if strings.HasPrefix(arg, "-") {
			continue
		}
		return strings.ToLower(arg), args[i+1:]
	}
	return "", nil
}

func codingInquiryGitSubcommandAllowed(args []string) bool {
	sub, rest := codingInquiryGitSubcommand(args)
	if sub == "" {
		return false
	}
	if gitArgsHaveUnsafeOption(args) || gitHasConfigInjectionOption(args) {
		return false
	}
	switch sub {
	case "ls-remote":
		// ls-remote is the one read-only subcommand here that takes a URL, and
		// a `helper::payload` URL (ext::, fd::) hands a command line to git's
		// transport layer, so it may only name an ordinary remote.
		for _, raw := range rest {
			if gitTransportHelperURL(strings.TrimSpace(normalizeShellCommandToken(raw))) {
				return false
			}
		}
		return true
	case "cat-file":
		// --filters runs smudge filters and --textconv runs the helper.
		// --text is --textconv here. --filter (no s) is a different option,
		// object filtering, the same kind of read as rev-list --filter.
		// A prefix of both is ambiguous and git rejects it.
		for _, raw := range rest {
			name := gitFlagName(strings.TrimSpace(normalizeShellCommandToken(raw)))
			if codingInquiryLongMatch(name, []string{"--filters", "--filter"}) == "--filters" ||
				codingInquiryLongExtends(name, "--textconv") {
				return false
			}
		}
		return true
	case "grep":
		// -O / --open-files-in-pager runs a pager. The gate has lowercased
		// the line, so that short flag is the same token as -o /
		// --only-matching. The short form stays closed. --open is still the
		// pager. --only-matching and --or do not extend that name.
		for _, raw := range rest {
			arg := strings.TrimSpace(normalizeShellCommandToken(raw))
			if strings.HasPrefix(arg, "-o") && !strings.HasPrefix(arg, "--") {
				return false
			}
			if codingInquiryLongExtends(gitFlagName(arg), "--open-files-in-pager") {
				return false
			}
		}
		return true
	}
	if gitReadOnlySubcommands[sub] {
		return true
	}
	// branch/tag/remote report state in their listing form but create, delete,
	// or rewrite refs as soon as they are given a target, so they are admitted
	// only while their arguments stay in listing form.  Anything we cannot
	// classify fails closed.
	switch sub {
	case "branch":
		return gitBranchListingOnly(rest)
	case "tag":
		return gitTagListingOnly(rest)
	case "remote":
		return gitRemoteListingOnly(rest)
	case "submodule":
		return gitSubmoduleStatusOnly(rest)
	case "config":
		return gitConfigReadOnly(rest)
	}
	return false
}

// gitSubmoduleStatusOnly admits `git submodule status` (with read-only flags)
// and rejects every other submodule action (init, update, add, foreach, sync, ...).
func gitSubmoduleStatusOnly(rest []string) bool {
	sawStatus := false
	afterDoubleDash := false
	for _, raw := range rest {
		arg := strings.TrimSpace(normalizeShellCommandToken(raw))
		if arg == "" {
			continue
		}
		if afterDoubleDash {
			continue
		}
		if arg == "--" {
			if !sawStatus {
				return false
			}
			afterDoubleDash = true
			continue
		}
		lower := strings.ToLower(arg)
		if !sawStatus {
			switch lower {
			case "-q", "--quiet":
				continue
			case "status":
				sawStatus = true
				continue
			default:
				return false
			}
		}
		if strings.HasPrefix(lower, "-") {
			switch lower {
			case "--cached", "--recursive", "-q", "--quiet":
				continue
			default:
				return false
			}
		}
	}
	return sawStatus
}

// gitConfigReadOnly admits read-only listing/lookup forms of `git config`
// (`--list`/`-l`, `--get`, `--get-all`, `--get-regexp`) and fails closed on
// writes, edits, unsets, or unrecognized flags.
func gitConfigReadOnly(rest []string) bool {
	sawReadAction := false
	expectValue := false
	for _, raw := range rest {
		arg := strings.TrimSpace(normalizeShellCommandToken(raw))
		if arg == "" {
			continue
		}
		if expectValue {
			expectValue = false
			continue
		}
		lower := strings.ToLower(arg)
		if lower == "--" {
			break
		}
		if !strings.HasPrefix(lower, "-") {
			continue
		}
		name := gitFlagName(lower)
		switch name {
		case "--list", "-l", "--get", "--get-all", "--get-regexp":
			sawReadAction = true
		case "--local", "--global", "--system", "--worktree",
			"--show-origin", "--show-scope", "--includes", "--no-includes",
			"--null", "-z", "--name-only", "--bool", "--int", "--bool-or-int",
			"--path", "--expiry-date", "--fixed-value":
		case "--file", "-f", "--blob", "--type", "--default":
			if !strings.Contains(lower, "=") {
				expectValue = true
			}
		default:
			return false
		}
	}
	return sawReadAction
}

// gitFlagName strips an inline `=value` so `--sort=x` matches `--sort`.
func gitFlagName(arg string) string {
	return strings.ToLower(strings.SplitN(arg, "=", 2)[0])
}

// gitArgsHaveUnsafeOption rejects options that turn an otherwise read-only git
// subcommand into a file write or a command execution.  `--output` writes a
// path without ever using a shell redirect, so the redirect guard cannot see
// it; `--upload-pack`/`--exec`/`--receive-pack` name a program for git to run;
// `--exec-path` moves the directory git resolves its helper programs from,
// including the `git-remote-*` transport helpers; and `--ext-diff` runs the
// external diff helper configured for the path. `--no-ext-diff` does not match.
//
// Git accepts a unique prefix, so `--ext-d` is `--ext-diff` and `--out=file`
// is `--output`. Spelled-out reads do not extend these names: --oneline,
// --exit-code, --encoding, --unified.
func gitArgsHaveUnsafeOption(args []string) bool {
	for _, raw := range args {
		arg := strings.TrimSpace(normalizeShellCommandToken(raw))
		if !strings.HasPrefix(arg, "-") {
			continue
		}
		if codingInquiryGitUnsafeLongOption(gitFlagName(arg)) {
			return true
		}
	}
	return false
}

// codingInquiryGitUnsafeLong are the long options matched by prefix in
// gitArgsHaveUnsafeOption.
var codingInquiryGitUnsafeLong = []string{
	"--output", "--upload-pack", "--exec", "--receive-pack", "--exec-path", "--ext-diff",
}

func codingInquiryGitUnsafeLongOption(name string) bool {
	if !strings.HasPrefix(name, "--") {
		return false
	}
	for _, full := range codingInquiryGitUnsafeLong {
		if codingInquiryLongExtends(name, full) {
			return true
		}
	}
	return false
}

// codingInquiryRgRunsCommand reports ripgrep's file preprocessor. --pre names
// a program. --pretty is a printer and --pre-glob is only a glob, so neither
// matches --pre or --pre=.
func codingInquiryRgRunsCommand(args []string) bool {
	for _, raw := range args {
		arg := strings.TrimSpace(normalizeShellCommandToken(raw))
		if arg == "" {
			continue
		}
		if arg == "--" {
			break
		}
		if arg == "--pre" || strings.HasPrefix(arg, "--pre=") {
			return true
		}
	}
	return false
}

// codingInquiryForcedPager reports ack/ag --pager, including --pager=COMMAND.
// --nopager is a different option and stays a print.
func codingInquiryForcedPager(args []string) bool {
	for _, raw := range args {
		arg := strings.TrimSpace(normalizeShellCommandToken(raw))
		if arg == "" {
			continue
		}
		if arg == "--" {
			break
		}
		// --pag is still --pager. --passthru and --nopager do not extend it.
		if codingInquiryLongExtends(codingInquiryLongName(arg), "--pager") {
			return true
		}
	}
	return false
}

// codingInquirySortReadOnly rejects GNU sort's file output. -o may be glued
// to the filename (-ofile) or clustered with other short flags (-ro). Letters
// before that o must themselves be sort short flags, so PowerShell
// -Property / -InputObject are not mistaken for -o.
func codingInquirySortReadOnly(args []string) bool {
	for _, raw := range args {
		arg := strings.TrimSpace(normalizeShellCommandToken(raw))
		if arg == "" {
			continue
		}
		if arg == "--" {
			break
		}
		name := codingInquiryLongName(arg)
		// --compress-program runs a program on spill files. --check does not
		// extend that name. Windows sort.exe writes with /O[UTPUT].
		if codingInquiryLongExtends(name, "--output") ||
			codingInquiryLongExtends(name, "--compress-program") ||
			codingInquirySortSlashOutput(arg) {
			return false
		}
		if codingInquirySortShortOutput(arg) {
			return false
		}
	}
	return true
}

func codingInquirySortShortOutput(arg string) bool {
	if len(arg) < 2 || !strings.HasPrefix(arg, "-") || strings.HasPrefix(arg, "--") {
		return false
	}
	body := arg[1:]
	o := strings.IndexByte(body, 'o')
	if o < 0 {
		return false
	}
	const shorts = "bcdfghikmnrstuvz"
	for _, r := range body[:o] {
		if !strings.ContainsRune(shorts, r) {
			return false
		}
	}
	return true
}

// codingInquirySortSlashOutput reports Windows sort.exe /O[UTPUT]. The
// filename may be a separate argument or glued on. A later slash means an
// absolute path to read, such as /opt/list.
func codingInquirySortSlashOutput(arg string) bool {
	if len(arg) < 2 || !strings.HasPrefix(arg, "/") || strings.Contains(arg[1:], "/") {
		return false
	}
	return arg[1] == 'o'
}

// codingInquiryTreeReadOnly rejects GNU tree's file output. -o may be glued
// to the filename. No other tree short flag starts with o.
func codingInquiryTreeReadOnly(args []string) bool {
	for _, raw := range args {
		arg := strings.TrimSpace(normalizeShellCommandToken(raw))
		if arg == "" {
			continue
		}
		if arg == "--" {
			break
		}
		if codingInquiryLongExtends(codingInquiryLongName(arg), "--output") {
			return false
		}
		if strings.HasPrefix(arg, "-o") && !strings.HasPrefix(arg, "--") {
			return false
		}
	}
	return true
}

// codingInquiryHostnameReadOnly allows the print forms only. The gate has
// already lowercased the line, so -F (set from a file) cannot be told apart
// from -f (print the FQDN) and both are refused.
func codingInquiryHostnameReadOnly(args []string) bool {
	for _, raw := range args {
		arg := strings.TrimSpace(normalizeShellCommandToken(raw))
		if arg == "" {
			continue
		}
		if arg == "--" || !strings.HasPrefix(arg, "-") {
			return false
		}
		if strings.HasPrefix(arg, "--") {
			switch codingInquiryLongMatch(codingInquiryLongName(arg), []string{
				"--alias", "--domain", "--fqdn", "--all-fqdns",
				"--ip-address", "--all-ip-addresses", "--short",
				"--yp", "--nis", "--verbose", "--help", "--version",
			}) {
			case "":
				return false
			default:
				continue
			}
		}
		body := arg[1:]
		if body == "" || strings.ContainsAny(body, "fb") {
			return false
		}
		// -i and -I both print addresses. They fold to the same short flag,
		// and neither sets the name.
		for _, r := range body {
			if !strings.ContainsRune("adisivy", r) {
				return false
			}
		}
	}
	return true
}

// gitHasConfigInjectionOption reports whether a git command carries a
// pre-subcommand `-c key=value` or `--config-env`. Both let a caller point git
// at an arbitrary pager, alias, or transport helper, which is command
// execution. The scan stops at the subcommand so that `git log -c`, where `-c`
// merely asks for a combined diff, stays available.
//
// The shell text reaching this gate has already been lowercased, so chdir
// `-C <path>` arrives as `-c`. Git config's operand always contains `=`.
// An operand without `=` is the directory and is not injection.
func gitHasConfigInjectionOption(args []string) bool {
	for i := 0; i < len(args); i++ {
		arg := strings.TrimSpace(normalizeShellCommandToken(args[i]))
		if arg == "" {
			continue
		}
		if value, skip, ok := gitLoweredCOperand(arg, args, i); ok {
			if strings.Contains(value, "=") {
				return true
			}
			i += skip
			continue
		}
		if !strings.HasPrefix(arg, "-") {
			return false
		}
		if gitFlagName(arg) == "--config-env" {
			return true
		}
	}
	return false
}

// gitLoweredCOperand matches pre-subcommand -C/-c after the gate has
// lowercased the line. skip is the extra operand argument to step over.
// The attached form (-Cpath or -ckey=value) keeps skip at 0 and returns the
// suffix. --config-env is not this option.
func gitLoweredCOperand(arg string, args []string, i int) (value string, skip int, ok bool) {
	if arg == "-c" {
		if i+1 < len(args) {
			return strings.TrimSpace(normalizeShellCommandToken(args[i+1])), 1, true
		}
		return "", 0, true
	}
	if strings.HasPrefix(arg, "-c") && !strings.HasPrefix(arg, "--") && len(arg) > 2 {
		return arg[2:], 0, true
	}
	return "", 0, false
}

// gitTransportHelperURL reports whether an argument is a `helper::payload`
// remote URL.  git runs `git-remote-<helper>` for these, and the built-in ext
// and fd helpers treat the payload as a command line.  Callers must only apply
// this to arguments that are remote URLs: an ordinary search pattern such as
// `std::vector` has the same shape.
func gitTransportHelperURL(arg string) bool {
	idx := strings.Index(arg, "::")
	if idx <= 0 {
		return false
	}
	for _, r := range arg[:idx] {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '+', r == '-', r == '.':
		default:
			return false
		}
	}
	return true
}

// gitRefFilterFlags select which refs to list.  They take a commit or pattern
// operand and force git into list mode, so a name following one of them is a
// filter argument rather than a ref being created.
var gitRefFilterFlags = map[string]bool{
	"--contains": true, "--no-contains": true,
	"--merged": true, "--no-merged": true, "--points-at": true,
}

// gitRefFormatValueFlags shape the listing output and take a separate operand
// that is never a ref name.
var gitRefFormatValueFlags = map[string]bool{"--sort": true, "--format": true}

// gitBranchDisplayFlags are safe on their own but do not put git into list
// mode, so they never license a positional argument.
var gitBranchDisplayFlags = map[string]bool{
	"-l": true, "-a": true, "--all": true, "-r": true, "--remotes": true,
	"-v": true, "-vv": true, "--verbose": true, "--show-current": true,
	"-i": true, "--ignore-case": true, "--color": true, "--no-color": true,
	"--column": true, "--no-column": true,
}

var gitTagDisplayFlags = map[string]bool{
	"-i": true, "--ignore-case": true, "--color": true, "--no-color": true,
	"--column": true, "--no-column": true,
}

// gitShortFlagCluster reports whether a single-dash token is a cluster of the
// listed safe short flags, so that `-av` is read as `-a -v`.  Digits pass so
// that git tag's `-n<num>` keeps working; they are never flags themselves.
func gitShortFlagCluster(arg string, safe string) bool {
	if len(arg) < 2 || !strings.HasPrefix(arg, "-") || strings.HasPrefix(arg, "--") || strings.Contains(arg, "=") {
		return false
	}
	for _, r := range arg[1:] {
		if r >= '0' && r <= '9' {
			continue
		}
		if !strings.ContainsRune(safe, r) {
			return false
		}
	}
	return true
}

// gitFlagConsumesNext reports whether the token after a value-taking flag is
// that flag's operand.  An inline `=value` carries its own operand, and these
// flags take an optional value, so a following flag is not consumed.
func gitFlagConsumesNext(arg string, rest []string) bool {
	if strings.Contains(arg, "=") || len(rest) == 0 {
		return false
	}
	next := strings.TrimSpace(normalizeShellCommandToken(rest[0]))
	return next != "" && !strings.HasPrefix(next, "-")
}

func gitBranchListingOnly(args []string) bool {
	listing := false
	for i := 0; i < len(args); i++ {
		arg := strings.TrimSpace(normalizeShellCommandToken(args[i]))
		if arg == "" {
			continue
		}
		if !strings.HasPrefix(arg, "-") {
			// In list mode this is a shell pattern; otherwise it names a branch
			// to create, rename, or reset.
			if !listing {
				return false
			}
			continue
		}
		flag := gitFlagName(arg)
		switch {
		case flag == "--list":
			listing = true
		case gitRefFilterFlags[flag]:
			listing = true
			if gitFlagConsumesNext(arg, args[i+1:]) {
				i++
			}
		case gitRefFormatValueFlags[flag]:
			if gitFlagConsumesNext(arg, args[i+1:]) {
				i++
			}
		case gitBranchDisplayFlags[flag], gitShortFlagCluster(arg, "arvil"):
			// `-l` deliberately stays here rather than entering list mode:
			// before git 2.19 it meant --create-reflog, so `git branch -l name`
			// could still create a branch.  None of the clustered short flags
			// enter list mode either, so `-av` cannot license a branch name.
		default:
			return false
		}
	}
	return true
}

func gitTagListingOnly(args []string) bool {
	listing := false
	for i := 0; i < len(args); i++ {
		arg := strings.TrimSpace(normalizeShellCommandToken(args[i]))
		if arg == "" {
			continue
		}
		if !strings.HasPrefix(arg, "-") {
			// In list mode this is a pattern; otherwise it names a tag to create.
			if !listing {
				return false
			}
			continue
		}
		flag := gitFlagName(arg)
		switch {
		case flag == "-l" || flag == "--list":
			listing = true
		case gitRefFilterFlags[flag]:
			listing = true
			if gitFlagConsumesNext(arg, args[i+1:]) {
				i++
			}
		case gitRefFormatValueFlags[flag]:
			if gitFlagConsumesNext(arg, args[i+1:]) {
				i++
			}
		case gitTagDisplayFlags[flag]:
		case gitShortFlagCluster(arg, "iln"):
			// -n[<num>] prints annotation lines and, like -l, only exists in
			// list mode, so either one licenses a trailing pattern.
			if strings.ContainsAny(arg, "ln") {
				listing = true
			}
		default:
			return false
		}
	}
	return true
}

func gitRemoteListingOnly(args []string) bool {
	mode := ""
	for _, raw := range args {
		arg := strings.TrimSpace(normalizeShellCommandToken(raw))
		if arg == "" {
			continue
		}
		if strings.HasPrefix(arg, "-") {
			switch gitFlagName(arg) {
			case "-v", "--verbose", "-n", "--all", "--push":
				continue
			default:
				return false
			}
		}
		if gitTransportHelperURL(arg) {
			return false
		}
		if mode == "" {
			switch strings.ToLower(arg) {
			case "show", "get-url":
				mode = strings.ToLower(arg)
				continue
			default:
				return false
			}
		}
		// A trailing remote name for `remote show` / `remote get-url`.
	}
	return true
}

func filterRemoteCodingInquiryTools(tools []map[string]interface{}) []map[string]interface{} {
	out := make([]map[string]interface{}, 0, len(tools))
	for _, tool := range tools {
		fn, _ := tool["function"].(map[string]interface{})
		name, _ := fn["name"].(string)
		if isRemoteCodingInquiryTool(name) {
			out = append(out, tool)
		}
	}
	return out
}

// filterRemoteCodingOperationalTools keeps run/build/demo turns focused on the
// existing remote project.  Unlike an inquiry, ssh_bash remains available to
// launch or build the artifact; unlike an implementation, no write, planning,
// or local-extension tool can expand the request into code changes.
func filterRemoteCodingOperationalTools(tools []map[string]interface{}) []map[string]interface{} {
	out := make([]map[string]interface{}, 0, len(tools))
	for _, tool := range tools {
		fn, _ := tool["function"].(map[string]interface{})
		name, _ := fn["name"].(string)
		switch strings.ToLower(strings.TrimSpace(name)) {
		case "ssh_read_file", "ssh_list_dir", "ssh_bash", "ssh_check_task", codeNavigationToolName,
			"coding_knowledge_search", "knowledge_search", "knowledge_image_search", "memory_search",
			"data_ontology_readiness", "data_ontology_search_terms", "data_ontology_get_term",
			"data_ontology_check_answerable", "data_ontology_ask":
			out = append(out, tool)
		}
	}
	return out
}

func isRemoteCodingOperationalTool(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "ssh_read_file", "ssh_list_dir", "ssh_bash", "ssh_check_task", codeNavigationToolName,
		"coding_knowledge_search", "knowledge_search", "knowledge_image_search", "memory_search",
		"data_ontology_readiness", "data_ontology_search_terms", "data_ontology_get_term",
		"data_ontology_check_answerable", "data_ontology_ask":
		return true
	default:
		return false
	}
}

// rejectCodingOperationalShellCommand protects the direct run/build path from
// quietly becoming a file-management or dependency-install workflow. Build
// tools and existing project scripts are intentionally allowed: their normal
// generated output is part of execution, while direct source/config writes
// remain implementation work and must be requested explicitly.
func rejectCodingOperationalShellCommand(command string) string {
	command = strings.TrimSpace(command)
	if command == "" {
		return "a run/build/demo shell command must not be empty"
	}
	if codingInquiryShellCommandHasOutputRedirect(command) {
		return "shell output redirection is unavailable for a run/build/demo request"
	}
	// A normal launch/build may use ordinary environment variables, but command
	// and process substitution hide a second command from the task classifier.
	// They belong to an explicit implementation request where the user can see
	// and approve the wider scope.
	if strings.Contains(command, "$(") || strings.Contains(command, "`") || strings.Contains(command, "<(") {
		return "shell command/process substitution is unavailable for a run/build/demo request"
	}
	// Reuse the shared parser for direct/quoted interpreter snippets. The normal
	// coding path may ask for approval for one of these; operational turns must
	// reject them outright so `python -c`, `node -e`, or `sh -c` cannot convert a
	// simple run request into a source-edit request.
	normalized := strings.ToLower(strings.Join(strings.Fields(command), " "))
	if hasDisallowedShellFileMutation(normalized) {
		return "source-changing shell commands are unavailable for a run/build/demo request"
	}
	_, segments := normalizeShellCommandSegments(command)
	if len(segments) == 0 {
		return "the shell command is unavailable for a run/build/demo request"
	}
	for _, segment := range segments {
		segment = stripVerificationCommandPrefixes(segment)
		if len(segment) == 0 {
			continue
		}
		cmd := commandNameBase(segment[0])
		args := segment[1:]
		switch cmd {
		case "rm", "rmdir", "del", "erase", "mv", "move", "cp", "copy", "mkdir", "md", "touch", "tee", "dd", "chmod", "chown", "install":
			return fmt.Sprintf("%s is unavailable for a run/build/demo request; ask for an implementation change instead", cmd)
		case "git":
			if !codingInquiryGitSubcommandAllowed(args) {
				sub, _ := codingInquiryGitSubcommand(args)
				if sub == "" {
					return "a git command needs a read-only subcommand for a run/build/demo request"
				}
				return fmt.Sprintf("git %s is not a read-only git subcommand, so a run/build/demo request does not run it without approval", sub)
			}
		case "sed", "perl":
			for _, arg := range args {
				if strings.EqualFold(strings.TrimSpace(arg), "-i") || strings.HasPrefix(strings.TrimSpace(arg), "-i") {
					return fmt.Sprintf("%s -i is unavailable for a run/build/demo request", cmd)
				}
			}
		case "npm", "pnpm", "yarn", "bun":
			if len(args) > 0 {
				switch strings.ToLower(strings.TrimSpace(args[0])) {
				case "install", "i", "add", "remove", "uninstall", "update":
					return fmt.Sprintf("%s %s is unavailable for a run/build/demo request", cmd, args[0])
				}
			}
		case "pip", "pip3":
			if len(args) > 0 && strings.EqualFold(strings.TrimSpace(args[0]), "install") {
				return fmt.Sprintf("%s install is unavailable for a run/build/demo request", cmd)
			}
		}
		if isOperationalSourceMutationCommand(cmd, args) {
			return fmt.Sprintf("%s is a source-generation or auto-fix command and is unavailable for a run/build/demo request", cmd)
		}
	}
	return ""
}

// isOperationalSourceMutationCommand covers known commands whose primary
// effect is rewriting tracked source/config. It complements the generic shell
// write guard; ordinary build output and running an existing application stay
// permitted. We intentionally do not try to infer effects of arbitrary app
// scripts: a request to run a program may legitimately write runtime data.
func isOperationalSourceMutationCommand(cmd string, args []string) bool {
	firstArg := ""
	for _, arg := range args {
		arg = strings.ToLower(strings.TrimSpace(normalizeShellCommandToken(arg)))
		if arg == "" || strings.HasPrefix(arg, "-") {
			continue
		}
		firstArg = arg
		break
	}
	switch strings.ToLower(cmd) {
	case "go":
		return firstArg == "generate" || (firstArg == "mod" && operationalArgsContain(args, "tidy", "edit", "init"))
	case "cargo":
		if firstArg == "fix" || firstArg == "fmt" {
			return true
		}
		for _, arg := range args {
			if strings.EqualFold(strings.TrimSpace(normalizeShellCommandToken(arg)), "--fix") {
				return true
			}
		}
	case "rustfmt", "gofmt", "dartfmt", "swiftformat":
		return true
	case "prettier":
		return operationalArgsContain(args, "--write", "-w")
	case "protoc", "buf", "codegen", "openapi-generator", "swagger-codegen":
		return true
	case "npx", "pnpx", "yarnx":
		return firstArg == "prisma" || firstArg == "openapi-generator" || firstArg == "swagger-codegen"
	case "python", "python3", "py":
		return firstArg == "manage.py" && operationalArgsContain(args, "makemigrations", "migrate")
	case "django-admin", "flask":
		return firstArg == "makemigrations" || firstArg == "migrate"
	case "alembic":
		return firstArg == "revision"
	case "rails":
		return firstArg == "generate" || firstArg == "g"
	case "dotnet":
		return firstArg == "ef" && operationalArgsContain(args, "migrations")
	}
	return false
}

func operationalArgsContain(args []string, values ...string) bool {
	for _, arg := range args {
		arg = strings.ToLower(strings.TrimSpace(normalizeShellCommandToken(arg)))
		for _, value := range values {
			if arg == value {
				return true
			}
		}
	}
	return false
}

// shouldEnableCodingTDD is retained for workflow compatibility. The request
// decision is already made before execution; red/green is therefore only used
// when a multi-step plan explicitly enables it elsewhere.
func shouldEnableCodingTDD(userText string, planned bool, taskCount int) bool {
	return false
}

// sentenceDotCount counts '.' that look like sentence terminators, not version
// numbers (e.g. "go 1.22") or single-char extensions.
func sentenceDotCount(text string) int {
	n := 0
	runes := []rune(text)
	for i, r := range runes {
		if r != '.' {
			continue
		}
		// Digit on either side — likely version / decimal.
		if i > 0 && i+1 < len(runes) {
			prev, next := runes[i-1], runes[i+1]
			if prev >= '0' && prev <= '9' && next >= '0' && next <= '9' {
				continue
			}
		}
		n++
	}
	return n
}

// codingWorkbenchContinueCue is a resume after a stopped coding plan.
// "继续" stays out of parseCodingExecRetryCommand because workflow document
// confirmation also owns that word; here it only resumes a plan that already
// started and still has steps that did not pass.
//
// The checklist in StepStatuses is that plan once the agent has published it.
// An exact token list treated "继续呀" as a new request. The single-task path
// then deleted the checklist and replaced the understanding with a generic
// restatement, so the next turn started over. A continue head with no new
// requirement is the same resume. Residual work ("继续完善界面") is not.
func codingWorkbenchContinueCue(userText string) bool {
	// A host session wave repeats the same session task after its round
	// budget ended. Its header is not a new request; the unfinished
	// checklist is the requirement.
	if isSessionRoundContinuation(userText) {
		return true
	}
	if semanticBareContinueQuery(userText) {
		return true
	}
	switch parseCodingExecRetryCommand(userText) {
	case codingExecRetryActionResume, codingExecRetryActionFailed:
		return true
	default:
		return codingContinueUtteranceHasNoNewRequirement(userText)
	}
}

// codingContinueUtteranceHasNoNewRequirement reports a continue act whose
// payload is only politeness, a discourse particle, or a name for the
// current task. "继续这个任务" is that continue. The unfinished checklist
// is the requirement. Anything left after the continue head, such as
// "继续完善界面", is a new request and must not resume.
func codingContinueUtteranceHasNoNewRequirement(userText string) bool {
	text := strings.ToLower(strings.TrimSpace(acpInnerUserRequest(userText)))
	text = strings.Trim(text, codingContinueTrimRunes)
	if text == "" {
		return false
	}
	text = peelCodingContinueFillers(text)
	for _, stem := range codingContinueStems {
		if !strings.HasPrefix(text, stem) {
			continue
		}
		rest := text[len(stem):]
		if codingContinueRemainderEmpty(rest) || codingContinueNamesCurrentTask(rest) {
			return true
		}
	}
	return false
}

// codingContinueNamesCurrentTask reports a tail that only points at the
// task or goal already on screen. It carries no new requirement.
// Trailing discourse particles use the same list as an empty remainder,
// so "继续这个任务吧" is still this task. "继续下载" stays a new request.
func codingContinueNamesCurrentTask(rest string) bool {
	rest = strings.Trim(rest, codingContinueTrimRunes)
	rest = peelCodingContinueFillers(rest)
	for _, particle := range []string{"一下子", "一下"} {
		if !strings.HasPrefix(rest, particle) {
			continue
		}
		rest = strings.Trim(strings.TrimPrefix(rest, particle), codingContinueTrimRunes)
		break
	}
	rest = peelCodingContinueTrailingParticles(rest)
	switch rest {
	case "这个任务", "這個任務", "该任务", "該任務", "当前任务", "當前任務",
		"这个目标", "這個目標", "该目标", "該目標", "当前目标", "當前目標",
		"这项任务", "這項任務", "手头的任务", "手上的任务", "手头任务", "手上任务",
		"this task", "the task", "this goal", "the goal", "current task", "the current task":
		return true
	default:
		return false
	}
}

// Longest first, so "继续执行" is the head of "继续执行呀" and is not split
// into "继续" plus a leftover requirement "执行".
var codingContinueStems = []string{
	"继续远程编码", "繼續遠程編碼", "继续远端编码", "繼續遠端編碼",
	"继续执行", "繼續執行", "继续编码", "繼續編碼", "继续任务", "繼續任務",
	"继续做", "繼續做", "接着做", "接著做",
	"continue execution", "continue coding", "resume coding", "keep going",
	"继续", "繼續", "接着", "接著", "continue",
}

const codingContinueTrimRunes = "。.!！?？~～、,，;；:：\"'“”‘’…⋯ \t"

// Leading fillers carry no requirement. Longest first so "那么" is not peeled
// down to "么".
var codingContinueFillers = []string{
	"那么", "那麼", "那就", "请你", "請你", "麻烦你", "麻煩你",
	"帮我", "幫我", "麻烦", "麻煩", "请", "請", "你就", "您", "你", "再", "那",
}

func peelCodingContinueFillers(text string) string {
	for i := 0; i < 4; i++ {
		trimmed := strings.Trim(text, codingContinueTrimRunes)
		next := trimmed
		for _, filler := range codingContinueFillers {
			if strings.HasPrefix(next, filler) {
				next = strings.Trim(strings.TrimPrefix(next, filler), codingContinueTrimRunes)
				break
			}
		}
		if next == trimmed {
			return trimmed
		}
		text = next
	}
	return strings.Trim(text, codingContinueTrimRunes)
}

// codingContinueParticles are discourse particles. They are matched only as a
// trailing suffix, so "下载" does not lose its "下" and "完善" stays a request.
var codingContinueParticles = []string{
	"一下子", "一下", "please", "thanks",
	"呀", "啊", "吧", "呢", "了", "哦", "喔", "噢", "哈", "嘛", "呐", "哇", "哟", "呦", "嘞", "咯",
	"做", "干", "幹", "下",
}

func codingContinueRemainderEmpty(rest string) bool {
	return peelCodingContinueTrailingParticles(rest) == ""
}

// peelCodingContinueTrailingParticles removes discourse particles from the
// end of a continue tail. Longest match wins, so "一下" goes before "下".
// A leftover such as "载" from "下载" is not a task name.
func peelCodingContinueTrailingParticles(rest string) string {
	rest = strings.Trim(rest, codingContinueTrimRunes)
	for rest != "" {
		stripped := false
		for _, particle := range codingContinueParticles {
			if !strings.HasSuffix(rest, particle) {
				continue
			}
			rest = strings.Trim(strings.TrimSuffix(rest, particle), codingContinueTrimRunes)
			stripped = true
			break
		}
		if !stripped {
			return rest
		}
	}
	return ""
}

func codingPlanStepWasStarted(status string) bool {
	switch strings.TrimSpace(status) {
	case codingStepPassed, codingStepFailed, codingStepVerifyFail, codingStepSkipped, codingStepRunning, codingStepPaused, codingStepInterrupted, mcpStepWaiting, mcpStatusNeedsConfirmation:
		return true
	default:
		return false
	}
}

func codingPlanStepNeedsResume(status string) bool {
	return strings.TrimSpace(status) != codingStepPassed
}

// codingPlanStepIsReviewHandoff is a child-result review, not a step 继续 can
// rerun. The stored row is waiting_review after the plan step is recorded. A
// row mirrored from the runner status is only skipped, and the handoff
// sentence is what still identifies it.
func codingPlanStepIsReviewHandoff(st codingWorkbenchStepStatus) bool {
	status := strings.TrimSpace(st.Status)
	// A passed or failed row keeps that result. Leftover handoff text in
	// its note is not a second review, and it must not hide the failure.
	if status == mcpStepWaiting {
		return true
	}
	if status != codingStepSkipped && status != "" {
		return false
	}
	return mcpSkipIsReviewHandoff(st.Summary)
}

// codingReviewHoldSteps is the checklist 继续 reports when it does not start
// another executor. The child already admitted stays on the step, including a
// bounded result recorded on an earlier round.
func codingReviewHoldSteps(steps []codingWorkbenchStepStatus, known []v2.ChildTaskView) []CodingStepOutcome {
	snap := codingWorkbenchStepsSnapshot(steps)
	byID := make(map[string]v2.ChildTaskView, len(known))
	for _, child := range known {
		if id := strings.TrimSpace(child.TaskID); id != "" {
			byID[id] = child
		}
	}
	out := make([]CodingStepOutcome, 0, len(snap))
	for _, st := range snap {
		if st.Index <= 0 && strings.TrimSpace(st.Title) == "" && strings.TrimSpace(st.Status) == "" {
			continue
		}
		id := ""
		if st.Index > 0 {
			id = fmt.Sprintf("T%d", st.Index)
		}
		var children []v2.ChildTaskView
		if childID := strings.TrimSpace(st.ChildTaskID); childID != "" {
			if child, ok := byID[childID]; ok {
				children = []v2.ChildTaskView{child}
			} else {
				children = []v2.ChildTaskView{{TaskID: childID}}
			}
		}
		out = append(out, CodingStepOutcome{
			ID:       id,
			Title:    st.Title,
			Status:   st.Status,
			Error:    st.Summary,
			Children: children,
		})
	}
	return out
}

func (h *IMMessageHandler) codingChildReviewHoldResponse(userID string) *IMAgentResponse {
	mem := stickyCodingWorkbenchMemory{}
	if h != nil {
		mem = h.getStickyCodingWorkbenchMemory(userID)
	}
	var known []v2.ChildTaskView
	if h != nil && h.app != nil {
		known = h.app.mcpKnownChildren(projectPathFromSessionOwnerID(userID))
	}
	return &IMAgentResponse{
		Text:        mcpReviewHandoffErrorText,
		CodingSteps: codingReviewHoldSteps(codingDisplayedRoundSteps(mem.StepStatuses, mem.DisplayedStepRound), known),
	}
}

// codingResumeKeptOutcomes is the checklist a resumed round reports.
// The round only executed the steps 继续 was allowed to rerun. A new MCP
// run starts empty, so finishing with only that subset marks the task
// complete while the review handoff is still open. Passed rows stay on the
// earlier round. The handoff, the skips waiting on it, and any other
// unfinished row this round did not run stay on this result.
func codingResumeKeptOutcomes(executed []v2.TaskRunResult, steps []codingWorkbenchStepStatus, known []v2.ChildTaskView) []CodingStepOutcome {
	out := codingStepsFromResults(executed)
	have := make(map[string]bool, len(out))
	for _, step := range out {
		if id := strings.TrimSpace(step.ID); id != "" {
			have[id] = true
		}
	}
	for _, step := range codingReviewHoldSteps(steps, known) {
		id := strings.TrimSpace(step.ID)
		if id == "" || have[id] {
			continue
		}
		if !codingResumeStepStillBlocks(step) {
			continue
		}
		out = append(out, step)
		have[id] = true
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func codingResumeStepStillBlocks(step CodingStepOutcome) bool {
	if codingPlanStepIsReviewHandoff(codingWorkbenchStepStatus{Status: step.Status, Summary: step.Error}) {
		return true
	}
	if mcpSkipWaitsOnPrior(step.Error) {
		return true
	}
	switch strings.TrimSpace(step.Status) {
	case codingStepFailed, codingStepVerifyFail, mcpStepUnfinished, codingStepRunning:
		return true
	default:
		return false
	}
}

func (h *IMMessageHandler) setCodingResumeStepOutcomes(resp *IMAgentResponse, resume bool, reported []v2.TaskRunResult, steps []codingWorkbenchStepStatus, userID string) {
	if resp == nil {
		return
	}
	if !resume {
		setCodingStepOutcomes(resp, reported)
		return
	}
	var known []v2.ChildTaskView
	if h != nil && h.app != nil {
		known = h.app.mcpKnownChildren(projectPathFromSessionOwnerID(userID))
	}
	resp.CodingSteps = codingResumeKeptOutcomes(reported, steps, known)
}

// codingWorkbenchShouldResumeIncompletePlan reports whether this utterance
// should re-enter the current plan instead of planning a new turn.
func codingWorkbenchShouldResumeIncompletePlan(userText string, mem stickyCodingWorkbenchMemory) bool {
	_, ok := selectIncompleteCodingPlanTasks(userText, mem)
	return ok
}

// selectIncompleteCodingPlanTasks returns the not-yet-passed steps of a plan
// that has already started. An untouched pending approval and a fully passed
// plan are left alone.
func selectIncompleteCodingPlanTasks(userText string, mem stickyCodingWorkbenchMemory) ([]*v2.TaskItem, bool) {
	if mem.SkipNextPlan || !codingWorkbenchContinueCue(userText) {
		return nil, false
	}
	if len(mem.StepStatuses) == 0 {
		return nil, false
	}
	// PlanRunStarted survives the pending rewrite in reopen. Without it, a
	// continue that stops before the runner marks a step running looks like
	// an approval that never started, and the next continue deletes the list.
	started := mem.PlanRunStarted
	handoffOpen := false
	for _, st := range mem.StepStatuses {
		if codingPlanStepWasStarted(st.Status) {
			started = true
		}
		if codingPlanStepIsReviewHandoff(st) {
			handoffOpen = true
		}
	}
	incomplete := make(map[int]codingWorkbenchStepStatus)
	for _, st := range mem.StepStatuses {
		// The review command is the only resume for a child handoff.
		// Reopening that row to pending lets a later pass mark the task
		// complete while the child result is still unreviewed.
		if codingPlanStepIsReviewHandoff(st) || !codingPlanStepNeedsResume(st.Status) {
			continue
		}
		// A dependency skip behind the review stays skipped. A dependency
		// skip behind a real failure is still part of that retry.
		if handoffOpen && mcpSkipWaitsOnPrior(st.Summary) {
			continue
		}
		incomplete[st.Index] = st
	}
	if !started || (len(incomplete) == 0 && !handoffOpen) {
		return nil, false
	}
	if len(incomplete) == 0 {
		return nil, true
	}
	parsed := parseCodingWorkbenchPlan(mem.ExecutionPlan)
	byIndex := make(map[int]*v2.TaskItem, len(parsed))
	var ordered []*v2.TaskItem
	for _, task := range parsed {
		if task == nil || task.Index <= 0 {
			continue
		}
		byIndex[task.Index] = task
		ordered = append(ordered, task)
	}
	var selected []*v2.TaskItem
	if len(ordered) > 0 {
		for _, task := range ordered {
			if _, need := incomplete[task.Index]; need {
				selected = append(selected, task)
			}
		}
		for _, st := range mem.StepStatuses {
			if _, need := incomplete[st.Index]; !need {
				continue
			}
			if _, found := byIndex[st.Index]; found {
				continue
			}
			selected = append(selected, taskFromCodingStepStatus(st))
		}
	} else {
		for _, st := range mem.StepStatuses {
			if _, need := incomplete[st.Index]; need {
				selected = append(selected, taskFromCodingStepStatus(st))
			}
		}
	}
	if len(selected) == 0 {
		return nil, false
	}
	sort.SliceStable(selected, func(i, j int) bool {
		if selected[i] == nil || selected[j] == nil {
			return selected[i] != nil
		}
		return selected[i].Index < selected[j].Index
	})
	return codingPlanTasksForResume(selected), true
}

// codingPlanSelectNamedSteps returns only the named failed or unfinished
// steps. Passed steps stay as they are and are not part of the next run.
func codingPlanSelectNamedSteps(mem stickyCodingWorkbenchMemory, rawIDs []string) ([]*v2.TaskItem, error) {
	ids, err := mcpNormalizeStepIDs(rawIDs)
	if err != nil {
		return nil, err
	}
	if len(mem.StepStatuses) == 0 {
		return nil, fmt.Errorf("还没有可续跑的编码检查点")
	}
	byIndex := make(map[int]codingWorkbenchStepStatus, len(mem.StepStatuses))
	open := false
	for _, st := range mem.StepStatuses {
		if st.Index > 0 {
			byIndex[st.Index] = st
		}
		if mcpClassifyOpen(st.Status, st.Summary) {
			open = true
		}
	}
	selected := make([]*v2.TaskItem, 0, len(ids))
	for _, id := range ids {
		n, _, ok := parseCodingStepID(id)
		if !ok {
			return nil, fmt.Errorf("步骤编号无法识别：%s", id)
		}
		st, found := byIndex[n]
		if !found {
			return nil, fmt.Errorf("没有步骤 %s", id)
		}
		classified, retryable := mcpNamedStepRetryable(st.Status, st.Summary, open)
		if classified == mcpStepPassed {
			return nil, fmt.Errorf("%s 已经通过，不会重跑", id)
		}
		if !retryable {
			return nil, fmt.Errorf("%s 不能单独重试", id)
		}
		selected = append(selected, taskFromCodingStepStatus(st))
	}
	if len(selected) == 0 {
		return nil, fmt.Errorf("要指定要重试的步骤")
	}
	return codingPlanTasksForResume(selected), nil
}

func taskFromCodingStepStatus(st codingWorkbenchStepStatus) *v2.TaskItem {
	title := strings.TrimSpace(st.Title)
	if title == "" {
		title = fmt.Sprintf("T%d", st.Index)
	}
	// Summary is the last failure or skip note. It is not the step brief;
	// putting "insufficient credits" into the description makes the next
	// run treat the billing error as the work.
	return &v2.TaskItem{Index: st.Index, Title: title, Description: title}
}

// codingPlanTasksForResume keeps dependencies that are also being re-run and
// drops dependencies that already passed. Those passed steps are not in this
// subset, so leaving the edge in place would make TaskRunner skip the step.
func codingPlanTasksForResume(tasks []*v2.TaskItem) []*v2.TaskItem {
	out := cloneV2TaskItems(tasks)
	present := make(map[int]bool, len(out))
	for _, task := range out {
		if task != nil && task.Index > 0 {
			present[task.Index] = true
		}
	}
	for _, task := range out {
		if task == nil || len(task.DependsOn) == 0 {
			continue
		}
		kept := make([]int, 0, len(task.DependsOn))
		for _, dep := range task.DependsOn {
			if present[dep] {
				kept = append(kept, dep)
			}
		}
		task.DependsOn = kept
	}
	return out
}

func (h *IMMessageHandler) reopenIncompleteCodingPlanSteps(userID string, mem stickyCodingWorkbenchMemory, execute []*v2.TaskItem) {
	if h == nil || len(execute) == 0 {
		return
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return
	}
	want := make(map[int]struct{}, len(execute))
	for _, task := range execute {
		if task != nil && task.Index > 0 {
			want[task.Index] = struct{}{}
		}
	}
	h.updateStickyCodingWorkbenchMemory(userID, func(stored *stickyCodingWorkbenchMemory) {
		if len(stored.StepStatuses) == 0 && len(mem.StepStatuses) > 0 {
			stored.StepStatuses = append([]codingWorkbenchStepStatus(nil), mem.StepStatuses...)
		}
		if strings.TrimSpace(stored.ExecutionPlan) == "" && strings.TrimSpace(mem.ExecutionPlan) != "" {
			stored.ExecutionPlan = mem.ExecutionPlan
		}
		// This reopen is itself the evidence the checklist already ran.
		stored.PlanRunStarted = true
		if codingGenericContinueRestatement(stored.RequirementRestatement) {
			stored.RequirementRestatement = truncateRunesForSubAgent(strings.TrimSpace(mem.RequirementRestatement), 400)
		}
		now := time.Now().Unix()
		for i := range stored.StepStatuses {
			if _, ok := want[stored.StepStatuses[i].Index]; !ok {
				continue
			}
			stored.StepStatuses[i].Status = codingStepPending
			stored.StepStatuses[i].Summary = ""
			stored.StepStatuses[i].VerifyCmd = ""
			stored.StepStatuses[i].VerifyOK = nil
			stored.StepStatuses[i].UpdatedUnix = now
			stored.StepStatuses[i].Round = stored.DisplayedStepRound
		}
	})
	h.clearCodingPlanPaused(userID)
	h.emitCodingWorkbenchStepsUpdate(userID)
}

// codingPlanOutlineForPrompt is the full plan shown inside a resumed step.
// Execution may only include the unfinished tail, but the prompt still needs
// the original T index and plan length.
func codingPlanOutlineForPrompt(mem stickyCodingWorkbenchMemory, execute []*v2.TaskItem) (outline []*v2.TaskItem, total int) {
	parsed := parseCodingWorkbenchPlan(mem.ExecutionPlan)
	byIndex := make(map[int]*v2.TaskItem, len(parsed))
	for _, task := range parsed {
		if task != nil && task.Index > 0 {
			byIndex[task.Index] = task
		}
	}
	// Statuses are the checklist the user still sees. Parsed steps supply
	// the original brief when the heading survived; a truncated plan must
	// not drop the earlier titles from the resumed prompt.
	if len(mem.StepStatuses) > 0 {
		outline = make([]*v2.TaskItem, 0, len(mem.StepStatuses))
		seen := make(map[int]bool, len(mem.StepStatuses))
		for _, st := range mem.StepStatuses {
			seen[st.Index] = true
			if task, ok := byIndex[st.Index]; ok {
				outline = append(outline, task)
				continue
			}
			outline = append(outline, taskFromCodingStepStatus(st))
		}
		for _, task := range parsed {
			if task == nil || seen[task.Index] {
				continue
			}
			outline = append(outline, task)
		}
	} else if len(parsed) > 0 {
		outline = parsed
	} else {
		outline = execute
	}
	sort.SliceStable(outline, func(i, j int) bool {
		if outline[i] == nil || outline[j] == nil {
			return outline[i] != nil
		}
		return outline[i].Index < outline[j].Index
	})
	outline = codingPlanOutlineMarkPassed(outline, mem.StepStatuses)
	total = len(outline)
	if total < 1 {
		total = 1
	}
	return outline, total
}

// codingPlanOutlineMarkPassed labels steps that already passed. The resumed
// prompt lists the whole checklist; without this mark the model redoes them.
func codingPlanOutlineMarkPassed(outline []*v2.TaskItem, statuses []codingWorkbenchStepStatus) []*v2.TaskItem {
	if len(outline) == 0 || len(statuses) == 0 {
		return outline
	}
	passed := make(map[int]bool, len(statuses))
	for _, st := range statuses {
		if st.Index > 0 && strings.TrimSpace(st.Status) == codingStepPassed {
			passed[st.Index] = true
		}
	}
	if len(passed) == 0 {
		return outline
	}
	for i, task := range outline {
		if task == nil || !passed[task.Index] {
			continue
		}
		clone := *task
		title := strings.TrimSpace(clone.Title)
		if title == "" {
			title = fmt.Sprintf("T%d", clone.Index)
		}
		if !strings.Contains(title, "already done") {
			clone.Title = title + " (already done)"
		}
		outline[i] = &clone
	}
	return outline
}

// codingPlanReportedStepTotal is the plan length shown after a turn.
// A resume executes only the unfinished tail, but the checklist is still
// the original plan.
func codingPlanReportedStepTotal(planned bool, executing, recorded int) int {
	if planned && recorded > executing {
		return recorded
	}
	if executing > 0 {
		return executing
	}
	if recorded > 0 {
		return recorded
	}
	return 0
}

// codingPlanResumeStopNote replaces the previous step's own summary on a
// resume. That summary often says the project is already finished, or it
// repeats the credit error. Either one makes the next step no-op or spend
// another large prompt on text that is not the task.
func codingPlanResumeStopNote() string {
	return "The previous plan step stopped before the plan finished. Execute the current unfinished step. Ignore any earlier claim that the whole project is already done."
}

// codingPlanResumePromptMemory is a prompt-only copy. The stored plan and the
// last failure summary stay on disk; this copy just keeps them out of the
// next step's context because the step outline already carries the checklist.
func codingPlanResumePromptMemory(mem stickyCodingWorkbenchMemory) stickyCodingWorkbenchMemory {
	mem.ExecutionPlan = ""
	mem.LastSummary = codingPlanResumeStopNote()
	plan := strings.TrimSpace(mem.SessionPlan)
	rest := strings.TrimSpace(mem.RequirementRestatement)
	last := strings.TrimSpace(mem.LastUserText)
	// "继续" is how this turn was started. Leaving it as the previous request
	// makes the step look like a new one-line ask.
	if codingWorkbenchContinueCue(last) {
		mem.LastUserText = ""
		last = ""
	}
	// The short-follow-up restatement says "only the change you just named"
	// and that change is the word 继续. Drop it so the unfinished step runs.
	if codingGenericContinueRestatement(rest) {
		mem.RequirementRestatement = ""
		rest = ""
	}
	// Session plan is already the goal line. Repeating it as the restatement
	// and the previous request spends credits without adding a step brief.
	if plan != "" && rest == plan {
		mem.RequirementRestatement = ""
	}
	if plan != "" && last == plan {
		mem.LastUserText = ""
	}
	return mem
}

// codingGenericContinueRestatement is the host paraphrase of a short
// follow-up. It names no requirement. Using it as the resume goal makes the
// next step re-derive the work.
func codingGenericContinueRestatement(text string) bool {
	return strings.Contains(strings.TrimSpace(text), "上继续你这次提出的改动")
}

// codingPlanResumeGoal is the original request, not the word "继续".
func codingPlanResumeGoal(userText string, mem stickyCodingWorkbenchMemory) string {
	for _, candidate := range []string{mem.SessionPlan, mem.RequirementRestatement, mem.LastUserText} {
		candidate = strings.TrimSpace(candidate)
		if candidate == "" || codingWorkbenchContinueCue(candidate) || codingGenericContinueRestatement(candidate) {
			continue
		}
		// A stored stand-in still says the plan has not been approved.
		// Resume runs the work that sentence named.
		if understood := codingExecutionUnderstanding(candidate); understood != "" {
			candidate = understood
		} else if codingPlanBeatWords(candidate) || strings.Contains(candidate, "确认前不改文件") {
			continue
		}
		return candidate
	}
	return strings.TrimSpace(userText)
}

// codingPlanResumeUnderstanding replaces the host paraphrase of a bare
// continue. That sentence names no requirement, and the checklist UI shows
// it as 需求理解. The original goal takes its place. Clear it when no goal
// survived. A specific restatement is left as stored.
func codingPlanResumeUnderstanding(userText string, mem stickyCodingWorkbenchMemory) (text string, replace bool) {
	if !codingGenericContinueRestatement(mem.RequirementRestatement) {
		return "", false
	}
	goal := strings.TrimSpace(codingPlanResumeGoal(userText, mem))
	if goal == "" || goal == strings.TrimSpace(userText) || codingWorkbenchContinueCue(goal) || codingGenericContinueRestatement(goal) {
		return "", true
	}
	return goal, true
}

// codingChecklistResumePlanMarkdown records an agent checklist as the
// orchestrator plan. StepStatuses alone are not owned: the next todo_write
// is allowed to replace them, so a continue that just restored the list
// loses it again inside the resumed turn. A checklist shorter than the
// multi-step minimum stays a single task and may still mirror inner todos.
// Titles that are only the todo id are not briefs. applyTodoWrite stores a
// missing brief as that id, and owning those rows would block the todo_write
// that replaces "1" with the real steps.
func codingChecklistResumePlanMarkdown(userText string, mem stickyCodingWorkbenchMemory) string {
	if strings.TrimSpace(mem.ExecutionPlan) != "" || len(mem.StepStatuses) < codingWorkbenchPlanMinTasks {
		return ""
	}
	steps := append([]codingWorkbenchStepStatus(nil), mem.StepStatuses...)
	sort.SliceStable(steps, func(i, j int) bool { return steps[i].Index < steps[j].Index })
	tasks := make([]*v2.TaskItem, 0, len(steps))
	real := 0
	for _, st := range steps {
		title := strings.TrimSpace(st.Title)
		if st.Index <= 0 || title == "" {
			continue
		}
		if !codingStepTitleIsIdentityToken(title, st.Index) {
			real++
		}
		tasks = append(tasks, taskFromCodingStepStatus(st))
	}
	if real < codingWorkbenchPlanMinTasks {
		return ""
	}
	return formatCodingWorkbenchPlanMarkdown(codingPlanResumeGoal(userText, mem), tasks)
}

// codingStepTitleIsIdentityToken reports a checklist title that is only the
// todo id. A missing brief is stored as that id: the 1-based row, a T-label,
// or a numeric id that no longer matches the row after a merge.
func codingStepTitleIsIdentityToken(title string, index int) bool {
	title = strings.TrimSpace(title)
	if title == "" {
		return true
	}
	if index > 0 {
		n := strconv.Itoa(index)
		if title == n || strings.EqualFold(title, "T"+n) {
			return true
		}
	}
	body := title
	if len(body) > 1 && (body[0] == 'T' || body[0] == 't') {
		body = body[1:]
	}
	if body == "" {
		return false
	}
	for _, r := range body {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// Digit / T-numbered steps only. Bare markdown bullets (- item) are NOT counted — they appear in ordinary "fix: - a - b" lists and would false-trigger multi-step plans.
var numberedStepLineRe = regexp.MustCompile(`(?m)^\s*(?:\d+[\.\)]|[Tt]\d+\s*[:：])\s+\S+`)

func numberedStepCount(text string) int {
	return len(numberedStepLineRe.FindAllString(text, -1))
}

func codingChecklistStepClosed(status string) bool {
	switch strings.TrimSpace(status) {
	case codingStepPassed, codingStepSkipped:
		return true
	default:
		return false
	}
}

func codingChecklistStepActive(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case codingStepRunning, "in_progress", "started", "active":
		return true
	default:
		return false
	}
}

// rewindCodingChecklistCursor moves a running mark that sits after an earlier
// unfinished step back onto that first unfinished step. Continue after an
// interrupt must not resume from the middle of the list. A checklist that
// already starts at the first open step is left as stored.
func rewindCodingChecklistCursor(steps []codingWorkbenchStepStatus) ([]codingWorkbenchStepStatus, bool) {
	if len(steps) == 0 {
		return steps, false
	}
	ordered := append([]codingWorkbenchStepStatus(nil), steps...)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].Index < ordered[j].Index })
	first := -1
	for i, st := range ordered {
		if st.Index <= 0 || codingChecklistStepClosed(st.Status) {
			continue
		}
		first = i
		break
	}
	if first < 0 {
		return steps, false
	}
	later := false
	for i := first + 1; i < len(ordered); i++ {
		if codingChecklistStepActive(ordered[i].Status) {
			later = true
			break
		}
	}
	if !later {
		return steps, false
	}
	now := time.Now().Unix()
	for i := first + 1; i < len(ordered); i++ {
		if !codingChecklistStepActive(ordered[i].Status) {
			continue
		}
		ordered[i].Status = codingStepPending
		ordered[i].UpdatedUnix = now
	}
	if !codingChecklistStepActive(ordered[first].Status) {
		ordered[first].Status = codingStepRunning
		ordered[first].UpdatedUnix = now
	}
	return ordered, true
}

// rewindInterruptedCodingChecklist applies rewindCodingChecklistCursor to the
// sticky checklist. The caller emits the steps snapshot after other plan
// clears, so this does not emit by itself.
func (h *IMMessageHandler) rewindInterruptedCodingChecklist(userID string) bool {
	if h == nil {
		return false
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return false
	}
	changed := false
	h.updateStickyCodingWorkbenchMemory(userID, func(mem *stickyCodingWorkbenchMemory) {
		next, ok := rewindCodingChecklistCursor(mem.StepStatuses)
		if !ok {
			return
		}
		mem.StepStatuses = next
		changed = true
	})
	return changed
}

// insertCodingChecklistResumeNote places the rewind note after the opening
// [系统续接] line. The marker has to stay at the start: goalContinuationSource
// only treats the description as the phase contract when it begins with that
// marker. The panel title is the objective, so it is not a fallback contract.
func insertCodingChecklistResumeNote(description, note string) string {
	description = strings.TrimSpace(description)
	note = strings.TrimSpace(note)
	if note == "" {
		return description
	}
	if description == "" {
		return note
	}
	if !isGoalSystemContinuation(description) {
		return note + "\n\n" + description
	}
	if i := strings.IndexByte(description, '\n'); i >= 0 {
		rest := strings.TrimLeft(description[i+1:], "\n")
		return description[:i] + "\n\n" + note + "\n\n" + rest
	}
	return description + "\n\n" + note
}

// codingChecklistResumeNote names the first unfinished checklist row after a
// rewind. It does not repeat a later row's error: that text is what pulled
// the agent back into the skipped step. Empty when no step is still open.
func codingChecklistResumeNote(steps []codingWorkbenchStepStatus) string {
	if len(steps) < 2 {
		return ""
	}
	ordered := append([]codingWorkbenchStepStatus(nil), steps...)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].Index < ordered[j].Index })
	first := -1
	for i, st := range ordered {
		if st.Index <= 0 || codingChecklistStepClosed(st.Status) {
			continue
		}
		first = i
		break
	}
	// The caller only asks after a rewind. A list that has not passed
	// anything yet still has a first unfinished step to name.
	if first < 0 {
		return ""
	}
	title := strings.TrimSpace(ordered[first].Title)
	if title == "" {
		title = fmt.Sprintf("T%d", ordered[first].Index)
	}
	var b strings.Builder
	b.WriteString("【续跑】上次执行在中途停下。从第一项未完成的步骤继续，不要跳到后面，也不要重做已完成项。\n")
	fmt.Fprintf(&b, "从 T%d 开始：%s", ordered[first].Index, title)
	if summary := strings.TrimSpace(ordered[first].Summary); summary != "" {
		fmt.Fprintf(&b, "\nT%d 记录：%s", ordered[first].Index, truncateRunesForSubAgent(summary, 180))
	}
	return b.String()
}

// resolveCodingWorkbenchTasks returns the TaskItems to run for a pure-coding turn.
// Complex requests may be expanded into an ordered multi-step plan via LLM.
// Simple requests stay a single task. Planner failures fall back to single-task.
func (h *IMMessageHandler) resolveCodingWorkbenchTasks(
	userID, userText, projectPath string,
	sessionMem stickyCodingWorkbenchMemory,
	onProgress func(string),
	onToken func(string),
) (tasks []*v2.TaskItem, planMarkdown string, planned bool) {
	return h.resolveCodingWorkbenchTasksWithDecision(
		userID,
		userText,
		projectPath,
		sessionMem,
		h.resolveCodingRequestDecision(userID, userText),
		onProgress,
		onToken,
	)
}

// newCodingUserTaskItem is the single constructor for a one-step task built
// from a raw user turn. The Description keeps the full turn (attachment paths
// included) for the coding prompt; the Title is a bounded label derived from
// the user-authored instruction only, so host attachment paths can never be
// cut into a broken path by the title budget.
func newCodingUserTaskItem(index int, raw string) *v2.TaskItem {
	raw = strings.TrimSpace(raw)
	return &v2.TaskItem{
		Index:       index,
		Title:       codingTaskItemTitle(raw),
		Description: raw,
	}
}

// resolveCodingWorkbenchTasksWithDecision plans a request using the decision
// made by its root runner. Keeping the decision as an input is important: the
// planner and the subagent must act on the same interpretation of a turn.
func (h *IMMessageHandler) resolveCodingWorkbenchTasksWithDecision(
	userID, userText, projectPath string,
	sessionMem stickyCodingWorkbenchMemory,
	decision codingRequestDecision,
	onProgress func(string),
	onToken func(string),
) (tasks []*v2.TaskItem, planMarkdown string, planned bool) {
	userText = strings.TrimSpace(userText)
	// Take the directed ids before an empty turn becomes "执行编程任务".
	// Only the retry command owns those ids. Any other resolve must leave them.
	if ids := h.takeDirectedRetryForCommand(userID, userText); len(ids) > 0 {
		selected, selErr := codingPlanSelectNamedSteps(sessionMem, ids)
		if selErr != nil {
			h.noteCodingExecRetryError(userID, selErr.Error())
			return nil, "", false
		}
		log.Printf("[coding-plan] directed step resume user=%s steps=%d", userID, len(selected))
		h.reopenIncompleteCodingPlanSteps(userID, sessionMem, selected)
		if onProgress != nil {
			onProgress(fmt.Sprintf("继续指定步骤：%d 步", len(selected)))
		}
		return selected, strings.TrimSpace(sessionMem.ExecutionPlan), true
	}
	if userText == "" {
		userText = "执行编程任务"
	}
	// A host session wave carries a continuation header, not a user request.
	// Titles, planning, and goal text use the task the wave repeats.
	requestText := sessionRoundCodingTask(userText)
	single := []*v2.TaskItem{newCodingUserTaskItem(1, requestText)}
	fallbackSingle := func(reason string) ([]*v2.TaskItem, string, bool) {
		if reason != "" {
			log.Printf("[coding-plan] single-task path user=%s reason=%s", userID, reason)
		}
		// Drop stale multi-step plan so the banner does not show outdated steps.
		h.clearStickyCodingExecutionPlan(userID)
		h.clearStickyCodingStepStatuses(userID)
		// A new direct task supersedes any unanswered plan from an earlier turn.
		// Leaving it behind would let a later /plan approve execute stale work.
		h.clearStickyPendingCodingPlan(userID)
		return single, "", false
	}
	// The numbered lines in a goal continuation are instructions to call
	// goal(action=plan|step). They are not a user-authored file-change plan,
	// and the approval gate must not consume the turn before that tool runs.
	// This turn is also not the orchestrator: planned stays false, so the
	// runner will not advance the checklist. Leaving ExecutionPlan set keeps
	// stickyHasOrchestratedPlanSteps true and blocks todo_write as well, so
	// the only live line is the command bar. Release that ownership and any
	// unanswered approve. The step rows stay for the agent's todos to update.
	if isGoalSystemContinuation(userText) {
		// The phase contract is the model prompt (Description). The panel
		// title is the objective, so the live card is not a numbered script
		// sliced at 80 runes.
		single[0].Title = goalContinuationDisplayTitle(requestText)
		log.Printf("[coding-plan] single-task path user=%s reason=goal continuation", userID)
		owned := false
		rewound := false
		if h != nil && userID != "" {
			cur := h.getStickyCodingWorkbenchMemory(userID)
			owned = strings.TrimSpace(cur.ExecutionPlan) != "" || strings.TrimSpace(cur.PendingPlanJSON) != ""
			rewound = h.rewindInterruptedCodingChecklist(userID)
		}
		h.clearStickyCodingExecutionPlan(userID)
		h.clearStickyPendingCodingPlan(userID)
		if owned || rewound {
			h.emitCodingWorkbenchStepsUpdate(userID)
		}
		// A healthy continuation is already on the first open step. Only an
		// interrupt that left a later step current needs the resume note.
		if rewound && h != nil && userID != "" {
			if note := codingChecklistResumeNote(h.getStickyCodingWorkbenchMemory(userID).StepStatuses); note != "" {
				single[0].Description = insertCodingChecklistResumeNote(single[0].Description, note)
			}
		}
		return single, "", false
	}
	// "继续" after a credit stop (or any hard stop) must keep the plan that
	// already ran and execute only the steps that did not pass. A new
	// single-task turn would wipe that checklist and start requirement
	// understanding over.
	if execute, ok := selectIncompleteCodingPlanTasks(userText, sessionMem); ok {
		if len(execute) == 0 {
			// The plan is open only because a child review has not finished.
			// An empty execute list must not fall through to a new single task:
			// that path clears the checklist and can report the task complete.
			log.Printf("[coding-plan] continue stays on child review user=%s", userID)
			return nil, strings.TrimSpace(sessionMem.ExecutionPlan), true
		}
		log.Printf("[coding-plan] resume incomplete plan user=%s steps=%d", userID, len(execute))
		if md := codingChecklistResumePlanMarkdown(requestText, sessionMem); md != "" {
			sessionMem.ExecutionPlan = md
		}
		if text, replace := codingPlanResumeUnderstanding(requestText, sessionMem); replace {
			sessionMem.RequirementRestatement = text
		}
		h.reopenIncompleteCodingPlanSteps(userID, sessionMem, execute)
		if onProgress != nil {
			onProgress(fmt.Sprintf("继续未完成的计划：剩余 %d 步", len(execute)))
		}
		return execute, strings.TrimSpace(sessionMem.ExecutionPlan), true
	}
	// A host session wave repeats work whose round budget ended. Running the
	// same request again as one task continues it; planning again would open
	// an approval gate nobody asked for and stop the automatic round.
	if isSessionRoundContinuation(userText) {
		return fallbackSingle("host session round")
	}
	// Plan mode off: never multi-step.
	planMode := normalizeCodingPlanMode(sessionMem.PlanMode)
	if planMode == codingPlanModeOff {
		return fallbackSingle("plan mode off")
	}
	// /plan skip: one-shot single-task for the next user request.
	if sessionMem.SkipNextPlan {
		if h != nil && userID != "" {
			h.updateStickyCodingWorkbenchMemory(userID, func(mem *stickyCodingWorkbenchMemory) {
				mem.SkipNextPlan = false
			})
		}
		return fallbackSingle("skip next plan")
	}
	if !decision.NeedsPlan {
		return fallbackSingle("")
	}
	// NeedsPlan is the classifier's judgment. A short sentence does not
	// cancel it. Continue and a host session wave already returned above.

	// Prefer steps already written by the user (numbered / T1 list) — no LLM needed.
	modelPlan := false
	if userPlan := extractUserProvidedCodingPlan(requestText); len(userPlan) >= codingWorkbenchPlanMinTasks {
		tasks = userPlan
		log.Printf("[coding-plan] using user-provided steps user=%s steps=%d", userID, len(tasks))
	} else {
		if onProgress != nil {
			onProgress("正在整理执行步骤…")
		}
		_, tasks = h.planCodingWorkbenchTasks(userID, requestText, projectPath, sessionMem)
		// Count steps finalize would keep. A blank companion slot must not
		// look like a finished two-step plan and then collapse to one task.
		modelPlan = codingUsablePlanCount(tasks) >= codingWorkbenchPlanMinTasks
		if !modelPlan {
			// The planner missed, or there is no planner. One returned step
			// stays. The user still confirms this plan before any edit.
			tasks = codingEnsurePlanFloor(tasks, requestText, sessionMem.RequirementRestatement)
			log.Printf("[coding-plan] host fallback moderate plan user=%s steps=%d", userID, len(tasks))
		}
		if len(tasks) < codingWorkbenchPlanMinTasks {
			return fallbackSingle(fmt.Sprintf("planner returned %d tasks", len(tasks)))
		}
	}
	if len(tasks) > codingWorkbenchPlanMaxTasks {
		tasks = tasks[:codingWorkbenchPlanMaxTasks]
	}
	goalText := codingPlanGoalText(requestText, sessionMem.RequirementRestatement)
	tasks = finalizeCodingWorkbenchTasks(tasks, goalText)
	// Allow independent explore-only steps to run in parallel waves (TaskRunner MaxParallel).
	tasks = softenExploreOnlyPlanDeps(tasks)
	if len(tasks) < codingWorkbenchPlanMinTasks {
		return fallbackSingle("finalize dropped below min steps")
	}
	// Only a model-written plan is reviewed again before the user confirms it.
	// User-written steps and the host's own fallback stay as they are: the
	// fallback exists to avoid another model wait. Each fix is reviewed on
	// the next round, so the copy shown to the user is one a review judged.
	selfReview := codingPlanSelfReviewOutcome{Verdict: codingReviewVerdictSkipped}
	if modelPlan && h.codingPlanSelfReviewConfigured(userID) && (planMode == codingPlanModeAuto || planMode == codingPlanModeApprove) {
		if onProgress != nil {
			onProgress("正在复审规划，通过后再交给你确认")
		}
		reviewed, _, outcome := h.selfReviewCodingPlanDetailed(userID, goalText, projectPath, tasks, 0)
		selfReview = outcome
		reviewed = finalizeCodingWorkbenchTasks(reviewed, goalText)
		reviewed = softenExploreOnlyPlanDeps(reviewed)
		if len(reviewed) > codingWorkbenchPlanMaxTasks {
			reviewed = reviewed[:codingWorkbenchPlanMaxTasks]
		}
		if len(reviewed) >= codingWorkbenchPlanMinTasks {
			tasks = reviewed
		}
	}
	// Requirement coverage check moves before approval (gray): the coding
	// slot checks the review-written plan; gaps trigger one plan-model rewrite.
	coverageBanner := ""
	if modelPlan && (planMode == codingPlanModeAuto || planMode == codingPlanModeApprove) && codingPlanCoverageCheckEnabled(h) {
		if onProgress != nil {
			onProgress("正在核对需求覆盖…")
		}
		covered, banner := h.applyCodingPlanCoverageCheck(userID, goalText, projectPath, tasks)
		if len(covered) >= codingWorkbenchPlanMinTasks {
			tasks = covered
		}
		coverageBanner = banner
	}
	// Always rebuild markdown after finalize so indices/deps match execution.
	planMarkdown = formatCodingWorkbenchPlanMarkdown(goalText, tasks)
	if coverageBanner != "" {
		planMarkdown = coverageBanner + "\n\n" + planMarkdown
	}
	if banner := codingPlanSelfReviewBanner(selfReview); banner != "" {
		planMarkdown = banner + "\n\n" + planMarkdown
	}
	// Single sticky write: execution plan + seed session goal when empty.
	if userID != "" {
		sessionSeed := ""
		if strings.TrimSpace(sessionMem.SessionPlan) == "" {
			sessionSeed = strings.TrimSpace(codingPlanWorkBrief(requestText, sessionMem.RequirementRestatement))
			if codingSessionContextLooksGeneric(sessionSeed) {
				sessionSeed = ""
			}
			if sessionSeed == "" && !codingSessionContextLooksGeneric(requestText) && utf8.RuneCountInString(requestText) >= 12 {
				sessionSeed = truncateUserRequestForPrompt(requestText, 400)
			}
		}
		h.persistCodingWorkbenchPlans(userID, formatCodingExecutionPlanMarkdown(goalText, tasks, codingPlanMarkdownBanners(planMarkdown)), sessionSeed)
		// Store the approval gate before the steps snapshot. That snapshot
		// carries pending_approval, and the UI drops Start / Skip / Reject as
		// soon as the flag is false. Seeding steps first would emit
		// pending_approval=false and hide the gate before this plan exists.
		if planMode == codingPlanModeAuto || planMode == codingPlanModeApprove {
			h.storeStickyPendingCodingPlan(userID, requestText, planMarkdown, tasks)
		}
		// Seed step statuses as pending for live Todo UI.
		h.setStickyCodingStepStatuses(userID, codingWorkbenchStepsFromTasks(tasks, codingStepPending))
	}
	// Adaptive mode and explicit plan-first mode both stop here once a complex
	// request has a real multi-step plan.  This is the user control point: a
	// simple task executes directly, while a broad/risky task shows impact and
	// steps before it can mutate the workspace.  "off" remains the explicit
	// fast-execution override.
	if planMode == codingPlanModeAuto || planMode == codingPlanModeApprove {
		if onProgress != nil {
			onProgress(fmt.Sprintf("已规划 %d 个执行步骤，等待批准后执行", len(tasks)))
		}
		log.Printf("[coding-plan] multi-step plan awaiting approve user=%s steps=%d", userID, len(tasks))
		return tasks, planMarkdown, true
	}
	if onProgress != nil {
		onProgress(fmt.Sprintf("已规划 %d 个执行步骤，开始按计划实现", len(tasks)))
	}
	log.Printf("[coding-plan] multi-step plan user=%s steps=%d", userID, len(tasks))
	return tasks, planMarkdown, true
}

// codingTaskKind normalizes a task contract; an empty or unknown kind is the
// legacy implement posture.
func codingTaskKind(task *TaskItem) string {
	if task == nil {
		return v2.TaskKindImplement
	}
	if kind := v2.NormalizeTaskKind(task.Kind); kind != "" {
		return kind
	}
	return v2.TaskKindImplement
}

// codingTaskIsReadOnlyKind reports the steps the host must run read-only.
func codingTaskIsReadOnlyKind(task *TaskItem) bool {
	if task == nil || strings.TrimSpace(task.Kind) == "" {
		return false
	}
	kind := v2.NormalizeTaskKind(task.Kind)
	return kind == v2.TaskKindExplore || kind == v2.TaskKindReview
}

// codingPlanSelfReviewBanner is the approve-card notice for the self-review
// verdict. A same-model pass is only a self check; a review that did not pass
// is shown instead of silently releasing the plan as if it had passed.
func codingPlanSelfReviewBanner(out codingPlanSelfReviewOutcome) string {
	if out.Verdict == codingReviewVerdictBudgetExhausted {
		return "> 计划自审已跳过：共享审查预算已用尽，不阻塞确认。"
	}
	if out.SameModel && out.Verdict == codingReviewVerdictSelfCheck {
		model := strings.TrimSpace(out.Model)
		if model == "" {
			model = "review 模型"
		}
		return "> 同款自审：审查模型与编码模型相同（" + model + "），结果仅作自检，不计独立复核。"
	}
	if out.notPassed() {
		model := strings.TrimSpace(out.Model)
		if model == "" {
			model = "review 模型"
		}
		return fmt.Sprintf("> ⚠ 自审未通过：%s 在 %d 轮内未通过审查（问题 %d 条）。请检查步骤后再采用或退回修改。",
			model, out.Rounds, out.Issues)
	}
	return ""
}

// extractUserProvidedCodingPlan parses an explicit multi-step list from the user
// message (numbered bullets or T1: headings) so we do not re-plan with the LLM.
func extractUserProvidedCodingPlan(userText string) []*v2.TaskItem {
	userText = strings.TrimSpace(userText)
	if userText == "" || numberedStepCount(userText) < codingWorkbenchPlanMinTasks {
		// Also allow T1/T2 headings without line-start numbered pattern.
		if tasks := sanitizeParsedCodingTasks(v2.ParseTaskList(userText)); len(tasks) >= codingWorkbenchPlanMinTasks {
			return tasks
		}
		return nil
	}
	if tasks := sanitizeParsedCodingTasks(v2.ParseTaskList(userText)); len(tasks) >= codingWorkbenchPlanMinTasks {
		return tasks
	}
	// User-authored lists: require 1. / 2. or T1: (not bare "- bullet" lists).
	if tasks := parseCodingWorkbenchPlanNumbered(userText, false); len(tasks) >= codingWorkbenchPlanMinTasks {
		return tasks
	}
	return nil
}

func (h *IMMessageHandler) planCodingWorkbenchTasks(
	userID, userText, projectPath string,
	sessionMem stickyCodingWorkbenchMemory,
) (planMarkdown string, tasks []*v2.TaskItem) {
	if h == nil {
		return "", nil
	}
	cfg := h.codingPlanLLMConfigForSession(userID)
	if strings.TrimSpace(cfg.URL) == "" || strings.TrimSpace(cfg.Model) == "" {
		return "", nil
	}

	var ctxBuilder strings.Builder
	ctxBuilder.WriteString("User request:\n")
	ctxBuilder.WriteString(truncateUserRequestForPrompt(userText, 2000))
	ctxBuilder.WriteString("\n")
	if p := strings.TrimSpace(projectPath); p != "" {
		ctxBuilder.WriteString("\nProject path: ")
		ctxBuilder.WriteString(p)
		ctxBuilder.WriteString("\n")
	}
	if s := codingPromptChannelText(sessionMem.SessionPlan, 400); s != "" {
		ctxBuilder.WriteString("\nSession goal:\n")
		ctxBuilder.WriteString(s)
		ctxBuilder.WriteString("\n")
	}
	if s := codingPromptChannelText(sessionMem.LastSummary, 500); s != "" {
		ctxBuilder.WriteString("\nPrevious turn summary:\n")
		ctxBuilder.WriteString(s)
		ctxBuilder.WriteString("\n")
	}

	system := `You are a senior software engineering planner for a pure coding workbench.
Break complex coding requests into an ordered execution plan of concrete steps.

Rules:
- Output 2-6 steps only.
- Prefer JSON when possible (see schema). Markdown T1: headings are also accepted.
- Each step must be implementable by a coding agent with file/shell tools.
- Order steps so dependencies are satisfied (explore → implement → verify).
- Keep titles short (<= 40 chars). Descriptions actionable and specific.
- Do NOT write code. Planning only.
- If the request is already a single trivial change, return exactly one step.

Preferred JSON schema:
{"steps":[{"title":"...","description":"...","kind":"explore|implement|verify|review","files":["relative/path.go"],"depends_on":[1]}]}
kind is the step role contract and is REQUIRED for every step:
- "explore": read-only reconnaissance by a read-only explorer: read/search/list only (no edits, no writes) and NO shell/terminal — it cannot run commands, builds, tests, or compiler/toolchain checks such as g++ --version or cl
- "implement": write code or files (default when omitted)
- "verify": run commands/tests/builds and environment or toolchain probes to verify behavior (no source edits)
- "review": read-only review of changes against the request (may run read-only diagnostic shell commands; no file edits)
The host enforces kind: explore steps run with no shell and no write tools; implement/verify steps can edit files and run commands. Never put command execution (build, test, compiler or toolchain checks) in an explore step — put it in a verify or implement step, or in a review step when a read-only diagnostic check is enough.
depends_on uses 1-based step indices and is optional.
files is mandatory for an implement/verify step. It must list every intended
project-relative file; use a trailing slash only for an explicit directory
claim. Omit files for explore/review. Do not use absolute paths,
wildcards, or vague placeholders.

Alternatively Markdown:
### T1: title
类型: explore
描述: ...
### T2: title
类型: implement
描述: ...
依赖: T1
...`

	system = agent.AppendResponseLanguageRules(system, h.promptResponseLanguage(nil))
	layer := h.codingRoleLayer(userID, codingModelRoleReview)
	log.Printf("[coding-role] task=- kind=plan role=review layer=%s model=%s same_model=%t caller=%q result=ok",
		layer, strings.TrimSpace(cfg.Model), !h.codingRolesDistinct(userID), "coding-plan")
	planCtx := llm.WithRequestTrace(context.Background(), llm.RequestTrace{
		Caller:  "coding-plan",
		OwnerID: strings.TrimSpace(userID),
		Role:    codingModelRoleReview,
		Layer:   layer,
	})
	raw := h.callLightweightLLMWithAttemptsCtx(planCtx, cfg, system, ctxBuilder.String(), 45, 3)
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}
	tasks = parseCodingWorkbenchPlan(raw)
	if len(tasks) == 0 {
		return "", nil
	}
	return formatCodingWorkbenchPlanMarkdown(userText, tasks), tasks
}

type codingWorkbenchPlanJSON struct {
	Steps []codingWorkbenchPlanStepJSON `json:"steps"`
	Tasks []codingWorkbenchPlanStepJSON `json:"tasks"` // alias
}

type codingWorkbenchPlanStepJSON struct {
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Kind        string   `json:"kind"`
	Files       []string `json:"files"`
	DependsOn   []int    `json:"depends_on"`
}

func parseCodingWorkbenchPlan(raw string) []*v2.TaskItem {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	// Strip fenced code if present.
	if i := strings.Index(raw, "```"); i >= 0 {
		rest := raw[i+3:]
		if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
			rest = rest[nl+1:]
		}
		if j := strings.Index(rest, "```"); j >= 0 {
			raw = strings.TrimSpace(rest[:j])
		}
	}
	// Try JSON object / array.
	if tasks := parseCodingWorkbenchPlanJSON(raw); len(tasks) > 0 {
		return tasks
	}
	// Markdown / T1 list via shared parser.
	if tasks := v2.ParseTaskList(raw); len(tasks) > 0 {
		return sanitizeParsedCodingTasks(tasks)
	}
	// Fallback: numbered lines (allow bullets from LLM output).
	return parseCodingWorkbenchPlanNumbered(raw, true)
}

func parseCodingWorkbenchPlanJSON(raw string) []*v2.TaskItem {
	// Object with steps/tasks.
	var obj codingWorkbenchPlanJSON
	if err := json.Unmarshal([]byte(raw), &obj); err == nil {
		steps := obj.Steps
		if len(steps) == 0 {
			steps = obj.Tasks
		}
		if len(steps) > 0 {
			return stepsJSONToTasks(steps)
		}
	}
	// Bare array.
	var arr []codingWorkbenchPlanStepJSON
	if err := json.Unmarshal([]byte(raw), &arr); err == nil && len(arr) > 0 {
		return stepsJSONToTasks(arr)
	}
	// Find embedded JSON (only recurse when the slice is a proper substring).
	if i := strings.Index(raw, "{"); i >= 0 {
		if j := strings.LastIndex(raw, "}"); j > i {
			sub := raw[i : j+1]
			if sub != raw {
				return parseCodingWorkbenchPlanJSON(sub)
			}
		}
	}
	if i := strings.Index(raw, "["); i >= 0 {
		if j := strings.LastIndex(raw, "]"); j > i {
			sub := raw[i : j+1]
			if sub != raw {
				return parseCodingWorkbenchPlanJSON(sub)
			}
		}
	}
	return nil
}

func stepsJSONToTasks(steps []codingWorkbenchPlanStepJSON) []*v2.TaskItem {
	out := make([]*v2.TaskItem, 0, len(steps))
	for _, s := range steps {
		title := strings.TrimSpace(s.Title)
		desc := strings.TrimSpace(s.Description)
		if title == "" && desc == "" {
			continue
		}
		if title == "" {
			title = truncateRunesV2(desc, 40)
		}
		if desc == "" {
			desc = title
		}
		deps := make([]int, 0, len(s.DependsOn))
		for _, d := range s.DependsOn {
			if d > 0 && d <= len(steps) {
				deps = append(deps, d)
			}
		}
		out = append(out, &v2.TaskItem{
			Index:       len(out) + 1,
			Title:       title,
			Description: desc,
			Kind:        v2.NormalizeTaskKind(s.Kind),
			Files:       append([]string(nil), s.Files...),
			DependsOn:   deps,
		})
	}
	return out
}

func sanitizeParsedCodingTasks(tasks []*v2.TaskItem) []*v2.TaskItem {
	out := make([]*v2.TaskItem, 0, len(tasks))
	for _, t := range tasks {
		if t == nil {
			continue
		}
		title := strings.TrimSpace(t.Title)
		desc := strings.TrimSpace(t.Description)
		if title == "" && desc == "" {
			continue
		}
		if title == "" {
			title = fmt.Sprintf("步骤 %d", len(out)+1)
		}
		if desc == "" {
			desc = title
		}
		// Preserve DependsOn; finalizeCodingWorkbenchTasks reindexes/clamps.
		out = append(out, &v2.TaskItem{
			Index:       len(out) + 1,
			Title:       title,
			Description: desc,
			Kind:        v2.NormalizeTaskKind(t.Kind),
			Files:       t.Files,
			DependsOn:   append([]int(nil), t.DependsOn...),
		})
	}
	return out
}

// finalizeCodingWorkbenchTasks reindexes 1..N, clamps deps, injects overall
// request context, and chains sequential depends_on when the planner omitted them
// (so a failed early step skips later work in TaskRunner).
func finalizeCodingWorkbenchTasks(tasks []*v2.TaskItem, userText string) []*v2.TaskItem {
	out := make([]*v2.TaskItem, 0, len(tasks))
	for _, t := range tasks {
		if t == nil {
			continue
		}
		title := strings.TrimSpace(t.Title)
		desc := strings.TrimSpace(t.Description)
		if title == "" && desc == "" {
			continue
		}
		if title == "" {
			title = fmt.Sprintf("步骤 %d", len(out)+1)
		}
		if desc == "" {
			desc = title
		}
		// Compact overall request footer (avoid duplicating the full user blob).
		overall := truncateUserRequestForPrompt(strings.TrimSpace(userText), 400)
		if overall != "" && !strings.Contains(desc, overall) && !strings.Contains(desc, "## Overall request") {
			desc = desc + "\n\n## Overall request\n" + overall
		}
		out = append(out, &v2.TaskItem{
			Index:       len(out) + 1,
			Title:       title,
			Description: desc,
			Kind:        v2.NormalizeTaskKind(t.Kind),
			Files:       append([]string(nil), t.Files...),
			DependsOn:   append([]int(nil), t.DependsOn...),
		})
	}
	n := len(out)
	if n == 0 {
		return out
	}
	// Remap/clamp depends_on to current 1..N indices; drop self-deps.
	anyDeps := false
	for _, t := range out {
		if len(t.DependsOn) > 0 {
			anyDeps = true
			break
		}
	}
	if !anyDeps && n >= 2 {
		// Default sequential chain: each step depends on its predecessor.
		for i := 1; i < n; i++ {
			out[i].DependsOn = []int{out[i-1].Index}
		}
	} else {
		for _, t := range out {
			if len(t.DependsOn) == 0 {
				continue
			}
			deps := make([]int, 0, len(t.DependsOn))
			seen := map[int]bool{}
			for _, d := range t.DependsOn {
				// Only earlier steps prevent cycles and forward dependencies.
				if d < 1 || d >= t.Index || d > n || seen[d] {
					continue
				}
				seen[d] = true
				deps = append(deps, d)
			}
			t.DependsOn = deps
		}
		// Steps with empty deps after the first still chain to previous so a
		// mid-plan failure cannot silently run independent later steps.
		for i := 1; i < n; i++ {
			if len(out[i].DependsOn) == 0 {
				out[i].DependsOn = []int{out[i-1].Index}
			}
		}
	}
	return out
}

// softenExploreOnlyPlanDeps removes sequential chain deps between consecutive
// explore/read-only steps so TaskRunner can schedule them in a parallel wave.
// Implement/verify steps keep their depends_on chain.
// codingTaskInferExplore is the legacy title/description heuristic used when
// a plan has no explicit kind. Its result is written back to TaskItem.Kind.
func codingTaskInferExplore(t *v2.TaskItem) bool {
	if t == nil {
		return false
	}
	// Prefer title only: Description often includes "## Overall request" with
	// implement/build words from the user goal that would false-negative.
	title := strings.ToLower(strings.TrimSpace(t.Title))
	desc := strings.ToLower(strings.TrimSpace(t.Description))
	if i := strings.Index(desc, "\n\n## overall request"); i >= 0 {
		desc = strings.TrimSpace(desc[:i])
	}
	blob := title + " " + desc
	// Exclude implement/verify keywords first.
	for _, kw := range []string{
		"implement", "实现", "编码", "fix", "修复", "write", "edit",
		"verify", "test", "build", "验证", "测试", "构建", "编译", "验收",
	} {
		if strings.Contains(blob, kw) {
			return false
		}
	}
	for _, kw := range []string{
		"explor", "探查", "定位", "map ", "read", "阅读", "survey", "定位代码",
		"了解", "分析现状", "inspect", "locate",
	} {
		if strings.Contains(blob, kw) {
			return true
		}
	}
	return false
}

// softenExploreOnlyPlanDeps normalizes every step kind (validating the
// contract, writing the inferred kind back when missing), then removes
// sequential chain deps between consecutive explore steps so TaskRunner can
// schedule them in a parallel wave. Implement/verify steps keep their chain.
func softenExploreOnlyPlanDeps(tasks []*v2.TaskItem) []*v2.TaskItem {
	for _, t := range tasks {
		if t == nil {
			continue
		}
		kind := v2.NormalizeTaskKind(t.Kind)
		if kind == "" {
			if codingTaskInferExplore(t) {
				kind = v2.TaskKindExplore
			} else {
				kind = v2.TaskKindImplement
			}
		}
		t.Kind = kind
	}
	if len(tasks) < 2 {
		return tasks
	}
	isExplore := func(t *v2.TaskItem) bool {
		return t != nil && v2.NormalizeTaskKind(t.Kind) == v2.TaskKindExplore
	}
	for i := 1; i < len(tasks); i++ {
		if tasks[i] == nil || tasks[i-1] == nil {
			continue
		}
		if !isExplore(tasks[i]) || !isExplore(tasks[i-1]) {
			continue
		}
		// Only drop pure sequential single-dep on previous explore step.
		if len(tasks[i].DependsOn) == 1 && tasks[i].DependsOn[0] == tasks[i-1].Index {
			tasks[i].DependsOn = nil
		}
	}
	return tasks
}

var (
	codingWorkbenchPlanNumberedRE        = regexp.MustCompile(`^\s*(?:\d+[\.\)]|[Tt]\d+\s*[:：])\s+(.+)$`)
	codingWorkbenchPlanNumberedBulletsRE = regexp.MustCompile(`^\s*(?:\d+[\.\)]|[Tt]\d+\s*[:：]|[-*•])\s+(.+)$`)
)

// parseCodingWorkbenchPlanNumbered extracts ordered steps from numbered lines.
// allowBullets: LLM plans may use "- step"; user-authored plans should not
// (false) so ordinary bullet lists are not treated as execution plans.
func parseCodingWorkbenchPlanNumbered(raw string, allowBullets bool) []*v2.TaskItem {
	lines := strings.Split(raw, "\n")
	var out []*v2.TaskItem
	re := codingWorkbenchPlanNumberedRE
	if allowBullets {
		re = codingWorkbenchPlanNumberedBulletsRE
	}
	for _, line := range lines {
		m := re.FindStringSubmatch(line)
		if len(m) < 2 {
			continue
		}
		title := strings.TrimSpace(m[1])
		if title == "" {
			continue
		}
		out = append(out, &v2.TaskItem{
			Index:       len(out) + 1,
			Title:       truncateRunesV2(title, 80),
			Description: title,
		})
	}
	return out
}

func formatCodingWorkbenchPlanMarkdown(userText string, tasks []*v2.TaskItem) string {
	var b strings.Builder
	b.WriteString("**目标**: ")
	b.WriteString(truncateUserRequestDisplay(strings.TrimSpace(userText), 200))
	b.WriteString("\n\n")
	b.WriteString(formatCodingPlanStepsMarkdown(tasks))
	return strings.TrimSpace(b.String())
}

// formatCodingExecutionPlanMarkdown builds the durable ExecutionPlan text that
// resume/retry re-parses. Unlike the 300-rune confirm-card formatter it keeps
// each step's full brief (including multi-line paragraphs), because a step's
// real implementation body sits below review appends and must not be dropped.
func formatCodingExecutionPlanMarkdown(userText string, tasks []*v2.TaskItem, banners ...string) string {
	var b strings.Builder
	for _, banner := range banners {
		banner = strings.TrimSpace(banner)
		if banner != "" {
			b.WriteString(banner)
			b.WriteString("\n\n")
		}
	}
	b.WriteString("**目标**: ")
	b.WriteString(truncateUserRequestDisplay(strings.TrimSpace(userText), 200))
	b.WriteString("\n\n")
	b.WriteString(formatCodingPlanStepsFullMarkdown(tasks))
	return strings.TrimSpace(b.String())
}

// persistedExecutionPlanMarkdown expands real step-heading markdown into the
// full-brief ExecutionPlan, while passing non-plan placeholder strings through
// verbatim (tests and callers use them as opaque ExecutionPlan values).
func persistedExecutionPlanMarkdown(userText, markdown string, tasks []*v2.TaskItem) string {
	trimmed := strings.TrimSpace(markdown)
	if trimmed == "" {
		return ""
	}
	if len(tasks) > 0 && codingExecutionPlanHasHeadings(trimmed) {
		return truncateRunesForSubAgent(formatCodingExecutionPlanMarkdown(userText, tasks, codingPlanMarkdownBanners(trimmed)), codingWorkbenchExecutionPlanPersistRunes)
	}
	return truncateRunesForSubAgent(trimmed, codingWorkbenchExecutionPlanPersistRunes)
}

func codingExecutionPlanHasHeadings(markdown string) bool {
	for _, line := range strings.Split(markdown, "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "### T") || strings.HasPrefix(trim, "## T") {
			return true
		}
	}
	return false
}

func codingPlanMarkdownBanners(markdown string) string {
	var lines []string
	for _, line := range strings.Split(markdown, "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "> ") || trim == ">" {
			lines = append(lines, trim)
			continue
		}
		if trim == "" && len(lines) > 0 {
			continue
		}
		break
	}
	return strings.Join(lines, "\n")
}

func formatCodingPlanStepsFullMarkdown(tasks []*v2.TaskItem) string {
	var b strings.Builder
	for i, t := range tasks {
		if t == nil {
			continue
		}
		idx := t.Index
		if idx <= 0 {
			idx = i + 1
		}
		title := strings.TrimSpace(t.Title)
		b.WriteString(fmt.Sprintf("### T%d: %s\n", idx, title))
		if kind := v2.NormalizeTaskKind(t.Kind); kind != "" {
			b.WriteString("类型: ")
			b.WriteString(kind)
			b.WriteString("\n")
		}
		d := codingPlanStepBody(t.Description)
		if d == "" {
			d = title
		}
		// Persist as one 描述: line so any line-oriented reader (including an
		// older build's parser) recovers the whole brief on resume.
		d = strings.Join(strings.Fields(d), " ")
		d = strings.TrimSpace(truncateRunesV2(d, codingPlanExecutionStepDescriptionRunes))
		if d != "" {
			b.WriteString("描述: ")
			b.WriteString(d)
			b.WriteString("\n")
		}
		if len(t.Files) > 0 {
			b.WriteString("Files: ")
			b.WriteString(strings.Join(t.Files, ", "))
			b.WriteString("\n")
		}
		if len(t.DependsOn) > 0 {
			b.WriteString("依赖: ")
			for j, dep := range t.DependsOn {
				if j > 0 {
					b.WriteString(", ")
				}
				b.WriteString(fmt.Sprintf("T%d", dep))
			}
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}
	return strings.TrimSpace(b.String())
}

// formatCodingPlanStepsMarkdown is the step list both the confirm card and
// the self-review prompt use. A separate review formatter drifted: it cut
// descriptions and file names the card still showed, so a pass could approve
// text the user then confirmed unseen.
func formatCodingPlanStepsMarkdown(tasks []*v2.TaskItem) string {
	var b strings.Builder
	for _, t := range tasks {
		if t == nil {
			continue
		}
		title := strings.TrimSpace(t.Title)
		b.WriteString(fmt.Sprintf("### T%d: %s\n", t.Index, title))
		if kind := v2.NormalizeTaskKind(t.Kind); kind != "" {
			b.WriteString("类型: ")
			b.WriteString(kind)
			b.WriteString("\n")
		}
		if d := planStepDescriptionForDisplay(t.Description, title); d != "" {
			b.WriteString("描述: ")
			b.WriteString(d)
			b.WriteString("\n")
		}
		if len(t.Files) > 0 {
			b.WriteString("Files: ")
			b.WriteString(strings.Join(t.Files, ", "))
			b.WriteString("\n")
		}
		if len(t.DependsOn) > 0 {
			b.WriteString("依赖: ")
			for i, d := range t.DependsOn {
				if i > 0 {
					b.WriteString(", ")
				}
				b.WriteString(fmt.Sprintf("T%d", d))
			}
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}
	return strings.TrimSpace(b.String())
}

// planStepDescriptionForDisplay strips the injected Overall request footer so
// the auto-plan UI stays compact (execution still uses full Description).
func planStepDescriptionForDisplay(desc, title string) string {
	desc = strings.TrimSpace(desc)
	if desc == "" || desc == title {
		return ""
	}
	if i := strings.Index(desc, "\n\n## Overall request"); i >= 0 {
		desc = strings.TrimSpace(desc[:i])
	}
	if desc == "" || desc == title {
		return ""
	}
	return truncateRunesV2(desc, 300)
}

// codingWorkbenchRunHeader summarizes TaskRunner outcomes using the user's
// requested activity, rather than the implementation detail that the coding
// workbench executed the turn. A repository inquiry must never be labelled as
// a completed code change.
func codingWorkbenchRunHeader(kind codingRequestKind, planned bool, stepCount int, results []v2.TaskRunResult) string {
	labels := codingWorkbenchLabelsForRequest(kind)
	if len(results) == 0 {
		return labels.incomplete
	}
	if !planned || stepCount <= 1 {
		if results[0].Status == v2.TaskFailed || results[0].Status == v2.TaskBlocked {
			// A blocked step never ran; it is incomplete, not a finished skip.
			return labels.incomplete
		}
		if results[0].Status == v2.TaskSkipped {
			return labels.skipped
		}
		return labels.complete
	}
	passed, failed, skipped, blocked := 0, 0, 0, 0
	for _, r := range results {
		switch r.Status {
		case v2.TaskPassed:
			passed++
		case v2.TaskFailed:
			failed++
		case v2.TaskSkipped:
			skipped++
		case v2.TaskBlocked:
			// A blocked step never ran. It is open work, not a finished skip,
			// so the header must not fold it into the completed count.
			blocked++
		}
	}
	open := skipped + blocked
	switch {
	case passed == 0 && failed == 0 && skipped == 0 && blocked == 0:
		return labels.incomplete
	case failed == 0 && open == 0 && passed > 0:
		return fmt.Sprintf("%s (completed %d planned steps)", labels.complete, stepCount)
	case failed == 0 && open > 0 && passed > 0:
		return fmt.Sprintf("%s (%d/%d passed, %d not started)", labels.partial, passed, stepCount, open)
	case passed == 0 && (failed > 0 || open > 0):
		return fmt.Sprintf("%s (%d planned steps, %d passed)", labels.incomplete, stepCount, passed)
	default:
		return fmt.Sprintf("%s (%d/%d passed, %d failed, %d not started)", labels.partial, passed, stepCount, failed, open)
	}
}

type codingWorkbenchRunLabels struct {
	complete   string
	partial    string
	incomplete string
	skipped    string
}

func codingWorkbenchLabelsForRequest(kind codingRequestKind) codingWorkbenchRunLabels {
	switch kind {
	case codingRequestInquiry:
		return codingWorkbenchRunLabels{
			complete:   "Repository analysis complete",
			partial:    "Repository analysis partially complete",
			incomplete: "Repository analysis incomplete",
			skipped:    "Repository analysis cancelled or skipped",
		}
	case codingRequestOperational:
		return codingWorkbenchRunLabels{
			complete:   "Task complete",
			partial:    "Task partially complete",
			incomplete: "Task incomplete",
			skipped:    "Task cancelled or skipped",
		}
	default:
		return codingWorkbenchRunLabels{
			complete:   "Coding complete",
			partial:    "Coding partially complete",
			incomplete: "Coding incomplete",
			skipped:    "Coding cancelled or skipped",
		}
	}
}

// setStickyCodingExecutionPlan stores the multi-step plan for continuity/banner.
func (h *IMMessageHandler) setStickyCodingExecutionPlan(userID, plan string) {
	h.persistCodingWorkbenchPlans(userID, plan, "")
}

// clearStickyCodingExecutionPlan drops a stale multi-step plan (e.g. after a
// simple single-task turn so the UI banner does not keep showing old steps).
func (h *IMMessageHandler) clearStickyCodingExecutionPlan(userID string) {
	if h == nil {
		return
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return
	}
	h.updateStickyCodingWorkbenchMemory(userID, func(mem *stickyCodingWorkbenchMemory) {
		mem.ExecutionPlan = ""
	})
}

// persistCodingWorkbenchPlans writes ExecutionPlan and optionally seeds SessionPlan
// in one sticky disk write.
func (h *IMMessageHandler) persistCodingWorkbenchPlans(userID, executionPlan, sessionPlanIfEmpty string) {
	if h == nil {
		return
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return
	}
	h.updateStickyCodingWorkbenchMemory(userID, func(mem *stickyCodingWorkbenchMemory) {
		if ep := truncateRunesForSubAgent(strings.TrimSpace(executionPlan), codingWorkbenchExecutionPlanPersistRunes); ep != "" {
			mem.ExecutionPlan = ep
		}
		if seed := truncateRunesForSubAgent(strings.TrimSpace(sessionPlanIfEmpty), 800); seed != "" {
			if strings.TrimSpace(mem.SessionPlan) == "" {
				mem.SessionPlan = seed
			}
		}
	})
}
