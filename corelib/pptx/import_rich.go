package pptx

import (
	"archive/zip"
	"bytes"
	"fmt"
	"image"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	ppt "github.com/Vantagics/GoPPT"
)

const relationshipTypeImage = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/image"

// validateImportedOutlineRich rejects malformed charts/tables/images before
// any output bytes are written. Mirrors the native writer's early checks.
func validateImportedOutlineRich(outline Outline) error {
	for _, spec := range outline.Slides {
		if err := ValidateSlideCharts(spec.Charts); err != nil {
			return err
		}
		if err := ValidateSlideTables(spec.Tables); err != nil {
			return err
		}
		if len(spec.Images) > MaxSlideImages {
			return fmt.Errorf("pptx_slide_images_too_many: %d > %d", len(spec.Images), MaxSlideImages)
		}
	}
	return nil
}

type richSlideState struct {
	files          map[string][]byte
	slidePart      string
	relsName       string
	rels           []byte
	nextRel        int
	pkg            *importPackage
	consumedTables int
	consumedCharts int
	consumedImages int
}

// applyImportedRichContent fills the template's native tables, charts, and
// pictures from the outline page and injects any rich content the template
// has no slot for. Text was already replaced by fillSlideXML.
func applyImportedRichContent(files map[string][]byte, slidePart, relsName string, rels, slideXML []byte, spec ImportedSlideSlot, values fillValues, pkg *importPackage) ([]byte, []byte, error) {
	st := &richSlideState{
		files: files, slidePart: slidePart, relsName: relsName,
		rels: rels, nextRel: nextRelationshipID(rels), pkg: pkg,
	}
	raw := slideXML
	var err error
	if raw, err = st.fillTables(raw, spec, values); err != nil {
		return nil, nil, err
	}
	if raw, err = st.fillCharts(raw, spec, values); err != nil {
		return nil, nil, err
	}
	if raw, err = st.fillPictures(raw, spec, values); err != nil {
		return nil, nil, err
	}
	if raw, err = st.injectRemaining(raw, spec, values); err != nil {
		return nil, nil, err
	}
	return raw, st.rels, nil
}

func enclosingGraphicFrame(el *xElem) *xElem {
	for cur := el; cur != nil; cur = cur.parent {
		if cur.local == "graphicFrame" {
			return cur
		}
	}
	return nil
}

// shapeTransform reads the first xfrm's offset and extent under el.
func shapeTransform(el *xElem) (x, y, cx, cy int64) {
	if el == nil {
		return 0, 0, 0, 0
	}
	for _, xf := range el.findAll("xfrm") {
		off := childByLocal(xf, "off")
		ext := childByLocal(xf, "ext")
		if off == nil && ext == nil {
			continue
		}
		if off != nil {
			x, y = parseEMU(off.attr("x")), parseEMU(off.attr("y"))
		}
		if ext != nil {
			cx, cy = parseEMU(ext.attr("cx")), parseEMU(ext.attr("cy"))
		}
		return x, y, cx, cy
	}
	return 0, 0, 0, 0
}

func (st *richSlideState) fillTables(raw []byte, spec ImportedSlideSlot, values fillValues) ([]byte, error) {
	if len(spec.Tables) == 0 {
		return raw, nil
	}
	slots := append([]ImportedTableSlot(nil), spec.Tables...)
	sort.SliceStable(slots, func(i, j int) bool { return slots[i].Table < slots[j].Table })
	root, err := documentElement(raw)
	if err != nil {
		return nil, importErr("open", "这份 PPT 打不开（可能已加密或已损坏）")
	}
	tables := slideTableElems(root)
	type tableOp struct {
		frame *xElem
		tbl   *xElem
		fill  bool
		data  *OutlineTable
	}
	var ops []tableOp
	fillOrdinal := 0
	for _, slot := range slots {
		if slot.Table < 0 || slot.Table >= len(tables) {
			return nil, importErr("slots", "这份 PPT 的版式没能标成可填的模板")
		}
		frame := enclosingGraphicFrame(tables[slot.Table])
		if frame == nil {
			return nil, importErr("slots", "这份 PPT 的版式没能标成可填的模板")
		}
		op := tableOp{frame: frame, tbl: tables[slot.Table], fill: slot.Fill}
		if slot.Fill {
			if fillOrdinal < len(values.page.tables) {
				data := values.page.tables[fillOrdinal]
				op.data = &data
				st.consumedTables++
			}
			fillOrdinal++
		}
		ops = append(ops, op)
	}
	var edits []xmlEdit
	for _, op := range ops {
		if !op.fill {
			continue
		}
		if op.data == nil {
			edits = append(edits, xmlEdit{start: op.frame.start, end: op.frame.end})
			continue
		}
		newTbl, err := rebuildImportedTable(raw, op.frame, op.tbl, *op.data)
		if err != nil {
			return nil, err
		}
		edits = append(edits, xmlEdit{start: op.tbl.start, end: op.tbl.end, repl: newTbl})
	}
	return applyXMLEdits(raw, edits), nil
}

// rebuildImportedTable rewrites an a:tbl in place, preserving the template's
// table properties, column widths (or a scaled share when the column count
// changes), cell fills, borders, and text-run formatting. Row count and cell
// text come from the outline table.
func rebuildImportedTable(raw []byte, frame, tbl *xElem, data OutlineTable) ([]byte, error) {
	matrix := tableMatrix(data)
	if len(matrix) == 0 {
		return nil, fmt.Errorf("pptx_table_rows_required")
	}
	rows := len(matrix)
	cols := len(matrix[0])
	for r := range matrix {
		if len(matrix[r]) > cols {
			cols = len(matrix[r])
		}
	}
	prefix := tbl.prefix
	ap := "a:"
	if prefix != "" {
		ap = prefix + ":"
	}
	var b strings.Builder
	b.WriteString("<" + ap + "tbl>")
	if tblPr := childByLocal(tbl, "tblPr"); tblPr != nil {
		b.Write(raw[tblPr.start:tblPr.end])
	} else {
		b.WriteString("<" + ap + "tblPr firstRow=\"1\" bandRow=\"1\"/>")
	}
	var oldWidths []int64
	if grid := childByLocal(tbl, "tblGrid"); grid != nil {
		for _, gc := range grid.children {
			if gc.local == "gridCol" {
				oldWidths = append(oldWidths, parseEMU(gc.attr("w")))
			}
		}
	}
	_, _, extCX, extCY := shapeTransform(frame)
	totalW := int64(0)
	for _, w := range oldWidths {
		totalW += w
	}
	if totalW <= 0 {
		totalW = extCX
	}
	if totalW <= 0 {
		totalW = deckSlideWidth - 2*deckMarginX
	}
	widths := distributeTableSpan(totalW, cols, oldWidths)
	b.WriteString("<" + ap + "tblGrid>")
	for _, w := range widths {
		fmt.Fprintf(&b, "<%sgridCol w=\"%d\"/>", ap, w)
	}
	b.WriteString("</" + ap + "tblGrid>")
	var trs []*xElem
	var oldHeights []int64
	for _, c := range tbl.children {
		if c.local == "tr" {
			trs = append(trs, c)
			oldHeights = append(oldHeights, parseEMU(c.attr("h")))
		}
	}
	totalH := extCY
	if totalH <= 0 {
		for _, h := range oldHeights {
			totalH += h
		}
	}
	if totalH <= 0 {
		totalH = int64(rows) * deckInchEMU / 2
	}
	heights := distributeTableSpan(totalH, rows, oldHeights)
	var headerCell, bodyCell *xElem
	if len(trs) > 0 {
		headerCell = firstCellOfRow(trs[0])
	}
	if len(trs) > 1 {
		bodyCell = firstCellOfRow(trs[1])
	}
	if bodyCell == nil {
		bodyCell = headerCell
	}
	for r := 0; r < rows; r++ {
		fmt.Fprintf(&b, "<%str h=\"%d\">", ap, heights[r])
		for c := 0; c < cols; c++ {
			text := ""
			if c < len(matrix[r]) {
				text = matrix[r][c]
			}
			tpl := bodyCell
			if r == 0 {
				tpl = headerCell
			}
			b.WriteString(buildImportedTableCell(raw, tpl, ap, text))
		}
		b.WriteString("</" + ap + "tr>")
	}
	b.WriteString("</" + ap + "tbl>")
	return []byte(b.String()), nil
}

func firstCellOfRow(tr *xElem) *xElem {
	if tr == nil {
		return nil
	}
	for _, child := range tr.children {
		if child.local == "tc" {
			return child
		}
	}
	return nil
}

// distributeTableSpan returns count sizes summing to total. When the original
// sizes already match count they are reused verbatim; otherwise the span is
// split evenly (remainder on the last item).
func distributeTableSpan(total int64, count int, old []int64) []int64 {
	out := make([]int64, count)
	if count <= 0 {
		return out
	}
	if len(old) == count {
		sum := int64(0)
		valid := true
		for _, v := range old {
			if v <= 0 {
				valid = false
				break
			}
			sum += v
		}
		if valid && sum > 0 {
			used := int64(0)
			for i, v := range old {
				if i == count-1 {
					out[i] = total - used
				} else {
					out[i] = total * v / sum
					used += out[i]
				}
			}
			if out[count-1] < 1 {
				out[count-1] = 1
			}
			return out
		}
	}
	base := total / int64(count)
	if base < 1 {
		base = 1
	}
	for i := range out {
		out[i] = base
	}
	out[count-1] += total - base*int64(count)
	if out[count-1] < 1 {
		out[count-1] = 1
	}
	return out
}

func buildImportedTableCell(raw []byte, tpl *xElem, ap, text string) string {
	esc := escapeXMLText(strings.TrimSpace(text))
	if tpl == nil || tpl.selfClose {
		p := "<a:p>"
		if esc != "" {
			p += "<a:r><a:t>" + esc + "</a:t></a:r>"
		}
		p += "</a:p>"
		return "<a:tc><a:txBody><a:bodyPr/><a:lstStyle/>" + p + "</a:txBody><a:tcPr/></a:tc>"
	}
	cellPrefix := "a"
	if tpl.prefix != "" {
		cellPrefix = tpl.prefix
	}
	cp := cellPrefix + ":"
	startTag := stripTagAttrs(raw[tpl.start:tpl.innerStart], "gridSpan", "rowSpan", "hMerge", "vMerge")
	var bodyPr, lstStyle, pPr, rPr, tcPr string
	txBody := childByLocal(tpl, "txBody")
	if txBody != nil {
		if el := childByLocal(txBody, "bodyPr"); el != nil {
			bodyPr = string(raw[el.start:el.end])
		}
		if el := childByLocal(txBody, "lstStyle"); el != nil {
			lstStyle = string(raw[el.start:el.end])
		}
		var firstPara *xElem
		for _, child := range txBody.children {
			if child.local == "p" {
				firstPara = child
				break
			}
		}
		if firstPara != nil {
			if el := childByLocal(firstPara, "pPr"); el != nil {
				pPr = string(raw[el.start:el.end])
			}
			for _, child := range firstPara.children {
				if child.local == "r" {
					if el := childByLocal(child, "rPr"); el != nil {
						rPr = string(raw[el.start:el.end])
					}
					break
				}
			}
		}
	}
	if tc := childByLocal(tpl, "tcPr"); tc != nil {
		tcPr = string(raw[tc.start:tc.end])
	}
	if bodyPr == "" {
		bodyPr = "<" + cp + "bodyPr/>"
	}
	if lstStyle == "" {
		lstStyle = "<" + cp + "lstStyle/>"
	}
	if pPr == "" {
		pPr = "<" + cp + "pPr/>"
	}
	para := "<" + cp + "p>" + pPr
	if esc != "" {
		if rPr == "" {
			rPr = "<" + cp + "rPr lang=\"zh-CN\" dirty=\"0\"/>"
		}
		para += "<" + cp + "r>" + rPr + "<" + cp + "t>" + esc + "</" + cp + "t></" + cp + "r>"
	}
	para += "</" + cp + "p>"
	if tcPr == "" {
		tcPr = "<" + cp + "tcPr/>"
	}
	var b strings.Builder
	b.Write(startTag)
	b.WriteString("<" + cp + "txBody>" + bodyPr + lstStyle + para + "</" + cp + "txBody>")
	b.WriteString(tcPr)
	b.WriteString("</" + cp + "tc>")
	return b.String()
}

func (st *richSlideState) fillCharts(raw []byte, spec ImportedSlideSlot, values fillValues) ([]byte, error) {
	if len(spec.Charts) == 0 {
		return raw, nil
	}
	slots := append([]ImportedChartSlot(nil), spec.Charts...)
	sort.SliceStable(slots, func(i, j int) bool { return slots[i].Chart < slots[j].Chart })
	root, err := documentElement(raw)
	if err != nil {
		return nil, importErr("open", "这份 PPT 打不开（可能已加密或已损坏）")
	}
	refs := slideChartRefs(root)
	type chartOp struct {
		frame *xElem
		fill  bool
		chart *OutlineChart
	}
	var ops []chartOp
	fillOrdinal := 0
	for _, slot := range slots {
		if slot.Chart < 0 || slot.Chart >= len(refs) {
			return nil, importErr("slots", "这份 PPT 的版式没能标成可填的模板")
		}
		op := chartOp{frame: refs[slot.Chart].frame, fill: slot.Fill}
		if slot.Fill {
			if fillOrdinal < len(values.page.charts) {
				c := values.page.charts[fillOrdinal]
				op.chart = &c
				st.consumedCharts++
			}
			fillOrdinal++
		}
		ops = append(ops, op)
	}
	var edits []xmlEdit
	for _, op := range ops {
		if !op.fill {
			continue
		}
		if op.chart == nil {
			edits = append(edits, xmlEdit{start: op.frame.start, end: op.frame.end})
			continue
		}
		bx, by, bcx, bcy := shapeTransform(op.frame)
		if bcx <= 0 || bcy <= 0 {
			return nil, fmt.Errorf("pptx_slide_charts_no_room")
		}
		frag, err := st.donorChartFragment(*op.chart, bx, by, bcx, bcy)
		if err != nil {
			return nil, err
		}
		edits = append(edits, xmlEdit{start: op.frame.start, end: op.frame.end, repl: frag})
	}
	return applyXMLEdits(raw, edits), nil
}

func (st *richSlideState) fillPictures(raw []byte, spec ImportedSlideSlot, values fillValues) ([]byte, error) {
	if len(spec.Pictures) == 0 {
		return raw, nil
	}
	slots := append([]ImportedPictureSlot(nil), spec.Pictures...)
	sort.SliceStable(slots, func(i, j int) bool { return slots[i].Picture < slots[j].Picture })
	root, err := documentElement(raw)
	if err != nil {
		return nil, importErr("open", "这份 PPT 打不开（可能已加密或已损坏）")
	}
	pics := slidePics(root)
	type picOp struct {
		pic   *xElem
		fill  bool
		image *OutlineImage
	}
	var ops []picOp
	fillOrdinal := 0
	for _, slot := range slots {
		if slot.Picture < 0 || slot.Picture >= len(pics) {
			return nil, importErr("slots", "这份 PPT 的版式没能标成可填的模板")
		}
		op := picOp{pic: pics[slot.Picture], fill: slot.Fill}
		if slot.Fill {
			if fillOrdinal < len(values.page.images) {
				img := values.page.images[fillOrdinal]
				op.image = &img
				st.consumedImages++
			}
			fillOrdinal++
		}
		ops = append(ops, op)
	}
	var edits []xmlEdit
	for _, op := range ops {
		if !op.fill {
			continue
		}
		if op.image == nil {
			edits = append(edits, xmlEdit{start: op.pic.start, end: op.pic.end})
			continue
		}
		imgEdits, err := st.replacePictureEdits(raw, op.pic, *op.image)
		if err != nil {
			return nil, err
		}
		edits = append(edits, imgEdits...)
	}
	return applyXMLEdits(raw, edits), nil
}

// replacePictureEdits swaps the picture's image media for the outline image
// and resets the crop to a cover fit for the picture frame.
func (st *richSlideState) replacePictureEdits(raw []byte, pic *xElem, img OutlineImage) ([]xmlEdit, error) {
	body, cfgW, cfgH, ext, mime, err := readOutlineImageFile(img.Path)
	if err != nil {
		return nil, err
	}
	rID := fmt.Sprintf("rId%d", st.nextRel)
	st.nextRel++
	mediaName := nextMediaName(st.files, ext)
	st.files["ppt/media/"+mediaName] = body
	ensureDefaultContentType(st.files, ext, mime)
	st.rels = appendRelationship(st.rels, rID, relationshipTypeImage, relativeZipTarget("ppt/slides", "ppt/media/"+mediaName))
	blips := pic.findAll("blip")
	if len(blips) == 0 {
		return nil, importErr("slots", "这份 PPT 的版式没能标成可填的模板")
	}
	blip := blips[0]
	newTag := replaceTagAttr(raw[blip.start:blip.innerStart], "embed", rID)
	var edits []xmlEdit
	edits = append(edits, xmlEdit{start: blip.start, end: blip.innerStart, repl: newTag})
	var srcRect *xElem
	if rects := pic.findAll("srcRect"); len(rects) > 0 {
		srcRect = rects[0]
	}
	_, _, boxW, boxH := shapeTransform(pic)
	l, t, r, b := coverCrop(cfgW, cfgH, boxW, boxH)
	crop := ""
	if l+t+r+b > 0 {
		crop = fmt.Sprintf("<a:srcRect l=\"%d\" t=\"%d\" r=\"%d\" b=\"%d\"/>", l, t, r, b)
	}
	switch {
	case crop != "" && srcRect != nil:
		edits = append(edits, xmlEdit{start: srcRect.start, end: srcRect.end, repl: []byte(crop)})
	case crop != "" && srcRect == nil:
		edits = append(edits, xmlEdit{start: blip.end, end: blip.end, repl: []byte(crop)})
	case crop == "" && srcRect != nil:
		edits = append(edits, xmlEdit{start: srcRect.start, end: srcRect.end})
	}
	return edits, nil
}

func coverCrop(cfgW, cfgH, boxW, boxH int64) (l, t, r, b int) {
	if cfgW <= 0 || cfgH <= 0 || boxW <= 0 || boxH <= 0 {
		return 0, 0, 0, 0
	}
	imgRatio := float64(cfgW) / float64(cfgH)
	boxRatio := float64(boxW) / float64(boxH)
	const full = 100000.0
	switch {
	case imgRatio > boxRatio:
		each := int((1.0-boxRatio/imgRatio)/2.0*full + 0.5)
		return each, 0, each, 0
	case imgRatio < boxRatio:
		each := int((1.0-imgRatio/boxRatio)/2.0*full + 0.5)
		return 0, each, 0, each
	}
	return 0, 0, 0, 0
}

// injectRemaining adds outline tables/charts/images that no template slot
// consumed. It reserves a bottom band inside the template's body text area
// (shrinking the body text shapes above it) or the slide content area when
// the page has no body shape.
func (st *richSlideState) injectRemaining(raw []byte, spec ImportedSlideSlot, values fillValues) ([]byte, error) {
	if spec.Role != "content" {
		return raw, nil
	}
	page := values.page
	startT := st.consumedTables
	if startT > len(page.tables) {
		startT = len(page.tables)
	}
	startC := st.consumedCharts
	if startC > len(page.charts) {
		startC = len(page.charts)
	}
	startI := st.consumedImages
	if startI > len(page.images) {
		startI = len(page.images)
	}
	remTables := page.tables[startT:]
	remCharts := page.charts[startC:]
	remImages := page.images[startI:]
	if len(remTables)+len(remCharts)+len(remImages) == 0 {
		return raw, nil
	}
	root, err := documentElement(raw)
	if err != nil {
		return nil, importErr("open", "这份 PPT 打不开（可能已加密或已损坏）")
	}
	shapes := textShapes(root)
	bodyIdx := map[int]bool{}
	for _, t := range spec.Texts {
		if !t.Fill {
			continue
		}
		if t.Slot == "body" || strings.Contains(t.Template, "{body}") {
			bodyIdx[t.Shape] = true
		}
	}
	if len(bodyIdx) == 0 {
		for _, t := range spec.Texts {
			if !t.Fill {
				continue
			}
			switch t.Slot {
			case "title", "subtitle", "kicker", "date", "section_title", "section_index", "toc_item":
			default:
				bodyIdx[t.Shape] = true
			}
		}
	}
	type bodyShape struct {
		sp           *xElem
		x, y, cx, cy int64
	}
	var bodies []bodyShape
	for idx := range bodyIdx {
		if idx < 0 || idx >= len(shapes) {
			continue
		}
		x, y, cx, cy := shapeTransform(shapes[idx])
		if cx <= 0 || cy <= 0 {
			continue
		}
		bodies = append(bodies, bodyShape{sp: shapes[idx], x: x, y: y, cx: cx, cy: cy})
	}
	var region contentBox
	if len(bodies) > 0 {
		minX, minY := int64(1<<62), int64(1<<62)
		maxX, maxY := int64(0), int64(0)
		for _, b := range bodies {
			if b.x < minX {
				minX = b.x
			}
			if b.y < minY {
				minY = b.y
			}
			if b.x+b.cx > maxX {
				maxX = b.x + b.cx
			}
			if b.y+b.cy > maxY {
				maxY = b.y + b.cy
			}
		}
		region = contentBox{x: minX, y: minY, w: maxX - minX, h: maxY - minY}
	}
	if region.w <= 0 || region.h <= 0 {
		sw, sh := st.pkg.width, st.pkg.height
		if sw <= 0 || sh <= 0 {
			sw, sh = deckSlideWidth, deckSlideHeight
		}
		margin := emuIn(0.5)
		region = contentBox{x: margin, y: emuIn(1.5), w: sw - 2*margin, h: sh - emuIn(2.0)}
		if region.h < emuIn(1.5) {
			region.h = emuIn(1.5)
		}
	}
	band := region
	var edits []xmlEdit
	if len(bodies) > 0 && region.h >= emuIn(1.8) {
		bandH := region.h * 45 / 100
		if bandH < emuIn(1.4) {
			bandH = emuIn(1.4)
		}
		if bandH > region.h-emuIn(0.6) {
			bandH = region.h / 2
		}
		band = contentBox{x: region.x, y: region.y + region.h - bandH, w: region.w, h: bandH}
		gap := emuIn(0.12)
		for _, b := range bodies {
			if b.y >= band.y-gap {
				continue
			}
			newH := band.y - gap - b.y
			if newH < emuIn(0.45) || newH >= b.cy {
				continue
			}
			if extEl := firstTransformExt(b.sp); extEl != nil {
				newTag := replaceTagAttr(raw[extEl.start:extEl.innerStart], "cy", strconv.FormatInt(newH, 10))
				edits = append(edits, xmlEdit{start: extEl.start, end: extEl.innerStart, repl: newTag})
			}
		}
	}
	type richItem struct {
		kind  string
		table *OutlineTable
		chart *OutlineChart
		image *OutlineImage
	}
	var items []richItem
	for i := range remTables {
		t := remTables[i]
		items = append(items, richItem{kind: "table", table: &t})
	}
	for i := range remCharts {
		c := remCharts[i]
		items = append(items, richItem{kind: "chart", chart: &c})
	}
	for i := range remImages {
		img := remImages[i]
		items = append(items, richItem{kind: "image", image: &img})
	}
	gap := emuIn(0.12)
	n := len(items)
	cols := 1
	if n > 1 {
		cols = 2
	}
	rows := (n + cols - 1) / cols
	cellW := (band.w - int64(cols-1)*gap) / int64(cols)
	cellH := (band.h - int64(rows-1)*gap) / int64(rows)
	if cellW <= emuIn(0.5) || cellH <= emuIn(0.4) {
		return nil, fmt.Errorf("pptx_slide_rich_no_room")
	}
	maxID := maxShapeID(root)
	var fragments [][]byte
	for i, item := range items {
		r := i / cols
		c := i % cols
		cx := band.x + int64(c)*(cellW+gap)
		cy := band.y + int64(r)*(cellH+gap)
		var frag []byte
		var err error
		switch item.kind {
		case "chart":
			frag, err = st.donorChartFragment(*item.chart, cx, cy, cellW, cellH)
		case "table":
			frag, err = st.donorTableFragment(*item.table, cx, cy, cellW, cellH)
		case "image":
			frag, err = st.donorImageFragment(item.image.Path, cx, cy, cellW, cellH)
		}
		if err != nil {
			return nil, err
		}
		maxID++
		frag = rewriteFirstShapeID(frag, maxID)
		fragments = append(fragments, frag)
	}
	trees := root.findAll("spTree")
	if len(trees) == 0 {
		return nil, importErr("open", "这份 PPT 打不开（可能已加密或已损坏）")
	}
	edits = append(edits, xmlEdit{start: trees[0].innerEnd, end: trees[0].innerEnd, repl: bytes.Join(fragments, nil)})
	return applyXMLEdits(raw, edits), nil
}

func firstTransformExt(el *xElem) *xElem {
	if el == nil {
		return nil
	}
	for _, xf := range el.findAll("xfrm") {
		if ext := childByLocal(xf, "ext"); ext != nil {
			return ext
		}
	}
	return nil
}

func (st *richSlideState) donorChartFragment(spec OutlineChart, x, y, cx, cy int64) ([]byte, error) {
	if err := ValidateSlideCharts([]OutlineChart{spec}); err != nil {
		return nil, err
	}
	theme := resolveDeckTheme("clean")
	return st.donorFragment(func(slide *ppt.Slide) error {
		shape := slide.CreateChartShape()
		shape.SetOffsetX(x).SetOffsetY(y).SetWidth(cx).SetHeight(cy)
		return configureOutlineChart(shape, spec, theme)
	})
}

func (st *richSlideState) donorTableFragment(spec OutlineTable, x, y, cx, cy int64) ([]byte, error) {
	if err := ValidateSlideTables([]OutlineTable{spec}); err != nil {
		return nil, err
	}
	theme := resolveDeckTheme("clean")
	return st.donorFragment(func(slide *ppt.Slide) error {
		return buildGoPPTTable(slide, spec, x, y, cx, cy, theme)
	})
}

func (st *richSlideState) donorImageFragment(p string, x, y, maxW, maxH int64) ([]byte, error) {
	_, cfgW, cfgH, _, _, err := readOutlineImageFile(p)
	if err != nil {
		return nil, err
	}
	bw, bh := maxW, maxW*cfgH/cfgW
	if bh > maxH {
		bh = maxH
		bw = maxH * cfgW / cfgH
	}
	bx := x + (maxW-bw)/2
	by := y + (maxH-bh)/2
	return st.donorFragment(func(slide *ppt.Slide) error {
		shape, err := slide.AddImage(strings.TrimSpace(p))
		if err != nil {
			return fmt.Errorf("pptx_slide_image_unreadable: %s: %v", strings.TrimSpace(p), err)
		}
		shape.SetWidth(bw).SetHeight(bh)
		shape.SetOffsetX(bx)
		shape.SetOffsetY(by)
		return nil
	})
}

// donorFragment builds a throwaway single-slide GoPPT deck with one shape and
// extracts that shape's XML plus its slide relationships. The caller merges
// the shape into the imported slide and its parts into the target package.
func (st *richSlideState) donorFragment(build func(slide *ppt.Slide) error) ([]byte, error) {
	w, h := st.pkg.width, st.pkg.height
	if w <= 0 || h <= 0 {
		w, h = deckSlideWidth, deckSlideHeight
	}
	p := ppt.New()
	p.GetLayout().SetCustomLayout(w, h)
	slide := p.GetActiveSlide()
	if err := build(slide); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := p.WriteTo(&buf); err != nil {
		return nil, err
	}
	donor, err := unzipBytes(buf.Bytes())
	if err != nil {
		return nil, err
	}
	slideXML := donor["ppt/slides/slide1.xml"]
	root, err := documentElement(slideXML)
	if err != nil {
		return nil, err
	}
	trees := root.findAll("spTree")
	if len(trees) == 0 {
		return nil, fmt.Errorf("pptx_import_donor_empty")
	}
	var shapeEl *xElem
	for _, child := range trees[0].children {
		switch child.local {
		case "nvGrpSpPr", "grpSpPr":
			continue
		}
		shapeEl = child
		break
	}
	if shapeEl == nil {
		return nil, fmt.Errorf("pptx_import_donor_empty")
	}
	frag := append([]byte(nil), slideXML[shapeEl.start:shapeEl.end]...)
	rels := relationshipEntries(donor["ppt/slides/_rels/slide1.xml.rels"])
	return st.attachDonorFragment(frag, donor, rels)
}

type donorRel struct {
	typ, target string
	external    bool
}

var donorRelAttrRE = regexp.MustCompile(`(?i)[A-Za-z][A-Za-z0-9_]*:(?:id|embed|link)\s*=\s*["']([^"']+)["']`)

func referencedRelIDs(frag []byte, rels map[string]donorRel) []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range donorRelAttrRE.FindAllSubmatch(frag, -1) {
		id := string(m[1])
		if seen[id] {
			continue
		}
		if _, ok := rels[id]; !ok {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

func (st *richSlideState) attachDonorFragment(frag []byte, donor map[string][]byte, rels map[string]donorRel) ([]byte, error) {
	out := frag
	visited := map[string]string{}
	for _, oldID := range referencedRelIDs(frag, rels) {
		rel := rels[oldID]
		newID := fmt.Sprintf("rId%d", st.nextRel)
		if rel.external {
			st.rels = appendRelationshipMode(st.rels, newID, rel.typ, rel.target, true)
			st.nextRel++
		} else {
			srcPart := resolvePart("ppt/slides", rel.target)
			if srcPart == "" {
				continue
			}
			dest, err := st.copyDonorPart(donor, srcPart, visited)
			if err != nil {
				return nil, err
			}
			st.rels = appendRelationship(st.rels, newID, rel.typ, relativeZipTarget("ppt/slides", dest))
			st.nextRel++
		}
		out = bytes.ReplaceAll(out, []byte("\""+oldID+"\""), []byte("\""+newID+"\""))
		out = bytes.ReplaceAll(out, []byte("'"+oldID+"'"), []byte("'"+newID+"'"))
	}
	return out, nil
}

// copyDonorPart copies a donor package part and its non-image relationship
// tree into the target package under fresh names, returning the new path.
func (st *richSlideState) copyDonorPart(donor map[string][]byte, src string, visited map[string]string) (string, error) {
	if dest, ok := visited[src]; ok {
		return dest, nil
	}
	body, ok := donor[src]
	if !ok {
		return "", fmt.Errorf("pptx_import_donor_part_missing: %s", src)
	}
	var dest string
	if isChartPackagePart(src) {
		dest = nextChartPart(st.files, src)
	} else {
		dest = nextLoosePart(st.files, src)
	}
	if dest == "" {
		return "", fmt.Errorf("pptx_import_donor_part_conflict: %s", src)
	}
	st.files[dest] = append([]byte(nil), body...)
	visited[src] = dest
	ensureContentTypeFromDonor(donor, st.files, src, dest)
	if rawRels := donor[slideRelsName(src)]; len(rawRels) > 0 {
		if root, err := documentElement(rawRels); err == nil {
			rewritten := append([]byte(nil), rawRels...)
			dir := path.Dir(filepath.ToSlash(src))
			for _, rel := range root.findAll("Relationship") {
				if strings.EqualFold(rel.attr("TargetMode"), "External") {
					continue
				}
				target := rel.attr("Target")
				child := resolvePart(dir, target)
				if child == "" {
					continue
				}
				if _, exists := donor[child]; !exists {
					continue
				}
				childDest, err := st.copyDonorPart(donor, child, visited)
				if err != nil {
					return "", err
				}
				rewritten = replaceExactTarget(rewritten, target, relativeZipTarget(path.Dir(dest), childDest))
			}
			st.files[slideRelsName(dest)] = rewritten
		}
	}
	return dest, nil
}

func ensureContentTypeFromDonor(donor, target map[string][]byte, src, dest string) {
	draw := donor["[Content_Types].xml"]
	traw := target["[Content_Types].xml"]
	if len(draw) == 0 || len(traw) == 0 {
		return
	}
	droot, err := documentElement(draw)
	if err != nil {
		return
	}
	srcName := "/" + strings.TrimPrefix(filepath.ToSlash(src), "/")
	dstName := "/" + strings.TrimPrefix(filepath.ToSlash(dest), "/")
	for _, child := range droot.children {
		if child.local == "Override" && child.attr("PartName") == srcName {
			if strings.Contains(strings.ToLower(string(traw)), strings.ToLower("PartName=\""+dstName+"\"")) {
				return
			}
			sample := draw[child.start:child.end]
			cloned := replacePartName(sample, srcName, dstName)
			idx := bytes.LastIndex(traw, []byte("</Types>"))
			if idx < 0 {
				return
			}
			out := make([]byte, 0, len(traw)+len(cloned))
			out = append(out, traw[:idx]...)
			out = append(out, cloned...)
			out = append(out, traw[idx:]...)
			target["[Content_Types].xml"] = out
			return
		}
	}
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(src), "."))
	ct := ""
	for _, child := range droot.children {
		if child.local == "Default" && strings.EqualFold(child.attr("Extension"), ext) {
			ct = child.attr("ContentType")
			break
		}
	}
	if ct != "" {
		ensureDefaultContentType(target, ext, ct)
	}
}

func relationshipEntries(raw []byte) map[string]donorRel {
	out := map[string]donorRel{}
	root, err := parseXMLTree(raw)
	if err != nil {
		return out
	}
	for _, rel := range root.findAll("Relationship") {
		id := rel.attr("Id")
		if id == "" {
			continue
		}
		out[id] = donorRel{
			typ:      rel.attr("Type"),
			target:   rel.attr("Target"),
			external: strings.EqualFold(strings.TrimSpace(rel.attr("TargetMode")), "External"),
		}
	}
	return out
}

func appendRelationship(rels []byte, id, typ, target string) []byte {
	return appendRelationshipMode(rels, id, typ, target, false)
}

func appendRelationshipMode(rels []byte, id, typ, target string, external bool) []byte {
	if len(rels) == 0 {
		rels = []byte(emptyRels)
	}
	mode := ""
	if external {
		mode = " TargetMode=\"External\""
	}
	entry := "<Relationship Id=\"" + escapeXMLAttr(id) + "\" Type=\"" + escapeXMLAttr(typ) + "\" Target=\"" + escapeXMLAttr(target) + "\"" + mode + "/>"
	idx := bytes.LastIndex(rels, []byte("</Relationships>"))
	if idx < 0 {
		return rels
	}
	out := make([]byte, 0, len(rels)+len(entry))
	out = append(out, rels[:idx]...)
	out = append(out, entry...)
	out = append(out, rels[idx:]...)
	return out
}

func unzipBytes(raw []byte) (map[string][]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, err
	}
	out := map[string][]byte{}
	for _, f := range zr.File {
		if strings.HasSuffix(f.Name, "/") {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		body, readErr := io.ReadAll(rc)
		_ = rc.Close()
		if readErr != nil {
			return nil, readErr
		}
		out[filepath.ToSlash(f.Name)] = body
	}
	return out, nil
}

func readOutlineImageFile(p string) (body []byte, cfgW, cfgH int64, ext, mime string, err error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return nil, 0, 0, "", "", fmt.Errorf("pptx_slide_image_path_required")
	}
	body, err = os.ReadFile(p)
	if err != nil {
		return nil, 0, 0, "", "", fmt.Errorf("pptx_slide_image_unreadable: %s: %v", p, err)
	}
	cfg, format, cfgErr := image.DecodeConfig(bytes.NewReader(body))
	if cfgErr != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, 0, 0, "", "", fmt.Errorf("pptx_slide_image_unreadable: %s: %v", p, cfgErr)
	}
	switch format {
	case "jpeg":
		ext, mime = "jpeg", "image/jpeg"
	case "png":
		ext, mime = "png", "image/png"
	case "gif":
		ext, mime = "gif", "image/gif"
	default:
		ext, mime = format, "image/"+format
	}
	return body, int64(cfg.Width), int64(cfg.Height), ext, mime, nil
}

func nextMediaName(files map[string][]byte, ext string) string {
	ext = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(ext), "."))
	if ext == "" {
		ext = "png"
	}
	maxN := 0
	for name := range files {
		base := path.Base(filepath.ToSlash(name))
		if path.Dir(filepath.ToSlash(name)) != "ppt/media" {
			continue
		}
		if !strings.HasSuffix(strings.ToLower(base), "."+ext) {
			continue
		}
		stem := strings.TrimSuffix(base, path.Ext(base))
		if !strings.HasPrefix(strings.ToLower(stem), "image") {
			continue
		}
		if n, err := strconv.Atoi(stem[len("image"):]); err == nil && n > maxN {
			maxN = n
		}
	}
	for n := maxN + 1; ; n++ {
		name := "image" + strconv.Itoa(n) + "." + ext
		if _, exists := files["ppt/media/"+name]; !exists {
			return name
		}
	}
}

func ensureDefaultContentType(files map[string][]byte, ext, contentType string) {
	raw := files["[Content_Types].xml"]
	if len(raw) == 0 {
		return
	}
	needle := strings.ToLower("Extension=\"" + ext + "\"")
	if strings.Contains(strings.ToLower(string(raw)), needle) {
		return
	}
	entry := "<Default Extension=\"" + ext + "\" ContentType=\"" + contentType + "\"/>"
	idx := bytes.LastIndex(raw, []byte("</Types>"))
	if idx < 0 {
		return
	}
	out := make([]byte, 0, len(raw)+len(entry))
	out = append(out, raw[:idx]...)
	out = append(out, entry...)
	out = append(out, raw[idx:]...)
	files["[Content_Types].xml"] = out
}

func maxShapeID(root *xElem) int {
	maxID := 0
	for _, nv := range root.findAll("cNvPr") {
		if n, err := strconv.Atoi(strings.TrimSpace(nv.attr("id"))); err == nil && n > maxID {
			maxID = n
		}
	}
	return maxID
}

func rewriteFirstShapeID(frag []byte, id int) []byte {
	root, err := parseXMLTree(frag)
	if err != nil {
		return frag
	}
	nvs := root.findAll("cNvPr")
	if len(nvs) == 0 {
		return frag
	}
	nv := nvs[0]
	newTag := replaceTagAttr(frag[nv.start:nv.innerStart], "id", strconv.Itoa(id))
	out := make([]byte, 0, len(frag))
	out = append(out, frag[:nv.start]...)
	out = append(out, newTag...)
	out = append(out, frag[nv.innerStart:]...)
	return out
}

func replaceTagAttr(tag []byte, local, newVal string) []byte {
	s := string(tag)
	i := 1
	for i < len(s) && !isTagSpace(s[i]) && s[i] != '>' && s[i] != '/' {
		i++
	}
	for i < len(s) {
		for i < len(s) && isTagSpace(s[i]) {
			i++
		}
		if i >= len(s) || s[i] == '>' || s[i] == '/' {
			break
		}
		nameStart := i
		for i < len(s) && s[i] != '=' && !isTagSpace(s[i]) && s[i] != '>' && s[i] != '/' {
			i++
		}
		name := s[nameStart:i]
		for i < len(s) && s[i] != '=' {
			i++
		}
		if i >= len(s) {
			break
		}
		i++
		for i < len(s) && isTagSpace(s[i]) {
			i++
		}
		if i >= len(s) || (s[i] != '"' && s[i] != '\'') {
			break
		}
		quote := s[i]
		i++
		valStart := i
		for i < len(s) && s[i] != quote {
			i++
		}
		if i >= len(s) {
			break
		}
		valEnd := i
		i++
		attrLocal := name
		if k := strings.LastIndex(name, ":"); k >= 0 {
			attrLocal = name[k+1:]
		}
		if strings.EqualFold(attrLocal, local) {
			return []byte(s[:valStart] + newVal + s[valEnd:])
		}
	}
	return tag
}

func stripTagAttrs(tag []byte, locals ...string) []byte {
	s := string(tag)
	i := 1
	for i < len(s) && !isTagSpace(s[i]) && s[i] != '>' && s[i] != '/' {
		i++
	}
	out := make([]byte, 0, len(tag))
	out = append(out, s[:i]...)
	for i < len(s) {
		wsStart := i
		for i < len(s) && isTagSpace(s[i]) {
			i++
		}
		if i >= len(s) || s[i] == '>' || s[i] == '/' {
			out = append(out, s[wsStart:]...)
			break
		}
		nameStart := i
		for i < len(s) && s[i] != '=' && !isTagSpace(s[i]) && s[i] != '>' && s[i] != '/' {
			i++
		}
		name := s[nameStart:i]
		for i < len(s) && s[i] != '=' && s[i] != '>' && s[i] != '/' {
			i++
		}
		if i < len(s) && s[i] == '=' {
			i++
			for i < len(s) && isTagSpace(s[i]) {
				i++
			}
			if i < len(s) && (s[i] == '"' || s[i] == '\'') {
				quote := s[i]
				i++
				for i < len(s) && s[i] != quote {
					i++
				}
				if i < len(s) {
					i++
				}
			}
		}
		attrLocal := name
		if k := strings.LastIndex(name, ":"); k >= 0 {
			attrLocal = name[k+1:]
		}
		drop := false
		for _, l := range locals {
			if strings.EqualFold(attrLocal, l) {
				drop = true
				break
			}
		}
		if !drop {
			out = append(out, s[wsStart:i]...)
		}
	}
	return out
}

func isTagSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r'
}
