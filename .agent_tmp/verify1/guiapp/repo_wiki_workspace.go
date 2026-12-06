package guiapp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"
)

type repoWikiWorkspace struct {
	ctx                context.Context
	kind               string
	app                *App
	projectPath        string
	root               string
	sessionID          string
	instanceID         string
	createdDirIdentity string
	createdDirInfo     os.FileInfo
}

func (a *App) newRepoWikiWorkspace(projectPath string) (*repoWikiWorkspace, error) {
	return a.newRepoWikiWorkspaceContext(context.Background(), projectPath)
}

func (a *App) newRepoWikiWorkspaceContext(ctx context.Context, projectPath string) (*repoWikiWorkspace, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	projectPath = normalizeProjectSessionPath(projectPath)
	if a == nil || projectPath == "" {
		return nil, fmt.Errorf("project path is required")
	}
	if instanceID := cloudAgentBrowseInstanceID(projectPath); instanceID != "" {
		return &repoWikiWorkspace{ctx: ctx, kind: "cloud", app: a, projectPath: projectPath, instanceID: instanceID}, nil
	}
	if a.GetCodingWorkbenchStatus(projectPath).Kind == "remote" {
		sessionID, root, err := a.acpRemoteSSHSession(projectPath)
		if err != nil {
			return nil, err
		}
		return &repoWikiWorkspace{ctx: ctx, kind: "remote", app: a, projectPath: projectPath, root: root, sessionID: sessionID}, nil
	}
	root, err := codingWorkbenchBrowserLocalRoot(a, projectPath)
	if err != nil {
		return nil, err
	}
	return &repoWikiWorkspace{ctx: ctx, kind: "local", app: a, projectPath: projectPath, root: root}, nil
}

func (w *repoWikiWorkspace) context() context.Context {
	if w != nil && w.ctx != nil {
		return w.ctx
	}
	return context.Background()
}

func (w *repoWikiWorkspace) dirExists() (bool, error) {
	if err := w.context().Err(); err != nil {
		return false, err
	}
	switch w.kind {
	case "cloud":
		props, err := w.app.getCloudAgentWorkbenchEntryPropertiesContext(w.context(), w.instanceID, repoWikiDir)
		if err == nil {
			return props.IsDir, nil
		}
		if repoWikiMissingError(err) {
			return false, nil
		}
		return false, err
	case "remote":
		raw, err := w.app.codingWorkbenchRemoteExecContext(w.context(), w.sessionID, remotePythonCommand(repoWikiRemoteExistsScript)+" "+remoteShellQuote(w.root), 10*time.Second)
		if err != nil {
			return false, err
		}
		var payload struct {
			Exists bool `json:"exists"`
		}
		if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &payload); err != nil {
			return false, fmt.Errorf("远程 Repo Wiki 状态无法读取")
		}
		return payload.Exists, nil
	default:
		return repoWikiLocalDirExists(w.root)
	}
}

// repoWikiPageListLimit is the catalog page size. Tests shrink it so a
// required page is guaranteed to fall outside the returned window.
var repoWikiPageListLimit = repoWikiMaxEntriesPerDir

func (w *repoWikiWorkspace) listPages() ([]RepoWikiPage, error) {
	pages, _, err := w.listWikiPages()
	if err != nil {
		return nil, err
	}
	if repoWikiHasExactRequiredPages(pages) {
		return pages, nil
	}
	// The directory entry spells the name the volume stored. On a
	// case-insensitive volume that spelling can be Index.md while the
	// canonical page index.md still opens. A capped window can hide the
	// name entirely. Either way, open the canonical path before calling
	// the page missing, or every refresh regenerates.
	return w.withRequiredPages(pages)
}

func (w *repoWikiWorkspace) listWikiPages() ([]RepoWikiPage, bool, error) {
	if err := w.context().Err(); err != nil {
		return nil, false, err
	}
	entries := []CodingWorkbenchDirectoryEntry{}
	truncated := false
	switch w.kind {
	case "cloud":
		listing, err := w.app.getCloudAgentWorkbenchDirectoryContext(w.context(), w.instanceID, repoWikiDir)
		if err != nil {
			return nil, false, err
		}
		entries = listing.Entries
		truncated = listing.Truncated
	case "remote":
		listing, err := w.app.readRemoteCodingWorkbenchDirectoryContext(w.context(), w.sessionID, w.root, repoWikiDir)
		if err != nil {
			return nil, false, err
		}
		entries = listing.Entries
		truncated = listing.Truncated
	default:
		wikiRoot, err := openRepoWikiLocalRoot(w.root)
		if err != nil {
			return nil, false, err
		}
		defer wikiRoot.Close()
		dir, err := wikiRoot.Open(".")
		if err != nil {
			return nil, false, err
		}
		defer dir.Close()
		children, more, err := readRepoWikiDirEntries(dir, repoWikiPageListLimit)
		if err != nil {
			return nil, false, err
		}
		truncated = more
		for _, child := range children {
			if !child.Type().IsRegular() || strings.HasPrefix(child.Name(), ".") {
				continue
			}
			entries = append(entries, CodingWorkbenchDirectoryEntry{Name: child.Name(), Path: repoWikiDir + "/" + child.Name(), IsRegular: true, RegularKnown: true})
		}
	}
	return repoWikiPagesFromEntries(entries), truncated, nil
}

func (w *repoWikiWorkspace) withRequiredPages(pages []RepoWikiPage) ([]RepoWikiPage, error) {
	have := make(map[string]bool, len(pages))
	for _, page := range pages {
		have[path.Base(page.Path)] = true
	}
	for _, name := range repoWikiRequiredPages {
		if have[name] {
			continue
		}
		if _, err := w.readFile(repoWikiDir+"/"+name, 1); err != nil {
			if w.context().Err() != nil {
				return nil, w.context().Err()
			}
			continue
		}
		pagePath := repoWikiDir + "/" + name
		pages = append(pages, RepoWikiPage{Path: pagePath, Title: repoWikiPageTitle(pagePath)})
	}
	pages = collapseRepoWikiCaseAliases(pages)
	sortRepoWikiPages(pages)
	return pages, nil
}

func repoWikiHasExactRequiredPages(pages []RepoWikiPage) bool {
	have := make(map[string]bool, len(pages))
	for _, page := range pages {
		have[path.Base(page.Path)] = true
	}
	for _, name := range repoWikiRequiredPages {
		if !have[name] {
			return false
		}
	}
	return true
}

// collapseRepoWikiCaseAliases drops a differently spelled directory entry
// once the canonical required page is confirmed. The catalog then has one
// index.md, and the readiness check sees the page generation looks for.
func collapseRepoWikiCaseAliases(pages []RepoWikiPage) []RepoWikiPage {
	confirmed := make(map[string]bool, len(repoWikiRequiredPages))
	for _, page := range pages {
		name := path.Base(page.Path)
		for _, required := range repoWikiRequiredPages {
			if name == required {
				confirmed[required] = true
			}
		}
	}
	if len(confirmed) == 0 {
		return pages
	}
	filtered := make([]RepoWikiPage, 0, len(pages))
	for _, page := range pages {
		name := path.Base(page.Path)
		drop := false
		for required, ok := range confirmed {
			if ok && name != required && strings.EqualFold(name, required) {
				drop = true
				break
			}
		}
		if !drop {
			filtered = append(filtered, page)
		}
	}
	return filtered
}

func repoWikiPagesFromEntries(entries []CodingWorkbenchDirectoryEntry) []RepoWikiPage {
	pages := make([]RepoWikiPage, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir || (entry.RegularKnown && !entry.IsRegular) || !strings.HasSuffix(strings.ToLower(entry.Name), ".md") {
			continue
		}
		pagePath := repoWikiDir + "/" + entry.Name
		pages = append(pages, RepoWikiPage{Path: pagePath, Title: repoWikiPageTitle(pagePath)})
	}
	sortRepoWikiPages(pages)
	return pages
}

func sortRepoWikiPages(pages []RepoWikiPage) {
	sort.Slice(pages, func(i, j int) bool {
		if path.Base(pages[i].Path) == "index.md" {
			return true
		}
		if path.Base(pages[j].Path) == "index.md" {
			return false
		}
		return pages[i].Path < pages[j].Path
	})
}

func (w *repoWikiWorkspace) readFile(relativePath string, maxBytes int) ([]byte, error) {
	if err := w.context().Err(); err != nil {
		return nil, err
	}
	cleaned, err := cleanRepoWikiPagePath(relativePath)
	if err != nil && relativePath != repoWikiStateFile {
		return nil, err
	}
	if relativePath == repoWikiStateFile {
		cleaned = repoWikiStateFile
	}
	rel := strings.TrimPrefix(cleaned, repoWikiDir+"/")
	switch w.kind {
	case "cloud":
		_, _, _, data, _, err := w.app.cloudAgentReadFileContext(w.context(), w.instanceID, cleaned, int64(maxBytes))
		return data, err
	case "remote":
		raw, err := w.app.codingWorkbenchRemoteExecContext(w.context(), w.sessionID, remotePythonCommand(repoWikiRemoteReadScript)+" "+remoteShellQuote(w.root)+" "+remoteShellQuote(rel)+" "+fmt.Sprintf("%d", maxBytes), 15*time.Second)
		if err != nil {
			return nil, err
		}
		var payload struct {
			Data string `json:"data_base64"`
		}
		if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &payload); err != nil {
			return nil, fmt.Errorf("远程 Repo Wiki 页面无法读取")
		}
		return base64.StdEncoding.DecodeString(payload.Data)
	default:
		return readRepoWikiLocalFile(w.root, cleaned, maxBytes)
	}
}

func (w *repoWikiWorkspace) writeFile(relativePath string, data []byte) error {
	if err := w.context().Err(); err != nil {
		return err
	}
	cleaned, err := cleanRepoWikiPagePath(relativePath)
	if err != nil && relativePath != repoWikiStateFile {
		return err
	}
	if relativePath == repoWikiStateFile {
		cleaned = repoWikiStateFile
	}
	rel := strings.TrimPrefix(cleaned, repoWikiDir+"/")
	switch w.kind {
	case "cloud":
		_, err := w.app.cloudAgentOpContext(w.context(), w.instanceID, "cloud_repo_wiki_write", map[string]any{
			"path":        cleaned,
			"data_base64": base64.StdEncoding.EncodeToString(data),
		})
		return err
	case "remote":
		_, err := w.app.codingWorkbenchRemoteExecContext(w.context(), w.sessionID, remotePythonCommand(repoWikiRemoteWriteScript)+" "+remoteShellQuote(w.root)+" "+remoteShellQuote(rel)+" "+remoteShellQuote(base64.StdEncoding.EncodeToString(data)), 20*time.Second)
		return err
	default:
		return writeRepoWikiLocalFile(w.root, cleaned, data)
	}
}

func (w *repoWikiWorkspace) removeFile(relativePath string) error {
	if err := w.context().Err(); err != nil {
		return err
	}
	cleaned, err := cleanRepoWikiPagePath(relativePath)
	if err != nil && relativePath != repoWikiStateFile {
		return err
	}
	if relativePath == repoWikiStateFile {
		cleaned = repoWikiStateFile
	}
	rel := strings.TrimPrefix(cleaned, repoWikiDir+"/")
	switch w.kind {
	case "cloud":
		_, err := w.app.cloudAgentOpContext(w.context(), w.instanceID, "cloud_repo_wiki_delete", map[string]any{"path": cleaned})
		return err
	case "remote":
		_, err := w.app.codingWorkbenchRemoteExecContext(w.context(), w.sessionID, remotePythonCommand(repoWikiRemoteDeleteScript)+" "+remoteShellQuote(w.root)+" "+remoteShellQuote(rel), 15*time.Second)
		return err
	default:
		wikiRoot, err := openRepoWikiLocalRoot(w.root)
		if err != nil {
			return err
		}
		defer wikiRoot.Close()
		info, err := wikiRoot.Lstat(rel)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return fmt.Errorf("Repo Wiki page is not a regular file")
		}
		return wikiRoot.Remove(rel)
	}
}

// mkdirDir reports whether this call created .repowiki. An existing directory
// is success with created=false, so a later rollback does not delete it.
func (w *repoWikiWorkspace) mkdirDir() (bool, error) {
	if err := w.context().Err(); err != nil {
		return false, err
	}
	switch w.kind {
	case "cloud":
		raw, err := w.app.cloudAgentOpOnceContext(w.context(), w.instanceID, "cloud_mkdir", map[string]any{"path": repoWikiDir})
		if err != nil {
			return false, err
		}
		created, identity, err := repoWikiMkdirResult(raw)
		if created {
			w.createdDirIdentity = identity
		}
		return created, err
	case "remote":
		raw, err := w.app.codingWorkbenchRemoteExecContext(w.context(), w.sessionID, remotePythonCommand(repoWikiRemoteMkdirScript)+" "+remoteShellQuote(w.root), 10*time.Second)
		if err != nil {
			return false, err
		}
		created, identity, err := repoWikiMkdirResult(raw)
		if created {
			w.createdDirIdentity = identity
		}
		return created, err
	default:
		target := filepath.Join(w.root, repoWikiDir)
		info, err := os.Lstat(target)
		if err == nil {
			if !repoWikiLocalDirAllowed(info) {
				return false, fmt.Errorf("Repo Wiki 目录不是普通目录")
			}
			return false, nil
		}
		if !os.IsNotExist(err) {
			return false, err
		}
		if err := os.Mkdir(target, 0o755); err != nil {
			if os.IsExist(err) {
				info, statErr := os.Lstat(target)
				if statErr == nil && repoWikiLocalDirAllowed(info) {
					return false, nil
				}
			}
			return false, err
		}
		info, err = os.Lstat(target)
		if err != nil {
			return false, err
		}
		w.createdDirInfo = info
		return true, nil
	}
}

func repoWikiMkdirCreated(raw string) (bool, error) {
	created, _, err := repoWikiMkdirResult(raw)
	return created, err
}

func repoWikiMkdirResult(raw string) (bool, string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "created" {
		return true, "", nil
	}
	if raw == "existed" {
		return false, "", nil
	}
	var payload struct {
		Created  bool   `json:"created"`
		Identity string `json:"identity"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil || raw == "" {
		return false, "", fmt.Errorf("Repo Wiki 目录无法创建")
	}
	return payload.Created, payload.Identity, nil
}

func (w *repoWikiWorkspace) removeDir() error {
	if err := w.context().Err(); err != nil {
		return err
	}
	switch w.kind {
	case "cloud":
		return w.app.deleteCloudAgentWorkbenchEntryContext(w.context(), w.instanceID, repoWikiDir)
	case "remote":
		_, err := w.app.codingWorkbenchRemoteExecContext(w.context(), w.sessionID, remotePythonCommand(repoWikiRemoteRemoveScript)+" "+remoteShellQuote(w.root), 15*time.Second)
		return err
	default:
		target := filepath.Join(w.root, repoWikiDir)
		info, err := os.Lstat(target)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if !repoWikiLocalDirAllowed(info) {
			return fmt.Errorf("Repo Wiki 目录不是普通目录")
		}
		return os.RemoveAll(target)
	}
}

func (w *repoWikiWorkspace) removeCreatedDir() error {
	if err := w.context().Err(); err != nil {
		return err
	}
	switch w.kind {
	case "cloud":
		if w.createdDirIdentity == "" {
			return fmt.Errorf("Repo Wiki 目录身份未知，未执行回滚")
		}
		_, err := w.app.cloudAgentOpOnceContext(w.context(), w.instanceID, "cloud_repo_wiki_remove", map[string]any{
			"path": repoWikiDir, "expected_identity": w.createdDirIdentity,
		})
		return err
	case "remote":
		if w.createdDirIdentity == "" {
			return fmt.Errorf("Repo Wiki 目录身份未知，未执行回滚")
		}
		_, err := w.app.codingWorkbenchRemoteExecContext(w.context(), w.sessionID, remotePythonCommand(repoWikiRemoteRemoveScript)+" "+remoteShellQuote(w.root)+" "+remoteShellQuote(w.createdDirIdentity), 15*time.Second)
		return err
	default:
		if w.createdDirInfo == nil {
			return fmt.Errorf("Repo Wiki 目录身份未知，未执行回滚")
		}
		target := filepath.Join(w.root, repoWikiDir)
		info, err := os.Lstat(target)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if !repoWikiLocalDirAllowed(info) || !os.SameFile(w.createdDirInfo, info) {
			return fmt.Errorf("Repo Wiki 目录已变化，未执行回滚")
		}
		return os.RemoveAll(target)
	}
}

func (w *repoWikiWorkspace) readState() (repoWikiDiskState, error) {
	var state repoWikiDiskState
	data, err := w.readFile(repoWikiStateFile, 64*1024)
	if err != nil {
		return state, err
	}
	if err := json.Unmarshal(data, &state); err != nil {
		return state, err
	}
	return state, nil
}

func repoWikiMissingError(err error) bool {
	if err == nil {
		return false
	}
	if os.IsNotExist(err) {
		return true
	}
	message := strings.ToLower(err.Error())
	for _, marker := range []string{"no such file", "not found", "没有找到", "已经不在了", "不存在"} {
		if strings.Contains(message, marker) {
			return true
		}
	}
	return false
}

func readRepoWikiLimited(reader interface{ Read([]byte) (int, error) }, maxBytes int) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = repoWikiMaxPageBytes
	}
	data := make([]byte, 0, maxBytes)
	buffer := make([]byte, 32*1024)
	for len(data) < maxBytes {
		limit := len(buffer)
		if remaining := maxBytes - len(data); remaining < limit {
			limit = remaining
		}
		n, err := reader.Read(buffer[:limit])
		if n > 0 {
			data = append(data, buffer[:n]...)
		}
		if err != nil {
			if err == io.EOF {
				break
			}
			return nil, err
		}
	}
	return data, nil
}

func repoWikiLocalDirInfo(root string) (string, bool, error) {
	target := filepath.Join(root, repoWikiDir)
	info, err := os.Lstat(target)
	if err != nil {
		if os.IsNotExist(err) {
			return target, false, nil
		}
		return target, false, err
	}
	if !repoWikiLocalDirAllowed(info) {
		return target, false, nil
	}
	return target, true, nil
}

// Directory junctions on Windows are ModeIrregular, not ModeSymlink. Every
// local gate has to reject both, or enable treats the junction as a normal
// directory and a later rollback deletes it.
func repoWikiLocalDirAllowed(info os.FileInfo) bool {
	return info != nil && info.IsDir() && info.Mode()&(os.ModeSymlink|os.ModeIrregular) == 0
}

func repoWikiLocalDirExists(root string) (bool, error) {
	_, exists, err := repoWikiLocalDirInfo(root)
	return exists, err
}

func openRepoWikiLocalRoot(root string) (*os.Root, error) {
	projectRoot, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	info, err := projectRoot.Lstat(repoWikiDir)
	if err != nil {
		_ = projectRoot.Close()
		return nil, err
	}
	if !repoWikiLocalDirAllowed(info) {
		_ = projectRoot.Close()
		return nil, fmt.Errorf("Repo Wiki is not enabled")
	}
	wikiRoot, err := projectRoot.OpenRoot(repoWikiDir)
	_ = projectRoot.Close()
	if err != nil {
		return nil, err
	}
	opened, err := wikiRoot.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		_ = wikiRoot.Close()
		return nil, fmt.Errorf("Repo Wiki directory changed while opening")
	}
	return wikiRoot, nil
}

func readRepoWikiLocalFile(root, relativePath string, maxBytes int) ([]byte, error) {
	wikiRoot, err := openRepoWikiLocalRoot(root)
	if err != nil {
		return nil, err
	}
	defer wikiRoot.Close()
	name := strings.TrimPrefix(relativePath, repoWikiDir+"/")
	info, err := wikiRoot.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
		return nil, fmt.Errorf("Repo Wiki page is not a regular file")
	}
	handle, err := wikiRoot.Open(name)
	if err != nil {
		return nil, err
	}
	defer handle.Close()
	opened, err := handle.Stat()
	if err != nil {
		return nil, err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return nil, fmt.Errorf("Repo Wiki page changed while opening")
	}
	return readRepoWikiLimited(handle, maxBytes)
}

var repoWikiLocalWriteSequence uint64

func writeRepoWikiLocalFile(root, relativePath string, data []byte) error {
	wikiRoot, err := openRepoWikiLocalRoot(root)
	if err != nil {
		return err
	}
	defer wikiRoot.Close()
	name := strings.TrimPrefix(relativePath, repoWikiDir+"/")
	temporary := fmt.Sprintf(".repo-wiki-%d-%d", os.Getpid(), atomic.AddUint64(&repoWikiLocalWriteSequence, 1))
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

const repoWikiRemoteExistsScript = `import os, sys, json
root = os.path.realpath(sys.argv[1])
expected = os.path.join(root, '.repowiki')
print(json.dumps({'exists': os.path.realpath(expected) == expected and os.path.isdir(expected)}))
`

const repoWikiRemoteMkdirScript = `import os, sys, json
root = os.path.realpath(sys.argv[1])
expected = os.path.join(root, '.repowiki')
target = os.path.realpath(expected)
if target != expected:
    raise SystemExit('.repowiki must be a real directory inside remote work_dir')
created = False
try:
    os.mkdir(target)
    created = True
except FileExistsError:
    if os.path.islink(expected) or not os.path.isdir(expected):
        raise SystemExit('.repowiki must be a real directory inside remote work_dir')
info = os.lstat(expected)
print(json.dumps({'created': created, 'identity': '%d:%d' % (info.st_dev, info.st_ino)}))
`

const repoWikiRemoteRemoveScript = `import os, sys, shutil
root = os.path.realpath(sys.argv[1])
expected = os.path.join(root, '.repowiki')
expected_identity = sys.argv[2] if len(sys.argv) > 2 else ''
target = os.path.realpath(expected)
if target != expected:
    raise SystemExit('.repowiki must be a real directory inside remote work_dir')
if os.path.isdir(target):
    info = os.lstat(expected)
    identity = '%d:%d' % (info.st_dev, info.st_ino)
    if expected_identity and identity != expected_identity:
        raise SystemExit('.repowiki identity changed; rollback refused')
    shutil.rmtree(target)
print('OK')
`

const repoWikiRemoteWriteScript = `import os, sys, tempfile, base64, secrets, stat
root = os.path.realpath(sys.argv[1])
relative = sys.argv[2]
if relative in {'', '.', '..'} or os.path.basename(relative) != relative:
    raise SystemExit('invalid wiki page name')
try:
    data = base64.b64decode(sys.argv[3], validate=True)
except Exception:
    raise SystemExit('invalid wiki payload')
supports_dir_fd = os.open in os.supports_dir_fd and os.replace in os.supports_dir_fd
dir_flags = os.O_RDONLY | getattr(os, 'O_DIRECTORY', 0) | getattr(os, 'O_NOFOLLOW', 0)
def wiki_directory():
    expected = os.path.join(root, '.repowiki')
    if supports_dir_fd:
        root_fd = os.open(root, dir_flags)
        try:
            directory = os.open('.repowiki', dir_flags, dir_fd=root_fd)
        finally:
            os.close(root_fd)
        if not stat.S_ISDIR(os.fstat(directory).st_mode):
            os.close(directory)
            raise OSError('Repo Wiki is disabled')
        return directory
    base = os.path.realpath(expected)
    if base != expected or not os.path.isdir(base):
        raise SystemExit('Repo Wiki is disabled')
    return base
directory = wiki_directory()
temporary = None
try:
    if supports_dir_fd:
        temporary = '.repo-wiki-' + secrets.token_hex(8)
        handle = os.open(temporary, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o644, dir_fd=directory)
        try:
            with os.fdopen(handle, 'wb') as stream:
                stream.write(data)
            os.replace(temporary, relative, src_dir_fd=directory, dst_dir_fd=directory)
        finally:
            try:
                os.unlink(temporary, dir_fd=directory)
            except FileNotFoundError:
                pass
    else:
        target = os.path.realpath(os.path.join(directory, relative))
        if not target.startswith(directory + os.sep):
            raise SystemExit('path outside .repowiki')
        handle, temporary = tempfile.mkstemp(prefix='.repo-wiki-', dir=directory)
        try:
            with os.fdopen(handle, 'wb') as stream:
                stream.write(data)
            os.replace(temporary, target)
        finally:
            if os.path.exists(temporary):
                os.unlink(temporary)
finally:
    if supports_dir_fd:
        os.close(directory)
print('OK')
`

const repoWikiRemoteDeleteScript = `import os, sys, stat
root = os.path.realpath(sys.argv[1])
relative = sys.argv[2]
if relative in {'', '.', '..'} or os.path.basename(relative) != relative:
    raise SystemExit('invalid wiki page name')
supports_dir_fd = os.open in os.supports_dir_fd
dir_flags = os.O_RDONLY | getattr(os, 'O_DIRECTORY', 0) | getattr(os, 'O_NOFOLLOW', 0)
if supports_dir_fd:
    root_fd = os.open(root, dir_flags)
    try:
        directory = os.open('.repowiki', dir_flags, dir_fd=root_fd)
    finally:
        os.close(root_fd)
    try:
        info = os.stat(relative, dir_fd=directory, follow_symlinks=False)
        if not stat.S_ISREG(info.st_mode):
            raise OSError('Repo Wiki page is not a regular file')
        os.unlink(relative, dir_fd=directory)
    finally:
        os.close(directory)
else:
    expected = os.path.join(root, '.repowiki')
    directory = os.path.realpath(expected)
    if directory != expected or not os.path.isdir(directory):
        raise SystemExit('Repo Wiki is disabled')
    target = os.path.realpath(os.path.join(directory, relative))
    if not target.startswith(directory + os.sep):
        raise SystemExit('path outside .repowiki')
    info = os.lstat(target)
    if not stat.S_ISREG(info.st_mode):
        raise OSError('Repo Wiki page is not a regular file')
    os.unlink(target)
print('OK')
`

const repoWikiRemoteReadScript = `import os, sys, json, base64, stat
root = os.path.realpath(sys.argv[1])
relative = sys.argv[2]
limit = int(sys.argv[3])
if relative in {'', '.', '..'} or os.path.basename(relative) != relative or limit < 0:
    raise SystemExit('invalid wiki page request')
supports_dir_fd = os.open in os.supports_dir_fd
dir_flags = os.O_RDONLY | getattr(os, 'O_DIRECTORY', 0) | getattr(os, 'O_NOFOLLOW', 0)
def wiki_directory():
    expected = os.path.join(root, '.repowiki')
    if supports_dir_fd:
        root_fd = os.open(root, dir_flags)
        try:
            directory = os.open('.repowiki', dir_flags, dir_fd=root_fd)
        finally:
            os.close(root_fd)
        if not stat.S_ISDIR(os.fstat(directory).st_mode):
            os.close(directory)
            raise OSError('Repo Wiki is disabled')
        return directory
    base = os.path.realpath(expected)
    if base != expected:
        raise SystemExit('.repowiki must be a real directory inside remote work_dir')
    return base
directory = wiki_directory()
try:
    if supports_dir_fd:
        flags = os.O_RDONLY | getattr(os, 'O_NOFOLLOW', 0)
        descriptor = os.open(relative, flags, dir_fd=directory)
    else:
        target = os.path.realpath(os.path.join(directory, relative))
        if not target.startswith(directory + os.sep):
            raise SystemExit('path outside .repowiki')
        descriptor = os.open(target, os.O_RDONLY)
    try:
        if not stat.S_ISREG(os.fstat(descriptor).st_mode):
            raise OSError('Repo Wiki page is not a regular file')
        with os.fdopen(descriptor, 'rb') as handle:
            descriptor = None
            data = handle.read(limit)
    finally:
        if descriptor is not None:
            os.close(descriptor)
finally:
    if supports_dir_fd:
        os.close(directory)
print(json.dumps({'data_base64': base64.b64encode(data).decode('ascii')}))
`
