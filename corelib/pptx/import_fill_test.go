package pptx

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestImportDigestAndFillClonesABrandedDeck(t *testing.T) {
	prev := importedFillNow
	importedFillNow = func() time.Time { return time.Date(2026, 12, 10, 9, 0, 0, 0, time.Local) }
	t.Cleanup(func() { importedFillNow = prev })

	dir := t.TempDir()
	master := filepath.Join(dir, "master.pptx")
	writeBrandedPackage(t, master)

	digest, err := BuildImportDigest(master)
	if err != nil {
		t.Fatal(err)
	}
	if digest.SlideWidthEMU != 12192000 || digest.SlideHeightEMU != 6858000 || len(digest.Slides) != 5 {
		t.Fatalf("digest size %+v slides %d", digest, len(digest.Slides))
	}
	if digest.Slides[0].Background != "image1.jpeg" || digest.Slides[3].Background != "image3.jpeg" {
		t.Fatalf("backgrounds %+v %+v", digest.Slides[0].Background, digest.Slides[3].Background)
	}
	if digest.Slides[0].Shapes[0].StockPlaceholder || digest.Slides[0].Shapes[1].StockPlaceholder == false {
		t.Fatalf("stock flags %+v", digest.Slides[0].Shapes)
	}
	if len(digest.Slides[0].Pictures) != 2 || digest.Slides[0].Pictures[0].Class != "logo" || digest.Slides[0].Pictures[1].Class != "qr" {
		t.Fatalf("pictures %+v", digest.Slides[0].Pictures)
	}

	slots := brandedSlots()
	if err := ValidateImportedSlotMap(slots, digest); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "out.pptx")
	outline := Outline{
		Title: "新题目", Subtitle: "讲者",
		Slides: []OutlineSlide{
			{Title: "目录", Layout: "agenda", Bullets: []string{"甲", "乙", "丙", "丁"}},
			{Title: "第一章", Layout: "section"},
			{Title: "第一章正文", Layout: "bullets", Bullets: []string{"要点一"}},
			{Title: "第二章", Layout: "section"},
			{Title: "第二章正文", Layout: "bullets", Bullets: []string{"要点二"}},
			{Title: "第三章", Layout: "section"},
			{Title: "第三章正文", Layout: "bullets", Bullets: []string{"要点三"}},
			{Title: "第四章", Layout: "section"},
			{Title: "第四章正文", Layout: "bullets", Bullets: []string{"要点四"}},
			{Title: "谢谢", Layout: "closing"},
		},
	}
	if err := FillImportedDeck(dst, master, slots, outline); err != nil {
		t.Fatal(err)
	}
	got := readZip(t, dst)
	if len(slideParts(got)) != 11 {
		t.Fatalf("pages = %v", slideParts(got))
	}
	cover := string(got["ppt/slides/slide1.xml"])
	if !strings.Contains(cover, "讲者 奇安信事业部 2026-12-10") || strings.Contains(cover, "尾") {
		t.Fatalf("cover text missing or kept the extra run: %s", cover)
	}
	if !strings.Contains(cover, "KEEP") {
		t.Fatal("fill:false text changed on the cover")
	}
	toc := string(got["ppt/slides/slide2.xml"])
	for _, item := range []string{"目录", "甲", "乙", "丙", "丁"} {
		if !strings.Contains(toc, item) {
			t.Fatalf("toc missing %s", item)
		}
	}
	section := string(got["ppt/slides/slide3.xml"])
	if !strings.Contains(section, "01") || !strings.Contains(section, "第一章") {
		t.Fatalf("section = %s", section)
	}
	content := string(got["ppt/slides/slide7.xml"])
	if !strings.Contains(content, "第一章正文") || !strings.Contains(content, "要点一") || !strings.Contains(content, "KEEPME") {
		t.Fatalf("content = %s", content)
	}
	closing := string(got["ppt/slides/slide11.xml"])
	if !strings.Contains(closing, "谢谢") {
		t.Fatalf("closing = %s", closing)
	}
	src := readZip(t, master)
	if !bytes.Equal(got["ppt/slides/_rels/slide3.xml.rels"], src["ppt/slides/_rels/slide3.xml.rels"]) {
		t.Fatal("section background relationship changed")
	}
	if !bytes.Equal(got["ppt/slides/_rels/slide7.xml.rels"], src["ppt/slides/_rels/slide4.xml.rels"]) {
		t.Fatal("content background relationship changed")
	}
	if bg(got["ppt/slides/slide7.xml"]) == "" || bg(got["ppt/slides/slide7.xml"]) != bg(src["ppt/slides/slide4.xml"]) {
		t.Fatalf("content p:bg changed\nsrc=%s\ngot=%s", bg(src["ppt/slides/slide4.xml"]), bg(got["ppt/slides/slide7.xml"]))
	}
	if !bytes.Contains(got["ppt/slides/_rels/slide7.xml.rels"], []byte("image3.jpeg")) {
		t.Fatal("content slide lost its background media")
	}
	if !bytes.Contains(got["ppt/presentation.xml"], []byte(`cx="12192000"`)) || !bytes.Contains(got["ppt/presentation.xml"], []byte(`cy="6858000"`)) {
		t.Fatal("slide size changed")
	}
	if bytes.Contains(got["ppt/slides/slide7.xml"], []byte("FILLME")) {
		t.Fatal("sample body text survived")
	}
}

func TestFillImportedDeckClonesOneBodyPagePerSection(t *testing.T) {
	dir := t.TempDir()
	master := filepath.Join(dir, "master.pptx")
	writeBrandedPackage(t, master)
	dst := filepath.Join(dir, "out.pptx")
	err := FillImportedDeck(dst, master, brandedSlots(), Outline{
		Title: "题目",
		Slides: []OutlineSlide{
			{Title: "第一章", Layout: "section"},
			{Title: "第二章", Layout: "section"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	got := readZip(t, dst)
	if len(slideParts(got)) != 7 {
		t.Fatalf("pages = %d", len(slideParts(got)))
	}
	toc := string(got["ppt/slides/slide2.xml"])
	if !strings.Contains(toc, "第一章") || !strings.Contains(toc, "第二章") {
		t.Fatalf("toc = %s", toc)
	}
	body := string(got["ppt/slides/slide5.xml"])
	if !strings.Contains(body, "第一章") {
		t.Fatalf("first body = %s", body)
	}
}

func TestFillSplitsPlainBodyParagraphsAndKeepsASingleJoin(t *testing.T) {
	dir := t.TempDir()
	master := filepath.Join(dir, "master.pptx")
	content := textShape("2",
		xmlPara("{body}")+
			xmlParaTwo("- ", "旧尾巴")+
			xmlPara("- 旧示例")+
			xmlPara("- 旧示例")+
			xmlPara("- 旧示例")+
			xmlPara("- 旧示例")+
			xmlPara("- 旧示例"))
	writePackage(t, master, []slideSpec{
		{part: "slide1.xml", media: "image3.jpeg", body: textShape("2", xmlPara("封面样例"))},
		{part: "slide2.xml", media: "image3.jpeg", body: content},
	})
	slots := ImportedSlotMap{Slides: []ImportedSlideSlot{
		{Index: 0, Role: "cover", Clone: "once", Background: "image3.jpeg", Texts: []ImportedTextSlot{
			{Shape: 0, Paragraph: 0, Fill: true, Slot: "title"},
		}},
		{Index: 1, Role: "content", Clone: "per_content", Background: "image3.jpeg", Texts: []ImportedTextSlot{
			{Shape: 0, Paragraph: 0, Fill: true, Slot: "body", Template: "{body}"},
			{Shape: 0, Paragraph: 1, Fill: true, Slot: "body"},
			{Shape: 0, Paragraph: 2, Fill: true, Slot: "body"},
			{Shape: 0, Paragraph: 3, Fill: true, Slot: "body"},
			{Shape: 0, Paragraph: 4, Fill: true, Slot: "body"},
			{Shape: 0, Paragraph: 5, Fill: true, Slot: "body"},
			{Shape: 0, Paragraph: 6, Fill: true, Slot: "body"},
		}},
	}}
	eight := []string{"要点一", "要点二", "要点三", "要点四", "要点五", "要点六", "要点七", "要点八"}
	dst := filepath.Join(dir, "out.pptx")
	err := FillImportedDeck(dst, master, slots, Outline{
		Title: "封面题",
		Slides: []OutlineSlide{
			{Title: "第一页", Layout: "bullets", Bullets: eight},
			{Title: "第二页", Layout: "bullets", Bullets: []string{"只有一条"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	got := readZip(t, dst)
	if len(slideParts(got)) != 3 {
		t.Fatalf("pages = %d", len(slideParts(got)))
	}
	if !bytes.Contains(got["ppt/slides/slide1.xml"], []byte("封面题")) {
		t.Fatal("cover title missing")
	}
	slide2 := string(got["ppt/slides/slide2.xml"])
	joined := "<a:t>要点一&#xA;要点二&#xA;要点三&#xA;要点四&#xA;要点五&#xA;要点六&#xA;要点七&#xA;要点八</a:t>"
	if strings.Count(slide2, joined) != 1 {
		t.Fatalf("template body = %s", slide2)
	}
	for _, line := range []string{"- 要点一", "- 要点二", "- 要点三", "- 要点四", "- 要点五"} {
		tag := "<a:t>" + line + "</a:t>"
		if strings.Count(slide2, tag) != 1 {
			t.Fatalf("missing %s in %s", tag, slide2)
		}
	}
	rest := "<a:t>- 要点六&#xA;- 要点七&#xA;- 要点八</a:t>"
	if strings.Count(slide2, rest) != 1 {
		t.Fatalf("remainder = %s", slide2)
	}
	if strings.Count(slide2, "<a:t></a:t>") != 1 {
		t.Fatalf("empty runs on first content = %d\n%s", strings.Count(slide2, "<a:t></a:t>"), slide2)
	}
	if strings.Contains(slide2, "旧尾巴") || strings.Contains(slide2, "旧示例") {
		t.Fatal("sample body survived on the first content page")
	}
	slide3 := string(got["ppt/slides/slide3.xml"])
	if strings.Count(slide3, "<a:t>只有一条</a:t>") != 1 || strings.Count(slide3, "<a:t>- 只有一条</a:t>") != 1 {
		t.Fatalf("second content = %s", slide3)
	}
	if strings.Count(slide3, "<a:t></a:t>") != 6 || strings.Contains(slide3, "<a:t>- </a:t>") {
		t.Fatalf("overflow slots = %s", slide3)
	}
	for _, gone := range []string{"要点二", "要点三", "要点四", "要点五", "要点六", "要点七", "要点八", "旧尾巴", "旧示例"} {
		if strings.Contains(slide3, gone) {
			t.Fatalf("%s survived on the short page", gone)
		}
	}
	if !bytes.Contains(got["ppt/slides/_rels/slide2.xml.rels"], []byte("image3.jpeg")) || !bytes.Contains(got["ppt/slides/_rels/slide3.xml.rels"], []byte("image3.jpeg")) {
		t.Fatal("content background media changed")
	}
}

func TestWriteFileUsesTheImportedDeckAndRefusesAMissingSource(t *testing.T) {
	t.Cleanup(func() { _ = SetImportedDecks(nil) })
	dir := t.TempDir()
	master := filepath.Join(dir, "master.pptx")
	writeBrandedPackage(t, master)
	if err := SetImportedDecks([]ImportedDeck{{
		ID: "tsc", MasterPath: master, Slots: brandedSlots(),
	}}); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "deck.pptx")
	if err := WriteFile(dst, Outline{Title: "题目", Subtitle: "人", Theme: "theme=tsc", Slides: []OutlineSlide{
		{Title: "一", Layout: "section"},
		{Title: "正文", Layout: "bullets", Bullets: []string{"点"}},
	}}); err != nil {
		t.Fatal(err)
	}
	got := readZip(t, dst)
	if len(slideParts(got)) != 5 {
		t.Fatalf("pages = %d", len(slideParts(got)))
	}
	if !bytes.Contains(got["ppt/slides/slide1.xml"], []byte("人 奇安信事业部")) || !bytes.Contains(got["ppt/slides/slide4.xml"], []byte("正文")) {
		t.Fatal("fill did not reach the copied slides")
	}
	missing := filepath.Join(dir, "gone.pptx")
	if err := SetImportedDecks([]ImportedDeck{{ID: "tsc", MasterPath: missing, Slots: brandedSlots()}}); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(dir, "bad.pptx")
	err := WriteFile(bad, Outline{Title: "题目", Theme: "tsc", Slides: []OutlineSlide{{Title: "正文", Bullets: []string{"点"}}}})
	if err == nil || !strings.Contains(err.Error(), "源文件不在了") {
		t.Fatalf("missing source err = %v", err)
	}
	if _, statErr := os.Stat(bad); !os.IsNotExist(statErr) {
		t.Fatal("missing source still wrote a deck")
	}
}

func TestImportDigestRejectsMacrosEmptyAndUnusableText(t *testing.T) {
	dir := t.TempDir()
	macro := filepath.Join(dir, "macro.pptx")
	writeZip(t, macro, map[string]string{"ppt/vbaProject.bin": "bin", "[Content_Types].xml": "<Types></Types>"})
	_, err := BuildImportDigest(macro)
	if ImportErrorCategory(err) != "macro" {
		t.Fatalf("macro = %v", err)
	}
	plain := filepath.Join(dir, "plain.pptx")
	writeBrandedPackage(t, plain)
	files := readZip(t, plain)
	files["word/vbaProject.bin"] = []byte("bin")
	writeZipBytes(t, macro, files)
	_, err = BuildImportDigest(macro)
	if ImportErrorCategory(err) != "macro" {
		t.Fatalf("nested macro = %v", err)
	}
	stock := filepath.Join(dir, "stock.pptx")
	writePackage(t, stock, []slideSpec{{
		part: "slide1.xml", media: "image1.jpeg",
		body: stockShape("2") + textShape("3", xmlPara("单击此处编辑母版标题")),
	}})
	_, err = BuildImportDigest(stock)
	if ImportErrorCategory(err) != "no_text" || !strings.Contains(err.Error(), "没有可替换的文字") {
		t.Fatalf("no text = %v", err)
	}
	if _, err := BuildImportDigest(filepath.Join(dir, "missing.pptx")); ImportErrorCategory(err) != "open" {
		t.Fatalf("open = %v", err)
	}
}

func brandedSlots() ImportedSlotMap {
	text := func(paragraph int, slot, template string) ImportedTextSlot {
		return ImportedTextSlot{Shape: 0, Paragraph: paragraph, Fill: true, Slot: slot, Template: template}
	}
	keep := ImportedTextSlot{Shape: 0, Paragraph: 0, Fill: false}
	return ImportedSlotMap{Slides: []ImportedSlideSlot{
		{Index: 0, Role: "cover", Clone: "once", Background: "image1.jpeg", Texts: []ImportedTextSlot{
			keep,
			text(1, "", "{speaker} 奇安信{dept}事业部 {date}"),
		}},
		{Index: 1, Role: "toc", Clone: "once", Background: "image3.jpeg", Texts: []ImportedTextSlot{
			{Shape: 0, Paragraph: 0, Fill: false},
			text(1, "toc_item", ""), text(2, "toc_item", ""), text(3, "toc_item", ""), text(4, "toc_item", ""),
		}},
		{Index: 2, Role: "section", Clone: "per_section", Background: "image3.jpeg", Texts: []ImportedTextSlot{
			text(0, "section_index", ""), text(1, "section_title", ""),
		}},
		{Index: 3, Role: "content", Clone: "per_content", Background: "image3.jpeg", Texts: []ImportedTextSlot{
			{Shape: 0, Paragraph: 0, Fill: false},
			text(1, "title", ""), text(2, "body", ""),
		}},
		{Index: 4, Role: "closing", Clone: "once", Background: "image1.jpeg", Texts: []ImportedTextSlot{
			text(0, "title", ""),
		}},
	}}
}

type slideSpec struct {
	part  string
	media string
	body  string
}

func writeBrandedPackage(t *testing.T, path string) {
	t.Helper()
	writePackage(t, path, []slideSpec{
		{part: "slide1.xml", media: "image1.jpeg", body: textShape("2", xmlPara("KEEP")+xmlParaTwo("{speaker} 奇安信{dept}事业部 {date}", "尾")) + stockShape("3") + logoPic() + qrPic()},
		{part: "slide2.xml", media: "image3.jpeg", body: textShape("2", xmlPara("目录")+xmlPara("01")+xmlPara("02")+xmlPara("03")+xmlPara("04"))},
		{part: "slide3.xml", media: "image3.jpeg", body: textShape("2", xmlPara("01")+xmlPara("章节"))},
		{part: "slide4.xml", media: "image3.jpeg", body: textShape("2", xmlPara("KEEPME")+xmlPara("题目")+xmlPara("FILLME"))},
		{part: "slide5.xml", media: "image1.jpeg", body: textShape("2", xmlPara("THANK YOU"))},
	})
}

func writePackage(t *testing.T, path string, slides []slideSpec) {
	t.Helper()
	files := map[string]string{}
	var ids, overrides, rels strings.Builder
	rels.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`)
	rels.WriteString(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`)
	rels.WriteString(`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slideMaster" Target="slideMasters/slideMaster1.xml"/>`)
	for i, slide := range slides {
		files["ppt/slides/"+slide.part] = slideXML(slide.body)
		files["ppt/slides/_rels/"+slide.part+".rels"] = slideRels(slide.media)
		files["ppt/media/"+slide.media] = "JPEG"
		rid := i + 2
		ids.WriteString(`<p:sldId id="` + itoa(256+i) + `" r:id="rId` + itoa(rid) + `"/>`)
		overrides.WriteString(`<Override PartName="/ppt/slides/` + slide.part + `" ContentType="application/vnd.openxmlformats-officedocument.presentationml.slide+xml"/>`)
		rels.WriteString(`<Relationship Id="rId` + itoa(rid) + `" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/` + slide.part + `"/>`)
	}
	rels.WriteString(`</Relationships>`)
	files["ppt/_rels/presentation.xml.rels"] = rels.String()
	files["ppt/presentation.xml"] = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<p:presentation xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main">` +
		`<p:sldIdLst>` + ids.String() + `</p:sldIdLst><p:sldSz cx="12192000" cy="6858000"/></p:presentation>`
	files["[Content_Types].xml"] = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
		`<Default Extension="jpeg" ContentType="image/jpeg"/>` +
		`<Default Extension="xml" ContentType="application/xml"/>` +
		`<Override PartName="/ppt/presentation.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.presentation.main+xml"/>` +
		overrides.String() + `</Types>`
	files["_rels/.rels"] = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="ppt/presentation.xml"/></Relationships>`
	writeZip(t, path, files)
}

func slideXML(body string) string {
	return `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<p:sld xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main">` +
		`<p:cSld><p:bg><p:bgPr><a:blipFill><a:blip r:embed="rId2"/><a:stretch><a:fillRect/></a:stretch></a:blipFill></p:bgPr></p:bg>` +
		`<p:spTree><p:nvGrpSpPr><p:cNvPr id="1" name=""/><p:cNvGrpSpPr/><p:nvPr/></p:nvGrpSpPr><p:grpSpPr/>` +
		body + `</p:spTree></p:cSld></p:sld>`
}

func textShape(id, body string) string {
	return `<p:sp><p:nvSpPr><p:cNvPr id="` + id + `" name="T"/><p:cNvSpPr/><p:nvPr/></p:nvSpPr><p:spPr/><p:txBody><a:bodyPr/><a:lstStyle/>` + body + `</p:txBody></p:sp>`
}

func stockShape(id string) string {
	return `<p:sp><p:nvSpPr><p:cNvPr id="` + id + `" name="ph"/><p:cNvSpPr/><p:nvPr><p:ph type="title"/></p:nvPr></p:nvSpPr><p:spPr/><p:txBody><a:bodyPr/><a:lstStyle/>` + xmlPara("单击此处编辑标题") + `</p:txBody></p:sp>`
}

func logoPic() string {
	return `<p:pic><p:nvPicPr><p:cNvPr id="8" name="logo"/><p:cNvPicPr/><p:nvPr/></p:nvPicPr><p:blipFill><a:blip r:embed="rId3"/></p:blipFill><p:spPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="3200400" cy="420000"/></a:xfrm></p:spPr></p:pic>`
}

func qrPic() string {
	return `<p:pic><p:nvPicPr><p:cNvPr id="9" name="qr"/><p:cNvPicPr/><p:nvPr/></p:nvPicPr><p:blipFill><a:blip r:embed="rId4"/></p:blipFill><p:spPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="600000" cy="600000"/></a:xfrm></p:spPr></p:pic>`
}

func xmlPara(text string) string {
	return `<a:p><a:r><a:rPr lang="zh-CN" dirty="0"/><a:t>` + text + `</a:t></a:r></a:p>`
}

func xmlParaTwo(a, b string) string {
	return `<a:p><a:r><a:rPr lang="zh-CN"/><a:t>` + a + `</a:t></a:r><a:r><a:rPr lang="zh-CN"/><a:t>` + b + `</a:t></a:r></a:p>`
}

func slideRels(media string) string {
	extra := ""
	if media == "image1.jpeg" {
		extra = `<Relationship Id="rId3" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="../media/image2.png"/>` +
			`<Relationship Id="rId4" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="../media/image5.jpeg"/>`
	}
	return `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		`<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="../media/` + media + `"/>` + extra + `</Relationships>`
}

func writeZip(t *testing.T, path string, files map[string]string) {
	t.Helper()
	raw := map[string][]byte{}
	for name, body := range files {
		raw[name] = []byte(body)
	}
	writeZipBytes(t, path, raw)
}

func writeZipBytes(t *testing.T, path string, files map[string][]byte) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func readZip(t *testing.T, path string) map[string][]byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		out[filepath.ToSlash(f.Name)] = body
	}
	return out
}

func slideParts(files map[string][]byte) []string {
	var names []string
	for name := range files {
		if isSlidePartName(name) {
			names = append(names, name)
		}
	}
	return names
}

func bg(slide []byte) string {
	s := string(slide)
	i := strings.Index(s, "<p:bg>")
	j := strings.Index(s, "</p:bg>")
	if i < 0 || j < 0 {
		return ""
	}
	return s[i : j+len("</p:bg>")]
}

func itoa(n int) string {
	return strconv.Itoa(n)
}

func TestFillGivesEachOutputPageItsOwnChart(t *testing.T) {
	dir := t.TempDir()
	master := filepath.Join(dir, "master.pptx")
	contentRels, chartRels := writeChartPackage(t, master)
	slots := ImportedSlotMap{Slides: []ImportedSlideSlot{
		{Index: 0, Role: "cover", Clone: "once", Background: "image1.jpeg", Texts: []ImportedTextSlot{
			{Shape: 0, Paragraph: 0, Fill: true, Slot: "title"},
		}},
		{Index: 1, Role: "content", Clone: "per_content", Background: "image3.jpeg", Texts: []ImportedTextSlot{
			{Shape: 0, Paragraph: 0, Fill: true, Slot: "title"},
		}},
	}}

	once := filepath.Join(dir, "once.pptx")
	if err := FillImportedDeck(once, master, slots, Outline{
		Title:  "封面",
		Slides: []OutlineSlide{{Title: "仅一页", Layout: "bullets", Bullets: []string{"点"}}},
	}); err != nil {
		t.Fatal(err)
	}
	one := readZip(t, once)
	if !bytes.Equal(one["ppt/slides/_rels/slide2.xml.rels"], []byte(contentRels)) {
		t.Fatalf("single-use slide rels changed:\n%s", one["ppt/slides/_rels/slide2.xml.rels"])
	}
	if _, ok := one["ppt/charts/chart2.xml"]; ok {
		t.Fatal("single-use chart was copied")
	}
	if _, ok := one["ppt/charts/chartEx2.xml"]; ok {
		t.Fatal("single-use chartEx was copied")
	}

	twice := filepath.Join(dir, "twice.pptx")
	if err := FillImportedDeck(twice, master, slots, Outline{
		Title: "封面",
		Slides: []OutlineSlide{
			{Title: "甲", Layout: "bullets", Bullets: []string{"一"}},
			{Title: "乙", Layout: "bullets", Bullets: []string{"二"}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	got := readZip(t, twice)
	if len(slideParts(got)) != 3 {
		t.Fatalf("pages = %d", len(slideParts(got)))
	}
	if !bytes.Equal(got["ppt/slides/_rels/slide2.xml.rels"], []byte(contentRels)) {
		t.Fatalf("first chart page rels changed:\n%s", got["ppt/slides/_rels/slide2.xml.rels"])
	}
	if !bytes.Contains(got["ppt/slides/slide2.xml"], []byte("甲")) || !bytes.Contains(got["ppt/slides/slide3.xml"], []byte("乙")) {
		t.Fatal("content titles did not land on their own pages")
	}
	slide3 := string(got["ppt/slides/_rels/slide3.xml.rels"])
	if strings.Count(slide3, `Target="../charts/chart2.xml"`) != 2 || strings.Count(slide3, `Target='../charts/chart2.xml'`) != 1 {
		t.Fatalf("second page chart targets:\n%s", slide3)
	}
	if strings.Contains(slide3, "chart1.xml") || strings.Contains(slide3, "chartEx1.xml") {
		t.Fatalf("second page still shares the original chart:\n%s", slide3)
	}
	if strings.Count(slide3, `Target="../charts/chartEx2.xml"`) != 1 {
		t.Fatalf("chartEx target:\n%s", slide3)
	}
	if !strings.Contains(slide3, `Target="../media/image3.jpeg"`) || !strings.Contains(slide3, `Target="https://example.com/chart"`) || !strings.Contains(slide3, `Target="../charts/chart9.xml"`) {
		t.Fatalf("image, external, or missing chart target changed:\n%s", slide3)
	}
	if !bytes.Equal(got["ppt/charts/chart1.xml"], []byte("chart-body-v1")) || !bytes.Equal(got["ppt/charts/chart2.xml"], []byte("chart-body-v1")) {
		t.Fatal("chart bytes were not copied intact")
	}
	if !bytes.Equal(got["ppt/charts/chartEx1.xml"], []byte("chartex-body-v1")) || !bytes.Equal(got["ppt/charts/chartEx2.xml"], []byte("chartex-body-v1")) {
		t.Fatal("chartEx bytes were not copied intact")
	}
	if !bytes.Equal(got["ppt/charts/_rels/chart1.xml.rels"], []byte(chartRels)) {
		t.Fatalf("original chart rels changed:\n%s", got["ppt/charts/_rels/chart1.xml.rels"])
	}
	chart2 := string(got["ppt/charts/_rels/chart2.xml.rels"])
	for _, want := range []string{
		`Id="rId1"`,
		`Target="../embeddings/Microsoft_Excel_Worksheet2.xlsx"`,
		`Id="rId2"`,
		`Target="colors2.xml"`,
		`Id="rId3"`,
		`Target="style2.xml"`,
		`Id="rId4"`,
		`Target="../media/image3.jpeg"`,
	} {
		if !strings.Contains(chart2, want) {
			t.Fatalf("chart2 rels missing %s:\n%s", want, chart2)
		}
	}
	if strings.Contains(chart2, "Worksheet1.xlsx") || strings.Contains(chart2, "colors1.xml") || strings.Contains(chart2, "style1.xml") {
		t.Fatalf("chart2 still shares dependents:\n%s", chart2)
	}
	if !bytes.Equal(got["ppt/embeddings/Microsoft_Excel_Worksheet1.xlsx"], []byte("xlsx-body-v1")) || !bytes.Equal(got["ppt/embeddings/Microsoft_Excel_Worksheet2.xlsx"], []byte("xlsx-body-v1")) {
		t.Fatal("embedding bytes were not copied intact")
	}
	if !bytes.Equal(got["ppt/charts/colors1.xml"], []byte("colors-body-v1")) || !bytes.Equal(got["ppt/charts/colors2.xml"], []byte("colors-body-v1")) {
		t.Fatal("color part bytes were not copied intact")
	}
	if !bytes.Equal(got["ppt/charts/style1.xml"], []byte("style-body-v1")) || !bytes.Equal(got["ppt/charts/style2.xml"], []byte("style-body-v1")) {
		t.Fatal("style part bytes were not copied intact")
	}
	embed2 := string(got["ppt/embeddings/_rels/Microsoft_Excel_Worksheet2.xlsx.rels"])
	if !strings.Contains(embed2, `Target="../charts/colors2.xml"`) || strings.Contains(embed2, "colors1.xml") {
		t.Fatalf("embedding rels:\n%s", embed2)
	}
	if !bytes.Equal(got["ppt/embeddings/_rels/Microsoft_Excel_Worksheet1.xlsx.rels"], []byte(chartEmbedRels())) {
		t.Fatal("original embedding rels changed")
	}
	ex2 := string(got["ppt/charts/_rels/chartEx2.xml.rels"])
	if !strings.Contains(ex2, `Target="../embeddings/chartExData2.xlsx"`) || strings.Contains(ex2, "chartExData1.xlsx") {
		t.Fatalf("chartEx rels:\n%s", ex2)
	}
	if !bytes.Equal(got["ppt/embeddings/chartExData1.xlsx"], []byte("chartex-xlsx-v1")) || !bytes.Equal(got["ppt/embeddings/chartExData2.xlsx"], []byte("chartex-xlsx-v1")) {
		t.Fatal("chartEx embedding bytes were not copied intact")
	}
	ctypes := string(got["[Content_Types].xml"])
	for _, part := range []string{
		`PartName="/ppt/charts/chart1.xml"`,
		`PartName="/ppt/charts/chart2.xml"`,
		`PartName="/ppt/charts/chartEx1.xml"`,
		`PartName="/ppt/charts/chartEx2.xml"`,
		`PartName="/ppt/charts/style1.xml"`,
		`PartName="/ppt/charts/style2.xml"`,
	} {
		if !strings.Contains(ctypes, part) {
			t.Fatalf("content types missing %s:\n%s", part, ctypes)
		}
	}
	if strings.Contains(ctypes, "Worksheet2") || strings.Contains(ctypes, ".xlsx\"") {
		t.Fatalf("xlsx gained an override:\n%s", ctypes)
	}
	if _, ok := got["ppt/media/image3.jpeg"]; !ok {
		t.Fatal("background media missing")
	}
	if strings.Contains(string(got["ppt/slides/_rels/slide1.xml.rels"]), "chart") {
		t.Fatal("cover rels gained a chart")
	}
}

func chartEmbedRels() string {
	return `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/oleObject" Target="../charts/colors1.xml"/>` +
		`</Relationships>`
}

func writeChartPackage(t *testing.T, path string) (contentRels, chartRels string) {
	t.Helper()
	contentRels = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		`<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="../media/image3.jpeg"/>` +
		`<Relationship Id="rId5" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/chart" Target="../charts/chart1.xml"/>` +
		`<Relationship Id="rId6" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/chart" Target='../charts/chart1.xml'/>` +
		`<Relationship Id="rId7" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/chart" Target="/ppt/charts/chart1.xml"/>` +
		`<Relationship Id="rId8" Type="http://schemas.microsoft.com/office/2014/relationships/chartEx" Target="../charts/chartEx1.xml"/>` +
		`<Relationship Id="rId9" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink" Target="https://example.com/chart" TargetMode="External"/>` +
		`<Relationship Id="rId10" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/chart" Target="../charts/chart9.xml"/>` +
		`</Relationships>`
	chartRels = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/package" Target="../embeddings/Microsoft_Excel_Worksheet1.xlsx"/>` +
		`<Relationship Id="rId2" Type="http://schemas.microsoft.com/office/2011/relationships/chartColorStyle" Target="colors1.xml"/>` +
		`<Relationship Id="rId3" Type="http://schemas.microsoft.com/office/2011/relationships/chartStyle" Target="style1.xml"/>` +
		`<Relationship Id="rId4" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="../media/image3.jpeg"/>` +
		`</Relationships>`
	chartExRels := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/package" Target="../embeddings/chartExData1.xlsx"/>` +
		`</Relationships>`
	coverRels := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		`<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="../media/image1.jpeg"/>` +
		`</Relationships>`
	files := map[string][]byte{
		"ppt/slides/slide1.xml":                                     []byte(slideXML(textShape("2", xmlPara("封面样例")))),
		"ppt/slides/slide2.xml":                                     []byte(slideXML(textShape("2", xmlPara("题目样例")))),
		"ppt/slides/_rels/slide1.xml.rels":                          []byte(coverRels),
		"ppt/slides/_rels/slide2.xml.rels":                          []byte(contentRels),
		"ppt/media/image1.jpeg":                                     []byte("JPEG-1"),
		"ppt/media/image3.jpeg":                                     []byte("JPEG-3"),
		"ppt/charts/chart1.xml":                                     []byte("chart-body-v1"),
		"ppt/charts/chartEx1.xml":                                   []byte("chartex-body-v1"),
		"ppt/charts/colors1.xml":                                    []byte("colors-body-v1"),
		"ppt/charts/style1.xml":                                     []byte("style-body-v1"),
		"ppt/charts/_rels/chart1.xml.rels":                          []byte(chartRels),
		"ppt/charts/_rels/chartEx1.xml.rels":                        []byte(chartExRels),
		"ppt/embeddings/Microsoft_Excel_Worksheet1.xlsx":            []byte("xlsx-body-v1"),
		"ppt/embeddings/chartExData1.xlsx":                          []byte("chartex-xlsx-v1"),
		"ppt/embeddings/_rels/Microsoft_Excel_Worksheet1.xlsx.rels": []byte(chartEmbedRels()),
	}
	var ids, overrides, rels strings.Builder
	rels.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`)
	rels.WriteString(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`)
	for i, part := range []string{"slide1.xml", "slide2.xml"} {
		rid := i + 2
		ids.WriteString(`<p:sldId id="` + itoa(256+i) + `" r:id="rId` + itoa(rid) + `"/>`)
		overrides.WriteString(`<Override PartName="/ppt/slides/` + part + `" ContentType="application/vnd.openxmlformats-officedocument.presentationml.slide+xml"/>`)
		rels.WriteString(`<Relationship Id="rId` + itoa(rid) + `" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/` + part + `"/>`)
	}
	rels.WriteString(`</Relationships>`)
	files["ppt/_rels/presentation.xml.rels"] = []byte(rels.String())
	files["ppt/presentation.xml"] = []byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<p:presentation xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main">` +
		`<p:sldIdLst>` + ids.String() + `</p:sldIdLst><p:sldSz cx="12192000" cy="6858000"/></p:presentation>`)
	files["[Content_Types].xml"] = []byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
		`<Default Extension="jpeg" ContentType="image/jpeg"/>` +
		`<Default Extension="xlsx" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"/>` +
		`<Default Extension="xml" ContentType="application/xml"/>` +
		`<Override PartName="/ppt/presentation.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.presentation.main+xml"/>` +
		overrides.String() +
		`<Override PartName="/ppt/charts/chart1.xml" ContentType="application/vnd.openxmlformats-officedocument.drawingml.chart+xml"/>` +
		`<Override PartName="/ppt/charts/chartEx1.xml" ContentType="application/vnd.ms-office.chartex+xml"/>` +
		`<Override PartName="/ppt/charts/style1.xml" ContentType="application/vnd.ms-office.chartstyle+xml"/>` +
		`</Types>`)
	files["_rels/.rels"] = []byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="ppt/presentation.xml"/></Relationships>`)
	writeZipBytes(t, path, files)
	return contentRels, chartRels
}
