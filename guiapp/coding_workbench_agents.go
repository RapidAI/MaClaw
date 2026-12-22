package guiapp

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// Project instruction files loaded for pure-coding workbench (Codex/Claude-style).
// First non-empty match wins per priority group; multiple groups are concatenated.
var codingWorkbenchAgentFileCandidates = [][]string{
	{"AGENTS.md", "agents.md"},
	{"CLAUDE.md", "Claude.md", "claude.md"},
	{filepath.Join(".maclaw", "AGENTS.md"), filepath.Join(".maclaw", "agents.md")},
	{filepath.Join(".maclaw", "CLAUDE.md")},
	{"CODEX.md", "codex.md"},
	{".cursorrules"},
}

const (
	// codingWorkbenchMaxAgentFileBytes guards against accidentally reading huge
	// non-doc files while still allowing large real-world AGENTS.md handbooks
	// (e.g. hundreds of KB to several MB) to be indexed progressively.
	codingWorkbenchMaxAgentFileBytes = 8 * 1024 * 1024

	// codingWorkbenchProjectInstructionsMaxRunes is the total budget for static
	// project instructions stored in sticky memory and shown by /agents.
	codingWorkbenchProjectInstructionsMaxRunes = 4000

	// codingWorkbenchTaskProjectInstructionsMaxRunes is the total budget for the
	// dedicated project-instructions prompt channel (including task-recalled
	// sections for long files).
	codingWorkbenchTaskProjectInstructionsMaxRunes = 4500

	// codingProjectInstructionsPrefix is the stable header written by
	// formatProjectInstructionsForContext and matched by the dedicated prompt
	// channel so instructions are never clipped to 160-rune bullets.
	codingProjectInstructionsPrefix = "Project instructions (must follow; from "
)

type agentMarkdownSection struct {
	Level     int
	Title     string
	StartLine int // 1-based inclusive
	EndLine   int // 1-based inclusive
}

type loadedAgentInstructionFile struct {
	RelPath    string
	Text       string
	Lines      []string
	ByteSize   int
	RuneCount  int
	Sections   []agentMarkdownSection
	HasHeading bool
}

// loadCodingWorkbenchProjectInstructions reads AGENTS.md / CLAUDE.md / .maclaw
// project instructions from projectPath. Short files are returned verbatim;
// long files are rendered progressively (head excerpt + section TOC with line
// numbers + on-demand read_file/ripgrep guidance) so no rules are silently lost.
func loadCodingWorkbenchProjectInstructions(projectPath string) (content string, sources []string) {
	docs := loadCachedAgentInstructionDocs(projectPath)
	return renderAgentInstructionDocs(docs, "", codingWorkbenchProjectInstructionsMaxRunes)
}

// renderCodingWorkbenchProjectInstructionsForTask renders project instructions
// for a specific coding task. When a project has a long AGENTS.md, sections
// relevant to taskQuery are recalled inline alongside the head excerpt and
// section index with exact line ranges.
func renderCodingWorkbenchProjectInstructionsForTask(projectPath, taskQuery string) (content string, sources []string) {
	docs := loadCachedAgentInstructionDocs(projectPath)
	return renderAgentInstructionDocs(docs, taskQuery, codingWorkbenchTaskProjectInstructionsMaxRunes)
}

func loadAgentInstructionDocsFromDisk(projectPath string) []loadedAgentInstructionFile {
	projectPath = strings.TrimSpace(projectPath)
	if projectPath == "" {
		return nil
	}
	info, err := os.Stat(projectPath)
	if err != nil || !info.IsDir() {
		return nil
	}

	var docs []loadedAgentInstructionFile
	for _, group := range codingWorkbenchAgentFileCandidates {
		doc, ok := readFirstExistingAgentDoc(projectPath, group)
		if !ok {
			continue
		}
		docs = append(docs, doc)
		// Cap total files to avoid blowing context.
		if len(docs) >= 3 {
			break
		}
	}
	return docs
}

func readFirstExistingAgentDoc(projectPath string, names []string) (loadedAgentInstructionFile, bool) {
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		full := filepath.Join(projectPath, name)
		fi, err := os.Stat(full)
		if err != nil || fi.IsDir() || fi.Size() <= 0 || fi.Size() > codingWorkbenchMaxAgentFileBytes {
			continue
		}
		data, err := os.ReadFile(full)
		if err != nil || len(data) == 0 || len(data) > codingWorkbenchMaxAgentFileBytes {
			continue
		}
		raw := string(data)
		if looksBinaryText(raw) {
			continue
		}
		normalized := strings.ReplaceAll(raw, "\r\n", "\n")
		normalized = strings.ReplaceAll(normalized, "\r", "\n")
		trimmed := strings.TrimSpace(normalized)
		if trimmed == "" {
			continue
		}
		lines := strings.Split(normalized, "\n")
		sections := parseAgentMarkdownSections(lines)
		return loadedAgentInstructionFile{
			RelPath:    filepath.ToSlash(name),
			Text:       trimmed,
			Lines:      lines,
			ByteSize:   len(data),
			RuneCount:  utf8.RuneCountInString(trimmed),
			Sections:   sections,
			HasHeading: len(sections) > 0,
		}, true
	}
	return loadedAgentInstructionFile{}, false
}

// parseAgentMarkdownSections extracts ATX Markdown headings (levels 1..3) with
// 1-based inclusive line ranges, ignoring headings inside fenced code blocks.
func parseAgentMarkdownSections(lines []string) []agentMarkdownSection {
	var sections []agentMarkdownSection
	var fenceChar byte
	fenceLen := 0

	for i, line := range lines {
		trimmed := strings.TrimLeft(line, " \t")
		if fenceLen > 0 {
			if isClosingFence(trimmed, fenceChar, fenceLen) {
				fenceLen = 0
				fenceChar = 0
			}
			continue
		}
		if ch, n := openingFence(trimmed); n >= 3 {
			fenceChar = ch
			fenceLen = n
			continue
		}

		level, title := parseATXHeading(trimmed)
		if level > 0 && level <= 3 && title != "" {
			sections = append(sections, agentMarkdownSection{
				Level:     level,
				Title:     title,
				StartLine: i + 1,
				EndLine:   len(lines),
			})
		}
	}

	// Each section spans until the line before the next heading of same or higher
	// level (smaller or equal Level number), or EOF.
	for i := range sections {
		for j := i + 1; j < len(sections); j++ {
			if sections[j].Level <= sections[i].Level {
				sections[i].EndLine = sections[j].StartLine - 1
				break
			}
		}
		if sections[i].EndLine < sections[i].StartLine {
			sections[i].EndLine = sections[i].StartLine
		}
	}
	return sections
}

func openingFence(trimmed string) (byte, int) {
	if len(trimmed) < 3 {
		return 0, 0
	}
	ch := trimmed[0]
	if ch != '`' && ch != '~' {
		return 0, 0
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0
	}
	// Backtick info strings cannot contain backticks.
	if ch == '`' && strings.ContainsRune(trimmed[n:], '`') {
		return 0, 0
	}
	return ch, n
}

func isClosingFence(trimmed string, ch byte, minLen int) bool {
	if len(trimmed) < minLen || trimmed[0] != ch {
		return false
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == ch {
		n++
	}
	if n < minLen {
		return false
	}
	return strings.TrimSpace(trimmed[n:]) == ""
}

func parseATXHeading(trimmed string) (int, string) {
	if len(trimmed) < 2 || trimmed[0] != '#' {
		return 0, ""
	}
	level := 0
	for level < len(trimmed) && level < 6 && trimmed[level] == '#' {
		level++
	}
	if level == 0 || level >= len(trimmed) || (trimmed[level] != ' ' && trimmed[level] != '\t') {
		return 0, ""
	}
	title := strings.TrimSpace(trimmed[level:])
	// Strip optional closing hashes per CommonMark.
	title = strings.TrimRight(title, " \t")
	if strings.HasSuffix(title, "#") {
		stripped := strings.TrimRight(title, "#")
		if stripped == "" || strings.HasSuffix(stripped, " ") || strings.HasSuffix(stripped, "\t") {
			title = strings.TrimSpace(stripped)
		}
	}
	return level, title
}

func renderAgentInstructionDocs(docs []loadedAgentInstructionFile, taskQuery string, totalMaxRunes int) (string, []string) {
	if len(docs) == 0 || totalMaxRunes <= 0 {
		return "", nil
	}
	sources := make([]string, 0, len(docs))
	for _, doc := range docs {
		sources = append(sources, doc.RelPath)
	}

	// Fast path: all files fit verbatim within totalMaxRunes.
	totalRaw := 0
	for _, doc := range docs {
		totalRaw += doc.RuneCount + len(doc.RelPath) + 16
	}
	if totalRaw <= totalMaxRunes {
		parts := make([]string, 0, len(docs))
		for _, doc := range docs {
			parts = append(parts, fmt.Sprintf("### From %s\n%s", doc.RelPath, doc.Text))
		}
		return strings.TrimSpace(strings.Join(parts, "\n\n")), sources
	}

	// Progressive path: allocate budget per file, giving short files their exact
	// size first so long files can use the remaining budget for head + recalled
	// sections + TOC.
	budgets := allocateAgentDocBudgets(docs, totalMaxRunes)
	parts := make([]string, 0, len(docs))
	for i, doc := range docs {
		rendered := renderSingleAgentDocProgressive(doc, taskQuery, budgets[i])
		if rendered == "" {
			continue
		}
		parts = append(parts, fmt.Sprintf("### From %s\n%s", doc.RelPath, rendered))
	}
	if len(parts) == 0 {
		return "", nil
	}
	joined := strings.TrimSpace(strings.Join(parts, "\n\n"))
	if utf8.RuneCountInString(joined) > totalMaxRunes {
		joined = truncateRunesForSubAgent(joined, totalMaxRunes)
	}
	return strings.TrimSpace(joined), sources
}

func allocateAgentDocBudgets(docs []loadedAgentInstructionFile, totalMaxRunes int) []int {
	n := len(docs)
	budgets := make([]int, n)
	if n == 0 {
		return budgets
	}
	// Reserve overhead for "### From <path>\n" headers and separators.
	overhead := 0
	for _, doc := range docs {
		overhead += utf8.RuneCountInString(doc.RelPath) + 16
	}
	usable := totalMaxRunes - overhead
	if usable < 200 {
		usable = 200
	}

	remaining := usable
	longIdx := make([]int, 0, n)
	fair := usable / n
	for i, doc := range docs {
		if doc.RuneCount <= fair {
			budgets[i] = doc.RuneCount
			remaining -= doc.RuneCount
		} else {
			longIdx = append(longIdx, i)
		}
	}
	if len(longIdx) > 0 {
		share := remaining / len(longIdx)
		if share < 200 {
			share = 200
		}
		for _, idx := range longIdx {
			budgets[idx] = share
		}
	}
	return budgets
}

func renderSingleAgentDocProgressive(doc loadedAgentInstructionFile, taskQuery string, maxRunes int) string {
	if doc.RuneCount <= maxRunes {
		return doc.Text
	}
	if maxRunes < 320 {
		return truncateRunesForSubAgent(doc.Text, maxRunes)
	}

	totalLines := len(doc.Lines)
	sizeKB := (doc.ByteSize + 1023) / 1024
	if sizeKB < 1 {
		sizeKB = 1
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf(
		"[长指令文件已按需索引：%s 共 %d 行 / %d KB。以下提供头部正文与章节行号索引；涉及相关模块或未展开规则前，请用 read_file(path=%q, start_line=..., end_line=...) 或 ripgrep 查阅完整内容。]\n\n",
		doc.RelPath, totalLines, sizeKB, doc.RelPath,
	))

	// Allocate budgets across: head excerpt, optional task-recalled sections, TOC.
	usedRunes := utf8.RuneCountInString(b.String())
	avail := maxRunes - usedRunes
	if avail < 200 {
		return truncateRunesForSubAgent(doc.Text, maxRunes)
	}

	// Head excerpt: ~30% of available budget (clamped to 600..1200 runes).
	headBudget := avail * 30 / 100
	if !doc.HasHeading {
		// No headings to index: give almost all budget to head excerpt.
		headBudget = avail - 120
	} else {
		if headBudget < 600 {
			headBudget = 600
		}
		if headBudget > 1200 {
			headBudget = 1200
		}
		if headBudget > avail/2 {
			headBudget = avail / 2
		}
	}

	headText := truncateRunesForSubAgent(doc.Text, headBudget)
	headCoveredLines := countCoveredPrefixLines(doc.Lines, headText)
	b.WriteString(headText)

	if !doc.HasHeading {
		if headCoveredLines < totalLines {
			b.WriteString(fmt.Sprintf(
				"\n\n[未展开范围：L%d-L%d（共 %d 行），请按需使用 read_file 或 ripgrep 查阅 %s]",
				headCoveredLines+1, totalLines, totalLines, doc.RelPath,
			))
		}
		return strings.TrimSpace(b.String())
	}

	// Optional task-relevant section recall (only when taskQuery is provided).
	recalledSet := map[int]bool{}
	if strings.TrimSpace(taskQuery) != "" {
		usedRunes = utf8.RuneCountInString(b.String())
		rem := maxRunes - usedRunes
		// Reserve at least 600 runes for the TOC so the agent always sees the map.
		recallBudget := rem - 600
		if recallBudget > 1400 {
			recallBudget = 1400
		}
		if recallBudget >= 350 {
			recalled := selectTaskRelevantAgentSections(doc, taskQuery, headCoveredLines, 2)
			if len(recalled) > 0 {
				b.WriteString("\n\n#### 与当前任务相关的章节（已自动召回）\n")
				perSection := recallBudget / len(recalled)
				if perSection < 260 {
					perSection = 260
				}
				for _, sec := range recalled {
					secBody := extractAgentSectionText(doc.Lines, sec.StartLine, sec.EndLine)
					if secBody == "" {
						continue
					}
					recalledSet[sec.StartLine] = true
					header := fmt.Sprintf("\n##### %s (L%d-L%d)\n", sec.Title, sec.StartLine, sec.EndLine)
					bodyBudget := perSection - utf8.RuneCountInString(header)
					if bodyBudget < 120 {
						bodyBudget = 120
					}
					if utf8.RuneCountInString(secBody) > bodyBudget {
						secBody = truncateRunesForSubAgent(secBody, bodyBudget)
					}
					b.WriteString(header)
					b.WriteString(secBody)
				}
			}
		}
	}

	// Build section TOC with exact line ranges within the remaining budget.
	tocSections := selectTOCSections(doc.Sections)
	if len(tocSections) == 0 {
		return strings.TrimSpace(b.String())
	}

	b.WriteString("\n\n#### 章节索引（按需用 read_file 读取对应行号）\n")
	footerReserve := 110
	shown := 0
	for _, sec := range tocSections {
		indent := ""
		if sec.Level == 3 {
			indent = "  "
		}
		mark := ""
		if recalledSet[sec.StartLine] {
			mark = " [已召回]"
		} else if sec.EndLine <= headCoveredLines {
			mark = " [见上方]"
		}
		entry := fmt.Sprintf("%s- %s (L%d-L%d)%s\n", indent, sec.Title, sec.StartLine, sec.EndLine, mark)
		if utf8.RuneCountInString(b.String())+utf8.RuneCountInString(entry)+footerReserve > maxRunes {
			break
		}
		b.WriteString(entry)
		shown++
	}
	if shown < len(tocSections) {
		nextStart := tocSections[shown].StartLine
		b.WriteString(fmt.Sprintf(
			"…（其余 %d 个章节，覆盖 L%d-L%d，请用 ripgrep 搜索 %s 定位后按行号 read_file 读取）",
			len(tocSections)-shown, nextStart, totalLines, doc.RelPath,
		))
	}
	return strings.TrimSpace(b.String())
}

func selectTOCSections(sections []agentMarkdownSection) []agentMarkdownSection {
	if len(sections) == 0 {
		return nil
	}
	// Prefer top-level (# and ##) sections when there are enough of them so the
	// directory stays compact on huge handbooks; include ### when top-level is sparse.
	var top []agentMarkdownSection
	for _, s := range sections {
		if s.Level <= 2 {
			top = append(top, s)
		}
	}
	if len(top) >= 4 {
		return top
	}
	return sections
}

func countCoveredPrefixLines(lines []string, prefixText string) int {
	if len(lines) == 0 || strings.TrimSpace(prefixText) == "" {
		return 0
	}
	// Account for any leading blank lines in the source file so the covered
	// line count stays aligned with 1-based file line numbers.
	leadingBlank := 0
	for leadingBlank < len(lines) && strings.TrimSpace(lines[leadingBlank]) == "" {
		leadingBlank++
	}
	// Strip the truncation marker if present so line count matches source lines.
	clean := strings.TrimSuffix(prefixText, "\n…（已截断）")
	clean = strings.TrimSuffix(clean, "…（已截断）")
	n := leadingBlank + strings.Count(clean, "\n") + 1
	if n > len(lines) {
		n = len(lines)
	}
	return n
}

func extractAgentSectionText(lines []string, startLine, endLine int) string {
	if len(lines) == 0 || startLine < 1 || startLine > len(lines) {
		return ""
	}
	if endLine > len(lines) {
		endLine = len(lines)
	}
	if endLine < startLine {
		endLine = startLine
	}
	// Skip the heading line itself if there is body content below it.
	from := startLine - 1
	if endLine > startLine {
		from = startLine
	}
	return strings.TrimSpace(strings.Join(lines[from:endLine], "\n"))
}

// selectTaskRelevantAgentSections scores non-head sections against taskQuery
// using structural token overlap (identifiers, file names, CJK bigrams).
// Purely deterministic, language-agnostic, no word lists.
func selectTaskRelevantAgentSections(doc loadedAgentInstructionFile, taskQuery string, headCoveredLines int, maxCount int) []agentMarkdownSection {
	if maxCount <= 0 || len(doc.Sections) == 0 {
		return nil
	}
	tokens := extractAgentQueryTokens(taskQuery)
	if len(tokens) == 0 {
		return nil
	}

	candidates := selectTOCSections(doc.Sections)
	type scored struct {
		sec   agentMarkdownSection
		score int
	}
	var hits []scored
	for i, sec := range candidates {
		// Skip sections already fully included in the head excerpt.
		if sec.EndLine <= headCoveredLines {
			continue
		}
		// Avoid scoring a container heading (e.g. a file-wide `# Root` on line 1)
		// against all of its child sections' text; only inspect its own lines
		// before the next sibling/child heading.
		bodyEnd := sec.EndLine
		hasChild := false
		if i+1 < len(candidates) && candidates[i+1].StartLine > sec.StartLine && candidates[i+1].StartLine <= sec.EndLine {
			bodyEnd = candidates[i+1].StartLine - 1
			hasChild = true
		}
		if sec.StartLine <= headCoveredLines && hasChild {
			continue
		}
		titleLower := strings.ToLower(sec.Title)
		bodyLower := strings.ToLower(extractAgentSectionText(doc.Lines, sec.StartLine, bodyEnd))
		score := 0
		matchedDistinct := 0
		for _, tok := range tokens {
			inTitle := strings.Contains(titleLower, tok)
			inBody := !inTitle && strings.Contains(bodyLower, tok)
			if inTitle {
				weight := 4
				if len(tok) >= 6 || strings.ContainsAny(tok, "._-/") {
					weight = 6
				}
				score += weight
				matchedDistinct++
			} else if inBody {
				weight := 1
				if len(tok) >= 8 || strings.ContainsAny(tok, "._-/") {
					weight = 3
				}
				score += weight
				matchedDistinct++
			}
		}
		// Require a meaningful match so unrelated tasks do not pull random sections.
		if score >= 4 && (matchedDistinct >= 2 || score >= 6) {
			hits = append(hits, scored{sec: sec, score: score})
		}
	}
	if len(hits) == 0 {
		return nil
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		return hits[i].sec.StartLine < hits[j].sec.StartLine
	})
	if len(hits) > maxCount {
		hits = hits[:maxCount]
	}
	out := make([]agentMarkdownSection, 0, len(hits))
	for _, h := range hits {
		out = append(out, h.sec)
	}
	return out
}

// extractAgentQueryTokens extracts structural search tokens from a task query:
// ASCII identifiers/filenames (>=3 runes) and CJK bigrams, capped for speed.
func extractAgentQueryTokens(query string) []string {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil
	}
	seen := make(map[string]struct{}, 32)
	var out []string
	add := func(tok string) {
		tok = strings.ToLower(strings.TrimSpace(tok))
		if tok == "" || len(out) >= 48 {
			return
		}
		if _, ok := seen[tok]; ok {
			return
		}
		seen[tok] = struct{}{}
		out = append(out, tok)
	}

	var asciiBuf []rune
	var cjkBuf []rune
	flushASCII := func() {
		if len(asciiBuf) == 0 {
			return
		}
		word := strings.Trim(string(asciiBuf), "._-/")
		asciiBuf = asciiBuf[:0]
		if len([]rune(word)) >= 3 {
			add(word)
			// Also split path/identifier parts (e.g. "guiapp/skydive_asr.go" -> "skydive", "asr")
			// and CamelCase segments (e.g. "SkydiveArm" -> "skydive", "arm").
			for _, part := range strings.FieldsFunc(word, func(r rune) bool {
				return r == '/' || r == '\\' || r == '_' || r == '-' || r == '.'
			}) {
				if len([]rune(part)) >= 3 {
					add(part)
					for _, seg := range splitCamelCaseParts(part) {
						if len([]rune(seg)) >= 3 {
							add(seg)
						}
					}
				}
			}
		}
	}
	flushCJK := func() {
		if len(cjkBuf) < 2 {
			cjkBuf = cjkBuf[:0]
			return
		}
		// Emit non-overlapping/sliding 2-rune CJK bigrams (capped).
		for i := 0; i+1 < len(cjkBuf) && len(out) < 48; i++ {
			add(string(cjkBuf[i : i+2]))
		}
		cjkBuf = cjkBuf[:0]
	}

	for _, r := range query {
		switch {
		case r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' || r == '.' || r == '/'):
			flushCJK()
			asciiBuf = append(asciiBuf, r)
		case unicode.Is(unicode.Han, r):
			flushASCII()
			cjkBuf = append(cjkBuf, r)
		default:
			flushASCII()
			flushCJK()
		}
	}
	flushASCII()
	flushCJK()
	return out
}

func splitCamelCaseParts(s string) []string {
	runes := []rune(s)
	if len(runes) < 4 {
		return nil
	}
	var parts []string
	start := 0
	for i := 1; i < len(runes); i++ {
		prev := runes[i-1]
		cur := runes[i]
		nextIsLower := i+1 < len(runes) && unicode.IsLower(runes[i+1])
		if (unicode.IsLower(prev) && unicode.IsUpper(cur)) ||
			(unicode.IsUpper(prev) && unicode.IsUpper(cur) && nextIsLower) {
			if i-start >= 3 {
				parts = append(parts, string(runes[start:i]))
			}
			start = i
		}
	}
	if start > 0 && len(runes)-start >= 3 {
		parts = append(parts, string(runes[start:]))
	}
	return parts
}

func looksBinaryText(s string) bool {
	// Heuristic: NUL or high ratio of non-printable bytes in first 512.
	n := len(s)
	if n > 512 {
		n = 512
	}
	nonPrint := 0
	for i := 0; i < n; i++ {
		c := s[i]
		if c == 0 {
			return true
		}
		if c < 9 || (c > 13 && c < 32) {
			nonPrint++
		}
	}
	return nonPrint > n/10
}

// formatProjectInstructionsForContext wraps instructions for prevOutputs/designCtx.
func formatProjectInstructionsForContext(content string, sources []string) string {
	content = strings.TrimSpace(content)
	if content == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString(codingProjectInstructionsPrefix)
	if len(sources) == 0 {
		b.WriteString("AGENTS.md/CLAUDE.md")
	} else {
		b.WriteString(strings.Join(sources, ", "))
	}
	b.WriteString("):\n")
	b.WriteString(content)
	return b.String()
}

// agentsInstructionsCache avoids re-reading and re-parsing AGENTS.md every turn
// when mtimes and sizes are unchanged (project path → {sig, docs, content, sources, cachedAt}).
type agentsInstructionsCacheEntry struct {
	sig      string
	docs     []loadedAgentInstructionFile
	content  string
	sources  []string
	cachedAt time.Time
}

const agentsInstructionsCacheMaxEntries = 16

var (
	agentsInstructionsCacheMu sync.Mutex
	agentsInstructionsCache   = map[string]agentsInstructionsCacheEntry{} // projectPath → entry
)

func loadCachedAgentInstructionDocs(projectPath string) []loadedAgentInstructionFile {
	projectPath = strings.TrimSpace(projectPath)
	if projectPath == "" {
		return nil
	}
	sig := agentsInstructionsSig(projectPath)
	agentsInstructionsCacheMu.Lock()
	if ent, ok := agentsInstructionsCache[projectPath]; ok && ent.sig == sig {
		docs := ent.docs
		agentsInstructionsCacheMu.Unlock()
		return docs
	}
	agentsInstructionsCacheMu.Unlock()

	docs := loadAgentInstructionDocsFromDisk(projectPath)
	content, sources := renderAgentInstructionDocs(docs, "", codingWorkbenchProjectInstructionsMaxRunes)
	agentsInstructionsCacheMu.Lock()
	storeAgentsInstructionsCacheLocked(projectPath, agentsInstructionsCacheEntry{
		sig:      sig,
		docs:     docs,
		content:  content,
		sources:  append([]string(nil), sources...),
		cachedAt: time.Now(),
	})
	agentsInstructionsCacheMu.Unlock()
	return docs
}

func storeAgentsInstructionsCacheLocked(projectPath string, ent agentsInstructionsCacheEntry) {
	if len(agentsInstructionsCache) >= agentsInstructionsCacheMaxEntries {
		oldestKey := ""
		var oldest time.Time
		for key, cached := range agentsInstructionsCache {
			if key == projectPath {
				continue
			}
			if oldestKey == "" || cached.cachedAt.Before(oldest) {
				oldestKey, oldest = key, cached.cachedAt
			}
		}
		if oldestKey != "" {
			delete(agentsInstructionsCache, oldestKey)
		}
	}
	agentsInstructionsCache[projectPath] = ent
}

func agentsInstructionsSig(projectPath string) string {
	// Hash mtimes of candidate files (cheap Stat, no full read).
	var b strings.Builder
	for _, group := range codingWorkbenchAgentFileCandidates {
		for _, name := range group {
			full := filepath.Join(projectPath, name)
			fi, err := os.Stat(full)
			if err != nil {
				continue
			}
			b.WriteString(name)
			b.WriteByte(':')
			b.WriteString(fi.ModTime().UTC().Format(time.RFC3339Nano))
			b.WriteByte(';')
			b.WriteString(fmt.Sprintf("%d", fi.Size()))
			b.WriteByte('|')
		}
	}
	return b.String()
}

// ensureStickyProjectInstructions refreshes AGENTS.md content on sticky memory
// when project path is known. Cheap when file mtime/content unchanged.
func (h *IMMessageHandler) ensureStickyProjectInstructions(userID, projectPath string) string {
	if h == nil {
		return ""
	}
	userID = strings.TrimSpace(userID)
	projectPath = strings.TrimSpace(projectPath)
	if userID == "" || projectPath == "" {
		return ""
	}
	sig := agentsInstructionsSig(projectPath)
	var content string
	var sources []string
	cacheHit := false
	agentsInstructionsCacheMu.Lock()
	if ent, ok := agentsInstructionsCache[projectPath]; ok && ent.sig == sig {
		content, sources = ent.content, ent.sources
		cacheHit = true
	}
	agentsInstructionsCacheMu.Unlock()
	if !cacheHit {
		docs := loadAgentInstructionDocsFromDisk(projectPath)
		content, sources = renderAgentInstructionDocs(docs, "", codingWorkbenchProjectInstructionsMaxRunes)
		agentsInstructionsCacheMu.Lock()
		storeAgentsInstructionsCacheLocked(projectPath, agentsInstructionsCacheEntry{
			sig:      sig,
			docs:     docs,
			content:  content,
			sources:  append([]string(nil), sources...),
			cachedAt: time.Now(),
		})
		agentsInstructionsCacheMu.Unlock()
	}

	// Fast path: unchanged content → no sticky write.
	mem := h.getStickyCodingWorkbenchMemory(userID)
	if content != "" {
		if mem.ProjectInstructions == content && strings.Join(mem.ProjectInstructionSources, ",") == strings.Join(sources, ",") {
			return content
		}
		h.updateStickyCodingWorkbenchMemory(userID, func(m *stickyCodingWorkbenchMemory) {
			m.ProjectInstructions = content
			m.ProjectInstructionSources = sources
			if m.ProjectPath == "" {
				m.ProjectPath = projectPath
			}
		})
		return content
	}
	// Clear stale instructions if files were removed.
	if strings.TrimSpace(mem.ProjectInstructions) != "" {
		h.updateStickyCodingWorkbenchMemory(userID, func(m *stickyCodingWorkbenchMemory) {
			m.ProjectInstructions = ""
			m.ProjectInstructionSources = nil
		})
	}
	return ""
}
