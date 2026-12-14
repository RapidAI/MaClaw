package docgen

import (
	"fmt"
	"strings"

	gopdf "github.com/VantageDataChat/GoPDF2"
)

// The cover page is drawn with raw primitives plus one text box per line:
// InsertHTMLBox paints text only, so every field, band, rule, and panel on
// the cover comes from Rect/Line calls shaped by the style motif. The body
// starts on page 2, and the cover carries no footer — its meta rows replace
// one.

// coverPanelTint mixes a style color toward white for the quiet fields behind
// cover meta text. t is the share of the style color that survives.
func coverPanelTint(hex string, t float64) string {
	return blendHex(hex, "FFFFFF", 1-t)
}

// coverText draws one text line inside the cover.
func coverText(pdf *gopdf.GoPdf, x, y, w, h float64, text string, sizePt float64, color string, bold bool, align string) {
	text = strings.TrimSpace(text)
	if pdf == nil || text == "" || w <= 0 || h <= 0 {
		return
	}
	weight, closeWeight := "", ""
	if bold {
		weight, closeWeight = "<b>", "</b>"
	}
	alignAttr := ""
	if align == "center" {
		alignAttr = "text-align:center; "
	} else if align == "right" {
		alignAttr = "text-align:right; "
	}
	// The bold tag must close inside the paragraph: an unclosed <b> makes the
	// HTML box drop the paragraph's inline color and fall back to default ink.
	html := fmt.Sprintf(`<p style="%sfont-size:%gpt; color:#%s">%s%s%s</p>`, alignAttr, sizePt, color, weight, escapeHTML(text), closeWeight)
	_, _ = pdf.InsertHTMLBox(x, y, w, h, html, gopdf.HTMLBoxOption{
		DefaultFontFamily: "regular",
		DefaultFontSize:   10,
		BoldFontFamily:    "bold",
		LineSpacing:       2,
	})
}

func coverFill(pdf *gopdf.GoPdf, hex string, x, y, w, h float64) {
	rgb := mustRGB(hex)
	pdf.SetFillColor(rgb[0], rgb[1], rgb[2])
	pdf.RectFromUpperLeftWithStyle(x, y, w, h, "F")
}

// coverMetaDate is the date line every cover shows.
func coverMetaDate(spec Spec) string {
	return fileTimestamp(spec).Format("2006-01-02")
}

func coverTitle(spec Spec) string {
	return fallbackText(spec.Title, spec.ProjectName)
}

// coverProjectName is the project line under the title. When it duplicates the
// title (workflow docs name both from the project), it stays empty — the old
// title block had the same guard.
func coverProjectName(spec Spec) string {
	project := strings.TrimSpace(spec.ProjectName)
	if project == "" || project == coverTitle(spec) {
		return ""
	}
	return project
}

// paintStyleCover draws page 1 for the bound style. The motif decides the
// composition; the colors only paint it.
func paintStyleCover(pdf *gopdf.GoPdf, layout pdfPageLayout, style Style, spec Spec) {
	if pdf == nil || style.ID == "" {
		return
	}
	switch style.Motif {
	case MotifRail:
		paintRailCover(pdf, layout, style, spec)
	case MotifFrame:
		paintFrameCover(pdf, layout, style, spec)
	case MotifBand:
		paintBandCover(pdf, layout, style, spec)
	case MotifLedger:
		paintLedgerCover(pdf, layout, style, spec)
	case MotifSidebar:
		paintSidebarCover(pdf, layout, style, spec)
	case MotifPlate:
		paintPlateCover(pdf, layout, style, spec)
	case MotifBaseline:
		paintBaselineCover(pdf, layout, style, spec)
	case MotifRibbon:
		paintRibbonCover(pdf, layout, style, spec)
	case MotifApex:
		paintApexCover(pdf, layout, style, spec)
	default:
		paintMastheadCover(pdf, layout, style, spec)
	}
}

func paintMastheadCover(pdf *gopdf.GoPdf, layout pdfPageLayout, style Style, spec Spec) {
	const bandH = 296
	x := layout.marginX
	w := layout.contentW
	coverFill(pdf, style.Colors.Navy, 0, 0, layout.pageW, bandH)
	// The accent under the band bows instead of running dead straight: a flat
	// colour bar under a header reads as a table border.
	pdfCurveRule(pdf, style.Colors.Accent, 0, bandH+1.5, layout.pageW, 4, 3)
	coverText(pdf, x, 52, w, 20, spec.Brand, 10.5, style.Colors.OnDark, false, "")
	coverText(pdf, x, 108, w, 120, coverTitle(spec), 27, style.Colors.OnDark, true, "")
	pdfPill(pdf, style.Colors.Accent, x, bandH-52, 64, 3)
	coverText(pdf, x, bandH-40, w, 26, spec.Subtitle, 11.5, style.Colors.OnDark, false, "")
	// A quiet dot grid fills the band's quiet right side; a soft blob and
	// a gold diamond lean against it for depth. One wide arc sweeps across
	// the band so the cover carries a curve of its own.
	pdfArc(pdf, blendHex(style.Colors.OnDark, style.Colors.Navy, 0.62), layout.pageW-110, 110, 110, -95, 30, 1.1)
	pdfDotGrid(pdf, layout.pageW-124, 64, 2.2, 9, 6, 3, blendHex(style.Colors.OnDark, style.Colors.Navy, 0.55))
	pdfBlob(pdf, blendHex(style.Colors.OnDark, style.Colors.Navy, 0.82), layout.pageW-66, 171, 30, 0.13, 0.8)
	pdfDia(pdf, layout.pageW-56, 210, 14, 14, style.Colors.Gold)
	// Below the band the meta block reads as tagged fields.
	metaY := bandH + 56.0
	coverMetaLine(pdf, x, metaY, w/2-8, "项目 / PROJECT", coverProjectName(spec), style.Colors.Meta, style.Colors.Ink, "")
	coverMetaLine(pdf, x+w/2+8, metaY, w/2-8, "日期 / DATE", coverMetaDate(spec), style.Colors.Meta, style.Colors.Meta, "")
	// The lower page is empty on purpose; one pale blob and a dot row keep
	// it soft without competing with the meta rows above.
	pdfBlob(pdf, blendHex(style.Colors.Navy, "FFFFFF", 0.88), layout.pageW-150, layout.pageH-230, 78, 0.15, 1.1)
	pdfDotRow(pdf, blendHex(style.Colors.Navy, "FFFFFF", 0.85), x, layout.pageH-190, 3, 9, 6)
	if strings.TrimSpace(spec.FooterHint) != "" {
		coverText(pdf, x, layout.pageH-72, w, 18, spec.FooterHint, 9.5, style.Colors.Meta, false, "")
	}
}

func paintRailCover(pdf *gopdf.GoPdf, layout pdfPageLayout, style Style, spec Spec) {
	const colW = 170.0
	x := colW + 40
	w := layout.pageW - x - layout.marginX
	coverFill(pdf, style.Colors.Navy, 0, 0, colW, layout.pageH)
	// The accent edge is a thin capsule: a hard vertical line beside the
	// rail is one of the sharpest 90 deg edges on the page.
	pdfRoundRect(pdf, style.Colors.Accent, colW, -6, 3, layout.pageH+12, 1.5)
	pdfDot(pdf, style.Colors.Gold, 37, 69, 13)
	// A wide arc turns the rail column into a lit panel.
	pdfArc(pdf, blendHex(style.Colors.OnDark, style.Colors.Navy, 0.86), 40, 300, 88, 190, 350, 0.9)
	coverText(pdf, 24, 96, colW-48, 60, spec.Brand, 10.5, style.Colors.OnDark, false, "")
	coverText(pdf, 24, layout.pageH-96, colW-48, 18, coverMetaDate(spec), 9.5, style.Colors.OnDark, false, "")
	pdfDotGrid(pdf, 38, layout.pageH-150, 3.2, 10, 1, 3, blendHex(style.Colors.Gold, style.Colors.Navy, 0.35))
	// A chevron trail climbs the column's lower half toward the content.
	pdfChev(pdf, 24, layout.pageH-220, 12, 8, blendHex(style.Colors.Gold, style.Colors.Navy, 0.3))
	pdfDia(pdf, colW/2, 130, 10, 10, blendHex(style.Colors.OnDark, style.Colors.Navy, 0.6))
	coverText(pdf, x, 176, w, 130, coverTitle(spec), 25, style.Colors.Ink, true, "")
	splitRulePDF(pdf, x, 345, w*0.6, style.Colors.Gold, coverPanelTint(style.Colors.Meta, 0.25))
	coverText(pdf, x, 366, w, 60, spec.Subtitle, 11.5, style.Colors.Meta, false, "")
	coverMetaLine(pdf, x, 452, w/2-8, "项目 / PROJECT", coverProjectName(spec), style.Colors.Meta, style.Colors.Navy, "")
	pdfTickRow(pdf, x+w/2+8, 470, 16, 2.4, 5, 4, 1, style.Colors.Gold, "FFFFFF")
	// The page below the meta rows is empty; a pale blob keeps that space
	// from reading as a bare white block.
	pdfBlob(pdf, blendHex(style.Colors.Gold, "FFFFFF", 0.9), layout.pageW-140, layout.pageH-220, 72, 0.14, 0.5)
	if strings.TrimSpace(spec.FooterHint) != "" {
		coverText(pdf, x, layout.pageH-96, w, 18, spec.FooterHint, 9.5, style.Colors.Meta, false, "")
	}
}

func paintFrameCover(pdf *gopdf.GoPdf, layout pdfPageLayout, style Style, spec Spec) {
	cx := layout.pageW / 2
	coverFill(pdf, "FFFFFF", 0, 0, layout.pageW, layout.pageH)
	// The dossier border rounds its corners: a square-cornered hairline box
	// is the hardest edge on the page.
	pdfRoundFrame(pdf, style.Colors.Gold, 30, 26, layout.pageW-60, layout.pageH-52, 7, 1.2)
	pdfRoundFrame(pdf, style.Colors.Navy, 38, 34, layout.pageW-76, layout.pageH-68, 4, 0.5)
	// One gold bead sits on each outer corner to carry the dossier identity.
	goldBead := func(cx, cy float64) { pdfDot(pdf, style.Colors.Gold, cx, cy, 2.6) }
	goldBead(37, 33)
	goldBead(layout.pageW-37, 33)
	goldBead(37, layout.pageH-33)
	goldBead(layout.pageW-37, layout.pageH-33)
	// Small rings mark the frame's edge midpoints.
	pdfRing(pdf, cx, 26, 3, style.Colors.Gold, 0.8)
	pdfRing(pdf, cx, layout.pageH-26, 3, style.Colors.Gold, 0.8)
	pdfRing(pdf, 30, layout.pageH/2, 3, style.Colors.Gold, 0.8)
	pdfRing(pdf, layout.pageW-30, layout.pageH/2, 3, style.Colors.Gold, 0.8)
	// Diamonds flank the title's gold rule; a star crowns the brand line.
	pdfDia(pdf, cx-52, 449, 8, 8, style.Colors.Gold)
	pdfDia(pdf, cx+52, 449, 8, 8, style.Colors.Gold)
	pdfStar(pdf, cx, 92, 7, style.Colors.Accent)
	coverText(pdf, cx-180, 108, 360, 20, spec.Brand, 10.5, style.Colors.Meta, false, "center")
	coverText(pdf, cx-210, 316, 420, 110, coverTitle(spec), 24, style.Colors.Accent, true, "center")
	pdfPill(pdf, style.Colors.Gold, cx-36, 448, 72, 2.5)
	// A faint arc inside the frame keeps the dossier from reading as four
	// straight rules.
	pdfArc(pdf, coverPanelTint(style.Colors.Navy, 0.2), cx, 250, 196, 198, 342, 0.7)
	coverText(pdf, cx-210, 466, 420, 48, spec.Subtitle, 11.5, style.Colors.Gold, false, "center")
	coverText(pdf, cx-210, 534, 420, 24, coverProjectName(spec), 12, style.Colors.Ink, true, "center")
	coverText(pdf, cx-210, layout.pageH-118, 420, 18, coverMetaDate(spec), 9.5, style.Colors.Meta, false, "center")
	// The lower-left corner is free; a pale blob and a dot row keep the
	// dossier from reading as four straight rules around empty paper.
	pdfBlob(pdf, blendHex(style.Colors.Navy, "FFFFFF", 0.93), 104, layout.pageH-250, 62, 0.16, 2.1)
	pdfDotRow(pdf, blendHex(style.Colors.Gold, "FFFFFF", 0.86), 104, layout.pageH-150, 3, 9, 5)
}

func paintBandCover(pdf *gopdf.GoPdf, layout pdfPageLayout, style Style, spec Spec) {
	const bandH = 272
	x := layout.marginX
	w := layout.contentW
	coverFill(pdf, style.Colors.Navy, 0, 0, layout.pageW, bandH)
	coverText(pdf, x, 104, w, 110, coverTitle(spec), 26, style.Colors.OnDark, true, "")
	pdfPill(pdf, style.Colors.Gold, x, bandH-58, 84, 6)
	coverText(pdf, x, bandH-42, w, 24, spec.Subtitle, 11.5, style.Colors.OnDark, false, "")
	coverText(pdf, x, 54, w, 18, spec.Brand, 10, style.Colors.OnDark, false, "")
	// A bowed accent curve closes the band instead of a straight colour bar.
	pdfCurveRule(pdf, style.Colors.Accent, 0, bandH, layout.pageW, 3, 2)
	// A marching chevron and a pale diamond give the band's right end motion.
	pdfChev(pdf, layout.pageW-72, bandH-44, 14, 10, style.Colors.Gold)
	pdfDia(pdf, layout.pageW-46, bandH-38, 12, 12, blendHex(style.Colors.OnDark, style.Colors.Navy, 0.5))
	coverText(pdf, x, bandH+52, w, 24, coverProjectName(spec), 12.5, style.Colors.Ink, true, "")
	// The field rule bows: a flat hairline across the page reads as a table
	// edge, a bowed one reads as a drawn divider.
	pdfCurveRule(pdf, coverPanelTint(style.Colors.Meta, 0.25), x, bandH+86, w, 2.5, 0.8)
	coverMetaLine(pdf, x, bandH+98, w/2-8, "日期 / DATE", coverMetaDate(spec), style.Colors.Meta, style.Colors.Meta, "")
	pdfTickRow(pdf, x+w/2+8, bandH+106, 16, 2.4, 5, 4, 1, style.Colors.Gold, "FFFFFF")
	if strings.TrimSpace(spec.FooterHint) != "" {
		coverText(pdf, x, layout.pageH-88, w, 18, spec.FooterHint, 9.5, style.Colors.Meta, false, "")
	}
	// The bottom strip rounds its top corners; the flat bottom edge stays on
	// the page edge.
	// The bottom band keeps the page-side corners square: a rounded
	// corner on the page edge bites a white notch out of it.
	pdfRoundRectEdge(pdf, style.Colors.Accent, -8, layout.pageH-10, layout.pageW+16, 10, 5, pdfRoundEdgeTop)
	// Three light dots ride the bottom strip.
	for i := 0; i < 3; i++ {
		pdfDot(pdf, style.Colors.OnDark, layout.pageW/2-16.3+float64(i)*14, layout.pageH-5.8, 1.7)
	}
	// A soft arc rises out of the band's right end.
	pdfArc(pdf, blendHex(style.Colors.OnDark, style.Colors.Navy, 0.64), layout.pageW-70, 70, 92, -80, 40, 0.9)
	// The space under the meta row is empty; a pale blob fills it softly.
	pdfBlob(pdf, blendHex(style.Colors.Navy, "FFFFFF", 0.9), layout.pageW-150, layout.pageH-230, 74, 0.13, 1.7)
}

func paintLedgerCover(pdf *gopdf.GoPdf, layout pdfPageLayout, style Style, spec Spec) {
	x := layout.marginX
	w := layout.contentW
	coverText(pdf, x, 56, w, 18, spec.Brand, 10, style.Colors.Meta, false, "")
	// The heavy head rule bows gently instead of ruling the page flat.
	pdfCurveRule(pdf, style.Colors.Navy, x, 99, w, 3, 6)
	// A bead dips under the heavy rule like a ledger index tab: a square
	// notch there was the sharpest corner in the block.
	pdfDot(pdf, style.Colors.Accent, x+6, 105.4, 3.4)
	pdfDia(pdf, x+w-8, 99, 12, 12, style.Colors.Gold)
	coverText(pdf, x, 128, w, 120, coverTitle(spec), 25, style.Colors.Navy, true, "")
	pdfPill(pdf, style.Colors.Gold, x, 262, 72, 3)
	coverText(pdf, x, 280, w, 48, spec.Subtitle, 11.5, style.Colors.Meta, false, "")
	coverMetaLine(pdf, x, 340, w/2-8, "项目 / PROJECT", coverProjectName(spec), style.Colors.Meta, style.Colors.Ink, "")
	pdfTickRow(pdf, x+w/2+8, 352, 16, 2.4, 5, 4, 1, style.Colors.Gold, "FFFFFF")
	// A quiet ruled field above the meta row nods to the ledger grid. Anchored
	// to the page bottom so B5 keeps it clear of the date line.
	gridTop := layout.pageH - 282
	for i := 0; i < 4; i++ {
		y := gridTop + float64(i)*26
		// Each ledger rule bows a little, so the field reads as drawn lines
		// rather than a ruled table.
		pdfCurveRule(pdf, coverPanelTint(style.Colors.Navy, 0.16), x, y, w, 2, 0.7)
	}
	pdfPill(pdf, style.Colors.Accent, x, gridTop, 120, 2)
	coverText(pdf, x, layout.pageH-92, w/2, 18, coverMetaDate(spec), 9.5, style.Colors.Meta, false, "")
	if strings.TrimSpace(spec.FooterHint) != "" {
		// Right half only: a wrapped hint must not reach the date on the left.
		coverText(pdf, x+w/2+8, layout.pageH-92, w/2-8, 18, spec.FooterHint, 9.5, style.Colors.Meta, false, "right")
	}
}

func paintSidebarCover(pdf *gopdf.GoPdf, layout pdfPageLayout, style Style, spec Spec) {
	const colW = 64.0
	x := colW + 46
	w := layout.pageW - x - layout.marginX
	coverFill(pdf, style.Colors.Navy, 0, 0, colW, layout.pageH)
	// The accent edge is a thin capsule, not a hard vertical line.
	pdfRoundRect(pdf, style.Colors.Accent, colW, -6, 4, layout.pageH+12, 2)
	pdfDot(pdf, style.Colors.Gold, 32, 70, 14)
	// A quiet arc lifts the column off the page edge.
	pdfArc(pdf, blendHex(style.Colors.OnDark, style.Colors.Navy, 0.86), 32, 300, 24, 190, 350, 0.8)
	pdfDotGrid(pdf, 27, 104, 3.2, 10, 1, 3, blendHex(style.Colors.Gold, style.Colors.Navy, 0.35))
	// A light triangle points up from the column's foot toward the title.
	pdfTri(pdf, 22, layout.pageH-64, 20, 14, blendHex(style.Colors.Gold, style.Colors.Navy, 0.3))
	coverText(pdf, x, 168, w, 20, spec.Brand, 10.5, style.Colors.Meta, false, "")
	coverText(pdf, x, 196, w, 140, coverTitle(spec), 25, style.Colors.Ink, true, "")
	pdfPill(pdf, style.Colors.Accent, x, 372, 64, 3)
	coverText(pdf, x, 392, w, 60, spec.Subtitle, 11.5, style.Colors.Meta, false, "")
	coverMetaLine(pdf, x, 488, w/2-8, "项目 / PROJECT", coverProjectName(spec), style.Colors.Meta, style.Colors.Navy, "")
	coverText(pdf, x, layout.pageH-96, w/2, 18, coverMetaDate(spec), 9.5, style.Colors.Meta, false, "")
	// The lower right of the cover is empty; a pale blob keeps it soft.
	pdfBlob(pdf, blendHex(style.Colors.Gold, "FFFFFF", 0.9), layout.pageW-140, layout.pageH-230, 70, 0.15, 0.9)
	if strings.TrimSpace(spec.FooterHint) != "" {
		// Right half only: a wrapped hint must not reach the date on the left.
		coverText(pdf, x+w/2+8, layout.pageH-96, w/2-8, 18, spec.FooterHint, 9.5, style.Colors.Meta, false, "right")
	}
}

func paintPlateCover(pdf *gopdf.GoPdf, layout pdfPageLayout, style Style, spec Spec) {
	const plateH = 92.0
	x := layout.marginX
	w := layout.contentW
	// The nameplate rounds its corners: a square plate is the hardest shape
	// on the cover.
	// The plate bleeds off the top of the page: only its free (lower) edge
	// can be rounded without biting a notch out of the page corner.
	pdfRoundRect(pdf, style.Colors.Navy, -10, -8, layout.pageW+20, plateH+8, 8)
	// The accent no longer runs the full width below the plate: a bar that
	// wide would spill over the plate's rounded corners. It rides inside.
	pdfPill(pdf, style.Colors.Accent, layout.marginX+18, plateH-18, 72, 3)
	coverText(pdf, x, 34, w/2, 20, spec.Brand, 10.5, style.Colors.OnDark, false, "")
	coverText(pdf, layout.pageW-layout.marginX-160, 36, 160, 18, coverMetaDate(spec), 9.5, style.Colors.OnDark, false, "right")
	paintCornerTicks(pdf, layout, mustRGB(style.Colors.Gold))
	for i := 0; i < 4; i++ {
		d := 2.6 - float64(i)*0.5
		pdfDot(pdf, style.Colors.Gold, layout.pageW-layout.marginX-20-float64(i)*8+d/2, 19, d/2)
	}
	// A chevron leads in from the plate's left edge; a diamond marks its end.
	pdfChev(pdf, x, plateH/2-5, 10, 10, style.Colors.Gold)
	pdfDia(pdf, layout.pageW-layout.marginX-48, plateH/2, 10, 10, blendHex(style.Colors.OnDark, style.Colors.Navy, 0.5))
	coverText(pdf, x, 286, w, 120, coverTitle(spec), 25, style.Colors.Ink, true, "")
	// The title underline bows instead of running flat.
	pdfCurveRule(pdf, style.Colors.Gold, x, 428, 60, 2.5, 3)
	coverText(pdf, x, 448, w, 48, spec.Subtitle, 11.5, style.Colors.Meta, false, "")
	coverMetaLine(pdf, x, 520, w/2-8, "项目 / PROJECT", coverProjectName(spec), style.Colors.Meta, style.Colors.Navy, "")
	// The lower right is empty; a pale blob fills it without touching the
	// meta row.
	pdfBlob(pdf, blendHex(style.Colors.Navy, "FFFFFF", 0.91), layout.pageW-150, layout.pageH-220, 70, 0.12, 2.4)
	if strings.TrimSpace(spec.FooterHint) != "" {
		coverText(pdf, x, layout.pageH-88, w, 18, spec.FooterHint, 9.5, style.Colors.Meta, false, "")
	}
}

// --- Decorated body panels -------------------------------------------------
//
// Code fences and blockquotes get a tinted panel drawn behind the text. The
// pager measures the block first (same box width as the final insert), so the
// panel height matches the text exactly.

// decoratedBlockKind names the panel a body block gets. "" means plain flow.
type decoratedBlockKind string

const (
	panelCode  decoratedBlockKind = "code"
	panelQuote decoratedBlockKind = "quote"
)

func decoratedBlockKindOf(block string) decoratedBlockKind {
	trimmed := strings.TrimSpace(block)
	if trimmed == "" {
		return ""
	}
	if _, ok := markdownFenceMarker(trimmed); ok {
		return panelCode
	}
	if strings.HasPrefix(trimmed, ">") {
		return panelQuote
	}
	return ""
}

// Panel insets shared by the renderer and the pager's fit allowance: the text
// sits panelPadX into the panel and panelPadR short of its right edge.
const (
	panelPadX = 14.0
	panelPadR = 10.0
)

// paintBlockPanel draws the tinted field and the left marker bar under a
// decorated block. padX is the text inset the caller must use so the text
// stays off the marker bar.
func paintBlockPanel(pdf *gopdf.GoPdf, style Style, kind decoratedBlockKind, x, y, w, h float64) (padX float64) {
	const barW = 2.6
	padX = panelPadX
	switch kind {
	case panelCode:
		// The panel rounds and its marker bar becomes a capsule: a tinted
		// block with a hard left edge reads as a pasted rectangle.
		pdfRoundRect(pdf, coverPanelTint(style.Colors.Ink, 0.055), x, y, w, h, 4)
		// The marker bar stays a tall capsule: a square dot there reads as a
		// pasted block, and the text sits clear of it.
		pdfPill(pdf, coverPanelTint(style.Colors.Ink, 0.16), x, y, barW, h)
		// The inner hairline stays short: a rule that runs the panel's full
		// width would climb over the panel's rounded corners.
		pdfPill(pdf, coverPanelTint(style.Colors.Ink, 0.30), x+barW+5, y, 54, 0.7)
	case panelQuote:
		pdfRoundRect(pdf, coverPanelTint(style.Colors.Quote, 0.06), x, y, w, h, 4)
		pdfPill(pdf, style.Colors.Quote, x, y, barW, h)
		pdfPill(pdf, coverPanelTint(style.Colors.Quote, 0.35), x+barW+5, y, 54, 0.7)
	}
	return padX
}

// --- Cover decoration vocabulary -------------------------------------------
//
// Small composite marks the motifs share: dot grids, tick rows, split rules,
// and label/value meta pairs. Each stays a couple of primitives so a cover can
// carry two or three without turning noisy.

// pdfDotGrid draws a cols×rows grid of tiny filled squares.
func pdfDotGrid(pdf *gopdf.GoPdf, x, y, d, gap float64, cols, rows int, color string) {
	for r := 0; r < rows; r++ {
		for c := 0; c < cols; c++ {
			pdfDot(pdf, color, x+float64(c)*gap+d/2, y+float64(r)*gap+d/2, d/2)
		}
	}
}

// pdfTickRow draws n short bars; the first n0 carry the full color and the
// rest fade toward bg.
func pdfTickRow(pdf *gopdf.GoPdf, x, y, w, h, gap float64, n, n0 int, color, bg string) {
	for i := 0; i < n; i++ {
		c := color
		if i >= n0 {
			c = blendHex(color, bg, 0.6)
		}
		pdfPill(pdf, c, x+float64(i)*(w+gap), y, w, h)
	}
}

// pdfRoundFrame strokes a rounded rectangle outline. The frame motifs
// draw their page border as a hairline box, and a square-cornered border is
// one of the hard 90 deg edges the soft vocabulary is replacing. style_soft.go
// only fills rounded blocks and is read-only in this pass, so the stroked
// variant lives here beside the other shared cover marks.
func pdfRoundFrame(pdf *gopdf.GoPdf, hex string, x, y, w, h, r, widthPt float64) {
	if pdf == nil || w <= 0 || h <= 0 {
		return
	}
	rgb := mustRGB(hex)
	pdf.SetStrokeColor(rgb[0], rgb[1], rgb[2])
	pdf.SetLineWidth(widthPt)
	if r <= 0 {
		pdf.RectFromUpperLeftWithStyle(x, y, w, h, "D")
		return
	}
	pdf.Polygon(pdfRoundPoints(x, y, w, h, pdfRadius(w, h, r)), "D")
}

// pdfRing strokes one small circle outline.
func pdfRing(pdf *gopdf.GoPdf, x, y, r float64, color string, widthPt float64) {
	rgb := mustRGB(color)
	pdf.SetStrokeColor(rgb[0], rgb[1], rgb[2])
	pdf.SetLineWidth(widthPt)
	pdf.Oval(x-r, y-r, x+r, y+r)
}

// coverMetaLine draws a small caps-style label above its value — the cover
// meta rows read as tagged fields instead of bare text. Both boxes must be at
// least 14pt tall: InsertHTMLBox fits lines against the option's default
// 10pt metrics, so a shorter box silently drops the text.
func coverMetaLine(pdf *gopdf.GoPdf, x, y, w float64, label, value, labelColor, valueColor string, align string) {
	if strings.TrimSpace(value) == "" {
		return
	}
	coverText(pdf, x, y, w, 15, label, 7.5, labelColor, false, align)
	coverText(pdf, x, y+15, w, 20, value, 10.5, valueColor, true, align)
}

// splitRulePDF is the heading rule: a long hairline with a short heavy
// segment overlapping its left end. The hairline bows in the middle: a rule
// that dips reads as drawn, a rule that runs dead straight reads as a table
// boundary.
func splitRulePDF(pdf *gopdf.GoPdf, x, y, w float64, heavy, quiet string) {
	pdfCurveRule(pdf, quiet, x, y, w, 3, 0.7)
	pdfPill(pdf, heavy, x, y-0.8, 46, 2)
}

// --- Polygon marks ----------------------------------------------------------
//
// GoPDF2 takes points in the same upper-left-origin space coverFill uses, so
// these compose freely with the rect/oval vocabulary. Each helper is a
// three-to-six point path — cheap to paint on every page.

// pdfPoly fills a closed polygon with a hex color.
func pdfPoly(pdf *gopdf.GoPdf, pts []gopdf.Point, hex string) {
	if pdf == nil || len(pts) < 3 {
		return
	}
	rgb := mustRGB(hex)
	pdf.SetFillColor(rgb[0], rgb[1], rgb[2])
	pdf.Polygon(pts, "F")
}

// pdfDia fills a diamond centered at (cx, cy).
func pdfDia(pdf *gopdf.GoPdf, cx, cy, w, h float64, hex string) {
	pdfPoly(pdf, []gopdf.Point{
		{X: cx, Y: cy - h/2}, {X: cx + w/2, Y: cy},
		{X: cx, Y: cy + h/2}, {X: cx - w/2, Y: cy},
	}, hex)
}

// pdfTri fills an upright triangle in the box (x, y, w, h).
func pdfTri(pdf *gopdf.GoPdf, x, y, w, h float64, hex string) {
	pdfPoly(pdf, []gopdf.Point{
		{X: x + w/2, Y: y}, {X: x + w, Y: y + h}, {X: x, Y: y + h},
	}, hex)
}

// pdfTriDown fills a downward triangle.
func pdfTriDown(pdf *gopdf.GoPdf, x, y, w, h float64, hex string) {
	pdfPoly(pdf, []gopdf.Point{
		{X: x, Y: y}, {X: x + w, Y: y}, {X: x + w/2, Y: y + h},
	}, hex)
}

// pdfPara fills a parallelogram skewed right by slant.
func pdfPara(pdf *gopdf.GoPdf, x, y, w, h, slant float64, hex string) {
	pdfPoly(pdf, []gopdf.Point{
		{X: x + slant, Y: y}, {X: x + w, Y: y},
		{X: x + w - slant, Y: y + h}, {X: x, Y: y + h},
	}, hex)
}

// pdfChev fills a right-pointing chevron in the box (x, y, w, h).
func pdfChev(pdf *gopdf.GoPdf, x, y, w, h float64, hex string) {
	notch := w * 0.42
	pdfPoly(pdf, []gopdf.Point{
		{X: x, Y: y}, {X: x + w - notch, Y: y}, {X: x + w, Y: y + h/2},
		{X: x + w - notch, Y: y + h}, {X: x, Y: y + h}, {X: x + notch, Y: y + h/2},
	}, hex)
}

// pdfChevRow fills n chevrons marching right, each paler than the last.
func pdfChevRow(pdf *gopdf.GoPdf, x, y, w, h, gap float64, n int, color, bg string) {
	for i := 0; i < n; i++ {
		pdfChev(pdf, x+float64(i)*(w+gap), y, w, h, blendHex(color, bg, float64(i)*0.25))
	}
}

// pdfStar fills a four-point sparkle centered at (cx, cy).
func pdfStar(pdf *gopdf.GoPdf, cx, cy, r float64, hex string) {
	const waist = 0.22
	w := r * waist
	pdfPoly(pdf, []gopdf.Point{
		{X: cx, Y: cy - r}, {X: cx + w, Y: cy - w}, {X: cx + r, Y: cy},
		{X: cx + w, Y: cy + w}, {X: cx, Y: cy + r}, {X: cx - w, Y: cy + w},
		{X: cx - r, Y: cy}, {X: cx - w, Y: cy - w},
	}, hex)
}

// --- Baseline: swiss grid ---------------------------------------------------
// A spare field: one square marker, quiet ruled lines, oversized title. The
// geometry is the rhythm, not the ornament.

func paintBaselineCover(pdf *gopdf.GoPdf, layout pdfPageLayout, style Style, spec Spec) {
	x := layout.marginX
	w := layout.contentW
	pdfDot(pdf, style.Colors.Navy, x+5, 65, 5)
	coverText(pdf, x+20, 58, w-20, 18, spec.Brand, 10, style.Colors.Meta, false, "")
	// A ghost blob balances the round marker: a ghost diamond was the last
	// hard corner in the header.
	pdfBlob(pdf, coverPanelTint(style.Colors.Accent, 0.5), layout.pageW-layout.marginX-30, 66, 11, 0.16, 1.3)
	coverText(pdf, x, 150, w, 130, coverTitle(spec), 26, style.Colors.Ink, true, "")
	splitRulePDF(pdf, x, 300, w*0.55, style.Colors.Accent, coverPanelTint(style.Colors.Rule, 0.45))
	coverText(pdf, x, 320, w, 54, spec.Subtitle, 11.5, style.Colors.Meta, false, "")
	// A dot row sits between the title and the subtitle: the only round
	// punctuation this spare grid needs.
	pdfDotRow(pdf, coverPanelTint(style.Colors.Rule, 0.35), x, 296, 3, 9, 6)
	// The baseline grid: quiet full-width rules marching down the lower page.
	// Each rule bows a little so the field reads as drawn lines, not a table.
	gridTop := layout.pageH - 252
	for i := 0; i < 5; i++ {
		pdfCurveRule(pdf, coverPanelTint(style.Colors.Rule, 0.3), x, gridTop+float64(i)*30, w, 2, 0.6)
	}
	pdfPill(pdf, style.Colors.Navy, x, gridTop, 90, 2)
	coverMetaLine(pdf, x, gridTop+158, w/2-8, "项目 / PROJECT", coverProjectName(spec), style.Colors.Meta, style.Colors.Ink, "")
	coverText(pdf, x+w/2+8, gridTop+173, w/2-8, 20, coverMetaDate(spec), 10.5, style.Colors.Meta, false, "")
	if strings.TrimSpace(spec.FooterHint) != "" {
		coverText(pdf, x, layout.pageH-56, w, 18, spec.FooterHint, 9.5, style.Colors.Meta, false, "")
	}
}

// --- Ribbon: hanging band ----------------------------------------------------
// The title rides a full-width ribbon with a folded tail; everything else
// stays quiet so the fold reads clearly.

func paintRibbonCover(pdf *gopdf.GoPdf, layout pdfPageLayout, style Style, spec Spec) {
	const bandY, bandH = 190.0, 118.0
	x := layout.marginX
	w := layout.contentW
	// The fold: a curved tail tucks behind the ribbon's right end. The old
	// shape was a skewed parallelogram, and that hard diagonal cut was the
	// sharpest edge on the cover.
	pdfRibbon(pdf, blendHex(style.Colors.Navy, "000000", 0.25), layout.pageW-10, bandY+bandH+80, 62, 78, 182, 250)
	coverFill(pdf, style.Colors.Navy, 0, bandY, layout.pageW, bandH)
	// The gold under-edge bows instead of ruling the page flat.
	pdfCurveRule(pdf, style.Colors.Gold, 0, bandY+bandH, layout.pageW, 2.5, 2.4)
	pdfChev(pdf, layout.pageW-46, bandY+bandH/2-9, 16, 18, blendHex(style.Colors.Gold, style.Colors.Navy, 0.15))
	coverText(pdf, x, 60, w, 18, spec.Brand, 10.5, style.Colors.Meta, false, "")
	pdfTickRow(pdf, x, 88, 18, 2.6, 6, 4, 2, style.Colors.Accent, "FFFFFF")
	// The strip between the brand line and the ribbon is empty; a pale blob
	// keeps it from reading as bare paper.
	pdfBlob(pdf, blendHex(style.Colors.Navy, "FFFFFF", 0.92), layout.pageW-140, 140, 40, 0.15, 0.4)
	coverText(pdf, x, bandY+28, w-96, 74, coverTitle(spec), 25, style.Colors.OnDark, true, "")
	pdfPill(pdf, style.Colors.Gold, x, bandY+bandH-22, 60, 2.4)
	coverText(pdf, x, bandY+bandH+56, w, 56, spec.Subtitle, 12, style.Colors.Meta, false, "")
	coverMetaLine(pdf, x, bandY+bandH+128, w/2-8, "项目 / PROJECT", coverProjectName(spec), style.Colors.Meta, style.Colors.Ink, "")
	coverText(pdf, x+w/2+8, bandY+bandH+143, w/2-8, 20, coverMetaDate(spec), 10.5, style.Colors.Meta, false, "")
	if strings.TrimSpace(spec.FooterHint) != "" {
		coverText(pdf, x, layout.pageH-64, w, 18, spec.FooterHint, 9.5, style.Colors.Meta, false, "")
	}
	// A footer strip echoes the ribbon, rounded at the top. Only the top
	// pair of corners is round: the bottom ones sit on the page edge, and
	// a rounded corner there leaves a white notch in the page corner.
	pdfRoundRectEdge(pdf, style.Colors.Navy, 0, layout.pageH-12, layout.pageW, 12, 6, pdfRoundEdgeTop)
	pdfDia(pdf, layout.pageW/2, layout.pageH-6, 8, 8, style.Colors.Gold)
}

// --- Apex: layered summits --------------------------------------------------
// Stacked triangles climb the right edge — motion and altitude without
// pictures. The title sits low-left against them.

func paintApexCover(pdf *gopdf.GoPdf, layout pdfPageLayout, style Style, spec Spec) {
	x := layout.marginX
	w := layout.contentW
	// The accent edge rounds its free end and bleeds off the top edge. The
	// free end is the bottom, so the bottom pair of corners is the round
	// one and the page's top corners stay covered.
	pdfRoundRectEdge(pdf, style.Colors.Accent, 0, -2, layout.pageW, 6, 2, pdfRoundEdgeBottom)
	pdfPill(pdf, style.Colors.Gold, 0, 4, 72, 2)
	// A pale blob sits behind the peaks so the stack has depth without
	// another hard triangle.
	pdfBlob(pdf, coverPanelTint(style.Colors.Navy, 0.08), layout.pageW-150, 128, 56, 0.13, 2.2)
	// The summit stack: three peaks, back pale to front navy.
	pdfTri(pdf, layout.pageW-210, 60, 130, 88, coverPanelTint(style.Colors.Navy, 0.14))
	pdfTri(pdf, layout.pageW-140, 60, 108, 74, coverPanelTint(style.Colors.Navy, 0.35))
	pdfTri(pdf, layout.pageW-90, 60, 90, 62, style.Colors.Navy)
	pdfDia(pdf, layout.pageW-45, 138, 10, 10, style.Colors.Gold)
	coverText(pdf, x, 64, w-170, 18, spec.Brand, 10, style.Colors.Meta, false, "")
	pdfTickRow(pdf, x, 92, 16, 2.4, 5, 4, 2, style.Colors.Accent, "FFFFFF")
	coverText(pdf, x, 240, w, 130, coverTitle(spec), 26, style.Colors.Navy, true, "")
	// A small climbing chevron trail under the title carries the peak motif.
	pdfChevRow(pdf, x, 392, 22, 12, 7, 3, style.Colors.Accent, "FFFFFF")
	coverText(pdf, x, 424, w, 56, spec.Subtitle, 11.5, style.Colors.Meta, false, "")
	splitRulePDF(pdf, x, 498, w*0.5, style.Colors.Gold, coverPanelTint(style.Colors.Rule, 0.4))
	coverMetaLine(pdf, x, 522, w/2-8, "项目 / PROJECT", coverProjectName(spec), style.Colors.Meta, style.Colors.Ink, "")
	coverText(pdf, x+w/2+8, 537, w/2-8, 20, coverMetaDate(spec), 10.5, style.Colors.Meta, false, "")
	if strings.TrimSpace(spec.FooterHint) != "" {
		coverText(pdf, x, layout.pageH-64, w, 18, spec.FooterHint, 9.5, style.Colors.Meta, false, "")
	}
}
