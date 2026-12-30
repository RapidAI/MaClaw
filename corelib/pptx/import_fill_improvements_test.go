package pptx

import (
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
