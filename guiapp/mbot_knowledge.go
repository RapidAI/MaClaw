package guiapp

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/knowledge"
	"github.com/RapidAI/CodeClaw/guiapp/wruntime"
)

// The MBot knowledge library is the account's MaClawSrv library. Every MBot
// of that account already searches it. These methods are the settings-page
// way in: the desktop reads a folder, a document, or a note with pictures,
// and the Hub relays the bytes. A remote service cannot see a path on this
// computer, so a directory is never sent as a path.

const (
	mbotKnowledgeMaxFileBytes = 50 << 20
	mbotKnowledgeMaxFiles     = 2000
	mbotKnowledgeTextMaxBytes = 900 << 10
)

// Batch caps are vars so a test can split a handful of tiny files.
var (
	mbotKnowledgeBatchFiles       = 20
	mbotKnowledgeBatchBytes int64 = 48 << 20
)

// MBotKnowledgeSource is one row of the shared library, enough to list and
// delete. Content stays on MaClawSrv.
type MBotKnowledgeSource struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Kind      string `json:"kind"`
	Status    string `json:"status"`
	UpdatedAt string `json:"updated_at"`
}

// MBotKnowledgeLibrary is the account library as the settings page shows it.
type MBotKnowledgeLibrary struct {
	Sources   []MBotKnowledgeSource `json:"sources"`
	Truncated bool                  `json:"truncated"`
	Total     int                   `json:"total"`
}

// MBotKnowledgeImportResult is what one import finished as. Notes explain
// skips the person can act on (too large, still running).
type MBotKnowledgeImportResult struct {
	Imported int      `json:"imported"`
	Skipped  int      `json:"skipped"`
	Failed   int      `json:"failed"`
	Notes    []string `json:"notes"`
}

func (r *MBotKnowledgeImportResult) addCounts(imported, skipped, failed int) {
	if r.Notes == nil {
		r.Notes = []string{}
	}
	r.Imported += imported
	r.Skipped += skipped
	r.Failed += failed
}

func (r *MBotKnowledgeImportResult) addDirectory(result knowledge.DirectoryImportResult) {
	r.addCounts(result.ImportedFiles, result.SkippedFiles+result.DuplicateFiles, result.FailedFiles)
}

func (r *MBotKnowledgeImportResult) note(text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	if r.Notes == nil {
		r.Notes = []string{}
	}
	r.Notes = append(r.Notes, text)
}

// ListMBotKnowledge reads the account's shared library.
func (a *App) ListMBotKnowledge() (MBotKnowledgeLibrary, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var raw json.RawMessage
	if err := a.mbotKnowledgeCall(ctx, http.MethodGet, "/api/v1/knowledge/cloud/sources", "", "", nil, &raw, 30*time.Second); err != nil {
		return MBotKnowledgeLibrary{}, err
	}
	return decodeMBotKnowledgeLibrary(raw)
}

// decodeMBotKnowledgeLibrary reads the Hub envelope
// {sources, truncated, total}. A bare array is not that envelope: decoding
// one used to succeed as an empty library, so a full page looked blank.
func decodeMBotKnowledgeLibrary(body []byte) (MBotKnowledgeLibrary, error) {
	if len(bytes.TrimSpace(body)) == 0 {
		return MBotKnowledgeLibrary{Sources: []MBotKnowledgeSource{}}, nil
	}
	var out struct {
		Sources []struct {
			ID        string    `json:"id"`
			Title     string    `json:"title"`
			Kind      string    `json:"kind"`
			Status    string    `json:"status"`
			UpdatedAt time.Time `json:"updated_at"`
		} `json:"sources"`
		Truncated bool `json:"truncated"`
		Total     int  `json:"total"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return MBotKnowledgeLibrary{}, err
	}
	lib := MBotKnowledgeLibrary{
		Sources:   make([]MBotKnowledgeSource, 0, len(out.Sources)),
		Truncated: out.Truncated,
		Total:     out.Total,
	}
	for _, row := range out.Sources {
		updated := ""
		if !row.UpdatedAt.IsZero() {
			updated = row.UpdatedAt.Format(time.RFC3339)
		}
		lib.Sources = append(lib.Sources, MBotKnowledgeSource{
			ID: row.ID, Title: row.Title, Kind: row.Kind, Status: row.Status, UpdatedAt: updated,
		})
	}
	sort.SliceStable(lib.Sources, func(i, j int) bool {
		return lib.Sources[i].UpdatedAt > lib.Sources[j].UpdatedAt
	})
	if lib.Total == 0 {
		lib.Total = len(lib.Sources)
	}
	return lib, nil
}

// DeleteMBotKnowledgeSource removes one source from the shared library.
// When this computer pushed that row, the push book remembers the withdrawal
// first, so the next reconcile does not put the same bytes back.
func (a *App) DeleteMBotKnowledgeSource(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("缺少要删除的条目")
	}
	if err := a.rememberKnowledgeCloudWithdrawal(id); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	path := "/api/v1/knowledge/cloud/sources/" + url.PathEscape(id)
	return a.mbotKnowledgeCall(ctx, http.MethodDelete, path, "", "", nil, nil, 30*time.Second)
}

// ImportMBotKnowledgeText saves a note, and any pictures that go with it,
// into the shared library.
func (a *App) ImportMBotKnowledgeText(title, text string, imagePaths []string) (MBotKnowledgeImportResult, error) {
	text = strings.TrimSpace(text)
	title = strings.TrimSpace(title)
	var result MBotKnowledgeImportResult
	result.Notes = []string{}
	images := compactPaths(imagePaths)
	if text == "" && len(images) == 0 {
		return result, errors.New("请填写文字，或加上图片")
	}
	if len(text) > mbotKnowledgeTextMaxBytes {
		return result, errors.New("这段文字超过 900KB，请分成几次导入")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	if text != "" {
		if title == "" {
			title = mbotKnowledgeTextTitle(text)
		}
		body, err := json.Marshal(map[string]string{"text": text, "title": title, "labels": "mbot"})
		if err != nil {
			return result, err
		}
		var saved struct {
			SourceID string `json:"source_id"`
		}
		if err := a.mbotKnowledgeCall(ctx, http.MethodPost, "/api/v1/knowledge/cloud/import/text", mbotKnowledgeKey("text", title, text), "application/json", body, &saved, 30*time.Second); err != nil {
			return result, err
		}
		if strings.TrimSpace(saved.SourceID) != "" {
			result.addCounts(1, 0, 0)
		}
	}
	for _, path := range images {
		a.importMBotKnowledgeImage(ctx, &result, path)
	}
	return result, nil
}

// ImportMBotKnowledgeDocuments uploads one or more documents.
func (a *App) ImportMBotKnowledgeDocuments(paths []string) (MBotKnowledgeImportResult, error) {
	var result MBotKnowledgeImportResult
	result.Notes = []string{}
	docs, images, notes := classifyMBotKnowledgePaths(compactPaths(paths))
	for _, note := range notes {
		result.note(note)
	}
	if len(docs) == 0 && len(images) == 0 {
		if len(result.Notes) == 0 {
			return result, errors.New("没有可导入的文档")
		}
		return result, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	if err := a.uploadMBotKnowledgeDocuments(ctx, &result, docs); err != nil {
		return result, err
	}
	for _, path := range images {
		a.importMBotKnowledgeImage(ctx, &result, path)
	}
	return result, nil
}

// ImportMBotKnowledgeDirectory reads a folder on this computer and uploads
// the documents and pictures in it. The folder path itself is not sent.
func (a *App) ImportMBotKnowledgeDirectory(dir string) (MBotKnowledgeImportResult, error) {
	var result MBotKnowledgeImportResult
	result.Notes = []string{}
	docs, images, notes, err := collectMBotKnowledgeTree(dir)
	for _, note := range notes {
		result.note(note)
	}
	if err != nil {
		return result, err
	}
	if len(docs) == 0 && len(images) == 0 {
		if len(result.Notes) == 0 {
			return result, errors.New("这个文件夹里没有可导入的文档或图片")
		}
		return result, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	root := filepath.Clean(dir)
	for _, batch := range batchMBotKnowledge(root, docs) {
		if ctx.Err() != nil {
			result.note("还有文件没传完，可以再导入一次，已经在库里的会跳过")
			return result, nil
		}
		var blobs []mbotKnowledgeBlob
		if len(batch) == 1 {
			body, err := os.ReadFile(filepath.Join(root, batch[0]))
			if err != nil {
				result.note(filepath.Base(batch[0]) + " 读不了，已跳过")
				result.addCounts(0, 1, 0)
				continue
			}
			blobs = []mbotKnowledgeBlob{{Name: filepath.Base(batch[0]), Body: body}}
		} else {
			packed, err := zipMBotKnowledge(root, batch)
			if err != nil {
				return result, err
			}
			blobs = []mbotKnowledgeBlob{{Name: "knowledge.zip", Body: packed}}
		}
		key := mbotKnowledgeFileKey("dir", root, batch)
		imported, err := a.mbotKnowledgePostFiles(ctx, blobs, key)
		if err != nil {
			if pending, ok := err.(mbotKnowledgePending); ok {
				result.note(pending.Error())
				continue
			}
			return result, err
		}
		result.addDirectory(imported)
	}
	for _, rel := range images {
		a.importMBotKnowledgeImage(ctx, &result, filepath.Join(root, rel))
	}
	return result, nil
}

// SelectMBotKnowledgeImages opens a picker for pictures that go with a note.
func (a *App) SelectMBotKnowledgeImages() []string {
	if a == nil || a.ctx == nil {
		return []string{}
	}
	selections, err := runtime.OpenMultipleFilesDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "选择图片",
		Filters: []runtime.FileFilter{
			{DisplayName: "Images (*.png, *.jpg, *.jpeg, *.gif, *.webp, *.bmp)", Pattern: "*.png;*.jpg;*.jpeg;*.gif;*.webp;*.bmp"},
		},
	})
	if err != nil || len(selections) == 0 {
		return []string{}
	}
	return selections
}

type mbotKnowledgeBlob struct {
	Name string
	Body []byte
}

type mbotKnowledgePending struct {
	JobID string
}

func (e mbotKnowledgePending) Error() string {
	return "有一批还在导入，稍后刷新列表就能看到"
}

func (a *App) uploadMBotKnowledgeDocuments(ctx context.Context, result *MBotKnowledgeImportResult, paths []string) error {
	// Loose files may live in different folders, so each batch is addressed
	// by absolute path and uploaded under its own file name.
	batches := batchAbsoluteMBotKnowledge(paths)
	for _, batch := range batches {
		if ctx.Err() != nil {
			result.note("还有文件没传完，可以再导入一次，已经在库里的会跳过")
			return nil
		}
		blobs := make([]mbotKnowledgeBlob, 0, len(batch))
		names := map[string]int{}
		kept := make([]string, 0, len(batch))
		for _, path := range batch {
			body, err := os.ReadFile(path)
			if err != nil {
				result.note(filepath.Base(path) + " 读不了，已跳过")
				result.addCounts(0, 1, 0)
				continue
			}
			name := uniqueMBotKnowledgeName(filepath.Base(path), names)
			blobs = append(blobs, mbotKnowledgeBlob{Name: name, Body: body})
			kept = append(kept, path)
		}
		if len(blobs) == 0 {
			continue
		}
		imported, err := a.mbotKnowledgePostFiles(ctx, blobs, mbotKnowledgeFileKey("files", "", kept))
		if err != nil {
			if pending, ok := err.(mbotKnowledgePending); ok {
				result.note(pending.Error())
				continue
			}
			return err
		}
		result.addDirectory(imported)
	}
	return nil
}

func (a *App) mbotKnowledgePostFiles(ctx context.Context, blobs []mbotKnowledgeBlob, key string) (knowledge.DirectoryImportResult, error) {
	contentType, body, err := mbotKnowledgeForm("file", blobs, map[string]string{"labels": "mbot"})
	if err != nil {
		return knowledge.DirectoryImportResult{}, err
	}
	var accepted struct {
		JobID string `json:"job_id"`
	}
	if err := a.mbotKnowledgeCall(ctx, http.MethodPost, "/api/v1/knowledge/cloud/import/file", key, contentType, body, &accepted, 3*time.Minute); err != nil {
		return knowledge.DirectoryImportResult{}, err
	}
	if strings.TrimSpace(accepted.JobID) == "" {
		return knowledge.DirectoryImportResult{}, errors.New("云端没有返回导入任务")
	}
	return a.mbotKnowledgeWaitJob(ctx, accepted.JobID)
}

func (a *App) importMBotKnowledgeImage(ctx context.Context, result *MBotKnowledgeImportResult, path string) {
	ext := strings.ToLower(filepath.Ext(path))
	if !mbotKnowledgeImageExt(ext) {
		result.note(filepath.Base(path) + " 不是支持的图片")
		result.addCounts(0, 1, 0)
		return
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		result.note(filepath.Base(path) + " 读不了，已跳过")
		result.addCounts(0, 1, 0)
		return
	}
	if info.Size() > knowledge.MaxKnowledgeImageAssetBytes {
		result.note(filepath.Base(path) + " 超过 20MB，已跳过")
		result.addCounts(0, 1, 0)
		return
	}
	body, err := os.ReadFile(path)
	if err != nil {
		result.note(filepath.Base(path) + " 读不了，已跳过")
		result.addCounts(0, 1, 0)
		return
	}
	contentType, raw, err := mbotKnowledgeForm("image", []mbotKnowledgeBlob{{Name: filepath.Base(path), Body: body}}, map[string]string{
		"title": strings.TrimSuffix(filepath.Base(path), ext),
	})
	if err != nil {
		result.note(filepath.Base(path) + " 没能装进上传")
		result.addCounts(0, 0, 1)
		return
	}
	var saved struct {
		Imported  int      `json:"imported"`
		SourceIDs []string `json:"source_ids"`
	}
	if err := a.mbotKnowledgeCall(ctx, http.MethodPost, "/api/v1/knowledge/cloud/import/image", mbotKnowledgeKey("image", path, fmt.Sprint(info.Size()), info.ModTime().UTC().Format(time.RFC3339Nano)), contentType, raw, &saved, 3*time.Minute); err != nil {
		result.note(filepath.Base(path) + "：" + err.Error())
		result.addCounts(0, 0, 1)
		return
	}
	if saved.Imported > 0 || len(saved.SourceIDs) > 0 {
		n := saved.Imported
		if n == 0 {
			n = len(saved.SourceIDs)
		}
		result.addCounts(n, 0, 0)
		return
	}
	result.addCounts(0, 1, 0)
}

func (a *App) mbotKnowledgeWaitJob(ctx context.Context, jobID string) (knowledge.DirectoryImportResult, error) {
	deadline := time.Now().Add(5 * time.Minute)
	path := "/api/v1/knowledge/cloud/import/jobs/" + url.PathEscape(jobID)
	for {
		var job struct {
			Status string          `json:"status"`
			Error  string          `json:"error"`
			Result json.RawMessage `json:"result"`
		}
		if err := a.mbotKnowledgeCall(ctx, http.MethodGet, path, "", "", nil, &job, 30*time.Second); err != nil {
			return knowledge.DirectoryImportResult{}, err
		}
		switch strings.ToLower(strings.TrimSpace(string(job.Status))) {
		case "succeeded":
			var result knowledge.DirectoryImportResult
			if len(job.Result) > 0 {
				_ = json.Unmarshal(job.Result, &result)
			}
			return result, nil
		case "failed", "canceled", "cancelled":
			if strings.TrimSpace(job.Error) == "" {
				job.Error = "导入没有完成"
			}
			return knowledge.DirectoryImportResult{}, errors.New(job.Error)
		}
		if time.Now().After(deadline) {
			return knowledge.DirectoryImportResult{}, mbotKnowledgePending{JobID: jobID}
		}
		timer := time.NewTimer(2 * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return knowledge.DirectoryImportResult{}, mbotKnowledgePending{JobID: jobID}
		case <-timer.C:
		}
	}
}

func (a *App) mbotKnowledgeCall(ctx context.Context, method, path, idempotency, contentType string, body []byte, dest any, timeout time.Duration) error {
	if a == nil {
		return errors.New("应用还没准备好")
	}
	hub, viewer, err := a.fileCompanionHubLogin()
	if err != nil {
		return err
	}
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(hub, "/")+path, reader)
	if err != nil {
		return err
	}
	fileCompanionShareAuthorize(req, viewer, "")
	req.Header.Set("X-Machine-Id", a.knowledgeMachineID())
	if idempotency != "" {
		req.Header.Set("Idempotency-Key", idempotency)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	resp, err := fileCompanionDirectClient(timeout).Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("暂时无法连接云端")
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, knowledgeCloudSyncBodyLimit))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if resp.StatusCode == http.StatusPreconditionFailed {
			return errKnowledgeCloudNotProvisioned
		}
		var parsed struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(respBody, &parsed)
		if strings.TrimSpace(parsed.Message) != "" {
			return errors.New(parsed.Message)
		}
		return fmt.Errorf("云端知识库返回 %d", resp.StatusCode)
	}
	if dest == nil || len(respBody) == 0 {
		return nil
	}
	return json.Unmarshal(respBody, dest)
}

func mbotKnowledgeForm(field string, files []mbotKnowledgeBlob, fields map[string]string) (string, []byte, error) {
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	for key, value := range fields {
		if strings.TrimSpace(value) == "" {
			continue
		}
		if err := writer.WriteField(key, value); err != nil {
			return "", nil, err
		}
	}
	for _, file := range files {
		part, err := writer.CreateFormFile(field, file.Name)
		if err != nil {
			return "", nil, err
		}
		if _, err := part.Write(file.Body); err != nil {
			return "", nil, err
		}
	}
	if err := writer.Close(); err != nil {
		return "", nil, err
	}
	return writer.FormDataContentType(), buf.Bytes(), nil
}

func collectMBotKnowledgeTree(root string) (docs, images, notes []string, err error) {
	root = filepath.Clean(strings.TrimSpace(root))
	info, statErr := os.Stat(root)
	if statErr != nil || !info.IsDir() {
		return nil, nil, nil, errors.New("请选择一个文件夹")
	}
	docExt := mbotKnowledgeExtSet(knowledge.DefaultIncludeExts)
	imgExt := mbotKnowledgeExtSet(knowledge.ImageIncludeExts)
	total := 0
	stopped := false
	walkErr := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if stopped {
			return filepath.SkipAll
		}
		if walkErr != nil {
			notes = append(notes, filepath.Base(path)+" 读不了，已跳过")
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		name := entry.Name()
		if path != root && mbotKnowledgeSkipEntry(name, entry.IsDir()) {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(name))
		isDoc := docExt[ext]
		isImg := imgExt[ext]
		if !isDoc && !isImg {
			return nil
		}
		if total >= mbotKnowledgeMaxFiles {
			notes = append(notes, "一次最多导入 2000 个文件，其余留待下次")
			stopped = true
			return filepath.SkipAll
		}
		fileInfo, infoErr := entry.Info()
		if infoErr != nil {
			notes = append(notes, name+" 读不了，已跳过")
			return nil
		}
		if fileInfo.Size() == 0 {
			notes = append(notes, name+" 是空文件，已跳过")
			return nil
		}
		if fileInfo.Size() > mbotKnowledgeMaxFileBytes {
			notes = append(notes, name+" 超过 50MB，已跳过")
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil || !mbotKnowledgeRelSafe(rel) {
			notes = append(notes, name+" 路径不安全，已跳过")
			return nil
		}
		total++
		if isImg {
			images = append(images, rel)
		} else {
			docs = append(docs, rel)
		}
		return nil
	})
	return docs, images, notes, walkErr
}

func classifyMBotKnowledgePaths(paths []string) (docs, images, notes []string) {
	docExt := mbotKnowledgeExtSet(knowledge.DefaultIncludeExts)
	imgExt := mbotKnowledgeExtSet(knowledge.ImageIncludeExts)
	seen := map[string]bool{}
	for _, path := range paths {
		path = filepath.Clean(path)
		key := strings.ToLower(path)
		if seen[key] {
			continue
		}
		seen[key] = true
		ext := strings.ToLower(filepath.Ext(path))
		if !docExt[ext] && !imgExt[ext] {
			notes = append(notes, filepath.Base(path)+" 这种格式不能导入")
			continue
		}
		info, err := os.Stat(path)
		if err != nil || info.IsDir() {
			notes = append(notes, filepath.Base(path)+" 读不了，已跳过")
			continue
		}
		if info.Size() == 0 {
			notes = append(notes, filepath.Base(path)+" 是空文件，已跳过")
			continue
		}
		if info.Size() > mbotKnowledgeMaxFileBytes {
			notes = append(notes, filepath.Base(path)+" 超过 50MB，已跳过")
			continue
		}
		if imgExt[ext] {
			images = append(images, path)
		} else {
			docs = append(docs, path)
		}
	}
	return docs, images, notes
}

func batchMBotKnowledge(root string, rels []string) [][]string {
	return batchBySize(rels, func(rel string) int64 {
		info, err := os.Stat(filepath.Join(root, rel))
		if err != nil {
			return 0
		}
		return info.Size()
	})
}

func batchAbsoluteMBotKnowledge(paths []string) [][]string {
	return batchBySize(paths, func(path string) int64 {
		info, err := os.Stat(path)
		if err != nil {
			return 0
		}
		return info.Size()
	})
}

func batchBySize(items []string, sizeOf func(string) int64) [][]string {
	var batches [][]string
	var current []string
	var size int64
	flush := func() {
		if len(current) == 0 {
			return
		}
		batches = append(batches, current)
		current = nil
		size = 0
	}
	for _, item := range items {
		n := sizeOf(item)
		if len(current) > 0 && (len(current) >= mbotKnowledgeBatchFiles || size+n > mbotKnowledgeBatchBytes) {
			flush()
		}
		current = append(current, item)
		size += n
	}
	flush()
	return batches
}

func zipMBotKnowledge(root string, rels []string) ([]byte, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	writer := zip.NewWriter(&buf)
	for _, rel := range rels {
		if !mbotKnowledgeRelSafe(rel) {
			_ = writer.Close()
			return nil, errors.New("拒绝超出所选文件夹的路径")
		}
		full := filepath.Join(absRoot, rel)
		absFull, err := filepath.Abs(full)
		if err != nil {
			_ = writer.Close()
			return nil, err
		}
		check, err := filepath.Rel(absRoot, absFull)
		if err != nil || !mbotKnowledgeRelSafe(check) {
			_ = writer.Close()
			return nil, errors.New("拒绝超出所选文件夹的路径")
		}
		file, err := os.Open(absFull)
		if err != nil {
			_ = writer.Close()
			return nil, err
		}
		part, err := writer.Create(filepath.ToSlash(rel))
		if err != nil {
			file.Close()
			_ = writer.Close()
			return nil, err
		}
		_, copyErr := io.Copy(part, file)
		file.Close()
		if copyErr != nil {
			_ = writer.Close()
			return nil, copyErr
		}
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func mbotKnowledgeSkipEntry(name string, isDir bool) bool {
	if name == "" || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "~$") {
		return true
	}
	lower := strings.ToLower(name)
	if strings.HasSuffix(lower, ".tmp") || strings.HasSuffix(lower, ".temp") || strings.HasSuffix(lower, ".bak") {
		return true
	}
	if !isDir {
		return false
	}
	switch lower {
	case "node_modules", "vendor", "dist", "__pycache__", "target":
		return true
	default:
		return false
	}
}

func mbotKnowledgeRelSafe(rel string) bool {
	rel = filepath.Clean(rel)
	if rel == "" || rel == "." || filepath.IsAbs(rel) {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func mbotKnowledgeExtSet(exts []string) map[string]bool {
	out := make(map[string]bool, len(exts))
	for _, ext := range exts {
		ext = strings.ToLower(strings.TrimSpace(ext))
		if ext == "" {
			continue
		}
		if !strings.HasPrefix(ext, ".") {
			ext = "." + ext
		}
		out[ext] = true
	}
	return out
}

func mbotKnowledgeImageExt(ext string) bool {
	return mbotKnowledgeExtSet(knowledge.ImageIncludeExts)[strings.ToLower(ext)]
}

func mbotKnowledgeKey(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\n")))
	return "mbotk_" + hex.EncodeToString(sum[:16])
}

// mbotKnowledgeFileKey changes when a file's bytes change, so a second
// import of an edited document is a new upload instead of a replay of the
// previous job.
func mbotKnowledgeFileKey(kind, root string, paths []string) string {
	parts := make([]string, 0, len(paths)*3+2)
	parts = append(parts, kind, root)
	for _, path := range paths {
		full := path
		if root != "" {
			full = filepath.Join(root, path)
		}
		info, err := os.Stat(full)
		if err != nil {
			parts = append(parts, path)
			continue
		}
		parts = append(parts, path, fmt.Sprint(info.Size()), info.ModTime().UTC().Format(time.RFC3339Nano))
	}
	return mbotKnowledgeKey(parts...)
}

func mbotKnowledgeTextTitle(text string) string {
	line := text
	if i := strings.IndexAny(text, "\r\n"); i >= 0 {
		line = text[:i]
	}
	line = strings.TrimSpace(line)
	runes := []rune(line)
	if len(runes) > 40 {
		line = string(runes[:40])
	}
	if line == "" {
		return "文本"
	}
	return line
}

func uniqueMBotKnowledgeName(name string, seen map[string]int) string {
	key := strings.ToLower(name)
	seen[key]++
	if seen[key] == 1 {
		return name
	}
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	return fmt.Sprintf("%s-%d%s", stem, seen[key], ext)
}

func compactPaths(paths []string) []string {
	out := make([]string, 0, len(paths))
	for _, path := range paths {
		path = strings.TrimSpace(path)
		if path != "" {
			out = append(out, path)
		}
	}
	return out
}
