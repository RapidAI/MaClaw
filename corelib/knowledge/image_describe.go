package knowledge

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
)

// ImageHints provides context for generating image descriptions.
type ImageHints struct {
	FileName      string // original filename (e.g. "architecture.png")
	ContextBefore string // text before the image (truncated to 200 rune)
	ContextAfter  string // text after the image (truncated to 200 rune)
	AltText       string // alt text from markdown ![alt]() or OOXML descr attribute
	ParentTitle   string // section/slide title the image belongs to
	PageNumber    int    // page number (PDF/PPTX)
	SourceTitle   string // parent document title
	// OwnerID and TenantID identify the source scope for host-owned image
	// describers. They are deliberately not included in descriptions or vision
	// prompts: hosts use them only to select the correct per-user configuration.
	OwnerID  string `json:"-"`
	TenantID string `json:"-"`
}

// ImageDescription is the result of describing an image.
type ImageDescription struct {
	Title       string   // short title (e.g. "系统架构图")
	Description string   // detailed description (2-4 sentences)
	OCRText     string   // text extracted via OCR
	Entities    []string // recognized entities
}

// ImageDescriber generates descriptions for images using available methods.
type ImageDescriber interface {
	Describe(ctx context.Context, imagePath string, hints ImageHints) (ImageDescription, error)
	Close()
}

// OCRProvider is the interface for OCR recognition (matches browser.OCRProvider).
type OCRProvider interface {
	Recognize(pngBase64 string) ([]OCRResult, error)
	IsAvailable() bool
	Close()
}

// OCRResult matches browser.OCRResult (text + bounding box).
type OCRResult struct {
	Text  string  `json:"text"`
	Box   [][]int `json:"box,omitempty"`
	Score float64 `json:"score,omitempty"`
}

// CompositeImageDescriber implements ImageDescriber with two-layer fallback:
// 1. Vision LLM (if configured and verified)
// 2. Native OCR (PP-OCRv6) + context inference (always available fallback)
type CompositeImageDescriber struct {
	vision *VisionDescriber // nil if not configured
	ocr    OCRProvider      // nil if not available
}

// NewCompositeImageDescriber creates a describer with optional Vision and OCR providers.
func NewCompositeImageDescriber(vision *VisionDescriber, ocr OCRProvider) *CompositeImageDescriber {
	return &CompositeImageDescriber{
		vision: vision,
		ocr:    ocr,
	}
}

// Describe generates a description for the image at imagePath.
// Decision logic:
//   - Vision LLM configured + verified → use Vision LLM (+ supplement with OCR)
//   - Otherwise → OCR + context inference
func (c *CompositeImageDescriber) Describe(ctx context.Context, imagePath string, hints ImageHints) (ImageDescription, error) {
	// Layer 1: Vision LLM (best quality)
	if c.vision != nil && c.vision.IsVerified() {
		desc, err := c.vision.Describe(ctx, imagePath, hints)
		if err == nil {
			// Supplement with OCR text (Vision might miss or omit text)
			if c.ocr != nil && c.ocr.IsAvailable() {
				ocrText := c.ocrImage(imagePath)
				if ocrText != "" {
					if desc.OCRText == "" {
						desc.OCRText = ocrText
					} else if !strings.Contains(strings.ToLower(desc.OCRText), strings.ToLower(ocrText)) {
						desc.OCRText = strings.TrimSpace(desc.OCRText + " " + ocrText)
					}
				}
			}
			return desc, nil
		}
		// Only permanently clear verified state on persistent endpoint/auth/capability
		// failures. Never permanently disable Vision on caller cancellation, timeout,
		// rate limit (429), or transient 5xx responses.
		if !isTransientVisionError(ctx, err) {
			c.vision.ClearVerified()
		}
		log.Printf("[knowledge-image] vision LLM failed, falling back to OCR: %v", err)
	}

	// Layer 2: OCR + context inference
	return c.describeWithOCR(ctx, imagePath, hints)
}

func isTransientVisionError(ctx context.Context, err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	if ctx != nil && ctx.Err() != nil {
		return true
	}
	msg := strings.ToLower(err.Error())
	for _, token := range []string{"http 429", "http 500", "http 502", "http 503", "http 504", "timeout", "deadline exceeded", "connection reset", "eof", "context canceled"} {
		if strings.Contains(msg, token) {
			return true
		}
	}
	return false
}

// Close releases resources.
func (c *CompositeImageDescriber) Close() {
	if c.vision != nil {
		c.vision.Close()
	}
	// OCR lifecycle is managed by the caller (shared native OCR provider).
}

// describeWithOCR uses OCR text + context hints to generate a description.
func (c *CompositeImageDescriber) describeWithOCR(ctx context.Context, imagePath string, hints ImageHints) (ImageDescription, error) {
	var desc ImageDescription

	// Try OCR
	if c.ocr != nil && c.ocr.IsAvailable() {
		ocrText := c.ocrImage(imagePath)
		if ocrText != "" {
			desc.OCRText = ocrText
		}
	}

	// Infer title from hints
	desc.Title = inferImageTitle(hints)

	// Build description from available context
	desc.Description = inferImageDescription(hints, desc.OCRText)

	return desc, nil
}

// ocrImage reads an image file and runs OCR, returning concatenated text.
func (c *CompositeImageDescriber) ocrImage(imagePath string) string {
	readPath := preferredRasterImagePath(imagePath, 4*1024*1024)
	data, err := os.ReadFile(readPath)
	if err != nil {
		return ""
	}

	// The OCR engine expects base64 image bytes (PNG/JPEG).
	b64 := base64.StdEncoding.EncodeToString(data)
	results, err := c.ocr.Recognize(b64)
	if err != nil {
		log.Printf("[knowledge-image] OCR failed for %s: %v", filepath.Base(readPath), err)
		return ""
	}

	var texts []string
	for _, r := range results {
		text := strings.TrimSpace(r.Text)
		if text != "" {
			texts = append(texts, text)
		}
	}
	return strings.Join(texts, " ")
}

// preferredRasterImagePath returns the managed preview_480.jpg sibling when the
// original is a format poorly supported by OCR/Vision APIs (bmp/webp/gif) or
// exceeds maxBytes, falling back to imagePath when no sibling preview exists.
func preferredRasterImagePath(imagePath string, maxBytes int64) string {
	ext := strings.ToLower(filepath.Ext(imagePath))
	needsPreview := ext == ".bmp" || ext == ".webp" || ext == ".gif"
	if !needsPreview && maxBytes > 0 {
		if info, err := os.Stat(imagePath); err == nil && info.Size() > maxBytes {
			needsPreview = true
		}
	}
	if !needsPreview {
		return imagePath
	}
	previewPath := filepath.Join(filepath.Dir(imagePath), "preview_480.jpg")
	if info, err := os.Stat(previewPath); err == nil && info.Mode().IsRegular() && info.Size() > 0 {
		return previewPath
	}
	return imagePath
}

// inferImageTitle generates a title from available hints.
func inferImageTitle(hints ImageHints) string {
	// Priority: AltText > ParentTitle + filename > filename alone
	if hints.AltText != "" {
		return truncateRunes(hints.AltText, 60)
	}
	if hints.ParentTitle != "" {
		name := fileNameWithoutExt(hints.FileName)
		if name != "" {
			return fmt.Sprintf("%s - %s", hints.ParentTitle, name)
		}
		return hints.ParentTitle + " (图片)"
	}
	if hints.FileName != "" {
		return fileNameWithoutExt(hints.FileName)
	}
	if hints.PageNumber > 0 {
		return fmt.Sprintf("第%d页图片", hints.PageNumber)
	}
	return "图片"
}

// inferImageDescription builds a description from context hints and OCR text.
func inferImageDescription(hints ImageHints, ocrText string) string {
	var parts []string

	// Source context
	if hints.SourceTitle != "" && hints.PageNumber > 0 {
		parts = append(parts, fmt.Sprintf("来自《%s》第%d页", hints.SourceTitle, hints.PageNumber))
	} else if hints.SourceTitle != "" {
		parts = append(parts, fmt.Sprintf("来自《%s》", hints.SourceTitle))
	}

	// Section context
	if hints.ParentTitle != "" {
		parts = append(parts, fmt.Sprintf("章节: %s", hints.ParentTitle))
	}

	// Surrounding text context
	if hints.ContextBefore != "" {
		parts = append(parts, fmt.Sprintf("前文: %s", truncateRunes(hints.ContextBefore, 100)))
	}

	// OCR text
	if ocrText != "" {
		parts = append(parts, fmt.Sprintf("图中文字: %s", truncateRunes(ocrText, 300)))
	}

	if len(parts) == 0 {
		if hints.FileName != "" {
			return fmt.Sprintf("图片文件: %s", hints.FileName)
		}
		return "图片（无可用描述信息）"
	}

	return strings.Join(parts, "。")
}

// FormatImageNodeText formats the full text for a DocumentNode of type "image".
// This text is stored in Node.Text and indexed by FTS5.
func FormatImageNodeText(desc ImageDescription) string {
	var sb strings.Builder
	if desc.Title != "" {
		sb.WriteString(desc.Title)
		sb.WriteString("\n")
	}
	if desc.Description != "" {
		sb.WriteString(desc.Description)
		sb.WriteString("\n")
	}
	if desc.OCRText != "" {
		sb.WriteString("OCR: ")
		sb.WriteString(desc.OCRText)
		sb.WriteString("\n")
	}
	if len(desc.Entities) > 0 {
		clean := make([]string, 0, len(desc.Entities))
		for _, e := range desc.Entities {
			if e = strings.TrimSpace(e); e != "" {
				clean = append(clean, e)
			}
		}
		if len(clean) > 0 {
			sb.WriteString("Entities: ")
			sb.WriteString(strings.Join(clean, ", "))
		}
	}
	return strings.TrimSpace(sb.String())
}

// --- helpers ---

func fileNameWithoutExt(name string) string {
	if name == "" {
		return ""
	}
	base := filepath.Base(name)
	ext := filepath.Ext(base)
	return strings.TrimSuffix(base, ext)
}
