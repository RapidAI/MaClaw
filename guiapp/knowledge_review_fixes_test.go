package guiapp

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/knowledge"
)

func makeGuiReviewTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 30, G: 110, B: 210, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func TestKnowledgeGetImagePreviewAndIMSanitization(t *testing.T) {
	homeDir := t.TempDir()
	a := &App{testHomeDir: homeDir}
	store, err := a.openKnowledgeStore()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	assets := store.ImageAssets()
	const assetID = "preview-asset-1"
	if _, err := assets.SaveImageFromBytes(assetID, makeGuiReviewTestPNG(t, 200, 120), ".png"); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveSource(context.Background(), knowledge.Source{
		ID:     assetID,
		Kind:   knowledge.SourceKindImage,
		URI:    "file://arch.png",
		Title:  "Architecture Diagram",
		Status: knowledge.StatusParsed,
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveDocumentNode(context.Background(), knowledge.DocumentNode{
		ID:       "preview-node-1",
		SourceID: assetID,
		Type:     knowledge.NodeTypeImage,
		Title:    "Architecture Diagram",
		Text:     "core architecture overview",
		Metadata: map[string]string{knowledge.MetaImageAssetID: assetID},
	}); err != nil {
		t.Fatal(err)
	}

	preview := a.KnowledgeGetImagePreview(assetID)
	previewURL := preview["preview_data_url"]
	if !strings.HasPrefix(previewURL, "data:image/jpeg;base64,") {
		t.Fatalf("KnowledgeGetImagePreview() = %#v, want jpeg preview_data_url", preview)
	}
	if strings.Contains(previewURL, homeDir) {
		t.Fatalf("KnowledgeGetImagePreview leaked homeDir")
	}

	// Sanitize IM outbound reply containing a [KB_IMAGE:...] marker:
	// strip raw base64 text from resp.Text and promote JPEG into resp.ImageKey.
	thumb := a.KnowledgeGetImageAssetPaths(assetID)["thumb_data_url"]
	marker := knowledge.FormatKBImageMarker(&knowledge.SearchResultImageEmbed{
		AssetID: assetID,
		DataURL: thumb,
	})
	if marker == "" {
		t.Fatal("expected valid KB_IMAGE marker")
	}
	client := &RemoteHubClient{app: a}
	orig := &IMAgentResponse{Text: "这是系统架构图：\n" + marker}
	sanitized := client.sanitizeIMAgentResponseKBImages(orig)
	if strings.Contains(sanitized.Text, "[KB_IMAGE:") || strings.Contains(sanitized.Text, "data:image/jpeg") {
		t.Fatalf("IM reply still contains KB_IMAGE marker: %q", sanitized.Text)
	}
	if !strings.Contains(sanitized.Text, "这是系统架构图") {
		t.Fatalf("IM reply lost prose: %q", sanitized.Text)
	}
	if sanitized.ImageKey == "" {
		t.Fatalf("expected ImageKey promoted from KB_IMAGE marker")
	}
	if _, err := base64.StdEncoding.DecodeString(sanitized.ImageKey); err != nil {
		t.Fatalf("promoted ImageKey is not valid base64: %v", err)
	}
}

func TestCodingSubAgentKnowledgeSaveAndOwnerIsolation(t *testing.T) {
	store, err := knowledge.NewSQLiteStore(filepath.Join(t.TempDir(), "knowledge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	// Seed a desktop-owned private note that an external group session must NOT see.
	if _, err := store.SaveText(context.Background(), knowledge.TextSaveRequest{
		Text:        "Desktop secret deployment key alpha-9988",
		Title:       "Desktop Secret",
		OwnerID:     desktopUserID,
		ProjectPath: "/proj/demo",
		SaveScope:   knowledge.SaveScopeProject,
	}); err != nil {
		t.Fatal(err)
	}

	groupCB := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{
			generalKB:         store,
			projectPath:       "/proj/demo",
			permissionOwnerID: "lansenger-group:g1",
		},
	}
	groupRes := groupCB.executeKnowledgeSearch(`{"query":"alpha-9988"}`)
	if strings.Contains(groupRes.Text, "Desktop Secret") || strings.Contains(groupRes.Text, "Desktop secret deployment key") || !strings.Contains(groupRes.Text, "未找到") {
		t.Fatalf("non-desktop coding session leaked desktop knowledge: %q", groupRes.Text)
	}

	// Desktop coding agent saves a project spec via knowledge_save and immediately recalls it.
	desktopCB := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{
			generalKB:         store,
			projectPath:       "/proj/demo",
			permissionOwnerID: desktopUserID,
		},
	}
	saveRes := desktopCB.executeKnowledgeSave(`{"title":"API Contract","text":"Endpoint /v2/orders requires idempotency-key header.","labels":["api","orders"]}`)
	if saveRes.Outcome != codingToolOutcomeSuccess || !strings.Contains(saveRes.Text, "API Contract") {
		t.Fatalf("knowledge_save failed: %#v", saveRes)
	}
	searchRes := desktopCB.executeKnowledgeSearch(`{"query":"idempotency-key","labels":["api"]}`)
	if searchRes.Outcome != codingToolOutcomeSuccess || !strings.Contains(searchRes.Text, "idempotency-key") {
		t.Fatalf("knowledge_search missed saved contract: %#v", searchRes)
	}
}

func TestBubaoKnowledgeSearchImageGetImportAndTopLevelUpdate(t *testing.T) {
	homeDir := t.TempDir()
	a := &App{testHomeDir: homeDir}

	// 1. knowledge.save defaults to personal scope and supports top-level Kind.
	saved, err := a.BubaoDataWrite(BubaoDataWriteRequest{
		Action:  "knowledge.save",
		Name:    "发布规范",
		Content: "生产发布必须在灰度观察 15 分钟后再全量切流。",
		Tags:    []string{"release"},
		Kind:    knowledge.SourceKindText,
	})
	if err != nil || !saved.OK {
		t.Fatalf("knowledge.save failed: res=%#v err=%v", saved, err)
	}
	sourceID, _ := saved.Changed["id"].(string)
	if sourceID == "" {
		t.Fatalf("missing source id in save result: %#v", saved.Changed)
	}

	// 2. knowledge.update accepts top-level Name/Description/Tags even with empty Fields.
	updated, err := a.BubaoDataWrite(BubaoDataWriteRequest{
		Action:      "knowledge.update",
		ID:          sourceID,
		Name:        "生产发布规范 v2",
		Description: "发布运维",
		Tags:        []string{"release", "prod"},
	})
	if err != nil || !updated.OK {
		t.Fatalf("knowledge.update with top-level fields failed: res=%#v err=%v", updated, err)
	}

	// 3. knowledge.search recalls the saved entry.
	searchOut, err := a.BubaoDataRead(BubaoDataReadRequest{
		Action: "knowledge.search",
		Query:  "灰度观察",
		Limit:  5,
	})
	if err != nil {
		t.Fatalf("knowledge.search failed: %v", err)
	}
	count, _ := searchOut["count"].(int)
	if count == 0 {
		t.Fatalf("expected knowledge.search hits, got %#v", searchOut)
	}

	// 4. knowledge.get returns source digest and preview nodes.
	getOut, err := a.BubaoDataRead(BubaoDataReadRequest{
		Action: "knowledge.get",
		ID:     sourceID,
	})
	if err != nil {
		t.Fatalf("knowledge.get failed: %v", err)
	}
	if getOut["title"] != "生产发布规范 v2" {
		t.Fatalf("knowledge.get title = %v, want 生产发布规范 v2", getOut["title"])
	}

	// 5. knowledge.import_file imports a standalone PNG image and knowledge.image_search finds it with display marker.
	imgPath := filepath.Join(t.TempDir(), "gateway_topology.png")
	if err := os.WriteFile(imgPath, makeGuiReviewTestPNG(t, 120, 80), 0o644); err != nil {
		t.Fatal(err)
	}
	impRes, err := a.BubaoDataWrite(BubaoDataWriteRequest{
		Action:  "knowledge.import_file",
		Targets: []string{imgPath},
		Tags:    []string{"topology"},
	})
	if err != nil || !impRes.OK {
		t.Fatalf("knowledge.import_file failed: res=%#v err=%v", impRes, err)
	}
	if impRes.Changed["imported"] != 1 {
		t.Fatalf("expected 1 imported image, got %#v", impRes.Changed)
	}
	imgSearchOut, err := a.BubaoDataRead(BubaoDataReadRequest{
		Action: "knowledge.image_search",
		Query:  "gateway_topology",
		Limit:  5,
	})
	if err != nil {
		t.Fatalf("knowledge.image_search failed: %v", err)
	}
	if imgSearchOut["count"] == 0 {
		t.Fatalf("expected image search hit, got %#v", imgSearchOut)
	}
	markers, _ := imgSearchOut["display_markers"].([]string)
	if len(markers) == 0 || !strings.HasPrefix(markers[0], knowledge.KBImageMarkerPrefix) {
		t.Fatalf("expected display_markers from knowledge.image_search, got %#v", imgSearchOut)
	}
}
