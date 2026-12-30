package pptx

import (
	"archive/zip"
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFillSlideXML_CleansUnfilledPlaceholderPromptsWithoutBreakingImport(t *testing.T) {
	raw := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<p:sld xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main">
  <p:cSld>
    <p:spTree>
      <p:sp>
        <p:txBody>
          <a:p><a:r><a:t>请在这里输入标题</a:t></a:r></a:p>
        </p:txBody>
      </p:sp>
      <p:sp>
        <p:txBody>
          <a:p><a:r><a:t>子目录在这里输入</a:t></a:r></a:p>
        </p:txBody>
      </p:sp>
      <p:sp>
        <p:txBody>
          <a:p><a:r><a:t>公司版权声明 2026</a:t></a:r></a:p>
        </p:txBody>
      </p:sp>
    </p:spTree>
  </p:cSld>
</p:sld>`)

	root, err := documentElement(raw)
	if err != nil {
		t.Fatalf("parse xml: %v", err)
	}
	shapes := textShapes(root)
	if len(shapes) != 3 {
		t.Fatalf("expected 3 shapes, got %d", len(shapes))
	}
	// Crucial regression guard: Chinese template prompts must remain fillable
	// (not marked as StockPlaceholder) so import slot mapping can target them.
	if shapeIsStock(shapes[0]) {
		t.Fatalf("expected '请在这里输入标题' shape to remain fillable (StockPlaceholder=false)")
	}
	if shapeIsStock(shapes[1]) {
		t.Fatalf("expected '子目录在这里输入' shape to remain fillable (StockPlaceholder=false)")
	}

	spec := ImportedSlideSlot{
		Index: 0,
		Role:  "content",
		Clone: "per_content",
		Texts: []ImportedTextSlot{
			{Shape: 0, Paragraph: 0, Slot: "title", Fill: true},
		},
	}
	out, err := fillSlideXML(raw, spec, fillValues{title: "奇安信核心能力"})
	if err != nil {
		t.Fatalf("fillSlideXML failed: %v", err)
	}
	got := string(out)
	if !strings.Contains(got, "奇安信核心能力") {
		t.Fatalf("expected filled title in output, got: %s", got)
	}
	if strings.Contains(got, "请在这里输入标题") {
		t.Fatalf("filled placeholder should be replaced, got: %s", got)
	}
	if strings.Contains(got, "子目录在这里输入") {
		t.Fatalf("unfilled placeholder prompt should be cleared, got: %s", got)
	}
	if !strings.Contains(got, "公司版权声明 2026") {
		t.Fatalf("non-placeholder static text should be preserved, got: %s", got)
	}
}

func TestFillSlideXML_MultiRunPreservesStyledPrimaryRun(t *testing.T) {
	raw := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<p:sld xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main">
  <p:cSld>
    <p:spTree>
      <p:sp>
        <p:txBody>
          <a:p>
            <a:r><a:rPr lang="zh-CN"/><a:t> </a:t></a:r>
            <a:r><a:rPr lang="zh-CN" b="1"><a:solidFill><a:srgbClr val="FFFFFF"/></a:solidFill></a:rPr><a:t>原始白色标题</a:t></a:r>
          </a:p>
        </p:txBody>
      </p:sp>
    </p:spTree>
  </p:cSld>
</p:sld>`)

	spec := ImportedSlideSlot{
		Index: 0,
		Role:  "content",
		Clone: "per_content",
		Texts: []ImportedTextSlot{
			{Shape: 0, Paragraph: 0, Slot: "title", Fill: true},
		},
	}
	out, err := fillSlideXML(raw, spec, fillValues{title: "新标题"})
	if err != nil {
		t.Fatalf("fillSlideXML failed: %v", err)
	}
	got := string(out)
	wantStyledRun := `<a:r><a:rPr lang="zh-CN" b="1"><a:solidFill><a:srgbClr val="FFFFFF"/></a:solidFill></a:rPr><a:t>新标题</a:t></a:r>`
	if !strings.Contains(got, wantStyledRun) {
		t.Fatalf("expected new title inside white-styled run, got: %s", got)
	}
}

func TestFillSlideXML_DarkBackgroundInjectsContrastWhenRunHasNoFill(t *testing.T) {
	raw := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<p:sld xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main">
  <p:cSld>
    <p:bg><p:bgPr><a:solidFill><a:srgbClr val="0B1D3A"/></a:solidFill></p:bgPr></p:bg>
    <p:spTree>
      <p:sp>
        <p:txBody>
          <a:p><a:r><a:rPr lang="zh-CN" sz="3200"/><a:t>旧标题</a:t></a:r></a:p>
        </p:txBody>
      </p:sp>
    </p:spTree>
  </p:cSld>
</p:sld>`)

	spec := ImportedSlideSlot{
		Index: 0,
		Role:  "content",
		Clone: "per_content",
		Texts: []ImportedTextSlot{
			{Shape: 0, Paragraph: 0, Slot: "title", Fill: true},
		},
	}
	out, err := fillSlideXML(raw, spec, fillValues{title: "深色背景标题"})
	if err != nil {
		t.Fatalf("fillSlideXML failed: %v", err)
	}
	got := string(out)
	if !strings.Contains(got, `<a:solidFill><a:srgbClr val="FFFFFF"/></a:solidFill>`) {
		t.Fatalf("expected explicit white solidFill on dark background run, got: %s", got)
	}
}

func TestBuildImportedTableCell_DarkBackgroundAddsLightTextColor(t *testing.T) {
	raw := []byte(`<p:sld xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"><p:cSld><p:bg><p:bgPr><a:solidFill><a:srgbClr val="102030"/></a:solidFill></p:bgPr></p:bg><a:tc><a:txBody><a:bodyPr/><a:lstStyle/><a:p><a:r><a:t>old</a:t></a:r></a:p></a:txBody><a:tcPr/></a:tc></p:cSld></p:sld>`)
	root, err := documentElement(raw)
	if err != nil {
		t.Fatalf("parse xml: %v", err)
	}
	tcs := root.findAll("tc")
	if len(tcs) != 1 {
		t.Fatalf("expected 1 tc, got %d", len(tcs))
	}
	cell := buildImportedTableCell(raw, tcs[0], "a:", "数据行")
	if !strings.Contains(cell, `<a:solidFill><a:srgbClr val="FFFFFF"/></a:solidFill>`) {
		t.Fatalf("expected white solidFill for dark-background table cell, got: %s", cell)
	}
}

func TestPlanImportedSlides_TOCFallsBackToContentTitlesAndSkipsEmptyTOC(t *testing.T) {
	slots := ImportedSlotMap{
		Slides: []ImportedSlideSlot{
			{Index: 0, Role: "cover", Clone: "once"},
			{Index: 1, Role: "toc", Clone: "once"},
			{Index: 2, Role: "content", Clone: "per_content"},
		},
	}
	outline := Outline{
		Title: "奇安信公司介绍",
		Slides: []OutlineSlide{
			{Title: "公司概况", Layout: "bullets", Bullets: []string{"要点一"}},
			{Title: "核心产品矩阵", Layout: "bullets", Bullets: []string{"要点二"}},
			{Title: "核心产品矩阵", Layout: "bullets", Bullets: []string{"重复标题应去重"}},
		},
	}
	plans := planImportedSlides(slots, outline)
	var tocPlan *importedPlan
	for i := range plans {
		if plans[i].spec.Role == "toc" {
			tocPlan = &plans[i]
			break
		}
	}
	if tocPlan == nil {
		t.Fatalf("expected toc slide to be emitted with content title fallback")
	}
	if len(tocPlan.values.toc) != 2 || tocPlan.values.toc[0] != "公司概况" || tocPlan.values.toc[1] != "核心产品矩阵" {
		t.Fatalf("unexpected toc fallback entries: %#v", tocPlan.values.toc)
	}

	emptyOutline := Outline{Title: "空大纲"}
	emptyPlans := planImportedSlides(slots, emptyOutline)
	for _, p := range emptyPlans {
		if p.spec.Role == "toc" {
			t.Fatalf("expected empty toc slide to be skipped when no toc entries exist")
		}
	}

	singleSectionOutline := Outline{
		Title: "奇安信五周年",
		Slides: []OutlineSlide{
			{Title: "五年征程", Layout: "section"},
			{Title: "五载荣光", Layout: "bullets", Bullets: []string{"冬奥零事故"}},
			{Title: "研发实力", Layout: "bullets", Bullets: []string{"累计投入120亿"}},
		},
	}
	singleSecPlans := planImportedSlides(slots, singleSectionOutline)
	var singleSecTOC []string
	for _, p := range singleSecPlans {
		if p.spec.Role == "toc" {
			singleSecTOC = p.values.toc
			break
		}
	}
	if len(singleSecTOC) != 3 || singleSecTOC[0] != "五年征程" || singleSecTOC[1] != "五载荣光" || singleSecTOC[2] != "研发实力" {
		t.Fatalf("expected single-section outline to top up TOC from content titles, got %#v", singleSecTOC)
	}
}

func TestLayoutOrMasterHasDarkBackground(t *testing.T) {
	slideRels := []byte(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slideLayout" Target="../slideLayouts/slideLayout1.xml"/></Relationships>`)
	layoutRels := []byte(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slideMaster" Target="../slideMasters/slideMaster1.xml"/></Relationships>`)
	pkgFiles := map[string][]byte{
		"ppt/slideLayouts/slideLayout1.xml":            []byte(`<p:sldLayout xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"><p:cSld/></p:sldLayout>`),
		"ppt/slideLayouts/_rels/slideLayout1.xml.rels": layoutRels,
		"ppt/slideMasters/slideMaster1.xml":            []byte(`<p:sldMaster xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"><p:cSld><p:bg><p:bgPr><a:solidFill><a:srgbClr val="0A192F"/></a:solidFill></p:bgPr></p:bg></p:cSld></p:sldMaster>`),
	}
	if !layoutOrMasterHasDarkBackground(slideRels, pkgFiles) {
		t.Fatalf("expected dark background on slideMaster to be detected via slide -> layout -> master rels")
	}
	// Absolute OOXML Target starting with "/" must also resolve cleanly.
	absRels := []byte(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slideLayout" Target="/ppt/slideLayouts/slideLayout1.xml"/></Relationships>`)
	if !layoutOrMasterHasDarkBackground(absRels, pkgFiles) {
		t.Fatalf("expected leading-slash slideLayout target to resolve cleanly")
	}
}

func TestFillSlideXMLWithBg_LightSlideOrLightCardOverridesDarkMaster(t *testing.T) {
	// Light content slide overriding a dark master must NOT get white text.
	lightSlide := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<p:sld xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main">
  <p:cSld>
    <p:bg><p:bgPr><a:solidFill><a:srgbClr val="FFFFFF"/></a:solidFill></p:bgPr></p:bg>
    <p:spTree>
      <p:sp><p:txBody><a:p><a:r><a:rPr lang="zh-CN"/><a:t>旧标题</a:t></a:r></a:p></p:txBody></p:sp>
    </p:spTree>
  </p:cSld>
</p:sld>`)
	spec := ImportedSlideSlot{
		Index: 0, Role: "content", Clone: "per_content",
		Texts: []ImportedTextSlot{{Shape: 0, Paragraph: 0, Slot: "title", Fill: true}},
	}
	out, err := fillSlideXMLWithBg(lightSlide, spec, fillValues{title: "白底标题"}, true)
	if err != nil {
		t.Fatalf("fillSlideXMLWithBg failed: %v", err)
	}
	if strings.Contains(string(out), `srgbClr val="FFFFFF"`) && strings.Contains(string(out), `<a:rPr lang="zh-CN"><a:solidFill><a:srgbClr val="FFFFFF"/>`) {
		t.Fatalf("light slide overriding dark master must not inject white text, got: %s", string(out))
	}

	// White card shape on a dark slide must NOT get white text.
	darkSlideLightCard := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<p:sld xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main">
  <p:cSld>
    <p:bg><p:bgPr><a:solidFill><a:srgbClr val="0B1D3A"/></a:solidFill></p:bgPr></p:bg>
    <p:spTree>
      <p:sp>
        <p:spPr><a:solidFill><a:srgbClr val="F8FAFC"/></a:solidFill></p:spPr>
        <p:txBody><a:p><a:r><a:rPr lang="zh-CN"/><a:t>卡片旧字</a:t></a:r></a:p></p:txBody>
      </p:sp>
    </p:spTree>
  </p:cSld>
</p:sld>`)
	outCard, err := fillSlideXMLWithBg(darkSlideLightCard, spec, fillValues{title: "白卡片文字"}, true)
	if err != nil {
		t.Fatalf("fillSlideXMLWithBg card failed: %v", err)
	}
	if strings.Contains(string(outCard), `<a:rPr lang="zh-CN"><a:solidFill><a:srgbClr val="FFFFFF"/>`) {
		t.Fatalf("light-filled card on dark slide must not inject white text, got: %s", string(outCard))
	}
}

func TestTableCellNeedsLightText_IgnoresDarkBordersOnLightCell(t *testing.T) {
	tcPr := `<a:tcPr xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"><a:lnL w="12700"><a:solidFill><a:srgbClr val="111111"/></a:solidFill></a:lnL><a:solidFill><a:srgbClr val="FFFFFF"/></a:solidFill></a:tcPr>`
	if tableCellNeedsLightText(tcPr, true) {
		t.Fatalf("white table cell with dark border must not be treated as dark cell")
	}
	tcPrBorderOnly := `<a:tcPr xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"><a:lnL w="12700"><a:solidFill><a:srgbClr val="111111"/></a:solidFill></a:lnL></a:tcPr>`
	if tableCellNeedsLightText(tcPrBorderOnly, false) {
		t.Fatalf("transparent table cell on light slide with dark border must not be treated as dark cell")
	}
}

func TestEnsureDarkBgRunContrastEdit_PlacesSolidFillAfterLine(t *testing.T) {
	raw := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<p:sld xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main">
  <p:cSld>
    <p:bg><p:bgPr><a:solidFill><a:srgbClr val="0B1D3A"/></a:solidFill></p:bgPr></p:bg>
    <p:spTree>
      <p:sp><p:txBody><a:p><a:r><a:rPr lang="zh-CN"><a:ln w="6350"/><a:latin typeface="Arial"/></a:rPr><a:t>旧标题</a:t></a:r></a:p></p:txBody></p:sp>
    </p:spTree>
  </p:cSld>
</p:sld>`)
	spec := ImportedSlideSlot{
		Index: 0, Role: "content", Clone: "per_content",
		Texts: []ImportedTextSlot{{Shape: 0, Paragraph: 0, Slot: "title", Fill: true}},
	}
	out, err := fillSlideXML(raw, spec, fillValues{title: "描边标题"})
	if err != nil {
		t.Fatalf("fillSlideXML failed: %v", err)
	}
	got := string(out)
	want := `<a:ln w="6350"/><a:solidFill><a:srgbClr val="FFFFFF"/></a:solidFill><a:latin typeface="Arial"/>`
	if !strings.Contains(got, want) {
		t.Fatalf("expected solidFill after a:ln and before a:latin, got: %s", got)
	}
}

func TestFillSlideXML_DuplicateSlotDoesNotEmitDuplicateSolidFill(t *testing.T) {
	raw := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<p:sld xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main">
  <p:cSld>
    <p:bg><p:bgPr><a:solidFill><a:srgbClr val="0B1D3A"/></a:solidFill></p:bgPr></p:bg>
    <p:spTree>
      <p:sp><p:txBody><a:p><a:r><a:rPr lang="zh-CN"><a:latin typeface="Arial"/></a:rPr><a:t>旧标题</a:t></a:r></a:p></p:txBody></p:sp>
    </p:spTree>
  </p:cSld>
</p:sld>`)
	spec := ImportedSlideSlot{
		Index: 0, Role: "content", Clone: "per_content",
		Texts: []ImportedTextSlot{
			{Shape: 0, Paragraph: 0, Slot: "title", Fill: true},
			{Shape: 0, Paragraph: 0, Slot: "title", Fill: true},
		},
	}
	out, err := fillSlideXML(raw, spec, fillValues{title: "去重标题"})
	if err != nil {
		t.Fatalf("fillSlideXML failed: %v", err)
	}
	got := string(out)
	if strings.Count(got, `<a:solidFill><a:srgbClr val="FFFFFF"/></a:solidFill>`) != 1 {
		t.Fatalf("expected exactly one injected solidFill for duplicate slot, got: %s", got)
	}
}

func TestRepeatedChromeSkipsPlaceholderPrompts(t *testing.T) {
	digest := ImportDigest{
		Slides: make([]ImportDigestSlide, 5),
	}
	for i := range digest.Slides {
		digest.Slides[i] = ImportDigestSlide{
			Index: i,
			Shapes: []ImportDigestShape{
				{Index: 0, Paragraphs: []string{"请在这里输入标题"}},
				{Index: 1, Paragraphs: []string{"文字内容请在这里输入"}},
				{Index: 2, Paragraphs: []string{"© 2026 奇安信科技集团"}},
				{Index: 3, Placeholder: "title", Paragraphs: []string{"汇报页面标题"}},
			},
		}
	}
	markRepeatedChromeShapes(&digest)
	for i, slide := range digest.Slides {
		if slide.Shapes[0].RepeatedChrome {
			t.Fatalf("slide %d title placeholder prompt must not be flagged RepeatedChrome", i)
		}
		if slide.Shapes[1].RepeatedChrome {
			t.Fatalf("slide %d body placeholder prompt must not be flagged RepeatedChrome", i)
		}
		if !slide.Shapes[2].RepeatedChrome {
			t.Fatalf("slide %d repeated copyright footer should be flagged RepeatedChrome", i)
		}
		if slide.Shapes[3].RepeatedChrome {
			t.Fatalf("slide %d content title placeholder must not be flagged RepeatedChrome", i)
		}
	}
}

func TestPickContentSlotPrefersTitledAndRotatesTies(t *testing.T) {
	bodyOnly := ImportedSlideSlot{
		Index: 4, Role: "content", Clone: "per_content",
		Texts: []ImportedTextSlot{{Shape: 0, Paragraph: 0, Slot: "body", Fill: true}},
	}
	titledA := ImportedSlideSlot{
		Index: 5, Role: "content", Clone: "per_content",
		Texts: []ImportedTextSlot{
			{Shape: 0, Paragraph: 0, Slot: "title", Fill: true},
			{Shape: 1, Paragraph: 0, Slot: "body", Fill: true},
		},
	}
	titledB := ImportedSlideSlot{
		Index: 6, Role: "content", Clone: "per_content",
		Texts: []ImportedTextSlot{
			{Shape: 0, Paragraph: 0, Slot: "title", Fill: true},
			{Shape: 1, Paragraph: 0, Slot: "body", Fill: true},
		},
	}
	page := outlinePage{title: "五年里程碑", bullets: []string{"2020 科创板上市"}}
	// Body-only slide at index 0 must not beat titled slide.
	for ord := 0; ord < 4; ord++ {
		got := pickContentSlot([]ImportedSlideSlot{bodyOnly, titledA}, page, ord)
		if got.Index != 5 {
			t.Fatalf("ordinal %d: expected titled content slide 5, got %d", ord, got.Index)
		}
	}
	// Equal-scoring titled slides should rotate by ordinal.
	got0 := pickContentSlot([]ImportedSlideSlot{titledA, titledB}, page, 0)
	got1 := pickContentSlot([]ImportedSlideSlot{titledA, titledB}, page, 1)
	if got0.Index != 5 || got1.Index != 6 {
		t.Fatalf("expected rotation 5 -> 6, got %d -> %d", got0.Index, got1.Index)
	}
}

func TestFillImportedDeckDarkImageBackgroundContrastAndCoverDark(t *testing.T) {
	var pngBuf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 32, 18))
	for y := 0; y < 18; y++ {
		for x := 0; x < 32; x++ {
			img.Set(x, y, color.RGBA{R: 3, G: 9, B: 31, A: 255})
		}
	}
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}

	tmpDir := t.TempDir()
	masterPath := filepath.Join(tmpDir, "dark_img_master.pptx")
	dstPath := filepath.Join(tmpDir, "out.pptx")

	files := map[string][]byte{
		"[Content_Types].xml": []byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Default Extension="png" ContentType="image/png"/><Override PartName="/ppt/presentation.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.presentation.main+xml"/><Override PartName="/ppt/slides/slide1.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.slide+xml"/></Types>`),
		"ppt/presentation.xml": []byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><p:presentation xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><p:sldIdLst><p:sldId id="256" r:id="rId1"/></p:sldIdLst><p:sldSz cx="12192000" cy="6858000"/></p:presentation>`),
		"ppt/_rels/presentation.xml.rels": []byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/slide1.xml"/></Relationships>`),
		"ppt/slides/slide1.xml": []byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><p:sld xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"><p:cSld><p:spTree><p:sp><p:txBody><a:p><a:r><a:rPr sz="4400"/><a:t>请在这里输入标题</a:t></a:r></a:p></p:txBody></p:sp></p:spTree></p:cSld></p:sld>`),
		"ppt/slides/_rels/slide1.xml.rels": []byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slideLayout" Target="../slideLayouts/slideLayout1.xml"/></Relationships>`),
		"ppt/slideLayouts/slideLayout1.xml": []byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><p:sldLayout xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><p:cSld><p:spTree><p:pic><p:nvPicPr><p:cNvPr id="2" name="bg"/></p:nvPicPr><p:blipFill><a:blip r:embed="rId1"/></p:blipFill><p:spPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="12192000" cy="6858000"/></a:xfrm></p:spPr></p:pic></p:spTree></p:cSld></p:sldLayout>`),
		"ppt/slideLayouts/_rels/slideLayout1.xml.rels": []byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="../media/bg.png"/></Relationships>`),
		"ppt/media/bg.png": pngBuf.Bytes(),
	}
	if err := writeZipFile(masterPath, files); err != nil {
		t.Fatalf("write master zip: %v", err)
	}
	slots := ImportedSlotMap{
		Slides: []ImportedSlideSlot{
			{
				Index: 0, Role: "content", Clone: "per_content",
				Texts: []ImportedTextSlot{{Shape: 0, Paragraph: 0, Slot: "title", Fill: true}},
			},
		},
	}
	if !DetectImportedCoverDark(masterPath, slots) {
		t.Fatal("expected DetectImportedCoverDark=true for full-bleed dark image layout background")
	}
	err := FillImportedDeck(dstPath, masterPath, slots, Outline{
		Title: "奇安信五周年",
		Slides: []OutlineSlide{{Title: "深色图片底白字验证"}},
	})
	if err != nil {
		t.Fatalf("FillImportedDeck failed: %v", err)
	}
	rawOut, err := os.ReadFile(dstPath)
	if err != nil {
		t.Fatalf("read out pptx: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(rawOut), int64(len(rawOut)))
	if err != nil {
		t.Fatalf("open out zip: %v", err)
	}
	var slideXML string
	for _, f := range zr.File {
		if f.Name == "ppt/slides/slide1.xml" {
			rc, err := f.Open()
			if err != nil {
				t.Fatalf("open slide1.xml: %v", err)
			}
			var sb bytes.Buffer
			_, _ = sb.ReadFrom(rc)
			_ = rc.Close()
			slideXML = sb.String()
		}
	}
	if !strings.Contains(slideXML, "深色图片底白字验证") {
		t.Fatalf("expected filled title in slide1.xml, got: %s", slideXML)
	}
	if !strings.Contains(slideXML, `<a:solidFill><a:srgbClr val="FFFFFF"/></a:solidFill>`) {
		t.Fatalf("expected white contrast fill injected for dark image background, got: %s", slideXML)
	}
}

func TestXMLBackgroundToneLayerPriorityAndTransparentOverlay(t *testing.T) {
	// 1. Opaque dark full-bleed <p:pic> must override underlying light <p:bg>.
	var darkBuf bytes.Buffer
	darkImg := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			darkImg.Set(x, y, color.RGBA{R: 10, G: 20, B: 45, A: 255})
		}
	}
	_ = png.Encode(&darkBuf, darkImg)

	// 2. Mostly transparent full-bleed overlay (<50% opaque) must be ignored so light <p:bg> wins.
	var overlayBuf bytes.Buffer
	overlayImg := image.NewRGBA(image.Rect(0, 0, 16, 16))
	// Only 1 dark corner pixel; 255 pixels are transparent.
	overlayImg.Set(0, 0, color.RGBA{R: 0, G: 0, B: 0, A: 255})
	_ = png.Encode(&overlayBuf, overlayImg)

	layoutXML := []byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<p:sldLayout xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">
  <p:cSld>
    <p:bg><p:bgPr><a:solidFill><a:schemeClr val="lt1"/></a:solidFill></p:bgPr></p:bg>
    <p:spTree>
      <p:pic><p:nvPicPr><p:cNvPr id="2" name="bg"/></p:nvPicPr><p:blipFill><a:blip r:embed="rId1"/></p:blipFill><p:spPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="12192000" cy="6858000"/></a:xfrm></p:spPr></p:pic>
    </p:spTree>
  </p:cSld>
</p:sldLayout>`)
	rels := []byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="../media/bg.png"/></Relationships>`)
	root, err := documentElement(layoutXML)
	if err != nil {
		t.Fatalf("parse layoutXML: %v", err)
	}

	gotDark := xmlBackgroundTone(root, "ppt/slideLayouts", rels, map[string][]byte{"ppt/media/bg.png": darkBuf.Bytes()}, 12192000, 6858000, map[string]bgTone{})
	if gotDark != bgToneDark {
		t.Fatalf("expected opaque dark <p:pic> to override light <p:bg>, got %v", gotDark)
	}

	gotLight := xmlBackgroundTone(root, "ppt/slideLayouts", rels, map[string][]byte{"ppt/media/bg.png": overlayBuf.Bytes()}, 12192000, 6858000, map[string]bgTone{})
	if gotLight != bgToneLight {
		t.Fatalf("expected transparent full-bleed overlay to fall back to light <p:bg>, got %v", gotLight)
	}

	// 3. Full-bleed dark <p:sp> background rectangle must also override underlying light <p:bg>.
	rectLayoutXML := []byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<p:sldLayout xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main">
  <p:cSld>
    <p:bg><p:bgPr><a:solidFill><a:schemeClr val="lt1"/></a:solidFill></p:bgPr></p:bg>
    <p:spTree>
      <p:sp><p:spPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="12192000" cy="6858000"/></a:xfrm><a:solidFill><a:srgbClr val="06142E"/></a:solidFill></p:spPr></p:sp>
    </p:spTree>
  </p:cSld>
</p:sldLayout>`)
	rectRoot, err := documentElement(rectLayoutXML)
	if err != nil {
		t.Fatalf("parse rectLayoutXML: %v", err)
	}
	if got := xmlBackgroundTone(rectRoot, "ppt/slideLayouts", nil, nil, 12192000, 6858000, nil); got != bgToneDark {
		t.Fatalf("expected full-bleed dark <p:sp> rectangle to override light <p:bg>, got %v", got)
	}

	// 4. Semi-transparent dark <p:sp> tint (alpha < 50%) must not override light <p:bg>.
	tintLayoutXML := []byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<p:sldLayout xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main">
  <p:cSld>
    <p:bg><p:bgPr><a:solidFill><a:schemeClr val="lt1"/></a:solidFill></p:bgPr></p:bg>
    <p:spTree>
      <p:sp><p:spPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="12192000" cy="6858000"/></a:xfrm><a:solidFill><a:srgbClr val="000000"><a:alpha val="15000"/></a:srgbClr></a:solidFill></p:spPr></p:sp>
    </p:spTree>
  </p:cSld>
</p:sldLayout>`)
	tintRoot, err := documentElement(tintLayoutXML)
	if err != nil {
		t.Fatalf("parse tintLayoutXML: %v", err)
	}
	if got := xmlBackgroundTone(tintRoot, "ppt/slideLayouts", nil, nil, 12192000, 6858000, nil); got != bgToneLight {
		t.Fatalf("expected semi-transparent dark <p:sp> tint to fall back to light <p:bg>, got %v", got)
	}
}
