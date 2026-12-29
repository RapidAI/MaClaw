package guiapp

import (
	"archive/zip"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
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

func TestBuildPPTImportModelDigestSamplesLargeFinishedDeckAndOmitsChrome(t *testing.T) {
	slides := make([]pptx.ImportDigestSlide, 0, 30)
	for i := 0; i < 30; i++ {
		s := pptx.ImportDigestSlide{
			Index:      i,
			Background: "bg_main.jpeg",
			Shapes: []pptx.ImportDigestShape{
				{Index: 0, Paragraphs: []string{"页面标题"}},
				{Index: 1, RepeatedChrome: true, Paragraphs: []string{"© 2026 公司版权所有"}},
			},
		}
		if i == 10 {
			s.Tables = []pptx.ImportDigestTable{{Index: 0, Rows: 3, Cols: 3}}
		}
		if i == 18 {
			s.Charts = []pptx.ImportDigestChart{{Index: 0, ChartType: "bar"}}
		}
		slides = append(slides, s)
	}
	got := buildPPTImportModelDigest(pptx.ImportDigest{Slides: slides})
	if len(got.Slides) != pptImportMaxModelSlides {
		t.Fatalf("expected %d representative slides, got %d", pptImportMaxModelSlides, len(got.Slides))
	}
	if got.Slides[0].Index != 0 || got.Slides[len(got.Slides)-1].Index != 29 {
		t.Fatalf("cover/closing must be preserved: first=%d last=%d", got.Slides[0].Index, got.Slides[len(got.Slides)-1].Index)
	}
	hasTable, hasChart := false, false
	for _, s := range got.Slides {
		if s.Index == 10 {
			hasTable = true
		}
		if s.Index == 18 {
			hasChart = true
		}
		for _, sh := range s.Shapes {
			if sh.RepeatedChrome {
				t.Fatalf("repeated chrome leaked into model digest on slide %d", s.Index)
			}
		}
	}
	if !hasTable || !hasChart {
		t.Fatalf("representative sampling missed table/chart slides: table=%v chart=%v", hasTable, hasChart)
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
			Pictures: []pptx.ImportDigestPicture{
				{Index: 0, Media: "logo.png", Class: "logo"},
				{Index: 1, Media: "icon.png", Class: "icon"},
				{Index: 2, Media: "hero.jpg", Class: "hero", AreaPct: 45},
				{Index: 3, Media: "qr.png", Class: "qr"},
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
	if len(model.Slides[0].Pictures) != 1 || model.Slides[0].Pictures[0].Index != 2 {
		t.Fatalf("model pictures = %+v, want only hero index=2", model.Slides[0].Pictures)
	}
}

func TestPreparePPTImportModelGivesAlwaysOnReasoningRoom(t *testing.T) {
	glmCfg, glmTokens := preparePPTImportModel(corelib.MaclawLLMConfig{
		URL:      "https://example.invalid/v1",
		Model:    "vendor/GLM-5.3-Flash",
		Protocol: "openai",
	})
	if glmTokens < 8192 {
		t.Fatalf("glm maxTokens = %d, want >= 8192", glmTokens)
	}
	if glmCfg.ReasoningEffort != "low" {
		t.Fatalf("glm reasoning effort = %q, want low", glmCfg.ReasoningEffort)
	}
	_, stdTokens := preparePPTImportModel(corelib.MaclawLLMConfig{
		URL:      "https://example.invalid/v1",
		Model:    "gpt-4o-mini",
		Protocol: "openai",
	})
	if stdTokens != 4096 {
		t.Fatalf("standard maxTokens = %d, want 4096", stdTokens)
	}
	if pptStyleImportTimeout < 3*time.Minute {
		t.Fatalf("pptStyleImportTimeout = %v, want >= 3m", pptStyleImportTimeout)
	}
	if pptStyleImportHTTPClient.Timeout != 0 {
		t.Fatalf("pptStyleImportHTTPClient.Timeout = %v, want 0 (context-bounded)", pptStyleImportHTTPClient.Timeout)
	}
}

func TestCompletePPTImportStreamModelStreamsOpenAIAndMapsTimeout(t *testing.T) {
	var sawStream bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]interface{}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		sawStream, _ = body["stream"].(bool)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"id\":\"c1\",\"choices\":[{\"delta\":{\"reasoning_content\":\"thinking...\"}}]}\n\n"))
		_, _ = w.Write([]byte("data: {\"id\":\"c1\",\"choices\":[{\"delta\":{\"content\":\"{\\\"label\\\":\\\"演示模板\\\"}\"}}]}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()

	cfg := corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "vendor/GLM-5.3-Flash", Protocol: "openai"}
	msgs := []interface{}{map[string]interface{}{"role": "user", "content": "{}"}}
	text, err := completePPTImportStreamModel(context.Background(), cfg, srv.Client(), msgs, 8192)
	if err != nil {
		t.Fatalf("completePPTImportStreamModel: %v", err)
	}
	if !sawStream {
		t.Fatal("expected stream=true in request body")
	}
	if !strings.Contains(text, "演示模板") {
		t.Fatalf("text = %q, want 演示模板", text)
	}

	timeoutErr := pptImportCallError(context.DeadlineExceeded)
	if timeoutErr == nil || !strings.Contains(timeoutErr.Error(), "识别 PPT 模板超时") {
		t.Fatalf("timeoutErr = %v", timeoutErr)
	}
	cancelErr := pptImportCallError(context.Canceled)
	if cancelErr == nil || !strings.Contains(cancelErr.Error(), "已取消导入") {
		t.Fatalf("cancelErr = %v", cancelErr)
	}
	tr, ok := pptStyleImportHTTPClient.Transport.(*http.Transport)
	if !ok || tr == nil || tr.ResponseHeaderTimeout != 2*time.Minute {
		t.Fatalf("transport = %#v, want ResponseHeaderTimeout=2m", pptStyleImportHTTPClient.Transport)
	}
}

func TestParsePPTImportReplyPrefersVisibleContentOverReasoningDraft(t *testing.T) {
	visible := `{"label":"最终模板","summary":"来自可见回复","keywords":["最终"],"slots":{"slides":[{"index":0,"role":"content","clone":"per_content","texts":[{"shape":0,"paragraph":0,"fill":true,"slot":"title"}]}]}}`
	reasoningDraft := `先试试 {"label":"草稿模板","summary":"来自思考链","keywords":["草稿"],"slots":{"slides":[{"index":99,"role":"content","clone":"per_content","texts":[{"shape":0,"paragraph":0,"fill":true,"slot":"title"}]}]}}`
	label, _, _, slots, err := parsePPTImportReply(visible + styleChannelSplit + reasoningDraft)
	if err != nil {
		t.Fatalf("parsePPTImportReply: %v", err)
	}
	if label != "最终模板" || len(slots.Slides) != 1 || slots.Slides[0].Index != 0 {
		t.Fatalf("got label=%q slides=%+v, want visible channel result", label, slots.Slides)
	}

	// Falls back to reasoning channel only when visible content has no valid JSON.
	fallbackLabel, _, _, fallbackSlots, err := parsePPTImportReply("思考完成" + styleChannelSplit + visible)
	if err != nil {
		t.Fatalf("parsePPTImportReply fallback: %v", err)
	}
	if fallbackLabel != "最终模板" || len(fallbackSlots.Slides) != 1 {
		t.Fatalf("fallback label=%q slides=%+v", fallbackLabel, fallbackSlots.Slides)
	}

	// Trailing commas inside multi-slide JSON are tolerated.
	withTrailingComma := `{"label":"尾逗号模板","summary":"摘要","keywords":["商务",],"slots":{"slides":[{"index":0,"role":"content","clone":"per_content","texts":[{"shape":0,"paragraph":0,"fill":true,"slot":"title",},],},],}}`
	tcLabel, _, _, tcSlots, err := parsePPTImportReply(withTrailingComma)
	if err != nil || tcLabel != "尾逗号模板" || len(tcSlots.Slides) != 1 {
		t.Fatalf("trailing comma parse = %q %+v %v", tcLabel, tcSlots.Slides, err)
	}

	// Truncated JSON reports an incomplete-reply error rather than generic layout failure.
	if _, _, _, _, err := parsePPTImportReply(`{"label":"截断","slots":{"slides":[{"index":0`); err == nil || !strings.Contains(err.Error(), "模型返回不完整") {
		t.Fatalf("cutoff err = %v, want 模型返回不完整", err)
	}
}

func TestNormalizePPTImportSlotsDeduplicatesSingletonsAndUnknownSlots(t *testing.T) {
	digest := pptx.ImportDigest{
		Slides: []pptx.ImportDigestSlide{
			{Index: 0, Shapes: []pptx.ImportDigestShape{{Index: 0, Paragraphs: []string{"封面1"}}}},
			{Index: 1, Shapes: []pptx.ImportDigestShape{{Index: 0, Paragraphs: []string{"封面2"}}}},
		},
	}
	raw := pptx.ImportedSlotMap{
		Slides: []pptx.ImportedSlideSlot{
			{Index: 0, Role: "cover", Clone: "once", Texts: []pptx.ImportedTextSlot{{Shape: 0, Paragraph: 0, Fill: true, Slot: "slide_title"}}},
			{Index: 1, Role: "cover", Clone: "once", Texts: []pptx.ImportedTextSlot{{Shape: 0, Paragraph: 0, Fill: true, Slot: "custom_note"}}},
		},
	}
	got := normalizePPTImportSlots(raw, digest)
	if err := pptx.ValidateImportedSlotMap(got, digest); err != nil {
		t.Fatalf("normalized slots failed validation: %v", err)
	}
	if got.Slides[0].Role != "cover" || got.Slides[0].Texts[0].Slot != "title" {
		t.Fatalf("slide 0 = %+v", got.Slides[0])
	}
	if got.Slides[1].Role != "content" || got.Slides[1].Clone != "per_content" || got.Slides[1].Texts[0].Slot != "body" {
		t.Fatalf("slide 1 = %+v, want demoted content + body slot", got.Slides[1])
	}

	// Single-slide deck tagged as cover is promoted to content so validation succeeds.
	singleDigest := pptx.ImportDigest{
		Slides: []pptx.ImportDigestSlide{{Index: 0, Shapes: []pptx.ImportDigestShape{{Index: 0, Paragraphs: []string{"单页模板"}}}}},
	}
	singleGot := normalizePPTImportSlots(pptx.ImportedSlotMap{
		Slides: []pptx.ImportedSlideSlot{{
			Index: 0, Role: "title", Clone: "once",
			Texts: []pptx.ImportedTextSlot{{Shape: 0, Paragraph: 0, Fill: true, Slot: "title"}},
		}},
	}, singleDigest)
	if err := pptx.ValidateImportedSlotMap(singleGot, singleDigest); err != nil {
		t.Fatalf("single-slide deck failed validation: %v", err)
	}
	if singleGot.Slides[0].Role != "content" || singleGot.Slides[0].Clone != "per_content" {
		t.Fatalf("single slide = %+v, want content/per_content", singleGot.Slides[0])
	}
}

func TestBuildPPTImportModelDigestCollapsesWhitespace(t *testing.T) {
	digest := pptx.ImportDigest{
		Slides: []pptx.ImportDigestSlide{{
			Index: 0,
			Shapes: []pptx.ImportDigestShape{{
				Index:      0,
				Paragraphs: []string{"  第一行\n\t  第二行   第三行  "},
			}},
		}},
	}
	model := buildPPTImportModelDigest(digest)
	if got := model.Slides[0].Shapes[0].Paragraphs[0]; got != "第一行 第二行 第三行" {
		t.Fatalf("paragraph = %q, want collapsed single spaces", got)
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

func TestToolOfficeImportPPTTemplateRegistersDeck(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MACLAW_DATA_DIR", dir)
	app := &App{CurrentLanguage: "zh-Hans"}
	t.Cleanup(func() {
		_ = pptx.SetImportedDecks(nil)
		_ = pptx.SetCustomStyles(nil)
	})
	prev := completePPTImportModel
	completePPTImportModel = func(_ *App, _ string) (string, error) {
		return `{"label":"发布会母版","summary":"科技发布会","keywords":["科技","发布会"],"slots":{"slides":[{"index":0,"role":"content","clone":"per_content","texts":[{"shape":0,"paragraph":0,"fill":true,"slot":"title"}]}]}}`, nil
	}
	t.Cleanup(func() { completePPTImportModel = prev })

	src := filepath.Join(dir, "sample.pptx")
	writeMinimalImportPPTX(t, src)
	h := &IMMessageHandler{app: app}

	missing := h.toolOffice(map[string]interface{}{"action": "import_ppt_template"})
	if !strings.Contains(missing, "file_path") {
		t.Fatalf("expected missing file_path error, got %s", missing)
	}

	raw := h.toolOffice(map[string]interface{}{
		"action":    "import_ppt_template",
		"file_path": src,
	})
	var resp map[string]interface{}
	if err := json.Unmarshal([]byte(raw), &resp); err != nil {
		t.Fatalf("expected JSON result, got %q: %v", raw, err)
	}
	id, _ := resp["id"].(string)
	if id == "" {
		t.Fatalf("expected registered template id in %v", resp)
	}
	if _, ok := pptx.LookupImportedDeck(id); !ok {
		t.Fatalf("imported deck %q not registered in pptx registry", id)
	}
	usage, _ := resp["usage"].(string)
	if !strings.Contains(usage, id) || !strings.Contains(usage, "write_pptx") {
		t.Fatalf("unexpected usage hint: %q", usage)
	}

	// Explicit data.slots path skips the internal import LLM call.
	completePPTImportModel = func(_ *App, _ string) (string, error) {
		return "", pptImportTestErr("should not call model when data.slots is supplied")
	}
	raw2 := h.toolOffice(map[string]interface{}{
		"action":    "import_ppt_template",
		"file_path": src,
		"data": map[string]interface{}{
			"label":    "预览提取模板",
			"summary":  "Agent 预览后注册",
			"keywords": []string{"预览", "模板"},
			"slots": map[string]interface{}{
				"slides": []map[string]interface{}{{
					"index": 0, "role": "content", "clone": "per_content",
					"texts": []map[string]interface{}{{"shape": 0, "paragraph": 0, "fill": true, "slot": "title"}},
				}},
			},
		},
	})
	var resp2 map[string]interface{}
	if err := json.Unmarshal([]byte(raw2), &resp2); err != nil {
		t.Fatalf("expected JSON result for explicit slots, got %q: %v", raw2, err)
	}
	id2, _ := resp2["id"].(string)
	if id2 == "" {
		t.Fatalf("expected registered template id2 in %v", resp2)
	}
	if _, ok := pptx.LookupImportedDeck(id2); !ok {
		t.Fatalf("imported deck %q not registered in pptx registry", id2)
	}
}
