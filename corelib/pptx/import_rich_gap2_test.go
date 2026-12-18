package pptx

import (
	"bytes"
	"encoding/binary"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"

	ppt "github.com/Vantagics/GoPPT"
)

func gapBMP(w, h int) []byte {
	row := ((w*3 + 3) / 4) * 4
	size := 54 + row*h
	b := make([]byte, 54)
	b[0], b[1] = 'B', 'M'
	binary.LittleEndian.PutUint32(b[2:6], uint32(size))
	binary.LittleEndian.PutUint32(b[10:14], 54)
	binary.LittleEndian.PutUint32(b[14:18], 40)
	binary.LittleEndian.PutUint32(b[18:22], uint32(w))
	binary.LittleEndian.PutUint32(b[22:26], uint32(h))
	binary.LittleEndian.PutUint16(b[26:28], 1)
	binary.LittleEndian.PutUint16(b[28:30], 24)
	binary.LittleEndian.PutUint32(b[34:38], uint32(row*h))
	return append(b, make([]byte, row*h)...)
}

func gapPictureTemplate(t *testing.T, dir string) string {
	t.Helper()
	oldPic := filepath.Join(dir, "old.png")
	gapWritePNG(t, oldPic, 64, 32, color.RGBA{R: 200, A: 255})
	imgData, err := os.ReadFile(oldPic)
	if err != nil {
		t.Fatal(err)
	}
	master := filepath.Join(dir, "pic-master.pptx")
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
	pic := content.AddImageData(imgData, "image/png")
	pic.SetOffsetX(600000).SetOffsetY(1300000).SetWidth(1800000).SetHeight(1200000)
	if err := p.Save(master); err != nil {
		t.Fatal(err)
	}
	return master
}

func gapNamedPNG(t *testing.T, path string, w, h int, c color.RGBA) string {
	t.Helper()
	gapWritePNG(t, path, w, h, c)
	return path
}

func TestReview2ImportedFillAcceptsBMPAndSVGImages(t *testing.T) {
	dir := t.TempDir()
	bmpPath := filepath.Join(dir, "photo.bmp")
	if err := os.WriteFile(bmpPath, gapBMP(40, 20), 0o644); err != nil {
		t.Fatal(err)
	}
	svgBytes := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 50"><rect width="100" height="50" fill="#09f"/></svg>`)
	svgPath := filepath.Join(dir, "photo.svg")
	if err := os.WriteFile(svgPath, svgBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	// Injection path: text template, both images injected as donor fragments.
	master := gapTextTemplate(t, dir, 4400000)
	dst := filepath.Join(dir, "inject-out.pptx")
	outline := Outline{Title: "新封面", Slides: []OutlineSlide{{
		Title:   "新内容标题",
		Bullets: []string{"要点一"},
		Images:  []OutlineImage{{Path: bmpPath}, {Path: svgPath}},
	}}}
	if err := FillImportedDeck(dst, master, gapTextSlots(), outline); err != nil {
		t.Fatalf("injection rejected bmp/svg: %v", err)
	}
	got := gapReadZip(t, dst)
	slide := string(got["ppt/slides/slide2.xml"])
	rels := string(got["ppt/slides/_rels/slide2.xml.rels"])
	if !strings.Contains(rels, ".bmp") || !strings.Contains(rels, ".svg") {
		t.Fatalf("injected rels missing bmp/svg media:\n%s", rels)
	}
	ct := strings.ToLower(string(got["[Content_Types].xml"]))
	if !strings.Contains(ct, "image/bmp") || !strings.Contains(ct, "image/svg+xml") {
		t.Fatalf("content types missing bmp/svg:\n%s", ct)
	}
	root, err := documentElement([]byte(slide))
	if err != nil {
		t.Fatal(err)
	}
	pics := slidePics(root, relationshipTargets([]byte(rels)))
	if len(pics) != 2 {
		t.Fatalf("injected picture count = %d, want 2", len(pics))
	}
	for _, pic := range pics {
		_, _, _, cy := shapeTransform(pic)
		if cy <= 0 {
			t.Fatalf("injected picture has zero height: cy=%d", cy)
		}
	}
	if _, err := ppt.Open(dst); err != nil {
		t.Fatalf("injection output cannot be reopened: %v", err)
	}

	// Replacement path: template picture slot filled with each format.
	picMaster := gapPictureTemplate(t, dir)
	slots := ImportedSlotMap{Slides: []ImportedSlideSlot{
		{Index: 0, Role: "cover", Clone: "once", Texts: []ImportedTextSlot{{Shape: 0, Paragraph: 0, Fill: true, Slot: "title"}}},
		{Index: 1, Role: "content", Clone: "per_content", Texts: []ImportedTextSlot{{Shape: 0, Paragraph: 0, Fill: true, Slot: "title"}},
			Pictures: []ImportedPictureSlot{{Picture: 0, Fill: true}}},
	}}
	for _, img := range []struct {
		path, ext string
		body      []byte
	}{
		{bmpPath, ".bmp", nil},
		{svgPath, ".svg", svgBytes},
	} {
		outPath := filepath.Join(dir, "replace"+img.ext+".pptx")
		replOutline := Outline{Title: "新封面", Slides: []OutlineSlide{{Title: "新内容标题", Images: []OutlineImage{{Path: img.path}}}}}
		if err := FillImportedDeck(outPath, picMaster, slots, replOutline); err != nil {
			t.Fatalf("replacement rejected %s: %v", img.ext, err)
		}
		outFiles := gapReadZip(t, outPath)
		outRels := string(outFiles["ppt/slides/_rels/slide2.xml.rels"])
		if !strings.Contains(outRels, img.ext) {
			t.Fatalf("replacement rels missing %s:\n%s", img.ext, outRels)
		}
		found := false
		for name, body := range outFiles {
			if strings.HasPrefix(name, "ppt/media/") && strings.HasSuffix(name, img.ext) {
				found = true
				if img.body != nil && !bytes.Equal(body, img.body) {
					t.Fatalf("embedded %s bytes differ", img.ext)
				}
			}
		}
		if !found {
			t.Fatalf("replacement package has no %s media", img.ext)
		}
		if _, err := ppt.Open(outPath); err != nil {
			t.Fatalf("replacement %s output cannot be reopened: %v", img.ext, err)
		}
	}
}

func TestReview2ImportedFillMapsRichContentPerContentPage(t *testing.T) {
	dir := t.TempDir()
	master := gapTextTemplate(t, dir, 4400000)
	dst := filepath.Join(dir, "multi.pptx")
	imgA := gapNamedPNG(t, filepath.Join(dir, "a.png"), 40, 20, color.RGBA{R: 220, A: 255})
	imgB := gapNamedPNG(t, filepath.Join(dir, "b.png"), 20, 40, color.RGBA{G: 220, A: 255})
	outline := Outline{Title: "新封面", Slides: []OutlineSlide{
		{Title: "第一章标题", Bullets: []string{"甲要点"},
			Tables: []OutlineTable{{Headers: []string{"项", "值"}, Rows: [][]string{{"页一数据", "11"}}}},
			Images: []OutlineImage{{Path: imgA}}},
		{Title: "第二章标题", Bullets: []string{"乙要点"},
			Tables: []OutlineTable{{Headers: []string{"项", "值"}, Rows: [][]string{{"页二数据", "22"}}}},
			Images: []OutlineImage{{Path: imgB}}},
	}}
	if err := FillImportedDeck(dst, master, gapTextSlots(), outline); err != nil {
		t.Fatal(err)
	}
	files := gapReadZip(t, dst)
	s2 := string(files["ppt/slides/slide2.xml"])
	s3 := string(files["ppt/slides/slide3.xml"])
	if !strings.Contains(s2, "第一章标题") || !strings.Contains(s2, "页一数据") || !strings.Contains(s2, "11") {
		t.Fatalf("slide2 missing page-one content:\n%s", s2)
	}
	if strings.Contains(s2, "页二数据") || strings.Contains(s2, "第二章标题") {
		t.Fatalf("slide2 leaked page-two content")
	}
	if !strings.Contains(s3, "第二章标题") || !strings.Contains(s3, "页二数据") || !strings.Contains(s3, "22") {
		t.Fatalf("slide3 missing page-two content:\n%s", s3)
	}
	if strings.Contains(s3, "页一数据") || strings.Contains(s3, "第一章标题") {
		t.Fatalf("slide3 leaked page-one content")
	}
	if strings.Count(s2, "<a:tbl>") < 1 || strings.Count(s3, "<a:tbl>") < 1 {
		t.Fatal("each content page must carry its own injected table")
	}
	if _, err := ppt.Open(dst); err != nil {
		t.Fatalf("multi-page output cannot be reopened: %v", err)
	}
}

func TestReview2OverlapBodyStartingInsideBandIsRefused(t *testing.T) {
	dir := t.TempDir()
	master := filepath.Join(dir, "stacked.pptx")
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
	body1 := content.CreateRichTextShape()
	body1.SetOffsetX(600000).SetOffsetY(1200000).SetWidth(10500000).SetHeight(2200000)
	body1.GetActiveParagraph().CreateTextRun("旧正文一")
	body2 := content.CreateRichTextShape()
	body2.SetOffsetX(600000).SetOffsetY(3600000).SetWidth(10500000).SetHeight(2000000)
	body2.GetActiveParagraph().CreateTextRun("旧正文二")
	if err := p.Save(master); err != nil {
		t.Fatal(err)
	}
	slots := ImportedSlotMap{Slides: []ImportedSlideSlot{
		{Index: 0, Role: "cover", Clone: "once", Texts: []ImportedTextSlot{{Shape: 0, Paragraph: 0, Fill: true, Slot: "title"}}},
		{Index: 1, Role: "content", Clone: "per_content", Texts: []ImportedTextSlot{
			{Shape: 0, Paragraph: 0, Fill: true, Slot: "title"},
			{Shape: 1, Paragraph: 0, Fill: true, Slot: "body"},
			{Shape: 2, Paragraph: 0, Fill: true, Slot: "body"},
		}},
	}}
	outline := Outline{Title: "新封面", Slides: []OutlineSlide{{
		Title:  "新内容",
		Tables: []OutlineTable{{Headers: []string{"项", "值"}, Rows: [][]string{{"数据", "1"}}}},
	}}}
	err := FillImportedDeck(filepath.Join(dir, "out.pptx"), master, slots, outline)
	if err == nil || !strings.Contains(err.Error(), "pptx_slide_rich_no_room") {
		t.Fatalf("stacked body overlapping the injection band should be refused, got %v", err)
	}
}
