package pptx

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	ppt "github.com/Vantagics/GoPPT"
)

func TestReview3ChartReplacementKeepsShapeIDsUnique(t *testing.T) {
	dir := t.TempDir()
	master := filepath.Join(dir, "chart-master.pptx")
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
	chart := content.CreateChartShape()
	chart.SetOffsetX(6200000).SetOffsetY(1300000).SetWidth(5200000).SetHeight(2600000)
	chart.GetTitle().SetText("旧图表").SetVisible(true)
	bar := ppt.NewBarChart()
	bar.AddSeries(ppt.NewChartSeriesOrdered("旧系列", []string{"甲", "乙"}, []float64{1, 2}))
	chart.GetPlotArea().SetType(bar)
	if err := p.Save(master); err != nil {
		t.Fatal(err)
	}
	masterFiles := gapReadZip(t, master)
	masterRoot, err := documentElement(masterFiles["ppt/slides/slide2.xml"])
	if err != nil {
		t.Fatal(err)
	}
	refs := slideChartRefs(masterRoot)
	if len(refs) != 1 {
		t.Fatalf("template chart frames = %d", len(refs))
	}
	origID := firstShapeID(refs[0].frame)
	slots := ImportedSlotMap{Slides: []ImportedSlideSlot{
		{Index: 0, Role: "cover", Clone: "once", Texts: []ImportedTextSlot{{Shape: 0, Paragraph: 0, Fill: true, Slot: "title"}}},
		{Index: 1, Role: "content", Clone: "per_content", Texts: []ImportedTextSlot{{Shape: 0, Paragraph: 0, Fill: true, Slot: "title"}},
			Charts: []ImportedChartSlot{{Chart: 0, Fill: true}}},
	}}
	dst := filepath.Join(dir, "out.pptx")
	outline := Outline{Title: "新封面", Slides: []OutlineSlide{{
		Title: "新内容标题",
		Charts: []OutlineChart{{ChartType: "bar", Title: "新图表", Categories: []string{"一月", "二月"},
			Series: []OutlineChartSeries{{Name: "新系列", Values: []float64{3, 7}}}}},
	}}}
	if err := FillImportedDeck(dst, master, slots, outline); err != nil {
		t.Fatal(err)
	}
	outFiles := gapReadZip(t, dst)
	outSlide := outFiles["ppt/slides/slide2.xml"]
	root, err := documentElement(outSlide)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[int]bool{}
	for _, nv := range root.findAll("cNvPr") {
		id, err := strconv.Atoi(strings.TrimSpace(nv.attr("id")))
		if err != nil || id <= 0 {
			continue
		}
		if seen[id] {
			t.Fatalf("duplicate shape id %d after chart replacement:\n%s", id, outSlide)
		}
		seen[id] = true
	}
	outRefs := slideChartRefs(root)
	if len(outRefs) != 1 {
		t.Fatalf("output chart frames = %d", len(outRefs))
	}
	if origID > 0 && firstShapeID(outRefs[0].frame) != origID {
		t.Fatalf("chart frame id = %d, want original %d", firstShapeID(outRefs[0].frame), origID)
	}
	relsRoot, err := documentElement(outFiles["ppt/slides/_rels/slide2.xml.rels"])
	if err != nil {
		t.Fatal(err)
	}
	chartParts := 0
	for _, rel := range relsRoot.findAll("Relationship") {
		if !strings.HasSuffix(rel.attr("Type"), "/chart") && !strings.HasSuffix(rel.attr("Type"), "/chartEx") {
			continue
		}
		chartParts++
		target := resolvePart("ppt/slides", rel.attr("Target"))
		body := string(outFiles[target])
		if strings.Contains(body, "旧系列") {
			t.Fatalf("stale chart relationship kept old data: %s", rel.attr("Target"))
		}
		if !strings.Contains(body, "新系列") || !strings.Contains(body, "新图表") {
			t.Fatalf("chart part %s missing new data", target)
		}
	}
	if chartParts != 1 {
		t.Fatalf("slide2 chart relationships = %d, want 1", chartParts)
	}
	if _, err := ppt.Open(dst); err != nil {
		t.Fatalf("output cannot be reopened: %v", err)
	}
}
