package guiapp

import (
	"bytes"
	"encoding/base64"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/pptx"
)

func TestPptxPreviewLockFoldsWindowsCase(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip()
	}
	unlock := pptxPreviewLock(`D:\Deck\A.pptx`)
	defer unlock()
	acquired := make(chan func(), 1)
	go func() {
		acquired <- pptxPreviewLock(`d:\deck\a.pptx`)
	}()
	select {
	case second := <-acquired:
		second()
		t.Fatal("preview lock split by case")
	case <-time.After(50 * time.Millisecond):
	}
	unlock()
	select {
	case second := <-acquired:
		second()
	case <-time.After(2 * time.Second):
		t.Fatal("preview lock was not released")
	}
}

func TestPptxPreviewEnsureRejectsInvalidInput(t *testing.T) {
	app := &App{}
	if _, err := app.PptxPreviewEnsure(""); err == nil {
		t.Fatal("expected an error for an empty path")
	}
	if _, err := app.PptxPreviewEnsure(filepath.Join(t.TempDir(), "deck.txt")); err == nil {
		t.Fatal("expected an error for a non-pptx extension")
	}
	if _, err := app.PptxPreviewEnsure(filepath.Join(t.TempDir(), "missing.pptx")); err == nil {
		t.Fatal("expected an error for a missing file")
	}
	if _, err := app.PptxPreviewEnsure(t.TempDir()); err == nil {
		t.Fatal("expected an error for a directory")
	}
}

var pngMagic = []byte{0x89, 'P', 'N', 'G'}

// renderTestDeck writes a real 4-slide deck and renders its preview once.
func renderTestDeck(t *testing.T) (deck, outDir string) {
	t.Helper()
	dir := t.TempDir()
	deck = filepath.Join(dir, "deck.pptx")
	outline := pptx.Outline{
		Title: "缓存测试",
		Slides: []pptx.OutlineSlide{
			{Title: "第一页", Bullets: []string{"要点一"}},
			{Title: "第二页", Bullets: []string{"要点二"}},
			{Title: "第三页", Bullets: []string{"要点三"}},
		},
	}
	if err := pptx.WriteFile(deck, outline); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	result, err := pptx.RenderPreview(deck, pptx.PreviewOptions{Width: 640})
	if err != nil {
		t.Fatalf("RenderPreview: %v", err)
	}
	if len(result.Images) != 4 {
		t.Fatalf("expected 4 rendered slides, got %d", len(result.Images))
	}
	return deck, result.OutputDir
}

func TestPptxPreviewEnsureReusesCompleteFreshCache(t *testing.T) {
	deck, outDir := renderTestDeck(t)
	// Prove the cache is served verbatim: corrupt one image but keep its mtime
	// fresh — a re-render would replace the marker.
	marker := filepath.Join(outDir, "slide_001.png")
	if err := os.WriteFile(marker, []byte("CACHED"), 0o644); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := os.Chtimes(marker, now, now); err != nil {
		t.Fatal(err)
	}
	result, err := (&App{}).PptxPreviewEnsure(deck)
	if err != nil {
		t.Fatalf("expected the cached result, got error: %v", err)
	}
	if result.RenderedCount != 4 || result.SlideCount != 4 || len(result.Images) != 4 {
		t.Fatalf("expected 4 cached slides, got %+v", result)
	}
	for _, image := range result.Images {
		if !strings.HasSuffix(image, ".png") {
			t.Fatalf("expected png slides, got %v", result.Images)
		}
	}
	content, err := os.ReadFile(marker)
	if err != nil || string(content) != "CACHED" {
		t.Fatalf("cache was not reused (slide_001 re-rendered): %v", err)
	}
}

func TestPptxPreviewEnsureRendersWhenCacheIsPartial(t *testing.T) {
	deck, outDir := renderTestDeck(t)
	// A partial cache (one slide missing) must not be served as complete.
	if err := os.Remove(filepath.Join(outDir, "slide_003.png")); err != nil {
		t.Fatal(err)
	}
	result, err := (&App{}).PptxPreviewEnsure(deck)
	if err != nil {
		t.Fatalf("expected a re-render, got error: %v", err)
	}
	if len(result.Images) != 4 {
		t.Fatalf("expected 4 slides after re-render, got %d", len(result.Images))
	}
	content, err := os.ReadFile(filepath.Join(outDir, "slide_003.png"))
	if err != nil || !bytes.HasPrefix(content, pngMagic) {
		t.Fatalf("slide_003 was not re-rendered: %v", err)
	}
}

func TestPptxPreviewEnsureGapIsNotFilledByAnExtraFile(t *testing.T) {
	deck, outDir := renderTestDeck(t)
	if err := os.Remove(filepath.Join(outDir, "slide_003.png")); err != nil {
		t.Fatal(err)
	}
	extra := filepath.Join(outDir, "slide_099.png")
	if err := os.WriteFile(extra, []byte("extra"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(extra, old, old); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(outDir, "slide_001.png")
	if err := os.WriteFile(marker, []byte("CACHED"), 0o644); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := os.Chtimes(marker, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := (&App{}).PptxPreviewEnsure(deck); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(filepath.Join(outDir, "slide_003.png"))
	if err != nil || !bytes.HasPrefix(content, pngMagic) {
		t.Fatalf("gap was treated as a complete cache: %v", err)
	}
}

func TestPptxPreviewEnsureIgnoresStaleExtraFile(t *testing.T) {
	deck, outDir := renderTestDeck(t)
	extra := filepath.Join(outDir, "slide_001.jpg")
	if err := os.WriteFile(extra, []byte("old-jpeg"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(extra, old, old); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(outDir, "slide_001.png")
	if err := os.WriteFile(marker, []byte("CACHED"), 0o644); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := os.Chtimes(marker, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := (&App{}).PptxPreviewEnsure(deck); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(marker)
	if err != nil || string(content) != "CACHED" {
		t.Fatalf("stale extra file forced a re-render: %v", err)
	}
}

func TestPptxSlideThumbnailDataURLBoundsTheImage(t *testing.T) {
	_, outDir := renderTestDeck(t)
	slide := filepath.Join(outDir, "slide_001.png")
	dataURL, err := (&App{}).PptxSlideThumbnailDataURL(slide)
	if err != nil {
		t.Fatalf("PptxSlideThumbnailDataURL: %v", err)
	}
	const prefix = "data:image/png;base64,"
	if !strings.HasPrefix(dataURL, prefix) {
		t.Fatalf("expected a png data URL, got %.40s", dataURL)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(dataURL, prefix))
	if err != nil {
		t.Fatalf("decode base64: %v", err)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("decode thumbnail: %v", err)
	}
	if cfg.Width > 320 || cfg.Height > 320 {
		t.Fatalf("thumbnail exceeds 320px bound: %dx%d", cfg.Width, cfg.Height)
	}
	if cfg.Width != 320 {
		t.Fatalf("expected the wide edge to reach the 320px bound, got %dx%d", cfg.Width, cfg.Height)
	}
	if _, err := (&App{}).PptxSlideThumbnailDataURL(filepath.Join(t.TempDir(), "missing.png")); err == nil {
		t.Fatal("expected an error for a missing image")
	}
}

func TestDeckForSlideImageUsesSiblingDeck(t *testing.T) {
	dir := t.TempDir()
	deck := filepath.Join(dir, "demo.pptx")
	if err := os.WriteFile(deck, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	slide := filepath.Join(dir, "demo_preview", "slide_001.png")
	got, ok := deckForSlideImage(slide)
	if !ok || !strings.EqualFold(got, deck) {
		t.Fatalf("deck = %q ok=%v", got, ok)
	}
	if _, ok := deckForSlideImage(filepath.Join(dir, "other", "slide_001.png")); ok {
		t.Fatal("an image outside a deck cache was treated as a slide")
	}
}

func TestPptxPreviewOutputDirLeavesCloudWorkspaceMount(t *testing.T) {
	roots := []string{"cloud-workspaces", "cloud-workspaces-readonly"}
	for _, rootName := range roots {
		root := filepath.Join(t.TempDir(), rootName, "tenant", "cws_live")
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		deck := filepath.Join(root, "deck.pptx")
		if err := os.WriteFile(deck, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		dir := pptxPreviewOutputDir(deck)
		if dir == pptx.DefaultPreviewDir(deck) {
			t.Fatalf("%s preview stayed beside the deck", rootName)
		}
		if cloudWorkspacePreviewMountPath(dir) {
			t.Fatalf("preview dir is inside the mount: %s", dir)
		}
		got, ok := deckForSlideImage(filepath.Join(dir, "slide_001.png"))
		if !ok || !strings.EqualFold(got, deck) {
			t.Fatalf("deck = %q ok=%v", got, ok)
		}
	}
	local := filepath.Join(t.TempDir(), "proj", "deck.pptx")
	if pptxPreviewOutputDir(local) != pptx.DefaultPreviewDir(local) {
		t.Fatal("a local deck left its preview folder")
	}
}

func TestPptxPreviewEnsureDoesNotWriteCloudWorkspaceSlideImages(t *testing.T) {
	source, _ := renderTestDeck(t)
	root := filepath.Join(t.TempDir(), "cloud-workspaces", "tenant", "cws_live")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	deck := filepath.Join(root, "deck.pptx")
	data, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(deck, data, 0o644); err != nil {
		t.Fatal(err)
	}
	result, err := (&App{}).PptxPreviewEnsure(deck)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(result.OutputDir) })
	if _, statErr := os.Stat(pptx.DefaultPreviewDir(deck)); !os.IsNotExist(statErr) {
		t.Fatalf("slide images were written beside the deck: %v", statErr)
	}
	if cloudWorkspacePreviewMountPath(result.OutputDir) || len(result.Images) == 0 {
		t.Fatalf("output = %q images = %d", result.OutputDir, len(result.Images))
	}
	got, ok := deckForSlideImage(result.Images[0])
	if !ok || !strings.EqualFold(got, deck) {
		t.Fatalf("deck = %q ok=%v", got, ok)
	}
}

func TestPptxPreviewEnsureRendersWhenCacheIsStale(t *testing.T) {
	deck, outDir := renderTestDeck(t)
	old := time.Now().Add(-time.Hour)
	for _, name := range []string{"slide_001.png", "slide_002.png", "slide_003.png", "slide_004.png"} {
		p := filepath.Join(outDir, name)
		if err := os.WriteFile(p, []byte("stale"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	result, err := (&App{}).PptxPreviewEnsure(deck)
	if err != nil {
		t.Fatalf("expected a re-render, got error: %v", err)
	}
	if len(result.Images) != 4 {
		t.Fatalf("expected 4 slides after re-render, got %d", len(result.Images))
	}
	content, err := os.ReadFile(filepath.Join(outDir, "slide_001.png"))
	if err != nil || !bytes.HasPrefix(content, pngMagic) {
		t.Fatalf("stale cache was served: %v", err)
	}
}
