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

