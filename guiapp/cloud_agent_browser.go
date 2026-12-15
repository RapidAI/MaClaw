package guiapp

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/guiapp/wruntime"
)

// This file backs the cloud-agent file browser: a live directory tree inside
// one instance's workspace, fetched through remotecontrol cloud ops. Paths are
// jail-relative — the srv enforces containment and secret-file exclusion, and
// no absolute server path ever reaches the frontend (abs_path stays empty).

// cloudAgentDownloadMaxFileBytes bounds one read/pack response chunk: the
// bytes cross the Hub base64'd inside an exec result capped at 8MB. Directory
// archives are streamed in multiple chunks rather than capped at this size.
const cloudAgentDownloadMaxFileBytes int64 = 4 << 20

// Upload goes the other way: every op body crosses two 1MB request readers
// (desktop→hub /op, hub→srv control), so one write carries 512KiB — under the
// srv's own 640KiB chunk cap with base64 headroom to spare. The batch limits
// stop an accidental huge pick before thousands of round trips start.
const (
	cloudAgentUploadChunkBytes = 512 << 10
	cloudAgentUploadMaxFiles   = 20000
	cloudAgentUploadMaxBytes   = int64(1) << 30
)

// cloudAgentFilesChangedEvent tells an open files dialog to re-list after the
// workspace mutated through a path it cannot see (the task context menu).
const cloudAgentFilesChangedEvent = "cloud-agent-files-changed"

// The control grant for an instance is stable (the Hub keeps the same-account
// grant alive); cache it per instance so a tree walk is one round trip per
// directory instead of grant+op per row.
var cloudAgentGrantCache = struct {
	sync.Mutex
	byID map[string]string
}{byID: map[string]string{}}

// cloudAgentOpOverride replaces the Hub grant channel in tests. Production
// leaves it nil. A test that sets it must restore the nil in t.Cleanup and
// must not call t.Parallel: the variable is package-wide.
var cloudAgentOpOverride func(a *App, instanceID, op string, body map[string]any) (string, error)

// cloudAgentOp runs one cloud op on the instance through the Hub grant
// channel. A failed call retries once with a fresh grant in case the cached
// grant was revoked or the Hub restarted.
func (a *App) cloudAgentOp(instanceID, op string, body map[string]any) (string, error) {
	return a.cloudAgentOpContext(context.Background(), instanceID, op, body)
}

func (a *App) cloudAgentOpContext(ctx context.Context, instanceID, op string, body map[string]any) (string, error) {
	// mkdir and write both enter here. The override has to sit on this
	// funnel, not only on cloudAgentOp, or a directory upload skips it.
	if cloudAgentOpOverride != nil {
		return cloudAgentOpOverride(a, instanceID, op, body)
	}
	raw, err := a.cloudAgentOpGrantContext(ctx, instanceID, op, body, false)
	if err == nil || ctx.Err() != nil {
		return raw, err
	}
	return a.cloudAgentOpGrantContext(ctx, instanceID, op, body, true)
}

// cloudAgentOpOnce is for non-idempotent ops where a retry can duplicate work.
func (a *App) cloudAgentOpOnce(instanceID, op string, body map[string]any) (string, error) {
	return a.cloudAgentOpOnceContext(context.Background(), instanceID, op, body)
}

func (a *App) cloudAgentOpOnceContext(ctx context.Context, instanceID, op string, body map[string]any) (string, error) {
	if cloudAgentOpOverride != nil {
		return cloudAgentOpOverride(a, instanceID, op, body)
	}
	raw, err := a.cloudAgentOpGrantContext(ctx, instanceID, op, body, false)
	if err != nil {
		cloudAgentGrantCache.Lock()
		delete(cloudAgentGrantCache.byID, instanceID)
		cloudAgentGrantCache.Unlock()
	}
	return raw, err
}

func (a *App) cloudAgentOpGrant(instanceID, op string, body map[string]any, freshGrant bool) (string, error) {
	return a.cloudAgentOpGrantContext(context.Background(), instanceID, op, body, freshGrant)
}

func (a *App) cloudAgentOpGrantContext(ctx context.Context, instanceID, op string, body map[string]any, freshGrant bool) (string, error) {
	grant := ""
	if !freshGrant {
		cloudAgentGrantCache.Lock()
		grant = cloudAgentGrantCache.byID[instanceID]
		cloudAgentGrantCache.Unlock()
	}
	if grant == "" {
		var err error
		grant, err = a.OpenCloudAgentGrantContext(ctx, instanceID)
		if err != nil {
			return "", err
		}
		cloudAgentGrantCache.Lock()
		cloudAgentGrantCache.byID[instanceID] = grant
		cloudAgentGrantCache.Unlock()
	}
	payload := "{}"
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return "", err
		}
		payload = string(raw)
	}
	return a.RemoteControlOpContext(ctx, grant, op, payload)
}

// cloudAgentBrowseInstanceID resolves a "cloud-agent:<id>" project path to
// the instance id, or "" for non-cloud paths.
func cloudAgentBrowseInstanceID(projectPath string) string {
	return cloudAgentInstanceFromProjectPath(projectPath)
}

func (a *App) getCloudAgentWorkbenchDirectory(instanceID, relativePath string) (CodingWorkbenchDirectoryResponse, error) {
	return a.getCloudAgentWorkbenchDirectoryContext(context.Background(), instanceID, relativePath)
}

func (a *App) getCloudAgentWorkbenchDirectoryContext(ctx context.Context, instanceID, relativePath string) (CodingWorkbenchDirectoryResponse, error) {
	raw, err := a.cloudAgentOpContext(ctx, instanceID, "cloud_list_dir", map[string]any{"path": relativePath})
	if err != nil {
		return CodingWorkbenchDirectoryResponse{}, err
	}
	var payload struct {
		Path    string `json:"path"`
		Entries []struct {
			Name      string `json:"name"`
			Path      string `json:"path"`
			IsDir     bool   `json:"is_dir"`
			IsRegular *bool  `json:"is_regular"`
		} `json:"entries"`
		Truncated bool `json:"truncated"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return CodingWorkbenchDirectoryResponse{}, fmt.Errorf("云端目录结果无法读取")
	}
	entries := make([]CodingWorkbenchDirectoryEntry, 0, len(payload.Entries))
	for _, e := range payload.Entries {
		if e.Name == "" || isCodingWorkbenchHiddenBrowserName(e.Name) {
			continue
		}
		entries = append(entries, CodingWorkbenchDirectoryEntry{
			Name: e.Name, Path: e.Path, IsDir: e.IsDir,
			IsRegular: e.IsRegular != nil && *e.IsRegular, RegularKnown: e.IsRegular != nil,
		})
	}
	sortCodingWorkbenchDirectoryEntries(entries)
	return CodingWorkbenchDirectoryResponse{
		Root:      "cloud-agent",
		Path:      relativePath,
		Entries:   entries,
		Truncated: payload.Truncated,
	}, nil
}

// cloudAgentReadFile fetches raw file bytes from the instance jail.
func (a *App) cloudAgentReadFile(instanceID, relativePath string, maxBytes int64) (name string, size int64, truncated bool, data []byte, original string, err error) {
	return a.cloudAgentReadFileContext(context.Background(), instanceID, relativePath, maxBytes)
}

func (a *App) cloudAgentReadFileContext(ctx context.Context, instanceID, relativePath string, maxBytes int64) (name string, size int64, truncated bool, data []byte, original string, err error) {
	raw, err := a.cloudAgentOpContext(ctx, instanceID, "cloud_read_file", map[string]any{
		"path":      relativePath,
		"max_bytes": maxBytes,
	})
	if err != nil {
		return "", 0, false, nil, "", err
	}
	var payload struct {
		Name      string `json:"name"`
		Size      int64  `json:"size"`
		Truncated bool   `json:"truncated"`
		Data      string `json:"data_base64"`
		Original  string `json:"original"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return "", 0, false, nil, "", fmt.Errorf("云端文件结果无法读取")
	}
	data, err = base64.StdEncoding.DecodeString(payload.Data)
	if err != nil {
		return "", 0, false, nil, "", fmt.Errorf("云端文件结果无法读取")
	}
	return payload.Name, payload.Size, payload.Truncated, data, payload.Original, nil
}

func (a *App) getCloudAgentWorkbenchFilePreview(instanceID, relativePath string) (CodingWorkbenchFilePreview, error) {
	_, _, capped, data, original, err := a.cloudAgentReadFile(instanceID, relativePath, codingWorkbenchBrowserMaxReadBytes+int64(utf8.UTFMax))
	if err != nil {
		return CodingWorkbenchFilePreview{}, err
	}
	content := data
	if !utf8.Valid(content) && capped {
		for trim := 1; trim < utf8.UTFMax && trim < len(content); trim++ {
			if utf8.Valid(content[:len(content)-trim]) {
				content = content[:len(content)-trim]
				break
			}
		}
	}
	if !isCodePreviewTextContent(content) {
		return CodingWorkbenchFilePreview{}, fmt.Errorf("binary files cannot be previewed")
	}
	runes := []rune(string(content))
	truncated := capped || len(runes) > codingWorkbenchBrowserMaxRunes
	if len(runes) > codingWorkbenchBrowserMaxRunes {
		runes = runes[:codingWorkbenchBrowserMaxRunes]
	}
	preview := CodingWorkbenchFilePreview{
		Path:      relativePath,
		Content:   string(runes),
		Language:  detectLanguageFromExt(relativePath),
		Truncated: truncated,
	}
	// A clipped body must not be diffed against a full baseline.
	if !truncated && original != "" && utf8.ValidString(original) && utf8.RuneCountInString(original) <= codingWorkbenchBrowserMaxRunes {
		preview.Original = original
	}
	return preview, nil
}

func (a *App) getCloudAgentWorkbenchEntryProperties(instanceID, relativePath string) (CodingWorkbenchEntryProperties, error) {
	return a.getCloudAgentWorkbenchEntryPropertiesContext(context.Background(), instanceID, relativePath)
}

func (a *App) getCloudAgentWorkbenchEntryPropertiesContext(ctx context.Context, instanceID, relativePath string) (CodingWorkbenchEntryProperties, error) {
	raw, err := a.cloudAgentOpContext(ctx, instanceID, "cloud_stat", map[string]any{"path": relativePath})
	if err != nil {
		return CodingWorkbenchEntryProperties{}, err
	}
	var payload struct {
		Name       string `json:"name"`
		Path       string `json:"path"`
		IsDir      bool   `json:"is_dir"`
		Size       int64  `json:"size"`
		SizeKnown  bool   `json:"size_known"`
		ModifiedAt int64  `json:"modified_at"`
		Mode       string `json:"mode"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return CodingWorkbenchEntryProperties{}, fmt.Errorf("云端属性结果无法读取")
	}
	if strings.TrimSpace(payload.Path) != "" && payload.Path != "/" {
		relativePath = payload.Path
	}
	return codingWorkbenchEntryProperties(relativePath, "", payload.Name, payload.IsDir, payload.Size, payload.ModifiedAt, payload.Mode), nil
}

// openCloudAgentWorkbenchFileLocally downloads the file into a temp folder and
// opens it with the OS default app — the cloud twin of the remote-workspace
// "open locally" snapshot flow.
func (a *App) openCloudAgentWorkbenchFileLocally(instanceID, relativePath string) error {
	props, err := a.getCloudAgentWorkbenchEntryProperties(instanceID, relativePath)
	if err != nil {
		return err
	}
	if props.IsDir {
		return fmt.Errorf("path is a directory")
	}
	if props.SizeKnown && props.Size > cloudAgentDownloadMaxFileBytes {
		return fmt.Errorf("文件太大（%d MB 上限）", cloudAgentDownloadMaxFileBytes/(1<<20))
	}
	name, _, truncated, data, _, err := a.cloudAgentReadFile(instanceID, relativePath, cloudAgentDownloadMaxFileBytes)
	if err != nil {
		return err
	}
	if truncated {
		return fmt.Errorf("文件太大（%d MB 上限）", cloudAgentDownloadMaxFileBytes/(1<<20))
	}
	if name = filepath.Base(strings.TrimSpace(name)); name == "" || name == "." {
		name = filepath.Base(relativePath)
	}
	dir := filepath.Join(os.TempDir(), "maclaw-cloud-open", instanceID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, "*-"+name)
	if err != nil {
		return err
	}
	local := file.Name()
	if _, err := file.Write(data); err != nil {
		file.Close()
		_ = os.Remove(local)
		return err
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(local)
		return err
	}
	return a.OpenFileOrShowInFolder(local)
}

// cloudAgentPreviewCacheName keeps one temp file per path and content.
// The viewer reloads only when absPath changes, so a new version needs a
// new name. Identical bytes keep the same path.
func cloudAgentPreviewCacheName(cleaned, base string, data []byte) string {
	pathSum := sha256.Sum256([]byte(cleaned))
	contentSum := sha256.Sum256(data)
	return hex.EncodeToString(pathSum[:8]) + "-" + hex.EncodeToString(contentSum[:8]) + "-" + base
}

// cloudAgentInAppPreviewExt is the set copied into the local viewer cache.
// Raster images join pdf/docx/pptx so a written picture can open in the
// pane. ZIP archives are cached so the folder-only archive viewer can list
// their central directory. SVG stays out: it is text and the web frame serves
// it. A click on any other binary still uses the OS-open path.
func cloudAgentInAppPreviewExt(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".pdf", ".docx", ".pptx", ".zip",
		".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".ico", ".tif", ".tiff", ".heic":
		return true
	default:
		return false
	}
}

// MaterializeCloudAgentPreviewFile copies a cloud-agent pdf, docx, pptx, zip,
// or raster image into a local cache and returns that path. The in-app viewer
// reads a local file. This cache path is not a server path. Other binaries
// stay on the OS-open path, which does not return a path to the frontend.
func (a *App) MaterializeCloudAgentPreviewFile(projectPath, relativePath string) (string, error) {
	projectPath = normalizeProjectSessionPath(projectPath)
	instanceID := cloudAgentBrowseInstanceID(projectPath)
	if instanceID == "" {
		return "", fmt.Errorf("project path is required")
	}
	cleaned, err := cleanCodingWorkbenchBrowserPath(relativePath)
	if err != nil {
		return "", err
	}
	if !cloudAgentInAppPreviewExt(cleaned) {
		return "", fmt.Errorf("binary files cannot be previewed")
	}
	props, err := a.getCloudAgentWorkbenchEntryProperties(instanceID, cleaned)
	if err != nil {
		return "", err
	}
	if props.IsDir {
		return "", fmt.Errorf("path is a directory")
	}
	if props.SizeKnown && props.Size > cloudAgentDownloadMaxFileBytes {
		return "", fmt.Errorf("文件太大（%d MB 上限）", cloudAgentDownloadMaxFileBytes/(1<<20))
	}
	name, _, truncated, data, _, err := a.cloudAgentReadFile(instanceID, cleaned, cloudAgentDownloadMaxFileBytes)
	if err != nil {
		return "", err
	}
	if truncated {
		return "", fmt.Errorf("文件太大（%d MB 上限）", cloudAgentDownloadMaxFileBytes/(1<<20))
	}
	base := filepath.Base(strings.TrimSpace(name))
	if base == "" || base == "." {
		base = filepath.Base(cleaned)
	}
	destName := cloudAgentPreviewCacheName(cleaned, base, data)
	dir := filepath.Join(os.TempDir(), "maclaw-cloud-preview", instanceID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	dest := filepath.Join(dir, destName)
	if err := os.WriteFile(dest, data, 0o600); err != nil {
		return "", err
	}
	return dest, nil
}

// FetchCloudAgentVisualPreview copies one cloud page shot into the local
// viewer cache and returns that path. The id is a content key. The PNG is
// not a workspace file, so this does not read it through cloud_read_file.
func (a *App) FetchCloudAgentVisualPreview(projectPath, id string) (string, error) {
	projectPath = normalizeProjectSessionPath(projectPath)
	instanceID := cloudAgentBrowseInstanceID(projectPath)
	if instanceID == "" {
		return "", fmt.Errorf("project path is required")
	}
	id = strings.ToLower(strings.TrimSpace(id))
	if !cloudAgentVisualPreviewID(id) {
		return "", fmt.Errorf("预览图无效")
	}
	raw, err := a.cloudAgentOp(instanceID, "cloud_visual_preview", map[string]any{"preview_id": id})
	if err != nil {
		return "", err
	}
	var payload struct {
		Data string `json:"data_base64"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return "", fmt.Errorf("没有找到这张预览图")
	}
	data, err := base64.StdEncoding.DecodeString(payload.Data)
	if err != nil || !cloudAgentVisualPreviewPNG(data) || int64(len(data)) > cloudAgentDownloadMaxFileBytes {
		return "", fmt.Errorf("没有找到这张预览图")
	}
	dir := filepath.Join(os.TempDir(), "maclaw-cloud-preview", instanceID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	dest := filepath.Join(dir, "visual-"+id+".png")
	if err := os.WriteFile(dest, data, 0o600); err != nil {
		return "", err
	}
	return dest, nil
}

func cloudAgentVisualPreviewID(id string) bool {
	if len(id) != 16 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func cloudAgentVisualPreviewPNG(raw []byte) bool {
	const magic = "\x89PNG\r\n\x1a\n"
	return len(raw) >= len(magic) && string(raw[:len(magic)]) == magic
}

// downloadCloudAgentWorkbenchEntry mirrors DownloadCodingWorkbenchEntry: a
// directory arrives as a .tar.gz (srv-packed), a file as its raw bytes, both
// through the same save dialog. displayName replaces the generic root name
// ("workspace") so a whole-workspace pack is named after its task.
func (a *App) downloadCloudAgentWorkbenchEntry(instanceID, relativePath string, displayName ...string) (string, error) {
	props, err := a.getCloudAgentWorkbenchEntryProperties(instanceID, relativePath)
	if err != nil {
		return "", err
	}
	name := sanitizeCodingWorkbenchDownloadName(props.Name)
	if len(displayName) > 0 && props.IsDir && (relativePath == "" || relativePath == "/") {
		// The save dialog appends ".tar.gz". A blank name keeps the server
		// stem ("workspace"); a title that already ends in that suffix is a
		// stem, not a second extension.
		name = cloudAgentWorkspaceArchiveStem(name, displayName[0])
	}
	var dest string
	if props.IsDir {
		dest, err = codingWorkbenchSaveDialog(a, "下载目录", name+".tar.gz", []runtime.FileFilter{
			{DisplayName: "Tar (*.tar.gz)", Pattern: "*.tar.gz"},
			{DisplayName: "All Files (*.*)", Pattern: "*.*"},
		})
	} else {
		dest, err = codingWorkbenchSaveDialog(a, "下载文件", name, []runtime.FileFilter{
			{DisplayName: "All Files (*.*)", Pattern: "*.*"},
		})
	}
	if err != nil {
		return "", err
	}
	if dest = strings.TrimSpace(dest); dest == "" {
		return "", nil
	}
	if props.IsDir {
		raw, err := a.cloudAgentOpOnce(instanceID, "cloud_pack_dir", map[string]any{
			"path":    relativePath,
			"chunked": true,
		})
		if err != nil {
			return "", err
		}
		var archive struct {
			ArchiveID string `json:"archive_id"`
			Name      string `json:"name"`
			Format    string `json:"format"`
			Size      int64  `json:"size"`
			Data      string `json:"data_base64"`
		}
		if err := json.Unmarshal([]byte(raw), &archive); err != nil {
			return "", fmt.Errorf("云端归档结果无法读取")
		}
		archive.ArchiveID = strings.TrimSpace(archive.ArchiveID)
		if archive.ArchiveID == "" {
			data, err := base64.StdEncoding.DecodeString(archive.Data)
			if err != nil || archive.Size <= 0 || int64(len(data)) != archive.Size {
				return "", fmt.Errorf("云端归档结果无法读取")
			}
			if err := writeCloudAgentDownloadFile(dest, data); err != nil {
				return "", err
			}
			return dest, nil
		}
		if archive.Size <= 0 {
			return "", fmt.Errorf("云端归档结果无法读取")
		}
		defer func() {
			go func() {
				_, _ = a.cloudAgentOpOnce(instanceID, "cloud_delete_archive", map[string]any{"archive_id": archive.ArchiveID})
			}()
		}()
		if err := a.saveCloudAgentArchive(instanceID, archive.ArchiveID, archive.Size, dest); err != nil {
			return "", err
		}
		return dest, nil
	}

	raw, err := a.cloudAgentOp(instanceID, "cloud_read_file", map[string]any{
		"path":      relativePath,
		"max_bytes": cloudAgentDownloadMaxFileBytes,
	})
	if err != nil {
		return "", err
	}
	var payload struct {
		Name      string `json:"name"`
		Truncated bool   `json:"truncated"`
		Data      string `json:"data_base64"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return "", fmt.Errorf("云端文件结果无法读取")
	}
	if payload.Truncated {
		return "", fmt.Errorf("文件太大（%d MB 上限）", cloudAgentDownloadMaxFileBytes/(1<<20))
	}
	data, err := base64.StdEncoding.DecodeString(payload.Data)
	if err != nil {
		return "", fmt.Errorf("云端文件结果无法读取")
	}
	if err := writeCloudAgentDownloadFile(dest, data); err != nil {
		return "", err
	}
	return dest, nil
}

func writeCloudAgentDownloadFile(dest string, data []byte) (retErr error) {
	file, err := os.CreateTemp(filepath.Dir(dest), ".maclaw-cloud-download-*")
	if err != nil {
		return err
	}
	tempPath := file.Name()
	defer func() {
		_ = file.Close()
		if retErr != nil {
			_ = os.Remove(tempPath)
		}
	}()
	if _, err := file.Write(data); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return replaceCloudAgentDownloadFile(tempPath, dest)
}

func (a *App) saveCloudAgentArchive(instanceID, archiveID string, size int64, dest string) (retErr error) {
	file, err := os.CreateTemp(filepath.Dir(dest), ".maclaw-cloud-download-*")
	if err != nil {
		return err
	}
	tempPath := file.Name()
	defer func() {
		_ = file.Close()
		if retErr != nil {
			_ = os.Remove(tempPath)
		}
	}()

	var offset int64
	for offset < size {
		raw, err := a.cloudAgentOp(instanceID, "cloud_read_archive", map[string]any{
			"archive_id": archiveID,
			"offset":     offset,
			"max_bytes":  cloudAgentDownloadMaxFileBytes,
		})
		if err != nil {
			return err
		}
		var chunk struct {
			ArchiveID string `json:"archive_id"`
			Offset    int64  `json:"offset"`
			Size      int64  `json:"size"`
			Data      string `json:"data_base64"`
		}
		if err := json.Unmarshal([]byte(raw), &chunk); err != nil {
			return fmt.Errorf("云端归档分块无法读取")
		}
		if chunk.ArchiveID != archiveID || chunk.Offset != offset || chunk.Size != size {
			return fmt.Errorf("云端归档分块不连续")
		}
		data, err := base64.StdEncoding.DecodeString(chunk.Data)
		if err != nil || len(data) == 0 || int64(len(data)) > cloudAgentDownloadMaxFileBytes || offset+int64(len(data)) > size {
			return fmt.Errorf("云端归档分块无法读取")
		}
		if _, err := file.Write(data); err != nil {
			return err
		}
		offset += int64(len(data))
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := replaceCloudAgentDownloadFile(tempPath, dest); err != nil {
		return err
	}
	return nil
}

func replaceCloudAgentDownloadFile(tempPath, dest string) error {
	if err := os.Rename(tempPath, dest); err != nil {
		return fmt.Errorf("保存下载文件失败: %w", err)
	}
	return nil
}

// openCloudAgentWorkbenchFileInVSCode mirrors the remote flow: download to a
// task-scoped temp snapshot, then open in VS Code. Local edits do not sync
// back. Returns true to tell the UI the opened file is a local copy.
func (a *App) openCloudAgentWorkbenchFileInVSCode(instanceID, relativePath, codeCLI string) (bool, error) {
	props, err := a.getCloudAgentWorkbenchEntryProperties(instanceID, relativePath)
	if err != nil {
		return false, err
	}
	if props.IsDir {
		return false, fmt.Errorf("path is a directory")
	}
	// The remotecontrol channel caps the read at cloudAgentDownloadMaxFileBytes
	// — well under the SSH path's 64MB — so the effective limit is the channel's.
	maxBytes := codingWorkbenchVSCodeRemoteMaxFileBytes
	if cloudAgentDownloadMaxFileBytes < maxBytes {
		maxBytes = cloudAgentDownloadMaxFileBytes
	}
	if props.SizeKnown && props.Size > maxBytes {
		return false, fmt.Errorf("remote file is too large to open locally with VS Code (limit %d MB)", maxBytes/(1024*1024))
	}
	name, _, truncated, data, _, err := a.cloudAgentReadFile(instanceID, relativePath, maxBytes)
	if err != nil {
		return false, err
	}
	if truncated {
		return false, fmt.Errorf("remote file exceeds the %d MB VS Code download limit", maxBytes/(1024*1024))
	}
	dir := filepath.Join(os.TempDir(), "maclaw-cloud-vscode", instanceID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false, fmt.Errorf("create local VS Code cache: %w", err)
	}
	base := filepath.Base(strings.TrimSpace(name))
	if base == "" || base == "." {
		base = filepath.Base(relativePath)
	}
	file, err := os.CreateTemp(dir, "*-"+base)
	if err != nil {
		return false, fmt.Errorf("create local VS Code download: %w", err)
	}
	local := file.Name()
	if _, err := file.Write(data); err != nil {
		file.Close()
		_ = os.Remove(local)
		return false, err
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(local)
		return false, err
	}
	if err := launchVSCodeWithArgs(codeCLI, []string{"-n", local}); err != nil {
		_ = os.Remove(local)
		return false, err
	}
	return true, nil
}

func (a *App) deleteCloudAgentWorkbenchEntry(instanceID, relativePath string) error {
	return a.deleteCloudAgentWorkbenchEntryContext(context.Background(), instanceID, relativePath)
}

func (a *App) deleteCloudAgentWorkbenchEntryContext(ctx context.Context, instanceID, relativePath string) error {
	if strings.TrimSpace(relativePath) == "" || codingWorkbenchEntryProtected(relativePath) {
		return fmt.Errorf("该路径不允许删除")
	}
	if _, err := a.cloudAgentOpContext(ctx, instanceID, "cloud_delete_file", map[string]any{"path": relativePath}); err != nil {
		return err
	}
	a.emitEvent(cloudAgentFilesChangedEvent, map[string]string{"instance_id": instanceID})
	return nil
}

// cloudAgentWorkspaceArchiveStem is the file stem for a root pack. fallback is
// the server name ("workspace"). A blank display name keeps that fallback.
// ".tar.gz" is stripped because the save dialog appends it again.
func cloudAgentWorkspaceArchiveStem(fallback, displayName string) string {
	if strings.TrimSpace(displayName) == "" {
		return fallback
	}
	name := sanitizeCodingWorkbenchDownloadName(displayName)
	for strings.HasSuffix(strings.ToLower(name), ".tar.gz") {
		name = strings.TrimSpace(name[:len(name)-len(".tar.gz")])
	}
	if name == "" || name == "." || name == ".." {
		return fallback
	}
	return name
}

// DownloadCloudAgentWorkspace packs the whole workspace of one instance and
// saves it as "<name>.tar.gz" — the context-menu "打包下载" entry.
func (a *App) DownloadCloudAgentWorkspace(instanceID, displayName string) (string, error) {
	instanceID = strings.TrimSpace(instanceID)
	if instanceID == "" {
		return "", fmt.Errorf("缺少云端任务")
	}
	return a.downloadCloudAgentWorkbenchEntry(instanceID, "/", displayName)
}

// CloudAgentUploadResult reports one upload batch picked in the dialog.
type CloudAgentUploadResult struct {
	Files int   `json:"files"`
	Dirs  int   `json:"dirs"`
	Bytes int64 `json:"bytes"`
}

// UploadFilesToCloudAgent copies picked files into the workspace root.
func (a *App) UploadFilesToCloudAgent(instanceID string) (CloudAgentUploadResult, error) {
	result := CloudAgentUploadResult{}
	instanceID = strings.TrimSpace(instanceID)
	if instanceID == "" {
		return result, fmt.Errorf("缺少云端任务")
	}
	picks, err := runtime.OpenMultipleFilesDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "上传文件到云端任务",
	})
	if err != nil || len(picks) == 0 {
		return result, err
	}
	err = a.uploadCloudAgentPicks(instanceID, picks, &result)
	// Partial progress landed too — an open files dialog must re-list either way.
	if result.Files+result.Dirs > 0 {
		a.emitEvent(cloudAgentFilesChangedEvent, map[string]string{"instance_id": instanceID})
	}
	return result, err
}

// UploadDirectoryToCloudAgent copies a picked directory under the workspace
// root as "<dirname>/", preserving its tree (empty directories included).
func (a *App) UploadDirectoryToCloudAgent(instanceID string) (CloudAgentUploadResult, error) {
	result := CloudAgentUploadResult{}
	instanceID = strings.TrimSpace(instanceID)
	if instanceID == "" {
		return result, fmt.Errorf("缺少云端任务")
	}
	pick, err := runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "上传文件夹到云端任务",
	})
	if err != nil || strings.TrimSpace(pick) == "" {
		return result, err
	}
	cleaned := filepath.Clean(pick)
	base := filepath.Base(cleaned)
	// A filesystem root has no usable name ("C:" or "\") and uploading a whole
	// drive is never the intent; the file/dir caps would only trip after
	// thousands of wasted ops.
	isRoot := filepath.Dir(cleaned) == cleaned
	if base == "" || base == "." || base == ".." || isRoot || strings.ContainsAny(base, `/\`) || codingWorkbenchEntryProtected(filepath.ToSlash(base)) {
		return result, fmt.Errorf("这个目录不能上传")
	}
	if err := a.mkdirCloudAgent(instanceID, base); err != nil {
		return result, err
	}
	result.Dirs++
	err = a.uploadCloudAgentDir(instanceID, cleaned, base, &result)
	if result.Files+result.Dirs > 0 {
		a.emitEvent(cloudAgentFilesChangedEvent, map[string]string{"instance_id": instanceID})
	}
	return result, err
}

func (a *App) uploadCloudAgentPicks(instanceID string, picks []string, result *CloudAgentUploadResult) error {
	for _, pick := range picks {
		info, err := os.Stat(pick)
		if err != nil {
			return fmt.Errorf("无法读取 %s", filepath.Base(pick))
		}
		if info.IsDir() {
			return fmt.Errorf("%s 是目录，请用上传文件夹", filepath.Base(pick))
		}
		if !info.Mode().IsRegular() {
			continue
		}
		target := filepath.Base(pick)
		if codingWorkbenchEntryProtected(filepath.ToSlash(target)) {
			return fmt.Errorf("%s 是保留路径，不能上传", target)
		}
		if err := a.uploadCloudAgentFile(instanceID, pick, target, result); err != nil {
			return err
		}
	}
	return nil
}

// uploadCloudAgentDir walks src and uploads every regular file under relBase.
// Symlinks and special files are skipped — the channel has no way to carry them.
func (a *App) uploadCloudAgentDir(instanceID, src, relBase string, result *CloudAgentUploadResult) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == src {
			return nil
		}
		if d.Type()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.ToSlash(filepath.Join(relBase, rel))
		// git.json and llm.json are the instance's own secret files. The
		// jail rejects them, so writing one stops the walk after earlier
		// files are already stored. Skip the name here, and the source
		// clear uses the same helper, or a move deletes a file that never
		// arrived.
		if codingWorkbenchEntryProtected(target) || cloudAgentUploadSkipsRel(target) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if err := a.mkdirCloudAgent(instanceID, target); err != nil {
				return err
			}
			result.Dirs++
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		return a.uploadCloudAgentFile(instanceID, path, target, result)
	})
}

func (a *App) uploadCloudAgentFile(instanceID, localPath, relTarget string, result *CloudAgentUploadResult) error {
	if result.Files >= cloudAgentUploadMaxFiles || result.Bytes >= cloudAgentUploadMaxBytes {
		return fmt.Errorf("上传内容太大，已上传 %d 个文件后停止", result.Files)
	}
	file, err := os.Open(localPath)
	if err != nil {
		return fmt.Errorf("无法读取 %s", filepath.Base(localPath))
	}
	defer file.Close()
	if info, statErr := file.Stat(); statErr == nil && info.Size()+result.Bytes > cloudAgentUploadMaxBytes {
		return fmt.Errorf("上传内容太大，已上传 %d 个文件后停止", result.Files)
	}
	buf := make([]byte, cloudAgentUploadChunkBytes)
	offset := int64(0)
	for {
		n, readErr := file.Read(buf)
		if n > 0 {
			// A file that keeps growing while it is read must not stream past
			// the batch budget — the upfront size check only saw the first stat.
			if result.Bytes+offset+int64(n) > cloudAgentUploadMaxBytes {
				return fmt.Errorf("上传内容太大，已上传 %d 个文件后停止", result.Files)
			}
			if err := a.writeCloudAgentChunk(instanceID, relTarget, buf[:n], offset); err != nil {
				return fmt.Errorf("上传 %s 失败：%w", filepath.Base(localPath), err)
			}
			offset += int64(n)
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return fmt.Errorf("无法读取 %s", filepath.Base(localPath))
		}
	}
	if offset == 0 {
		// An empty file still needs its create op or it never exists remotely.
		if err := a.writeCloudAgentChunk(instanceID, relTarget, nil, 0); err != nil {
			return fmt.Errorf("上传 %s 失败：%w", filepath.Base(localPath), err)
		}
	}
	result.Files++
	result.Bytes += offset
	return nil
}

func (a *App) writeCloudAgentChunk(instanceID, relTarget string, data []byte, offset int64) error {
	_, err := a.cloudAgentOp(instanceID, "cloud_write_file", map[string]any{
		"path":        relTarget,
		"data_base64": base64.StdEncoding.EncodeToString(data),
		"offset":      offset,
	})
	return err
}

func (a *App) mkdirCloudAgent(instanceID, rel string) error {
	return a.mkdirCloudAgentContext(context.Background(), instanceID, rel)
}

func (a *App) mkdirCloudAgentContext(ctx context.Context, instanceID, rel string) error {
	_, err := a.cloudAgentOpContext(ctx, instanceID, "cloud_mkdir", map[string]any{"path": rel})
	return err
}
