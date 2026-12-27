package knowledge

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func makeTestPNGWithAlpha(t *testing.T, w, h int, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func TestSearchLatinORAndIdentifierFallback(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "knowledge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if err := store.SaveSource(ctx, Source{
		ID:     "src-auth",
		Kind:   SourceKindMarkdown,
		URI:    "file://auth-guide.md",
		Title:  "Auth Service Spec",
		Status: StatusParsed,
		Labels: []string{"security", "runbook-ops"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateSourceLabels(ctx, SourceLabelUpdateRequest{
		SourceIDs: []string{"src-auth"},
		AddLabels: []string{"security", "runbook-ops"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveDocumentNode(ctx, DocumentNode{
		ID:       "node-auth",
		SourceID: "src-auth",
		Type:     "paragraph",
		Title:    "Token Refresh",
		Text:     "Configure auth_token rotation every 24 hours in Redis.",
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Multi-word non-CJK query where strict AND misses ("nonexistent" absent)
	// should fall back to relaxed OR FTS and still recall the Redis document.
	orHits, err := store.Search(ctx, SearchOptions{Query: "Redis nonexistentword", ResultTypes: []string{"node"}, Limit: 5})
	if err != nil {
		t.Fatalf("OR fallback search failed: %v", err)
	}
	if len(orHits) == 0 || orHits[0].NodeID != "node-auth" {
		t.Fatalf("expected OR fallback to match node-auth, got %#v", orHits)
	}

	// 2. Underscore identifier substring ("auth" -> "auth_token") via Latin LIKE fallback.
	subHits, err := store.Search(ctx, SearchOptions{Query: "auth_tok", ResultTypes: []string{"node"}, Limit: 5})
	if err != nil {
		t.Fatalf("substring search failed: %v", err)
	}
	if len(subHits) == 0 || subHits[0].NodeID != "node-auth" {
		t.Fatalf("expected substring fallback to match auth_token, got %#v", subHits)
	}

	// 3. Source label search ("runbook-ops").
	labelHits, err := store.Search(ctx, SearchOptions{Query: "runbook-ops", ResultTypes: []string{"node"}, Limit: 5})
	if err != nil {
		t.Fatalf("label search failed: %v", err)
	}
	if len(labelHits) == 0 || labelHits[0].Source.ID != "src-auth" {
		t.Fatalf("expected label fallback to match src-auth, got %#v", labelHits)
	}
}

func TestSearchCJKMultiWordPriorityAndRanking(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "knowledge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if err := store.SaveSource(ctx, Source{
		ID:     "src-cjk",
		Kind:   SourceKindText,
		URI:    "memory://cjk",
		Title:  "运维手册",
		Status: StatusParsed,
	}); err != nil {
		t.Fatal(err)
	}
	// Insert several decoy nodes sharing only generic single characters.
	for i := 0; i < 6; i++ {
		if err := store.SaveDocumentNode(ctx, DocumentNode{
			ID:       "decoy-" + string(rune('a'+i)),
			SourceID: "src-cjk",
			Type:     "paragraph",
			Page:     1,
			Text:     "这是一条普通的系统记录，提到了一些常见的管理流程。",
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.SaveDocumentNode(ctx, DocumentNode{
		ID:       "target-gateway",
		SourceID: "src-cjk",
		Type:     "paragraph",
		Page:     99,
		Text:     "微服务熔断降级策略与灰度发布回滚操作手册，支持 Prometheus 指标告警。",
	}); err != nil {
		t.Fatal(err)
	}

	// Long >12-char CJK + Latin mixed query: multi-char terms + Latin "Prometheus"
	// must NOT be truncated behind single CJK characters.
	hits, err := store.Search(ctx, SearchOptions{
		Query:       "微服务熔断降级策略灰度发布回滚操作以及Prometheus告警",
		ResultTypes: []string{"node"},
		Limit:       3,
	})
	if err != nil {
		t.Fatalf("CJK long query search failed: %v", err)
	}
	if len(hits) == 0 || hits[0].NodeID != "target-gateway" {
		t.Fatalf("expected target-gateway ranked first, got %#v", hits)
	}
}

func TestScanFilesAllowsStandaloneImagesByDefault(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	imgPath := filepath.Join(tmpDir, "architecture.png")
	if err := os.WriteFile(imgPath, makeTestPNGWithAlpha(t, 40, 30, color.RGBA{R: 10, G: 120, B: 220, A: 255}), 0o644); err != nil {
		t.Fatal(err)
	}

	store, err := NewSQLiteStore(filepath.Join(tmpDir, "knowledge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	scan, err := store.ScanFiles(ctx, DirectoryImportRequest{}, []string{imgPath})
	if err != nil {
		t.Fatalf("ScanFiles failed: %v", err)
	}
	if scan.QueuedFiles != 1 || scan.SkippedFiles != 0 {
		t.Fatalf("expected standalone image queued, got queued=%d skipped=%d items=%#v", scan.QueuedFiles, scan.SkippedFiles, scan.Items)
	}
}

func TestResolveImageRefPathPreservesSubdir(t *testing.T) {
	root := t.TempDir()
	subDir := filepath.Join(root, "docs", "guide")
	imgDir := filepath.Join(subDir, "img")
	if err := os.MkdirAll(imgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	expected := filepath.Join(imgDir, "diagram.png")
	if err := os.WriteFile(expected, []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := resolveImageRefPath("img/diagram.png", subDir, root)
	if filepath.Clean(got) != filepath.Clean(expected) {
		t.Fatalf("resolveImageRefPath() = %q, want %q", got, expected)
	}
}

func TestSaveScaledJPEGTransparentPNGUsesWhiteBackgroundAndNoUpscale(t *testing.T) {
	tmpDir := t.TempDir()
	// Fully transparent 20x10 PNG: compositing over white should yield near-white pixels
	// and fitSquare(120, 120) must NOT upscale 20x10 to 120x60.
	raw := makeTestPNGWithAlpha(t, 20, 10, color.RGBA{R: 0, G: 0, B: 0, A: 0})
	srcImg, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	dstPath := filepath.Join(tmpDir, "thumb.jpg")
	if err := saveScaledJPEG(srcImg, dstPath, 120, 120, true); err != nil {
		t.Fatalf("saveScaledJPEG: %v", err)
	}
	f, err := os.Open(dstPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	outImg, err := jpeg.Decode(f)
	if err != nil {
		t.Fatalf("jpeg.Decode: %v", err)
	}
	if outImg.Bounds().Dx() != 20 || outImg.Bounds().Dy() != 10 {
		t.Fatalf("expected no upscale (20x10), got %dx%d", outImg.Bounds().Dx(), outImg.Bounds().Dy())
	}
	r, g, b, _ := outImg.At(10, 5).RGBA()
	if (r>>8) < 240 || (g>>8) < 240 || (b>>8) < 240 {
		t.Fatalf("expected white background for transparent PNG, got rgb=(%d,%d,%d)", r>>8, g>>8, b>>8)
	}
}

func TestSearchImagesExcludesGenericCharAndMatchesLabels(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "knowledge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if err := store.SaveSource(ctx, Source{
		ID:           "img-arch",
		Kind:         SourceKindImage,
		URI:          "file://gateway-arch.png",
		RelativePath: "diagrams/gateway-arch.png",
		Title:        "核心网关架构",
		Status:       StatusParsed,
		Labels:       []string{"architecture", "topology-v2"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateSourceLabels(ctx, SourceLabelUpdateRequest{
		SourceIDs: []string{"img-arch"},
		AddLabels: []string{"architecture", "topology-v2"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveDocumentNode(ctx, DocumentNode{
		ID:       "img-arch-node",
		SourceID: "img-arch",
		Type:     NodeTypeImage,
		Title:    "核心网关架构",
		Text:     "微服务网关流量转发拓扑",
		Metadata: map[string]string{MetaImageAssetID: "img-arch"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveSource(ctx, Source{
		ID:     "img-unrelated",
		Kind:   SourceKindImage,
		URI:    "file://lunch.png",
		Title:  "午餐照片",
		Status: StatusParsed,
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveDocumentNode(ctx, DocumentNode{
		ID:       "img-unrelated-node",
		SourceID: "img-unrelated",
		Type:     NodeTypeImage,
		Title:    "午餐照片",
		Text:     "餐厅配图菜单",
		Metadata: map[string]string{MetaImageAssetID: "img-unrelated"},
	}); err != nil {
		t.Fatal(err)
	}

	// Query "架构图" must rank img-arch first and NOT explode on generic "图".
	hits, err := store.SearchImages(ctx, ImageSearchOptions{SearchOptions: SearchOptions{Query: "架构图", Limit: 5}})
	if err != nil {
		t.Fatalf("SearchImages CJK: %v", err)
	}
	if len(hits) == 0 || hits[0].Source.ID != "img-arch" {
		t.Fatalf("expected img-arch first for 架构图, got %#v", hits)
	}
	for _, h := range hits {
		if h.Source.ID == "img-unrelated" {
			t.Fatalf("generic char '图' should not pull unrelated image %#v", h)
		}
	}

	// Non-CJK label/filename query should work via LIKE fallback even when FTS misses.
	labelHits, err := store.SearchImages(ctx, ImageSearchOptions{SearchOptions: SearchOptions{Query: "topology-v2", Limit: 5}})
	if err != nil {
		t.Fatalf("SearchImages label: %v", err)
	}
	if len(labelHits) == 0 || labelHits[0].Source.ID != "img-arch" {
		t.Fatalf("expected img-arch for label query topology-v2, got %#v", labelHits)
	}
}

func TestExtractAndStripKBImageMarkers(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatal(err)
	}
	marker := FormatKBImageMarker(&SearchResultImageEmbed{
		AssetID: "asset_ok_1",
		DataURL: "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(buf.Bytes()),
	})
	if marker == "" {
		t.Fatal("expected valid marker")
	}
	input := "找到架构图如下：\n\n" + marker + "\n\n[KB_IMAGE:bad|https://evil.example/a.jpg]\n请查看。"
	clean, embeds := ExtractAndStripKBImageMarkers(input)
	if strings.Contains(clean, "[KB_IMAGE:") || strings.Contains(clean, "data:image/jpeg") {
		t.Fatalf("clean text still contains marker/base64: %q", clean)
	}
	if !strings.Contains(clean, "找到架构图如下：") || !strings.Contains(clean, "请查看。") {
		t.Fatalf("clean text lost surrounding prose: %q", clean)
	}
	if len(embeds) != 1 || embeds[0].AssetID != "asset_ok_1" {
		t.Fatalf("expected 1 valid embed, got %#v", embeds)
	}
}
