package llm

import (
	"strings"
)

const (
	// A repeated tail must span this many runes before it is treated as
	// degeneration. The old sentence/paragraph filter used to miss any
	// repetition that carried no punctuation or newline; a fixed-size span
	// catches a repeated token or line without depending on boundaries.
	streamDegenerationMinSpanRunes = 512
	// Any periodic suffix up to this period is examined. Longer periods are
	// still covered once they repeat enough; the tail window below bounds the
	// scan.
	streamDegenerationMaxPeriodRunes = 512
	streamDegenerationMinRepeats     = 3
	// The detector examines the last window runes. The tail buffer keeps one
	// extra window of slack so appending tiny deltas compacts the buffer at
	// most once per window runes instead of once per delta.
	streamDegenerationWindowRunes = 4096
	streamDegenerationTailSlack   = 4096
	streamDegenerationCheckFloor  = 64
)

// streamDegenerationGuard watches raw streamed text for a periodic suffix.
// Detection is boundary-independent: a repeated protocol token, a repeated
// short line, or a repeated sentence all end in a periodic run. Once halted
// the caller stops reading the upstream body and drops the repeated tail, so
// the model cannot spend the whole context budget on a degenerate loop.
type streamDegenerationGuard struct {
	tail           []rune
	totalRunes     int
	nextCheckRunes int
	inCodeBlock    bool
	backtickRun    int
	halted         bool
	period         int
	span           int
	revScratch     []rune
	zScratch       []int
}

func newStreamDegenerationGuard() *streamDegenerationGuard {
	return &streamDegenerationGuard{}
}

// Observe appends one raw delta and reports whether degeneration was found.
// The caller must stop forwarding and stop reading the upstream stream once
// it returns true.
func (g *streamDegenerationGuard) Observe(delta string) bool {
	if g == nil || delta == "" {
		return g != nil && g.halted
	}
	if g.halted {
		return true
	}
	// Code blocks legitimately contain repeated lines and structural tokens.
	// Track fenced blocks across deltas: a fence can be split between two
	// chunks, so the backtick run carries over instead of counting per delta.
	// Every fence toggle clears the detection tail, so fenced content never
	// sits in the tail and a closing fence cannot expose repeated code lines
	// as an open-air periodic suffix.
	for _, r := range delta {
		if r == '`' {
			g.backtickRun++
			if g.backtickRun == 3 {
				g.inCodeBlock = !g.inCodeBlock
				g.backtickRun = 0
				g.tail = g.tail[:0]
			}
		} else {
			g.backtickRun = 0
		}
		g.tail = append(g.tail, r)
		g.totalRunes++
	}
	if limit := streamDegenerationWindowRunes + streamDegenerationTailSlack; len(g.tail) > limit {
		drop := len(g.tail) - streamDegenerationWindowRunes
		copy(g.tail, g.tail[drop:])
		g.tail = g.tail[:streamDegenerationWindowRunes]
	}
	if g.totalRunes < g.nextCheckRunes {
		return false
	}
	if !g.inCodeBlock && len(g.tail) >= streamDegenerationMinSpanRunes {
		tail := g.tail
		if len(tail) > streamDegenerationWindowRunes {
			tail = tail[len(tail)-streamDegenerationWindowRunes:]
		}
		if p, span, ok := g.detectPeriodicSuffix(tail); ok {
			g.halted = true
			g.period = p
			g.span = span
			return true
		}
	}
	step := g.totalRunes / 64
	if step < streamDegenerationCheckFloor {
		step = streamDegenerationCheckFloor
	}
	g.nextCheckRunes = g.totalRunes + step
	return false
}

func (g *streamDegenerationGuard) Halted() bool {
	return g != nil && g.halted
}

func (g *streamDegenerationGuard) PeriodRunes() int {
	if g == nil {
		return 0
	}
	return g.period
}

// detectPeriodicSuffix finds whether the tail ends in a rune-periodic suffix
// long enough to be degeneration. It reverses the tail and computes a Z-array:
// for a period p, z[p] is how many more runes before the last p keep matching,
// so p+z[p] is the exact length of the periodic suffix. This is linear in the
// window size and works for any period up to the max. Scratch slices are
// reused across checks so a healthy long stream does not allocate per check.
func (g *streamDegenerationGuard) detectPeriodicSuffix(tail []rune) (period, span int, ok bool) {
	m := len(tail)
	if m < streamDegenerationMinSpanRunes {
		return 0, 0, false
	}
	if cap(g.revScratch) < m {
		g.revScratch = make([]rune, m)
	} else {
		g.revScratch = g.revScratch[:m]
	}
	if cap(g.zScratch) < m {
		g.zScratch = make([]int, m)
	} else {
		g.zScratch = g.zScratch[:m]
		clear(g.zScratch)
	}
	rev := g.revScratch
	z := g.zScratch
	for i := 0; i < m; i++ {
		rev[i] = tail[m-1-i]
	}
	l, r := 0, 0
	for i := 1; i < m; i++ {
		if i < r {
			if z[i-l] < r-i {
				z[i] = z[i-l]
			} else {
				z[i] = r - i
			}
		}
		for i+z[i] < m && rev[z[i]] == rev[i+z[i]] {
			z[i]++
		}
		if i+z[i] > r {
			l, r = i, i+z[i]
		}
	}
	// A unit made of one repeated character (padding, a divider, a long
	// literal) is a homogeneous run, not a repeated unit. The last p runes are
	// homogeneous exactly when p is within the homogeneous suffix of the tail.
	homogeneousSuffix := 0
	last := tail[m-1]
	for i := m - 1; i >= 0 && tail[i] == last; i-- {
		homogeneousSuffix++
	}
	maxPeriod := streamDegenerationMaxPeriodRunes
	if m/2 < maxPeriod {
		maxPeriod = m / 2
	}
	for p := 1; p <= maxPeriod; p++ {
		if p <= homogeneousSuffix {
			continue
		}
		s := p + z[p]
		if s > m {
			s = m
		}
		needed := p * streamDegenerationMinRepeats
		if needed < streamDegenerationMinSpanRunes {
			needed = streamDegenerationMinSpanRunes
		}
		if s >= needed {
			return p, s, true
		}
	}
	return 0, 0, false
}

// trimDegenerateSuffixLoose trims a repeated suffix to one period when the
// caller knows the lane already halted as degenerate. The live guard requires
// a 512-rune span; a secondary lane (inline <think> reasoning) can hold a
// shorter repeat because the halting raw lane also carried tags. It only
// removes a suffix with at least two complete periods and skips homogeneous
// runs, matching the live detector's exclusions.
func trimDegenerateSuffixLoose(b *strings.Builder) int {
	if b == nil || b.Len() == 0 {
		return 0
	}
	runes := []rune(b.String())
	n := len(runes)
	if n < 2 {
		return 0
	}
	tail := runes
	if len(tail) > streamDegenerationWindowRunes {
		tail = tail[len(tail)-streamDegenerationWindowRunes:]
	}
	m := len(tail)
	last := tail[m-1]
	homogeneousSuffix := 0
	for i := m - 1; i >= 0 && tail[i] == last; i-- {
		homogeneousSuffix++
	}
	maxPeriod := m / 2
	if maxPeriod > streamDegenerationMaxPeriodRunes {
		maxPeriod = streamDegenerationMaxPeriodRunes
	}
	const (
		looseMinRepeats   = 4
		looseMinSpanRunes = streamDegenerationCheckFloor
	)
	for p := 1; p <= maxPeriod; p++ {
		if p <= homogeneousSuffix {
			continue
		}
		i := m - 1
		for i-p >= 0 && tail[i] == tail[i-p] {
			i--
		}
		suffix := m - (i + 1)
		if suffix >= looseMinRepeats*p && suffix >= looseMinSpanRunes {
			return trimStreamDegenerationSuffix(b, p)
		}
	}
	return 0
}

func trimDegenerateTextLoose(s string) string {
	if s == "" {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	b.WriteString(s)
	if trimDegenerateSuffixLoose(&b) == 0 {
		return s
	}
	return b.String()
}

// trimStreamDegenerationSuffix removes the repeated tail from b, keeping one
// period of the periodic suffix. It walks the real buffer instead of the
// bounded detection window, so a single large delta cannot leave repeated
// copies behind.
func trimStreamDegenerationSuffix(b *strings.Builder, period int) int {
	if b == nil || period <= 0 || b.Len() == 0 {
		return 0
	}
	runes := []rune(b.String())
	n := len(runes)
	if n <= period {
		return 0
	}
	i := n - 1
	for i-period >= 0 && runes[i] == runes[i-period] {
		i--
	}
	trim := n - (i + 1)
	if trim <= 0 {
		return 0
	}
	if max := n - period; trim > max {
		trim = max
	}
	b.Reset()
	b.WriteString(string(runes[:n-trim]))
	return trim
}

// CleanStreamDegenerationText trims a periodic degenerate tail from a fully
// assembled text. Hosts that parse their own stream or receive a complete
// fallback body reuse the same detector as the live guard instead of growing
// a second heuristic. One period of the repeated suffix is kept.
func CleanStreamDegenerationText(s string) string {
	if s == "" {
		return s
	}
	guard := newStreamDegenerationGuard()
	if !guard.Observe(s) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	b.WriteString(s)
	trimStreamDegenerationSuffix(&b, guard.PeriodRunes())
	return b.String()
}

// cleanDegenerationBeforeInlineThinkPeel trims a periodic buffered body only
// when it carries an inline think marker. Peeling a <think> loop can shorten
// the lane below the final guard's span; ordinary buffered text without think
// markers keeps its raw boundary and still gets the final lane floor.
func cleanDegenerationBeforeInlineThinkPeel(raw string) string {
	if raw == "" {
		return raw
	}
	openIdx, _ := thinkMarkerAt(raw, thinkOpenMarkers)
	closeIdx, _ := thinkMarkerAt(raw, thinkCloseMarkers)
	if openIdx < 0 && closeIdx < 0 {
		return raw
	}
	return CleanStreamDegenerationText(raw)
}

// TrimStreamDegenerationLooseText trims a repeated suffix down to one period
// when a caller already halted a raw lane whose period differs from the lane
// it assembled (inline <think> tags shift or dilute the visible/reasoning
// period). It requires at least four complete periods and a 64-rune span,
// skipping homogeneous runs, so pass text a live guard already proved
// degenerate.
func TrimStreamDegenerationLooseText(s string) string {
	return trimDegenerateTextLoose(s)
}

// StreamDegenerationGuard exposes the periodic-tail detector to hosts that
// parse their own provider streams (for example the desktop GUI's Responses
// SSE and WebSocket readers). Reusing the same detector keeps every transport
// on one halt policy instead of growing a second copy of the heuristic.
type StreamDegenerationGuard = streamDegenerationGuard

// NewStreamDegenerationGuard returns a guard with no observed history.
func NewStreamDegenerationGuard() *StreamDegenerationGuard {
	return newStreamDegenerationGuard()
}

// TrimStreamDegenerationSuffix removes the repeated tail from b, keeping one
// period, and returns how many runes were trimmed. Callers that detected a
// halt with StreamDegenerationGuard pass PeriodRunes() here to cut the buffer
// they assembled themselves.
func TrimStreamDegenerationSuffix(b *strings.Builder, period int) int {
	return trimStreamDegenerationSuffix(b, period)
}
