package cloudagent

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	repoWikiSnapshotMaxFiles      = 600
	repoWikiSnapshotMaxDirs       = 150
	repoWikiSnapshotMaxDepth      = 6
	repoWikiSnapshotMaxFileBytes  = 512 * 1024
	repoWikiSnapshotReadFileBytes = 16 * 1024
	repoWikiSnapshotReadFiles     = 18
	repoWikiSnapshotMaxReadBytes  = 256 * 1024
)

type repoWikiSnapshotFile struct {
	Path       string `json:"path"`
	Size       int64  `json:"size"`
	ModifiedAt int64  `json:"modified_at"`
	Content    string `json:"content,omitempty"`
	Truncated  bool   `json:"truncated,omitempty"`
}

type repoWikiSnapshotResult struct {
	RootName  string                 `json:"root_name"`
	Files     []repoWikiSnapshotFile `json:"files"`
	Truncated bool                   `json:"truncated"`
}

func (rt *Runtime) browseRepoWikiSnapshot(inst *instance) (json.RawMessage, error) {
	var root string
	var err error
	end := inst.beginJailWork(func() {
		root, err = rt.browseJail(inst)
	})
	defer end()
	if err != nil {
		return nil, err
	}
	result := repoWikiSnapshotResult{RootName: filepath.Base(root)}
	dirs := 0
	truncated := false
	var walk func(string, string, int)
	walk = func(dir, rel string, depth int) {
		if truncated || dirs >= repoWikiSnapshotMaxDirs || depth > repoWikiSnapshotMaxDepth {
			truncated = true
			return
		}
		dirs++
		entries, readErr := os.ReadDir(dir)
		if readErr != nil {
			return
		}
		for _, entry := range entries {
			if len(result.Files) >= repoWikiSnapshotMaxFiles {
				truncated = true
				return
			}
			name := entry.Name()
			if repoWikiSnapshotSkipName(name) {
				continue
			}
			childRel := name
			if rel != "" {
				childRel = filepath.ToSlash(filepath.Join(rel, name))
			}
			if entry.IsDir() {
				walk(filepath.Join(dir, name), childRel, depth+1)
				continue
			}
			info, infoErr := entry.Info()
			if infoErr != nil || !info.Mode().IsRegular() || info.Size() > repoWikiSnapshotMaxFileBytes {
				continue
			}
			if !repoWikiSnapshotTextFile(name) {
				continue
			}
			result.Files = append(result.Files, repoWikiSnapshotFile{
				Path:       childRel,
				Size:       info.Size(),
				ModifiedAt: info.ModTime().UnixNano(),
			})
		}
	}
	walk(root, "", 0)
	sort.SliceStable(result.Files, func(i, j int) bool {
		left, right := repoWikiSnapshotScore(result.Files[i].Path), repoWikiSnapshotScore(result.Files[j].Path)
		if left != right {
			return left > right
		}
		return result.Files[i].Path < result.Files[j].Path
	})
	readBytes := 0
	for i := range result.Files {
		if i >= repoWikiSnapshotReadFiles || readBytes >= repoWikiSnapshotMaxReadBytes {
			break
		}
		file := &result.Files[i]
		limit := repoWikiSnapshotReadFileBytes
		if remaining := repoWikiSnapshotMaxReadBytes - readBytes; limit > remaining {
			limit = remaining
		}
		handle, openErr := os.Open(filepath.Join(root, filepath.FromSlash(file.Path)))
		if openErr != nil {
			continue
		}
		raw, readErr := io.ReadAll(io.LimitReader(handle, int64(limit+1)))
		_ = handle.Close()
		if readErr != nil {
			continue
		}
		if len(raw) > limit {
			raw = raw[:limit]
			file.Truncated = true
			for !utf8.Valid(raw) && len(raw) > 0 {
				raw = raw[:len(raw)-1]
			}
		}
		if !utf8.Valid(raw) || strings.IndexByte(string(raw), 0) >= 0 {
			continue
		}
		file.Content = string(raw)
		readBytes += len(raw)
	}
	result.Truncated = truncated
	return json.Marshal(result)
}

func (rt *Runtime) browseRepoWikiWrite(inst *instance, rel, dataBase64 string) (json.RawMessage, error) {
	var root string
	var err error
	end := inst.beginJailWork(func() {
		root, err = rt.browseJail(inst)
	})
	defer end()
	if err != nil {
		return nil, err
	}
	rel = strings.TrimSpace(rel)
	if !strings.HasPrefix(rel, ".repowiki/") {
		return nil, errors.New("path must be inside .repowiki")
	}
	data, err := base64.StdEncoding.DecodeString(dataBase64)
	if err != nil {
		return nil, errors.New("上传数据无法解析")
	}
	if len(data) > repoWikiSnapshotMaxFileBytes {
		return nil, errors.New("Repo Wiki 页面太大")
	}
	info, err := os.Stat(filepath.Join(root, ".repowiki"))
	if err != nil || !info.IsDir() {
		return nil, errors.New("Repo Wiki 未开启")
	}
	target, err := resolveInJail(root, rel)
	if err != nil {
		return nil, err
	}
	relative, err := filepath.Rel(root, target)
	if err != nil || filepath.ToSlash(relative) != rel {
		return nil, errors.New("invalid Repo Wiki page path")
	}
	if err := os.WriteFile(target, data, 0o644); err != nil {
		return nil, errors.New("Repo Wiki 页面写入失败")
	}
	return json.Marshal(map[string]any{"size": len(data)})
}

func repoWikiSnapshotSkipName(name string) bool {
	switch strings.ToLower(name) {
	case ".git", ".repowiki", "node_modules", "vendor", "dist", "build", "target", "coverage", ".next", ".nuxt", "out", "bin", "obj", "__pycache__":
		return true
	}
	return strings.HasPrefix(name, ".")
}

func repoWikiSnapshotTextFile(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".go", ".rs", ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs", ".py", ".java", ".kt", ".kts", ".cs", ".c", ".h", ".cc", ".cpp", ".hpp", ".m", ".mm", ".swift", ".rb", ".php", ".vue", ".svelte", ".scala", ".sh", ".bash", ".zsh", ".ps1", ".sql", ".proto", ".graphql", ".gql", ".html", ".css", ".scss", ".sass", ".less", ".yaml", ".yml", ".toml", ".json", ".xml", ".md", ".txt", ".mod", ".sum":
		return true
	}
	switch strings.ToLower(name) {
	case "readme", "license", "makefile", "dockerfile", "go.mod", "go.sum", "cargo.toml", "package.json", "pyproject.toml", "cmakelists.txt":
		return true
	}
	return false
}

func repoWikiSnapshotScore(rel string) int {
	base := strings.ToLower(filepath.Base(rel))
	score := 10
	switch base {
	case "readme.md", "readme.rst", "readme.txt", "readme", "go.mod", "package.json", "cargo.toml", "pyproject.toml", "cmakelists.txt", "requirements.txt":
		score += 300
	case "main.go", "app.go", "server.go", "index.ts", "index.tsx", "main.ts", "app.tsx", "main.py", "app.py":
		score += 120
	}
	if strings.HasPrefix(rel, "docs/") || strings.HasPrefix(rel, "doc/") {
		score += 50
	}
	if strings.Contains(strings.ToLower(rel), "api") || strings.Contains(strings.ToLower(rel), "route") {
		score += 40
	}
	if strings.Contains(strings.ToLower(rel), "test") {
		score -= 5
	}
	return score
}
