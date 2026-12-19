package pptx

import (
	"image/color"
	"strings"
	"testing"

	ppt "github.com/Vantagics/GoPPT"
)

func review9InsertChild(t *testing.T, raw []byte, parent *xElem, snippet string) []byte {
	t.Helper()
	name := func(e *xElem) string {
		if e.prefix != "" {
			return e.prefix + ":" + e.local
		}
		return e.local
	}
	if parent.selfClose {
		open := strings.TrimSuffix(strings.TrimSpace(string(raw[parent.start:parent.end])), "/>") + ">"
		repl := open + snippet + "</" + name(parent) + ">"
		return applyXMLEdits(raw, []xmlEdit{{start: parent.start, end: parent.end, repl: []byte(repl)}})
	}
	return applyXMLEdits(raw, []xmlEdit{{start: parent.innerEnd, end: parent.innerEnd, repl: []byte(snippet)}})
}

func TestReview9DroppedTableAndPictureDropExtraRelationships(t *testing.T) {
	dir := t.TempDir()
	oldPic := dir + "/old.png"
	oldBytes := writeRichPNG(t, oldPic, 64, 32, color.RGBA{R: 200, A: 255})
	master := writeRichTemplate(t, dir, oldPic)
	src := gapReadZip(t, master)
	rels := src["ppt/slides/_rels/slide2.xml.rels"]
	base := nextRelationshipID(rels)
	cellRID := "rId" + itoa(base)
	linkRID := "rId" + itoa(base+1)
	rels = appendRelationship(rels, cellRID, relationshipTypeImage, "../media/cellfill.png")
	rels = appendRelationshipMode(rels, linkRID, "http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink", "https://example.com/pic", true)
	src["ppt/slides/_rels/slide2.xml.rels"] = rels
	src["ppt/media/cellfill.png"] = []byte("cell-fill-unique-bytes")

	raw := src["ppt/slides/slide2.xml"]
	root, err := documentElement(raw)
	if err != nil {
		t.Fatal(err)
	}
	cells := root.findAll("tc")
	if len(cells) == 0 {
		t.Fatal("template table cells missing")
	}
	tc := cells[0]
	tcPr := childByLocal(tc, "tcPr")
	blipFill := "<a:blipFill><a:blip r:embed='" + cellRID + "'/></a:blipFill>"
	if tcPr != nil {
		raw = review9InsertChild(t, raw, tcPr, blipFill)
	} else {
		raw = review9InsertChild(t, raw, tc, "<a:tcPr>"+blipFill+"</a:tcPr>")
	}
	root, err = documentElement(raw)
	if err != nil {
		t.Fatal(err)
	}
	pics := root.findAll("pic")
	if len(pics) == 0 {
		t.Fatal("template picture missing")
	}
	nvs := pics[0].findAll("cNvPr")
	if len(nvs) == 0 {
		t.Fatal("template picture cNvPr missing")
	}
	raw = review9InsertChild(t, raw, nvs[0], "<a:hlinkClick r:id='"+linkRID+"'/>")
	src["ppt/slides/slide2.xml"] = raw
	gapWriteZip(t, master, src)

	dst := dir + "/out.pptx"
	outline := Outline{
		Title: "新封面",
		Slides: []OutlineSlide{{
			Title: "只剩标题",
		}},
	}
	if err := FillImportedDeck(dst, master, richSlotMap(), outline); err != nil {
		t.Fatal(err)
	}
	got := gapReadZip(t, dst)
	slide2 := string(got["ppt/slides/slide2.xml"])
	if !strings.Contains(slide2, "只剩标题") {
		t.Fatalf("filled title missing: %s", slide2)
	}
	for _, gone := range []string{"<a:tbl>", "c:chart", "<p:pic>"} {
		if strings.Contains(slide2, gone) {
			t.Fatalf("dropped rich slot left %q on slide2", gone)
		}
	}
	outRels := string(got["ppt/slides/_rels/slide2.xml.rels"])
	if strings.Contains(outRels, "cellfill.png") {
		t.Fatalf("dropped table cell image relationship survived: %s", outRels)
	}
	if strings.Contains(outRels, "example.com/pic") {
		t.Fatalf("dropped picture hyperlink relationship survived: %s", outRels)
	}
	if _, ok := got["ppt/media/cellfill.png"]; ok {
		t.Fatal("dropped table cell image media survived in the package")
	}
	for name, body := range got {
		if strings.HasPrefix(name, "ppt/media/") && string(body) == string(oldBytes) {
			t.Fatalf("dropped template picture media %s survived in the package", name)
		}
	}
	if _, err := ppt.Open(dst); err != nil {
		t.Fatalf("output deck cannot be reopened: %v", err)
	}
}

func TestReview9ReplacedTableKeepsCellImageRelationship(t *testing.T) {
	dir := t.TempDir()
	oldPic := dir + "/old.png"
	writeRichPNG(t, oldPic, 64, 32, color.RGBA{R: 200, A: 255})
	master := writeRichTemplate(t, dir, oldPic)
	src := gapReadZip(t, master)
	rels := src["ppt/slides/_rels/slide2.xml.rels"]
	cellRID := "rId" + itoa(nextRelationshipID(rels))
	rels = appendRelationship(rels, cellRID, relationshipTypeImage, "../media/cellfill.png")
	src["ppt/slides/_rels/slide2.xml.rels"] = rels
	src["ppt/media/cellfill.png"] = []byte("cell-fill-unique-bytes")
	raw := src["ppt/slides/slide2.xml"]
	root, err := documentElement(raw)
	if err != nil {
		t.Fatal(err)
	}
	cells := root.findAll("tc")
	if len(cells) == 0 {
		t.Fatal("template table cells missing")
	}
	blipFill := "<a:blipFill><a:blip r:embed='" + cellRID + "'/></a:blipFill>"
	if tcPr := childByLocal(cells[0], "tcPr"); tcPr != nil {
		raw = review9InsertChild(t, raw, tcPr, blipFill)
	} else {
		raw = review9InsertChild(t, raw, cells[0], "<a:tcPr>"+blipFill+"</a:tcPr>")
	}
	src["ppt/slides/slide2.xml"] = raw
	gapWriteZip(t, master, src)

	dst := dir + "/out.pptx"
	outline := Outline{
		Title: "新封面",
		Slides: []OutlineSlide{{
			Title: "表格保留",
			Tables: []OutlineTable{{
				Headers: []string{"列一", "列二"},
				Rows:    [][]string{{"甲", "乙"}},
			}},
		}},
	}
	if err := FillImportedDeck(dst, master, richSlotMap(), outline); err != nil {
		t.Fatal(err)
	}
	got := gapReadZip(t, dst)
	slide2 := string(got["ppt/slides/slide2.xml"])
	if !strings.Contains(slide2, "列一") || !strings.Contains(slide2, "r:embed='"+cellRID+"'") {
		t.Fatalf("replaced table lost its cell image reference: %s", slide2)
	}
	if outRels := string(got["ppt/slides/_rels/slide2.xml.rels"]); !strings.Contains(outRels, "cellfill.png") {
		t.Fatalf("cell image relationship was dropped while still referenced: %s", outRels)
	}
	if _, ok := got["ppt/media/cellfill.png"]; !ok {
		t.Fatal("still-referenced cell image media was pruned")
	}
	if _, err := ppt.Open(dst); err != nil {
		t.Fatalf("output deck cannot be reopened: %v", err)
	}
}
