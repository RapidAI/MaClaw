package knowledge

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// ImageReference records where a text document references an image file.
// Used for the two-pass scan: first pass builds references, second pass
// uses them to provide context for standalone images.
type ImageReference struct {
	SourceID      string // Source ID of the referencing document
	NodeID        string // DocumentNode ID where the reference was found
	AltText       string // alt text from the reference syntax
	ContextBefore string // text before the reference (truncated)
	ContextAfter  string // text after the reference (truncated)
	SectionTitle  string // section/heading the reference is under
}

// imageRefPatterns are regexes for detecting image references in text.
var imageRefPatterns = []*regexp.Regexp{
	// Markdown: ![alt](path) or ![alt](<path>) or ![alt](path "title")
	regexp.MustCompile(`(?i)!\[([^\]]*)\]\(\s*<?([^)>\s"']+\.(?:png|jpg|jpeg|gif|webp|bmp|svg))>?(?:\s+["'][^"']*["'])?\s*\)`),
	// HTML: <img src="path" alt="...">
	regexp.MustCompile(`(?i)<img[^>]+src=["']([^"']+\.(?:png|jpg|jpeg|gif|webp|bmp|svg))["'][^>]*>`),
	// HTML alt extraction helper
	regexp.MustCompile(`(?i)alt=["']([^"']*)["']`),
}

// BuildImageReferenceMap scans text DocumentNodes for image file references.
// Returns a map from relative image path → list of references.
// This is the "first pass" of the two-pass import strategy.
func BuildImageReferenceMap(sources []Source, nodesBySource map[string][]DocumentNode, rootPath string) map[string][]ImageReference {
	refs := make(map[string][]ImageReference)

	for _, source := range sources {
		nodes := nodesBySource[source.ID]
		// Determine the directory containing this source file.
		// For imported files, URI is the absolute file path.
		// For URLs/text, URI may be a URL — in that case fall back to rootPath.
		sourceDir := ""
		if source.URI != "" && !strings.Contains(source.URI, "://") {
			sourceDir = filepath.Dir(source.URI)
		}
		if sourceDir == "" || sourceDir == "." {
			sourceDir = rootPath
		}

		var currentSection string
		for _, node := range nodes {
			if node.Type == NodeTypeImage {
				continue
			}

			// Track section titles (heading nodes)
			if node.Level > 0 && node.Title != "" {
				currentSection = node.Title
			}

			text := node.Text
			if text == "" {
				continue
			}

			// Find Markdown image references: ![alt](path)
			for _, match := range imageRefPatterns[0].FindAllStringSubmatch(text, -1) {
				if len(match) >= 3 {
					alt := match[1]
					imgPath := match[2]
					resolvedPath := resolveImageRefPath(imgPath, sourceDir, rootPath)
					if resolvedPath != "" {
						contextBefore, contextAfter := extractRefContext(text, match[0])
						refs[resolvedPath] = append(refs[resolvedPath], ImageReference{
							SourceID:      source.ID,
							NodeID:        node.ID,
							AltText:       alt,
							ContextBefore: contextBefore,
							ContextAfter:  contextAfter,
							SectionTitle:  currentSection,
						})
					}
				}
			}

			// Find HTML image references: <img src="path">
			for _, match := range imageRefPatterns[1].FindAllStringSubmatch(text, -1) {
				if len(match) >= 2 {
					imgPath := match[1]
					resolvedPath := resolveImageRefPath(imgPath, sourceDir, rootPath)
					if resolvedPath == "" {
						continue
					}
					// Try to extract alt text
					var alt string
					if altMatch := imageRefPatterns[2].FindStringSubmatch(match[0]); len(altMatch) >= 2 {
						alt = altMatch[1]
					}
					contextBefore, contextAfter := extractRefContext(text, match[0])
					refs[resolvedPath] = append(refs[resolvedPath], ImageReference{
						SourceID:      source.ID,
						NodeID:        node.ID,
						AltText:       alt,
						ContextBefore: contextBefore,
						ContextAfter:  contextAfter,
						SectionTitle:  currentSection,
					})
				}
			}
		}
	}

	return refs
}

// resolveImageRefPath resolves a relative image reference path to an absolute path.
// Returns empty string if resolution fails or path doesn't look like an image.
func resolveImageRefPath(refPath, sourceDir, rootPath string) string {
	refPath = strings.TrimSpace(refPath)
	if refPath == "" {
		return ""
	}
	// Skip URLs
	lower := strings.ToLower(refPath)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		return ""
	}
	// Skip data URIs
	if strings.HasPrefix(lower, "data:") {
		return ""
	}

	// Resolve relative to source directory first.
	var absPath string
	if filepath.IsAbs(refPath) {
		absPath = filepath.Clean(refPath)
	} else {
		absPath = filepath.Clean(filepath.Join(sourceDir, refPath))
	}

	// Only fall back to rootPath when the source-relative candidate does not
	// exist on disk (e.g. root-relative Markdown links like "assets/arch.png")
	// and the root-relative candidate does exist within rootPath.
	if rootPath != "" && !filepath.IsAbs(refPath) {
		cleanRoot := filepath.Clean(rootPath)
		if _, err := os.Stat(absPath); err != nil {
			altPath := filepath.Clean(filepath.Join(cleanRoot, strings.TrimLeft(refPath, "/\\")))
			if rel, relErr := filepath.Rel(cleanRoot, altPath); relErr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				if _, altErr := os.Stat(altPath); altErr == nil {
					return altPath
				}
			}
		}
	}

	return absPath
}

// extractRefContext gets text before and after an image reference in a paragraph.
func extractRefContext(fullText, matchText string) (before, after string) {
	idx := strings.Index(fullText, matchText)
	if idx < 0 {
		return "", ""
	}

	beforeText := fullText[:idx]
	afterText := fullText[idx+len(matchText):]

	before = truncateRunes(strings.TrimSpace(beforeText), 200)
	after = truncateRunes(strings.TrimSpace(afterText), 200)
	return before, after
}

// ClassifyImageKind returns SourceKindImage if the file extension is a supported image.
// Empty string if not an image extension.
func ClassifyImageKind(ext string) string {
	if IsImageExt(ext) {
		return SourceKindImage
	}
	return ""
}

func hasQueuedStandaloneImage(items []ImportItem) bool {
	for _, it := range items {
		if it.Status == ItemStatusQueued && it.Kind == SourceKindImage {
			return true
		}
	}
	return false
}

// buildBatchImageReferenceMap loads the Markdown/text sources already committed
// during this import batch and extracts local image references for pass 2.
func (s *SQLiteStore) buildBatchImageReferenceMap(ctx context.Context, sourceIDs []string, rootPath string) map[string][]ImageReference {
	if s == nil || s.db == nil || len(sourceIDs) == 0 {
		return nil
	}
	sources := make([]Source, 0, len(sourceIDs))
	nodesBySource := make(map[string][]DocumentNode, len(sourceIDs))
	for _, id := range sourceIDs {
		if ctx != nil && ctx.Err() != nil {
			break
		}
		src, err := s.GetSource(ctx, id)
		if err != nil {
			continue
		}
		if src.Kind != SourceKindMarkdown && src.Kind != SourceKindText {
			continue
		}
		nodes, err := s.ListNodesBySource(ctx, src.ID, 500)
		if err != nil || len(nodes) == 0 {
			continue
		}
		sources = append(sources, src)
		nodesBySource[src.ID] = nodes
	}
	if len(sources) == 0 {
		return nil
	}
	return BuildImageReferenceMap(sources, nodesBySource, rootPath)
}
