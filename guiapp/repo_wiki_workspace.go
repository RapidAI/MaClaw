package guiapp

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type repoWikiWorkspace struct {
	kind        string
	app         *App
	projectPath string
	root        string
	sessionID   string
	instanceID  string
}

func (a *App) newRepoWikiWorkspace(projectPath string) (*repoWikiWorkspace, error) {
	projectPath = normalizeProjectSessionPath(projectPath)
	if a == nil || projectPath == "" {
		return nil, fmt.Errorf("project path is required")
	}
	if instanceID := cloudAgentBrowseInstanceID(projectPath); instanceID != "" {
		return &repoWikiWorkspace{kind: "cloud", app: a, projectPath: projectPath, instanceID: instanceID}, nil
	}
	if a.GetCodingWorkbenchStatus(projectPath).Kind == "remote" {
		sessionID, root, err := a.acpRemoteSSHSession(projectPath)
		if err != nil {
			return nil, err
		}
		return &repoWikiWorkspace{kind: "remote", app: a, projectPath: projectPath, root: root, sessionID: sessionID}, nil
	}
	root, err := codingWorkbenchBrowserLocalRoot(a, projectPath)
	if err != nil {
		return nil, err
	}
	return &repoWikiWorkspace{kind: "local", app: a, projectPath: projectPath, root: root}, nil
}

func (w *repoWikiWorkspace) dirExists() (bool, error) {
	switch w.kind {
	case "cloud":
		props, err := w.app.getCloudAgentWorkbenchEntryProperties(w.instanceID, repoWikiDir)
		if err == nil {
			return props.IsDir, nil
		}
		if repoWikiMissingError(err) {
			return false, nil
		}
		return false, err
	case "remote":
		raw, err := w.app.codingWorkbenchRemoteExec(w.sessionID, remotePythonCommand(repoWikiRemoteExistsScript)+" "+remoteShellQuote(w.root), 10*time.Second)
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

func (w *repoWikiWorkspace) listPages() ([]RepoWikiPage, error) {
	entries := []CodingWorkbenchDirectoryEntry{}
	switch w.kind {
	case "cloud":
		listing, err := w.app.getCloudAgentWorkbenchDirectory(w.instanceID, repoWikiDir)
		if err != nil {
			return nil, err
		}
		entries = listing.Entries
	case "remote":
		listing, err := w.app.getRemoteCodingWorkbenchDirectory(w.projectPath, repoWikiDir)
		if err != nil {
			return nil, err
		}
		entries = listing.Entries
	default:
		dirPath, err := repoWikiRequireLocalDir(w.root)
		if err != nil {
			return nil, err
		}
		dir, err := os.Open(dirPath)
		if err != nil {
			return nil, err
		}
		defer dir.Close()
		children, err := dir.Readdir(-1)
		if err != nil {
			return nil, err
		}
		for _, child := range children {
			if child.IsDir() || strings.HasPrefix(child.Name(), ".") {
				continue
			}
			entries = append(entries, CodingWorkbenchDirectoryEntry{Name: child.Name(), Path: repoWikiDir + "/" + child.Name()})
		}
	}
	pages := make([]RepoWikiPage, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir || !strings.HasSuffix(strings.ToLower(entry.Name), ".md") {
			continue
		}
		pagePath := repoWikiDir + "/" + entry.Name
		pages = append(pages, RepoWikiPage{Path: pagePath, Title: repoWikiPageTitle(pagePath)})
	}
	sort.Slice(pages, func(i, j int) bool {
		if path.Base(pages[i].Path) == "index.md" {
			return true
		}
		if path.Base(pages[j].Path) == "index.md" {
			return false
		}
		return pages[i].Path < pages[j].Path
	})
	return pages, nil
}

func (w *repoWikiWorkspace) readFile(relativePath string, maxBytes int) ([]byte, error) {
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
		_, _, _, data, _, err := w.app.cloudAgentReadFile(w.instanceID, cleaned, int64(maxBytes))
		return data, err
	case "remote":
		raw, err := w.app.codingWorkbenchRemoteExec(w.sessionID, remotePythonCommand(repoWikiRemoteReadScript)+" "+remoteShellQuote(w.root)+" "+remoteShellQuote(rel)+" "+fmt.Sprintf("%d", maxBytes), 15*time.Second)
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
		if _, err := repoWikiRequireLocalDir(w.root); err != nil {
			return nil, err
		}
		target, err := codingWorkbenchBrowserLocalPath(w.root, cleaned)
		if err != nil {
			return nil, err
		}
		handle, err := os.Open(target)
		if err != nil {
			return nil, err
		}
		defer handle.Close()
		return readRepoWikiLimited(handle, maxBytes)
	}
}

func (w *repoWikiWorkspace) writeFile(relativePath string, data []byte) error {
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
		_, err := w.app.cloudAgentOp(w.instanceID, "cloud_repo_wiki_write", map[string]any{
			"path":        cleaned,
			"data_base64": base64.StdEncoding.EncodeToString(data),
		})
		return err
	case "remote":
		_, err := w.app.codingWorkbenchRemoteExec(w.sessionID, remotePythonCommand(repoWikiRemoteWriteScript)+" "+remoteShellQuote(w.root)+" "+remoteShellQuote(rel)+" "+remoteShellQuote(base64.StdEncoding.EncodeToString(data)), 20*time.Second)
		return err
	default:
		if _, err := repoWikiRequireLocalDir(w.root); err != nil {
			return err
		}
		target, err := codingWorkbenchBrowserLocalPath(w.root, cleaned)
		if err != nil {
			return err
		}
		return writeRepoWikiLocalFile(target, data)
	}
}

func (w *repoWikiWorkspace) mkdirDir() error {
	switch w.kind {
	case "cloud":
		return w.app.mkdirCloudAgent(w.instanceID, repoWikiDir)
	case "remote":
		_, err := w.app.codingWorkbenchRemoteExec(w.sessionID, remotePythonCommand(repoWikiRemoteMkdirScript)+" "+remoteShellQuote(w.root), 10*time.Second)
		return err
	default:
		target := filepath.Join(w.root, repoWikiDir)
		info, err := os.Lstat(target)
		if err == nil {
			if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
				return fmt.Errorf("Repo Wiki 目录不是普通目录")
			}
			return nil
		}
		if !os.IsNotExist(err) {
			return err
		}
		return os.Mkdir(target, 0o755)
	}
}

func (w *repoWikiWorkspace) removeDir() error {
	switch w.kind {
	case "cloud":
		return w.app.deleteCloudAgentWorkbenchEntry(w.instanceID, repoWikiDir)
	case "remote":
		_, err := w.app.codingWorkbenchRemoteExec(w.sessionID, remotePythonCommand(repoWikiRemoteRemoveScript)+" "+remoteShellQuote(w.root), 15*time.Second)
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
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return fmt.Errorf("Repo Wiki 目录不是普通目录")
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
	if info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 || !info.IsDir() {
		return target, false, nil
	}
	return target, true, nil
}

func repoWikiLocalDirExists(root string) (bool, error) {
	_, exists, err := repoWikiLocalDirInfo(root)
	return exists, err
}

func repoWikiRequireLocalDir(root string) (string, error) {
	target, exists, err := repoWikiLocalDirInfo(root)
	if err != nil {
		return "", err
	}
	if !exists {
		return "", fmt.Errorf("Repo Wiki is not enabled")
	}
	return target, nil
}

func writeRepoWikiLocalFile(target string, data []byte) error {
	handle, err := os.CreateTemp(filepath.Dir(target), ".repo-wiki-*")
	if err != nil {
		return err
	}
	tmp := handle.Name()
	ok := false
	defer func() {
		_ = handle.Close()
		if !ok {
			_ = os.Remove(tmp)
		}
	}()
	if err := handle.Chmod(0o644); err != nil {
		return err
	}
	if _, err := handle.Write(data); err != nil {
		return err
	}
	if err := handle.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, target); err != nil {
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

const repoWikiRemoteMkdirScript = `import os, sys
root = os.path.realpath(sys.argv[1])
expected = os.path.join(root, '.repowiki')
target = os.path.realpath(expected)
if target != expected:
    raise SystemExit('.repowiki must be a real directory inside remote work_dir')
os.makedirs(target, exist_ok=True)
print('OK')
`

const repoWikiRemoteRemoveScript = `import os, sys, shutil
root = os.path.realpath(sys.argv[1])
expected = os.path.join(root, '.repowiki')
target = os.path.realpath(expected)
if target != expected:
    raise SystemExit('.repowiki must be a real directory inside remote work_dir')
if os.path.isdir(target):
    shutil.rmtree(target)
print('OK')
`

const repoWikiRemoteWriteScript = `import os, sys, tempfile, base64
root = os.path.realpath(sys.argv[1])
relative = sys.argv[2]
try:
    data = base64.b64decode(sys.argv[3])
except Exception:
    raise SystemExit('invalid wiki payload')
expected = os.path.join(root, '.repowiki')
base = os.path.realpath(expected)
if base != expected or not os.path.isdir(base):
    raise SystemExit('Repo Wiki is disabled')
target = os.path.realpath(os.path.join(base, relative))
if not target.startswith(base + os.sep):
    raise SystemExit('path outside .repowiki')
handle, temporary = tempfile.mkstemp(prefix='.repo-wiki-', dir=os.path.dirname(target))
try:
    with os.fdopen(handle, 'wb') as stream:
        stream.write(data)
    os.replace(temporary, target)
finally:
    if os.path.exists(temporary):
        os.unlink(temporary)
print('OK')
`

const repoWikiRemoteReadScript = `import os, sys, json, base64
root = os.path.realpath(sys.argv[1])
relative = sys.argv[2]
limit = int(sys.argv[3])
expected = os.path.join(root, '.repowiki')
base = os.path.realpath(expected)
if base != expected:
    raise SystemExit('.repowiki must be a real directory inside remote work_dir')
target = os.path.realpath(os.path.join(base, relative))
if not target.startswith(base + os.sep):
    raise SystemExit('path outside .repowiki')
with open(target, 'rb') as handle:
    data = handle.read(limit)
print(json.dumps({'data_base64': base64.b64encode(data).decode('ascii')}))
`
