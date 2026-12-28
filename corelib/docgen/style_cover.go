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
// composition; the colors only paint it. Custom styles additionally receive
// a deterministic organic background layer so generated templates look varied
// and hand-crafted rather than rigidly templated.
func paintStyleCover(pdf *gopdf.GoPdf, layout pdfPageLayout, style Style, spec Spec) {
	if pdf == nil || style.ID == "" {
		return
	}
	if !style.Builtin && style.Motif != MotifFrame {
		paintCustomPDFOrganicLayer(pdf, layout, style)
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
	case MotifHorizon:
		paintHorizonCover(pdf, layout, style, spec)
	case MotifBotanic:
		paintBotanicCover(pdf, layout, style, spec)
	case MotifArch:
		paintArchCover(pdf, layout, style, spec)
	default:
		paintMastheadCover(pdf, layout, style, spec)
	}
}

func paintMastheadCover(pdf *gopdf.GoPdf, layout pdfPageLayout, style Style, spec Spec) {
	const bandH = 286.0
	x := layout.marginX
	w := layout.contentW
	phase := styleVisualSeed(style.ID)
	// Flowing 3-layer wave header replaces the rigid rectangular masthead.
	pdfLayeredWaveBand(pdf, style.Colors.Navy, style.Colors.Accent, style.Colors.Gold, 0, 0, layout.pageW, bandH, 16, phase)
	// Delicate concentric arcs sweep the upper-right of the wave band.
	pdfConcentricArcs(pdf, style.Colors.OnDark, style.Colors.Navy, layout.pageW-78, 128, 56, 26, 4, 105, 255, 0.9)
	pdfDotGrid(pdf, layout.pageW-128, 62, 2.2, 9.5, 6, 3, blendHex(style.Colors.OnDark, style.Colors.Navy, 0.58))
	pdfBlob(pdf, blendHex(style.Colors.OnDark, style.Colors.Navy, 0.84), layout.pageW-58, 184, 34, 0.16, phase+0.8)
	pdfDot(pdf, style.Colors.Gold, layout.pageW-62, 206, 5.5)
	// Soft translucent pill behind brand text for clean visual hierarchy.
	coverText(pdf, x, 54, w, 20, spec.Brand, 10.5, style.Colors.OnDark, false, "")
	coverText(pdf, x, 106, w, 118, coverTitle(spec), 27, style.Colors.OnDark, true, "")
	pdfPill(pdf, style.Colors.Accent, x, bandH-54, 58, 3.2)
	pdfDotRow(pdf, style.Colors.Gold, x+66, bandH-54.8, 4.4, 5, 3)
	coverText(pdf, x, bandH-40, w, 26, spec.Subtitle, 11.5, style.Colors.OnDark, false, "")
	// Soft wave echo along the bottom edge anchors the cover without heaviness.
	pdfBottomWave(pdf, blendHex(style.Colors.Navy, "FFFFFF", 0.94), layout.pageW, layout.pageH, 68, 18, 0.8, phase+1.4)
	pdfBottomWave(pdf, blendHex(style.Colors.Accent, "FFFFFF", 0.92), layout.pageW, layout.pageH, 42, 12, 1.1, phase+0.5)
	pdfBlob(pdf, blendHex(style.Colors.Gold, "FFFFFF", 0.88), layout.pageW-132, layout.pageH-188, 66, 0.18, phase+1.1)
	pdfDotRow(pdf, blendHex(style.Colors.Navy, "FFFFFF", 0.78), x, layout.pageH-152, 3.2, 9, 7)
	// Meta rows sit on quiet space below the wave crest.
	metaY := bandH + 74.0
	coverMetaLine(pdf, x, metaY, w/2-8, "项目 / PROJECT", coverProjectName(spec), style.Colors.Meta, style.Colors.Ink, "")
	coverMetaLine(pdf, x+w/2+8, metaY, w/2-8, "日期 / DATE", coverMetaDate(spec), style.Colors.Meta, style.Colors.Meta, "")
	if strings.TrimSpace(spec.FooterHint) != "" {
		coverText(pdf, x, layout.pageH-72, w, 18, spec.FooterHint, 9.5, style.Colors.Meta, false, "")
	}
}

func paintRailCover(pdf *gopdf.GoPdf, layout pdfPageLayout, style Style, spec Spec) {
	const colW = 166.0
	phase := styleVisualSeed(style.ID)
	x := colW + 60
	w := layout.pageW - x - layout.marginX
	// Soft layered curved side panel replaces the hard vertical rectangle.
	pdfCurvedSidePanel(pdf, blendHex(style.Colors.Accent, "FFFFFF", 0.80), colW+28, layout.pageH, 20, 0.85, phase+0.9)
	pdfCurvedSidePanel(pdf, style.Colors.Navy, colW, layout.pageH, 18, 0.75, phase)
	pdfCurvedSideStroke(pdf, style.Colors.Accent, colW+2, layout.pageH, 18, 0.75, phase, 2.2)
	// Organic circular focal motifs inside the curved rail.
	pdfConcentricArcs(pdf, style.Colors.OnDark, style.Colors.Navy, 54, 300, 38, 22, 4, -75, 75, 0.85)
	pdfBlob(pdf, blendHex(style.Colors.OnDark, style.Colors.Navy, 0.86), 88, 178, 36, 0.17, phase+1.2)
	pdfDot(pdf, style.Colors.Gold, 36, 68, 11)
	pdfRing(pdf, 36, 68, 16, blendHex(style.Colors.Gold, style.Colors.Navy, 0.35), 1.0)
	coverText(pdf, 24, 100, colW-52, 60, spec.Brand, 10.5, style.Colors.OnDark, false, "")
	coverText(pdf, 24, layout.pageH-96, colW-52, 18, coverMetaDate(spec), 9.5, style.Colors.OnDark, false, "")
	pdfDotGrid(pdf, 34, layout.pageH-152, 3.0, 9.5, 2, 3, blendHex(style.Colors.Gold, style.Colors.Navy, 0.35))
	// Right open field carries subtle organic depth and flowing wave rule.
	pdfBlob(pdf, blendHex(style.Colors.Gold, "FFFFFF", 0.90), layout.pageW-120, 148, 68, 0.16, phase+0.4)
	pdfConcentricArcs(pdf, style.Colors.Accent, "FFFFFF", layout.pageW-30, layout.pageH-140, 64, 24, 3, 120, 260, 0.9)
	coverText(pdf, x, 176, w, 130, coverTitle(spec), 25, style.Colors.Ink, true, "")
	pdfWaveRule(pdf, style.Colors.Accent, x, 344, w*0.68, 3.2, 1.5, phase, 1.4)
	pdfPill(pdf, style.Colors.Gold, x, 341.8, 38, 3.2)
	coverText(pdf, x, 368, w, 60, spec.Subtitle, 11.5, style.Colors.Meta, false, "")
	coverMetaLine(pdf, x, 456, w/2-8, "项目 / PROJECT", coverProjectName(spec), style.Colors.Meta, style.Colors.Navy, "")
	pdfPillCluster(pdf, style.Colors.Gold, blendHex(style.Colors.Accent, "FFFFFF", 0.55), x+w/2+8, 468, 3.4, 5.5, []float64{54, 34, 22})
	pdfBlob(pdf, blendHex(style.Colors.Navy, "FFFFFF", 0.92), layout.pageW-145, layout.pageH-210, 74, 0.15, phase+0.6)
	if strings.TrimSpace(spec.FooterHint) != "" {
		coverText(pdf, x, layout.pageH-96, w, 18, spec.FooterHint, 9.5, style.Colors.Meta, false, "")
	}
}

func paintFrameCover(pdf *gopdf.GoPdf, layout pdfPageLayout, style Style, spec Spec) {
	cx := layout.pageW / 2
	phase := styleVisualSeed(style.ID)
	coverFill(pdf, "FFFFFF", 0, 0, layout.pageW, layout.pageH)
	if !style.Builtin {
		paintCustomPDFOrganicLayer(pdf, layout, style)
	}
	// Soft background organic aura inside the double frame.
	pdfBlob(pdf, blendHex(style.Colors.Gold, "FFFFFF", 0.92), cx, 256, 112, 0.14, phase)
	pdfBlob(pdf, blendHex(style.Colors.Accent, "FFFFFF", 0.94), 116, layout.pageH-224, 68, 0.16, phase+1.5)
	pdfConcentricArcs(pdf, style.Colors.Navy, "FFFFFF", cx, 256, 148, 22, 3, 200, 340, 0.65)
	// Generously rounded double dossier border.
	pdfRoundFrame(pdf, style.Colors.Gold, 28, 24, layout.pageW-56, layout.pageH-48, 16, 1.3)
	pdfRoundFrame(pdf, style.Colors.Navy, 37, 33, layout.pageW-74, layout.pageH-66, 11, 0.55)
	// Ornamental rings & dots at frame midpoints and soft corner beads.
	pdfDot(pdf, style.Colors.Gold, 44, 40, 3.0)
	pdfDot(pdf, style.Colors.Gold, layout.pageW-44, 40, 3.0)
	pdfDot(pdf, style.Colors.Gold, 44, layout.pageH-40, 3.0)
	pdfDot(pdf, style.Colors.Gold, layout.pageW-44, layout.pageH-40, 3.0)
	pdfRing(pdf, cx, 24, 4.2, style.Colors.Gold, 0.9)
	pdfRing(pdf, cx, layout.pageH-24, 4.2, style.Colors.Gold, 0.9)
	pdfRing(pdf, 28, layout.pageH/2, 4.2, style.Colors.Gold, 0.9)
	pdfRing(pdf, layout.pageW-28, layout.pageH/2, 4.2, style.Colors.Gold, 0.9)
	pdfStar(pdf, cx, 92, 8, style.Colors.Accent)
	coverText(pdf, cx-180, 110, 360, 20, spec.Brand, 10.5, style.Colors.Meta, false, "center")
	coverText(pdf, cx-210, 314, 420, 110, coverTitle(spec), 24, style.Colors.Accent, true, "center")
	// Flowing symmetrical wave flourish beneath the title.
	pdfWaveRule(pdf, style.Colors.Gold, cx-76, 446, 152, 3.0, 2.0, 0, 1.0)
	pdfDot(pdf, style.Colors.Accent, cx, 446, 3.2)
	pdfDot(pdf, style.Colors.Gold, cx-84, 446, 2.2)
	pdfDot(pdf, style.Colors.Gold, cx+84, 446, 2.2)
	coverText(pdf, cx-210, 468, 420, 48, spec.Subtitle, 11.5, style.Colors.Gold, false, "center")
	coverText(pdf, cx-210, 534, 420, 24, coverProjectName(spec), 12, style.Colors.Ink, true, "center")
	coverText(pdf, cx-210, layout.pageH-118, 420, 18, coverMetaDate(spec), 9.5, style.Colors.Meta, false, "center")
	pdfDotRow(pdf, blendHex(style.Colors.Gold, "FFFFFF", 0.80), cx-28, layout.pageH-148, 3.2, 9, 5)
}

func paintBandCover(pdf *gopdf.GoPdf, layout pdfPageLayout, style Style, spec Spec) {
	const bandH = 266.0
	phase := styleVisualSeed(style.ID)
	x := layout.marginX
	w := layout.contentW
	// Sweeping asymmetric double-wave band with layered ribbon arc.
	pdfWaveBand(pdf, blendHex(style.Colors.Gold, "FFFFFF", 0.65), 0, 0, layout.pageW, bandH+24, 24, 0.72, phase+1.0)
	pdfWaveBand(pdf, style.Colors.Navy, 0, 0, layout.pageW, bandH, 20, 0.65, phase)
	pdfRibbon(pdf, blendHex(style.Colors.Accent, style.Colors.Navy, 0.35), layout.pageW-40, 46, 98, 126, 72, 188)
	pdfPillCluster(pdf, style.Colors.Gold, blendHex(style.Colors.OnDark, style.Colors.Navy, 0.45), layout.pageW-132, 62, 4.5, 6.5, []float64{62, 40, 52})
	coverText(pdf, x, 54, w, 18, spec.Brand, 10, style.Colors.OnDark, false, "")
	coverText(pdf, x, 104, w-60, 108, coverTitle(spec), 26, style.Colors.OnDark, true, "")
	pdfPill(pdf, style.Colors.Gold, x, bandH-60, 72, 5.2)
	pdfDot(pdf, style.Colors.Accent, x+80, bandH-57.4, 3.4)
	coverText(pdf, x, bandH-42, w, 24, spec.Subtitle, 11.5, style.Colors.OnDark, false, "")
	// Soft layered rings & organic blob on the white field.
	pdfConcentricArcs(pdf, style.Colors.Navy, "FFFFFF", layout.pageW-90, layout.pageH-220, 48, 22, 3, 150, 320, 0.85)
	pdfBlob(pdf, blendHex(style.Colors.Accent, "FFFFFF", 0.90), layout.pageW-145, layout.pageH-210, 74, 0.16, phase+1.7)
	coverText(pdf, x, bandH+66, w, 24, coverProjectName(spec), 12.5, style.Colors.Ink, true, "")
	pdfWaveRule(pdf, coverPanelTint(style.Colors.Meta, 0.28), x, bandH+98, w, 2.6, 1.8, phase, 0.9)
	coverMetaLine(pdf, x, bandH+112, w/2-8, "日期 / DATE", coverMetaDate(spec), style.Colors.Meta, style.Colors.Meta, "")
	pdfPillCluster(pdf, style.Colors.Accent, blendHex(style.Colors.Gold, "FFFFFF", 0.4), x+w/2+8, bandH+118, 3.2, 5, []float64{46, 30, 18})
	if strings.TrimSpace(spec.FooterHint) != "" {
		coverText(pdf, x, layout.pageH-88, w, 18, spec.FooterHint, 9.5, style.Colors.Meta, false, "")
	}
	// Smooth bottom wave footer strip instead of a flat bar.
	pdfBottomWave(pdf, blendHex(style.Colors.Navy, "FFFFFF", 0.88), layout.pageW, layout.pageH, 24, 9, 1.1, phase+0.7)
	pdfBottomWave(pdf, style.Colors.Accent, layout.pageW, layout.pageH, 11, 5.5, 0.9, phase)
}

func paintLedgerCover(pdf *gopdf.GoPdf, layout pdfPageLayout, style Style, spec Spec) {
	phase := styleVisualSeed(style.ID)
	x := layout.marginX
	w := layout.contentW
	// Subtle rounded tinted card backdrop gives the ledger cover editorial polish.
	pdfBlob(pdf, blendHex(style.Colors.Navy, "FFFFFF", 0.94), layout.pageW-110, 175, 86, 0.14, phase)
	pdfConcentricArcs(pdf, style.Colors.Gold, "FFFFFF", layout.pageW-90, 140, 42, 20, 3, 120, 260, 0.8)
	coverText(pdf, x, 56, w, 18, spec.Brand, 10, style.Colors.Meta, false, "")
	// Soft double wave header rule with circular index bead.
	pdfWaveRule(pdf, style.Colors.Navy, x, 97, w, 3.0, 1.4, phase, 4.2)
	pdfWaveRule(pdf, style.Colors.Gold, x, 104, w*0.58, 2.2, 1.6, phase+0.6, 1.2)
	pdfDot(pdf, style.Colors.Accent, x+8, 105, 4.5)
	pdfRing(pdf, x+w-10, 97, 6.5, style.Colors.Gold, 1.2)
	coverText(pdf, x, 130, w, 118, coverTitle(spec), 25, style.Colors.Navy, true, "")
	pdfPill(pdf, style.Colors.Gold, x, 262, 68, 3.6)
	pdfDotRow(pdf, style.Colors.Accent, x+76, 261.2, 4.6, 6, 3)
	coverText(pdf, x, 280, w, 48, spec.Subtitle, 11.5, style.Colors.Meta, false, "")
	coverMetaLine(pdf, x, 340, w/2-8, "项目 / PROJECT", coverProjectName(spec), style.Colors.Meta, style.Colors.Ink, "")
	pdfPillCluster(pdf, style.Colors.Gold, blendHex(style.Colors.Navy, "FFFFFF", 0.55), x+w/2+8, 350, 3.2, 5, []float64{48, 30, 18})
	// Soft rounded ledger card field with gently waving guide rules.
	gridTop := layout.pageH - 282
	pdfRoundRect(pdf, coverPanelTint(style.Colors.Navy, 0.045), x-8, gridTop-18, w+16, 128, 14)
	pdfRoundFrame(pdf, coverPanelTint(style.Colors.Navy, 0.14), x-8, gridTop-18, w+16, 128, 14, 0.8)
	for i := 0; i < 4; i++ {
		y := gridTop + float64(i)*26
		pdfWaveRule(pdf, coverPanelTint(style.Colors.Navy, 0.18), x+4, y, w-8, 2.0, 1.2, phase+float64(i)*0.4, 0.7)
	}
	pdfPill(pdf, style.Colors.Accent, x+4, gridTop-1.5, 112, 3.0)
	pdfBottomWave(pdf, blendHex(style.Colors.Navy, "FFFFFF", 0.92), layout.pageW, layout.pageH, 28, 8, 1.0, phase+0.4)
	coverText(pdf, x, layout.pageH-92, w/2, 18, coverMetaDate(spec), 9.5, style.Colors.Meta, false, "")
	if strings.TrimSpace(spec.FooterHint) != "" {
		coverText(pdf, x+w/2+8, layout.pageH-92, w/2-8, 18, spec.FooterHint, 9.5, style.Colors.Meta, false, "right")
	}
}

func paintSidebarCover(pdf *gopdf.GoPdf, layout pdfPageLayout, style Style, spec Spec) {
	const colW = 68.0
	phase := styleVisualSeed(style.ID)
	x := colW + 48
	w := layout.pageW - x - layout.marginX
	// Organic curved spine replaces the rigid straight sidebar strip.
	pdfCurvedSidePanel(pdf, blendHex(style.Colors.Accent, "FFFFFF", 0.72), colW+18, layout.pageH, 16, 0.9, phase+0.7)
	pdfCurvedSidePanel(pdf, style.Colors.Navy, colW, layout.pageH, 14, 0.8, phase)
	pdfCurvedSideStroke(pdf, style.Colors.Accent, colW+1, layout.pageH, 14, 0.8, phase, 2.4)
	pdfDot(pdf, style.Colors.Gold, 30, 70, 11)
	pdfRing(pdf, 30, 70, 16, blendHex(style.Colors.OnDark, style.Colors.Navy, 0.45), 0.9)
	pdfDotGrid(pdf, 24, 114, 3.2, 9.5, 2, 4, blendHex(style.Colors.Gold, style.Colors.Navy, 0.35))
	pdfConcentricArcs(pdf, style.Colors.OnDark, style.Colors.Navy, 28, layout.pageH-180, 26, 16, 3, -65, 65, 0.8)
	// Flowing background graphics on the light field.
	pdfConcentricArcs(pdf, style.Colors.Navy, "FFFFFF", layout.pageW-40, 145, 58, 24, 4, 110, 245, 0.75)
	pdfBlob(pdf, blendHex(style.Colors.Gold, "FFFFFF", 0.90), layout.pageW-132, layout.pageH-226, 76, 0.16, phase+0.9)
	pdfBottomWave(pdf, blendHex(style.Colors.Navy, "FFFFFF", 0.94), layout.pageW, layout.pageH, 48, 12, 0.9, phase+0.3)
	coverText(pdf, x, 168, w, 20, spec.Brand, 10.5, style.Colors.Meta, false, "")
	coverText(pdf, x, 196, w, 140, coverTitle(spec), 25, style.Colors.Ink, true, "")
	pdfWaveRule(pdf, style.Colors.Accent, x, 372, 96, 3.0, 1.5, phase, 2.4)
	pdfDot(pdf, style.Colors.Gold, x+104, 372, 3.2)
	coverText(pdf, x, 392, w, 60, spec.Subtitle, 11.5, style.Colors.Meta, false, "")
	coverMetaLine(pdf, x, 488, w/2-8, "项目 / PROJECT", coverProjectName(spec), style.Colors.Meta, style.Colors.Navy, "")
	coverText(pdf, x, layout.pageH-96, w/2, 18, coverMetaDate(spec), 9.5, style.Colors.Meta, false, "")
	if strings.TrimSpace(spec.FooterHint) != "" {
		coverText(pdf, x+w/2+8, layout.pageH-96, w/2-8, 18, spec.FooterHint, 9.5, style.Colors.Meta, false, "right")
	}
}

func paintPlateCover(pdf *gopdf.GoPdf, layout pdfPageLayout, style Style, spec Spec) {
	const plateH = 92.0
	phase := styleVisualSeed(style.ID)
	x := layout.marginX
	w := layout.contentW
	// Soft floating rounded nameplate with subtle shadow echo.
	pdfRoundRect(pdf, blendHex(style.Colors.Navy, "FFFFFF", 0.85), x+4, 32, w, plateH, 16)
	pdfRoundRect(pdf, style.Colors.Navy, x, 26, w, plateH, 16)
	pdfPill(pdf, style.Colors.Accent, x+22, 26+plateH-16, 76, 3.2)
	pdfDotRow(pdf, style.Colors.Gold, x+w-78, 26+plateH-16.5, 4.0, 5.5, 4)
	coverText(pdf, x+22, 54, w/2, 20, spec.Brand, 10.5, style.Colors.OnDark, false, "")
	coverText(pdf, x+w-182, 56, 160, 18, coverMetaDate(spec), 9.5, style.Colors.OnDark, false, "right")
	// Rounded L-corner brackets replace hard rectangular ticks.
	pdfSoftCornerBrackets(pdf, layout, style.Colors.Gold, 16, 20, 8, 1.3)
	// Organic backdrop rings and wave line.
	pdfConcentricArcs(pdf, style.Colors.Accent, "FFFFFF", layout.pageW-92, 310, 48, 22, 3, 120, 280, 0.8)
	pdfBlob(pdf, blendHex(style.Colors.Navy, "FFFFFF", 0.92), layout.pageW-145, layout.pageH-225, 76, 0.15, phase+2.0)
	coverText(pdf, x, 282, w, 120, coverTitle(spec), 25, style.Colors.Ink, true, "")
	pdfWaveRule(pdf, style.Colors.Gold, x, 426, 108, 3.0, 1.8, phase, 2.2)
	pdfDot(pdf, style.Colors.Accent, x+116, 426, 3.4)
	coverText(pdf, x, 448, w, 48, spec.Subtitle, 11.5, style.Colors.Meta, false, "")
	coverMetaLine(pdf, x, 520, w/2-8, "项目 / PROJECT", coverProjectName(spec), style.Colors.Meta, style.Colors.Navy, "")
	pdfBottomWave(pdf, blendHex(style.Colors.Navy, "FFFFFF", 0.93), layout.pageW, layout.pageH, 36, 11, 1.0, phase+0.5)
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
	phase := styleVisualSeed(style.ID)
	x := layout.marginX
	w := layout.contentW
	pdfDot(pdf, style.Colors.Navy, x+5, 65, 5)
	pdfRing(pdf, x+5, 65, 9, style.Colors.Accent, 0.9)
	coverText(pdf, x+22, 58, w-22, 18, spec.Brand, 10, style.Colors.Meta, false, "")
	pdfConcentricArcs(pdf, style.Colors.Navy, "FFFFFF", layout.pageW-50, 120, 44, 20, 4, 120, 250, 0.75)
	pdfBlob(pdf, coverPanelTint(style.Colors.Accent, 0.5), layout.pageW-layout.marginX-30, 66, 12, 0.18, phase+1.3)
	coverText(pdf, x, 148, w, 130, coverTitle(spec), 26, style.Colors.Ink, true, "")
	pdfWaveRule(pdf, style.Colors.Accent, x, 298, w*0.58, 2.8, 1.5, phase, 1.6)
	pdfDotRow(pdf, coverPanelTint(style.Colors.Rule, 0.40), x+w*0.58+10, 295.6, 4.4, 7, 4)
	coverText(pdf, x, 322, w, 54, spec.Subtitle, 11.5, style.Colors.Meta, false, "")
	gridTop := layout.pageH - 252
	for i := 0; i < 5; i++ {
		pdfWaveRule(pdf, coverPanelTint(style.Colors.Rule, 0.28), x, gridTop+float64(i)*30, w, 2.2, 1.1, phase+float64(i)*0.45, 0.65)
	}
	pdfPill(pdf, style.Colors.Navy, x, gridTop-1.5, 84, 3.0)
	coverMetaLine(pdf, x, gridTop+158, w/2-8, "项目 / PROJECT", coverProjectName(spec), style.Colors.Meta, style.Colors.Ink, "")
	coverText(pdf, x+w/2+8, gridTop+173, w/2-8, 20, coverMetaDate(spec), 10.5, style.Colors.Meta, false, "")
	if strings.TrimSpace(spec.FooterHint) != "" {
		coverText(pdf, x, layout.pageH-56, w, 18, spec.FooterHint, 9.5, style.Colors.Meta, false, "")
	}
}

// --- Ribbon: hanging band ----------------------------------------------------
// The title rides a flowing layered S-wave ribbon with a curved tucked tail;
// everything else stays soft and airy.

func paintRibbonCover(pdf *gopdf.GoPdf, layout pdfPageLayout, style Style, spec Spec) {
	const bandY, bandH = 188.0, 120.0
	phase := styleVisualSeed(style.ID)
	x := layout.marginX
	w := layout.contentW
	// Soft shadow wave & curved tail tuck behind the ribbon band.
	pdfRibbon(pdf, blendHex(style.Colors.Accent, "FFFFFF", 0.72), layout.pageW-18, bandY+bandH+74, 56, 86, 175, 255)
	pdfWaveBand(pdf, blendHex(style.Colors.Accent, "FFFFFF", 0.68), 0, bandY+14, layout.pageW, bandH+10, 18, 0.9, phase+1.1)
	pdfWaveBand(pdf, style.Colors.Navy, 0, bandY, layout.pageW, bandH, 16, 0.85, phase)
	// Flowing gold wave along the lower edge of the ribbon.
	pdfWaveRule(pdf, style.Colors.Gold, 0, bandY+bandH, layout.pageW, 16, 0.85, phase, 2.6)
	// Floating upper curve ornament.
	pdfRibbon(pdf, blendHex(style.Colors.Gold, "FFFFFF", 0.78), 36, 98, 52, 74, -40, 50)
	pdfBlob(pdf, blendHex(style.Colors.Navy, "FFFFFF", 0.92), layout.pageW-132, 128, 42, 0.16, phase+0.4)
	coverText(pdf, x, 60, w, 18, spec.Brand, 10.5, style.Colors.Meta, false, "")
	pdfPillCluster(pdf, style.Colors.Accent, blendHex(style.Colors.Gold, "FFFFFF", 0.45), x, 88, 3.6, 5.5, []float64{56, 38, 22})
	coverText(pdf, x, bandY+24, w-80, 74, coverTitle(spec), 25, style.Colors.OnDark, true, "")
	pdfPill(pdf, style.Colors.Gold, x, bandY+bandH-26, 62, 2.8)
	pdfDot(pdf, style.Colors.Accent, x+70, bandY+bandH-24.6, 3.0)
	coverText(pdf, x, bandY+bandH+56, w, 56, spec.Subtitle, 12, style.Colors.Meta, false, "")
	coverMetaLine(pdf, x, bandY+bandH+128, w/2-8, "项目 / PROJECT", coverProjectName(spec), style.Colors.Meta, style.Colors.Ink, "")
	coverText(pdf, x+w/2+8, bandY+bandH+143, w/2-8, 20, coverMetaDate(spec), 10.5, style.Colors.Meta, false, "")
	if strings.TrimSpace(spec.FooterHint) != "" {
		coverText(pdf, x, layout.pageH-64, w, 18, spec.FooterHint, 9.5, style.Colors.Meta, false, "")
	}
	pdfBottomWave(pdf, style.Colors.Navy, layout.pageW, layout.pageH, 16, 7, 1.0, phase)
	pdfDot(pdf, style.Colors.Gold, layout.pageW/2, layout.pageH-12, 3.5)
}

// --- Apex: rolling layered hills --------------------------------------------
// Soft Gaussian-curved hills replace sharp triangles, giving altitude, depth,
// and modern polish without harsh 60-degree spikes.

func paintApexCover(pdf *gopdf.GoPdf, layout pdfPageLayout, style Style, spec Spec) {
	phase := styleVisualSeed(style.ID)
	x := layout.marginX
	w := layout.contentW
	// Soft upper flowing accent wave.
	pdfWaveBand(pdf, blendHex(style.Colors.Accent, "FFFFFF", 0.78), 0, 0, layout.pageW, 18, 8, 1.1, phase)
	pdfWaveBand(pdf, style.Colors.Accent, 0, 0, layout.pageW, 6, 3.5, 0.9, phase+0.4)
	// Sun halo & concentric arcs behind the rolling hills.
	pdfBlob(pdf, coverPanelTint(style.Colors.Gold, 0.16), layout.pageW-120, 126, 46, 0.14, phase+1.1)
	pdfConcentricArcs(pdf, style.Colors.Gold, "FFFFFF", layout.pageW-120, 126, 56, 18, 3, 180, 355, 0.8)
	// Rolling layered hills anchored gracefully at y=200.
	pdfSoftMountainRange(pdf, coverPanelTint(style.Colors.Navy, 0.16), layout.pageW-290, 200, 290, 96, 0.34, 0.30)
	pdfSoftMountainRange(pdf, coverPanelTint(style.Colors.Navy, 0.36), layout.pageW-240, 200, 240, 82, 0.56, 0.28)
	pdfSoftMountainRange(pdf, style.Colors.Navy, layout.pageW-195, 200, 195, 68, 0.74, 0.26)
	pdfDot(pdf, style.Colors.Gold, layout.pageW-54, 118, 5.2)
	coverText(pdf, x, 64, w-170, 18, spec.Brand, 10, style.Colors.Meta, false, "")
	pdfPillCluster(pdf, style.Colors.Accent, blendHex(style.Colors.Gold, "FFFFFF", 0.4), x, 92, 3.4, 5, []float64{52, 34, 20})
	coverText(pdf, x, 246, w, 130, coverTitle(spec), 26, style.Colors.Navy, true, "")
	pdfWaveRule(pdf, style.Colors.Accent, x, 396, 138, 3.8, 2.0, phase, 2.2)
	pdfDotRow(pdf, style.Colors.Gold, x+148, 393.5, 4.8, 6, 3)
	coverText(pdf, x, 424, w, 56, spec.Subtitle, 11.5, style.Colors.Meta, false, "")
	coverMetaLine(pdf, x, 514, w/2-8, "项目 / PROJECT", coverProjectName(spec), style.Colors.Meta, style.Colors.Ink, "")
	coverText(pdf, x+w/2+8, 529, w/2-8, 20, coverMetaDate(spec), 10.5, style.Colors.Meta, false, "")
	// Echo rolling hills along the very bottom of the page.
	pdfSoftMountainRange(pdf, blendHex(style.Colors.Navy, "FFFFFF", 0.92), 0, layout.pageH, layout.pageW*0.65, 58, 0.3, 0.4)
	pdfSoftMountainRange(pdf, blendHex(style.Colors.Accent, "FFFFFF", 0.92), layout.pageW*0.35, layout.pageH, layout.pageW*0.65, 48, 0.72, 0.38)
	if strings.TrimSpace(spec.FooterHint) != "" {
		coverText(pdf, x, layout.pageH-64, w, 18, spec.FooterHint, 9.5, style.Colors.Meta, false, "")
	}
}

// --- Horizon: warm sunrise arcs & layered earth band ------------------------

func paintHorizonCover(pdf *gopdf.GoPdf, layout pdfPageLayout, style Style, spec Spec) {
	phase := styleVisualSeed(style.ID)
	x := layout.marginX
	w := layout.contentW
	cx := layout.pageW * 0.52
	horizonY := layout.pageH - 210

	// Radiating soft sunrise halo above the horizon.
	pdfBlob(pdf, blendHex(style.Colors.Gold, "FFFFFF", 0.86), cx, horizonY-18, 92, 0.12, phase)
	pdfBlob(pdf, blendHex(style.Colors.Accent, "FFFFFF", 0.84), cx, horizonY-12, 56, 0.10, phase+1.0)
	pdfConcentricArcs(pdf, style.Colors.Accent, "FFFFFF", cx, horizonY, 72, 28, 4, 180, 360, 0.9)
	pdfDot(pdf, style.Colors.Gold, cx, horizonY-32, 18)

	// Layered gentle horizon waves below.
	pdfBottomWave(pdf, blendHex(style.Colors.Accent, "FFFFFF", 0.78), layout.pageW, layout.pageH, 214, 18, 0.75, phase+0.6)
	pdfBottomWave(pdf, blendHex(style.Colors.Navy, "FFFFFF", 0.16), layout.pageW, layout.pageH, 174, 14, 0.95, phase)
	pdfBottomWave(pdf, style.Colors.Navy, layout.pageW, layout.pageH, 128, 12, 0.8, phase+1.1)

	coverText(pdf, x, 64, w, 20, spec.Brand, 10.5, style.Colors.Meta, false, "center")
	pdfDotRow(pdf, style.Colors.Gold, layout.pageW/2-26, 92, 3.8, 10, 5)
	coverText(pdf, x, 148, w, 122, coverTitle(spec), 27, style.Colors.Navy, true, "center")
	pdfWaveRule(pdf, style.Colors.Accent, layout.pageW/2-68, 286, 136, 2.8, 2.0, phase, 1.8)
	coverText(pdf, x, 306, w, 54, spec.Subtitle, 12, style.Colors.Meta, false, "center")

	// Metadata rests softly on the dark horizon band.
	metaY := layout.pageH - 96
	coverMetaLine(pdf, x, metaY, w/2-8, "项目 / PROJECT", coverProjectName(spec), blendHex(style.Colors.OnDark, style.Colors.Navy, 0.3), style.Colors.OnDark, "")
	coverMetaLine(pdf, x+w/2+8, metaY, w/2-8, "日期 / DATE", coverMetaDate(spec), blendHex(style.Colors.OnDark, style.Colors.Navy, 0.3), style.Colors.OnDark, "right")
	if strings.TrimSpace(spec.FooterHint) != "" {
		coverText(pdf, x, layout.pageH-42, w, 18, spec.FooterHint, 9.5, blendHex(style.Colors.OnDark, style.Colors.Navy, 0.35), false, "center")
	}
}

// --- Botanic: organic watercolor blobs & flowing corner ribbons -------------

func paintBotanicCover(pdf *gopdf.GoPdf, layout pdfPageLayout, style Style, spec Spec) {
	phase := styleVisualSeed(style.ID)
	x := layout.marginX
	w := layout.contentW

	// Soft organic canopy wash top-right.
	pdfBlob(pdf, blendHex(style.Colors.Accent, "FFFFFF", 0.80), layout.pageW-86, 98, 128, 0.24, phase)
	pdfBlob(pdf, blendHex(style.Colors.Navy, "FFFFFF", 0.86), layout.pageW-154, 54, 72, 0.22, phase+1.4)
	pdfBlob(pdf, blendHex(style.Colors.Gold, "FFFFFF", 0.85), layout.pageW-48, 178, 56, 0.20, phase+2.1)
	pdfConcentricArcs(pdf, style.Colors.Navy, "FFFFFF", layout.pageW-90, 118, 66, 22, 3, 125, 290, 0.75)

	// Organic grounded wash bottom-left.
	pdfBlob(pdf, blendHex(style.Colors.Navy, "FFFFFF", 0.88), 76, layout.pageH-128, 116, 0.23, phase+0.8)
	pdfBlob(pdf, blendHex(style.Colors.Accent, "FFFFFF", 0.84), 178, layout.pageH-74, 74, 0.20, phase+2.2)
	pdfBottomWave(pdf, blendHex(style.Colors.Navy, "FFFFFF", 0.93), layout.pageW, layout.pageH, 68, 16, 0.9, phase+0.4)

	coverText(pdf, x, 64, w-120, 20, spec.Brand, 10.5, style.Colors.Meta, false, "")
	pdfPillCluster(pdf, style.Colors.Accent, style.Colors.Gold, x, 94, 4.0, 6, []float64{56, 36, 22})
	coverText(pdf, x, 206, w, 130, coverTitle(spec), 26, style.Colors.Ink, true, "")
	pdfWaveRule(pdf, style.Colors.Navy, x, 356, 128, 3.6, 1.8, phase, 2.2)
	pdfDot(pdf, style.Colors.Gold, x+138, 356, 3.6)
	coverText(pdf, x, 382, w*0.86, 56, spec.Subtitle, 11.5, style.Colors.Meta, false, "")
	coverMetaLine(pdf, x, 466, w/2-8, "项目 / PROJECT", coverProjectName(spec), style.Colors.Meta, style.Colors.Navy, "")
	coverMetaLine(pdf, x+w/2+8, 466, w/2-8, "日期 / DATE", coverMetaDate(spec), style.Colors.Meta, style.Colors.Meta, "")
	if strings.TrimSpace(spec.FooterHint) != "" {
		coverText(pdf, x, layout.pageH-56, w, 18, spec.FooterHint, 9.5, style.Colors.Meta, false, "right")
	}
}

// --- Arch: rounded gallery arch focal frame ---------------------------------

func paintArchCover(pdf *gopdf.GoPdf, layout pdfPageLayout, style Style, spec Spec) {
	phase := styleVisualSeed(style.ID)
	cx := layout.pageW / 2
	archW := layout.pageW - 148
	archX := (layout.pageW - archW) / 2
	archY := 96.0
	archH := layout.pageH - 220

	// Subtle organic echo behind the gallery arch.
	pdfBlob(pdf, blendHex(style.Colors.Accent, "FFFFFF", 0.90), layout.pageW-86, 120, 74, 0.16, phase)
	pdfBlob(pdf, blendHex(style.Colors.Gold, "FFFFFF", 0.91), 78, layout.pageH-150, 68, 0.18, phase+1.3)

	// Filled rounded-arch gallery alcove (semicircle top + tall soft body).
	pdfRoundRectEdge(pdf, blendHex(style.Colors.Navy, "FFFFFF", 0.94), archX, archY, archW, archH, archW/2, pdfRoundEdgeTop)
	pdfArchStroke := func(inset float64, hex string, width float64) {
		aw := archW - 2*inset
		r := aw / 2
		acx := cx
		acy := archY + inset + r
		pdfArc(pdf, hex, acx, acy, r, 180, 360, width)
		rgb := mustRGB(hex)
		pdf.SetStrokeColor(rgb[0], rgb[1], rgb[2])
		pdf.SetLineWidth(width)
		bottomY := archY + archH - inset
		pdf.Polyline([]gopdf.Point{{X: archX + inset, Y: acy}, {X: archX + inset, Y: bottomY}, {X: archX + archW - inset, Y: bottomY}, {X: archX + archW - inset, Y: acy}})
	}
	pdfArchStroke(0, style.Colors.Gold, 1.35)
	pdfArchStroke(12, style.Colors.Navy, 0.65)
	pdfDot(pdf, style.Colors.Gold, cx, archY-12, 4.0)
	pdfStar(pdf, cx, archY+52, 7.5, style.Colors.Accent)

	coverText(pdf, cx-160, 48, 320, 20, spec.Brand, 10.5, style.Colors.Meta, false, "center")
	coverText(pdf, archX+42, archY+168, archW-84, 130, coverTitle(spec), 25, style.Colors.Navy, true, "center")
	pdfWaveRule(pdf, style.Colors.Accent, cx-68, archY+318, 136, 2.8, 2.0, 0, 1.4)
	pdfDot(pdf, style.Colors.Gold, cx, archY+318, 3.0)
	coverText(pdf, archX+42, archY+340, archW-84, 56, spec.Subtitle, 11.5, style.Colors.Meta, false, "center")
	coverText(pdf, archX+42, archY+426, archW-84, 24, coverProjectName(spec), 12, style.Colors.Ink, true, "center")
	coverText(pdf, archX+42, archY+462, archW-84, 18, coverMetaDate(spec), 9.5, style.Colors.Meta, false, "center")

	pdfBottomWave(pdf, blendHex(style.Colors.Navy, "FFFFFF", 0.93), layout.pageW, layout.pageH, 28, 8, 0.9, phase)
	if strings.TrimSpace(spec.FooterHint) != "" {
		coverText(pdf, layout.marginX, layout.pageH-58, layout.contentW, 18, spec.FooterHint, 9.5, style.Colors.Meta, false, "center")
	}
}
