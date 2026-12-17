package guiapp

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/RapidAI/CodeClaw/guiapp/wruntime"
)

// Overridable so tests can pick a destination without a desktop dialog.
var fileCompanionSaveSnippetDialog = func(a *App, title, defaultFilename, displayName, pattern string) (string, error) {
	if a == nil || a.ctx == nil {
		return "", nil
	}
	return runtime.SaveFileDialog(a.ctx, runtime.SaveDialogOptions{
		Title:           title,
		DefaultFilename: defaultFilename,
		Filters: []runtime.FileFilter{
			{DisplayName: displayName, Pattern: pattern},
			{DisplayName: "All Files (*.*)", Pattern: "*.*"},
		},
	})
}

func fileCompanionWriteExportText(a *App, source, body, defaultName, title, displayName, pattern, ext string) (string, error) {
	body = strings.TrimSpace(body)
	if body == "" {
		return "", errors.New("没有可导出的内容")
	}
	dest, err := fileCompanionSaveSnippetDialog(a, title, defaultName, displayName, pattern)
	if err != nil {
		return "", err
	}
	dest = strings.TrimSpace(dest)
	if dest == "" {
		return "", nil
	}
	chosen := dest
	if !strings.EqualFold(filepath.Ext(dest), ext) {
		dest += ext
	}
	if abs, absErr := filepath.Abs(dest); absErr == nil {
		dest = abs
	}
	if info, statErr := os.Stat(dest); statErr == nil && info.IsDir() {
		return "", errors.New("无法保存到该位置")
	}
	if source != "" && fileCompanionExportHitsOpenFile(source, chosen, dest) {
		return "", errors.New(fileCompanionErrCannotOverwrite)
	}
	if err := os.WriteFile(dest, []byte(body), 0o644); err != nil {
		return "", err
	}
	return dest, nil
}

// FileCompanionExportSnippet saves the reader's current selection as Markdown
// or as a LaTeX fragment. The open document is named only so its own path is
// refused as a destination; it is never changed.
func (a *App) FileCompanionExportSnippet(path, content, format string) (string, error) {
	if a == nil {
		return "", errors.New("应用不可用")
	}
	grant, canonical, err := a.fileCompanionGrant(path)
	if err != nil || grant == nil {
		return "", errFileCompanionNotGranted
	}
	source := strings.TrimSpace(grant.Canonical)
	if source == "" {
		source = canonical
	}
	stem := fileCompanionNoteStem(source)
	body := strings.TrimSpace(content)
	if body == "" {
		return "", errors.New("没有可导出的内容")
	}
	var dest string
	format = strings.ToLower(strings.TrimSpace(format))
	if format == "tex" || format == "latex" {
		// A selection is prose, not a document. Special characters must be
		// escaped or the fragment cannot be pasted into a compilable file.
		dest, err = fileCompanionWriteExportText(a, source, fileCompanionEscapeTeX(body), stem+"-片段.tex", "导出 LaTeX 片段", "LaTeX (*.tex)", "*.tex", ".tex")
	} else {
		dest, err = fileCompanionWriteExportText(a, source, body, stem+"-片段.md", "导出 Markdown 片段", "Markdown (*.md)", "*.md", ".md")
	}
	if err != nil {
		return "", err
	}
	if dest != "" {
		logFileCompanion("export snippet")
	}
	return dest, nil
}

func fileCompanionResultPathAllowed(a *App, abs string) bool {
	if a == nil || strings.TrimSpace(abs) == "" {
		return false
	}
	root, err := filepath.Abs(filepath.Join(a.GetDataDir(), "file-companion", "results"))
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	// A junction or symlink inside results can name a file outside it.
	// Export must follow that link and refuse the target.
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return false
	}
	resolved, err = filepath.Abs(resolved)
	if err != nil {
		return false
	}
	rel, err = filepath.Rel(root, resolved)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	return true
}

// FileCompanionExportPaper re-saves a generated paper interpretation as PDF,
// Markdown, or a compilable LaTeX document. The PDF is the primary result; the
// Markdown sidecar written beside it feeds the other two formats.
func (a *App) FileCompanionExportPaper(resultPath, format string) (string, error) {
	if a == nil {
		return "", errors.New("应用不可用")
	}
	abs, err := filepath.Abs(strings.TrimSpace(resultPath))
	if err != nil || !fileCompanionResultPathAllowed(a, abs) {
		return "", errors.New("不是伴读生成的解读文档")
	}
	info, statErr := os.Stat(abs)
	if statErr != nil || info.IsDir() {
		return "", errors.New("找不到解读报告，请重新生成")
	}
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", "pdf":
		return a.ExportTaskResultFile(abs)
	}
	mdPath := fileCompanionPaperMarkdownPath(abs)
	raw, readErr := os.ReadFile(mdPath)
	if readErr != nil {
		return "", errors.New("这份解读没有可另存的正文，请重新生成论文解读")
	}
	body := strings.TrimSpace(string(raw))
	if body == "" {
		return "", errors.New("没有可导出的解读内容")
	}
	base := filepath.Base(strings.TrimSuffix(abs, filepath.Ext(abs)))
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "md", "markdown":
		dest, writeErr := fileCompanionWriteExportText(a, abs, body, base+".md", "导出 Markdown 解读", "Markdown (*.md)", "*.md", ".md")
		if writeErr == nil && dest != "" {
			logFileCompanion("export paper markdown")
		}
		return dest, writeErr
	case "tex", "latex":
		dest, writeErr := a.fileCompanionWriteTeX(body, base+".tex", "", false)
		if writeErr == nil && dest != "" {
			logFileCompanion("export paper tex")
		}
		return dest, writeErr
	default:
		return "", errors.New("不支持的导出格式")
	}
}
