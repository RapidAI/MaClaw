package cloudagent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Read-only workspace search for the cloud coding surface (§12.4).
//
// The desktop has ripgrep and Glob; the cloud had only read_file/list_directory
// and had to fall back to bash, which a read-only explorer/reviewer child is
// not allowed to run for arbitrary search commands. grep_search is the
// host-owned content search (regex/literal, returns path:line: text rows) and
// search_files is the host-owned file-name finder (glob over workspace paths).
// Both walk inside the jail, never follow an escape, skip VCS/dependency
// caches, and return bounded output.
const (
	cloudSearchDefaultResults = 50
	cloudSearchMaxResults     = 200
	cloudSearchMaxFileBytes   = 1 << 20
	cloudSearchMaxLineRunes   = 240
	cloudSearchMaxOutputRunes = 12000
	cloudSearchMaxVisited     = 5000
)

// cloudSearchSkipDirs are dependency/VCS/cache directories a search walks
// past. The jail already refuses .git paths outright; skipping the name here
// keeps WalkDir from descending into it at all.
var cloudSearchSkipDirs = map[string]bool{
	".git":         true,
	"node_modules": true,
	".venv":        true,
	"venv":         true,
	"__pycache__":  true,
	".next":        true,
}

func (rt *Runtime) execGrepSearch(root, argsJSON string) (string, bool) {
	var body struct {
		Pattern    string `json:"pattern"`
		Path       string `json:"path"`
		Glob       string `json:"glob"`
		Literal    bool   `json:"literal"`
		IgnoreCase bool   `json:"ignore_case"`
		MaxResults int    `json:"max_results"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &body); err != nil {
		return "参数无效", true
	}
	pattern := strings.TrimSpace(body.Pattern)
	if pattern == "" {
		return "缺少 pattern：请给出要搜索的正则表达式或字面量", true
	}
	expr := pattern
	if body.Literal {
		expr = regexp.QuoteMeta(expr)
	}
	if body.IgnoreCase {
		expr = "(?i)" + expr
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		return "pattern 不是合法的正则表达式：" + err.Error(), true
	}
	target, err := cloudSearchTarget(root, body.Path)
	if err != nil {
		return err.Error(), true
	}
	limit := body.MaxResults
	if limit <= 0 {
		limit = cloudSearchDefaultResults
	}
	if limit > cloudSearchMaxResults {
		limit = cloudSearchMaxResults
	}
	glob := strings.TrimSpace(body.Glob)
	if glob != "" {
		if _, err := filepath.Match(glob, ""); err != nil {
			return "glob 通配符不合法：" + err.Error(), true
		}
	}
	info, err := os.Stat(target)
	if err != nil {
		return err.Error(), true
	}
	visited := 0
	truncated := false
	scanCapped := false
	outputRunes := 0
	lines := make([]string, 0, 16)
	searchOne := func(path string) bool {
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return true
		}
		relSlash := filepath.ToSlash(rel)
		if secretBase(path) || gitComponent(root, path) {
			return true
		}
		if glob != "" && !cloudSearchGlobMatch(glob, relSlash) {
			return true
		}
		fi, statErr := os.Stat(path)
		if statErr != nil || !fi.Mode().IsRegular() || fi.Size() > cloudSearchMaxFileBytes {
			return true
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil || len(data) == 0 || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
			return true
		}
		for index, rawLine := range strings.Split(string(data), "\n") {
			line := strings.TrimSuffix(rawLine, "\r")
			if !re.MatchString(line) {
				continue
			}
			row := fmt.Sprintf("%s:%d: %s", relSlash, index+1, cloudSearchClip(line, cloudSearchMaxLineRunes))
			if len(lines) >= limit {
				truncated = true
				return false
			}
			if outputRunes+len([]rune(row)) > cloudSearchMaxOutputRunes {
				truncated = true
				return false
			}
			lines = append(lines, row)
			outputRunes += len([]rune(row))
		}
		return true
	}
	if !info.IsDir() {
		if resolved, relErr := resolveInJail(root, body.Path); relErr == nil {
			searchOne(resolved)
		}
	} else {
		_ = filepath.WalkDir(target, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				if d != nil && d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				if path != target && cloudSearchSkipDirs[d.Name()] {
					return fs.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() {
				return nil
			}
			visited++
			if visited > cloudSearchMaxVisited {
				scanCapped = true
				return fs.SkipAll
			}
			if !searchOne(path) {
				return fs.SkipAll
			}
			return nil
		})
	}
	if len(lines) == 0 {
		if truncated || scanCapped {
			return "搜索范围过大，已提前停止；请缩小 path 或 glob 范围", false
		}
		return "没有匹配结果", false
	}
	out := strings.Join(lines, "\n")
	if truncated {
		out += "\n…（结果已截断，仅显示前 " + fmt.Sprintf("%d", len(lines)) + " 条）"
	} else if scanCapped {
		out += "\n…（已扫描文件数达到上限，仅显示已找到的前 " + fmt.Sprintf("%d", len(lines)) + " 条；请缩小 path 或 glob 范围）"
	}
	return out, false
}

const (
	cloudSearchFilesDefaultResults = 100
	cloudSearchFilesMaxResults     = 500
)

// execSearchFiles finds workspace files whose base name or jail-relative path
// matches a glob pattern (the cloud counterpart of the desktop Glob tool).
func (rt *Runtime) execSearchFiles(root, argsJSON string) (string, bool) {
	var body struct {
		Pattern    string `json:"pattern"`
		Path       string `json:"path"`
		MaxResults int    `json:"max_results"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &body); err != nil {
		return "参数无效", true
	}
	pattern := strings.TrimSpace(body.Pattern)
	if pattern == "" {
		return "缺少 pattern：请给出文件名通配符（如 *.go）", true
	}
	if _, err := filepath.Match(pattern, ""); err != nil {
		return "pattern 不是合法的通配符：" + err.Error(), true
	}
	target, err := cloudSearchTarget(root, body.Path)
	if err != nil {
		return err.Error(), true
	}
	limit := body.MaxResults
	if limit <= 0 {
		limit = cloudSearchFilesDefaultResults
	}
	if limit > cloudSearchFilesMaxResults {
		limit = cloudSearchFilesMaxResults
	}
	info, err := os.Stat(target)
	if err != nil {
		return err.Error(), true
	}
	matches := make([]string, 0, 16)
	truncated := false
	scanCapped := false
	visited := 0
	add := func(path string) bool {
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return true
		}
		relSlash := filepath.ToSlash(rel)
		if secretBase(path) || gitComponent(root, path) {
			return true
		}
		if !cloudSearchGlobMatch(pattern, relSlash) {
			return true
		}
		if len(matches) >= limit {
			truncated = true
			return false
		}
		matches = append(matches, relSlash)
		return true
	}
	if !info.IsDir() {
		if resolved, relErr := resolveInJail(root, body.Path); relErr == nil {
			add(resolved)
		}
	} else {
		_ = filepath.WalkDir(target, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				if d != nil && d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				if path != target && cloudSearchSkipDirs[d.Name()] {
					return fs.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() {
				return nil
			}
			visited++
			if visited > cloudSearchMaxVisited {
				scanCapped = true
				return fs.SkipAll
			}
			if !add(path) {
				return fs.SkipAll
			}
			return nil
		})
	}
	if len(matches) == 0 {
		if scanCapped {
			return "搜索范围过大，已提前停止；请缩小 path 或 pattern 范围", false
		}
		return "没有匹配结果", false
	}
	out := strings.Join(matches, "\n")
	if truncated {
		out += "\n…（结果已截断，仅显示前 " + fmt.Sprintf("%d", len(matches)) + " 个文件）"
	} else if scanCapped {
		out += "\n…（已扫描文件数达到上限，仅显示已找到的前 " + fmt.Sprintf("%d", len(matches)) + " 个文件；请缩小 path 或 pattern 范围）"
	}
	return out, false
}

// cloudSearchTarget resolves the search root inside the jail. An empty path or
// "." means the workspace root itself, which resolveInJail refuses by design.
func cloudSearchTarget(root, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || filepath.Clean(raw) == "." {
		return filepath.Clean(root), nil
	}
	return resolveInJail(root, raw)
}

// cloudSearchGlobMatch matches the glob against the base name or the full
// jail-relative slash path, so both "*.go" and "src/*.go" work.
func cloudSearchGlobMatch(glob, relSlash string) bool {
	if ok, err := filepath.Match(glob, filepath.Base(relSlash)); err == nil && ok {
		return true
	}
	ok, err := filepath.Match(filepath.ToSlash(glob), relSlash)
	return err == nil && ok
}

func cloudSearchClip(line string, maxRunes int) string {
	if maxRunes <= 0 {
		return line
	}
	runes := []rune(line)
	if len(runes) <= maxRunes {
		return line
	}
	return string(runes[:maxRunes]) + "…"
}
