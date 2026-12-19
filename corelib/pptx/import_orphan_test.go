package pptx

import (
	"bytes"
	"image/color"
	"path/filepath"
	"strings"
	"testing"

	ppt "github.com/Vantagics/GoPPT"
)

func review8Rels(entries string) []byte {
	return []byte("<?xml version='1.0' encoding='UTF-8'?><Relationships xmlns='http://schemas.openxmlformats.org/package/2006/relationships'>" + entries + "</Relationships>")
}

func review8Rel(id, typ, target string) string {
	return "<Relationship Id='" + id + "' Type='" + typ + "' Target='" + target + "'/>"
}

func TestReview8PruneOrphanPartsKeepsSharedTargets(t *testing.T) {
	if got := resolveRelsTarget("", "ppt/presentation.xml"); got != "ppt/presentation.xml" {
		t.Fatalf("root rels target resolved to %q", got)
	}
	if got := resolveRelsTarget("", "/ppt/presentation.xml"); got != "ppt/presentation.xml" {
		t.Fatalf("absolute root rels target resolved to %q", got)
	}
	files := map[string][]byte{
		"_rels/.rels":                      review8Rels(review8Rel("rId1", "http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument", "ppt/presentation.xml")),
		"ppt/presentation.xml":             []byte("pres"),
		"ppt/_rels/presentation.xml.rels":  review8Rels(review8Rel("rId1", "http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide", "slides/slide1.xml")),
		"ppt/slides/slide1.xml":            []byte("slide"),
		"ppt/slides/_rels/slide1.xml.rels": review8Rels(review8Rel("rId1", "http://schemas.openxmlformats.org/officeDocument/2006/relationships/slideLayout", "../slideLayouts/slideLayout1.xml")),
		"ppt/charts/chart1.xml":            []byte("chart"),
		"ppt/charts/_rels/chart1.xml.rels": review8Rels(
			review8Rel("rId1", "http://schemas.openxmlformats.org/officeDocument/2006/relationships/package", "../embeddings/book1.xlsx") +
				review8Rel("rId2", "http://schemas.microsoft.com/office/2011/relationships/chartColorStyle", "colors1.xml") +
				review8Rel("rId3", "http://schemas.openxmlformats.org/officeDocument/2006/relationships/image", "../media/only-chart.png") +
				review8Rel("rId4", "http://schemas.openxmlformats.org/officeDocument/2006/relationships/image", "../media/shared.png")),
		"ppt/embeddings/book1.xlsx":         []byte("xlsx"),
		"ppt/charts/colors1.xml":            []byte("colors"),
		"ppt/media/only-chart.png":          []byte("only"),
		"ppt/media/shared.png":              []byte("shared"),
		"ppt/media/layout.png":              []byte("layout"),
		"ppt/slideLayouts/slideLayout1.xml": []byte("layout"),
		"ppt/slideLayouts/_rels/slideLayout1.xml.rels": review8Rels(
			review8Rel("rId1", "http://schemas.openxmlformats.org/officeDocument/2006/relationships/image", "../media/shared.png") +
				review8Rel("rId2", "http://schemas.openxmlformats.org/officeDocument/2006/relationships/image", "../media/layout.png") +
				"<Relationship Id='rId3' Type='http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink' Target='https://example.com' TargetMode='External'/>"),
		"[Content_Types].xml": []byte("<?xml version='1.0' encoding='UTF-8'?><Types xmlns='http://schemas.openxmlformats.org/package/2006/content-types'>" +
			"<Default Extension='png' ContentType='image/png'/>" +
			"<Override PartName='/ppt/charts/chart1.xml' ContentType='application/vnd.openxmlformats-officedocument.drawingml.chart+xml'/>" +
			"<Override PartName='/ppt/charts/colors1.xml' ContentType='application/vnd.ms-office.chartcolorstyle+xml'/>" +
			"<Override PartName='/ppt/media/layout.png' ContentType='image/png'/>" +
			"</Types>"),
	}
	// External relationships must never be counted as package references.
	removed := pruneOrphanParts(files, []string{
		"ppt/charts/chart1.xml",
		"ppt/media/layout.png",
		"ppt/charts/chart1.xml", // duplicate candidate
		"ppt/missing/nothing.xml",
	})
	wantRemoved := []string{
		"ppt/charts/chart1.xml",
		"ppt/charts/colors1.xml",
		"ppt/embeddings/book1.xlsx",
		"ppt/media/only-chart.png",
	}
	if len(removed) != len(wantRemoved) {
		t.Fatalf("removed = %v, want %v", removed, wantRemoved)
	}
	for i := range wantRemoved {
		if removed[i] != wantRemoved[i] {
			t.Fatalf("removed = %v, want %v", removed, wantRemoved)
		}
	}
	for _, gone := range []string{
		"ppt/charts/chart1.xml",
		"ppt/charts/_rels/chart1.xml.rels",
		"ppt/charts/colors1.xml",
		"ppt/embeddings/book1.xlsx",
		"ppt/media/only-chart.png",
	} {
		if _, ok := files[gone]; ok {
			t.Fatalf("%s should have been pruned", gone)
		}
	}
	for _, kept := range []string{
		"ppt/media/shared.png",
		"ppt/media/layout.png",
		"ppt/slideLayouts/_rels/slideLayout1.xml.rels",
		"ppt/slideLayouts/slideLayout1.xml",
	} {
		if _, ok := files[kept]; !ok {
			t.Fatalf("%s was pruned but is still referenced", kept)
		}
	}
	types := string(pruneContentTypeOverrides(files["[Content_Types].xml"], removed))
	if strings.Contains(types, "/ppt/charts/chart1.xml") || strings.Contains(types, "/ppt/charts/colors1.xml") {
		t.Fatalf("content types kept overrides for pruned parts: %s", types)
	}
	for _, want := range []string{"/ppt/media/layout.png", "Extension='png'"} {
		if !strings.Contains(types, want) {
			t.Fatalf("content types lost %q: %s", want, types)
		}
	}
	if _, err := documentElement([]byte(types)); err != nil {
		t.Fatalf("pruned content types are invalid XML: %v | %s", err, types)
	}
	unchanged := []byte("<Types xmlns='http://schemas.openxmlformats.org/package/2006/content-types'><Override PartName='/ppt/keep.xml' ContentType='x'/></Types>")
	if got := pruneContentTypeOverrides(unchanged, removed); !bytes.Equal(got, unchanged) {
		t.Fatalf("content types without matching override changed: %s", got)
	}
}

func review8TemplateChartPart(t *testing.T, files map[string][]byte) string {
	t.Helper()
	for name, body := range files {
		if !strings.HasPrefix(name, "ppt/charts/") || strings.Contains(name, "/_rels/") || !strings.HasSuffix(name, ".xml") {
			continue
		}
		if bytes.Contains(body, []byte("旧系列")) {
			return name
		}
	}
	t.Fatal("template chart part carrying 旧系列 not found")
	return ""
}

func review8MediaWithBody(files map[string][]byte, body []byte) []string {
	var out []string
	for name, raw := range files {
		if strings.HasPrefix(name, "ppt/media/") && bytes.Equal(raw, body) {
			out = append(out, name)
		}
	}
	return out
}

func review8CleanRichTemplate(t *testing.T, dir string) (master string, oldMediaNames []string, oldChartPart string) {
	t.Helper()
	oldPic := filepath.Join(dir, "old.png")
	oldBytes := writeRichPNG(t, oldPic, 64, 32, color.RGBA{R: 200, A: 255})
	master = writeRichTemplate(t, dir, oldPic)
	src := readZip(t, master)
	oldMediaNames = review8MediaWithBody(src, oldBytes)
	if len(oldMediaNames) == 0 {
		t.Fatal("template picture media not found")
	}
	oldChartPart = review8TemplateChartPart(t, src)
	return master, oldMediaNames, oldChartPart
}

func TestReview8FilledDeckDropsOldChartAndPictureParts(t *testing.T) {
	dir := t.TempDir()
	master, oldMedia, oldChart := review8CleanRichTemplate(t, dir)
	newPic := filepath.Join(dir, "new.png")
	newBytes := writeRichPNG(t, newPic, 32, 64, color.RGBA{G: 180, B: 240, A: 255})
	dst := filepath.Join(dir, "out.pptx")
	outline := Outline{
		Title: "新封面",
		Slides: []OutlineSlide{{
			Title:   "新内容标题",
			Bullets: []string{"要点一"},
			Tables: []OutlineTable{{
				Headers: []string{"列一", "列二"},
				Rows:    [][]string{{"值甲", "值乙"}},
			}},
			Charts: []OutlineChart{{
				ChartType: "bar", Title: "替换图表",
				Categories: []string{"一月", "二月"},
				Series:     []OutlineChartSeries{{Name: "替换系列", Values: []float64{3, 7}}},
			}},
			Images: []OutlineImage{{Path: newPic}},
		}},
	}
	if err := FillImportedDeck(dst, master, richSlotMap(), outline); err != nil {
		t.Fatal(err)
	}
	got := readZip(t, dst)
	if _, ok := got[oldChart]; ok {
		t.Fatalf("replaced template chart %s still in output package", oldChart)
	}
	if _, ok := got[partRelsName(oldChart)]; ok {
		t.Fatalf("rels companion of replaced template chart %s still in output", oldChart)
	}
	if strings.Contains(string(got["[Content_Types].xml"]), "/"+oldChart) {
		t.Fatalf("content types still override replaced chart %s: %s", oldChart, got["[Content_Types].xml"])
	}
	if len(review8MediaWithBody(got, newBytes)) == 0 {
		t.Fatal("new outline image bytes missing from output media")
	}
	for _, name := range oldMedia {
		if _, ok := got[name]; ok {
			t.Fatalf("replaced template picture media %s still in output package", name)
		}
	}
	foundNewChart := false
	for name, body := range got {
		if !strings.HasPrefix(name, "ppt/charts/") || strings.Contains(name, "/_rels/") || !strings.HasSuffix(name, ".xml") {
			continue
		}
		if bytes.Contains(body, []byte("旧系列")) {
			t.Fatalf("output still carries sample chart data in %s", name)
		}
		if bytes.Contains(body, []byte("替换系列")) && bytes.Contains(body, []byte("替换图表")) {
			foundNewChart = true
		}
	}
	if !foundNewChart {
		t.Fatal("output chart part with the new data not found")
	}
	if _, err := ppt.Open(dst); err != nil {
		t.Fatalf("output deck cannot be reopened: %v", err)
	}
}

func TestReview8DroppedRichSlotsRemoveOrphanParts(t *testing.T) {
	dir := t.TempDir()
	master, oldMedia, oldChart := review8CleanRichTemplate(t, dir)
	dst := filepath.Join(dir, "out.pptx")
	outline := Outline{
		Title: "新封面",
		Slides: []OutlineSlide{{
			Title: "只剩标题",
		}},
	}
	if err := FillImportedDeck(dst, master, richSlotMap(), outline); err != nil {
		t.Fatal(err)
	}
	got := readZip(t, dst)
	slide2 := string(got["ppt/slides/slide2.xml"])
	if !strings.Contains(slide2, "只剩标题") {
		t.Fatalf("filled title missing from slide2: %s", slide2)
	}
	for _, gone := range []string{"<a:tbl>", "c:chart", "<p:pic>"} {
		if strings.Contains(slide2, gone) {
			t.Fatalf("dropped rich slot left %q on slide2: %s", gone, slide2)
		}
	}
	if rels := string(got["ppt/slides/_rels/slide2.xml.rels"]); strings.Contains(rels, "/charts/") || strings.Contains(rels, "/media/") {
		t.Fatalf("slide2 rels still point at dropped rich parts: %s", rels)
	}
	if _, ok := got[oldChart]; ok {
		t.Fatalf("dropped template chart %s still in output package", oldChart)
	}
	if _, ok := got[partRelsName(oldChart)]; ok {
		t.Fatalf("rels companion of dropped template chart %s still in output", oldChart)
	}
	for _, name := range oldMedia {
		if _, ok := got[name]; ok {
			t.Fatalf("dropped template picture media %s still in output package", name)
		}
	}
	if strings.Contains(string(got["[Content_Types].xml"]), "/"+oldChart) {
		t.Fatalf("content types still override dropped chart %s: %s", oldChart, got["[Content_Types].xml"])
	}
	if _, err := ppt.Open(dst); err != nil {
		t.Fatalf("output deck cannot be reopened: %v", err)
	}
}
