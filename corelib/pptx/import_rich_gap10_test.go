package pptx

import (
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"

	ppt "github.com/Vantagics/GoPPT"
)

func TestReview10PruneSweepsUnreferencedAssetsWithoutCandidates(t *testing.T) {
	files := map[string][]byte{
		"_rels/.rels":           review8Rels(review8Rel("rId1", "officeDocument", "ppt/presentation.xml")),
		"ppt/presentation.xml":  []byte("pres"),
		"ppt/media/used.png":    []byte("used"),
		"ppt/media/unused.png":  []byte("unused"),
		"ppt/charts/chart1.xml": []byte("chart"),
		"ppt/charts/_rels/chart1.xml.rels": review8Rels(
			review8Rel("rId1", "package", "../embeddings/unused.xlsx")),
		"ppt/embeddings/unused.xlsx":        []byte("xlsx"),
		"ppt/charts/colors1.xml":            []byte("colors"),
		"ppt/slideLayouts/slideLayout1.xml": []byte("layout"),
		"ppt/slideLayouts/_rels/slideLayout1.xml.rels": review8Rels(
			review8Rel("rId1", "image", "../media/used.png")),
	}
	removed := pruneOrphanParts(files, nil)
	want := []string{
		"ppt/charts/chart1.xml",
		"ppt/charts/colors1.xml",
		"ppt/embeddings/unused.xlsx",
		"ppt/media/unused.png",
	}
	if len(removed) != len(want) {
		t.Fatalf("removed = %v, want %v", removed, want)
	}
	for i := range want {
		if removed[i] != want[i] {
			t.Fatalf("removed = %v, want %v", removed, want)
		}
	}
	for _, kept := range []string{"ppt/presentation.xml", "ppt/media/used.png", "ppt/slideLayouts/slideLayout1.xml"} {
		if _, ok := files[kept]; !ok {
			t.Fatalf("%s was swept but is still referenced or is not an asset", kept)
		}
	}
	for _, gone := range []string{"ppt/charts/chart1.xml", "ppt/charts/_rels/chart1.xml.rels", "ppt/embeddings/unused.xlsx", "ppt/media/unused.png"} {
		if _, ok := files[gone]; ok {
			t.Fatalf("%s survived the sweep", gone)
		}
	}
}

func TestReview10UnusedTemplateSlideAssetsAreSwept(t *testing.T) {
	dir := t.TempDir()
	decoyPic := filepath.Join(dir, "decoy.png")
	decoyBytes := writeRichPNG(t, decoyPic, 48, 48, color.RGBA{B: 200, A: 255})
	master := filepath.Join(dir, "master.pptx")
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
	decoy := p.CreateSlide()
	dt := decoy.CreateRichTextShape()
	dt.SetOffsetX(600000).SetOffsetY(300000).SetWidth(9000000).SetHeight(600000)
	dt.GetActiveParagraph().CreateTextRun("未选用页")
	imgData, err := os.ReadFile(decoyPic)
	if err != nil {
		t.Fatal(err)
	}
	pic := decoy.AddImageData(imgData, "image/png")
	pic.SetOffsetX(600000).SetOffsetY(1200000).SetWidth(1800000).SetHeight(1800000)
	if err := p.Save(master); err != nil {
		t.Fatal(err)
	}
	slots := ImportedSlotMap{Slides: []ImportedSlideSlot{
		{Index: 0, Role: "cover", Clone: "once", Texts: []ImportedTextSlot{
			{Shape: 0, Paragraph: 0, Fill: true, Slot: "title"},
		}},
		{Index: 1, Role: "content", Clone: "per_content", Texts: []ImportedTextSlot{
			{Shape: 0, Paragraph: 0, Fill: true, Slot: "title"},
		}},
	}}
	outline := Outline{Title: "新封面", Slides: []OutlineSlide{{Title: "新内容"}}}
	dst := filepath.Join(dir, "out.pptx")
	if err := FillImportedDeck(dst, master, slots, outline); err != nil {
		t.Fatal(err)
	}
	got := gapReadZip(t, dst)
	if len(slideParts(got)) != 2 {
		t.Fatalf("output slides = %d, want 2", len(slideParts(got)))
	}
	for _, stale := range []string{"ppt/slides/slide3.xml", "ppt/slides/_rels/slide3.xml.rels"} {
		if _, ok := got[stale]; ok {
			t.Fatalf("unused template slide part %s survived in the output package", stale)
		}
	}
	for name, body := range got {
		if strings.HasPrefix(name, "ppt/media/") && string(body) == string(decoyBytes) {
			t.Fatalf("unused template slide image %s survived in the output package", name)
		}
	}
	if _, err := ppt.Open(dst); err != nil {
		t.Fatalf("output deck cannot be reopened: %v", err)
	}
}
