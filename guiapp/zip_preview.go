package guiapp

import (
	"archive/zip"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
)

const (
	// zipPreviewMaxEntries bounds how many archive entries one preview
	// request builds into the folder tree. The archive is never decompressed.
	zipPreviewMaxEntries = 20000
)

type zipPreviewNode struct {
	isDir bool
}

// GetZipPreviewDirectory lists one directory level inside a ZIP archive. It
// only reads central-directory metadata, so file contents are never extracted
// or decompressed. Directory entries are synthesized for archives that only
// store file paths.
func (a *App) GetZipPreviewDirectory(zipPath, innerPath string) (CodingWorkbenchDirectoryResponse, error) {
	cleaned, err := a.normalizeOpenPathForApp(zipPath)
	if err != nil || strings.TrimSpace(cleaned) == "" {
		return CodingWorkbenchDirectoryResponse{}, fmt.Errorf("文件路径为空")
	}
	cleaned = strings.TrimSpace(cleaned)
	if abs, absErr := filepath.Abs(cleaned); absErr == nil {
		cleaned = abs
	}
	info, err := os.Stat(cleaned)
	if err != nil {
		if os.IsNotExist(err) {
			return CodingWorkbenchDirectoryResponse{}, fmt.Errorf("文件不存在")
		}
		return CodingWorkbenchDirectoryResponse{}, fmt.Errorf("无法打开文件")
	}
	if info.IsDir() {
		return CodingWorkbenchDirectoryResponse{}, fmt.Errorf("不是文件")
	}
	target, err := cleanCodingWorkbenchBrowserPath(innerPath)
	if err != nil {
		return CodingWorkbenchDirectoryResponse{}, fmt.Errorf("ZIP 内路径无效")
	}
	reader, err := zip.OpenReader(cleaned)
	if err != nil {
		return CodingWorkbenchDirectoryResponse{}, fmt.Errorf("不是有效的 ZIP 文件")
	}
	defer reader.Close()

	nodes := make(map[string]zipPreviewNode)
	truncated := false
	for index, file := range reader.File {
		if index >= zipPreviewMaxEntries {
			truncated = true
			break
		}
		rawName := strings.ReplaceAll(file.Name, "\\", "/")
		isDir := strings.HasSuffix(rawName, "/") || file.FileInfo().IsDir()
		entryPath, ok := cleanZipPreviewEntryPath(decodeZipPreviewEntryName(file))
		if !ok {
			continue
		}
		if isDir {
			ensureZipPreviewDirs(nodes, entryPath)
			continue
		}
		if existing, ok := nodes[entryPath]; ok && existing.isDir {
			continue
		}
		if parent := path.Dir(entryPath); parent != "." && parent != "" {
			ensureZipPreviewDirs(nodes, parent)
		}
		nodes[entryPath] = zipPreviewNode{isDir: false}
	}
	if target != "" {
		node, ok := nodes[target]
		if !ok || !node.isDir {
			return CodingWorkbenchDirectoryResponse{}, fmt.Errorf("ZIP 目录不存在")
		}
	}

	entries := make([]CodingWorkbenchDirectoryEntry, 0)
	for entryPath, node := range nodes {
		parent := path.Dir(entryPath)
		if parent == "." {
			parent = ""
		}
		if parent != target {
			continue
		}
		entries = append(entries, CodingWorkbenchDirectoryEntry{
			Name:         path.Base(entryPath),
			Path:         entryPath,
			IsDir:        node.isDir,
			IsRegular:    !node.isDir,
			RegularKnown: true,
		})
	}
	sortCodingWorkbenchDirectoryEntries(entries)
	if len(entries) > codingWorkbenchBrowserMaxEntries {
		entries = entries[:codingWorkbenchBrowserMaxEntries]
		truncated = true
	}
	return CodingWorkbenchDirectoryResponse{
		Root:      cleaned,
		Path:      target,
		Entries:   entries,
		Truncated: truncated,
	}, nil
}

func cleanZipPreviewEntryPath(raw string) (string, bool) {
	raw = strings.ReplaceAll(raw, "\\", "/")
	for strings.HasPrefix(raw, "./") {
		raw = raw[2:]
	}
	if raw == "" || raw == "." {
		return "", false
	}
	if strings.HasPrefix(raw, "/") || strings.Contains(raw, ":") {
		return "", false
	}
	raw = strings.TrimRight(raw, "/")
	if raw == "" {
		return "", false
	}
	parts := strings.Split(raw, "/")
	cleaned := make([]string, 0, len(parts))
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		// Never let an archive entry alias a parent path. Listing does not
		// extract, but normalized paths must still match the archive's tree.
		if part == ".." {
			return "", false
		}
		cleaned = append(cleaned, part)
	}
	if len(cleaned) == 0 {
		return "", false
	}
	return strings.Join(cleaned, "/"), true
}

func ensureZipPreviewDirs(nodes map[string]zipPreviewNode, dirPath string) {
	if dirPath == "" {
		return
	}
	parts := strings.Split(dirPath, "/")
	for index := 1; index <= len(parts); index++ {
		nodes[strings.Join(parts[:index], "/")] = zipPreviewNode{isDir: true}
	}
}

// decodeZipPreviewEntryName decodes legacy ZIP names that were written with
// the Windows GBK code page instead of UTF-8. Valid UTF-8 names pass through.
func decodeZipPreviewEntryName(file *zip.File) string {
	if file == nil {
		return ""
	}
	name := file.Name
	if utf8.ValidString(name) {
		return name
	}
	if decoded, err := simplifiedchinese.GBK.NewDecoder().Bytes([]byte(name)); err == nil && utf8.Valid(decoded) {
		return string(decoded)
	}
	return strings.ToValidUTF8(name, string(utf8.RuneError))
}
