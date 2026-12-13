package docgen

import (
	"math"

	gopdf "github.com/VantageDataChat/GoPDF2"
)

// Soft geometry for the PDF templates.
//
// The page chrome and the cover are painted as vectors, and every motif used
// to draw them as hard rectangles and square-ended bars. These helpers give
// the PDF catalog the same rounded vocabulary the PPT templates use: panels
// round, rules end in a cap, and arcs carry the decoration.
//
// The drawing space is upper-left origin, the same space coverFill and the
// polygon marks use, so these compose with the existing vocabulary.

// pdfRadius caps a corner radius at half the shape short side, which is all
// a rounded rectangle can actually round.
func pdfRadius(w, h, r float64) float64 {
	if r <= 0 {
		return 0
	}
	short := w
	if h < short {
		short = h
	}
	if max := short / 2; r > max {
		return max
	}
	return r
}

// pdfRoundPoints returns the outline of a rounded rectangle as a closed path.
// Corners are sampled as arcs, so the curve is smooth rather than stepped.
func pdfRoundPoints(x, y, w, h, r float64) []gopdf.Point {
	const steps = 8
	pts := make([]gopdf.Point, 0, 4*(steps+2))
	add := func(px, py float64) { pts = append(pts, gopdf.Point{X: px, Y: py}) }
	arc := func(cx, cy, a0, a1 float64) {
		for i := 0; i <= steps; i++ {
			a := (a0 + (a1-a0)*float64(i)/steps) * math.Pi / 180
			add(cx+r*math.Cos(a), cy+r*math.Sin(a))
		}
	}
	add(x+r, y)
	add(x+w-r, y)
	arc(x+w-r, y+r, -90, 0)
	add(x+w, y+h-r)
	arc(x+w-r, y+h-r, 0, 90)
	add(x+r, y+h)
	arc(x+r, y+h-r, 90, 180)
	add(x, y+r)
	arc(x+r, y+r, 180, 270)
	return pts
}

// pdfRoundRect fills a rounded rectangle.
func pdfRoundRect(pdf *gopdf.GoPdf, hex string, x, y, w, h, r float64) {
	if pdf == nil || w <= 0 || h <= 0 {
		return
	}
	r = pdfRadius(w, h, r)
	if r <= 0 {
		coverFill(pdf, hex, x, y, w, h)
		return
	}
	pdfPoly(pdf, pdfRoundPoints(x, y, w, h, r), hex)
}

// pdfRoundEdge says which pair of corners a rounded rectangle rounds.
//
// pdfRoundRect rounds all four, which bites a white notch out of a page
// edge whenever the shape sits flush against one. A band on a page edge
// rounds only the corners on its free side; the corners that meet the page
// edge stay square so the page corner is covered.
type pdfRoundEdge int

const (
	pdfRoundEdgeNone pdfRoundEdge = iota
	pdfRoundEdgeTop
	pdfRoundEdgeBottom
)

// pdfRoundPointsEdge returns the outline of a rounded rectangle that rounds
// only the top pair or only the bottom pair of corners.
func pdfRoundPointsEdge(x, y, w, h, r float64, edge pdfRoundEdge) []gopdf.Point {
	const steps = 8
	pts := make([]gopdf.Point, 0, 4*(steps+2))
	add := func(px, py float64) { pts = append(pts, gopdf.Point{X: px, Y: py}) }
	arc := func(cx, cy, a0, a1 float64) {
		for i := 0; i <= steps; i++ {
			a := (a0 + (a1-a0)*float64(i)/steps) * math.Pi / 180
			add(cx+r*math.Cos(a), cy+r*math.Sin(a))
		}
	}
	switch edge {
	case pdfRoundEdgeTop:
		add(x, y+r)
		arc(x+r, y+r, 180, 270)
		add(x+w-r, y)
		arc(x+w-r, y+r, 270, 360)
		add(x+w, y+h)
		add(x, y+h)
	case pdfRoundEdgeBottom:
		add(x, y)
		add(x+w, y)
		add(x+w, y+h-r)
		arc(x+w-r, y+h-r, 0, 90)
		add(x+r, y+h)
		arc(x+r, y+h-r, 90, 180)
		add(x, y+r)
	default:
		add(x+r, y)
		add(x+w-r, y)
		arc(x+w-r, y+r, -90, 0)
		add(x+w, y+h-r)
		arc(x+w-r, y+h-r, 0, 90)
		add(x+r, y+h)
		arc(x+r, y+h-r, 90, 180)
		add(x, y+r)
		arc(x+r, y+r, 180, 270)
	}
	return pts
}

// pdfRoundRectEdge fills a rectangle that rounds only the top pair or only
// the bottom pair of corners. A strip flush against a page edge uses this:
// the free end keeps its curve and the page end stays square, so the page
// corner carries no white notch.
func pdfRoundRectEdge(pdf *gopdf.GoPdf, hex string, x, y, w, h, r float64, edge pdfRoundEdge) {
	if pdf == nil || w <= 0 || h <= 0 {
		return
	}
	r = pdfRadius(w, h, r)
	if r <= 0 {
		coverFill(pdf, hex, x, y, w, h)
		return
	}
	pdfPoly(pdf, pdfRoundPointsEdge(x, y, w, h, r, edge), hex)
}

// pdfPill fills a bar whose ends are fully rounded: the rule and accent bar
// of the soft vocabulary.
//
// The bar keeps the width and height it is given in either orientation — a
// vertical marker bar stays a tall capsule instead of collapsing into a dot —
// and the radius is half the short side, so both ends are true semicircles.
func pdfPill(pdf *gopdf.GoPdf, hex string, x, y, w, h float64) {
	if pdf == nil || w <= 0 || h <= 0 {
		return
	}
	r := w / 2
	if h/2 < r {
		r = h / 2
	}
	pdfRoundRect(pdf, hex, x, y, w, h, r)
}

// pdfArc strokes an arc of a circle. The angle runs clockwise on the page
// (0 at the right, 90 at the bottom), matching the upper-left space.
func pdfArc(pdf *gopdf.GoPdf, hex string, cx, cy, r, startDeg, endDeg, widthPt float64) {
	if pdf == nil || r <= 0 {
		return
	}
	const steps = 48
	pts := make([]gopdf.Point, 0, steps+1)
	for i := 0; i <= steps; i++ {
		a := (startDeg + (endDeg-startDeg)*float64(i)/steps) * math.Pi / 180
		pts = append(pts, gopdf.Point{X: cx + r*math.Cos(a), Y: cy + r*math.Sin(a)})
	}
	rgb := mustRGB(hex)
	pdf.SetStrokeColor(rgb[0], rgb[1], rgb[2])
	pdf.SetLineWidth(widthPt)
	pdf.Polyline(pts)
}

// pdfDot draws a small filled circle — the soft sibling of the square dot
// the cover marks use.
func pdfDot(pdf *gopdf.GoPdf, hex string, cx, cy, r float64) {
	if pdf == nil || r <= 0 {
		return
	}
	rgb := mustRGB(hex)
	pdf.SetFillColor(rgb[0], rgb[1], rgb[2])
	pdf.Oval(cx-r, cy-r, cx+r, cy+r)
}
// pdfCurveRule draws a bowed hairline divider: the ends stay on y and the
// middle dips by depth. A bowed rule reads as drawn, a straight one reads
// as a table boundary.
func pdfCurveRule(pdf *gopdf.GoPdf, hex string, x, y, w, depth, widthPt float64) {
	if pdf == nil || w <= 0 {
		return
	}
	if depth <= 0 {
		pdfPill(pdf, hex, x, y, w, widthPt)
		return
	}
	const steps = 32
	pts := make([]gopdf.Point, 0, steps+1)
	for i := 0; i <= steps; i++ {
		t := float64(i) / steps
		px := x + w*t
		py := y + depth*math.Sin(math.Pi*t)
		pts = append(pts, gopdf.Point{X: px, Y: py})
	}
	rgb := mustRGB(hex)
	pdf.SetStrokeColor(rgb[0], rgb[1], rgb[2])
	pdf.SetLineWidth(widthPt)
	pdf.Polyline(pts)
}

// pdfBandCurve fills a band whose free (lower) edge is a shallow arc.
//
// A band that sits on a page edge cannot round its corners — the corners
// meet the page edge, and rounding one bites a white notch out of the page
// corner. The free end of a band is its edge, not its corners, and an edge
// can curve without touching the page. This is the shape that replaces a
// dead-straight horizontal cut across the top of a page.
func pdfBandCurve(pdf *gopdf.GoPdf, hex string, x, y, w, h, depth float64) {
	if pdf == nil || w <= 0 || h <= 0 {
		return
	}
	if depth <= 0 {
		coverFill(pdf, hex, x, y, w, h)
		return
	}
	const steps = 32
	pts := make([]gopdf.Point, 0, steps+3)
	pts = append(pts, gopdf.Point{X: x, Y: y}, gopdf.Point{X: x + w, Y: y})
	// The free edge runs from the right corner back to the left one and
	// rises by depth in the middle.
	for i := 0; i <= steps; i++ {
		t := float64(i) / float64(steps)
		pts = append(pts, gopdf.Point{X: x + w - t*w, Y: y + h - depth*math.Sin(math.Pi*t)})
	}
	pdfPoly(pdf, pts, hex)
}

// pdfRibbon fills a curved band between two radii: the soft replacement for
// a hard diagonal band or a straight-edged flag.
func pdfRibbon(pdf *gopdf.GoPdf, hex string, cx, cy, rIn, rOut, startDeg, endDeg float64) {
	if pdf == nil || rOut <= 0 || rIn < 0 || rIn >= rOut {
		return
	}
	const steps = 48
	pts := make([]gopdf.Point, 0, 2*steps+2)
	for i := 0; i <= steps; i++ {
		a := (startDeg + (endDeg-startDeg)*float64(i)/steps) * math.Pi / 180
		pts = append(pts, gopdf.Point{X: cx + rOut*math.Cos(a), Y: cy + rOut*math.Sin(a)})
	}
	for i := steps; i >= 0; i-- {
		a := (startDeg + (endDeg-startDeg)*float64(i)/steps) * math.Pi / 180
		pts = append(pts, gopdf.Point{X: cx + rIn*math.Cos(a), Y: cy + rIn*math.Sin(a)})
	}
	pdfPoly(pdf, pts, hex)
}

// pdfBlob fills an organic blob: a circle with a smooth, deterministic
// wobble. It is the soft counterpoint to a hard-edged color block.
func pdfBlob(pdf *gopdf.GoPdf, hex string, cx, cy, r, wobble, phase float64) {
	if pdf == nil || r <= 0 {
		return
	}
	const steps = 72
	pts := make([]gopdf.Point, 0, steps)
	for i := 0; i < steps; i++ {
		a := 2 * math.Pi * float64(i) / steps
		rr := r * (1 + wobble*math.Sin(3*a+phase) + wobble*0.45*math.Cos(5*a-phase*1.7))
		pts = append(pts, gopdf.Point{X: cx + rr * math.Cos(a), Y: cy + rr * math.Sin(a)})
	}
	pdfPoly(pdf, pts, hex)
}

// pdfDotRow draws a row of dots: the soft punctuation after a rule.
func pdfDotRow(pdf *gopdf.GoPdf, hex string, x, y, d, gap float64, n int) {
	if pdf == nil || d <= 0 || n <= 0 {
		return
	}
	for i := 0; i < n; i++ {
		pdfDot(pdf, hex, x+float64(i)*(d+gap)+d/2, y+d/2, d/2)
	}
}

