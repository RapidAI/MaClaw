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
	softRadiusChip  = 0.10 // chips, dots, small badges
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

// softBar draws a value bar — a chart column or a progress track — with
// rounded ends.
func softBar(slide *ppt.Slide, x, y, w, h int64, color ppt.Color) {
	pill(slide, x, y, w, h, color)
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

// arcCorner draws the quarter arc that hugs one corner of a box. It is the
// cheapest way to give a cover a curve: a line that enters and leaves the
// page, never a closed shape the eye has to decode.
func arcCorner(slide *ppt.Slide, x, y, w, h int64, corner string, color ppt.Color, widthPt int) {
	var start, end float64
	switch corner {
	case "top-left":
		start, end = 180, 270
	case "top-right":
		start, end = 270, 360
	case "bottom-left":
		start, end = 90, 180
	default:
		start, end = 0, 90
	}
	arcStroke(slide, x, y, w, h, start, end, color, widthPt)
}

// arcSweep draws a wide arc that crosses a page, the long curve that carries
// a cover's tension. The caller positions the box so the visible part of the
// sweep lands where it wants it.
func arcSweep(slide *ppt.Slide, x, y, w, h int64, startDeg, endDeg float64, color ppt.Color, widthPt int) {
	arcStroke(slide, x, y, w, h, startDeg, endDeg, color, widthPt)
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
