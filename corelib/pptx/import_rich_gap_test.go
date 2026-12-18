package pptx

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	ppt "github.com/Vantagics/GoPPT"
)

func gapWritePNG(t *testing.T, path string, w, h int, c color.RGBA) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for x := 0; x < w; x++ {
		for y := 0; y < h; y++ {
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func gapReadZip(t *testing.T, path string) map[string][]byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	files, err := unzipBytes(raw)
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func gapWriteZip(t *testing.T, path string, files map[string][]byte) {
	t.Helper()
	if err := writeZipFile(path, files); err != nil {
		t.Fatal(err)
	}
}

// gapTextTemplate writes a two-slide text template (cover shape + content
// title and body shape with the requested body height).
func gapTextTemplate(t *testing.T, dir string, bodyHeight int64) string {
	t.Helper()
	master := filepath.Join(dir, "text-master.pptx")
	p := ppt.New()
	p.GetLayout().SetLayout(ppt.LayoutScreen16x9)
	cover := p.GetActiveSlide()
	ct := cover.CreateRichTextShape()
	ct.SetOffsetX(600000).SetOffsetY(500000).SetWidth(9000000).SetHeight(900000)
	ct.GetActiveParagraph().CreateTextRun("旧封面")
	content := p.CreateSlide()
	title := content.CreateRichTextShape()
	title.SetOffsetX(600000).SetOffsetY(300000).SetWidth(9000000).SetHeight(600000)
	title.GetActiveParagraph().CreateTextRun("旧标题")
	body := content.CreateRichTextShape()
	body.SetOffsetX(600000).SetOffsetY(1200000).SetWidth(10500000).SetHeight(bodyHeight)
	body.GetActiveParagraph().CreateTextRun("旧正文")
	if err := p.Save(master); err != nil {
		t.Fatal(err)
	}
	return master
}

func gapTextSlots() ImportedSlotMap {
	return ImportedSlotMap{Slides: []ImportedSlideSlot{
		{Index: 0, Role: "cover", Clone: "once", Texts: []ImportedTextSlot{
			{Shape: 0, Paragraph: 0, Fill: true, Slot: "title"},
		}},
		{Index: 1, Role: "content", Clone: "per_content", Texts: []ImportedTextSlot{
			{Shape: 0, Paragraph: 0, Fill: true, Slot: "title"},
			{Shape: 1, Paragraph: 0, Fill: true, Slot: "body"},
		}},
	}}
}

func TestReviewDonorRelIDRewriteIsSinglePassAndAttributeScoped(t *testing.T) {
	frag := []byte(`<p:graphicFrame><p:nvGraphicFramePr><p:cNvPr id="2" name="rId2"/></p:nvGraphicFramePr><a:graphic><a:graphicData uri="x"><a:blip r:embed="rId2"/><a:hlinkClick r:id="rId1"/><a:t>rId2</a:t><a:x invalid="rId1"/></a:graphicData></a:graphic></p:graphicFrame>`)
	rels := map[string]donorRel{
		"rId1": {typ: "http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink", target: "https://example.com/a", external: true},
		"rId2": {typ: "http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink", target: "https://example.com/b", external: true},
	}
	st := &richSlideState{rels: []byte(emptyRels), nextRel: 1}
	out, err := st.attachDonorFragment(frag, map[string][]byte{}, rels)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	// rId2 is referenced first and becomes rId1; rId1 becomes rId2. A second
	// sequential pass would rewrite the just-inserted rId1 back into rId2.
	for _, want := range []string{`r:embed="rId1"`, `r:id="rId2"`, `<a:t>rId2</a:t>`, `invalid="rId1"`, `name="rId2"`} {
		if !strings.Contains(got, want) {
			t.Fatalf("rewritten fragment missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, `r:embed="rId2"`) || strings.Contains(got, `r:id="rId1"`) {
		t.Fatalf("relationship ids were not mapped cleanly:\n%s", got)
	}
	relsOut := string(st.rels)
	if strings.Count(relsOut, "<Relationship ") != 2 {
		t.Fatalf("expected two external relationships, got:\n%s", relsOut)
	}
	if !strings.Contains(relsOut, `Id="rId1"`) || !strings.Contains(relsOut, `Id="rId2"`) {
		t.Fatalf("relationship ids missing:\n%s", relsOut)
	}
}

func TestReviewNamespaceRepairOnBareTemplate(t *testing.T) {
	dir := t.TempDir()
	master := gapTextTemplate(t, dir, 4400000)
	patched := filepath.Join(dir, "bare-master.pptx")
	files := gapReadZip(t, master)
	slidePart := "ppt/slides/slide2.xml"
	slide := string(files[slidePart])
	const relNS = ` xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"`
	if !strings.Contains(slide, relNS) {
		t.Fatalf("GoPPT template slide has no xmlns:r: %s", slide[:400])
	}
	files[slidePart] = []byte(strings.Replace(slide, relNS, "", 1))
	gapWriteZip(t, patched, files)

	pic := filepath.Join(dir, "photo.png")
	gapWritePNG(t, pic, 40, 20, color.RGBA{B: 200, A: 255})
	dst := filepath.Join(dir, "out.pptx")
	outline := Outline{Title: "新封面", Slides: []OutlineSlide{{
		Title:   "新内容标题",
		Bullets: []string{"要点一"},
		Tables:  []OutlineTable{{Headers: []string{"指标", "目标"}, Rows: [][]string{{"营收", "100"}}}},
		Images:  []OutlineImage{{Path: pic}},
	}}}
	if err := FillImportedDeck(dst, patched, gapTextSlots(), outline); err != nil {
		t.Fatal(err)
	}
	outFiles := gapReadZip(t, dst)
	outSlide := string(outFiles["ppt/slides/slide2.xml"])
	for _, ns := range []string{
		`xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"`,
		`xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"`,
		`xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"`,
	} {
		if !strings.Contains(outSlide, ns) {
			t.Fatalf("output slide root lacks %s:\n%s", ns, outSlide[:500])
		}
	}
	if !strings.Contains(outSlide, `r:embed="`) {
		t.Fatal("expected injected image to reference a relationship")
	}
	if _, err := ppt.Open(dst); err != nil {
		t.Fatalf("repaired deck cannot be reopened: %v", err)
	}
}

func TestReviewMergedTemplateCellAndMultilineSanitizedCell(t *testing.T) {
	dir := t.TempDir()
	master := filepath.Join(dir, "table-master.pptx")
	p := ppt.New()
	p.GetLayout().SetLayout(ppt.LayoutScreen16x9)
	cover := p.GetActiveSlide()
	ct := cover.CreateRichTextShape()
	ct.SetOffsetX(600000).SetOffsetY(500000).SetWidth(9000000).SetHeight(900000)
	ct.GetActiveParagraph().CreateTextRun("旧封面")
	content := p.CreateSlide()
	title := content.CreateRichTextShape()
	title.SetOffsetX(600000).SetOffsetY(300000).SetWidth(9000000).SetHeight(600000)
	title.GetActiveParagraph().CreateTextRun("旧标题")
	tbl := content.CreateTableShape(3, 3)
	tbl.SetOffsetX(600000).SetOffsetY(1300000).SetWidth(6000000).SetHeight(2400000)
	for r := 0; r < 3; r++ {
		for c := 0; c < 3; c++ {
			tbl.GetCell(r, c).SetText("旧表格")
		}
	}
	tbl.GetCell(1, 0).SetFill(ppt.NewFill().SetSolid(ppt.NewColor("00FF00")))
	tbl.GetCell(1, 1).SetFill(ppt.NewFill().SetSolid(ppt.NewColor("FF0000")))
	tbl.GetCell(1, 2).SetFill(ppt.NewFill().SetSolid(ppt.NewColor("0000FF")))
	if err := p.Save(master); err != nil {
		t.Fatal(err)
	}

	// Mark the first cell of body row 1 as a horizontal-merge continuation:
	// cloning it would drop the body styling that lives on the next cell.
	files := gapReadZip(t, master)
	slidePart := "ppt/slides/slide2.xml"
	raw := files[slidePart]
	root, err := documentElement(raw)
	if err != nil {
		t.Fatal(err)
	}
	tables := slideTableElems(root)
	if len(tables) != 1 {
		t.Fatalf("template tables = %d", len(tables))
	}
	trs := tables[0].findAll("tr")
	if len(trs) < 2 {
		t.Fatalf("template rows = %d", len(trs))
	}
	firstCell := firstCellOfRow(trs[1])
	if firstCell == nil {
		t.Fatal("no template body cell")
	}
	tag := raw[firstCell.start:firstCell.innerStart]
	var newTag []byte
	if firstCell.selfClose {
		idx := bytes.LastIndex(tag, []byte("/>"))
		newTag = append(append(append([]byte{}, tag[:idx]...), []byte(` hMerge="1"`)...), tag[idx:]...)
	} else {
		idx := bytes.LastIndexByte(tag, '>')
		newTag = append(append(append([]byte{}, tag[:idx]...), []byte(` hMerge="1"`)...), tag[idx:]...)
	}
	raw = applyXMLEdits(raw, []xmlEdit{{start: firstCell.start, end: firstCell.innerStart, repl: newTag}})
	files[slidePart] = raw
	patched := filepath.Join(dir, "merged-master.pptx")
	gapWriteZip(t, patched, files)

	slots := ImportedSlotMap{Slides: []ImportedSlideSlot{
		{Index: 0, Role: "cover", Clone: "once", Texts: []ImportedTextSlot{{Shape: 0, Paragraph: 0, Fill: true, Slot: "title"}}},
		{Index: 1, Role: "content", Clone: "per_content", Texts: []ImportedTextSlot{{Shape: 0, Paragraph: 0, Fill: true, Slot: "title"}},
			Tables: []ImportedTableSlot{{Table: 0, Fill: true}}},
	}}
	dst := filepath.Join(dir, "out.pptx")
	outline := Outline{Title: "新封面", Slides: []OutlineSlide{{
		Title: "新内容标题",
		Tables: []OutlineTable{{Rows: [][]string{
			{"甲\n乙\x01", "B"},
			{"C", "D"},
		}}},
	}}}
	if err := FillImportedDeck(dst, patched, slots, outline); err != nil {
		t.Fatal(err)
	}
	outFiles := gapReadZip(t, dst)
	outSlide := string(outFiles["ppt/slides/slide2.xml"])
	if strings.Contains(outSlide, "\x01") {
		t.Fatal("control character from a cell leaked into the slide XML")
	}
	if strings.Contains(outSlide, "旧表格") {
		t.Fatal("sample table text survived the fill")
	}
	if strings.Contains(outSlide, "hMerge") || strings.Contains(outSlide, "gridSpan") {
		t.Fatalf("merge attributes survived the rebuilt table:\n%s", outSlide)
	}
	if !strings.Contains(strings.ToUpper(outSlide), "FF0000") {
		t.Fatalf("body cell style was not cloned from the first non-merged template cell:\n%s", outSlide)
	}
	if strings.Contains(strings.ToUpper(outSlide), "00FF00") {
		t.Fatalf("merged continuation cell was cloned as the body template:\n%s", outSlide)
	}
	outRoot, err := documentElement(outFiles[slidePart])
	if err != nil {
		t.Fatal(err)
	}
	outTables := slideTableElems(outRoot)
	if len(outTables) != 1 {
		t.Fatalf("output tables = %d", len(outTables))
	}
	rows, cols, matrix := readImportTable(outTables[0])
	if rows != 2 || cols != 2 {
		t.Fatalf("output table = %dx%d", rows, cols)
	}
	if matrix[0][0] != "甲\n乙" {
		t.Fatalf("multi-line cell text = %q, want two paragraphs", matrix[0][0])
	}
}

func TestReviewCrampedBodyShrinksAndDoesNotOverlap(t *testing.T) {
	dir := t.TempDir()
	const bodyH = int64(1371600) // 1.5in
	master := gapTextTemplate(t, dir, bodyH)
	dst := filepath.Join(dir, "out.pptx")
	outline := Outline{Title: "新封面", Slides: []OutlineSlide{{
		Title:   "新正文标题",
		Bullets: []string{"要点一"},
		Tables:  []OutlineTable{{Headers: []string{"指标", "目标"}, Rows: [][]string{{"营收", "100"}}}},
	}}}
	if err := FillImportedDeck(dst, master, gapTextSlots(), outline); err != nil {
		t.Fatal(err)
	}
	files := gapReadZip(t, dst)
	slide := files["ppt/slides/slide2.xml"]
	root, err := documentElement(slide)
	if err != nil {
		t.Fatal(err)
	}
	shapes := textShapes(root)
	if len(shapes) < 2 {
		t.Fatalf("content shapes = %d", len(shapes))
	}
	_, bodyY, _, bodyCY := shapeTransform(shapes[1])
	tables := slideTableElems(root)
	if len(tables) != 1 {
		t.Fatalf("injected tables = %d", len(tables))
	}
	frame := enclosingGraphicFrame(tables[0])
	if frame == nil {
		t.Fatal("injected table has no graphicFrame")
	}
	_, tableY, _, _ := shapeTransform(frame)
	if bodyCY >= bodyH {
		t.Fatalf("body was not shrunk in the cramped template: cy=%d", bodyCY)
	}
	if bodyY+bodyCY > tableY {
		t.Fatalf("body overlaps injected content: body bottom=%d table y=%d", bodyY+bodyCY, tableY)
	}
	if !strings.Contains(string(slide), "营收") {
		t.Fatal("injected table content missing")
	}
	if _, err := ppt.Open(dst); err != nil {
		t.Fatalf("cramped-template output cannot be reopened: %v", err)
	}

	// A body too small for a content band is refused instead of overlapping.
	tinyDir := t.TempDir()
	tinyMaster := gapTextTemplate(t, tinyDir, int64(365760)) // 0.4in
	err = FillImportedDeck(filepath.Join(tinyDir, "out.pptx"), tinyMaster, gapTextSlots(), outline)
	if err == nil || !strings.Contains(err.Error(), "pptx_slide_rich_no_room") {
		t.Fatalf("tiny body should be refused with no_room, got %v", err)
	}
}

func TestReviewSlidePicsIgnoresUnresolvedMedia(t *testing.T) {
	xml := `<p:sld><p:cSld><p:spTree><p:pic><p:blipFill><a:blip r:embed="rId2"/></p:blipFill></p:pic><p:pic><p:blipFill><a:blip r:embed="rId9"/></p:blipFill></p:pic></p:spTree></p:cSld></p:sld>`
	root, err := documentElement([]byte(xml))
	if err != nil {
		t.Fatal(err)
	}
	pics := slidePics(root, map[string]string{"rId2": "../media/image1.png"})
	if len(pics) != 1 {
		t.Fatalf("slidePics returned %d pictures, want 1", len(pics))
	}
}
