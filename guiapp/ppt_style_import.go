package guiapp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/pptx"
	"github.com/RapidAI/CodeClaw/guiapp/wruntime"
)

const pptStyleImportCap = 24

// completePPTImportModel is the model call ImportPPTStyle uses. Tests replace it.
var completePPTImportModel = func(a *App, digest string) (string, error) {
	return a.completePPTImportJSON(digest)
}

const pptImportSystemPrompt = `你阅读一份 PPT 的结构摘要，把它标成以后可以填字的模板。摘要里的 shapes 是文字形状，pictures 是图片，tables 是表格，charts 是图表。只输出一个 JSON 对象，不要解释。
字段：
label：2 到 16 个字，这套模板的名字
summary：不超过 80 个字，说明这套模板适合什么场合
keywords：2 到 8 个词，每个 2 到 16 个字
slots.slides：要留下的源页，按摘要里的 index
每一页：
index：摘要里的页序号
role：只能是 cover、toc、section、content、closing、fixed。封面、目录、结尾各至多一页。至少一页 content
clone：cover、toc、closing、fixed 写 once；section 写 per_section；content 写 per_content
background：这一页摘要里已经出现的背景媒体文件名；没有就省略
texts：只引用带文字、且 stock_placeholder 不是 true 的形状。shape 从 0 起，paragraph 是该形状里的段序号。图片不能出现在 texts 里
fill 为 false 的段一个字都不改
fill 为 true 时，slot 只能是 title、subtitle、date、toc_item、section_title、section_index、body、kicker
同一段里既有固定字又有要填的字时，必须写 template，用 {title} {subtitle} {speaker} {dept} {date} {body} {kicker} {section_title} {section_index} {toc_item} 留下要换的位置，固定字原样保留
整份至少有一处 fill 为 true（文字、表格、图表、图片都算）
内容页有好几段示例正文时，每一段都标 slot=body，template 留空。目录序号和条目写在同一段时，序号留在 template 里，例如 01.{toc_item}。
表格、图表、图片槽位（没有就省略这三个数组）：
tables：[{"table": 序号, "fill": true/false}]。序号从 0 起，用摘要里 table 的 index；摘要有 tables 时，样例数据会被替换的表格标 fill=true，表格不是文字形状，不要把表格单元格写进 texts
charts：[{"chart": 序号, "fill": true/false}]。序号从 0 起，用摘要里 chart 的 index；摘要有 charts 时，样例数据会被替换的图表标 fill=true
pictures：[{"picture": 序号, "fill": true/false}]。序号从 0 起，用摘要里 picture 的 index；只把用来放内容配图的照片位标 fill=true，logo、二维码、装饰图片标 fill=false 或不写
填好的页面会根据大纲生成新的文字、表格、图表和配图：标记 fill=true 的表格/图表/图片位没有对应内容时会从成稿页移除，所以不要把版式装饰标成 fill=true
不要输出配色，不要重画页面。`

// SelectPPTStyleImportFile opens a pptx picker. Cancel and dialog errors are an empty string.
func (a *App) SelectPPTStyleImportFile() string {
	if a == nil || a.ctx == nil {
		return ""
	}
	selection, err := runtime.OpenFileDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "选择 PPT",
		Filters: []runtime.FileFilter{
			{DisplayName: "PowerPoint (*.pptx)", Pattern: "*.pptx"},
		},
	})
	if err != nil {
		return ""
	}
	return selection
}

// ImportPPTStyle copies one pptx into the style gallery and asks the configured
// model for a slot map. The user only picks the file. Naming and the later
// fill plan are saved when the model succeeds.
func (a *App) ImportPPTStyle(path, lang string) (PPTStyleCard, error) {
	path = strings.TrimSpace(path)
	if !strings.EqualFold(filepath.Ext(path), ".pptx") {
		logPPTImportFail("ext")
		return PPTStyleCard{}, fmt.Errorf("请选择 .pptx 文件")
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		logPPTImportFail("open")
		return PPTStyleCard{}, fmt.Errorf("这份 PPT 打不开（可能已加密或已损坏）")
	}
	if full, err := a.pptStyleImportFull(); err != nil {
		logPPTImportFail("open")
		return PPTStyleCard{}, err
	} else if full {
		logPPTImportFail("limit")
		return PPTStyleCard{}, fmt.Errorf("导入模板已经有 %d 份，先删掉一份再导入", pptStyleImportCap)
	}
	digest, err := pptx.BuildImportDigest(path)
	if err != nil {
		logPPTImportFail(importFailCategory(err))
		return PPTStyleCard{}, err
	}
	rawDigest, err := json.Marshal(digest)
	if err != nil {
		logPPTImportFail("open")
		return PPTStyleCard{}, fmt.Errorf("这份 PPT 打不开（可能已加密或已损坏）")
	}
	raw, err := completePPTImportModel(a, string(rawDigest))
	if err != nil {
		logPPTImportFail("model")
		return PPTStyleCard{}, err
	}
	label, summary, keywords, slots, err := parsePPTImportReply(raw)
	if err != nil {
		logPPTImportFail("model")
		return PPTStyleCard{}, err
	}
	if err := pptx.ValidateImportedSlotMap(slots, digest); err != nil {
		logPPTImportFail("slots")
		return PPTStyleCard{}, err
	}
	keywords, err = cleanImportKeywords(keywords, label)
	if err != nil {
		logPPTImportFail("validate")
		return PPTStyleCard{}, err
	}
	label = strings.TrimSpace(label)
	summary = strings.TrimSpace(summary)
	file, err := readPPTStyleFile(a.pptStylePath())
	if err != nil {
		logPPTImportFail("open")
		return PPTStyleCard{}, err
	}
	style := importedPlaceholderStyle(importStyleID(label, file.Styles), label, summary, keywords)
	if err := pptx.ValidateCustomStyle(style); err != nil {
		logPPTImportFail("validate")
		return PPTStyleCard{}, fmt.Errorf("这套模板的名称不完整")
	}
	tmp, err := a.copyImportSource(path)
	if err != nil {
		logPPTImportFail("open")
		_ = os.Remove(tmp)
		return PPTStyleCard{}, fmt.Errorf("这份 PPT 没能存下来")
	}
	saved, err := a.commitImportedStyle(tmp, filepath.Base(path), digest, slots, label, summary, keywords)
	if err != nil {
		logPPTImportFail(importFailCategory(err))
		return PPTStyleCard{}, err
	}
	card := PPTStyleCard{
		ID: saved.ID, Label: saved.Label, Summary: saved.Summary,
		Keywords: saved.Keywords, Builtin: false, CoverDark: saved.CoverDark,
	}
	coverOK := false
	if url, prevErr := a.ensurePPTStylePreview(saved.ID, lang); prevErr != nil {
		card.Summary = strings.TrimSpace(card.Summary + "（预览暂不可用）")
	} else {
		card.PreviewURL = url
		coverOK = true
	}
	contentPages := 0
	for _, slide := range slots.Slides {
		if slide.Role == "content" {
			contentPages++
		}
	}
	log.Printf("[ppt-import] ok id=%s pages=%d bytes=%d content_pages=%d cover=%t", saved.ID, len(digest.Slides), info.Size(), contentPages, coverOK)
	return card, nil
}

func (a *App) pptStyleImportFull() (bool, error) {
	file, err := readPPTStyleFile(a.pptStylePath())
	if err != nil {
		return false, err
	}
	return len(file.Imports) >= pptStyleImportCap, nil
}

func (a *App) copyImportSource(src string) (string, error) {
	dir := filepath.Join(a.GetDataDir(), pptStyleSourceDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	dst := filepath.Join(dir, fmt.Sprintf(".incoming-%d.pptx", time.Now().UnixNano()))
	in, err := os.Open(src)
	if err != nil {
		return dst, err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return dst, err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(dst)
		return dst, copyErr
	}
	if closeErr != nil {
		_ = os.Remove(dst)
		return dst, closeErr
	}
	return dst, nil
}

func (a *App) commitImportedStyle(tmp, sourceName string, digest pptx.ImportDigest, slots pptx.ImportedSlotMap, label, summary string, keywords []string) (pptx.CustomStyle, error) {
	pptStyleStoreMu.Lock()
	defer pptStyleStoreMu.Unlock()
	committed := ""
	defer func() {
		if committed == "" {
			_ = os.Remove(tmp)
		}
	}()
	file, err := readPPTStyleFile(a.pptStylePath())
	if err != nil {
		return pptx.CustomStyle{}, err
	}
	if len(file.Imports) >= pptStyleImportCap {
		return pptx.CustomStyle{}, fmt.Errorf("导入模板已经有 %d 份，先删掉一份再导入", pptStyleImportCap)
	}
	style := importedPlaceholderStyle(importStyleID(label, file.Styles), label, summary, keywords)
	if err := pptx.ValidateCustomStyle(style); err != nil {
		return pptx.CustomStyle{}, fmt.Errorf("这套模板的名称不完整")
	}
	final := filepath.Join(a.GetDataDir(), pptStyleSourceDir, style.ID+".pptx")
	if err := os.Rename(tmp, final); err != nil {
		return pptx.CustomStyle{}, fmt.Errorf("这份 PPT 没能存下来")
	}
	committed = final
	defer func() {
		if committed != "" && committed != "done" {
			_ = os.Remove(final)
		}
	}()
	if file.Imports == nil {
		file.Imports = map[string]pptStyleImport{}
	}
	file.Styles = append(usableCustomStyles(file.Styles), style)
	file.Imports[style.ID] = pptStyleImport{
		SourceFile: filepath.ToSlash(filepath.Join(pptStyleSourceDir, style.ID+".pptx")),
		SourceName: sourceName,
		SlideCount: len(digest.Slides),
		Slots:      slots,
	}
	if err := pptx.SetCustomStyles(file.Styles); err != nil {
		_ = a.reloadPPTStylesUnlocked()
		return pptx.CustomStyle{}, err
	}
	if err := writePPTStyleFile(a.pptStylePath(), file); err != nil {
		_ = a.reloadPPTStylesUnlocked()
		return pptx.CustomStyle{}, err
	}
	if err := pptx.SetImportedDecks(a.importedDecksFrom(file.Styles, file.Imports)); err != nil {
		return pptx.CustomStyle{}, err
	}
	a.removePPTStylePreviews(style.ID)
	invalidateExpertDefCache("builtin-pptx-maker")
	committed = "done"
	return style, nil
}

func dropPPTStyleImport(imports map[string]pptStyleImport, id string) string {
	if len(imports) == 0 {
		return ""
	}
	if imp, ok := imports[id]; ok {
		delete(imports, id)
		return imp.SourceFile
	}
	for key, imp := range imports {
		if strings.EqualFold(key, id) {
			delete(imports, key)
			return imp.SourceFile
		}
	}
	return ""
}

func importStyleID(label string, existing []pptx.CustomStyle) string {
	base := slugImportLabel(label)
	occupied := append([]pptx.CustomStyle{}, existing...)
	if pptx.BuiltinStyleTaken(base) || reservedImportID(base) {
		occupied = append(occupied, pptx.CustomStyle{ID: base})
	}
	id := uniquePPTStyleID(base, occupied)
	for n := 0; n < 30 && (pptx.BuiltinStyleTaken(id) || reservedImportID(id) || len(id) > 32); n++ {
		occupied = append(occupied, pptx.CustomStyle{ID: id})
		id = uniquePPTStyleID(base, occupied)
	}
	return id
}

func reservedImportID(id string) bool {
	switch strings.ToLower(strings.TrimSpace(id)) {
	case "auto", "default", "theme", "custom-style":
		return true
	default:
		return false
	}
}

func slugImportLabel(label string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(label) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	base := b.String()
	if base == "" {
		return "imported"
	}
	if base[0] >= '0' && base[0] <= '9' {
		base = "i" + base
	}
	if len(base) > 20 {
		base = strings.TrimRight(base[:20], "-")
	}
	if len(base) < 2 {
		return "imported"
	}
	return base
}

func cleanImportKeywords(words []string, label string) ([]string, error) {
	out := make([]string, 0, len(words))
	seen := map[string]bool{}
	for _, word := range words {
		word = strings.TrimSpace(word)
		if strings.ContainsAny(word, "\r\n\t`") || len([]rune(word)) < 2 || len([]rune(word)) > 16 || seen[word] {
			continue
		}
		seen[word] = true
		out = append(out, word)
		if len(out) == 8 {
			break
		}
	}
	if len(out) > 0 {
		return out, nil
	}
	label = strings.TrimSpace(label)
	if len([]rune(label)) >= 2 && len([]rune(label)) <= 16 && !strings.ContainsAny(label, "\r\n\t`") {
		return []string{label}, nil
	}
	return nil, fmt.Errorf("这套模板的名称不完整")
}

func importedPlaceholderStyle(id, label, summary string, keywords []string) pptx.CustomStyle {
	return pptx.CustomStyle{
		ID: id, Label: label, Summary: summary, Keywords: keywords,
		CoverDark: false, Motif: "report",
		Colors: pptx.StyleColors{
			Paper: "F7F8FA", Ink: "142033", Navy: "142033", Navy2: "1B3A4B",
			Accent: "0F6E56", Gold: "C4A35A", White: "FFFFFF", Mute: "5C6B7A",
			Slate: "334155", Card: "FFFFFF", OnDark: "F7F8FA", OnDarkMute: "C5D0DC",
		},
	}
}

func parsePPTImportReply(raw string) (string, string, []string, pptx.ImportedSlotMap, error) {
	var none pptx.ImportedSlotMap
	for i := len(extractJSONObjects(raw)) - 1; i >= 0; i-- {
		body := styleJSONWithKeywordList(extractJSONObjects(raw)[i])
		var reply struct {
			Label    string               `json:"label"`
			Summary  string               `json:"summary"`
			Keywords []string             `json:"keywords"`
			Slots    pptx.ImportedSlotMap `json:"slots"`
		}
		if err := json.Unmarshal([]byte(body), &reply); err != nil || len(reply.Slots.Slides) == 0 {
			continue
		}
		return reply.Label, reply.Summary, reply.Keywords, reply.Slots, nil
	}
	return "", "", nil, none, fmt.Errorf("没能读出这份 PPT 的版式")
}

func extractJSONObjects(raw string) []string {
	var out []string
	for i := 0; i < len(raw); i++ {
		if raw[i] != '{' {
			continue
		}
		end, ok := jsonObjectEnd(raw, i)
		if !ok {
			continue
		}
		out = append(out, raw[i:end])
		i = end - 1
	}
	return out
}

func jsonObjectEnd(raw string, start int) (int, bool) {
	depth := 0
	in := false
	esc := false
	for i := start; i < len(raw); i++ {
		c := raw[i]
		if in {
			if esc {
				esc = false
				continue
			}
			if c == '\\' {
				esc = true
				continue
			}
			if c == '"' {
				in = false
			}
			continue
		}
		switch c {
		case '"':
			in = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i + 1, true
			}
			if depth < 0 {
				return 0, false
			}
		}
	}
	return 0, false
}

func (a *App) completePPTImportJSON(digest string) (string, error) {
	cfg, maxTokens := prepareDocumentStyleModel(a.withGlobalThinkingMode(a.GetMaclawLLMConfig()))
	if strings.TrimSpace(cfg.URL) == "" || strings.TrimSpace(cfg.Model) == "" {
		return "", fmt.Errorf("请先在「大模型配置」里保存一个可用模型")
	}
	if maxTokens < 4096 {
		maxTokens = 4096
	}
	ctx, cancel := context.WithTimeout(context.Background(), pptStyleGenerateTimeout)
	defer cancel()
	messages := []interface{}{
		map[string]interface{}{"role": "system", "content": pptImportSystemPrompt},
		map[string]interface{}{"role": "user", "content": digest},
	}
	return completeDocumentStyleModel(ctx, cfg, pptStyleHTTPClient, messages, maxTokens)
}

func logPPTImportFail(category string) {
	log.Printf("[ppt-import] fail category=%s", category)
}

func importFailCategory(err error) string {
	if cat := pptx.ImportErrorCategory(err); cat != "" {
		return cat
	}
	return "open"
}
