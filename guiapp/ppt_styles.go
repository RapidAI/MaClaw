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
		body, err = renderImportedCover(a.GetDataDir(), deck.MasterPath)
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

func renderImportedCover(dataDir, master string) ([]byte, error) {
	dir, err := os.MkdirTemp(dataDir, "ppt-import-preview-")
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
			return pptx.CustomStyle{}, fmt.Errorf("版式名称无效，必须是 report、split、ink、dashboard、poster、sketch、board、craft、defense、consulting、official、lesson、finance、aurora、edge、peak、orbit 之一")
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

const pptStyleSystemPrompt = `你是演示文稿配色设计师。根据用户需求设计一套可复用的 PPT 风格。只输出一个 JSON 对象，不要解释。
字段：
id：英文小写和短横线，2-32 字符，不要用 clean、magazine、eink、dashboard、retro、sketch、whiteboard、handmade、research、mckinsey、official、course、finance、aurora、marketing、medical、boardroom、emerald、summit、violet、nova、graphite，也不要用它们的旧别名 business、consulting、academic、warm、launch、tech、education、minimal、modern
label：不超过 8 个字符
summary：不超过 28 个字，说明适合什么场合、主色是什么
keywords：2 到 6 个关键词，用户以后做这类 PPT 时用来自动选中这套风格
motif：版式，必须是 report、split、ink、dashboard、poster、sketch、board、craft、defense、consulting、official、lesson、finance、aurora、edge、peak、orbit 之一。report 是左色条和证据卡，split 是对半撞色，ink 是米纸大标题，dashboard 是指标卡，poster 是色块与描边卡，sketch 是细线开放要点，board 是便签，craft 是暖纸便签，defense 是学术蓝加红色结论，consulting 是浅底细线，official 是红金正式，lesson 是课头色带，finance 是深蓝竖版标题区加金线数据墙，aurora 是深色辉光封面加浅色内容页，edge 是深色渐变侧栏加圆环金标，peak 是斜切飘带加V形箭头，orbit 是层叠圆环和卫星点
cover_dark：封面主区域是否用深色底
colors：6 位十六进制，不要带 #。必须包含 paper、ink、navy、navy2、accent、gold、white、mute、slate、card、on_dark、on_dark_mute
navy 是结构色，accent 是强调色，paper 是内容页底色，ink 是正文色，on_dark 是深色区域上的标题色。文字和背景对比要够。`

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
