package docx

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	goword "github.com/VantageDataChat/GoWord"
	"github.com/VantageDataChat/GoWord/style"
)

// bulletListStyleName is the one numbering style this package registers for
// BlockBullet paragraphs. A named style keeps the numbering part absent for
// documents without bullets.
const bulletListStyleName = "maclaw-bullet"

// WriteFile renders doc as a .docx file at path. A missing extension is
// appended (.docx) and the parent directory is created when needed — the same
// contract as pptx.WriteFile. Generation is fully native (GoWord OOXML
// writer): no Python, no pip, no Word installation.
func WriteFile(path string, doc Document) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("docx_write_path_required")
	}
	if err := validate(doc); err != nil {
		return err
	}
	if !strings.EqualFold(filepath.Ext(path), ".docx") {
		path += ".docx"
	}
	fonts := resolvedStyle(doc.Style)
	wd := goword.New()
	if title := strings.TrimSpace(doc.Title); title != "" {
		wd.Properties.Title = title
	}
	registerBulletStyle(wd, fonts.bodyFont)
	sec := wd.AddSection()
	if title := strings.TrimSpace(doc.Title); title != "" {
		sec.AddText(title, titleFontStyle(fonts), titleParaStyle(fonts))
	}
	if byline := strings.TrimSpace(doc.Byline); byline != "" {
		sec.AddText(byline, bylineFontStyle(fonts), bylineParaStyle(fonts))
	}
	for _, block := range doc.Blocks {
		text := blockText(block)
		if text == "" {
			continue
		}
		switch kind := normalizeBlockType(block); kind {
		case BlockHeading1, BlockHeading2, BlockHeading3:
			sec.AddText(text, headingFontStyle(kind, fonts), headingParaStyle(kind, fonts))
		case BlockBullet:
			sec.AddListItem(text, 0, bodyFontStyle(fonts), bulletListStyleName, bulletParaStyle(fonts))
		default:
			sec.AddText(text, bodyFontStyle(fonts), bodyParaStyle(fonts))
		}
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("docx_write_mkdir: %v", err)
		}
	}
	if err := wd.Save(path); err != nil {
		return fmt.Errorf("docx_write_failed: %v", err)
	}
	return nil
}

// registerBulletStyle declares the bullet numbering this package uses. The
// bullet glyph is a plain U+2022 in the body font so no symbol font is
// required.
func registerBulletStyle(wd *goword.Document, bodyFont string) {
	font := bodyFont
	if font == "" {
		font = "宋体"
	}
	wd.AddNumberingStyle(bulletListStyleName, goword.NumberingStyle{
		Type: "singleLevel",
		Levels: []goword.NumberingLevel{{
			ILvl: 0, Start: 1, Format: "bullet", Text: "•",
			Left: 720, Hanging: 360, Font: font,
		}},
	})
}

// titleFontStyle renders the article headline: bold headline typeface,
// centered. The coursework default is 四号黑体加粗.
func titleFontStyle(fonts resolvedFonts) *style.FontStyle {
	return &style.FontStyle{
		Name:         latinFontFor(fonts.titleFont),
		NameEastAsia: fonts.titleFont,
		Size:         fonts.titleSize,
		SizeCS:       fonts.titleSize,
		Bold:         true,
	}
}

func titleParaStyle(fonts resolvedFonts) *style.ParagraphStyle {
	return &style.ParagraphStyle{
		Alignment:   style.AlignCenter,
		LineRule:    "auto",
		LineSpacing: spacingLine(fonts.spacing),
		SpaceBefore: 120,
		SpaceAfter:  120,
	}
}

// bylineFontStyle renders the 学院/学号/姓名 line under the title: body
// typeface, centered, not bold.
func bylineFontStyle(fonts resolvedFonts) *style.FontStyle {
	return &style.FontStyle{
		Name:         latinFontFor(fonts.bodyFont),
		NameEastAsia: fonts.bodyFont,
		Size:         fonts.bodySize,
		SizeCS:       fonts.bodySize,
	}
}

func bylineParaStyle(fonts resolvedFonts) *style.ParagraphStyle {
	return &style.ParagraphStyle{
		Alignment:   style.AlignCenter,
		LineRule:    "auto",
		LineSpacing: spacingLine(fonts.spacing),
		SpaceAfter:  240,
	}
}

// headingFontStyle renders section headings: bold heading typeface. The
// coursework default is 小四黑体加粗 for lower headings; heading1 keeps the
// title size so a document that skips the explicit title still reads right.
func headingFontStyle(kind string, fonts resolvedFonts) *style.FontStyle {
	size := fonts.bodySize
	if kind == BlockHeading1 {
		size = fonts.titleSize
	}
	return &style.FontStyle{
		Name:         latinFontFor(fonts.headingFont),
		NameEastAsia: fonts.headingFont,
		Size:         size,
		SizeCS:       size,
		Bold:         true,
	}
}

func headingParaStyle(kind string, fonts resolvedFonts) *style.ParagraphStyle {
	spaceBefore := 240
	spaceAfter := 120
	if kind == BlockHeading1 {
		spaceBefore = 0
	}
	return &style.ParagraphStyle{
		Alignment:   style.AlignLeft,
		LineRule:    "auto",
		LineSpacing: spacingLine(fonts.spacing),
		SpaceBefore: spaceBefore,
		SpaceAfter:  spaceAfter,
	}
}

func bodyFontStyle(fonts resolvedFonts) *style.FontStyle {
	return &style.FontStyle{
		Name:         latinFontFor(fonts.bodyFont),
		NameEastAsia: fonts.bodyFont,
		Size:         fonts.bodySize,
		SizeCS:       fonts.bodySize,
	}
}

// bodyParaStyle is body prose: 1.25 line spacing and a two-character
// first-line indent (twips = chars × points × 20).
func bodyParaStyle(fonts resolvedFonts) *style.ParagraphStyle {
	para := &style.ParagraphStyle{
		Alignment:   style.AlignLeft,
		LineRule:    "auto",
		LineSpacing: spacingLine(fonts.spacing),
	}
	if fonts.indent {
		para.FirstLine = int(2 * fonts.bodySize * 20)
	}
	return para
}

// bulletParaStyle matches body prose but without the first-line indent; the
// numbering style owns the indentation.
func bulletParaStyle(fonts resolvedFonts) *style.ParagraphStyle {
	return &style.ParagraphStyle{
		Alignment:   style.AlignLeft,
		LineRule:    "auto",
		LineSpacing: spacingLine(fonts.spacing),
	}
}
