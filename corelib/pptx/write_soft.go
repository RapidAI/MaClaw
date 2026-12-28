package pptx

import (
	"math"

	ppt "github.com/Vantagics/GoPPT"
)

// Soft geometry — one corner radius, one curve language.
//
// The template catalog used to draw every surface as a hard rectangle and
// every divider as a square-ended bar. That shape vocabulary is what makes
// a generated deck read as machine-made, so the whole catalog now shares one
// set of primitives: cards round, rules end in a cap, arcs carry the
// decoration. A motif keeps its own personality — the retro poster still has
// square buildings, the whiteboard still has marker strokes — but nothing has
// to end in a hard 90-degree corner by default.
//
// Radii are given in inches on the 13.33 x 7.5in slide and converted to the
// OOXML roundRect adjustment, which is relative to the shape's short side.

const (
	softRadiusCard  = 0.22 // cards and content panels
	softRadiusPanel = 0.34 // large blocks and cover panels
)

// softAdj converts a corner radius in inches into the roundRect adjustment
// OOXML expects: adj = radius / min(w,h) * 100000. The value is capped at
// 50000, because a roundRect can never round more than half of its short
// side — past that the shape reads as a pill.
func softAdj(w, h int64, radiusIn float64) int {
	short := w
	if h < short {
		short = h
	}
	if short <= 0 {
		return 0
	}
	adj := int(math.Round(radiusIn * float64(deckInchEMU) / float64(short) * 100000))
	if adj < 0 {
		return 0
	}
	if adj > 50000 {
		return 50000
	}
	return adj
}

// softRect fills a rounded rectangle with an explicit corner radius. A radius
// wider than half the short side becomes a pill.
func softRect(slide *ppt.Slide, x, y, w, h int64, fill ppt.Color, radiusIn float64) *ppt.AutoShape {
	if slide == nil || w <= 0 || h <= 0 {
		return nil
	}
	sh := slide.CreateAutoShape()
	sh.SetAutoShapeType(ppt.AutoShapeRoundedRect)
	sh.SetAdjustValue("adj", softAdj(w, h, radiusIn))
	sh.SetSolidFill(fill)
	sh.SetBorder(ppt.NewBorder())
	sh.SetOffsetX(x)
	sh.SetOffsetY(y)
	sh.SetWidth(w)
	sh.SetHeight(h)
	return sh
}

// softFrame strokes a rounded rectangle with an explicit corner radius, so
// the outline follows the same curve as the surface it frames. The frame
// weight is given in EMU like the flat strokeFrame, and rounds to whole
// points because a border carries no sub-point width.
func softFrame(slide *ppt.Slide, x, y, w, h, t int64, color ppt.Color, radiusIn float64) {
	if slide == nil || w <= 0 || h <= 0 {
		return
	}
	sh := slide.CreateAutoShape()
	sh.SetAutoShapeType(ppt.AutoShapeRoundedRect)
	sh.SetAdjustValue("adj", softAdj(w, h, radiusIn))
	sh.SetFill(ppt.NewFill().SetNoFill())
	sh.SetBorder(ppt.NewBorder().SetSolidFill(color).SetWidth(softBorderWidth(t)))
	sh.SetOffsetX(x)
	sh.SetOffsetY(y)
	sh.SetWidth(w)
	sh.SetHeight(h)
}

// softBorderWidth converts an EMU frame thickness into the whole points a
// border carries. A hairline rounds up to 1pt.
func softBorderWidth(t int64) int {
	pt := int(math.Round(float64(t) / 12700.0))
	if pt < 1 {
		pt = 1
	}
	return pt
}

// pill fills a bar whose ends are fully rounded. This is the rule and accent
// bar of the soft vocabulary: a divider that ends in a cap reads as drawn
// rather than cut off.
func pill(slide *ppt.Slide, x, y, w, h int64, fill ppt.Color) *ppt.AutoShape {
	if slide == nil || w <= 0 || h <= 0 {
		return nil
	}
	sh := slide.CreateAutoShape()
	sh.SetAutoShapeType(ppt.AutoShapeRoundedRect)
	sh.SetAdjustValue("adj", 50000)
	sh.SetSolidFill(fill)
	sh.SetBorder(ppt.NewBorder())
	sh.SetOffsetX(x)
	sh.SetOffsetY(y)
	sh.SetWidth(w)
	sh.SetHeight(h)
	return sh
}

// softRule draws a hairline divider with rounded ends.
func softRule(slide *ppt.Slide, x, y, w int64, color ppt.Color) {
	pill(slide, x, y, w, emuIn(0.014), color)
}

// softAccent draws the short accent bar that marks a heading or a label.
func softAccent(slide *ppt.Slide, x, y, w int64, color ppt.Color) {
	pill(slide, x, y, w, emuIn(0.045), color)
}

// arcStroke draws a stroked arc: the OOXML "arc" preset, whose start and end
// angle ride on the shape's adjustments. Angles are degrees clockwise from
// 3 o'clock in screen space (y grows downward): 0 right, 90 down, 180 left,
// 270 up.
func arcStroke(slide *ppt.Slide, x, y, w, h int64, startDeg, endDeg float64, color ppt.Color, widthPt int) {
	if slide == nil || w <= 0 || h <= 0 {
		return
	}
	sh := slide.CreateAutoShape()
	sh.SetAutoShapeType(ppt.AutoShapeArc)
	sh.SetAdjustValue("adj1", int(math.Round(startDeg*60000)))
	sh.SetAdjustValue("adj2", int(math.Round(endDeg*60000)))
	sh.SetFill(ppt.NewFill().SetNoFill())
	sh.SetBorder(ppt.NewBorder().SetSolidFill(color).SetWidth(widthPt))
	sh.SetOffsetX(x)
	sh.SetOffsetY(y)
	sh.SetWidth(w)
	sh.SetHeight(h)
}

// gradSoftShape is gradShape with an explicit corner radius, so a gradient
// panel can carry the same curve as the flat ones.
func gradSoftShape(slide *ppt.Slide, x, y, w, h int64, shape ppt.AutoShapeType, radiusIn float64, c1, c2 ppt.Color, angle int) {
	if slide == nil || w <= 0 || h <= 0 {
		return
	}
	sh := slide.CreateAutoShape()
	sh.SetAutoShapeType(shape)
	sh.SetAdjustValue("adj", softAdj(w, h, radiusIn))
	sh.SetFill(ppt.NewFill().SetGradientLinear(c1, c2, angle))
	sh.SetBorder(ppt.NewBorder())
	sh.SetOffsetX(x)
	sh.SetOffsetY(y)
	sh.SetWidth(w)
	sh.SetHeight(h)
}

// softRadiusEMU returns the corner radius a rounded rectangle actually
// gets: the requested radius, capped at half the short side.
func softRadiusEMU(w, h int64, radiusIn float64) int64 {
	short := w
	if h < short {
		short = h
	}
	r := int64(math.Round(radiusIn * float64(deckInchEMU)))
	if max := short / 2; r > max {
		r = max
	}
	if r < 0 {
		r = 0
	}
	return r
}

// curveSeamRight draws an accent line that follows a rounded panel's right
// edge: the two corner arcs plus the straight run between them. It turns a
// hard vertical split into a curve that enters and leaves the page.
func curveSeamRight(slide *ppt.Slide, x, y, w, h int64, radiusIn float64, color ppt.Color, widthPt int) {
	if slide == nil || w <= 0 || h <= 0 {
		return
	}
	r := softRadiusEMU(w, h, radiusIn)
	if r <= 0 {
		return
	}
	arcStroke(slide, x+w-2*r, y, 2*r, 2*r, 270, 360, color, widthPt)
	arcStroke(slide, x+w-2*r, y+h-2*r, 2*r, 2*r, 0, 90, color, widthPt)
	bar := int64(widthPt) * 12700
	rect(slide, x+w-bar/2, y+r, bar, h-2*r, color)
}
// softTrackDots draws the connector between timeline steps as a run of
// dots that follows a shallow bow. A dead-straight rule between two nodes
// reads as a ruler edge, and a solid bar is the hardest joint on the page;
// the dot run is the link vocabulary this catalog already uses between
// cards (softLinkDots), and the bow keeps the track off the baseline it
// starts on.
func softTrackDots(slide *ppt.Slide, x, y, w int64, color, bg ppt.Color, depthIn float64) {
	if slide == nil || w <= 0 {
		return
	}
	depth := float64(emuIn(depthIn))
	step := float64(emuIn(0.30))
	count := int(float64(w)/step) + 1
	if count < 3 {
		count = 3
	}
	d := float64(emuIn(0.052))
	for i := 0; i < count; i++ {
		t := float64(i) / float64(count-1)
		px := float64(x) + t*float64(w)
		py := float64(y) + depth*(1-math.Cos(math.Pi*t))
		col := blend(color, bg, 0.28+0.42*t)
		oval(slide, int64(px-d/2), int64(py-d/2), int64(d), int64(d), col)
	}
}

// softCurveRule draws a divider that bows instead of running straight.
// A straight rule reads as a table boundary; a bowed one reads as a drawn
// line. Both ends stay on y and the middle dips by depthIn.
//
// The bow is the lower half of an ellipse: the arc's box is the rule's
// width and twice the sagitta, and the stroke runs from the right end
// (0°) to the left end (180°), so the ends sit on the baseline and the
// middle dips below it. The sagitta matches the PDF side's pdfCurveRule,
// so both renderers bow the same amount.
//
// widthPt is the weight of the rule it stands in for.
func softCurveRule(slide *ppt.Slide, x, y, w int64, color ppt.Color, depthIn float64, widthPt int) {
	if slide == nil || w <= 0 {
		return
	}
	depth := emuIn(depthIn)
	if depth <= 0 {
		softRule(slide, x, y, w, color)
		return
	}
	arcStroke(slide, x, y-depth, w, 2*depth, 0, 180, color, widthPt)
}

// softArchRule mirrors softCurveRule: the rule arches above its baseline.
// It is the upper half of the same ellipse — 180° to 360° — so its ends
// stay on the baseline and its middle rises by depthIn.
func softArchRule(slide *ppt.Slide, x, y, w int64, color ppt.Color, depthIn float64, widthPt int) {
	if slide == nil || w <= 0 {
		return
	}
	depth := emuIn(depthIn)
	if depth <= 0 {
		softRule(slide, x, y, w, color)
		return
	}
	// 359.9999° is the last angle OOXML carries: the adjustment is capped at
	// 21599999, one sixty-thousandth of a degree short of a full turn.
	arcStroke(slide, x, y-depth, w, 2*depth, 180, 359.9999, color, widthPt)
}

// softRibbon strokes a wide arc: a curved band of constant thickness. It is
// the soft replacement for a hard diagonal flag or a hard-edged band, and it
// keeps the motion of the cut without the ninety-degree corner.
func softRibbon(slide *ppt.Slide, cx, cy, r int64, startDeg, endDeg float64, widthPt int, color ppt.Color) {
	if slide == nil || r <= 0 {
		return
	}
	arcStroke(slide, cx-r, cy-r, 2*r, 2*r, startDeg, endDeg, color, widthPt)
}

// softWedge fills a pie wedge: the soft accent that replaces a hard
// triangle or a straight-edged flag.
func softWedge(slide *ppt.Slide, x, y, w, h int64, startDeg, endDeg float64, fill ppt.Color) {
	if slide == nil || w <= 0 || h <= 0 {
		return
	}
	sh := slide.CreateAutoShape()
	sh.SetAutoShapeType(ppt.AutoShapePie)
	sh.SetAdjustValue("adj1", int(math.Round(startDeg*60000)))
	sh.SetAdjustValue("adj2", int(math.Round(endDeg*60000)))
	sh.SetSolidFill(fill)
	sh.SetBorder(ppt.NewBorder())
	sh.SetOffsetX(x)
	sh.SetOffsetY(y)
	sh.SetWidth(w)
	sh.SetHeight(h)
}

// softDotRow draws a row of dots: the soft alternative to a tick row or a
// short rule, and the punctuation that keeps a divider from ending flat.
func softDotRow(slide *ppt.Slide, x, y, d, gap int64, n int, color ppt.Color) {
	if slide == nil || d <= 0 || n <= 0 {
		return
	}
	for i := 0; i < n; i++ {
		oval(slide, x+int64(i)*(d+gap), y, d, d, color)
	}
}

// softLinkDots draws the run of dots that links two cards across the gap
// between them.
//
// The run is measured against the gap rather than laid out on its own: a
// connector that runs into the next card is worse than no connector, and
// the gap is the only space the link is allowed to use.
func softLinkDots(slide *ppt.Slide, x, y, w int64, color ppt.Color) {
	if slide == nil || w <= 0 {
		return
	}
	d := emuIn(0.05)
	gapIn := emuIn(0.025)
	pitch := d + gapIn
	n := int(w / pitch)
	if n > 3 {
		n = 3
	}
	if n < 1 {
		return
	}
	total := int64(n)*d + int64(n-1)*gapIn
	start := x + (w-total)/2
	for i := 0; i < n; i++ {
		oval(slide, start+int64(i)*pitch, y-d/2, d, d, color)
	}
}

// blockArcFill fills a thick curved arc band (AutoShapeBlockArc) with a solid
// color. thicknessPct is in 0..50000 (OOXML adj3: fraction of short radius).
func blockArcFill(slide *ppt.Slide, x, y, w, h int64, startDeg, endDeg float64, thicknessPct int, fill ppt.Color) *ppt.AutoShape {
	if slide == nil || w <= 0 || h <= 0 {
		return nil
	}
	if thicknessPct < 1000 {
		thicknessPct = 1000
	}
	if thicknessPct > 48000 {
		thicknessPct = 48000
	}
	sh := slide.CreateAutoShape()
	sh.SetAutoShapeType(ppt.AutoShapeBlockArc)
	sh.SetAdjustValue("adj1", int(math.Round(startDeg*60000)))
	sh.SetAdjustValue("adj2", int(math.Round(endDeg*60000)))
	sh.SetAdjustValue("adj3", thicknessPct)
	sh.SetSolidFill(fill)
	sh.SetBorder(ppt.NewBorder())
	sh.SetOffsetX(x)
	sh.SetOffsetY(y)
	sh.SetWidth(w)
	sh.SetHeight(h)
	return sh
}

// gradBlockArc fills a thick curved arc band with a two-stop linear gradient,
// ideal for flowing aurora ribbons, dynamic peak swooshes, and cover arcs.
func gradBlockArc(slide *ppt.Slide, x, y, w, h int64, startDeg, endDeg float64, thicknessPct int, c1, c2 ppt.Color, angle int) *ppt.AutoShape {
	if slide == nil || w <= 0 || h <= 0 {
		return nil
	}
	if thicknessPct < 1000 {
		thicknessPct = 1000
	}
	if thicknessPct > 48000 {
		thicknessPct = 48000
	}
	sh := slide.CreateAutoShape()
	sh.SetAutoShapeType(ppt.AutoShapeBlockArc)
	sh.SetAdjustValue("adj1", int(math.Round(startDeg*60000)))
	sh.SetAdjustValue("adj2", int(math.Round(endDeg*60000)))
	sh.SetAdjustValue("adj3", thicknessPct)
	sh.SetFill(ppt.NewFill().SetGradientLinear(c1, c2, angle))
	sh.SetBorder(ppt.NewBorder())
	sh.SetOffsetX(x)
	sh.SetOffsetY(y)
	sh.SetWidth(w)
	sh.SetHeight(h)
	return sh
}

// concentricRings draws n nested hollow rings centered at (cx, cy), fading
// outward toward bg for subtle architectural depth.
func concentricRings(slide *ppt.Slide, cx, cy, d0, step int64, n int, color, bg ppt.Color) {
	if slide == nil || n <= 0 || d0 <= 0 {
		return
	}
	for i := 0; i < n; i++ {
		d := d0 + int64(i)*step
		t := 0.25 + 0.55*float64(i)/float64(max(1, n))
		ring(slide, cx-d/2, cy-d/2, d, blend(color, bg, t))
	}
}

// softPillCluster draws staggered horizontal rounded pills for modern
// editorial and presentation textures.
func softPillCluster(slide *ppt.Slide, x, y, h, gap int64, lengths []float64, primary, secondary ppt.Color) {
	if slide == nil || len(lengths) == 0 {
		return
	}
	for i, l := range lengths {
		if l <= 0 {
			continue
		}
		c := primary
		if i%2 == 1 {
			c = secondary
		}
		pill(slide, x, y+int64(i)*(h+gap), emuIn(l), h, c)
	}
}

// softWaveBandHeader draws a layered flowing curved header across the top of
// a slide using large softly curved off-canvas ellipses. Renders identically
// in PowerPoint and the built-in GoPPT rasterizer with zero sharp cuts.
func softWaveBandHeader(slide *ppt.Slide, bandHIn float64, c1, c2, accent, paper ppt.Color) {
	if slide == nil {
		return
	}
	// Back translucent-effect soft sweep
	oval(slide, emuIn(-2.2), emuIn(bandHIn-5.4), emuIn(17.8), emuIn(6.0), blend(accent, paper, 0.72))
	// Primary sweeping gradient curved ellipse
	sh := slide.CreateAutoShape()
	sh.SetAutoShapeType(ppt.AutoShapeEllipse)
	sh.SetFill(ppt.NewFill().SetGradientLinear(c1, c2, 20))
	sh.SetBorder(ppt.NewBorder())
	sh.SetOffsetX(emuIn(-3.0))
	sh.SetOffsetY(emuIn(bandHIn - 6.6))
	sh.SetWidth(emuIn(19.4))
	sh.SetHeight(emuIn(6.85))
}

// softHillBand draws overlapping rolling hills anchored along the bottom of a
// slide using wide softly curved ellipses — playful for Retro/Lesson/Craft.
func softHillBand(slide *ppt.Slide, yBaseIn float64, cBack, cMid, cFront ppt.Color) {
	if slide == nil {
		return
	}
	oval(slide, emuIn(-2.0), emuIn(yBaseIn-0.55), emuIn(9.8), emuIn(3.2), cBack)
	oval(slide, emuIn(5.4), emuIn(yBaseIn-0.75), emuIn(10.5), emuIn(3.6), cMid)
	oval(slide, emuIn(-1.2), emuIn(yBaseIn+0.05), emuIn(16.0), emuIn(3.2), cFront)
}

// hexBadge draws a filled hexagon badge (native in GoPPT renderer).
func hexBadge(slide *ppt.Slide, x, y, d int64, color ppt.Color) *ppt.AutoShape {
	return shapeRect(slide, x, y, d, d, ppt.AutoShapeHexagon, color)
}

// softCornerBrackets draws rounded pill-capped L-corner brackets instead of
// sharp 90-degree rectangular corner marks.
func softCornerBrackets(slide *ppt.Slide, color ppt.Color) {
	const inset, arm, t = 0.36, 0.40, 0.022
	pill(slide, emuIn(inset), emuIn(inset), emuIn(arm), emuIn(t), color)
	pill(slide, emuIn(inset), emuIn(inset), emuIn(t), emuIn(arm), color)
	pill(slide, emuIn(13.333-inset-arm), emuIn(inset), emuIn(arm), emuIn(t), color)
	pill(slide, emuIn(13.333-inset-t), emuIn(inset), emuIn(t), emuIn(arm), color)
	pill(slide, emuIn(inset), emuIn(7.5-inset-t), emuIn(arm), emuIn(t), color)
	pill(slide, emuIn(inset), emuIn(7.5-inset-arm), emuIn(t), emuIn(arm), color)
	pill(slide, emuIn(13.333-inset-arm), emuIn(7.5-inset-t), emuIn(arm), emuIn(t), color)
	pill(slide, emuIn(13.333-inset-t), emuIn(7.5-inset-arm), emuIn(t), emuIn(arm), color)
}

// deckVisualSeed derives a deterministic non-negative integer seed from a
// style ID so each custom generated PPT style receives distinct placement.
func deckVisualSeed(id string) int {
	var sum uint32
	for i := 0; i < len(id); i++ {
		sum = sum*31 + uint32(id[i]) + uint32(i)
	}
	return int(sum & 0x7fffffff)
}

// paintCustomPPTOrganicAccent layers subtle, natural, asymmetric graphic
// flourishes onto custom (non-builtin) PPT covers so generated templates look
// richly composed and human-designed rather than rigidly mechanical.
// All placements stay clear of cards and the bottom-right page mark.
func paintCustomPPTOrganicAccent(slide *ppt.Slide, theme deckTheme) {
	if slide == nil || theme.id == "" || builtinStyleTaken(theme.id) {
		return
	}
	if theme.motif == motifDashboard {
		return
	}
	variant := deckVisualSeed(theme.id) % 4
	base := theme.paper
	if theme.coverDark || theme.motif == motifAurora {
		base = theme.navy
	}
	tintA := blend(theme.accent, base, 0.78)
	tintG := blend(theme.gold, base, 0.80)
	tintN := blend(theme.navy2, base, 0.84)

	switch variant {
	case 0:
		// Sweeping dual curved ribbons tucked along the top-right edge + quiet bottom dot echo.
		gradBlockArc(slide, emuIn(9.8), emuIn(-2.2), emuIn(5.0), emuIn(5.0), 105, 225, 9000, tintA, tintG, 35)
		gradBlockArc(slide, emuIn(10.7), emuIn(-1.4), emuIn(3.4), emuIn(3.4), 115, 235, 8000, tintN, tintA, 120)
		softDotRow(slide, emuIn(8.8), emuIn(7.08), emuIn(0.06), emuIn(0.12), 5, tintG)
	case 1:
		// Soft concentric rings in the quiet bottom-center-left margin, clear of the page number.
		concentricRings(slide, emuIn(6.65), emuIn(7.35), emuIn(0.75), emuIn(0.45), 2, theme.accent, base)
		oval(slide, emuIn(5.78), emuIn(7.04), emuIn(0.12), emuIn(0.12), blend(theme.gold, base, 0.35))
		softPillCluster(slide, emuIn(2.35), emuIn(7.04), emuIn(0.045), emuIn(0.06), []float64{0.95, 0.52}, tintA, tintG)
	case 2:
		// Gentle low-profile curved hill wash hugging the center-bottom margin below cards.
		oval(slide, emuIn(4.6), emuIn(6.95), emuIn(5.6), emuIn(1.5), tintN)
		oval(slide, emuIn(6.4), emuIn(7.08), emuIn(4.2), emuIn(1.3), tintA)
		softDotRow(slide, emuIn(3.3), emuIn(7.10), emuIn(0.06), emuIn(0.12), 4, tintG)
	default:
		// Delicate editorial arc swoosh in the upper-right + small corner mark clear of page number.
		gradBlockArc(slide, emuIn(10.4), emuIn(-1.6), emuIn(4.2), emuIn(4.2), 95, 205, 9500, tintG, tintA, 135)
		softWedge(slide, emuIn(9.8), emuIn(6.88), emuIn(0.95), emuIn(0.95), 180, 270, tintN)
		hexBadge(slide, emuIn(10.55), emuIn(6.98), emuIn(0.16), blend(theme.gold, base, 0.42))
	}
}

