package guiapp

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// remoteControlWriteAttachment is the target desktop's side of the
// remote-control `attach_write` op. It only writes under
// <task execution dir>/bubao-attachments/<one file name>, in the relay-sized
// chunks the controller sends. Operate grants already allow creating tasks
// and sending messages; this adds the originals those tasks need without
// exposing the rest of the disk.
func (a *App) remoteControlWriteAttachment(body json.RawMessage) (map[string]any, error) {
	var req struct {
		ProjectPath string `json:"project_path"`
		Path        string `json:"path"`
		UploadID    string `json:"upload_id"`
		Offset      int64  `json:"offset"`
		Total       int64  `json:"total"`
		DataBase64  string `json:"data_base64"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, errors.New("远控请求无效")
	}
	taskPath, err := a.remoteControlKnownTask(req.ProjectPath)
	if err != nil {
		return nil, err
	}
	rel, err := bubaoRemoteAttachmentRel(req.Path)
	if err != nil {
		return nil, err
	}
	if req.Offset < 0 || req.Total < 0 || req.Total > bubaoAttachmentMaxBytes {
		return nil, errors.New("附件大小无效")
	}
	data, err := base64.StdEncoding.DecodeString(req.DataBase64)
	if err != nil {
		return nil, errors.New("附件内容无法读取")
	}
	if len(data) > bubaoRemoteUploadChunkBytes {
		return nil, errors.New("附件分片太大")
	}
	if req.Offset+int64(len(data)) > req.Total {
		return nil, errors.New("附件分片超出文件大小")
	}
	root := strings.TrimSpace(a.recentTaskExecutionProjectPath(taskPath))
	if root == "" {
		root = taskPath
	}
	full := filepath.Join(root, filepath.FromSlash(rel))
	relCheck, err := filepath.Rel(root, full)
	if err != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(os.PathSeparator)) || filepath.IsAbs(relCheck) {
		return nil, errors.New("附件路径无效")
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return nil, errors.New("无法创建附件目录")
	}
	flags := os.O_CREATE | os.O_WRONLY
	if req.Offset == 0 {
		flags |= os.O_TRUNC
	}
	file, err := os.OpenFile(full, flags, 0o644)
	if err != nil {
		return nil, errors.New("无法写入附件")
	}
	defer file.Close()
	if len(data) > 0 {
		if _, err := file.WriteAt(data, req.Offset); err != nil {
			return nil, errors.New("无法写入附件")
		}
	}
	received := req.Offset + int64(len(data))
	done := received >= req.Total
	return map[string]any{
		"received": received,
		"total":    req.Total,
		"done":     done,
		"path":     filepath.ToSlash(full),
	}, nil
}

// bubaoRemoteAttachmentRel accepts exactly
// bubao-attachments/<batch>/<one file>. No deeper directories, traversal,
// drive letters, or NTFS streams.
func bubaoRemoteAttachmentRel(raw string) (string, error) {
	slash := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	prefix := bubaoAttachmentDir + "/"
	if !strings.HasPrefix(slash, prefix) {
		return "", errors.New("附件路径无效")
	}
	rest := strings.TrimPrefix(slash, prefix)
	parts := strings.SplitN(rest, "/", 2)
	if len(parts) != 2 || !bubaoValidAttachmentBatch(parts[0]) {
		return "", errors.New("附件路径无效")
	}
	batch, name := parts[0], parts[1]
	if name == "" || name == "." || name == ".." ||
		strings.Contains(name, "/") || strings.Contains(name, `\`) ||
		strings.ContainsAny(name, `<>:"|?*`) ||
		strings.HasSuffix(name, " ") || strings.HasSuffix(name, ".") ||
		utf8.RuneCountInString(name) > 120 {
		return "", errors.New("附件路径无效")
	}
	for _, r := range name {
		if r < 32 {
			return "", errors.New("附件路径无效")
		}
	}
	if bubaoWindowsReservedAttachmentName(name) {
		return "", errors.New("附件路径无效")
	}
	return prefix + batch + "/" + name, nil
}

// bubaoValidAttachmentBatch is the lowercase hex namespace the controller
// derives from a task identity.
func bubaoValidAttachmentBatch(batch string) bool {
	if len(batch) < 8 || len(batch) > 32 {
		return false
	}
	for _, r := range batch {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			continue
		}
		return false
	}
	return true
}

// bubaoWindowsReservedAttachmentName refuses names the target's Windows
// filesystem would turn into a device instead of a file.
func bubaoWindowsReservedAttachmentName(name string) bool {
	stem := name
	if dot := strings.Index(stem, "."); dot >= 0 {
		stem = stem[:dot]
	}
	switch strings.ToUpper(strings.TrimSpace(stem)) {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return true
	default:
		return false
	}
}
