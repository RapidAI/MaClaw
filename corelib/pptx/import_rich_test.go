package pptx

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	ppt "github.com/Vantagics/GoPPT"
)

func writeRichPNG(t *testing.T, path string, w, h int, c color.RGBA) []byte {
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
	return buf.Bytes()
}

// writeRichTemplate builds a deck with a cover and one content slide that
// carries a native table, a native chart, and a picture.
func writeRichTemplate(t *testing.T, dir string, picPath string) string {
	t.Helper()
	master := filepath.Join(dir, "rich-master.pptx")
	p := ppt.New()
	p.GetLayout().SetLayout(ppt.LayoutScreen16x9)
	cover := p.GetActiveSlide()
	ct := cover.CreateRichTextShape()
	ct.SetOffsetX(600000).SetOffsetY(500000).SetWidth(9000000).SetHeight(900000)
	ct.GetActiveParagraph().CreateTextRun("旧封面标题")

	content := p.CreateSlide()
	title := content.CreateRichTextShape()
	title.SetOffsetX(600000).SetOffsetY(300000).SetWidth(9000000).SetHeight(600000)
	title.GetActiveParagraph().CreateTextRun("旧内容标题")

	tbl := content.CreateTableShape(3, 3)
	tbl.SetOffsetX(600000).SetOffsetY(1300000).SetWidth(5200000).SetHeight(1800000)
	tbl.GetCell(0, 0).SetText("旧表头")
	tbl.GetCell(1, 0).SetText("旧数据")
	tbl.GetCell(1, 1).SetText("旧数值")

	chart := content.CreateChartShape()
	chart.SetOffsetX(6200000).SetOffsetY(1300000).SetWidth(5200000).SetHeight(2600000)
	chart.GetTitle().SetText("旧图表").SetVisible(true)
	bar := ppt.NewBarChart()
	bar.AddSeries(ppt.NewChartSeriesOrdered("旧系列", []string{"甲", "乙"}, []float64{1, 2}))
	chart.GetPlotArea().SetType(bar)

	imgData, err := os.ReadFile(picPath)
	if err != nil {
		t.Fatal(err)
	}
	pic := content.AddImageData(imgData, "image/png")
	pic.SetOffsetX(600000).SetOffsetY(4200000).SetWidth(1800000).SetHeight(1200000)

	if err := p.Save(master); err != nil {
		t.Fatal(err)
	}
	return master
}

func richSlotMap() ImportedSlotMap {
	return ImportedSlotMap{Slides: []ImportedSlideSlot{
		{Index: 0, Role: "cover", Clone: "once", Texts: []ImportedTextSlot{
			{Shape: 0, Paragraph: 0, Fill: true, Slot: "title"},
		}},
		{Index: 1, Role: "content", Clone: "per_content", Texts: []ImportedTextSlot{
			{Shape: 0, Paragraph: 0, Fill: true, Slot: "title"},
		}, Tables: []ImportedTableSlot{{Table: 0, Fill: true}}, Charts: []ImportedChartSlot{{Chart: 0, Fill: true}}, Pictures: []ImportedPictureSlot{{Picture: 0, Fill: true}}},
	}}
}

func TestImportDigestReadsTablesChartsAndPictureNames(t *testing.T) {
	dir := t.TempDir()
	pic := filepath.Join(dir, "old.png")
	writeRichPNG(t, pic, 64, 32, color.RGBA{R: 200, A: 255})
	master := writeRichTemplate(t, dir, pic)
	digest, err := BuildImportDigest(master)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(digest)
	t.Logf("digest: %s", raw)
	if len(digest.Slides) != 2 {
		t.Fatalf("slides = %d", len(digest.Slides))
	}
	slide := digest.Slides[1]
	if len(slide.Tables) != 1 || slide.Tables[0].Rows != 3 || slide.Tables[0].Cols != 3 {
		t.Fatalf("tables = %+v", slide.Tables)
	}
	if len(slide.Tables[0].Sample) == 0 || slide.Tables[0].Sample[0][0] != "旧表头" {
		t.Fatalf("table sample = %+v", slide.Tables[0].Sample)
	}
	if len(slide.Charts) != 1 || slide.Charts[0].ChartType != "bar" || slide.Charts[0].Title != "旧图表" {
		t.Fatalf("charts = %+v", slide.Charts)
	}
	if len(slide.Charts[0].Series) == 0 || slide.Charts[0].Series[0] != "旧系列" {
		t.Fatalf("chart series = %+v", slide.Charts[0])
	}
	if len(slide.Pictures) != 1 || slide.Pictures[0].Name == "" {
		t.Fatalf("pictures = %+v", slide.Pictures)
	}
}

func TestFillImportedDeckReplacesTableChartAndPicture(t *testing.T) {
	dir := t.TempDir()
	oldPic := filepath.Join(dir, "old.png")
	writeRichPNG(t, oldPic, 64, 32, color.RGBA{R: 200, A: 255})
	master := writeRichTemplate(t, dir, oldPic)
	newPic := filepath.Join(dir, "new.png")
	newBytes := writeRichPNG(t, newPic, 32, 64, color.RGBA{G: 180, B: 240, A: 255})
	slots := richSlotMap()
	dst := filepath.Join(dir, "out.pptx")
	outline := Outline{
		Title: "新封面",
		Slides: []OutlineSlide{{
			Title:   "新内容标题",
			Bullets: []string{"要点一"},
			Tables: []OutlineTable{{
				Headers: []string{"列一", "列二", "列三"},
				Rows:    [][]string{{"值甲", "值乙", "值丙"}, {"值丁", "值戊", "值己"}},
			}},
			Charts: []OutlineChart{{
				ChartType: "bar", Title: "新图表标题",
				Categories: []string{"一月", "二月"},
				Series:     []OutlineChartSeries{{Name: "新系列名", Values: []float64{3, 7}}},
			}},
			Images: []OutlineImage{{Path: newPic}},
		}},
	}
	if err := FillImportedDeck(dst, master, slots, outline); err != nil {
		t.Fatal(err)
	}
	got := readZip(t, dst)
	slide := string(got["ppt/slides/slide2.xml"])
	for _, want := range []string{"新内容标题", "列一", "列三", "值甲", "值己", "srcRect"} {
		if !strings.Contains(slide, want) {
			t.Fatalf("slide2 missing %q:\n%s", want, slide)
		}
	}
	for _, gone := range []string{"旧表头", "旧数据", "旧数值"} {
		if strings.Contains(slide, gone) {
			t.Fatalf("slide2 kept sample table text %q", gone)
		}
	}
	rels := string(got["ppt/slides/_rels/slide2.xml.rels"])
	var chartPart string
	for name := range got {
		if strings.HasPrefix(name, "ppt/charts/chart") && strings.HasSuffix(name, ".xml") {
			if body := string(got[name]); strings.Contains(body, "新系列名") && strings.Contains(body, "新图表标题") {
				chartPart = name
			}
		}
	}
	if chartPart == "" {
		t.Fatalf("no output chart part carries the new chart data; rels=%s", rels)
	}
	if !strings.Contains(rels, "/charts/"+filepath.Base(chartPart)) {
		t.Fatalf("slide2 rels do not reference %s:\n%s", chartPart, rels)
	}
	if strings.Contains(string(got[chartPart]), "旧系列") {
		t.Fatal("replaced chart still carries the sample series")
	}
	var newMedia string
	for name, body := range got {
		if strings.HasPrefix(name, "ppt/media/") && bytes.Equal(body, newBytes) {
			newMedia = name
		}
	}
	if newMedia == "" {
		t.Fatal("new image bytes are not in the package media")
	}
	if !strings.Contains(rels, "/media/"+filepath.Base(newMedia)) {
		t.Fatalf("slide2 rels do not reference %s:\n%s", newMedia, rels)
	}
	if _, err := zippedOpens(dst); err != nil {
		t.Fatalf("output deck cannot be reopened: %v", err)
	}
}

func TestFillImportedDeckInjectsRichContentIntoTextTemplate(t *testing.T) {
	dir := t.TempDir()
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
	body.SetOffsetX(600000).SetOffsetY(1200000).SetWidth(10500000).SetHeight(4400000)
	body.GetActiveParagraph().CreateTextRun("旧正文")
	if err := p.Save(master); err != nil {
		t.Fatal(err)
	}
	slots := ImportedSlotMap{Slides: []ImportedSlideSlot{
		{Index: 0, Role: "cover", Clone: "once", Texts: []ImportedTextSlot{{Shape: 0, Paragraph: 0, Fill: true, Slot: "title"}}},
		{Index: 1, Role: "content", Clone: "per_content", Texts: []ImportedTextSlot{
			{Shape: 0, Paragraph: 0, Fill: true, Slot: "title"},
			{Shape: 1, Paragraph: 0, Fill: true, Slot: "body"},
		}},
	}}
	pic := filepath.Join(dir, "photo.png")
	writeRichPNG(t, pic, 40, 20, color.RGBA{B: 200, A: 255})
	dst := filepath.Join(dir, "out.pptx")
	outline := Outline{Title: "新封面", Slides: []OutlineSlide{{
		Title:   "新正文标题",
		Bullets: []string{"要点一", "要点二"},
		Tables:  []OutlineTable{{Headers: []string{"指标", "目标"}, Rows: [][]string{{"营收", "100"}}}},
		Charts:  []OutlineChart{{ChartType: "line", Title: "趋势", Categories: []string{"Q1", "Q2"}, Series: []OutlineChartSeries{{Name: "销量", Values: []float64{2, 4}}}}},
		Images:  []OutlineImage{{Path: pic}},
	}}}
	if err := FillImportedDeck(dst, master, slots, outline); err != nil {
		t.Fatal(err)
	}
	got := readZip(t, dst)
	slide := string(got["ppt/slides/slide2.xml"])
	all := zipText(got)
	for _, want := range []string{"新正文标题", "要点一", "指标", "营收", "趋势"} {
		if !strings.Contains(slide, want) && !strings.Contains(all, want) {
			t.Fatalf("output missing %q", want)
		}
	}
	if !strings.Contains(slide, "指标") || !strings.Contains(slide, "营收") {
		t.Fatal("injected table is not on slide2")
	}
	rels := string(got["ppt/slides/_rels/slide2.xml.rels"])
	if !strings.Contains(rels, "/charts/") || !strings.Contains(rels, "/media/") {
		t.Fatalf("slide2 rels missing injected chart/media:\n%s", rels)
	}
	if !strings.Contains(slide, "cy=\"2310272\"") {
		t.Fatalf("body shape was not shrunk to 2310272 EMU for the injected band:\n%s", slide)
	}
	if _, err := zippedOpens(dst); err != nil {
		t.Fatalf("injected deck cannot be reopened: %v", err)
	}
}

func TestFillImportedDeckDropsFillSlotsWithoutOutlineData(t *testing.T) {
	dir := t.TempDir()
	oldPic := filepath.Join(dir, "old.png")
	writeRichPNG(t, oldPic, 64, 32, color.RGBA{R: 200, A: 255})
	master := writeRichTemplate(t, dir, oldPic)
	dst := filepath.Join(dir, "out.pptx")
	err := FillImportedDeck(dst, master, richSlotMap(), Outline{
		Title:  "新封面",
		Slides: []OutlineSlide{{Title: "只有文字"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	got := readZip(t, dst)
	slide := string(got["ppt/slides/slide2.xml"])
	if strings.Contains(slide, "旧表头") || strings.Contains(slide, "旧数据") {
		t.Fatal("sample table text survived an unfilled table slot")
	}
	if strings.Contains(slide, "graphicFrame") {
		t.Fatalf("fill slots without outline data should be removed:\n%s", slide)
	}
	if strings.Contains(slide, "<p:pic>") {
		t.Fatalf("fill picture slot without outline image should be removed:\n%s", slide)
	}
	if !strings.Contains(slide, "只有文字") {
		t.Fatalf("text fill missing: %s", slide)
	}
	if _, err := zippedOpens(dst); err != nil {
		t.Fatalf("reopen failed: %v", err)
	}
}

func TestWriteFileRendersNativeTables(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "table.pptx")
	outline := Outline{Title: "表格演示", Slides: []OutlineSlide{{
		Title:   "季度数据",
		Bullets: []string{"结论一"},
		Tables:  []OutlineTable{{Headers: []string{"季度", "营收"}, Rows: [][]string{{"Q1", "120"}, {"Q2", "180"}}}},
	}}}
	if err := WriteFile(dst, outline); err != nil {
		t.Fatal(err)
	}
	got := readZip(t, dst)
	joined := zipText(got)
	for _, want := range []string{"季度数据", "季度", "营收", "Q1", "180"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("native table output missing %q", want)
		}
	}
	if err := ValidateSlideTables([]OutlineTable{{Rows: [][]string{{"a", "b"}, {"c"}}}}); err == nil {
		t.Fatal("ragged table accepted")
	}
	if err := ValidateSlideTables([]OutlineTable{{Rows: make([][]string, MaxTableRows+1)}}); err == nil {
		t.Fatal("oversized table accepted")
	}
}

func zipText(files map[string][]byte) string {
	var b strings.Builder
	for _, body := range files {
		b.Write(body)
		b.WriteByte(' ')
	}
	return b.String()
}

func zippedOpens(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	_ = f.Close()
	raw, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	if _, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw))); err != nil {
		return false, err
	}
	pres, err := ppt.Open(path)
	if err != nil {
		return false, err
	}
	if pres.GetSlideCount() < 2 {
		return false, nil
	}
	return true, nil
}
