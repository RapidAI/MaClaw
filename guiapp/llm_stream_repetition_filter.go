package guiapp

import (
	"github.com/RapidAI/CodeClaw/corelib/llm"
	"strings"
	"unicode/utf8"
)

// repetitionFilter detects and suppresses repetitive text in LLM streaming
// output. When the LLM degenerates into repeating the same sentence or
// block of sentences, this filter stops forwarding the repeated content
// to the downstream callback (typically the frontend onToken handler).
//
// Detection strategy - two layers:
//
// Layer 1 (sentence-based):
//   - Split pending buffer on sentence boundaries (Chinese and ASCII punctuation).
//   - Track normalized sentences in a sliding window.
//   - Detect repeating patterns of 1-4 sentences.
//
// Layer 2 (paragraph-based):
//   - Split pending buffer on paragraph boundaries (\n\n).
//   - Track normalized paragraphs in a sliding window.
//   - Detect repeating patterns of 1-3 paragraphs.
//   - This catches structured content (Markdown tables, lists) that
//     doesn't use sentence-ending punctuation but repeats as blocks.
//
// Both layers share the same pending buffer. On each Write(), the buffer
// is scanned for the earliest boundary (sentence or paragraph). Content
// up to that boundary is emitted and tracked by the corresponding layer.
//
// If either layer detects repetition reaching repMaxConsecutive times,
// suppress further output and set a "halted" flag.

const (
	repWindowMaxSentences     = 20
	repMinSentenceRunes       = 15
	repMaxConsecutive         = 2
	repMaxPatternLen          = 4
	repWindowMaxRunes         = 2000
	repWindowMaxParagraphs    = 12
	repMinParagraphRunes      = 30
	repMaxParagraphPatternLen = 3
)

func sentenceBoundary(r rune) bool {
	switch r {
	case '\u3002', '\uff01', '\uff1f', '!', '?':
		return true
	}
	return false
}

type repetitionFilter struct {
	downstream llm.TokenCallback

	// pending accumulates tokens until a boundary is found.
	pending            strings.Builder
	pendingRunes       int
	scannedBytes       int
	nextLongCheckRunes int

	// Layer 1: sentence-level tracking.
	recentSentences []string

	// Layer 2: paragraph-level tracking.
	recentParagraphs []string

	halted          bool
	suppressedRunes int
	inCodeBlock     bool // code blocks (``` fenced) bypass repetition detection
}

func newRepetitionFilter(downstream llm.TokenCallback) *repetitionFilter {
	return &repetitionFilter{downstream: downstream}
}

// trackCodeBlockFences toggles inCodeBlock when a ``` fence is encountered.
// Counts occurrences of ``` in the text (each toggles the state).
func (f *repetitionFilter) trackCodeBlockFences(text string) {
	for i := 0; i < len(text)-2; i++ {
		if text[i] == '`' && text[i+1] == '`' && text[i+2] == '`' {
			f.inCodeBlock = !f.inCodeBlock
			i += 2 // skip past the 3 backticks
		}
	}
}
func (f *repetitionFilter) Write(delta string) {
	if f.halted {
		f.suppressedRunes += utf8.RuneCountInString(delta)
		return
	}

	f.pending.WriteString(delta)
	f.pendingRunes += utf8.RuneCountInString(delta)

	// Drain the pending buffer by splitting on the earliest boundary.
	for {
		text := f.pending.String()
		if text == "" {
			f.scannedBytes = 0
			break
		}

		// Scan only newly appended bytes (with 3-byte overlap for multi-byte
		// UTF-8 runes), reducing O(N^2) scanning to O(N).
		if f.scannedBytes > len(text) {
			f.scannedBytes = 0
		}
		scanFrom := f.scannedBytes - 3
		if scanFrom < 0 {
			scanFrom = 0
		}
		for scanFrom > 0 && !utf8.RuneStart(text[scanFrom]) {
			scanFrom--
		}

		sentIdx := f.findSentenceBoundary(text[scanFrom:])
		if sentIdx >= 0 {
			sentIdx += scanFrom
		}
		// Paragraph breaks can span \n + arbitrary [ \t\r] + \n across chunks,
		// so rewind paraScanFrom past any preceding horizontal whitespace and
		// one preceding newline.
		paraScanFrom := scanFrom
		for paraScanFrom > 0 && (text[paraScanFrom-1] == ' ' || text[paraScanFrom-1] == '\t' || text[paraScanFrom-1] == '\r') {
			paraScanFrom--
		}
		if paraScanFrom > 0 && text[paraScanFrom-1] == '\n' {
			paraScanFrom--
		}
		paraIdx := findParagraphBreak(text[paraScanFrom:])
		if paraIdx >= 0 {
			paraIdx += paraScanFrom
		}

		if sentIdx < 0 && paraIdx < 0 {
			f.scannedBytes = len(text)
			// No boundary. Fallback for very long content without any boundary.
			// Use a geometric check threshold so total work stays O(N) instead
			// of running per token on long code blocks / English prose.
			minCheck := repWindowMaxRunes / 2
			if f.nextLongCheckRunes < minCheck {
				f.nextLongCheckRunes = minCheck
			}
			if f.pendingRunes > f.nextLongCheckRunes {
				inCode := f.inCodeBlock
				if strings.Contains(text, "```") && strings.Count(text, "```")%2 == 1 {
					inCode = !inCode
				}
				if !inCode {
					f.checkLongPendingRepetition(text)
				}
				if !f.halted {
					stride := f.pendingRunes / 8
					if stride < 64 {
						stride = 64
					}
					f.nextLongCheckRunes = f.pendingRunes + stride
				}
			}
			break
		}

		// Use whichever boundary comes first.
		if sentIdx >= 0 && (paraIdx < 0 || sentIdx <= paraIdx) {
			f.drainSentence(text, sentIdx)
		} else {
			f.drainParagraph(text, paraIdx)
		}

		if f.halted {
			// Suppress whatever remains in pending.
			if f.pendingRunes > 0 {
				f.suppressedRunes += f.pendingRunes
				f.pending.Reset()
				f.pendingRunes = 0
				f.scannedBytes = 0
				f.nextLongCheckRunes = 0
			}
			return
		}
	}
}

// findSentenceBoundary returns the byte index just past the first sentence
// boundary rune, or -1 if none found.
func (f *repetitionFilter) findSentenceBoundary(text string) int {
	for i, r := range text {
		if sentenceBoundary(r) {
			return i + utf8.RuneLen(r)
		}
	}
	return -1
}

// drainSentence emits text up to sentEnd, tracks it in Layer 1, and
// updates pending.
func (f *repetitionFilter) drainSentence(text string, sentEnd int) {
	sentence := text[:sentEnd]
	remainder := text[sentEnd:]
	f.pending.Reset()
	f.pending.WriteString(remainder)
	f.pendingRunes = utf8.RuneCountInString(remainder)
	f.scannedBytes = 0
	f.nextLongCheckRunes = 0

	// Toggle code block state on ``` fences.
	f.trackCodeBlockFences(sentence)

	// Emit first, detect after (same as original design).
	f.downstream(sentence)

	// Skip repetition tracking inside code blocks — legitimate data (CSV,
	// tables, logs) often has repeated rows that aren't LLM degeneration.
	if f.inCodeBlock {
		return
	}

	normalized := normalizeSentence(sentence)
	if utf8.RuneCountInString(normalized) < repMinSentenceRunes {
		return
	}

	f.recentSentences = append(f.recentSentences, normalized)
	if len(f.recentSentences) > repWindowMaxSentences {
		drop := len(f.recentSentences) - repWindowMaxSentences
		copy(f.recentSentences, f.recentSentences[drop:])
		clear(f.recentSentences[repWindowMaxSentences:])
		f.recentSentences = f.recentSentences[:repWindowMaxSentences]
	}

	if detectRepetition(f.recentSentences, repMaxPatternLen) {
		f.halted = true
	}
}

// drainParagraph emits text up to (and including) the paragraph break,
// tracks the paragraph content in Layer 2, and updates pending.
func (f *repetitionFilter) drainParagraph(text string, breakStart int) {
	// Find the end of the break: skip all \n, \r, spaces, tabs.
	breakEnd := breakStart
	for breakEnd < len(text) {
		r, sz := utf8.DecodeRuneInString(text[breakEnd:])
		if r == '\n' || r == '\r' || r == ' ' || r == '\t' {
			breakEnd += sz
		} else {
			break
		}
	}

	emitPart := text[:breakEnd]
	remainder := text[breakEnd:]
	f.pending.Reset()
	f.pending.WriteString(remainder)
	f.pendingRunes = utf8.RuneCountInString(remainder)
	f.scannedBytes = 0
	f.nextLongCheckRunes = 0

	// Toggle code block state on ``` fences.
	f.trackCodeBlockFences(emitPart)

	// Emit the content including the break whitespace.
	f.downstream(emitPart)

	// Skip repetition tracking inside code blocks.
	if f.inCodeBlock {
		return
	}

	// Track the paragraph (content before the break, not the break itself).
	paraText := text[:breakStart]
	normalized := normalizeSentence(paraText)
	if utf8.RuneCountInString(normalized) < repMinParagraphRunes {
		return
	}

	f.recentParagraphs = append(f.recentParagraphs, normalized)
	if len(f.recentParagraphs) > repWindowMaxParagraphs {
		excess := len(f.recentParagraphs) - repWindowMaxParagraphs
		copy(f.recentParagraphs, f.recentParagraphs[excess:])
		clear(f.recentParagraphs[repWindowMaxParagraphs:])
		f.recentParagraphs = f.recentParagraphs[:repWindowMaxParagraphs]
	}

	if detectRepetition(f.recentParagraphs, repMaxParagraphPatternLen) {
		f.halted = true
	}
}

func (f *repetitionFilter) Flush() {
	if f.halted {
		return
	}
	remaining := f.pending.String()
	if remaining == "" {
		f.scannedBytes = 0
		return
	}
	f.downstream(remaining)
	f.pending.Reset()
	f.pendingRunes = 0
	f.scannedBytes = 0
	f.nextLongCheckRunes = 0

	// Treat end-of-stream as a paragraph boundary: track the final chunk.
	normalized := normalizeSentence(remaining)
	if utf8.RuneCountInString(normalized) >= repMinParagraphRunes {
		f.recentParagraphs = append(f.recentParagraphs, normalized)
		if detectRepetition(f.recentParagraphs, repMaxParagraphPatternLen) {
			f.halted = true
		}
	}
}

func (f *repetitionFilter) Halted() bool         { return f.halted }
func (f *repetitionFilter) SuppressedRunes() int { return f.suppressedRunes }

// detectRepetition checks if the tail of `window` contains a repeating
// pattern of length 1..maxPatLen. Shared by both Layer 1 and Layer 2.
// Pure function - does not access filter state.
func detectRepetition(window []string, maxPatLen int) bool {
	n := len(window)
	for patLen := 1; patLen <= maxPatLen; patLen++ {
		needed := patLen * repMaxConsecutive
		if n < needed {
			continue
		}
		tail := window[n-needed:]
		pattern := tail[:patLen]
		allMatch := true
		for block := 1; block < repMaxConsecutive; block++ {
			off := block * patLen
			for i := 0; i < patLen; i++ {
				if tail[off+i] != pattern[i] {
					allMatch = false
					break
				}
			}
			if !allMatch {
				break
			}
		}
		if allMatch {
			return true
		}
	}
	return false
}

// checkLongPendingRepetition handles the case where the LLM repeats a
// long phrase without any boundary (no sentence punctuation, no \n\n).
// Uses a single whitespace-normalization pass plus the linear-time Z-algorithm
// (O(N)) instead of O(N²) per-patLen normalization and allocation.
func (f *repetitionFilter) checkLongPendingRepetition(text string) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return
	}
	leadTrimBytes := strings.Index(text, trimmed)
	if leadTrimBytes < 0 {
		leadTrimBytes = 0
	}

	// Build normalized rune slice and the byte offset in text corresponding to
	// each normalized rune in a single O(N) pass.
	normRunes := make([]rune, 0, len(trimmed))
	normByteOff := make([]int, 0, len(trimmed))
	prevSpace := false
	for i, r := range trimmed {
		if r == ' ' || r == '\t' || r == '\r' || r == '\n' {
			if !prevSpace {
				normRunes = append(normRunes, ' ')
				normByteOff = append(normByteOff, leadTrimBytes+i)
				prevSpace = true
			}
		} else {
			normRunes = append(normRunes, r)
			normByteOff = append(normByteOff, leadTrimBytes+i)
			prevSpace = false
		}
	}
	m := len(normRunes)
	if m < repMinSentenceRunes*repMaxConsecutive {
		return
	}

	// Compute Z-array on normRunes in O(m).
	z := make([]int, m)
	l, r := 0, 0
	for i := 1; i < m; i++ {
		if i < r {
			if z[i-l] < r-i {
				z[i] = z[i-l]
			} else {
				z[i] = r - i
			}
		}
		for i+z[i] < m && normRunes[z[i]] == normRunes[i+z[i]] {
			z[i]++
		}
		if i+z[i] > r {
			l, r = i, i+z[i]
		}
	}

	// A repeating block of normalized length patLen appears repMaxConsecutive
	// times from the start iff z[patLen] >= patLen*(repMaxConsecutive-1).
	// Search [m/4, m/2] matching the original long-pending window.
	minPat := m / 4
	if minPat < repMinSentenceRunes {
		minPat = repMinSentenceRunes
	}
	maxPat := m / repMaxConsecutive
	for patLen := minPat; patLen <= maxPat; patLen++ {
		if z[patLen] >= patLen*(repMaxConsecutive-1) {
			cutByte := normByteOff[patLen]
			pattern := text[:cutByte]
			f.downstream(pattern)
			f.halted = true
			f.suppressedRunes += f.pendingRunes - utf8.RuneCountInString(pattern)
			f.pending.Reset()
			f.pendingRunes = 0
			f.scannedBytes = 0
			f.nextLongCheckRunes = 0
			return
		}
	}
}

// findParagraphBreak finds the byte index of the first \n\n (or \n
// followed by optional horizontal whitespace and another \n).
// Returns -1 if not found.
func findParagraphBreak(text string) int {
	// Fast path: no newline at all.
	firstNL := strings.IndexByte(text, '\n')
	if firstNL < 0 || firstNL >= len(text)-1 {
		return -1
	}
	for i := firstNL; i < len(text)-1; {
		r, sz := utf8.DecodeRuneInString(text[i:])
		if r == '\n' {
			j := i + sz
			for j < len(text) {
				r2, sz2 := utf8.DecodeRuneInString(text[j:])
				if r2 == ' ' || r2 == '\t' || r2 == '\r' {
					j += sz2
					continue
				}
				if r2 == '\n' {
					return i
				}
				break
			}
		}
		i += sz
	}
	return -1
}

// normalizeSentence strips leading/trailing whitespace and collapses
// internal whitespace for comparison purposes.
func normalizeSentence(s string) string {
	s = strings.TrimSpace(s)
	var b strings.Builder
	prevSpace := false
	for _, r := range s {
		if r == ' ' || r == '\t' || r == '\r' || r == '\n' {
			if !prevSpace {
				b.WriteRune(' ')
				prevSpace = true
			}
		} else {
			b.WriteRune(r)
			prevSpace = false
		}
	}
	return b.String()
}
