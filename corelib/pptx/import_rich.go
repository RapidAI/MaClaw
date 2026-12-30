package pptx

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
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
	files           map[string][]byte
	rels            []byte
	nextRel         int
	pkg            *importPackage
	resolvedDarkBg bool
	consumedTables int
	consumedCharts int
	consumedImages int
	orphanParts    []string
}

// applyImportedRichContent fills the template's native tables, charts, and
// pictures from the outline page and injects any rich content the template
// has no slot for. Text was already replaced by fillSlideXML.
func applyImportedRichContent(files map[string][]byte, rels, slideXML []byte, spec ImportedSlideSlot, values fillValues, pkg *importPackage) ([]byte, []byte, []string, error) {
	var pkgFiles map[string][]byte
	var slideW, slideH int64
	if pkg != nil {
		pkgFiles = pkg.files
		slideW, slideH = pkg.width, pkg.height
	}
	root, _ := documentElement(slideXML)
	darkBg := resolveSlideDarkBackgroundParsed(root, rels, pkgFiles, slideW, slideH, nil)
	return applyImportedRichContentWithDark(files, rels, slideXML, spec, values, pkg, darkBg)
}

func applyImportedRichContentWithDark(files map[string][]byte, rels, slideXML []byte, spec ImportedSlideSlot, values fillValues, pkg *importPackage, resolvedDarkBg bool) ([]byte, []byte, []string, error) {
	st := &richSlideState{
		files:          files,
		rels:           rels,
		nextRel:        nextRelationshipID(rels),
		pkg:            pkg,
		resolvedDarkBg: resolvedDarkBg,
	}
	raw := slideXML
	var err error
	if raw, err = st.fillTables(raw, spec, values); err != nil {
		return nil, nil, nil, err
	}
	if raw, err = st.fillCharts(raw, spec, values); err != nil {
		return nil, nil, nil, err
	}
	if raw, err = st.fillPictures(raw, spec, values); err != nil {
		return nil, nil, nil, err
	}
	if raw, err = st.injectRemaining(raw, spec, values); err != nil {
		return nil, nil, nil, err
	}
	if importedRichTouched(spec, values) {
		raw = ensureSlideNamespaces(raw)
	}
	return raw, st.rels, st.orphanParts, nil
}

func (st *richSlideState) noteDroppedRel(id string, relsByID map[string]string) {
	if id == "" || relsByID[id] == "" {
		return
	}
	if part := resolvePart("ppt/slides", relsByID[id]); part != "" {
		st.orphanParts = append(st.orphanParts, part)
	}
}

// xmlRelIDs lists the relationship ids referenced by attributes of raw
// (r:id, r:embed, r:link, or their unprefixed forms) that exist in relsByID.
func xmlRelIDs(raw []byte, relsByID map[string]string) map[string]bool {
	out := map[string]bool{}
	if len(raw) == 0 || len(relsByID) == 0 {
		return out
	}
	for _, m := range donorRelAttrRE.FindAllSubmatch(raw, -1) {
		id := string(m[5])
		if _, ok := relsByID[id]; ok {
			out[id] = true
		}
	}
	return out
}

// dropUnusedRels removes relationships that were used only by template
// elements that were dropped or replaced (for example a table cell's picture
// fill or a dropped picture's hyperlink). A relationship still referenced by
// the edited slide, such as media shared with another shape, is kept. The
// removed targets are recorded so orphan cleanup can prune them afterwards.
func (st *richSlideState) dropUnusedRels(edited []byte, oldElements [][]byte, relsByID map[string]string) []byte {
	if len(oldElements) == 0 || len(relsByID) == 0 {
		return edited
	}
	still := xmlRelIDs(edited, relsByID)
	drop := map[string]bool{}
	for _, old := range oldElements {
		for id := range xmlRelIDs(old, relsByID) {
			if !still[id] {
				drop[id] = true
			}
		}
	}
	if len(drop) == 0 {
		return edited
	}
	ids := make([]string, 0, len(drop))
	for id := range drop {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		st.noteDroppedRel(id, relsByID)
		st.rels = removeRelationship(st.rels, id)
	}
	return edited
}

// importedRichTouched reports whether a page received any table/chart/picture
// edit or injection, so namespace repair only runs on pages that now carry
// foreign fragments.
func importedRichTouched(spec ImportedSlideSlot, values fillValues) bool {
	if len(spec.Tables)+len(spec.Charts)+len(spec.Pictures) > 0 {
		return true
	}
	if spec.Role != "content" {
		return false
	}
	page := values.page
	return len(page.tables)+len(page.charts)+len(page.images) > 0
}

// ensureSlideNamespaces adds the standard DrawingML, PresentationML, and
// relationship namespace declarations to the slide root when missing. A
// template written by another tool may declare only the prefixes its original
// content used; injected GoPPT fragments (p:/a:/r:) would otherwise use an
// undeclared prefix and PowerPoint would refuse the slide.
func ensureSlideNamespaces(raw []byte) []byte {
	root, err := documentElement(raw)
	if err != nil || root.selfClose {
		return raw
	}
	tag := raw[root.start:root.innerStart]
	end := bytes.LastIndexByte(tag, '>')
	if end < 0 {
		return raw
	}
	head := tag[:end]
	var extra []byte
	for _, ns := range []struct{ prefix, uri string }{
		{"a", "http://schemas.openxmlformats.org/drawingml/2006/main"},
		{"p", "http://schemas.openxmlformats.org/presentationml/2006/main"},
		{"r", "http://schemas.openxmlformats.org/officeDocument/2006/relationships"},
	} {
		if _, ok := root.attrs["xmlns:"+ns.prefix]; ok {
			continue
		}
		extra = append(extra, " xmlns:"+ns.prefix+"=\""+ns.uri+"\""...)
	}
	if len(extra) == 0 {
		return raw
	}
	out := make([]byte, 0, len(raw)+len(extra))
	out = append(out, raw[:root.start]...)
	out = append(out, head...)
	out = append(out, extra...)
	out = append(out, tag[end:]...)
	out = append(out, raw[root.innerStart:]...)
	return out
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

// slideShapeTransform reads a shape's transform in slide coordinates. Shapes
// inside an unrotated group are mapped through each enclosing group's
// off/ext/chOff/chExt transform; rotated or flipped groups fall back to local
// coordinates, matching the pre-group behaviour.
func slideShapeTransform(el *xElem) (x, y, cx, cy int64) {
	x, y, cx, cy = shapeTransform(el)
	if cx <= 0 || cy <= 0 {
		return 0, 0, 0, 0
	}
	ox, oy, ocx, ocy := x, y, cx, cy
	for cur := el; cur != nil; cur = cur.parent {
		if cur.local != "grpSp" {
			continue
		}
		pr := childByLocal(cur, "grpSpPr")
		if pr == nil {
			return ox, oy, ocx, ocy
		}
		xfrm := childByLocal(pr, "xfrm")
		if xfrm == nil {
			return ox, oy, ocx, ocy
		}
		if xfrmTransformed(xfrm) {
			return ox, oy, ocx, ocy
		}
		off := childByLocal(xfrm, "off")
		ext := childByLocal(xfrm, "ext")
		chOff := childByLocal(xfrm, "chOff")
		chExt := childByLocal(xfrm, "chExt")
		if off == nil || ext == nil || chOff == nil || chExt == nil {
			return ox, oy, ocx, ocy
		}
		offX, offY := parseEMU(off.attr("x")), parseEMU(off.attr("y"))
		extCX, extCY := parseEMU(ext.attr("cx")), parseEMU(ext.attr("cy"))
		chOffX, chOffY := parseEMU(chOff.attr("x")), parseEMU(chOff.attr("y"))
		chExtCX, chExtCY := parseEMU(chExt.attr("cx")), parseEMU(chExt.attr("cy"))
		if extCX <= 0 || extCY <= 0 || chExtCX <= 0 || chExtCY <= 0 {
			return ox, oy, ocx, ocy
		}
		x = offX + (x-chOffX)*extCX/chExtCX
		y = offY + (y-chOffY)*extCY/chExtCY
		cx = cx * extCX / chExtCX
		cy = cy * extCY / chExtCY
	}
	return x, y, cx, cy
}

func xfrmTransformed(xfrm *xElem) bool {
	if rot := strings.TrimSpace(xfrm.attr("rot")); rot != "" && rot != "0" {
		return true
	}
	for _, name := range []string{"flipH", "flipV"} {
		switch strings.ToLower(strings.TrimSpace(xfrm.attr(name))) {
		case "1", "true":
			return true
		}
	}
	return false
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
	relsByID := relationshipTargets(st.rels)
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
	var oldElements [][]byte
	for _, op := range ops {
		if !op.fill {
			continue
		}
		if op.data == nil {
			oldElements = append(oldElements, raw[op.frame.start:op.frame.end])
			edits = append(edits, xmlEdit{start: op.frame.start, end: op.frame.end})
			continue
		}
		oldElements = append(oldElements, raw[op.tbl.start:op.tbl.end])
		newTbl, err := rebuildImportedTableWithResolvedDark(raw, op.frame, op.tbl, *op.data, st.resolvedDarkBg)
		if err != nil {
			return nil, err
		}
		edits = append(edits, xmlEdit{start: op.tbl.start, end: op.tbl.end, repl: newTbl})
	}
	out := applyXMLEdits(raw, edits)
	return st.dropUnusedRels(out, oldElements, relsByID), nil
}

// rebuildImportedTable rewrites an a:tbl in place, preserving the template's
// table properties, column widths (or a scaled share when the column count
// changes), cell fills, borders, and text-run formatting. Row count and cell
// text come from the outline table.
func rebuildImportedTable(raw []byte, frame, tbl *xElem, data OutlineTable) ([]byte, error) {
	return rebuildImportedTableWithDark(raw, frame, tbl, data, false)
}

func rebuildImportedTableWithDark(raw []byte, frame, tbl *xElem, data OutlineTable, inheritedDarkBg bool) ([]byte, error) {
	slideTone := bgToneUnknown
	if root, err := documentElement(raw); err == nil && root != nil {
		slideTone = slideBackgroundTone(root)
	}
	slideDark := slideTone == bgToneDark || (slideTone == bgToneUnknown && inheritedDarkBg)
	return rebuildImportedTableWithResolvedDark(raw, frame, tbl, data, slideDark)
}

func rebuildImportedTableWithResolvedDark(raw []byte, frame, tbl *xElem, data OutlineTable, slideDark bool) ([]byte, error) {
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
	for r, tr := range trs {
		cell := firstStyledCellOfRow(tr)
		if cell == nil {
			continue
		}
		if r == 0 {
			headerCell = cell
		} else if bodyCell == nil {
			bodyCell = cell
		}
	}
	if headerCell == nil && len(trs) > 0 {
		headerCell = firstCellOfRow(trs[0])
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
			if r == 0 && len(data.Headers) > 0 {
				tpl = headerCell
			}
			b.WriteString(buildImportedTableCellWithDark(raw, tpl, ap, text, slideDark))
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

// firstStyledCellOfRow skips hMerge/vMerge continuation cells: they usually
// carry an empty tcPr and no run formatting, so cloning them into every
// data cell would strip the template's table styling.
func firstStyledCellOfRow(tr *xElem) *xElem {
	if tr == nil {
		return nil
	}
	for _, child := range tr.children {
		if child.local != "tc" || isMergeContinuationCell(child) {
			continue
		}
		return child
	}
	return nil
}

func isMergeContinuationCell(tc *xElem) bool {
	for _, name := range []string{"hMerge", "vMerge"} {
		v := strings.TrimSpace(tc.attr(name))
		if v == "1" || strings.EqualFold(v, "true") {
			return true
		}
	}
	return false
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
	slideDark := false
	if len(raw) > 0 {
		if root, err := documentElement(raw); err == nil && root != nil {
			slideDark = slideHasDarkBackground(root)
		}
	}
	return buildImportedTableCellWithDark(raw, tpl, ap, text, slideDark)
}

func buildImportedTableCellWithDark(raw []byte, tpl *xElem, ap, text string, slideDark bool) string {
	text = sanitizeXMLText(strings.TrimSpace(text))
	if tpl == nil || tpl.selfClose {
		p := "<" + ap + "p>"
		if esc := escapeXMLText(text); esc != "" {
			p += "<" + ap + "r><" + ap + "t>" + esc + "</" + ap + "t></" + ap + "r>"
		}
		p += "</" + ap + "p>"
		return "<" + ap + "tc><" + ap + "txBody><" + ap + "bodyPr/><" + ap + "lstStyle/>" + p + "</" + ap + "txBody><" + ap + "tcPr/></" + ap + "tc>"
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
	if rPr == "" {
		if tableCellNeedsLightText(tcPr, slideDark) {
			rPr = "<" + cp + `rPr lang="zh-CN" dirty="0"><` + cp + `solidFill><` + cp + `srgbClr val="FFFFFF"/></` + cp + `solidFill></` + cp + "rPr>"
		} else {
			rPr = "<" + cp + "rPr lang=\"zh-CN\" dirty=\"0\"/>"
		}
	}
	// A cell can carry line breaks from the outline; each line becomes its own
	// paragraph so PowerPoint renders it as a line break instead of dropping
	// the newline inside a single run.
	var paras strings.Builder
	for _, line := range strings.Split(text, "\n") {
		line = sanitizeXMLText(strings.TrimSpace(line))
		paras.WriteString("<" + cp + "p>" + pPr)
		if esc := escapeXMLText(line); esc != "" {
			paras.WriteString("<" + cp + "r>" + rPr + "<" + cp + "t>" + esc + "</" + cp + "t></" + cp + "r>")
		}
		paras.WriteString("</" + cp + "p>")
	}
	if tcPr == "" {
		tcPr = "<" + cp + "tcPr/>"
	}
	var b strings.Builder
	b.Write(startTag)
	b.WriteString("<" + cp + "txBody>" + bodyPr + lstStyle + paras.String() + "</" + cp + "txBody>")
	b.WriteString(tcPr)
	b.WriteString("</" + cp + "tc>")
	return b.String()
}

func tableCellNeedsLightText(tcPr string, slideDark bool) bool {
	if tcPr != "" {
		if root, err := documentElement([]byte(tcPr)); err == nil && root != nil {
			// Inspect only direct cell fill (solidFill/gradFill) so dark cell
			// borders (<a:lnL>/<a:lnR>/...) on a white cell never trigger white text.
			switch directFillTone(root) {
			case bgToneDark:
				return true
			case bgToneLight:
				return false
			}
		}
	}
	return slideDark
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
	relsByID := relationshipTargets(st.rels)
	refs := slideChartRefs(root)
	rIdUse := map[string]int{}
	for _, ref := range refs {
		if rid := chartFrameRelID(ref.frame); rid != "" {
			rIdUse[rid]++
		}
	}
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
	var dropRelIDs []string
	var oldElements [][]byte
	nextShapeID := maxShapeID(root)
	for _, op := range ops {
		if !op.fill {
			continue
		}
		oldElements = append(oldElements, raw[op.frame.start:op.frame.end])
		if op.chart == nil {
			if id := chartFrameRelID(op.frame); id != "" && rIdUse[id] == 1 {
				st.noteDroppedRel(id, relsByID)
				dropRelIDs = append(dropRelIDs, id)
			}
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
		// Keep the template frame's shape id: the donor deck numbers its
		// first shape from 2, which would collide with an existing shape on
		// the target slide. Only a frame without an id gets a fresh one.
		shapeID := firstShapeID(op.frame)
		if shapeID <= 0 {
			nextShapeID++
			shapeID = nextShapeID
		}
		frag = rewriteFirstShapeID(frag, shapeID)
		// Only drop a relationship this frame exclusively owns; a shared
		// chart relationship must stay for any other frame still using it.
		if id := chartFrameRelID(op.frame); id != "" && rIdUse[id] == 1 {
			st.noteDroppedRel(id, relsByID)
			dropRelIDs = append(dropRelIDs, id)
		}
		edits = append(edits, xmlEdit{start: op.frame.start, end: op.frame.end, repl: frag})
	}
	for _, id := range dropRelIDs {
		st.rels = removeRelationship(st.rels, id)
	}
	out := applyXMLEdits(raw, edits)
	return st.dropUnusedRels(out, oldElements, relsByID), nil
}

// chartFrameRelID returns the relationship id referenced by a chart frame.
// Removing that relationship when the frame is replaced or dropped keeps the
// stale template chart from riding along in every filled page's rels.
func chartFrameRelID(frame *xElem) string {
	if frame == nil {
		return ""
	}
	for _, chart := range frame.findAll("chart") {
		if id := chart.attrPrefixed("id"); id != "" {
			return id
		}
	}
	return ""
}

func removeRelationship(rels []byte, id string) []byte {
	if len(rels) == 0 || id == "" {
		return rels
	}
	root, err := documentElement(rels)
	if err != nil || root.local != "Relationships" {
		return rels
	}
	var edits []xmlEdit
	for _, rel := range root.findAll("Relationship") {
		if rel.attr("Id") == id {
			edits = append(edits, xmlEdit{start: rel.start, end: rel.end})
		}
	}
	if len(edits) == 0 {
		return rels
	}
	return applyXMLEdits(rels, edits)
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
	relsByID := relationshipTargets(st.rels)
	pics := slidePics(root, relsByID)
	// Count every blip reference before editing so a relationship shared with
	// another picture or a background fill is kept when one picture changes.
	// The Microsoft SVG extension references its media via asvg:svgBlip too.
	rIdUse := map[string]int{}
	for _, blip := range root.findAll("blip") {
		if id := blip.attr("embed"); id != "" {
			rIdUse[id]++
		}
	}
	for _, svg := range root.findAll("svgBlip") {
		if id := svg.attr("embed"); id != "" {
			rIdUse[id]++
		}
	}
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
	var dropRelIDs []string
	var oldElements [][]byte
	for _, op := range ops {
		if !op.fill {
			continue
		}
		oldElements = append(oldElements, raw[op.pic.start:op.pic.end])
		for _, rid := range pictureBlipRelIDs(op.pic) {
			if rIdUse[rid] == 1 {
				st.noteDroppedRel(rid, relsByID)
				dropRelIDs = append(dropRelIDs, rid)
			}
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
	for _, id := range dropRelIDs {
		st.rels = removeRelationship(st.rels, id)
	}
	out := applyXMLEdits(raw, edits)
	return st.dropUnusedRels(out, oldElements, relsByID), nil
}

// pictureBlipRelIDs lists the image relationship ids referenced by a picture,
// including the nested asvg:svgBlip reference PowerPoint uses for SVG artwork.
func pictureBlipRelIDs(pic *xElem) []string {
	var out []string
	seen := map[string]bool{}
	add := func(id string) {
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		out = append(out, id)
	}
	for _, blip := range pic.findAll("blip") {
		add(blip.attr("embed"))
	}
	for _, svg := range pic.findAll("svgBlip") {
		add(svg.attr("embed"))
	}
	return out
}

// replacePictureEdits swaps the picture's image media for the outline image
// and resets the crop to a cover fit for the picture frame.
func (st *richSlideState) replacePictureEdits(raw []byte, pic *xElem, img OutlineImage) ([]xmlEdit, error) {
	body, cfgW, cfgH, ext, mime, err := readOutlineImageFile(img.Path)
	if err != nil {
		return nil, err
	}
	blips := pic.findAll("blip")
	if len(blips) == 0 {
		return nil, importErr("slots", "这份 PPT 的版式没能标成可填的模板")
	}
	// Pick the blip that carries the embed, mirroring firstBlipEmbed: the
	// first blip in document order may be an empty one, and an SVG-only
	// picture carries its reference on a nested asvg:svgBlip instead.
	var blip *xElem
	for _, b := range blips {
		if b.attr("embed") != "" {
			blip = b
			break
		}
	}
	if blip == nil {
		blip = blips[0]
	}
	rID := fmt.Sprintf("rId%d", st.nextRel)
	st.nextRel++
	mediaName := nextMediaName(st.files, ext)
	st.files["ppt/media/"+mediaName] = body
	ensureDefaultContentType(st.files, ext, mime)
	st.rels = appendRelationship(st.rels, rID, relationshipTypeImage, relativeZipTarget("ppt/slides", "ppt/media/"+mediaName))
	oldTag := raw[blip.start:blip.innerStart]
	newTag := replaceTagAttr(oldTag, "embed", rID)
	if bytes.Equal(newTag, oldTag) {
		newTag = appendTagAttr(oldTag, "r:embed", rID)
	}
	var edits []xmlEdit
	edits = append(edits, xmlEdit{start: blip.start, end: blip.innerStart, repl: newTag})
	// Drop any Microsoft SVG extension reference in this picture: it would
	// otherwise keep pointing at the old SVG part after the raster embed is
	// replaced, and PowerPoint prefers the SVG when both are present. Remove
	// the enclosing ext/extLst when it exists only to hold the svgBlip so no
	// empty SVG extension remains.
	removedExt := map[*xElem]bool{}
	for _, svg := range pic.findAll("svgBlip") {
		ext := svg.parent
		if ext != nil && ext.local == "ext" && len(ext.children) == 1 {
			if lst := ext.parent; lst != nil && lst.local == "extLst" && len(lst.children) == 1 {
				if !removedExt[lst] {
					removedExt[lst] = true
					edits = append(edits, xmlEdit{start: lst.start, end: lst.end})
				}
				continue
			}
			if !removedExt[ext] {
				removedExt[ext] = true
				edits = append(edits, xmlEdit{start: ext.start, end: ext.end})
			}
			continue
		}
		edits = append(edits, xmlEdit{start: svg.start, end: svg.end})
	}
	var srcRect *xElem
	if rects := pic.findAll("srcRect"); len(rects) > 0 {
		srcRect = rects[0]
	}
	_, _, boxW, boxH := slideShapeTransform(pic)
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
		x, y, cx, cy int64 // slide-space rect
		localCY      int64 // original local ext cy (for grouped bodies)
	}
	var bodies []bodyShape
	bodyShapeSkip := map[*xElem]bool{}
	for idx := range bodyIdx {
		if idx < 0 || idx >= len(shapes) {
			continue
		}
		bodyShapeSkip[shapes[idx]] = true
		_, _, _, localCY := shapeTransform(shapes[idx])
		x, y, cx, cy := slideShapeTransform(shapes[idx])
		if cx <= 0 || cy <= 0 {
			continue
		}
		bodies = append(bodies, bodyShape{sp: shapes[idx], x: x, y: y, cx: cx, cy: cy, localCY: localCY})
	}
	var sw, sh int64
	if st.pkg != nil {
		sw, sh = st.pkg.width, st.pkg.height
	}
	if sw <= 0 || sh <= 0 {
		sw, sh = deckSlideWidth, deckSlideHeight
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
		// Fallback content area below a typical title band; clamp to the
		// slide instead of forcing a minimum height that can run off-page.
		margin := emuIn(0.5)
		top := emuIn(1.5)
		if top >= sh-margin {
			top = sh / 4
		}
		region = contentBox{x: margin, y: top, w: sw - 2*margin, h: sh - margin - top}
		if region.w <= 0 || region.h <= 0 {
			return nil, fmt.Errorf("pptx_slide_rich_no_room")
		}
	}
	// Existing rich elements, non-body text, and content pictures must not be
	// covered by the injected band. Full-bleed pictures are treated as page
	// background art and ignored.
	obstacles := slideOccupiedBoxes(root, sw, sh, bodyShapeSkip)
	band := region
	var edits []xmlEdit
	if len(bodies) > 0 {
		if len(bodies) == 1 && strings.TrimSpace(values.body) == "" {
			// Visual-only content slide (single empty body box, no bullets):
			// let injected charts, tables, or images use the full body region
			// instead of leaving half the slide blank above them.
			band = region
		} else {
			bandH := region.h * 45 / 100
			if bandH < emuIn(1.4) {
				bandH = emuIn(1.4)
			}
			if bandH > region.h-emuIn(0.6) {
				bandH = region.h / 2
			}
			if bandH < emuIn(0.5) {
				return nil, fmt.Errorf("pptx_slide_rich_no_room")
			}
			band = contentBox{x: region.x, y: region.y + region.h - bandH, w: region.w, h: bandH}
			gap := emuIn(0.12)
			shrunk := false
			for _, b := range bodies {
				if b.y+b.cy <= band.y-gap {
					continue // wholly above the band: nothing to shrink
				}
				if b.y >= band.y-gap {
					// The body starts inside the band and cannot be shortened
					// upward without moving it; placing the band here covers it.
					return nil, fmt.Errorf("pptx_slide_rich_no_room")
				}
				newH := band.y - gap - b.y
				if newH < emuIn(0.3) || newH >= b.cy {
					return nil, fmt.Errorf("pptx_slide_rich_no_room")
				}
				extEl := firstTransformExt(b.sp)
				if extEl == nil {
					return nil, fmt.Errorf("pptx_slide_rich_no_room")
				}
				newLocalH := newH
				if b.localCY > 0 && b.localCY != b.cy {
					// Group scaling maps local ext cy to slide space; shrink the
					// local extent by the same ratio so the slide-space bottom
					// clears the injection band.
					newLocalH = newH * b.localCY / b.cy
				}
				if newLocalH < 1 {
					return nil, fmt.Errorf("pptx_slide_rich_no_room")
				}
				newTag := replaceTagAttr(raw[extEl.start:extEl.innerStart], "cy", strconv.FormatInt(newLocalH, 10))
				edits = append(edits, xmlEdit{start: extEl.start, end: extEl.innerStart, repl: newTag})
				shrunk = true
			}
			// Without a shrink the band would sit on top of the body text: a
			// cramped template has no room to inject rich content alongside it.
			if !shrunk {
				return nil, fmt.Errorf("pptx_slide_rich_no_room")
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
	// If the preferred band collides with existing content, relocate the
	// injection grid into the largest free sub-rectangle of that band that can
	// still hold cells of the minimum size.
	if boxOverlapsAny(band, obstacles) {
		minW := int64(cols)*emuIn(0.5) + int64(cols-1)*gap + 1
		minH := int64(rows)*emuIn(0.4) + int64(rows-1)*gap + 1
		band = largestFreeRect(band, obstacles, minW, minH)
		if band.w <= 0 || band.h <= 0 {
			return nil, fmt.Errorf("pptx_slide_rich_no_room")
		}
	}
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
		if boxOverlapsAny(contentBox{x: cx, y: cy, w: cellW, h: cellH}, obstacles) {
			return nil, fmt.Errorf("pptx_slide_rich_no_room")
		}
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

// slideOccupiedBoxes returns bounding boxes of existing content that injected
// rich material must not cover: tables, charts and other graphic frames, text
// shapes outside the bodies being shrunk, and content pictures. Full-bleed
// pictures are page background art and are ignored so a decorative background
// does not block injection.
func slideOccupiedBoxes(root *xElem, slideW, slideH int64, skip map[*xElem]bool) []contentBox {
	var out []contentBox
	add := func(el *xElem, allowFullBleed bool) {
		if el == nil || skip[el] {
			return
		}
		x, y, cx, cy := slideShapeTransform(el)
		if cx <= 0 || cy <= 0 {
			return
		}
		if !allowFullBleed && slideW > 0 && slideH > 0 &&
			cx >= slideW*9/10 && cy >= slideH*9/10 {
			return
		}
		out = append(out, contentBox{x: x, y: y, w: cx, h: cy})
	}
	for _, frame := range root.findAll("graphicFrame") {
		add(frame, true)
	}
	for _, pic := range root.findAll("pic") {
		add(pic, false)
	}
	for _, sp := range textShapes(root) {
		add(sp, true)
	}
	return out
}

func boxesIntersect(a, b contentBox) bool {
	return a.w > 0 && a.h > 0 && b.w > 0 && b.h > 0 &&
		a.x < b.x+b.w && b.x < a.x+a.w &&
		a.y < b.y+b.h && b.y < a.y+a.h
}

func boxOverlapsAny(box contentBox, obstacles []contentBox) bool {
	for _, o := range obstacles {
		if boxesIntersect(box, o) {
			return true
		}
	}
	return false
}

// largestFreeRect finds the largest axis-aligned rectangle inside region that
// is at least minW x minH and does not intersect any obstacle. Obstacle edges
// form the candidate grid, so the largest fitting empty rectangle is always
// among the candidates.
func largestFreeRect(region contentBox, obstacles []contentBox, minW, minH int64) contentBox {
	if region.w <= 0 || region.h <= 0 {
		return contentBox{}
	}
	rx2, ry2 := region.x+region.w, region.y+region.h
	xs := []int64{region.x, rx2}
	ys := []int64{region.y, ry2}
	var clipped []contentBox
	for _, o := range obstacles {
		if o.w <= 0 || o.h <= 0 {
			continue
		}
		x1, y1 := o.x, o.y
		x2, y2 := o.x+o.w, o.y+o.h
		if x1 < region.x {
			x1 = region.x
		}
		if y1 < region.y {
			y1 = region.y
		}
		if x2 > rx2 {
			x2 = rx2
		}
		if y2 > ry2 {
			y2 = ry2
		}
		if x2 <= x1 || y2 <= y1 {
			continue
		}
		clipped = append(clipped, contentBox{x: x1, y: y1, w: x2 - x1, h: y2 - y1})
		xs = append(xs, x1, x2)
		ys = append(ys, y1, y2)
	}
	if len(clipped) == 0 {
		return region
	}
	xs = uniqueSortedEMU(xs)
	ys = uniqueSortedEMU(ys)
	var best contentBox
	var bestArea int64
	for i := 0; i < len(xs)-1; i++ {
		for j := i + 1; j < len(xs); j++ {
			w := xs[j] - xs[i]
			if w < minW {
				continue
			}
			for k := 0; k < len(ys)-1; k++ {
				for l := k + 1; l < len(ys); l++ {
					h := ys[l] - ys[k]
					if h < minH {
						continue
					}
					area := w * h
					if area <= bestArea {
						continue
					}
					cand := contentBox{x: xs[i], y: ys[k], w: w, h: h}
					if boxOverlapsAny(cand, clipped) {
						// A superset of an overlapping rect overlaps too; any
						// larger bottom edge for this x/y-start is blocked.
						break
					}
					best = cand
					bestArea = area
				}
			}
		}
	}
	return best
}

func uniqueSortedEMU(vals []int64) []int64 {
	sort.Slice(vals, func(i, j int) bool { return vals[i] < vals[j] })
	out := vals[:0]
	for _, v := range vals {
		if len(out) == 0 || out[len(out)-1] != v {
			out = append(out, v)
		}
	}
	return out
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
	// SVG (and a BMP header without readable dimensions) reports zero size;
	// fall back to the native writer's 4:3 box instead of dividing by zero.
	aspectW, aspectH := int64(4), int64(3)
	if cfgW > 0 && cfgH > 0 {
		aspectW, aspectH = cfgW, cfgH
	}
	bw, bh := maxW, maxW*aspectH/aspectW
	if bh > maxH {
		bh = maxH
		bw = maxH * aspectW / aspectH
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

// donorRelAttrRE matches relationship id-bearing attributes in a donor shape
// fragment (r:id, r:embed, r:link, or the unprefixed forms). The leading
// boundary keeps attribute names such as "invalid" from matching "id"; the
// quoted value keeps text runs from matching.
var donorRelAttrRE = regexp.MustCompile(`(?i)([ \t\r\n</])((?:[A-Za-z_][A-Za-z0-9_.-]*:)?(?:id|embed|link))([ \t\r\n]*=[ \t\r\n]*)(["'])([^"']+)(["'])`)

func referencedRelIDs(frag []byte, rels map[string]donorRel) []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range donorRelAttrRE.FindAllSubmatch(frag, -1) {
		id := string(m[5])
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
	visited := map[string]string{}
	mapping := map[string]string{}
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
		mapping[oldID] = newID
	}
	return rewriteDonorRelIDs(frag, mapping), nil
}

// rewriteDonorRelIDs rewrites relationship IDs in one pass and only inside tag
// attributes. Sequential bytes.ReplaceAll passes could rewrite an ID inserted
// by an earlier pass when a new ID equals a later old ID, and would also touch
// text runs that happen to spell an ID.
func rewriteDonorRelIDs(frag []byte, mapping map[string]string) []byte {
	if len(mapping) == 0 {
		return frag
	}
	var out bytes.Buffer
	out.Grow(len(frag))
	at := 0
	for i := 0; i < len(frag); {
		if frag[i] != '<' {
			i++
			continue
		}
		end := donorTagEnd(frag, i)
		if end <= i {
			i++
			continue
		}
		out.Write(frag[at:i])
		tag := frag[i:end]
		rewritten := donorRelAttrRE.ReplaceAllFunc(tag, func(m []byte) []byte {
			parts := donorRelAttrRE.FindSubmatch(m)
			if parts == nil {
				return m
			}
			newID, ok := mapping[string(parts[5])]
			if !ok {
				return m
			}
			b := make([]byte, 0, len(m)+len(newID))
			b = append(b, parts[1]...)
			b = append(b, parts[2]...)
			b = append(b, parts[3]...)
			b = append(b, parts[4]...)
			b = append(b, newID...)
			b = append(b, parts[6]...)
			return b
		})
		out.Write(rewritten)
		at = end
		i = end
	}
	if at < len(frag) {
		out.Write(frag[at:])
	}
	return out.Bytes()
}

// donorTagEnd returns the index just past the '>' that closes the tag opening
// at start, respecting quoted attribute values. It returns start when the '<'
// does not begin a well-formed tag.
func donorTagEnd(b []byte, start int) int {
	var quote byte
	for i := start + 1; i < len(b); i++ {
		c := b[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case '>':
			return i + 1
		case '<':
			return i
		}
	}
	return len(b)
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
	if cfgErr == nil && cfg.Width > 0 && cfg.Height > 0 {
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
	// GoPPT also embeds BMP and SVG, which image.DecodeConfig has no decoder
	// for; sniff their bytes so the imported-template path accepts the same
	// images the native writer does instead of failing them as unreadable.
	if ext, mime, w, h, ok := sniffVectorOrBitmapImage(body); ok {
		return body, w, h, ext, mime, nil
	}
	return nil, 0, 0, "", "", fmt.Errorf("pptx_slide_image_unreadable: %s: %v", p, cfgErr)
}

// sniffVectorOrBitmapImage recognises BMP and SVG payloads. BMP dimensions
// come from its header; SVG reports zero so callers pick a 4:3 box and skip
// cropping (the SVG carries its own viewBox).
func sniffVectorOrBitmapImage(body []byte) (ext, mime string, w, h int64, ok bool) {
	if len(body) >= 26 && body[0] == 'B' && body[1] == 'M' {
		width := int32(binary.LittleEndian.Uint32(body[18:22]))
		height := int32(binary.LittleEndian.Uint32(body[22:26]))
		if height < 0 { // top-down BMP stores a negative height
			height = -height
		}
		if width > 0 && height > 0 {
			return "bmp", "image/bmp", int64(width), int64(height), true
		}
		return "bmp", "image/bmp", 0, 0, true
	}
	head := bytes.TrimPrefix(body, []byte{0xEF, 0xBB, 0xBF})
	if len(head) > 1024 {
		head = head[:1024]
	}
	if bytes.Contains(bytes.ToLower(head), []byte("<svg")) {
		return "svg", "image/svg+xml", 0, 0, true
	}
	return "", "", 0, 0, false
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
	for n := maxN + 1; n < maxN+10000; n++ {
		name := "image" + strconv.Itoa(n) + "." + ext
		if _, exists := files["ppt/media/"+name]; !exists {
			return name
		}
	}
	return "image" + strconv.Itoa(maxN+10000) + "." + ext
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

func firstShapeID(el *xElem) int {
	for _, nv := range el.findAll("cNvPr") {
		if n, err := strconv.Atoi(strings.TrimSpace(nv.attr("id"))); err == nil && n > 0 {
			return n
		}
	}
	return 0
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

// appendTagAttr adds an attribute to an opening tag that does not carry it
// yet, inserting before the closing '>' or '/>'.
func appendTagAttr(tag []byte, name, val string) []byte {
	s := string(tag)
	end := len(s)
	if strings.HasSuffix(s, "/>") {
		end = len(s) - 2
	} else if strings.HasSuffix(s, ">") {
		end = len(s) - 1
	}
	return []byte(s[:end] + ` ` + name + `="` + escapeXMLAttr(val) + `"` + s[end:])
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
