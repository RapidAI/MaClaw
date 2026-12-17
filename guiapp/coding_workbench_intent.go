package guiapp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	corelib "github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	v2 "github.com/RapidAI/CodeClaw/corelib/workflow/v2"
)

const codingRequestUnderstandingMaxRunes = 240

// codingPlanNextBeat is the second sentence whenever the next thing the user
// sees is a plan they must confirm. Opening analysis, a planned follow-up,
// and a long headline share it so the wording cannot drift.
const codingPlanNextBeat = "我将先对照当前项目整理开发计划，只做提到的事，确认前不改文件。"

const codingRequestUnderstandingSystemPrompt = `Restate the user's coding-workbench request as the system's understood goal. Return JSON only.

Schema: {"restatement":"..."}

The reply is an understanding the user can check, in two beats:
- First sentence starts with 你想要 and names what they want, in your own words.
- Second sentence starts with 我将 and names the next actions, in order.
- Shape: 你想要北京的天气信息并生成PDF。我将先获取最新天气数据，再整合成PDF文件。
- For an English request, use the same two beats: "You want .... I will ...."

Rules:
- 2 sentences. A third only when a real constraint would otherwise be dropped.
- The user reads this sentence. After 你想要, say what will be different when the work is done, in your own words. Do not paste the user's sentence into that beat.
- Read an obvious slip as the intent the surrounding words make clear. Do not repeat the slip.
- If the request is a follow-up, name the current work and say what will be different when the request is done. A small change leaves the rest of the project as it is. A request to finish a path, a pipeline, or a feature is that whole piece of work; do not shrink it into a one-line edit.
- Do not use 其它先不动, 按这个范围修改并验证, or 按这些要求修改并验证.
- Do not quote a file path, a pasted document, or an OCR body.
- If the session record says project files were already written, the workspace is not read-only. Do not describe it as unable to change files.
- Do not invent features the user did not imply.
- Write in the same language as the user request.
- No markdown headings, no file lists, no numbered step plan.`

// codingOpeningTaskUnderstandingSystemPrompt is the first command of a new
// coding task. The next thing the user sees is a plan they must approve, so
// this sentence has to say what the task is, not repeat the command.
const codingOpeningTaskUnderstandingSystemPrompt = `Analyze the first command of a new coding task. The next message is a development plan the user must approve. Return JSON only.

Schema: {"restatement":"..."}

Write the analysis as an understanding they can check, in two beats:
- First sentence starts with 你想要 and says what will exist when the task is done, in your own words.
- Second sentence starts with 我将先 and says you will match the work to the current project, draft the plan, and not edit files before they confirm.
- Shape: 你想要一个能在本地编译运行的 C++ 俄罗斯方块。我将先对照当前项目整理开发计划，确认前不改文件。
- For an English request, use the same two beats: "You want .... I will ...."
- Do not paste the user's sentence. Do not start with 这次, 这是新建任务, or 要完成的是.

Also:
- If the first clause only repeats the task title, name the requirement after it. Do not spend the answer repeating that title.
- If a colon introduces a long body or an attached document, say what that material is for. Do not paste the body. A placeholder ［已附正文，N字，M行，此处不引用］ stands in for that document; do not invent its contents and do not repeat the placeholder.
- If the notes say images or files are attached, say they are the input for the requirement. Do not invent what an image shows, and do not repeat a path.
- Say what kind of work this command is: a new program, a change to existing code, a fix, or an environment setup. Use only the request and the session record.
- State the boundary: do only what the request implies. Do not add features, screens, or modes the user did not mention.
- 2 to 4 sentences. Same language as the user.
- No markdown, no headings, no numbered step list. Do not use 其它先不动.`

func codingRequestShouldRestate(decision codingRequestDecision, userText string) bool {
	if strings.TrimSpace(userText) == "" || codingRequestLooksExplicitWorkspaceClear(userText) {
		return false
	}
	switch decision.Kind {
	case codingRequestImplementation, codingRequestOperational, codingRequestInquiry:
		return true
	default:
		return false
	}
}

// codingUnderstandingVoice is the two-beat reply: what the user wants, then
// what this turn will do. The second beat has to follow the first.
// "你想要北京的天气信息并生成PDF。我将先获取最新天气数据，再整合成PDF文件。"
func codingUnderstandingVoice(s string) bool {
	return codingChineseUnderstandingVoice(s) || codingEnglishUnderstandingVoice(s)
}

func codingChineseUnderstandingVoice(s string) bool {
	// 你想要 inside 「」 or glued on, as in 是你想要的, is the goal naming
	// those words. The beat stands outside quotes, after a non-letter.
	rest, ok := codingUnquotedPhraseRest(s, "你想要", false)
	if !ok {
		return false
	}
	return codingUnquotedAction(rest, func(tok string) bool {
		return strings.HasPrefix(tok, "我将")
	})
}

func codingEnglishUnderstandingVoice(s string) bool {
	rest, ok := codingFoldPhraseRest(s, "you want")
	if !ok {
		return false
	}
	return codingUnquotedAction(rest, codingStartsWithEnglishAction)
}

// codingUnquotedAction reports an action token in s that is outside
// quotation and not glued onto the previous word. prev == 0 is the start
// of the text after 你想要 / "you want", where the action may follow at once.
func codingUnquotedAction(s string, token func(string) bool) bool {
	return codingUnquotedActionAt(s, token) >= 0
}

// codingUnquotedActionAt is the byte offset of the first action token that
// stands outside quotes and is not glued to the previous word. -1 means
// there is none. Offset 0 is the start of s, where the token may follow
// 你想要 / "you want" at once.
func codingUnquotedActionAt(s string, token func(string) bool) int {
	quote := rune(0)
	prev := rune(0)
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if quote == 0 && codingActionBoundary(prev) && token(s[i:]) {
			return i
		}
		quote = codingStepQuote(quote, r)
		prev = r
		i += size
	}
	return -1
}

func codingActionBoundary(prev rune) bool {
	return prev == 0 || !unicode.IsLetter(prev)
}

func codingStepQuote(quote, r rune) rune {
	switch r {
	case '「':
		if quote == 0 {
			return '」'
		}
	case '『':
		if quote == 0 {
			return '』'
		}
	case '」', '』':
		if quote == r {
			return 0
		}
	case '"':
		if quote == '"' {
			return 0
		}
		if quote == 0 {
			return '"'
		}
	case '“':
		if quote == 0 {
			return '"'
		}
	case '”':
		if quote == '"' {
			return 0
		}
	}
	return quote
}

// codingFoldPhraseRest returns the text after the first whole-word phrase
// outside quotes. "you want" does not match inside "you wanted" or 「」.
func codingFoldPhraseRest(s, phrase string) (string, bool) {
	return codingUnquotedPhraseRest(s, phrase, true)
}

// codingUnquotedPhraseRest returns the text after phrase. endBoundary
// rejects a longer word ("you wanted"). Chinese 你想要的 stays a want, so
// that call passes endBoundary false. A phrase inside quotes is not a beat.
func codingUnquotedPhraseRest(s, phrase string, endBoundary bool) (string, bool) {
	_, rest, ok := codingUnquotedPhraseAt(s, phrase, endBoundary)
	return rest, ok
}

// codingUnquotedPhraseAt is the byte offset of the first phrase that stands
// outside quotes and is not glued to the previous word, plus the text after
// it. -1 means there is none.
func codingUnquotedPhraseAt(s, phrase string, endBoundary bool) (int, string, bool) {
	quote := rune(0)
	prev := rune(0)
	for i := 0; i < len(s); {
		if quote == 0 && codingActionBoundary(prev) {
			if rest, ok := codingMatchPhrase(s[i:], phrase, endBoundary); ok {
				return i, rest, true
			}
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		quote = codingStepQuote(quote, r)
		prev = r
		i += size
	}
	return -1, "", false
}

// codingFirstVoiceWant is the want beat the voice gate would count.
// The earlier of 你想要 and "you want" wins.
func codingFirstVoiceWant(s string) (at int, rest string, ok bool) {
	zhAt, zhRest, zhOK := codingUnquotedPhraseAt(s, "你想要", false)
	enAt, enRest, enOK := codingUnquotedPhraseAt(s, "you want", true)
	switch {
	case zhOK && enOK:
		if enAt < zhAt {
			return enAt, enRest, true
		}
		return zhAt, zhRest, true
	case zhOK:
		return zhAt, zhRest, true
	case enOK:
		return enAt, enRest, true
	default:
		return -1, "", false
	}
}

func codingMatchPhrase(s, phrase string, endBoundary bool) (string, bool) {
	if endBoundary {
		return codingFoldPrefixAtBoundary(s, phrase)
	}
	if len(s) < len(phrase) || s[:len(phrase)] != phrase {
		return "", false
	}
	return s[len(phrase):], true
}

func codingTextHasHan(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

// codingUnderstandingVoiceFor accepts the Chinese two-beat reply, or the
// English one when the user wrote English. Language follows the typed
// request. An attached path is not a language, including when the user
// typed no words. 确认前不改文件 inside an English reply does not make the
// request Chinese. A Chinese request must use 你想要 then 我将.
func codingUnderstandingVoiceFor(got, userText string) bool {
	spoken := strings.TrimSpace(codingTypedRequest(userText))
	if spoken == "" {
		return codingUnderstandingVoice(got)
	}
	if codingTextHasHan(spoken) {
		return codingChineseUnderstandingVoice(got)
	}
	return codingUnderstandingVoice(got)
}

func normalizeCodingRestatementKey(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if unicode.IsSpace(r) || unicode.IsPunct(r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func codingRestatementCopiesUser(restatement, userText string) bool {
	a := normalizeCodingRestatementKey(restatement)
	b := normalizeCodingRestatementKey(userText)
	return a != "" && a == b
}

func parseCodingRequestRestatement(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if i := strings.Index(raw, "{"); i >= 0 {
		if j := strings.LastIndex(raw, "}"); j > i {
			raw = raw[i : j+1]
		}
	}
	var payload struct {
		Restatement string `json:"restatement"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return ""
	}
	return strings.TrimSpace(payload.Restatement)
}

func codingSessionContextLooksGeneric(s string) bool {
	trim := strings.TrimSpace(s)
	if trim == "" {
		return true
	}
	lower := strings.ToLower(trim)
	for _, prefix := range []string{
		"新建本地编程任务",
		"新建远程编程任务",
		"新建本機程式任務",
		"新建遠端程式任務",
		"new local coding task",
		"new remote coding task",
	} {
		if strings.HasPrefix(trim, prefix) || strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

func codingSourceStemLooksGeneric(stem string) bool {
	switch strings.ToLower(strings.TrimSpace(stem)) {
	case "", "main", "app", "src", "index", "program", "test", "tests", "cmake", "makefile", "build":
		return true
	default:
		return false
	}
}

func codingReadmeLineLooksGeneric(line string) bool {
	if codingSessionContextLooksGeneric(line) {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "todo", "wip", "demo", "test", "project", "readme", "untitled":
		return true
	default:
		return false
	}
}

func codingReadmeIdentityHint(dir string) string {
	for _, name := range []string{"README.md", "readme.md", "README.txt", "readme.txt"} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || len(data) == 0 {
			continue
		}
		if len(data) >= 3 && data[0] == 0xef && data[1] == 0xbb && data[2] == 0xbf {
			data = data[3:]
		}
		if len(data) > 2048 {
			data = data[:2048]
		}
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(strings.TrimPrefix(line, "\ufeff"))
			line = strings.TrimSpace(strings.TrimLeft(line, "#"))
			// A sentence is not a title. Cutting at the first 。 would keep
			// the words in front of it and hide the project name. A later
			// short line can still be the title. Other prose stops the
			// walk so a following fragment does not replace the CMake name.
			if line == "" || codingReadmeLineLooksGeneric(line) || codingWorkNameIsSentence(line) {
				continue
			}
			if codingShortWorkName(line) == "" {
				return ""
			}
			return line
		}
	}
	return ""
}

func codingCollectUniqueSourceStems(dir string, limit int) map[string]string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	seen := map[string]string{}
	n := 0
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		ext := strings.ToLower(filepath.Ext(name))
		switch ext {
		case ".c", ".cc", ".cpp", ".cxx", ".h", ".hpp", ".go", ".rs", ".py", ".exe":
		default:
			continue
		}
		n++
		if n > 48 {
			break
		}
		stem := strings.TrimSuffix(name, filepath.Ext(name))
		if codingSourceStemLooksGeneric(stem) {
			continue
		}
		key := strings.ToLower(stem)
		if _, ok := seen[key]; !ok {
			seen[key] = stem
		}
		if limit > 0 && len(seen) > limit {
			return seen
		}
	}
	return seen
}

func codingUniqueMapValue(seen map[string]string) string {
	if len(seen) != 1 {
		return ""
	}
	for _, stem := range seen {
		return stem
	}
	return ""
}

func codingTopLevelSourceIdentityHint(dir string) string {
	if got := codingUniqueMapValue(codingCollectUniqueSourceStems(dir, 2)); got != "" {
		return got
	}
	for _, sub := range []string{"src", "source", "app"} {
		if got := codingUniqueMapValue(codingCollectUniqueSourceStems(filepath.Join(dir, sub), 2)); got != "" {
			return got
		}
	}
	return ""
}

func codingCMakeProjectIdentityHint(dir string) string {
	data, err := os.ReadFile(filepath.Join(dir, "CMakeLists.txt"))
	if err != nil || len(data) == 0 {
		return ""
	}
	if len(data) > 4096 {
		data = data[:4096]
	}
	return codingCMakeProjectName(string(data))
}

// codingCMakeProjectName returns the first literal project() name. A call
// in a comment, or a ${variable} name, is not that name and must not hide
// a later project() or the source stem.
func codingCMakeProjectName(raw string) string {
	lower := strings.ToLower(raw)
	from := 0
	for from < len(lower) {
		rel := strings.Index(lower[from:], "project(")
		if rel < 0 {
			return ""
		}
		idx := from + rel
		restFrom := idx + len("project(")
		from = restFrom
		if codingCMakeCallIsCommented(raw, idx) {
			continue
		}
		name := codingCMakeProjectToken(raw[restFrom:])
		if name == "" || strings.ContainsAny(name, "${}") || codingSourceStemLooksGeneric(name) || codingSessionContextLooksGeneric(name) {
			continue
		}
		return name
	}
	return ""
}

func codingCMakeCallIsCommented(raw string, idx int) bool {
	lineStart := strings.LastIndex(raw[:idx], "\n") + 1
	return strings.Contains(raw[lineStart:idx], "#")
}

func codingCMakeProjectToken(rest string) string {
	rest = strings.TrimSpace(rest)
	rest = strings.TrimLeft(rest, " \t\"'")
	end := len(rest)
	for i, r := range rest {
		if r == ')' || r == ' ' || r == '\t' || r == '\n' || r == ',' {
			end = i
			break
		}
	}
	return strings.Trim(strings.TrimSpace(rest[:end]), "\"'")
}

func codingBinaryIdentityHint(dir string) string {
	skip := map[string]struct{}{
		"cmake": {}, "all_build": {}, "zero_check": {}, "install": {}, "run_tests": {}, "ctest": {},
	}
	seen := map[string]string{}
	for _, sub := range []string{".", "build", "out", "bin"} {
		entries, err := os.ReadDir(filepath.Join(dir, sub))
		if err != nil {
			continue
		}
		n := 0
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			if strings.ToLower(filepath.Ext(name)) != ".exe" {
				continue
			}
			n++
			if n > 32 {
				break
			}
			stem := strings.TrimSuffix(name, filepath.Ext(name))
			key := strings.ToLower(stem)
			if codingSourceStemLooksGeneric(stem) {
				continue
			}
			if _, blocked := skip[key]; blocked {
				continue
			}
			if _, ok := seen[key]; !ok {
				seen[key] = stem
			}
		}
	}
	return codingUniqueMapValue(seen)
}

// codingWorkspaceWorkName is the first project identity that can name the
// work. A later file is read only when the earlier line is not a usable
// title, so a readme hit does not scan the source tree or the build dir.
func codingWorkspaceWorkName(projectPath, userText string) string {
	projectPath = strings.TrimSpace(projectPath)
	if projectPath == "" {
		return ""
	}
	info, err := os.Stat(projectPath)
	if err != nil || !info.IsDir() {
		return ""
	}
	for _, hint := range []func(string) string{
		codingReadmeIdentityHint,
		codingCMakeProjectIdentityHint,
		codingTopLevelSourceIdentityHint,
		codingBinaryIdentityHint,
	} {
		if name := codingUsableWorkName(hint(projectPath), userText); name != "" {
			return name
		}
	}
	return ""
}

// codingPriorRepeatsAsk reports a work name that is only the current request.
// A new task is often titled with the user's own sentence; wrapping that
// sentence again ("在「同一句话」里，这次同一句话") adds no context.
func codingPriorRepeatsAsk(name, ask string) bool {
	a := normalizeCodingRestatementKey(name)
	b := normalizeCodingRestatementKey(ask)
	return a != "" && a == b
}

// codingUsableWorkName is a short title that names something other than the
// request. The stored text is compared before it is shortened, so a comma
// note on the same sentence does not become a different name. A requirement
// paragraph is not a title and returns empty so the next candidate is tried.
func codingUsableWorkName(raw, userText string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || codingPriorRepeatsAsk(raw, userText) {
		return ""
	}
	name := codingShortWorkName(raw)
	if name == "" || codingPriorRepeatsAsk(name, userText) {
		return ""
	}
	return name
}

// codingRequestWorkName is the first stored title that names something other
// than the sentence the user just sent. A task title equal to that sentence
// is skipped, and the summary or project identity behind it is still used.
func codingRequestWorkName(mem stickyCodingWorkbenchMemory, userText string) string {
	for _, raw := range []string{mem.SessionPlan, mem.LastSummary} {
		if name := codingUsableWorkName(raw, userText); name != "" {
			return name
		}
	}
	return codingWorkspaceWorkName(mem.ProjectPath, userText)
}

// codingShortWorkName is a title that can sit inside parentheses.
// A requirement sentence, a colon clause, or a numbered list is not a title.
func codingShortWorkName(s string) string {
	raw := strings.TrimSpace(s)
	if raw == "" || codingSessionContextLooksGeneric(raw) {
		return ""
	}
	if strings.Contains(raw, "\n") || strings.Contains(raw, "（") || strings.Contains(raw, "(") ||
		strings.Contains(raw, "）") || strings.Contains(raw, ")") ||
		strings.Contains(raw, "：") || strings.Contains(raw, ":") ||
		strings.Contains(raw, "——") || strings.Contains(raw, "、") {
		return ""
	}
	name := raw
	// "控制台贪吃蛇, ANSI" is a title plus a short note. A comma that starts
	// the rest of a sentence is not a title boundary.
	if i := strings.IndexAny(raw, "，,"); i > 0 {
		head := strings.TrimSpace(raw[:i])
		rest := strings.TrimSpace(strings.TrimLeft(raw[i:], "，,"))
		if head == "" || rest == "" || utf8.RuneCountInString(rest) > 12 || strings.ContainsAny(rest, "，,。；;") {
			return ""
		}
		name = head
	}
	// "已完成编译。" and "编译已经完成。详见 simd" are status sentences.
	// Keeping the words in front of the mark would hide the project name.
	if codingWorkNameIsSentence(name) {
		return ""
	}
	name = strings.Trim(name, " 。；;")
	if name == "" || codingSessionContextLooksGeneric(name) {
		return ""
	}
	n := utf8.RuneCountInString(name)
	if n < 2 || n > 24 {
		return ""
	}
	return name
}

// codingWorkNameIsSentence reports a line that closes a sentence or
// continues past one. A dot inside snake.cpp or v1.2 joins an identifier
// and is not that boundary.
func codingWorkNameIsSentence(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	for i, r := range s {
		switch r {
		case '。', '！', '？', '；', ';', '…', '!', '?':
			return true
		case '.':
			if !codingDotJoinsIdentifier(s, i) {
				return true
			}
		}
	}
	return false
}

func codingDotJoinsIdentifier(s string, dotByte int) bool {
	if dotByte <= 0 || dotByte+1 >= len(s) {
		return false
	}
	prev, _ := utf8.DecodeLastRuneInString(s[:dotByte])
	next, _ := utf8.DecodeRuneInString(s[dotByte+1:])
	return codingIdentifierRune(prev) && codingIdentifierRune(next)
}

func codingIdentifierRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

// codingRequirementGoalCut is the byte index where a numbered breakdown
// starts. A fullwidth colon is not a cut: "完成度：六条线都要有证据" is one
// requirement, and stopping at the colon drops the constraint. An ASCII
// colon stays in the text so a label like "10:30" is left intact.
func codingRequirementGoalCut(s string) int {
	cut := -1
	for _, marker := range []string{"（1）", "(1)"} {
		i := codingListMarkerIndex(s, marker)
		if i >= 0 && (cut < 0 || i < cut) {
			cut = i
		}
	}
	return cut
}

// codingListMarkerIndex finds a breakdown marker that starts a list.
// "foo(1)" is a call, not item 1, so the marker needs a boundary before it.
func codingListMarkerIndex(s, marker string) int {
	start := 0
	for start < len(s) {
		rel := strings.Index(s[start:], marker)
		if rel < 0 {
			return -1
		}
		i := start + rel
		if i == 0 || codingListMarkerBoundary(s, i) {
			return i
		}
		start = i + len(marker)
	}
	return -1
}

func codingListMarkerBoundary(s string, i int) bool {
	r, size := utf8.DecodeLastRuneInString(s[:i])
	if r == utf8.RuneError && size <= 1 {
		return false
	}
	switch r {
	case ' ', '\t', '\n', '，', ',', '、', '。', '；', ';', '：', ':', '—', '-', '（', '(':
		return true
	default:
		return false
	}
}

// codingRequirementGoalClause is the goal before a breakdown. The list that
// follows does not belong in the one-line understanding.
func codingRequirementGoalClause(s string) string {
	i := codingRequirementGoalCut(s)
	if i <= 0 {
		return ""
	}
	head := strings.TrimSpace(s[:i])
	head = strings.TrimRight(head, " ，,、—-：: \t")
	// A long preamble still ends at the list. Falling through to the rune
	// window would take the first list item back in.
	if utf8.RuneCountInString(head) > 80 {
		runes := []rune(head)
		runes = trimCodingSnippetToBoundary(runes[:80])
		head = strings.TrimSpace(string(trimUnbalancedCodingParens(runes)))
		head = strings.TrimRight(head, " ，,、—-：: \t")
	}
	if strings.Count(head, "（") != strings.Count(head, "）") || strings.Count(head, "(") != strings.Count(head, ")") {
		// Dropping the whole head would fall through into the numbered list.
		head = strings.TrimSpace(string(trimUnbalancedCodingParens([]rune(head))))
		head = strings.TrimRight(head, " ，,、—-：: \t")
	}
	n := utf8.RuneCountInString(head)
	// Two characters is enough when a list was cut off. A shorter head is
	// not a sentence, and copying the list body would bring "（1）" back.
	if n < 2 || n > 80 {
		return ""
	}
	return head
}

// codingClosedRequirementSnippet is the session requirement with any cut
// kept on a clause boundary and with parentheses still balanced.
func codingClosedRequirementSnippet(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || codingSessionContextLooksGeneric(s) || codingShortWorkName(s) != "" {
		return ""
	}
	if codingRequirementGoalCut(s) >= 0 {
		return codingRequirementGoalClause(s)
	}
	const maxRunes = 100
	runes := []rune(s)
	limit := len(runes)
	trimmed := false
	if limit > maxRunes {
		limit = maxRunes
		trimmed = true
	}
	window := runes[:limit]
	if !trimmed {
		if balanced, ok := takeBalancedCodingParens(window); ok {
			return strings.TrimSpace(string(balanced))
		}
	}
	cutAtSentence := false
	for i, r := range window {
		if i > 8 && (r == '。' || r == '！' || r == '？' || r == '\n') {
			window = window[:i]
			trimmed = true
			cutAtSentence = true
			break
		}
	}
	// A hard rune cap must back up to a clause boundary. A sentence cut is
	// already on a boundary; backing up again would drop the clause before
	// the first comma.
	if trimmed && !cutAtSentence {
		window = trimCodingSnippetToBoundary(window)
	}
	window = trimUnbalancedCodingParens(window)
	out := strings.Trim(string(window), " \t\n，,、：:；;。—")
	if utf8.RuneCountInString(out) < 8 {
		return ""
	}
	if trimmed {
		out += "…"
	}
	return out
}

func takeBalancedCodingParens(runes []rune) ([]rune, bool) {
	open := 0
	for _, r := range runes {
		switch r {
		case '（', '(':
			open++
		case '）', ')':
			if open == 0 {
				return nil, false
			}
			open--
		}
	}
	if open != 0 {
		return nil, false
	}
	return runes, true
}

func trimCodingSnippetToBoundary(runes []rune) []rune {
	for i := len(runes) - 1; i > 8; i-- {
		switch runes[i] {
		case '、', '，', ',', '。', '；', ';', '\n', ' ':
			return runes[:i]
		}
	}
	return runes
}

func trimUnbalancedCodingParens(runes []rune) []rune {
	var openAt []int
	for i, r := range runes {
		switch r {
		case '（', '(':
			openAt = append(openAt, i)
		case '）', ')':
			if len(openAt) > 0 {
				openAt = openAt[:len(openAt)-1]
			}
		}
	}
	if len(openAt) == 0 {
		return runes
	}
	return runes[:openAt[0]]
}

func attachCodingWorkRoot(mem *stickyCodingWorkbenchMemory, workRoot string) {
	if mem == nil {
		return
	}
	workRoot = strings.TrimSpace(workRoot)
	if workRoot == "" {
		return
	}
	mem.ProjectPath = workRoot
}

// codingHostFallbackRestatement picks the host understanding sentence in the
// request's language: a typed request with no Han characters is answered in
// English (matching the model understanding prompt), and a file drop with no
// typed words follows the interface language instead of always showing
// Chinese on an English UI.
func (h *IMMessageHandler) codingHostFallbackRestatement(userText string, mem stickyCodingWorkbenchMemory, decision codingRequestDecision) string {
	if !codingHostFallbackUsesEnglish(userText, h.promptResponseLanguage(nil)) {
		return fallbackCodingRequestRestatementFor(userText, mem, decision)
	}
	return codingEnglishFallbackRestatement(userText, mem, decision)
}

func codingHostFallbackUsesEnglish(userText, uiLang string) bool {
	if spoken := strings.TrimSpace(codingTypedRequest(userText)); spoken != "" {
		return !codingTextHasHan(spoken)
	}
	uiLang = strings.TrimSpace(uiLang)
	if uiLang == "" {
		return false
	}
	return !normalizeAppLanguageKind(uiLang).IsChinese()
}

// codingEnglishFallbackRestatement is the English two-beat host sentence. It
// keeps the same "You want ... I will ..." voice the understanding filter
// accepts for English requests, so a later pass never treats it as invalid.
func codingEnglishFallbackRestatement(userText string, mem stickyCodingWorkbenchMemory, decision codingRequestDecision) string {
	typed := strings.TrimSpace(codingTypedRequest(userText))
	prior := strings.TrimSpace(codingRequestWorkName(mem, typed))
	continueCue := codingWorkbenchContinueCue(userText)
	if !continueCue && typed != userText {
		continueCue = codingWorkbenchContinueCue(typed)
	}
	attachedAsk := ""
	if typed == "" {
		_, attached := codingSeparateOpeningInput(userText)
		switch {
		case attached.images > 0 && attached.files > 0:
			attachedAsk = "the attached image and file"
		case attached.images > 0:
			attachedAsk = "the attached image"
		case attached.files > 0:
			attachedAsk = "the attached file"
		case attached.ocr:
			attachedAsk = "the attached image text"
		case attached.extract:
			attachedAsk = "the attached document"
		}
	}
	if !continueCue {
		switch decision.Kind {
		case codingRequestInquiry:
			question := codingEnglishFallbackQuote(typed)
			if question == "" {
				question = codingEnglishFallbackQuote(attachedAsk)
			}
			if question != "" {
				return "You want an answer to " + question + ". I will check the current project and reply directly."
			}
			return "You want an answer about the current project. I will check the current project and reply directly."
		case codingRequestOperational:
			if decision.Acceptance != codingOperationalAcceptanceCommand {
				if prior != "" {
					return "You want to run the existing program in " + codingEnglishFallbackQuote(prior) + " and confirm it works. I will start it and check the result without editing source code."
				}
				return "You want to run the existing program and confirm it works. I will start it and check the result without editing source code."
			}
		}
	}
	if continueCue {
		if prior != "" {
			return "You want to continue " + codingEnglishFallbackQuote(prior) + ". I will pick up where we left off."
		}
		return "You want to continue the current work. I will pick up where we left off."
	}
	ask := codingEnglishFallbackQuote(typed)
	if ask == "" {
		ask = codingEnglishFallbackQuote(attachedAsk)
	}
	if ask == "" && codingDroppedHostAttachment(userText) {
		ask = `"the attached file"`
	}
	if ask == "" {
		ask = `"the requested changes"`
	}
	if decision.NeedsPlan || codingOpeningTaskCommand(userText, mem) {
		return "You want " + ask + ". I will first review the current project, draft a development plan, and not edit files before you confirm."
	}
	return "You want " + ask + ". I will apply these changes and verify them."
}

func codingEnglishFallbackQuote(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	s = strings.Trim(s, " \"“”「」")
	if runes := []rune(s); len(runes) > 120 {
		s = strings.TrimSpace(string(runes[:120])) + "…"
	}
	if s == "" {
		return ""
	}
	return "\"" + s + "\""
}

func fallbackCodingRequestRestatement(userText string, mem stickyCodingWorkbenchMemory) string {
	return fallbackCodingRequestRestatementFor(userText, mem, codingRequestDecision{})
}

// fallbackCodingRequestRestatementFor names the work from the request decision.
// That decision judges the whole request. The sentence does not scan the
// wording for question words, change verbs, or a GUI mention.
func fallbackCodingRequestRestatementFor(userText string, mem stickyCodingWorkbenchMemory, decision codingRequestDecision) string {
	userText = strings.TrimSpace(userText)
	// The composer appends the file-picker block to the same string. Length,
	// the short-edit echo, and a continue cue use the typed words. Empty
	// means the user typed nothing; the path is not put back.
	typed := codingTypedRequest(userText)
	prior := codingRequestWorkName(mem, typed)
	continueCue := codingWorkbenchContinueCue(userText)
	if !continueCue && typed != userText {
		continueCue = codingWorkbenchContinueCue(typed)
	}
	if !continueCue {
		switch decision.Kind {
		case codingRequestInquiry:
			question := typed
			if question == "" {
				question = codingAttachedAsk(userText)
			}
			return codingDescribeQuestion(prior, question, codingSessionHasImplementationTrajectory(mem))
		case codingRequestOperational:
			if decision.Acceptance != codingOperationalAcceptanceCommand {
				line := "运行当前已有程序并确认它能正常工作"
				if prior != "" {
					line = "在" + codingQuoteWorkName(prior) + "里，" + line
				}
				return "你想要" + line + "。我将先启动它核对结果，这一步不改源代码。"
			}
		}
	}
	if utf8.RuneCountInString(typed) <= 48 {
		// A title stays a title. A stored requirement is restated as the
		// work itself. A new short ask is that ask, not a continue template.
		ask := strings.TrimSpace(strings.TrimRight(strings.TrimSpace(typed), "。！？!?"))
		if continueCue {
			echo := codingClosedRequirementSnippet(mem.SessionPlan)
			if echo != "" || codingRequirementGoalCut(mem.SessionPlan) >= 0 {
				if sentence := codingDescribeStoredGoal(echo, mem.SessionPlan); sentence != "" {
					return codingContinueStoredGoal(sentence)
				}
			}
			if prior != "" {
				return "你想要继续做" + codingQuoteWorkName(prior) + "。我将从上次停下的地方接着做。"
			}
			// A bare continue with nothing stored has no ask to name.
			return codingNoStoredGoalContinue()
		}
		if ask != "" {
			if codingRequirementGoalCut(ask) >= 0 {
				// A list-style ask names its goal or items, not the markers.
				if head, more := codingRequestHeadline(ask); head != "" {
					return codingDescribeHeadline(prior, head, more, decision.NeedsPlan)
				}
			}
			// The first command of a new task is an analysis of that command.
			// A later short edit echoes itself. A follow-up the classifier
			// already marked for a plan says that a plan comes next.
			if codingOpeningTaskCommand(userText, mem) {
				if sentence := codingDescribeOpeningCommand(userText, mem); sentence != "" {
					return sentence
				}
				return codingDescribeOpeningTask(ask)
			}
			if decision.NeedsPlan {
				return codingDescribePlannedFollowUp(prior, ask)
			}
			return codingDescribeNewAsk(prior, ask)
		}
		// A file drop with no caption is still that file, not the path.
		if codingDroppedHostAttachment(userText) {
			if codingOpeningTaskCommand(userText, mem) {
				if sentence := codingDescribeOpeningCommand(userText, mem); sentence != "" {
					return sentence
				}
			}
			if label := codingAttachedAsk(userText); label != "" {
				if decision.NeedsPlan {
					return codingDescribePlannedFollowUp(prior, label)
				}
				return codingDescribeNewAsk(prior, label)
			}
		}
	}
	if !continueCue && codingOpeningTaskCommand(userText, mem) {
		// A long first command is still the task analysis. The headline
		// template only names a follow-up.
		if sentence := codingDescribeOpeningCommand(userText, mem); sentence != "" {
			return sentence
		}
	}
	if !continueCue {
		if head, more := codingRequestHeadline(typed); head != "" {
			// A long follow-up still leads with its own first requirement
			// instead of a process description. A request that already needs
			// a plan says the plan comes next, in the same second beat as a
			// short one.
			return codingDescribeHeadline(prior, head, more, decision.NeedsPlan)
		}
	}
	if !continueCue && decision.NeedsPlan {
		line := "按这次的要求修改当前项目"
		if prior != "" {
			line = "在" + codingQuoteWorkName(prior) + "里，" + line
		}
		return "你想要" + line + "。" + codingPlanNextBeat
	}
	return "你想要按这次的要求修改当前项目。我将先看清当前项目里相关的实现和约束，再修改并验证。"
}

// codingDescribeOpeningCommand is the host analysis of a new task's first
// command when that command is more than a single short sentence. A task
// title that is only the leading clause is a constraint, not the goal.
// A plain short command returns empty so the caller keeps the one-line
// opening paragraph.
func codingDescribeOpeningCommand(userText string, mem stickyCodingWorkbenchMemory) string {
	// The desktop composer appends the file-picker block to the same string.
	// That block is an attachment, not another requirement and not a pasted
	// document. OCR for the image is added later, when the model request is
	// built, so it is not part of this sentence.
	instruction, attached := codingSeparateOpeningInput(userText)
	if goal, constraint, extra, more, material := codingOpeningGoalPastTitle(instruction, mem); goal != "" {
		return codingDescribePeeledOpening(goal, constraint, extra, more, material, attached)
	}
	instruction = strings.TrimSpace(instruction)
	if instruction == "" && attached.has() {
		if name := codingShortWorkName(mem.SessionPlan); name != "" {
			return codingDescribePeeledOpening(name, "", "", false, false, attached)
		}
	}
	if utf8.RuneCountInString(instruction) <= 48 {
		if !attached.has() {
			return ""
		}
		ask := codingCleanAskQuote(instruction)
		if ask == "" {
			ask = attached.askLabel()
		}
		return codingJoinMaterialBeforePlan(codingDescribeOpeningTask(ask), codingAttachedMaterialPhrase(attached, false))
	}
	// A pasted document is not "the rest of the requirements". Cut it off
	// before the headline so the goal stays the instruction.
	if left, material := codingCutLongColonTail(instruction); material {
		head, more := codingRequestHeadline(left)
		if head == "" {
			return ""
		}
		extra := ""
		if more {
			extra = codingDropLeadingClause(left, head)
		}
		return codingDescribePeeledOpening(head, "", extra, more, true, attached)
	}
	head, more := codingRequestHeadline(instruction)
	if head == "" {
		return ""
	}
	return codingJoinMaterialBeforePlan(codingDescribeLongOpeningAnalysis(head, more), codingAttachedMaterialPhrase(attached, false))
}

// codingOpeningGoalPastTitle splits a command whose first clause is only
// the stored task title. The prefix dropped is that title, even when the
// headline swallowed the next clause. The clause after it is the requirement.
// A long body after a colon is material for that requirement, not another task.
func codingOpeningGoalPastTitle(userText string, mem stickyCodingWorkbenchMemory) (goal, constraint, extra string, more, material bool) {
	if !codingStoredTitleIsThisCommand(mem, userText) {
		return "", "", "", false, false
	}
	title := strings.TrimSpace(mem.SessionPlan)
	if title == "" || codingPriorRepeatsAsk(title, userText) {
		// The stored line is the whole command, not a leading clause.
		return "", "", "", false, false
	}
	prefix := codingMatchingTitlePrefix(title, userText)
	if prefix == "" {
		return "", "", "", false, false
	}
	rest, boundary, ok := codingSplitTitlePrefix(userText, prefix)
	if !ok {
		return "", "", "", false, false
	}
	// The title's own colon already opened the document. A colon inside
	// that body is not a second instruction.
	if (boundary == '：' || boundary == ':') && codingColonTailIsSuppliedBody(rest) {
		if !codingPrefixColonOpensNewline(userText, prefix) {
			if left, isBody := codingCutLongColonTail(rest); isBody {
				return codingFinishOpeningGoal(left, prefix, true)
			}
		}
		goal = codingCleanAskQuote(prefix)
		if utf8.RuneCountInString(goal) < 2 {
			return "", "", "", false, false
		}
		return goal, "", "", false, true
	}
	return codingFinishOpeningGoal(rest, prefix, false)
}

func codingFinishOpeningGoal(instruction, prefix string, material bool) (goal, constraint, extra string, more, materialOut bool) {
	if !material {
		var cut bool
		instruction, cut = codingCutLongColonTail(instruction)
		material = cut
	}
	goal, more = codingRequestHeadline(instruction)
	if goal == "" {
		goal = instruction
		more = false
	}
	if more {
		extra = codingDropLeadingClause(instruction, goal)
	}
	goal = codingCleanAskQuote(goal)
	constraint = codingCleanAskQuote(prefix)
	if utf8.RuneCountInString(goal) < 2 || codingPriorRepeatsAsk(constraint, goal) {
		return "", "", "", false, false
	}
	return goal, constraint, extra, more, material
}

// codingMatchingTitlePrefix is the stored title when the command starts
// with it. A trailing sentence mark on the stored line is not part of the
// prefix. The short work name is tried when the stored line is longer.
func codingMatchingTitlePrefix(title, userText string) string {
	title = strings.TrimSpace(title)
	if _, _, ok := codingSplitTitlePrefix(userText, title); ok {
		return title
	}
	trimmed := strings.TrimRight(title, "。！？!?：: ")
	if trimmed != "" && trimmed != title {
		if _, _, ok := codingSplitTitlePrefix(userText, trimmed); ok {
			return trimmed
		}
	}
	short := codingShortWorkName(title)
	if short != "" && short != title && short != trimmed {
		if _, _, ok := codingSplitTitlePrefix(userText, short); ok {
			return short
		}
	}
	return ""
}

func codingSplitTitlePrefix(text, prefix string) (rest string, boundary rune, ok bool) {
	text = strings.TrimSpace(text)
	prefix = strings.TrimSpace(prefix)
	if prefix == "" || !strings.HasPrefix(text, prefix) || len(text) == len(prefix) {
		return "", 0, false
	}
	rest = text[len(prefix):]
	boundary, size := utf8.DecodeRuneInString(rest)
	if size <= 0 || !codingClauseBoundaryRune(boundary) {
		return "", 0, false
	}
	rest = codingTrimClauseBoundary(rest[size:])
	if rest == "" {
		return "", 0, false
	}
	return rest, boundary, true
}

func codingClauseBoundaryRune(r rune) bool {
	switch r {
	case '，', ',', '。', '！', '？', '!', '?', '；', ';', '：', ':', '、', ' ', '\n', '\t', '\r':
		return true
	default:
		return false
	}
}

// codingPrefixColonOpensNewline reports a title colon whose body starts on
// the next line. A colon after that newline belongs to the document.
func codingPrefixColonOpensNewline(text, prefix string) bool {
	text = strings.TrimSpace(text)
	prefix = strings.TrimSpace(prefix)
	if prefix == "" || !strings.HasPrefix(text, prefix) || len(text) == len(prefix) {
		return false
	}
	rest := text[len(prefix):]
	r, size := utf8.DecodeRuneInString(rest)
	if (r != '：' && r != ':') || size <= 0 {
		return false
	}
	for _, r := range rest[size:] {
		if r == '\n' {
			return true
		}
		if r == ' ' || r == '\t' || r == '\r' {
			continue
		}
		return false
	}
	return false
}

func codingStoredTitleIsThisCommand(mem stickyCodingWorkbenchMemory, userText string) bool {
	title := strings.TrimSpace(mem.SessionPlan)
	if title == "" || strings.TrimSpace(userText) == "" {
		return false
	}
	if codingPriorRepeatsAsk(title, userText) {
		return true
	}
	head, _ := codingRequestHeadline(userText)
	return codingTitleMatchesHead(title, head)
}

func codingTitleMatchesHead(title, head string) bool {
	// A stored title sometimes keeps a trailing colon. The command continues
	// after that colon, so the colon is not part of the match.
	title = strings.TrimRight(strings.TrimSpace(title), "：: ")
	if head == "" {
		return false
	}
	if codingPriorRepeatsAsk(title, head) {
		return true
	}
	short := codingShortWorkName(title)
	if short != "" && codingPriorRepeatsAsk(short, head) {
		return true
	}
	// The headline cuts on a newline, so a title colon can pull the next
	// clause into the head. The title still matches when the head continues
	// past it at a boundary. 「数据」 does not match 「数据库」.
	if codingHeadExtendsTitle(title, head) {
		return true
	}
	return short != "" && codingHeadExtendsTitle(short, head)
}

func codingHeadExtendsTitle(title, head string) bool {
	title = strings.TrimSpace(title)
	head = strings.TrimSpace(head)
	if title == "" || !strings.HasPrefix(head, title) || len(head) == len(title) {
		return false
	}
	r, size := utf8.DecodeRuneInString(head[len(title):])
	return size > 0 && codingClauseBoundaryRune(r)
}

func codingDropLeadingClause(text, clause string) string {
	text = strings.TrimSpace(text)
	clause = strings.TrimSpace(clause)
	if text == "" || clause == "" {
		return ""
	}
	if strings.HasPrefix(text, clause) {
		return codingTrimClauseBoundary(text[len(clause):])
	}
	if i := strings.Index(text, clause); i >= 0 {
		return codingTrimClauseBoundary(text[i+len(clause):])
	}
	return ""
}

func codingTrimClauseBoundary(s string) string {
	return strings.TrimLeft(strings.TrimSpace(s), "，,。！？!?；;：:、 \n\t")
}

// codingCutLongColonTail separates an instruction from a supplied body
// introduced by a colon. A short tail such as "完成度：六条线" or a one-line
// constraint such as "完成度：六条线都要有证据" stays one requirement. A body
// is material when it breaks onto another line, or when it is a paragraph
// longer than 40 runes.
func codingCutLongColonTail(s string) (left string, longTail bool) {
	left, _, longTail = codingSplitColonBody(s)
	return left, longTail
}

// codingSplitColonBody separates an instruction from a supplied body.
// The cut is the last colon whose left side is still one line and whose
// tail is a supplied body, so an earlier colon stays in the instruction
// ("标题：识别印章：\n正文"). A colon after the first newline is inside the
// body and does not move the cut.
func codingSplitColonBody(s string) (left, tail string, longTail bool) {
	s = strings.TrimSpace(s)
	bestLeft, bestTail := "", ""
	found := false
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if size <= 0 {
			break
		}
		if r == '：' || r == ':' {
			candLeft := strings.TrimSpace(s[:i])
			candTail := strings.TrimSpace(s[i+size:])
			if !strings.Contains(candLeft, "\n") &&
				utf8.RuneCountInString(candLeft) >= 2 &&
				codingColonTailIsSuppliedBody(candTail) {
				bestLeft, bestTail = candLeft, candTail
				found = true
			}
		}
		i += size
	}
	if !found {
		return s, "", false
	}
	return bestLeft, bestTail, true
}

func codingColonTailIsSuppliedBody(tail string) bool {
	n := utf8.RuneCountInString(tail)
	if n <= 12 {
		return false
	}
	if strings.Contains(tail, "\n") {
		return true
	}
	return n > 40
}

// codingSuppliedBody is the pasted document after a colon, or empty when
// that tail is still part of the instruction.
func codingSuppliedBody(s string) string {
	_, tail, longTail := codingSplitColonBody(s)
	if !longTail {
		return ""
	}
	return tail
}

func codingCleanAskQuote(s string) string {
	s = strings.TrimSpace(strings.TrimRight(strings.TrimSpace(s), "。！？!?：: "))
	s = strings.NewReplacer("「", "", "」", "").Replace(s)
	return strings.TrimSpace(s)
}

func codingDescribePeeledOpening(goal, constraint, extra string, more, material bool, attached codingAttachedInput) string {
	goal = codingCleanAskQuote(goal)
	constraint = codingCleanAskQuote(constraint)
	if goal == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString("你想要「")
	b.WriteString(goal)
	b.WriteString("」。")
	if constraint != "" {
		b.WriteString("「")
		b.WriteString(constraint)
		b.WriteString("」限定的是做法，不是另一项任务。")
	}
	named := ""
	if more {
		named = codingNamedRemainder(extra)
	}
	switch {
	case material && named != "":
		b.WriteString("同时还要「")
		b.WriteString(named)
		b.WriteString("」。冒号后的正文是交给这个目标的材料，不复述原文，也不另加没写到的功能。")
	case material && more:
		b.WriteString("这个目标后面还有其余要求。冒号后的正文是交给它的材料，不复述原文，也不另加没写到的功能。")
	case material:
		b.WriteString("冒号后的正文是交给这个目标的材料，不复述原文，也不另加没写到的功能。")
	case named != "":
		b.WriteString("同时还要「")
		b.WriteString(named)
		b.WriteString("」，不另加没写到的功能。")
	case more:
		b.WriteString("其余要求一并处理，不另加没写到的功能。")
	default:
		if !attached.has() {
			b.WriteString("只做这一项，不另加没写到的功能。")
		}
	}
	scopeSaid := material || more || named != ""
	b.WriteString(codingAttachedMaterialPhrase(attached, scopeSaid))
	b.WriteString("我将先对照当前项目里能完成这件事的部分，整理成开发计划，确认前不改文件。")
	return b.String()
}

// codingAttachedMaterialPhrase names a desktop file-picker attachment.
// scopeSaid means the sentence already closed the boundary, so this clause
// only adds what was attached.
func codingAttachedMaterialPhrase(attached codingAttachedInput, scopeSaid bool) string {
	if !attached.has() {
		return ""
	}
	noun := "文件"
	quote := "不复述原文"
	if attached.imageMaterial() && !attached.fileMaterial() {
		noun = "图片"
		quote = "不复述图片里的原文"
	} else if attached.imageMaterial() && attached.fileMaterial() {
		noun = "图片和文件"
	}
	if scopeSaid {
		return "附上的" + noun + "也是交给这个目标的材料，" + quote + "。"
	}
	return "附上的" + noun + "是交给这个目标的材料，" + quote + "，也不另加没写到的功能。"
}

func codingJoinMaterialBeforePlan(sentence, phrase string) string {
	if phrase == "" || sentence == "" {
		return sentence
	}
	const closer = "确认前不改文件。"
	if strings.HasSuffix(sentence, closer) {
		return strings.TrimSuffix(sentence, closer) + phrase + closer
	}
	return sentence + phrase
}

// codingNamedRemainder quotes a short clause the headline left over.
// A longer remainder, or one the cut could not separate, stays 其余要求.
func codingNamedRemainder(extra string) string {
	extra = codingCleanAskQuote(codingTrimClauseBoundary(extra))
	if extra == "" || strings.Contains(extra, "\n") || strings.Contains(extra, "…") || strings.Contains(extra, "...") {
		return ""
	}
	n := utf8.RuneCountInString(extra)
	if n < 2 || n > 24 {
		return ""
	}
	return extra
}

func codingDescribeLongOpeningAnalysis(head string, more bool) string {
	head = codingCleanAskQuote(head)
	if head == "" {
		return ""
	}
	s := "你想要「" + head + "」"
	if more {
		s += "，其余要求一并处理。"
	} else {
		s += "。"
	}
	s += codingPlanNextBeat
	return s
}

// codingDescribeHeadline renders a named lead requirement. more keeps the
// parts past the head acknowledged instead of claiming them out of scope.
// planNext is the classifier's NeedsPlan: the next thing the user sees is
// a plan, so the second beat must not read as an immediate edit.
func codingDescribeHeadline(prior, head string, more bool, planNext bool) string {
	line := "先处理「" + head + "」"
	if more {
		line += "，其余要求一并处理"
	}
	if prior != "" {
		line = "在" + codingQuoteWorkName(prior) + "里，" + line
	}
	if planNext {
		return "你想要" + line + "。" + codingPlanNextBeat
	}
	return "你想要" + line + "。我将按这些要求修改并验证。"
}

// codingLeadingInterjection marks a discourse opener that is not itself a
// requirement; the headline peels it so the head names the real ask.
func codingLeadingInterjection(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "太好了", "好的", "好", "嗯", "嗯嗯", "谢谢", "多谢", "辛苦了",
		"帮我", "麻烦", "麻烦你", "ok", "okay", "thanks", "great", "nice":
		return true
	}
	return false
}

// codingRequestHeadline extracts an ask's lead requirement: the first
// clause at a sentence boundary, or the first comma clause when that
// clause is already a usable phrase. Leading interjections and fragments
// under two runes are peeled. more reports the request continues past head.
func codingRequestHeadline(userText string) (head string, more bool) {
	text := strings.TrimSpace(userText)
	if text == "" {
		return "", false
	}
	rest := ""
	head = strings.TrimSpace(strings.TrimRight(text, "。！？!?：:，,、 "))
	for {
		i := strings.IndexAny(head, "。！？!?；;\n，,")
		if i < 0 {
			break
		}
		r, size := utf8.DecodeRuneInString(head[i:])
		first := strings.TrimSpace(head[:i])
		if first == "" || codingLeadingInterjection(first) || utf8.RuneCountInString(first) < 2 {
			head = strings.TrimSpace(head[i+size:])
			continue
		}
		// A sentence boundary always cuts; a comma clause must already be a
		// usable phrase before it can stand alone.
		if (r != '，' && r != ',') || utf8.RuneCountInString(first) >= 6 {
			head, rest = first, head[i:]
		}
		break
	}
	head = strings.TrimSpace(head)
	if cut := codingRequirementGoalCut(head); cut >= 0 {
		// A goal head before a numbered breakdown is the one-line
		// requirement; the list that follows stays acknowledged via more.
		goal := strings.TrimRight(strings.TrimSpace(head[:cut]), " ，,、—-：: \t")
		list := head[cut:]
		if utf8.RuneCountInString(goal) >= 2 && !codingLeadingInterjection(goal) {
			head, rest = goal, list
		} else {
			head = ""
			spans := codingNumberedMarkerSpans(list)
			items := codingNumberedListItems(list)
			if len(items) > 0 && len(items) == len(spans) {
				// A bare list of short items names them all — but only
				// when no item hid a longer clause behind a separator.
				covered := true
				for i, item := range items {
					end := len(list)
					if i+1 < len(spans) {
						end = spans[i+1].marker
					}
					if raw := strings.Trim(strings.TrimSpace(list[spans[i].content:end]), "、，,；; "); raw != item {
						covered = false
						break
					}
				}
				if covered {
					head = strings.Join(items, "、")
				}
			}
			if head == "" && len(spans) > 0 {
				// Long items name the first one in full; the rest stays
				// acknowledged.
				end := len(list)
				if len(spans) > 1 {
					end = spans[1].marker
				}
				head = strings.Trim(strings.TrimSpace(list[spans[0].content:end]), "、，,；; ")
				if tail := list[end:]; strings.TrimSpace(tail) != "" {
					rest = tail
				}
			}
		}
	}
	head = strings.NewReplacer("「", "", "」", "").Replace(head)
	if utf8.RuneCountInString(head) < 2 {
		return "", false
	}
	if utf8.RuneCountInString(head) > 40 {
		runes := trimCodingSnippetToBoundary([]rune(truncateRunesV2(head, 40)))
		runes = trimUnbalancedCodingParens(runes)
		head = strings.TrimRight(strings.TrimSpace(string(runes)), " ，,、：:；;—")
		if utf8.RuneCountInString(head) < 2 {
			return "", false
		}
		return head + "…", true
	}
	return head, strings.TrimSpace(rest) != ""
}

// codingDescribeStoredGoal turns a stored requirement into one sentence
// about the work. "你要的不是再写代码，而是核查：对6条线" becomes
// "对6条线，做核查，而不是再写代码。" Complete list titles are named;
// the "（1）" markers are not.
func codingDescribeStoredGoal(echo, source string) string {
	echo = strings.TrimSpace(strings.TrimRight(strings.TrimSpace(echo), "。"))
	if echo == "" {
		return codingAppendListItems("", source)
	}
	var sentence string
	if neg, pos, ok := codingSplitNotBut(echo); ok {
		pos = codingSoftenGoalColon(pos)
		neg = strings.TrimSpace(strings.TrimRight(neg, "。"))
		if pos != "" && neg != "" {
			sentence = pos + "，而不是" + neg + "。"
		}
	}
	if sentence == "" {
		softened := codingSoftenGoalColon(echo)
		if softened == "" {
			return ""
		}
		sentence = softened + "。"
	}
	return codingAppendListItems(sentence, source)
}

func codingSplitNotBut(s string) (neg, pos string, ok bool) {
	i := strings.Index(s, "不是")
	if i < 0 {
		return "", "", false
	}
	rest := s[i+len("不是"):]
	j := strings.Index(rest, "而是")
	if j < 0 {
		return "", "", false
	}
	neg = strings.Trim(rest[:j], "，, \t")
	pos = strings.TrimSpace(rest[j+len("而是"):])
	if neg == "" || pos == "" || utf8.RuneCountInString(neg) > 24 || utf8.RuneCountInString(pos) < 4 {
		return "", "", false
	}
	return neg, pos, true
}

// codingSoftenGoalColon turns "一份核查：对6条线" into "对6条线，做一份核查".
// A verb on the left, such as "请核对：对6条线", stays in front. Putting
// 做 before 请核对 does not read as a sentence. Any other colon becomes
// a comma so the constraint after it remains.
func codingSoftenGoalColon(s string) string {
	s = strings.TrimSpace(strings.TrimRight(strings.TrimSpace(s), "。"))
	i := strings.Index(s, "：")
	if i <= 0 {
		return s
	}
	left := strings.TrimSpace(s[:i])
	right := strings.TrimSpace(strings.TrimRight(s[i+len("："):], "。"))
	if left == "" || right == "" {
		return s
	}
	if strings.HasPrefix(right, "对") && codingLeftIsNounPhrase(left) {
		return right + "，做" + left
	}
	return left + "，" + right
}

func codingLeftIsNounPhrase(left string) bool {
	for _, p := range []string{"一份", "一个", "一项", "一套"} {
		if strings.HasPrefix(left, p) {
			return true
		}
	}
	return false
}

func codingAppendListItems(sentence, source string) string {
	items := codingNumberedListItems(source)
	var missing []string
	for _, item := range items {
		if sentence != "" && strings.Contains(sentence, item) {
			continue
		}
		missing = append(missing, item)
	}
	if len(missing) == 0 {
		return sentence
	}
	joined := strings.Join(missing, "、")
	if strings.TrimSpace(sentence) == "" {
		return "这几项：" + joined + "。"
	}
	if strings.Contains(sentence, "，而不是") {
		return strings.Replace(sentence, "，而不是", "，包括 "+joined+"，而不是", 1)
	}
	sentence = strings.TrimRight(sentence, "。")
	return sentence + "，包括" + joined + "。"
}

type codingListSpan struct {
	marker  int
	content int
}

func codingNumberedListItems(s string) []string {
	spans := codingNumberedMarkerSpans(s)
	var items []string
	for i, span := range spans {
		end := len(s)
		if i+1 < len(spans) {
			end = spans[i+1].marker
		}
		chunk := s[span.content:end]
		if j := strings.IndexAny(chunk, "、，,。；;\n"); j >= 0 {
			chunk = chunk[:j]
		}
		chunk = strings.Trim(chunk, " \t—-：:、，")
		n := utf8.RuneCountInString(chunk)
		if n < 2 || n > 16 || strings.ContainsAny(chunk, "（()）") {
			continue
		}
		items = append(items, chunk)
		if len(items) == 6 {
			break
		}
	}
	return items
}

func codingNumberedMarkerSpans(s string) []codingListSpan {
	var out []codingListSpan
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if (r != '（' && r != '(') || (i > 0 && !codingListMarkerBoundary(s, i)) {
			i += size
			continue
		}
		rest := s[i+size:]
		digits := 0
		for digits < len(rest) && rest[digits] >= '0' && rest[digits] <= '9' {
			digits++
		}
		if digits == 0 || digits > 2 {
			i += size
			continue
		}
		close, csize := utf8.DecodeRuneInString(rest[digits:])
		if (r == '（' && close != '）') || (r == '(' && close != ')') {
			i += size
			continue
		}
		content := i + size + digits + csize
		out = append(out, codingListSpan{marker: i, content: content})
		i = content
	}
	return out
}

func codingQuoteWorkName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" || strings.Contains(name, "「") || strings.Contains(name, "」") {
		return name
	}
	return "「" + name + "」"
}

// codingDescribeQuestion says what the turn will deliver. Quoting the
// question alone ("这次<问句>，其它先不动") reads as an edit scope and, when
// the task title is that same sentence, repeats it twice.
func codingDescribeQuestion(prior, userText string, written bool) string {
	q := codingQuestionQuote(userText)
	line := "对照当前实现，回答「" + q + "」"
	if written {
		line = "对照现有实现，回答「" + q + "」"
	}
	if prior = strings.TrimSpace(prior); prior != "" {
		line = "在" + codingQuoteWorkName(prior) + "里，" + line
	}
	if written {
		return "你想要" + line + "。我将先看清相关代码再作答。"
	}
	return "你想要" + line + "。我将先看清相关代码再作答，这一步只读不改文件。"
}

// codingQuestionQuote keeps the question name short enough for the chat
// bubble. A pasted paragraph must not become the whole reply. Corner quotes
// are stripped so the wrapper stays one pair.
func codingQuestionQuote(userText string) string {
	q := strings.TrimSpace(strings.TrimRight(strings.TrimSpace(userText), "？?。！! "))
	if q == "" {
		q = strings.TrimSpace(userText)
	}
	q = strings.NewReplacer("「", "", "」", "").Replace(q)
	q = strings.TrimSpace(q)
	if q == "" {
		q = strings.TrimSpace(userText)
	}
	const maxRunes = 80
	if utf8.RuneCountInString(q) <= maxRunes {
		return q
	}
	runes := []rune(q)
	window := trimUnbalancedCodingParens(trimCodingSnippetToBoundary(runes[:maxRunes]))
	out := strings.TrimRight(strings.TrimSpace(string(window)), " ，,、：:；;—")
	if utf8.RuneCountInString(out) < 8 {
		out = strings.TrimSpace(string(runes[:maxRunes]))
	}
	return out + "…"
}

// codingOpeningTaskCommand is the command typed when the coding task is
// created. Later turns already have a summary, written files, or a turn
// count. A stored title that names other work is a follow-up, not this
// opening command. A title that is only the leading clause of this same
// command is still the opening command. A continue cue resumes; it is not
// a new task.
func codingOpeningTaskCommand(userText string, mem stickyCodingWorkbenchMemory) bool {
	judged := codingTypedRequest(userText)
	// A file drop with no caption is still the opening command. The path
	// is not a different task, and a short stored title is this task.
	attachmentOnly := strings.TrimSpace(judged) == "" && codingDroppedHostAttachment(userText)
	if strings.TrimSpace(judged) == "" && !attachmentOnly {
		return false
	}
	if !attachmentOnly && codingWorkbenchContinueCue(judged) {
		return false
	}
	if mem.TurnCount > 0 || len(mem.FilesCreated) > 0 || len(mem.FilesModified) > 0 {
		return false
	}
	if strings.TrimSpace(mem.LastSummary) != "" {
		return false
	}
	if codingRequestWorkName(mem, judged) != "" || codingClosedRequirementSnippet(mem.SessionPlan) != "" {
		if attachmentOnly {
			if codingClosedRequirementSnippet(mem.SessionPlan) != "" {
				return false
			}
		} else if !codingStoredTitleIsThisCommand(mem, judged) {
			return false
		}
	}
	return true
}

// codingOpeningTaskNeedsAnalysis is an opening implementation (or a host
// command) whose reply should explain the task. An inquiry and a project
// launch already have a host sentence.
func codingOpeningTaskNeedsAnalysis(userText string, mem stickyCodingWorkbenchMemory, decision codingRequestDecision) bool {
	if decision.Kind == codingRequestInquiry {
		return false
	}
	if decision.Kind == codingRequestOperational && decision.Acceptance != codingOperationalAcceptanceCommand {
		return false
	}
	return codingOpeningTaskCommand(userText, mem)
}

// codingDescribeOpeningTask is the offline analysis of a new task's first
// command. It names the goal, the boundary, and that a plan comes next.
// The plan approval text is appended after this paragraph, so the analysis
// stays on screen when the plan arrives.
func codingDescribeOpeningTask(ask string) string {
	ask = strings.TrimSpace(strings.TrimRight(strings.TrimSpace(ask), "。！？!? "))
	ask = strings.NewReplacer("「", "", "」", "").Replace(ask)
	ask = strings.TrimSpace(ask)
	if ask == "" {
		return ""
	}
	return "你想要「" + ask + "」。" + codingPlanNextBeat
}

// codingNoStoredGoalContinue is the continue reply when the session has no
// goal text left to name. An understanding that peels down to only the
// voice envelope is the same situation.
func codingNoStoredGoalContinue() string {
	return "你想要接着做上次停下的事。我将先看清当前项目里相关的实现和约束，再按你这次的要求修改并验证。"
}

// codingContinueStoredGoal is the continue reply for a stored requirement.
// SessionPlan is seeded from the previous understanding. The goal is the
// span after the same unquoted want the voice gate counts, through the
// trailing action beat. A preamble such as 好的，你想要 is not the goal.
// 我将 inside the goal is content: only the trailing action beat is removed.
func codingContinueStoredGoal(sentence string) string {
	sentence = strings.TrimSpace(strings.TrimRight(strings.TrimSpace(sentence), "。．."))
	peeled, actionGone := codingTrimTrailingActionSentences(sentence)
	if goal, ok := codingGoalAfterWant(peeled, actionGone); ok {
		sentence = goal
	} else {
		sentence = peeled
	}
	sentence = strings.Trim(sentence, " 。．.，,")
	if sentence == "" {
		return codingNoStoredGoalContinue()
	}
	lead := ""
	if r, _ := utf8.DecodeRuneInString(sentence); r < 128 && unicode.IsLetter(r) {
		lead = " "
	}
	return "你想要" + lead + sentence + "。我将从上次停下的地方接着做。"
}

// codingGoalAfterWant removes the voice want. Once the action beat is gone,
// everything before that want is preamble and the remainder is the goal.
// Without an action beat, a want in the first sentence still drops its
// opener, and a want in a later sentence drops only the token so earlier
// sentences stay.
func codingGoalAfterWant(s string, actionPeeled bool) (string, bool) {
	at, rest, ok := codingFirstVoiceWant(s)
	if !ok {
		return "", false
	}
	rest = strings.Trim(strings.TrimSpace(rest), " 。．.，,")
	if actionPeeled || !codingPrefixHasSentence(s[:at]) {
		return rest, true
	}
	head := codingSentenceHeadBefore(s, at)
	if head == "" || rest == "" {
		if head == "" {
			return rest, true
		}
		return head, true
	}
	return codingJoinKeptGoal(head, rest), true
}

// codingPrefixHasSentence reports a sentence end before the want. The ASCII
// marks follow codingSplitLastSentence, so v1.2 is not a boundary.
func codingPrefixHasSentence(prefix string) bool {
	for i := 0; i < len(prefix); {
		r, size := utf8.DecodeRuneInString(prefix[i:])
		switch r {
		case '。', '．', '！', '？', '\n':
			return true
		case '.', '!', '?':
			if i+size < len(prefix) && prefix[i+size] == ' ' {
				return true
			}
		}
		i += size
	}
	return false
}

// codingSentenceHeadBefore keeps complete sentences that end before at.
func codingSentenceHeadBefore(s string, at int) string {
	bestEnd := -1
	for i := 0; i < at && i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		end := -1
		switch r {
		case '。', '．', '！', '？', '\n':
			end = i + size
		case '.', '!', '?':
			if i+size < len(s) && s[i+size] == ' ' {
				end = i + size + 1
			}
		}
		if end > 0 && end <= at {
			bestEnd = end
		}
		i += size
	}
	if bestEnd < 0 {
		return ""
	}
	return strings.TrimSpace(s[:bestEnd])
}

func codingJoinKeptGoal(head, rest string) string {
	hr, _ := utf8.DecodeLastRuneInString(head)
	rr, _ := utf8.DecodeRuneInString(rest)
	if (hr == '.' || hr == '!' || hr == '?') && rr < 128 && unicode.IsLetter(rr) {
		return head + " " + rest
	}
	return head + rest
}

// codingFoldPrefixAtBoundary matches prefix only when it ends on a word
// boundary. "you want" must not eat "you wanted", and "i will" must not
// eat "i willfully".
func codingFoldPrefixAtBoundary(s, prefix string) (string, bool) {
	if len(s) < len(prefix) || !strings.EqualFold(s[:len(prefix)], prefix) {
		return "", false
	}
	rest := s[len(prefix):]
	if rest == "" {
		return "", true
	}
	r, _ := utf8.DecodeRuneInString(rest)
	if unicode.IsLetter(r) {
		return "", false
	}
	return rest, true
}

// codingTrimTrailingActionSentences drops the action beat from the end.
// A sentence that starts with 我将 / I will / I'll goes away. A comma-joined
// beat in the last sentence ("天气，我将…") goes away from that token, using
// the same outside-quote boundary as the voice gate. An earlier sentence
// stays, and 我将 inside the goal is not a beat. The bool is true when an
// action beat was removed.
func codingTrimTrailingActionSentences(s string) (string, bool) {
	s = strings.TrimSpace(s)
	peeled := false
	for s != "" {
		boundary, seg := codingSplitLastSentence(s)
		cut := codingUnquotedActionAt(seg, codingActionToken)
		if cut < 0 {
			return s, peeled
		}
		peeled = true
		if cut == 0 {
			if boundary < 0 {
				return "", true
			}
			s = strings.TrimSpace(strings.TrimRight(s[:boundary], "。．.！？!?"))
			continue
		}
		kept := strings.TrimSpace(seg[:cut])
		if boundary < 0 {
			return kept, true
		}
		punct, _ := utf8.DecodeRuneInString(s[boundary:])
		return strings.TrimSpace(s[:boundary] + string(punct) + kept), true
	}
	return "", peeled
}

func codingActionToken(rest string) bool {
	return strings.HasPrefix(rest, "我将") || codingStartsWithEnglishAction(rest)
}

func codingStartsWithEnglishAction(s string) bool {
	_, will := codingFoldPrefixAtBoundary(s, "i will")
	_, plain := codingFoldPrefixAtBoundary(s, "i'll")
	_, curly := codingFoldPrefixAtBoundary(s, "i’ll")
	return will || plain || curly
}

// codingSplitLastSentence returns the byte index of the boundary before the
// last sentence, and that sentence. boundary < 0 means s is one sentence.
// An ASCII mark counts only when a space follows, so v1.2 stays one token.
func codingSplitLastSentence(s string) (boundary int, seg string) {
	best, bestSkip := -1, 0
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		skip := size
		split := false
		switch r {
		case '。', '．', '！', '？', '\n':
			split = true
		case '.', '!', '?':
			if i+size < len(s) && s[i+size] == ' ' {
				split = true
				skip = size + 1
			}
		}
		if split && strings.TrimSpace(s[i+skip:]) != "" {
			best = i
			bestSkip = skip
		}
		i += size
	}
	if best < 0 {
		return -1, strings.TrimSpace(s)
	}
	return best, strings.TrimSpace(s[best+bestSkip:])
}

// codingOpeningAnalysisUsable rejects a model reply that only repeats the
// command. The opening bubble has to add the deliverable and the boundary.
func codingOpeningAnalysisUsable(got, userText string) bool {
	got = strings.TrimSpace(got)
	userText = strings.TrimSpace(userText)
	// 16 is the shortest finished two-beat reply (a named want and a named
	// action). The old 24 floor discarded that shape and kept the host quote.
	if utf8.RuneCountInString(got) < 16 || strings.Contains(got, "其它先不动") {
		return false
	}
	// A path block must not keep a copy of the typed sentence. The quote
	// check below still sees the original text, including the path and OCR.
	instruction := codingTypedRequest(userText)
	if instruction == "" && !codingDroppedHostAttachment(userText) {
		instruction = userText
	}
	peeled := got
	for _, prefix := range []string{"这次", "本次", "请", "先"} {
		peeled = strings.TrimSpace(strings.TrimPrefix(peeled, prefix))
	}
	if codingRestatementCopiesUser(got, instruction) || codingRestatementCopiesUser(peeled, instruction) {
		return false
	}
	command := normalizeCodingRestatementKey(instruction)
	body := normalizeCodingRestatementKey(got)
	// Quoting the command is fine when the reply adds its own account of the
	// outcome. A near-copy that only wraps the command is not an analysis.
	if command != "" && strings.Contains(body, command) && !codingReplyAddsOwnAccount(got, instruction) {
		return false
	}
	if codingAnalysisQuotesSuppliedBody(got, userText) {
		return false
	}
	// The opening bubble is the understanding the user reads. A paraphrase
	// that skips the two beats is weaker than the host sentence.
	if !codingUnderstandingVoiceFor(got, instruction) {
		return false
	}
	return true
}

// codingAnalysisQuotesSuppliedBody rejects an opening analysis that pastes
// the document after the colon, a file path, or an OCR/extract body.
// Quoting the requirement is fine: a window that also appears on the
// instruction side is not a leak. Quoting the supplied body is not.
func codingAnalysisQuotesSuppliedBody(got, userText string) bool {
	instruction, attached := codingSeparateOpeningInput(userText)
	left, tail, ok := codingSplitColonBody(instruction)
	if ok && codingQuotesSecret(got, tail, left, false) {
		return true
	}
	if codingQuotesSecret(got, strings.Join(attached.paths, "\n"), instruction, true) {
		return true
	}
	for _, body := range codingMarkedBodies(userText, "--- image_ocr: begin ---", "--- image_ocr: end ---") {
		if codingQuotesSecret(got, body, instruction, false) {
			return true
		}
	}
	for _, body := range codingMarkedBodies(userText, "--- auto_extract: begin ", "--- auto_extract: end ") {
		if codingQuotesSecret(got, body, instruction, false) {
			return true
		}
	}
	return false
}

func codingQuotesSecret(got, secret, allow string, pathOnly bool) bool {
	runes := []rune(secret)
	if len(runes) < 8 {
		return false
	}
	limit := len(runes)
	if limit > 80 {
		limit = 80
	}
	for i := 0; i+8 <= limit; i++ {
		window := string(runes[i : i+8])
		if !codingQuoteWindowUseful(window) {
			continue
		}
		if pathOnly && !strings.Contains(window, `\`) && !strings.Contains(window, "/") {
			continue
		}
		if allow != "" && strings.Contains(allow, window) {
			continue
		}
		if strings.Contains(got, window) {
			return true
		}
	}
	return false
}

func codingQuoteWindowUseful(window string) bool {
	n := 0
	for _, r := range window {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			n++
		}
	}
	return n >= 4
}

func codingMarkedBodies(text, begin, end string) []string {
	var out []string
	for text != "" {
		i := strings.Index(text, begin)
		if i < 0 {
			return out
		}
		rest := text[i+len(begin):]
		if nl := strings.Index(rest, "\n"); nl >= 0 {
			rest = rest[nl+1:]
		}
		j := strings.Index(rest, end)
		if j < 0 {
			return out
		}
		if body := strings.TrimSpace(rest[:j]); body != "" {
			out = append(out, body)
		}
		text = rest[j+len(end):]
	}
	return out
}

// codingAttachedInput is the desktop file-picker block on this turn.
// The opening analysis names the kind and does not quote the paths.
type codingAttachedInput struct {
	images  int
	files   int
	ocr     bool
	extract bool
	paths   []string
}

func (a codingAttachedInput) imageMaterial() bool { return a.images > 0 || a.ocr }
func (a codingAttachedInput) fileMaterial() bool  { return a.files > 0 || a.extract }
func (a codingAttachedInput) has() bool           { return a.imageMaterial() || a.fileMaterial() }

func (a codingAttachedInput) askLabel() string {
	if !a.has() {
		return ""
	}
	if a.imageMaterial() && a.fileMaterial() {
		return "处理附上的图片和文件"
	}
	if a.imageMaterial() {
		return "处理附上的图片"
	}
	return "处理附上的文件"
}

func codingAttachedAsk(userText string) string {
	_, attached := codingSeparateOpeningInput(userText)
	return attached.askLabel()
}

// codingSeparateOpeningInput returns the user-authored instruction and the
// attachment the composer appended. stripHostAttachmentSections is the same
// cut interrupt routing already uses.
func codingSeparateOpeningInput(userText string) (string, codingAttachedInput) {
	var attached codingAttachedInput
	attached.paths = codingPickerPaths(userText)
	for _, path := range attached.paths {
		if isLocalImagePathExtension(filepath.Ext(path)) {
			attached.images++
		} else {
			attached.files++
		}
	}
	attached.ocr = strings.Contains(userText, "--- image_ocr: begin ---")
	attached.extract = strings.Contains(userText, "--- auto_extract: begin ")
	return stripHostAttachmentSections(userText), attached
}

func codingPickerPaths(userText string) []string {
	cut := -1
	markerLen := 0
	for _, marker := range []string{filePathPromptPrefix, filePathPromptPrefixHistorical} {
		if idx := strings.Index(userText, marker); idx >= 0 && (cut < 0 || idx < cut) {
			cut = idx
			markerLen = len(marker)
		}
	}
	if cut < 0 {
		return nil
	}
	var paths []string
	for _, line := range strings.Split(userText[cut+markerLen:], "\n") {
		trimmed := strings.TrimSpace(strings.TrimPrefix(line, "-"))
		if trimmed == "" {
			continue
		}
		switch classifyLocalImagePathLine(trimmed) {
		case localImagePathLineInstruction:
			return paths
		case localImagePathLineImagePath:
			paths = append(paths, trimmed)
			continue
		}
		if strings.HasPrefix(trimmed, "For image files,") || strings.HasPrefix(trimmed, "---") {
			return paths
		}
		if codingPickerDocumentExtension(filepath.Ext(trimmed)) || strings.Contains(trimmed, `\`) || strings.Contains(trimmed, "/") {
			paths = append(paths, trimmed)
			continue
		}
		if len(paths) > 0 {
			return paths
		}
	}
	return paths
}

func codingPickerDocumentExtension(ext string) bool {
	switch strings.ToLower(ext) {
	case ".pdf", ".doc", ".docx", ".xls", ".xlsx", ".csv", ".ppt", ".pptx", ".txt", ".md", ".markdown":
		return true
	default:
		return false
	}
}

// codingDroppedHostAttachment reports a host-appended picker, OCR, or
// extract section. The words before that section are the typed request,
// even when there are none.
func codingDroppedHostAttachment(userText string) bool {
	for _, marker := range []string{filePathPromptPrefix, filePathPromptPrefixHistorical} {
		if strings.Contains(userText, marker) {
			return true
		}
	}
	return strings.Contains(userText, "--- image_ocr: begin ---") || strings.Contains(userText, "--- auto_extract: begin ")
}

// codingTaskItemTitle is the short title for a TaskItem built from a user
// request. It must never be truncateRunesV2(userText, N): the host-appended
// attachment block ("[用户选择的本地文件路径]" + path) sits at the end of the
// raw text, so a blind rune cut can leave a broken path such as
// "C:\...\maclaw-paste\p" in the task title and the coding prompt's Goal
// section. Use the user-authored instruction instead, and name the attachment
// kind when the turn carried nothing but files.
func codingTaskItemTitle(userText string) string {
	typed := codingTypedRequest(userText)
	if typed == "" {
		if attached := codingAttachedAsk(userText); attached != "" {
			typed = attached
		}
	}
	if typed == "" {
		typed = "执行编程任务"
	}
	return truncateRunesV2(typed, 80)
}

// codingTypedRequest is the user-authored text. An attached file-picker
// block is removed. Attachment-only turns return empty so a later echo
// cannot quote the path.
func codingTypedRequest(userText string) string {
	authored, attached := codingSeparateOpeningInput(userText)
	authored = strings.TrimSpace(authored)
	if authored != "" {
		return authored
	}
	if attached.has() || codingDroppedHostAttachment(userText) {
		return ""
	}
	return strings.TrimSpace(userText)
}

func codingAttachedPromptNotes(attached codingAttachedInput) []string {
	var notes []string
	if attached.images > 0 {
		notes = append(notes, "Attached images: "+strconv.Itoa(attached.images)+". They are input for the requirement. Do not invent what they show, and do not quote their paths.")
	} else if attached.ocr {
		notes = append(notes, "An image text transcript is attached as input. Do not quote it.")
	}
	if attached.files > 0 {
		notes = append(notes, "Attached files: "+strconv.Itoa(attached.files)+". They are input for the requirement. Do not quote their paths or contents.")
	} else if attached.extract {
		notes = append(notes, "An extracted document is attached as input. Do not quote it.")
	}
	return notes
}

func codingDescribeNewAsk(name, ask string) string {
	ask = strings.TrimSpace(ask)
	if ask == "" {
		return ""
	}
	// 你想要这次再收紧阈值 does not name the want. 这次 stays only when the
	// user wrote it. Scope stays in 其它先不动.
	tail := "，其它先不动"
	if codingAskAlreadyCoversTheRest(ask) {
		tail = ""
	}
	return "你想要" + codingDescribeNamedLine(name, ask+tail) + "。我将按这个范围修改并验证。"
}

// codingDescribePlannedFollowUp is the stand-in when the classifier already
// said this follow-up needs a plan and the understanding model returned
// nothing. The next thing the user sees is that plan, so the sentence does
// not shrink the request into a one-line local edit.
func codingDescribePlannedFollowUp(name, ask string) string {
	ask = strings.TrimSpace(strings.TrimRight(strings.TrimSpace(ask), "。！？!?"))
	if ask == "" {
		return ""
	}
	return "你想要" + codingDescribeNamedLine(name, ask) + "。" + codingPlanNextBeat
}

func codingDescribeNamedLine(name, ask string) string {
	line := ask
	if name = strings.TrimSpace(name); name != "" {
		sep := ""
		switch {
		case strings.HasPrefix(ask, "请"), strings.HasPrefix(ask, "继续"),
			strings.HasPrefix(ask, "先"), strings.HasPrefix(ask, "把"),
			strings.HasPrefix(ask, "这次"), strings.HasPrefix(ask, "本次"):
			sep = "，"
		}
		line = "在" + codingQuoteWorkName(name) + "里" + sep + line
	}
	return line
}

func codingAskAlreadyCoversTheRest(ask string) bool {
	for _, marker := range []string{"全部", "所有", "都做", "都查", "都改", "剩下的都"} {
		if strings.Contains(ask, marker) {
			return true
		}
	}
	return false
}

// codingOpeningAnalysisUserPrompt is the opening-analysis user prompt. When
// the command already splits into a requirement, a constraint, and a
// supplied body, those parts are named so the model analyzes them instead
// of repeating the task title.
func codingOpeningAnalysisUserPrompt(userText string, mem stickyCodingWorkbenchMemory) string {
	instruction, attached := codingSeparateOpeningInput(userText)
	shown := codingRedactSuppliedBody(instruction)
	mem.SessionPlan = codingRedactSuppliedBody(mem.SessionPlan)
	base := buildCodingUnderstandingUserPrompt(shown, mem)
	var notes []string
	if goal, constraint, extra, more, material := codingOpeningGoalPastTitle(instruction, mem); goal != "" {
		notes = append(notes, "Requirement: "+goal)
		if constraint != "" {
			notes = append(notes, "Constraint (how to do it, not a second task): "+constraint)
		}
		if named := codingNamedRemainder(extra); named != "" {
			notes = append(notes, "Also in scope: "+named)
		} else if more {
			notes = append(notes, "The requirement continues past that first clause. Keep the remainder in scope.")
		}
		if material {
			notes = append(notes, "The colon body is input material. Say what it is for. Do not quote it.")
		}
	} else if codingSuppliedBody(instruction) != "" {
		notes = append(notes, "The colon body is input material. Say what it is for. Do not quote it.")
	}
	if strings.TrimSpace(instruction) == "" {
		if name := codingShortWorkName(mem.SessionPlan); name != "" {
			notes = append(notes, "Requirement: "+name)
		}
	}
	notes = append(notes, codingAttachedPromptNotes(attached)...)
	if len(notes) == 0 {
		return base
	}
	return base + "\n\nSeparated for this analysis:\n" + strings.Join(notes, "\n")
}

// codingRedactSuppliedBody replaces a pasted colon body with a length note.
// Only the model prompt uses it. The chat sentence does not.
func codingRedactSuppliedBody(s string) string {
	left, tail, ok := codingSplitColonBody(s)
	if !ok {
		return s
	}
	lines := strings.Count(tail, "\n") + 1
	return left + "：［已附正文，" + strconv.Itoa(utf8.RuneCountInString(tail)) + "字，" + strconv.Itoa(lines) + "行，此处不引用］"
}

func buildCodingUnderstandingUserPrompt(userText string, mem stickyCodingWorkbenchMemory) string {
	var b strings.Builder
	b.WriteString("User request:\n")
	b.WriteString(strings.TrimSpace(userText))
	if s := strings.TrimSpace(mem.SessionPlan); s != "" {
		b.WriteString("\n\nSession goal:\n")
		b.WriteString(truncateRunesV2(s, 400))
	}
	if s := strings.TrimSpace(mem.LastSummary); s != "" {
		b.WriteString("\n\nPrevious turn result:\n")
		b.WriteString(truncateRunesV2(s, 600))
	}
	if len(mem.FilesCreated) > 0 {
		b.WriteString("\n\nFiles created earlier: ")
		b.WriteString(strings.Join(mem.FilesCreated, ", "))
	}
	if len(mem.FilesModified) > 0 {
		files := uniqueSortedSubAgentStrings(mem.FilesModified)
		if len(files) > 12 {
			files = files[:12]
		}
		b.WriteString("\n\nFiles modified earlier: ")
		b.WriteString(strings.Join(files, ", "))
	}
	if codingSessionHasImplementationTrajectory(mem) {
		b.WriteString("\n\nSession record: project files were already written in this session. The workspace is not read-only. Restate only the current request.")
	}
	return b.String()
}

func codingRequestShouldRestateEarly(userText string) bool {
	return strings.TrimSpace(userText) != "" && !codingRequestLooksExplicitWorkspaceClear(userText)
}

// codingRequestUnderstandingKeepsHostFallback reports a host restatement that
// must not be replaced by the restatement model. Inquiry and a project launch
// already say what this turn will do. The sentence came from the request
// decision, and a second model pass would guess it again from the wording.
func codingRequestUnderstandingKeepsHostFallback(userText string, mem stickyCodingWorkbenchMemory, decision codingRequestDecision) bool {
	if decision.Kind == codingRequestInquiry || (decision.Kind == codingRequestOperational && decision.Acceptance != codingOperationalAcceptanceCommand) {
		return true
	}
	// A short continue keeps the host resume. A real change is asked in
	// publishCodingRequestUnderstanding first; this lock only stops a later
	// pass from replacing that sentence. The restatement model also sees the
	// previous turn, which may describe a rejected inquiry as read-only.
	text := codingTypedRequest(userText)
	if text == "" && !codingDroppedHostAttachment(userText) {
		text = strings.TrimSpace(userText)
	}
	if utf8.RuneCountInString(text) > 48 {
		return false
	}
	prior := codingRequestWorkName(mem, text)
	if codingSessionHasImplementationTrajectory(mem) && prior != "" {
		return true
	}
	// A bare continue may still be refined when the only context is a title.
	// A new short ask keeps its host sentence when the model returned nothing.
	if codingWorkbenchContinueCue(text) {
		return codingClosedRequirementSnippet(mem.SessionPlan) != ""
	}
	return codingClosedRequirementSnippet(mem.SessionPlan) != "" || prior != ""
}

// codingUnderstandingLLM overrides the short model call behind the visible
// understanding. Nil uses one lightweight attempt. A test sets it and restores nil.
var codingUnderstandingLLM func(cfg corelib.MaclawLLMConfig, systemPrompt, userText string, timeoutSec int) string

func (h *IMMessageHandler) codingUnderstandingSystemPrompt(systemPrompt string) string {
	return agent.AppendResponseLanguageRules(systemPrompt, h.promptResponseLanguage(nil))
}

func (h *IMMessageHandler) callCodingUnderstandingLLM(cfg corelib.MaclawLLMConfig, systemPrompt, userText string, timeoutSec int) string {
	systemPrompt = h.codingUnderstandingSystemPrompt(systemPrompt)
	if codingUnderstandingLLM != nil {
		return codingUnderstandingLLM(cfg, systemPrompt, userText, timeoutSec)
	}
	// One attempt. A second transport retry, with its sleep, holds the bubble
	// on a call that already has a host sentence to show.
	return h.callLightweightLLMOnce(cfg, systemPrompt, userText, timeoutSec)
}

// A shared run of this many normalized runes is the user's sentence, not a
// noun both sides need (linux, the parser). Only the opening is scanned, so
// a long spec does not pay for a second model call.
const (
	codingUnderstandingCopiedRunes = 24
	codingUnderstandingCopiedScan  = 80
)

func codingUnderstandingCopiesClause(reply, userText string) bool {
	instruction := strings.TrimSpace(codingTypedRequest(userText))
	if instruction == "" {
		instruction = strings.TrimSpace(userText)
	}
	command := []rune(normalizeCodingRestatementKey(instruction))
	if len(command) > codingUnderstandingCopiedScan {
		command = command[:codingUnderstandingCopiedScan]
	}
	if len(command) < codingUnderstandingCopiedRunes {
		return false
	}
	return codingLongestSharedRun(command, []rune(normalizeCodingRestatementKey(reply))) >= codingUnderstandingCopiedRunes
}

func codingLongestSharedRun(a, b []rune) int {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	best := 0
	for i := range a {
		for j := range cur {
			cur[j] = 0
		}
		for j := range b {
			if a[i] != b[j] {
				continue
			}
			cur[j+1] = prev[j] + 1
			if cur[j+1] > best {
				best = cur[j+1]
			}
		}
		prev, cur = cur, prev
	}
	return best
}

// codingFollowUpNeedsModelUnderstanding is a later change the user should
// read in the model's own words. An opening command, an inquiry, a project
// launch, a continue, and a file drop with no caption already have a host
// sentence.
func codingFollowUpNeedsModelUnderstanding(userText string, mem stickyCodingWorkbenchMemory, decision codingRequestDecision) bool {
	if codingOpeningTaskNeedsAnalysis(userText, mem, decision) {
		return false
	}
	if decision.Kind == codingRequestInquiry {
		return false
	}
	if decision.Kind == codingRequestOperational && decision.Acceptance != codingOperationalAcceptanceCommand {
		return false
	}
	if decision.Kind != codingRequestImplementation && decision.Kind != codingRequestOperational {
		return false
	}
	text := strings.TrimSpace(codingTypedRequest(userText))
	if text == "" || codingWorkbenchContinueCue(text) {
		return false
	}
	return true
}

// codingFollowUpUnderstandingUsable rejects a reply that only wraps the
// command in the host template. The bubble has to say what will change.
func codingFollowUpUnderstandingUsable(got, userText string, mem stickyCodingWorkbenchMemory) bool {
	got = strings.TrimSpace(got)
	if utf8.RuneCountInString(got) < 16 {
		return false
	}
	if strings.Contains(got, "其它先不动") || strings.Contains(got, "按这个范围修改并验证") || strings.Contains(got, "按这些要求修改并验证") {
		return false
	}
	instruction := strings.TrimSpace(codingTypedRequest(userText))
	if instruction == "" {
		instruction = strings.TrimSpace(userText)
	}
	if codingRestatementCopiesUser(got, instruction) {
		return false
	}
	command := normalizeCodingRestatementKey(instruction)
	body := normalizeCodingRestatementKey(got)
	// Twelve runes is a whole clause. A shorter ask can stay as the noun.
	// A longer ask can be named too, when the reply adds its own account of
	// what will change. A wrapper that only repeats the command, or the
	// stored work name around it, is the host echo.
	if utf8.RuneCountInString(command) >= 12 && command != "" && strings.Contains(body, command) && !codingReplyAddsOwnAccount(got, instruction, codingRequestWorkName(mem, instruction)) {
		return false
	}
	if codingAnalysisQuotesSuppliedBody(got, userText) {
		return false
	}
	if codingSessionHasImplementationTrajectory(mem) && codingAnnouncesReadOnlyTurn(got) {
		return false
	}
	return codingUnderstandingVoiceFor(got, userText)
}

// codingAnnouncesReadOnlyTurn is the host policy sentence. 不改文件名,
// 不改文件内容, and 不改源代码路径 name a scope, so a following letter keeps
// the reply. 只读不改 is the policy even when 文件 follows it.
func codingAnnouncesReadOnlyTurn(s string) bool {
	if strings.Contains(s, "只读不改") {
		return true
	}
	return codingPolicyPhraseEnds(s, "不改源代码") || codingPolicyPhraseEnds(s, "不改文件")
}

func codingPolicyPhraseEnds(s, phrase string) bool {
	rest := s
	for {
		i := strings.Index(rest, phrase)
		if i < 0 {
			return false
		}
		tail := rest[i+len(phrase):]
		if tail == "" {
			return true
		}
		r, _ := utf8.DecodeRuneInString(tail)
		if !unicode.Is(unicode.Han, r) && !unicode.IsLetter(r) {
			return true
		}
		rest = tail
	}
}

func (h *IMMessageHandler) llmCodingRequestRestatement(userID, userText string, mem stickyCodingWorkbenchMemory) string {
	if h == nil {
		return ""
	}
	if codingUnderstandingLLM == nil && h.client == nil {
		return ""
	}
	cfg := corelib.MaclawLLMConfig{}
	if codingUnderstandingLLM == nil {
		cfg = h.codingLightweightConfigForSession(userID)
		if strings.TrimSpace(cfg.URL) == "" || strings.TrimSpace(cfg.Model) == "" {
			return ""
		}
	}
	prompt := buildCodingUnderstandingUserPrompt(userText, mem)
	firstRaw := h.callCodingUnderstandingLLM(cfg, codingRequestUnderstandingSystemPrompt, prompt, 20)
	first := codingFollowUpUnderstandingText(firstRaw, userText, mem)
	if first != "" && !codingFollowUpUnderstandingNeedsRewrite(first, userText, mem) {
		return first
	}
	// An empty transport result has nothing to correct. A copied or unusable
	// reply gets one more ask, then the host sentence if that also fails.
	// A reply that already says what will change is not asked again: naming
	// a long request shares a clause with it by itself.
	if strings.TrimSpace(firstRaw) == "" {
		return ""
	}
	secondRaw := h.callCodingUnderstandingLLM(cfg, codingRequestUnderstandingSystemPrompt, prompt+"\n\nThe previous reply was rejected. It copied the user's sentence or a stock ending. Say the outcome in your own words. Keep the 你想要 then 我将 shape.", 20)
	second := codingFollowUpUnderstandingText(secondRaw, userText, mem)
	if second != "" && !codingFollowUpUnderstandingNeedsRewrite(second, userText, mem) {
		return second
	}
	if first != "" {
		return first
	}
	return second
}

// codingUnderstandingAddedRunes is how much must remain after the quoted
// command, the 你想要 / 我将 frame, the stored work name, and the host's
// own process sentences are removed. Repeating the command, the task
// title, or a sentence the host would have written is not an account of
// the outcome. Opening analysis uses the same bar and passes no stored name.
const codingUnderstandingAddedRunes = 20

// codingUnderstandingKnownRunes is the shortest stored title removed from
// the surplus. A shorter name cannot fill the bar on its own, and stripping
// it would eat the same word inside the account.
const codingUnderstandingKnownRunes = 8

var codingUnderstandingVoiceFrames = []string{"你想要", "我将", "youwant", "iwill"}

// codingUnderstandingHostClauses are the fixed beats the host already says.
// Longer clauses come first so a shorter clause inside one is not left behind.
// They are not a list of user intents.
var codingUnderstandingHostClauses = []string{
	"先对照当前项目整理开发计划",
	"先看清当前项目里相关的实现和约束",
	"再按你这次的要求修改并验证",
	"按你这次的要求修改并验证",
	"按这些要求修改并验证",
	"按这个范围修改并验证",
	"从上次停下的地方接着做",
	"先看清相关代码再作答",
	"这一步只读不改文件",
	"确认前不改文件",
	"这一步不改源代码",
	"先启动它核对结果",
	"其余要求一并处理",
	"只做提到的事",
	"其它先不动",
}

func codingReplyAddsOwnAccount(got, instruction string, known ...string) bool {
	command := normalizeCodingRestatementKey(instruction)
	body := normalizeCodingRestatementKey(got)
	if command == "" || !strings.Contains(body, command) {
		return false
	}
	// The command goes first. A stored title that sits inside the command
	// must not be cut out of it, or the leftover pieces of the command
	// would count as the account.
	body = strings.ReplaceAll(body, command, "")
	for _, frame := range codingUnderstandingVoiceFrames {
		body = strings.ReplaceAll(body, frame, "")
	}
	for _, phrase := range known {
		phrase = normalizeCodingRestatementKey(phrase)
		if phrase == "" || phrase == command || utf8.RuneCountInString(phrase) < codingUnderstandingKnownRunes {
			continue
		}
		body = strings.ReplaceAll(body, phrase, "")
	}
	for _, clause := range codingUnderstandingHostClauses {
		body = strings.ReplaceAll(body, normalizeCodingRestatementKey(clause), "")
	}
	return utf8.RuneCountInString(body) >= codingUnderstandingAddedRunes
}

// codingFollowUpUnderstandingNeedsRewrite is the second model call. A shared
// clause is rewritten only when the reply has not already said what will
// change. A lightly edited paste, and a paste wrapped in the task title, still is.
func codingFollowUpUnderstandingNeedsRewrite(reply, userText string, mem stickyCodingWorkbenchMemory) bool {
	if !codingUnderstandingCopiesClause(reply, userText) {
		return false
	}
	instruction := strings.TrimSpace(codingTypedRequest(userText))
	if instruction == "" {
		instruction = strings.TrimSpace(userText)
	}
	return !codingReplyAddsOwnAccount(reply, instruction, codingRequestWorkName(mem, instruction))
}

func codingFollowUpUnderstandingText(raw, userText string, mem stickyCodingWorkbenchMemory) string {
	got := parseCodingRequestRestatement(raw)
	if got == "" {
		// A fast model often skips the JSON wrapper and returns the two beats.
		got = codingUnderstandingProse(raw)
	}
	if got == "" {
		// The sentence is in the document, but the document is not strict JSON:
		// another field name, a raw newline, or a trailing comma. A present
		// restatement that fails the check is not replaced by a sibling field.
		got = codingUnderstandingInsideJSON(raw)
	}
	if !codingFollowUpUnderstandingUsable(got, userText, mem) {
		return ""
	}
	return truncateRunesV2(got, codingRequestUnderstandingMaxRunes)
}

// codingUnderstandingProse keeps a bare two-beat reply. A reply that is
// itself a JSON object stays on the parser. A sentence may still name a
// brace, such as a format placeholder, and that sentence is the reply.
func codingUnderstandingProse(raw string) string {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "```") {
		raw = strings.TrimPrefix(raw, "```")
		raw = strings.TrimPrefix(raw, "json")
		raw = strings.TrimPrefix(raw, "JSON")
		if i := strings.LastIndex(raw, "```"); i >= 0 {
			raw = raw[:i]
		}
		raw = strings.TrimSpace(raw)
	}
	if raw == "" || strings.HasPrefix(raw, "{") {
		return ""
	}
	at, _, ok := codingFirstVoiceWant(raw)
	if !ok || at < 0 {
		return ""
	}
	prose := strings.TrimSpace(raw[at:])
	if i := strings.Index(prose, "\n\n"); i >= 0 {
		prose = strings.TrimSpace(prose[:i])
	}
	if n := utf8.RuneCountInString(prose); n < 16 || n > codingRequestUnderstandingMaxRunes {
		return ""
	}
	return prose
}

// codingUnderstandingInsideJSON reads a two-beat sentence out of a JSON
// document the strict parser rejected. The bubble is that sentence.
func codingUnderstandingInsideJSON(raw string) string {
	sentences := codingUnderstandingJSONSentences(raw)
	if len(sentences) == 0 {
		return ""
	}
	return sentences[0]
}

// codingUnderstandingJSONSentences lists two-beat sentences in a loose JSON
// document. A restatement value comes first. Inside-JSON keeps that first
// sentence, so a sibling field cannot replace an unusable restatement.
func codingUnderstandingJSONSentences(raw string) []string {
	strs := codingScanJSONStrings(raw)
	var restatement, others []string
	for i, s := range strs {
		if s.key {
			continue
		}
		sentence := codingBareUnderstandingSentence(s.text)
		if sentence == "" {
			continue
		}
		if i > 0 && strs[i-1].key && strings.EqualFold(strings.TrimSpace(strs[i-1].text), "restatement") {
			restatement = append(restatement, sentence)
			continue
		}
		others = append(others, sentence)
	}
	return append(restatement, others...)
}

func codingBareUnderstandingSentence(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.TrimSpace(s)
	if i := strings.Index(s, "\n\n"); i >= 0 {
		s = strings.TrimSpace(s[:i])
	}
	at, _, ok := codingFirstVoiceWant(s)
	if !ok {
		return ""
	}
	s = strings.TrimSpace(s[at:])
	if n := utf8.RuneCountInString(s); n < 16 || n > codingRequestUnderstandingMaxRunes {
		return ""
	}
	if !codingUnderstandingVoice(s) {
		return ""
	}
	return s
}

type codingJSONString struct {
	text string
	key  bool
}

func codingScanJSONStrings(raw string) []codingJSONString {
	b := []byte(raw)
	var out []codingJSONString
	for i := 0; i < len(b); {
		if b[i] != '"' {
			i++
			continue
		}
		text, next, ok := codingScanJSONString(b, i)
		if !ok {
			i++
			continue
		}
		j := next
		for j < len(b) {
			switch b[j] {
			case ' ', '\n', '\r', '\t':
				j++
				continue
			}
			break
		}
		out = append(out, codingJSONString{text: text, key: j < len(b) && b[j] == ':'})
		i = next
	}
	return out
}

func codingScanJSONString(b []byte, i int) (string, int, bool) {
	if i >= len(b) || b[i] != '"' {
		return "", i, false
	}
	i++
	var buf strings.Builder
	for i < len(b) {
		c := b[i]
		if c == '\\' {
			if i+1 >= len(b) {
				return "", i, false
			}
			n := b[i+1]
			switch n {
			case '"', '\\', '/':
				buf.WriteByte(n)
			case 'n':
				buf.WriteByte('\n')
			case 'r':
				buf.WriteByte('\r')
			case 't':
				buf.WriteByte('\t')
			case 'u':
				if i+6 <= len(b) {
					r, err := strconv.ParseUint(string(b[i+2:i+6]), 16, 32)
					if err == nil && utf8.ValidRune(rune(r)) {
						buf.WriteRune(rune(r))
						i += 6
						continue
					}
				}
				buf.WriteByte(c)
				i++
				continue
			default:
				buf.WriteByte(n)
			}
			i += 2
			continue
		}
		if c == '"' {
			return buf.String(), i + 1, true
		}
		buf.WriteByte(c)
		i++
	}
	return "", i, false
}

// llmCodingOpeningTaskAnalysis asks the lightweight model for the opening
// task analysis. The strict copy/boundary filter keeps a generic paraphrase
// from replacing the host paragraph with weaker text.
func (h *IMMessageHandler) llmCodingOpeningTaskAnalysis(userID, userText string, mem stickyCodingWorkbenchMemory) string {
	if h == nil || h.client == nil {
		return ""
	}
	cfg := h.codingLightweightConfigForSession(userID)
	if strings.TrimSpace(cfg.URL) == "" || strings.TrimSpace(cfg.Model) == "" {
		return ""
	}
	systemPrompt := h.codingUnderstandingSystemPrompt(codingOpeningTaskUnderstandingSystemPrompt)
	got := parseCodingRequestRestatement(h.callLightweightLLM(cfg, systemPrompt, codingOpeningAnalysisUserPrompt(userText, mem), 20))
	if !codingOpeningAnalysisUsable(got, userText) {
		return ""
	}
	return truncateRunesV2(got, codingRequestUnderstandingMaxRunes)
}

func (h *IMMessageHandler) resolveCodingRequestUnderstanding(userText string, mem stickyCodingWorkbenchMemory, decision codingRequestDecision) string {
	if !codingRequestShouldRestate(decision, userText) {
		return ""
	}
	fallback := h.codingHostFallbackRestatement(userText, mem, decision)
	if codingFollowUpNeedsModelUnderstanding(userText, mem, decision) {
		if got := h.llmCodingRequestRestatement("", userText, mem); got != "" {
			return got
		}
		return fallback
	}
	if codingRequestUnderstandingKeepsHostFallback(userText, mem, decision) {
		return fallback
	}
	if got := h.llmCodingRequestRestatement("", userText, mem); got != "" {
		return got
	}
	return fallback
}

func (h *IMMessageHandler) publishCodingRequestUnderstanding(userID, userText string, mem stickyCodingWorkbenchMemory, decision codingRequestDecision, onToken func(string)) string {
	if isGoalSystemContinuation(userText) {
		return ""
	}
	if !codingRequestShouldRestateEarly(userText) {
		return ""
	}
	got := ""
	// Ask before the bubble is painted. The host paragraph is only the
	// stand-in when that call does not return a usable understanding.
	if codingOpeningTaskNeedsAnalysis(userText, mem, decision) {
		got = strings.TrimSpace(h.llmCodingOpeningTaskAnalysis(userID, userText, mem))
	} else if codingFollowUpNeedsModelUnderstanding(userText, mem, decision) {
		got = strings.TrimSpace(h.llmCodingRequestRestatement(userID, userText, mem))
	}
	if got == "" {
		got = strings.TrimSpace(h.codingHostFallbackRestatement(userText, mem, decision))
	}
	if got == "" {
		return ""
	}
	if strings.TrimSpace(userID) != "" {
		h.setStickyCodingRequirementRestatement(userID, got)
		h.emitCodingWorkbenchStepsUpdate(userID)
	}
	emitCodingRequestUnderstanding(onToken, got)
	return got
}

func (h *IMMessageHandler) refineCodingRequestUnderstanding(userID, userText string, mem stickyCodingWorkbenchMemory, decision codingRequestDecision) string {
	if isGoalSystemContinuation(userText) {
		return ""
	}
	// The bubble already is the understanding. A second call would swap it
	// for a different sentence just as the plan arrives.
	if codingOpeningTaskNeedsAnalysis(userText, mem, decision) || codingFollowUpNeedsModelUnderstanding(userText, mem, decision) {
		return strings.TrimSpace(mem.RequirementRestatement)
	}
	if !codingRequestShouldRestate(decision, userText) || codingRequestUnderstandingKeepsHostFallback(userText, mem, decision) {
		return strings.TrimSpace(mem.RequirementRestatement)
	}
	got := h.llmCodingRequestRestatement(userID, userText, mem)
	if got == "" {
		return strings.TrimSpace(mem.RequirementRestatement)
	}
	if strings.TrimSpace(userID) != "" {
		h.setStickyCodingRequirementRestatement(userID, got)
		h.emitCodingWorkbenchStepsUpdate(userID)
	}
	return got
}

func (h *IMMessageHandler) resolveAndStoreCodingRequestUnderstanding(userID, userText string, mem stickyCodingWorkbenchMemory, decision codingRequestDecision, onToken func(string)) string {
	shown := h.publishCodingRequestUnderstanding(userID, userText, mem, decision, onToken)
	if shown != "" {
		if strings.TrimSpace(userID) != "" {
			mem = h.getStickyCodingWorkbenchMemory(userID)
		}
		if strings.TrimSpace(mem.RequirementRestatement) == "" {
			mem.RequirementRestatement = shown
		}
	}
	if refined := h.refineCodingRequestUnderstanding(userID, userText, mem, decision); refined != "" {
		return refined
	}
	return shown
}

func formatCodingRequestUnderstandingText(restatement string) string {
	// Codex-style: the first assistant prose is the paraphrase itself.
	// Do not wrap it in an audit heading — that belongs on the checklist only.
	return strings.TrimSpace(restatement)
}

func emitCodingRequestUnderstanding(onToken func(string), restatement string) {
	text := formatCodingRequestUnderstandingText(restatement)
	if onToken == nil || text == "" {
		return
	}
	onToken(text)
}

func joinCodingUnderstandingAndBody(understanding, body string) string {
	understanding = strings.TrimSpace(understanding)
	body = strings.TrimSpace(body)
	if understanding == "" {
		return body
	}
	if body == "" {
		return understanding
	}
	if strings.HasPrefix(body, understanding) {
		return body
	}
	return understanding + "\n\n" + body
}

func defaultModerateCodingPlan(userText, restatement string) []*v2.TaskItem {
	brief := codingPlanWorkBrief(userText, restatement)
	return []*v2.TaskItem{
		{
			Index:       1,
			Title:       "阅读现有实现并确认改动范围",
			Description: "先读当前相关代码和构建方式，确认要改的形态和必须保留的行为。",
		},
		{
			Index:       2,
			Title:       "按已理解需求实现并验证",
			Description: "按已向用户复述的需求改写：" + truncateRunesV2(brief, 160) + "。构建并确认可运行，不扩大范围。",
			DependsOn:   []int{1},
		},
	}
}

// codingPlanWorkBrief is what the confirmed plan tells the agent to change.
// A host stand-in ends with the planning process (整理开发计划 / 其它先不动).
// That beat is not the work. Keep the want, or the user's own request.
func codingPlanWorkBrief(userText, restatement string) string {
	brief := codingDropTrailingHostAction(restatement, codingHostActionTail)
	if brief == "" || codingShortHostProcess(brief) {
		brief = strings.TrimSpace(userText)
	}
	return brief
}

// codingExecutionUnderstanding is the restatement a running step implements.
// The plan beat is what the user saw before approval. After the step starts,
// that beat is not the work. A short edit still keeps 其它先不动.
func codingExecutionUnderstanding(restatement string) string {
	brief := codingDropTrailingHostAction(restatement, codingPlanBeatTail)
	if brief == "" || codingPlanBeatTail(brief) || codingShortPlanBeat(brief) {
		return ""
	}
	return brief
}

// codingDropTrailingHostAction removes the last host action sentence. The
// cut is the last "。我将", and only when that sentence ends on a host closer,
// so an earlier real "我将" and a long account that merely mentions the same
// words both stay.
func codingDropTrailingHostAction(restatement string, drop func(string) bool) string {
	brief := strings.TrimSpace(restatement)
	if drop == nil {
		return brief
	}
	// A restatement that is only the host action has no want in front of it.
	// A comma-joined "，我将" still has that want, so it is trimmed below
	// instead of being discarded.
	if drop(brief) && !strings.Contains(brief, "。我将") && !strings.Contains(brief, "，我将") {
		return ""
	}
	if i := strings.LastIndex(brief, "。我将"); i >= 0 && drop(brief[i:]) {
		brief = strings.TrimSpace(brief[:i])
		brief = strings.TrimPrefix(brief, "你想要")
		brief = strings.Trim(brief, "。 ")
		brief = strings.TrimSpace(brief)
		// Only a remainder that is itself one quoted ask loses the quotes.
		// Trimming every 「」 would open the quote on the next sentence.
		if strings.HasPrefix(brief, "「") && strings.HasSuffix(brief, "」") && strings.Count(brief, "「") == 1 && strings.Count(brief, "」") == 1 {
			brief = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(brief, "「"), "」"))
		}
		brief = strings.TrimSuffix(brief, "，其它先不动")
		brief = strings.TrimSpace(brief)
	}
	// A real action may still end with the approval closer. That closer is
	// not the work. A sentence ending in 确认前不改文件名 does not match.
	return codingTrimConfirmedNoEditClause(brief)
}

func codingTrimConfirmedNoEditClause(s string) string {
	s = strings.TrimSpace(s)
	for _, suffix := range []string{
		"，确认前不改文件。",
		"，确认前不改文件.",
		"，确认前不改文件",
		", 确认前不改文件。",
		", 确认前不改文件.",
		", 确认前不改文件",
		"确认前不改文件。",
		"确认前不改文件.",
	} {
		if strings.HasSuffix(s, suffix) {
			s = strings.TrimSpace(strings.TrimSuffix(s, suffix))
			break
		}
	}
	if s == "确认前不改文件" {
		return ""
	}
	return s
}

// codingPlanStepUsable is a step the planner actually returned. A nil slot
// or a blank title and description does not count, matching the later
// finalize drop. A description with no title still counts.
func codingPlanStepUsable(task *v2.TaskItem) bool {
	return task != nil && (strings.TrimSpace(task.Title) != "" || strings.TrimSpace(task.Description) != "")
}

func codingUsablePlanCount(tasks []*v2.TaskItem) int {
	n := 0
	for _, task := range tasks {
		if codingPlanStepUsable(task) {
			n++
		}
	}
	return n
}

// codingEnsurePlanFloor is the plan the user confirms when the planner
// returned fewer than two steps. One real step stays as the implementation
// step. An empty result uses both host steps.
func codingEnsurePlanFloor(tasks []*v2.TaskItem, userText, restatement string) []*v2.TaskItem {
	var kept *v2.TaskItem
	n := 0
	for _, task := range tasks {
		if !codingPlanStepUsable(task) {
			continue
		}
		n++
		if kept == nil {
			kept = task
		}
	}
	if n >= codingWorkbenchPlanMinTasks {
		return tasks
	}
	floor := defaultModerateCodingPlan(userText, restatement)
	if n == 1 {
		step := *kept
		step.Index = 2
		step.DependsOn = []int{1}
		floor[1] = &step
	}
	return floor
}

func codingRestatementIsHostProcess(s string) bool {
	if strings.Contains(s, "其它先不动") || strings.Contains(s, "按这个范围修改并验证") || strings.Contains(s, "按这些要求修改并验证") {
		return true
	}
	return codingPlanBeatWords(s)
}

func codingPlanBeatWords(s string) bool {
	if !strings.Contains(s, "确认前不改文件") {
		return false
	}
	return strings.Contains(s, "整理开发计划") || strings.Contains(s, "整理成开发计划")
}

func codingTailEndsHostCloser(tail string) bool {
	t := strings.TrimSpace(tail)
	switch {
	case strings.HasSuffix(t, "确认前不改文件。"), strings.HasSuffix(t, "确认前不改文件"):
		return codingPlanBeatWords(t)
	case strings.HasSuffix(t, "按这个范围修改并验证。"), strings.HasSuffix(t, "按这些要求修改并验证。"),
		strings.HasSuffix(t, "其它先不动。"), strings.HasSuffix(t, "，其它先不动"):
		return true
	default:
		return false
	}
}

// codingHostActionTail is the plan beat or the short-edit echo. It must end
// on that closer. Words in the middle of a real action are not a beat.
func codingHostActionTail(tail string) bool {
	return codingTailEndsHostCloser(tail) && codingRestatementIsHostProcess(tail)
}

// codingPlanBeatTail is only the "confirm before editing" sentence.
func codingPlanBeatTail(tail string) bool {
	t := strings.TrimSpace(tail)
	if !strings.HasSuffix(t, "确认前不改文件。") && !strings.HasSuffix(t, "确认前不改文件") {
		return false
	}
	return codingPlanBeatWords(t)
}

func codingShortHostProcess(s string) bool {
	s = strings.TrimSpace(s)
	return s != "" && utf8.RuneCountInString(s) <= 48 && codingRestatementIsHostProcess(s)
}

func codingShortPlanBeat(s string) bool {
	s = strings.TrimSpace(s)
	return s != "" && utf8.RuneCountInString(s) <= 48 && codingPlanBeatWords(s)
}

func extractCodingPlanGoal(markdown string) string {
	for _, line := range strings.Split(markdown, "\n") {
		trim := strings.TrimSpace(line)
		if rest, ok := strings.CutPrefix(trim, "**目标**:"); ok {
			return strings.TrimSpace(rest)
		}
	}
	return ""
}

func codingPlanGoalText(userText, restatement string) string {
	return strings.TrimSpace(codingPlanWorkBrief(userText, restatement))
}
