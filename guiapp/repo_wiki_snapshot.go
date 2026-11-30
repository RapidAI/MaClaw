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
	repoWikiMaxFiles         = 600
	repoWikiMaxDirs          = 150
	repoWikiMaxDepth         = 6
	repoWikiMaxEntriesPerDir = 1000
	repoWikiMaxScanEntries   = 20000
	repoWikiMaxFileBytes     = 512 * 1024
	repoWikiReadFileBytes    = 16 * 1024
	repoWikiReadFiles        = 18
	repoWikiMaxReadBytes     = 256 * 1024
	repoWikiMaxPageBytes     = 512 * 1024
)

// Snapshot sampling ranks a wider per-directory scan, then keeps the walk
// window. ReadDir order is not rank order, so the keep cap has to apply
// after the sort. The page listing still uses the raw reader.
var (
	repoWikiSnapshotDirKeepLimit = repoWikiMaxEntriesPerDir
	repoWikiSnapshotDirScanLimit = repoWikiMaxScanEntries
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

func (a *App) scanRepoWikiSnapshot(ctx context.Context, projectPath string, ws *repoWikiWorkspace, includeBodies bool) (repoWikiSnapshot, error) {
	switch ws.kind {
	case "cloud":
		raw, err := a.cloudAgentOpContext(ctx, ws.instanceID, "cloud_repo_wiki_snapshot", map[string]any{"include_bodies": includeBodies})
		if err != nil {
			return repoWikiSnapshot{}, err
		}
		var snapshot repoWikiSnapshot
		if err := json.Unmarshal([]byte(raw), &snapshot); err != nil {
			return repoWikiSnapshot{}, fmt.Errorf("云端仓库快照无法读取")
		}
		return snapshot, nil
	case "remote":
		return a.scanRemoteRepoWikiSnapshot(ctx, ws, includeBodies)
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
	// A directory replacement must not redirect the walk outside the project.
	rootHandle, err := os.OpenRoot(root)
	if err != nil {
		return repoWikiSnapshot{}, err
	}
	defer rootHandle.Close()
	var selected repoWikiFileAccumulator
	dirs := 0
	entriesSeen := 0
	truncated := false
	var walk func(string, int) error
	walk = func(rel string, depth int) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if dirs >= repoWikiMaxDirs || depth > repoWikiMaxDepth || entriesSeen >= repoWikiMaxScanEntries {
			truncated = true
			return nil
		}
		dirs++
		dirName := rel
		if dirName == "" {
			dirName = "."
		}
		handle, err := rootHandle.Open(dirName)
		if err != nil {
			return nil
		}
		entries, entryTruncated, readErr := readRepoWikiRankedDirEntries(handle, rel, repoWikiSnapshotDirKeepLimit, repoWikiSnapshotDirScanLimit)
		_ = handle.Close()
		if readErr != nil {
			return nil
		}
		truncated = truncated || entryTruncated
		subdirs := make([]string, 0)
		for _, entry := range entries {
			if entriesSeen >= repoWikiMaxScanEntries {
				truncated = true
				return nil
			}
			entriesSeen++
			name := entry.Name()
			if repoWikiSkipName(name) {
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
			if infoErr != nil || !info.Mode().IsRegular() || info.Size() > repoWikiMaxFileBytes || !repoWikiTextFile(name) {
				continue
			}
			selected.add(repoWikiSnapshotFile{Path: childRel, Size: info.Size(), ModifiedAt: info.ModTime().UnixNano()})
		}
		for _, childRel := range subdirs {
			if err := walk(childRel, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk("", 0); err != nil {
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

func readRepoWikiDirEntries(handle *os.File, limit int) ([]os.DirEntry, bool, error) {
	entries, err := handle.ReadDir(limit)
	if err != nil && err != io.EOF {
		return nil, false, err
	}
	if len(entries) < limit {
		return entries, false, nil
	}
	extra, err := handle.ReadDir(1)
	if err != nil && err != io.EOF {
		return nil, false, err
	}
	return entries, len(extra) > 0, nil
}

// readRepoWikiRankedDirEntries scans up to scan directory entries and ranks
// them. Directories and files then each keep their own window: one shared
// prefix lets directories crowd out every file beside them. Truncated is
// set when the scan ceiling stopped early or either window dropped an entry.
func readRepoWikiRankedDirEntries(handle *os.File, parent string, keep, scan int) ([]os.DirEntry, bool, error) {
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
	repoWikiSortEntries(entries)
	kept, dropped := repoWikiTrimRankedEntries(entries, parent, keep)
	if dropped {
		truncated = true
	}
	return kept, truncated, nil
}

// repoWikiTrimRankedEntries keeps the highest-ranked directories and the
// highest-scoring files. Directory order is already rank order. File order
// in the scanned slice is only the name order, so the file window is scored
// again before the cap.
func repoWikiTrimRankedEntries(entries []os.DirEntry, parent string, keep int) ([]os.DirEntry, bool) {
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
		left := repoWikiChildRel(parent, files[i].Name())
		right := repoWikiChildRel(parent, files[j].Name())
		leftScore, rightScore := repoWikiFileScore(left), repoWikiFileScore(right)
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

func repoWikiChildRel(parent, name string) string {
	if parent == "" {
		return name
	}
	return parent + "/" + name
}

func readLocalRepoWikiBodies(ctx context.Context, root string, snapshot *repoWikiSnapshot) error {
	if snapshot == nil {
		return nil
	}
	rootHandle, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer rootHandle.Close()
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
		rel := filepath.FromSlash(file.Path)
		info, err := rootHandle.Lstat(rel)
		if err != nil || !info.Mode().IsRegular() || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			continue
		}
		handle, err := rootHandle.Open(rel)
		if err != nil {
			continue
		}
		opened, statErr := handle.Stat()
		if statErr != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
			_ = handle.Close()
			continue
		}
		raw, readErr := io.ReadAll(io.LimitReader(handle, int64(limit+1)))
		bodyInfo, statErr := handle.Stat()
		_ = handle.Close()
		if readErr != nil {
			continue
		}
		if statErr != nil || !bodyInfo.Mode().IsRegular() {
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

func (a *App) scanRemoteRepoWikiSnapshot(ctx context.Context, ws *repoWikiWorkspace, includeBodies bool) (repoWikiSnapshot, error) {
	include := "0"
	if includeBodies {
		include = "1"
	}
	raw, err := a.codingWorkbenchRemoteExecContext(ctx, ws.sessionID, remotePythonCommand(repoWikiRemoteSnapshotScript)+" "+remoteShellQuote(ws.root)+" "+include, 25*time.Second)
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

const repoWikiRemoteSnapshotScript = `import os, sys, json, stat
root = os.path.realpath(sys.argv[1])
include_bodies = len(sys.argv) < 3 or sys.argv[2] == '1'
max_output_bytes = 768 * 1024
supports_dir_fd = os.open in os.supports_dir_fd
supports_scandir_fd = os.scandir in os.supports_fd
max_files = 600
max_dirs = 150
max_depth = 6
max_entries_per_dir = 1000
max_dir_scan = 20000
max_scan_entries = 20000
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
entries_seen = 0
worst_index = None
worst_score = None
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
    global truncated, worst_index, worst_score
    if len(files) < max_files:
        files.append(item)
        worst_index = None
        return
    truncated = True
    new_score = score(item['path'])
    if worst_index is None:
        worst_index = 0
        worst_score = score(files[0]['path'])
        for index in range(1, len(files)):
            value = score(files[index]['path'])
            if value < worst_score or (value == worst_score and files[index]['path'] > files[worst_index]['path']):
                worst_index = index
                worst_score = value
    if new_score > worst_score or (new_score == worst_score and item['path'] < files[worst_index]['path']):
        files[worst_index] = item
        worst_index = None
def checked_path(rel, want_dir=False):
    parts = rel.split('/') if rel else []
    original = os.path.join(root, *parts)
    resolved = os.path.realpath(original)
    if os.path.commonpath([root, resolved]) != root:
        raise OSError('path escapes repository')
    if want_dir:
        if not os.path.isdir(resolved):
            raise OSError('not a directory')
    else:
        info = os.lstat(original)
        if not stat.S_ISREG(info.st_mode) or os.path.islink(original):
            raise OSError('not a regular file')
    return original, resolved
def open_beneath(rel, want_dir=False):
    if not supports_dir_fd:
        original, resolved = checked_path(rel, want_dir)
        return os.open(resolved if want_dir else original, os.O_RDONLY)
    dir_flags = os.O_RDONLY | getattr(os, 'O_DIRECTORY', 0) | getattr(os, 'O_NOFOLLOW', 0)
    file_flags = os.O_RDONLY | getattr(os, 'O_NOFOLLOW', 0)
    flags = dir_flags if want_dir else file_flags
    fd = os.open(root, dir_flags)
    try:
        parts = rel.split('/') if rel else []
        for index, part in enumerate(parts):
            next_fd = os.open(part, flags if index == len(parts) - 1 else dir_flags, dir_fd=fd)
            os.close(fd)
            fd = next_fd
        return fd
    except Exception:
        os.close(fd)
        raise
def walk(rel, depth):
    global dirs, entries_seen, truncated
    if dirs >= max_dirs or depth > max_depth or entries_seen >= max_scan_entries:
        truncated = True
        return
    dirs += 1
    try:
        if supports_scandir_fd:
            fd = open_beneath(rel, True)
            scan_target = fd
        else:
            fd = None
            _, scan_target = checked_path(rel, True)
    except OSError:
        return
    try:
        with os.scandir(scan_target) as iterator:
            # Rank a wider scan, then keep the walk window. Copy name and
            # stat before scandir closes: an fd scandir drops DirEntry then.
            scanned = []
            for entry in iterator:
                if len(scanned) >= max_dir_scan:
                    truncated = True
                    break
                try:
                    is_dir = entry.is_dir(follow_symlinks=False)
                except OSError:
                    continue
                scanned.append((entry.name, is_dir, entry))
            def sort_key(item):
                name, is_dir, _entry = item
                return (0 if is_dir else 1, -(dir_rank(name) if is_dir else 0), name)
            scanned.sort(key=sort_key)
            # Directories keep rank order. Files are rescored: name order
            # would keep aaa.txt and drop main.go before the file cap.
            # Local names stay off the walk counters dirs and files.
            dir_rows = [item for item in scanned if item[1]]
            file_rows = [item for item in scanned if not item[1]]
            def file_key(item):
                child = item[0] if not rel else rel + '/' + item[0]
                return (-score(child), child)
            file_rows.sort(key=file_key)
            if len(dir_rows) > max_entries_per_dir or len(file_rows) > max_entries_per_dir:
                truncated = True
            scanned = dir_rows[:max_entries_per_dir] + file_rows[:max_entries_per_dir]
            kept = []
            for name, is_dir, entry in scanned:
                if is_dir:
                    kept.append((name, True, False, 0, 0))
                    continue
                try:
                    info = entry.stat(follow_symlinks=False)
                    is_file = entry.is_file(follow_symlinks=False)
                except OSError:
                    kept.append((name, False, False, 0, 0))
                    continue
                kept.append((name, False, is_file, info.st_size, info.st_mtime_ns))
        subdirs = []
        for name, is_dir, is_file, size, mtime in kept:
            if entries_seen >= max_scan_entries:
                truncated = True
                return
            entries_seen += 1
            if skip(name):
                continue
            child = name if not rel else rel + '/' + name
            if is_dir:
                subdirs.append(child)
                continue
            if not is_file or size > max_file_bytes or not text_file(name):
                continue
            consider({'path': child, 'size': size, 'modified_at': mtime})
    except OSError:
        return
    finally:
        if fd is not None:
            os.close(fd)
    for child in subdirs:
        walk(child, depth + 1)
walk('', 0)
files.sort(key=lambda item: (-score(item['path']), item['path']))
read_bytes = 0
if include_bodies:
    for item in files[:read_files]:
        if read_bytes >= max_read_bytes:
            break
        limit = min(read_file_bytes, max_read_bytes - read_bytes)
        try:
            fd = open_beneath(item['path'])
            with os.fdopen(fd, 'rb') as handle:
                raw = handle.read(limit + 1)
                current = os.fstat(handle.fileno())
            item['size'] = current.st_size
            item['modified_at'] = current.st_mtime_ns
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
def payload():
    return json.dumps({'root_name': os.path.basename(root), 'files': files, 'truncated': truncated}, ensure_ascii=True, separators=(',', ':')).encode('utf-8')
encoded = payload()
if len(encoded) > max_output_bytes:
    # Bodies are outside the tree fingerprint. Drop them before shrinking
    # the file list or marking the walk truncated, so a metadata scan still
    # matches and the next refresh can skip this second walk.
    body_indexes = [index for index, item in enumerate(files) if item.get('content')]
    while body_indexes and len(encoded) > max_output_bytes:
        cut = max(1, len(body_indexes) // 2)
        for index in body_indexes[-cut:]:
            files[index].pop('content', None)
            files[index].pop('truncated', None)
        body_indexes = body_indexes[:-cut]
        encoded = payload()
    if len(encoded) > max_output_bytes:
        truncated = True
        while len(encoded) > max_output_bytes and len(files) > 1:
            cut = max(1, len(files) // 2)
            del files[-cut:]
            encoded = payload()
        if len(encoded) > max_output_bytes:
            raise SystemExit('Repo Wiki snapshot metadata exceeds output limit')
sys.stdout.buffer.write(encoded)
sys.stdout.buffer.write(b'\n')
`
