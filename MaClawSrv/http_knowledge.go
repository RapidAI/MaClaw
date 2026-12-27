package main

import (
	"bytes"
	"context"
	"database/sql"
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
	"strconv"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/archiveutil"
	"github.com/RapidAI/CodeClaw/corelib/embedding"
	"github.com/RapidAI/CodeClaw/corelib/knowledge"
	"github.com/RapidAI/CodeClaw/corelib/remote"
)

// maxReadableKnowledgeSourcesPerScope caps one scope of the readable
// source list. A scope that reaches the cap may hold more rows than were
// shown, and the list says so instead of letting a caller read a missing
// row as a deleted note.
var maxReadableKnowledgeSourcesPerScope = 5000

const maxKnowledgeArchiveFiles = 2000
const maxKnowledgeUploadFiles = 20
const maxKnowledgePackageJSONBodyBytes int64 = 50 << 20

// knowledgeShareClient is a shared HTTP client for Hub knowledge share operations.
// Uses TLS-skip transport because Hub servers commonly use self-signed certificates.
var knowledgeShareClient = remote.NewHubHTTPClient()

// resolveKnowledgeMaxFileSize parses the file size limit from env at startup.
func resolveKnowledgeMaxFileSize() int64 {
	if v := strings.TrimSpace(os.Getenv("MACLAW_KNOWLEDGE_MAX_FILE_SIZE")); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			return n
		}
	}
	return knowledge.DefaultMaxUploadBytes
}

// knowledgeMaxUploadSize is resolved once at init time.
var knowledgeMaxUploadSize = resolveKnowledgeMaxFileSize()

func (s *HTTPServer) requireKnowledge(w http.ResponseWriter) bool {
	if s.knowledgeMgr == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "knowledge base is not available"})
		return false
	}
	return true
}

// knowledgeOfficeReadConfigForPrincipal snapshots the authenticated user's
// trusted OfficeRead rollout policy before an asynchronous import starts.
// Knowledge import payloads intentionally cannot carry this setting: doing so
// would let a model or API caller alter rich Markdown/image ingestion policy.
func (s *HTTPServer) knowledgeOfficeReadConfigForPrincipal(ctx context.Context, p agentservice.Principal) (*agent.OfficeReadConfig, error) {
	config := agent.OfficeReadConfig{}
	if s == nil || s.svc == nil {
		return &config, nil
	}
	userConfig, err := s.svc.GetUserConfig(ctx, p)
	if err != nil {
		if errors.Is(err, agentservice.ErrUserConfigNotFound) || errors.Is(err, agentservice.ErrUserNotFound) {
			return &config, nil
		}
		return nil, err
	}
	config = agent.CloneOfficeReadConfig(agent.OfficeReadConfig{
		Engine:       userConfig.AppConfig.OfficeReadEngine,
		Formats:      userConfig.AppConfig.OfficeReadFormats,
		Fallback:     userConfig.AppConfig.OfficeReadFallback,
		EmitMarkdown: userConfig.AppConfig.OfficeReadEmitMarkdown,
	})
	return &config, nil
}

// --- Import endpoints ---

func (s *HTTPServer) handleKnowledgeImportFile(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	if !s.requireKnowledge(w) {
		return
	}
	maxSize := knowledgeMaxUploadSize
	r.Body = http.MaxBytesReader(w, r.Body, knowledgeMultipartRequestLimit(maxSize))

	if err := r.ParseMultipartForm(maxSize); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "file too large or invalid multipart form"})
		return
	}
	tmpDir := filepath.Join(s.svc.DataRoot(), "knowledge", "tmp")
	uploads, err := saveKnowledgeMultipartFiles(r, tmpDir, "import-*", maxSize, maxKnowledgeUploadFiles)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return
	}

	title := strings.TrimSpace(r.FormValue("title"))
	labels := strings.TrimSpace(r.FormValue("labels"))
	topicHint := strings.TrimSpace(r.FormValue("topic_hint"))
	officeReadConfig, err := s.knowledgeOfficeReadConfigForPrincipal(r.Context(), p)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load knowledge import policy"})
		return
	}

	uploadDigest, err := knowledgeUploadDigest(uploads)
	if err != nil {
		removeUploadedKnowledgeFiles(uploads)
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "failed to stage uploaded files"})
		return
	}
	job, admissionErr := s.admitUserJob(r, p, "knowledge_import_file", agentruntime.JobRecoveryPolicyReconcile, agentruntime.JobRetryPolicy{}, map[string]any{"upload_digest": uploadDigest, "filenames": uploadedKnowledgeFileNames(uploads), "title": title, "topic_hint": topicHint, "labels": labels}, func(ctx context.Context) (any, error) {
		return executeRecordedJobEffect(ctx, "knowledge.import.file", map[string]any{"operation": "import_file", "filenames": uploadedKnowledgeFileNames(uploads)}, true, func(ctx context.Context) (any, string, error) {
			store := s.knowledgeMgr.Store()
			importReq := knowledge.DirectoryImportRequest{OwnerID: p.UserID, TenantID: p.TenantID, TopicHint: topicHint, Labels: splitLabels(labels), OfficeReadConfig: officeReadConfig}
			result, err := importKnowledgeUploadedFiles(ctx, store, uploads, tmpDir, maxSize, importReq)
			if err != nil {
				return nil, knowledgeEffectResourceID(result), err
			}
			// Apply user-provided title to the imported source if available.
			if title != "" && len(result.Items) > 0 {
				for _, item := range result.Items {
					if item.SourceID != "" {
						_, _ = store.UpdateSourceMetadata(ctx, knowledge.SourceUpdateRequest{ID: item.SourceID, Title: title})
						break
					}
				}
			}
			resourceID := knowledgeEffectResourceID(result)
			return sanitizeKnowledgeDirectoryImportResultForAPI(s.svc.DataRoot(), result), resourceID, nil
		})
	})
	if admissionErr != nil {
		removeUploadedKnowledgeFiles(uploads)
		writeAsyncJobAdmissionError(w, admissionErr)
		return
	}
	if job.IdempotentReplay || (job.Status == asyncJobStatusFailed && job.ErrorCode == agentruntime.JobErrorCodePersistenceFailed) {
		// The canonical worker already owns the original upload paths. A replay
		// request still had to parse and stage its multipart body, but must not
		// leak those temporary files when it does not start another worker.
		removeUploadedKnowledgeFiles(uploads)
	}

	writeJSON(w, http.StatusAccepted, map[string]interface{}{
		"job_id":             job.ID,
		"filename":           uploads[0].Name,
		"filenames":          uploadedKnowledgeFileNames(uploads),
		"file_count":         len(uploads),
		"status":             string(job.Status),
		"idempotent_replay":  job.IdempotentReplay,
		"idempotency_digest": job.IdempotencyDigest,
		"request_digest":     job.RequestDigest,
	})
}

func isKnowledgeArchivePath(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return ext == ".zip" || ext == ".rar"
}

func archiveExtractLimit(uploadLimit int64) int64 {
	limit := uploadLimit * 10
	if limit <= 0 || limit > 500<<20 {
		return 500 << 20
	}
	return limit
}

func knowledgeMultipartRequestLimit(fileLimit int64) int64 {
	return knowledgeMultipartRequestLimitForFiles(fileLimit, maxKnowledgeUploadFiles)
}

func knowledgeMultipartRequestLimitForFiles(fileLimit int64, fileCount int) int64 {
	if fileLimit <= 0 {
		fileLimit = knowledge.DefaultMaxUploadBytes
	}
	if fileCount <= 0 {
		fileCount = 1
	}
	return fileLimit*int64(fileCount) + int64(fileCount*4096)
}

func extractKnowledgeArchive(ctx context.Context, archivePath, uploadName, parentDir string, maxBytes int64) (string, []string, error) {
	extractDir, err := os.MkdirTemp(parentDir, "knowledge-archive-*")
	if err != nil {
		return "", nil, err
	}
	if err := ctx.Err(); err != nil {
		_ = os.RemoveAll(extractDir)
		return "", nil, err
	}
	result := archiveutil.ExtractToDirectory(archivePath, extractDir, archiveutil.Limits{
		MaxInputBytes: maxBytes,
		MaxFiles:      maxKnowledgeArchiveFiles,
		MaxFileBytes:  maxBytes,
		MaxTotalBytes: maxBytes,
	})
	if !result.OK {
		_ = os.RemoveAll(extractDir)
		return "", nil, fmt.Errorf("extract knowledge archive (%s): %s", result.Code, result.Message)
	}
	paths, err := knowledgeArchiveFiles(ctx, extractDir)
	if err != nil {
		_ = os.RemoveAll(extractDir)
		return "", nil, err
	}
	if len(paths) == 0 {
		_ = os.RemoveAll(extractDir)
		return "", nil, fmt.Errorf("archive has no importable files")
	}
	return extractDir, paths, nil
}

func knowledgeArchiveFiles(ctx context.Context, root string) ([]string, error) {
	paths := make([]string, 0)
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if path == root || entry.IsDir() {
			return nil
		}
		paths = append(paths, path)
		return nil
	})
	return paths, err
}

func (s *HTTPServer) handleKnowledgeImportURL(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	if !s.requireKnowledge(w) {
		return
	}
	var req struct {
		URL       string `json:"url"`
		Title     string `json:"title"`
		TopicHint string `json:"topic_hint"`
		Labels    string `json:"labels"`
	}
	if err := readJSONBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return
	}
	if strings.TrimSpace(req.URL) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "url is required"})
		return
	}

	store := s.knowledgeMgr.Store()
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	source, err := store.SaveURL(ctx, knowledge.URLSaveRequest{
		URL:       req.URL,
		OwnerID:   p.UserID,
		TenantID:  p.TenantID,
		TopicHint: req.TopicHint,
		Labels:    splitLabels(req.Labels),
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), fmt.Sprintf("failed to save URL: %v", err))})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]interface{}{
		"source_id": source.ID,
		"title":     source.Title,
		"kind":      string(source.Kind),
		"status":    string(source.Status),
	})
}

func (s *HTTPServer) handleKnowledgeImportURLs(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	if !s.requireKnowledge(w) {
		return
	}
	var req struct {
		URLs           []string `json:"urls"`
		Text           string   `json:"text"`
		MaxDepth       int      `json:"max_depth"`
		SameDomainOnly *bool    `json:"same_domain_only"`
		TopicHint      string   `json:"topic_hint"`
		Labels         string   `json:"labels"`
	}
	if err := readJSONBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return
	}
	urls := normalizeKnowledgeImportURLs(append(req.URLs, req.Text))
	if len(urls) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "urls are required"})
		return
	}
	if req.MaxDepth < 0 || req.MaxDepth > 5 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "max_depth must be between 0 and 5"})
		return
	}
	sameDomainOnly := true
	if req.SameDomainOnly != nil {
		sameDomainOnly = *req.SameDomainOnly
	}

	job, admissionErr := s.admitUserJob(r, p, "knowledge_import_urls", agentruntime.JobRecoveryPolicyReconcile, agentruntime.JobRetryPolicy{}, map[string]any{"urls": urls, "max_depth": req.MaxDepth, "same_domain_only": sameDomainOnly, "topic_hint": req.TopicHint, "labels": req.Labels}, func(ctx context.Context) (any, error) {
		return executeRecordedJobEffect(ctx, "knowledge.import.urls", map[string]any{"operation": "import_urls", "url_count": len(urls), "max_depth": req.MaxDepth}, true, func(ctx context.Context) (any, string, error) {
			store := s.knowledgeMgr.Store()
			labels := splitLabels(req.Labels)
			if req.MaxDepth == 0 {
				result := store.SaveURLs(ctx, knowledge.URLBatchSaveRequest{URLs: urls, OwnerID: p.UserID, TenantID: p.TenantID, TopicHint: req.TopicHint, Labels: labels})
				return sanitizeKnowledgeJobResult(s.svc.DataRoot(), result), knowledgeEffectResourceID(result), nil
			}
			results := make([]knowledge.DeepCrawlResult, 0, len(urls))
			for _, rawURL := range urls {
				engine := knowledge.NewDeepCrawlEngine(store, nil)
				result, err := engine.StartCrawl(ctx, knowledge.DeepCrawlRequest{SeedURL: rawURL, MaxDepth: req.MaxDepth, SameDomainOnly: sameDomainOnly, OwnerID: p.UserID, TenantID: p.TenantID, TopicHint: req.TopicHint, Labels: labels})
				if err != nil {
					if ctx.Err() != nil {
						return nil, knowledgeEffectResourceID(results), err
					}
					results = append(results, knowledge.DeepCrawlResult{Status: "failed", Failed: 1, Items: []knowledge.DeepCrawlItem{{URL: rawURL, Status: "failed", Error: err.Error()}}})
					continue
				}
				results = append(results, result)
			}
			result := map[string]any{"results": results}
			return sanitizeKnowledgeJobResult(s.svc.DataRoot(), result), knowledgeEffectResourceID(result), nil
		})
	})
	if admissionErr != nil {
		writeAsyncJobAdmissionError(w, admissionErr)
		return
	}

	writeJSON(w, http.StatusAccepted, map[string]interface{}{
		"job_id":             job.ID,
		"status":             string(job.Status),
		"url_count":          len(urls),
		"max_depth":          req.MaxDepth,
		"idempotent_replay":  job.IdempotentReplay,
		"idempotency_digest": job.IdempotencyDigest,
		"request_digest":     job.RequestDigest,
	})
}

func (s *HTTPServer) handleKnowledgeImportText(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	if !s.requireKnowledge(w) {
		return
	}
	var req struct {
		Text      string `json:"text"`
		Title     string `json:"title"`
		TopicHint string `json:"topic_hint"`
		Labels    string `json:"labels"`
		Kind      string `json:"kind"`
	}
	if err := readJSONBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return
	}
	if strings.TrimSpace(req.Text) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "text is required"})
		return
	}

	store := s.knowledgeMgr.Store()
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	source, err := store.SaveText(ctx, knowledge.TextSaveRequest{
		Text:      req.Text,
		Title:     req.Title,
		Kind:      req.Kind,
		OwnerID:   p.UserID,
		TenantID:  p.TenantID,
		TopicHint: req.TopicHint,
		Labels:    splitLabels(req.Labels),
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), fmt.Sprintf("failed to save text: %v", err))})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]interface{}{
		"status":    "completed",
		"source_id": source.ID,
		"title":     source.Title,
		"kind":      string(source.Kind),
	})
}

type uploadedKnowledgeFile struct {
	Name string
	Path string
}

func saveKnowledgeMultipartFiles(r *http.Request, tmpDir, patternPrefix string, maxFileSize int64, maxFiles int) ([]uploadedKnowledgeFile, error) {
	if r.MultipartForm == nil || len(r.MultipartForm.File["file"]) == 0 {
		return nil, fmt.Errorf("file field is required")
	}
	if maxFiles <= 0 {
		maxFiles = maxKnowledgeUploadFiles
	}
	if len(r.MultipartForm.File["file"]) > maxFiles {
		return nil, fmt.Errorf("too many files: maximum is %d", maxFiles)
	}
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		return nil, fmt.Errorf("failed to create temp directory")
	}
	uploads := make([]uploadedKnowledgeFile, 0, len(r.MultipartForm.File["file"]))
	for _, header := range r.MultipartForm.File["file"] {
		upload, err := saveKnowledgeMultipartFile(tmpDir, patternPrefix, header, maxFileSize)
		if err != nil {
			removeUploadedKnowledgeFiles(uploads)
			return nil, err
		}
		uploads = append(uploads, upload)
	}
	return uploads, nil
}

func saveKnowledgeMultipartFile(tmpDir, patternPrefix string, header *multipart.FileHeader, maxFileSize int64) (uploadedKnowledgeFile, error) {
	if header == nil {
		return uploadedKnowledgeFile{}, fmt.Errorf("file field is required")
	}
	if maxFileSize <= 0 {
		maxFileSize = knowledge.DefaultMaxUploadBytes
	}
	if header.Size > maxFileSize {
		return uploadedKnowledgeFile{}, fmt.Errorf("file too large: maximum is %d bytes", maxFileSize)
	}
	file, err := header.Open()
	if err != nil {
		return uploadedKnowledgeFile{}, fmt.Errorf("file field is required")
	}
	defer file.Close()
	uploadName := filepath.Base(header.Filename)
	if uploadName == "." || uploadName == string(filepath.Separator) || strings.TrimSpace(uploadName) == "" {
		uploadName = "upload"
	}
	tmpFile, err := os.CreateTemp(tmpDir, patternPrefix+"-"+uploadName)
	if err != nil {
		return uploadedKnowledgeFile{}, fmt.Errorf("failed to create temp file")
	}
	tmpPath := tmpFile.Name()
	limited := &io.LimitedReader{R: file, N: maxFileSize + 1}
	written, err := io.Copy(tmpFile, limited)
	if err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return uploadedKnowledgeFile{}, fmt.Errorf("failed to save uploaded file")
	}
	if written > maxFileSize {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return uploadedKnowledgeFile{}, fmt.Errorf("file too large: maximum is %d bytes", maxFileSize)
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return uploadedKnowledgeFile{}, fmt.Errorf("failed to save uploaded file")
	}
	return uploadedKnowledgeFile{Name: uploadName, Path: tmpPath}, nil
}

func importKnowledgeUploadedFiles(ctx context.Context, store *knowledge.SQLiteStore, uploads []uploadedKnowledgeFile, tmpDir string, maxSize int64, baseReq knowledge.DirectoryImportRequest) (knowledge.DirectoryImportResult, error) {
	merged := knowledge.DirectoryImportResult{Status: "completed"}
	for _, upload := range uploads {
		defer os.Remove(upload.Path)
		importReq := baseReq
		importReq.RootPath = filepath.Dir(upload.Path)
		importReq.Recursive = false
		var result knowledge.DirectoryImportResult
		var err error
		if isKnowledgeArchivePath(upload.Name) {
			extractDir, extracted, err := extractKnowledgeArchive(ctx, upload.Path, upload.Name, tmpDir, archiveExtractLimit(maxSize))
			if err != nil {
				return merged, err
			}
			defer os.RemoveAll(extractDir)
			importReq.RootPath = extractDir
			importReq.Recursive = true
			result, err = store.ImportFiles(ctx, importReq, extracted)
		} else {
			result, err = store.ImportFiles(ctx, importReq, []string{upload.Path})
		}
		if err != nil {
			return merged, err
		}
		merged = mergeKnowledgeDirectoryImportResults(merged, result)
	}
	return merged, nil
}

func mergeKnowledgeDirectoryImportResults(a, b knowledge.DirectoryImportResult) knowledge.DirectoryImportResult {
	if a.RootPath == "" {
		a.RootPath = b.RootPath
	}
	if a.BatchID == "" && len(a.Items) == 0 {
		a.BatchID = b.BatchID
	} else if b.BatchID != "" && a.BatchID != b.BatchID {
		a.BatchID = ""
	}
	if b.Status != "" && b.Status != "completed" {
		a.Status = b.Status
	}
	a.TotalFiles += b.TotalFiles
	a.QueuedFiles += b.QueuedFiles
	a.DuplicateFiles += b.DuplicateFiles
	a.SkippedFiles += b.SkippedFiles
	a.ImportedFiles += b.ImportedFiles
	a.FailedFiles += b.FailedFiles
	a.ProcessedFiles += b.ProcessedFiles
	a.EstimatedBytes += b.EstimatedBytes
	a.Warnings = append(a.Warnings, b.Warnings...)
	a.Items = append(a.Items, b.Items...)
	if b.CurrentFile != "" {
		a.CurrentFile = b.CurrentFile
	}
	if b.CurrentStep != "" {
		a.CurrentStep = b.CurrentStep
		a.StepProgress = b.StepProgress
		a.TotalSteps = b.TotalSteps
		a.CurrentStepNum = b.CurrentStepNum
	}
	return a
}

func uploadedKnowledgeFileNames(uploads []uploadedKnowledgeFile) []string {
	names := make([]string, 0, len(uploads))
	for _, upload := range uploads {
		names = append(names, upload.Name)
	}
	return names
}

func removeUploadedKnowledgeFiles(uploads []uploadedKnowledgeFile) {
	for _, upload := range uploads {
		_ = os.Remove(upload.Path)
	}
}

// resolveKnowledgeImportDirectoryPath validates a caller-supplied directory
// for knowledge import. A direct loopback operator may import arbitrary local
// directories (except the server's own state/log directories), while remote
// callers are confined to MACLAW_KNOWLEDGE_IMPORT_ROOTS. Symlinks are resolved
// before the containment check so a link inside an allowed root cannot escape.
func (s *HTTPServer) resolveKnowledgeImportDirectoryPath(r *http.Request, raw string) (string, int, string) {
	abs, err := filepath.Abs(strings.TrimSpace(raw))
	if err != nil {
		return "", http.StatusBadRequest, "invalid directory path"
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", http.StatusBadRequest, "directory does not exist"
	}
	if !info.IsDir() {
		return "", http.StatusBadRequest, "path is not a directory"
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", http.StatusBadRequest, "directory does not exist"
	}
	dataRoot := strings.TrimSpace(s.svc.DataRoot())
	if dataRoot != "" {
		rootResolved, rootErr := filepath.EvalSymlinks(dataRoot)
		if rootErr != nil {
			rootResolved = filepath.Clean(dataRoot)
		}
		if rel, relErr := filepath.Rel(rootResolved, resolved); relErr == nil && !filepath.IsAbs(rel) && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			// The server's own data directory holds admin state, logs,
			// databases and other tenants' content; never import from it.
			return "", http.StatusForbidden, "directory is not available for knowledge import"
		}
	}
	if adminSetupRequestIsLocal(r) {
		return resolved, 0, ""
	}
	rawRoots := strings.TrimSpace(os.Getenv("MACLAW_KNOWLEDGE_IMPORT_ROOTS"))
	if rawRoots == "" {
		return "", http.StatusForbidden, "remote knowledge directory import is disabled; configure MACLAW_KNOWLEDGE_IMPORT_ROOTS or import from the local machine"
	}
	for _, entry := range filepath.SplitList(rawRoots) {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		root, err := filepath.Abs(entry)
		if err != nil {
			continue
		}
		if resolvedRoot, err := filepath.EvalSymlinks(root); err == nil {
			root = resolvedRoot
		}
		rel, err := filepath.Rel(root, resolved)
		if err != nil || filepath.IsAbs(rel) {
			continue
		}
		if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		return resolved, 0, ""
	}
	return "", http.StatusForbidden, "directory is outside the allowed knowledge import roots"
}

func (s *HTTPServer) handleKnowledgeImportDirectory(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	if !s.requireKnowledge(w) {
		return
	}
	var req struct {
		Path      string `json:"path"`
		TopicHint string `json:"topic_hint"`
		Labels    string `json:"labels"`
	}
	if err := readJSONBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return
	}
	if strings.TrimSpace(req.Path) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "path is required"})
		return
	}
	importPath, status, reason := s.resolveKnowledgeImportDirectoryPath(r, req.Path)
	if status != 0 {
		writeJSON(w, status, map[string]string{"error": reason})
		return
	}
	officeReadConfig, err := s.knowledgeOfficeReadConfigForPrincipal(r.Context(), p)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load knowledge import policy"})
		return
	}

	job, admissionErr := s.admitUserJob(r, p, "knowledge_import_directory", agentruntime.JobRecoveryPolicyReconcile, agentruntime.JobRetryPolicy{}, map[string]any{"path": importPath, "topic_hint": req.TopicHint, "labels": req.Labels}, func(ctx context.Context) (any, error) {
		return executeRecordedJobEffect(ctx, "knowledge.import.directory", map[string]any{"operation": "import_directory", "path_digest": shortSkillArchiveDigest(importPath)}, true, func(ctx context.Context) (any, string, error) {
			store := s.knowledgeMgr.Store()
			result, err := store.ImportDirectory(ctx, knowledge.DirectoryImportRequest{RootPath: importPath, OwnerID: p.UserID, TenantID: p.TenantID, TopicHint: req.TopicHint, Labels: splitLabels(req.Labels), Recursive: true, OfficeReadConfig: officeReadConfig})
			return sanitizeKnowledgeDirectoryImportResultForAPI(s.svc.DataRoot(), result), knowledgeEffectResourceID(result), err
		})
	})
	if admissionErr != nil {
		writeAsyncJobAdmissionError(w, admissionErr)
		return
	}

	writeJSON(w, http.StatusAccepted, map[string]interface{}{
		"job_id":             job.ID,
		"path":               redactSupportBundleValue(s.svc.DataRoot(), req.Path),
		"status":             string(job.Status),
		"idempotent_replay":  job.IdempotentReplay,
		"idempotency_digest": job.IdempotencyDigest,
		"request_digest":     job.RequestDigest,
	})
}

type knowledgeExportRequest struct {
	Title           string   `json:"title"`
	Description     string   `json:"description"`
	SourceIDs       []string `json:"source_ids"`
	IncludeDisabled bool     `json:"include_disabled"`
}

type knowledgePackageManifest struct {
	Format      string `json:"format"`
	Version     int    `json:"version"`
	PackageID   string `json:"package_id"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description"`
	CreatedAt   string `json:"created_at"`
	TenantID    string `json:"tenant_id,omitempty"`
	OwnerID     string `json:"owner_id,omitempty"`
	SourceCount int    `json:"source_count"`
	Editable    bool   `json:"editable"`
	Notes       string `json:"notes,omitempty"`
}

type knowledgePackageSource struct {
	ID           string   `json:"id,omitempty"`
	Kind         string   `json:"kind,omitempty"`
	URI          string   `json:"uri,omitempty"`
	CanonicalURI string   `json:"canonical_uri,omitempty"`
	Title        string   `json:"title,omitempty"`
	Author       string   `json:"author,omitempty"`
	SiteName     string   `json:"site_name,omitempty"`
	TopicHint    string   `json:"topic_hint,omitempty"`
	Labels       []string `json:"labels,omitempty"`
	Status       string   `json:"status,omitempty"`
	RelativePath string   `json:"relative_path,omitempty"`
	BatchID      string   `json:"batch_id,omitempty"`
	ContentHash  string   `json:"content_hash,omitempty"`
	NodeCount    int      `json:"node_count,omitempty"`
	CardCount    int      `json:"card_count,omitempty"`
	FactCount    int      `json:"fact_count,omitempty"`
	CreatedAt    string   `json:"created_at,omitempty"`
	UpdatedAt    string   `json:"updated_at,omitempty"`
	// MachineID is the computer the note was written on. The cloud library
	// holds notes from every computer of the person, and a note has to say
	// which one it came from.
	MachineID        string `json:"machine_id,omitempty"`
	Content          string `json:"content,omitempty"`
	ContentTruncated bool   `json:"content_truncated,omitempty"`
}

type knowledgePackage struct {
	Manifest knowledgePackageManifest `json:"manifest"`
	Sources  []knowledgePackageSource `json:"sources"`
}

func (s *HTTPServer) handleKnowledgeExport(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	if !s.requireKnowledge(w) {
		return
	}
	var req knowledgeExportRequest
	if err := readJSONBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return
	}
	description := strings.TrimSpace(req.Description)
	if description == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "description is required"})
		return
	}
	// Increased from 15s to 60s: buildKnowledgeExportPackageWithStore now reads document
	// nodes for each source to include inline content. Large knowledge bases may take time.
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	store := s.knowledgeMgr.Store()
	if store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "knowledge store is not configured"})
		return
	}
	opts := knowledge.ListSourcesOptions{
		TenantID:  p.TenantID,
		OwnerID:   p.UserID,
		SourceIDs: compactStrings(req.SourceIDs),
		Limit:     maxReadableKnowledgeSourcesPerScope,
	}
	if !req.IncludeDisabled {
		opts.Status = "active"
	} else {
		opts.IncludeDisabled = true
	}
	sources, err := store.ListSources(ctx, opts)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), fmt.Sprintf("export knowledge failed: %v", err))})
		return
	}
	pkg := buildKnowledgeExportPackageWithStore(ctx, store, s.svc.DataRoot(), p, strings.TrimSpace(req.Title), description, sources)
	filename := fmt.Sprintf("maclaw-knowledge-%s.json", pkg.Manifest.PackageID)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
	if err := json.NewEncoder(w).Encode(pkg); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (s *HTTPServer) handleKnowledgeImportPackage(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	if !s.requireKnowledge(w) {
		return
	}
	var pkg knowledgePackage
	if err := readJSONBodyWithLimit(r, &pkg, maxKnowledgePackageJSONBodyBytes); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return
	}
	if strings.TrimSpace(pkg.Manifest.Format) != "maclaw.knowledge.package" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported knowledge package format"})
		return
	}
	if len(pkg.Sources) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "package has no sources"})
		return
	}
	job, admissionErr := s.startKnowledgePackageImportJob(r, "knowledge_import_package", p, pkg)
	if admissionErr != nil {
		writeAsyncJobAdmissionError(w, admissionErr)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]interface{}{"job_id": job.ID, "status": string(job.Status), "package_id": pkg.Manifest.PackageID, "idempotent_replay": job.IdempotentReplay, "idempotency_digest": job.IdempotencyDigest, "request_digest": job.RequestDigest})
}

func (s *HTTPServer) handleKnowledgeImportShare(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	if !s.requireKnowledge(w) {
		return
	}
	var req struct {
		KnowledgeID   string `json:"knowledge_id"`
		ShareLink     string `json:"share_link"`
		HubURL        string `json:"hub_url"`
		HubToken      string `json:"hub_token"`
		Authorization string `json:"authorization"`
	}
	if err := readJSONBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return
	}
	if strings.TrimSpace(req.KnowledgeID) == "" && strings.TrimSpace(req.ShareLink) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "knowledge_id or share_link is required"})
		return
	}
	apiURL, knowledgeID, err := resolveKnowledgeShareAPIURL(req.ShareLink, req.KnowledgeID, req.HubURL)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	authHeader := knowledgeShareAuthorizationHeader(req.HubToken, req.Authorization)
	share, err := fetchKnowledgeShareMetadata(ctx, apiURL, authHeader)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return
	}
	packageURL := knowledgeSharePackageURL(apiURL, share)
	if packageURL == "" {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"status":       "resolved_metadata",
			"knowledge_id": knowledgeID,
			"api_url":      apiURL,
			"share":        share,
			"note":         "share metadata resolved; package_url is not available",
		})
		return
	}
	pkg, err := fetchKnowledgePackage(ctx, packageURL, authHeader)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return
	}
	if err := validateKnowledgePackage(pkg); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	job, admissionErr := s.startKnowledgePackageImportJob(r, "knowledge_import_share", p, pkg)
	if admissionErr != nil {
		writeAsyncJobAdmissionError(w, admissionErr)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]interface{}{"job_id": job.ID, "status": string(job.Status), "knowledge_id": knowledgeID, "api_url": apiURL, "package_url": packageURL, "package_id": pkg.Manifest.PackageID, "share": share, "idempotent_replay": job.IdempotentReplay, "idempotency_digest": job.IdempotencyDigest, "request_digest": job.RequestDigest})
}

// knowledgePackageSources converts the package sources to the canonical
// shared type.
//
// The computer of a note travels with it. The person may have several
// computers, and a note that mentions an intranet address only means
// something on the computer it was written on, so the library that receives
// the note has to keep the name of that computer.
func knowledgePackageSources(pkg knowledgePackage) []knowledge.PackageSource {
	sources := make([]knowledge.PackageSource, 0, len(pkg.Sources))
	for _, item := range pkg.Sources {
		sources = append(sources, knowledge.PackageSource{
			ID:               item.ID,
			Kind:             item.Kind,
			URI:              item.URI,
			CanonicalURI:     item.CanonicalURI,
			Title:            item.Title,
			TopicHint:        item.TopicHint,
			Labels:           item.Labels,
			Content:          item.Content,
			ContentTruncated: item.ContentTruncated,
			MachineID:        item.MachineID,
		})
	}
	return sources
}
func validateKnowledgePackage(pkg knowledgePackage) error {
	if strings.TrimSpace(pkg.Manifest.Format) != "maclaw.knowledge.package" {
		return fmt.Errorf("unsupported knowledge package format")
	}
	if len(pkg.Sources) == 0 {
		return fmt.Errorf("package has no sources")
	}
	return nil
}

func (s *HTTPServer) startKnowledgePackageImportJob(r *http.Request, kind string, p agentservice.Principal, pkg knowledgePackage) (*asyncJobRecord, error) {
	identity := map[string]any{"package_id": pkg.Manifest.PackageID, "package_digest": shortKnowledgePackageDigest(pkg), "source_count": len(pkg.Sources)}
	return s.admitUserJob(r, p, kind, agentruntime.JobRecoveryPolicyReconcile, agentruntime.JobRetryPolicy{}, identity, func(ctx context.Context) (any, error) {
		return executeRecordedJobEffect(ctx, "knowledge.import.package", map[string]any{"operation": "import_package", "package_id": pkg.Manifest.PackageID}, true, func(ctx context.Context) (any, string, error) {
			store := s.knowledgeMgr.Store()
			// Convert package sources to the canonical shared type.
			sources := knowledgePackageSources(pkg)
			importResult := knowledge.ImportPackageSources(ctx, store, sources, knowledge.PackageImportOptions{OwnerID: p.UserID, TenantID: p.TenantID, TopicHint: pkg.Manifest.Title, RootPath: "share://" + pkg.Manifest.PackageID})
			result := map[string]interface{}{"import_status": importResult.Status, "package_id": pkg.Manifest.PackageID, "title": pkg.Manifest.Title, "imported": importResult.Imported, "skipped": importResult.Skipped, "failed": importResult.Failed, "total": importResult.Total, "imported_source_ids": importResult.ImportedSourceIDs, "skipped_source_ids": importResult.SkippedSourceIDs, "failed_source_ids": importResult.FailedSourceIDs, "retry_source_ids": importResult.RetrySourceIDs, "warnings": importResult.Warnings}
			return sanitizeKnowledgeJobResult(s.svc.DataRoot(), result), knowledgeEffectResourceID(importResult), nil
		})
	})
}

func resolveKnowledgeShareAPIURL(shareLink, knowledgeID, hubURL string) (string, string, error) {
	shareLink = strings.TrimSpace(shareLink)
	knowledgeID = strings.TrimSpace(knowledgeID)
	hubURL = strings.TrimRight(strings.TrimSpace(hubURL), "/")
	if shareLink != "" {
		parsed, err := url.Parse(shareLink)
		if err != nil {
			return "", "", fmt.Errorf("invalid share_link: %w", err)
		}
		if parsed.Scheme == "" || parsed.Host == "" {
			return "", "", fmt.Errorf("share_link must be an absolute URL")
		}
		parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
		if knowledgeID == "" && len(parts) > 0 {
			knowledgeID = parts[len(parts)-1]
		}
		return parsed.Scheme + "://" + parsed.Host + "/api/knowledge/shares/" + url.PathEscape(knowledgeID) + "?intent=import", knowledgeID, nil
	}
	if hubURL == "" {
		return "", "", fmt.Errorf("hub_url is required when share_link is not provided")
	}
	if knowledgeID == "" {
		return "", "", fmt.Errorf("knowledge_id is required")
	}
	parsed, err := url.Parse(hubURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", "", fmt.Errorf("hub_url must be an absolute URL")
	}
	return parsed.Scheme + "://" + parsed.Host + "/api/knowledge/shares/" + url.PathEscape(knowledgeID) + "?intent=import", knowledgeID, nil
}

func knowledgeShareAuthorizationHeader(hubToken, authorization string) string {
	authorization = strings.TrimSpace(authorization)
	if authorization != "" {
		if strings.HasPrefix(strings.ToLower(authorization), "bearer ") {
			return authorization
		}
		return "Bearer " + authorization
	}
	hubToken = strings.TrimSpace(hubToken)
	if hubToken == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(hubToken), "bearer ") {
		return hubToken
	}
	return "Bearer " + hubToken
}

func fetchKnowledgeShareMetadata(ctx context.Context, apiURL, authorization string) (map[string]interface{}, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if strings.TrimSpace(authorization) != "" {
		req.Header.Set("Authorization", authorization)
	}
	resp, err := knowledgeShareClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch knowledge share: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("knowledge share resolver returned %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out map[string]interface{}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("decode knowledge share metadata: %w", err)
	}
	return out, nil
}

func knowledgeSharePackageURL(apiURL string, share map[string]interface{}) string {
	raw, _ := share["package_url"].(string)
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	if parsed.IsAbs() {
		return parsed.String()
	}
	base, err := url.Parse(apiURL)
	if err != nil {
		return ""
	}
	return base.ResolveReference(parsed).String()
}

func fetchKnowledgePackage(ctx context.Context, packageURL, authorization string) (knowledgePackage, error) {
	var pkg knowledgePackage
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, packageURL, nil)
	if err != nil {
		return pkg, err
	}
	req.Header.Set("Accept", "application/json")
	if strings.TrimSpace(authorization) != "" {
		req.Header.Set("Authorization", authorization)
	}
	resp, err := knowledgeShareClient.Do(req)
	if err != nil {
		return pkg, fmt.Errorf("fetch knowledge package: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxKnowledgePackageJSONBodyBytes+1))
	if err != nil {
		return pkg, err
	}
	if int64(len(body)) > maxKnowledgePackageJSONBodyBytes {
		return pkg, fmt.Errorf("knowledge package is too large")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return pkg, fmt.Errorf("knowledge package download returned %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if err := json.Unmarshal(body, &pkg); err != nil {
		return pkg, fmt.Errorf("decode knowledge package: %w", err)
	}
	return pkg, nil
}

// maxExportPackageContentBytes caps total inline content in an export package to prevent
// excessively large JSON payloads. Individual sources are capped at maxExportSourceContentBytes.
// Keep these aligned with the GUI knowledge package limits so server exports are not much
// less complete than desktop shares.
const maxExportPackageContentBytes = 40 * 1024 * 1024 // 40 MB total
const maxExportSourceContentBytes = 16 * 1024 * 1024  // 16 MB per source
const maxExportSourceNodes = 5000

func buildKnowledgeExportPackageWithStore(ctx context.Context, store *knowledge.SQLiteStore, dataRoot string, p agentservice.Principal, title, description string, sources []knowledge.Source) knowledgePackage {
	now := time.Now().UTC()
	packageID := fmt.Sprintf("kxp_%s_%d", now.Format("20060102T150405Z"), now.UnixNano())
	items := make([]knowledgePackageSource, 0, len(sources))
	remainingContentBytes := maxExportPackageContentBytes
	for _, source := range sanitizeKnowledgeSourcesForAPI(dataRoot, sources) {
		item := knowledgePackageSource{
			ID:           source.ID,
			Kind:         source.Kind,
			URI:          source.URI,
			CanonicalURI: source.CanonicalURI,
			Title:        source.Title,
			Author:       source.Author,
			SiteName:     source.SiteName,
			TopicHint:    source.TopicHint,
			Labels:       append([]string(nil), source.Labels...),
			Status:       source.Status,
			RelativePath: source.RelativePath,
			BatchID:      source.BatchID,
			ContentHash:  source.ContentHash,
			NodeCount:    source.NodeCount,
			CardCount:    source.CardCount,
			FactCount:    source.FactCount,
			CreatedAt:    knowledgePackageTime(source.CreatedAt),
			UpdatedAt:    knowledgePackageTime(source.UpdatedAt),
			MachineID:    source.MachineID,
		}
		// Include inline content from document nodes so the package is self-contained.
		// URL sources that fail to re-fetch on import will fall back to this content.
		if store != nil && strings.TrimSpace(source.ID) != "" && remainingContentBytes > 0 && ctx.Err() == nil {
			content, truncated := exportPackageSourceContent(ctx, store, source, remainingContentBytes)
			if content != "" {
				item.Content = content
				item.ContentTruncated = truncated
				remainingContentBytes -= len([]byte(content))
				if remainingContentBytes < 0 {
					remainingContentBytes = 0
				}
			}
		}
		items = append(items, projectKnowledgePackageImageSource(item))
	}
	pkg := knowledgePackage{
		Manifest: knowledgePackageManifest{
			Format:      "maclaw.knowledge.package",
			Version:     1,
			PackageID:   packageID,
			Title:       title,
			Description: description,
			CreatedAt:   now.Format(time.RFC3339),
			TenantID:    p.TenantID,
			OwnerID:     p.UserID,
			SourceCount: len(items),
			Editable:    true,
			Notes:       "Editable JSON package. Includes inline content for URL sources as fallback when re-fetch fails on import.",
		},
		Sources: items,
	}
	fitKnowledgeExportPackageJSON(&pkg, maxKnowledgePackageJSONBodyBytes)
	return pkg
}

func fitKnowledgeExportPackageJSON(pkg *knowledgePackage, limitBytes int64) {
	if pkg == nil || limitBytes <= 0 {
		return
	}
	for attempts := 0; attempts < len(pkg.Sources)*4+16; attempts++ {
		raw, err := json.Marshal(pkg)
		if err != nil || int64(len(raw)) <= limitBytes {
			return
		}
		idx := largestKnowledgePackageContentSource(pkg.Sources)
		if idx < 0 {
			return
		}
		currentBytes := len([]byte(pkg.Sources[idx].Content))
		if currentBytes == 0 {
			return
		}
		excess := int64(len(raw)) - limitBytes
		cutBytes := int(excess) + (1 << 20)
		minCut := currentBytes / 10
		if minCut < 64<<10 {
			minCut = 64 << 10
		}
		if cutBytes < minCut {
			cutBytes = minCut
		}
		nextBytes := currentBytes - cutBytes
		if nextBytes < 0 {
			nextBytes = 0
		}
		pkg.Sources[idx].Content = truncateUTF8ToBytes(pkg.Sources[idx].Content, nextBytes)
		pkg.Sources[idx].ContentTruncated = true
		if nextBytes == 0 {
			return
		}
	}
}

func largestKnowledgePackageContentSource(sources []knowledgePackageSource) int {
	idx := -1
	maxBytes := 0
	for i, source := range sources {
		contentBytes := len([]byte(source.Content))
		if contentBytes > maxBytes {
			idx = i
			maxBytes = contentBytes
		}
	}
	return idx
}

// exportPackageSourceContent reads document nodes for a source and returns concatenated
// text content. Returns (content, truncated). This ensures export packages are self-contained.
func exportPackageSourceContent(ctx context.Context, store *knowledge.SQLiteStore, source knowledge.Source, remainingBudget int) (string, bool) {
	if store == nil || remainingBudget <= 0 {
		return "", false
	}
	nodes, err := store.ListNodesBySource(ctx, source.ID, maxExportSourceNodes)
	if err != nil || len(nodes) == 0 {
		return "", false
	}
	truncated := source.NodeCount > len(nodes) && len(nodes) >= maxExportSourceNodes
	limit := maxExportSourceContentBytes
	if remainingBudget < limit {
		limit = remainingBudget
	}
	var builder strings.Builder
	used := 0
	for _, node := range nodes {
		text := strings.TrimSpace(node.Text)
		if text == "" {
			continue
		}
		separatorBytes := 0
		if used > 0 {
			separatorBytes = 2 // "\n\n"
		}
		available := limit - used - separatorBytes
		if available <= 0 {
			truncated = true
			break
		}
		textBytes := len([]byte(text))
		if textBytes > available {
			// Truncate at rune boundary using linear scan (avoids O(n²) string rebuilds).
			text = truncateUTF8ToBytes(text, available)
			truncated = true
		}
		if text == "" {
			break
		}
		if used > 0 {
			builder.WriteString("\n\n")
		}
		builder.WriteString(text)
		used += separatorBytes + len([]byte(text))
		if truncated {
			break
		}
	}
	return builder.String(), truncated
}

// truncateUTF8ToBytes truncates a UTF-8 string to at most maxBytes without breaking
// multi-byte rune boundaries. O(n) single-pass.
func truncateUTF8ToBytes(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	// Simple linear walk: advance one rune at a time until budget is exceeded.
	pos := 0
	for pos < maxBytes {
		// Leading byte tells us the rune width without decoding.
		b := s[pos]
		var size int
		switch {
		case b < 0x80:
			size = 1
		case b < 0xE0:
			size = 2
		case b < 0xF0:
			size = 3
		default:
			size = 4
		}
		if pos+size > maxBytes {
			break
		}
		pos += size
	}
	return s[:pos]
}

func compactStrings(values []string) []string {
	seen := map[string]struct{}{}
	out := []string{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}

func knowledgePackageTime(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.UTC().Format(time.RFC3339)
}

func knowledgePackageFirstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func (s *HTTPServer) handleKnowledgeImportJobStatus(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	jobID := r.PathValue("jobId")
	if jobID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "jobId is required"})
		return
	}
	job, ok := s.jobs.getUserJob(jobID, p)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "job not found"})
		return
	}
	if job.Status == asyncJobStatusUnknown {
		if reconciled, found, reconcileErr := s.jobs.reconcileUserJob(r.Context(), job.ID, p, knowledgeJobReconciler{server: s}); reconcileErr == nil && found {
			job = reconciled
		}
	}
	writeJSON(w, http.StatusOK, job)
}

type userKnowledgeImportBatch struct {
	ID            string    `json:"id"`
	DisplayName   string    `json:"display_name"`
	RootName      string    `json:"root_name,omitempty"`
	Status        string    `json:"status"`
	TopicHint     string    `json:"topic_hint,omitempty"`
	Recursive     bool      `json:"recursive"`
	TotalFiles    int       `json:"total_files"`
	QueuedFiles   int       `json:"queued_files"`
	ImportedFiles int       `json:"imported_files"`
	SkippedFiles  int       `json:"skipped_files"`
	FailedFiles   int       `json:"failed_files"`
	SampleFiles   []string  `json:"sample_files,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

func (s *HTTPServer) handleKnowledgeImportBatches(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	if !s.requireKnowledge(w) {
		return
	}
	limit := parsePositiveIntQuery(r, "limit", 10, 50)
	page := parsePositiveIntQuery(r, "page", 1, 1000000)
	offset := (page - 1) * limit
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	out, err := s.knowledgeMgr.Store().ListImportBatchesPage(ctx, knowledge.ListImportBatchesOptions{
		TenantID: p.TenantID,
		OwnerID:  p.UserID,
		Limit:    limit,
		Offset:   offset,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), fmt.Sprintf("list import batches failed: %v", err))})
		return
	}
	items := make([]userKnowledgeImportBatch, 0, len(out.Batches))
	for _, batch := range out.Batches {
		items = append(items, s.userKnowledgeImportBatchSummary(ctx, batch))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":  items,
		"total":  out.Total,
		"page":   page,
		"limit":  limit,
		"offset": offset,
	})
}

func (s *HTTPServer) handleKnowledgeDeleteImportBatch(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	if !s.requireKnowledge(w) {
		return
	}
	batchID := strings.TrimSpace(r.PathValue("batchId"))
	if batchID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "batchId is required"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	out, err := s.knowledgeMgr.Store().DeleteImportBatch(ctx, knowledge.ImportBatchDeleteRequest{
		BatchID:  batchID,
		TenantID: p.TenantID,
		OwnerID:  p.UserID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "batch not found"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), fmt.Sprintf("delete import batch failed: %v", err))})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "deleted", "batch_id": out.BatchID, "deleted_sources": out.DeletedSources, "deleted_batches": out.DeletedBatches})
}

func parsePositiveIntQuery(r *http.Request, key string, fallback, max int) int {
	if fallback <= 0 {
		fallback = 1
	}
	value := fallback
	if raw := strings.TrimSpace(r.URL.Query().Get(key)); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			value = n
		}
	}
	if max > 0 && value > max {
		value = max
	}
	return value
}

func (s *HTTPServer) userKnowledgeImportBatchSummary(ctx context.Context, batch knowledge.ImportBatch) userKnowledgeImportBatch {
	summary := userKnowledgeImportBatch{
		ID:            batch.ID,
		DisplayName:   knowledgeBatchDisplayName(batch, nil),
		RootName:      filepath.Base(batch.RootPath),
		Status:        batch.Status,
		TopicHint:     batch.TopicHint,
		Recursive:     batch.Recursive,
		TotalFiles:    batch.TotalFiles,
		QueuedFiles:   batch.QueuedFiles,
		ImportedFiles: batch.Imported,
		SkippedFiles:  batch.Skipped,
		FailedFiles:   batch.Failed,
		CreatedAt:     batch.CreatedAt,
		UpdatedAt:     batch.UpdatedAt,
	}
	items, err := s.knowledgeMgr.Store().ListImportItems(ctx, batch.ID, 4)
	if err == nil {
		summary.SampleFiles = knowledgeBatchSampleFiles(items)
		summary.DisplayName = knowledgeBatchDisplayName(batch, items)
	}
	return summary
}

func knowledgeBatchDisplayName(batch knowledge.ImportBatch, items []knowledge.ImportItem) string {
	if batch.TopicHint != "" {
		return batch.TopicHint
	}
	samples := knowledgeBatchSampleFiles(items)
	if len(samples) == 1 {
		return samples[0]
	}
	if len(samples) > 1 {
		return fmt.Sprintf("%s +%d", samples[0], len(samples)-1)
	}
	if base := strings.TrimSpace(filepath.Base(batch.RootPath)); base != "" && base != "." && base != string(filepath.Separator) {
		return base
	}
	return batch.ID
}

func knowledgeBatchSampleFiles(items []knowledge.ImportItem) []string {
	out := make([]string, 0, len(items))
	seen := map[string]struct{}{}
	for _, item := range items {
		name := strings.TrimSpace(item.RelativePath)
		if name == "" {
			name = filepath.Base(item.FilePath)
		}
		if name == "" || name == "." || name == string(filepath.Separator) {
			continue
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	return out
}

// --- Query endpoints ---

// handleKnowledgeCapabilities publishes stable knowledge retrieval contracts,
// including whether text-to-image and image-to-image search are available.
// It is authenticated because it describes the current user's knowledge tool
// surface, even though it contains no source content or filesystem data.
func (s *HTTPServer) handleKnowledgeCapabilities(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	if !s.requireKnowledge(w) {
		return
	}
	writeJSON(w, http.StatusOK, knowledge.Capabilities())
}

func (s *HTTPServer) handleKnowledgeSearch(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	if !s.requireKnowledge(w) {
		return
	}
	var req knowledge.SearchOptions
	if err := readJSONBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return
	}
	if strings.TrimSpace(req.Query) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "query is required"})
		return
	}
	// Enforce tenant isolation
	req.OwnerID = p.UserID
	req.TenantID = p.TenantID
	if req.Limit <= 0 {
		req.Limit = 8
	}
	if req.Limit > 50 {
		req.Limit = 50
	}

	store := s.knowledgeMgr.AgentStore()
	if store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "knowledge store is not configured"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	results, err := store.Search(ctx, req)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), fmt.Sprintf("search failed: %v", err))})
		return
	}
	// Merge Hub-synced enterprise digital assets (active libraries only).
	if ent := s.searchEnterpriseForPrincipal(ctx, p, req.Query); len(ent) > 0 {
		results = mergeKnowledgeAPIResults(results, ent, req.Limit)
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"results": sanitizeKnowledgeSearchResultsForAPI(s.svc.DataRoot(), results),
		"total":   len(results),
	})
}

// handleKnowledgeImageSearch performs text-to-image discovery over the OCR,
// caption, filename, and document-context text indexed for knowledge images.
// It does not accept an uploaded query image: without a shared multimodal
// embedding model, treating arbitrary image bytes as a search key would give a
// misleading image-to-image contract.
func (s *HTTPServer) handleKnowledgeImageSearch(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	if !s.requireKnowledge(w) {
		return
	}
	var req knowledge.ImageSearchOptions
	if err := readJSONBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return
	}
	if strings.TrimSpace(req.Query) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "query is required"})
		return
	}
	req.OwnerID = p.UserID
	req.TenantID = p.TenantID
	if req.Limit <= 0 {
		req.Limit = 8
	}
	if req.Limit > 50 {
		req.Limit = 50
	}
	store := s.knowledgeMgr.AgentStore()
	if store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "knowledge store is not configured"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	results, err := store.SearchImages(ctx, req)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), fmt.Sprintf("image search failed: %v", err))})
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"results":        sanitizeKnowledgeSearchResultsForAPI(s.svc.DataRoot(), results),
		"total":          len(results),
		"mode":           "text_to_image",
		"ranking":        "hybrid_text_ocr_caption",
		"image_to_image": false,
	})
}

func (s *HTTPServer) handleKnowledgeSearchStructured(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	if !s.requireKnowledge(w) {
		return
	}
	var req knowledge.StructuredSearchOptions
	if err := readJSONBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return
	}
	req.OwnerID = p.UserID
	req.TenantID = p.TenantID
	if req.Limit <= 0 {
		req.Limit = 20
	}
	if req.Limit > 100 {
		req.Limit = 100
	}

	store := s.knowledgeMgr.AgentStore()
	if store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "knowledge store is not configured"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	results, err := store.SearchStructured(ctx, req)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), fmt.Sprintf("structured search failed: %v", err))})
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"results": sanitizeKnowledgeSearchResultsForAPI(s.svc.DataRoot(), results),
		"total":   len(results),
	})
}

func (s *HTTPServer) handleKnowledgeStructuredCatalog(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	if !s.requireKnowledge(w) {
		return
	}
	var req knowledge.StructuredCatalogOptions
	if err := readJSONBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return
	}
	req.OwnerID = p.UserID
	req.TenantID = p.TenantID
	if req.Limit <= 0 {
		req.Limit = 100
	}
	if req.Limit > 1000 {
		req.Limit = 1000
	}

	store := s.knowledgeMgr.AgentStore()
	if store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "knowledge store is not configured"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	result, err := store.StructuredCatalog(ctx, req)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), fmt.Sprintf("structured catalog failed: %v", err))})
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *HTTPServer) handleKnowledgeContextPack(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	if !s.requireKnowledge(w) {
		return
	}
	var req knowledge.ContextPackOptions
	if err := readJSONBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return
	}
	if strings.TrimSpace(req.Query) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "query is required"})
		return
	}
	req.OwnerID = p.UserID
	req.TenantID = p.TenantID

	store := s.knowledgeMgr.AgentStore()
	if store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "knowledge store is not configured"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	result, err := store.ContextPack(ctx, req)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), fmt.Sprintf("context pack failed: %v", err))})
		return
	}
	writeJSON(w, http.StatusOK, sanitizeKnowledgeContextPackForAPI(s.svc.DataRoot(), result))
}

// --- Management endpoints ---

func (s *HTTPServer) handleKnowledgeListSources(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	if !s.requireKnowledge(w) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	sources, truncated, err := s.listReadableKnowledgeSourcesWithTruncation(ctx, p)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), fmt.Sprintf("list sources failed: %v", err))})
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"sources": sanitizeKnowledgeSourcesForAPI(s.svc.DataRoot(), sources),
		"total":   len(sources),
		// A truncated list is not evidence that the rows it does not show
		// are gone: the desktop's sync must not read a missing row as a
		// deleted note.
		"truncated": truncated,
	})
}

func (s *HTTPServer) handleKnowledgeGetSource(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	if !s.requireKnowledge(w) {
		return
	}
	sourceID := r.PathValue("sourceId")
	if sourceID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "sourceId is required"})
		return
	}
	store := s.knowledgeMgr.Store()
	if store == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "source not found"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	source, err := store.GetSource(ctx, sourceID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "source not found"})
		return
	}
	if !s.canReadSource(ctx, source, p) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "source not found"})
		return
	}
	writeJSON(w, http.StatusOK, sanitizeKnowledgeSourceForAPI(s.svc.DataRoot(), source))
}

func (s *HTTPServer) handleKnowledgeDeleteSource(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	if !s.requireKnowledge(w) {
		return
	}
	sourceID := r.PathValue("sourceId")
	if sourceID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "sourceId is required"})
		return
	}
	store := s.knowledgeMgr.Store()
	if store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "knowledge store is not configured"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	source, err := store.GetSource(ctx, sourceID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "source not found"})
		return
	}
	if !s.canAccessSource(source, p) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "source not found"})
		return
	}
	if err := store.DeleteSource(ctx, sourceID); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), fmt.Sprintf("delete failed: %v", err))})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *HTTPServer) handleKnowledgeUpdateSource(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	if !s.requireKnowledge(w) {
		return
	}
	sourceID := r.PathValue("sourceId")
	if sourceID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "sourceId is required"})
		return
	}
	var req struct {
		Title     *string  `json:"title"`
		TopicHint *string  `json:"topic_hint"`
		Labels    []string `json:"labels"`
	}
	if err := readJSONBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return
	}
	store := s.knowledgeMgr.Store()
	if store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "knowledge store is not configured"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	source, err := store.GetSource(ctx, sourceID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "source not found"})
		return
	}
	if !s.canAccessSource(source, p) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "source not found"})
		return
	}

	updateReq := knowledge.SourceUpdateRequest{ID: sourceID}
	if req.Title != nil {
		updateReq.Title = *req.Title
	}
	if req.TopicHint != nil {
		updateReq.TopicHint = *req.TopicHint
	}
	if req.Labels != nil {
		updateReq.Labels = req.Labels
	}
	if _, err := store.UpdateSourceMetadata(ctx, updateReq); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), fmt.Sprintf("update failed: %v", err))})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "updated"})
}

func (s *HTTPServer) handleKnowledgeDisableSource(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	if !s.requireKnowledge(w) {
		return
	}
	sourceID := r.PathValue("sourceId")
	if sourceID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "sourceId is required"})
		return
	}
	store := s.knowledgeMgr.Store()
	if store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "knowledge store is not configured"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	source, err := store.GetSource(ctx, sourceID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "source not found"})
		return
	}
	if !s.canAccessSource(source, p) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "source not found"})
		return
	}
	if _, err := store.DisableSource(ctx, sourceID); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), fmt.Sprintf("disable failed: %v", err))})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "disabled"})
}

func (s *HTTPServer) handleKnowledgeEnableSource(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	if !s.requireKnowledge(w) {
		return
	}
	sourceID := r.PathValue("sourceId")
	if sourceID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "sourceId is required"})
		return
	}
	store := s.knowledgeMgr.Store()
	if store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "knowledge store is not configured"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	source, err := store.GetSource(ctx, sourceID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "source not found"})
		return
	}
	if !s.canAccessSource(source, p) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "source not found"})
		return
	}
	if _, err := store.EnableSource(ctx, sourceID); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), fmt.Sprintf("enable failed: %v", err))})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "enabled"})
}

func (s *HTTPServer) handleKnowledgeRefreshSource(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	if !s.requireKnowledge(w) {
		return
	}
	sourceID := r.PathValue("sourceId")
	if sourceID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "sourceId is required"})
		return
	}
	store := s.knowledgeMgr.Store()
	if store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "knowledge store is not configured"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()

	source, err := store.GetSource(ctx, sourceID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "source not found"})
		return
	}
	if !s.canAccessSource(source, p) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "source not found"})
		return
	}
	officeReadConfig, err := s.knowledgeOfficeReadConfigForPrincipal(ctx, p)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load knowledge refresh policy"})
		return
	}
	if _, err := store.RefreshSourceWithOfficeReadConfig(ctx, sourceID, officeReadConfig); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), fmt.Sprintf("refresh failed: %v", err))})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "refreshed"})
}

func sanitizeKnowledgeDirectoryImportResultForAPI(dataRoot string, result knowledge.DirectoryImportResult) knowledge.DirectoryImportResult {
	result.RootPath = redactKnowledgePathForAPI(dataRoot, result.RootPath)
	result.CurrentFile = redactKnowledgePathForAPI(dataRoot, result.CurrentFile)
	result.LastItemPath = redactKnowledgePathForAPI(dataRoot, result.LastItemPath)
	result.LastItemReason = redactSupportBundleText(dataRoot, result.LastItemReason)
	for i := range result.Warnings {
		result.Warnings[i] = redactSupportBundleText(dataRoot, result.Warnings[i])
	}
	for i := range result.Items {
		result.Items[i].FilePath = redactKnowledgePathForAPI(dataRoot, result.Items[i].FilePath)
		result.Items[i].RelativePath = redactKnowledgePathForAPI(dataRoot, result.Items[i].RelativePath)
		result.Items[i].ErrorMessage = redactSupportBundleText(dataRoot, result.Items[i].ErrorMessage)
	}
	for i := range result.FailedItems {
		result.FailedItems[i].FilePath = redactKnowledgePathForAPI(dataRoot, result.FailedItems[i].FilePath)
		result.FailedItems[i].Error = redactSupportBundleText(dataRoot, result.FailedItems[i].Error)
	}
	return result
}

func sanitizeKnowledgeSourceForAPI(dataRoot string, source knowledge.Source) knowledge.Source {
	// An image source's URI and path-like bookkeeping are persistence
	// provenance, not public API data. Even a basename-only redaction is an
	// unnecessary host-side disclosure and differs from the agent-safe image
	// contract. Keep only the display-safe, opaque source representation.
	if source.Kind == knowledge.SourceKindImage {
		return knowledge.ProjectImageSourceForTool(source)
	}
	source.URI = redactKnowledgeURIForAPI(dataRoot, source.URI)
	source.CanonicalURI = redactKnowledgeURIForAPI(dataRoot, source.CanonicalURI)
	source.Title = redactKnowledgeDisplayTextForAPI(dataRoot, source.Title)
	source.ProjectPath = redactKnowledgePathForAPI(dataRoot, source.ProjectPath)
	source.RelativePath = redactKnowledgePathForAPI(dataRoot, source.RelativePath)
	source.ErrorMessage = redactSupportBundleText(dataRoot, source.ErrorMessage)
	return source
}

// projectKnowledgePackageImageSource applies the same public/agent boundary to
// exported packages. A package can be handed to another machine, so source
// provenance from a locally imported image must not survive as a basename,
// URI, relative path, or inline OCR/caption text. Image assets themselves are
// intentionally not part of the JSON package format.
func projectKnowledgePackageImageSource(item knowledgePackageSource) knowledgePackageSource {
	if item.Kind != knowledge.SourceKindImage {
		return item
	}
	return knowledgePackageSource{
		ID:        item.ID,
		Kind:      item.Kind,
		Title:     knowledge.SafeImageDisplayText(item.Title),
		Labels:    append([]string(nil), item.Labels...),
		Status:    item.Status,
		CreatedAt: item.CreatedAt,
		UpdatedAt: item.UpdatedAt,
		// Which computer the note belongs to is not host bookkeeping. The
		// path-like fields are dropped, this one stays.
		MachineID: item.MachineID,
	}
}

func sanitizeKnowledgeSourcesForAPI(dataRoot string, sources []knowledge.Source) []knowledge.Source {
	out := make([]knowledge.Source, len(sources))
	for i := range sources {
		out[i] = sanitizeKnowledgeSourceForAPI(dataRoot, sources[i])
	}
	return out
}

func sanitizeKnowledgeSearchResultsForAPI(dataRoot string, results []knowledge.SearchResult) []knowledge.SearchResult {
	out := make([]knowledge.SearchResult, len(results))
	for i := range results {
		out[i] = results[i]
		out[i].Source = sanitizeKnowledgeSourceForAPI(dataRoot, results[i].Source)
		out[i].NodeTitle = redactKnowledgeDisplayTextForAPI(dataRoot, out[i].NodeTitle)
		out[i].CardTitle = redactKnowledgeDisplayTextForAPI(dataRoot, out[i].CardTitle)
		out[i].Citation = redactKnowledgeDisplayTextForAPI(dataRoot, out[i].Citation)
		out[i].Claim = redactSupportBundleText(dataRoot, out[i].Claim)
		out[i].Summary = redactSupportBundleText(dataRoot, out[i].Summary)
		out[i].Snippet = redactSupportBundleText(dataRoot, out[i].Snippet)
		if out[i].NodeType == knowledge.NodeTypeImage || out[i].Source.Kind == knowledge.SourceKindImage {
			assetID := knowledgeImageAssetID(out[i])
			if knowledge.IsSafeImageAssetID(assetID) {
				base := "/api/v1/knowledge/images/" + url.PathEscape(assetID)
				out[i].Media = &knowledge.SearchResultMedia{
					AssetID:      assetID,
					ThumbnailURL: base + "/thumbnail",
					PreviewURL:   base + "/preview",
					OriginalURL:  base,
					Alt:          out[i].NodeTitle,
					Caption:      out[i].Snippet,
				}
			} else {
				// Metadata is persisted input. Do not echo an invalid asset token
				// back through the public API, even without a generated URL.
				out[i].Media = nil
			}
		}
	}
	return out
}

func knowledgeImageAssetID(result knowledge.SearchResult) string {
	if result.Media != nil && result.Media.AssetID != "" {
		assetID := result.Media.AssetID
		if knowledge.ImageAssetIDBelongsToSourceID(assetID, result.Source.ID) {
			return assetID
		}
		// An explicit media ID comes from persisted document metadata. Do not
		// publish an ID that is malformed or belongs to another source, and do
		// not silently reinterpret it as a source/node-derived asset.
		return ""
	}
	if result.Source.Kind == knowledge.SourceKindImage && knowledge.IsSafeImageAssetID(result.Source.ID) {
		return result.Source.ID
	}
	return ""
}

func sanitizeKnowledgeContextPackForAPI(dataRoot string, result knowledge.ContextPackResult) knowledge.ContextPackResult {
	for i := range result.Items {
		result.Items[i].Title = redactKnowledgeDisplayTextForAPI(dataRoot, result.Items[i].Title)
		result.Items[i].Citation = redactSupportBundleText(dataRoot, result.Items[i].Citation)
	}
	for i := range result.Citations {
		result.Citations[i] = sanitizeKnowledgeCitationForAPI(dataRoot, result.Citations[i])
	}
	return result
}

func sanitizeKnowledgeCitationForAPI(dataRoot string, citation knowledge.Citation) knowledge.Citation {
	citation.Label = redactSupportBundleText(dataRoot, citation.Label)
	citation.SourceTitle = redactKnowledgeDisplayTextForAPI(dataRoot, citation.SourceTitle)
	citation.URI = redactKnowledgeURIForAPI(dataRoot, citation.URI)
	citation.RelativePath = redactKnowledgePathForAPI(dataRoot, citation.RelativePath)
	citation.Snippet = redactSupportBundleText(dataRoot, citation.Snippet)
	return citation
}

func redactKnowledgeDisplayTextForAPI(dataRoot, value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return value
	}
	if strings.Contains(value, "://") {
		return redactEndpointForAPI(dataRoot, value)
	}
	if supportBundleLooksAbsolutePath(value) {
		return redactKnowledgePathForAPI(dataRoot, value)
	}
	return redactSupportBundleText(dataRoot, value)
}

func redactKnowledgeURIForAPI(dataRoot, value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return value
	}
	// Imported image sources may be persisted as file:// URIs. They are valid
	// storage provenance but must never expose the host directory through an
	// API response; return only the final filename as a display-safe hint.
	if u, err := url.Parse(value); err == nil && strings.EqualFold(u.Scheme, "file") {
		pathValue := u.Path
		if u.Host != "" {
			pathValue = "//" + u.Host + pathValue
		}
		return supportBundlePathBase(pathValue)
	}
	if strings.Contains(value, "://") {
		return redactEndpointForAPI(dataRoot, value)
	}
	return redactKnowledgePathForAPI(dataRoot, value)
}

func redactKnowledgePathForAPI(dataRoot, value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return value
	}
	wasPath := supportBundleLooksAbsolutePath(value)
	value = redactSupportBundleText(dataRoot, value)
	if wasPath || supportBundleLooksAbsolutePath(value) {
		return supportBundlePathBase(value)
	}
	return value
}

func (s *HTTPServer) canReadSource(ctx context.Context, source knowledge.Source, p agentservice.Principal) bool {
	if s.canAccessSource(source, p) {
		return true
	}
	if source.Status == knowledge.StatusDisabled {
		return false
	}
	access := s.knowledgeMgr.Access()
	if access == nil {
		return false
	}
	for _, scope := range access.ResolveForUser(ctx, p.TenantID, p.UserID) {
		if source.TenantID == scope.TenantID && source.OwnerID == scope.OwnerID {
			return true
		}
	}
	return false
}

func (s *HTTPServer) listReadableKnowledgeSources(ctx context.Context, p agentservice.Principal) ([]knowledge.Source, error) {
	sources, _, err := s.listReadableKnowledgeSourcesWithTruncation(ctx, p)
	return sources, err
}

// listReadableKnowledgeSourcesWithTruncation reads the readable sources and
// says whether the list was cut short by the per-scope cap. A scope that
// returned exactly the cap may hold more rows than were shown, and a caller
// that treats a missing row as a deleted one would then delete a note that
// is still there.
func (s *HTTPServer) listReadableKnowledgeSourcesWithTruncation(ctx context.Context, p agentservice.Principal) ([]knowledge.Source, bool, error) {
	store := s.knowledgeMgr.Store()
	if store == nil {
		return nil, false, fmt.Errorf("knowledge store is not configured")
	}
	var merged []knowledge.Source
	seen := map[string]struct{}{}
	truncated := false
	scopes := []knowledgeScope(nil)
	tenantID := strings.TrimSpace(p.TenantID)
	userID := strings.TrimSpace(p.UserID)
	if tenantID != "" && userID != "" {
		scopes = []knowledgeScope{{TenantID: tenantID, OwnerID: userID, Name: "self"}}
	}
	if access := s.knowledgeMgr.Access(); access != nil {
		scopes = access.ResolveForUser(ctx, p.TenantID, p.UserID)
	}
	for _, scope := range scopes {
		opts := knowledge.ListSourcesOptions{OwnerID: scope.OwnerID, TenantID: scope.TenantID, Limit: maxReadableKnowledgeSourcesPerScope, IncludeDisabled: true}
		if scope.TenantID != tenantID || scope.OwnerID != userID {
			opts.Status = "active"
		}
		sources, err := store.ListSources(ctx, opts)
		if err != nil {
			return nil, false, err
		}
		if len(sources) >= maxReadableKnowledgeSourcesPerScope {
			truncated = true
		}
		for _, source := range sources {
			if _, ok := seen[source.ID]; ok {
				continue
			}
			seen[source.ID] = struct{}{}
			merged = append(merged, source)
		}
	}
	sort.SliceStable(merged, func(i, j int) bool {
		return merged[i].UpdatedAt.After(merged[j].UpdatedAt)
	})
	return merged, truncated, nil
}

// canAccessSource checks if the principal owns the given source.
// User-side management endpoints are intentionally stricter than read access:
// cross-user readable scopes can be searched and opened, but only the owner can
// update, disable, refresh, or delete a source.
func (s *HTTPServer) canAccessSource(source knowledge.Source, p agentservice.Principal) bool {
	sourceTenantID := strings.TrimSpace(source.TenantID)
	sourceOwnerID := strings.TrimSpace(source.OwnerID)
	principalTenantID := strings.TrimSpace(p.TenantID)
	principalUserID := strings.TrimSpace(p.UserID)
	return sourceTenantID != "" && sourceOwnerID != "" && sourceTenantID == principalTenantID && sourceOwnerID == principalUserID
}

func (s *HTTPServer) handleKnowledgeStats(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	if !s.requireKnowledge(w) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	sources, err := s.listReadableKnowledgeSources(ctx, p)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), fmt.Sprintf("stats failed: %v", err))})
		return
	}
	stats := knowledgeStatsFromSources(sources)
	if store := s.knowledgeMgr.Store(); store != nil {
		stats.VectorIndex = store.VectorIndexStats()
	}

	// Augment stats with embedding/vector search status for observability.
	s.knowledgeMgr.mu.RLock()
	vectorSearchActive := s.knowledgeMgr.embedder != nil && !embedding.IsNoop(s.knowledgeMgr.embedder)
	s.knowledgeMgr.mu.RUnlock()

	result := map[string]interface{}{
		"stats":                stats,
		"vector_search_active": vectorSearchActive,
	}
	writeJSON(w, http.StatusOK, result)
}

func knowledgeStatsFromSources(sources []knowledge.Source) knowledge.Stats {
	stats := knowledge.Stats{
		SourcesByKind:   make(map[string]int),
		SourcesByStatus: make(map[string]int),
		SourcesByDomain: make(map[string]int),
		SourcesByLabel:  make(map[string]int),
	}
	for _, source := range sources {
		stats.Sources++
		stats.DocumentNodes += source.NodeCount
		stats.Cards += source.CardCount
		stats.Facts += source.FactCount
		stats.SourcesByKind[knowledgeStatKey(source.Kind)]++
		stats.SourcesByStatus[knowledgeStatKey(source.Status)]++
		if domain := strings.ToLower(strings.TrimSpace(source.SiteName)); domain != "" {
			stats.SourcesByDomain[domain]++
		}
		seenLabels := make(map[string]struct{}, len(source.Labels))
		for _, label := range source.Labels {
			label = strings.TrimSpace(label)
			if label == "" {
				continue
			}
			if _, ok := seenLabels[label]; ok {
				continue
			}
			seenLabels[label] = struct{}{}
			stats.SourcesByLabel[label]++
		}
		if source.Status == knowledge.StatusParsed || source.Status == knowledge.StatusDistilled || source.Status == knowledge.StatusStale {
			if source.NodeCount == 0 {
				stats.SourcesWithoutNodes++
			}
			if source.CardCount == 0 {
				stats.SourcesWithoutCards++
			}
			if source.NodeCount > 0 && source.CardCount == 0 {
				stats.SourcesRebuildCards++
			}
			if source.Status == knowledge.StatusDistilled || source.Status == knowledge.StatusStale {
				if source.FactCount == 0 {
					stats.SourcesWithoutFacts++
				}
				if source.NodeCount > 0 && source.FactCount == 0 {
					stats.SourcesRebuildFacts++
				}
			}
		}
	}
	return stats
}

func knowledgeStatKey(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return "unknown"
	}
	return value
}

func normalizeKnowledgeImportURLs(values []string) []string {
	seen := make(map[string]struct{})
	out := make([]string, 0, len(values))
	for _, value := range values {
		for _, part := range strings.FieldsFunc(value, func(r rune) bool {
			return r == '\n' || r == '\r' || r == '\t' || r == ' ' || r == ',' || r == ';' || r == '\uFF0C' || r == '\uFF1B' || r == '\u3001'
		}) {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			if _, ok := seen[part]; ok {
				continue
			}
			seen[part] = struct{}{}
			out = append(out, part)
		}
	}
	return out
}

func (s *HTTPServer) handleKnowledgeClearAll(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	if !s.requireKnowledge(w) {
		return
	}
	if err := requireDeleteConfirmation(r); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return
	}
	var in struct {
		AdminPassword string `json:"admin_password,omitempty"`
		Password      string `json:"password,omitempty"`
		AdminSecret   string `json:"admin_secret,omitempty"`
	}
	if !decodeOptionalJSON(w, r, &in) {
		return
	}
	password := in.AdminPassword
	if password == "" {
		password = in.Password
	}
	authType, ok, err := s.adminOwnerSecretOrPasswordAuthorized(in.AdminSecret, password)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return
	}
	if !ok {
		_ = s.recordAdminAudit(r.Context(), "admin.knowledge_user_clear_failed", "knowledge", p.TenantID+"/"+p.UserID, map[string]string{"tenant_id": p.TenantID, "user_id": p.UserID, "reason": "invalid_admin_authorization", "remote_ip": requestClientIP(r)})
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid admin credential"})
		return
	}
	store := s.knowledgeMgr.Store()
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	deleted, err := store.DeleteSourcesByFilter(ctx, knowledge.ListSourcesOptions{
		OwnerID:  p.UserID,
		TenantID: p.TenantID,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), fmt.Sprintf("clear failed: %v", err))})
		return
	}
	_ = s.recordAdminAudit(r.Context(), "admin.knowledge_user_cleared", "knowledge", p.TenantID+"/"+p.UserID, map[string]string{"tenant_id": p.TenantID, "user_id": p.UserID, "deleted": fmt.Sprint(deleted), "auth_type": authType, "remote_ip": requestClientIP(r)})
	writeJSON(w, http.StatusOK, map[string]interface{}{"status": "cleared", "deleted": deleted})
}

// --- Admin endpoints ---

func (s *HTTPServer) handleAdminPublicKnowledgeLibraries(w http.ResponseWriter, r *http.Request) {
	if !s.requireKnowledge(w) {
		return
	}
	libraries, err := s.knowledgeMgr.Access().ListPublicLibraries(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return
	}
	views, err := s.publicKnowledgeLibraryViews(r.Context(), libraries)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"libraries": views})
}

func (s *HTTPServer) publicKnowledgeLibraryViews(ctx context.Context, libraries []publicKnowledgeLibrary) ([]publicKnowledgeLibraryView, error) {
	views := make([]publicKnowledgeLibraryView, 0, len(libraries))
	store := s.knowledgeMgr.Store()
	for _, library := range libraries {
		sources, err := store.ListSources(ctx, knowledge.ListSourcesOptions{TenantID: library.TenantID, OwnerID: library.OwnerID, Limit: maxReadableKnowledgeSourcesPerScope, IncludeDisabled: true})
		if err != nil {
			return nil, err
		}
		view := publicKnowledgeLibraryView{publicKnowledgeLibrary: library, SourceCount: len(sources)}
		for _, source := range sources {
			if source.Status == knowledge.StatusDistilled || source.Status == knowledge.StatusStale {
				view.DistilledSources++
			}
			updated := source.UpdatedAt
			if updated.IsZero() {
				updated = source.CreatedAt
			}
			if !updated.IsZero() && (view.LatestSourceAt == nil || updated.After(*view.LatestSourceAt)) {
				copyTime := updated
				view.LatestSourceAt = &copyTime
			}
		}
		views = append(views, view)
	}
	return views, nil
}

func (s *HTTPServer) handleAdminPublicKnowledgeSources(w http.ResponseWriter, r *http.Request) {
	if !s.requireKnowledge(w) {
		return
	}
	library, ok := s.publicKnowledgeLibraryForRequest(w, r)
	if !ok {
		return
	}
	sources, err := s.knowledgeMgr.Store().ListSources(r.Context(), knowledge.ListSourcesOptions{TenantID: library.TenantID, OwnerID: library.OwnerID, Limit: maxReadableKnowledgeSourcesPerScope, IncludeDisabled: true})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"library": library, "sources": sanitizeKnowledgeSourcesForAPI(s.svc.DataRoot(), sources), "total": len(sources)})
}

func (s *HTTPServer) handleAdminPublicKnowledgeCreate(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminOwner(w, r) {
		return
	}
	if !s.requireKnowledge(w) {
		return
	}
	var req struct {
		TenantID string `json:"tenant_id"`
		Name     string `json:"name"`
	}
	if err := readJSONBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return
	}
	if !s.requireExistingKnowledgeTenant(w, r, req.TenantID) {
		return
	}
	library, created, err := s.knowledgeMgr.Access().EnsurePublicLibrary(r.Context(), req.TenantID, req.Name)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return
	}
	if created {
		s.recordPublicKnowledgeAudit(r, "admin.public_knowledge_library_created", library, map[string]string{})
		writeJSON(w, http.StatusCreated, library)
		return
	}
	writeJSON(w, http.StatusOK, library)
}

func (s *HTTPServer) handleAdminPublicKnowledgeDelete(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminOwner(w, r) {
		return
	}
	if !s.requireKnowledge(w) {
		return
	}
	library, ok, err := s.knowledgeMgr.Access().GetPublicLibrary(r.Context(), r.PathValue("libraryId"))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return
	}
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "library not found"})
		return
	}
	deleted, err := s.knowledgeMgr.Store().DeleteSourcesByFilter(r.Context(), knowledge.ListSourcesOptions{TenantID: library.TenantID, OwnerID: library.OwnerID})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return
	}
	library, ok, removedScopes, err := s.knowledgeMgr.Access().DeletePublicLibrary(r.Context(), library.ID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return
	}
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "library not found"})
		return
	}
	s.recordPublicKnowledgeAudit(r, "admin.public_knowledge_library_deleted", library, map[string]string{"deleted_sources": strconv.Itoa(deleted), "removed_scopes": strconv.Itoa(removedScopes)})
	writeJSON(w, http.StatusOK, map[string]any{"status": "deleted", "library": library, "deleted_sources": deleted, "removed_scopes": removedScopes})
}

func (s *HTTPServer) recordPublicKnowledgeAudit(r *http.Request, action string, library publicKnowledgeLibrary, extra map[string]string) {
	metadata := map[string]string{
		"tenant_id":    library.TenantID,
		"owner_id":     library.OwnerID,
		"library_id":   library.ID,
		"library_name": library.Name,
		"remote_ip":    requestClientIP(r),
	}
	for key, value := range extra {
		metadata[key] = value
	}
	_ = s.recordAdminAudit(r.Context(), action, "public_knowledge_library", library.ID, metadata)
}

func (s *HTTPServer) requireExistingKnowledgeTenant(w http.ResponseWriter, r *http.Request, tenantID string) bool {
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "tenant_id is required"})
		return false
	}
	if _, err := s.svc.GetTenant(r.Context(), tenantID); err != nil {
		if errors.Is(err, agentservice.ErrTenantNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "tenant not found"})
			return false
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return false
	}
	return true
}

func (s *HTTPServer) publicKnowledgeLibraryForRequest(w http.ResponseWriter, r *http.Request) (publicKnowledgeLibrary, bool) {
	library, ok, err := s.knowledgeMgr.Access().GetPublicLibrary(r.Context(), r.PathValue("libraryId"))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return publicKnowledgeLibrary{}, false
	}
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "library not found"})
		return publicKnowledgeLibrary{}, false
	}
	return library, true
}

func (s *HTTPServer) handleAdminPublicKnowledgeImportText(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminOwner(w, r) || !s.requireKnowledge(w) {
		return
	}
	library, ok := s.publicKnowledgeLibraryForRequest(w, r)
	if !ok {
		return
	}
	var req struct {
		Text      string `json:"text"`
		Title     string `json:"title"`
		TopicHint string `json:"topic_hint"`
		Labels    string `json:"labels"`
	}
	if err := readJSONBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return
	}
	if strings.TrimSpace(req.Text) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "text is required"})
		return
	}
	// Keep the historical synchronous response for clients that do not opt in
	// to idempotency. New GUI/srv callers should send Idempotency-Key, which
	// admits the same durable Job + protected effect contract as URL/file
	// imports while remaining backward compatible with existing integrations.
	if len(r.Header.Values("Idempotency-Key")) > 0 {
		principal := agentservice.Principal{TenantID: library.TenantID, UserID: library.OwnerID}
		job, admissionErr := s.admitUserJob(r, principal, "public_knowledge_import_text", agentruntime.JobRecoveryPolicyReconcile, agentruntime.JobRetryPolicy{}, map[string]any{
			"library_id": library.ID, "text": req.Text, "title": req.Title, "topic_hint": req.TopicHint, "labels": req.Labels,
		}, func(ctx context.Context) (any, error) {
			return executeRecordedJobEffect(ctx, "knowledge.public.import.text", map[string]any{"operation": "public_import_text", "library_id": library.ID}, false, func(ctx context.Context) (any, string, error) {
				source, err := s.knowledgeMgr.Store().SaveText(ctx, knowledge.TextSaveRequest{Text: req.Text, Title: req.Title, OwnerID: library.OwnerID, TenantID: library.TenantID, TopicHint: req.TopicHint, Labels: splitLabels(req.Labels)})
				if err != nil {
					return nil, "", err
				}
				return sanitizeKnowledgeJobResult(s.svc.DataRoot(), source), source.ID, nil
			})
		})
		if admissionErr != nil {
			writeAsyncJobAdmissionError(w, admissionErr)
			return
		}
		if !job.IdempotentReplay && !(job.Status == asyncJobStatusFailed && job.ErrorCode == agentruntime.JobErrorCodePersistenceFailed) {
			s.recordPublicKnowledgeAudit(r, "admin.public_knowledge_import_text", library, map[string]string{"job_id": job.ID, "title": strings.TrimSpace(req.Title), "async": "true"})
		}
		writeJSON(w, http.StatusAccepted, map[string]any{
			"job_id": job.ID, "status": string(job.Status), "library": library,
			"idempotent_replay": job.IdempotentReplay, "idempotency_digest": job.IdempotencyDigest, "request_digest": job.RequestDigest,
		})
		return
	}
	source, err := s.knowledgeMgr.Store().SaveText(r.Context(), knowledge.TextSaveRequest{Text: req.Text, Title: req.Title, OwnerID: library.OwnerID, TenantID: library.TenantID, TopicHint: req.TopicHint, Labels: splitLabels(req.Labels)})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return
	}
	s.recordPublicKnowledgeAudit(r, "admin.public_knowledge_import_text", library, map[string]string{"source_id": source.ID, "kind": source.Kind})
	writeJSON(w, http.StatusCreated, map[string]any{"status": "completed", "library": library, "source_id": source.ID, "title": source.Title, "kind": source.Kind})
}

func (s *HTTPServer) handleAdminPublicKnowledgeImportURLs(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminOwner(w, r) || !s.requireKnowledge(w) {
		return
	}
	library, ok := s.publicKnowledgeLibraryForRequest(w, r)
	if !ok {
		return
	}
	var req struct {
		URLs           []string `json:"urls"`
		Text           string   `json:"text"`
		MaxDepth       int      `json:"max_depth"`
		SameDomainOnly *bool    `json:"same_domain_only"`
		TopicHint      string   `json:"topic_hint"`
		Labels         string   `json:"labels"`
	}
	if err := readJSONBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return
	}
	urls := normalizeKnowledgeImportURLs(append(req.URLs, req.Text))
	if len(urls) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "urls are required"})
		return
	}
	if req.MaxDepth < 0 || req.MaxDepth > 5 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "max_depth must be between 0 and 5"})
		return
	}
	sameDomainOnly := true
	if req.SameDomainOnly != nil {
		sameDomainOnly = *req.SameDomainOnly
	}
	principal := agentservice.Principal{TenantID: library.TenantID, UserID: library.OwnerID}
	job, admissionErr := s.admitUserJob(r, principal, "public_knowledge_import_urls", agentruntime.JobRecoveryPolicyReconcile, agentruntime.JobRetryPolicy{}, map[string]any{"library_id": library.ID, "urls": urls, "max_depth": req.MaxDepth, "same_domain_only": sameDomainOnly, "topic_hint": req.TopicHint, "labels": req.Labels}, func(ctx context.Context) (any, error) {
		return executeRecordedJobEffect(ctx, "knowledge.public.import.urls", map[string]any{"operation": "public_import_urls", "url_count": len(urls), "max_depth": req.MaxDepth, "library_id": library.ID}, true, func(ctx context.Context) (any, string, error) {
			store := s.knowledgeMgr.Store()
			labels := splitLabels(req.Labels)
			if req.MaxDepth == 0 {
				result := store.SaveURLs(ctx, knowledge.URLBatchSaveRequest{URLs: urls, OwnerID: library.OwnerID, TenantID: library.TenantID, TopicHint: req.TopicHint, Labels: labels})
				return sanitizeKnowledgeJobResult(s.svc.DataRoot(), result), knowledgeEffectResourceID(result), nil
			}
			results := make([]knowledge.DeepCrawlResult, 0, len(urls))
			for _, rawURL := range urls {
				result, err := knowledge.NewDeepCrawlEngine(store, nil).StartCrawl(ctx, knowledge.DeepCrawlRequest{SeedURL: rawURL, MaxDepth: req.MaxDepth, SameDomainOnly: sameDomainOnly, OwnerID: library.OwnerID, TenantID: library.TenantID, TopicHint: req.TopicHint, Labels: labels})
				if err != nil {
					if ctx.Err() != nil {
						return nil, knowledgeEffectResourceID(results), err
					}
					results = append(results, knowledge.DeepCrawlResult{Status: "failed", Failed: 1, Items: []knowledge.DeepCrawlItem{{URL: rawURL, Status: "failed", Error: err.Error()}}})
					continue
				}
				results = append(results, result)
			}
			result := map[string]any{"results": results}
			return sanitizeKnowledgeJobResult(s.svc.DataRoot(), result), knowledgeEffectResourceID(result), nil
		})
	})
	if admissionErr != nil {
		writeAsyncJobAdmissionError(w, admissionErr)
		return
	}
	if !job.IdempotentReplay && !(job.Status == asyncJobStatusFailed && job.ErrorCode == agentruntime.JobErrorCodePersistenceFailed) {
		s.recordPublicKnowledgeAudit(r, "admin.public_knowledge_import_urls", library, map[string]string{"job_id": job.ID, "url_count": strconv.Itoa(len(urls)), "max_depth": strconv.Itoa(req.MaxDepth)})
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"job_id": job.ID, "status": string(job.Status), "library": library, "url_count": len(urls), "max_depth": req.MaxDepth, "idempotent_replay": job.IdempotentReplay, "idempotency_digest": job.IdempotencyDigest, "request_digest": job.RequestDigest})
}

func (s *HTTPServer) handleAdminPublicKnowledgeImportFile(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminOwner(w, r) || !s.requireKnowledge(w) {
		return
	}
	library, ok := s.publicKnowledgeLibraryForRequest(w, r)
	if !ok {
		return
	}
	maxSize := knowledgeMaxUploadSize
	r.Body = http.MaxBytesReader(w, r.Body, knowledgeMultipartRequestLimit(maxSize))
	if err := r.ParseMultipartForm(maxSize); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "file too large or invalid multipart form"})
		return
	}
	tmpDir := filepath.Join(s.svc.DataRoot(), "knowledge", "tmp")
	uploads, err := saveKnowledgeMultipartFiles(r, tmpDir, "public-import-*", maxSize, maxKnowledgeUploadFiles)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return
	}
	topicHint := strings.TrimSpace(r.FormValue("topic_hint"))
	labels := strings.TrimSpace(r.FormValue("labels"))
	officeReadConfig, err := s.knowledgeOfficeReadConfigForPrincipal(r.Context(), agentservice.Principal{TenantID: library.TenantID, UserID: library.OwnerID})
	if err != nil {
		removeUploadedKnowledgeFiles(uploads)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load knowledge import policy"})
		return
	}
	uploadDigest, err := knowledgeUploadDigest(uploads)
	if err != nil {
		removeUploadedKnowledgeFiles(uploads)
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "failed to stage uploaded files"})
		return
	}
	principal := agentservice.Principal{TenantID: library.TenantID, UserID: library.OwnerID}
	job, admissionErr := s.admitUserJob(r, principal, "public_knowledge_import_file", agentruntime.JobRecoveryPolicyReconcile, agentruntime.JobRetryPolicy{}, map[string]any{"library_id": library.ID, "upload_digest": uploadDigest, "filenames": uploadedKnowledgeFileNames(uploads), "topic_hint": topicHint, "labels": labels}, func(ctx context.Context) (any, error) {
		return executeRecordedJobEffect(ctx, "knowledge.public.import.file", map[string]any{"operation": "public_import_file", "filenames": uploadedKnowledgeFileNames(uploads), "library_id": library.ID}, true, func(ctx context.Context) (any, string, error) {
			store := s.knowledgeMgr.Store()
			importReq := knowledge.DirectoryImportRequest{OwnerID: library.OwnerID, TenantID: library.TenantID, TopicHint: topicHint, Labels: splitLabels(labels), OfficeReadConfig: officeReadConfig}
			result, err := importKnowledgeUploadedFiles(ctx, store, uploads, tmpDir, maxSize, importReq)
			return sanitizeKnowledgeDirectoryImportResultForAPI(s.svc.DataRoot(), result), knowledgeEffectResourceID(result), err
		})
	})
	if admissionErr != nil {
		removeUploadedKnowledgeFiles(uploads)
		writeAsyncJobAdmissionError(w, admissionErr)
		return
	}
	if job.IdempotentReplay || (job.Status == asyncJobStatusFailed && job.ErrorCode == agentruntime.JobErrorCodePersistenceFailed) {
		// A replay still parses and stages its multipart body, but the canonical
		// worker owns the original paths. Never retain duplicate staging files.
		removeUploadedKnowledgeFiles(uploads)
	}
	if !job.IdempotentReplay && !(job.Status == asyncJobStatusFailed && job.ErrorCode == agentruntime.JobErrorCodePersistenceFailed) {
		s.recordPublicKnowledgeAudit(r, "admin.public_knowledge_import_file", library, map[string]string{"job_id": job.ID, "filename": uploads[0].Name, "file_count": strconv.Itoa(len(uploads))})
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"job_id": job.ID, "status": string(job.Status), "library": library, "filename": uploads[0].Name, "filenames": uploadedKnowledgeFileNames(uploads), "file_count": len(uploads), "idempotent_replay": job.IdempotentReplay, "idempotency_digest": job.IdempotencyDigest, "request_digest": job.RequestDigest})
}

func (s *HTTPServer) handleAdminKnowledgeStats(w http.ResponseWriter, r *http.Request) {
	if !s.requireKnowledge(w) {
		return
	}
	store := s.knowledgeMgr.Store()
	if store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "knowledge store is not configured"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	stats, err := store.Stats(ctx)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), fmt.Sprintf("stats failed: %v", err))})
		return
	}
	writeJSON(w, http.StatusOK, stats)
}

func (s *HTTPServer) handleAdminKnowledgeListSources(w http.ResponseWriter, r *http.Request) {
	if !s.requireKnowledge(w) {
		return
	}
	store := s.knowledgeMgr.Store()
	if store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "knowledge store is not configured"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	// Admin: no tenant/owner filter
	sources, err := store.ListSources(ctx, knowledge.ListSourcesOptions{IncludeDisabled: true})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), fmt.Sprintf("list sources failed: %v", err))})
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"sources": sanitizeKnowledgeSourcesForAPI(s.svc.DataRoot(), sources),
		"total":   len(sources),
	})
}

func (s *HTTPServer) handleAdminKnowledgeClearTenant(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminOwner(w, r) {
		return
	}
	if !s.requireKnowledge(w) {
		return
	}
	if err := requireDeleteConfirmation(r); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error())})
		return
	}
	tenantID := r.PathValue("tenantId")
	if tenantID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "tenantId is required"})
		return
	}
	store := s.knowledgeMgr.Store()
	if store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "knowledge store is not configured"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	deleted, err := store.DeleteSourcesByFilter(ctx, knowledge.ListSourcesOptions{
		TenantID: tenantID,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": redactSupportBundleText(s.svc.DataRoot(), fmt.Sprintf("clear tenant failed: %v", err))})
		return
	}
	_ = s.recordAdminAudit(r.Context(), "admin.knowledge_tenant_cleared", "knowledge", tenantID, map[string]string{"tenant_id": tenantID, "deleted": fmt.Sprint(deleted), "remote_ip": requestClientIP(r)})
	writeJSON(w, http.StatusOK, map[string]interface{}{"status": "cleared", "deleted": deleted})
}

// --- Helpers ---

func splitLabels(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	result := make([]string, 0, len(parts))
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			result = append(result, t)
		}
	}
	return result
}

func readJSONBody(r *http.Request, v interface{}) error {
	return readJSONBodyWithLimit(r, v, maxJSONBodyBytes)
}

func readJSONBodyWithLimit(r *http.Request, v interface{}, limit int64) error {
	body, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		return fmt.Errorf("read body: %w", err)
	}
	if int64(len(body)) > limit {
		return fmt.Errorf("request body too large")
	}
	if len(body) == 0 {
		return fmt.Errorf("empty request body")
	}
	return json.Unmarshal(body, v)
}

// --- Image asset endpoints ---

func (s *HTTPServer) handleKnowledgeImageThumbnail(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	s.serveKnowledgeImageAsset(w, r, p, "thumbnail")
}

func (s *HTTPServer) handleKnowledgeImagePreview(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	s.serveKnowledgeImageAsset(w, r, p, "preview")
}

func (s *HTTPServer) handleKnowledgeImageOriginal(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	s.serveKnowledgeImageAsset(w, r, p, "original")
}

func (s *HTTPServer) serveKnowledgeImageAsset(w http.ResponseWriter, r *http.Request, p agentservice.Principal, variant string) {
	if !s.requireKnowledge(w) {
		return
	}
	assetID := r.PathValue("assetId")
	if !knowledge.IsSafeImageAssetID(assetID) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "image not found"})
		return
	}
	store := s.knowledgeMgr.Store()
	if store == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "image not found"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	source, err := store.FindImageAssetSource(ctx, assetID)
	if err != nil || !s.canReadSource(ctx, source, p) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "image not found"})
		return
	}
	assets := store.ImageAssets()
	if assets == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "image assets not configured"})
		return
	}
	data, format, err := knowledge.ReadKnowledgeImageAsset(assets.BaseDir(), assetID, variant)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "image not found"})
		return
	}
	if !writeKnowledgeImageAssetBytes(w, r, data, format) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "image not found"})
		return
	}
}

func (s *HTTPServer) handleKnowledgeSourceThumbnail(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	if !s.requireKnowledge(w) {
		return
	}
	sourceID := r.PathValue("sourceId")
	if sourceID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "sourceId is required"})
		return
	}
	store := s.knowledgeMgr.Store()
	if store == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "image not found"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if !s.canReadKnowledgeImageSourceID(ctx, store, sourceID, p) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "thumbnail not found"})
		return
	}
	assets := store.ImageAssets()
	if assets == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "image assets not configured"})
		return
	}
	data, format, err := knowledge.ReadKnowledgeImageAsset(assets.BaseDir(), sourceID, "thumbnail")
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "thumbnail not found"})
		return
	}
	if !writeKnowledgeImageAssetBytes(w, r, data, format) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "thumbnail not found"})
	}
}

func (s *HTTPServer) handleKnowledgeSourceImage(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	if !s.requireKnowledge(w) {
		return
	}
	sourceID := r.PathValue("sourceId")
	if sourceID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "sourceId is required"})
		return
	}
	store := s.knowledgeMgr.Store()
	if store == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "image not found"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if !s.canReadKnowledgeImageSourceID(ctx, store, sourceID, p) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "image not found"})
		return
	}
	assets := store.ImageAssets()
	if assets == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "image assets not configured"})
		return
	}
	data, format, err := knowledge.ReadKnowledgeImageAsset(assets.BaseDir(), sourceID, "original")
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "original image not found"})
		return
	}
	if !writeKnowledgeImageAssetBytes(w, r, data, format) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "original image not found"})
	}
}

// writeKnowledgeImageAssetBytes writes only media that has already been read
// through knowledge's managed asset root. It deliberately does not reopen a
// cache pathname after validation, which would reintroduce a symlink/replace
// race between the asset boundary and HTTP response.
func writeKnowledgeImageAssetBytes(w http.ResponseWriter, r *http.Request, data []byte, format string) bool {
	contentType := knowledgeImageContentType(format)
	if r == nil || contentType == "" || len(data) == 0 {
		return false
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=86400")
	// ServeContent preserves normal static-file protocol behavior (HEAD,
	// Content-Length and byte ranges) while serving this already verified byte
	// slice. Unlike ServeFile it never reopens a mutable host pathname.
	http.ServeContent(w, r, "knowledge-image."+strings.ToLower(format), time.Time{}, bytes.NewReader(data))
	return true
}

func knowledgeImageContentType(format string) string {
	switch strings.ToLower(format) {
	case "png":
		return "image/png"
	case "jpg", "jpeg":
		return "image/jpeg"
	case "gif":
		return "image/gif"
	case "webp":
		return "image/webp"
	case "bmp":
		return "image/bmp"
	default:
		return ""
	}
}

func (s *HTTPServer) handleKnowledgeImportImage(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	if !s.requireKnowledge(w) {
		return
	}
	maxSize := knowledge.MaxKnowledgeImageAssetBytes
	if knowledgeMaxUploadSize > 0 && knowledgeMaxUploadSize < maxSize {
		maxSize = knowledgeMaxUploadSize
	}
	r.Body = http.MaxBytesReader(w, r.Body, knowledgeMultipartRequestLimitForFiles(maxSize, 1))
	if err := r.ParseMultipartForm(maxSize); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "file too large or invalid multipart form"})
		return
	}
	file, header, err := r.FormFile("image")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "image file is required (form field: image)"})
		return
	}
	defer file.Close()
	ext := strings.ToLower(filepath.Ext(header.Filename))
	if !knowledge.IsImageExt(ext) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("unsupported image format: %s", ext)})
		return
	}
	tmpBase := filepath.Join(s.svc.DataRoot(), "knowledge", "tmp")
	_ = os.MkdirAll(tmpBase, 0o755)
	reqTmpDir, err := os.MkdirTemp(tmpBase, "img-upload-*")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to create temp directory"})
		return
	}
	defer os.RemoveAll(reqTmpDir)
	safeName := filepath.Base(strings.TrimSpace(header.Filename))
	if safeName == "" || safeName == "." || safeName == string(filepath.Separator) || strings.HasPrefix(safeName, ".") {
		safeName = "image" + ext
	}
	tmpPath := filepath.Join(reqTmpDir, safeName)
	tmpFile, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to create temp file"})
		return
	}
	written, err := io.Copy(tmpFile, io.LimitReader(file, maxSize+1))
	if err != nil {
		tmpFile.Close()
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to save uploaded file"})
		return
	}
	if written > maxSize {
		tmpFile.Close()
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("image file is too large (max %d bytes)", maxSize)})
		return
	}
	tmpFile.Close()
	store := s.knowledgeMgr.Store()
	if store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "knowledge store is not configured"})
		return
	}
	title := strings.TrimSpace(r.FormValue("title"))
	if title == "" {
		title = strings.TrimSuffix(safeName, filepath.Ext(safeName))
	}
	officeReadConfig, err := s.knowledgeOfficeReadConfigForPrincipal(r.Context(), p)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load knowledge import policy"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	result, err := store.ImportFiles(ctx, knowledge.DirectoryImportRequest{
		RootPath:         reqTmpDir,
		OwnerID:          p.UserID,
		TenantID:         p.TenantID,
		TopicHint:        title,
		IncludeExts:      []string{ext},
		Recursive:        false,
		OfficeReadConfig: officeReadConfig,
	}, []string{tmpPath})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": fmt.Sprintf("import failed: %v", err)})
		return
	}
	for _, item := range result.Items {
		if item.Status == knowledge.ItemStatusImported && title != "" && strings.TrimSpace(item.SourceID) != "" {
			_, _ = store.UpdateSourceMetadata(ctx, knowledge.SourceUpdateRequest{
				ID:          item.SourceID,
				Title:       title,
				SourceTrust: -1,
			})
		}
	}
	result = sanitizeKnowledgeDirectoryImportResultForAPI(s.svc.DataRoot(), result)
	assetIDs := make([]string, 0, len(result.Items))
	media := make([]*knowledge.SearchResultMedia, 0, len(result.Items))
	for _, item := range result.Items {
		// Source IDs become model-visible image asset IDs in this response. Do
		// not normalize a persisted or future importer-provided value: a padded
		// token must not be reinterpreted as a different managed asset.
		if item.Status != knowledge.ItemStatusImported || !knowledge.IsSafeImageAssetID(item.SourceID) {
			continue
		}
		assetID := item.SourceID
		base := "/api/v1/knowledge/images/" + url.PathEscape(assetID)
		assetIDs = append(assetIDs, assetID)
		media = append(media, &knowledge.SearchResultMedia{
			AssetID:      assetID,
			ThumbnailURL: base + "/thumbnail",
			PreviewURL:   base + "/preview",
			OriginalURL:  base,
			Alt:          title,
			Caption:      title,
		})
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status":     result.Status,
		"imported":   result.ImportedFiles,
		"title":      title,
		"batch_id":   result.BatchID,
		"source_ids": assetIDs,
		"asset_ids":  assetIDs,
		"media":      media,
		"result":     result,
	})
}

func (s *HTTPServer) canReadKnowledgeSourceID(ctx context.Context, store *knowledge.SQLiteStore, sourceID string, p agentservice.Principal) bool {
	if store == nil {
		return false
	}
	source, err := store.GetSource(ctx, sourceID)
	if err != nil {
		return false
	}
	return s.canReadSource(ctx, source, p)
}

// canReadKnowledgeImageSourceID is for the legacy source-ID image aliases.
// Unlike the canonical /images/{assetId} endpoints, an alias identifies a
// standalone image source only; document-embedded assets must use their
// explicit opaque asset ID. This prevents a managed cache directory named
// after an otherwise unrelated source from becoming an image endpoint.
func (s *HTTPServer) canReadKnowledgeImageSourceID(ctx context.Context, store *knowledge.SQLiteStore, sourceID string, p agentservice.Principal) bool {
	if store == nil {
		return false
	}
	source, err := store.GetSource(ctx, sourceID)
	if err != nil || source.Kind != knowledge.SourceKindImage {
		return false
	}
	return s.canReadSource(ctx, source, p)
}
