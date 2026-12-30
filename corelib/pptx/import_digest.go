package pptx

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	importMaxCompressed   int64 = 16 << 20
	importMaxUncompressed int64 = 64 << 20
	importMaxEntry        int64 = 8 << 20
	importMaxEntries            = 800
	importMaxSlides             = 120
	importMaxRatio              = 16
	importDigestTextRunes       = 400
)

// ImportError is a refused PPT import. Category is the log bucket
// (ext, macro, limit, empty, no_text, open, model, slots, validate).
type ImportError struct {
	Category string
	Text     string
}

func (e *ImportError) Error() string {
	if e == nil {
		return ""
	}
	return e.Text
}

func importErr(category, text string) error {
	return &ImportError{Category: category, Text: text}
}

// ImportErrorCategory reports the log bucket for an import failure.
func ImportErrorCategory(err error) string {
	if ie, ok := err.(*ImportError); ok && ie != nil {
		return ie.Category
	}
	return ""
}

// ImportDigest is the structural reading the import model sees. It names
// text boxes and media files. It does not carry image bytes.
type ImportDigest struct {
	SlideWidthEMU  int64               `json:"slide_width_emu"`
	SlideHeightEMU int64               `json:"slide_height_emu"`
	Slides         []ImportDigestSlide `json:"slides"`
}

// ImportDigestSlide is one source slide in presentation order.
type ImportDigestSlide struct {
	Index      int                   `json:"index"`
	Background string                `json:"background,omitempty"`
	Shapes     []ImportDigestShape   `json:"shapes"`
	Pictures   []ImportDigestPicture `json:"pictures,omitempty"`
	Tables     []ImportDigestTable   `json:"tables,omitempty"`
	Charts     []ImportDigestChart   `json:"charts,omitempty"`
}

// ImportDigestShape is one shape that contains text, numbered only among
// those shapes, in document order (including shapes inside a group).
// X/Y/W/H are relative to slide dimensions (0-100); FontPt is the largest
// explicit font size in points when present.
type ImportDigestShape struct {
	Index            int      `json:"index"`
	Placeholder      string   `json:"placeholder,omitempty"`
	StockPlaceholder bool     `json:"stock_placeholder,omitempty"`
	RepeatedChrome   bool     `json:"repeated_chrome,omitempty"`
	X                int      `json:"x,omitempty"`
	Y                int      `json:"y,omitempty"`
	W                int      `json:"w,omitempty"`
	H                int      `json:"h,omitempty"`
	FontPt           int      `json:"font_pt,omitempty"`
	Paragraphs       []string `json:"paragraphs"`
}

// ImportDigestPicture is a picture on the slide. Class is a size heuristic
// (logo, qr, icon, hero, other), not a pixel measurement. Name is the shape
// name when the source file carries one. X/Y/W/H are 0-100% of slide size.
type ImportDigestPicture struct {
	Index   int    `json:"index"`
	Media   string `json:"media"`
	Class   string `json:"class"`
	Name    string `json:"name,omitempty"`
	X       int    `json:"x,omitempty"`
	Y       int    `json:"y,omitempty"`
	W       int    `json:"w,omitempty"`
	H       int    `json:"h,omitempty"`
	AreaPct int    `json:"area_pct,omitempty"`
}

// ImportDigestTable is one native table (p:graphicFrame/a:tbl). Sample is the
// first rows clipped to a small window so the import model can tell a data
// table from a layout table.
type ImportDigestTable struct {
	Index  int        `json:"index"`
	Rows   int        `json:"rows"`
	Cols   int        `json:"cols"`
	Header bool       `json:"header,omitempty"`
	Sample [][]string `json:"sample,omitempty"`
}

// ImportDigestChart is one native chart frame. Kind/Title/Categories/Series
// are best-effort readings of the chart part's cache; an unreadable or
// chartEx part still gets an entry so the model can mark it fillable.
type ImportDigestChart struct {
	Index      int      `json:"index"`
	ChartType  string   `json:"chart_type,omitempty"`
	Title      string   `json:"title,omitempty"`
	Categories []string `json:"categories,omitempty"`
	Series     []string `json:"series,omitempty"`
}

type importPackage struct {
	files      map[string][]byte
	slides     []importSlidePart
	width      int64
	height     int64
	compressed int64
}

type importSlidePart struct {
	part string
	rels string
}

// BuildImportDigest reads a .pptx and returns its fill map input.
// Limits are applied before any slide is parsed. Media stays inside the zip.
func BuildImportDigest(path string) (ImportDigest, error) {
	pkg, err := readImportPackage(path)
	if err != nil {
		return ImportDigest{}, err
	}
	return digestPackage(pkg)
}

func digestPackage(pkg *importPackage) (ImportDigest, error) {
	if len(pkg.slides) == 0 {
		return ImportDigest{}, importErr("empty", "这份 PPT 没有幻灯片，没法做成模板")
	}
	out := ImportDigest{SlideWidthEMU: pkg.width, SlideHeightEMU: pkg.height}
	replaceable := false
	for i, slide := range pkg.slides {
		root, err := documentElement(pkg.files[slide.part])
		if err != nil {
			return ImportDigest{}, importErr("open", "这份 PPT 打不开（可能已加密或已损坏）")
		}
		rels := relationshipTargets(pkg.files[slide.rels])
		view := ImportDigestSlide{Index: i, Background: mediaBase(rels[slideBackgroundEmbed(root, rels)])}
		for _, shape := range textShapes(root) {
			item := ImportDigestShape{
				Index:            len(view.Shapes),
				Placeholder:      shapePlaceholder(shape),
				StockPlaceholder: shapeIsStock(shape),
				FontPt:           shapeMaxFontPt(shape),
			}
			x, y, w, h := elementBoundsPct(shape, pkg.width, pkg.height)
			item.X, item.Y, item.W, item.H = x, y, w, h
			for _, p := range shapeParagraphs(shape) {
				item.Paragraphs = append(item.Paragraphs, clipRunes(paragraphText(p), importDigestTextRunes))
			}
			if !item.StockPlaceholder && shapeHasReplaceableText(shape) {
				replaceable = true
			}
			view.Shapes = append(view.Shapes, item)
		}
		for _, pic := range slidePics(root, rels) {
			media := mediaBase(rels[pictureMediaEmbed(pic, rels)])
			if media == "" {
				continue
			}
			cx, cy := pictureExtent(pic)
			x, y, w, h := elementBoundsPct(pic, pkg.width, pkg.height)
			areaPct := 0
			if cx > 0 && cy > 0 && pkg.width > 0 && pkg.height > 0 {
				ratio := (float64(cx) / float64(pkg.width)) * (float64(cy) / float64(pkg.height)) * 100
				areaPct = int(ratio + 0.5)
				if areaPct < 1 {
					areaPct = 1
				} else if areaPct > 100 {
					areaPct = 100
				}
			}
			view.Pictures = append(view.Pictures, ImportDigestPicture{
				Index:   len(view.Pictures),
				Media:   media,
				Class:   pictureClass(cx, cy, pkg.width, pkg.height),
				Name:    pictureName(pic),
				X:       x,
				Y:       y,
				W:       w,
				H:       h,
				AreaPct: areaPct,
			})
			replaceable = true
		}
		for _, tbl := range slideTableElems(root) {
			rows, cols, matrix := readImportTable(tbl)
			item := ImportDigestTable{
				Index:  len(view.Tables),
				Rows:   rows,
				Cols:   cols,
				Header: tableFirstRowLooksHeader(matrix),
				Sample: clipTableSample(matrix, 3, 4, 24),
			}
			replaceable = true
			view.Tables = append(view.Tables, item)
		}
		for _, ref := range slideChartRefs(root) {
			item := ImportDigestChart{Index: len(view.Charts)}
			part := resolvePart("ppt/slides", rels[ref.rid])
			if raw := pkg.files[part]; len(raw) > 0 {
				info := readImportChart(raw)
				item.ChartType, item.Title = info.ChartType, info.Title
				item.Categories, item.Series = info.Categories, info.Series
			}
			if item.ChartType == "" && strings.Contains(strings.ToLower(part), "chartex") {
				item.ChartType = "chartEx"
			}
			view.Charts = append(view.Charts, item)
			replaceable = true
		}
		out.Slides = append(out.Slides, view)
	}
	if !replaceable {
		return ImportDigest{}, importErr("no_text", "这份 PPT 没有可替换的文字，没法做成模板")
	}
	markRepeatedChromeShapes(&out)
	return out, nil
}

// markRepeatedChromeShapes flags text shapes whose non-empty lines appear on
// at least half of all slides in a deck (minimum 4 slides). In finished PPTs
// these are typically repeated footers, copyright lines, URLs, or headers that
// should stay fixed rather than become fill-in template slots.
func markRepeatedChromeShapes(digest *ImportDigest) {
	total := len(digest.Slides)
	if total < 4 {
		return
	}
	threshold := (total + 1) / 2
	if threshold < 3 {
		threshold = 3
	}
	textSlideCount := make(map[string]int)
	for _, slide := range digest.Slides {
		seen := make(map[string]bool)
		for _, sh := range slide.Shapes {
			if sh.StockPlaceholder {
				continue
			}
			for _, p := range sh.Paragraphs {
				norm := strings.Join(strings.Fields(p), " ")
				if norm == "" {
					continue
				}
				seen[norm] = true
			}
		}
		for norm := range seen {
			textSlideCount[norm]++
		}
	}
	for si := range digest.Slides {
		for shi := range digest.Slides[si].Shapes {
			sh := &digest.Slides[si].Shapes[shi]
			if sh.StockPlaceholder || isContentPlaceholder(sh.Placeholder) {
				continue
			}
			nonEmpty := 0
			allRepeated := true
			hasPlaceholderPrompt := false
			for _, p := range sh.Paragraphs {
				norm := strings.Join(strings.Fields(p), " ")
				if norm == "" {
					continue
				}
				if isUnfilledPlaceholderPrompt(norm) {
					hasPlaceholderPrompt = true
					break
				}
				nonEmpty++
				if textSlideCount[norm] < threshold {
					allRepeated = false
					break
				}
			}
			if !hasPlaceholderPrompt && nonEmpty > 0 && allRepeated {
				sh.RepeatedChrome = true
			}
		}
	}
}

func isContentPlaceholder(ph string) bool {
	switch strings.ToLower(strings.TrimSpace(ph)) {
	case "title", "ctrtitle", "subtitle", "body":
		return true
	default:
		return false
	}
}

func shapeHasReplaceableText(shape *xElem) bool {
	for _, p := range shapeParagraphs(shape) {
		if strings.TrimSpace(paragraphText(p)) != "" {
			return true
		}
	}
	return false
}

func textShapes(root *xElem) []*xElem {
	var out []*xElem
	for _, sp := range root.findAll("sp") {
		if len(sp.findAll("t")) > 0 {
			out = append(out, sp)
		}
	}
	return out
}

func shapePlaceholder(sp *xElem) string {
	for _, ph := range sp.findAll("ph") {
		if t := strings.TrimSpace(ph.attr("type")); t != "" {
			return t
		}
	}
	return ""
}

func shapeIsStock(sp *xElem) bool {
	ph := strings.ToLower(shapePlaceholder(sp))
	// Non-content master chrome placeholders stay excluded.
	switch ph {
	case "sldnum", "dt", "ftr", "hdr":
		return true
	}
	text := strings.TrimSpace(shapeAllText(sp))
	lower := strings.ToLower(text)
	for _, marker := range []string{
		"单击此处编辑", "点击此处编辑", "单击此处添加", "点击此处添加",
		"click to add", "click to edit",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	// An empty placeholder carries no replaceable text; a placeholder with
	// real authored content (as in finished PPTs) is treated as fillable.
	if ph != "" && text == "" {
		return true
	}
	return false
}

func shapeAllText(sp *xElem) string {
	var b strings.Builder
	for _, t := range sp.findAll("t") {
		b.WriteString(t.text)
	}
	return b.String()
}

func shapeParagraphs(sp *xElem) []*xElem {
	var body *xElem
	for _, child := range sp.children {
		if child.local == "txBody" {
			body = child
			break
		}
	}
	if body == nil {
		return nil
	}
	return body.findAll("p")
}

func paragraphText(p *xElem) string {
	var b strings.Builder
	for _, t := range p.findAll("t") {
		b.WriteString(t.text)
	}
	return b.String()
}

func slideBackgroundEmbed(root *xElem, rels map[string]string) string {
	for _, bg := range root.findAll("bg") {
		if id := pictureMediaEmbed(bg, rels); id != "" {
			return id
		}
	}
	return ""
}

func firstBlipEmbed(root *xElem) string {
	// A raster reference on <a:blip> wins over the Microsoft SVG extension.
	// Some generators write only <asvg:svgBlip r:embed> under a bare <a:blip>;
	// fall back to it so the digest and filler see that picture too.
	for _, blip := range root.findAll("blip") {
		if id := blip.attr("embed"); id != "" {
			return id
		}
	}
	for _, svg := range root.findAll("svgBlip") {
		if id := svg.attr("embed"); id != "" {
			return id
		}
	}
	return ""
}

func pictureExtent(pic *xElem) (int64, int64) {
	for _, ext := range pic.findAll("ext") {
		if ext.parent != nil && ext.parent.local == "xfrm" {
			return parseEMU(ext.attr("cx")), parseEMU(ext.attr("cy"))
		}
	}
	return 0, 0
}

func elementBoundsPct(el *xElem, slideCX, slideCY int64) (x, y, w, h int) {
	if el == nil || slideCX <= 0 || slideCY <= 0 {
		return 0, 0, 0, 0
	}
	var xfrm *xElem
	for _, spPr := range el.children {
		if spPr.local == "spPr" {
			xfrm = childByLocal(spPr, "xfrm")
			break
		}
	}
	if xfrm == nil {
		return 0, 0, 0, 0
	}
	if off := childByLocal(xfrm, "off"); off != nil {
		x = clampPct(parseEMU(off.attr("x")), slideCX)
		y = clampPct(parseEMU(off.attr("y")), slideCY)
	}
	if ext := childByLocal(xfrm, "ext"); ext != nil {
		w = clampPct(parseEMU(ext.attr("cx")), slideCX)
		h = clampPct(parseEMU(ext.attr("cy")), slideCY)
	}
	return x, y, w, h
}

func clampPct(val, total int64) int {
	if total <= 0 {
		return 0
	}
	pct := int((val * 100) / total)
	if pct < 0 {
		return 0
	}
	if pct > 100 {
		return 100
	}
	return pct
}

func shapeMaxFontPt(sp *xElem) int {
	if sp == nil {
		return 0
	}
	maxHundredths := 0
	for _, tag := range []string{"rPr", "defRPr", "endParaRPr"} {
		for _, el := range sp.findAll(tag) {
			if raw := strings.TrimSpace(el.attr("sz")); raw != "" {
				if n, err := strconv.Atoi(raw); err == nil && n > maxHundredths && n <= 40000 {
					maxHundredths = n
				}
			}
		}
	}
	if maxHundredths <= 0 {
		return 0
	}
	return (maxHundredths + 50) / 100
}

func pictureClass(cx, cy, slideCX, slideCY int64) string {
	if cx <= 0 || cy <= 0 {
		return "other"
	}
	maxDim, minDim := cx, cy
	if cy > maxDim {
		maxDim = cy
	}
	if cx < minDim {
		minDim = cx
	}
	slideMax := slideCX
	if slideCY > slideMax {
		slideMax = slideCY
	}
	if maxDim > 0 && float64(maxDim-minDim)/float64(maxDim) < 0.15 && slideMax > 0 && maxDim*4 < slideMax {
		return "qr"
	}
	if float64(cx)/float64(cy) > 2.2 {
		return "logo"
	}
	if slideCX > 0 && slideCY > 0 {
		areaRatio := (float64(cx) / float64(slideCX)) * (float64(cy) / float64(slideCY))
		if areaRatio >= 0.15 {
			return "hero"
		}
		if areaRatio <= 0.015 {
			return "icon"
		}
	}
	return "other"
}

func parseEMU(s string) int64 {
	n, _ := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	return n
}

func mediaBase(target string) string {
	target = strings.TrimSpace(target)
	if target == "" {
		return ""
	}
	return filepath.Base(filepath.FromSlash(target))
}

func relationshipTargets(rels []byte) map[string]string {
	out := map[string]string{}
	if len(rels) == 0 {
		return out
	}
	root, err := parseXMLTree(rels)
	if err != nil {
		return out
	}
	for _, rel := range root.findAll("Relationship") {
		id := rel.attr("Id")
		if id == "" {
			continue
		}
		out[id] = rel.attr("Target")
	}
	return out
}

func readImportPackage(path string) (*importPackage, error) {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return nil, importErr("open", "这份 PPT 打不开（可能已加密或已损坏）")
	}
	if info.Size() > importMaxCompressed {
		return nil, importErr("limit", "这份 PPT 超出导入大小限制")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, importErr("open", "这份 PPT 打不开（可能已加密或已损坏）")
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, importErr("open", "这份 PPT 打不开（可能已加密或已损坏）")
	}
	if len(zr.File) > importMaxEntries {
		return nil, importErr("limit", "这份 PPT 超出导入大小限制")
	}
	files := make(map[string][]byte, len(zr.File))
	var uncompressed int64
	var contentTypes []byte
	for _, f := range zr.File {
		name := filepath.ToSlash(f.Name)
		if name == "" || strings.HasSuffix(name, "/") {
			continue
		}
		if strings.Contains(name, "..") || strings.HasPrefix(name, "/") || filepath.IsAbs(name) {
			return nil, importErr("open", "这份 PPT 打不开（可能已加密或已损坏）")
		}
		if strings.EqualFold(filepath.Base(name), "vbaProject.bin") {
			return nil, importErr("macro", "这份 PPT 带有宏，不能导入")
		}
		if f.UncompressedSize64 > uint64(importMaxEntry) {
			return nil, importErr("limit", "这份 PPT 超出导入大小限制")
		}
		uncompressed += int64(f.UncompressedSize64)
		if uncompressed > importMaxUncompressed {
			return nil, importErr("limit", "这份 PPT 超出导入大小限制")
		}
		rc, err := f.Open()
		if err != nil {
			return nil, importErr("open", "这份 PPT 打不开（可能已加密或已损坏）")
		}
		body, err := io.ReadAll(io.LimitReader(rc, importMaxEntry+1))
		_ = rc.Close()
		if err != nil || int64(len(body)) > importMaxEntry {
			return nil, importErr("limit", "这份 PPT 超出导入大小限制")
		}
		files[name] = body
		if strings.EqualFold(name, "[Content_Types].xml") {
			contentTypes = body
		}
	}
	if int64(len(raw)) > 0 && uncompressed > 8<<20 && uncompressed/int64(len(raw)) > importMaxRatio {
		return nil, importErr("limit", "这份 PPT 超出导入大小限制")
	}
	if bytes.Contains(bytes.ToLower(contentTypes), []byte("vbaproject")) {
		return nil, importErr("macro", "这份 PPT 带有宏，不能导入")
	}
	pkg := &importPackage{files: files, compressed: int64(len(raw))}
	pkg.slides, pkg.width, pkg.height, err = slideOrder(files)
	if err != nil {
		return nil, err
	}
	if len(pkg.slides) > importMaxSlides {
		return nil, importErr("limit", "这份 PPT 超出导入大小限制")
	}
	return pkg, nil
}

func slideOrder(files map[string][]byte) ([]importSlidePart, int64, int64, error) {
	pres := files["ppt/presentation.xml"]
	if len(pres) == 0 {
		return nil, 0, 0, importErr("empty", "这份 PPT 没有幻灯片，没法做成模板")
	}
	root, err := documentElement(pres)
	if err != nil {
		return nil, 0, 0, importErr("open", "这份 PPT 打不开（可能已加密或已损坏）")
	}
	var width, height int64
	for _, sz := range root.findAll("sldSz") {
		width, height = parseEMU(sz.attr("cx")), parseEMU(sz.attr("cy"))
		break
	}
	rels := relationshipTargets(files["ppt/_rels/presentation.xml.rels"])
	var slides []importSlidePart
	for _, id := range root.findAll("sldId") {
		target := rels[id.attrPrefixed("id")]
		part := resolvePart("ppt", target)
		if part == "" || !isSlidePartName(part) {
			continue
		}
		if _, ok := files[part]; !ok {
			return nil, 0, 0, importErr("open", "这份 PPT 打不开（可能已加密或已损坏）")
		}
		slides = append(slides, importSlidePart{part: part, rels: slideRelsName(part)})
	}
	if len(slides) == 0 {
		return nil, 0, 0, importErr("empty", "这份 PPT 没有幻灯片，没法做成模板")
	}
	return slides, width, height, nil
}

func resolvePart(base, target string) string {
	target = strings.TrimSpace(filepath.ToSlash(target))
	if target == "" {
		return ""
	}
	if strings.HasPrefix(target, "/") {
		return strings.TrimPrefix(target, "/")
	}
	parts := strings.Split(base, "/")
	for _, part := range strings.Split(target, "/") {
		switch part {
		case "", ".":
		case "..":
			if len(parts) == 0 {
				return ""
			}
			parts = parts[:len(parts)-1]
		default:
			parts = append(parts, part)
		}
	}
	return strings.Join(parts, "/")
}

func isSlidePartName(name string) bool {
	base := filepath.Base(name)
	if !strings.HasPrefix(base, "slide") || !strings.HasSuffix(base, ".xml") {
		return false
	}
	num := strings.TrimSuffix(strings.TrimPrefix(base, "slide"), ".xml")
	if num == "" {
		return false
	}
	for _, c := range num {
		if c < '0' || c > '9' {
			return false
		}
	}
	return strings.HasPrefix(filepath.ToSlash(name), "ppt/slides/")
}

func slideRelsName(part string) string {
	return filepath.ToSlash(filepath.Dir(part)) + "/_rels/" + filepath.Base(part) + ".rels"
}

type importChartRef struct {
	frame *xElem
	rid   string
}

// slideChartRefs lists native chart frames in document order. The frame is
// either the base chart or a chartEx frame; both occupy one digest chart slot.
func slideChartRefs(root *xElem) []importChartRef {
	var out []importChartRef
	for _, gf := range root.findAll("graphicFrame") {
		data := childByLocal(gf, "graphic")
		if data == nil {
			continue
		}
		gd := childByLocal(data, "graphicData")
		if gd == nil {
			continue
		}
		uri := strings.ToLower(strings.TrimSpace(gd.attr("uri")))
		if !strings.HasSuffix(uri, "/chart") && !strings.HasSuffix(uri, "/chartex") {
			continue
		}
		rid := ""
		for _, chart := range gf.findAll("chart") {
			if id := chart.attrPrefixed("id"); id != "" {
				rid = id
				break
			}
		}
		out = append(out, importChartRef{frame: gf, rid: rid})
	}
	return out
}

func childByLocal(el *xElem, local string) *xElem {
	if el == nil {
		return nil
	}
	for _, child := range el.children {
		if child.local == local {
			return child
		}
	}
	return nil
}

// slideTableElems returns every a:tbl in document order. The digest and the
// filler both use this order so a slot's table index keeps its meaning.
func slideTableElems(root *xElem) []*xElem {
	return root.findAll("tbl")
}

// slidePics returns the pictures whose blip resolves to a media target, in
// document order. digestPackage and fillPictures share this filter so a slot
// picture index means the same picture on both sides.
func slidePics(root *xElem, rels map[string]string) []*xElem {
	var out []*xElem
	for _, pic := range root.findAll("pic") {
		if mediaBase(rels[pictureMediaEmbed(pic, rels)]) != "" {
			out = append(out, pic)
		}
	}
	return out
}

// pictureMediaEmbed resolves the media embed a picture actually points at,
// preferring a raster <a:blip> reference over the Microsoft SVG extension but
// skipping a reference whose relationship is missing so a valid svgBlip can
// still win (matching GoPPT's reader fallback).
func pictureMediaEmbed(pic *xElem, rels map[string]string) string {
	for _, blip := range pic.findAll("blip") {
		if id := blip.attr("embed"); id != "" && mediaBase(rels[id]) != "" {
			return id
		}
	}
	for _, svg := range pic.findAll("svgBlip") {
		if id := svg.attr("embed"); id != "" && mediaBase(rels[id]) != "" {
			return id
		}
	}
	return ""
}

func pictureName(pic *xElem) string {
	for _, nv := range pic.findAll("cNvPr") {
		if name := strings.TrimSpace(nv.attr("name")); name != "" {
			return name
		}
	}
	return ""
}

func readImportTable(tbl *xElem) (int, int, [][]string) {
	var matrix [][]string
	for _, tr := range tbl.children {
		if tr.local != "tr" {
			continue
		}
		var row []string
		for _, tc := range tr.children {
			if tc.local != "tc" {
				continue
			}
			row = append(row, tableCellText(tc))
		}
		matrix = append(matrix, row)
	}
	rows := len(matrix)
	cols := 0
	for _, row := range matrix {
		if len(row) > cols {
			cols = len(row)
		}
	}
	return rows, cols, matrix
}

func tableCellText(tc *xElem) string {
	var parts []string
	for _, p := range tc.findAll("p") {
		if text := strings.TrimSpace(paragraphText(p)); text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n")
}

func tableFirstRowLooksHeader(matrix [][]string) bool {
	if len(matrix) < 2 || len(matrix[0]) == 0 {
		return false
	}
	for _, cell := range matrix[0] {
		if strings.TrimSpace(cell) == "" {
			return false
		}
	}
	return true
}

func clipTableSample(matrix [][]string, maxRows, maxCols, maxRunes int) [][]string {
	if len(matrix) == 0 {
		return nil
	}
	rows := len(matrix)
	if rows > maxRows {
		rows = maxRows
	}
	out := make([][]string, 0, rows)
	for r := 0; r < rows; r++ {
		cols := len(matrix[r])
		if cols > maxCols {
			cols = maxCols
		}
		row := make([]string, 0, cols)
		for c := 0; c < cols; c++ {
			row = append(row, clipRunes(matrix[r][c], maxRunes))
		}
		out = append(out, row)
	}
	return out
}

type importChartInfo struct {
	ChartType  string
	Title      string
	Categories []string
	Series     []string
}

func readImportChart(raw []byte) importChartInfo {
	root, err := documentElement(raw)
	if err != nil {
		return importChartInfo{}
	}
	info := importChartInfo{}
	for _, pa := range root.findAll("plotArea") {
		for _, child := range pa.children {
			if typ := chartDigestType(child.local); typ != "" {
				info.ChartType = typ
				break
			}
		}
		if info.ChartType != "" {
			break
		}
	}
	for _, title := range root.findAll("title") {
		var parts []string
		for _, t := range title.findAll("t") {
			if text := strings.TrimSpace(t.text); text != "" {
				parts = append(parts, text)
			}
		}
		if len(parts) > 0 {
			info.Title = clipRunes(strings.Join(parts, " "), 60)
			break
		}
	}
	for _, ser := range root.findAll("ser") {
		name := ""
		for _, tx := range ser.findAll("tx") {
			for _, v := range tx.findAll("v") {
				if text := strings.TrimSpace(v.text); text != "" {
					name = text
					break
				}
			}
			if name == "" {
				for _, t := range tx.findAll("t") {
					if text := strings.TrimSpace(t.text); text != "" {
						name = text
						break
					}
				}
			}
			if name != "" {
				break
			}
		}
		if name != "" && len(info.Series) < 8 {
			info.Series = append(info.Series, clipRunes(name, 40))
		}
		if len(info.Categories) == 0 {
			for _, cat := range ser.findAll("cat") {
				for _, v := range cat.findAll("v") {
					if text := strings.TrimSpace(v.text); text != "" {
						info.Categories = append(info.Categories, clipRunes(text, 30))
						if len(info.Categories) >= 10 {
							break
						}
					}
				}
				if len(info.Categories) > 0 {
					break
				}
			}
		}
		if len(info.Series) >= 8 {
			break
		}
	}
	return info
}

func chartDigestType(local string) string {
	switch local {
	case "barChart":
		return "bar"
	case "bar3DChart":
		return "bar3d"
	case "lineChart":
		return "line"
	case "line3DChart":
		return "line3d"
	case "pieChart":
		return "pie"
	case "pie3DChart":
		return "pie3d"
	case "doughnutChart":
		return "doughnut"
	case "areaChart":
		return "area"
	case "area3DChart":
		return "area3d"
	case "radarChart":
		return "radar"
	case "scatterChart":
		return "scatter"
	case "bubbleChart":
		return "bubble"
	case "stockChart":
		return "stock"
	case "surfaceChart":
		return "surface"
	case "surface3DChart":
		return "surface3d"
	}
	return ""
}
