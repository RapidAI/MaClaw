package guiapp

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/docgen"
)

const (
	fileCompanionPurposeHandout     = "handout"
	fileCompanionPurposeQuizSection = "quiz-section"
	fileCompanionPurposeQuizMidterm = "quiz-midterm"
	fileCompanionPurposeQuizFinal   = "quiz-final"

	fileCompanionHandoutMarker     = "<!--§§讲义"
	fileCompanionQuizSectionMarker = "<!--§§章节测试"
	fileCompanionQuizMidtermMarker = "<!--§§期中测试"
	fileCompanionQuizFinalMarker   = "<!--§§期末测试"

	// fileCompanionQuizAnswerSeparator splits the student paper from the
	// answer key. The student PDF contains only the part before it.
	fileCompanionQuizAnswerSeparator = "<!-- 答案开始 -->"
)

func fileCompanionTeachingKind(purpose string) string {
	switch strings.ToLower(strings.TrimSpace(purpose)) {
	case fileCompanionPurposeHandout:
		return "handout"
	case fileCompanionPurposeQuizSection:
		return "quiz-section"
	case fileCompanionPurposeQuizMidterm:
		return "quiz-midterm"
	case fileCompanionPurposeQuizFinal:
		return "quiz-final"
	default:
		return ""
	}
}

func fileCompanionIsTeachingPurpose(purpose string) bool {
	return fileCompanionTeachingKind(purpose) != ""
}

func fileCompanionTeachingMarker(kind string) string {
	switch kind {
	case "handout":
		return fileCompanionHandoutMarker
	case "quiz-section":
		return fileCompanionQuizSectionMarker
	case "quiz-midterm":
		return fileCompanionQuizMidtermMarker
	case "quiz-final":
		return fileCompanionQuizFinalMarker
	default:
		return ""
	}
}

func fileCompanionResultKindFromUserText(raw string) string {
	for _, kind := range []string{"handout", "quiz-section", "quiz-midterm", "quiz-final"} {
		if marker := fileCompanionTeachingMarker(kind); marker != "" && strings.Contains(raw, marker) {
			return kind
		}
	}
	if strings.Contains(raw, fileCompanionPaperMarker) {
		return "paper"
	}
	return ""
}

func fileCompanionResultLabel(kind string) string {
	switch kind {
	case "handout":
		return "已生成讲义"
	case "quiz-section":
		return "已生成章节测试题"
	case "quiz-midterm":
		return "已生成期中测试题"
	case "quiz-final":
		return "已生成期末测试题"
	default:
		return "已生成论文解读"
	}
}

func fileCompanionTeachingVisibleText(kind, raw string) string {
	raw = strings.ReplaceAll(strings.TrimSpace(raw), "\r\n", "\n")
	if idx := strings.Index(raw, "<!--"); idx >= 0 {
		raw = strings.TrimSpace(raw[:idx])
	}
	// Generous cap: a handout may carry the reader's selected excerpt, and
	// the model needs all of it.
	runes := []rune(raw)
	if len(runes) > 4000 {
		raw = string(runes[:4000])
	}
	if raw != "" {
		return raw
	}
	switch kind {
	case "handout":
		return "生成讲义"
	case "quiz-section":
		return "生成章节测试题"
	case "quiz-midterm":
		return "生成期中测试题"
	default:
		return "生成期末测试题"
	}
}

func fileCompanionTeachingPrompt(kind, name string) string {
	label := fileCompanionResultLabel(kind)
	return "你是文件伴读。只讨论当前打开的这一份文档：" + name + "。不要使用工具（包括 pdf_generate），不要编造文中没有的事实。宿主会把你的正文做成 PDF，并在聊天里显示「" + label + "」。正文只写下面的结构，不要在末尾再写已经生成了 PDF。用 Markdown 按下面各节的顺序写，不要增删小节；正文直接从第一节开始，不要写一级标题（# 行）——文档名和「讲义」字样已经印在封面上，正文不必重复。" + fileCompanionTeXMathRule
}

func fileCompanionTeachingInstruction(kind string) string {
	quizRule := "试卷正文里不要出现答案、提示或解析。选择题的正确答案要自然打乱，分布均衡，不出现连续相同的选项，不使用「以上都对 / 都不对」。如果题干或选项需要原文引用，尽量改写表述，避免读者只凭原书关键词就能翻到答案。\n" +
		"试卷正文结束后，单独一行写 " + fileCompanionQuizAnswerSeparator + "，再写「## 参考答案与评分标准」，按题号逐题给出，并尽量标注文档中的章节或页码：客观题（选择、判断、填空）给标准答案与一句话解析；主观题（简答、名词解释、计算、推导、证明、论述、案例分析、综合应用）除参考答案外还要给评分标准——按该大题的总分值把得分点拆开（如「结论 2 分、关键步骤各 2 分、代入数据 1 分」），让学生能对照自测给分。标记之前绝不出现答案，标记之后只写答案、解析与评分标准。宿主会据此生成「学生卷（无答案）」和「完整版（答案与评分标准在最后）」两份 PDF。"
	// 主流高校期末试卷的标准题型：按学科取舍，大题带分值，小题全卷连续编号。
	quizTypes := "题型按主流高校试卷的标准题型出，根据文档学科选择：\n" +
		"- 通用必选：单项选择题、判断题、填空题、简答题；多项选择题在客观题为主时加入，题干注明「至少有两个正确选项」；\n" +
		"- 理工科再加：计算题、推导题、证明题、综合应用题；\n" +
		"- 人文社科、医学、管理再加：名词解释、论述题、案例分析题。\n" +
		"大题用「## 一、单项选择题」形式的二级标题，标题内注明每题分值与该大题总分值（如「每题 3 分，共 30 分」）；小题用「1. 」起始的有序列表，编号全卷连续；跨章节综合题放在最后的大题。"
	switch kind {
	case "handout":
		return strings.TrimSpace(`
请根据当前文档生成一份方便读者自学的讲义，只使用当前文档里的内容，不要编造文档没有的知识点。读者是第一次自学这份材料的人，复杂概念要讲清楚「为什么需要它、它解决什么问题、和邻近概念有什么区别」。
讲义要配原文中的相关插图：用户消息末尾若有图片清单（图N 编号、图题与路径），在讲到对应概念的小节里单独一行写 ![图N](清单里的路径)，让宿主把原图嵌入 PDF；只放与当前小节内容直接相关的图，每张图紧跟它讲解的内容，不要集中堆在文末，也不要编造清单里没有的图。
用 Markdown 按以下各节顺序写（各节都是二级标题）：

## 本讲导读
- 学习目标：3–5 条
- 前置知识：需要先掌握的概念
- 在全文中的位置：这一讲与前后内容的关系

## 概念路线图
用文字列出概念之间的依赖顺序，使用 → 或编号，不要使用代码块。

## 逐节精讲
按文档原有的节或主题展开。每个概念都尽量写清：
- 直觉引入：用日常语言说明它要解决什么问题
- 定义与公式：写出定义和公式，逐个解释符号含义
- 例子与反例：至少一个例子，能举出反例时也给出
- 常见误区：最容易理解错的地方
- 自测一问：只问问题，不给答案

## 难点放大
挑 3–5 个最抽象或最容易混淆的概念，讲清它们为什么这样定义、怎么想到的、与相似概念的区别。

## 公式速查表
用表格汇总主要公式，列出公式、含义和使用条件。

## 例题精解
给出 2–4 道例题的完整推导或解答过程，并在每一步说明依据。

## 本讲小结与自测答案
先写本讲小结，再把「逐节精讲」中的自测问题集中列出答案与提示。自测答案只能放在这一节，前面不要出现。

` + fileCompanionTeXMathRule)
	case "quiz-section":
		return strings.TrimSpace("请根据当前文档以及用户消息中指定的章节范围出一份章节测试题。只考指定章节的知识点，不要编造文档没有的内容。如果指定了题量就按题量出，按知识点覆盖在下列题型间分配：\n" + quizTypes + "\n" + quizRule + "\n" + fileCompanionTeXMathRule)
	case "quiz-midterm":
		return strings.TrimSpace("请根据当前文档出一份期中测试题，只覆盖前半本的内容（大约前 50% 的章节或页码，按原文档结构均匀覆盖，不要考后半本；如果文档是一篇论文，则覆盖前半部分的核心内容）。如果用户消息指定了题量就按题量出，按下列题型分配，并包含 1–2 道跨章节综合题：\n" + quizTypes + "\n" + quizRule + "\n" + fileCompanionTeXMathRule)
	default:
		return strings.TrimSpace("请根据当前文档出一份期末测试题，覆盖全文各章。先在心里按章节篇幅和核心程度分配分值权重，不要把这个出题蓝图写进试卷。题目按知识点分布，按下列题型分配，并包含 2–3 道跨章节综合题。如果用户消息指定了题量就按题量出：\n" + quizTypes + "\n" + quizRule + "\n" + fileCompanionTeXMathRule)
	}
}

func fileCompanionTeachingUserTurn(canonical, kind, visible string) string {
	var b strings.Builder
	b.WriteString(visible)
	b.WriteString("\n\n")
	b.WriteString(fileCompanionTeachingMarker(kind))
	b.WriteString("\n\n")
	b.WriteString(agent.FilePathPromptPrefix)
	b.WriteString("\n")
	b.WriteString(canonical)
	b.WriteString("\n\n")
	b.WriteString(fileCompanionTeachingInstruction(kind))
	return b.String()
}

func fileCompanionSplitQuizMarkdown(markdown string) (student, full string) {
	full = strings.TrimSpace(markdown)
	idx := strings.Index(full, fileCompanionQuizAnswerSeparator)
	answerStart := -1
	if idx < 0 {
		// The model missed the separator but still wrote the answer heading.
		// Keep that heading out of the student paper as well.
		offset := 0
		for _, line := range strings.Split(full, "\n") {
			trim := strings.TrimSpace(line)
			if strings.HasPrefix(trim, "#") && (strings.Contains(trim, "参考答案") || strings.Contains(trim, "答案与解析")) {
				answerStart = offset
				break
			}
			offset += len(line) + 1
		}
	}
	switch {
	case idx >= 0:
		student = strings.TrimSpace(full[:idx])
		// The marker is machine-only: the full paper shows a visible rule
		// instead of a raw HTML comment line.
		full = strings.TrimSpace(full[:idx] + "\n\n---\n\n" + full[idx+len(fileCompanionQuizAnswerSeparator):])
	case answerStart >= 0:
		student = strings.TrimSpace(full[:answerStart])
	case answerStart < 0:
		student = full
	}
	if student == "" {
		student = full
	}
	return student, full
}

// fileCompanionCoverFileStem is the stem the generated FILES use: the
// document's own title when it carries one, else the file stem. The 产出物
// card and the save dialog show this name, so a textbook downloaded as
// comp1001j textbook.pdf produces handouts named by the book. The cover
// display cap does not apply here — the file keeps as much of the title as a
// Windows file name holds.
func fileCompanionCoverFileStem(canonical string) string {
	base := strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(`<>:"/\|?*`, r) {
			return -1
		}
		return r
	}, fileCompanionCoverSourceName(canonical))
	base = strings.Trim(base, " .")
	if runes := []rune(base); len(runes) > 60 {
		base = strings.TrimRight(string(runes[:60]), " .")
	}
	if strings.TrimSpace(base) == "" {
		base = fileCompanionNoteStem(canonical)
	}
	return base
}

func fileCompanionTeachingFileName(source, kind, variant string) string {
	return fileCompanionTeachingVersionName(source, kind, variant, 0)
}

// fileCompanionTeachingVersionName keeps each successful generation. Version 0
// is the historical unversioned name so an already written PDF still opens.
func fileCompanionTeachingVersionName(source, kind, variant string, version int) string {
	return fileCompanionTeachingStemVersionName(fileCompanionNoteStem(source), kind, variant, version)
}

// fileCompanionTeachingStemVersionName builds the versioned name from a bare
// stem — one that already went through fileCompanionCoverFileStem. A stem
// must not pass through fileCompanionNoteStem again: that helper strips the
// text after the last dot, which would cut a title like 「算法导论 v3.0」.
func fileCompanionTeachingStemVersionName(stem, kind, variant string, version int) string {
	suffix := ".pdf"
	if version > 1 {
		suffix = "-" + strconv.Itoa(version) + ".pdf"
	}
	switch kind {
	case "handout":
		return stem + "-讲义" + suffix
	case "quiz-section":
		return stem + "-章节测试题-" + variant + suffix
	case "quiz-midterm":
		return stem + "-期中测试题-" + variant + suffix
	default:
		return stem + "-期末测试题-" + variant + suffix
	}
}

func fileCompanionTeachingVersionTaken(dir, stem, kind string, version int, variants []string) bool {
	for _, variant := range variants {
		info, err := os.Stat(filepath.Join(dir, fileCompanionTeachingStemVersionName(stem, kind, variant, version)))
		if err == nil && !info.IsDir() {
			return true
		}
	}
	return false
}

// fileCompanionNextTeachingVersion picks a free name for this generation.
// Regenerating must not replace the PDF a previous card still points at.
func fileCompanionNextTeachingVersion(dir, stem, kind string, variants []string) int {
	version := 1
	for fileCompanionTeachingVersionTaken(dir, stem, kind, version, variants) {
		version++
		if version > 10000 {
			return version
		}
	}
	return version
}

type fileCompanionTeachingPDF struct {
	output   string
	title    string
	subtitle string
	prefix   string
	content  string
}

// fileCompanionCoverSourceTitle is the name the companion PDF covers paint as
// their hero. The handout or paper review is about this document, so the
// document names the PDF and the kind drops to the subtitle line; the old
// heroes said only 「讲义」/「论文解读」, which told the reader nothing about
// which material the file belongs to. The title is the one inside the
// document — PDF /Title or XMP dc:title, a markdown front-matter or first
// heading, the docx title style — via the same extractor the library cards
// use. A document that carries no readable title falls back to the file stem.
// A very long name is cut with an ellipsis so it stays inside the two-line
// title boxes the cover styles draw (the file name on disk keeps the stem).
func fileCompanionCoverSourceTitle(canonical string) string {
	return fileCompanionCoverCapped(fileCompanionCoverSourceName(canonical))
}

// fileCompanionCoverSourceName resolves the cover name before the display
// cap: the document's own title when one can be read, else the file stem.
// The uncapped form is what a body heading would echo, so the redundant
// heading strip compares against this.
func fileCompanionCoverSourceName(canonical string) string {
	if title, _, _, ok := fileCompanionDocumentTitle(canonical); ok {
		if trimmed := strings.TrimSpace(title); trimmed != "" {
			return trimmed
		}
	}
	return strings.Trim(strings.TrimSpace(fileCompanionPaperSourceName(canonical)), " .")
}

// fileCompanionCoverCapped trims a cover name to the two-line title boxes the
// cover styles draw, cutting with an ellipsis instead of stopping mid-word.
func fileCompanionCoverCapped(name string) string {
	if runes := []rune(name); len(runes) > 32 {
		return strings.TrimRight(string(runes[:32]), " .") + "…"
	}
	return name
}

// fileCompanionTeachingItems builds the PDFs one teaching turn publishes.
func fileCompanionTeachingItems(kind, canonical, markdown string) (items []fileCompanionTeachingPDF, variants []string) {
	source := fileCompanionCoverSourceTitle(canonical)
	if source == "" {
		source = strings.TrimPrefix(fileCompanionResultLabel(kind), "已生成")
	}
	switch kind {
	case "handout":
		return []fileCompanionTeachingPDF{{
			title:    source,
			subtitle: "讲义（自学版）",
			prefix:   "handout",
			content:  strings.TrimSpace(markdown),
		}}, []string{""}
	default:
		studentMD, fullMD := fileCompanionSplitQuizMarkdown(markdown)
		label := strings.TrimPrefix(fileCompanionResultLabel(kind), "已生成")
		return []fileCompanionTeachingPDF{
			{
				title:    source,
				subtitle: label + "（学生卷）",
				prefix:   "quiz-student",
				content:  studentMD,
			},
			{
				title:    source,
				subtitle: label + "（完整版）",
				prefix:   "quiz-full",
				content:  fullMD,
			},
		}, []string{"学生卷", "完整版"}
	}
}

// fileCompanionTeachingHeadingKey folds a heading down to comparable text:
// spaces, the punctuation a title decorates itself with, and letter case do
// not count — a model that title-cases the echoed file name must still hit.
func fileCompanionTeachingHeadingKey(s string) string {
	s = strings.Join(strings.Fields(s), "")
	s = strings.Map(func(r rune) rune {
		if strings.ContainsRune("《》「」『』（）()【】〔〕·・.。:：;；,，、-—–_!！?？", r) {
			return -1
		}
		return r
	}, s)
	return strings.ToLower(s)
}

// fileCompanionTeachingHeadingRedundant reports whether a body heading says
// nothing beyond the cover: the kind label, the document name, or both, with
// the usual （自学版）（学生卷）（完整版） decoration. A heading that carries
// real words — a chapter title, 选段讲义 — stays.
func fileCompanionTeachingHeadingRedundant(heading, kind, source string) bool {
	key := fileCompanionTeachingHeadingKey(heading)
	if key == "" {
		return false
	}
	label := fileCompanionTeachingHeadingKey(strings.TrimPrefix(fileCompanionResultLabel(kind), "已生成"))
	if label == "" {
		return false
	}
	suffixes := []string{""}
	switch kind {
	case "handout":
		suffixes = append(suffixes, "自学版")
	case "paper":
		// 论文解读 has no variant decorations; the default branch's quiz
		// suffixes would only paper over a heading no paper turn produces.
	default:
		suffixes = append(suffixes, "学生卷", "完整版")
	}
	sourceKey := fileCompanionTeachingHeadingKey(source)
	for _, suffix := range suffixes {
		for _, base := range []string{"", sourceKey} {
			for _, form := range []string{base + label, label + base} {
				if form != "" && key == form+suffix {
					return true
				}
			}
		}
	}
	return sourceKey != "" && key == sourceKey
}

// fileCompanionStripTeachingLabelHeading drops the body's first heading when
// it only repeats the cover — "# 讲义", "# <文档名> 论文解读". The old covers
// were titled with the bare kind label, and docgen's duplicate-heading strip
// absorbed the matching H1; the covers now title the document, so the same
// line would otherwise surface on page 2 above the first section. Kind is a
// teaching kind or "paper".
func fileCompanionStripTeachingLabelHeading(kind, source, markdown string) string {
	body := strings.ReplaceAll(strings.TrimSpace(markdown), "\r\n", "\n")
	body = strings.TrimPrefix(body, "\ufeff")
	lines := strings.Split(body, "\n")
	i := 0
	for i < len(lines) && strings.TrimSpace(lines[i]) == "" {
		i++
	}
	if i >= len(lines) {
		return markdown
	}
	line := strings.TrimSpace(lines[i])
	if !strings.HasPrefix(line, "# ") {
		return markdown
	}
	heading := strings.TrimSpace(strings.TrimPrefix(line, "# "))
	if !fileCompanionTeachingHeadingRedundant(heading, kind, source) {
		return markdown
	}
	rest := append(lines[:i:i], lines[i+1:]...)
	return strings.TrimSpace(strings.Join(rest, "\n"))
}

// fileCompanionStripCoverEchoHeadings drops body headings that only repeat
// what the cover shows: the kind label, the document's own title, or the file
// stem. Each strip call removes at most the first heading, so a model that
// wrote two echo lines ("# 讲义" and then the document name) loses both, and
// a real heading under them stays.
func fileCompanionStripCoverEchoHeadings(kind, canonical, markdown string) string {
	markdown = fileCompanionStripTeachingLabelHeading(kind, fileCompanionCoverSourceName(canonical), markdown)
	return fileCompanionStripTeachingLabelHeading(kind, fileCompanionPaperSourceName(canonical), markdown)
}

func (a *App) fileCompanionWriteTeachingPDFs(canonical, sessionID, requestID, kind, markdown string) (primary string, extra []FileCompanionFile, err error) {
	if a == nil {
		return "", nil, errors.New("app unavailable")
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" || strings.Contains(sessionID, "..") || strings.ContainsAny(sessionID, `/\`) {
		return "", nil, errors.New("缺少会话")
	}
	dir := filepath.Join(a.GetDataDir(), "file-companion", "results", sessionID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", nil, err
	}
	// The cover hero names the document now, so a body heading that only
	// repeats the cover — the kind label, the document title, or the file
	// name — would show up twice. Drop it before the quiz split so both
	// papers lose it.
	markdown = fileCompanionStripCoverEchoHeadings(kind, canonical, markdown)
	items, variants := fileCompanionTeachingItems(kind, canonical, markdown)
	// The output FILES carry the document title too — the 产出物 card shows
	// this name, and a download-named textbook should not name its handout.
	fileStem := fileCompanionCoverFileStem(canonical)
	version := fileCompanionNextTeachingVersion(dir, fileStem, kind, variants)
	for i := range items {
		items[i].output = filepath.Join(dir, fileCompanionTeachingStemVersionName(fileStem, kind, variants[i], version))
	}
	footerHint := "由 MaClaw 伴读生成。参考答案与评分标准在完整版的最后，学生卷不含答案。"
	if kind == "handout" {
		footerHint = "由 MaClaw 伴读生成。"
	}
	sourceAbs, _ := filepath.Abs(canonical)
	for _, item := range items {
		outAbs, _ := filepath.Abs(item.output)
		if sourceAbs != "" && strings.EqualFold(filepath.Clean(sourceAbs), filepath.Clean(outAbs)) {
			return "", nil, errors.New("不能覆盖当前文件")
		}
	}
	build := a.fileCompanionPaperBuildLock(sessionID)
	build.Lock()
	defer build.Unlock()
	stage, err := os.MkdirTemp(dir, "teaching-stage-")
	if err != nil {
		return "", nil, err
	}
	defer os.RemoveAll(stage)
	written := make([]string, len(items))
	for i, item := range items {
		temp, createErr := os.CreateTemp(stage, "teaching-*.pdf")
		if createErr != nil {
			return "", nil, createErr
		}
		tmp := temp.Name()
		if closeErr := temp.Close(); closeErr != nil {
			return "", nil, closeErr
		}
		done, genErr := docgen.GenerateToFile(docgen.Spec{
			Title:          item.title,
			Subtitle:       item.subtitle,
			Content:        item.content,
			FooterHint:     footerHint,
			Brand:          "MaClaw",
			FileNamePrefix: item.prefix,
			PaperSize:      "A4",
			Colorful:       true,
			Outline:        true,
		}, tmp)
		if genErr != nil {
			return "", nil, genErr
		}
		written[i] = done
	}
	published := make([]string, 0, len(items))
	err = a.fileCompanionPublishTurn(requestID, func() error {
		for i, item := range items {
			if pubErr := fileCompanionPublishNewFile(written[i], item.output); pubErr != nil {
				fileCompanionRemovePublished(published)
				return pubErr
			}
			published = append(published, item.output)
		}
		primary = items[len(items)-1].output
		if writeErr := fileCompanionWriteTeachingPointer(dir, kind, primary); writeErr != nil {
			fileCompanionRemovePublished(published)
			logFileCompanion("teaching record failed session=%s", sessionID)
			return writeErr
		}
		return nil
	})
	if err != nil {
		return "", nil, err
	}
	for i := 0; i < len(items)-1; i++ {
		info, statErr := os.Stat(items[i].output)
		if statErr != nil || info.IsDir() {
			continue
		}
		extra = append(extra, FileCompanionFile{Label: filepath.Base(items[i].output), Path: items[i].output, Size: info.Size()})
	}
	// Count after the model turn is stored. A failed generation never reaches
	// here, so the pointer stays on the last PDF that actually landed.
	// The PDF card counts only this kind. The student paper rides the shared
	// file manifest, which counts every stored assistant bubble, so that
	// ordinal is the global one. An empty count means the card has no bubble
	// yet — do not invent 1.
	if kindOrdinal := a.fileCompanionTeachingAnswerOrdinal(sessionID, kind); kindOrdinal > 0 {
		a.fileCompanionRecordTeachingTurn(sessionID, kind, kindOrdinal)
	}
	if len(extra) > 0 {
		if fileOrdinal := a.fileCompanionTeachingFileOrdinal(sessionID); fileOrdinal > 0 {
			for _, file := range extra {
				a.fileCompanionRecordGeneratedFile(sessionID, file, fileOrdinal)
			}
		}
	}
	return primary, extra, nil
}

// fileCompanionPublishNewFile moves a staged PDF onto a name that must not
// already exist. A unique name means a failed later file cannot replace an
// earlier generation, and a partial publish can be deleted without touching
// the previous card.
func fileCompanionPublishNewFile(src, dst string) error {
	if _, err := os.Stat(dst); err == nil {
		return fmt.Errorf("教学文件已存在: %s", filepath.Base(dst))
	} else if !os.IsNotExist(err) {
		return err
	}
	return os.Rename(src, dst)
}

func fileCompanionRemovePublished(paths []string) {
	for _, path := range paths {
		_ = os.Remove(path)
	}
}

func fileCompanionWriteTeachingPointer(dir, kind, primary string) error {
	pointer := filepath.Join(dir, "latest-"+kind+".txt")
	tmp, err := os.CreateTemp(dir, "latest-"+kind+"-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write([]byte(primary)); err != nil {
		_ = tmp.Close()
		_ = os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	return os.Rename(name, pointer)
}

// fileCompanionTeachingAnswerOrdinal is the 1-based assistant bubble of this
// kind that the generation belongs to. It counts the same pairs a reopened
// window attaches a card to: a user row of this kind followed by an assistant
// row that already has text. Ordinary answers and other teaching kinds do not
// move the count. The teaching turn is already in memory, so this is the
// current bubble, not the next one.
func (a *App) fileCompanionTeachingAnswerOrdinal(sessionID, kind string) int {
	if a == nil || a.fileCompanionHandler() == nil || a.fileCompanionHandler().memory == nil {
		return 0
	}
	messages := fileCompanionDisplayMessages(a.fileCompanionHandler().memory.Load("file-companion:"+sessionID), nil)
	return fileCompanionTeachingKindCount(messages, kind)
}

// fileCompanionTeachingFileOrdinal is the 1-based stored assistant bubble the
// student paper belongs to. It matches fileCompanionAttachGeneratedFiles,
// which counts every bubble that carries text, not only this teaching kind.
// An empty count means the card has no bubble yet.
func (a *App) fileCompanionTeachingFileOrdinal(sessionID string) int {
	if a == nil || a.fileCompanionHandler() == nil || a.fileCompanionHandler().memory == nil {
		return 0
	}
	n := 0
	for _, message := range fileCompanionDisplayMessages(a.fileCompanionHandler().memory.Load("file-companion:"+sessionID), nil) {
		if message.Role == "assistant" && strings.TrimSpace(message.Text) != "" {
			n++
		}
	}
	return n
}

// fileCompanionTeachingKindCount is how many stored answers of one kind a
// restored window can see. An assistant row with no text is a failed press
// and does not count.
func fileCompanionTeachingKindCount(messages []FileCompanionMessage, kind string) int {
	n := 0
	for i := 0; i < len(messages)-1; i++ {
		if messages[i].Role != "user" || messages[i].ResultKind != kind || messages[i+1].Role != "assistant" {
			continue
		}
		if strings.TrimSpace(messages[i+1].Text) == "" && messages[i+1].ResultPath == "" {
			continue
		}
		n++
	}
	return n
}

func (a *App) fileCompanionRecordTeachingTurn(sessionID, kind string, n int) {
	if a == nil || n < 1 {
		return
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" || strings.Contains(sessionID, "..") || strings.ContainsAny(sessionID, `/\`) {
		return
	}
	dir := filepath.Join(a.GetDataDir(), "file-companion", "results", sessionID)
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return
	}
	if err := fileCompanionWriteTurnPointer(dir, kind, n); err != nil {
		logFileCompanion("teaching turn record failed session=%s", sessionID)
	}
}

func fileCompanionWriteTurnPointer(dir, kind string, n int) error {
	pointer := filepath.Join(dir, "latest-turn-"+kind+".txt")
	tmp, err := os.CreateTemp(dir, "latest-turn-"+kind+"-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write([]byte(strconv.Itoa(n))); err != nil {
		_ = tmp.Close()
		_ = os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	return os.Rename(name, pointer)
}

func (a *App) fileCompanionAttachTeachingResults(sessionID string, messages []FileCompanionMessage) []FileCompanionMessage {
	if a == nil || len(messages) == 0 {
		return messages
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" || strings.Contains(sessionID, "..") || strings.ContainsAny(sessionID, `/\`) {
		return messages
	}
	dir := filepath.Join(a.GetDataDir(), "file-companion", "results", sessionID)
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return messages
	}
	for _, kind := range []string{"handout", "quiz-section", "quiz-midterm", "quiz-final"} {
		raw, err := os.ReadFile(filepath.Join(dir, "latest-"+kind+".txt"))
		if err != nil {
			continue
		}
		pdf := fileCompanionPaperInside(dir, string(raw))
		if pdf == "" {
			continue
		}
		index := 0
		if rawTurn, turnErr := os.ReadFile(filepath.Join(dir, "latest-turn-"+kind+".txt")); turnErr == nil {
			if parsed, parseErr := strconv.Atoi(strings.TrimSpace(string(rawTurn))); parseErr == nil && parsed > 0 {
				index = parsed
			}
		}
		chosen := fileCompanionTeachingAttachIndex(messages, kind, index)
		if chosen < 0 {
			continue
		}
		messages[chosen].ResultPath = pdf
		messages[chosen].Text = fileCompanionResultLabel(kind)
	}
	return messages
}

// fileCompanionTeachingAttachIndex is the assistant bubble that owns the latest
// PDF of one kind. The pointer counts only turns of this kind whose answer was
// stored. A later press that failed is a user row without that answer, so it
// must not take the card. A pointer past the stored answers is stale and must
// not fall back onto an earlier card. A missing pointer keeps the last complete
// pair, which is how older sessions without latest-turn-*.txt still reopen.
func fileCompanionTeachingAttachIndex(messages []FileCompanionMessage, kind string, index int) int {
	chosen := -1
	seen := 0
	for i := 0; i < len(messages)-1; i++ {
		if messages[i].Role != "user" || messages[i].ResultKind != kind || messages[i+1].Role != "assistant" {
			continue
		}
		if strings.TrimSpace(messages[i+1].Text) == "" && messages[i+1].ResultPath == "" {
			continue
		}
		seen++
		if index == 0 || seen == index {
			chosen = i + 1
			if index != 0 {
				break
			}
		}
	}
	if index > 0 && seen < index {
		return -1
	}
	return chosen
}

func (a *App) fileCompanionDeliverTeaching(canonical, sessionID, userID, requestID, purpose string, resp *IMAgentResponse) error {
	if a.fileCompanionChatStopped(requestID) {
		return a.fileCompanionFinishCancelledTurn(sessionID, userID, requestID, resp)
	}
	if resp == nil {
		logFileCompanion("turn end session=%s empty", sessionID)
		return errors.New("empty response")
	}
	if strings.TrimSpace(resp.Error) != "" {
		logFileCompanion("turn end session=%s error", sessionID)
		a.emitFileCompanionTurn(requestID, userID, resp)
		return errors.New(resp.Error)
	}
	reply := strings.TrimSpace(resp.Text)
	if reply == "" {
		resp.Error = "没有得到生成内容"
		logFileCompanion("turn end session=%s error", sessionID)
		a.emitFileCompanionTurn(requestID, userID, resp)
		return errors.New(resp.Error)
	}
	kind := fileCompanionTeachingKind(purpose)
	if kind == "" {
		resp.Error = "不支持的生成类型"
		a.emitFileCompanionTurn(requestID, userID, resp)
		return errors.New(resp.Error)
	}
	primary, extra, err := a.fileCompanionWriteTeachingPDFs(canonical, sessionID, requestID, kind, reply)
	if errors.Is(err, errFileCompanionTurnCancelled) {
		return a.fileCompanionFinishCancelledTurn(sessionID, userID, requestID, resp)
	}
	if err != nil {
		resp.Error = err.Error()
		resp.LocalFilePath = ""
		resp.FileCompanionFiles = nil
		logFileCompanion("turn end session=%s teaching-pdf-failed", sessionID)
		a.emitFileCompanionTurn(requestID, userID, resp)
		return err
	}
	resp.LocalFilePath = primary
	resp.Text = fileCompanionResultLabel(kind)
	resp.FileCompanionFiles = extra
	a.emitFileCompanionTurn(requestID, userID, resp)
	logFileCompanion("turn end session=%s teaching-pdf", sessionID)
	return nil
}
