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

// pdfWaveBand fills a top-anchored band whose lower edge follows a smooth
// flowing S-wave instead of a straight cut or a symmetric single bow.
// amp is the wave amplitude (pt), cycles is the number of full crests across w,
// and phase shifts the wave horizontally (radians).
func pdfWaveBand(pdf *gopdf.GoPdf, hex string, x, y, w, h, amp, cycles, phase float64) {
	if pdf == nil || w <= 0 || h <= 0 {
		return
	}
	if amp <= 0 {
		coverFill(pdf, hex, x, y, w, h)
		return
	}
	const steps = 64
	pts := make([]gopdf.Point, 0, steps+3)
	pts = append(pts, gopdf.Point{X: x, Y: y}, gopdf.Point{X: x + w, Y: y})
	for i := 0; i <= steps; i++ {
		t := float64(i) / float64(steps)
		px := x + w - t*w
		py := y + h + amp*math.Sin(2*math.Pi*cycles*t+phase)
		pts = append(pts, gopdf.Point{X: px, Y: py})
	}
	pdfPoly(pdf, pts, hex)
}

// pdfLayeredWaveBand paints three overlapping flowing wave layers from back
// (lightest/widest) to front (primary color), giving covers and headers an
// editorial, magazine-grade depth with zero hard horizontal edges.
func pdfLayeredWaveBand(pdf *gopdf.GoPdf, navy, accent, gold string, x, y, w, h, amp, phase float64) {
	if pdf == nil || w <= 0 || h <= 0 {
		return
	}
	// Back translucent-effect wave (soft tint of accent)
	pdfWaveBand(pdf, blendHex(accent, "FFFFFF", 0.72), x, y, w, h+amp*1.15, amp*1.1, 1.05, phase+1.15)
	// Middle wave (soft blend of navy and gold/paper)
	pdfWaveBand(pdf, blendHex(navy, gold, 0.25), x, y, w, h+amp*0.52, amp*0.95, 0.95, phase+0.55)
	// Front primary wave
	pdfWaveBand(pdf, navy, x, y, w, h, amp, 0.85, phase)
}

// pdfWaveRule strokes a smooth flowing wave line across w with amplitude amp.
func pdfWaveRule(pdf *gopdf.GoPdf, hex string, x, y, w, amp, cycles, phase, widthPt float64) {
	if pdf == nil || w <= 0 {
		return
	}
	if amp <= 0 {
		pdfPill(pdf, hex, x, y, w, widthPt)
		return
	}
	const steps = 48
	pts := make([]gopdf.Point, 0, steps+1)
	for i := 0; i <= steps; i++ {
		t := float64(i) / float64(steps)
		px := x + w*t
		py := y + amp*math.Sin(2*math.Pi*cycles*t+phase)
		pts = append(pts, gopdf.Point{X: px, Y: py})
	}
	rgb := mustRGB(hex)
	pdf.SetStrokeColor(rgb[0], rgb[1], rgb[2])
	pdf.SetLineWidth(widthPt)
	pdf.Polyline(pts)
}

// pdfCurvedSidePanel fills a full-height left panel whose right edge sweeps
// smoothly in a vertical S-curve instead of ending in a rigid ruler line.
func pdfCurvedSidePanel(pdf *gopdf.GoPdf, hex string, w, h, sway, cycles, phase float64) {
	if pdf == nil || w <= 0 || h <= 0 {
		return
	}
	const steps = 64
	pts := make([]gopdf.Point, 0, steps+3)
	pts = append(pts, gopdf.Point{X: 0, Y: 0})
	for i := 0; i <= steps; i++ {
		t := float64(i) / float64(steps)
		px := w + sway*math.Sin(2*math.Pi*cycles*t+phase)
		py := h * t
		pts = append(pts, gopdf.Point{X: px, Y: py})
	}
	pts = append(pts, gopdf.Point{X: 0, Y: h})
	pdfPoly(pdf, pts, hex)
}

// pdfCurvedSideStroke strokes a smooth vertical wave along the right edge of
// a curved side panel, creating a lit accent seam.
func pdfCurvedSideStroke(pdf *gopdf.GoPdf, hex string, w, h, sway, cycles, phase, widthPt float64) {
	if pdf == nil || w <= 0 || h <= 0 {
		return
	}
	const steps = 64
	pts := make([]gopdf.Point, 0, steps+1)
	for i := 0; i <= steps; i++ {
		t := float64(i) / float64(steps)
		px := w + sway*math.Sin(2*math.Pi*cycles*t+phase)
		py := h * t
		pts = append(pts, gopdf.Point{X: px, Y: py})
	}
	rgb := mustRGB(hex)
	pdf.SetStrokeColor(rgb[0], rgb[1], rgb[2])
	pdf.SetLineWidth(widthPt)
	pdf.Polyline(pts)
}

// pdfBottomWave fills a wave anchored to the bottom edge of the page, rising
// smoothly upward with layered flowing crests.
func pdfBottomWave(pdf *gopdf.GoPdf, hex string, pageW, pageH, baseH, amp, cycles, phase float64) {
	if pdf == nil || pageW <= 0 || baseH <= 0 {
		return
	}
	const steps = 64
	pts := make([]gopdf.Point, 0, steps+3)
	pts = append(pts, gopdf.Point{X: 0, Y: pageH})
	for i := 0; i <= steps; i++ {
		t := float64(i) / float64(steps)
		px := pageW * t
		py := pageH - baseH - amp*math.Sin(2*math.Pi*cycles*t+phase)
		pts = append(pts, gopdf.Point{X: px, Y: py})
	}
	pts = append(pts, gopdf.Point{X: pageW, Y: pageH})
	pdfPoly(pdf, pts, hex)
}

// pdfConcentricArcs strokes n nested arcs radiating from (cx, cy), adding
// architectural rhythm without heavy solid blocks.
func pdfConcentricArcs(pdf *gopdf.GoPdf, hex, bg string, cx, cy, r0, step float64, n int, startDeg, endDeg, widthPt float64) {
	if pdf == nil || n <= 0 || r0 <= 0 {
		return
	}
	for i := 0; i < n; i++ {
		t := float64(i) / float64(max(1, n))
		c := blendHex(hex, bg, 0.25+0.55*t)
		pdfArc(pdf, c, cx, cy, r0+float64(i)*step, startDeg, endDeg, widthPt)
	}
}

// pdfPillCluster draws staggered horizontal rounded pills, giving covers a
// contemporary editorial texture that feels light and dynamic.
func pdfPillCluster(pdf *gopdf.GoPdf, primary, secondary string, x, y, h, gap float64, lengths []float64) {
	if pdf == nil || len(lengths) == 0 {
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
		pdfPill(pdf, c, x, y+float64(i)*(h+gap), l, h)
	}
}

// pdfSoftMountainRange fills a smooth rolling peak silhouette using raised
// Gaussian-like ridges instead of razor-sharp triangles.
func pdfSoftMountainRange(pdf *gopdf.GoPdf, hex string, x, baseY, w, peakH float64, centerT, spread float64) {
	if pdf == nil || w <= 0 || peakH <= 0 || spread <= 0 {
		return
	}
	const steps = 48
	pts := make([]gopdf.Point, 0, steps+3)
	pts = append(pts, gopdf.Point{X: x, Y: baseY})
	for i := 0; i <= steps; i++ {
		t := float64(i) / float64(steps)
		d := (t - centerT) / spread
		ridge := math.Exp(-d * d * 2.2)
		px := x + w*t
		py := baseY - peakH*ridge
		pts = append(pts, gopdf.Point{X: px, Y: py})
	}
	pts = append(pts, gopdf.Point{X: x + w, Y: baseY})
	pdfPoly(pdf, pts, hex)
}

// pdfSoftCornerBrackets draws rounded L-shaped corner brackets using arcs and
// pill caps, replacing hard 90-degree rectangular ticks.
func pdfSoftCornerBrackets(pdf *gopdf.GoPdf, layout pdfPageLayout, hex string, inset, arm, r, widthPt float64) {
	if pdf == nil {
		return
	}
	rgb := mustRGB(hex)
	pdf.SetStrokeColor(rgb[0], rgb[1], rgb[2])
	pdf.SetLineWidth(widthPt)
	drawCorner := func(cx, cy, sx, sy float64) {
		const steps = 10
		pts := make([]gopdf.Point, 0, steps+3)
		pts = append(pts, gopdf.Point{X: cx + sx*arm, Y: cy})
		for i := 0; i <= steps; i++ {
			a := float64(i) / float64(steps) * (math.Pi / 2)
			px := cx + sx*r - sx*r*math.Sin(a)
			py := cy + sy*r - sy*r*math.Cos(a)
			pts = append(pts, gopdf.Point{X: px, Y: py})
		}
		pts = append(pts, gopdf.Point{X: cx, Y: cy + sy*arm})
		pdf.Polyline(pts)
	}
	drawCorner(inset, inset, 1, 1)
	drawCorner(layout.pageW-inset, inset, -1, 1)
	drawCorner(inset, layout.pageH-inset, 1, -1)
	drawCorner(layout.pageW-inset, layout.pageH-inset, -1, -1)
}

// styleVisualSeed returns a deterministic small phase offset from style.ID so
// different styles sharing the same motif carry subtly distinct wave rhythms.
func styleVisualSeed(id string) float64 {
	var sum int
	for i := 0; i < len(id); i++ {
		sum += int(id[i]) * (i + 3)
	}
	return float64(sum%11) * 0.48
}

// styleVariant returns a uniform deterministic bucket in [0, n) from style.ID.
func styleVariant(id string, n int) int {
	if n <= 0 {
		return 0
	}
	var sum uint32
	for i := 0; i < len(id); i++ {
		sum = sum*31 + uint32(id[i]) + uint32(i)
	}
	return int(sum % uint32(n))
}

// paintCustomPDFOrganicLayer adds subtle, natural, asymmetric organic artwork
// behind custom (non-builtin) PDF covers so every generated template feels
// uniquely composed like a human designer's layout instead of a rigid AI copy.
func paintCustomPDFOrganicLayer(pdf *gopdf.GoPdf, layout pdfPageLayout, style Style) {
	if pdf == nil || style.ID == "" {
		return
	}
	seed := styleVisualSeed(style.ID)
	variant := styleVariant(style.ID, 4)

	tintAccent := blendHex(style.Colors.Accent, "FFFFFF", 0.91)
	tintGold := blendHex(style.Colors.Gold, "FFFFFF", 0.89)
	tintNavy := blendHex(style.Colors.Navy, "FFFFFF", 0.93)

	switch variant {
	case 0:
		// Flowing botanical-like blobs on opposite diagonal corners + soft arc.
		pdfBlob(pdf, tintGold, layout.pageW*0.86, layout.pageH*0.58, 92, 0.22, seed)
		pdfBlob(pdf, tintAccent, layout.pageW*0.16, layout.pageH*0.76, 74, 0.20, seed+1.9)
		pdfConcentricArcs(pdf, style.Colors.Gold, "FFFFFF", layout.pageW*0.82, layout.pageH*0.72, 68, 22, 3, 140, 290, 0.7)
		pdfDotRow(pdf, blendHex(style.Colors.Accent, "FFFFFF", 0.72), layout.marginX+12, layout.pageH-138, 3.0, 10, 6)
	case 1:
		// Asymmetric ribbon swoosh + soft pebble cluster.
		pdfRibbon(pdf, tintAccent, layout.pageW*0.92, layout.pageH*0.64, 105, 145, 145, 255)
		pdfRibbon(pdf, tintGold, layout.pageW*0.92, layout.pageH*0.64, 72, 92, 160, 265)
		pdfBlob(pdf, tintNavy, layout.pageW*0.24, layout.pageH*0.84, 62, 0.18, seed+0.7)
		pdfDotGrid(pdf, layout.pageW-132, layout.pageH-205, 2.4, 9.5, 5, 3, blendHex(style.Colors.Navy, "FFFFFF", 0.78))
	case 2:
		// Layered sweeping wave wash along lower paper + floating soft pill marks.
		pdfBottomWave(pdf, tintNavy, layout.pageW, layout.pageH, 128, 26, 0.85, seed)
		pdfBottomWave(pdf, tintGold, layout.pageW, layout.pageH, 86, 18, 1.15, seed+1.2)
		pdfConcentricArcs(pdf, style.Colors.Accent, "FFFFFF", layout.marginX+20, layout.pageH*0.68, 52, 20, 3, -55, 75, 0.65)
		pdfPillCluster(pdf, blendHex(style.Colors.Accent, "FFFFFF", 0.76), blendHex(style.Colors.Gold, "FFFFFF", 0.74), layout.pageW-126, layout.pageH-158, 3.6, 6.0, []float64{58, 38, 48})
	default:
		// Soft hill contour + organic watercolor-like off-center halo + wave line.
		pdfSoftMountainRange(pdf, tintNavy, 0, layout.pageH, layout.pageW*0.72, 96, 0.28, 0.36)
		pdfSoftMountainRange(pdf, tintAccent, layout.pageW*0.32, layout.pageH, layout.pageW*0.68, 84, 0.72, 0.34)
		pdfBlob(pdf, tintGold, layout.pageW*0.76, layout.pageH*0.56, 68, 0.21, seed+2.3)
		pdfWaveRule(pdf, blendHex(style.Colors.Gold, "FFFFFF", 0.68), layout.marginX, layout.pageH-172, layout.contentW*0.42, 4.2, 1.8, seed, 1.1)
	}
}

