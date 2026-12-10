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
	importMaxSlides             = 40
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
}

// ImportDigestShape is one shape that contains text, numbered only among
// those shapes, in document order (including shapes inside a group).
type ImportDigestShape struct {
	Index            int      `json:"index"`
	Placeholder      string   `json:"placeholder,omitempty"`
	StockPlaceholder bool     `json:"stock_placeholder,omitempty"`
	Paragraphs       []string `json:"paragraphs"`
}

// ImportDigestPicture is a picture on the slide. Class is a size heuristic
// (logo, qr, other), not a pixel measurement.
type ImportDigestPicture struct {
	Media string `json:"media"`
	Class string `json:"class"`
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
		view := ImportDigestSlide{Index: i, Background: mediaBase(rels[slideBackgroundEmbed(root)])}
		for _, shape := range textShapes(root) {
			item := ImportDigestShape{
				Index:            len(view.Shapes),
				Placeholder:      shapePlaceholder(shape),
				StockPlaceholder: shapeIsStock(shape),
			}
			for _, p := range shapeParagraphs(shape) {
				item.Paragraphs = append(item.Paragraphs, clipRunes(paragraphText(p), importDigestTextRunes))
			}
			if !item.StockPlaceholder && shapeHasReplaceableText(shape) {
				replaceable = true
			}
			view.Shapes = append(view.Shapes, item)
		}
		for _, pic := range root.findAll("pic") {
			media := mediaBase(rels[firstBlipEmbed(pic)])
			if media == "" {
				continue
			}
			cx, cy := pictureExtent(pic)
			view.Pictures = append(view.Pictures, ImportDigestPicture{
				Media: media,
				Class: pictureClass(cx, cy, pkg.width, pkg.height),
			})
		}
		out.Slides = append(out.Slides, view)
	}
	if !replaceable {
		return ImportDigest{}, importErr("no_text", "这份 PPT 没有可替换的文字，没法做成模板")
	}
	return out, nil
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
	if shapePlaceholder(sp) != "" {
		return true
	}
	for _, t := range sp.findAll("t") {
		if strings.Contains(t.text, "单击此处编辑") {
			return true
		}
	}
	return false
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

func slideBackgroundEmbed(root *xElem) string {
	for _, bg := range root.findAll("bg") {
		if id := firstBlipEmbed(bg); id != "" {
			return id
		}
	}
	return ""
}

func firstBlipEmbed(root *xElem) string {
	for _, blip := range root.findAll("blip") {
		if id := blip.attr("embed"); id != "" {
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
