package pptx

import (
	"fmt"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"

	ppt "github.com/Vantagics/GoPPT"
)

func review7ShapeWithText(root *xElem, want string) *xElem {
	for _, sp := range textShapes(root) {
		for _, p := range shapeParagraphs(sp) {
			if strings.Contains(paragraphText(p), want) {
				return sp
			}
		}
	}
	return nil
}

func review7WrapInGroup(t *testing.T, raw []byte, target *xElem, id int, offX, offY, extCX, extCY, chOffX, chOffY, chExtCX, chExtCY int64) []byte {
	t.Helper()
	if target == nil {
		t.Fatal("wrap target element not found")
	}
	open := fmt.Sprintf("<p:grpSp><p:nvGrpSpPr><p:cNvPr id='%d' name='Review7Group%d'/><p:cNvGrpSpPr/><p:nvPr/></p:nvGrpSpPr><p:grpSpPr><a:xfrm><a:off x='%d' y='%d'/><a:ext cx='%d' cy='%d'/><a:chOff x='%d' y='%d'/><a:chExt cx='%d' cy='%d'/></a:xfrm></p:grpSpPr>",
		id, id, offX, offY, extCX, extCY, chOffX, chOffY, chExtCX, chExtCY)
	return applyXMLEdits(raw, []xmlEdit{
		{start: target.start, end: target.start, repl: []byte(open)},
		{start: target.end, end: target.end, repl: []byte("</p:grpSp>")},
	})
}

func TestReview7GroupedBodyShrinkUsesSlideSpace(t *testing.T) {
	dir := t.TempDir()
	master := filepath.Join(dir, "group-body.pptx")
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
	body.SetOffsetX(600000).SetOffsetY(1200000).SetWidth(10800000).SetHeight(3600000)
	body.GetActiveParagraph().CreateTextRun("旧正文")
	if err := p.Save(master); err != nil {
		t.Fatal(err)
	}

	files := gapReadZip(t, master)
	raw := files["ppt/slides/slide2.xml"]
	root, err := documentElement(raw)
	if err != nil {
		t.Fatal(err)
	}
	bodyEl := review7ShapeWithText(root, "旧正文")
	if bodyEl == nil {
		t.Fatal("template body shape not found")
	}
	xfrm := bodyEl.findAll("xfrm")
	if len(xfrm) == 0 {
		t.Fatal("template body xfrm missing")
	}
	extEl := childByLocal(xfrm[0], "ext")
	if extEl == nil {
		t.Fatal("template body ext missing")
	}
	extTag := replaceTagAttr(raw[extEl.start:extEl.innerStart], "cx", "5400000")
	extTag = replaceTagAttr(extTag, "cy", "1800000")
	raw = applyXMLEdits(raw, []xmlEdit{{start: extEl.start, end: extEl.innerStart, repl: extTag}})
	root, err = documentElement(raw)
	if err != nil {
		t.Fatal(err)
	}
	bodyEl = review7ShapeWithText(root, "旧正文")
	raw = review7WrapInGroup(t, raw, bodyEl, 90,
		600000, 1200000, 10800000, 3600000,
		600000, 1200000, 5400000, 1800000)
	files["ppt/slides/slide2.xml"] = raw
	gapWriteZip(t, master, files)

	slots := ImportedSlotMap{Slides: []ImportedSlideSlot{
		{Index: 0, Role: "cover", Clone: "once", Texts: []ImportedTextSlot{
			{Shape: 0, Paragraph: 0, Fill: true, Slot: "title"},
		}},
		{Index: 1, Role: "content", Clone: "per_content", Texts: []ImportedTextSlot{
			{Shape: 0, Paragraph: 0, Fill: true, Slot: "title"},
			{Shape: 1, Paragraph: 0, Fill: true, Slot: "body"},
		}},
	}}
	outline := Outline{Title: "新封面", Slides: []OutlineSlide{{
		Title:   "新内容",
		Bullets: []string{"要点一"},
		Tables:  []OutlineTable{{Headers: []string{"项", "值"}, Rows: [][]string{{"注入数据", "55"}}}},
	}}}
	dst := filepath.Join(dir, "out.pptx")
	if err := FillImportedDeck(dst, master, slots, outline); err != nil {
		t.Fatal(err)
	}
	outFiles := gapReadZip(t, dst)
	outRoot, err := documentElement(outFiles["ppt/slides/slide2.xml"])
	if err != nil {
		t.Fatal(err)
	}
	outBody := review7ShapeWithText(outRoot, "要点一")
	if outBody == nil {
		t.Fatal("filled grouped body shape not found")
	}
	_, _, _, localCY := shapeTransform(outBody)
	if localCY <= 0 || localCY >= 1800000 {
		t.Fatalf("grouped body local cy not shrunk: %d", localCY)
	}
	bx, by, bwidth, bheight := slideShapeTransform(outBody)
	if bwidth <= 0 || bheight <= 0 {
		t.Fatalf("grouped body slide rect invalid: %d,%d %dx%d", bx, by, bwidth, bheight)
	}
	tables := slideTableElems(outRoot)
	if len(tables) != 1 {
		t.Fatalf("injected tables = %d, want 1", len(tables))
	}
	frame := enclosingGraphicFrame(tables[0])
	if frame == nil {
		t.Fatal("injected table frame missing")
	}
	tx, ty, tw, th := shapeTransform(frame)
	if by+bheight > ty {
		t.Fatalf("grouped body overlaps injected band: body bottom=%d table y=%d", by+bheight, ty)
	}
	if tx < 0 || ty < 0 || tx+tw > deckSlideWidth || ty+th > deckSlideHeight {
		t.Fatalf("injected table outside slide: %d,%d %dx%d", tx, ty, tw, th)
	}
	if len(outRoot.findAll("grpSp")) != 1 {
		t.Fatalf("group wrapper lost: groups=%d", len(outRoot.findAll("grpSp")))
	}
	if _, err := ppt.Open(dst); err != nil {
		t.Fatalf("grouped output cannot be reopened: %v", err)
	}
}

func TestReview7GroupedPictureObstacleAvoidsInjectedBand(t *testing.T) {
	dir := t.TempDir()
	photoPath := filepath.Join(dir, "photo.png")
	gapWritePNG(t, photoPath, 40, 20, color.RGBA{G: 180, A: 255})
	photoData, err := os.ReadFile(photoPath)
	if err != nil {
		t.Fatal(err)
	}
	master := filepath.Join(dir, "group-pic.pptx")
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
	body.SetOffsetX(600000).SetOffsetY(1200000).SetWidth(10800000).SetHeight(3600000)
	body.GetActiveParagraph().CreateTextRun("旧正文")
	photo := content.AddImageData(photoData, "image/png")
	photo.SetOffsetX(7000000).SetOffsetY(3200000).SetWidth(4000000).SetHeight(1200000)
	if err := p.Save(master); err != nil {
		t.Fatal(err)
	}

	files := gapReadZip(t, master)
	raw := files["ppt/slides/slide2.xml"]
	root, err := documentElement(raw)
	if err != nil {
		t.Fatal(err)
	}
	picEl := root.findAll("pic")[0]
	xfrm := picEl.findAll("xfrm")
	if len(xfrm) == 0 {
		t.Fatal("template picture xfrm missing")
	}
	offEl := childByLocal(xfrm[0], "off")
	extEl := childByLocal(xfrm[0], "ext")
	if offEl == nil || extEl == nil {
		t.Fatal("template picture off/ext missing")
	}
	offTag := replaceTagAttr(raw[offEl.start:offEl.innerStart], "x", "3500000")
	offTag = replaceTagAttr(offTag, "y", "1600000")
	extTag := replaceTagAttr(raw[extEl.start:extEl.innerStart], "cx", "2000000")
	extTag = replaceTagAttr(extTag, "cy", "600000")
	raw = applyXMLEdits(raw, []xmlEdit{
		{start: offEl.start, end: offEl.innerStart, repl: offTag},
		{start: extEl.start, end: extEl.innerStart, repl: extTag},
	})
	root, err = documentElement(raw)
	if err != nil {
		t.Fatal(err)
	}
	picEl = root.findAll("pic")[0]
	raw = review7WrapInGroup(t, raw, picEl, 91,
		7000000, 3200000, 4000000, 1200000,
		3500000, 1600000, 2000000, 600000)
	files["ppt/slides/slide2.xml"] = raw
	gapWriteZip(t, master, files)

	slots := ImportedSlotMap{Slides: []ImportedSlideSlot{
		{Index: 0, Role: "cover", Clone: "once", Texts: []ImportedTextSlot{
			{Shape: 0, Paragraph: 0, Fill: true, Slot: "title"},
		}},
		{Index: 1, Role: "content", Clone: "per_content", Texts: []ImportedTextSlot{
			{Shape: 0, Paragraph: 0, Fill: true, Slot: "title"},
			{Shape: 1, Paragraph: 0, Fill: true, Slot: "body"},
		}},
	}}
	outline := Outline{Title: "新封面", Slides: []OutlineSlide{{
		Title:   "新内容",
		Bullets: []string{"要点一"},
		Tables:  []OutlineTable{{Headers: []string{"项", "值"}, Rows: [][]string{{"注入数据", "66"}}}},
	}}}
	dst := filepath.Join(dir, "out.pptx")
	if err := FillImportedDeck(dst, master, slots, outline); err != nil {
		t.Fatal(err)
	}
	outFiles := gapReadZip(t, dst)
	outRoot, err := documentElement(outFiles["ppt/slides/slide2.xml"])
	if err != nil {
		t.Fatal(err)
	}
	pics := outRoot.findAll("pic")
	if len(pics) != 1 {
		t.Fatalf("output pictures = %d, want 1", len(pics))
	}
	px, py, pw, ph := slideShapeTransform(pics[0])
	if px != 7000000 || py != 3200000 || pw != 4000000 || ph != 1200000 {
		t.Fatalf("grouped picture slide rect = (%d,%d,%d,%d), want (7000000,3200000,4000000,1200000)", px, py, pw, ph)
	}
	tables := slideTableElems(outRoot)
	if len(tables) != 1 {
		t.Fatalf("injected tables = %d, want 1", len(tables))
	}
	frame := enclosingGraphicFrame(tables[0])
	if frame == nil {
		t.Fatal("injected table frame missing")
	}
	tx, ty, tw, th := shapeTransform(frame)
	if boxesIntersect(contentBox{x: tx, y: ty, w: tw, h: th}, contentBox{x: px, y: py, w: pw, h: ph}) {
		t.Fatalf("injected table overlaps grouped picture: table=(%d,%d,%d,%d) pic=(%d,%d,%d,%d)",
			tx, ty, tw, th, px, py, pw, ph)
	}
	if tx < 0 || ty < 0 || tx+tw > deckSlideWidth || ty+th > deckSlideHeight {
		t.Fatalf("injected table outside slide: (%d,%d,%d,%d)", tx, ty, tw, th)
	}
	if _, err := ppt.Open(dst); err != nil {
		t.Fatalf("grouped picture output cannot be reopened: %v", err)
	}
}

func TestReview7CDATATextIsReadable(t *testing.T) {
	xml := "<p:sld xmlns:p='http://schemas.openxmlformats.org/presentationml/2006/main' xmlns:a='http://schemas.openxmlformats.org/drawingml/2006/main'>" +
		"<p:cSld><p:spTree><p:sp><p:txBody><a:p><a:r><a:t><![CDATA[旧文字 & <特殊>]]></a:t></a:r></a:p></p:txBody></p:sp></p:spTree></p:cSld></p:sld>"
	root, err := documentElement([]byte(xml))
	if err != nil {
		t.Fatal(err)
	}
	shapes := textShapes(root)
	if len(shapes) != 1 {
		t.Fatalf("text shapes = %d, want 1", len(shapes))
	}
	paras := shapeParagraphs(shapes[0])
	if len(paras) != 1 || paragraphText(paras[0]) != "旧文字 & <特殊>" {
		t.Fatalf("CDATA paragraph text = %q, want literal text", paragraphText(paras[0]))
	}
	if !shapeHasReplaceableText(shapes[0]) {
		t.Fatal("CDATA text shape should be replaceable")
	}
}

func TestReview7SlideShapeTransformNestedGroupsAndRotationFallback(t *testing.T) {
	xml := "<p:sld xmlns:p='http://schemas.openxmlformats.org/presentationml/2006/main' xmlns:a='http://schemas.openxmlformats.org/drawingml/2006/main'>" +
		"<p:cSld><p:spTree>" +
		"<p:grpSp><p:grpSpPr><a:xfrm><a:off x='1000000' y='200000'/><a:ext cx='4000000' cy='2000000'/><a:chOff x='0' y='0'/><a:chExt cx='2000000' cy='1000000'/></a:xfrm></p:grpSpPr>" +
		"<p:grpSp><p:grpSpPr><a:xfrm><a:off x='100000' y='200000'/><a:ext cx='1000000' cy='500000'/><a:chOff x='100000' y='200000'/><a:chExt cx='500000' cy='250000'/></a:xfrm></p:grpSpPr>" +
		"<p:sp><p:spPr><a:xfrm><a:off x='300000' y='450000'/><a:ext cx='200000' cy='100000'/></a:xfrm></p:spPr></p:sp>" +
		"</p:grpSp></p:grpSp></p:spTree></p:cSld></p:sld>"
	root, err := documentElement([]byte(xml))
	if err != nil {
		t.Fatal(err)
	}
	sp := root.findAll("sp")[0]
	x, y, cx, cy := slideShapeTransform(sp)
	if x != 2000000 || y != 1600000 || cx != 800000 || cy != 400000 {
		t.Fatalf("nested group slide rect = (%d,%d,%d,%d), want (2000000,1600000,800000,400000)", x, y, cx, cy)
	}
	groups := root.findAll("grpSp")
	if len(groups) != 2 {
		t.Fatalf("groups = %d, want 2", len(groups))
	}
	outerXfrm := childByLocal(childByLocal(groups[0], "grpSpPr"), "xfrm")
	if outerXfrm == nil {
		t.Fatal("outer group xfrm missing")
	}
	outerXfrm.attrs["rot"] = "5400000"
	x, y, cx, cy = slideShapeTransform(sp)
	if x != 300000 || y != 450000 || cx != 200000 || cy != 100000 {
		t.Fatalf("rotated group fallback = (%d,%d,%d,%d), want local (300000,450000,200000,100000)", x, y, cx, cy)
	}
}
