package docgen

import (
	"fmt"
	"math"
	"strings"
	"sync/atomic"

	gopdf "github.com/VantageDataChat/GoPDF2"
	ttfcore "github.com/VantageDataChat/GoPDF2/fontmaker/core"
)

func paintPageChrome(pdf *gopdf.GoPdf, layout pdfPageLayout, style Style) {
	if pdf == nil || style.ID == "" {
		return
	}
	phase := styleVisualSeed(style.ID)
	switch style.Motif {
	case MotifRail:
		// Sweeping vertical wave rail replaces the rigid straight edge.
		pdfCurvedSidePanel(pdf, blendHex(style.Colors.Accent, "FFFFFF", 0.72), 11, layout.pageH, 3.2, 1.5, phase+0.8)
		pdfCurvedSidePanel(pdf, cssHex(style.Colors.Accent), 6.5, layout.pageH, 2.5, 1.5, phase)
		pdfPillCluster(pdf, cssHex(style.Colors.Accent), cssHex(style.Colors.Gold), layout.pageW-layout.marginX-46, 13, 2.8, 3.8, []float64{44, 28})
		pdfDot(pdf, cssHex(style.Colors.Gold), 4, layout.pageH-28, 2.4)
	case MotifFrame:
		// Softly rounded double dossier frame with bead accents.
		pdfRoundFrame(pdf, cssHex(style.Colors.Gold), 16, 14, layout.pageW-32, layout.pageH-28, 11, 1.15)
		pdfRoundFrame(pdf, cssHex(style.Colors.Navy), 21, 19, layout.pageW-42, layout.pageH-38, 7, 0.45)
		pdfDot(pdf, cssHex(style.Colors.Gold), 25, 23, 2.8)
		pdfRing(pdf, layout.pageW-25, layout.pageH-23, 3.2, cssHex(style.Colors.Accent), 0.9)
		pdfDot(pdf, cssHex(style.Colors.Gold), layout.pageW/2, 14, 2.2)
	case MotifBand:
		// Asymmetric flowing layered wave header distinct from Masthead.
		pdfWaveBand(pdf, blendHex(style.Colors.Accent, "FFFFFF", 0.68), 0, 0, layout.pageW, 24, 6.5, 0.85, phase+1.1)
		pdfWaveBand(pdf, cssHex(style.Colors.Navy), 0, 0, layout.pageW, 18, 5.5, 0.7, phase)
		pdfPill(pdf, cssHex(style.Colors.Gold), layout.marginX, 9.5, 48, 3.0)
		pdfDotRow(pdf, cssHex(style.Colors.OnDark), layout.pageW-layout.marginX-32, 9.0, 3.6, 5.5, 3)
	case MotifLedger:
		// Double flowing wave rule with rounded index dot.
		pdfWaveRule(pdf, cssHex(style.Colors.Navy), layout.marginX, 18, layout.contentW, 2.4, 1.4, phase, 3.2)
		pdfWaveRule(pdf, cssHex(style.Colors.Gold), layout.marginX, 23, layout.contentW*0.42, 1.6, 1.4, phase+0.6, 0.9)
		for i := 0; i < 3; i++ {
			d := 3.6 - float64(i)*0.8
			pdfDot(pdf, cssHex(style.Colors.Gold), layout.marginX+layout.contentW-8-float64(i)*7.5+d/2, 18, d/2)
		}
		pdfDot(pdf, cssHex(style.Colors.Accent), layout.marginX+4.5, 23.5, 3.2)
	case MotifSidebar:
		// Curved organic spine with concentric arc mark.
		pdfCurvedSidePanel(pdf, blendHex(style.Colors.Accent, "FFFFFF", 0.65), 16, layout.pageH, 3.6, 1.2, phase+0.6)
		pdfCurvedSidePanel(pdf, cssHex(style.Colors.Navy), 12, layout.pageH, 2.8, 1.2, phase)
		pdfRing(pdf, 7, 26, 4, cssHex(style.Colors.Gold), 0.9)
		for i := 0; i < 3; i++ {
			d := 3.4 - float64(i)*0.8
			pdfDot(pdf, cssHex(style.Colors.Gold), 7, layout.pageH-64-float64(i)*14+d/2, d/2)
		}
	case MotifPlate:
		// Floating rounded nameplate with rounded corner brackets.
		pdfRoundRect(pdf, blendHex(style.Colors.Navy, "FFFFFF", 0.85), layout.marginX+2, 12, layout.contentW, 17, 8.5)
		pdfRoundRect(pdf, cssHex(style.Colors.Navy), layout.marginX, 10, layout.contentW, 17, 8.5)
		pdfPill(pdf, cssHex(style.Colors.Accent), layout.marginX+16, 17.2, 54, 2.8)
		pdfSoftCornerBrackets(pdf, layout, cssHex(style.Colors.Gold), 12, 14, 6, 1.1)
		for i := 0; i < 4; i++ {
			d := 2.8 - float64(i)*0.5
			pdfDot(pdf, cssHex(style.Colors.Gold), layout.marginX+layout.contentW-18-float64(i)*7.5+d/2, 18.5, d/2)
		}
	case MotifBaseline:
		// Swiss modernist grid with soft flowing wave baseline.
		pdfDot(pdf, cssHex(style.Colors.Navy), layout.marginX+4, 19.5, 3.2)
		pdfRing(pdf, layout.marginX+4, 19.5, 6.2, cssHex(style.Colors.Accent), 0.7)
		pdfWaveRule(pdf, cssHex(style.Colors.Rule), layout.marginX, 26.5, layout.contentW, 1.8, 1.2, phase, 0.85)
		pdfPill(pdf, cssHex(style.Colors.Accent), layout.marginX+14, 25.0, 32, 2.0)
		faint := blendHex(style.Colors.Rule, "FFFFFF", 0.58)
		for i := 0; i < 3; i++ {
			pdfWaveRule(pdf, faint, layout.marginX, layout.pageH-52+float64(i)*9, layout.contentW, 1.4, 1.0, phase+float64(i)*0.5, 0.5)
		}
	case MotifRibbon:
		// Flowing double S-wave hanging ribbon header.
		pdfWaveBand(pdf, blendHex(style.Colors.Accent, "FFFFFF", 0.72), 0, 0, layout.pageW, 24, 5.5, 1.0, phase+1.2)
		pdfWaveBand(pdf, cssHex(style.Colors.Navy), 0, 0, layout.pageW, 18, 4.8, 0.9, phase)
		pdfWaveRule(pdf, cssHex(style.Colors.Gold), 0, 19.5, layout.pageW, 4.8, 0.9, phase, 1.5)
		pdfDot(pdf, cssHex(style.Colors.OnDark), layout.pageW-layout.marginX, 9.5, 3.0)
	case MotifApex:
		// Rolling soft hills in miniature along the top-right edge.
		pdfSoftMountainRange(pdf, blendHex(style.Colors.Navy, "FFFFFF", 0.84), layout.pageW-170, 26, 170, 22, 0.32, 0.32)
		pdfSoftMountainRange(pdf, blendHex(style.Colors.Navy, "FFFFFF", 0.65), layout.pageW-120, 26, 120, 18, 0.58, 0.28)
		pdfSoftMountainRange(pdf, cssHex(style.Colors.Navy), layout.pageW-78, 26, 78, 15, 0.76, 0.28)
		pdfWaveBand(pdf, cssHex(style.Colors.Accent), 0, 0, layout.pageW, 4.5, 2.0, 0.8, phase)
		pdfPill(pdf, cssHex(style.Colors.Gold), layout.marginX, 7.5, 48, 2.2)
	case MotifHorizon:
		// Rising sun arc miniature at top-right + warm flowing baseline.
		pdfConcentricArcs(pdf, cssHex(style.Colors.Accent), "FFFFFF", layout.pageW-layout.marginX-24, 24, 10, 7, 3, 180, 360, 0.9)
		pdfDot(pdf, cssHex(style.Colors.Gold), layout.pageW-layout.marginX-24, 20, 3.8)
		pdfWaveRule(pdf, cssHex(style.Colors.Navy), layout.marginX, 24, layout.contentW, 2.0, 1.0, phase, 1.1)
	case MotifBotanic:
		// Organic mini pebble/leaf cluster + soft wave accent rule.
		pdfBlob(pdf, blendHex(style.Colors.Accent, "FFFFFF", 0.65), layout.pageW-layout.marginX-18, 16, 10, 0.24, phase)
		pdfBlob(pdf, blendHex(style.Colors.Navy, "FFFFFF", 0.55), layout.pageW-layout.marginX-34, 18, 7, 0.22, phase+1.2)
		pdfWaveRule(pdf, cssHex(style.Colors.Accent), layout.marginX, 22, layout.contentW*0.72, 2.2, 1.4, phase, 1.2)
		pdfDot(pdf, cssHex(style.Colors.Gold), layout.marginX+layout.contentW*0.72+8, 22, 2.6)
	case MotifArch:
		// Gallery mini arch crest at top-left + brass curved hairline.
		pdfRoundRectEdge(pdf, cssHex(style.Colors.Navy), layout.marginX, 8, 16, 16, 8, pdfRoundEdgeTop)
		pdfDot(pdf, cssHex(style.Colors.Gold), layout.marginX+8, 15, 2.6)
		pdfWaveRule(pdf, cssHex(style.Colors.Gold), layout.marginX+24, 21, layout.contentW-24, 1.8, 0.9, phase, 1.0)
	default:
		// Masthead: soft layered 2-tone wave band echoing the cover, kept compact
		// so the wave crest stays clear of body headings on content pages.
		pdfLayeredWaveBand(pdf, cssHex(style.Colors.Navy), cssHex(style.Colors.Accent), cssHex(style.Colors.Gold), 0, 0, layout.pageW, 16, 3.5, phase)
		pdfPill(pdf, cssHex(style.Colors.Accent), layout.marginX, 8.5, 52, 2.8)
		pdfDot(pdf, cssHex(style.Colors.Gold), layout.pageW-layout.marginX, 9.8, 3.8)
	}
}

func blendHex(a, b string, t float64) string {
	ca, cb := mustRGB(a), mustRGB(b)
	mix := func(x, y uint8) uint8 {
		v := math.Round(float64(x)*(1-t) + float64(y)*t)
		if v < 0 {
			v = 0
		}
		if v > 255 {
			v = 255
		}
		return uint8(v)
	}
	return formatHex([3]uint8{mix(ca[0], cb[0]), mix(ca[1], cb[1]), mix(ca[2], cb[2])})
}

func styledTitleColors(style Style) (title, subtitle, project, brand, size string) {
	title = cssHex(style.Colors.Navy)
	subtitle = cssHex(style.Colors.Accent)
	project = cssHex(style.Colors.Ink)
	brand = cssHex(style.Colors.Meta)
	size = "18pt"
	switch style.Motif {
	case MotifFrame:
		title = cssHex(style.Colors.Accent)
		subtitle = cssHex(style.Colors.Gold)
	case MotifRail:
		title = cssHex(style.Colors.Ink)
		subtitle = cssHex(style.Colors.Accent)
	case MotifLedger:
		size = "15pt"
		subtitle = cssHex(style.Colors.Meta)
	case MotifBaseline:
		title = cssHex(style.Colors.Ink)
		subtitle = cssHex(style.Colors.Meta)
		size = "19pt"
	case MotifApex:
		subtitle = cssHex(style.Colors.Gold)
	case MotifHorizon:
		title = cssHex(style.Colors.Navy)
		subtitle = cssHex(style.Colors.Accent)
	case MotifBotanic:
		title = cssHex(style.Colors.Ink)
		subtitle = cssHex(style.Colors.Accent)
	case MotifArch:
		title = cssHex(style.Colors.Navy)
		subtitle = cssHex(style.Colors.Gold)
	}
	return title, subtitle, project, brand, size
}

// styleRuleGlyph is the body-font character used for a markdown rule.
// selectStyleRuleGlyph picks the first one the embedded face actually maps.
// A missing box-drawing glyph would print as .notdef. Stored in an
// atomic.Value because detection re-selects it whenever the active face
// changes (embedded fallback → late-arriving real font) while renders on
// other goroutines read it.
var styleRuleGlyph atomic.Value // string

func ruleGlyph() string {
	if v := styleRuleGlyph.Load(); v != nil {
		return v.(string)
	}
	return "━"
}

// styleRuleFont dedupes selection: both call sites run inside
// detectSystemFonts under fontDetectMu, and parsing a CJK face costs ~12ms —
// far too much to repeat on every probe of a bare host, where the same
// embedded face is re-selected each time. The slice itself is retained
// (not just the head pointer) so the backing array can never be freed and
// its address reused by a different font.
var styleRuleFont []byte

func selectStyleRuleGlyph(font []byte) {
	if len(font) == 0 {
		return
	}
	if len(styleRuleFont) > 0 && &styleRuleFont[0] == &font[0] {
		return
	}
	var parser ttfcore.TTFParser
	if err := parser.ParseFontData(font); err != nil {
		return
	}
	chars := parser.Chars()
	for _, r := range []rune{'━', '—', '－'} {
		if _, ok := chars[int(r)]; ok {
			styleRuleGlyph.Store(string(r))
			styleRuleFont = font
			return
		}
	}
}

func styledRuleHTML(style Style) string {
	if style.ID == "" {
		return "<hr/>"
	}
	return fmt.Sprintf(`<p style="font-size:6pt; color:%s">%s</p>`, cssHex(style.Colors.Rule), strings.Repeat(ruleGlyph(), 68))
}

// styleMarkGlyph is the round mark the styles put in front of a heading and
// a quote. It used to be a fullwidth bar (U+FF5C), but that bar was the
// hardest 90-degree mark left on the page; the dot sits in the same GB2312
// symbol block, so the embedded subset still carries it. Block-element bars
// such as U+258D are missing from Noto Sans CJK and would print as .notdef.
const styleMarkGlyph = "\u25CF"

// headingMark is the glyph or number prefix a motif puts before a heading.
// index is the 1-based H2 counter. The masthead keeps its round mark and
// adds the section number; band, sidebar, and plate lead with the number.
// Frame, rail, and ledger stay plain so their frames and rules carry the
// structure alone.
func headingMark(style Style, prefix string, index int) string {
	if style.ID == "" || prefix != "## " {
		return ""
	}
	accent := cssHex(style.Colors.Accent)
	gold := cssHex(style.Colors.Gold)
	switch style.Motif {
	case MotifMasthead:
		return fmt.Sprintf(`<span style="color:%s">%02d %s </span>`, accent, index, styleMarkGlyph)
	case MotifBand, MotifSidebar, MotifPlate:
		return fmt.Sprintf(`<span style="color:%s">%02d </span><span style="color:%s">/ </span>`, accent, index, gold)
	case MotifBaseline:
		// The baseline marker is a dot, matching the round marker the chrome
		// and the cover already draw for this motif.
		return fmt.Sprintf(`<span style="color:%s">%02d </span><span style="color:%s">%s </span>`, gold, index, accent, styleMarkGlyph)
	case MotifRibbon:
		return fmt.Sprintf(`<span style="color:%s">%02d </span><span style="color:%s">◆ </span>`, accent, index, gold)
	case MotifApex:
		return fmt.Sprintf(`<span style="color:%s">▲ </span><span style="color:%s">%02d </span>`, gold, accent, index)
	case MotifHorizon:
		return fmt.Sprintf(`<span style="color:%s">○ </span><span style="color:%s">%02d </span>`, gold, accent, index)
	case MotifBotanic:
		return fmt.Sprintf(`<span style="color:%s">%s </span><span style="color:%s">%02d </span>`, accent, styleMarkGlyph, gold, index)
	case MotifArch:
		return fmt.Sprintf(`<span style="color:%s">%02d </span><span style="color:%s">◆ </span>`, gold, index, accent)
	default:
		return ""
	}
}
