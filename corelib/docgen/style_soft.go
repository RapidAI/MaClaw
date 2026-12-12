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

// pdfPill fills a bar whose ends are fully rounded: the rule and accent bar
// of the soft vocabulary.
func pdfPill(pdf *gopdf.GoPdf, hex string, x, y, w, h float64) {
	if pdf == nil || w <= 0 || h <= 0 {
		return
	}
	if h > w {
		h = w
	}
	pdfRoundRect(pdf, hex, x, y, w, h, h/2)
}

// pdfRoundFrame strokes a rounded rectangle outline.
func pdfRoundFrame(pdf *gopdf.GoPdf, hex string, x, y, w, h, r, widthPt float64) {
	if pdf == nil || w <= 0 || h <= 0 {
		return
	}
	rgb := mustRGB(hex)
	pdf.SetStrokeColor(rgb[0], rgb[1], rgb[2])
	pdf.SetLineWidth(widthPt)
	r = pdfRadius(w, h, r)
	if r <= 0 {
		pdf.RectFromUpperLeftWithStyle(x, y, w, h, "D")
		return
	}
	pdf.Polygon(pdfRoundPoints(x, y, w, h, r), "D")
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
