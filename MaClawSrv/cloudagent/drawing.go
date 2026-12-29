package cloudagent

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	corebrowser "github.com/RapidAI/CodeClaw/corelib/browser"
	"github.com/RapidAI/CodeClaw/corelib/docgen"
	"github.com/RapidAI/CodeClaw/corelib/remote"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

const (
	// cloudInlineThumbnailMaxBytes bounds inline base64 thumbnails carried on
	// terminal response frames so they stay comfortably inside Hub's 256 KiB cap.
	cloudInlineThumbnailMaxBytes = 120 << 10
)

// cloudVisualizationPrompt returns the shared Mermaid diagram prompt rules
// aligned with local MaClaw GUI (guiapp/im_system_prompt.go & coding_subagent.go).
// Every MaClaw GUI surface renders ```mermaid fences via AssistantMermaidDiagram.
func cloudVisualizationPrompt(coding bool, userText string) string {
	if !coding {
		return agent.PromptVisualizationRules
	}
	if cloudTextWantsDiagram(userText) {
		return agent.PromptVisualizationRulesLight
	}
	return ""
}

func cloudTextWantsDiagram(text string) bool {
	folded := strings.ToLower(strings.TrimSpace(text))
	if folded == "" {
		return false
	}
	for _, kw := range []string{
		"流程图", "架构图", "示意图", "思维导图", "时序图", "拓扑图", "结构图", "类图", "状态图", "框图", "画图", "绘图", "图表",
		"flowchart", "sequence diagram", "mermaid", "diagram", "architecture", "chart", "visual", "plot",
	} {
		if strings.Contains(folded, kw) {
			return true
		}
	}
	return false
}

func renderVisualToolDef() map[string]interface{} {
	return fnTool("render_visual", "在云端工作区绘制可视化图表或信息图并生成图片产物（支持 GUI 气泡内联展示与视觉自检）。kind 支持：card（零依赖原生高清 PNG 信息图/柱状图卡片）、svg（矢量图并自动光栅化 PNG 预览）、html（HTML/Canvas/SVG 页面并自动截图 PNG）、mermaid（Mermaid 图表渲染为 PNG）。", map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"kind": map[string]interface{}{
				"type":        "string",
				"enum":        []string{"card", "svg", "html", "mermaid"},
				"description": "绘图类型：card / svg / html / mermaid",
			},
			"path":     map[string]interface{}{"type": "string", "description": "输出文件相对路径（如 charts/summary.png 或 diagram.svg），省略时自动命名"},
			"title":    map[string]interface{}{"type": "string", "description": "图表主标题（card 模式必填）"},
			"subtitle": map[string]interface{}{"type": "string", "description": "副标题或说明（card 模式可选）"},
			"footer":   map[string]interface{}{"type": "string", "description": "底部注释或数据来源（card 模式可选）"},
			"content":  map[string]interface{}{"type": "string", "description": "svg / html / mermaid 源码内容"},
			"metrics": map[string]interface{}{
				"type":        "array",
				"description": "card 模式的关键指标项 [{label, value, note}]",
				"items": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"label": map[string]interface{}{"type": "string"},
						"value": map[string]interface{}{"type": "string"},
						"note":  map[string]interface{}{"type": "string"},
					},
				},
			},
			"bars": map[string]interface{}{
				"type":        "array",
				"description": "card 模式的柱状对比数据 [{label, value, display}]",
				"items": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"label":   map[string]interface{}{"type": "string"},
						"value":   map[string]interface{}{"type": "number"},
						"display": map[string]interface{}{"type": "string"},
					},
				},
			},
		},
		"required": []string{"kind"},
	})
}

type visualCardMetric struct {
	Label string `json:"label"`
	Value string `json:"value"`
	Note  string `json:"note"`
}

type visualCardBar struct {
	Label   string  `json:"label"`
	Value   float64 `json:"value"`
	Display string  `json:"display"`
}

type renderVisualArgs struct {
	Kind     string             `json:"kind"`
	Path     string             `json:"path"`
	Title    string             `json:"title"`
	Subtitle string             `json:"subtitle"`
	Footer   string             `json:"footer"`
	Content  string             `json:"content"`
	Metrics  []visualCardMetric `json:"metrics"`
	Bars     []visualCardBar    `json:"bars"`
}

// execRenderVisual creates visual artifacts inside the workspace jail, captures
// PNG previews for GUI display and vision-model self-check, and registers the
// outputs as produced artifacts for the turn.
func (h *agentHost) execRenderVisual(argsJSON string) (string, []agent.ToolModelImage, bool) {
	var args renderVisualArgs
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return "render_visual 参数无效", nil, true
	}
	kind := strings.ToLower(strings.TrimSpace(args.Kind))
	switch kind {
	case "card", "infographic", "chart":
		return h.execRenderVisualCard(args)
	case "svg":
		return h.execRenderVisualMarkup(args, ".svg", "svg")
	case "html":
		return h.execRenderVisualMarkup(args, ".html", "html")
	case "mermaid":
		return h.execRenderVisualMermaid(args)
	default:
		return "render_visual 不支持的 kind（请使用 card / svg / html / mermaid）", nil, true
	}
}

func (h *agentHost) execRenderVisualCard(args renderVisualArgs) (string, []agent.ToolModelImage, bool) {
	if strings.TrimSpace(args.Title) == "" && len(args.Metrics) == 0 && len(args.Bars) == 0 {
		return "render_visual(card) 缺少 title / metrics / bars 内容", nil, true
	}
	rel := strings.TrimSpace(args.Path)
	if rel == "" {
		rel = fmt.Sprintf("visual-card-%d.png", time.Now().UnixMilli())
	}
	if !strings.HasSuffix(strings.ToLower(rel), ".png") {
		rel += ".png"
	}
	abs, err := resolveInJail(h.root, rel)
	if err != nil {
		return err.Error(), nil, true
	}
	pngBytes, err := renderCloudInfoCardPNG(args)
	if err != nil {
		return "生成信息图失败：" + err.Error(), nil, true
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return err.Error(), nil, true
	}
	_, statErr := os.Stat(abs)
	if err := os.WriteFile(abs, pngBytes, 0o644); err != nil {
		return err.Error(), nil, true
	}
	h.recordProducedWorkspaceFile(abs, os.IsNotExist(statErr))
	b64 := base64.StdEncoding.EncodeToString(pngBytes)
	visualID, _ := h.saveVisualPreview(b64)
	shown := canonicalArtifactRel(h.root, abs)
	if shown == "" {
		shown = rel
	}
	h.lastWrite.visualID = visualID
	h.lastWrite.visualPage = shown
	var modelImages []agent.ToolModelImage
	if h.cfg.SupportsVision && len(pngBytes) <= cloudPreviewVisionMaxBytes {
		modelImages = []agent.ToolModelImage{{
			MIME:    "image/png",
			Base64:  b64,
			Purpose: agent.VisualPreviewImagePurpose,
		}}
	}
	note := fmt.Sprintf("已生成可视化卡片图片 %s（%dx%d PNG，%d 字节）。", shown, 960, 540, len(pngBytes))
	if len(modelImages) > 0 {
		note += "\n" + cloudPreviewSeenNote
	}
	return note, modelImages, false
}

func (h *agentHost) execRenderVisualMarkup(args renderVisualArgs, defaultExt, label string) (string, []agent.ToolModelImage, bool) {
	src := strings.TrimSpace(args.Content)
	if src == "" {
		return fmt.Sprintf("render_visual(%s) 缺少 content", label), nil, true
	}
	rel := strings.TrimSpace(args.Path)
	if rel == "" {
		rel = fmt.Sprintf("visual-%s-%d%s", label, time.Now().UnixMilli(), defaultExt)
	}
	ext := strings.ToLower(filepath.Ext(rel))
	wantPNG := ext == ".png"
	srcRel := rel
	if wantPNG {
		srcRel = strings.TrimSuffix(rel, filepath.Ext(rel)) + defaultExt
	}
	srcAbs, err := resolveInJail(h.root, srcRel)
	if err != nil {
		return err.Error(), nil, true
	}
	if err := os.MkdirAll(filepath.Dir(srcAbs), 0o755); err != nil {
		return err.Error(), nil, true
	}
	_, statErr := os.Stat(srcAbs)
	if err := os.WriteFile(srcAbs, []byte(src), 0o644); err != nil {
		return err.Error(), nil, true
	}
	h.recordProducedWorkspaceFile(srcAbs, os.IsNotExist(statErr))
	shownSrc := canonicalArtifactRel(h.root, srcAbs)
	if shownSrc == "" {
		shownSrc = srcRel
	}
	// Render via headless Chrome (or injected test visualCapture) to PNG so
	// both the GUI bubble and vision models see the rendered raster image.
	pngB64, modelOK, shotErr := h.shootPage(srcAbs)
	if shotErr != nil {
		return fmt.Sprintf("已保存 %s（无头渲染不可用：%s）。", shownSrc, shotErr.Error()), nil, false
	}
	visualID, _ := h.saveVisualPreview(pngB64)
	h.lastWrite.visualID = visualID
	h.lastWrite.visualPage = shownSrc

	pngRel := rel
	if !wantPNG {
		pngRel = strings.TrimSuffix(srcRel, filepath.Ext(srcRel)) + ".png"
	}
	if pngAbs, jerr := resolveInJail(h.root, pngRel); jerr == nil {
		if rawPNG, derr := base64.StdEncoding.DecodeString(pngB64); derr == nil && len(rawPNG) > 0 {
			_, pStatErr := os.Stat(pngAbs)
			if os.WriteFile(pngAbs, rawPNG, 0o644) == nil {
				h.noteFile(pngAbs, os.IsNotExist(pStatErr))
				if shownPNG := canonicalArtifactRel(h.root, pngAbs); shownPNG != "" {
					h.lastWrite.visualPage = shownPNG
					shownSrc = shownPNG
				}
			}
		}
	}
	var modelImages []agent.ToolModelImage
	if modelOK && h.cfg.SupportsVision {
		modelImages = []agent.ToolModelImage{{
			MIME:    "image/png",
			Base64:  pngB64,
			Purpose: agent.VisualPreviewImagePurpose,
		}}
		return fmt.Sprintf("已生成可视化图片 %s。\n%s", shownSrc, cloudPreviewSeenNote), modelImages, false
	}
	return fmt.Sprintf("已生成可视化图片 %s。\n%s", shownSrc, cloudPreviewUnseenNote), nil, false
}

func (h *agentHost) execRenderVisualMermaid(args renderVisualArgs) (string, []agent.ToolModelImage, bool) {
	src := strings.TrimSpace(args.Content)
	if src == "" {
		return "render_visual(mermaid) 缺少 content", nil, true
	}
	rel := strings.TrimSpace(args.Path)
	if rel == "" {
		rel = fmt.Sprintf("mermaid-%d.png", time.Now().UnixMilli())
	}
	if !strings.HasSuffix(strings.ToLower(rel), ".png") {
		rel += ".png"
	}
	pngAbs, err := resolveInJail(h.root, rel)
	if err != nil {
		return err.Error(), nil, true
	}
	pngBytes, rerr := h.rasterizeMermaidPNG(src)
	if rerr != nil || len(pngBytes) == 0 {
		// Fall back cleanly by saving the .mmd source and instructing inline fence.
		mmdRel := strings.TrimSuffix(rel, ".png") + ".mmd"
		if mmdAbs, jerr := resolveInJail(h.root, mmdRel); jerr == nil {
			_ = os.MkdirAll(filepath.Dir(mmdAbs), 0o755)
			_ = os.WriteFile(mmdAbs, []byte(src), 0o644)
			h.noteFile(mmdAbs, true)
		}
		return fmt.Sprintf("Mermaid 离线光栅化暂不可用（%v），已保存源码，请在回复中直接输出 ```mermaid 代码块由客户端实时渲染。", rerr), nil, false
	}
	if err := os.MkdirAll(filepath.Dir(pngAbs), 0o755); err != nil {
		return err.Error(), nil, true
	}
	_, statErr := os.Stat(pngAbs)
	if err := os.WriteFile(pngAbs, pngBytes, 0o644); err != nil {
		return err.Error(), nil, true
	}
	h.recordProducedWorkspaceFile(pngAbs, os.IsNotExist(statErr))
	b64 := base64.StdEncoding.EncodeToString(pngBytes)
	visualID, _ := h.saveVisualPreview(b64)
	shown := canonicalArtifactRel(h.root, pngAbs)
	if shown == "" {
		shown = rel
	}
	h.lastWrite.visualID = visualID
	h.lastWrite.visualPage = shown
	var modelImages []agent.ToolModelImage
	if h.cfg.SupportsVision && len(pngBytes) <= cloudPreviewVisionMaxBytes {
		modelImages = []agent.ToolModelImage{{
			MIME:    "image/png",
			Base64:  b64,
			Purpose: agent.VisualPreviewImagePurpose,
		}}
	}
	return fmt.Sprintf("已将 Mermaid 图表渲染为 %s（%d 字节）。", shown, len(pngBytes)), modelImages, false
}

// rasterizeMermaidPNG renders a Mermaid diagram source to PNG bytes using the
// turn's headless Chrome instance (or visualCapture in tests) and a clean HTML
// wrapper. Returns an error cleanly if Chrome or mermaid runtime is unavailable.
func (h *agentHost) rasterizeMermaidPNG(source string) ([]byte, error) {
	source = strings.TrimSpace(source)
	if source == "" {
		return nil, fmt.Errorf("empty mermaid source")
	}
	tmpDir, err := os.MkdirTemp("", "maclaw-mermaid-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)
	pageHTML := buildCloudMermaidRenderHTML(source)
	indexPath := filepath.Join(tmpDir, "mermaid.html")
	if err := os.WriteFile(indexPath, []byte(pageHTML), 0o644); err != nil {
		return nil, err
	}
	b64, _, err := h.shootPage(indexPath)
	if err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(b64)
}

func buildCloudMermaidRenderHTML(source string) string {
	escaped := html.EscapeString(source)
	return `<!doctype html>
<html>
<head>
<meta charset="utf-8" />
<style>
  html, body { margin: 0; padding: 20px; background: #ffffff; font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", "PingFang SC", "Microsoft YaHei", sans-serif; }
  .mermaid { display: flex; justify-content: center; align-items: center; }
</style>
<script src="https://cdn.jsdelivr.net/npm/mermaid@11/dist/mermaid.min.js"></script>
</head>
<body>
<div class="mermaid">` + escaped + `</div>
<script>
if (window.mermaid) {
  window.mermaid.initialize({ startOnLoad: false, theme: "default", securityLevel: "loose" });
  if (typeof window.mermaid.run === "function") {
    window.mermaid.run({ querySelector: ".mermaid" });
  } else if (typeof window.mermaid.init === "function") {
    window.mermaid.init(undefined, ".mermaid");
  }
}
</script>
</body>
</html>`
}

var (
	cloudMermaidRasterOnce sync.Once
	cloudMermaidCacheMu    sync.Mutex
	cloudMermaidCache      []cloudMermaidCacheEntry
)

type cloudMermaidCacheEntry struct {
	source string
	png    []byte
}

func cloudMermaidCacheGet(source string) ([]byte, bool) {
	cloudMermaidCacheMu.Lock()
	defer cloudMermaidCacheMu.Unlock()
	for i := range cloudMermaidCache {
		if cloudMermaidCache[i].source == source {
			out := make([]byte, len(cloudMermaidCache[i].png))
			copy(out, cloudMermaidCache[i].png)
			return out, true
		}
	}
	return nil, false
}

func cloudMermaidCachePut(source string, pngBytes []byte) {
	if len(pngBytes) == 0 || len(pngBytes) > 4<<20 {
		return
	}
	cp := make([]byte, len(pngBytes))
	copy(cp, pngBytes)
	cloudMermaidCacheMu.Lock()
	defer cloudMermaidCacheMu.Unlock()
	for i := range cloudMermaidCache {
		if cloudMermaidCache[i].source == source {
			cloudMermaidCache[i].png = cp
			return
		}
	}
	cloudMermaidCache = append(cloudMermaidCache, cloudMermaidCacheEntry{source: source, png: cp})
	if len(cloudMermaidCache) > 8 {
		cloudMermaidCache = cloudMermaidCache[len(cloudMermaidCache)-8:]
	}
}

// ensureCloudPDFMermaidRasterizer installs a process-wide headless Chrome
// Mermaid rasterizer for corelib/docgen if no desktop rasterizer is already
// installed, so cloud generate_pdf embeds rendered diagrams into PDFs.
func ensureCloudPDFMermaidRasterizer() {
	cloudMermaidRasterOnce.Do(func() {
		docgen.SetMermaidRasterizer(func(source string) ([]byte, error) {
			source = strings.TrimSpace(source)
			if source == "" {
				return nil, fmt.Errorf("empty mermaid source")
			}
			if cached, ok := cloudMermaidCacheGet(source); ok {
				return cached, nil
			}
			browser, err := corebrowser.StartPrivateHeadless()
			if err != nil {
				return nil, err
			}
			defer browser.Close()
			tmpDir, err := os.MkdirTemp("", "maclaw-pdf-mmd-*")
			if err != nil {
				return nil, err
			}
			defer os.RemoveAll(tmpDir)
			indexPath := filepath.Join(tmpDir, "mermaid.html")
			if err := os.WriteFile(indexPath, []byte(buildCloudMermaidRenderHTML(source)), 0o644); err != nil {
				return nil, err
			}
			entryURL, done, err := startCloudPreviewServer(tmpDir, "mermaid.html")
			if err != nil {
				return nil, err
			}
			defer done()
			rawB64, err := browser.ScreenshotURL(entryURL)
			if err != nil {
				return nil, err
			}
			shrunk, _, err := shrinkCloudPreviewPNG(rawB64, cloudPreviewVisionMaxBytes, serveFileMaxBytes)
			if err != nil {
				return nil, err
			}
			pngBytes, err := base64.StdEncoding.DecodeString(shrunk)
			if err == nil && len(pngBytes) > 0 {
				cloudMermaidCachePut(source, pngBytes)
			}
			return pngBytes, err
		})
	})
}

var (
	cloudCardFontOnce sync.Once
	cloudCardFont     *opentype.Font
)

func loadCloudCardFont() *opentype.Font {
	cloudCardFontOnce.Do(func() {
		raw, err := docgen.SystemCJKFontBytes()
		if err != nil || len(raw) == 0 {
			return
		}
		if parsed, perr := opentype.Parse(raw); perr == nil {
			cloudCardFont = parsed
			return
		}
		if coll, cerr := opentype.ParseCollection(raw); cerr == nil && coll.NumFonts() > 0 {
			if parsed, ferr := coll.Font(0); ferr == nil {
				cloudCardFont = parsed
			}
		}
	})
	return cloudCardFont
}

type cloudCardFaces struct {
	title   font.Face
	metric  font.Face
	body    font.Face
	small   font.Face
	closers []func()
}

func newCloudCardFaces() *cloudCardFaces {
	faces := &cloudCardFaces{}
	f := loadCloudCardFont()
	if f == nil {
		return faces
	}
	makeFace := func(size float64) font.Face {
		face, err := opentype.NewFace(f, &opentype.FaceOptions{
			Size:    size,
			DPI:     72,
			Hinting: font.HintingFull,
		})
		if err != nil {
			return nil
		}
		faces.closers = append(faces.closers, func() { _ = face.Close() })
		return face
	}
	faces.title = makeFace(24)
	faces.metric = makeFace(22)
	faces.body = makeFace(14)
	faces.small = makeFace(12)
	return faces
}

func (f *cloudCardFaces) Close() {
	if f == nil {
		return
	}
	for _, fn := range f.closers {
		fn()
	}
}

func (f *cloudCardFaces) draw(img *image.RGBA, x, y int, s string, c color.RGBA, role string) {
	var face font.Face
	fallbackScale := 1
	if f != nil {
		switch role {
		case "title":
			face = f.title
			fallbackScale = 2
		case "metric":
			face = f.metric
			fallbackScale = 2
		case "small":
			face = f.small
		default:
			face = f.body
		}
	} else if role == "title" || role == "metric" {
		fallbackScale = 2
	}
	if face != nil {
		d := &font.Drawer{
			Dst:  img,
			Src:  image.NewUniform(c),
			Face: face,
			Dot:  fixed.P(x, y),
		}
		d.DrawString(s)
		return
	}
	drawScaledText(img, x, y, s, c, fallbackScale)
}

// renderCloudInfoCardPNG renders a clean 960x540 visual summary / bar-chart
// PNG card using Go stdlib image/draw + image/png with embedded CJK TrueType
// typography (aligned with local semantic_live_data_visual).
func renderCloudInfoCardPNG(args renderVisualArgs) ([]byte, error) {
	const (
		width  = 960
		height = 540
	)
	faces := newCloudCardFaces()
	defer faces.Close()

	img := image.NewRGBA(image.Rect(0, 0, width, height))
	bg := color.RGBA{R: 248, G: 250, B: 252, A: 255}
	cardBg := color.RGBA{R: 255, G: 255, B: 255, A: 255}
	border := color.RGBA{R: 226, G: 232, B: 240, A: 255}
	accent := color.RGBA{R: 37, G: 99, B: 235, A: 255}
	accentSoft := color.RGBA{R: 219, G: 234, B: 254, A: 255}
	ink := color.RGBA{R: 15, G: 23, B: 42, A: 255}
	muted := color.RGBA{R: 100, G: 116, B: 139, A: 255}

	draw.Draw(img, img.Bounds(), &image.Uniform{C: bg}, image.Point{}, draw.Src)
	// Outer card container.
	fillRect(img, 24, 24, width-24, height-24, cardBg)
	strokeRect(img, 24, 24, width-24, height-24, border)
	// Top accent bar.
	fillRect(img, 24, 24, width-24, 32, accent)

	title := strings.TrimSpace(args.Title)
	if title == "" {
		title = "Visual Summary"
	}
	faces.draw(img, 52, 74, truncateCardLabel(title, 34), ink, "title")
	y := 96
	if sub := strings.TrimSpace(args.Subtitle); sub != "" {
		faces.draw(img, 52, y+10, truncateCardLabel(sub, 68), muted, "body")
		y += 30
	}
	fillRect(img, 52, y+6, width-52, y+7, border)
	y += 24

	// Metric cards row (up to 4 columns).
	if len(args.Metrics) > 0 {
		cols := len(args.Metrics)
		if cols > 4 {
			cols = 4
		}
		gap := 16
		totalW := (width - 104) - gap*(cols-1)
		colW := totalW / cols
		cardH := 96
		for i := 0; i < cols; i++ {
			m := args.Metrics[i]
			x0 := 52 + i*(colW+gap)
			fillRect(img, x0, y, x0+colW, y+cardH, color.RGBA{R: 248, G: 250, B: 252, A: 255})
			strokeRect(img, x0, y, x0+colW, y+cardH, border)
			faces.draw(img, x0+14, y+26, truncateCardLabel(m.Label, 18), muted, "small")
			faces.draw(img, x0+14, y+62, truncateCardLabel(m.Value, 14), accent, "metric")
			if note := strings.TrimSpace(m.Note); note != "" {
				faces.draw(img, x0+14, y+84, truncateCardLabel(note, 22), muted, "small")
			}
		}
		y += cardH + 26
	}

	// Horizontal bar chart section (up to 6 bars).
	if len(args.Bars) > 0 {
		bars := args.Bars
		if len(bars) > 6 {
			bars = bars[:6]
		}
		maxVal := 0.0
		for _, b := range bars {
			if math.Abs(b.Value) > maxVal {
				maxVal = math.Abs(b.Value)
			}
		}
		if maxVal <= 0 {
			maxVal = 1
		}
		labelW := 180
		barAreaX := 52 + labelW + 12
		barAreaW := width - 52 - barAreaX - 96
		if barAreaW < 120 {
			barAreaW = 120
		}
		rowH := 34
		if len(bars)*rowH > height-64-y {
			rowH = max(24, (height-64-y)/len(bars))
		}
		for i, bar := range bars {
			ry := y + i*rowH
			faces.draw(img, 52, ry+18, truncateCardLabel(bar.Label, 16), ink, "body")
			fillRect(img, barAreaX, ry+5, barAreaX+barAreaW, ry+22, accentSoft)
			ratio := math.Abs(bar.Value) / maxVal
			if ratio > 1 {
				ratio = 1
			}
			bw := int(math.Round(float64(barAreaW) * ratio))
			if bw < 4 && bar.Value != 0 {
				bw = 4
			}
			fillRect(img, barAreaX, ry+5, barAreaX+bw, ry+22, accent)
			valText := strings.TrimSpace(bar.Display)
			if valText == "" {
				valText = fmt.Sprintf("%.2g", bar.Value)
			}
			faces.draw(img, barAreaX+barAreaW+10, ry+18, truncateCardLabel(valText, 12), ink, "body")
		}
	}

	if footer := strings.TrimSpace(args.Footer); footer != "" {
		faces.draw(img, 52, height-40, truncateCardLabel(footer, 80), muted, "small")
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func fillRect(img *image.RGBA, x0, y0, x1, y1 int, c color.RGBA) {
	if x1 <= x0 || y1 <= y0 {
		return
	}
	draw.Draw(img, image.Rect(x0, y0, x1, y1), &image.Uniform{C: c}, image.Point{}, draw.Src)
}

func strokeRect(img *image.RGBA, x0, y0, x1, y1 int, c color.RGBA) {
	fillRect(img, x0, y0, x1, y0+1, c)
	fillRect(img, x0, y1-1, x1, y1, c)
	fillRect(img, x0, y0, x0+1, y1, c)
	fillRect(img, x1-1, y0, x1, y1, c)
}

func drawScaledText(img *image.RGBA, x, y int, s string, c color.RGBA, scale int) {
	if scale <= 1 {
		d := &font.Drawer{
			Dst:  img,
			Src:  image.NewUniform(c),
			Face: basicfont.Face7x13,
			Dot:  fixed.P(x, y),
		}
		d.DrawString(s)
		return
	}
	// Render at 1x into a scratch alpha mask and blit scaled up cleanly.
	w := len(s)*7 + 8
	h := 16
	scratch := image.NewAlpha(image.Rect(0, 0, w, h))
	d := &font.Drawer{
		Dst:  scratch,
		Src:  image.Opaque,
		Face: basicfont.Face7x13,
		Dot:  fixed.P(0, 12),
	}
	d.DrawString(s)
	topY := y - 12*scale
	for sy := 0; sy < h; sy++ {
		for sx := 0; sx < w; sx++ {
			if scratch.AlphaAt(sx, sy).A == 0 {
				continue
			}
			for dy := 0; dy < scale; dy++ {
				for dx := 0; dx < scale; dx++ {
					px := x + sx*scale + dx
					py := topY + sy*scale + dy
					if image.Pt(px, py).In(img.Bounds()) {
						img.SetRGBA(px, py, c)
					}
				}
			}
		}
	}
}

func truncateCardLabel(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes-1]) + "…"
}

// workspaceMediaSnapshot records mtimes and sizes of visual/document artifacts
// inside root before a bash call so newly generated plots (matplotlib/PIL/SVG)
// or documents are automatically discovered and attached as turn artifacts.
type mediaFileStamp struct {
	modUnix int64
	size    int64
}

func isAutoDiscoveredArtifactExt(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".svg", ".pdf", ".pptx", ".docx", ".xlsx":
		return true
	}
	return false
}

func isRasterImageExt(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif":
		return true
	}
	return false
}

func snapshotWorkspaceMedia(root string) map[string]mediaFileStamp {
	out := map[string]mediaFileStamp{}
	if strings.TrimSpace(root) == "" {
		return out
	}
	count := 0
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "node_modules" || name == ".venv" || name == "__pycache__" {
				return filepath.SkipDir
			}
			return nil
		}
		count++
		if count > 2000 {
			return filepath.SkipAll
		}
		if !isAutoDiscoveredArtifactExt(path) {
			return nil
		}
		if info, serr := d.Info(); serr == nil && info.Mode().IsRegular() {
			out[path] = mediaFileStamp{modUnix: info.ModTime().UnixNano(), size: info.Size()}
		}
		return nil
	})
	return out
}

// collectNewBashArtifacts registers any images/documents created or modified by
// a bash invocation as turn artifacts and returns up to 2 raster images for
// vision model self-inspection.
func (h *agentHost) collectNewBashArtifacts(before map[string]mediaFileStamp) (addedPaths []string, images []agent.ToolModelImage) {
	after := snapshotWorkspaceMedia(h.root)
	for abs, stamp := range after {
		prev, existed := before[abs]
		if existed && prev == stamp {
			continue
		}
		if stamp.size == 0 || stamp.size > serveFileMaxBytes {
			continue
		}
		h.noteFile(abs, !existed)
		rel := canonicalArtifactRel(h.root, abs)
		if rel != "" {
			addedPaths = append(addedPaths, rel)
		}
		if h.cfg.SupportsVision && isRasterImageExt(abs) && len(images) < 2 && stamp.size <= cloudPreviewVisionMaxBytes {
			if raw, err := os.ReadFile(abs); err == nil && len(raw) > 0 {
				mime := imageMIMEForExt(abs)
				b64 := base64.StdEncoding.EncodeToString(raw)
				images = append(images, agent.ToolModelImage{
					MIME:    mime,
					Base64:  b64,
					Purpose: agent.VisualPreviewImagePurpose,
				})
				if mime == "image/png" && h.lastWrite.visualID == "" {
					if id, serr := h.saveVisualPreview(b64); serr == nil {
						h.lastWrite.visualID = id
						h.lastWrite.visualPage = rel
					}
				}
			}
		}
	}
	return addedPaths, images
}

func imageMIMEForExt(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	case ".svg":
		return "image/svg+xml"
	default:
		return "image/png"
	}
}

// attachInlineThumbnail populates thumbnail_base64 on the terminal payload when
// the turn produced a raster image, downsizing oversized PNGs via
// remote.DownsizeScreenshotBase64 so they fit within cloudInlineThumbnailMaxBytes
// (keeping Hub frames well below 256 KiB) while the full-resolution artifact
// remains fetchable via cloud_fetch_file.
func attachInlineThumbnail(terminal map[string]any, root string, files []string) map[string]any {
	if terminal == nil || strings.TrimSpace(root) == "" || len(files) == 0 {
		return terminal
	}
	for _, rel := range files {
		if !isRasterImageExt(rel) {
			continue
		}
		abs, err := resolveInJail(root, rel)
		if err != nil {
			continue
		}
		info, err := os.Stat(abs)
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > serveFileMaxBytes {
			continue
		}
		raw, err := os.ReadFile(abs)
		if err != nil || len(raw) == 0 {
			continue
		}
		mime := imageMIMEForExt(abs)
		b64 := base64.StdEncoding.EncodeToString(raw)
		if len(raw) > cloudInlineThumbnailMaxBytes {
			if mime != "image/png" {
				continue
			}
			// Downsize oversized PNGs (e.g. high-DPI matplotlib / headless Chrome
			// captures) so they still preview inline inside the chat bubble.
			shrunk := b64
			fit := false
			for attempt := 0; attempt < 3; attempt++ {
				next, derr := remote.DownsizeScreenshotBase64(shrunk, cloudInlineThumbnailMaxBytes)
				if derr != nil || next == shrunk {
					break
				}
				shrunk = next
				if dec, decErr := base64.StdEncoding.DecodeString(shrunk); decErr == nil && len(dec) <= cloudInlineThumbnailMaxBytes {
					fit = true
					break
				}
			}
			if !fit {
				continue
			}
			b64 = shrunk
		}
		terminal["thumbnail_base64"] = b64
		terminal["thumbnail_mime_type"] = mime
		terminal["thumbnail_path"] = rel
		return terminal
	}
	return terminal
}
