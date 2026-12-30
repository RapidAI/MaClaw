package guiapp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/pptx"
	"github.com/RapidAI/CodeClaw/guiapp/wruntime"
)

const pptStyleImportCap = 24
const pptImportPromptTextRunes = 80
const pptImportMaxModelSlides = 16
const pptStyleImportTimeout = 3 * time.Minute

// pptStyleImportHTTPClient keeps Timeout=0 so streaming responses are bounded
// by the per-request context deadline rather than a short buffered client cap.
var pptStyleImportHTTPClient = newPPTStyleImportHTTPClient()

func newPPTStyleImportHTTPClient() *http.Client {
	var transport *http.Transport
	if base, ok := http.DefaultTransport.(*http.Transport); ok && base != nil {
		transport = base.Clone()
	} else {
		transport = &http.Transport{}
	}
	transport.Proxy = llmOrEnvProxy
	transport.ResponseHeaderTimeout = 2 * time.Minute
	return &http.Client{Transport: transport}
}

// completePPTImportModel is the model call ImportPPTStyle uses. Tests replace it.
// Assigned in init(), not as an initializer: a function-typed var with an
// initializer (or none) makes the init-cycle analysis treat it as depending
// on completePPTImportJSON, closing a cycle through ImportPPTStyle.
var completePPTImportModel func(a *App, digest string) (string, error)

func init() {
	completePPTImportModel = func(a *App, digest string) (string, error) {
		return a.completePPTImportJSON(digest)
	}
}

const pptImportSystemPrompt = `你阅读一份 PPT 的结构摘要，把它标成以后可以填字的模板。摘要里的 shapes 是文字形状（x/y/w/h 为相对页面 0-100 百分比，font_pt 为字号 pt），pictures 是图片（class 含 hero/logo/qr/icon/other，area_pct 为面积占比百分比），tables 是表格，charts 是图表。只输出一个紧凑 JSON 对象，不要解释或 markdown。

输出速度与体积要求：
- texts / tables / charts / pictures 数组里**只输出 fill 为 true 的项**，不要输出 fill 为 false 的项，也不要输出 sample 字段。
- 没有可填项的数组直接省略。

字段：
label：2 到 16 个字，这套模板的名字
summary：不超过 80 个字，说明这套模板适合什么场合
keywords：2 到 8 个词，每个 2 到 16 个字
slots.slides：要留下的源页，按摘要里的 index。如果是成品 PPT（页数较多），只挑最具代表性的封面、目录、章节过渡、1–3 页版式清晰的正文内容页（优先选带标题+正文、或带表格/图表/大图的典型页）和结尾页；重复内容页与固定页眉/页脚/版权/页码不要选。
每一页：
index：摘要里的页序号
role：只能是 cover、toc、section、content、closing、fixed。封面、目录、结尾各至多一页。至少一页 content
clone：cover、toc、closing、fixed 写 once；section 写 per_section；content 写 per_content
background：这一页摘要里已经出现的背景媒体文件名；没有就省略
texts：只引用带文字、且不在 stock_placeholder 中的形状。shape 用摘要里的 index，paragraph 是该形状里的段序号。图片和表格单元格不能出现在 texts 里
  - fill 为 true 时，slot 只能是 title、subtitle、date、toc_item、section_title、section_index、body、kicker、speaker、dept
  - 结合 font_pt 和 y 坐标判断：大字号顶部/居中是 title，紧随其后中等字号是 subtitle，小字号标题上方标签是 kicker，页脚小字号版权/公司名/页码保持不变（不写进 texts）
  - 同一段里既有固定字又有要填的字时，必须写 template，用 {title} {subtitle} {speaker} {dept} {date} {body} {kicker} {section_title} {section_index} {toc_item} 留下要换的位置，固定字原样保留
  - 内容页有好几段示例正文时，每一段都标 slot=body，template 留空。目录序号和条目写在同一段时，序号留在 template 里，例如 01.{toc_item}。
tables：[{"table": 序号, "fill": true}]。序号用摘要里 table 的 index；样例数据会被替换的表格标 fill=true
charts：[{"chart": 序号, "fill": true}]。序号用摘要里 chart 的 index；样例数据会被替换的图表标 fill=true
pictures：[{"picture": 序号, "fill": true}]。序号用摘要里 picture 的 index；只把 class=hero 或明显大面积内容配图（area_pct 较大）的照片位标 fill=true；logo、qr、icon、角标、装饰图不要写进 pictures（标 fill=true 在无新配图时会被移除！）
整份至少有一处 fill 为 true（文字、表格、图表、图片都算）。不要输出配色，不要重画页面。`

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
// fill plan are saved when the model succeeds. Cover preview rendering is left
// to the caller/frontend (PPTStylePreview) so the import returns immediately
// once the template is safely stored.
func (a *App) ImportPPTStyle(path, lang string) (PPTStyleCard, error) {
	started := time.Now()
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
	a.emitPPTImportProgress("parsing")
	parseStart := time.Now()
	digest, err := pptx.BuildImportDigest(path)
	if err != nil {
		logPPTImportFail(importFailCategory(err))
		return PPTStyleCard{}, err
	}
	modelDigest := buildPPTImportModelDigest(digest)
	rawDigest, err := json.Marshal(modelDigest)
	if err != nil {
		logPPTImportFail("open")
		return PPTStyleCard{}, fmt.Errorf("这份 PPT 打不开（可能已加密或已损坏）")
	}
	parseMS := time.Since(parseStart).Milliseconds()

	a.emitPPTImportProgress("analyzing")
	llmStart := time.Now()
	var raw string
	if completePPTImportModel != nil {
		raw, err = completePPTImportModel(a, string(rawDigest))
	} else {
		raw, err = a.completePPTImportJSON(string(rawDigest))
	}
	llmMS := time.Since(llmStart).Milliseconds()
	if err != nil {
		log.Printf("[ppt-import] fail category=model pages=%d bytes=%d digest_bytes=%d parse_ms=%d llm_ms=%d err=%v",
			len(digest.Slides), info.Size(), len(rawDigest), parseMS, llmMS, err)
		return PPTStyleCard{}, err
	}

	label, summary, keywords, slots, err := parsePPTImportReply(raw)
	if err != nil {
		log.Printf("[ppt-import] fail category=model pages=%d bytes=%d digest_bytes=%d reply_chars=%d parse_ms=%d llm_ms=%d err=%v",
			len(digest.Slides), info.Size(), len(rawDigest), len([]rune(raw)), parseMS, llmMS, err)
		return PPTStyleCard{}, err
	}
	return a.saveImportedPPTStyle(path, digest, slots, label, summary, keywords, info.Size(), len(rawDigest), parseMS, llmMS, started)
}

// ImportPPTStyleWithSlots validates and registers a .pptx using caller-provided
// slots (for example, after the agent inspected representative slides with
// preview_pptx), skipping the internal import LLM call.
func (a *App) ImportPPTStyleWithSlots(path, label, summary string, keywords []string, slots pptx.ImportedSlotMap) (PPTStyleCard, error) {
	started := time.Now()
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
	parseStart := time.Now()
	digest, err := pptx.BuildImportDigest(path)
	if err != nil {
		logPPTImportFail(importFailCategory(err))
		return PPTStyleCard{}, err
	}
	parseMS := time.Since(parseStart).Milliseconds()
	return a.saveImportedPPTStyle(path, digest, slots, label, summary, keywords, info.Size(), 0, parseMS, 0, started)
}

func (a *App) saveImportedPPTStyle(path string, digest pptx.ImportDigest, slots pptx.ImportedSlotMap, label, summary string, keywords []string, fileBytes int64, digestBytes int, parseMS, llmMS int64, started time.Time) (PPTStyleCard, error) {
	slots = normalizePPTImportSlots(slots, digest)
	if err := pptx.ValidateImportedSlotMap(slots, digest); err != nil {
		log.Printf("[ppt-import] fail category=slots pages=%d bytes=%d digest_bytes=%d parse_ms=%d llm_ms=%d err=%v",
			len(digest.Slides), fileBytes, digestBytes, parseMS, llmMS, err)
		return PPTStyleCard{}, err
	}
	label = strings.TrimSpace(label)
	summary = strings.TrimSpace(summary)
	if label == "" {
		stem := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		label = clipPPTImportRunes(strings.TrimSpace(stem), 16)
	}
	if len([]rune(label)) > 16 {
		label = clipPPTImportRunes(label, 16)
	}
	if len([]rune(summary)) > 80 {
		summary = clipPPTImportRunes(summary, 80)
	}
	var err error
	keywords, err = cleanImportKeywords(keywords, label)
	if err != nil {
		logPPTImportFail("validate")
		return PPTStyleCard{}, err
	}

	a.emitPPTImportProgress("saving")
	saveStart := time.Now()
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
	saveMS := time.Since(saveStart).Milliseconds()
	card := PPTStyleCard{
		ID: saved.ID, Label: saved.Label, Summary: saved.Summary,
		Keywords: saved.Keywords, Builtin: false, CoverDark: saved.CoverDark,
	}
	contentPages := 0
	for _, slide := range slots.Slides {
		if slide.Role == "content" {
			contentPages++
		}
	}
	log.Printf("[ppt-import] ok id=%s pages=%d bytes=%d digest_bytes=%d content_pages=%d parse_ms=%d llm_ms=%d save_ms=%d total_ms=%d",
		saved.ID, len(digest.Slides), fileBytes, digestBytes, contentPages, parseMS, llmMS, saveMS, time.Since(started).Milliseconds())
	return card, nil
}

func (a *App) emitPPTImportProgress(stage string) {
	if a == nil || a.ctx == nil {
		return
	}
	a.emitEvent("ppt-import:progress", map[string]string{"stage": stage})
}

func clipPPTImportRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return strings.TrimSpace(string(r[:max]))
}

// buildPPTImportModelDigest produces a leaner copy of the digest for the LLM:
// stock placeholder shapes and non-replaceable decorative pictures (logo/qr/icon)
// are omitted while keeping each remaining item's original Index intact, and
// long sample paragraphs are clipped to pptImportPromptTextRunes to cut latency
// and tokens.
func buildPPTImportModelDigest(digest pptx.ImportDigest) pptx.ImportDigest {
	indices := selectRepresentativeImportSlides(digest.Slides, pptImportMaxModelSlides)
	out := pptx.ImportDigest{
		SlideWidthEMU:  digest.SlideWidthEMU,
		SlideHeightEMU: digest.SlideHeightEMU,
		Slides:         make([]pptx.ImportDigestSlide, 0, len(indices)),
	}
	for _, idx := range indices {
		slide := digest.Slides[idx]
		view := pptx.ImportDigestSlide{
			Index:      slide.Index,
			Background: slide.Background,
			Tables:     slide.Tables,
			Charts:     slide.Charts,
			Shapes:     make([]pptx.ImportDigestShape, 0, len(slide.Shapes)),
		}
		for _, pic := range slide.Pictures {
			if pic.Class == "logo" || pic.Class == "qr" || pic.Class == "icon" {
				continue
			}
			view.Pictures = append(view.Pictures, pic)
		}
		for _, shape := range slide.Shapes {
			if shape.StockPlaceholder || shape.RepeatedChrome {
				continue
			}
			clipped := make([]string, len(shape.Paragraphs))
			hasText := false
			for i, p := range shape.Paragraphs {
				compact := strings.Join(strings.Fields(p), " ")
				if compact != "" {
					hasText = true
				}
				clipped[i] = clipPPTImportRunes(compact, pptImportPromptTextRunes)
			}
			if !hasText {
				continue
			}
			shape.Paragraphs = clipped
			view.Shapes = append(view.Shapes, shape)
		}
		out.Slides = append(out.Slides, view)
	}
	return out
}

// selectRepresentativeImportSlides keeps all slides when the deck fits within
// limit, or picks a diverse representative subset (preserving order) for large
// finished PPTs so the import model stays fast and focused on distinct layouts.
func selectRepresentativeImportSlides(slides []pptx.ImportDigestSlide, limit int) []int {
	n := len(slides)
	if n <= limit || limit <= 0 {
		out := make([]int, n)
		for i := range slides {
			out[i] = i
		}
		return out
	}
	chosen := make(map[int]bool, limit)
	add := func(i int) bool {
		if i < 0 || i >= n || chosen[i] || len(chosen) >= limit {
			return false
		}
		chosen[i] = true
		return true
	}
	// Always keep cover/TOC candidates at the front and closing candidate at the end.
	add(0)
	add(1)
	add(n - 1)
	// First pass: one slide per distinct layout signature (background + rich slots + shape bucket).
	seenSig := make(map[string]bool)
	for i := 2; i < n-1 && len(chosen) < limit; i++ {
		s := slides[i]
		hasHero := false
		for _, pic := range s.Pictures {
			if pic.Class == "hero" || pic.Class == "other" {
				hasHero = true
				break
			}
		}
		contentShapes := 0
		for _, sh := range s.Shapes {
			if !sh.StockPlaceholder && !sh.RepeatedChrome {
				contentShapes++
			}
		}
		sig := fmt.Sprintf("%s|t%v|c%v|p%v|s%d", s.Background, len(s.Tables) > 0, len(s.Charts) > 0, hasHero, contentShapes/3)
		if !seenSig[sig] {
			seenSig[sig] = true
			add(i)
		}
	}
	// Second pass: evenly sample remaining slots if still under limit.
	if len(chosen) < limit && n > 3 {
		rem := limit - len(chosen)
		step := float64(n-3) / float64(rem)
		for k := 0; k < rem && len(chosen) < limit; k++ {
			idx := 2 + int(float64(k)*step)
			if idx >= n-1 {
				idx = n - 2
			}
			if !add(idx) {
				for offset := 1; offset < n-3; offset++ {
					cand := 2 + ((idx - 2 + offset) % (n - 3))
					if add(cand) {
						break
					}
				}
			}
		}
	}
	out := make([]int, 0, len(chosen))
	for i := 0; i < n; i++ {
		if chosen[i] {
			out = append(out, i)
		}
	}
	return out
}

// normalizePPTImportSlots repairs minor, unambiguous model slips before strict
// ValidateImportedSlotMap runs so valid templates aren't rejected over formatting.
func normalizePPTImportSlots(slots pptx.ImportedSlotMap, digest pptx.ImportDigest) pptx.ImportedSlotMap {
	if len(slots.Slides) == 0 {
		return slots
	}
	seenSlide := make(map[int]bool, len(slots.Slides))
	seenSingletonRole := map[string]bool{}
	out := pptx.ImportedSlotMap{Slides: make([]pptx.ImportedSlideSlot, 0, len(slots.Slides))}
	for _, slide := range slots.Slides {
		if slide.Index < 0 || slide.Index >= len(digest.Slides) || seenSlide[slide.Index] {
			continue
		}
		seenSlide[slide.Index] = true
		slide.Role = canonicalImportSlideRole(slide.Role)
		if slide.Role == "cover" || slide.Role == "toc" || slide.Role == "closing" {
			if seenSingletonRole[slide.Role] {
				slide.Role = "content"
			} else {
				seenSingletonRole[slide.Role] = true
			}
		}
		if clone := canonicalImportClone(slide.Role); clone != "" {
			slide.Clone = clone
		}
		view := digest.Slides[slide.Index]
		if slide.Background != "" && !digestSlideHasMedia(view, slide.Background) {
			slide.Background = ""
		}
		texts := make([]pptx.ImportedTextSlot, 0, len(slide.Texts))
		seenText := map[[2]int]bool{}
		for _, t := range slide.Texts {
			if !t.Fill {
				continue
			}
			if t.Shape < 0 || t.Shape >= len(view.Shapes) {
				continue
			}
			sh := view.Shapes[t.Shape]
			if sh.StockPlaceholder || t.Paragraph < 0 || t.Paragraph >= len(sh.Paragraphs) {
				continue
			}
			key := [2]int{t.Shape, t.Paragraph}
			if seenText[key] {
				continue
			}
			seenText[key] = true
			t.Slot = canonicalImportTextSlot(t.Slot)
			t.Template = strings.TrimSpace(t.Template)
			if t.Template == "" && !isKnownImportTextSlot(t.Slot) {
				t.Slot = "body"
			}
			t.Sample = ""
			texts = append(texts, t)
		}
		slide.Texts = texts

		tables := make([]pptx.ImportedTableSlot, 0, len(slide.Tables))
		seenTable := map[int]bool{}
		for _, tb := range slide.Tables {
			if !tb.Fill || tb.Table < 0 || tb.Table >= len(view.Tables) || seenTable[tb.Table] {
				continue
			}
			seenTable[tb.Table] = true
			tb.Sample = ""
			tables = append(tables, tb)
		}
		slide.Tables = tables

		charts := make([]pptx.ImportedChartSlot, 0, len(slide.Charts))
		seenChart := map[int]bool{}
		for _, ch := range slide.Charts {
			if !ch.Fill || ch.Chart < 0 || ch.Chart >= len(view.Charts) || seenChart[ch.Chart] {
				continue
			}
			seenChart[ch.Chart] = true
			ch.Sample = ""
			charts = append(charts, ch)
		}
		slide.Charts = charts

		pics := make([]pptx.ImportedPictureSlot, 0, len(slide.Pictures))
		seenPic := map[int]bool{}
		for _, p := range slide.Pictures {
			if !p.Fill || p.Picture < 0 || p.Picture >= len(view.Pictures) || seenPic[p.Picture] {
				continue
			}
			// Guardrail: never let the model accidentally turn a logo/QR/icon into
			// a replaceable photo slot (which gets deleted when no image is supplied).
			cls := view.Pictures[p.Picture].Class
			if cls == "logo" || cls == "qr" || cls == "icon" {
				continue
			}
			seenPic[p.Picture] = true
			p.Sample = ""
			pics = append(pics, p)
		}
		slide.Pictures = pics
		out.Slides = append(out.Slides, slide)
	}
	if len(digest.Slides) == 1 && len(out.Slides) == 1 && out.Slides[0].Index == 0 && out.Slides[0].Role != "content" {
		out.Slides[0].Role = "content"
		out.Slides[0].Clone = "per_content"
	}
	return out
}

func canonicalImportSlideRole(role string) string {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "cover", "title", "cover_slide", "front":
		return "cover"
	case "toc", "agenda", "outline", "contents", "table_of_contents":
		return "toc"
	case "section", "divider", "chapter", "part", "transition":
		return "section"
	case "content", "body", "detail", "slide", "main":
		return "content"
	case "closing", "ending", "end", "thanks", "thank_you", "outro", "back":
		return "closing"
	case "fixed", "static":
		return "fixed"
	default:
		return strings.ToLower(strings.TrimSpace(role))
	}
}

func canonicalImportClone(role string) string {
	switch role {
	case "cover", "toc", "closing", "fixed":
		return "once"
	case "section":
		return "per_section"
	case "content":
		return "per_content"
	default:
		return ""
	}
}

func canonicalImportTextSlot(slot string) string {
	switch strings.ToLower(strings.TrimSpace(slot)) {
	case "heading", "main_title", "slide_title", "page_title":
		return "title"
	case "subheading", "sub_title":
		return "subtitle"
	case "author", "presenter":
		return "speaker"
	case "department", "org", "company":
		return "dept"
	case "chapter_title", "part_title":
		return "section_title"
	case "chapter_index", "part_index", "section_num":
		return "section_index"
	case "content", "bullet", "bullets", "text", "description", "summary", "caption", "item", "list_item", "paragraph":
		return "body"
	case "tag", "label", "eyebrow", "badge", "category":
		return "kicker"
	case "agenda_item", "agenda", "toc":
		return "toc_item"
	case "time", "year":
		return "date"
	default:
		return strings.ToLower(strings.TrimSpace(slot))
	}
}

func isKnownImportTextSlot(slot string) bool {
	switch slot {
	case "title", "subtitle", "date", "toc_item", "section_title", "section_index", "body", "kicker", "speaker", "dept":
		return true
	default:
		return false
	}
}

func digestSlideHasMedia(slide pptx.ImportDigestSlide, name string) bool {
	if slide.Background == name {
		return true
	}
	for _, pic := range slide.Pictures {
		if pic.Media == name {
			return true
		}
	}
	return false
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
	style.CoverDark = pptx.DetectImportedCoverDark(tmp, slots)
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

// parsePPTImportReply inspects the visible content channel before falling back
// to the reasoning channel (separated by styleChannelSplit), so draft JSON
// inside chain-of-thought never overrides the model's final answer.
func parsePPTImportReply(raw string) (string, string, []string, pptx.ImportedSlotMap, error) {
	var none pptx.ImportedSlotMap
	anyCutoff := false
	for _, channel := range strings.Split(raw, styleChannelSplit) {
		if styleJSONLooksCutOff(channel) {
			anyCutoff = true
		}
		objs := extractJSONObjects(channel)
		for i := len(objs) - 1; i >= 0; i-- {
			body := relaxTrailingCommas(styleJSONWithKeywordList(objs[i]))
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
	}
	if anyCutoff {
		return "", "", nil, none, fmt.Errorf("模型返回不完整，请再试一次")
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
	cfg, maxTokens := preparePPTImportModel(a.withGlobalThinkingMode(a.GetMaclawLLMConfig()))
	if strings.TrimSpace(cfg.URL) == "" || strings.TrimSpace(cfg.Model) == "" {
		return "", fmt.Errorf("请先在「大模型配置」里保存一个可用模型")
	}
	parent := context.Background()
	if a != nil && a.ctx != nil {
		parent = a.ctx
	}
	ctx, cancel := context.WithTimeout(parent, pptStyleImportTimeout)
	defer cancel()
	messages := []interface{}{
		map[string]interface{}{"role": "system", "content": pptImportSystemPrompt},
		map[string]interface{}{"role": "user", "content": digest},
	}
	return completePPTImportStreamModel(ctx, cfg, pptStyleImportHTTPClient, messages, maxTokens)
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
