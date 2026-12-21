// Package docx writes Word (.docx) documents natively through GoWord's OOXML
// writer under a coursework-shaped document model. It is the write
// counterpart of the docx half of agent's officeread, the same role
// corelib/pptx plays for decks and corelib/excel for spreadsheets.
package docx

import (
	"errors"
	"fmt"
	"strings"
)

// Payload bounds. A coursework essay is tens of blocks; these caps keep a
// hallucinating model or a hostile caller from building an unbounded package.
const (
	MaxBlocks         = 512
	MaxBlockTextBytes = 64 << 10
	MaxTotalTextBytes = 1 << 20
	MaxTitleBytes     = 4 << 10
	MaxBylineBytes    = 4 << 10
)

// Block types accepted in Document.Blocks. heading1/2/3 are the article's
// own section headings (黑体加粗); para is body prose (宋体, first-line
// indent, 1.25 line spacing); bullet is an indented list line.
const (
	BlockHeading1 = "heading1"
	BlockHeading2 = "heading2"
	BlockHeading3 = "heading3"
	BlockPara     = "para"
	BlockBullet   = "bullet"
)

// aliases accepted for Block.Type so the model-facing schema can use the
// same vocabulary as write_pptx ("h2", "paragraph", "list").
var blockTypeAliases = map[string]string{
	"h1":        BlockHeading1,
	"heading":   BlockHeading1,
	"h2":        BlockHeading2,
	"heading2":  BlockHeading2,
	"h3":        BlockHeading3,
	"heading3":  BlockHeading3,
	"para":      BlockPara,
	"paragraph": BlockPara,
	"body":      BlockPara,
	"text":      BlockPara,
	"bullet":    BlockBullet,
	"list":      BlockBullet,
	"li":        BlockBullet,
}

// Document is the structured representation of a Word document.
type Document struct {
	// Title is the article headline: 黑体, bold, centered. Word convention
	// (四号 for coursework essays) is 14pt; override via Style.TitleSizePt.
	Title string `json:"title,omitempty"`
	// Byline is the line under the title (学院 学号 姓名): 宋体, centered.
	Byline string `json:"byline,omitempty"`
	// Blocks is the ordered body content.
	Blocks []Block `json:"blocks"`
	// Style carries the per-document overrides. Zero fields fall back to
	// the Chinese-coursework defaults.
	Style Style `json:"style,omitempty"`
}

// Block is one body paragraph. Type selects the paragraph role; Text is the
// content.
type Block struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// Style overrides the built-in document defaults. Sizes are points; spacing
// is the line-spacing multiple (1.25 → w:line 300, lineRule auto).
type Style struct {
	TitleFont     string  `json:"title_font,omitempty"`
	TitleSizePt   float64 `json:"title_size_pt,omitempty"`
	BodyFont      string  `json:"body_font,omitempty"`
	BodySizePt    float64 `json:"body_size_pt,omitempty"`
	HeadingFont   string  `json:"heading_font,omitempty"`
	LineSpacing   float64 `json:"line_spacing,omitempty"`
	NoFirstIndent bool    `json:"no_first_indent,omitempty"`
}

// resolvedStyle folds a Style over the built-in defaults. The defaults match
// the coursework contract this writer exists for: title 四号黑体加粗居中,
// byline 小四宋体居中, headings 小四黑体加粗, body 小四宋体 行距1.25 首行缩进两字.
func resolvedStyle(style Style) resolvedFonts {
	out := resolvedFonts{
		titleFont:   "黑体",
		titleSize:   14, // 四号
		bodyFont:    "宋体",
		bodySize:    12, // 小四
		headingFont: "黑体",
		spacing:     1.25,
		indent:      true,
	}
	if strings.TrimSpace(style.TitleFont) != "" {
		out.titleFont = strings.TrimSpace(style.TitleFont)
	}
	if style.TitleSizePt > 0 && style.TitleSizePt <= 72 {
		out.titleSize = style.TitleSizePt
	}
	if strings.TrimSpace(style.BodyFont) != "" {
		out.bodyFont = strings.TrimSpace(style.BodyFont)
	}
	if style.BodySizePt > 0 && style.BodySizePt <= 72 {
		out.bodySize = style.BodySizePt
	}
	if strings.TrimSpace(style.HeadingFont) != "" {
		out.headingFont = strings.TrimSpace(style.HeadingFont)
	}
	if style.LineSpacing > 0 && style.LineSpacing <= 5 {
		out.spacing = style.LineSpacing
	}
	if style.NoFirstIndent {
		out.indent = false
	}
	return out
}

type resolvedFonts struct {
	titleFont   string
	titleSize   float64
	bodyFont    string
	bodySize    float64
	headingFont string
	spacing     float64
	indent      bool
}

// latinFontFor maps a CJK typeface to the Latin typeface the run uses for
// ASCII text. Chinese documents pair 宋体 with Times New Roman and 黑体 with
// Arial; a Latin font name passes through unchanged.
func latinFontFor(font string) string {
	switch font {
	case "宋体", "SimSun":
		return "Times New Roman"
	case "黑体", "SimHei":
		return "Arial"
	case "楷体", "KaiTi":
		return "Times New Roman"
	case "仿宋", "FangSong":
		return "Times New Roman"
	case "微软雅黑", "Microsoft YaHei":
		return "Microsoft YaHei"
	default:
		return font
	}
}

// validate bounds and shapes the document before any zip bytes are built.
// Blank blocks are tolerated here and dropped by the writer, so a trailing
// placeholder block cannot fail an otherwise complete essay.
func validate(doc Document) error {
	if len(doc.Title) > MaxTitleBytes {
		return fmt.Errorf("docx_title_too_large: %d > %d bytes", len(doc.Title), MaxTitleBytes)
	}
	if len(doc.Byline) > MaxBylineBytes {
		return fmt.Errorf("docx_byline_too_large: %d > %d bytes", len(doc.Byline), MaxBylineBytes)
	}
	if len(doc.Blocks) > MaxBlocks {
		return fmt.Errorf("docx_blocks_too_many: %d > %d", len(doc.Blocks), MaxBlocks)
	}
	total := len(doc.Title) + len(doc.Byline)
	hasText := strings.TrimSpace(doc.Title) != "" || strings.TrimSpace(doc.Byline) != ""
	for i, block := range doc.Blocks {
		if len(block.Text) > MaxBlockTextBytes {
			return fmt.Errorf("docx_block_text_too_large: block %d is %d bytes > %d", i+1, len(block.Text), MaxBlockTextBytes)
		}
		total += len(block.Text)
		if strings.TrimSpace(block.Text) != "" {
			hasText = true
		}
	}
	if total > MaxTotalTextBytes {
		return fmt.Errorf("docx_document_too_large: %d > %d bytes", total, MaxTotalTextBytes)
	}
	if !hasText {
		return errors.New("docx_outline_empty: title 与 blocks 不能同时为空")
	}
	return nil
}

// blockText returns the effective text of a block (blank blocks are dropped
// by the writer rather than shipped as blank paragraphs).
func blockText(block Block) string {
	return strings.TrimSpace(block.Text)
}

// normalizeBlockType resolves aliases and falls back to body prose for an
// unrecognized type, so a model-invented kind still renders its text instead
// of vanishing.
func normalizeBlockType(block Block) string {
	kind := strings.ToLower(strings.TrimSpace(block.Type))
	if resolved, ok := blockTypeAliases[kind]; ok {
		kind = resolved
	}
	if kind != BlockHeading1 && kind != BlockHeading2 && kind != BlockHeading3 && kind != BlockBullet {
		kind = BlockPara
	}
	return kind
}

// spacingLine converts a line-spacing multiple into w:line twentieths of a
// point under lineRule=auto (240 per single line).
func spacingLine(spacing float64) int {
	value := int(spacing*240 + 0.5)
	if value < 240 {
		value = 240
	}
	return value
}
