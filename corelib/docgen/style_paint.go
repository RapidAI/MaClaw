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
	gold := mustRGB(style.Colors.Gold)
	switch style.Motif {
	case MotifRail:
		// The rail runs the full height and bleeds off the page edge, so its
		// corners stay cut: rounding them would bite a white notch out of
		// the page corner. The column is the motif's structure, not a shape
		// to round.
		accent := mustRGB(style.Colors.Accent)
		pdf.SetFillColor(accent[0], accent[1], accent[2])
		pdf.RectFromUpperLeftWithStyle(0, 0, 8, layout.pageH, "F")
		// Three ticks at the top-right answer the color column; a small
		// chevron at the column's foot points the eye onward.
		pdfTickRow(pdf, layout.pageW-52, 14, 16, 3.2, 4, 3, 1,
			cssHex(style.Colors.Accent), "FFFFFF")
		pdfChev(pdf, 1.6, layout.pageH-30, 4.8, 6, cssHex(style.Colors.Gold))
	case MotifFrame:
		// The page border rounds its corners: a square-cornered hairline box
		// is the hardest edge in the chrome.
		pdfRoundFrame(pdf, cssHex(style.Colors.Gold), 16, 14, layout.pageW-32, layout.pageH-28, 6, 1.15)
		pdfRoundFrame(pdf, cssHex(style.Colors.Navy), 20, 18, layout.pageW-40, layout.pageH-36, 3, 0.45)
		// A diamond seals the top-left corner; a small triangle nods from the
		// bottom-right — jewelry on the frame's miters. Both sit on the arc
		// centres of the rounded corners, so they stay on the border.
		pdfDia(pdf, 22, 20, 7, 7, cssHex(style.Colors.Gold))
		pdfTriDown(pdf, layout.pageW-26, layout.pageH-23, 8, 6, cssHex(style.Colors.Accent))
	case MotifBand:
		// The header band's corners sit on the page edge, so they stay cut.
		// Its free (lower) edge carries the curve instead: a band that ends
		// in a dead-straight horizontal cut reads as a pasted strip.
		pdfBandCurve(pdf, cssHex(style.Colors.Navy), -8, -4, layout.pageW+16, 12, 4)
		pdfTickRow(pdf, layout.marginX, 14, 22, 5, 4, 3, 1,
			cssHex(style.Colors.Accent), cssHex(style.Colors.Navy))
		pdfChev(pdf, layout.pageW-52, 1.6, 9, 4.8, cssHex(style.Colors.Gold))
		pdfDia(pdf, layout.pageW-36, 4, 8, 8, blendHex(style.Colors.OnDark, style.Colors.Navy, 0.45))
	case MotifLedger:
		// The head rule bows gently: a flat rule across the page reads as a
		// table border.
		pdfCurveRule(pdf, cssHex(style.Colors.Navy), layout.marginX, 19.7, layout.contentW, 2.5, 3.4)
		// Three shrinking gold dots taper the rule's right end.
		for i := 0; i < 3; i++ {
			d := 3.4 - float64(i)*0.9
			pdfDot(pdf, cssHex(style.Colors.Gold), layout.marginX+layout.contentW-8-float64(i)*7+d/2, 18+3.4/2, d/2)
		}
		// A bead dips below the rule's left like a ledger marker: the notch
		// used to be a hard triangle.
		pdfDot(pdf, cssHex(style.Colors.Accent), layout.marginX+4.5, 24, 3)
	case MotifSidebar:
		// The column bleeds off three page edges, so its corners stay cut
		// and the stripe keeps reading as a margin rather than a sticker.
		navy := mustRGB(style.Colors.Navy)
		accent := mustRGB(style.Colors.Accent)
		pdf.SetFillColor(navy[0], navy[1], navy[2])
		pdf.RectFromUpperLeftWithStyle(0, 0, 14, layout.pageH, "F")
		pdf.SetFillColor(accent[0], accent[1], accent[2])
		pdf.RectFromUpperLeftWithStyle(14, 0, 2, layout.pageH, "F")
		// A ring crowns the column; three gold dots march down toward the footer.
		pdfRing(pdf, 7, 26, 4, cssHex(style.Colors.Gold), 0.9)
		for i := 0; i < 3; i++ {
			d := 3.2 - float64(i)*0.8
			pdfDot(pdf, cssHex(style.Colors.Gold), 7, layout.pageH-64-float64(i)*14+d/2, d/2)
		}
	case MotifPlate:
		// The nameplate rounds its corners, and the accent rides inside it: a
		// full-width bar under a rounded block spills over its corners.
		pdfRoundRect(pdf, cssHex(style.Colors.Navy), layout.marginX, 10, layout.contentW, 18, 7)
		pdfPill(pdf, cssHex(style.Colors.Accent), layout.marginX+18, 24, 64, 2.4)
		paintCornerTicks(pdf, layout, gold)
		// Four onDark dots taper toward the plate's right end.
		for i := 0; i < 4; i++ {
			d := 2.6 - float64(i)*0.5
			pdfDot(pdf, cssHex(style.Colors.Gold), layout.marginX+layout.contentW-20-float64(i)*8+d/2, 19, d/2)
		}
		// A small chevron inside the plate's left edge leads the title in.
		pdfChev(pdf, layout.marginX+6, 15, 8, 8, cssHex(style.Colors.OnDark))
	case MotifBaseline:
		// Swiss grid: one hairline baseline, a round marker at its left, and
		// a faint ruled column on the right edge of the page. The rules end
		// in a cap instead of a cut.
		pdfDot(pdf, cssHex(style.Colors.Navy), layout.marginX+3.5, 19.5, 3.5)
		// The header rule bows: a flat hairline across the page reads as a
		// table border.
		pdfCurveRule(pdf, cssHex(style.Colors.Rule), layout.marginX, 26.45, layout.contentW, 2, 0.9)
		pdfPill(pdf, cssHex(style.Colors.Accent), layout.marginX, 26, 34, 0.9)
		faint := blendHex(style.Colors.Rule, "FFFFFF", 0.55)
		for i := 0; i < 3; i++ {
			pdfCurveRule(pdf, faint, layout.marginX, layout.pageH-52+float64(i)*9, layout.contentW, 1.5, 0.5)
		}
	case MotifRibbon:
		// A hanging ribbon: a rounded navy band with a curved tail tucking
		// under its right end and a bowed gold under-edge. The old fold was a
		// skewed parallelogram, and that hard diagonal was the sharpest edge
		// in the chrome.
		// The ribbon's free edge bows instead of running straight across
		// the page.
		pdfBandCurve(pdf, cssHex(style.Colors.Navy), -12, -8, layout.pageW+24, 30, 7)
		pdfRibbon(pdf, blendHex(style.Colors.Accent, style.Colors.Navy, 0.3), layout.pageW-6, 6, 16, 30, -30, 80)
		pdfCurveRule(pdf, cssHex(style.Colors.Gold), 0, 22.8, layout.pageW, 2, 1.6)
		pdfChev(pdf, layout.pageW-30, 6.5, 10, 9, cssHex(style.Colors.OnDark))
	case MotifApex:
		// Angular apex marks: a pale summit pair behind the header, an accent
		// peak riding the top edge, a hairline under it all.
		pdfTri(pdf, layout.pageW-150, 0, 74, 34, blendHex(style.Colors.Navy, "FFFFFF", 0.82))
		pdfTri(pdf, layout.pageW-96, 0, 62, 30, blendHex(style.Colors.Navy, "FFFFFF", 0.68))
		pdfTri(pdf, layout.pageW-58, 0, 58, 28, cssHex(style.Colors.Navy))
		// The accent edge bleeds off the top edge and its free (lower)
		// edge bows: a straight cut across the page reads as a pasted strip.
		pdfBandCurve(pdf, cssHex(style.Colors.Accent), -4, -1.5, layout.pageW+8, 4.5, 1.2)
		pdfPill(pdf, cssHex(style.Colors.Gold), 0, 3, 56, 1.6)
	default:
		// The masthead rounds into a lozenge, and the accent rides inside it:
		// a full-width bar under a rounded block spills over its corners.
		// The masthead's free edge bows; its corners stay cut because they
		// sit on the page edge.
		pdfBandCurve(pdf, cssHex(style.Colors.Navy), -8, -5, layout.pageW+16, 19, 5)
		pdfPill(pdf, cssHex(style.Colors.Accent), 12, 8.4, 72, 2.6)
		// The accent trails off into a run of dots: a bar that stops dead
		// reads as a cut, and the masthead is the first thing on the page.
		pdfDotRow(pdf, blendHex(style.Colors.OnDark, style.Colors.Navy, 0.45), 92, 9.1, 2.6, 5.2, 7)
		// A gold hairline under the masthead bows into a double rule, and a
		// small triangle+diamond pair caps the bar's right end.
		pdfCurveRule(pdf, cssHex(style.Colors.Gold), 0, 18.6, layout.pageW, 3, 0.6)
		pdfTri(pdf, layout.pageW-34, 4.4, 10, 7, cssHex(style.Colors.OnDark))
		pdfDia(pdf, layout.pageW-46, 8, 8, 8, cssHex(style.Colors.Gold))
	}
}

// paintCornerTicks draws the four small L marks the plate motif uses to frame
// the content area. Each tick is two thin rects sharing a corner.
func paintCornerTicks(pdf *gopdf.GoPdf, layout pdfPageLayout, gold [3]uint8) {
	const inset, arm, t = 12.0, 14.0, 1.4
	pdf.SetFillColor(gold[0], gold[1], gold[2])
	corners := [][4]float64{
		{inset, inset, arm, t}, {inset, inset, t, arm},
		{layout.pageW - inset - arm, inset, arm, t}, {layout.pageW - inset - t, inset, t, arm},
		{inset, layout.pageH - inset - t, arm, t}, {inset, layout.pageH - inset - arm, t, arm},
		{layout.pageW - inset - arm, layout.pageH - inset - t, arm, t}, {layout.pageW - inset - t, layout.pageH - inset - arm, t, arm},
	}
	for _, c := range corners {
		pdf.RectFromUpperLeftWithStyle(c[0], c[1], c[2], c[3], "F")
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
	default:
		return ""
	}
}
