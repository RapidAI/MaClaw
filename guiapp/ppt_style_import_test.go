package guiapp

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/pptx"
)

func TestImportPPTStyleSavesTheTemplateAndKeepsItAcrossGenerate(t *testing.T) {
	prev := completePPTImportModel
	t.Cleanup(func() {
		completePPTImportModel = prev
		_ = pptx.SetCustomStyles(nil)
		_ = pptx.SetImportedDecks(nil)
	})
	completePPTImportModel = func(a *App, digest string) (string, error) {
		if !strings.Contains(digest, "标题") {
			t.Fatalf("digest = %s", digest)
		}
		return `{"label":"clean","summary":"适合发布的导入模板","keywords":["的"],"slots":{"slides":[{"index":0,"role":"content","clone":"per_content","texts":[{"shape":0,"paragraph":0,"fill":true,"slot":"title"}]}]}}`, nil
	}
	app := &App{testHomeDir: t.TempDir()}
	orig := filepath.Join(t.TempDir(), "清洁汇报.pptx")
	writeMinimalImportPPTX(t, orig)
	card, err := app.ImportPPTStyle(orig, "zh-Hans")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(orig); err != nil {
		t.Fatal(err)
	}
	if card.ID == "clean" || card.ID == "" || strings.Contains(card.ID, "清洁") {
		t.Fatalf("id = %q", card.ID)
	}
	if len(card.Keywords) != 1 || card.Keywords[0] != "clean" {
		t.Fatalf("keywords = %#v", card.Keywords)
	}
	saved := filepath.Join(app.GetDataDir(), "ppt_style_sources", card.ID+".pptx")
	if _, err := os.Stat(saved); err != nil {
		t.Fatal(err)
	}
	file, err := readPPTStyleFile(app.pptStylePath())
	if err != nil {
		t.Fatal(err)
	}
	if file.Imports[card.ID].SourceFile != "ppt_style_sources/"+card.ID+".pptx" || file.Imports[card.ID].SourceName != "清洁汇报.pptx" {
		t.Fatalf("imports = %+v", file.Imports)
	}
	if _, err := app.storeGeneratedPPTStyle(nebulaStyle("polaris", "极光")); err != nil {
		t.Fatal(err)
	}
	file, err = readPPTStyleFile(app.pptStylePath())
	if err != nil || file.Imports[card.ID].SlideCount != 1 {
		t.Fatalf("generate erased imports: %+v %v", file.Imports, err)
	}
	// The revision guards the on-disk thumbnail cache: bump it whenever the
	// renderer changes what a thumbnail looks like, or stale previews keep
	// being served from disk.
	if pptStylePreviewRevision != "14" {
		t.Fatalf("revision = %s", pptStylePreviewRevision)
	}
}

func TestImportPPTStyleLeavesNothingWhenTheModelOrSlotsFail(t *testing.T) {
	prev := completePPTImportModel
	t.Cleanup(func() {
		completePPTImportModel = prev
		_ = pptx.SetCustomStyles(nil)
		_ = pptx.SetImportedDecks(nil)
	})
	app := &App{testHomeDir: t.TempDir()}
	orig := filepath.Join(t.TempDir(), "deck.pptx")
	writeMinimalImportPPTX(t, orig)
	completePPTImportModel = func(a *App, digest string) (string, error) {
		return "", pptImportTestErr("model down")
	}
	if _, err := app.ImportPPTStyle(orig, "zh-Hans"); err == nil {
		t.Fatal("model failure should not save a card")
	}
	assertNoImportLeft(t, app)
	completePPTImportModel = func(a *App, digest string) (string, error) {
		return `{"label":"发布模板","summary":"适合发布的导入模板","keywords":["发布"],"slots":{"slides":[{"index":4,"role":"content","clone":"per_content","texts":[{"shape":0,"paragraph":0,"fill":true,"slot":"title"}]}]}}`, nil
	}
	if _, err := app.ImportPPTStyle(orig, "zh-Hans"); err == nil {
		t.Fatal("illegal slots should not save a card")
	}
	assertNoImportLeft(t, app)
	if _, err := app.ImportPPTStyle(orig+".pptm", "zh-Hans"); err == nil || !strings.Contains(err.Error(), ".pptx") {
		t.Fatalf("pptm = %v", err)
	}
	if (&App{}).SelectPPTStyleImportFile() != "" {
		t.Fatal("nil context should not open a dialog")
	}
}

func TestDeletePPTStyleRemovesOnlySourcesInsideTheStyleDir(t *testing.T) {
	t.Cleanup(func() {
		_ = pptx.SetCustomStyles(nil)
		_ = pptx.SetImportedDecks(nil)
	})
	app := &App{testHomeDir: t.TempDir()}
	style := nebulaStyle("tsc", "导入")
	dir := filepath.Join(app.GetDataDir(), "ppt_style_sources")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(dir, "tsc.pptx")
	if err := os.WriteFile(inside, []byte("pptx"), 0o644); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "secret.pptx")
	if err := os.WriteFile(outside, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	other := nebulaStyle("other", "另一套")
	otherFile := filepath.Join(dir, "other.pptx")
	if err := os.WriteFile(otherFile, []byte("stay"), 0o644); err != nil {
		t.Fatal(err)
	}
	file := pptStyleFile{
		Styles: []pptx.CustomStyle{style, other},
		Imports: map[string]pptStyleImport{
			"tsc":   {SourceFile: "ppt_style_sources/tsc.pptx", SlideCount: 1, Slots: oneContentSlot()},
			"other": {SourceFile: "ppt_style_sources/other.pptx", SlideCount: 1, Slots: oneContentSlot()},
		},
	}
	if err := writePPTStyleFile(app.pptStylePath(), file); err != nil {
		t.Fatal(err)
	}
	if err := app.reloadPPTStyles(); err != nil {
		t.Fatal(err)
	}
	if err := app.DeletePPTStyle("tsc"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(inside); !os.IsNotExist(err) {
		t.Fatal("deleted import source should be gone")
	}
	if _, err := os.Stat(otherFile); err != nil {
		t.Fatal(err)
	}
	kept, err := readPPTStyleFile(app.pptStylePath())
	if err != nil || kept.Imports["other"].SourceFile == "" || kept.Imports["tsc"].SourceFile != "" {
		t.Fatalf("imports = %+v %v", kept.Imports, err)
	}
	escaped := pptStyleFile{
		Styles: []pptx.CustomStyle{other},
		Imports: map[string]pptStyleImport{
			"other": {SourceFile: "../secret.pptx", SlideCount: 1, Slots: oneContentSlot()},
		},
	}
	if err := writePPTStyleFile(app.pptStylePath(), escaped); err != nil {
		t.Fatal(err)
	}
	if err := app.DeletePPTStyle("other"); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(outside)
	if err != nil || string(body) != "keep" {
		t.Fatalf("outside file = %q %v", body, err)
	}
}

func TestImportedPreviewDoesNotFallBackToAMotifCover(t *testing.T) {
	t.Cleanup(func() {
		_ = pptx.SetCustomStyles(nil)
		_ = pptx.SetImportedDecks(nil)
	})
	app := &App{testHomeDir: t.TempDir()}
	style := nebulaStyle("tsc", "导入")
	if err := pptx.SetCustomStyles([]pptx.CustomStyle{style}); err != nil {
		t.Fatal(err)
	}
	master := filepath.Join(t.TempDir(), "broken.pptx")
	if err := os.WriteFile(master, []byte("not a pptx"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := pptx.SetImportedDecks([]pptx.ImportedDeck{{ID: "tsc", MasterPath: master, Slots: oneContentSlot()}}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.ensurePPTStylePreview("tsc", "zh-Hans"); err == nil {
		t.Fatal("a broken imported deck must not paint a motif cover")
	}
}

func TestPPTExpertNamesImportedTemplates(t *testing.T) {
	prompt := builtinPPTXMakerPrompt()
	if strings.Contains(prompt, "内置十二套") || !strings.Contains(prompt, "内置二十二套") {
		t.Fatal("expert prompt still says twelve built-in styles")
	}
	if !strings.Contains(prompt, "已存文件") {
		t.Fatal("expert prompt does not say imported templates are filled from the stored file")
	}
	def := attachLivePPTStyles(builtinExpertByID("builtin-pptx-maker"))
	if def == nil || !strings.Contains(def.SystemPrompt, "导入模板的 id 由已存文件填字") {
		t.Fatal("live style list does not mention imported templates")
	}
	props := semanticTrustedOfficeWriteInvocationSchema()["properties"].(map[string]interface{})
	theme := props["theme"].(map[string]interface{})
	if !strings.Contains(theme["description"].(string), "导入模板的 id 由已存文件填字") {
		t.Fatal("office schema does not mention imported templates")
	}
}

func TestPPTImportPromptSplitsSampleBodyParagraphs(t *testing.T) {
	if !strings.Contains(pptImportSystemPrompt, "每一段都标 slot=body，template 留空") {
		t.Fatal("import prompt does not split sample body paragraphs")
	}
	if !strings.Contains(pptImportSystemPrompt, "01.{toc_item}") {
		t.Fatal("import prompt does not keep the toc number in the template")
	}
	if !strings.Contains(pptImportSystemPrompt, "只输出 fill 为 true 的项") {
		t.Fatal("import prompt does not request compact fill-only output")
	}
}

func TestBuildPPTImportModelDigestTrimsAndKeepsIndices(t *testing.T) {
	long := strings.Repeat("长", pptImportPromptTextRunes+40)
	digest := pptx.ImportDigest{
		SlideWidthEMU:  12192000,
		SlideHeightEMU: 6858000,
		Slides: []pptx.ImportDigestSlide{{
			Index: 0,
			Shapes: []pptx.ImportDigestShape{
				{Index: 0, StockPlaceholder: true, Paragraphs: []string{"单击此处编辑"}},
				{Index: 1, Paragraphs: []string{long}, FontPt: 24, X: 10, Y: 20, W: 80, H: 15},
			},
		}},
	}
	model := buildPPTImportModelDigest(digest)
	if len(model.Slides) != 1 || len(model.Slides[0].Shapes) != 1 {
		t.Fatalf("model shapes = %+v", model.Slides)
	}
	got := model.Slides[0].Shapes[0]
	if got.Index != 1 || got.FontPt != 24 || got.X != 10 {
		t.Fatalf("shape metadata lost: %+v", got)
	}
	if len([]rune(got.Paragraphs[0])) != pptImportPromptTextRunes {
		t.Fatalf("paragraph runes = %d, want %d", len([]rune(got.Paragraphs[0])), pptImportPromptTextRunes)
	}
}

func TestNormalizePPTImportSlotsRepairsAndGuards(t *testing.T) {
	digest := pptx.ImportDigest{
		Slides: []pptx.ImportDigestSlide{{
			Index: 0,
			Shapes: []pptx.ImportDigestShape{
				{Index: 0, Paragraphs: []string{"主标题"}},
				{Index: 1, Paragraphs: []string{"正文段落"}},
			},
			Pictures: []pptx.ImportDigestPicture{
				{Index: 0, Media: "logo.png", Class: "logo"},
				{Index: 1, Media: "hero.jpg", Class: "hero"},
			},
		}},
	}
	raw := pptx.ImportedSlotMap{
		Slides: []pptx.ImportedSlideSlot{{
			Index:      0,
			Role:       "content",
			Clone:      "once", // wrong clone, should repair to per_content
			Background: "missing.png",
			Texts: []pptx.ImportedTextSlot{
				{Shape: 0, Paragraph: 0, Fill: true, Slot: "heading", Sample: "should clear"},
				{Shape: 0, Paragraph: 0, Fill: true, Slot: "title"}, // duplicate (shape, paragraph) must drop
				{Shape: 1, Paragraph: 0, Fill: true, Slot: "content"},
				{Shape: 1, Paragraph: 0, Fill: false, Slot: "body"},
			},
			Pictures: []pptx.ImportedPictureSlot{
				{Picture: 0, Fill: true}, // logo must be dropped
				{Picture: 1, Fill: true}, // hero kept
			},
		}},
	}
	got := normalizePPTImportSlots(raw, digest)
	if err := pptx.ValidateImportedSlotMap(got, digest); err != nil {
		t.Fatalf("normalized slots failed validation: %v", err)
	}
	slide := got.Slides[0]
	if slide.Clone != "per_content" || slide.Background != "" {
		t.Fatalf("slide = %+v", slide)
	}
	if len(slide.Texts) != 2 || slide.Texts[0].Slot != "title" || slide.Texts[0].Sample != "" || slide.Texts[1].Slot != "body" {
		t.Fatalf("texts = %+v", slide.Texts)
	}
	if len(slide.Pictures) != 1 || slide.Pictures[0].Picture != 1 {
		t.Fatalf("pictures = %+v", slide.Pictures)
	}
}

func assertNoImportLeft(t *testing.T, app *App) {
	t.Helper()
	file, err := readPPTStyleFile(app.pptStylePath())
	if err != nil {
		t.Fatal(err)
	}
	if len(file.Styles) != 0 || len(file.Imports) != 0 {
		t.Fatalf("leftover file %+v", file)
	}
	entries, err := os.ReadDir(filepath.Join(app.GetDataDir(), "ppt_style_sources"))
	if err != nil {
		if os.IsNotExist(err) {
			return
		}
		t.Fatal(err)
	}
	for _, ent := range entries {
		if !strings.HasPrefix(ent.Name(), ".") {
			t.Fatalf("leftover source %s", ent.Name())
		}
	}
}

func oneContentSlot() pptx.ImportedSlotMap {
	return pptx.ImportedSlotMap{Slides: []pptx.ImportedSlideSlot{{
		Index: 0, Role: "content", Clone: "per_content",
		Texts: []pptx.ImportedTextSlot{{Shape: 0, Paragraph: 0, Fill: true, Slot: "title"}},
	}}}
}

func nebulaStyle(id, label string) pptx.CustomStyle {
	return pptx.CustomStyle{
		ID: id, Label: label, Summary: "深空蓝紫的导入模板", Keywords: []string{"星云主题"}, CoverDark: true,
		Colors: pptx.StyleColors{
			Paper: "F4F2FA", Ink: "1A1630", Navy: "16122B", Navy2: "2A2348",
			Accent: "7C5CFF", Gold: "E7C36A", White: "FFFFFF", Mute: "6E6880",
			Slate: "3C3658", Card: "FFFFFF", OnDark: "F6F3FF", OnDarkMute: "D5CCF0",
		},
	}
}

type pptImportTestErr string

func (e pptImportTestErr) Error() string { return string(e) }

func writeMinimalImportPPTX(t *testing.T, path string) {
	t.Helper()
	files := map[string]string{
		"[Content_Types].xml":             `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/><Override PartName="/ppt/presentation.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.presentation.main+xml"/><Override PartName="/ppt/slides/slide1.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.slide+xml"/></Types>`,
		"_rels/.rels":                     `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="ppt/presentation.xml"/></Relationships>`,
		"ppt/presentation.xml":            `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><p:presentation xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"><p:sldIdLst><p:sldId id="256" r:id="rId2"/></p:sldIdLst><p:sldSz cx="12192000" cy="6858000"/></p:presentation>`,
		"ppt/_rels/presentation.xml.rels": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/slide1.xml"/></Relationships>`,
		"ppt/slides/slide1.xml":           `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><p:sld xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"><p:cSld><p:spTree><p:sp><p:nvSpPr><p:cNvPr id="2" name="T"/><p:cNvSpPr/><p:nvPr/></p:nvSpPr><p:spPr/><p:txBody><a:bodyPr/><a:p><a:r><a:t>标题</a:t></a:r></a:p></p:txBody></p:sp></p:spTree></p:cSld></p:sld>`,
	}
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
		if _, err := w.Write([]byte(body)); err != nil {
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
