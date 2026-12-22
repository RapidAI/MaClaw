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
	"unicode/utf16"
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
		raw, ok := decodeAgentDocBytes(data)
		if !ok {
			continue
		}
		normalized := strings.ReplaceAll(raw, "\r\n", "\n")
		normalized = strings.ReplaceAll(normalized, "\r", "\n")
		trimmed := strings.TrimSpace(normalized)
		if trimmed == "" {
			continue
		}
		// Match read_file's SplitTextLines trailing-newline convention so
		// totalLines and section EndLine never exceed read_file's last line.
		lines := strings.Split(normalized, "\n")
		if len(lines) > 1 && lines[len(lines)-1] == "" {
			lines = lines[:len(lines)-1]
		}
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

// decodeAgentDocBytes strips a UTF-8 BOM or decodes UTF-16LE/BE BOM text files
// (Windows Notepad "Unicode" saves UTF-16LE, whose NUL bytes would otherwise
// fail the binary-file check) and rejects real binary content.
func decodeAgentDocBytes(data []byte) (string, bool) {
	if len(data) >= 3 && data[0] == 0xEF && data[1] == 0xBB && data[2] == 0xBF {
		data = data[3:]
	} else if len(data) >= 2 && ((data[0] == 0xFF && data[1] == 0xFE) || (data[0] == 0xFE && data[1] == 0xFF)) {
		littleEndian := data[0] == 0xFF
		body := data[2:]
		if len(body)%2 != 0 {
			return "", false
		}
		u16 := make([]uint16, len(body)/2)
		for i := range u16 {
			if littleEndian {
				u16[i] = uint16(body[2*i]) | uint16(body[2*i+1])<<8
			} else {
				u16[i] = uint16(body[2*i])<<8 | uint16(body[2*i+1])
			}
		}
		decoded := string(utf16.Decode(u16))
		if looksBinaryText(decoded) {
			return "", false
		}
		return decoded, true
	}
	raw := string(data)
	if looksBinaryText(raw) {
		return "", false
	}
	return raw, true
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
		// Indented code blocks (>=4 spaces or a leading tab) are not headings,
		// but still allow indented fences above to suppress code contents.
		leadingSpaces := len(line) - len(strings.TrimLeft(line, " "))
		if strings.HasPrefix(line, "\t") || leadingSpaces >= 4 {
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
		joined = truncateAgentDocRunes(joined, totalMaxRunes)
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

	// Give shorter files their full verbatim size first when doing so leaves
	// every remaining long file at least 600 runes for progressive indexing;
	// otherwise a 3000-rune file next to a 50KB one would lose its tail to the
	// head+TOC wrapper. Split the leftover equally among unassigned files.
	const minProgressiveReserve = 600
	assigned := make([]bool, n)
	remaining := usable
	rest := n
	for {
		pick := -1
		for i, doc := range docs {
			if assigned[i] {
				continue
			}
			if pick == -1 || doc.RuneCount < docs[pick].RuneCount {
				pick = i
			}
		}
		if pick == -1 {
			break
		}
		nextRest := rest - 1
		reserve := nextRest * minProgressiveReserve
		if reserve > remaining {
			reserve = remaining
		}
		if docs[pick].RuneCount <= remaining-reserve {
			budgets[pick] = docs[pick].RuneCount
			assigned[pick] = true
			remaining -= budgets[pick]
			rest = nextRest
			continue
		}
		break
	}
	if rest > 0 {
		share := remaining / rest
		if share < 1 {
			share = 1
		}
		for i := range docs {
			if !assigned[i] {
				budgets[i] = share
			}
		}
	}
	return budgets
}

func renderSingleAgentDocProgressive(doc loadedAgentInstructionFile, taskQuery string, maxRunes int) string {
	if doc.RuneCount <= maxRunes {
		return doc.Text
	}
	if maxRunes < 320 {
		return truncateAgentDocRunes(doc.Text, maxRunes)
	}

	totalLines := len(doc.Lines)
	sizeKB := (doc.ByteSize + 1023) / 1024
	if sizeKB < 1 {
		sizeKB = 1
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf(
		"[长指令文件已按需索引：%s 共 %d 行 / %d KB。以下提供头部正文与章节行号索引；涉及相关模块或未展开规则前，请按下方 read_file 行区间示例或 ripgrep 查阅 %s 完整内容。]\n\n",
		doc.RelPath, totalLines, sizeKB, doc.RelPath,
	))

	// Allocate budgets across: head excerpt, optional task-recalled sections, TOC.
	usedRunes := utf8.RuneCountInString(b.String())
	avail := maxRunes - usedRunes
	if avail < 200 {
		return truncateAgentDocRunes(doc.Text, maxRunes)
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

	headText := truncateAgentDocRunes(doc.Text, headBudget)
	headCoveredLines := countCoveredPrefixLines(doc.Lines, headText)
	b.WriteString(headText)

	if !doc.HasHeading {
		if headCoveredLines < totalLines {
			b.WriteString(fmt.Sprintf(
				"\n\n[未展开范围：L%d-L%d（共 %d 行），请按需使用 read_file 或 ripgrep 查阅 %s]",
				headCoveredLines+1, totalLines, totalLines, doc.RelPath,
			))
		}
		return truncateAgentDocRunes(strings.TrimSpace(b.String()), maxRunes)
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
			tokens := extractAgentQueryTokens(taskQuery)
			recalled := selectTaskRelevantAgentSectionsWithTokens(doc, tokens, headCoveredLines, 2)
			if len(recalled) > 0 {
				b.WriteString("\n\n#### 与当前任务相关的章节（已自动召回）\n")
				perSection := recallBudget / len(recalled)
				if perSection < 260 {
					perSection = 260
				}
				for _, sec := range recalled {
					// Keep each recalled excerpt inside perSection so total recall stays bounded.
					header := fmt.Sprintf("\n##### %s (L%d-L%d)\n", sec.Title, sec.StartLine, sec.EndLine)
					bodyBudget := perSection - utf8.RuneCountInString(header)
					if bodyBudget < 120 {
						bodyBudget = 120
					}
					secBody := excerptAgentSectionBody(doc.Lines, sec, bodyBudget, tokens)
					if secBody == "" {
						continue
					}
					recalledSet[sec.StartLine] = true
					b.WriteString(header)
					b.WriteString(secBody)
				}
			}
		}
	}

	// Build section TOC with exact line ranges within the remaining budget.
	tocSections := selectTOCSections(doc.Sections)
	if len(tocSections) == 0 {
		return truncateAgentDocRunes(strings.TrimSpace(b.String()), maxRunes)
	}

	// Give one concrete, copy-safe read_file call example for an unexpanded
	// range so models never copy literal "..." placeholders into arguments.
	exSec := tocSections[0]
	for _, sec := range tocSections {
		if sec.EndLine > headCoveredLines {
			exSec = sec
			break
		}
	}
	// Start strictly in the unexpanded region; cap exEnd relative to exStart
	// so a long section straddling the head boundary never yields end < start.
	exStart := exSec.StartLine
	if exStart <= headCoveredLines {
		exStart = headCoveredLines + 1
	}
	exEnd := exSec.EndLine
	if exEnd > exStart+199 {
		exEnd = exStart + 199
	}
	b.WriteString(fmt.Sprintf("\n\n#### 章节索引（按需读取；示例 read_file(path=%q, start_line=%d, end_line=%d)）\n", doc.RelPath, exStart, exEnd))
	makeOverflowNote := func(nextLine, remaining int) string {
		return fmt.Sprintf(
			"…（其余 %d 个章节，覆盖 L%d-L%d，请用 ripgrep 搜索 %s 定位后按行号 read_file 读取）",
			remaining, nextLine, totalLines, doc.RelPath,
		)
	}
	// remaining never grows and nextLine gains at most a few digits as shown grows.
	footerReserve := utf8.RuneCountInString(makeOverflowNote(totalLines, len(tocSections))) + 4
	usedRunes = utf8.RuneCountInString(b.String())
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
		title := truncateAgentDocRunes(sec.Title, 120)
		entry := fmt.Sprintf("%s- %s (L%d-L%d)%s\n", indent, title, sec.StartLine, sec.EndLine, mark)
		entryRunes := utf8.RuneCountInString(entry)
		if usedRunes+entryRunes+footerReserve > maxRunes {
			break
		}
		b.WriteString(entry)
		usedRunes += entryRunes
		shown++
	}
	if shown < len(tocSections) {
		b.WriteString(makeOverflowNote(tocSections[shown].StartLine, len(tocSections)-shown))
	}
	return truncateAgentDocRunes(strings.TrimSpace(b.String()), maxRunes)
}

func selectTOCSections(sections []agentMarkdownSection) []agentMarkdownSection {
	if len(sections) == 0 {
		return nil
	}
	// Prefer ## sections when there are enough of them: a single file-wide #
	// title spans the whole file and adds no distinguishing topic. Include #
	// and ### only when ## sections are sparse.
	var level2, top []agentMarkdownSection
	for _, s := range sections {
		if s.Level == 2 {
			level2 = append(level2, s)
		}
		if s.Level <= 2 {
			top = append(top, s)
		}
	}
	if len(level2) >= 4 {
		return level2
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

// truncateAgentDocRunes truncates s to at most maxRunes runes (hard ceiling),
// preferring a paragraph or line boundary while reserving marker space.
func truncateAgentDocRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	const marker = "\n…（已截断）"
	markerRunes := utf8.RuneCountInString(marker)
	if maxRunes <= markerRunes+8 {
		return string(runes[:maxRunes])
	}
	bodyMax := maxRunes - markerRunes
	cutoff := string(runes[:bodyMax])
	if idx := strings.LastIndex(cutoff, "\n\n"); idx > len(cutoff)/2 {
		cutoff = cutoff[:idx]
	} else if idx := strings.LastIndex(cutoff, "\n"); idx > len(cutoff)/2 {
		cutoff = cutoff[:idx]
	}
	return cutoff + marker
}

func isASCIIAgentToken(tok string) bool {
	for i := 0; i < len(tok); i++ {
		if tok[i] >= 0x80 {
			return false
		}
	}
	return true
}

func agentTokenStrong(tok string) bool {
	return utf8.RuneCountInString(tok) >= 6 || strings.ContainsAny(tok, "._-/")
}

func agentTokenWeight(tok string, inTitle bool) int {
	if !isASCIIAgentToken(tok) {
		if inTitle {
			return 4
		}
		return 1
	}
	if inTitle {
		if agentTokenStrong(tok) {
			return 8
		}
		return 6
	}
	if agentTokenStrong(tok) {
		return 4
	}
	return 2
}

// excerptAgentSectionBody returns the section body, or a line-bounded window
// centered on the lines that best match tokens when the section is too large
// to inline. Omission markers plus window line numbers let the model read more.
func excerptAgentSectionBody(lines []string, sec agentMarkdownSection, maxRunes int, tokens []string) string {
	if maxRunes <= 0 || len(lines) == 0 || sec.StartLine < 1 || sec.StartLine > len(lines) {
		return ""
	}
	endLine := sec.EndLine
	if endLine > len(lines) {
		endLine = len(lines)
	}
	if endLine < sec.StartLine {
		endLine = sec.StartLine
	}
	fromIdx := sec.StartLine - 1
	if endLine > sec.StartLine {
		fromIdx = sec.StartLine
	}
	if fromIdx >= endLine {
		return ""
	}
	bodyStartLine := fromIdx + 1
	body := append([]string(nil), lines[fromIdx:endLine]...)
	for len(body) > 0 && strings.TrimSpace(body[0]) == "" {
		body = body[1:]
		bodyStartLine++
	}
	for len(body) > 0 && strings.TrimSpace(body[len(body)-1]) == "" {
		body = body[:len(body)-1]
	}
	if len(body) == 0 {
		return ""
	}
	full := strings.Join(body, "\n")
	if utf8.RuneCountInString(full) <= maxRunes {
		return strings.TrimSpace(full)
	}

	titleLower := strings.ToLower(sec.Title)
	bestIdx, bestScore := 0, 0
	for i, line := range body {
		lower := strings.ToLower(line)
		s := 0
		for _, tok := range tokens {
			if strings.Contains(lower, tok) {
				// Down-weight words already in the section heading so the window
				// centers on task-specific terms rather than repeated title words.
				if strings.Contains(titleLower, tok) {
					s++
					continue
				}
				s += agentTokenWeight(tok, false)
			}
		}
		if s > bestScore {
			bestScore = s
			bestIdx = i
		}
	}

	// Reserve space for leading/trailing ellipsis and the window line-range tag.
	const reserve = 44
	innerBudget := maxRunes - reserve
	if innerBudget < 80 {
		innerBudget = maxRunes / 2
	}
	lo, hi := bestIdx, bestIdx+1
	used := utf8.RuneCountInString(body[bestIdx])
	if used > innerBudget {
		return truncateAgentDocRunes(body[bestIdx], maxRunes)
	}
	preferLeft := bestIdx > 0
	for {
		grew := false
		if preferLeft && lo > 0 {
			cost := utf8.RuneCountInString(body[lo-1]) + 1
			if used+cost <= innerBudget {
				lo--
				used += cost
				grew = true
			}
		} else if hi < len(body) {
			cost := utf8.RuneCountInString(body[hi]) + 1
			if used+cost <= innerBudget {
				hi++
				used += cost
				grew = true
			}
		}
		// Try the opposite direction too when the preferred side was full.
		if !grew {
			if preferLeft && hi < len(body) {
				cost := utf8.RuneCountInString(body[hi]) + 1
				if used+cost <= innerBudget {
					hi++
					used += cost
					grew = true
				}
			} else if !preferLeft && lo > 0 {
				cost := utf8.RuneCountInString(body[lo-1]) + 1
				if used+cost <= innerBudget {
					lo--
					used += cost
					grew = true
				}
			}
		}
		if !grew {
			break
		}
		preferLeft = !preferLeft
	}

	var out strings.Builder
	out.WriteString(fmt.Sprintf("[片段 L%d-L%d]\n", bodyStartLine+lo, bodyStartLine+hi-1))
	if lo > 0 {
		out.WriteString("…\n")
	}
	out.WriteString(strings.Join(body[lo:hi], "\n"))
	if hi < len(body) {
		out.WriteString("\n…")
	}
	return truncateAgentDocRunes(strings.TrimSpace(out.String()), maxRunes)
}

// selectTaskRelevantAgentSections scores non-head sections against taskQuery
// using structural token overlap (identifiers, file names, CJK bigrams).
// Purely deterministic, language-agnostic, no word lists.
func selectTaskRelevantAgentSections(doc loadedAgentInstructionFile, taskQuery string, headCoveredLines int, maxCount int) []agentMarkdownSection {
	return selectTaskRelevantAgentSectionsWithTokens(doc, extractAgentQueryTokens(taskQuery), headCoveredLines, maxCount)
}

func selectTaskRelevantAgentSectionsWithTokens(doc loadedAgentInstructionFile, tokens []string, headCoveredLines int, maxCount int) []agentMarkdownSection {
	if maxCount <= 0 || len(doc.Sections) == 0 || len(tokens) == 0 {
		return nil
	}

	candidates := selectTOCSections(doc.Sections)
	type scored struct {
		sec   agentMarkdownSection
		score int
	}
	var hits []scored
	for i, sec := range candidates {
		// Skip any section whose heading already sits inside the head excerpt.
		if sec.StartLine <= headCoveredLines {
			continue
		}
		// Avoid scoring a container heading against all of its child sections'
		// text; only inspect its own lines before the next child heading.
		bodyEnd := sec.EndLine
		if i+1 < len(candidates) && candidates[i+1].StartLine > sec.StartLine && candidates[i+1].StartLine <= sec.EndLine {
			bodyEnd = candidates[i+1].StartLine - 1
		}
		titleLower := strings.ToLower(sec.Title)
		bodyLower := strings.ToLower(extractAgentSectionText(doc.Lines, sec.StartLine, bodyEnd))
		score := 0
		asciiTitleHits := 0
		cjkTitleHits := 0
		cjkHits := 0
		strongBodyHits := 0
		for _, tok := range tokens {
			inTitle := strings.Contains(titleLower, tok)
			inBody := !inTitle && strings.Contains(bodyLower, tok)
			if !inTitle && !inBody {
				continue
			}
			score += agentTokenWeight(tok, inTitle)
			if inTitle {
				if isASCIIAgentToken(tok) {
					asciiTitleHits++
				} else {
					cjkTitleHits++
				}
			} else {
				if !isASCIIAgentToken(tok) {
					cjkHits++
				} else if agentTokenStrong(tok) {
					strongBodyHits++
				}
			}
		}
		// Title matches are topical evidence. Body-only matches must carry
		// either multiple strong identifiers or several distinct CJK bigrams
		// so incidental keyword mentions in a long section do not get inlined.
		relevant := false
		switch {
		case asciiTitleHits >= 1:
			relevant = score >= 6
		case cjkTitleHits >= 2:
			relevant = true
		case cjkTitleHits >= 1 && cjkHits >= 2:
			relevant = true
		case strongBodyHits >= 2 || (strongBodyHits >= 1 && score >= 8):
			relevant = true
		case cjkHits >= 4:
			relevant = true
		}
		if relevant {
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
	// Pick highest-scoring non-overlapping ranges so a sparse-heading doc
	// does not inline both a parent section and its child body twice.
	out := make([]agentMarkdownSection, 0, maxCount)
	for _, h := range hits {
		overlap := false
		for _, chosen := range out {
			if h.sec.StartLine <= chosen.EndLine && chosen.StartLine <= h.sec.EndLine {
				overlap = true
				break
			}
		}
		if overlap {
			continue
		}
		out = append(out, h.sec)
		if len(out) >= maxCount {
			break
		}
	}
	return out
}

// extractAgentQueryTokens extracts structural search tokens from a task query:
// ASCII identifiers/filenames (>=3 runes) and CJK bigrams. ASCII and CJK quotas
// are separate so a long Chinese description cannot crowd file names out.
func extractAgentQueryTokens(query string) []string {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil
	}
	const maxASCIITokens = 40
	const maxCJKTokens = 24
	seen := make(map[string]struct{}, 48)
	var asciiOut, cjkOut []string
	addASCII := func(tok string) {
		tok = strings.ToLower(strings.TrimSpace(tok))
		if tok == "" || len(asciiOut) >= maxASCIITokens {
			return
		}
		if _, ok := seen[tok]; ok {
			return
		}
		seen[tok] = struct{}{}
		asciiOut = append(asciiOut, tok)
	}
	addCJK := func(tok string) {
		if tok == "" || len(cjkOut) >= maxCJKTokens {
			return
		}
		if _, ok := seen[tok]; ok {
			return
		}
		seen[tok] = struct{}{}
		cjkOut = append(cjkOut, tok)
	}

	var asciiBuf []rune
	var cjkBuf []rune
	flushASCII := func() {
		if len(asciiBuf) == 0 {
			return
		}
		if len(asciiOut) >= maxASCIITokens {
			asciiBuf = asciiBuf[:0]
			return
		}
		word := strings.Trim(string(asciiBuf), "._-/")
		asciiBuf = asciiBuf[:0]
		if len([]rune(word)) >= 3 {
			addASCII(word)
			// Also split path/identifier parts (e.g. "guiapp/skydive_asr.go" -> "skydive", "asr")
			// and CamelCase segments (e.g. "SkydiveArm" -> "skydive", "arm").
			for _, part := range strings.FieldsFunc(word, func(r rune) bool {
				return r == '/' || r == '\\' || r == '_' || r == '-' || r == '.'
			}) {
				if len([]rune(part)) >= 3 {
					addASCII(part)
					for _, seg := range splitCamelCaseParts(part) {
						if len([]rune(seg)) >= 3 {
							addASCII(seg)
						}
					}
				}
			}
		}
	}
	flushCJK := func() {
		if len(cjkBuf) >= 2 {
			for i := 0; i+1 < len(cjkBuf) && len(cjkOut) < maxCJKTokens; i++ {
				addCJK(string(cjkBuf[i : i+2]))
			}
		}
		cjkBuf = cjkBuf[:0]
	}

	for _, r := range query {
		// Stop scanning as soon as both token budgets are full: a multi-KB
		// reqCtx tail cannot contribute any more tokens anyway.
		if len(asciiOut) >= maxASCIITokens && len(cjkOut) >= maxCJKTokens {
			break
		}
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
	return append(asciiOut, cjkOut...)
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
		ent.cachedAt = time.Now()
		agentsInstructionsCache[projectPath] = ent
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
	if _, exists := agentsInstructionsCache[projectPath]; !exists && len(agentsInstructionsCache) >= agentsInstructionsCacheMaxEntries {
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
		ent.cachedAt = time.Now()
		agentsInstructionsCache[projectPath] = ent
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
