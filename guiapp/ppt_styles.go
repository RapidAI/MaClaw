package guiapp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/pptx"
)

// pptStyleStoreMu serializes read-modify-write of the custom style file so a
// generate and a delete cannot each save a stale copy.
var pptStyleStoreMu sync.Mutex

const pptStyleGenerateTimeout = 60 * time.Second

const pptStyleSourceDir = "ppt_style_sources"

// PPTStyleCard is one style in the settings gallery, with a cover preview.
type PPTStyleCard struct {
	ID         string   `json:"id"`
	Label      string   `json:"label"`
	Summary    string   `json:"summary"`
	Keywords   []string `json:"keywords"`
	Builtin    bool     `json:"builtin"`
	CoverDark  bool     `json:"cover_dark"`
	PreviewURL string   `json:"preview_url"`
}

type pptStyleImport struct {
	SourceFile string               `json:"source_file"`
	SourceName string               `json:"source_name,omitempty"`
	SlideCount int                  `json:"slide_count"`
	Slots      pptx.ImportedSlotMap `json:"slots"`
}

type pptStyleFile struct {
	Styles  []pptx.CustomStyle        `json:"styles"`
	Imports map[string]pptStyleImport `json:"imports,omitempty"`
}

func (a *App) pptStylePath() string {
	return filepath.Join(a.GetDataDir(), "ppt_styles.json")
}

// The revision invalidates cached thumbnails whenever the renderer
// changes what a thumbnail looks like. 14 renders in full quality: a draft
// render snaps rounded corners to whole pixels, and the picker is the only
// place a user judges a style.
const pptStylePreviewRevision = "14"

func (a *App) pptStylePreviewPath(id, lang string) string {
	return filepath.Join(a.GetDataDir(), "ppt_style_previews", id+"-"+pptx.NormalizeStyleLang(lang)+"-"+pptStylePreviewRevision+".png")
}

func (a *App) removePPTStylePreviews(id string) {
	for _, lang := range []string{"zh-Hans", "zh-Hant", "en"} {
		_ = os.Remove(a.pptStylePreviewPath(id, lang))
	}
}

func (a *App) reloadPPTStyles() error {
	pptStyleStoreMu.Lock()
	defer pptStyleStoreMu.Unlock()
	return a.reloadPPTStylesUnlocked()
}

func (a *App) reloadPPTStylesUnlocked() error {
	file, err := readPPTStyleFile(a.pptStylePath())
	if err != nil {
		return err
	}
	usable := usableCustomStyles(file.Styles)
	if err := pptx.SetCustomStyles(usable); err != nil {
		return err
	}
	return pptx.SetImportedDecks(a.importedDecksFrom(usable, file.Imports))
}

// importedDecksFrom keeps an import only when its style record still validates.
// A missing source file stays registered so a later write fails instead of
// painting a motif cover.
func (a *App) importedDecksFrom(styles []pptx.CustomStyle, imports map[string]pptStyleImport) []pptx.ImportedDeck {
	ok := map[string]bool{}
	for _, style := range styles {
		ok[strings.ToLower(style.ID)] = true
	}
	out := make([]pptx.ImportedDeck, 0, len(imports))
	for id, imp := range imports {
		id = strings.ToLower(strings.TrimSpace(id))
		if !ok[id] {
			continue
		}
		full, _ := a.pptStyleSourceInside(imp.SourceFile)
		out = append(out, pptx.ImportedDeck{ID: id, MasterPath: full, Slots: imp.Slots})
	}
	return out
}

func (a *App) pptStyleSourceInside(rel string) (string, bool) {
	rel = filepath.Clean(filepath.FromSlash(strings.TrimSpace(rel)))
	if rel == "." || rel == "" || filepath.IsAbs(rel) {
		return "", false
	}
	full := filepath.Join(a.GetDataDir(), rel)
	root := filepath.Join(a.GetDataDir(), pptStyleSourceDir)
	relTo, err := filepath.Rel(root, full)
	if err != nil || relTo == ".." || strings.HasPrefix(relTo, ".."+string(os.PathSeparator)) {
		return "", false
	}
	return full, true
}

// usableCustomStyles drops records that no longer validate so one bad palette
// cannot hide the built-in styles.
func usableCustomStyles(styles []pptx.CustomStyle) []pptx.CustomStyle {
	if len(styles) == 0 {
		return nil
	}
	out := make([]pptx.CustomStyle, 0, len(styles))
	for _, style := range styles {
		if err := pptx.ValidateCustomStyle(style); err != nil {
			log.Printf("[ppt-style] skip %q: %v", style.ID, err)
			continue
		}
		out = append(out, style)
	}
	return out
}

func readPPTStyleFile(path string) (pptStyleFile, error) {
	body, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return pptStyleFile{}, nil
		}
		return pptStyleFile{}, err
	}
	var file pptStyleFile
	if err := json.Unmarshal(body, &file); err != nil {
		return pptStyleFile{}, err
	}
	return file, nil
}

func writePPTStyleFile(path string, file pptStyleFile) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	body, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, body, 0o644); err != nil {
		return err
	}
	backup := path + ".bak"
	_ = os.Remove(backup)
	if err := os.Rename(path, backup); err != nil && !os.IsNotExist(err) {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Rename(backup, path)
		_ = os.Remove(tmp)
		return err
	}
	_ = os.Remove(backup)
	cleanOrphanPPTStyleSources(filepath.Dir(path), file.Imports)
	return nil
}

func cleanOrphanPPTStyleSources(dataDir string, imports map[string]pptStyleImport) {
	dir := filepath.Join(dataDir, pptStyleSourceDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	keep := map[string]bool{}
	for _, imp := range imports {
		keep[filepath.Base(filepath.FromSlash(imp.SourceFile))] = true
	}
	for _, ent := range entries {
		name := ent.Name()
		if ent.IsDir() || strings.HasPrefix(name, ".") || keep[name] {
			continue
		}
		full := filepath.Join(dir, name)
		rel, err := filepath.Rel(dir, full)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			continue
		}
		_ = os.Remove(full)
	}
}

// ListPPTStyleChoices returns style ids, labels, and keywords without rendering previews.
func (a *App) ListPPTStyleChoices() ([]pptx.StyleInfo, error) {
	if err := a.reloadPPTStyles(); err != nil {
		return nil, err
	}
	return pptx.ListStyleInfo(), nil
}

// ListPPTStyles returns built-in and custom styles with cover previews.
func (a *App) ListPPTStyles() ([]PPTStyleCard, error) {
	if err := a.reloadPPTStyles(); err != nil {
		return nil, err
	}
	infos := pptx.ListStyleInfo()
	out := make([]PPTStyleCard, 0, len(infos))
	for _, info := range infos {
		card := PPTStyleCard{
			ID: info.ID, Label: info.Label, Summary: info.Summary,
			Keywords: info.Keywords, Builtin: info.Builtin, CoverDark: info.CoverDark,
		}
		url, err := a.ensurePPTStylePreview(info.ID, "")
		if err != nil {
			card.Summary = strings.TrimSpace(card.Summary + "（预览暂不可用）")
		} else {
			card.PreviewURL = url
		}
		out = append(out, card)
	}
	return out, nil
}

func (a *App) ensurePPTStylePreview(id, lang string) (string, error) {
	if _, imported := pptx.LookupImportedDeck(id); imported {
		return a.ensureImportedPPTStylePreview(id)
	}
	path := a.pptStylePreviewPath(id, lang)
	body, err := os.ReadFile(path)
	if err != nil || !validPreviewPNG(body) {
		body, err = pptx.RenderStylePreviewPNGLang(id, lang)
		if err != nil {
			return "", err
		}
		if mkErr := os.MkdirAll(filepath.Dir(path), 0o755); mkErr == nil {
			_ = os.WriteFile(path, body, 0o644)
		}
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(body), nil
}

// ensureImportedPPTStylePreview rasters slide 1 of the stored file. The same
// PNG is written for every language cache. A raster failure is not replaced
// with a motif cover.
func (a *App) ensureImportedPPTStylePreview(id string) (string, error) {
	path := a.pptStylePreviewPath(id, "zh-Hans")
	body, err := os.ReadFile(path)
	if err != nil || !validPreviewPNG(body) {
		deck, ok := pptx.LookupImportedDeck(id)
		if !ok || strings.TrimSpace(deck.MasterPath) == "" {
			return "", fmt.Errorf("预览暂不可用")
		}
		body, err = renderImportedCover(a.GetTempSubDir("ppt-import-preview"), deck.MasterPath)
		if err != nil {
			return "", err
		}
		if mkErr := os.MkdirAll(filepath.Dir(path), 0o755); mkErr == nil {
			for _, lang := range []string{"zh-Hans", "zh-Hant", "en"} {
				_ = os.WriteFile(a.pptStylePreviewPath(id, lang), body, 0o644)
			}
		}
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(body), nil
}

func renderImportedCover(tempRoot, master string) ([]byte, error) {
	if err := os.MkdirAll(tempRoot, 0o755); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(tempRoot, "ppt-import-preview-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	result, err := pptx.RenderPreview(master, pptx.PreviewOptions{
		OutputDir:   dir,
		SlideOffset: 0,
		MaxSlides:   1,
		Width:       480,
		Format:      "png",
		Draft:       false,
	})
	if err != nil {
		return nil, err
	}
	if result == nil || len(result.Images) == 0 {
		return nil, fmt.Errorf("预览暂不可用")
	}
	body, err := os.ReadFile(result.Images[0])
	if err != nil || !validPreviewPNG(body) {
		return nil, fmt.Errorf("预览暂不可用")
	}
	return body, nil
}

func validPreviewPNG(body []byte) bool {
	return len(body) >= 8 && bytes.Equal(body[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
}

// GeneratePPTStyle asks the configured model for a palette and saves it.
func (a *App) GeneratePPTStyle(request, lang string) (PPTStyleCard, error) {
	request = strings.TrimSpace(request)
	if request == "" {
		return PPTStyleCard{}, fmt.Errorf("请先写明想要的风格")
	}
	raw, err := a.completePPTStyleJSON(request)
	if err != nil {
		return PPTStyleCard{}, err
	}
	style, err := parseGeneratedPPTStyle(raw)
	if err != nil {
		return PPTStyleCard{}, err
	}
	style, err = a.storeGeneratedPPTStyle(style)
	if err != nil {
		return PPTStyleCard{}, err
	}
	preview, _ := a.ensurePPTStylePreview(style.ID, lang)
	return PPTStyleCard{
		ID: style.ID, Label: style.Label, Summary: style.Summary,
		Keywords: style.Keywords, Builtin: false, CoverDark: style.CoverDark,
		PreviewURL: preview,
	}, nil
}

func (a *App) storeGeneratedPPTStyle(style pptx.CustomStyle) (pptx.CustomStyle, error) {
	pptStyleStoreMu.Lock()
	defer pptStyleStoreMu.Unlock()
	file, err := readPPTStyleFile(a.pptStylePath())
	if err != nil {
		return pptx.CustomStyle{}, err
	}
	merged, style, err := mergeGeneratedStyle(file.Styles, style)
	if err != nil {
		return pptx.CustomStyle{}, err
	}
	if err := pptx.SetCustomStyles(merged); err != nil {
		_ = a.reloadPPTStylesUnlocked()
		return pptx.CustomStyle{}, err
	}
	file.Styles = merged
	if err := writePPTStyleFile(a.pptStylePath(), file); err != nil {
		_ = a.reloadPPTStylesUnlocked()
		return pptx.CustomStyle{}, err
	}
	a.removePPTStylePreviews(style.ID)
	invalidateExpertDefCache("builtin-pptx-maker")
	return style, nil
}

// RenamePPTStyle updates the display label of a custom style. Built-in styles stay unchanged.
func (a *App) RenamePPTStyle(id, label string) (PPTStyleCard, error) {
	pptStyleStoreMu.Lock()
	defer pptStyleStoreMu.Unlock()
	id = strings.ToLower(strings.TrimSpace(id))
	label = strings.TrimSpace(label)
	if id == "" {
		return PPTStyleCard{}, fmt.Errorf("缺少风格 id")
	}
	if label == "" {
		return PPTStyleCard{}, fmt.Errorf("请输入模板名称")
	}
	for _, info := range pptx.ListStyleInfo() {
		if info.ID == id && info.Builtin {
			return PPTStyleCard{}, fmt.Errorf("内置风格不能改名")
		}
	}
	file, err := readPPTStyleFile(a.pptStylePath())
	if err != nil {
		return PPTStyleCard{}, err
	}
	next := usableCustomStyles(file.Styles)
	idx := -1
	for i := range next {
		if strings.EqualFold(next[i].ID, id) {
			idx = i
			break
		}
	}
	if idx < 0 {
		return PPTStyleCard{}, fmt.Errorf("没有这套自定义风格")
	}
	updated := next[idx]
	if updated.Label == label {
		return PPTStyleCard{
			ID: updated.ID, Label: updated.Label, Summary: updated.Summary,
			Keywords: updated.Keywords, Builtin: false, CoverDark: updated.CoverDark,
		}, nil
	}
	updated.Label = label
	if err := pptx.ValidateCustomStyle(updated); err != nil {
		if strings.Contains(err.Error(), "ppt_style_label_invalid") {
			return PPTStyleCard{}, fmt.Errorf("模板名称无效（1–16 个字符，不能包含换行或控制字符）")
		}
		return PPTStyleCard{}, err
	}
	next[idx] = updated
	if err := pptx.SetCustomStyles(next); err != nil {
		_ = a.reloadPPTStylesUnlocked()
		return PPTStyleCard{}, err
	}
	if err := pptx.SetImportedDecks(a.importedDecksFrom(next, file.Imports)); err != nil {
		_ = a.reloadPPTStylesUnlocked()
		return PPTStyleCard{}, err
	}
	file.Styles = next
	if err := writePPTStyleFile(a.pptStylePath(), file); err != nil {
		_ = a.reloadPPTStylesUnlocked()
		return PPTStyleCard{}, err
	}
	imported := false
	for key := range file.Imports {
		if strings.EqualFold(strings.TrimSpace(key), id) {
			imported = true
			break
		}
	}
	if !imported {
		a.removePPTStylePreviews(id)
	}
	invalidateExpertDefCache("builtin-pptx-maker")
	return PPTStyleCard{
		ID: updated.ID, Label: updated.Label, Summary: updated.Summary,
		Keywords: updated.Keywords, Builtin: false, CoverDark: updated.CoverDark,
	}, nil
}

// DeletePPTStyle removes a custom style. Built-in styles stay.
func (a *App) DeletePPTStyle(id string) error {
	pptStyleStoreMu.Lock()
	defer pptStyleStoreMu.Unlock()
	id = strings.ToLower(strings.TrimSpace(id))
	if id == "" {
		return fmt.Errorf("缺少风格 id")
	}
	for _, info := range pptx.ListStyleInfo() {
		if info.ID == id && info.Builtin {
			return fmt.Errorf("内置风格不能删除")
		}
	}
	file, err := readPPTStyleFile(a.pptStylePath())
	if err != nil {
		return err
	}
	next := make([]pptx.CustomStyle, 0, len(file.Styles))
	found := false
	for _, style := range usableCustomStyles(file.Styles) {
		if strings.EqualFold(style.ID, id) {
			found = true
			continue
		}
		next = append(next, style)
	}
	if !found {
		return fmt.Errorf("没有这套自定义风格")
	}
	source := dropPPTStyleImport(file.Imports, id)
	file.Styles = next
	if err := writePPTStyleFile(a.pptStylePath(), file); err != nil {
		return err
	}
	if full, ok := a.pptStyleSourceInside(source); ok {
		_ = os.Remove(full)
	}
	a.removePPTStylePreviews(id)
	invalidateExpertDefCache("builtin-pptx-maker")
	return a.reloadPPTStylesUnlocked()
}

// mergeGeneratedStyle keeps only palettes that still validate, then appends
// the new style. A broken record already on disk must not reject the save.
func mergeGeneratedStyle(existing []pptx.CustomStyle, style pptx.CustomStyle) ([]pptx.CustomStyle, pptx.CustomStyle, error) {
	clean := usableCustomStyles(existing)
	style.ID = uniquePPTStyleID(style.ID, clean)
	if err := pptx.ValidateCustomStyle(style); err != nil {
		return nil, pptx.CustomStyle{}, err
	}
	return append(clean, style), style, nil
}

func uniquePPTStyleID(id string, existing []pptx.CustomStyle) string {
	taken := map[string]bool{}
	for _, style := range existing {
		taken[strings.ToLower(style.ID)] = true
	}
	base := strings.ToLower(strings.TrimSpace(id))
	if base == "" {
		base = "custom-style"
	}
	if len(base) > 24 {
		base = strings.TrimRight(base[:24], "-")
	}
	if base == "" {
		base = "custom-style"
	}
	candidate := base
	for n := 2; taken[candidate] && n < 100; n++ {
		candidate = fmt.Sprintf("%s-%d", base, n)
	}
	if taken[candidate] {
		candidate = fmt.Sprintf("custom-%d", time.Now().Unix()%100000)
	}
	return candidate
}

// PPTStylePreview renders one cover and returns a data URL. Missing covers are
// generated on demand so the settings list can appear before every image exists.
func (a *App) PPTStylePreview(id, lang string) (string, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return "", fmt.Errorf("缺少风格 id")
	}
	if err := a.reloadPPTStyles(); err != nil {
		return "", err
	}
	if !knownPPTStyleID(id) {
		return "", fmt.Errorf("没有这套风格")
	}
	return a.ensurePPTStylePreview(id, lang)
}

func knownPPTStyleID(id string) bool {
	for _, info := range pptx.ListStyleInfo() {
		if info.ID == id {
			return true
		}
	}
	return false
}

func parseGeneratedPPTStyle(raw string) (pptx.CustomStyle, error) {
	var style pptx.CustomStyle
	err := walkStyleCandidates(raw, func(body string) error {
		parsed, decErr := decodeGeneratedPPTStyle(body)
		if decErr != nil {
			return decErr
		}
		style = parsed
		return nil
	})
	return style, err
}

func decodeGeneratedPPTStyle(body string) (pptx.CustomStyle, error) {
	var style pptx.CustomStyle
	if err := json.Unmarshal([]byte(styleJSONWithKeywordList(body)), &style); err != nil {
		return pptx.CustomStyle{}, fmt.Errorf("风格 JSON 无法解析")
	}
	if err := pptx.ValidateCustomStyle(style); err != nil && (strings.Contains(err.Error(), "ppt_style_id_invalid") || strings.Contains(err.Error(), "ppt_style_id_taken")) {
		style.ID = "custom-style"
	}
	if err := pptx.ValidateCustomStyle(style); err != nil {
		if strings.Contains(err.Error(), "ppt_style_motif_invalid") {
			return pptx.CustomStyle{}, fmt.Errorf("版式名称无效，必须是 report、split、ink、dashboard、poster、sketch、board、craft、defense、consulting、official、lesson、finance、aurora、edge、peak、orbit、wave、arch、botanic 之一")
		}
		return pptx.CustomStyle{}, fmt.Errorf("这套配色不完整：%s", err.Error())
	}
	return style, nil
}

// pptStyleLanguagePrompt binds the user-created style's name, summary and
// keywords to the interface reply-language rule; the style is stored and
// shown in the user's style gallery.
func pptStyleLanguagePrompt(base, lang string) string {
	return agent.AppendResponseLanguageRules(base, lang)
}

const pptStyleSystemPrompt = `你是资深演示文稿与品牌视觉设计师。根据用户需求设计一套自然、灵动、有层次感且可复用的 PPT 风格，避免生硬机械的 AI 渐变与千篇一律的直线方框。只输出一个 JSON 对象，不要解释。
字段：
id：英文小写和短横线，2-32 字符，不要用 clean、magazine、eink、dashboard、retro、sketch、whiteboard、handmade、research、mckinsey、official、course、finance、aurora、marketing、medical、boardroom、emerald、summit、violet、nova、graphite、ocean、atelier、botanic，也不要用它们的旧别名 business、consulting、academic、warm、launch、tech、education、minimal、modern
label：不超过 8 个字符，自然有质感
summary：不超过 28 个字，说明适合什么场合、主色调与图形气质
keywords：2 到 6 个关键词，用户以后做这类 PPT 时用来自动选中这套风格
motif：版式（根据主题气质多样化选择，不要总选 report），必须是 report、split、ink、dashboard、poster、sketch、board、craft、defense、consulting、official、lesson、finance、aurora、edge、peak、orbit、wave、arch、botanic 之一。
- report：圆角渐变侧条、大幅柔和渐变弧带、同心圆环与证据卡
- split：大圆角曲线对半撞色分栏
- ink：温润米纸大标题、圆角渐变右侧书脊与同心弧
- dashboard：悬浮圆角顶栏、六边形徽章、弧形仪表装饰与指标卡
- poster：柔和层叠山丘、发光太阳光晕、胶囊云朵与圆角描边卡
- sketch：圆角 L 形角标、圆角手绘框与虚点连线
- board：白板马克笔下划线与错落彩色便签
- craft：暖纸手账、胶带圆角便签与温和色块
- defense：平滑曲线学术蓝顶带、同心圆环与重点红标
- consulting：浅底大字留白、柔和弧线与克制矩阵
- official：大圆角红金双框、曲线红底面板与金标
- lesson：平滑曲线渐变课头、同心圆环与步骤卡
- finance：曲线深蓝标题面板、金线弧光与数据墙
- aurora：多层极光光晕、交叠渐变弧形光带与星点
- edge：深色曲线侧栏、幽灵圆环与金标
- peak：圆角渐变主带、双层动感扫掠弧带与V形箭头
- orbit：四层同心星环、渐变轨道弧与卫星圆点
- wave：层叠渐变波浪与海雾蓝圆环
- arch：圆拱画廊展示窗与黄铜细框
- botanic：有机植物色块、同心圆环与暖米底
cover_dark：封面主区域是否用深色底
colors：6 位十六进制，不要带 #。必须包含 paper、ink、navy、navy2、accent、gold、white、mute、slate、card、on_dark、on_dark_mute
配色审美要求：
- 坚持少色克制的人类设计原则：60% 以上是干净的纸面底色与留白，文字采用中性色系，整套通常只用 1 个主色 + 1 个克制的点缀色；严禁彩虹配色、高饱和多色撞击、廉价霓虹色或紫蓝荧光渐变。
- 优先采用自然、有呼吸感的人文/纸媒/建筑/植物色系（如暖砂、陶土、苔藓绿、雾蓝、松烟、琥珀、靛青、葡萄灰、杏白、焦糖），避免刺眼的纯黑 #000000 或生硬冷白 #FFFFFF。
- paper 可使用柔和微暖/微冷的纸面底色（如 F8F6F1、F4F7F6、FAF7F4）；card 略亮于 paper 形成轻盈层次；ink/slate/mute 对比度充足且带色温倾向；on_dark 是深色区域上的柔和浅色字。`

func (a *App) completePPTStyleJSON(request string) (string, error) {
	cfg, maxTokens := prepareDocumentStyleModel(a.withGlobalThinkingMode(a.GetMaclawLLMConfig()))
	if strings.TrimSpace(cfg.URL) == "" || strings.TrimSpace(cfg.Model) == "" {
		return "", fmt.Errorf("请先在「大模型配置」里保存一个可用模型")
	}
	ctx, cancel := context.WithTimeout(context.Background(), pptStyleGenerateTimeout)
	defer cancel()
	messages := []interface{}{
		map[string]interface{}{"role": "system", "content": pptStyleLanguagePrompt(pptStyleSystemPrompt, strings.TrimSpace(a.GetCurrentLanguage()))},
		map[string]interface{}{"role": "user", "content": request},
	}
	return completeDocumentStyleModel(ctx, cfg, pptStyleHTTPClient, messages, maxTokens)
}

var pptStyleHTTPClient = &http.Client{Timeout: pptStyleGenerateTimeout}
