package guiapp

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// 布宝把附件送到执行目标。
//
// 以前附件只在提示词里留一个本机路径，远端任务读不到它；现在布宝在开任务
// 之前先把原文件送到目标：云端 Agent 的 workspace、远控任务的工作目录，或
// MBot 的桌面素材目录。送不出去也不让任务断：任务照常发，提示词里仍带
// 布宝识别出的正文，并把失败原因告诉用户。

const (
	// bubaoAttachmentDir isolates steward uploads from the user's own files.
	bubaoAttachmentDir = "bubao-attachments"
	// bubaoAttachmentMaxFiles matches the inspection cap.
	bubaoAttachmentMaxFiles = bubaoFileMaxCount
	// bubaoAttachmentMaxBytes bounds one transfer batch. The workbench waits
	// on this call; a huge pick should warn, not hold the turn for minutes.
	bubaoAttachmentMaxBytes = int64(64) << 20
	// bubaoRemoteUploadChunkBytes keeps one remote-control JSON body under the
	// Hub relay's 1 MB frame after base64 expansion.
	bubaoRemoteUploadChunkBytes = 512 << 10
)

var (
	// Transfer seams keep unit tests offline.
	bubaoCloudMkdirFn = func(a *App, instanceID, rel string) error {
		return a.mkdirCloudAgent(instanceID, rel)
	}
	bubaoCloudUploadFileFn = func(a *App, instanceID, localPath, rel string, result *CloudAgentUploadResult) error {
		return a.uploadCloudAgentFile(instanceID, localPath, rel, result)
	}
	bubaoMBotMaterialUploadFn = func(a *App, botID, uploadID, name string, offset, total int64, dataBase64 string) (*DesktopBotMaterialUpload, error) {
		return a.UploadDesktopBotMaterialChunk(botID, uploadID, name, offset, total, dataBase64, false)
	}
	bubaoRemoteWriteFileFn = func(a *App, grantID, projectPath, rel, localPath string) (string, error) {
		return a.bubaoRemoteWriteFile(grantID, projectPath, rel, localPath)
	}
)

// bubaoCleanAttachmentPaths keeps existing regular files, dedupes them, and
// applies the batch caps. It never returns a directory. Skipped files come
// back as warnings so the operator knows the task only got the text.
func bubaoCleanAttachmentPaths(paths []string) ([]string, []string) {
	out := make([]string, 0, len(paths))
	var warnings []string
	seen := map[string]bool{}
	var total int64
	capped := false
	for _, raw := range paths {
		path := strings.TrimSpace(raw)
		if path == "" {
			continue
		}
		name := filepath.Base(path)
		key := strings.ToLower(filepath.Clean(path))
		if seen[key] {
			continue
		}
		info, err := os.Stat(path)
		if err != nil {
			warnings = append(warnings, name+"：读不到这个文件")
			continue
		}
		if !info.Mode().IsRegular() {
			warnings = append(warnings, name+"：不是文件")
			continue
		}
		if info.Size() > bubaoAttachmentMaxBytes {
			warnings = append(warnings, name+"：文件太大，没有上传")
			continue
		}
		if total+info.Size() > bubaoAttachmentMaxBytes {
			warnings = append(warnings, name+"：超过本批上传总量，没有上传")
			continue
		}
		if len(out) >= bubaoAttachmentMaxFiles {
			if !capped {
				warnings = append(warnings, fmt.Sprintf("最多上传 %d 个附件，其余没有上传", bubaoAttachmentMaxFiles))
				capped = true
			}
			continue
		}
		seen[key] = true
		total += info.Size()
		out = append(out, path)
	}
	return out, warnings
}

// bubaoSafeAttachmentName prefixes an index, so two attachments with the same
// base name do not overwrite each other and Windows reserved names stop being
// reserved.
func bubaoSafeAttachmentName(path string, index int) string {
	base := filepath.Base(strings.TrimSpace(path))
	base = strings.TrimSpace(strings.ReplaceAll(base, "\\", ""))
	// The target may be Windows: keep the name legal on both sides.
	base = strings.Map(func(r rune) rune {
		switch {
		case r < 32:
			return '_'
		case strings.ContainsRune(`<>:"|?*`, r):
			return '_'
		default:
			return r
		}
	}, base)
	base = bubaoClipAttachmentBase(base, 80)
	// Windows drops trailing dots/spaces; a name that survives as something
	// else must not become a surprise file on the target.
	base = strings.TrimRight(base, " .")
	if base == "" || base == "." || base == ".." {
		base = "attachment"
	}
	return fmt.Sprintf("%02d-%s", index+1, base)
}

// bubaoClipAttachmentBase keeps the extension when a long stem has to be cut.
// The target agent often relies on the suffix to choose a reader.
func bubaoClipAttachmentBase(name string, max int) string {
	runes := []rune(name)
	if len(runes) <= max {
		return name
	}
	ext := filepath.Ext(name)
	extRunes := []rune(ext)
	if len(extRunes) == 0 || len(extRunes) >= max {
		return string(runes[:max])
	}
	stem := []rune(strings.TrimSuffix(name, ext))
	keep := max - len(extRunes)
	if keep < 1 {
		keep = 1
	}
	if len(stem) > keep {
		stem = stem[:keep]
	}
	return string(stem) + ext
}

// bubaoApplyAttachmentPaths rewrites the local paths in the task prompt to
// their uploaded counterparts. Longest first so a path that prefixes another
// cannot corrupt the longer replacement.
func bubaoApplyAttachmentPaths(prompt string, replacements map[string]string) string {
	if len(replacements) == 0 {
		return prompt
	}
	keys := make([]string, 0, len(replacements))
	for key := range replacements {
		if strings.TrimSpace(key) != "" {
			keys = append(keys, key)
		}
	}
	sort.SliceStable(keys, func(i, j int) bool { return len(keys[i]) > len(keys[j]) })
	for _, key := range keys {
		prompt = strings.ReplaceAll(prompt, key, replacements[key])
	}
	return prompt
}

// bubaoApplyAttachmentFailures replaces a local path that did not reach the
// target, so the distant task does not chase a file that is not there. The
// OCR excerpt in the same prompt is what it can still use.
func bubaoApplyAttachmentFailures(prompt string, paths []string, replacements map[string]string) string {
	sorted := append([]string(nil), paths...)
	sort.SliceStable(sorted, func(i, j int) bool { return len(sorted[i]) > len(sorted[j]) })
	for _, path := range sorted {
		if strings.TrimSpace(path) == "" {
			continue
		}
		if replacement, ok := replacements[path]; ok {
			prompt = strings.ReplaceAll(prompt, path, replacement)
			continue
		}
		prompt = strings.ReplaceAll(prompt, path, "（附件未上传，只有识别文本）")
	}
	return prompt
}

func bubaoAttachmentWarnings(warnings []string) string {
	if len(warnings) == 0 {
		return ""
	}
	return clipBubaoRunes(strings.Join(warnings, "；"), 500)
}

// bubaoAttachmentBatchID namespaces one upload batch. Cloud agents share one
// workspace and remote tasks can share a work_dir, so two tasks with a
// "brief.pdf" must not overwrite each other.
func bubaoAttachmentBatchID(seed string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(filepath.ToSlash(strings.TrimSpace(seed)))))
	return hex.EncodeToString(sum[:])[:12]
}

// bubaoTransferCloudAttachments puts the originals under
// <workspace>/bubao-attachments/<batch>/ on the cloud agent.
func (a *App) bubaoTransferCloudAttachments(instanceID, batch string, files []string) (map[string]string, []string) {
	replacements := map[string]string{}
	instanceID = strings.TrimSpace(instanceID)
	if instanceID == "" {
		return replacements, []string{"没有找到云端 Agent，附件没有上传"}
	}
	dir := bubaoAttachmentDir
	if batch = strings.TrimSpace(batch); batch != "" {
		dir += "/" + batch
	}
	if err := bubaoCloudMkdirFn(a, instanceID, dir); err != nil {
		return replacements, []string{"创建云端附件目录失败：" + err.Error()}
	}
	result := CloudAgentUploadResult{}
	var warnings []string
	for i, path := range files {
		name := bubaoSafeAttachmentName(path, i)
		rel := dir + "/" + name
		if err := bubaoCloudUploadFileFn(a, instanceID, path, rel, &result); err != nil {
			warnings = append(warnings, name+"："+err.Error())
			continue
		}
		replacements[path] = rel
	}
	return replacements, warnings
}

// bubaoTransferMBotAttachments uploads the originals to the bot's desktop
// material directory and returns the paths the bot's agent can open.
func (a *App) bubaoTransferMBotAttachments(botID, batch string, files []string) (map[string]string, []string) {
	replacements := map[string]string{}
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return replacements, []string{"没有找到 MBot，附件没有上传"}
	}
	var warnings []string
	for i, path := range files {
		name := bubaoMBotAttachmentName(path, i, batch)
		remote, err := a.bubaoMBotUploadMaterial(botID, path, name, i)
		if err != nil {
			warnings = append(warnings, name+"："+err.Error())
			continue
		}
		replacements[path] = remote
	}
	return replacements, warnings
}

func bubaoMBotAttachmentName(path string, index int, batch string) string {
	name := bubaoSafeAttachmentName(path, index)
	batch = strings.TrimSpace(batch)
	if batch == "" {
		return name
	}
	// Keep the index first so the natural filename order stays readable.
	return fmt.Sprintf("%02d-%s-%s", index+1, batch, strings.TrimPrefix(name, fmt.Sprintf("%02d-", index+1)))
}

func (a *App) bubaoMBotUploadMaterial(botID, localPath, name string, index int) (string, error) {
	file, err := os.Open(localPath)
	if err != nil {
		return "", errors.New("读不到这个文件")
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", errors.New("读不到这个文件")
	}
	total := info.Size()
	if total > bubaoAttachmentMaxBytes {
		return "", errors.New("文件太大")
	}
	uploadID := "bubao-" + strconv.FormatInt(time.Now().UnixNano(), 10) + "-" + strconv.Itoa(index+1)
	offset := int64(0)
	for {
		remaining := total - offset
		chunk := int64(desktopBotMaterialChunkMax)
		if remaining < chunk {
			chunk = remaining
		}
		buf := make([]byte, chunk)
		n := 0
		if chunk > 0 {
			read, readErr := file.ReadAt(buf, offset)
			if readErr != nil && readErr != io.EOF {
				return "", errors.New("读不到这个文件")
			}
			n = read
		}
		resp, uploadErr := bubaoMBotMaterialUploadFn(
			a, botID, uploadID, name, offset, total,
			base64.StdEncoding.EncodeToString(buf[:n]),
		)
		if uploadErr != nil {
			return "", uploadErr
		}
		if resp == nil {
			return "", errors.New("MBot 没有返回上传结果")
		}
		if resp.Received < 0 || resp.Received > total {
			return "", errors.New("MBot 返回的上传位置无效")
		}
		if resp.Done {
			path := strings.TrimSpace(resp.Path)
			if path == "" {
				return "", errors.New("MBot 没有返回素材路径")
			}
			return path, nil
		}
		if resp.Received <= offset {
			return "", errors.New("MBot 上传没有进展")
		}
		offset = resp.Received
		if offset >= total {
			return "", errors.New("MBot 没有确认上传完成")
		}
	}
}

// bubaoTransferRemoteAttachments writes the originals under the remote task's
// execution directory. The prompt can use the relative path because the task's
// agent runs there.
func (a *App) bubaoTransferRemoteAttachments(grantID, projectPath string, files []string) (map[string]string, []string) {
	replacements := map[string]string{}
	grantID = strings.TrimSpace(grantID)
	projectPath = strings.TrimSpace(projectPath)
	if grantID == "" || projectPath == "" {
		return replacements, []string{"没有找到远控授权，附件没有上传"}
	}
	batch := bubaoAttachmentBatchID(projectPath)
	var warnings []string
	for i, path := range files {
		name := bubaoSafeAttachmentName(path, i)
		rel := bubaoAttachmentDir + "/" + batch + "/" + name
		remote, err := bubaoRemoteWriteFileFn(a, grantID, projectPath, rel, path)
		if err != nil {
			warnings = append(warnings, name+"："+err.Error())
			continue
		}
		if strings.TrimSpace(remote) == "" {
			remote = rel
		}
		replacements[path] = remote
	}
	return replacements, warnings
}

// bubaoRemoteWriteFile sends one file in relay-sized chunks. The target
// writes only under the task's bubao-attachments/ directory and returns the
// absolute path on that computer, which the prompt uses so the task can open
// the file from any working directory.
func (a *App) bubaoRemoteWriteFile(grantID, projectPath, rel, localPath string) (string, error) {
	file, err := os.Open(localPath)
	if err != nil {
		return "", errors.New("读不到这个文件")
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", errors.New("读不到这个文件")
	}
	total := info.Size()
	if total > bubaoAttachmentMaxBytes {
		return "", errors.New("文件太大")
	}
	uploadID := "bubao-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	offset := int64(0)
	remotePath := rel
	for {
		remaining := total - offset
		chunk := int64(bubaoRemoteUploadChunkBytes)
		if remaining < chunk {
			chunk = remaining
		}
		buf := make([]byte, chunk)
		n := 0
		if chunk > 0 {
			read, readErr := file.ReadAt(buf, offset)
			if readErr != nil && readErr != io.EOF {
				return "", errors.New("读不到这个文件")
			}
			n = read
		}
		body, marshalErr := jsonAttachmentChunkBody(projectPath, rel, uploadID, offset, total, buf[:n])
		if marshalErr != nil {
			return "", marshalErr
		}
		raw, opErr := a.mcpRemoteDeviceOp(grantID, "attach_write", body)
		if opErr != nil {
			return "", opErr
		}
		received, done, path, parseErr := parseRemoteWriteReply(raw)
		if parseErr != nil {
			return "", parseErr
		}
		if received < 0 || received > total {
			return "", errors.New("对方电脑返回的写入位置无效")
		}
		if path != "" {
			remotePath = path
		}
		if done {
			return remotePath, nil
		}
		if received <= offset {
			return "", errors.New("对方电脑没有确认写入")
		}
		offset = received
		if offset >= total {
			return "", errors.New("对方电脑没有确认写入完成")
		}
	}
}

func jsonAttachmentChunkBody(projectPath, rel, uploadID string, offset, total int64, data []byte) (string, error) {
	body := map[string]any{
		"project_path": projectPath,
		"path":         rel,
		"upload_id":    uploadID,
		"offset":       offset,
		"total":        total,
		"data_base64":  base64.StdEncoding.EncodeToString(data),
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func parseRemoteWriteReply(raw string) (received int64, done bool, path string, err error) {
	var decoded struct {
		Received int64  `json:"received"`
		Done     bool   `json:"done"`
		Path     string `json:"path"`
	}
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		return 0, false, "", errors.New("对方电脑没有返回写入结果")
	}
	return decoded.Received, decoded.Done, strings.TrimSpace(decoded.Path), nil
}
