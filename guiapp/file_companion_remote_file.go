package guiapp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib/websearch"
)

// The 打开 menu downloads a direct file URL into the companion folder and
// opens that local file. A GitHub blob page is HTML, so blob/ is rewritten
// to raw/ before the fetch. raw.githubusercontent.com is rewritten the same
// way: that host returns a Git LFS pointer, while github.com/raw follows the
// file. An arXiv id stays on FileCompanionOpenArxiv. HTML pages and video
// pages stay on FileCompanionOpenWebPage.

const companionRemoteFileURLMax = 8 * 1024

// companionRemoteFileProbeUA matches the browser identity the public
// downloader sends after a plain client is refused. A HEAD with the Go
// default agent is often answered 403, and a 403 must not be read as
// "the cached file is gone".
const companionRemoteFileProbeUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

// companionRemoteFileProbeHook replaces the HEAD check in tests. The real
// check dials the public network, which a test server cannot stand in for.
// The result only chooses reuse or download. It cannot delete the cache.
var companionRemoteFileProbeHook func(downloadURL string, size int64) (reuse bool)

// FileCompanionOpenRemoteFile downloads one public file URL and returns its
// local path. The companion window opens that path as a tab. A later open
// reuses the copy when a HEAD reports the same length, and downloads again
// when the length changed or HEAD cannot be trusted.
func (a *App) FileCompanionOpenRemoteFile(input string) (string, error) {
	downloadURL, name, ok := fileCompanionRemoteFileTarget(input)
	if !ok {
		return "", errors.New("请填写文件链接")
	}
	return a.saveCompanionRemoteFile(downloadURL, name)
}

// fileCompanionRemoteFileTarget is the URL to fetch and the file name to
// save. ok is false when the input is not a companion document URL.
func fileCompanionRemoteFileTarget(raw string) (downloadURL, name string, ok bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsRune(raw, 0) || len(raw) > companionRemoteFileURLMax {
		return "", "", false
	}
	if strings.ContainsAny(raw, " \t\r\n") {
		return "", "", false
	}
	if arxivIDFromInput(raw) != "" {
		return "", "", false
	}
	candidate := raw
	lower := strings.ToLower(candidate)
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		if strings.Contains(candidate, "://") || !strings.Contains(candidate, "/") {
			return "", "", false
		}
		candidate = "https://" + candidate
	}
	parsed, err := url.Parse(candidate)
	if err != nil || parsed == nil {
		return "", "", false
	}
	scheme := strings.ToLower(parsed.Scheme)
	if (scheme != "http" && scheme != "https") || parsed.Hostname() == "" {
		return "", "", false
	}
	fetch := rewriteCompanionViewerFileURL(parsed)
	if fetch == "" {
		fetch = directCompanionFileURL(parsed)
	}
	fetched, err := url.Parse(fetch)
	if err != nil || fetched == nil {
		return "", "", false
	}
	name = companionRemoteFileBase(fetched.EscapedPath())
	if !companionRemoteFileNameOK(name) {
		return "", "", false
	}
	return fetch, name, true
}

// rewriteCompanionViewerFileURL turns a file viewer page into the file
// itself. An empty string means the URL is already the file, or not a
// viewer this menu knows.
func rewriteCompanionViewerFileURL(u *url.URL) string {
	if u == nil {
		return ""
	}
	switch strings.ToLower(u.Hostname()) {
	case "github.com", "www.github.com":
		if raw := rewriteGitHubBlobFileURL(u); raw != "" {
			return raw
		}
	case "raw.githubusercontent.com":
		if raw := rewriteGitHubRawHostFileURL(u); raw != "" {
			return raw
		}
	}
	// "/-/blob/" is GitLab's own route, including a self-hosted site.
	return rewriteGitLabBlobFileURL(u)
}

// companionGitHubViewerQuery drops GitHub's blob viewer flag `plain`.
// Every other parameter stays, in its original order and encoding: a token
// on /raw/ is part of the request. Encode() would reorder and re-escape
// that token, so a query with no plain key is returned unchanged.
func companionGitHubViewerQuery(rawQuery string) string {
	if rawQuery == "" {
		return ""
	}
	values, err := url.ParseQuery(rawQuery)
	if err != nil || len(values["plain"]) == 0 {
		return rawQuery
	}
	parts := strings.Split(rawQuery, "&")
	kept := make([]string, 0, len(parts))
	for _, part := range parts {
		key := part
		if i := strings.IndexByte(part, '='); i >= 0 {
			key = part[:i]
		}
		decoded, decErr := url.QueryUnescape(key)
		if decErr != nil || decoded != "plain" {
			kept = append(kept, part)
		}
	}
	return strings.Join(kept, "&")
}

// rewriteGitHubBlobFileURL maps
// /owner/repo/blob/<ref>/<path> onto /owner/repo/raw/<ref>/<path>.
// The raw path follows GitHub's redirect, including Git LFS. A branch name
// may contain slashes, so the ref and the file path stay one suffix.
// The query is kept, except the viewer flag plain: a signed raw URL needs
// its token, and blob?plain=1 is the same file without that flag.
func rewriteGitHubBlobFileURL(u *url.URL) string {
	parts := strings.Split(strings.Trim(u.EscapedPath(), "/"), "/")
	if len(parts) < 5 || parts[0] == "" || parts[1] == "" {
		return ""
	}
	switch strings.ToLower(parts[2]) {
	case "blob", "raw":
	default:
		return ""
	}
	parts[2] = "raw"
	out := "https://github.com/" + strings.Join(parts, "/")
	if q := companionGitHubViewerQuery(u.RawQuery); q != "" {
		out += "?" + q
	}
	return out
}

// rewriteGitHubRawHostFileURL maps
// raw.githubusercontent.com/<owner>/<repo>/<ref>/<path> onto
// github.com/<owner>/<repo>/raw/<ref>/<path>. The ref may contain slashes.
func rewriteGitHubRawHostFileURL(u *url.URL) string {
	if u == nil || !strings.EqualFold(u.Hostname(), "raw.githubusercontent.com") {
		return ""
	}
	parts := strings.Split(strings.Trim(u.EscapedPath(), "/"), "/")
	if len(parts) < 4 || parts[0] == "" || parts[1] == "" || parts[len(parts)-1] == "" {
		return ""
	}
	out := "https://github.com/" + parts[0] + "/" + parts[1] + "/raw/" + strings.Join(parts[2:], "/")
	if q := companionGitHubViewerQuery(u.RawQuery); q != "" {
		out += "?" + q
	}
	return out
}

// rewriteGitLabBlobFileURL maps /-/blob/ onto /-/raw/. Nested groups stay
// in front of that marker. The host is kept so a self-hosted site is not
// sent to gitlab.com. gitlab.com itself is pinned to https on the apex.
func rewriteGitLabBlobFileURL(u *url.URL) string {
	if u == nil {
		return ""
	}
	escaped := u.EscapedPath()
	const blob = "/-/blob/"
	at := strings.Index(escaped, blob)
	if at < 0 {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		scheme = "https"
	}
	if host == "www.gitlab.com" || host == "gitlab.com" {
		host = "gitlab.com"
		scheme = "https"
	}
	if port := u.Port(); port != "" && !((scheme == "https" && port == "443") || (scheme == "http" && port == "80")) {
		host = host + ":" + port
	}
	out := scheme + "://" + host + escaped[:at] + "/-/raw/" + escaped[at+len(blob):]
	if q := u.RawQuery; q != "" {
		out += "?" + q
	}
	return out
}

// directCompanionFileURL is the fetch URL for a host that already serves
// the file. The query stays: a signed link needs it. The fragment does not.
func directCompanionFileURL(u *url.URL) string {
	clone := *u
	clone.Scheme = strings.ToLower(clone.Scheme)
	host := strings.ToLower(clone.Hostname())
	if port := clone.Port(); port != "" {
		clone.Host = host + ":" + port
	} else {
		clone.Host = host
	}
	clone.Fragment = ""
	clone.User = nil
	return clone.String()
}

// companionRemoteFileBase is the last path segment, safe as a Windows file
// name. A slash that appears only after decoding stays a separator, so the
// saved name is still one path segment.
func companionRemoteFileBase(escapedPath string) string {
	base := path.Base(strings.TrimSpace(escapedPath))
	if decoded, err := url.PathUnescape(base); err == nil {
		base = decoded
	}
	base = path.Base(base)
	if base == "" || base == "." || base == ".." {
		return ""
	}
	base = strings.Map(func(r rune) rune {
		switch r {
		case '<', '>', ':', '"', '/', '\\', '|', '?', '*':
			return '_'
		}
		if r < 0x20 {
			return -1
		}
		return r
	}, base)
	base = strings.Trim(base, ". ")
	if base == "" || base == "." || base == ".." {
		return ""
	}
	stem := base
	if dot := strings.LastIndex(base, "."); dot > 0 {
		stem = base[:dot]
	}
	switch strings.ToUpper(stem) {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		base = "_" + base
	}
	return limitCompanionRemoteFileName(base)
}

// limitCompanionRemoteFileName caps the name at 180 bytes without splitting
// a rune and without dropping the extension. A byte slice through a
// multibyte name is not a valid Windows file name.
func limitCompanionRemoteFileName(base string) string {
	const maxBytes = 180
	if len(base) <= maxBytes {
		return base
	}
	ext := path.Ext(base)
	if ext == base || len(ext) >= maxBytes {
		ext = ""
	}
	keep := maxBytes - len(ext)
	stem := base
	if ext != "" {
		stem = base[:len(base)-len(ext)]
	}
	if keep > len(stem) {
		keep = len(stem)
	}
	for keep > 0 && !utf8.RuneStart(stem[keep]) {
		keep--
	}
	cut := strings.TrimRight(stem[:keep], ". ")
	if cut == "" {
		cut = "file"
	}
	return cut + ext
}

// companionRemoteFileNameOK is companionSupportsFilename without HTML.
// An .html address is a page, opened by FileCompanionOpenWebPage.
func companionRemoteFileNameOK(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".html", ".htm", "":
		return false
	}
	return companionSupportsFilename(name)
}

func (a *App) saveCompanionRemoteFile(downloadURL, name string) (string, error) {
	if _, err := websearch.ValidatePublicHTTPURL(downloadURL); err != nil {
		return "", errors.New("这个地址不能下载")
	}
	dir, err := a.arxivPaperDir()
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(downloadURL))
	folder := filepath.Join(dir, "链接", hex.EncodeToString(sum[:8]))
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return "", errors.New("创建目录失败")
	}
	target := filepath.Join(folder, name)
	parent := context.Background()
	if a != nil && a.ctx != nil {
		parent = a.ctx
	}
	// A blob on main changes under the same URL. Reuse only when a HEAD says
	// the cached length still matches. A transport failure keeps the copy so
	// an offline open still works. The old file stays until the new body has
	// been checked: removing it first would lose the copy when the download
	// fails, and Windows refuses to rename onto a name that still exists.
	cached := companionRemoteFileReady(target, name, "")
	if cached {
		if companionRemoteFileStillCurrent(parent, downloadURL, companionRemoteFileSize(target)) {
			logFileCompanion("remote file reuse name=%s", name)
			return target, nil
		}
	} else {
		_ = os.Remove(target)
	}
	stageFile, err := os.CreateTemp(folder, "download-*.part")
	if err != nil {
		return "", errors.New("创建暂存文件失败")
	}
	staged := stageFile.Name()
	_ = stageFile.Close()
	_ = os.Remove(staged)
	defer func() {
		if _, statErr := os.Stat(staged); statErr == nil {
			_ = os.Remove(staged)
		}
	}()
	ctx, cancel := context.WithTimeout(parent, time.Duration(arxivDownloadTimeoutS)*time.Second+arxivDownloadSlack)
	defer cancel()
	// DocumentDownload keeps this user-initiated save on the same 100 MiB / 90s
	// budget as the arXiv menu. PublicNetworkOnly still strips headers and
	// blocks private hosts. Model web_fetch does not set the flag, so its
	// public cap stays 25 MiB / 60s.
	result, err := paperFetch(ctx, downloadURL, &websearch.FetchOptions{
		SavePath:                   staged,
		MaxBytes:                   maxWebFetchDownloadBytes,
		TimeoutS:                   arxivDownloadTimeoutS,
		DisableBrowserAuthFallback: true,
		DocumentDownload:           true,
	})
	if err != nil {
		sentence := companionRemoteFileErrorText(err)
		if sentence == "下载失败：找不到这个文件（404）" {
			_ = os.Remove(target)
			return "", errors.New(sentence)
		}
		if cached && companionRemoteFileReady(target, name, "") {
			logFileCompanion("remote file keep cached name=%s", name)
			return target, nil
		}
		return "", errors.New(sentence)
	}
	saved := staged
	contentType := ""
	if result != nil {
		if strings.TrimSpace(result.SavedTo) != "" {
			saved = strings.TrimSpace(result.SavedTo)
		}
		contentType = result.ContentType
	}
	if !companionRemoteFileReady(saved, name, contentType) {
		// Sniff the stage before deleting it. A page or an LFS pointer is
		// not a reason to drop a copy that already opened. Only a GET 404
		// deletes that copy.
		sentence := companionRemoteFileReject(saved, name, contentType)
		_ = os.Remove(saved)
		if cached && companionRemoteFileReady(target, name, "") {
			logFileCompanion("remote file keep cached name=%s", name)
			return target, nil
		}
		return "", errors.New(sentence)
	}
	// Windows will not rename onto a name that still exists. Move the cached
	// file aside first and put it back if the new name cannot be taken, so a
	// failed replace does not delete the only copy.
	var backup string
	if cached {
		backup = target + ".replacing"
		_ = os.Remove(backup)
		if err := os.Rename(target, backup); err != nil {
			_ = os.Remove(saved)
			if companionRemoteFileReady(target, name, "") {
				return target, nil
			}
			return "", errors.New("保存失败")
		}
	}
	if err := arxivRename(saved, target); err != nil {
		if backup != "" {
			_ = os.Rename(backup, target)
		}
		_ = os.Remove(saved)
		if companionRemoteFileReady(target, name, "") {
			return target, nil
		}
		return "", errors.New("保存失败")
	}
	if backup != "" {
		_ = os.Remove(backup)
	}
	host := ""
	if parsed, parseErr := url.Parse(downloadURL); parseErr == nil && parsed != nil {
		host = parsed.Hostname()
	}
	logFileCompanion("remote file host=%s name=%s", host, name)
	return target, nil
}

func companionRemoteFileReady(path, name, contentType string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() == 0 {
		return false
	}
	// An HTML page that mentions "%PDF-" in its first kilobyte is still a
	// page. The PDF check used to return before this sniff.
	if fileLooksLikeHTML(path) || fileLooksLikeGitLFSPointer(path) {
		return false
	}
	ext := strings.ToLower(filepath.Ext(name))
	if ext == ".pdf" {
		return fileIsPDF(path)
	}
	if paperContentTypeHTML(contentType) {
		return false
	}
	if companionRemoteZipExt(ext) && !fileHasZipHeader(path) {
		return false
	}
	return true
}

func companionRemoteFileReject(path, _, contentType string) string {
	if paperContentTypeHTML(contentType) || fileLooksLikeHTML(path) {
		return "下载失败：这个地址打开的是网页，不是文件"
	}
	return "下载失败：没有拿到文件"
}

func companionRemoteFileSize(path string) int64 {
	info, err := os.Stat(path)
	if err != nil {
		return -1
	}
	return info.Size()
}

// companionRemoteFileStillCurrent reports whether the cached file is still
// the one at downloadURL. A false result downloads again. HEAD never deletes
// the copy: a host can answer 404 to HEAD and still serve the GET.
func companionRemoteFileStillCurrent(ctx context.Context, downloadURL string, size int64) bool {
	if companionRemoteFileProbeHook != nil {
		return companionRemoteFileProbeHook(downloadURL, size)
	}
	status, length, err := companionRemoteFileHead(ctx, downloadURL)
	return companionRemoteReuseDecision(status, length, size, err)
}

func companionRemoteFileHead(ctx context.Context, downloadURL string) (int, int64, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	probeCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(probeCtx, http.MethodHead, downloadURL, nil)
	if err != nil {
		return 0, -1, err
	}
	req.Header.Set("User-Agent", companionRemoteFileProbeUA)
	resp, err := websearch.NewPublicHTTPClient(8 * time.Second).Do(req)
	if err != nil {
		return 0, -1, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	return resp.StatusCode, resp.ContentLength, nil
}

// companionRemoteReuseDecision is the HEAD result. A length match reuses the
// file. 404 and 410 do not: some servers reject HEAD and still serve GET, so
// only the download itself may remove the cache. A refusal or a transport
// error keeps the copy, because those do not prove the bytes changed and an
// offline open should still succeed. 405 means this host has no HEAD.
func companionRemoteReuseDecision(status int, contentLength, size int64, probeErr error) bool {
	if probeErr != nil {
		return true
	}
	switch status {
	case http.StatusNotModified:
		return true
	case http.StatusOK:
		if contentLength < 0 || size < 0 {
			return false
		}
		return contentLength == size
	case http.StatusNotFound, http.StatusGone, http.StatusMethodNotAllowed, http.StatusNotImplemented:
		return false
	default:
		return true
	}
}

func companionRemoteZipExt(ext string) bool {
	switch ext {
	case ".docx", ".docm", ".dotx", ".pptx", ".pptm", ".ppsx",
		".xlsx", ".xlsm", ".xlsb", ".ods", ".odt", ".odp":
		return true
	default:
		return false
	}
}

func fileLooksLikeHTML(path string) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	head, err := io.ReadAll(io.LimitReader(file, 512))
	if err != nil || len(head) == 0 {
		return false
	}
	head = bytes.TrimSpace(bytes.TrimPrefix(head, []byte{0xEF, 0xBB, 0xBF}))
	lower := bytes.ToLower(head)
	return bytes.HasPrefix(lower, []byte("<!doctype html")) || bytes.HasPrefix(lower, []byte("<html"))
}

func fileLooksLikeGitLFSPointer(path string) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	head, err := io.ReadAll(io.LimitReader(file, 80))
	if err != nil || len(head) == 0 {
		return false
	}
	head = bytes.TrimSpace(bytes.TrimPrefix(head, []byte{0xEF, 0xBB, 0xBF}))
	return bytes.HasPrefix(head, []byte("version https://git-lfs.github.com/spec/"))
}

func fileHasZipHeader(path string) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	var head [4]byte
	n, err := io.ReadFull(file, head[:])
	if err != nil || n < 4 {
		return false
	}
	switch {
	case head[0] == 'P' && head[1] == 'K' && head[2] == 3 && head[3] == 4:
		return true
	case head[0] == 'P' && head[1] == 'K' && head[2] == 5 && head[3] == 6:
		return true
	case head[0] == 'P' && head[1] == 'K' && head[2] == 7 && head[3] == 8:
		return true
	default:
		return false
	}
}

func companionRemoteFileErrorText(err error) string {
	if err == nil {
		return "下载失败"
	}
	what := strings.ToLower(arxivStripURL(err.Error()))
	switch {
	case strings.Contains(what, "not public"),
		strings.Contains(what, "non-public"),
		strings.Contains(what, "credentials"),
		strings.Contains(what, "only supports http"),
		strings.Contains(what, "host is required"):
		return "这个地址不能下载"
	case arxivStatusLooksNotFound(what):
		return "下载失败：找不到这个文件（404）"
	case arxivStatusLooksForbidden(what):
		return "下载失败：对方拒绝了这次下载"
	case strings.Contains(what, "exceeds max_bytes"):
		return "下载失败：文件太大"
	case strings.Contains(what, "timed out"),
		strings.Contains(what, "deadline exceeded"),
		strings.Contains(what, "context deadline"),
		strings.Contains(what, "timeout"):
		return "下载失败：连接超时，请稍后再试"
	default:
		return "下载失败"
	}
}
