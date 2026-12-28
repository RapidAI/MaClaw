package pptx

import (
	"fmt"
	"strings"

	ppt "github.com/Vantagics/GoPPT"
)

// motif is the layout system a style paints with. The palette supplies color;
// the motif decides the cover, the content header, the cards, and the section
// page. A custom style may name one of these. An empty motif becomes report,
// or ink when the cover is dark.
type motif string

const (
	motifReport     motif = "report"     // 清爽专业: left rule, evidence cards
	motifSplit      motif = "split"      // 创意杂志: asymmetric block, one accent
	motifInk        motif = "ink"        // 电子墨水: paper, metadata, huge type
	motifDashboard  motif = "dashboard"  // 仪表盘: header and metric cards
	motifPoster     motif = "poster"     // 复古扁平: cream, color band, outlined cards
	motifSketch     motif = "sketch"     // 手绘技术: graphite corners, open points
	motifBoard      motif = "board"      // 白板: marker rule, sticky notes
	motifCraft      motif = "craft"      // 温暖手工: paper notes
	motifDefense    motif = "defense"    // 科研答辩: blue structure, red emphasis
	motifConsulting motif = "consulting" // 麦肯锡: pale field, hairlines, no navy block
	motifOfficial   motif = "official"   // 党政红: ivory, red panel, matte gold
	motifLesson     motif = "lesson"     // 教学课件: masthead band
	motifFinance    motif = "finance"    // 财务年报: navy panel, gold rules, data wall
	motifAurora     motif = "aurora"     // 深色科技: dark glow cover, light content
	motifEdge       motif = "edge"       // 高层侧栏: deep gradient rail, ghost ring
	motifPeak       motif = "peak"       // 棱角动感: angled parallelogram ribbons
	motifOrbit      motif = "orbit"      // 环形轨道: layered rings, open field
	motifWave       motif = "wave"       // 潮汐波浪: layered flowing wave bands
	motifArch       motif = "arch"       // 拱廊美学: gallery arch window
	motifBotanic    motif = "botanic"    // 森屿自然: organic curved silhouettes
)

type bodyKind int

const (
	bodyFilled bodyKind = iota
	bodyOpen
	bodyOutline
	bodyNotes
	bodyRail
)

func normalizeMotif(raw string, coverDark bool) (motif, error) {
	switch motif(strings.ToLower(strings.TrimSpace(raw))) {
	case "":
		if coverDark {
			return motifInk, nil
		}
		return motifReport, nil
	case motifReport, motifSplit, motifInk, motifDashboard, motifPoster, motifSketch,
		motifBoard, motifCraft, motifDefense, motifConsulting, motifOfficial, motifLesson,
		motifFinance, motifAurora, motifEdge, motifPeak, motifOrbit,
		motifWave, motifArch, motifBotanic:
		return motif(strings.ToLower(strings.TrimSpace(raw))), nil
	default:
		return "", fmt.Errorf("ppt_style_motif_invalid")
	}
}

func motifBody(m motif) bodyKind {
	switch m {
	case motifInk, motifConsulting, motifSketch:
		return bodyOpen
	case motifPoster:
		return bodyOutline
	case motifBoard, motifCraft:
		return bodyNotes
	case motifSplit, motifEdge:
		return bodyRail
	default:
		return bodyFilled
	}
}

func paintMotifCover(slide *ppt.Slide, theme deckTheme, title, subtitle, kicker string, page, total int) {
	switch theme.motif {
	case motifSplit:
		paintSplitCover(slide, theme, title, subtitle, kicker, page, total)
	case motifInk:
		paintInkCover(slide, theme, title, subtitle, kicker, page, total)
	case motifDashboard:
		paintDashboardCover(slide, theme, title, subtitle, kicker, page, total)
	case motifPoster:
		paintPosterCover(slide, theme, title, subtitle, kicker, page, total)
	case motifSketch:
		paintSketchCover(slide, theme, title, subtitle, kicker, page, total)
	case motifBoard:
		paintBoardCover(slide, theme, title, subtitle, kicker, page, total)
	case motifCraft:
		paintCraftCover(slide, theme, title, subtitle, kicker, page, total)
	case motifDefense:
		paintDefenseCover(slide, theme, title, subtitle, kicker, page, total)
	case motifConsulting:
		paintConsultingMotifCover(slide, theme, title, subtitle, kicker, page, total)
	case motifOfficial:
		paintOfficialCover(slide, theme, title, subtitle, kicker, page, total)
	case motifLesson:
		paintLessonCover(slide, theme, title, subtitle, kicker, page, total)
	case motifFinance:
		paintFinanceCover(slide, theme, title, subtitle, kicker, page, total)
	case motifAurora:
		paintAuroraCover(slide, theme, title, subtitle, kicker, page, total)
	case motifEdge:
		paintEdgeCover(slide, theme, title, subtitle, kicker, page, total)
	case motifPeak:
		paintPeakCover(slide, theme, title, subtitle, kicker, page, total)
	case motifOrbit:
		paintOrbitCover(slide, theme, title, subtitle, kicker, page, total)
	case motifWave:
		paintWaveCover(slide, theme, title, subtitle, kicker, page, total)
	case motifArch:
		paintArchCover(slide, theme, title, subtitle, kicker, page, total)
	case motifBotanic:
		paintBotanicCover(slide, theme, title, subtitle, kicker, page, total)
	default:
		paintReportCover(slide, theme, title, subtitle, kicker, page, total)
	}
	paintCustomPPTOrganicAccent(slide, theme)
}

func paintMotifChrome(slide *ppt.Slide, theme deckTheme, kicker, title, footer string, page, total int) contentBox {
	paintSolidBackground(slide, theme.paper)
	switch theme.motif {
	case motifSplit:
		return paintSplitChrome(slide, theme, kicker, title, footer, page, total)
	case motifInk:
		return paintInkChrome(slide, theme, kicker, title, footer, page, total)
	case motifDashboard:
		return paintDashboardChrome(slide, theme, kicker, title, footer, page, total)
	case motifPoster:
		return paintPosterChrome(slide, theme, kicker, title, footer, page, total)
	case motifSketch:
		return paintSketchChrome(slide, theme, kicker, title, footer, page, total)
	case motifBoard:
		return paintBoardChrome(slide, theme, kicker, title, footer, page, total)
	case motifCraft:
		return paintCraftChrome(slide, theme, kicker, title, footer, page, total)
	case motifDefense:
		return paintDefenseChrome(slide, theme, kicker, title, footer, page, total)
	case motifConsulting:
		return paintConsultingChrome(slide, theme, kicker, title, footer, page, total)
	case motifOfficial:
		return paintOfficialChrome(slide, theme, kicker, title, footer, page, total)
	case motifLesson:
		return paintLessonChrome(slide, theme, kicker, title, footer, page, total)
	case motifFinance:
		return paintFinanceChrome(slide, theme, kicker, title, footer, page, total)
	case motifAurora:
		return paintAuroraChrome(slide, theme, kicker, title, footer, page, total)
	case motifEdge:
		return paintEdgeChrome(slide, theme, kicker, title, footer, page, total)
	case motifPeak:
		return paintPeakChrome(slide, theme, kicker, title, footer, page, total)
	case motifOrbit:
		return paintOrbitChrome(slide, theme, kicker, title, footer, page, total)
	case motifWave:
		return paintWaveChrome(slide, theme, kicker, title, footer, page, total)
	case motifArch:
		return paintArchChrome(slide, theme, kicker, title, footer, page, total)
	case motifBotanic:
		return paintBotanicChrome(slide, theme, kicker, title, footer, page, total)
	default:
		gradSoftShape(slide, emuIn(-0.14), emuIn(0.35), emuIn(0.28), deckSlideHeight-emuIn(0.7), ppt.AutoShapeRoundedRect, 0.14, theme.accent, theme.navy2, 90)
		ring(slide, deckSlideWidth-emuIn(0.95), emuIn(0.38), emuIn(0.42), blend(theme.accent, theme.paper, 0.55))
		oval(slide, deckSlideWidth-emuIn(1.06), emuIn(0.86), emuIn(0.14), emuIn(0.14), theme.gold)
		softCurveRule(slide, emuIn(0.55), emuIn(6.96), deckSlideWidth-emuIn(0.97), blend(theme.slate, theme.paper, 0.78), 0.10, 1)
		return paintContentTitle(slide, theme, kicker, title, footer, page, total, 0.55, theme.accent, true)
	}
}

func paintMotifSection(slide *ppt.Slide, theme deckTheme, title, subtitle, kicker string, page, total, sectionNo int) {
	switch theme.motif {
	case motifConsulting:
		paintConsultingSection(slide, theme, title, subtitle, kicker, page, total, sectionNo)
	case motifOfficial:
		paintOfficialSection(slide, theme, title, subtitle, kicker, page, total, sectionNo)
	case motifDefense:
		paintFieldSection(slide, theme.navy, theme.white, theme.accent, title, subtitle, kicker, page, total)
	case motifLesson:
		paintLessonSection(slide, theme, title, subtitle, kicker, page, total, sectionNo)
	case motifSplit:
		paintSplitSection(slide, theme, title, subtitle, kicker, page, total)
	case motifInk:
		paintInkSection(slide, theme, title, subtitle, kicker, page, total, sectionNo)
	case motifDashboard:
		paintDashboardSection(slide, theme, title, subtitle, kicker, page, total, sectionNo)
	case motifPoster:
		paintPosterSection(slide, theme, title, subtitle, kicker, page, total, sectionNo)
	case motifSketch:
		paintSketchSection(slide, theme, title, subtitle, kicker, page, total, sectionNo)
	case motifBoard:
		paintBoardSection(slide, theme, title, subtitle, kicker, page, total, sectionNo)
	case motifCraft:
		paintCraftSection(slide, theme, title, subtitle, kicker, page, total, sectionNo)
	case motifFinance:
		paintFinanceSection(slide, theme, title, subtitle, kicker, page, total, sectionNo)
	case motifAurora:
		paintAuroraSection(slide, theme, title, subtitle, kicker, page, total, sectionNo)
	case motifEdge:
		paintEdgeSection(slide, theme, title, subtitle, kicker, page, total, sectionNo)
	case motifPeak:
		paintPeakSection(slide, theme, title, subtitle, kicker, page, total, sectionNo)
	case motifOrbit:
		paintOrbitSection(slide, theme, title, subtitle, kicker, page, total, sectionNo)
	case motifWave:
		paintWaveSection(slide, theme, title, subtitle, kicker, page, total, sectionNo)
	case motifArch:
		paintArchSection(slide, theme, title, subtitle, kicker, page, total, sectionNo)
	case motifBotanic:
		paintBotanicSection(slide, theme, title, subtitle, kicker, page, total, sectionNo)
	default:
		paintReportSection(slide, theme, title, subtitle, kicker, page, total, sectionNo)
	}
}

func paintReportCover(slide *ppt.Slide, theme deckTheme, title, subtitle, kicker string, page, total int) {
	paintSolidBackground(slide, theme.paper)
	// Sweeping curved accent ribbon and soft gradient block arcs replace
	// the rigid full-height vertical strip on the left.
	gradBlockArc(slide, emuIn(8.65), emuIn(-2.15), emuIn(6.8), emuIn(6.8), 110, 250, 14000, blend(theme.accent, theme.paper, 0.72), blend(theme.navy2, theme.paper, 0.88), 135)
	concentricRings(slide, emuIn(12.05), emuIn(1.25), emuIn(1.1), emuIn(0.68), 3, theme.accent, theme.paper)
	gradSoftShape(slide, emuIn(-0.18), emuIn(0.45), emuIn(0.36), emuIn(6.6), ppt.AutoShapeRoundedRect, 0.18, theme.accent, theme.navy2, 90)
	oval(slide, emuIn(12.16), emuIn(0.84), emuIn(0.22), emuIn(0.22), blend(theme.gold, theme.paper, 0.25))
	titleY := 0.72
	if kicker != "" {
		deckText(slide, emuIn(0.7), emuIn(0.42), emuIn(11), emuIn(0.26), kicker, 13, true, textOn(theme.navy2, theme.paper, theme), ppt.HorizontalLeft)
		titleY = 0.78
	}
	_, subY := placeCoverTitle(slide, 0.7, titleY, 10.6, 1.45, title, 44, textOn(theme.ink, theme.paper, theme), ppt.HorizontalLeft)
	deckText(slide, emuIn(0.7), emuIn(subY), emuIn(10.6), emuIn(0.55), subtitle, 16, false, textOn(theme.slate, theme.paper, theme), ppt.HorizontalLeft)
	softPillCluster(slide, emuIn(0.7), emuIn(3.12), emuIn(0.05), emuIn(0.08), []float64{1.2, 0.65}, theme.accent, theme.gold)
	// Soft rounded field lifts the evidence cards off the paper.
	gradSoftShape(slide, emuIn(0.35), emuIn(3.46), deckSlideWidth-emuIn(0.70), emuIn(3.52), ppt.AutoShapeRoundedRect, 0.36, blend(theme.card, theme.paper, 0.45), theme.paper, 90)
	// Three evidence cards: rounded field, color dot, soft pills.
	stripes := []ppt.Color{theme.accent, theme.navy2, theme.gold}
	for i, stripe := range stripes {
		x := 0.7 + float64(i)*4.05
		y := 3.82
		bg := modernCard(slide, theme, emuIn(x), emuIn(y), emuIn(3.85), emuIn(2.85), stripe, false)
		cardChip(slide, emuIn(x+0.28), emuIn(y+0.3), stripe)
		pill(slide, emuIn(x+0.58), emuIn(y+0.34), emuIn(1.55), emuIn(0.065), blend(stripe, bg, 0.35))
		pill(slide, emuIn(x+0.28), emuIn(y+1.26), emuIn(2.8), emuIn(0.035), blend(theme.slate, bg, 0.25))
		pill(slide, emuIn(x+0.28), emuIn(y+1.58), emuIn(2.2), emuIn(0.035), blend(theme.slate, bg, 0.18))
	}
	dotGrid(slide, emuIn(0.72), emuIn(6.82), emuIn(0.05), emuIn(0.17), emuIn(0.14), 5, 2, blend(theme.slate, theme.paper, 0.72))
	paintPageMark(slide, page, total, textOn(theme.mute, theme.paper, theme))
}
func paintSplitCover(slide *ppt.Slide, theme deckTheme, title, subtitle, kicker string, page, total int) {
	const split = 6.15
	// The dark field is a panel whose right edge sweeps in a curve: the
	// split reads as a fold in the page rather than a cut down the middle.
	gradSoftShape(slide, emuIn(-1.35), 0, emuIn(split+1.35), deckSlideHeight, ppt.AutoShapeRoundedRect, 1.15, theme.navy, theme.navy2, 55)
	curveSeamRight(slide, emuIn(-1.35), 0, emuIn(split+1.35), deckSlideHeight, 1.15, theme.accent, 7)
	// Faint momentum marks descend the dark field.
	chevRow(slide, emuIn(0.42), emuIn(6.55), emuIn(0.5), emuIn(0.2), emuIn(0.14), 3, theme.accent, theme.navy)
	ring(slide, emuIn(5.15), emuIn(5.7), emuIn(0.85), blend(theme.white, theme.navy, 0.78))
	// A shallow arc crosses the dark field where the flat panel used to
	// end: the momentum mark is drawn, not cut.
	softRibbon(slide, emuIn(3.0), emuIn(5.0), emuIn(1.0), 210, 330, 5, blend(theme.white, theme.navy, 0.78))
	if kicker != "" {
		deckText(slide, emuIn(0.42), emuIn(0.48), emuIn(5.2), emuIn(0.28), kicker, 13, true, textOn(theme.gold, theme.navy, theme), ppt.HorizontalLeft)
	}
	placeCoverTitle(slide, 0.42, 1.15, 5.3, 2.8, title, 48, textOn(theme.white, theme.navy, theme), ppt.HorizontalLeft)
	// Three unequal rules stand in for the magazine's feature teasers.
	for i, w := range []float64{2.4, 1.35, 1.9} {
		pill(slide, emuIn(0.42), emuIn(5.15+float64(i)*0.42), emuIn(w), emuIn(0.045), theme.accent)
	}
	// Right side is the collage crop: a charcoal plate with one accent block.
	softRect(slide, emuIn(6.7), emuIn(0.42), emuIn(6.15), emuIn(3.55), theme.navy2, softRadiusPanel)
	softRect(slide, emuIn(10.15), emuIn(2.55), emuIn(2.7), emuIn(2.35), theme.accent, softRadiusPanel)
	deckText(slide, emuIn(6.7), emuIn(5.15), emuIn(6.1), emuIn(1.35), subtitle, 18, false, textOn(theme.ink, theme.paper, theme), ppt.HorizontalLeft)
	// A dotted run instead of a ruled line: the collage column reads as
	// pinned marks, not as a table edge.
	softDotRow(slide, emuIn(6.7), emuIn(5.685), emuIn(0.06), emuIn(0.15), 16, blend(theme.accent, theme.paper, 0.35))
	deckText(slide, emuIn(6.7), emuIn(6.85), emuIn(4), emuIn(0.3), pageMark(page, total), 12, false, textOn(theme.mute, theme.paper, theme), ppt.HorizontalLeft)
}
func paintInkCover(slide *ppt.Slide, theme deckTheme, title, subtitle, kicker string, page, total int) {
	paintSolidBackground(slide, theme.paper)
	// Sweeping curved right spine replaces the hard straight vertical bar.
	gradSoftShape(slide, emuIn(12.02), emuIn(-0.4), emuIn(2.1), deckSlideHeight+emuIn(0.8), ppt.AutoShapeRoundedRect, 0.72, theme.navy, theme.navy2, 90)
	oval(slide, emuIn(12.28), emuIn(0.55), emuIn(0.55), emuIn(0.55), theme.accent)
	ring(slide, emuIn(12.16), emuIn(0.43), emuIn(0.79), blend(theme.onDark, theme.navy, 0.55))
	if kicker != "" {
		deckText(slide, emuIn(0.7), emuIn(0.38), emuIn(6), emuIn(0.26), kicker, 12, true, textOn(theme.navy, theme.paper, theme), ppt.HorizontalLeft)
	}
	deckText(slide, emuIn(7.2), emuIn(0.38), emuIn(4.4), emuIn(0.26), pageMark(page, total), 12, false, textOn(theme.mute, theme.paper, theme), ppt.HorizontalRight)
	softCurveRule(slide, emuIn(0.7), emuIn(0.78), emuIn(10.9), theme.ink, 0.05, 1)
	placeCoverTitle(slide, 0.7, 1.15, 10.8, 3.15, title, 54, theme.ink, ppt.HorizontalLeft)
	pill(slide, emuIn(0.7), emuIn(5.15), emuIn(1.6), emuIn(0.05), theme.accent)
	softDotRow(slide, emuIn(2.42), emuIn(5.135), emuIn(0.08), emuIn(0.14), 4, blend(theme.gold, theme.paper, 0.25))
	deckText(slide, emuIn(0.7), emuIn(5.4), emuIn(10.8), emuIn(1.15), subtitle, 18, false, textOn(theme.slate, theme.paper, theme), ppt.HorizontalLeft)
	// Sweeping concentric arcs anchor the editorial open space.
	concentricRings(slide, emuIn(11.35), emuIn(6.65), emuIn(1.4), emuIn(0.95), 3, theme.ink, theme.paper)
	dotGrid(slide, emuIn(10.1), emuIn(5.55), emuIn(0.045), emuIn(0.16), emuIn(0.13), 4, 2, blend(theme.ink, theme.paper, 0.72))
}
func paintDashboardCover(slide *ppt.Slide, theme deckTheme, title, subtitle, kicker string, page, total int) {
	paintSolidBackground(slide, theme.paper)
	// Floating rounded header panel + hex metric emblem replace the flat top slab.
	softRect(slide, emuIn(0.42), emuIn(0.22), deckSlideWidth-emuIn(0.84), emuIn(1.22), theme.white, softRadiusPanel)
	softFrame(slide, emuIn(0.42), emuIn(0.22), deckSlideWidth-emuIn(0.84), emuIn(1.22), emuIn(0.01), blend(theme.slate, theme.paper, 0.78), softRadiusPanel)
	hexBadge(slide, emuIn(0.66), emuIn(0.56), emuIn(0.46), blend(theme.accent, theme.white, 0.15))
	oval(slide, emuIn(0.79), emuIn(0.69), emuIn(0.20), emuIn(0.20), theme.white)
	titleY := 0.50
	if kicker != "" {
		deckText(slide, emuIn(1.28), emuIn(0.32), emuIn(8), emuIn(0.22), kicker, 12, true, textOn(theme.accent, theme.white, theme), ppt.HorizontalLeft)
		titleY = 0.56
	}
	deckText(slide, emuIn(1.28), emuIn(titleY), emuIn(9.4), emuIn(0.72), title, coverTitlePointSize(title, 28, 9.4, 0.72), true, textOn(theme.ink, theme.white, theme), ppt.HorizontalLeft)
	// Gauge arc decoration on the right of the header card.
	blockArcFill(slide, emuIn(11.35), emuIn(0.38), emuIn(1.18), emuIn(1.18), 185, 355, 22000, blend(theme.accent, theme.white, 0.72))
	gradBlockArc(slide, emuIn(11.35), emuIn(0.38), emuIn(1.18), emuIn(1.18), 185, 305, 22000, theme.accent, theme.gold, 0)
	caps := []ppt.Color{theme.accent, theme.gold, theme.navy2, theme.navy}
	bars := []float64{1.15, 0.72, 1.45, 0.95}
	for i, cap := range caps {
		x := 0.42 + float64(i)*3.22
		bg := modernCard(slide, theme, emuIn(x), emuIn(1.66), emuIn(3.06), emuIn(1.70), cap, true)
		pill(slide, emuIn(x+0.22), emuIn(2.14), emuIn(bars[i]), emuIn(0.28), cap)
		for s := 0; s < 5; s++ {
			h := 0.16 + float64((s*3+i)%4)*0.08
			pill(slide, emuIn(x+0.22+float64(s)*0.42), emuIn(2.94-h), emuIn(0.28), emuIn(h), blend(cap, bg, 0.25))
		}
	}
	softRect(slide, emuIn(0.42), emuIn(3.58), emuIn(8.15), emuIn(3.45), theme.card, softRadiusPanel)
	softFrame(slide, emuIn(0.42), emuIn(3.58), emuIn(8.15), emuIn(3.45), emuIn(0.01), blend(theme.slate, theme.paper, 0.8), softRadiusPanel)
	heights := []float64{0.7, 1.15, 0.85, 1.9, 1.25, 2.15, 1.05}
	colors := []ppt.Color{theme.accent, theme.navy, theme.gold, theme.accent, theme.navy2, theme.navy, theme.gold}
	for i, h := range heights {
		pill(slide, emuIn(0.75+float64(i)*1.05), emuIn(6.45-h), emuIn(0.62), emuIn(h), colors[i])
	}
	softRect(slide, emuIn(8.75), emuIn(3.58), emuIn(4.15), emuIn(3.45), theme.card, softRadiusPanel)
	softFrame(slide, emuIn(8.75), emuIn(3.58), emuIn(4.15), emuIn(3.45), emuIn(0.01), blend(theme.slate, theme.paper, 0.8), softRadiusPanel)
	pill(slide, emuIn(8.99), emuIn(3.86), emuIn(0.09), emuIn(2.88), theme.accent)
	deckText(slide, emuIn(9.18), emuIn(3.92), emuIn(3.48), emuIn(2.65), subtitle, 16, false, textOn(theme.slate, theme.card, theme), ppt.HorizontalLeft)
	dotGrid(slide, emuIn(11.85), emuIn(6.62), emuIn(0.045), emuIn(0.16), emuIn(0.13), 4, 2, blend(theme.slate, theme.paper, 0.7))
}
func paintPosterCover(slide *ppt.Slide, theme deckTheme, title, subtitle, kicker string, page, total int) {
	paintSolidBackground(slide, theme.paper)
	// Playful retro scene with glowing sun halo, cloud pills, and rolling hills
	// instead of flat stacked rectangles.
	oval(slide, emuIn(-2.0), emuIn(-4.4), emuIn(17.5), emuIn(7.1), blend(theme.gold, theme.paper, 0.56))
	// Sun + soft halo ring
	oval(slide, emuIn(10.95), emuIn(0.08), emuIn(1.45), emuIn(1.45), blend(theme.gold, theme.paper, 0.35))
	oval(slide, emuIn(11.20), emuIn(0.33), emuIn(0.95), emuIn(0.95), theme.gold)
	shapeBadge(slide, emuIn(10.55), emuIn(0.45), emuIn(0.28), ppt.AutoShapeStar4, theme.gold)
	// Soft pill clouds in the retro sky
	pill(slide, emuIn(7.2), emuIn(0.48), emuIn(1.65), emuIn(0.34), blend(theme.white, theme.gold, 0.18))
	pill(slide, emuIn(8.1), emuIn(0.30), emuIn(1.25), emuIn(0.30), blend(theme.white, theme.gold, 0.12))
	// Soft rolling layered hills
	oval(slide, emuIn(-1.6), emuIn(1.55), emuIn(9.2), emuIn(2.6), blend(theme.navy2, theme.paper, 0.45))
	oval(slide, emuIn(5.4), emuIn(1.38), emuIn(10.2), emuIn(2.9), blend(theme.accent, theme.paper, 0.52))
	// Rounded retro skyline blocks
	buildings := []struct{ x, w, h float64 }{{0.62, 1.10, 1.25}, {1.88, 0.85, 0.88}, {2.88, 1.28, 1.48}, {4.32, 0.72, 0.76}}
	fills := []ppt.Color{theme.accent, theme.navy, theme.gold, theme.navy2}
	for i, b := range buildings {
		softRect(slide, emuIn(b.x), emuIn(2.58-b.h), emuIn(b.w), emuIn(b.h), fills[i], 0.18)
		softFrame(slide, emuIn(b.x), emuIn(2.58-b.h), emuIn(b.w), emuIn(b.h), emuIn(0.025), theme.ink, 0.18)
	}
	// Clean paper mask over lower canvas so title stays crisp
	softRect(slide, emuIn(-0.4), emuIn(2.48), deckSlideWidth+emuIn(0.8), emuIn(5.4), theme.paper, 0.45)
	titleY := 3.05
	if kicker != "" {
		deckText(slide, emuIn(0.55), emuIn(2.68), emuIn(8), emuIn(0.24), kicker, 13, true, textOn(theme.accent, theme.paper, theme), ppt.HorizontalLeft)
		titleY = 3.02
	}
	_, subY := placeCoverTitle(slide, 0.55, titleY, 12.2, 1.05, title, 36, theme.ink, ppt.HorizontalLeft)
	deckText(slide, emuIn(0.55), emuIn(subY), emuIn(12.2), emuIn(0.5), subtitle, 16, false, textOn(theme.slate, theme.paper, theme), ppt.HorizontalLeft)
	chips := []ppt.Color{theme.accent, theme.gold, theme.navy2}
	for i, chip := range chips {
		x := 0.55 + float64(i)*4.2
		y := 5.15
		softRect(slide, emuIn(x), emuIn(y), emuIn(3.95), emuIn(1.85), theme.card, softRadiusCard)
		softFrame(slide, emuIn(x), emuIn(y), emuIn(3.95), emuIn(1.85), emuIn(0.028), theme.ink, softRadiusCard)
		oval(slide, emuIn(x+0.24), emuIn(y+0.28), emuIn(0.42), emuIn(0.42), chip)
		ringWide(slide, emuIn(x+0.24), emuIn(y+0.28), emuIn(0.42), emuIn(0.42), theme.ink)
		pill(slide, emuIn(x+0.82), emuIn(y+0.44), emuIn(1.85), emuIn(0.08), blend(chip, theme.card, 0.35))
	}
}
func paintSketchCover(slide *ppt.Slide, theme deckTheme, title, subtitle, kicker string, page, total int) {
	paintSolidBackground(slide, theme.paper)
	softCornerBrackets(slide, theme.ink)
	titleY := 0.55
	if kicker != "" {
		deckText(slide, emuIn(0.7), emuIn(0.42), emuIn(10), emuIn(0.26), kicker, 13, true, textOn(theme.ink, theme.paper, theme), ppt.HorizontalLeft)
		titleY = 0.72
	}
	_, subY := placeCoverTitle(slide, 0.7, titleY, 11.5, 1.05, title, 36, theme.ink, ppt.HorizontalLeft)
	deckText(slide, emuIn(0.7), emuIn(subY), emuIn(11.5), emuIn(0.45), subtitle, 15, false, textOn(theme.slate, theme.paper, theme), ppt.HorizontalLeft)
	softCurveRule(slide, emuIn(0.7), emuIn(2.85), emuIn(3.2), blend(theme.ink, theme.paper, 0.45), 0.08, 2)
	softDotRow(slide, emuIn(4.05), emuIn(2.80), emuIn(0.09), emuIn(0.16), 5, blend(theme.ink, theme.paper, 0.5))
	fills := []ppt.Color{theme.accent, theme.gold, blend(theme.navy2, theme.white, 0.35)}
	for i, fill := range fills {
		x := 0.7 + float64(i)*4.15
		y := 3.35
		softRect(slide, emuIn(x), emuIn(y), emuIn(3.35), emuIn(2.85), theme.card, softRadiusCard)
		softFrame(slide, emuIn(x), emuIn(y), emuIn(3.35), emuIn(2.85), emuIn(0.022), theme.ink, softRadiusCard)
		oval(slide, emuIn(x+0.28), emuIn(y+0.28), emuIn(0.42), emuIn(0.42), fill)
		pill(slide, emuIn(x+0.88), emuIn(y+0.42), emuIn(1.75), emuIn(0.065), theme.ink)
		pill(slide, emuIn(x+0.28), emuIn(y+1.15), emuIn(2.6), emuIn(0.035), blend(theme.ink, theme.paper, 0.35))
		pill(slide, emuIn(x+0.28), emuIn(y+1.55), emuIn(2.1), emuIn(0.035), blend(theme.ink, theme.paper, 0.25))
		if i < 2 {
			softDotRow(slide, emuIn(x+3.40), emuIn(y+1.275), emuIn(0.09), emuIn(0.11), 4, theme.ink)
		}
	}
	shapeBadge(slide, emuIn(12.35), emuIn(6.75), emuIn(0.22), ppt.AutoShapePlus, theme.ink)
}
func paintBoardCover(slide *ppt.Slide, theme deckTheme, title, subtitle, kicker string, page, total int) {
	paintSolidBackground(slide, theme.paper)
	titleY := 0.48
	if kicker != "" {
		deckText(slide, emuIn(0.55), emuIn(0.2), emuIn(8), emuIn(0.24), kicker, 14, true, textOn(theme.navy2, theme.paper, theme), ppt.HorizontalLeft)
		titleY = 0.52
	}
	_, subY := placeCoverTitle(slide, 0.55, titleY, 12, 0.9, title, 36, theme.ink, ppt.HorizontalLeft)
	pill(slide, emuIn(0.55), emuIn(subY), emuIn(2.4), emuIn(0.09), theme.accent)
	deckText(slide, emuIn(0.55), emuIn(subY+0.2), emuIn(12.2), emuIn(0.4), subtitle, 15, false, textOn(theme.slate, theme.paper, theme), ppt.HorizontalLeft)
	// A marker run of round dots: square dashes are the one thing a
	// whiteboard never has.
	softDotRow(slide, emuIn(0.55), emuIn(subY+0.74), emuIn(0.07), emuIn(0.11), 17, theme.navy2)
	strokes := []ppt.Color{theme.accent, theme.navy2, theme.gold}
	for i, stroke := range strokes {
		x := 0.55 + float64(i)*4.15
		softRect(slide, emuIn(x), emuIn(2.55), emuIn(3.85), emuIn(4.15), theme.card, softRadiusCard*0.72)
		softFrame(slide, emuIn(x), emuIn(2.55), emuIn(3.85), emuIn(4.15), emuIn(0.045), stroke, softRadiusCard*0.72)
		if i < 2 {
			// A run of dots links two notes: a straight bar between two
			// boxes is the hardest joint on the page.
			softDotRow(slide, emuIn(x+3.88), emuIn(4.415), emuIn(0.07), emuIn(0.05), 3, theme.ink)
		}
	}
	// A marker run along the free bottom edge closes the whiteboard.
	softDotRow(slide, emuIn(0.55), emuIn(7.02), emuIn(0.10), emuIn(0.16), 7, blend(theme.slate, theme.paper, 0.55))
}
func paintCraftCover(slide *ppt.Slide, theme deckTheme, title, subtitle, kicker string, page, total int) {
	paintSolidBackground(slide, theme.paper)
	softRect(slide, emuIn(0.5), emuIn(0.38), emuIn(8.6), emuIn(1.85), theme.accent, softRadiusPanel)
	titleY := 0.78
	if kicker != "" {
		deckText(slide, emuIn(0.85), emuIn(0.48), emuIn(7.8), emuIn(0.24), kicker, 13, true, textOn(theme.ink, theme.accent, theme), ppt.HorizontalLeft)
		titleY = 0.82
	}
	placeCoverTitle(slide, 0.85, titleY, 7.8, 1.15, title, 34, textOn(theme.ink, theme.accent, theme), ppt.HorizontalLeft)
	// A warm wedge fills the empty upper-right so the page does not end
	// on a bare margin.
	softWedge(slide, emuIn(10.35), emuIn(0.40), emuIn(2.35), emuIn(1.85), 180, 300, blend(theme.gold, theme.paper, 0.80))
	notes := []ppt.Color{theme.card, blend(theme.gold, theme.white, 0.25), theme.white}
	offsets := []float64{0, 0.18, 0.06}
	for i, fill := range notes {
		x := 0.55 + float64(i)*4.2
		y := 2.6 + offsets[i]
		softRect(slide, emuIn(x), emuIn(y), emuIn(3.9), emuIn(3.15), fill, softRadiusCard)
		pill(slide, emuIn(x+1.45), emuIn(y-0.08), emuIn(0.95), emuIn(0.28), blend(theme.gold, theme.white, 0.15))
	}
	deckText(slide, emuIn(0.7), emuIn(6.35), emuIn(12), emuIn(0.7), subtitle, 16, false, textOn(theme.ink, theme.paper, theme), ppt.HorizontalLeft)
	dotGrid(slide, emuIn(11.65), emuIn(6.4), emuIn(0.05), emuIn(0.17), emuIn(0.14), 4, 2, blend(theme.mute, theme.paper, 0.65))
}
func paintDefenseCover(slide *ppt.Slide, theme deckTheme, title, subtitle, kicker string, page, total int) {
	paintSolidBackground(slide, theme.paper)
	// Smooth curved academic masthead replaces the rigid straight band.
	softWaveBandHeader(slide, 1.98, theme.navy, theme.navy2, theme.accent, theme.paper)
	concentricRings(slide, emuIn(12.1), emuIn(0.95), emuIn(0.9), emuIn(0.55), 3, theme.white, theme.navy)
	oval(slide, emuIn(12.01), emuIn(0.86), emuIn(0.18), emuIn(0.18), theme.accent)
	if kicker != "" {
		deckText(slide, emuIn(0.55), emuIn(0.20), emuIn(10), emuIn(0.26), kicker, 14, true, textOn(theme.white, theme.navy, theme), ppt.HorizontalLeft)
	}
	dotGrid(slide, emuIn(11.15), emuIn(0.62), emuIn(0.05), emuIn(0.17), emuIn(0.14), 3, 2, blend(theme.white, theme.navy, 0.55))
	deckText(slide, emuIn(0.55), emuIn(0.52), emuIn(11.2), emuIn(1.08), title, coverTitlePointSize(title, 36, 11.2, 1.08), true, textOn(theme.white, theme.navy, theme), ppt.HorizontalLeft)
	pill(slide, emuIn(0.55), emuIn(2.34), emuIn(2.0), emuIn(0.06), theme.accent)
	softCurveRule(slide, emuIn(2.7), emuIn(2.34), emuIn(9.5), blend(theme.navy, theme.paper, 0.45), 0.06, 1)
	softDotRow(slide, emuIn(12.30), emuIn(2.295), emuIn(0.08), emuIn(0.12), 3, theme.navy)
	deckText(slide, emuIn(0.55), emuIn(2.52), emuIn(12.2), emuIn(0.52), subtitle, 16, false, textOn(theme.ink, theme.paper, theme), ppt.HorizontalLeft)
	for i := 0; i < 3; i++ {
		x := 0.55 + float64(i)*4.2
		cap := theme.navy
		if i == 2 {
			cap = theme.accent
		}
		bg := modernCard(slide, theme, emuIn(x), emuIn(3.18), emuIn(3.95), emuIn(3.65), cap, true)
		cardChip(slide, emuIn(x+0.28), emuIn(3.42), cap)
		pill(slide, emuIn(x+0.28), emuIn(3.88), emuIn(2.2), emuIn(0.055), blend(cap, bg, 0.4))
		pill(slide, emuIn(x+0.28), emuIn(4.36), emuIn(3.2), emuIn(0.03), blend(theme.slate, bg, 0.2))
		pill(slide, emuIn(x+0.28), emuIn(4.72), emuIn(2.6), emuIn(0.03), blend(theme.slate, bg, 0.15))
	}
}
func paintConsultingMotifCover(slide *ppt.Slide, theme deckTheme, title, subtitle, kicker string, page, total int) {
	paintSolidBackground(slide, theme.paper)
	// A single slow arc crosses the empty field, faint enough to stay a
	// texture rather than a shape.
	arcStroke(slide, emuIn(7.0), emuIn(-1.4), emuIn(7.6), emuIn(7.6), 130, 235, blend(theme.slate, theme.paper, 0.88), 2)
	if kicker != "" {
		deckText(slide, emuIn(0.6), emuIn(0.38), emuIn(6), emuIn(0.26), kicker, 12, true, textOn(theme.accent, theme.paper, theme), ppt.HorizontalLeft)
	}
	deckText(slide, emuIn(8.4), emuIn(0.38), emuIn(4.3), emuIn(0.26), pageMark(page, total), 12, false, textOn(theme.mute, theme.paper, theme), ppt.HorizontalRight)
	placeCoverTitle(slide, 0.6, 0.85, 6.6, 2.4, title, 44, textOn(theme.ink, theme.paper, theme), ppt.HorizontalLeft)
	deckText(slide, emuIn(0.6), emuIn(3.5), emuIn(6.4), emuIn(1.3), subtitle, 16, false, textOn(theme.slate, theme.paper, theme), ppt.HorizontalLeft)
	// A 2x2 hairline matrix is the consulting cover's one structure. One cell is marked.
	const ox, oy, cell = 7.55, 1.55, 2.45
	hair := blend(theme.slate, theme.paper, 0.45)
	for row := 0; row < 2; row++ {
		for col := 0; col < 2; col++ {
			softFrame(slide, emuIn(ox+float64(col)*cell), emuIn(oy+float64(row)*cell), emuIn(cell), emuIn(cell), emuIn(0.015), hair, 0.22)
		}
	}
	softRect(slide, emuIn(ox+cell+0.85), emuIn(oy+0.85), emuIn(0.7), emuIn(0.7), theme.accent, 0.12)
	rect(slide, emuIn(ox), emuIn(oy+cell-0.008), emuIn(cell*2), emuIn(0.016), theme.ink)
	rect(slide, emuIn(ox+cell-0.008), emuIn(oy), emuIn(0.016), emuIn(cell*2), theme.ink)
	shapeBadge(slide, emuIn(ox+cell-0.07), emuIn(oy+cell-0.07), emuIn(0.14), ppt.AutoShapeDiamond, theme.accent)
	softCurveRule(slide, emuIn(0.6), emuIn(6.55), deckSlideWidth-emuIn(1.2), hair, 0.10, 1)
	// A dotted scale marks the empty lower-left: a consulting page wants
	// a measured mark, not a filled block.
	softDotRow(slide, emuIn(0.6), emuIn(5.55), emuIn(0.09), emuIn(0.15), 6, blend(theme.slate, theme.paper, 0.55))
}
func paintOfficialCover(slide *ppt.Slide, theme deckTheme, title, subtitle, kicker string, page, total int) {
	const panel = 7.35
	paintSolidBackground(slide, theme.paper)
	// The red field ends in a curve rather than a straight cut, and the gold
	// seam follows it.
	gradSoftShape(slide, emuIn(-1.2), 0, emuIn(panel+1.2), deckSlideHeight, ppt.AutoShapeRoundedRect, 1.0, theme.accent, theme.navy, 90)
	curveSeamRight(slide, emuIn(-1.2), 0, emuIn(panel+1.2), deckSlideHeight, 1.0, theme.gold, 3)
	// The double gold frame follows the red field's curve: square
	// corners on a rounded panel read as a pasted-on box.
	softFrame(slide, emuIn(0.38), emuIn(0.38), emuIn(panel-0.76), deckSlideHeight-emuIn(0.76), emuIn(0.02), theme.gold, 0.30)
	softFrame(slide, emuIn(0.52), emuIn(0.52), emuIn(panel-1.04), deckSlideHeight-emuIn(1.04), emuIn(0.012), theme.gold, 0.20)
	shapeBadge(slide, emuIn(panel-1.5), emuIn(0.85), emuIn(0.3), ppt.AutoShapeStar5, blend(theme.gold, theme.accent, 0.18))
	// One pale ring on the ivory side keeps the formal panel from ending
	// on a bare margin.
	ring(slide, emuIn(11.35), emuIn(0.55), emuIn(1.25), blend(theme.gold, theme.paper, 0.78))
	if kicker != "" {
		deckText(slide, emuIn(0.85), emuIn(1.55), emuIn(5.6), emuIn(0.3), kicker, 14, true, textOn(theme.gold, theme.accent, theme), ppt.HorizontalLeft)
	}
	placeCoverTitle(slide, 0.85, 2.05, 5.6, 2.4, title, 36, textOn(theme.white, theme.accent, theme), ppt.HorizontalLeft)
	oval(slide, emuIn(0.9), emuIn(5.55), emuIn(0.72), emuIn(0.72), theme.gold)
	ring(slide, emuIn(1.08), emuIn(5.37), emuIn(0.36), theme.accent)
	deckText(slide, emuIn(panel+0.4), emuIn(2.15), emuIn(5.3), emuIn(2.2), subtitle, 18, false, textOn(theme.ink, theme.paper, theme), ppt.HorizontalLeft)
	deckText(slide, emuIn(panel+0.4), emuIn(6.7), emuIn(4), emuIn(0.3), pageMark(page, total), 12, false, textOn(theme.mute, theme.paper, theme), ppt.HorizontalLeft)
}
func paintLessonCover(slide *ppt.Slide, theme deckTheme, title, subtitle, kicker string, page, total int) {
	paintSolidBackground(slide, theme.paper)
	// Flowing curved lesson masthead with soft accent wave beneath.
	softWaveBandHeader(slide, 2.38, theme.navy, theme.navy2, theme.accent, theme.paper)
	concentricRings(slide, emuIn(12.1), emuIn(0.95), emuIn(0.85), emuIn(0.52), 3, theme.white, theme.navy)
	oval(slide, emuIn(12.38), emuIn(1.26), emuIn(0.18), emuIn(0.18), theme.gold)
	if kicker != "" {
		deckText(slide, emuIn(0.6), emuIn(0.28), emuIn(10.5), emuIn(0.28), kicker, 14, true, textOn(theme.gold, theme.navy, theme), ppt.HorizontalLeft)
	}
	deckText(slide, emuIn(0.6), emuIn(0.7), emuIn(11.0), emuIn(1.22), title, coverTitlePointSize(title, 36, 11.0, 1.22), true, textOn(theme.white, theme.navy, theme), ppt.HorizontalLeft)
	deckText(slide, emuIn(0.55), emuIn(2.72), emuIn(12.2), emuIn(0.58), subtitle, 16, false, textOn(theme.ink, theme.paper, theme), ppt.HorizontalLeft)
	steps := []ppt.Color{theme.accent, theme.gold, theme.navy2}
	for i, step := range steps {
		x := 0.55 + float64(i)*4.2
		bg := modernCard(slide, theme, emuIn(x), emuIn(3.58), emuIn(3.95), emuIn(3.10), step, true)
		oval(slide, emuIn(x+0.28), emuIn(3.86), emuIn(0.60), emuIn(0.60), step)
		pill(slide, emuIn(x+1.12), emuIn(4.10), emuIn(2.15), emuIn(0.075), blend(step, bg, 0.25))
		pill(slide, emuIn(x+0.28), emuIn(4.86), emuIn(3.3), emuIn(0.03), blend(theme.slate, bg, 0.2))
		pill(slide, emuIn(x+0.28), emuIn(5.26), emuIn(2.7), emuIn(0.03), blend(theme.slate, bg, 0.15))
	}
	softPillCluster(slide, emuIn(0.55), emuIn(6.92), emuIn(0.05), emuIn(0.06), []float64{0.85, 0.45}, theme.accent, theme.gold)
	softDotRow(slide, emuIn(11.40), emuIn(3.34), emuIn(0.08), emuIn(0.14), 6, blend(theme.navy, theme.paper, 0.62))
}
func paintSplitChrome(slide *ppt.Slide, theme deckTheme, kicker, title, footer string, page, total int) contentBox {
	rect(slide, 0, 0, emuIn(0.12), deckSlideHeight, theme.accent)
	rect(slide, emuIn(0.12), 0, emuIn(0.04), deckSlideHeight, theme.navy)
	// The corner marks end in caps, so the masthead's top edge has no
	// cut-off corners. Both marks bleed past the page edges they sit on:
	// a rounded corner on the page edge would bite a notch out of it.
	softRect(slide, deckSlideWidth-emuIn(1.35), -emuIn(0.06), emuIn(0.95), emuIn(0.18), theme.navy, 0.06)
	softRect(slide, deckSlideWidth-emuIn(0.40), -emuIn(0.06), emuIn(0.52), emuIn(0.18), theme.accent, 0.06)
	softCurveRule(slide, emuIn(0.5), emuIn(6.96), deckSlideWidth-emuIn(0.92), theme.ink, 0.10, 1)
	return paintContentTitle(slide, theme, kicker, title, footer, page, total, 0.5, theme.accent, false)
}

func paintInkChrome(slide *ppt.Slide, theme deckTheme, kicker, title, footer string, page, total int) contentBox {
	gradSoftShape(slide, deckSlideWidth-emuIn(0.18), emuIn(0.3), emuIn(0.36), deckSlideHeight-emuIn(0.6), ppt.AutoShapeRoundedRect, 0.18, theme.navy, theme.navy2, 90)
	pill(slide, deckSlideWidth-emuIn(0.16), emuIn(0.58), emuIn(0.12), emuIn(0.38), theme.accent)
	if kicker != "" {
		deckText(slide, emuIn(0.7), emuIn(0.22), emuIn(8), emuIn(0.24), kicker, 11, true, textOn(theme.navy, theme.paper, theme), ppt.HorizontalLeft)
	}
	softCurveRule(slide, emuIn(0.7), emuIn(0.52), deckSlideWidth-emuIn(1.4), theme.ink, 0.05, 1)
	softAccent(slide, emuIn(0.7), emuIn(0.50), emuIn(0.65), theme.accent)
	if title != "" {
		deckText(slide, emuIn(0.7), emuIn(0.66), emuIn(12), emuIn(0.5), title, 28, true, theme.ink, ppt.HorizontalLeft)
	}
	softCurveRule(slide, emuIn(0.7), emuIn(6.95), deckSlideWidth-emuIn(1.4), theme.ink, 0.10, 1)
	if footer != "" {
		deckText(slide, emuIn(0.7), emuIn(7.08), emuIn(9), emuIn(0.28), footer, 11, false, textOn(theme.mute, theme.paper, theme), ppt.HorizontalLeft)
	}
	paintPageMark(slide, page, total, textOn(theme.mute, theme.paper, theme))
	return boxAfterHeader(0.7, 1.32, 0.5, 6.75)
}

func paintDashboardChrome(slide *ppt.Slide, theme deckTheme, kicker, title, footer string, page, total int) contentBox {
	const left = 0.55
	titleY, titleSize := 0.42, 28
	titleBoxH := 0.5
	rect(slide, 0, 0, deckSlideWidth, emuIn(0.10), theme.navy)
	rect(slide, 0, 0, emuIn(3.2), emuIn(0.10), theme.accent)
	rect(slide, emuIn(3.2), 0, emuIn(1.1), emuIn(0.10), theme.gold)
	oval(slide, emuIn(0.22), emuIn(0.46), emuIn(0.14), emuIn(0.14), theme.accent)
	pill(slide, emuIn(0.22), emuIn(0.68), emuIn(0.14), emuIn(0.05), theme.gold)
	if label, below := paintKickerBadge(slide, theme, kicker, left, 0.36, 11, 8); label != "" {
		titleY, titleSize = below, 26
	}
	if title != "" {
		deckText(slide, emuIn(left), emuIn(titleY), emuIn(11.5), emuIn(titleBoxH), title, titleSize, true, textOn(theme.navy, theme.paper, theme), ppt.HorizontalLeft)
	}
	softCurveRule(slide, emuIn(left), emuIn(titleY+titleBoxH+0.08), deckSlideWidth-emuIn(left+0.45), blend(theme.slate, theme.paper, 0.75), 0.06, 1)
	if footer != "" {
		deckText(slide, emuIn(left), emuIn(7.08), emuIn(9), emuIn(0.28), footer, 11, false, textOn(theme.mute, theme.paper, theme), ppt.HorizontalLeft)
	}
	paintPageMark(slide, page, total, textOn(theme.mute, theme.paper, theme))
	return boxAfterHeader(left, titleY+titleBoxH+0.2, 0.45, 6.85)
}

func paintPosterChrome(slide *ppt.Slide, theme deckTheme, kicker, title, footer string, page, total int) contentBox {
	bands := []ppt.Color{theme.accent, theme.gold, theme.navy2, theme.navy}
	segW := deckSlideWidth / int64(len(bands))
	for i, c := range bands {
		rect(slide, int64(i)*segW, 0, segW+emuIn(0.02), emuIn(0.14), c)
	}
	rect(slide, 0, emuIn(0.14), deckSlideWidth, emuIn(0.02), theme.ink)
	softCurveRule(slide, emuIn(0.62), emuIn(6.96), deckSlideWidth-emuIn(1.04), theme.ink, 0.10, 1)
	return paintContentTitle(slide, theme, kicker, title, footer, page, total, 0.62, theme.ink, false)
}

func paintSketchChrome(slide *ppt.Slide, theme deckTheme, kicker, title, footer string, page, total int) contentBox {
	softCornerBrackets(slide, theme.ink)
	box := paintContentTitle(slide, theme, kicker, title, footer, page, total, 0.7, theme.ink, false)
	ruleY := 0.96
	if kicker != "" {
		ruleY = 1.12
	}
	pill(slide, emuIn(0.7), emuIn(ruleY), emuIn(1.8), emuIn(0.07), theme.accent)
	pill(slide, emuIn(2.58), emuIn(ruleY+0.02), emuIn(0.65), emuIn(0.03), theme.gold)
	softCurveRule(slide, emuIn(0.7), emuIn(ruleY+0.07), emuIn(3.6), theme.ink, 0.06, 1)
	softDotRow(slide, emuIn(4.42), emuIn(ruleY+0.005), emuIn(0.09), emuIn(0.13), 3, theme.ink)
	return box
}

func paintBoardChrome(slide *ppt.Slide, theme deckTheme, kicker, title, footer string, page, total int) contentBox {
	// The board's own frame rounds off, so the page reads as a sheet
	// rather than as a cut rectangle.
	softFrame(slide, emuIn(0.18), emuIn(0.14), deckSlideWidth-emuIn(0.36), deckSlideHeight-emuIn(0.28), emuIn(0.02), blend(theme.slate, theme.paper, 0.65), 0.26)
	markers := []ppt.Color{theme.accent, theme.navy2, theme.gold}
	for i, m := range markers {
		pill(slide, deckSlideWidth-emuIn(1.45-float64(i)*0.36), emuIn(0.14), emuIn(0.28), emuIn(0.08), m)
	}
	box := paintContentTitle(slide, theme, kicker, title, footer, page, total, 0.6, theme.accent, false)
	// Sit the marker underline just under the title box paintContentTitle uses.
	ruleY := 0.96
	if kicker != "" {
		ruleY = 1.12
	}
	pill(slide, emuIn(0.6), emuIn(ruleY), emuIn(2.6), emuIn(0.06), theme.accent)
	pill(slide, emuIn(3.3), emuIn(ruleY), emuIn(0.8), emuIn(0.06), theme.gold)
	// The marker underline trails off into a dotted run.
	softDotRow(slide, emuIn(4.22), emuIn(ruleY-0.01), emuIn(0.08), emuIn(0.12), 3, blend(theme.navy2, theme.paper, 0.35))
	return box
}

func paintCraftChrome(slide *ppt.Slide, theme deckTheme, kicker, title, footer string, page, total int) contentBox {
	rect(slide, 0, 0, deckSlideWidth, emuIn(0.1), theme.accent)
	softCurveRule(slide, 0, emuIn(0.12), deckSlideWidth, theme.gold, 0.04, 3)
	box := paintContentTitle(slide, theme, kicker, title, footer, page, total, 0.62, theme.navy2, false)
	ruleY := 0.96
	if kicker != "" {
		ruleY = 1.12
	}
	roundRect(slide, emuIn(0.62), emuIn(ruleY), emuIn(1.85), emuIn(0.07), theme.accent)
	roundRect(slide, emuIn(2.58), emuIn(ruleY), emuIn(0.65), emuIn(0.07), theme.gold)
	// The underline trails off into a dotted run.
	softDotRow(slide, emuIn(3.34), emuIn(ruleY-0.005), emuIn(0.08), emuIn(0.12), 3, blend(theme.gold, theme.paper, 0.35))
	return box
}

func paintDefenseChrome(slide *ppt.Slide, theme deckTheme, kicker, title, footer string, page, total int) contentBox {
	gradRect(slide, 0, 0, deckSlideWidth, emuIn(0.10), theme.navy, theme.navy2, 0)
	rect(slide, deckSlideWidth-emuIn(2.2), 0, emuIn(2.2), emuIn(0.10), theme.accent)
	// The corner mark is a dot: a lone triangle is the sharpest mark
	// left in the chrome.
	oval(slide, deckSlideWidth-emuIn(0.56), emuIn(0.3), emuIn(0.22), emuIn(0.22), blend(theme.navy, theme.paper, 0.55))
	box := paintContentTitle(slide, theme, kicker, title, footer, page, total, 0.55, theme.navy, false)
	ruleY := 0.96
	if kicker != "" {
		ruleY = 1.12
	}
	pill(slide, emuIn(0.55), emuIn(ruleY), emuIn(1.7), emuIn(0.035), theme.navy)
	pill(slide, emuIn(2.35), emuIn(ruleY), emuIn(0.4), emuIn(0.035), theme.accent)
	// The underline trails off into a dotted run.
	softDotRow(slide, emuIn(2.86), emuIn(ruleY-0.005), emuIn(0.08), emuIn(0.12), 3, blend(theme.navy, theme.paper, 0.4))
	softCurveRule(slide, emuIn(0.55), emuIn(6.96), deckSlideWidth-emuIn(0.97), blend(theme.navy, theme.paper, 0.72), 0.10, 1)
	return box
}

func paintConsultingChrome(slide *ppt.Slide, theme deckTheme, kicker, title, footer string, page, total int) contentBox {
	const left = 0.6
	titleY := 0.36
	if kicker != "" {
		deckText(slide, emuIn(left), emuIn(0.22), emuIn(11), emuIn(0.24), kicker, 11, true, textOn(theme.accent, theme.paper, theme), ppt.HorizontalLeft)
		titleY = 0.5
	}
	if title != "" {
		deckText(slide, emuIn(left), emuIn(titleY), emuIn(12), emuIn(0.5), title, 28, true, theme.ink, ppt.HorizontalLeft)
	}
	softCurveRule(slide, emuIn(left), emuIn(titleY+0.58), deckSlideWidth-emuIn(left+0.5), blend(theme.slate, theme.paper, 0.55), 0.06, 1)
	softCurveRule(slide, emuIn(left), emuIn(6.95), deckSlideWidth-emuIn(left+0.5), blend(theme.slate, theme.paper, 0.55), 0.10, 1)
	if footer != "" {
		deckText(slide, emuIn(left), emuIn(7.08), emuIn(9), emuIn(0.28), footer, 11, false, textOn(theme.mute, theme.paper, theme), ppt.HorizontalLeft)
	}
	paintPageMark(slide, page, total, textOn(theme.mute, theme.paper, theme))
	return boxAfterHeader(left, titleY+0.78, 0.5, 6.85)
}

func paintOfficialChrome(slide *ppt.Slide, theme deckTheme, kicker, title, footer string, page, total int) contentBox {
	gradRect(slide, 0, 0, deckSlideWidth, emuIn(0.12), theme.accent, theme.navy, 0)
	softCurveRule(slide, 0, emuIn(0.135), deckSlideWidth, theme.gold, 0.04, 2)
	shapeBadge(slide, deckSlideWidth-emuIn(0.62), emuIn(0.36), emuIn(0.22), ppt.AutoShapeStar5, blend(theme.gold, theme.paper, 0.3))
	box := paintContentTitle(slide, theme, kicker, title, footer, page, total, 0.62, theme.accent, false)
	ruleY := 0.96
	if kicker != "" {
		ruleY = 1.12
	}
	pill(slide, emuIn(0.62), emuIn(ruleY), emuIn(2.1), emuIn(0.04), theme.accent)
	// The gold rule bows and trails off into a dotted run.
	softCurveRule(slide, emuIn(2.82), emuIn(ruleY+0.012), emuIn(9.4), theme.gold, 0.05, 1)
	softDotRow(slide, emuIn(12.32), emuIn(ruleY-0.03), emuIn(0.08), emuIn(0.12), 3, blend(theme.gold, theme.paper, 0.35))
	softCurveRule(slide, emuIn(0.62), emuIn(6.96), deckSlideWidth-emuIn(1.04), theme.gold, 0.10, 1)
	return box
}

func paintLessonChrome(slide *ppt.Slide, theme deckTheme, kicker, title, footer string, page, total int) contentBox {
	gradRect(slide, 0, 0, deckSlideWidth, emuIn(0.16), theme.navy, theme.navy2, 0)
	softCurveRule(slide, 0, emuIn(0.18), deckSlideWidth, theme.accent, 0.04, 3)
	chev(slide, deckSlideWidth-emuIn(0.72), emuIn(0.34), emuIn(0.3), emuIn(0.16), blend(theme.navy, theme.paper, 0.55))
	chev(slide, deckSlideWidth-emuIn(0.44), emuIn(0.34), emuIn(0.3), emuIn(0.16), theme.accent)
	box := paintContentTitle(slide, theme, kicker, title, footer, page, total, 0.62, theme.navy, false)
	ruleY := 0.96
	if kicker != "" {
		ruleY = 1.12
	}
	pill(slide, emuIn(0.62), emuIn(ruleY), emuIn(1.6), emuIn(0.045), theme.accent)
	pill(slide, emuIn(2.32), emuIn(ruleY+0.015), emuIn(0.55), emuIn(0.03), theme.gold)
	// The underline trails off into a dotted run.
	softDotRow(slide, emuIn(2.98), emuIn(ruleY+0.005), emuIn(0.08), emuIn(0.12), 3, blend(theme.gold, theme.paper, 0.35))
	softCurveRule(slide, emuIn(0.62), emuIn(6.96), deckSlideWidth-emuIn(1.04), blend(theme.navy, theme.paper, 0.72), 0.10, 1)
	return box
}

func paintReportSection(slide *ppt.Slide, theme deckTheme, title, subtitle, kicker string, page, total, sectionNo int) {
	paintSolidBackground(slide, theme.paper)
	gradSoftShape(slide, emuIn(-0.2), emuIn(0.5), emuIn(0.42), emuIn(6.5), ppt.AutoShapeRoundedRect, 0.21, theme.accent, theme.navy2, 90)
	softRect(slide, emuIn(0.65), emuIn(1.65), emuIn(11.9), emuIn(4.1), theme.card, softRadiusPanel)
	softFrame(slide, emuIn(0.65), emuIn(1.65), emuIn(11.9), emuIn(4.1), emuIn(0.01), blend(theme.slate, theme.card, 0.8), softRadiusPanel)
	gradBlockArc(slide, emuIn(10.0), emuIn(1.1), emuIn(3.8), emuIn(3.8), 210, 355, 18000, blend(theme.accent, theme.card, 0.72), blend(theme.gold, theme.card, 0.85), 45)
	pill(slide, emuIn(1.05), emuIn(1.95), emuIn(1.8), emuIn(0.06), theme.accent)
	stripes := []ppt.Color{theme.accent, theme.navy2, theme.gold}
	for i, c := range stripes {
		pill(slide, emuIn(11.95), emuIn(2.15+float64(i)*1.05), emuIn(0.22), emuIn(0.75), c)
	}
	softWedge(slide, emuIn(0.70), emuIn(5.95), emuIn(1.75), emuIn(1.25), 0, 90, blend(theme.accent, theme.paper, 0.88))
	if sectionNo > 0 && kicker == "" {
		kicker = fmt.Sprintf("%02d", sectionNo)
	}
	if kicker != "" {
		deckText(slide, emuIn(1.05), emuIn(2.10), emuIn(10.5), emuIn(0.32), kicker, 14, true, textOn(theme.accent, theme.card, theme), ppt.HorizontalLeft)
	}
	deckText(slide, emuIn(1.05), emuIn(2.55), emuIn(10.5), emuIn(1.55), title, coverTitlePointSize(title, 40, 10.5, 1.55), true, textOn(theme.navy, theme.card, theme), ppt.HorizontalLeft)
	pill(slide, emuIn(1.05), emuIn(4.25), emuIn(1.8), emuIn(0.045), theme.accent)
	pill(slide, emuIn(2.95), emuIn(4.25), emuIn(0.65), emuIn(0.045), theme.gold)
	deckText(slide, emuIn(1.05), emuIn(4.48), emuIn(10.5), emuIn(0.85), subtitle, 18, false, textOn(theme.slate, theme.card, theme), ppt.HorizontalLeft)
	paintPageMark(slide, page, total, textOn(theme.mute, theme.paper, theme))
}

func paintOfficialSection(slide *ppt.Slide, theme deckTheme, title, subtitle, kicker string, page, total, sectionNo int) {
	paintSolidBackground(slide, theme.accent)
	// The double gold frame follows the red field's curve: square
	// corners on a rounded panel read as a pasted-on box.
	softFrame(slide, emuIn(0.38), emuIn(0.38), deckSlideWidth-emuIn(0.76), deckSlideHeight-emuIn(0.76), emuIn(0.022), theme.gold, 0.30)
	softFrame(slide, emuIn(0.52), emuIn(0.52), deckSlideWidth-emuIn(1.04), deckSlideHeight-emuIn(1.04), emuIn(0.012), theme.gold, 0.20)
	oval(slide, emuIn(11.45), emuIn(1.05), emuIn(0.72), emuIn(0.72), theme.gold)
	if kicker != "" {
		deckText(slide, emuIn(0.95), emuIn(2.05), emuIn(10.8), emuIn(0.32), kicker, 14, true, textOn(theme.gold, theme.accent, theme), ppt.HorizontalLeft)
	}
	deckText(slide, emuIn(0.95), emuIn(2.50), emuIn(11.0), emuIn(1.55), title, coverTitlePointSize(title, 40, 11.0, 1.55), true, textOn(theme.white, theme.accent, theme), ppt.HorizontalLeft)
	pill(slide, emuIn(0.95), emuIn(4.25), emuIn(2.2), emuIn(0.045), theme.gold)
	deckText(slide, emuIn(0.95), emuIn(4.48), emuIn(10.8), emuIn(0.85), subtitle, 18, false, textOn(theme.white, theme.accent, theme), ppt.HorizontalLeft)
	paintPageMark(slide, page, total, textOn(theme.gold, theme.accent, theme))
}

func paintLessonSection(slide *ppt.Slide, theme deckTheme, title, subtitle, kicker string, page, total, sectionNo int) {
	paintSolidBackground(slide, theme.navy)
	rect(slide, 0, deckSlideHeight-emuIn(0.28), deckSlideWidth, emuIn(0.28), theme.accent)
	oval(slide, emuIn(11.35), emuIn(0.95), emuIn(0.85), emuIn(0.85), theme.accent)
	oval(slide, emuIn(11.75), emuIn(1.45), emuIn(0.55), emuIn(0.55), theme.gold)
	if kicker != "" {
		deckText(slide, emuIn(0.75), emuIn(2.05), emuIn(10.4), emuIn(0.32), kicker, 14, true, textOn(theme.gold, theme.navy, theme), ppt.HorizontalLeft)
	}
	deckText(slide, emuIn(0.75), emuIn(2.50), emuIn(10.8), emuIn(1.55), title, coverTitlePointSize(title, 40, 10.8, 1.55), true, textOn(theme.white, theme.navy, theme), ppt.HorizontalLeft)
	pill(slide, emuIn(0.75), emuIn(4.25), emuIn(1.8), emuIn(0.05), theme.accent)
	deckText(slide, emuIn(0.75), emuIn(4.48), emuIn(10.8), emuIn(0.85), subtitle, 18, false, textOn(theme.white, theme.navy, theme), ppt.HorizontalLeft)
	paintPageMark(slide, page, total, textOn(theme.white, theme.navy, theme))
}

func paintInkSection(slide *ppt.Slide, theme deckTheme, title, subtitle, kicker string, page, total, sectionNo int) {
	paintSolidBackground(slide, theme.paper)
	gradSoftShape(slide, emuIn(12.02), emuIn(-0.4), emuIn(2.1), deckSlideHeight+emuIn(0.8), ppt.AutoShapeRoundedRect, 0.72, theme.navy, theme.navy2, 90)
	oval(slide, emuIn(12.28), emuIn(0.55), emuIn(0.55), emuIn(0.55), theme.accent)
	ring(slide, emuIn(12.16), emuIn(0.43), emuIn(0.79), blend(theme.onDark, theme.navy, 0.55))
	softCurveRule(slide, emuIn(0.7), emuIn(0.78), emuIn(10.9), theme.ink, 0.05, 1)
	softCurveRule(slide, emuIn(0.7), emuIn(6.55), emuIn(10.9), theme.ink, 0.10, 1)
	if kicker != "" {
		deckText(slide, emuIn(0.75), emuIn(1.95), emuIn(10.5), emuIn(0.3), kicker, 14, true, textOn(theme.accent, theme.paper, theme), ppt.HorizontalLeft)
	}
	deckText(slide, emuIn(0.75), emuIn(2.40), emuIn(10.6), emuIn(1.65), title, coverTitlePointSize(title, 44, 10.6, 1.65), true, theme.ink, ppt.HorizontalLeft)
	pill(slide, emuIn(0.75), emuIn(4.30), emuIn(1.6), emuIn(0.045), theme.accent)
	deckText(slide, emuIn(0.75), emuIn(4.52), emuIn(10.5), emuIn(0.85), subtitle, 18, false, textOn(theme.slate, theme.paper, theme), ppt.HorizontalLeft)
	paintPageMark(slide, page, total, textOn(theme.mute, theme.paper, theme))
}

func paintDashboardSection(slide *ppt.Slide, theme deckTheme, title, subtitle, kicker string, page, total, sectionNo int) {
	paintSolidBackground(slide, theme.paper)
	softRect(slide, emuIn(0.65), emuIn(0.28), emuIn(12.0), emuIn(0.82), theme.white, softRadiusCard)
	softFrame(slide, emuIn(0.65), emuIn(0.28), emuIn(12.0), emuIn(0.82), emuIn(0.01), blend(theme.slate, theme.paper, 0.78), softRadiusCard)
	hexBadge(slide, emuIn(0.92), emuIn(0.49), emuIn(0.38), theme.accent)
	oval(slide, emuIn(1.03), emuIn(0.60), emuIn(0.16), emuIn(0.16), theme.white)
	softRect(slide, emuIn(0.65), emuIn(1.55), emuIn(12.0), emuIn(4.45), theme.card, softRadiusPanel)
	softFrame(slide, emuIn(0.65), emuIn(1.55), emuIn(12.0), emuIn(4.45), emuIn(0.01), blend(theme.slate, theme.paper, 0.8), softRadiusPanel)
	pill(slide, emuIn(0.90), emuIn(1.85), emuIn(0.10), emuIn(3.85), theme.accent)
	pill(slide, emuIn(1.15), emuIn(1.85), emuIn(1.6), emuIn(0.06), theme.navy)
	heights := []float64{0.85, 1.35, 1.05, 1.85, 1.45}
	bars := []ppt.Color{theme.accent, theme.gold, theme.navy2, theme.navy, theme.accent}
	for i, h := range heights {
		pill(slide, emuIn(9.85+float64(i)*0.48), emuIn(5.45-h), emuIn(0.32), emuIn(h), blend(bars[i], theme.card, 0.25))
	}
	if kicker != "" {
		deckText(slide, emuIn(1.10), emuIn(2.05), emuIn(8.4), emuIn(0.3), kicker, 14, true, textOn(theme.accent, theme.card, theme), ppt.HorizontalLeft)
	}
	deckText(slide, emuIn(1.10), emuIn(2.48), emuIn(8.4), emuIn(1.55), title, coverTitlePointSize(title, 38, 8.4, 1.55), true, textOn(theme.navy, theme.card, theme), ppt.HorizontalLeft)
	pill(slide, emuIn(1.10), emuIn(4.22), emuIn(1.6), emuIn(0.045), theme.gold)
	deckText(slide, emuIn(1.10), emuIn(4.45), emuIn(8.4), emuIn(0.85), subtitle, 18, false, textOn(theme.slate, theme.card, theme), ppt.HorizontalLeft)
	paintPageMark(slide, page, total, textOn(theme.mute, theme.paper, theme))
}

func paintPosterSection(slide *ppt.Slide, theme deckTheme, title, subtitle, kicker string, page, total, sectionNo int) {
	paintSolidBackground(slide, theme.paper)
	bands := []ppt.Color{theme.accent, theme.gold, theme.navy2, theme.navy}
	segW := deckSlideWidth / int64(len(bands))
	for i, c := range bands {
		rect(slide, int64(i)*segW, 0, segW+emuIn(0.02), emuIn(0.42), c)
	}
	softRect(slide, emuIn(0.82), emuIn(1.62), emuIn(11.75), emuIn(4.35), blend(theme.ink, theme.paper, 0.65), softRadiusPanel)
	softRect(slide, emuIn(0.75), emuIn(1.55), emuIn(11.75), emuIn(4.35), theme.card, softRadiusPanel)
	pill(slide, emuIn(1.15), emuIn(1.85), emuIn(1.8), emuIn(0.14), theme.gold)
	softFrame(slide, emuIn(0.75), emuIn(1.55), emuIn(11.75), emuIn(4.35), emuIn(0.028), theme.ink, softRadiusPanel)
	if kicker != "" {
		deckText(slide, emuIn(1.15), emuIn(2.15), emuIn(10.8), emuIn(0.3), kicker, 14, true, textOn(theme.accent, theme.card, theme), ppt.HorizontalLeft)
	}
	deckText(slide, emuIn(1.15), emuIn(2.55), emuIn(10.8), emuIn(1.55), title, coverTitlePointSize(title, 38, 10.8, 1.55), true, theme.ink, ppt.HorizontalLeft)
	pill(slide, emuIn(1.15), emuIn(4.25), emuIn(1.8), emuIn(0.05), theme.accent)
	softDotRow(slide, emuIn(3.05), emuIn(4.225), emuIn(0.07), emuIn(0.11), 4, blend(theme.accent, theme.card, 0.45))
	deckText(slide, emuIn(1.15), emuIn(4.48), emuIn(10.8), emuIn(0.85), subtitle, 18, false, textOn(theme.slate, theme.card, theme), ppt.HorizontalLeft)
	paintPageMark(slide, page, total, textOn(theme.mute, theme.paper, theme))
}

func paintSketchSection(slide *ppt.Slide, theme deckTheme, title, subtitle, kicker string, page, total, sectionNo int) {
	paintSolidBackground(slide, theme.paper)
	softCornerBrackets(slide, theme.ink)
	softRect(slide, emuIn(0.85), emuIn(1.55), emuIn(11.6), emuIn(4.35), theme.card, softRadiusPanel)
	softFrame(slide, emuIn(0.85), emuIn(1.55), emuIn(11.6), emuIn(4.35), emuIn(0.022), theme.ink, softRadiusPanel)
	oval(slide, emuIn(11.05), emuIn(1.92), emuIn(0.68), emuIn(0.68), theme.accent)
	oval(slide, emuIn(11.48), emuIn(2.36), emuIn(0.48), emuIn(0.48), theme.gold)
	if kicker != "" {
		deckText(slide, emuIn(1.25), emuIn(2.10), emuIn(9.8), emuIn(0.3), kicker, 14, true, textOn(theme.ink, theme.card, theme), ppt.HorizontalLeft)
	}
	deckText(slide, emuIn(1.25), emuIn(2.52), emuIn(9.8), emuIn(1.55), title, coverTitlePointSize(title, 38, 9.8, 1.55), true, theme.ink, ppt.HorizontalLeft)
	pill(slide, emuIn(1.25), emuIn(4.22), emuIn(2.2), emuIn(0.08), theme.accent)
	softCurveRule(slide, emuIn(1.25), emuIn(4.30), emuIn(3.2), theme.ink, 0.06, 1)
	deckText(slide, emuIn(1.25), emuIn(4.48), emuIn(9.8), emuIn(0.85), subtitle, 18, false, textOn(theme.slate, theme.card, theme), ppt.HorizontalLeft)
	paintPageMark(slide, page, total, textOn(theme.mute, theme.paper, theme))
}

func paintBoardSection(slide *ppt.Slide, theme deckTheme, title, subtitle, kicker string, page, total, sectionNo int) {
	paintSolidBackground(slide, theme.paper)
	// The board's own frame rounds off, so the page reads as a sheet
	// rather than as a cut rectangle.
	softFrame(slide, emuIn(0.24), emuIn(0.20), deckSlideWidth-emuIn(0.48), deckSlideHeight-emuIn(0.40), emuIn(0.024), blend(theme.slate, theme.paper, 0.6), 0.26)
	softRect(slide, emuIn(0.85), emuIn(1.55), emuIn(11.6), emuIn(4.35), theme.card, softRadiusPanel)
	softFrame(slide, emuIn(0.85), emuIn(1.55), emuIn(11.6), emuIn(4.35), emuIn(0.045), theme.accent, softRadiusPanel)
	pill(slide, emuIn(5.85), emuIn(1.47), emuIn(1.6), emuIn(0.22), theme.gold)
	if kicker != "" {
		deckText(slide, emuIn(1.25), emuIn(2.10), emuIn(10.6), emuIn(0.3), kicker, 14, true, textOn(theme.navy2, theme.card, theme), ppt.HorizontalLeft)
	}
	deckText(slide, emuIn(1.25), emuIn(2.52), emuIn(10.6), emuIn(1.55), title, coverTitlePointSize(title, 38, 10.6, 1.55), true, theme.ink, ppt.HorizontalLeft)
	pill(slide, emuIn(1.25), emuIn(4.22), emuIn(2.6), emuIn(0.07), theme.accent)
	pill(slide, emuIn(3.95), emuIn(4.22), emuIn(0.9), emuIn(0.07), theme.navy2)
	deckText(slide, emuIn(1.25), emuIn(4.48), emuIn(10.6), emuIn(0.85), subtitle, 18, false, textOn(theme.slate, theme.card, theme), ppt.HorizontalLeft)
	paintPageMark(slide, page, total, textOn(theme.mute, theme.paper, theme))
}

func paintCraftSection(slide *ppt.Slide, theme deckTheme, title, subtitle, kicker string, page, total, sectionNo int) {
	paintSolidBackground(slide, theme.paper)
	roundRect(slide, emuIn(0.85), emuIn(1.55), emuIn(11.6), emuIn(4.35), theme.card)
	pill(slide, emuIn(1.15), emuIn(1.85), emuIn(11.0), emuIn(0.18), theme.accent)
	pill(slide, emuIn(5.95), emuIn(1.45), emuIn(1.4), emuIn(0.26), blend(theme.gold, theme.white, 0.15))
	oval(slide, emuIn(11.25), emuIn(4.75), emuIn(0.65), emuIn(0.65), theme.gold)
	if kicker != "" {
		deckText(slide, emuIn(1.25), emuIn(2.20), emuIn(10.4), emuIn(0.3), kicker, 14, true, textOn(theme.navy2, theme.card, theme), ppt.HorizontalLeft)
	}
	deckText(slide, emuIn(1.25), emuIn(2.60), emuIn(10.4), emuIn(1.55), title, coverTitlePointSize(title, 38, 10.4, 1.55), true, textOn(theme.navy, theme.card, theme), ppt.HorizontalLeft)
	pill(slide, emuIn(1.25), emuIn(4.28), emuIn(1.9), emuIn(0.08), theme.accent)
	deckText(slide, emuIn(1.25), emuIn(4.50), emuIn(10.0), emuIn(0.85), subtitle, 18, false, textOn(theme.slate, theme.card, theme), ppt.HorizontalLeft)
	paintPageMark(slide, page, total, textOn(theme.mute, theme.paper, theme))
}

func paintConsultingSection(slide *ppt.Slide, theme deckTheme, title, subtitle, kicker string, page, total, sectionNo int) {
	paintSolidBackground(slide, theme.paper)
	titleX := 0.75
	if sectionNo > 0 {
		deckText(slide, emuIn(0.55), emuIn(1.7), emuIn(3.2), emuIn(2.1), fmt.Sprintf("%02d", sectionNo), 96, true, blend(theme.navy, theme.paper, 0.72), ppt.HorizontalLeft)
		titleX = 4.0
	}
	if kicker != "" {
		deckText(slide, emuIn(titleX), emuIn(2.15), emuIn(8.5), emuIn(0.3), kicker, 14, true, textOn(theme.accent, theme.paper, theme), ppt.HorizontalLeft)
	}
	deckText(slide, emuIn(titleX), emuIn(2.6), emuIn(8.8), emuIn(1.5), title, coverTitlePointSize(title, 36, 8.8, 1.5), true, theme.ink, ppt.HorizontalLeft)
	deckText(slide, emuIn(titleX), emuIn(4.3), emuIn(8.8), emuIn(0.8), subtitle, 18, false, textOn(theme.slate, theme.paper, theme), ppt.HorizontalLeft)
	// A dotted scale marks the empty lower margin: a consulting page wants
	// a measured mark, not a filled block.
	softDotRow(slide, emuIn(0.75), emuIn(6.15), emuIn(0.09), emuIn(0.15), 7, blend(theme.slate, theme.paper, 0.55))
	paintPageMark(slide, page, total, textOn(theme.mute, theme.paper, theme))
}

func paintFieldSection(slide *ppt.Slide, field, titleColor, rule ppt.Color, title, subtitle, kicker string, page, total int) {
	paintSolidBackground(slide, field)
	if kicker != "" {
		deckText(slide, emuIn(0.75), emuIn(2.15), emuIn(11.5), emuIn(0.3), kicker, 14, true, textOn(rule, field, deckTheme{white: titleColor, ink: titleColor, navy: titleColor, onDark: titleColor}), ppt.HorizontalLeft)
	}
	deckText(slide, emuIn(0.75), emuIn(2.55), emuIn(11.6), emuIn(1.5), title, coverTitlePointSize(title, 40, 11.6, 1.5), true, textOn(titleColor, field, deckTheme{white: titleColor, ink: titleColor, navy: field, onDark: titleColor}), ppt.HorizontalLeft)
	pill(slide, emuIn(0.75), emuIn(4.25), emuIn(1.6), emuIn(0.035), rule)
	// The emphasis bar trails off into a dotted run instead of a hard stop.
	softDotRow(slide, emuIn(2.45), emuIn(4.215), emuIn(0.07), emuIn(0.11), 4, blend(rule, field, 0.35))
	deckText(slide, emuIn(0.75), emuIn(4.45), emuIn(11), emuIn(0.8), subtitle, 18, false, textOn(titleColor, field, deckTheme{white: titleColor, ink: titleColor, navy: field, onDark: titleColor}), ppt.HorizontalLeft)
	// A small field of marks keeps the dark divider from reading as a flat wall.
	dotGrid(slide, emuIn(10.9), emuIn(1.6), emuIn(0.05), emuIn(0.18), emuIn(0.15), 5, 2, blend(titleColor, field, 0.62))
	// One wide arc carries the field: the divider gets a drawn curve
	// instead of a bare expanse of colour. It sweeps the lower-right
	// corner and stays clear of the title and the subtitle.
	softRibbon(slide, emuIn(12.2), emuIn(6.3), emuIn(2.1), 160, 250, 4, blend(titleColor, field, 0.85))
	paintPageMark(slide, page, total, textOn(titleColor, field, deckTheme{white: titleColor, ink: titleColor, navy: field, onDark: titleColor}))
}

func paintSplitSection(slide *ppt.Slide, theme deckTheme, title, subtitle, kicker string, page, total int) {
	paintSolidBackground(slide, theme.paper)
	gradSoftShape(slide, emuIn(-1.1), 0, emuIn(8.5), deckSlideHeight, ppt.AutoShapeRoundedRect, 1.05, theme.navy, theme.navy, 90)
	curveSeamRight(slide, emuIn(-1.1), 0, emuIn(8.5), deckSlideHeight, 1.05, theme.accent, 6)
	if kicker != "" {
		deckText(slide, emuIn(0.55), emuIn(2.2), emuIn(6.4), emuIn(0.3), kicker, 14, true, textOn(theme.gold, theme.navy, theme), ppt.HorizontalLeft)
	}
	deckText(slide, emuIn(0.55), emuIn(2.65), emuIn(6.4), emuIn(2.2), title, coverTitlePointSize(title, 36, 6.4, 2.2), true, textOn(theme.white, theme.navy, theme), ppt.HorizontalLeft)
	deckText(slide, emuIn(7.8), emuIn(2.9), emuIn(4.8), emuIn(1.6), subtitle, 18, false, textOn(theme.ink, theme.paper, theme), ppt.HorizontalLeft)
	// A dotted scale marks the empty lower margin.
	softDotRow(slide, emuIn(7.8), emuIn(5.55), emuIn(0.09), emuIn(0.15), 6, blend(theme.slate, theme.paper, 0.55))
	paintPageMark(slide, page, total, textOn(theme.mute, theme.paper, theme))
}

func placeCoverTitle(slide *ppt.Slide, x, y, w, h float64, title string, base int, color ppt.Color, align ppt.HorizontalAlignment) (size int, nextY float64) {
	title = sanitizeXMLText(strings.TrimSpace(title))
	if title == "" {
		return base, y
	}
	size = coverTitlePointSize(title, base, w, h)
	deckText(slide, emuIn(x), emuIn(y), emuIn(w), emuIn(h), title, size, true, color, align)
	nextY = y + float64(coverTitleLines(title, size, w))*float64(size)/72*1.35 + 0.14
	if nextY > y+h+0.08 {
		nextY = y + h + 0.08
	}
	if nextY > 6.05 {
		nextY = 6.05
	}
	return size, nextY
}

// boxAfterHeader is the body region under a header. A tall kicker cannot push
// the top past the footer, which would make card height negative.
func boxAfterHeader(left, top, right, bottom float64) contentBox {
	if bottom-top < 1.2 {
		top = bottom - 1.2
	}
	return contentBox{
		x: emuIn(left),
		y: emuIn(top),
		w: deckSlideWidth - emuIn(left+right),
		h: emuIn(bottom - top),
	}
}

func cardSurfaceColor(theme deckTheme) ppt.Color {
	if theme.card == theme.paper {
		return blend(theme.ink, theme.paper, 0.95)
	}
	return theme.card
}

func motifStepColor(theme deckTheme, i, total int) ppt.Color {
	switch theme.motif {
	case motifDefense:
		if total > 1 && i == total-1 {
			return theme.accent
		}
		return theme.navy
	case motifOfficial:
		if i%2 == 1 {
			return theme.gold
		}
		return theme.accent
	case motifConsulting:
		if total > 1 && i == total-1 {
			return theme.accent
		}
		return theme.navy
	default:
		ladder := []ppt.Color{theme.accent, theme.navy2, theme.gold, theme.navy}
		if i < 0 {
			i = 0
		}
		return ladder[i%len(ladder)]
	}
}

func buildOutlineCards(slide *ppt.Slide, theme deckTheme, box contentBox, texts []string) {
	cols, rows, cardW, cardH, y0, gap := cardGrid(box, len(texts))
	chips := []ppt.Color{theme.accent, theme.gold, theme.navy2, theme.navy}
	for i, text := range texts {
		x, y := cardOrigin(box, cols, cardW, cardH, gap, y0, i)
		rect(slide, x+emuIn(0.05), y+emuIn(0.05), cardW, cardH, blend(theme.ink, theme.paper, 0.65))
		rect(slide, x, y, cardW, cardH, theme.card)
		strokeFrame(slide, x, y, cardW, cardH, emuIn(0.022), theme.ink)
		chip := chips[i%len(chips)]
		oval(slide, x+cardW-emuIn(0.46), y+emuIn(0.14), emuIn(0.28), emuIn(0.28), chip)
		ringWide(slide, x+cardW-emuIn(0.46), y+emuIn(0.14), emuIn(0.28), emuIn(0.28), theme.ink)
		paintCardText(slide, theme, theme.card, x, y, cardW, cardH, i, text, rows)
	}
}

func buildSketchCards(slide *ppt.Slide, theme deckTheme, box contentBox, texts []string) {
	cols, rows, cardW, cardH, y0, gap := cardGrid(box, len(texts))
	fills := []ppt.Color{theme.accent, theme.gold, blend(theme.navy2, theme.white, 0.35)}
	for i, text := range texts {
		x, y := cardOrigin(box, cols, cardW, cardH, gap, y0, i)
		bg := theme.card
		softRect(slide, x, y, cardW, cardH, bg, softRadiusCard)
		softFrame(slide, x, y, cardW, cardH, emuIn(0.02), theme.ink, softRadiusCard)
		oval(slide, x+emuIn(0.58), y+emuIn(0.16), emuIn(0.24), emuIn(0.24), fills[i%len(fills)])
		pill(slide, x+emuIn(0.90), y+emuIn(0.26), emuIn(1.1), emuIn(0.032), theme.ink)
		if i%cols < cols-1 && i+1 < len(texts) && gap >= emuIn(0.08) {
			softLinkDots(slide, x+cardW, y+cardH/2, gap, theme.ink)
		}
		paintCardText(slide, theme, bg, x, y, cardW, cardH, i, text, rows)
	}
}

func buildBoardCards(slide *ppt.Slide, theme deckTheme, box contentBox, texts []string) {
	cols, rows, cardW, cardH, y0, gap := cardGrid(box, len(texts))
	strokes := []ppt.Color{theme.accent, theme.navy2, theme.gold}
	for i, text := range texts {
		x, y := cardOrigin(box, cols, cardW, cardH, gap, y0, i)
		fill := noteFill(theme, i)
		stroke := strokes[i%len(strokes)]
		softRect(slide, x, y, cardW, cardH, fill, softRadiusCard*0.72)
		softFrame(slide, x, y, cardW, cardH, emuIn(0.035), stroke, softRadiusCard*0.72)
		pill(slide, x+emuIn(0.58), y+emuIn(0.26), emuIn(0.95), emuIn(0.045), stroke)
		if i%cols < cols-1 && i+1 < len(texts) && gap >= emuIn(0.08) {
			// A run of dots links two notes: a straight bar between two
			// boxes is the hardest joint on the page.
			softLinkDots(slide, x+cardW, y+cardH/2, gap, theme.ink)
		}
		paintCardText(slide, theme, fill, x, y, cardW, cardH, i, text, rows)
	}
}

func buildNoteCards(slide *ppt.Slide, theme deckTheme, box contentBox, texts []string) {
	cols, rows, cardW, cardH, y0, gap := cardGrid(box, len(texts))
	for i, text := range texts {
		x, y := cardOrigin(box, cols, cardW, cardH, gap, y0, i)
		fill := noteFill(theme, i)
		roundRect(slide, x, y, cardW, cardH, fill)
		pill(slide, x+cardW/2-emuIn(0.42), y-emuIn(0.05), emuIn(0.84), emuIn(0.16), blend(theme.gold, theme.white, 0.2))
		paintCardText(slide, theme, fill, x, y, cardW, cardH, i, text, rows)
	}
}

func buildRailCards(slide *ppt.Slide, theme deckTheme, box contentBox, texts []string) {
	cols, rows, cardW, cardH, y0, gap := cardGrid(box, len(texts))
	rails := []ppt.Color{theme.accent, theme.navy, theme.gold, theme.navy2}
	for i, text := range texts {
		x, y := cardOrigin(box, cols, cardW, cardH, gap, y0, i)
		rail := rails[i%len(rails)]
		bg := modernCard(slide, theme, x, y, cardW, cardH, rail, false)
		// The rail floats inside the card as a capsule: a bar flush with the
		// edge would overhang the card's rounded corner.
		pill(slide, x+emuIn(0.17), y+emuIn(0.24), emuIn(0.085), cardH-emuIn(0.48), rail)
		paintCardText(slide, theme, bg, x+emuIn(0.34), y, cardW-emuIn(0.38), cardH, i, text, rows)
	}
}

func buildDashboardCards(slide *ppt.Slide, theme deckTheme, box contentBox, texts []string) {
	cols, rows, cardW, cardH, y0, gap := cardGrid(box, len(texts))
	caps := []ppt.Color{theme.accent, theme.gold, theme.navy2, theme.navy}
	ratios := []float64{0.68, 0.52, 0.82, 0.60, 0.74, 0.45}
	for i, text := range texts {
		x, y := cardOrigin(box, cols, cardW, cardH, gap, y0, i)
		cap := caps[i%len(caps)]
		bg := modernCard(slide, theme, x, y, cardW, cardH, cap, true)
		oval(slide, x+cardW-emuIn(0.32), y+emuIn(0.18), emuIn(0.14), emuIn(0.14), cap)
		textH := cardH
		if cardH >= emuIn(1.5) {
			barW := cardW - emuIn(0.36)
			barY := y + cardH - emuIn(0.14)
			pill(slide, x+emuIn(0.18), barY, barW, emuIn(0.045), blend(cap, bg, 0.80))
			pill(slide, x+emuIn(0.18), barY, int64(float64(barW)*ratios[i%len(ratios)]), emuIn(0.045), cap)
			textH = cardH - emuIn(0.12)
		}
		paintCardText(slide, theme, bg, x, y, cardW, textH, i, text, rows)
	}
}

func buildDefenseCards(slide *ppt.Slide, theme deckTheme, box contentBox, texts []string) {
	cols, rows, cardW, cardH, y0, gap := cardGrid(box, len(texts))
	for i, text := range texts {
		x, y := cardOrigin(box, cols, cardW, cardH, gap, y0, i)
		cap := theme.navy
		if len(texts) > 1 && i == len(texts)-1 {
			cap = theme.accent
		}
		bg := modernCard(slide, theme, x, y, cardW, cardH, cap, true)
		// A cap running along the card's top edge would overhang the rounded
		// corners, so the accent becomes a chip inside the card.
		cardChip(slide, x+cardW-emuIn(0.34), y+emuIn(0.16), cap)
		paintCardText(slide, theme, bg, x, y, cardW, cardH, i, text, rows)
	}
}

func buildOfficialCards(slide *ppt.Slide, theme deckTheme, box contentBox, texts []string) {
	cols, rows, cardW, cardH, y0, gap := cardGrid(box, len(texts))
	for i, text := range texts {
		x, y := cardOrigin(box, cols, cardW, cardH, gap, y0, i)
		softRect(slide, x, y, cardW, cardH, theme.card, softRadiusCard)
		softFrame(slide, x, y, cardW, cardH, emuIn(0.015), blend(theme.gold, theme.card, 0.35), softRadiusCard)
		// The red band and gold hairline that ran along the card's top edge
		// would overhang its rounded corners. A red seal bar and a gold dot
		// inside the card keep the same hierarchy without the hard cut.
		pill(slide, x+cardW-emuIn(1.30), y+emuIn(0.20), emuIn(0.78), emuIn(0.055), theme.accent)
		cardChip(slide, x+cardW-emuIn(0.34), y+emuIn(0.16), theme.gold)
		paintCardText(slide, theme, theme.card, x, y, cardW, cardH, i, text, rows)
	}
}

func buildLessonCards(slide *ppt.Slide, theme deckTheme, box contentBox, texts []string) {
	cols, rows, cardW, cardH, y0, gap := cardGrid(box, len(texts))
	steps := []ppt.Color{theme.accent, theme.gold, theme.navy2}
	for i, text := range texts {
		x, y := cardOrigin(box, cols, cardW, cardH, gap, y0, i)
		step := steps[i%len(steps)]
		bg := modernCard(slide, theme, x, y, cardW, cardH, step, true)
		oval(slide, x+emuIn(0.58), y+emuIn(0.16), emuIn(0.24), emuIn(0.24), step)
		pill(slide, x+emuIn(0.90), y+emuIn(0.26), emuIn(1.1), emuIn(0.045), step)
		paintCardText(slide, theme, bg, x, y, cardW, cardH, i, text, rows)
	}
}

func buildFilledCards(slide *ppt.Slide, theme deckTheme, box contentBox, texts []string) {
	cols, rows, cardW, cardH, y0, gap := cardGrid(box, len(texts))
	stripes := []ppt.Color{theme.accent, theme.navy2, theme.gold, theme.navy}
	for i, text := range texts {
		x, y := cardOrigin(box, cols, cardW, cardH, gap, y0, i)
		stripe := stripes[i%len(stripes)]
		bg := modernCard(slide, theme, x, y, cardW, cardH, stripe, false)
		// The chip sits top-right: top-left is the index number paintCardText
		// draws at the same offset.
		cardChip(slide, x+cardW-emuIn(0.34), y+emuIn(0.16), stripe)
		paintCardText(slide, theme, bg, x, y, cardW, cardH, i, text, rows)
	}
}

func cardGrid(box contentBox, n int) (cols, rows int, cardW, cardH, y0, gap int64) {
	cols, rows = gridSpec(n, 3)
	if n == 4 {
		cols, rows = 2, 2
	}
	maxH := emuIn(2.60)
	if rows > 1 {
		maxH = emuIn(1.90)
	}
	cardW, gap = fitSpan(box.w, int64(cols), emuIn(0.16), 0)
	var vGap int64
	cardH, vGap = fitSpan(box.h, int64(rows), emuIn(0.16), maxH)
	if vGap < gap {
		gap = vGap
	}
	stack := cardH*int64(rows) + gap*int64(rows-1)
	y0 = box.y
	if stack < box.h {
		y0 = box.y + (box.h-stack)/2
	}
	return cols, rows, cardW, cardH, y0, gap
}

// fitSpan splits span into count items separated by gap, without growing past
// span. maxItem caps one item; zero means no cap. A short region shrinks the
// gap instead of pushing the last item out of the box.
func fitSpan(span, count, gap, maxItem int64) (item, usedGap int64) {
	if count < 1 {
		count = 1
	}
	if span < count {
		span = count
	}
	usedGap = gap
	if usedGap < 0 {
		usedGap = 0
	}
	if count > 1 && span <= usedGap*(count-1) {
		usedGap = 0
	}
	item = (span - usedGap*(count-1)) / count
	if item < 1 {
		item = 1
	}
	if maxItem > 0 && item > maxItem {
		item = maxItem
	}
	return item, usedGap
}

// remain is the leftover height inside a box after start, minus a bottom pad.
func remain(start, boxTop, boxH, pad int64) int64 {
	end := boxTop + boxH - pad
	if end <= start {
		return 0
	}
	return end - start
}

func cardOrigin(box contentBox, cols int, cardW, cardH, gap, y0 int64, i int) (x, y int64) {
	col := i % cols
	row := i / cols
	return box.x + int64(col)*(cardW+gap), y0 + int64(row)*(cardH+gap)
}

func paintCardText(slide *ppt.Slide, theme deckTheme, bg ppt.Color, x, y, cardW, cardH int64, index int, text string, rows int) {
	titleSize, bodySize := 18, 16
	if rows > 1 {
		titleSize, bodySize = 16, 15
	}
	textY := y + emuIn(0.46)
	deckText(slide, x+emuIn(0.18), y+emuIn(0.16), cardW-emuIn(0.36), emuIn(0.28), fmt.Sprintf("%02d", index+1), 12, true, readableAccent(theme, bg), ppt.HorizontalLeft)
	head, body := splitCardLine(text)
	if head != "" {
		deckText(slide, x+emuIn(0.18), textY, cardW-emuIn(0.36), emuIn(0.42), head, titleSize, true, textOn(theme.navy, bg, theme), ppt.HorizontalLeft)
		bodyTop := textY + emuIn(0.46)
		deckText(slide, x+emuIn(0.18), bodyTop, cardW-emuIn(0.36), remain(bodyTop, y, cardH, emuIn(0.1)), body, bodySize, false, textOn(theme.slate, bg, theme), ppt.HorizontalLeft)
		return
	}
	deckText(slide, x+emuIn(0.18), textY, cardW-emuIn(0.36), remain(textY, y, cardH, emuIn(0.1)), text, bodySize+1, false, textOn(theme.ink, bg, theme), ppt.HorizontalLeft)
}

func paintBulletRowChrome(slide *ppt.Slide, theme deckTheme, x, y, w, h int64, i int) (bg ppt.Color, padLeft int64) {
	stepColor := motifStepColor(theme, i, 6)
	switch theme.motif {
	case motifInk, motifConsulting:
		// Open points live on the paper: a hairline under the row and a
		// short accent mark, both with softened ends.
		// The row rule bows like the page's own footer rule: a dead-straight
		// hairline across the column reads as a table boundary.
		softCurveRule(slide, x, y+h-emuIn(0.014), w, openPointRule(theme), 0.09, 1)
		pill(slide, x, y+emuIn(0.12), emuIn(0.045), h-emuIn(0.24), stepColor)
		return theme.paper, emuIn(0.18)
	case motifSketch:
		softRect(slide, x, y, w, h, theme.card, softRadiusCard)
		softFrame(slide, x, y, w, h, emuIn(0.018), theme.ink, softRadiusCard)
		pill(slide, x+emuIn(0.14), y+emuIn(0.22), emuIn(0.075), h-emuIn(0.44), stepColor)
		return theme.card, emuIn(0.30)
	case motifPoster:
		// The retro poster is flat by design: its hard cut-out edges are
		// the identity, so only its chips soften.
		rect(slide, x+emuIn(0.04), y+emuIn(0.04), w, h, blend(theme.ink, theme.paper, 0.65))
		rect(slide, x, y, w, h, theme.card)
		strokeFrame(slide, x, y, w, h, emuIn(0.02), theme.ink)
		// The colour mark is a capsule held clear of the card's edges.
		pill(slide, x+emuIn(0.14), y+emuIn(0.22), emuIn(0.115), h-emuIn(0.44), stepColor)
		return theme.card, emuIn(0.32)
	case motifBoard:
		fill := noteFill(theme, i)
		softRect(slide, x, y, w, h, fill, softRadiusCard*0.72)
		softFrame(slide, x, y, w, h, emuIn(0.028), stepColor, softRadiusCard*0.72)
		return fill, emuIn(0.22)
	case motifCraft:
		fill := noteFill(theme, i)
		roundRect(slide, x, y, w, h, fill)
		pill(slide, x+emuIn(0.12), y+emuIn(0.12), emuIn(0.06), h-emuIn(0.24), theme.gold)
		return fill, emuIn(0.28)
	case motifSplit:
		bg = cardSurfaceColor(theme)
		softRect(slide, x, y, w, h, bg, softRadiusCard)
		softFrame(slide, x, y, w, h, emuIn(0.008), blend(theme.slate, bg, 0.82), softRadiusCard)
		pill(slide, x+emuIn(0.20), y+emuIn(0.18), emuIn(0.075), h-emuIn(0.36), stepColor)
		return bg, emuIn(0.34)
	case motifOfficial:
		softRect(slide, x, y, w, h, theme.card, softRadiusCard)
		softFrame(slide, x, y, w, h, emuIn(0.012), blend(theme.gold, theme.card, 0.35), softRadiusCard)
		pill(slide, x+emuIn(0.20), y+emuIn(0.18), emuIn(0.07), h-emuIn(0.36), theme.accent)
		return theme.card, emuIn(0.34)
	default:
		bg = cardSurfaceColor(theme)
		roundRect(slide, x, y, w, h, bg)
		softFrame(slide, x, y, w, h, emuIn(0.008), blend(theme.slate, bg, 0.82), softRadiusCard)
		pill(slide, x+emuIn(0.20), y+emuIn(0.18), emuIn(0.075), h-emuIn(0.36), stepColor)
		return bg, emuIn(0.34)
	}
}
func paintQuoteFrame(slide *ppt.Slide, theme deckTheme, box contentBox, markY, frameH int64) (bg ppt.Color, padX int64) {
	frameY := markY - emuIn(0.12)
	if frameY < box.y {
		frameY = box.y
	}
	if frameY+frameH > box.y+box.h {
		frameH = box.y + box.h - frameY
	}
	switch theme.motif {
	case motifConsulting, motifInk:
		softAccent(slide, box.x, frameY, emuIn(1.8), theme.accent)
		softCurveRule(slide, box.x, frameY+frameH, box.w, openPointRule(theme), 0.09, 1)
		return theme.paper, 0
	case motifPoster:
		rect(slide, box.x+emuIn(0.05), frameY+emuIn(0.05), box.w, frameH, blend(theme.ink, theme.paper, 0.65))
		rect(slide, box.x, frameY, box.w, frameH, theme.card)
		strokeFrame(slide, box.x, frameY, box.w, frameH, emuIn(0.024), theme.ink)
		// The colour mark is a capsule held clear of the frame's edges.
		pill(slide, box.x+emuIn(0.14), frameY+emuIn(0.22), emuIn(0.115), frameH-emuIn(0.44), theme.accent)
		return theme.card, emuIn(0.32)
	case motifBoard:
		softRect(slide, box.x, frameY, box.w, frameH, theme.card, softRadiusCard*0.72)
		softFrame(slide, box.x, frameY, box.w, frameH, emuIn(0.035), theme.accent, softRadiusCard*0.72)
		return theme.card, emuIn(0.28)
	case motifCraft:
		roundRect(slide, box.x, frameY, box.w, frameH, theme.card)
		pill(slide, box.x+box.w/2-emuIn(0.55), frameY-emuIn(0.06), emuIn(1.1), emuIn(0.18), blend(theme.gold, theme.white, 0.2))
		return theme.card, emuIn(0.28)
	case motifOfficial:
		softRect(slide, box.x, frameY, box.w, frameH, theme.card, softRadiusCard)
		softFrame(slide, box.x, frameY, box.w, frameH, emuIn(0.018), theme.gold, softRadiusCard)
		pill(slide, box.x+emuIn(0.22), frameY+emuIn(0.18), emuIn(0.07), frameH-emuIn(0.36), theme.accent)
		return theme.card, emuIn(0.36)
	default:
		bg = modernCard(slide, theme, box.x, frameY, box.w, frameH, theme.accent, true)
		pill(slide, box.x+emuIn(0.22), frameY+emuIn(0.18), emuIn(0.08), frameH-emuIn(0.36), theme.accent)
		fadeRule(slide, box.x+box.w-emuIn(1.5), frameY+emuIn(0.14), emuIn(1.2), 3, blend(theme.accent, bg, 0.4), bg)
		return bg, emuIn(0.38)
	}
}
func paintAgendaRow(slide *ppt.Slide, theme deckTheme, x, y, w, rowH, numY, chipH int64, i, total int) (rowBg, chipColor ppt.Color) {
	chipColor = motifStepColor(theme, i, total)
	switch theme.motif {
	case motifPoster:
		rowBg = theme.card
		rect(slide, x+emuIn(0.04), y+emuIn(0.04), w, rowH, blend(theme.ink, theme.paper, 0.65))
		rect(slide, x, y, w, rowH, rowBg)
		strokeFrame(slide, x, y, w, rowH, emuIn(0.02), theme.ink)
		roundRectPill(slide, x+emuIn(0.16), numY, emuIn(0.72), chipH, chipColor)
		return rowBg, chipColor
	case motifBoard:
		rowBg = noteFill(theme, i)
		softRect(slide, x, y, w, rowH, rowBg, softRadiusCard*0.72)
		softFrame(slide, x, y, w, rowH, emuIn(0.028), chipColor, softRadiusCard*0.72)
		roundRectPill(slide, x+emuIn(0.16), numY, emuIn(0.72), chipH, chipColor)
		return rowBg, chipColor
	case motifCraft:
		rowBg = noteFill(theme, i)
		roundRect(slide, x, y, w, rowH, rowBg)
		roundRectPill(slide, x+emuIn(0.16), numY, emuIn(0.72), chipH, theme.accent)
		return rowBg, theme.accent
	case motifLesson:
		rowBg = theme.card
		softRect(slide, x, y, w, rowH, rowBg, softRadiusCard)
		softFrame(slide, x, y, w, rowH, emuIn(0.012), blend(theme.navy, rowBg, 0.80), softRadiusCard)
		roundRectPill(slide, x+emuIn(0.16), numY, emuIn(0.72), chipH, theme.accent)
		return rowBg, theme.accent
	case motifOfficial:
		rowBg = theme.card
		softRect(slide, x, y, w, rowH, rowBg, softRadiusCard)
		softFrame(slide, x, y, w, rowH, emuIn(0.014), blend(theme.gold, rowBg, 0.35), softRadiusCard)
		roundRectPill(slide, x+emuIn(0.16), numY, emuIn(0.72), chipH, theme.accent)
		return rowBg, theme.accent
	case motifSplit:
		rowBg = cardSurfaceColor(theme)
		softRect(slide, x, y, w, rowH, rowBg, softRadiusCard)
		softFrame(slide, x, y, w, rowH, emuIn(0.008), blend(theme.slate, rowBg, 0.82), softRadiusCard)
		roundRectPill(slide, x+emuIn(0.16), numY, emuIn(0.72), chipH, theme.accent)
		return rowBg, theme.accent
	default:
		rowBg = cardSurfaceColor(theme)
		roundRect(slide, x, y, w, rowH, rowBg)
		softFrame(slide, x, y, w, rowH, emuIn(0.008), blend(theme.slate, rowBg, 0.82), softRadiusCard)
		roundRectPill(slide, x+emuIn(0.16), numY, emuIn(0.72), chipH, theme.accent)
		return rowBg, theme.accent
	}
}
func paintKPICardFrame(slide *ppt.Slide, theme deckTheme, x, y, w, h int64, i, total int) (bg, accent ppt.Color) {
	accent = motifStepColor(theme, i, total)
	switch theme.motif {
	case motifPoster:
		bg = theme.card
		rect(slide, x+emuIn(0.05), y+emuIn(0.05), w, h, blend(theme.ink, theme.paper, 0.65))
		rect(slide, x, y, w, h, bg)
		rect(slide, x, y, w, emuIn(0.08), accent)
		strokeFrame(slide, x, y, w, h, emuIn(0.022), theme.ink)
		return bg, accent
	case motifSketch:
		bg = theme.card
		softRect(slide, x, y, w, h, bg, softRadiusCard)
		softFrame(slide, x, y, w, h, emuIn(0.02), theme.ink, softRadiusCard)
		pill(slide, x+emuIn(0.22), y+emuIn(0.16), emuIn(0.95), emuIn(0.055), accent)
		return bg, accent
	case motifBoard:
		bg = noteFill(theme, i)
		softRect(slide, x, y, w, h, bg, softRadiusCard*0.72)
		softFrame(slide, x, y, w, h, emuIn(0.032), accent, softRadiusCard*0.72)
		return bg, accent
	case motifCraft:
		bg = noteFill(theme, i)
		roundRect(slide, x, y, w, h, bg)
		pill(slide, x+w/2-emuIn(0.38), y-emuIn(0.05), emuIn(0.76), emuIn(0.15), blend(theme.gold, theme.white, 0.2))
		return bg, accent
	case motifInk, motifConsulting:
		bg = cardSurfaceColor(theme)
		// Both rules bow: the open field wants drawn lines, not ruled ones.
		softCurveRule(slide, x, y, w, accent, 0.07, 1)
		softCurveRule(slide, x, y+h-emuIn(0.015), w, openPointRule(theme), 0.07, 1)
		return bg, accent
	case motifSplit:
		bg = cardSurfaceColor(theme)
		softRect(slide, x, y, w, h, bg, softRadiusCard)
		softFrame(slide, x, y, w, h, emuIn(0.008), blend(theme.slate, bg, 0.82), softRadiusCard)
		pill(slide, x+w-emuIn(1.02), y+emuIn(0.20), emuIn(0.78), emuIn(0.055), accent)
		return bg, accent
	case motifOfficial:
		bg = theme.card
		softRect(slide, x, y, w, h, bg, softRadiusCard)
		softFrame(slide, x, y, w, h, emuIn(0.015), blend(theme.gold, bg, 0.35), softRadiusCard)
		pill(slide, x+w-emuIn(1.20), y+emuIn(0.20), emuIn(0.78), emuIn(0.055), theme.accent)
		cardChip(slide, x+w-emuIn(0.34), y+emuIn(0.16), theme.gold)
		return bg, theme.accent
	case motifDashboard:
		bg = theme.card
		softRect(slide, x, y, w, h, bg, softRadiusCard)
		softFrame(slide, x, y, w, h, emuIn(0.012), blend(theme.slate, theme.paper, 0.75), softRadiusCard)
		pill(slide, x+w-emuIn(1.02), y+emuIn(0.20), emuIn(0.78), emuIn(0.055), accent)
		if h >= emuIn(1.5) {
			barW := w - emuIn(0.44)
			barY := y + h - emuIn(0.20)
			pill(slide, x+emuIn(0.22), barY, barW, emuIn(0.055), blend(accent, bg, 0.80))
			pill(slide, x+emuIn(0.22), barY, barW*int64(60+(i*13)%32)/100, emuIn(0.055), accent)
		}
		return bg, accent
	default:
		bg = modernCard(slide, theme, x, y, w, h, accent, true)
		pill(slide, x+w-emuIn(1.02), y+emuIn(0.20), emuIn(0.78), emuIn(0.055), accent)
		return bg, accent
	}
}
func paintTimelineNode(slide *ppt.Slide, theme deckTheme, x, y, d int64, color ppt.Color, i int) {
	badgeW := emuIn(0.68)
	badgeX := x - (badgeW-d)/2
	switch theme.motif {
	case motifPoster:
		roundRectPill(slide, badgeX, y, badgeW, d, color)
		ringWide(slide, badgeX, y, badgeW, d, theme.ink)
	case motifBoard:
		roundRectPill(slide, badgeX, y, badgeW, d, theme.card)
		ringWide(slide, badgeX, y, badgeW, d, color)
		color = theme.card
	case motifConsulting, motifInk:
		roundRectPill(slide, badgeX, y, badgeW, d, theme.paper)
		ringWide(slide, badgeX, y, badgeW, d, openPointRule(theme))
		deckText(slide, badgeX, y+(d-emuIn(0.28))/2, badgeW, emuIn(0.28), fmt.Sprintf("%02d", i+1), 12, true, readableAccent(theme, theme.paper), ppt.HorizontalCenter)
		return
	case motifOfficial, motifReport, motifSplit:
		roundRectPill(slide, badgeX, y, badgeW, d, color)
	default:
		roundRectPill(slide, badgeX, y, badgeW, d, color)
	}
	numColor := bestContrast(color, theme.navy, theme.ink, theme.white)
	deckText(slide, badgeX, y+(d-emuIn(0.28))/2, badgeW, emuIn(0.28), fmt.Sprintf("%02d", i+1), 12, true, numColor, ppt.HorizontalCenter)
}
func paintTimelineCardFrame(slide *ppt.Slide, theme deckTheme, x, y, w, h int64, stepColor ppt.Color, i int) ppt.Color {
	switch theme.motif {
	case motifConsulting, motifInk:
		softCurveRule(slide, x, y, w, stepColor, 0.07, 1)
		softCurveRule(slide, x, y+h-emuIn(0.015), w, openPointRule(theme), 0.07, 1)
		return theme.paper
	case motifDashboard:
		softRect(slide, x, y, w, h, theme.card, softRadiusCard)
		softFrame(slide, x, y, w, h, emuIn(0.012), blend(theme.slate, theme.paper, 0.75), softRadiusCard)
		pill(slide, x+w-emuIn(1.02), y+emuIn(0.20), emuIn(0.78), emuIn(0.055), stepColor)
		return theme.card
	default:
		bg, _ := paintKPICardFrame(slide, theme, x, y, w, h, i, 6)
		return bg
	}
}
func paintComparisonCardFrame(slide *ppt.Slide, theme deckTheme, x, y, w, h int64, sideColor ppt.Color, col, i int) ppt.Color {
	switch theme.motif {
	case motifPoster:
		rect(slide, x+emuIn(0.04), y+emuIn(0.04), w, h, blend(theme.ink, theme.paper, 0.65))
		rect(slide, x, y, w, h, theme.card)
		rect(slide, x, y, w, emuIn(0.10), sideColor)
		strokeFrame(slide, x, y, w, h, emuIn(0.022), theme.ink)
		return theme.card
	case motifSketch:
		softRect(slide, x, y, w, h, theme.card, softRadiusCard)
		softFrame(slide, x, y, w, h, emuIn(0.02), theme.ink, softRadiusCard)
		pill(slide, x+emuIn(0.14), y+emuIn(0.22), emuIn(0.075), h-emuIn(0.44), sideColor)
		return theme.card
	case motifBoard:
		fill := noteFill(theme, col)
		softRect(slide, x, y, w, h, fill, softRadiusCard*0.72)
		softFrame(slide, x, y, w, h, emuIn(0.032), sideColor, softRadiusCard*0.72)
		return fill
	case motifCraft:
		fill := noteFill(theme, col)
		roundRect(slide, x, y, w, h, fill)
		pill(slide, x+emuIn(0.20), y+emuIn(0.18), emuIn(0.075), h-emuIn(0.36), sideColor)
		return fill
	case motifInk, motifConsulting:
		softCurveRule(slide, x, y, w, sideColor, 0.07, 1)
		softCurveRule(slide, x, y+h-emuIn(0.015), w, openPointRule(theme), 0.07, 1)
		return theme.paper
	default:
		bg := modernCard(slide, theme, x, y, w, h, sideColor, true)
		pill(slide, x+emuIn(0.22), y+emuIn(0.20), emuIn(0.08), h-emuIn(0.40), sideColor)
		return bg
	}
}
func noteFill(theme deckTheme, i int) ppt.Color {
	switch i % 3 {
	case 1:
		return blend(theme.gold, theme.white, 0.35)
	case 2:
		return blend(theme.accent, theme.white, 0.4)
	default:
		return theme.card
	}
}

func openPointRule(theme deckTheme) ppt.Color {
	switch theme.motif {
	case motifConsulting:
		return blend(theme.slate, theme.paper, 0.45)
	case motifSketch:
		return blend(theme.ink, theme.paper, 0.35)
	default:
		return blend(theme.ink, theme.paper, 0.25)
	}
}

// modernCard paints the shared light-theme card: a rounded field with a
// hairline edge and a soft drop shadow. useTint mixes a little of the accent
// into the fill so a group of cards reads as one system. Returns the fill so
// text colors stay readable.
func modernCard(slide *ppt.Slide, theme deckTheme, x, y, w, h int64, accent ppt.Color, useTint bool) ppt.Color {
	bg := theme.card
	if useTint {
		bg = blend(accent, theme.white, 0.94)
	}
	if slide == nil {
		return bg
	}
	sh := roundRect(slide, x, y, w, h, bg)
	shadow := ppt.NewShadow().SetVisible(true).SetDirection(90).SetDistance(5)
	shadow.BlurRadius = 12
	shadow.Color = ppt.NewColor("1A2233")
	shadow.Alpha = 9
	sh.SetShadow(shadow)
	softFrame(slide, x, y, w, h, emuIn(0.008), blend(theme.slate, bg, 0.8), softRadiusCard)
	return bg
}

// cardChip is the small rounded square some card families carry instead of a
// full-width color cap: a quiet color point that survives at any card size.
func cardChip(slide *ppt.Slide, x, y int64, color ppt.Color) {
	oval(slide, x, y, emuIn(0.16), emuIn(0.16), color)
}

func paintFinanceCover(slide *ppt.Slide, theme deckTheme, title, subtitle, kicker string, page, total int) {
	const panel = 5.1
	paintSolidBackground(slide, theme.paper)
	// The navy title field ends in a curve, and the gold seam follows it.
	gradSoftShape(slide, emuIn(-1.1), 0, emuIn(panel+1.1), deckSlideHeight, ppt.AutoShapeRoundedRect, 0.95, theme.navy, theme.navy2, 90)
	curveSeamRight(slide, emuIn(-1.1), 0, emuIn(panel+1.1), deckSlideHeight, 0.95, theme.gold, 3)
	ringWide(slide, emuIn(3.35), emuIn(5.55), emuIn(2.3), emuIn(2.3), blend(theme.white, theme.navy, 0.8))
	shapeBadge(slide, emuIn(4.3), emuIn(6.35), emuIn(0.22), ppt.AutoShapeDiamond, theme.gold)
	if kicker != "" {
		deckText(slide, emuIn(0.55), emuIn(0.85), emuIn(panel-1.0), emuIn(0.3), kicker, 13, true, textOn(theme.gold, theme.navy, theme), ppt.HorizontalLeft)
	}
	placeCoverTitle(slide, 0.55, 1.35, panel-1.0, 2.6, title, 40, textOn(theme.white, theme.navy, theme), ppt.HorizontalLeft)
	pill(slide, emuIn(0.55), emuIn(4.25), emuIn(1.5), emuIn(0.045), theme.gold)
	// The gold bar trails off into a dotted run rather than a dead stop.
	softDotRow(slide, emuIn(2.15), emuIn(4.215), emuIn(0.07), emuIn(0.11), 4, blend(theme.gold, theme.navy, 0.45))
	deckText(slide, emuIn(0.55), emuIn(4.5), emuIn(panel-1.0), emuIn(1.6), subtitle, 15, false, textOn(theme.onDarkMute, theme.navy, theme), ppt.HorizontalLeft)
	tickRow(slide, emuIn(0.55), emuIn(5.9), emuIn(0.2), emuIn(0.05), emuIn(0.07), 4, 1, theme.gold, theme.navy)
	// The data wall: a quiet field of bars that reads as reported numbers
	// without inventing any.
	wallX, wallY, wallW, wallH := panel+0.65, 1.35, 6.9, 4.6
	softRect(slide, emuIn(wallX), emuIn(wallY), emuIn(wallW), emuIn(wallH), theme.card, softRadiusPanel)
	softFrame(slide, emuIn(wallX), emuIn(wallY), emuIn(wallW), emuIn(wallH), emuIn(0.008), blend(theme.slate, theme.card, 0.8), softRadiusPanel)
	heights := []float64{1.5, 2.2, 1.8, 2.9, 2.4, 3.3, 2.7, 3.6}
	baseY := wallY + wallH - 0.45
	for i := 0; i < 4; i++ {
		y := baseY - 0.9 - float64(i)*0.75
		pill(slide, emuIn(wallX+0.5), emuIn(y), emuIn(wallW-1.0), emuIn(0.012), blend(theme.slate, theme.card, 0.85))
	}
	for i, h := range heights {
		x := wallX + 0.5 + float64(i)*0.8
		color := blend(theme.navy, theme.card, 0.25)
		if i%3 == 2 {
			color = theme.gold
		}
		pill(slide, emuIn(x), emuIn(baseY-h), emuIn(0.42), emuIn(h), color)
	}
	deckText(slide, emuIn(wallX), emuIn(6.45), emuIn(4), emuIn(0.3), pageMark(page, total), 12, false, textOn(theme.mute, theme.paper, theme), ppt.HorizontalLeft)
	// One quiet ring anchors the free corner beside the data wall.
	ring(slide, emuIn(11.30), emuIn(6.15), emuIn(1.05), blend(theme.gold, theme.paper, 0.78))
}
func paintFinanceChrome(slide *ppt.Slide, theme deckTheme, kicker, title, footer string, page, total int) contentBox {
	const left = 0.55
	gradRect(slide, 0, 0, emuIn(0.07), deckSlideHeight, theme.navy, theme.navy2, 90)
	rect(slide, 0, 0, emuIn(0.07), emuIn(0.55), theme.gold)
	shapeBadge(slide, deckSlideWidth-emuIn(0.62), emuIn(0.34), emuIn(0.2), ppt.AutoShapeDiamond, theme.gold)
	box := paintContentTitle(slide, theme, kicker, title, footer, page, total, left, theme.navy, true)
	ruleY := 1.02
	if kicker != "" {
		ruleY = 1.18
	}
	pill(slide, emuIn(left), emuIn(ruleY), emuIn(1.1), emuIn(0.03), theme.gold)
	pill(slide, emuIn(left+1.2), emuIn(ruleY+0.008), emuIn(0.35), emuIn(0.015), blend(theme.navy, theme.paper, 0.4))
	// The underline trails off into a dotted run.
	softDotRow(slide, emuIn(left+1.66), emuIn(ruleY-0.005), emuIn(0.07), emuIn(0.11), 3, blend(theme.navy, theme.paper, 0.45))
	softCurveRule(slide, emuIn(left), emuIn(6.98), deckSlideWidth-emuIn(left+0.45), blend(theme.slate, theme.paper, 0.8), 0.08, 1)
	return box
}

func paintFinanceSection(slide *ppt.Slide, theme deckTheme, title, subtitle, kicker string, page, total, sectionNo int) {
	paintSolidBackground(slide, theme.paper)
	rect(slide, 0, 0, emuIn(0.07), deckSlideHeight, theme.navy)
	rect(slide, 0, 0, emuIn(0.07), emuIn(0.55), theme.gold)
	titleX := 0.75
	if sectionNo > 0 {
		deckText(slide, emuIn(0.6), emuIn(1.7), emuIn(3.2), emuIn(2.1), fmt.Sprintf("%02d", sectionNo), 96, true, blend(theme.gold, theme.paper, 0.55), ppt.HorizontalLeft)
		titleX = 4.0
	}
	if kicker != "" {
		deckText(slide, emuIn(titleX), emuIn(2.15), emuIn(8.5), emuIn(0.3), kicker, 14, true, textOn(theme.navy, theme.paper, theme), ppt.HorizontalLeft)
	}
	deckText(slide, emuIn(titleX), emuIn(2.6), emuIn(8.8), emuIn(1.5), title, coverTitlePointSize(title, 38, 8.8, 1.5), true, textOn(theme.navy, theme.paper, theme), ppt.HorizontalLeft)
	pill(slide, emuIn(titleX), emuIn(4.25), emuIn(1.6), emuIn(0.04), theme.gold)
	// The gold bar trails off into a dotted run rather than a dead stop.
	softDotRow(slide, emuIn(titleX+1.7), emuIn(4.215), emuIn(0.07), emuIn(0.11), 4, blend(theme.gold, theme.paper, 0.35))
	deckText(slide, emuIn(titleX), emuIn(4.48), emuIn(8.8), emuIn(0.8), subtitle, 18, false, textOn(theme.slate, theme.paper, theme), ppt.HorizontalLeft)
	paintPageMark(slide, page, total, textOn(theme.mute, theme.paper, theme))
}

func buildFinanceCards(slide *ppt.Slide, theme deckTheme, box contentBox, texts []string) {
	cols, rows, cardW, cardH, y0, gap := cardGrid(box, len(texts))
	for i, text := range texts {
		x, y := cardOrigin(box, cols, cardW, cardH, gap, y0, i)
		bg := modernCard(slide, theme, x, y, cardW, cardH, theme.navy, false)
		// The rail floats inside the card as capsules: a bar flush with
		// the edge would overhang the card's rounded corner.
		pill(slide, x+emuIn(0.16), y+emuIn(0.26), emuIn(0.075), cardH-emuIn(0.52), theme.navy)
		pill(slide, x+emuIn(0.30), y+emuIn(0.26), emuIn(0.035), cardH-emuIn(0.52), theme.gold)
		cardChip(slide, x+cardW-emuIn(0.34), y+emuIn(0.16), theme.gold)
		paintCardText(slide, theme, bg, x+emuIn(0.22), y, cardW-emuIn(0.26), cardH, i, text, rows)
	}
}

func paintAuroraGlow(slide *ppt.Slide, theme deckTheme, cx, cy, d float64, strength float64, color ppt.Color) {
	oval(slide, emuIn(cx-d/2), emuIn(cy-d/2), emuIn(d), emuIn(d), blend(color, theme.navy, 1-strength))
}

func paintAuroraCover(slide *ppt.Slide, theme deckTheme, title, subtitle, kicker string, page, total int) {
	gradBg(slide, theme.navy, theme.navy2, 115)
	// Layered aurora glows + sweeping gradient block arc ribbons for depth.
	paintAuroraGlow(slide, theme, 10.6, 1.4, 6.4, 0.16, theme.accent)
	paintAuroraGlow(slide, theme, 11.4, 1.1, 3.4, 0.34, theme.accent)
	paintAuroraGlow(slide, theme, 1.2, 6.6, 4.6, 0.20, theme.gold)
	gradBlockArc(slide, emuIn(7.6), emuIn(-1.6), emuIn(7.2), emuIn(7.2), 100, 235, 11000, blend(theme.accent, theme.navy, 0.35), blend(theme.gold, theme.navy, 0.55), 135)
	gradBlockArc(slide, emuIn(8.8), emuIn(-0.4), emuIn(5.4), emuIn(5.4), 120, 270, 9000, blend(theme.gold, theme.navy, 0.42), blend(theme.accent, theme.navy, 0.65), 45)
	concentricRings(slide, emuIn(10.4), emuIn(5.2), emuIn(1.2), emuIn(0.68), 3, theme.accent, theme.navy)
	starPts := [][2]float64{{9.4, 0.7}, {10.9, 2.9}, {12.5, 1.9}, {8.6, 4.4}, {11.9, 4.9}}
	for i, pt := range starPts {
		d := 0.07 + float64(i%3)*0.035
		shapeBadge(slide, emuIn(pt[0]), emuIn(pt[1]), emuIn(d), ppt.AutoShapeStar4, blend(theme.accent, theme.navy, 0.45))
	}
	if kicker != "" {
		deckText(slide, emuIn(0.75), emuIn(0.55), emuIn(6), emuIn(0.3), kicker, 13, true, textOn(theme.accent, theme.navy, theme), ppt.HorizontalLeft)
	}
	placeCoverTitle(slide, 0.75, 1.35, 9.8, 2.9, title, 50, textOn(theme.onDark, theme.navy, theme), ppt.HorizontalLeft)
	pill(slide, emuIn(0.75), emuIn(4.6), emuIn(1.7), emuIn(0.05), theme.accent)
	softDotRow(slide, emuIn(2.55), emuIn(4.565), emuIn(0.07), emuIn(0.12), 4, blend(theme.accent, theme.navy, 0.5))
	deckText(slide, emuIn(0.75), emuIn(4.85), emuIn(9.8), emuIn(1.2), subtitle, 16, false, textOn(theme.onDarkMute, theme.navy, theme), ppt.HorizontalLeft)
	softDotRow(slide, emuIn(0.75), emuIn(6.31), emuIn(0.07), emuIn(0.12), 16, blend(theme.accent, theme.navy, 0.45))
	deckText(slide, emuIn(0.75), emuIn(6.85), emuIn(4), emuIn(0.3), pageMark(page, total), 12, false, textOn(theme.onDarkMute, theme.navy, theme), ppt.HorizontalLeft)
	oval(slide, emuIn(11.9), emuIn(6.1), emuIn(0.16), emuIn(0.16), theme.accent)
}
func paintAuroraChrome(slide *ppt.Slide, theme deckTheme, kicker, title, footer string, page, total int) contentBox {
	const left = 0.6
	// A three-stop top strip carries the aurora identity onto light pages.
	segW := int64(deckSlideWidth) / 3
	rect(slide, 0, 0, segW+emuIn(0.02), emuIn(0.055), theme.navy)
	rect(slide, segW, 0, segW+emuIn(0.02), emuIn(0.055), theme.accent)
	rect(slide, 2*segW, 0, deckSlideWidth-2*segW, emuIn(0.055), theme.gold)
	box := paintContentTitle(slide, theme, kicker, title, footer, page, total, left, theme.navy, true)
	ruleY := 1.02
	if kicker != "" {
		ruleY = 1.18
	}
	pill(slide, emuIn(left), emuIn(ruleY), emuIn(1.3), emuIn(0.035), theme.accent)
	pill(slide, emuIn(left+1.4), emuIn(ruleY+0.005), emuIn(0.4), emuIn(0.025), theme.gold)
	// The underline trails off into a dotted run: on a light page the last
	// marks read as a fading scale.
	softDotRow(slide, emuIn(left+1.9), emuIn(ruleY-0.005), emuIn(0.07), emuIn(0.11), 3, blend(theme.navy, theme.paper, 0.45))
	softCurveRule(slide, emuIn(left), emuIn(6.98), deckSlideWidth-emuIn(left+0.45), blend(theme.slate, theme.paper, 0.8), 0.08, 1)
	return box
}

func paintAuroraSection(slide *ppt.Slide, theme deckTheme, title, subtitle, kicker string, page, total, sectionNo int) {
	gradBg(slide, theme.navy, theme.navy2, 115)
	paintAuroraGlow(slide, theme, 12.0, 0.8, 5.2, 0.20, theme.accent)
	paintAuroraGlow(slide, theme, 0.8, 6.9, 3.8, 0.24, theme.gold)
	titleX := 0.75
	if sectionNo > 0 {
		deckText(slide, emuIn(0.7), emuIn(1.55), emuIn(3.4), emuIn(2.2), fmt.Sprintf("%02d", sectionNo), 96, true, blend(theme.accent, theme.navy, 0.45), ppt.HorizontalLeft)
		titleX = 4.1
	}
	if kicker != "" {
		deckText(slide, emuIn(titleX), emuIn(2.15), emuIn(8.5), emuIn(0.3), kicker, 14, true, textOn(theme.accent, theme.navy, theme), ppt.HorizontalLeft)
	}
	deckText(slide, emuIn(titleX), emuIn(2.6), emuIn(8.6), emuIn(1.5), title, coverTitlePointSize(title, 38, 8.6, 1.5), true, textOn(theme.onDark, theme.navy, theme), ppt.HorizontalLeft)
	pill(slide, emuIn(titleX), emuIn(4.25), emuIn(1.6), emuIn(0.045), theme.accent)
	// The bar trails off into a dotted run: on a dark field the last marks
	// read as stars rather than as a rule.
	softDotRow(slide, emuIn(titleX+1.7), emuIn(4.215), emuIn(0.07), emuIn(0.11), 4, blend(theme.accent, theme.navy, 0.5))
	deckText(slide, emuIn(titleX), emuIn(4.48), emuIn(8.6), emuIn(0.8), subtitle, 18, false, textOn(theme.onDarkMute, theme.navy, theme), ppt.HorizontalLeft)
	paintPageMark(slide, page, total, textOn(theme.onDarkMute, theme.navy, theme))
}

func buildAuroraCards(slide *ppt.Slide, theme deckTheme, box contentBox, texts []string) {
	cols, rows, cardW, cardH, y0, gap := cardGrid(box, len(texts))
	for i, text := range texts {
		x, y := cardOrigin(box, cols, cardW, cardH, gap, y0, i)
		bg := modernCard(slide, theme, x, y, cardW, cardH, theme.accent, true)
		oval(slide, x+cardW-emuIn(0.34), y+emuIn(0.16), emuIn(0.16), emuIn(0.16), theme.accent)
		paintCardText(slide, theme, bg, x, y, cardW, cardH, i, text, rows)
	}
}

// --- Decoration vocabulary --------------------------------------------------
//
// Shared marks the motifs compose with: dot grids, tick rows, split rules,
// fade rules, dashed lines, and small shape badges. Each is one or two
// primitives, so a page can carry several without turning noisy.

// dotGrid draws a cols×rows grid of small dots.
func dotGrid(slide *ppt.Slide, x, y, d, gapX, gapY int64, cols, rows int, color ppt.Color) {
	if slide == nil || cols < 1 || rows < 1 {
		return
	}
	for r := 0; r < rows; r++ {
		for c := 0; c < cols; c++ {
			oval(slide, x+int64(c)*gapX, y+int64(r)*gapY, d, d, color)
		}
	}
}

// tickRow draws n short bars; the first n0 carry the full color and the rest
// fade — a quiet "levels" mark under values and headings.
func tickRow(slide *ppt.Slide, x, y, w, h, gap int64, n, n0 int, color, bg ppt.Color) {
	if slide == nil || n < 1 {
		return
	}
	for i := 0; i < n; i++ {
		c := color
		if i >= n0 {
			c = blend(color, bg, 0.6)
		}
		pill(slide, x+int64(i)*(w+gap), y, w, h, c)
	}
}

// fadeRule draws a line as n segments, each paler than the last.
func fadeRule(slide *ppt.Slide, x, y, w int64, n int, color, bg ppt.Color) {
	if slide == nil || n < 1 || w <= 0 {
		return
	}
	segW := w / int64(n)
	for i := 0; i < n; i++ {
		pill(slide, x+int64(i)*segW, y, segW-emuIn(0.03), emuIn(0.03), blend(color, bg, float64(i)/float64(n)))
	}
}

// shapeBadge draws a small filled decorative shape (diamond, chevron, star...).
func shapeBadge(slide *ppt.Slide, x, y, d int64, shape ppt.AutoShapeType, color ppt.Color) {
	if slide == nil || d <= 0 {
		return
	}
	sh := slide.CreateAutoShape()
	sh.SetAutoShapeType(shape)
	sh.SetSolidFill(color)
	sh.SetBorder(ppt.NewBorder())
	sh.SetOffsetX(x)
	sh.SetOffsetY(y)
	sh.SetWidth(d)
	sh.SetHeight(d)
}

// dashedLine draws a horizontal line in the given style (solid, dash, dot),
// optionally with an arrow tail at the right end.
func dashedLine(slide *ppt.Slide, x1, y, x2 int64, color ppt.Color, widthPt int, style ppt.BorderStyle, arrow bool) {
	if slide == nil || x2 <= x1 {
		return
	}
	line := slide.CreateLineShape()
	line.SetOffsetX(x1)
	line.SetOffsetY(y)
	line.SetWidth(x2 - x1)
	line.SetHeight(0)
	line.SetLineColor(color)
	line.SetLineWidth(widthPt)
	if style != "" {
		line.SetLineStyle(style)
	}
	if arrow {
		line.SetTailEnd(&ppt.LineEnd{Type: ppt.ArrowTriangle})
	}
}

// --- Shaped graphic vocabulary ----------------------------------------------
//
// Motifs that need more than rects and rules compose these: arbitrary
// autoshapes on a rectangle, gradient fills, rings, angled slabs, and small
// star/diamond accents. The returned shape can still take a shadow, flip, or
// rotation after the call.

// shapeRect draws a filled autoshape on any rectangle — parallelograms,
// chevrons, wide triangles, rings that stretch. shapeBadge's fixed-square
// sibling for decor whose width and height differ.
func shapeRect(slide *ppt.Slide, x, y, w, h int64, shape ppt.AutoShapeType, color ppt.Color) *ppt.AutoShape {
	if slide == nil || w <= 0 || h <= 0 {
		return nil
	}
	sh := slide.CreateAutoShape()
	sh.SetAutoShapeType(shape)
	sh.SetSolidFill(color)
	sh.SetBorder(ppt.NewBorder())
	sh.SetOffsetX(x)
	sh.SetOffsetY(y)
	sh.SetWidth(w)
	sh.SetHeight(h)
	return sh
}

// gradRect is rect with a two-stop linear-gradient fill. angle is the OOXML
// gradient direction in degrees: 0 runs left→right, 90 top→bottom.
func gradRect(slide *ppt.Slide, x, y, w, h int64, c1, c2 ppt.Color, angle int) {
	gradShape(slide, x, y, w, h, ppt.AutoShapeRectangle, c1, c2, angle)
}

// gradShape is shapeRect with a two-stop gradient fill — soft panels and
// ribbons that read as lit surfaces rather than flat cutouts.
func gradShape(slide *ppt.Slide, x, y, w, h int64, shape ppt.AutoShapeType, c1, c2 ppt.Color, angle int) {
	if slide == nil || w <= 0 || h <= 0 {
		return
	}
	sh := slide.CreateAutoShape()
	sh.SetAutoShapeType(shape)
	sh.SetFill(ppt.NewFill().SetGradientLinear(c1, c2, angle))
	sh.SetBorder(ppt.NewBorder())
	sh.SetOffsetX(x)
	sh.SetOffsetY(y)
	sh.SetWidth(w)
	sh.SetHeight(h)
}

// gradBg paints the slide background as a two-stop gradient.
func gradBg(slide *ppt.Slide, c1, c2 ppt.Color, angle int) {
	if slide == nil {
		return
	}
	slide.SetBackground(ppt.NewFill().SetGradientLinear(c1, c2, angle))
}

// ring draws a hollow circle — the orbit motif's unit and a light accent for
// the professional covers. It is a stroked ellipse, not a donut preset: the
// rasterizer fills a donut's whole bounding box, so previews would show a
// solid square where PowerPoint shows the ring.
func ring(slide *ppt.Slide, x, y, d int64, color ppt.Color) {
	ringWide(slide, x, y, d, d, color)
}

// ringWide draws a ring that can stretch into an ellipse. The stroke width
// tracks the smaller axis so a badge ring stays hairline-light while a
// cover-scale ring keeps visible weight.
func ringWide(slide *ppt.Slide, x, y, w, h int64, color ppt.Color) {
	if slide == nil || w <= 0 || h <= 0 {
		return
	}
	sh := slide.CreateAutoShape()
	sh.SetAutoShapeType(ppt.AutoShapeEllipse)
	sh.SetFill(ppt.NewFill().SetNoFill())
	short := min(w, h)
	widthPt := int(float64(short)/float64(emuIn(1))*1.6 + 0.5)
	if widthPt < 1 {
		widthPt = 1
	} else if widthPt > 7 {
		widthPt = 7
	}
	sh.SetBorder(ppt.NewBorder().SetSolidFill(color).SetWidth(widthPt))
	sh.SetOffsetX(x)
	sh.SetOffsetY(y)
	sh.SetWidth(w)
	sh.SetHeight(h)
}

// para draws a parallelogram — the angled slab the peak motif builds ribbons
// from.
func para(slide *ppt.Slide, x, y, w, h int64, color ppt.Color) *ppt.AutoShape {
	return shapeRect(slide, x, y, w, h, ppt.AutoShapeParallelogram, color)
}

// chev draws a right-pointing chevron.
func chev(slide *ppt.Slide, x, y, w, h int64, color ppt.Color) {
	shapeRect(slide, x, y, w, h, ppt.AutoShapeChevron, color)
}

// tri draws an upright triangle.
func tri(slide *ppt.Slide, x, y, w, h int64, color ppt.Color) {
	shapeRect(slide, x, y, w, h, ppt.AutoShapeTriangle, color)
}

// chevRow draws n chevrons marching right, each paler than the last — a
// progress or momentum mark.
func chevRow(slide *ppt.Slide, x, y, w, h, gap int64, n int, color, bg ppt.Color) {
	for i := 0; i < n; i++ {
		chev(slide, x+int64(i)*(w+gap), y, w, h, blend(color, bg, float64(i)*0.22))
	}
}

// --- Edge: deep-rail executive composition ---------------------------------
// A lit sidebar column carries the chrome; the body sits on open paper.
// Professional decks that need gravity — board reports, steering decks.

func paintEdgeCover(slide *ppt.Slide, theme deckTheme, title, subtitle, kicker string, page, total int) {
	const panel = 4.0
	paintSolidBackground(slide, theme.paper)
	// The deep rail ends in a curve, so the column reads as a lit panel
	// folded into the page instead of a pasted rectangle.
	gradSoftShape(slide, emuIn(-1.0), 0, emuIn(panel+1.0), deckSlideHeight, ppt.AutoShapeRoundedRect, 0.85, theme.navy, theme.navy2, 115)
	curveSeamRight(slide, emuIn(-1.0), 0, emuIn(panel+1.0), deckSlideHeight, 0.85, theme.accent, 3)
	// Ghost rings and a star break the column's flatness.
	ring(slide, emuIn(0.62), emuIn(4.9), emuIn(2.6), blend(theme.white, theme.navy, 0.86))
	ring(slide, emuIn(1.15), emuIn(5.45), emuIn(1.5), blend(theme.accent, theme.navy, 0.55))
	shapeBadge(slide, emuIn(2.55), emuIn(5.85), emuIn(0.24), ppt.AutoShapeStar4, theme.gold)
	if kicker != "" {
		deckText(slide, emuIn(0.62), emuIn(0.55), emuIn(3.0), emuIn(0.75), kicker, 12, true, textOn(theme.gold, theme.navy, theme), ppt.HorizontalLeft)
	}
	_, subY := placeCoverTitle(slide, panel+0.55, 1.35, 8.2, 2.6, title, 42, textOn(theme.ink, theme.paper, theme), ppt.HorizontalLeft)
	fadeRule(slide, emuIn(panel+0.57), emuIn(subY-0.08), emuIn(3.4), 6, theme.accent, theme.paper)
	// The emphasis rule ends in a dotted run instead of a hard stop.
	softDotRow(slide, emuIn(panel+4.08), emuIn(subY-0.145), emuIn(0.09), emuIn(0.13), 3, blend(theme.accent, theme.paper, 0.5))
	deckText(slide, emuIn(panel+0.55), emuIn(subY+0.1), emuIn(8.1), emuIn(1.15), subtitle, 17, false, textOn(theme.slate, theme.paper, theme), ppt.HorizontalLeft)
	dotGrid(slide, emuIn(panel+0.6), emuIn(6.6), emuIn(0.05), emuIn(0.18), emuIn(0.15), 6, 2, blend(theme.slate, theme.paper, 0.72))
	// A pale wedge fills the far corner so the open paper carries one
	// drawn shape instead of nothing.
	softWedge(slide, emuIn(11.25), emuIn(5.35), emuIn(1.95), emuIn(1.5), 180, 300, blend(theme.accent, theme.paper, 0.88))
	paintPageMark(slide, page, total, textOn(theme.mute, theme.paper, theme))
}
func paintEdgeSection(slide *ppt.Slide, theme deckTheme, title, subtitle, kicker string, page, total, sectionNo int) {
	gradBg(slide, theme.navy, theme.navy2, 115)
	rect(slide, 0, 0, emuIn(0.18), deckSlideHeight, theme.accent)
	rect(slide, 0, 0, emuIn(0.18), emuIn(0.7), theme.gold)
	if sectionNo > 0 {
		deckText(slide, emuIn(0.75), emuIn(4.5), emuIn(4.2), emuIn(2.3), fmt.Sprintf("%02d", sectionNo), 110, true, blend(theme.white, theme.navy, 0.8), ppt.HorizontalLeft)
	}
	ringWide(slide, emuIn(10.3), emuIn(0.75), emuIn(3.4), emuIn(3.4), blend(theme.white, theme.navy, 0.88))
	ring(slide, emuIn(11.6), emuIn(2.05), emuIn(1.05), blend(theme.accent, theme.navy, 0.55))
	if kicker != "" {
		deckText(slide, emuIn(0.9), emuIn(1.85), emuIn(10.5), emuIn(0.32), kicker, 14, true, textOn(theme.gold, theme.navy, theme), ppt.HorizontalLeft)
	}
	deckText(slide, emuIn(0.9), emuIn(2.32), emuIn(10.8), emuIn(1.6), title, coverTitlePointSize(title, 42, 10.8, 1.6), true, textOn(theme.white, theme.navy, theme), ppt.HorizontalLeft)
	fadeRule(slide, emuIn(0.92), emuIn(4.15), emuIn(4.6), 7, theme.gold, theme.navy)
	// The emphasis rule ends in a dotted run instead of a hard stop.
	softDotRow(slide, emuIn(5.62), emuIn(4.115), emuIn(0.08), emuIn(0.12), 3, blend(theme.gold, theme.navy, 0.45))
	deckText(slide, emuIn(0.9), emuIn(4.42), emuIn(10.6), emuIn(0.9), subtitle, 18, false, textOn(theme.white, theme.navy, theme), ppt.HorizontalLeft)
	paintPageMark(slide, page, total, textOn(theme.white, theme.navy, theme))
}

func paintEdgeChrome(slide *ppt.Slide, theme deckTheme, kicker, title, footer string, page, total int) contentBox {
	gradRect(slide, 0, 0, emuIn(0.5), deckSlideHeight, theme.navy, theme.navy2, 90)
	rect(slide, 0, 0, emuIn(0.5), emuIn(0.5), theme.accent)
	rect(slide, 0, emuIn(0.5), emuIn(0.5), emuIn(0.06), theme.gold)
	ring(slide, deckSlideWidth-emuIn(0.98), emuIn(0.36), emuIn(0.44), blend(theme.accent, theme.paper, 0.55))
	shapeBadge(slide, deckSlideWidth-emuIn(1.08), emuIn(0.86), emuIn(0.12), ppt.AutoShapeStar4, theme.gold)
	softCurveRule(slide, emuIn(0.95), emuIn(6.96), deckSlideWidth-emuIn(1.35), blend(theme.slate, theme.paper, 0.78), 0.10, 1)
	return paintContentTitle(slide, theme, kicker, title, footer, page, total, 0.95, theme.accent, true)
}

func buildEdgeCards(slide *ppt.Slide, theme deckTheme, box contentBox, texts []string) {
	cols, rows, cardW, cardH, y0, gap := cardGrid(box, len(texts))
	rails := []ppt.Color{theme.accent, theme.navy, theme.gold, theme.navy2}
	for i, text := range texts {
		x, y := cardOrigin(box, cols, cardW, cardH, gap, y0, i)
		rail := rails[i%len(rails)]
		bg := modernCard(slide, theme, x, y, cardW, cardH, rail, false)
		// The rail floats inside the card as a capsule: a bar flush with
		// the edge would overhang the card's rounded corner.
		pill(slide, x+emuIn(0.16), y+emuIn(0.26), emuIn(0.085), cardH-emuIn(0.52), rail)
		shapeBadge(slide, x+cardW-emuIn(0.36), y+emuIn(0.16), emuIn(0.16), ppt.AutoShapeDiamond, blend(rail, bg, 0.3))
		paintCardText(slide, theme, bg, x+emuIn(0.14), y, cardW-emuIn(0.18), cardH, i, text, rows)
	}
}

// --- Peak: angled parallelogram ribbons ------------------------------------
// Diagonal slabs give the page momentum — growth plans, launches, sprints.

func paintPeakCover(slide *ppt.Slide, theme deckTheme, title, subtitle, kicker string, page, total int) {
	paintSolidBackground(slide, theme.paper)
	// Dynamic layered curved block arcs give true sprint/momentum motion
	// without harsh diagonal straight cuts.
	gradBlockArc(slide, emuIn(7.8), emuIn(3.1), emuIn(7.4), emuIn(7.4), 175, 295, 16000, blend(theme.accent, theme.paper, 0.65), blend(theme.gold, theme.paper, 0.85), 45)
	gradBlockArc(slide, emuIn(9.1), emuIn(4.0), emuIn(5.2), emuIn(5.2), 180, 285, 14000, blend(theme.navy2, theme.paper, 0.72), blend(theme.accent, theme.paper, 0.82), 120)
	softRect(slide, emuIn(-1.0), emuIn(2.05), emuIn(14.6), emuIn(2.55), blend(theme.card, theme.paper, 0.5), 0.72)
	gradSoftShape(slide, emuIn(-0.8), emuIn(1.85), emuIn(13.9), emuIn(2.35), ppt.AutoShapeRoundedRect, 0.68, theme.navy, theme.navy2, 0)
	gradSoftShape(slide, emuIn(-0.5), emuIn(4.28), emuIn(9.2), emuIn(0.34), ppt.AutoShapeRoundedRect, 0.17, theme.accent, blend(theme.gold, theme.paper, 0.25), 0)
	chevRow(slide, emuIn(10.6), emuIn(0.5), emuIn(0.55), emuIn(0.26), emuIn(0.16), 3, theme.accent, theme.paper)
	if kicker != "" {
		deckText(slide, emuIn(0.9), emuIn(0.55), emuIn(9.5), emuIn(0.32), kicker, 13, true, textOn(theme.navy2, theme.paper, theme), ppt.HorizontalLeft)
	}
	placeCoverTitle(slide, 2.05, 2.12, 10.2, 1.75, title, 40, textOn(theme.white, theme.navy, theme), ppt.HorizontalLeft)
	concentricRings(slide, emuIn(0.9), emuIn(3.0), emuIn(0.7), emuIn(0.45), 2, theme.white, theme.navy)
	deckText(slide, emuIn(1.15), emuIn(4.85), emuIn(10.6), emuIn(0.85), subtitle, 17, false, textOn(theme.slate, theme.paper, theme), ppt.HorizontalLeft)
	dotGrid(slide, emuIn(0.92), emuIn(6.6), emuIn(0.05), emuIn(0.17), emuIn(0.14), 5, 2, blend(theme.slate, theme.paper, 0.72))
	paintPageMark(slide, page, total, textOn(theme.mute, theme.paper, theme))
}

func paintPeakSection(slide *ppt.Slide, theme deckTheme, title, subtitle, kicker string, page, total, sectionNo int) {
	gradBg(slide, theme.navy, theme.navy2, 115)
	// Giant pale chevrons marching across the field set the section's beat.
	for i := 0; i < 3; i++ {
		chev(slide, emuIn(-0.4+float64(i)*3.4), emuIn(4.9), emuIn(3.0), emuIn(1.5), blend(theme.white, theme.navy, 0.9-float64(i)*0.06))
	}
	if sectionNo > 0 {
		deckText(slide, emuIn(10.2), emuIn(0.6), emuIn(2.9), emuIn(1.6), fmt.Sprintf("%02d", sectionNo), 88, true, blend(theme.accent, theme.navy, 0.35), ppt.HorizontalRight)
	}
	if kicker != "" {
		deckText(slide, emuIn(0.9), emuIn(1.9), emuIn(10.5), emuIn(0.32), kicker, 14, true, textOn(theme.gold, theme.navy, theme), ppt.HorizontalLeft)
	}
	deckText(slide, emuIn(0.9), emuIn(2.36), emuIn(10.8), emuIn(1.6), title, coverTitlePointSize(title, 42, 10.8, 1.6), true, textOn(theme.white, theme.navy, theme), ppt.HorizontalLeft)
	// The accent under the title is a capsule: the section page's one
	// slanted mark becomes a rounded bar.
	gradSoftShape(slide, emuIn(0.9), emuIn(4.18), emuIn(2.4), emuIn(0.12), ppt.AutoShapeRoundedRect, 0.06, theme.accent, theme.gold, 0)
	// The bar trails off into a dotted run rather than a dead stop.
	softDotRow(slide, emuIn(3.42), emuIn(4.145), emuIn(0.07), emuIn(0.11), 4, blend(theme.gold, theme.navy, 0.45))
	deckText(slide, emuIn(0.9), emuIn(4.5), emuIn(10.6), emuIn(0.9), subtitle, 18, false, textOn(theme.white, theme.navy, theme), ppt.HorizontalLeft)
	paintPageMark(slide, page, total, textOn(theme.white, theme.navy, theme))
}

func paintPeakChrome(slide *ppt.Slide, theme deckTheme, kicker, title, footer string, page, total int) contentBox {
	// The masthead tab is a rounded panel and its accent a pill: the
	// chrome no longer leans on a hard diagonal cut. The tab hangs off the
	// left edge — its rounded corners have to leave the page, or they bite
	// a notch out of the page edge.
	gradSoftShape(slide, -emuIn(0.32), 0, emuIn(0.94), emuIn(1.28), ppt.AutoShapeRoundedRect, 0.3, theme.navy, theme.navy2, 90)
	gradSoftShape(slide, emuIn(0.22), emuIn(0.20), emuIn(0.34), emuIn(0.70), ppt.AutoShapeRoundedRect, 0.16, theme.accent, blend(theme.accent, theme.navy, 0.35), 90)
	softRect(slide, deckSlideWidth-emuIn(1.3), deckSlideHeight-emuIn(0.5), emuIn(0.9), emuIn(0.3), blend(theme.card, theme.paper, 0.4), 0.15)
	pill(slide, deckSlideWidth-emuIn(0.75), deckSlideHeight-emuIn(0.62), emuIn(0.5), emuIn(0.3), theme.accent)
	return paintContentTitle(slide, theme, kicker, title, footer, page, total, 1.0, theme.accent, false)
}

func buildPeakCards(slide *ppt.Slide, theme deckTheme, box contentBox, texts []string) {
	cols, rows, cardW, cardH, y0, gap := cardGrid(box, len(texts))
	stripes := []ppt.Color{theme.accent, theme.navy2, theme.gold, theme.navy}
	for i, text := range texts {
		x, y := cardOrigin(box, cols, cardW, cardH, gap, y0, i)
		stripe := stripes[i%len(stripes)]
		bg := modernCard(slide, theme, x, y, cardW, cardH, stripe, false)
		pill(slide, x+cardW-emuIn(0.66), y+emuIn(0.14), emuIn(0.46), emuIn(0.16), blend(stripe, bg, 0.25))
		paintCardText(slide, theme, bg, x, y, cardW, cardH, i, text, rows)
	}
}

// --- Orbit: layered rings ---------------------------------------------------
// Concentric rings and satellites give a light, exploratory field — vision,
// innovation, product storytelling.

func paintOrbitCover(slide *ppt.Slide, theme deckTheme, title, subtitle, kicker string, page, total int) {
	paintSolidBackground(slide, theme.paper)
	// Layered gradient block arcs + nested orbits + satellite dots.
	gradBlockArc(slide, emuIn(8.35), emuIn(-0.25), emuIn(5.5), emuIn(5.5), 25, 200, 12000, blend(theme.accent, theme.paper, 0.65), blend(theme.navy2, theme.paper, 0.88), 45)
	concentricRings(slide, emuIn(11.1), emuIn(2.5), emuIn(1.4), emuIn(0.95), 4, theme.accent, theme.paper)
	ring(slide, emuIn(11.95), emuIn(3.95), emuIn(0.72), theme.gold)
	oval(slide, emuIn(10.55), emuIn(2.75), emuIn(0.44), emuIn(0.44), theme.accent)
	oval(slide, emuIn(9.28), emuIn(4.1), emuIn(0.22), emuIn(0.22), theme.navy2)
	oval(slide, emuIn(12.22), emuIn(1.38), emuIn(0.18), emuIn(0.18), theme.gold)
	titleY := 0.85
	if kicker != "" {
		deckText(slide, emuIn(0.8), emuIn(0.6), emuIn(8.4), emuIn(0.28), kicker, 13, true, textOn(theme.navy2, theme.paper, theme), ppt.HorizontalLeft)
		titleY = 0.95
	}
	_, subY := placeCoverTitle(slide, 0.8, titleY+0.7, 8.2, 1.8, title, 44, textOn(theme.ink, theme.paper, theme), ppt.HorizontalLeft)
	fadeRule(slide, emuIn(0.82), emuIn(subY-0.06), emuIn(3.6), 6, theme.accent, theme.paper)
	softDotRow(slide, emuIn(4.55), emuIn(subY-0.125), emuIn(0.09), emuIn(0.13), 3, blend(theme.accent, theme.paper, 0.5))
	deckText(slide, emuIn(0.8), emuIn(subY+0.12), emuIn(7.6), emuIn(1.1), subtitle, 17, false, textOn(theme.slate, theme.paper, theme), ppt.HorizontalLeft)
	dotGrid(slide, emuIn(0.82), emuIn(6.55), emuIn(0.05), emuIn(0.18), emuIn(0.15), 6, 2, blend(theme.slate, theme.paper, 0.72))
	softWedge(slide, emuIn(2.75), emuIn(5.95), emuIn(1.95), emuIn(1.35), 0, 90, blend(theme.accent, theme.paper, 0.90))
	paintPageMark(slide, page, total, textOn(theme.mute, theme.paper, theme))
}
func paintOrbitSection(slide *ppt.Slide, theme deckTheme, title, subtitle, kicker string, page, total, sectionNo int) {
	gradBg(slide, theme.navy, theme.navy2, 115)
	ring(slide, emuIn(9.3), emuIn(3.9), emuIn(3.6), blend(theme.white, theme.navy, 0.85))
	ring(slide, emuIn(10.35), emuIn(4.95), emuIn(1.5), blend(theme.accent, theme.navy, 0.5))
	oval(slide, emuIn(9.15), emuIn(4.6), emuIn(0.3), emuIn(0.3), theme.gold)
	if sectionNo > 0 {
		deckText(slide, emuIn(0.85), emuIn(0.9), emuIn(3.0), emuIn(1.4), fmt.Sprintf("%02d", sectionNo), 80, true, blend(theme.accent, theme.navy, 0.3), ppt.HorizontalLeft)
	}
	if kicker != "" {
		deckText(slide, emuIn(0.9), emuIn(2.35), emuIn(10.5), emuIn(0.32), kicker, 14, true, textOn(theme.gold, theme.navy, theme), ppt.HorizontalLeft)
	}
	deckText(slide, emuIn(0.9), emuIn(2.8), emuIn(10.2), emuIn(1.6), title, coverTitlePointSize(title, 42, 10.2, 1.6), true, textOn(theme.white, theme.navy, theme), ppt.HorizontalLeft)
	oval(slide, emuIn(0.92), emuIn(4.55), emuIn(0.14), emuIn(0.14), theme.accent)
	deckText(slide, emuIn(1.25), emuIn(4.45), emuIn(10.4), emuIn(0.9), subtitle, 18, false, textOn(theme.white, theme.navy, theme), ppt.HorizontalLeft)
	paintPageMark(slide, page, total, textOn(theme.white, theme.navy, theme))
}

func paintOrbitChrome(slide *ppt.Slide, theme deckTheme, kicker, title, footer string, page, total int) contentBox {
	ring(slide, deckSlideWidth-emuIn(1.05), emuIn(0.34), emuIn(0.52), blend(theme.accent, theme.paper, 0.45))
	ring(slide, deckSlideWidth-emuIn(0.62), emuIn(0.5), emuIn(0.26), blend(theme.navy2, theme.paper, 0.4))
	oval(slide, deckSlideWidth-emuIn(1.32), emuIn(0.78), emuIn(0.1), emuIn(0.1), theme.gold)
	softCurveRule(slide, emuIn(0.55), emuIn(6.96), deckSlideWidth-emuIn(1.0), blend(theme.slate, theme.paper, 0.78), 0.10, 1)
	return paintContentTitle(slide, theme, kicker, title, footer, page, total, 0.55, theme.accent, true)
}

func buildOrbitCards(slide *ppt.Slide, theme deckTheme, box contentBox, texts []string) {
	cols, rows, cardW, cardH, y0, gap := cardGrid(box, len(texts))
	stripes := []ppt.Color{theme.accent, theme.navy2, theme.gold, theme.navy}
	for i, text := range texts {
		x, y := cardOrigin(box, cols, cardW, cardH, gap, y0, i)
		stripe := stripes[i%len(stripes)]
		bg := modernCard(slide, theme, x, y, cardW, cardH, stripe, false)
		ring(slide, x+cardW-emuIn(0.4), y+emuIn(0.13), emuIn(0.24), blend(stripe, bg, 0.35))
		paintCardText(slide, theme, bg, x, y, cardW, cardH, i, text, rows)
	}
}

// --- Wave: layered flowing ocean bands --------------------------------------

func paintWaveCover(slide *ppt.Slide, theme deckTheme, title, subtitle, kicker string, page, total int) {
	paintSolidBackground(slide, theme.paper)
	// Layered flowing curves rising across the bottom half of the slide.
	softHillBand(slide, 4.95, blend(theme.accent, theme.paper, 0.72), blend(theme.gold, theme.paper, 0.76), blend(theme.navy2, theme.paper, 0.18))
	oval(slide, emuIn(-1.6), emuIn(5.45), emuIn(16.6), emuIn(3.8), theme.navy)
	// Sweeping upper-right gradient wave arc & drifting pearl dots.
	gradBlockArc(slide, emuIn(8.8), emuIn(-2.0), emuIn(6.2), emuIn(6.2), 110, 240, 13000, blend(theme.accent, theme.paper, 0.65), blend(theme.navy2, theme.paper, 0.85), 135)
	concentricRings(slide, emuIn(11.6), emuIn(1.75), emuIn(0.9), emuIn(0.55), 3, theme.accent, theme.paper)
	oval(slide, emuIn(11.5), emuIn(1.65), emuIn(0.2), emuIn(0.2), theme.gold)
	if kicker != "" {
		deckText(slide, emuIn(0.75), emuIn(0.55), emuIn(8.5), emuIn(0.28), kicker, 13, true, textOn(theme.accent, theme.paper, theme), ppt.HorizontalLeft)
	}
	_, subY := placeCoverTitle(slide, 0.75, 1.35, 9.6, 1.85, title, 46, textOn(theme.navy, theme.paper, theme), ppt.HorizontalLeft)
	pill(slide, emuIn(0.75), emuIn(subY-0.02), emuIn(1.8), emuIn(0.055), theme.accent)
	softDotRow(slide, emuIn(2.68), emuIn(subY-0.045), emuIn(0.08), emuIn(0.13), 4, theme.gold)
	deckText(slide, emuIn(0.75), emuIn(subY+0.20), emuIn(8.6), emuIn(1.1), subtitle, 17, false, textOn(theme.slate, theme.paper, theme), ppt.HorizontalLeft)
	// Quiet footer mark on the dark ocean band.
	softDotRow(slide, emuIn(0.75), emuIn(6.72), emuIn(0.07), emuIn(0.14), 6, blend(theme.onDark, theme.navy, 0.55))
	paintPageMark(slide, page, total, textOn(theme.onDarkMute, theme.navy, theme))
}

func paintWaveSection(slide *ppt.Slide, theme deckTheme, title, subtitle, kicker string, page, total, sectionNo int) {
	gradBg(slide, theme.navy, theme.navy2, 120)
	gradBlockArc(slide, emuIn(7.8), emuIn(-1.5), emuIn(7.2), emuIn(7.2), 100, 260, 14000, blend(theme.accent, theme.navy, 0.45), blend(theme.gold, theme.navy, 0.65), 135)
	oval(slide, emuIn(-2.0), emuIn(5.9), emuIn(17.5), emuIn(3.5), blend(theme.accent, theme.navy, 0.72))
	if sectionNo > 0 {
		deckText(slide, emuIn(0.85), emuIn(1.05), emuIn(3.2), emuIn(1.4), fmt.Sprintf("%02d", sectionNo), 86, true, blend(theme.onDark, theme.navy, 0.45), ppt.HorizontalLeft)
	}
	if kicker != "" {
		deckText(slide, emuIn(0.85), emuIn(2.5), emuIn(9.8), emuIn(0.32), kicker, 14, true, textOn(theme.gold, theme.navy, theme), ppt.HorizontalLeft)
	}
	deckText(slide, emuIn(0.85), emuIn(2.92), emuIn(10.0), emuIn(1.6), title, coverTitlePointSize(title, 42, 10.0, 1.6), true, textOn(theme.onDark, theme.navy, theme), ppt.HorizontalLeft)
	pill(slide, emuIn(0.85), emuIn(4.65), emuIn(1.9), emuIn(0.05), theme.gold)
	deckText(slide, emuIn(0.85), emuIn(4.85), emuIn(9.8), emuIn(0.85), subtitle, 18, false, textOn(theme.onDarkMute, theme.navy, theme), ppt.HorizontalLeft)
	paintPageMark(slide, page, total, textOn(theme.onDarkMute, theme.navy, theme))
}

func paintWaveChrome(slide *ppt.Slide, theme deckTheme, kicker, title, footer string, page, total int) contentBox {
	// Keep the wave crest compact along the top margin so kicker/title text stays crisp.
	softWaveBandHeader(slide, 0.16, theme.navy, theme.navy2, theme.accent, theme.paper)
	softCurveRule(slide, emuIn(0.55), emuIn(6.96), deckSlideWidth-emuIn(1.0), blend(theme.accent, theme.paper, 0.65), 0.10, 1)
	box := paintContentTitle(slide, theme, kicker, title, footer, page, total, 0.55, theme.accent, true)
	return boxAfterHeader(0.55, max(float64(box.y)/float64(deckInchEMU), 1.20), 0.45, 6.82)
}

func buildWaveCards(slide *ppt.Slide, theme deckTheme, box contentBox, texts []string) {
	cols, rows, cardW, cardH, y0, gap := cardGrid(box, len(texts))
	stripes := []ppt.Color{theme.accent, theme.navy2, theme.gold}
	for i, text := range texts {
		x, y := cardOrigin(box, cols, cardW, cardH, gap, y0, i)
		stripe := stripes[i%len(stripes)]
		bg := modernCard(slide, theme, x, y, cardW, cardH, stripe, true)
		pill(slide, x+emuIn(0.18), y+emuIn(0.24), emuIn(0.075), cardH-emuIn(0.48), stripe)
		oval(slide, x+cardW-emuIn(0.34), y+emuIn(0.18), emuIn(0.16), emuIn(0.16), stripe)
		paintCardText(slide, theme, bg, x+emuIn(0.18), y, cardW-emuIn(0.22), cardH, i, text, rows)
	}
}

// --- Arch: gallery rounded-top arch showcase --------------------------------

func paintArchCover(slide *ppt.Slide, theme deckTheme, title, subtitle, kicker string, page, total int) {
	paintSolidBackground(slide, theme.paper)
	// Rounded-top architectural arch showcase window on the right half.
	archX, archY, archW, archH := 8.15, 0.72, 4.35, 6.06
	softRect(slide, emuIn(archX+0.12), emuIn(archY+0.12), emuIn(archW), emuIn(archH), blend(theme.gold, theme.paper, 0.72), archW/2)
	gradSoftShape(slide, emuIn(archX), emuIn(archY), emuIn(archW), emuIn(archH), ppt.AutoShapeRoundedRect, archW/2, theme.navy, theme.navy2, 115)
	softFrame(slide, emuIn(archX+0.24), emuIn(archY+0.24), emuIn(archW-0.48), emuIn(archH-0.48), emuIn(0.018), theme.gold, (archW-0.48)/2)
	// Inner floating geometric sculpture inside the arch.
	concentricRings(slide, emuIn(archX+archW/2), emuIn(archY+2.5), emuIn(1.3), emuIn(0.7), 3, theme.gold, theme.navy)
	oval(slide, emuIn(archX+archW/2-0.38), emuIn(archY+2.12), emuIn(0.76), emuIn(0.76), theme.accent)
	shapeBadge(slide, emuIn(archX+archW/2-0.12), emuIn(archY+4.35), emuIn(0.24), ppt.AutoShapeStar4, theme.gold)
	// Quiet title column on the left.
	if kicker != "" {
		deckText(slide, emuIn(0.75), emuIn(0.72), emuIn(6.8), emuIn(0.28), kicker, 13, true, textOn(theme.accent, theme.paper, theme), ppt.HorizontalLeft)
	}
	_, subY := placeCoverTitle(slide, 0.75, 1.45, 6.8, 2.2, title, 44, textOn(theme.navy, theme.paper, theme), ppt.HorizontalLeft)
	pill(slide, emuIn(0.75), emuIn(subY+0.02), emuIn(1.6), emuIn(0.048), theme.gold)
	softDotRow(slide, emuIn(2.48), emuIn(subY-0.01), emuIn(0.08), emuIn(0.13), 4, theme.accent)
	deckText(slide, emuIn(0.75), emuIn(subY+0.24), emuIn(6.6), emuIn(1.3), subtitle, 17, false, textOn(theme.slate, theme.paper, theme), ppt.HorizontalLeft)
	dotGrid(slide, emuIn(0.78), emuIn(6.55), emuIn(0.05), emuIn(0.18), emuIn(0.15), 5, 2, blend(theme.slate, theme.paper, 0.72))
	paintPageMark(slide, page, total, textOn(theme.mute, theme.paper, theme))
}

func paintArchSection(slide *ppt.Slide, theme deckTheme, title, subtitle, kicker string, page, total, sectionNo int) {
	paintSolidBackground(slide, theme.paper)
	archW, archH := 10.6, 5.4
	archX, archY := (13.333-archW)/2, 1.05
	softRect(slide, emuIn(archX), emuIn(archY), emuIn(archW), emuIn(archH), theme.card, 0.9)
	softFrame(slide, emuIn(archX), emuIn(archY), emuIn(archW), emuIn(archH), emuIn(0.022), theme.gold, 0.9)
	softFrame(slide, emuIn(archX+0.16), emuIn(archY+0.16), emuIn(archW-0.32), emuIn(archH-0.32), emuIn(0.012), blend(theme.navy, theme.card, 0.55), 0.78)
	if sectionNo > 0 {
		deckText(slide, emuIn(archX+0.6), emuIn(archY+0.65), emuIn(archW-1.2), emuIn(0.8), fmt.Sprintf("%02d", sectionNo), 44, true, theme.gold, ppt.HorizontalCenter)
	}
	if kicker != "" {
		deckText(slide, emuIn(archX+0.6), emuIn(archY+1.55), emuIn(archW-1.2), emuIn(0.3), kicker, 14, true, textOn(theme.accent, theme.card, theme), ppt.HorizontalCenter)
	}
	deckText(slide, emuIn(archX+0.8), emuIn(archY+2.0), emuIn(archW-1.6), emuIn(1.5), title, coverTitlePointSize(title, 40, archW-1.6, 1.5), true, textOn(theme.navy, theme.card, theme), ppt.HorizontalCenter)
	pill(slide, emuIn(6.0), emuIn(archY+3.65), emuIn(1.333), emuIn(0.045), theme.accent)
	deckText(slide, emuIn(archX+0.8), emuIn(archY+3.9), emuIn(archW-1.6), emuIn(0.9), subtitle, 18, false, textOn(theme.slate, theme.card, theme), ppt.HorizontalCenter)
	paintPageMark(slide, page, total, textOn(theme.mute, theme.paper, theme))
}

func paintArchChrome(slide *ppt.Slide, theme deckTheme, kicker, title, footer string, page, total int) contentBox {
	softRect(slide, emuIn(0.55), emuIn(0.28), emuIn(0.28), emuIn(0.36), theme.navy, 0.14)
	oval(slide, emuIn(0.64), emuIn(0.37), emuIn(0.10), emuIn(0.10), theme.gold)
	softCurveRule(slide, emuIn(0.55), emuIn(6.96), deckSlideWidth-emuIn(1.0), theme.gold, 0.08, 1)
	return paintContentTitle(slide, theme, kicker, title, footer, page, total, 0.96, theme.gold, false)
}

func buildArchCards(slide *ppt.Slide, theme deckTheme, box contentBox, texts []string) {
	cols, rows, cardW, cardH, y0, gap := cardGrid(box, len(texts))
	for i, text := range texts {
		x, y := cardOrigin(box, cols, cardW, cardH, gap, y0, i)
		softRect(slide, x, y, cardW, cardH, theme.card, 0.30)
		softFrame(slide, x, y, cardW, cardH, emuIn(0.016), blend(theme.gold, theme.card, 0.30), 0.30)
		oval(slide, x+cardW-emuIn(0.36), y+emuIn(0.18), emuIn(0.16), emuIn(0.16), theme.gold)
		paintCardText(slide, theme, theme.card, x, y, cardW, cardH, i, text, rows)
	}
}

// --- Botanic: organic overlapping curved silhouettes ------------------------

func paintBotanicCover(slide *ppt.Slide, theme deckTheme, title, subtitle, kicker string, page, total int) {
	paintSolidBackground(slide, theme.paper)
	// Organic overlapping botanical silhouettes upper-right & lower-left.
	oval(slide, emuIn(9.1), emuIn(-0.9), emuIn(5.4), emuIn(4.8), blend(theme.navy2, theme.paper, 0.72))
	oval(slide, emuIn(10.3), emuIn(0.2), emuIn(3.8), emuIn(3.4), blend(theme.navy, theme.paper, 0.25))
	oval(slide, emuIn(8.6), emuIn(2.0), emuIn(2.2), emuIn(2.0), blend(theme.accent, theme.paper, 0.45))
	oval(slide, emuIn(11.1), emuIn(2.8), emuIn(1.2), emuIn(1.2), blend(theme.gold, theme.paper, 0.32))
	concentricRings(slide, emuIn(11.2), emuIn(1.9), emuIn(1.4), emuIn(0.75), 3, theme.onDark, theme.navy)
	oval(slide, emuIn(-1.2), emuIn(5.6), emuIn(4.2), emuIn(3.2), blend(theme.navy2, theme.paper, 0.78))
	oval(slide, emuIn(1.2), emuIn(6.3), emuIn(2.4), emuIn(2.0), blend(theme.gold, theme.paper, 0.65))
	if kicker != "" {
		deckText(slide, emuIn(0.8), emuIn(0.72), emuIn(7.6), emuIn(0.28), kicker, 13, true, textOn(theme.navy, theme.paper, theme), ppt.HorizontalLeft)
	}
	_, subY := placeCoverTitle(slide, 0.8, 1.55, 7.6, 2.2, title, 44, textOn(theme.ink, theme.paper, theme), ppt.HorizontalLeft)
	softPillCluster(slide, emuIn(0.8), emuIn(subY+0.02), emuIn(0.055), emuIn(0.07), []float64{1.4, 0.75}, theme.accent, theme.gold)
	deckText(slide, emuIn(0.8), emuIn(subY+0.30), emuIn(7.4), emuIn(1.2), subtitle, 17, false, textOn(theme.slate, theme.paper, theme), ppt.HorizontalLeft)
	paintPageMark(slide, page, total, textOn(theme.mute, theme.paper, theme))
}

func paintBotanicSection(slide *ppt.Slide, theme deckTheme, title, subtitle, kicker string, page, total, sectionNo int) {
	gradBg(slide, theme.navy, theme.navy2, 135)
	oval(slide, emuIn(9.4), emuIn(-0.8), emuIn(5.0), emuIn(4.4), blend(theme.gold, theme.navy, 0.78))
	oval(slide, emuIn(-1.0), emuIn(4.8), emuIn(4.6), emuIn(3.8), blend(theme.accent, theme.navy, 0.75))
	if sectionNo > 0 {
		deckText(slide, emuIn(0.85), emuIn(1.1), emuIn(3.0), emuIn(1.3), fmt.Sprintf("%02d", sectionNo), 80, true, blend(theme.gold, theme.navy, 0.42), ppt.HorizontalLeft)
	}
	if kicker != "" {
		deckText(slide, emuIn(0.85), emuIn(2.45), emuIn(9.6), emuIn(0.32), kicker, 14, true, textOn(theme.gold, theme.navy, theme), ppt.HorizontalLeft)
	}
	deckText(slide, emuIn(0.85), emuIn(2.9), emuIn(10.0), emuIn(1.6), title, coverTitlePointSize(title, 42, 10.0, 1.6), true, textOn(theme.onDark, theme.navy, theme), ppt.HorizontalLeft)
	pill(slide, emuIn(0.85), emuIn(4.65), emuIn(1.6), emuIn(0.05), theme.accent)
	deckText(slide, emuIn(0.85), emuIn(4.88), emuIn(9.8), emuIn(0.85), subtitle, 18, false, textOn(theme.onDarkMute, theme.navy, theme), ppt.HorizontalLeft)
	paintPageMark(slide, page, total, textOn(theme.onDarkMute, theme.navy, theme))
}

func paintBotanicChrome(slide *ppt.Slide, theme deckTheme, kicker, title, footer string, page, total int) contentBox {
	oval(slide, deckSlideWidth-emuIn(1.15), emuIn(0.26), emuIn(0.42), emuIn(0.38), blend(theme.navy2, theme.paper, 0.55))
	oval(slide, deckSlideWidth-emuIn(0.72), emuIn(0.36), emuIn(0.28), emuIn(0.26), blend(theme.accent, theme.paper, 0.45))
	softCurveRule(slide, emuIn(0.55), emuIn(6.96), deckSlideWidth-emuIn(1.0), blend(theme.navy2, theme.paper, 0.65), 0.10, 1)
	return paintContentTitle(slide, theme, kicker, title, footer, page, total, 0.55, theme.navy2, false)
}

func buildBotanicCards(slide *ppt.Slide, theme deckTheme, box contentBox, texts []string) {
	cols, rows, cardW, cardH, y0, gap := cardGrid(box, len(texts))
	dots := []ppt.Color{theme.navy2, theme.accent, theme.gold}
	for i, text := range texts {
		x, y := cardOrigin(box, cols, cardW, cardH, gap, y0, i)
		dot := dots[i%len(dots)]
		bg := modernCard(slide, theme, x, y, cardW, cardH, dot, true)
		oval(slide, x+cardW-emuIn(0.40), y+emuIn(0.16), emuIn(0.24), emuIn(0.22), dot)
		pill(slide, x+emuIn(0.20), y+cardH-emuIn(0.16), emuIn(0.85), emuIn(0.05), blend(dot, bg, 0.45))
		paintCardText(slide, theme, bg, x, y, cardW, cardH-emuIn(0.10), i, text, rows)
	}
}
