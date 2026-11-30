package guiapp

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Local task ↔ cloud Agent conversion.
//
// The task list creates or deletes the task record. These methods only move
// the working-directory files. A copy writes the destination first and leaves
// the source alone. Clearing the source is a separate call, and it runs only
// after that copy has succeeded.
//
// Upload skips the same names the cloud channel cannot store (.git and the
// cloud-cache markers) and skips symlinks, because the channel has no way to
// carry a link. The source clear uses those same skips: a path that was never
// copied is not deleted. Dotfiles such as .gitignore are uploaded. The cloud
// listing hides every dot-prefixed name, so a later copy back to this computer
// does not see them.

const cloudAgentTransferMaxDepth = 64

// cloudAgentTransferMaxListPages bounds how many list pages one directory
// may take. The cloud listing returns at most 500 names per call and tells
// the caller where the next page starts. A directory that never advances
// that cursor is incomplete, and the copy stops before any local write.
const cloudAgentTransferMaxListPages = 64

// CreateTaskForTransfer creates the local task that receives a cloud Agent.
// The title is the source task's own name, so a short title such as "继续"
// is kept. Automatic task creation drops those titles and returns an empty
// record without an error; a conversion must not treat that as success, or a
// move would delete the cloud Agent after no local task exists.
func (a *App) CreateTaskForTransfer(name, workingDir, mode string) (ProjectSearchResult, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return ProjectSearchResult{}, fmt.Errorf("任务没有可用标题")
	}
	result := a.createTaskWithMode(name, workingDir, mode, true)
	if strings.TrimSpace(result.ProjectPath) == "" {
		return ProjectSearchResult{}, fmt.Errorf("本地任务未能创建")
	}
	return result, nil
}

// CopyTaskFilesToCloudAgent uploads the source task's working directory into
// the cloud Agent workspace root. An existing directory with no regular files
// is a successful copy of zero files. A directory that cannot be opened is an
// error, so a move does not hide the local task after creating an empty agent.
// An oversized tree is rejected before any byte is written.
func (a *App) CopyTaskFilesToCloudAgent(sourceProjectPath, instanceID string) (TaskFileTransferResult, error) {
	result := TaskFileTransferResult{}
	sourceProjectPath = strings.TrimSpace(sourceProjectPath)
	instanceID = strings.TrimSpace(instanceID)
	if sourceProjectPath == "" || instanceID == "" {
		return result, fmt.Errorf("source task and cloud agent are required")
	}
	sourceDir, err := a.taskTransferSourceDirChecked(sourceProjectPath)
	if err != nil {
		return result, err
	}
	if a.isAppCloudWorkspaceCachePath(sourceDir) {
		return result, fmt.Errorf("source task already lives in a cloud workspace")
	}
	if taskTransferDirIsRoot(sourceDir) {
		return result, fmt.Errorf("不能转移磁盘根目录")
	}
	return a.copyLocalDirToCloudAgent(instanceID, sourceDir)
}

// copyLocalDirToCloudAgent uploads sourceDir itself as the workspace root.
// It does not look up a task record, so tests can pass a temp directory.
func (a *App) copyLocalDirToCloudAgent(instanceID, sourceDir string) (TaskFileTransferResult, error) {
	result := TaskFileTransferResult{SourceDir: sourceDir}
	if _, _, err := auditCloudAgentUploadSource(sourceDir); err != nil {
		return result, err
	}
	uploaded := &CloudAgentUploadResult{}
	err := a.uploadCloudAgentDir(instanceID, sourceDir, "", uploaded)
	result.Files = uploaded.Files
	result.Bytes = uploaded.Bytes
	if uploaded.Files+uploaded.Dirs > 0 {
		a.emitEvent(cloudAgentFilesChangedEvent, map[string]string{"instance_id": instanceID})
	}
	return result, err
}

// cloudAgentUploadSkipsRel reports a relative path the cloud jail will not
// store. git.json and llm.json name the instance's own secret files, at any
// depth. The check is separate from skipCodingWorkbenchDownloadName because
// that helper also decides what a cloud-workspace sync and the workbench
// browser hide.
func cloudAgentUploadSkipsRel(rel string) bool {
	for _, seg := range strings.Split(filepath.ToSlash(rel), "/") {
		switch strings.ToLower(strings.TrimSpace(seg)) {
		case "git.json", "llm.json":
			return true
		}
	}
	return false
}

// auditCloudAgentUploadSource counts exactly the files uploadCloudAgentDir
// would send. Counting .git here would reject a tree the upload then skips.
func auditCloudAgentUploadSource(src string) (int, int64, error) {
	return auditCloudAgentUploadSourceLimited(src, cloudAgentUploadMaxFiles, cloudAgentUploadMaxBytes)
}

func auditCloudAgentUploadSourceLimited(src string, maxFiles int, maxBytes int64) (int, int64, error) {
	var files int
	var bytes int64
	err := filepath.WalkDir(src, func(path string, d os.DirEntry, walkErr error) error {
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
		rel, relErr := filepath.Rel(src, path)
		if relErr != nil {
			return relErr
		}
		target := filepath.ToSlash(rel)
		if codingWorkbenchEntryProtected(target) || cloudAgentUploadSkipsRel(target) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() || !d.Type().IsRegular() {
			return nil
		}
		info, infoErr := d.Info()
		if infoErr != nil {
			return infoErr
		}
		files++
		bytes += info.Size()
		if files > maxFiles || bytes > maxBytes {
			return fmt.Errorf("工作目录太大（超过 %d 个文件或 1GB），已取消转移: %w", maxFiles, errTaskTransferTooLarge)
		}
		return nil
	})
	return files, bytes, err
}

// ClearTransferredTaskFiles removes the working-directory files that a cloud
// upload would have copied. The directory itself stays, and so does anything
// the upload skipped.
func (a *App) ClearTransferredTaskFiles(projectPath string) error {
	projectPath = strings.TrimSpace(projectPath)
	if projectPath == "" {
		return fmt.Errorf("source task is required")
	}
	sourceDir, err := a.taskTransferSourceDirChecked(projectPath)
	if err != nil {
		return err
	}
	if a.isAppCloudWorkspaceCachePath(sourceDir) {
		return fmt.Errorf("source task already lives in a cloud workspace")
	}
	return removeTransferredWorkingDirFiles(sourceDir)
}

// taskTransferDirIsRoot reports a filesystem root such as C:\ or /.
// Clearing or uploading that directory would take the whole volume.
func taskTransferDirIsRoot(dir string) bool {
	clean := filepath.Clean(strings.TrimSpace(dir))
	if clean == "" || clean == "." {
		return true
	}
	return filepath.Dir(clean) == clean
}

// removeTransferredWorkingDirFiles deletes copied files under root and then
// deletes directories that became empty. root itself is kept.
func removeTransferredWorkingDirFiles(root string) error {
	root = filepath.Clean(root)
	if taskTransferDirIsRoot(root) {
		return fmt.Errorf("不能清空磁盘根目录")
	}
	info, err := os.Lstat(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("工作目录不可用")
	}
	return removeTransferredDirChildren(root)
}

func removeTransferredDirChildren(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		path := filepath.Join(dir, name)
		if skipCodingWorkbenchDownloadName(name) || cloudAgentUploadSkipsRel(name) {
			continue
		}
		info, err := os.Lstat(path)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if info.IsDir() {
			if err := removeTransferredDirChildren(path); err != nil {
				return err
			}
			left, err := os.ReadDir(path)
			if err != nil {
				return err
			}
			if len(left) == 0 {
				if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
					return err
				}
			}
			continue
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

type cloudAgentDownloadItem struct {
	rel   string
	isDir bool
	size  int64
}

// CopyCloudAgentFilesToLocal copies the cloud Agent workspace into targetDir.
// The whole tree is planned first. A truncated listing, an illegal name, or
// a file the channel cannot return whole fails before any local file is written.
func (a *App) CopyCloudAgentFilesToLocal(instanceID, targetDir string) (TaskFileTransferResult, error) {
	result := TaskFileTransferResult{}
	instanceID = strings.TrimSpace(instanceID)
	targetDir = strings.TrimSpace(targetDir)
	if instanceID == "" || targetDir == "" {
		return result, fmt.Errorf("cloud agent and target directory are required")
	}
	if taskTransferDirIsRoot(targetDir) {
		return result, fmt.Errorf("不能写入磁盘根目录")
	}
	info, err := os.Stat(targetDir)
	if err != nil || !info.IsDir() {
		return result, fmt.Errorf("目标目录不可用")
	}
	if a.isAppCloudWorkspaceCachePath(targetDir) {
		return result, fmt.Errorf("该目录是云端工作区缓存目录")
	}
	items, err := planCloudAgentDownload(a, instanceID, cloudAgentUploadMaxFiles, cloudAgentUploadMaxBytes)
	if err != nil {
		return result, err
	}
	// Names this computer cannot store as distinct files fail here, before
	// any directory is created. A later move deletes the cloud Agent, so a
	// clash that only shows up at WriteFile would drop one of the files.
	if err := cloudAgentDownloadRejectNames(targetDir, items, cloudAgentDownloadFoldsCase(), runtime.GOOS == "windows"); err != nil {
		return result, err
	}
	result.TargetDir = targetDir
	for _, item := range items {
		dest, destErr := cloudAgentDownloadDest(targetDir, item.rel)
		if destErr != nil {
			return result, destErr
		}
		if item.isDir {
			if err := os.MkdirAll(dest, 0o755); err != nil {
				return result, err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return result, err
		}
		_, _, truncated, data, _, readErr := a.cloudAgentReadFile(instanceID, item.rel, cloudAgentDownloadMaxFileBytes)
		if readErr != nil {
			return result, readErr
		}
		if truncated {
			return result, fmt.Errorf("文件「%s」未能完整读取，已取消转移", item.rel)
		}
		if err := os.WriteFile(dest, data, 0o644); err != nil {
			return result, err
		}
		result.Files++
		result.Bytes += int64(len(data))
	}
	return result, nil
}

func planCloudAgentDownload(a *App, instanceID string, maxFiles int, maxBytes int64) ([]cloudAgentDownloadItem, error) {
	var items []cloudAgentDownloadItem
	var files int
	var bytes int64
	var walk func(rel string, depth int) error
	walk = func(rel string, depth int) error {
		if depth > cloudAgentTransferMaxDepth {
			return fmt.Errorf("云端目录层级过深，已取消转移")
		}
		offset := 0
		for page := 0; page < cloudAgentTransferMaxListPages; page++ {
			body := map[string]any{"path": rel}
			if offset > 0 {
				body["offset"] = offset
			}
			raw, err := a.cloudAgentOp(instanceID, "cloud_list_dir", body)
			if err != nil {
				return err
			}
			var payload struct {
				Entries []struct {
					Name      string `json:"name"`
					IsDir     bool   `json:"is_dir"`
					IsRegular bool   `json:"is_regular"`
					Size      int64  `json:"size"`
				} `json:"entries"`
				Truncated  bool `json:"truncated"`
				NextOffset int  `json:"next_offset"`
			}
			if err := json.Unmarshal([]byte(raw), &payload); err != nil {
				return fmt.Errorf("云端目录结果无法读取")
			}
			// An older listing has no next page. Treating that as a full
			// directory would drop every name past the first page, and a
			// move would then delete the cloud copy of those files. The
			// cursor also has to land on the next unseen name: a jump
			// would drop the names in between.
			if payload.Truncated && (len(payload.Entries) == 0 || payload.NextOffset != offset+len(payload.Entries)) {
				return fmt.Errorf("云端目录列表不完整，已取消转移")
			}
			for _, entry := range payload.Entries {
				if err := cloudAgentTransferNameSafe(entry.Name); err != nil {
					return err
				}
				child := entry.Name
				if rel != "" {
					child = rel + "/" + entry.Name
				}
				if entry.IsDir {
					items = append(items, cloudAgentDownloadItem{rel: child, isDir: true})
					if err := walk(child, depth+1); err != nil {
						return err
					}
					continue
				}
				if !entry.IsRegular {
					continue
				}
				if entry.Size > cloudAgentDownloadMaxFileBytes {
					return fmt.Errorf("文件「%s」超过 %d MB，云端通道无法完整读取", child, cloudAgentDownloadMaxFileBytes/(1<<20))
				}
				files++
				if entry.Size > 0 {
					bytes += entry.Size
				}
				if files > maxFiles || bytes > maxBytes {
					return fmt.Errorf("云端工作目录太大（超过 %d 个文件或 1GB），已取消转移: %w", maxFiles, errTaskTransferTooLarge)
				}
				items = append(items, cloudAgentDownloadItem{rel: child, size: entry.Size})
			}
			if !payload.Truncated {
				return nil
			}
			offset = payload.NextOffset
		}
		return fmt.Errorf("云端目录列表不完整，已取消转移")
	}
	if err := walk("", 0); err != nil {
		return nil, err
	}
	return items, nil
}

func cloudAgentTransferNameSafe(name string) error {
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." {
		return fmt.Errorf("云端文件名无效")
	}
	if strings.ContainsAny(name, `/\:`) || filepath.IsAbs(name) {
		return fmt.Errorf("云端文件名无效")
	}
	return nil
}

func cloudAgentDownloadDest(root, rel string) (string, error) {
	rel = strings.TrimSpace(rel)
	if rel == "" || strings.HasPrefix(rel, "/") || strings.Contains(rel, "\\") {
		return "", fmt.Errorf("云端路径无效")
	}
	for _, seg := range strings.Split(rel, "/") {
		if err := cloudAgentTransferNameSafe(seg); err != nil {
			return "", err
		}
	}
	dest := filepath.Join(root, filepath.FromSlash(rel))
	if !pathWithinDir(root, dest) {
		return "", fmt.Errorf("云端路径无效")
	}
	return dest, nil
}

func cloudAgentDownloadFoldsCase() bool {
	return runtime.GOOS == "windows" || runtime.GOOS == "darwin"
}

type cloudAgentDownloadSeen struct {
	rel   string
	isDir bool
}

// cloudAgentDownloadRejectNames reports names the destination cannot keep
// distinct. foldCase covers filesystems that treat Readme and readme as one
// file. windowsNames covers device names and trailing dots or spaces, which
// the Win32 APIs strip or redirect. Two directories that only differ by case
// may merge; files inside them are checked on their own paths.
func cloudAgentDownloadRejectNames(root string, items []cloudAgentDownloadItem, foldCase, windowsNames bool) error {
	seen := map[string]cloudAgentDownloadSeen{}
	for _, item := range items {
		if windowsNames {
			if err := cloudAgentWindowsRelRejected(item.rel); err != nil {
				return err
			}
		}
		dest, err := cloudAgentDownloadDest(root, item.rel)
		if err != nil {
			return err
		}
		key := dest
		if foldCase {
			key = strings.ToLower(dest)
		}
		if prev, ok := seen[key]; ok {
			if prev.rel == item.rel || (prev.isDir && item.isDir) {
				continue
			}
			return fmt.Errorf("文件「%s」和「%s」在本机是同一个路径，已取消转移", prev.rel, item.rel)
		}
		seen[key] = cloudAgentDownloadSeen{rel: item.rel, isDir: item.isDir}
	}
	return nil
}

func cloudAgentWindowsRelRejected(rel string) error {
	for _, seg := range strings.Split(rel, "/") {
		if err := cloudAgentWindowsSegmentRejected(seg); err != nil {
			return err
		}
	}
	return nil
}

func cloudAgentWindowsSegmentRejected(seg string) error {
	if strings.HasSuffix(seg, " ") || strings.HasSuffix(seg, ".") {
		return fmt.Errorf("文件「%s」的名字在本机无法保存，已取消转移", seg)
	}
	base := seg
	if i := strings.IndexByte(base, '.'); i >= 0 {
		base = base[:i]
	}
	switch strings.ToUpper(base) {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return fmt.Errorf("文件「%s」的名字在本机无法保存，已取消转移", seg)
	default:
		return nil
	}
}
