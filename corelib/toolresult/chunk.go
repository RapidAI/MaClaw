package toolresult

import (
	"strings"
	"unicode/utf8"
)

const (
	defaultChunkMaxBytes = 4096
	defaultOverlapLines  = 2
	// MinChunkSearchBytes avoids chunking tiny payloads where a direct scan is
	// cheaper and simpler.
	MinChunkSearchBytes = 16 * 1024
)

// Chunk is a bounded UTF-8 slice of a tool result with optional Markdown heading path.
type Chunk struct {
	Index     int
	StartByte int
	EndByte   int
	Heading   string
	Text      string
}

type textLine struct {
	start int
	end   int
	text  string // without trailing \n
}

// ChunkText splits content into bounded chunks (up to maxBytes each, UTF-8 safe).
// Markdown headings start new sections carrying their hierarchical heading path;
// fenced code blocks stay intact when possible; plain text/logs split on line
// boundaries with a small overlap so stack traces stay legible.
func ChunkText(content string, maxBytes int) []Chunk {
	if len(content) == 0 {
		return nil
	}
	if maxBytes <= 0 {
		maxBytes = defaultChunkMaxBytes
	}
	if len(content) <= maxBytes {
		return []Chunk{{
			Index:     0,
			StartByte: 0,
			EndByte:   len(content),
			Heading:   firstHeading(content),
			Text:      content,
		}}
	}

	lines := splitLinesWithOffsets(content)
	chunks := make([]Chunk, 0, len(content)/maxBytes+2)

	var (
		headingStack []headingEntry
		inFence      bool
		fenceMarker  string
		curStart     = -1
		curEnd       = 0
		curHeading   string
		curLines     []textLine
		curFenceHead string
	)

	flush := func(overlap bool) {
		if len(curLines) == 0 {
			return
		}
		text := content[curStart:curEnd]
		chunks = append(chunks, Chunk{
			Index:     len(chunks),
			StartByte: curStart,
			EndByte:   curEnd,
			Heading:   curHeading,
			Text:      text,
		})
		if overlap && !inFence && len(curLines) > defaultOverlapLines {
			keep := curLines[len(curLines)-defaultOverlapLines:]
			// Only keep overlap when it is strictly smaller than the budget.
			ovStart := keep[0].start
			if curEnd-ovStart < maxBytes/2 {
				curLines = append([]textLine(nil), keep...)
				curStart = ovStart
				return
			}
		}
		curLines = curLines[:0]
		curStart = -1
		curEnd = 0
	}

	for _, ln := range lines {
		trimmed := strings.TrimSpace(ln.text)

		if !inFence {
			if level, title := parseMarkdownHeading(trimmed); level > 0 {
				if len(curLines) > 0 {
					flush(false)
				}
				for len(headingStack) > 0 && headingStack[len(headingStack)-1].level >= level {
					headingStack = headingStack[:len(headingStack)-1]
				}
				headingStack = append(headingStack, headingEntry{level: level, title: title})
				curHeading = formatHeadingStack(headingStack)
			}
			if marker := detectFenceOpen(trimmed); marker != "" {
				inFence = true
				fenceMarker = marker
				curFenceHead = trimmed
			}
		} else if isFenceClose(trimmed, fenceMarker) {
			inFence = false
			fenceMarker = ""
			curFenceHead = ""
		}

		lineBytes := ln.end - ln.start
		if lineBytes > maxBytes {
			// Single very long line (e.g., minified JSON): flush existing lines
			// and slice this line on safe UTF-8 boundaries without copying the
			// whole content string.
			if len(curLines) > 0 {
				flush(false)
			}
			heading := formatHeadingStack(headingStack)
			for pos := ln.start; pos < ln.end; {
				end := min(pos+maxBytes, ln.end)
				end = alignUTF8StringEnd(content, pos, end)
				if end <= pos {
					break
				}
				chunks = append(chunks, Chunk{
					Index:     len(chunks),
					StartByte: pos,
					EndByte:   end,
					Heading:   heading,
					Text:      content[pos:end],
				})
				pos = end
			}
			continue
		}

		if curStart < 0 {
			curStart = ln.start
			curHeading = formatHeadingStack(headingStack)
		}
		if len(curLines) > 0 && (ln.end-curStart) > maxBytes {
			// Prefer keeping code blocks intact if we already had content before
			// the fence; otherwise split cleanly at line/blank-line boundary.
			useOverlap := !inFence
			if inFence {
				flush(false)
				curStart = ln.start
				curHeading = formatHeadingStack(headingStack)
				if curFenceHead != "" {
					// Preserve heading context; keep raw byte offsets accurate.
					curHeading = strings.TrimSpace(curHeading + " " + curFenceHead)
				}
			} else {
				flush(useOverlap)
				if curStart < 0 {
					curStart = ln.start
				}
				curHeading = formatHeadingStack(headingStack)
			}
		}
		curLines = append(curLines, ln)
		curEnd = ln.end
	}
	if len(curLines) > 0 {
		flush(false)
	}
	return chunks
}

type headingEntry struct {
	level int
	title string
}

func splitLinesWithOffsets(s string) []textLine {
	out := make([]textLine, 0, strings.Count(s, "\n")+1)
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			out = append(out, textLine{start: start, end: i + 1, text: s[start:i]})
			start = i + 1
		}
	}
	if start < len(s) {
		out = append(out, textLine{start: start, end: len(s), text: s[start:]})
	}
	return out
}

func parseMarkdownHeading(trimmed string) (int, string) {
	if len(trimmed) < 2 || trimmed[0] != '#' {
		return 0, ""
	}
	level := 0
	for level < len(trimmed) && trimmed[level] == '#' && level < 7 {
		level++
	}
	if level == 0 || level > 6 || level >= len(trimmed) || trimmed[level] != ' ' {
		return 0, ""
	}
	title := strings.TrimSpace(trimmed[level:])
	if title == "" {
		return 0, ""
	}
	return level, title
}

func firstHeading(s string) string {
	for _, ln := range strings.SplitN(s, "\n", 12) {
		if level, title := parseMarkdownHeading(strings.TrimSpace(ln)); level > 0 {
			return formatHeadingStack([]headingEntry{{level: level, title: title}})
		}
	}
	return ""
}

func formatHeadingStack(stack []headingEntry) string {
	if len(stack) == 0 {
		return ""
	}
	var b strings.Builder
	for i, e := range stack {
		if i > 0 {
			b.WriteString(" > ")
		}
		for j := 0; j < e.level; j++ {
			b.WriteByte('#')
		}
		b.WriteByte(' ')
		b.WriteString(e.title)
	}
	return b.String()
}

func detectFenceOpen(trimmed string) string {
	if strings.HasPrefix(trimmed, "```") {
		return "```"
	}
	if strings.HasPrefix(trimmed, "~~~") {
		return "~~~"
	}
	return ""
}

func isFenceClose(trimmed, marker string) bool {
	if marker == "" {
		return false
	}
	return strings.HasPrefix(trimmed, marker) && strings.Trim(trimmed, marker[:1]+" \t\r") == ""
}

// alignUTF8StringEnd adjusts end backward (or forward by one rune if needed) so
// content[start:end] does not split a valid multi-byte UTF-8 rune. Zero alloc.
func alignUTF8StringEnd(content string, start, end int) int {
	if end <= start || end >= len(content) {
		return end
	}
	orig := end
	for end > start && !utf8.RuneStart(content[end]) {
		end--
	}
	if end > start {
		return end
	}
	// Single rune longer than maxBytes edge: step forward to the next boundary.
	end = orig
	for end < len(content) && !utf8.RuneStart(content[end]) {
		end++
	}
	return end
}
