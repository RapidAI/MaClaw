package cloudagent

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"time"
)

// browseListLimit matches the desktop coding-workbench listing cap so a
// cloud tree behaves identically to a local one in the same dialog.
const browseListLimit = 500

// browseReadMaxBytes caps one cloud_read_file payload. The bytes travel to
// the desktop base64'd inside the remote-control exec result, whose reader
// stops at 8MB — the same 4MB raw convention as remoteControlFetchFileMaxBytes
// keeps every response comfortably under the ceiling. Previews ask for fewer
// bytes through max_bytes; a download may take the full cap.
const browseReadMaxBytes = 4 << 20

// browsePack limits bound a directory download: the archive is a gzipped
// tar travelling inside the same channel as cloud_read_file, so its output
// is capped at the same 4MB — counted on the compressed stream, not the
// summed file sizes.
const (
	browsePackMaxBytes       = 4 << 20
	browsePackChunkMaxBytes  = 1 << 30
	browsePackMaxFiles       = 20000
	browseArchiveReadMax     = browseReadMaxBytes
	browseArchiveDir         = ".cloud-archives"
	browseArchivePrefix      = "archive-"
	browseArchiveSuffix      = ".tar.gz"
	browseArchiveMaxAge      = 60 * 60 // seconds
	browseArchiveMaxRetained = 4
)

// browseWriteChunkMaxBytes bounds one cloud_write_file payload. The op body
// crosses two 1MB request readers — desktop→hub /op and hub→srv control —
// so 640KiB of raw bytes (~873KiB base64) stays comfortably under both.
// Larger files upload as a sequence of chunked writes from the desktop.
const browseWriteChunkMaxBytes = 640 << 10

var (
	errBrowsePackLimit    = errors.New("目录太大，暂不支持打包下载")
	errBrowsePackEmpty    = errors.New("没有可导出的文件")
	errBrowseWriteOffset  = errors.New("写入位置与文件大小不一致，请重新上传")
	errBrowseWriteTooBig  = errors.New("单次写入的数据太大")
	errBrowseArchiveGone  = errors.New("归档已过期，请重新打包下载")
	errBrowseArchiveRange = errors.New("归档读取位置无效")
	errBrowseArchiveBusy  = errors.New("下载任务较多，请稍后重试")
)

// browseJail resolves the instance jail root for file-browser ops. A coding
// instance without a checkout browses the bare workspace — the same root a
// repo-less turn writes into.
func (rt *Runtime) browseJail(inst *instance) (string, error) {
	return jailRoot(inst.dir, inst.meta.Kind)
}

// browseHidden mirrors the desktop workbench listing: dot-prefixed names
// and the instance secret files never appear in listings or archive packs.
func browseHidden(name string) bool {
	name = strings.TrimSpace(name)
	return name == "" || strings.HasPrefix(name, ".") || secretBase(name)
}

// browseTransferHidden is the cloud-agent file-transfer listing. Copyable
// dotfiles such as .gitignore stay visible. Secrets and the git object store
// stay hidden because the jail cannot read them. The cloud-workspace cache
// name is the exact ".maclaw-cloud" marker, matching the desktop upload skip:
// a different-cased name is a user file and must be copied, or a move deletes
// it with the agent. Archive packs keep browseHidden.
func browseTransferHidden(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" || secretBase(name) || name == ".maclaw-cloud" || strings.EqualFold(name, ".git") {
		return true
	}
	return false
}

// browseRel returns the slash-separated path clients pass back in later
// ops. The jail root itself reports "/" so it is still addressable.
func browseRel(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return ""
	}
	if rel == "." {
		return "/"
	}
	return filepath.ToSlash(rel)
}

func browseMode(info fs.FileInfo) string {
	return fmt.Sprintf("%04o", uint32(info.Mode().Perm()))
}

// browseTarget resolves rel inside the jail, where "" and "/" address the
// jail root itself (resolveInJail refuses both). Anything else must round-
// trip through resolveInJail so symlink escapes stay impossible.
func browseTarget(root, rel string) (string, error) {
	rel = strings.TrimSpace(rel)
	if rel == "" || rel == "/" {
		return filepath.Clean(root), nil
	}
	return resolveInJail(root, rel)
}

func (rt *Runtime) browseListDir(inst *instance, rel string, offset int64, includeDotfiles bool) (json.RawMessage, error) {
	if inst != nil {
		inst.jailMu.Lock()
		defer inst.jailMu.Unlock()
	}
	root, err := rt.browseJail(inst)
	if err != nil {
		return nil, err
	}
	target, err := browseTarget(root, rel)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(target)
	if err != nil {
		return nil, errors.New("没有找到这个目录")
	}
	type row struct {
		Name       string `json:"name"`
		Path       string `json:"path"`
		IsDir      bool   `json:"is_dir"`
		IsRegular  bool   `json:"is_regular"`
		Size       int64  `json:"size"`
		ModifiedAt int64  `json:"modified_at"`
		Mode       string `json:"mode"`
	}
	// Names the active filter hides are not rows, so they must not consume
	// a page slot and must not mark the page truncated. The cursor is an
	// index into this sorted name list. The default filter hides every
	// dot-prefixed name. Transfer mode keeps copyable dotfiles, and those
	// do consume a slot. Stat only the page: a later page must not re-stat
	// the names it will not return. A name on the page that cannot be
	// stated fails the list. Dropping it would make a transfer believe the
	// page was complete and then delete the unread file with the agent.
	hidden := browseHidden
	if includeDotfiles {
		hidden = browseTransferHidden
	}
	visible := make([]fs.DirEntry, 0, len(entries))
	for _, entry := range entries {
		if hidden(entry.Name()) {
			continue
		}
		visible = append(visible, entry)
	}
	sort.SliceStable(visible, func(i, j int) bool {
		if visible[i].IsDir() != visible[j].IsDir() {
			return visible[i].IsDir()
		}
		return strings.ToLower(visible[i].Name()) < strings.ToLower(visible[j].Name())
	})
	start := 0
	if offset > 0 {
		if offset > int64(len(visible)) {
			start = len(visible)
		} else {
			start = int(offset)
		}
	}
	end := start + browseListLimit
	truncated := end < len(visible)
	if !truncated {
		end = len(visible)
	}
	rows := make([]row, 0, end-start)
	for _, entry := range visible[start:end] {
		info, err := entry.Info()
		if err != nil {
			return nil, errors.New("没有读到这个目录")
		}
		path := filepath.Join(target, entry.Name())
		rows = append(rows, row{
			Name:       entry.Name(),
			Path:       browseRel(root, path),
			IsDir:      entry.IsDir(),
			IsRegular:  info.Mode().IsRegular(),
			Size:       info.Size(),
			ModifiedAt: info.ModTime().Unix(),
			Mode:       browseMode(info),
		})
	}
	out := map[string]any{
		"path":        browseRel(root, target),
		"entries":     rows,
		"truncated":   truncated,
		"next_offset": end,
	}
	// Only the transfer mode says so. An older server that ignores
	// include_dotfiles must look the same as today's default listing,
	// or a client cannot tell a hidden dotfile from an empty tree.
	if includeDotfiles {
		out["dotfiles_included"] = true
	}
	return json.Marshal(out)
}

var browseReadAfterLstat = func() {}

func openBrowseRegularFile(root *os.Root, rel string) (os.FileInfo, *os.File, error) {
	info, err := root.Lstat(rel)
	if err != nil {
		return nil, nil, err
	}
	browseReadAfterLstat()
	if !info.Mode().IsRegular() {
		return info, nil, nil
	}
	file, err := root.Open(rel)
	if err != nil {
		return info, nil, err
	}
	opened, err := file.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		_ = file.Close()
		return info, nil, errors.New("文件在读取过程中已改变")
	}
	return info, file, nil
}

func (rt *Runtime) browseReadFile(inst *instance, rel string, maxBytes int64) (json.RawMessage, error) {
	if inst != nil {
		inst.jailMu.Lock()
		defer inst.jailMu.Unlock()
	}
	root, err := rt.browseJail(inst)
	if err != nil {
		return nil, err
	}
	projectRoot, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer projectRoot.Close()
	rel = strings.TrimSpace(rel)
	if rel == "" || rel == "/" {
		return nil, errors.New("缺少文件路径")
	}
	path, err := resolveInJail(root, rel)
	if err != nil {
		return nil, err
	}
	rootRel, err := filepath.Rel(root, path)
	if err != nil || rootRel == "." || !insideRoot(root, path) {
		return nil, errors.New("这个文件已经不在了")
	}
	// Lstat like serveFile: a path swapped for a symlink or special file
	// must not leak an unrelated target. A miss inside the checkout can
	// still be a file left beside it before ConnectGit merged the workspace.
	info, file, openErr := openBrowseRegularFile(projectRoot, rootRel)
	if openErr != nil || file == nil {
		if workspace, ok := looseWorkspace(inst.dir, root); ok {
			workspaceRoot, rootErr := os.OpenRoot(workspace)
			if rootErr == nil {
				if alt, _, found := strandedRegular(inst.dir, root, canonicalArtifactRel(root, path)); found {
					altRel, relErr := filepath.Rel(workspace, alt)
					if relErr == nil && insideRoot(workspace, alt) {
						altInfo, altFile, altErr := openBrowseRegularFile(workspaceRoot, altRel)
						if altErr == nil && altFile != nil {
							path, info, file, openErr = alt, altInfo, altFile, nil
						}
					}
				}
				_ = workspaceRoot.Close()
			}
		}
		if openErr != nil || file == nil {
			if openErr == nil && info != nil && info.IsDir() {
				return nil, errors.New("这是一个目录，不能按文件读取")
			}
			return nil, errors.New("这个文件已经不在了")
		}
	}
	defer file.Close()
	limit := maxBytes
	if limit <= 0 || limit > browseReadMaxBytes {
		limit = browseReadMaxBytes
	}
	raw, err := io.ReadAll(io.LimitReader(file, limit))
	if err != nil {
		return nil, errors.New("这个文件暂时读取失败")
	}
	body := map[string]any{
		"name":        info.Name(),
		"size":        info.Size(),
		"truncated":   info.Size() > limit,
		"data_base64": base64.StdEncoding.EncodeToString(raw),
	}
	// The desktop coding preview diffs against this first pre-write snapshot.
	// A truncated read omits it so the pane shows the file without a false diff.
	if original := previewOriginalForRead(inst, root, path, info.Size() > limit); original != "" {
		body["original"] = original
	}
	return json.Marshal(body)
}

func (rt *Runtime) browseStat(inst *instance, rel string) (json.RawMessage, error) {
	if inst != nil {
		inst.jailMu.Lock()
		defer inst.jailMu.Unlock()
	}
	root, err := rt.browseJail(inst)
	if err != nil {
		return nil, err
	}
	target, err := browseTarget(root, rel)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(target)
	if err != nil {
		return nil, errors.New("没有找到这个路径")
	}
	name := info.Name()
	relPath := browseRel(root, target)
	if relPath == "/" {
		name = "workspace"
	}
	return json.Marshal(map[string]any{
		"name":        name,
		"path":        relPath,
		"is_dir":      info.IsDir(),
		"size":        info.Size(),
		"size_known":  !info.IsDir(),
		"modified_at": info.ModTime().Unix(),
		"mode":        browseMode(info),
	})
}

func (rt *Runtime) browseDelete(inst *instance, rel string) (json.RawMessage, error) {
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
	if rel == "" || rel == "/" {
		return nil, errors.New("不能删除整个工作区")
	}
	path, err := resolveInJail(root, rel)
	if err != nil {
		return nil, err
	}
	if filepath.Clean(path) == filepath.Clean(root) {
		return nil, errors.New("不能删除整个工作区")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, errors.New("没有找到这个路径")
	}
	if info.IsDir() {
		err = os.RemoveAll(path)
	} else {
		err = os.Remove(path)
	}
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{"ok": true})
}

func (rt *Runtime) browsePackDir(inst *instance, rel string) (json.RawMessage, error) {
	return rt.browsePackDirMode(inst, rel, false)
}

func (rt *Runtime) browsePackDirChunked(inst *instance, rel string) (json.RawMessage, error) {
	return rt.browsePackDirMode(inst, rel, true)
}

func (rt *Runtime) browsePackDirMode(inst *instance, rel string, chunked bool) (json.RawMessage, error) {
	var root string
	var err error
	// Packing walks the tree outside the lock. Counting it in flight keeps
	// ConnectGit from renaming that tree until the archive is finished.
	end := inst.beginJailWork(func() {
		root, err = rt.browseJail(inst)
	})
	defer end()
	if err != nil {
		return nil, err
	}
	target, err := browseTarget(root, rel)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(target)
	if err != nil || !info.IsDir() {
		return nil, errors.New("没有找到这个目录")
	}

	var dest io.Writer
	var buf bytes.Buffer
	var file *os.File
	maxBytes := int64(browsePackMaxBytes)
	if chunked {
		file, err = rt.createBrowseArchive(inst)
		if err != nil {
			return nil, err
		}
		dest = file
		maxBytes = browsePackChunkMaxBytes
	} else {
		dest = &buf
	}

	size, packErr := rt.writeBrowsePack(inst, root, target, dest, maxBytes)
	if chunked {
		closeErr := file.Close()
		if packErr != nil {
			_ = os.Remove(file.Name())
			return nil, packErr
		}
		if closeErr != nil {
			_ = os.Remove(file.Name())
			return nil, errors.New("临时归档写入失败")
		}
		return json.Marshal(map[string]any{
			"archive_id": filepath.Base(file.Name()),
			"name":       info.Name() + ".tar.gz",
			"format":     "tar.gz",
			"size":       size,
		})
	}
	if packErr != nil {
		return nil, packErr
	}
	return json.Marshal(map[string]any{
		"name":        info.Name() + ".tar.gz",
		"format":      "tar.gz",
		"size":        size,
		"data_base64": base64.StdEncoding.EncodeToString(buf.Bytes()),
	})
}

type browsePackLimitWriter struct {
	w         io.Writer
	remaining int64
}

func (w *browsePackLimitWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > w.remaining {
		return 0, errBrowsePackLimit
	}
	n, err := w.w.Write(p)
	w.remaining -= int64(n)
	return n, err
}

func (rt *Runtime) writeBrowsePack(inst *instance, root, target string, dest io.Writer, maxBytes int64) (int64, error) {
	limited := &browsePackLimitWriter{w: dest, remaining: maxBytes}
	gz := gzip.NewWriter(limited)
	tw := tar.NewWriter(gz)
	twClosed, gzClosed := false, false
	defer func() {
		if !twClosed {
			_ = tw.Close()
		}
		if !gzClosed {
			_ = gz.Close()
		}
	}()

	files := 0
	seen := map[string]bool{}
	packTree := func(nameRoot, walkRoot string, skipDir string) error {
		return filepath.WalkDir(walkRoot, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if skipDir != "" && filepath.Clean(path) == skipDir {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if path != walkRoot && browseHidden(d.Name()) {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			entry, err := d.Info()
			if err != nil || (!entry.IsDir() && !entry.Mode().IsRegular()) {
				return nil
			}
			name, err := filepath.Rel(nameRoot, path)
			if err != nil || name == "." {
				return nil
			}
			name = filepath.ToSlash(name)
			if !entry.IsDir() && seen[name] {
				return nil
			}
			if entry.IsDir() {
				if seen[name] {
					return nil
				}
				seen[name] = true
				return tw.WriteHeader(&tar.Header{Name: name + "/", Mode: int64(entry.Mode().Perm()), ModTime: entry.ModTime(), Typeflag: tar.TypeDir})
			}
			seen[name] = true
			files++
			if files > browsePackMaxFiles {
				return errBrowsePackLimit
			}
			if err := tw.WriteHeader(&tar.Header{Name: name, Mode: int64(entry.Mode().Perm()), Size: entry.Size(), ModTime: entry.ModTime(), Typeflag: tar.TypeReg}); err != nil {
				return err
			}
			file, err := os.Open(path)
			if err != nil {
				return errors.New("这个文件暂时读取失败")
			}
			_, copyErr := io.Copy(tw, file)
			file.Close()
			if copyErr != nil {
				if errors.Is(copyErr, errBrowsePackLimit) {
					return copyErr
				}
				return errors.New("打包时文件读取或写入失败，请重试")
			}
			// Flush both writers so the limit reflects bytes actually produced,
			// not gzip data still buffered in memory.
			if err := tw.Flush(); err != nil {
				return err
			}
			if err := gz.Flush(); err != nil {
				return err
			}
			return nil
		})
	}
	walkErr := packTree(target, target, "")
	// Packing the checkout root also takes files a turn wrote beside it
	// while the jail was still the bare workspace. Names stay relative to
	// the checkout, which is how the book recorded them.
	if walkErr == nil && filepath.Clean(target) == filepath.Clean(root) {
		if workspace, ok := looseWorkspace(inst.dir, root); ok {
			walkErr = packTree(workspace, workspace, filepath.Clean(root))
		}
	}
	if walkErr != nil {
		return 0, walkErr
	}
	if err := tw.Close(); err != nil {
		return 0, err
	}
	twClosed = true
	if err := gz.Close(); err != nil {
		return 0, err
	}
	gzClosed = true
	if files == 0 {
		return 0, errBrowsePackEmpty
	}
	return maxBytes - limited.remaining, nil
}

func (rt *Runtime) createBrowseArchive(inst *instance) (*os.File, error) {
	dir := filepath.Join(inst.dir, browseArchiveDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, errors.New("临时归档目录创建失败")
	}
	rt.archiveMu.Lock()
	defer rt.archiveMu.Unlock()
	if err := browsePruneArchives(dir); err != nil {
		return nil, err
	}
	file, err := os.CreateTemp(dir, browseArchivePrefix+"*"+browseArchiveSuffix)
	if err != nil {
		return nil, errors.New("临时归档创建失败")
	}
	return file, nil
}

func browsePruneArchives(dir string) error {
	return browsePruneArchivesAt(dir, time.Now())
}

func browsePruneArchivesAt(dir string, now time.Time) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return errors.New("临时归档目录读取失败")
	}
	remaining := 0
	nowUnix := now.Unix()
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), browseArchivePrefix) || !strings.HasSuffix(entry.Name(), browseArchiveSuffix) {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		if nowUnix-info.ModTime().Unix() > browseArchiveMaxAge {
			if err := os.Remove(path); err != nil {
				remaining++
			}
			continue
		}
		remaining++
	}
	if remaining >= browseArchiveMaxRetained {
		return errBrowseArchiveBusy
	}
	return nil
}

func (rt *Runtime) pruneBrowseArchives(now time.Time) {
	if rt == nil {
		return
	}
	rt.mu.Lock()
	dirs := make([]string, 0, len(rt.instances))
	for _, inst := range rt.instances {
		dirs = append(dirs, filepath.Join(inst.dir, browseArchiveDir))
	}
	rt.mu.Unlock()

	rt.archiveMu.Lock()
	defer rt.archiveMu.Unlock()
	for _, dir := range dirs {
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			continue
		}
		_ = browsePruneArchivesAt(dir, now)
	}
}

func browseArchiveIDValid(archiveID string) bool {
	if len(archiveID) < len(browseArchivePrefix)+len(browseArchiveSuffix) || len(archiveID) > 128 ||
		!strings.HasPrefix(archiveID, browseArchivePrefix) || !strings.HasSuffix(archiveID, browseArchiveSuffix) {
		return false
	}
	for _, r := range archiveID {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.' {
			continue
		}
		return false
	}
	return true
}

func browseArchivePath(inst *instance, archiveID string) (string, error) {
	archiveID = strings.TrimSpace(archiveID)
	if !browseArchiveIDValid(archiveID) {
		return "", errBrowseArchiveGone
	}
	path := filepath.Join(inst.dir, browseArchiveDir, archiveID)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", errBrowseArchiveGone
	}
	return path, nil
}

func (rt *Runtime) openBrowseArchive(inst *instance, archiveID string) (*os.File, error) {
	rt.archiveMu.Lock()
	defer rt.archiveMu.Unlock()
	path, err := browseArchivePath(inst, archiveID)
	if err != nil {
		return nil, err
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, errBrowseArchiveGone
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		file.Close()
		return nil, errBrowseArchiveGone
	}
	current, err := os.Lstat(path)
	if err != nil || !current.Mode().IsRegular() || !os.SameFile(current, info) {
		file.Close()
		return nil, errBrowseArchiveGone
	}
	// A chunk read is the liveness signal for retention pruning, so a slow
	// multi-gigabyte download is not expired between two chunks.
	now := time.Now()
	_ = os.Chtimes(path, now, now)
	return file, nil
}

func (rt *Runtime) browseReadArchive(inst *instance, archiveID string, offset, maxBytes int64) (json.RawMessage, error) {
	archiveID = strings.TrimSpace(archiveID)
	file, err := rt.openBrowseArchive(inst, archiveID)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, errBrowseArchiveGone
	}
	if offset < 0 || offset > info.Size() {
		return nil, errBrowseArchiveRange
	}
	limit := maxBytes
	if limit <= 0 || limit > browseArchiveReadMax {
		limit = browseArchiveReadMax
	}
	if _, err := file.Seek(offset, io.SeekStart); err != nil {
		return nil, errBrowseArchiveRange
	}
	raw, err := io.ReadAll(io.LimitReader(file, limit))
	if err != nil {
		return nil, errors.New("归档暂时读取失败")
	}
	return json.Marshal(map[string]any{
		"archive_id":  archiveID,
		"offset":      offset,
		"size":        info.Size(),
		"data_base64": base64.StdEncoding.EncodeToString(raw),
	})
}

func (rt *Runtime) removeBrowseArchive(inst *instance, archiveID string) error {
	rt.archiveMu.Lock()
	defer rt.archiveMu.Unlock()
	archiveID = strings.TrimSpace(archiveID)
	if !browseArchiveIDValid(archiveID) {
		return errBrowseArchiveGone
	}
	path, err := browseArchivePath(inst, archiveID)
	if err != nil {
		if errors.Is(err, errBrowseArchiveGone) {
			return nil
		}
		return err
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return errors.New("临时归档清理失败")
	}
	return nil
}

func (rt *Runtime) browseDeleteArchive(inst *instance, archiveID string) (json.RawMessage, error) {
	if err := rt.removeBrowseArchive(inst, archiveID); err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{"ok": true})
}

// browseWriteFile appends one chunk to a file inside the jail. offset == 0
// creates or truncates; a larger offset must match the current size so a
// retried chunk cannot silently corrupt the file — the desktop resends from
// scratch on mismatch. Missing parents are created inside the jail.
func (rt *Runtime) browseWriteFile(inst *instance, rel, dataBase64 string, offset int64) (json.RawMessage, error) {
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
	if rel == "" || rel == "/" {
		return nil, errors.New("缺少文件路径")
	}
	if offset < 0 {
		return nil, errBrowseWriteOffset
	}
	data, err := base64.StdEncoding.DecodeString(dataBase64)
	if err != nil {
		return nil, errors.New("上传数据无法解析")
	}
	if len(data) > browseWriteChunkMaxBytes {
		return nil, errBrowseWriteTooBig
	}
	path, err := resolveInJail(root, rel)
	if err != nil {
		return nil, err
	}
	if info, statErr := os.Lstat(path); statErr == nil {
		if info.IsDir() {
			return nil, errors.New("这是一个目录，不能按文件写入")
		}
		if !info.Mode().IsRegular() {
			return nil, errors.New("该路径不能写入")
		}
		if offset > 0 && info.Size() != offset {
			return nil, errBrowseWriteOffset
		}
	} else if offset > 0 {
		return nil, errBrowseWriteOffset
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, errors.New("目录创建失败")
	}
	flags := os.O_WRONLY | os.O_CREATE
	if offset == 0 {
		flags |= os.O_TRUNC
	}
	file, err := os.OpenFile(path, flags, 0o644)
	if err != nil {
		return nil, errors.New("这个文件暂时写入失败")
	}
	if offset > 0 {
		if _, err := file.Seek(offset, io.SeekStart); err != nil {
			file.Close()
			return nil, errBrowseWriteOffset
		}
	}
	written, writeErr := file.Write(data)
	closeErr := file.Close()
	if writeErr != nil {
		return nil, errors.New("这个文件暂时写入失败")
	}
	if closeErr != nil {
		return nil, errors.New("这个文件暂时写入失败")
	}
	return json.Marshal(map[string]any{
		"size":    offset + int64(written),
		"written": written,
	})
}

// browseMkdir creates a directory (and any missing parents) inside the jail.
func (rt *Runtime) browseMkdir(inst *instance, rel string) (json.RawMessage, error) {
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
	if rel == "" || rel == "/" {
		return nil, errors.New("缺少目录路径")
	}
	path, err := resolveInJail(root, rel)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, errors.New("目录创建失败")
	}
	created := false
	if err := os.Mkdir(path, 0o755); err != nil {
		if !os.IsExist(err) {
			return nil, errors.New("目录创建失败")
		}
		if info, statErr := os.Lstat(path); statErr != nil || !info.IsDir() {
			return nil, errors.New("同名文件已存在")
		}
	} else {
		created = true
	}
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() {
		return nil, errors.New("目录创建失败")
	}
	return json.Marshal(map[string]any{"ok": true, "created": created, "identity": repoWikiCloudDirectoryIdentity(info)})
}

func repoWikiCloudDirectoryIdentity(info os.FileInfo) string {
	if info == nil || info.Sys() == nil {
		return ""
	}
	value := reflect.ValueOf(info.Sys())
	for value.Kind() == reflect.Pointer {
		if value.IsNil() {
			return ""
		}
		value = value.Elem()
	}
	if value.Kind() != reflect.Struct {
		return ""
	}
	parts := make([]string, 0, 2)
	for _, name := range []string{"Dev", "Ino", "FileIndexHigh", "FileIndexLow", "VolumeSerialNumber"} {
		field := value.FieldByName(name)
		if field.IsValid() && field.CanInterface() {
			parts = append(parts, fmt.Sprintf("%s=%v", name, field.Interface()))
		}
	}
	return strings.Join(parts, ",")
}

func (rt *Runtime) browseRepoWikiRemove(inst *instance, rel, expectedIdentity string) (json.RawMessage, error) {
	var root string
	var err error
	end := inst.beginJailWork(func() {
		root, err = rt.browseJail(inst)
	})
	defer end()
	if err != nil {
		return nil, err
	}
	if expectedIdentity == "" {
		return nil, errors.New("缺少目录身份")
	}
	path, err := resolveInJail(root, rel)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return json.Marshal(map[string]any{"ok": true})
		}
		return nil, errors.New("目录读取失败")
	}
	if !info.IsDir() || repoWikiCloudDirectoryIdentity(info) != expectedIdentity {
		return nil, errors.New("Repo Wiki 目录已变化，未执行回滚")
	}
	if err := os.RemoveAll(path); err != nil {
		return nil, errors.New("目录删除失败")
	}
	return json.Marshal(map[string]any{"ok": true})
}
