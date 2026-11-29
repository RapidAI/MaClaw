package guiapp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	repoWikiMaxFiles      = 600
	repoWikiMaxDirs       = 150
	repoWikiMaxDepth      = 6
	repoWikiMaxFileBytes  = 512 * 1024
	repoWikiReadFileBytes = 16 * 1024
	repoWikiReadFiles     = 18
	repoWikiMaxReadBytes  = 256 * 1024
	repoWikiMaxPageBytes  = 512 * 1024
)

type repoWikiSnapshotFile struct {
	Path       string `json:"path"`
	Size       int64  `json:"size"`
	ModifiedAt int64  `json:"modified_at"`
	Content    string `json:"content,omitempty"`
	Truncated  bool   `json:"truncated,omitempty"`
}

type repoWikiSnapshot struct {
	RootName  string                 `json:"root_name"`
	Files     []repoWikiSnapshotFile `json:"files"`
	Truncated bool                   `json:"truncated"`
}

func (a *App) scanRepoWikiSnapshot(ctx context.Context, projectPath string, ws *repoWikiWorkspace) (repoWikiSnapshot, error) {
	switch ws.kind {
	case "cloud":
		raw, err := a.cloudAgentOp(ws.instanceID, "cloud_repo_wiki_snapshot", map[string]any{})
		if err != nil {
			return repoWikiSnapshot{}, err
		}
		var snapshot repoWikiSnapshot
		if err := json.Unmarshal([]byte(raw), &snapshot); err != nil {
			return repoWikiSnapshot{}, fmt.Errorf("云端仓库快照无法读取")
		}
		return snapshot, nil
	case "remote":
		return a.scanRemoteRepoWikiSnapshot(ctx, ws)
	default:
		return scanLocalRepoWikiSnapshot(ctx, ws.root)
	}
}

func scanLocalRepoWikiSnapshot(ctx context.Context, root string) (repoWikiSnapshot, error) {
	snapshot, err := scanLocalRepoWikiMetadata(ctx, root)
	if err != nil {
		return repoWikiSnapshot{}, err
	}
	if err := readLocalRepoWikiBodies(ctx, root, &snapshot); err != nil {
		return repoWikiSnapshot{}, err
	}
	return snapshot, nil
}

// scanLocalRepoWikiMetadata walks a bounded sample of the tree without
// reading file bodies. Directory budget is spent on high-value directories
// first, and the file cap keeps the highest-scoring paths instead of whatever
// the walk happened to see first.
func scanLocalRepoWikiMetadata(ctx context.Context, root string) (repoWikiSnapshot, error) {
	result := repoWikiSnapshot{RootName: filepath.Base(root), Files: []repoWikiSnapshotFile{}}
	var selected repoWikiFileAccumulator
	dirs := 0
	truncated := false
	var walk func(string, string, int) error
	walk = func(dir, rel string, depth int) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if dirs >= repoWikiMaxDirs || depth > repoWikiMaxDepth {
			truncated = true
			return nil
		}
		dirs++
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil
		}
		repoWikiSortEntries(entries)
		subdirs := make([]os.DirEntry, 0)
		for _, entry := range entries {
			name := entry.Name()
			if repoWikiSkipName(name) {
				continue
			}
			childRel := name
			if rel != "" {
				childRel = filepath.ToSlash(filepath.Join(rel, name))
			}
			if entry.IsDir() {
				// Directory reparse points still report IsDir. Following one
				// reads another tree and spends the directory budget outside
				// this project. The remote scanner already refuses them.
				if repoWikiFollowsDirectory(entry) {
					subdirs = append(subdirs, entry)
				}
				continue
			}
			info, infoErr := entry.Info()
			if infoErr != nil || !info.Mode().IsRegular() || info.Size() > repoWikiMaxFileBytes || !repoWikiTextFile(name) {
				continue
			}
			selected.add(repoWikiSnapshotFile{Path: childRel, Size: info.Size(), ModifiedAt: info.ModTime().UnixNano()})
		}
		for _, entry := range subdirs {
			childRel := entry.Name()
			if rel != "" {
				childRel = filepath.ToSlash(filepath.Join(rel, entry.Name()))
			}
			if err := walk(filepath.Join(dir, entry.Name()), childRel, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(root, "", 0); err != nil {
		return repoWikiSnapshot{}, err
	}
	result.Files = selected.files
	if result.Files == nil {
		result.Files = []repoWikiSnapshotFile{}
	}
	result.Truncated = truncated || selected.truncated
	sortRepoWikiSnapshotFiles(result.Files)
	return result, nil
}

func readLocalRepoWikiBodies(ctx context.Context, root string, snapshot *repoWikiSnapshot) error {
	if snapshot == nil {
		return nil
	}
	readBytes := 0
	for i := range snapshot.Files {
		if i >= repoWikiReadFiles || readBytes >= repoWikiMaxReadBytes {
			break
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		file := &snapshot.Files[i]
		limit := repoWikiReadFileBytes
		if remaining := repoWikiMaxReadBytes - readBytes; limit > remaining {
			limit = remaining
		}
		handle, err := os.Open(filepath.Join(root, filepath.FromSlash(file.Path)))
		if err != nil {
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
			file.Content = ""
			continue
		}
		file.Content = string(raw)
		readBytes += len(raw)
	}
	return nil
}

type repoWikiFileAccumulator struct {
	files      []repoWikiSnapshotFile
	worst      int
	worstScore int
	worstReady bool
	truncated  bool
}

func (s *repoWikiFileAccumulator) add(file repoWikiSnapshotFile) {
	if s.files == nil {
		s.files = make([]repoWikiSnapshotFile, 0, 64)
	}
	if len(s.files) < repoWikiMaxFiles {
		s.files = append(s.files, file)
		s.worstReady = false
		return
	}
	s.truncated = true
	score := repoWikiFileScore(file.Path)
	if !s.worstReady {
		s.worst = 0
		s.worstScore = repoWikiFileScore(s.files[0].Path)
		for i := 1; i < len(s.files); i++ {
			value := repoWikiFileScore(s.files[i].Path)
			if repoWikiScoreWorse(value, s.files[i].Path, s.worstScore, s.files[s.worst].Path) {
				s.worst = i
				s.worstScore = value
			}
		}
		s.worstReady = true
	}
	if !repoWikiScoreBetter(score, file.Path, s.worstScore, s.files[s.worst].Path) {
		return
	}
	s.files[s.worst] = file
	s.worstReady = false
}

func repoWikiScoreWorse(score int, path string, otherScore int, otherPath string) bool {
	return score < otherScore || (score == otherScore && path > otherPath)
}

func repoWikiScoreBetter(score int, path string, otherScore int, otherPath string) bool {
	return score > otherScore || (score == otherScore && path < otherPath)
}

func repoWikiFollowsDirectory(entry os.DirEntry) bool {
	info, err := entry.Info()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeSymlink == 0 && info.IsDir()
}

func repoWikiDirRank(name string) int {
	switch strings.ToLower(name) {
	case "cmd", "src", "app", "internal", "api", "lib", "core", "server", "pkg", "services", "service", "docs", "doc":
		return 3
	case "testdata", "tests", "test", "testing", "third_party", "thirdparty", "examples", "example", "fixtures", "fixture", "generated", "gen":
		return 0
	default:
		return 1
	}
}

func repoWikiSortEntries(entries []os.DirEntry) {
	sort.SliceStable(entries, func(i, j int) bool {
		leftDir, rightDir := entries[i].IsDir(), entries[j].IsDir()
		if leftDir != rightDir {
			return leftDir
		}
		if leftDir {
			leftRank, rightRank := repoWikiDirRank(entries[i].Name()), repoWikiDirRank(entries[j].Name())
			if leftRank != rightRank {
				return leftRank > rightRank
			}
		}
		return entries[i].Name() < entries[j].Name()
	})
}

func sortRepoWikiSnapshotFiles(files []repoWikiSnapshotFile) {
	sort.SliceStable(files, func(i, j int) bool {
		left, right := repoWikiFileScore(files[i].Path), repoWikiFileScore(files[j].Path)
		if left != right {
			return left > right
		}
		return files[i].Path < files[j].Path
	})
}

func (a *App) scanRemoteRepoWikiSnapshot(ctx context.Context, ws *repoWikiWorkspace) (repoWikiSnapshot, error) {
	sessionID, root, err := a.acpRemoteSSHSession(ws.projectPath)
	if err != nil {
		return repoWikiSnapshot{}, err
	}
	raw, err := a.codingWorkbenchRemoteExec(sessionID, remotePythonCommand(repoWikiRemoteSnapshotScript)+" "+remoteShellQuote(root), 25*time.Second)
	if err != nil {
		return repoWikiSnapshot{}, err
	}
	var snapshot repoWikiSnapshot
	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &snapshot); err != nil {
		return repoWikiSnapshot{}, fmt.Errorf("远程仓库快照无法读取")
	}
	return snapshot, nil
}

func repoWikiSkipName(name string) bool {
	switch strings.ToLower(name) {
	case ".git", ".repowiki", "node_modules", "vendor", "dist", "build", "target", "coverage", ".next", ".nuxt", "out", "bin", "obj", "__pycache__":
		return true
	}
	return strings.HasPrefix(name, ".")
}

func repoWikiTextFile(name string) bool {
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

func repoWikiFileScore(rel string) int {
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

const repoWikiRemoteSnapshotScript = `import os, sys, json
root = os.path.realpath(sys.argv[1])
max_files = 600
max_dirs = 150
max_depth = 6
max_file_bytes = 512 * 1024
read_file_bytes = 16 * 1024
read_files = 18
max_read_bytes = 256 * 1024
skip_dirs = {'.git', '.repowiki', 'node_modules', 'vendor', 'dist', 'build', 'target', 'coverage', '.next', '.nuxt', 'out', 'bin', 'obj', '__pycache__'}
text_ext = {'.go','.rs','.ts','.tsx','.js','.jsx','.mjs','.cjs','.py','.java','.kt','.kts','.cs','.c','.h','.cc','.cpp','.hpp','.m','.mm','.swift','.rb','.php','.vue','.svelte','.scala','.dart','.lua','.gradle','.ex','.exs','.sh','.bash','.zsh','.ps1','.sql','.proto','.graphql','.gql','.html','.css','.scss','.sass','.less','.yaml','.yml','.toml','.json','.xml','.md','.txt','.mod','.sum'}
text_names = {'readme','license','makefile','dockerfile','go.mod','go.sum','go.work','cargo.toml','package.json','pyproject.toml','cmakelists.txt','gemfile','composer.json'}
files = []
truncated = False
dirs = 0
def skip(name):
    return name.startswith('.') or name.lower() in skip_dirs
def text_file(name):
    return os.path.splitext(name)[1].lower() in text_ext or name.lower() in text_names
def score(rel):
    base = os.path.basename(rel).lower()
    value = 10
    if base in {'readme.md','readme.rst','readme.txt','readme','go.mod','package.json','cargo.toml','pyproject.toml','cmakelists.txt','requirements.txt'}:
        value += 300
    elif base in {'main.go','app.go','server.go','index.ts','index.tsx','main.ts','app.tsx','main.py','app.py'}:
        value += 120
    if rel.startswith('docs/') or rel.startswith('doc/'):
        value += 50
    if 'api' in rel.lower() or 'route' in rel.lower():
        value += 40
    if 'test' in rel.lower():
        value -= 5
    return value
def dir_rank(name):
    low = name.lower()
    if low in {'cmd', 'src', 'app', 'internal', 'api', 'lib', 'core', 'server', 'pkg', 'services', 'service', 'docs', 'doc'}:
        return 3
    if low in {'testdata', 'tests', 'test', 'testing', 'third_party', 'thirdparty', 'examples', 'example', 'fixtures', 'fixture', 'generated', 'gen'}:
        return 0
    return 1
def consider(item):
    global truncated
    if len(files) < max_files:
        files.append(item)
        return
    truncated = True
    new_score = score(item['path'])
    worst = 0
    worst_score = score(files[0]['path'])
    for index in range(1, len(files)):
        value = score(files[index]['path'])
        if value < worst_score or (value == worst_score and files[index]['path'] > files[worst]['path']):
            worst = index
            worst_score = value
    if new_score > worst_score or (new_score == worst_score and item['path'] < files[worst]['path']):
        files[worst] = item
def walk(directory, rel, depth):
    global dirs, truncated
    if dirs >= max_dirs or depth > max_depth:
        truncated = True
        return
    dirs += 1
    try:
        entries = list(os.scandir(directory))
    except OSError:
        return
    def sort_key(entry):
        try:
            is_dir = entry.is_dir(follow_symlinks=False)
        except OSError:
            is_dir = False
        return (0 if is_dir else 1, -(dir_rank(entry.name) if is_dir else 0), entry.name)
    entries.sort(key=sort_key)
    subdirs = []
    for entry in entries:
        if skip(entry.name):
            continue
        child = entry.name if not rel else rel + '/' + entry.name
        try:
            is_dir = entry.is_dir(follow_symlinks=False)
        except OSError:
            continue
        if is_dir:
            subdirs.append((entry, child))
            continue
        try:
            info = entry.stat(follow_symlinks=False)
            is_file = entry.is_file(follow_symlinks=False)
        except OSError:
            continue
        if not is_file or info.st_size > max_file_bytes or not text_file(entry.name):
            continue
        consider({'path': child, 'size': info.st_size, 'modified_at': info.st_mtime_ns})
    for entry, child in subdirs:
        walk(entry.path, child, depth + 1)
walk(root, '', 0)
files.sort(key=lambda item: (-score(item['path']), item['path']))
read_bytes = 0
for item in files[:read_files]:
    if read_bytes >= max_read_bytes:
        break
    limit = min(read_file_bytes, max_read_bytes - read_bytes)
    try:
        with open(os.path.join(root, item['path']), 'rb') as handle:
            raw = handle.read(limit + 1)
        if len(raw) > limit:
            item['truncated'] = True
            raw = raw[:limit]
        try:
            text = raw.decode('utf-8')
        except UnicodeDecodeError as err:
            if err.reason != 'unexpected end of data':
                continue
            raw = raw[:err.start]
            text = raw.decode('utf-8')
            item['truncated'] = True
        if '\x00' in text:
            continue
    except OSError:
        continue
    item['content'] = text
    read_bytes += len(raw)
print(json.dumps({'root_name': os.path.basename(root), 'files': files, 'truncated': truncated}, ensure_ascii=True))
`
