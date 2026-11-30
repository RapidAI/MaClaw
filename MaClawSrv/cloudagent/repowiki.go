package cloudagent

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"unicode/utf8"
)

const (
	repoWikiDir                      = ".repowiki"
	repoWikiSnapshotMaxFiles         = 600
	repoWikiSnapshotMaxDirs          = 150
	repoWikiSnapshotMaxDepth         = 6
	repoWikiSnapshotMaxEntriesPerDir = 1000
	repoWikiSnapshotMaxScanEntries   = 20000
	repoWikiSnapshotMaxFileBytes     = 512 * 1024
	repoWikiSnapshotReadFileBytes    = 16 * 1024
	repoWikiSnapshotReadFiles        = 18
	repoWikiSnapshotMaxReadBytes     = 256 * 1024
	// Hub relays one srv result up to 1MB. The remote snapshot script uses
	// this same ceiling so a body scan still fits after JSON escaping.
	repoWikiSnapshotMaxOutputBytes = 768 * 1024
)

// Snapshot sampling ranks a wider per-directory scan, then keeps the walk
// window. ReadDir order is not rank order, so the keep cap applies after
// the sort.
var (
	repoWikiSnapshotDirKeepLimit = repoWikiSnapshotMaxEntriesPerDir
	repoWikiSnapshotDirScanLimit = repoWikiSnapshotMaxScanEntries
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

func (rt *Runtime) browseRepoWikiSnapshot(inst *instance, includeBodies bool) (json.RawMessage, error) {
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
	rootHandle, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer rootHandle.Close()
	var selected repoWikiSnapshotAccumulator
	dirs := 0
	entriesSeen := 0
	truncated := false
	var walk func(string, int)
	walk = func(rel string, depth int) {
		if dirs >= repoWikiSnapshotMaxDirs || depth > repoWikiSnapshotMaxDepth || entriesSeen >= repoWikiSnapshotMaxScanEntries {
			truncated = true
			return
		}
		dirs++
		dirName := rel
		if dirName == "" {
			dirName = "."
		}
		handle, openErr := rootHandle.Open(dirName)
		if openErr != nil {
			return
		}
		entries, entryTruncated, readErr := readRepoWikiRankedSnapshotDirEntries(handle, rel, repoWikiSnapshotDirKeepLimit, repoWikiSnapshotDirScanLimit)
		_ = handle.Close()
		if readErr != nil {
			return
		}
		truncated = truncated || entryTruncated
		subdirs := make([]string, 0)
		for _, entry := range entries {
			if entriesSeen >= repoWikiSnapshotMaxScanEntries {
				truncated = true
				return
			}
			entriesSeen++
			name := entry.Name()
			if repoWikiSnapshotSkipName(name) {
				continue
			}
			childRel := name
			if rel != "" {
				childRel = filepath.ToSlash(filepath.Join(rel, name))
			}
			if entry.IsDir() {
				info, infoErr := rootHandle.Lstat(childRel)
				if infoErr == nil && info.IsDir() && info.Mode()&(os.ModeSymlink|os.ModeIrregular) == 0 {
					subdirs = append(subdirs, childRel)
				}
				continue
			}
			info, infoErr := entry.Info()
			if infoErr != nil || !info.Mode().IsRegular() || info.Size() > repoWikiSnapshotMaxFileBytes || !repoWikiSnapshotTextFile(name) {
				continue
			}
			selected.add(repoWikiSnapshotFile{Path: childRel, Size: info.Size(), ModifiedAt: info.ModTime().UnixNano()})
		}
		for _, childRel := range subdirs {
			walk(childRel, depth+1)
		}
	}
	walk("", 0)
	result.Files = selected.files
	if result.Files == nil {
		result.Files = []repoWikiSnapshotFile{}
	}
	truncated = truncated || selected.truncated
	sort.SliceStable(result.Files, func(i, j int) bool {
		left, right := repoWikiSnapshotScore(result.Files[i].Path), repoWikiSnapshotScore(result.Files[j].Path)
		if left != right {
			return left > right
		}
		return result.Files[i].Path < result.Files[j].Path
	})
	readBytes := 0
	if includeBodies {
		for i := range result.Files {
			if i >= repoWikiSnapshotReadFiles || readBytes >= repoWikiSnapshotMaxReadBytes {
				break
			}
			file := &result.Files[i]
			limit := repoWikiSnapshotReadFileBytes
			if remaining := repoWikiSnapshotMaxReadBytes - readBytes; limit > remaining {
				limit = remaining
			}
			rel := filepath.FromSlash(file.Path)
			info, statErr := rootHandle.Lstat(rel)
			if statErr != nil || !info.Mode().IsRegular() || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
				continue
			}
			handle, openErr := rootHandle.Open(rel)
			if openErr != nil {
				continue
			}
			opened, statErr := handle.Stat()
			if statErr != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
				_ = handle.Close()
				continue
			}
			raw, readErr := io.ReadAll(io.LimitReader(handle, int64(limit+1)))
			bodyInfo, bodyStatErr := handle.Stat()
			_ = handle.Close()
			if readErr != nil {
				continue
			}
			if bodyStatErr != nil || !bodyInfo.Mode().IsRegular() {
				continue
			}
			file.Size = bodyInfo.Size()
			file.ModifiedAt = bodyInfo.ModTime().UnixNano()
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
	}
	result.Truncated = truncated
	return marshalRepoWikiSnapshot(result)
}

// marshalRepoWikiSnapshot fits a snapshot into the relay ceiling. File
// bodies are not part of the tree fingerprint, so they are removed before
// the file set or the walk's coverage flag changes. A metadata scan can
// then match and skip the second walk. Only a file list that itself does
// not fit shrinks the sample and marks it truncated.
func marshalRepoWikiSnapshot(result repoWikiSnapshotResult) (json.RawMessage, error) {
	return marshalRepoWikiSnapshotLimited(result, repoWikiSnapshotMaxOutputBytes)
}

func marshalRepoWikiSnapshotLimited(result repoWikiSnapshotResult, limit int) (json.RawMessage, error) {
	if result.Files == nil {
		result.Files = []repoWikiSnapshotFile{}
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}
	if limit < 0 {
		limit = 0
	}
	if len(encoded) <= limit {
		return encoded, nil
	}
	indexes := make([]int, 0)
	for i := range result.Files {
		if result.Files[i].Content != "" {
			indexes = append(indexes, i)
		}
	}
	for len(indexes) > 0 && len(encoded) > limit {
		cut := len(indexes) / 2
		if cut < 1 {
			cut = 1
		}
		for _, index := range indexes[len(indexes)-cut:] {
			result.Files[index].Content = ""
			result.Files[index].Truncated = false
		}
		indexes = indexes[:len(indexes)-cut]
		encoded, err = json.Marshal(result)
		if err != nil {
			return nil, err
		}
	}
	if len(encoded) <= limit {
		return encoded, nil
	}
	result.Truncated = true
	for len(encoded) > limit && len(result.Files) > 1 {
		cut := len(result.Files) / 2
		if cut < 1 {
			cut = 1
		}
		result.Files = result.Files[:len(result.Files)-cut]
		encoded, err = json.Marshal(result)
		if err != nil {
			return nil, err
		}
	}
	if len(encoded) > limit {
		return nil, errors.New("Repo Wiki snapshot metadata exceeds output limit")
	}
	return encoded, nil
}

// readRepoWikiRankedSnapshotDirEntries scans up to scan directory entries
// and ranks them. Directories and files then each keep their own window:
// one shared prefix lets directories crowd out every file beside them.
// Truncated is set when the scan ceiling stopped early or either window
// dropped an entry.
func readRepoWikiRankedSnapshotDirEntries(handle *os.File, parent string, keep, scan int) ([]os.DirEntry, bool, error) {
	if keep < 1 {
		keep = 1
	}
	if scan < 1 {
		scan = keep
	}
	entries, err := handle.ReadDir(scan)
	if err != nil && err != io.EOF {
		return nil, false, err
	}
	truncated := false
	if len(entries) == scan {
		extra, extraErr := handle.ReadDir(1)
		if extraErr != nil && extraErr != io.EOF {
			return nil, false, extraErr
		}
		truncated = len(extra) > 0
	}
	sortRepoWikiSnapshotEntries(entries)
	kept, dropped := trimRepoWikiRankedSnapshotEntries(entries, parent, keep)
	if dropped {
		truncated = true
	}
	return kept, truncated, nil
}

// trimRepoWikiRankedSnapshotEntries keeps the highest-ranked directories
// and the highest-scoring files. Directory order is already rank order.
// File order in the scanned slice is only the name order, so the file
// window is scored again before the cap.
func trimRepoWikiRankedSnapshotEntries(entries []os.DirEntry, parent string, keep int) ([]os.DirEntry, bool) {
	if keep < 1 {
		keep = 1
	}
	dirs := make([]os.DirEntry, 0, len(entries))
	files := make([]os.DirEntry, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			dirs = append(dirs, entry)
		} else {
			files = append(files, entry)
		}
	}
	sort.SliceStable(files, func(i, j int) bool {
		left := repoWikiSnapshotChild(parent, files[i].Name())
		right := repoWikiSnapshotChild(parent, files[j].Name())
		leftScore, rightScore := repoWikiSnapshotScore(left), repoWikiSnapshotScore(right)
		if leftScore != rightScore {
			return leftScore > rightScore
		}
		return left < right
	})
	dropped := len(dirs) > keep || len(files) > keep
	if len(dirs) > keep {
		dirs = dirs[:keep]
	}
	if len(files) > keep {
		files = files[:keep]
	}
	return append(dirs, files...), dropped
}

func repoWikiSnapshotChild(parent, name string) string {
	if parent == "" {
		return name
	}
	return parent + "/" + name
}

var repoWikiCloudWriteRoot = openRepoWikiCloudWriteRoot

var repoWikiCloudWriteSequence uint64

func openRepoWikiCloudWriteRoot(root string) (*os.Root, error) {
	projectRoot, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	info, err := projectRoot.Lstat(repoWikiDir)
	if err != nil {
		_ = projectRoot.Close()
		return nil, err
	}
	if !info.IsDir() || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
		_ = projectRoot.Close()
		return nil, errors.New("Repo Wiki 未开启")
	}
	wikiRoot, err := projectRoot.OpenRoot(repoWikiDir)
	_ = projectRoot.Close()
	if err != nil {
		return nil, err
	}
	opened, err := wikiRoot.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		_ = wikiRoot.Close()
		return nil, errors.New("Repo Wiki 未开启")
	}
	return wikiRoot, nil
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
	name := strings.TrimPrefix(rel, repoWikiDir+"/")
	if name == rel || name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\:`) {
		return nil, errors.New("invalid Repo Wiki page path")
	}
	data, err := base64.StdEncoding.DecodeString(dataBase64)
	if err != nil {
		return nil, errors.New("上传数据无法解析")
	}
	if len(data) > repoWikiSnapshotMaxFileBytes {
		return nil, errors.New("Repo Wiki 页面太大")
	}
	wikiRoot, err := repoWikiCloudWriteRoot(root)
	if err != nil {
		return nil, errors.New("Repo Wiki 未开启")
	}
	defer wikiRoot.Close()
	if err := writeRepoWikiFileAtomic(wikiRoot, name, data); err != nil {
		return nil, errors.New("Repo Wiki 页面写入失败")
	}
	return json.Marshal(map[string]any{"size": len(data)})
}

func (rt *Runtime) browseRepoWikiDelete(inst *instance, rel string) (json.RawMessage, error) {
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
	name := strings.TrimPrefix(rel, repoWikiDir+"/")
	if name == rel || name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\:`) {
		return nil, errors.New("invalid Repo Wiki page path")
	}
	wikiRoot, err := repoWikiCloudWriteRoot(root)
	if err != nil {
		return nil, errors.New("Repo Wiki 未开启")
	}
	defer wikiRoot.Close()
	info, err := wikiRoot.Lstat(name)
	if err != nil {
		if os.IsNotExist(err) {
			return json.Marshal(map[string]any{"ok": true})
		}
		return nil, errors.New("Repo Wiki 页面读取失败")
	}
	if !info.Mode().IsRegular() || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
		return nil, errors.New("Repo Wiki 页面不是普通文件")
	}
	if err := wikiRoot.Remove(name); err != nil {
		return nil, errors.New("Repo Wiki 页面删除失败")
	}
	return json.Marshal(map[string]any{"ok": true})
}

func writeRepoWikiFileAtomic(wikiRoot *os.Root, name string, data []byte) error {
	temporary := fmt.Sprintf(".repo-wiki-%d-%d", os.Getpid(), atomic.AddUint64(&repoWikiCloudWriteSequence, 1))
	handle, err := wikiRoot.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		_ = handle.Close()
		if !ok {
			_ = wikiRoot.Remove(temporary)
		}
	}()
	if _, err := handle.Write(data); err != nil {
		return err
	}
	if err := handle.Close(); err != nil {
		return err
	}
	if err := wikiRoot.Rename(temporary, name); err != nil {
		return err
	}
	ok = true
	return nil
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
	case ".go", ".rs", ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs", ".py", ".java", ".kt", ".kts", ".cs", ".c", ".h", ".cc", ".cpp", ".hpp", ".m", ".mm", ".swift", ".rb", ".php", ".vue", ".svelte", ".scala", ".dart", ".lua", ".gradle", ".ex", ".exs", ".sh", ".bash", ".zsh", ".ps1", ".sql", ".proto", ".graphql", ".gql", ".html", ".css", ".scss", ".sass", ".less", ".yaml", ".yml", ".toml", ".json", ".xml", ".md", ".txt", ".mod", ".sum":
		return true
	}
	switch strings.ToLower(name) {
	case "readme", "license", "makefile", "dockerfile", "go.mod", "go.sum", "go.work", "cargo.toml", "package.json", "pyproject.toml", "cmakelists.txt", "gemfile", "composer.json":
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

func sortRepoWikiSnapshotEntries(entries []os.DirEntry) {
	sort.SliceStable(entries, func(i, j int) bool {
		leftDir, rightDir := entries[i].IsDir(), entries[j].IsDir()
		if leftDir != rightDir {
			return leftDir
		}
		if leftDir {
			leftRank, rightRank := repoWikiSnapshotDirRank(entries[i].Name()), repoWikiSnapshotDirRank(entries[j].Name())
			if leftRank != rightRank {
				return leftRank > rightRank
			}
		}
		return entries[i].Name() < entries[j].Name()
	})
}

func repoWikiSnapshotDirRank(name string) int {
	switch strings.ToLower(name) {
	case "cmd", "src", "app", "internal", "api", "lib", "core", "server", "pkg", "services", "service", "docs", "doc":
		return 3
	case "testdata", "tests", "test", "testing", "third_party", "thirdparty", "examples", "example", "fixtures", "fixture", "generated", "gen":
		return 0
	default:
		return 1
	}
}

type repoWikiSnapshotAccumulator struct {
	files      []repoWikiSnapshotFile
	worst      int
	worstScore int
	worstReady bool
	truncated  bool
}

func (s *repoWikiSnapshotAccumulator) add(file repoWikiSnapshotFile) {
	if s.files == nil {
		s.files = make([]repoWikiSnapshotFile, 0, 64)
	}
	if len(s.files) < repoWikiSnapshotMaxFiles {
		s.files = append(s.files, file)
		s.worstReady = false
		return
	}
	s.truncated = true
	score := repoWikiSnapshotScore(file.Path)
	if !s.worstReady {
		s.worst = 0
		s.worstScore = repoWikiSnapshotScore(s.files[0].Path)
		for i := 1; i < len(s.files); i++ {
			value := repoWikiSnapshotScore(s.files[i].Path)
			if value < s.worstScore || (value == s.worstScore && s.files[i].Path > s.files[s.worst].Path) {
				s.worst = i
				s.worstScore = value
			}
		}
		s.worstReady = true
	}
	if score < s.worstScore || (score == s.worstScore && file.Path >= s.files[s.worst].Path) {
		return
	}
	s.files[s.worst] = file
	s.worstReady = false
}
