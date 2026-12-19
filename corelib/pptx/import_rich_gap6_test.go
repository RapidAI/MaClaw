package pptx

import (
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"

	ppt "github.com/Vantagics/GoPPT"
)

func review6ChartContentTemplate(t *testing.T, dir string, chartX, chartY, chartW, chartH int64) string {
	t.Helper()
	master := filepath.Join(dir, "review6-chart-content.pptx")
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
	chart.SetOffsetX(chartX).SetOffsetY(chartY).SetWidth(chartW).SetHeight(chartH)
	chart.GetTitle().SetText("旧图表").SetVisible(true)
	bar := ppt.NewBarChart()
	bar.AddSeries(ppt.NewChartSeriesOrdered("旧系列", []string{"甲", "乙"}, []float64{1, 2}))
	chart.GetPlotArea().SetType(bar)
	if err := p.Save(master); err != nil {
		t.Fatal(err)
	}
	return master
}

func review6ChartTemplateSlots() ImportedSlotMap {
	return ImportedSlotMap{Slides: []ImportedSlideSlot{
		{Index: 0, Role: "cover", Clone: "once", Texts: []ImportedTextSlot{
			{Shape: 0, Paragraph: 0, Fill: true, Slot: "title"},
		}},
		{Index: 1, Role: "content", Clone: "per_content",
			Texts:  []ImportedTextSlot{{Shape: 0, Paragraph: 0, Fill: true, Slot: "title"}},
			Charts: []ImportedChartSlot{{Chart: 0, Fill: true}}},
	}}
}

func review6ChartPlusTableOutline() Outline {
	return Outline{Title: "新封面", Slides: []OutlineSlide{{
		Title: "新内容标题",
		Charts: []OutlineChart{{
			ChartType:  "bar",
			Title:      "新图表",
			Categories: []string{"一月", "二月"},
			Series:     []OutlineChartSeries{{Name: "新系列", Values: []float64{3, 7}}},
		}},
		Tables: []OutlineTable{{
			Headers: []string{"项", "值"},
			Rows:    [][]string{{"注入数据", "99"}},
		}},
	}}}
}

func TestReview6InjectRelocatesAroundFilledRichSlotWithoutBody(t *testing.T) {
	dir := t.TempDir()
	master := review6ChartContentTemplate(t, dir, 6200000, 1300000, 5200000, 2600000)
	dst := filepath.Join(dir, "out.pptx")
	if err := FillImportedDeck(dst, master, review6ChartTemplateSlots(), review6ChartPlusTableOutline()); err != nil {
		t.Fatal(err)
	}
	files := gapReadZip(t, dst)
	slide := files["ppt/slides/slide2.xml"]
	root, err := documentElement(slide)
	if err != nil {
		t.Fatal(err)
	}
	refs := slideChartRefs(root)
	if len(refs) != 1 {
		t.Fatalf("output chart frames = %d, want 1", len(refs))
	}
	cx, cy, cw, ch := shapeTransform(refs[0].frame)
	chartBox := contentBox{x: cx, y: cy, w: cw, h: ch}
	tables := slideTableElems(root)
	if len(tables) != 1 {
		t.Fatalf("injected tables = %d, want 1", len(tables))
	}
	frame := enclosingGraphicFrame(tables[0])
	if frame == nil {
		t.Fatal("injected table has no graphicFrame")
	}
	tx, ty, tw, th := shapeTransform(frame)
	tableBox := contentBox{x: tx, y: ty, w: tw, h: th}
	if boxesIntersect(tableBox, chartBox) {
		t.Fatalf("injected table overlaps the filled chart slot: table=%+v chart=%+v", tableBox, chartBox)
	}
	if tx < 0 || ty < 0 || tx+tw > deckSlideWidth || ty+th > deckSlideHeight {
		t.Fatalf("injected table is outside the slide: %+v", tableBox)
	}
	if !strings.Contains(string(slide), "注入数据") {
		t.Fatal("injected table content missing")
	}
	if _, err := ppt.Open(dst); err != nil {
		t.Fatalf("output cannot be reopened: %v", err)
	}
}

func TestReview6InjectRefusesWhenRichSlotFillsContentArea(t *testing.T) {
	dir := t.TempDir()
	margin := emuIn(0.5)
	master := review6ChartContentTemplate(t, dir,
		margin, emuIn(1.5), deckSlideWidth-2*margin, deckSlideHeight-emuIn(2.0))
	dst := filepath.Join(dir, "out.pptx")
	err := FillImportedDeck(dst, master, review6ChartTemplateSlots(), review6ChartPlusTableOutline())
	if err == nil || !strings.Contains(err.Error(), "pptx_slide_rich_no_room") {
		t.Fatalf("a rich slot covering the content area must refuse injection, got %v", err)
	}
}

func TestReview6BodyBandRelocatesAroundStaticTable(t *testing.T) {
	dir := t.TempDir()
	master := filepath.Join(dir, "review6-body-table.pptx")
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
	staticTbl := content.CreateTableShape(2, 2)
	staticTbl.SetOffsetX(7000000).SetOffsetY(3200000).SetWidth(4000000).SetHeight(1200000)
	staticTbl.GetCell(0, 0).SetText("静态表")
	if err := p.Save(master); err != nil {
		t.Fatal(err)
	}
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
		Tables:  []OutlineTable{{Headers: []string{"项", "值"}, Rows: [][]string{{"注入数据", "88"}}}},
	}}}
	dst := filepath.Join(dir, "out.pptx")
	if err := FillImportedDeck(dst, master, slots, outline); err != nil {
		t.Fatal(err)
	}
	files := gapReadZip(t, dst)
	slide := files["ppt/slides/slide2.xml"]
	root, err := documentElement(slide)
	if err != nil {
		t.Fatal(err)
	}
	tables := slideTableElems(root)
	if len(tables) != 2 {
		t.Fatalf("output tables = %d, want static + injected", len(tables))
	}
	var injected, static *xElem
	for _, tbl := range tables {
		_, _, matrix := readImportTable(tbl)
		joined := ""
		for _, row := range matrix {
			joined += strings.Join(row, "|")
		}
		if strings.Contains(joined, "注入数据") {
			injected = tbl
		} else if strings.Contains(joined, "静态表") {
			static = tbl
		}
	}
	if injected == nil || static == nil {
		t.Fatalf("could not identify injected/static tables: injected=%v static=%v", injected != nil, static != nil)
	}
	inf := enclosingGraphicFrame(injected)
	sf := enclosingGraphicFrame(static)
	if inf == nil || sf == nil {
		t.Fatal("table frame missing")
	}
	ix, iy, iw, ih := shapeTransform(inf)
	sx, sy, sw, sh := shapeTransform(sf)
	if boxesIntersect(contentBox{x: ix, y: iy, w: iw, h: ih}, contentBox{x: sx, y: sy, w: sw, h: sh}) {
		t.Fatalf("injected table overlaps the static table: injected=(%d,%d,%d,%d) static=(%d,%d,%d,%d)", ix, iy, iw, ih, sx, sy, sw, sh)
	}
	shapes := textShapes(root)
	if len(shapes) < 2 {
		t.Fatalf("content text shapes = %d, want title + body", len(shapes))
	}
	_, bodyY, _, bodyCY := shapeTransform(shapes[1])
	if bodyCY >= 3600000 {
		t.Fatalf("body was not shrunk to make room: cy=%d", bodyCY)
	}
	if bodyY+bodyCY > iy {
		t.Fatalf("shrunk body overlaps injected table: body bottom=%d table y=%d", bodyY+bodyCY, iy)
	}
	if _, err := ppt.Open(dst); err != nil {
		t.Fatalf("output cannot be reopened: %v", err)
	}
}

func TestReview6FullBleedBackgroundPictureDoesNotBlockInjection(t *testing.T) {
	dir := t.TempDir()
	bgPath := filepath.Join(dir, "bg.png")
	gapWritePNG(t, bgPath, 40, 20, color.RGBA{B: 180, A: 255})
	bgData, err := os.ReadFile(bgPath)
	if err != nil {
		t.Fatal(err)
	}
	master := filepath.Join(dir, "review6-bg-pic.pptx")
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
	bg := content.AddImageData(bgData, "image/png")
	bg.SetOffsetX(0).SetOffsetY(0).SetWidth(deckSlideWidth).SetHeight(deckSlideHeight)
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
	outline := Outline{Title: "新封面", Slides: []OutlineSlide{{
		Title:  "新内容",
		Tables: []OutlineTable{{Headers: []string{"项", "值"}, Rows: [][]string{{"注入数据", "77"}}}},
	}}}
	dst := filepath.Join(dir, "out.pptx")
	if err := FillImportedDeck(dst, master, slots, outline); err != nil {
		t.Fatalf("full-bleed background picture blocked injection: %v", err)
	}
	files := gapReadZip(t, dst)
	if !strings.Contains(string(files["ppt/slides/slide2.xml"]), "注入数据") {
		t.Fatal("injected table content missing with full-bleed background")
	}
}
