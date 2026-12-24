package agent

import (
	"math"
	"strings"

	lpdf "github.com/ledongthuc/pdf"
)

// PDFImageOverflow describes one embedded image whose rendered bounding box
// extends past its page's CropBox/MediaBox.
type PDFImageOverflow struct {
	Page       int     // 1-based page number
	ImageName  string  // PDF XObject name (e.g. "Im13")
	PageWidth  float64 // points
	PageHeight float64 // points
	ImgWidth   float64 // rendered width in points
	ImgHeight  float64 // rendered height in points
	OverflowX  float64 // max horizontal spill outside page box in points
	OverflowY  float64 // max vertical spill outside page box in points
}

const (
	pdfOverflowMaxPages       = 100
	pdfOverflowMaxStackDepth  = 256
	pdfOverflowMaxParentDepth = 32
	pdfOverflowMinImagePt     = 36.0
	pdfOverflowMinMarginPt    = 18.0
	pdfOverflowMarginRatio    = 0.03
)

// PDFOverflowImages inspects each page of data and reports embedded Image
// XObjects whose composed CTM bounding box spills outside the page's CropBox
// (or MediaBox) beyond bleed tolerance.
//
// Malformed or unparseable inputs return nil, nil so callers can treat this
// as a fail-open quality gate.
func PDFOverflowImages(data []byte) (overflows []PDFImageOverflow, err error) {
	if len(data) == 0 {
		return nil, nil
	}
	defer func() {
		if recover() != nil {
			overflows = nil
			err = nil
		}
	}()
	r := &pdfPageImageReader{data: data}
	n, nerr := r.numPages()
	if nerr != nil || n <= 0 {
		return nil, nil
	}
	if n > pdfOverflowMaxPages {
		n = pdfOverflowMaxPages
	}
	for pageIdx := 0; pageIdx < n; pageIdx++ {
		node, perr := r.pageNode(pageIdx + 1)
		if perr != nil || node == nil || node.dict.IsNull() {
			continue
		}
		llx, lly, urx, ury, ok := inheritedPageBox(node.dict)
		if !ok {
			continue
		}
		pageW := urx - llx
		pageH := ury - lly
		if pageW <= 0 || pageH <= 0 {
			continue
		}
		contents := node.dict.Key("Contents")
		if contents.IsNull() {
			continue
		}
		imageNames := pageImageXObjectNames(node.dict)
		if len(imageNames) == 0 {
			continue
		}
		tolX := math.Max(pdfOverflowMinMarginPt, pageW*pdfOverflowMarginRatio)
		tolY := math.Max(pdfOverflowMinMarginPt, pageH*pdfOverflowMarginRatio)
		for _, draw := range collectImageDraws(contents, imageNames) {
			minX, maxX, minY, maxY := ctmUnitSquareBounds(draw.ctm)
			imgW := maxX - minX
			imgH := maxY - minY
			if imgW < pdfOverflowMinImagePt || imgH < pdfOverflowMinImagePt {
				continue
			}
			ovX := math.Max(llx-minX, maxX-urx)
			ovY := math.Max(lly-minY, maxY-ury)
			if ovX <= tolX && ovY <= tolY {
				continue
			}
			if ovX < 0 {
				ovX = 0
			}
			if ovY < 0 {
				ovY = 0
			}
			overflows = append(overflows, PDFImageOverflow{
				Page:       pageIdx + 1,
				ImageName:  draw.name,
				PageWidth:  pageW,
				PageHeight: pageH,
				ImgWidth:   imgW,
				ImgHeight:  imgH,
				OverflowX:  ovX,
				OverflowY:  ovY,
			})
		}
	}
	return overflows, nil
}

type pdfImageDraw struct {
	name string
	ctm  scanCTM
}

func collectImageDraws(contents lpdf.Value, imageNames map[string]bool) (draws []pdfImageDraw) {
	defer func() {
		if recover() != nil {
			draws = nil
		}
	}()
	ctm := scanCTMIdent()
	var saved []scanCTM
	lpdf.Interpret(contents, func(stk *lpdf.Stack, op string) {
		switch op {
		case "q":
			clearPDFStack(stk)
			if len(saved) < pdfOverflowMaxStackDepth {
				saved = append(saved, ctm)
			}
		case "Q":
			clearPDFStack(stk)
			if n := len(saved); n > 0 {
				ctm = saved[n-1]
				saved = saved[:n-1]
			}
		case "cm":
			if stk.Len() < 6 {
				clearPDFStack(stk)
				return
			}
			f := stk.Pop().Float64()
			e := stk.Pop().Float64()
			d := stk.Pop().Float64()
			c := stk.Pop().Float64()
			b := stk.Pop().Float64()
			a := stk.Pop().Float64()
			clearPDFStack(stk)
			if !isFiniteFloat(a) || !isFiniteFloat(b) || !isFiniteFloat(c) ||
				!isFiniteFloat(d) || !isFiniteFloat(e) || !isFiniteFloat(f) {
				return
			}
			ctm = (scanCTM{a: a, b: b, c: c, d: d, e: e, f: f}).mul(ctm)
		case "Do":
			if stk.Len() < 1 {
				return
			}
			name := strings.TrimPrefix(stk.Pop().Name(), "/")
			clearPDFStack(stk)
			if name == "" || !imageNames[name] {
				return
			}
			draws = append(draws, pdfImageDraw{name: name, ctm: ctm})
		default:
			clearPDFStack(stk)
		}
	})
	return draws
}

// clearPDFStack drains the interpreter stack without allocating a slice.
func clearPDFStack(stk *lpdf.Stack) {
	for stk.Len() > 0 {
		stk.Pop()
	}
}

func isFiniteFloat(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func ctmUnitSquareBounds(m scanCTM) (minX, maxX, minY, maxY float64) {
	xs := [4]float64{m.e, m.e + m.a, m.e + m.c, m.e + m.a + m.c}
	ys := [4]float64{m.f, m.f + m.b, m.f + m.d, m.f + m.b + m.d}
	minX, maxX = xs[0], xs[0]
	minY, maxY = ys[0], ys[0]
	for i := 1; i < 4; i++ {
		if xs[i] < minX {
			minX = xs[i]
		}
		if xs[i] > maxX {
			maxX = xs[i]
		}
		if ys[i] < minY {
			minY = ys[i]
		}
		if ys[i] > maxY {
			maxY = ys[i]
		}
	}
	return minX, maxX, minY, maxY
}

// inheritedPageBox returns CropBox if present on the page or an ancestor,
// falling back to MediaBox.
func inheritedPageBox(v lpdf.Value) (llx, lly, urx, ury float64, ok bool) {
	for _, key := range []string{"CropBox", "MediaBox"} {
		for depth, cur := 0, v; depth < pdfOverflowMaxParentDepth && !cur.IsNull(); depth, cur = depth+1, cur.Key("Parent") {
			box := cur.Key(key)
			if box.Kind() != lpdf.Array || box.Len() < 4 {
				continue
			}
			x0 := box.Index(0).Float64()
			y0 := box.Index(1).Float64()
			x1 := box.Index(2).Float64()
			y1 := box.Index(3).Float64()
			if x1 < x0 {
				x0, x1 = x1, x0
			}
			if y1 < y0 {
				y0, y1 = y1, y0
			}
			if x1-x0 <= 0 || y1-y0 <= 0 {
				continue
			}
			return x0, y0, x1, y1, true
		}
	}
	return 0, 0, 0, 0, false
}

// pageImageXObjectNames returns the set of XObject names (without leading "/")
// on the page's Resources (or inherited Resources) whose /Subtype is /Image.
func pageImageXObjectNames(pageDict lpdf.Value) map[string]bool {
	var res lpdf.Value
	for depth, cur := 0, pageDict; depth < pdfOverflowMaxParentDepth && !cur.IsNull(); depth, cur = depth+1, cur.Key("Parent") {
		r := cur.Key("Resources")
		if !r.IsNull() {
			res = r
			break
		}
	}
	if res.IsNull() {
		return nil
	}
	xobj := res.Key("XObject")
	if xobj.IsNull() || xobj.Kind() != lpdf.Dict {
		return nil
	}
	out := map[string]bool{}
	for _, key := range xobj.Keys() {
		val := xobj.Key(key)
		if val.IsNull() {
			continue
		}
		if strings.EqualFold(strings.TrimPrefix(val.Key("Subtype").Name(), "/"), "Image") {
			out[strings.TrimPrefix(key, "/")] = true
		}
	}
	return out
}
