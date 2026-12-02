package cloudagent

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	corebrowser "github.com/RapidAI/CodeClaw/corelib/browser"
	"github.com/RapidAI/CodeClaw/corelib/remote"
)

// cloudPreviewVisionMaxBytes matches the desktop vision attachment cap.
// A larger viewport PNG is scaled before it is stored or shown to the model.
const cloudPreviewVisionMaxBytes = 1_200_000

const cloudPreviewSeenNote = "预览图已附上。按图检查布局、间距、配色和样式是否生效。"
const cloudPreviewUnseenNote = "预览已在右侧打开。当前模型看不到画面，不要声称已经看过版式。"

// cloudVisualPreviewPromptSentence is the desktop visual-preview instruction.
// The cloud host cannot import guiapp, so the sentence is copied here.
const cloudVisualPreviewPromptSentence = "工具结果里附带了页面或幻灯片预览图时，按图改溢出、重叠、间距、配色和没生效的样式。幻灯片每次给 3 页；结果给出下一页页码时，先改这几页，再用同一 pptx 的 start_line（或 preview_pptx 的 slide_offset）继续看，直到最后一页。没有图就不要说已经看过版式。"

var pngMagic = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}

// cloudPreviewBrowser is the headless capture used for one coding turn.
// Tests replace it with agentHost.visualCapture and never start Chrome.
type cloudPreviewBrowser interface {
	ScreenshotURL(raw string) (string, error)
	Close()
}

func cloudVisualPreviewMiss() string {
	return "没有预览图（预览截图失败）。不要声称已经看过版式。"
}

func appendCloudPreviewNote(body, note string) string {
	note = strings.TrimSpace(note)
	if note == "" {
		return body
	}
	trimmed := strings.TrimSpace(body)
	if trimmed == "" {
		return note
	}
	return strings.TrimRight(body, "\n") + "\n" + note
}

// classifyCloudPreviewPage picks the page a write should capture.
// HTML, HTM, XHTML, and SVG are pages. A stylesheet or script uses
// index.html in the same directory, or the last page this turn already
// opened there. Anything else is not a preview.
func classifyCloudPreviewPage(abs, lastHTML string) string {
	abs = strings.TrimSpace(abs)
	if abs == "" {
		return ""
	}
	switch strings.ToLower(filepath.Ext(abs)) {
	case ".html", ".htm", ".xhtml", ".svg":
		return abs
	case ".css", ".js", ".mjs":
		index := filepath.Join(filepath.Dir(abs), "index.html")
		if info, err := os.Stat(index); err == nil && !info.IsDir() {
			return index
		}
		lastHTML = strings.TrimSpace(lastHTML)
		if lastHTML != "" && cloudPreviewSameDir(filepath.Dir(lastHTML), filepath.Dir(abs)) {
			if info, err := os.Stat(lastHTML); err == nil && !info.IsDir() {
				return lastHTML
			}
		}
		return ""
	default:
		return ""
	}
}

func cloudPreviewSameDir(a, b string) bool {
	aa, errA := filepath.Abs(a)
	bb, errB := filepath.Abs(b)
	if errA != nil || errB != nil {
		return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
	}
	return strings.EqualFold(aa, bb)
}

// CloseVisualPreview drops the turn's headless browser. RunLoop calls it
// when the turn returns. A second call is a no-op.
func (h *agentHost) CloseVisualPreview() {
	if h == nil {
		return
	}
	h.visualMu.Lock()
	browser := h.visualBrowser
	h.visualBrowser = nil
	h.visualMu.Unlock()
	if browser != nil {
		browser.Close()
	}
}

// renderPagePreview captures one viewport of the page a write affected.
// The PNG is stored outside the jail. A vision model receives it on the
// tool result. A model that cannot see images still gets the file id so
// the desktop can show the same picture. A failed shot does not fail the write.
func (h *agentHost) renderPagePreview(abs string) (note string, images []agent.ToolModelImage, id, page string) {
	target := classifyCloudPreviewPage(abs, h.lastHTML)
	if target == "" {
		return "", nil, "", ""
	}
	h.lastHTML = target
	page = canonicalArtifactRel(h.root, target)
	if page == "" {
		page = filepath.ToSlash(filepath.Base(target))
	}
	png, modelOK, err := h.shootPage(target)
	if err != nil {
		h.logPreview(page, err)
		return cloudVisualPreviewMiss(), nil, "", ""
	}
	id, err = h.saveVisualPreview(png)
	if err != nil {
		h.logPreview(page, err)
		return cloudVisualPreviewMiss(), nil, "", ""
	}
	if modelOK && h.cfg.SupportsVision {
		return cloudPreviewSeenNote, []agent.ToolModelImage{{
			MIME:    "image/png",
			Base64:  png,
			Purpose: agent.VisualPreviewImagePurpose,
		}}, id, page
	}
	return cloudPreviewUnseenNote, nil, id, page
}

func (h *agentHost) logPreview(page string, err error) {
	id := ""
	if h != nil && h.inst != nil {
		id = h.inst.meta.ID
	}
	slog.Warn("cloudagent visual preview",
		slog.String("instance", id),
		slog.String("page", page),
		slog.Any("err", err))
}

func (h *agentHost) shootPage(pageAbs string) (string, bool, error) {
	entryURL, done, err := startCloudPreviewServer(filepath.Dir(pageAbs), filepath.Base(pageAbs))
	if err != nil {
		return "", false, err
	}
	defer done()
	var raw string
	if h.visualCapture != nil {
		raw, err = h.visualCapture(entryURL)
	} else {
		raw, err = h.captureHeadless(entryURL)
	}
	if err != nil {
		return "", false, err
	}
	return shrinkCloudPreviewPNG(raw, cloudPreviewVisionMaxBytes, serveFileMaxBytes)
}

// captureHeadless reuses one browser for the turn and retries a failed
// shot once with a fresh process. Tests set visualCapture and do not call this.
func (h *agentHost) captureHeadless(entryURL string) (string, error) {
	shot, err := h.screenshotOnce(entryURL)
	if err == nil {
		return shot, nil
	}
	h.CloseVisualPreview()
	return h.screenshotOnce(entryURL)
}

func (h *agentHost) screenshotOnce(entryURL string) (string, error) {
	browser, err := h.previewBrowser()
	if err != nil {
		return "", err
	}
	return browser.ScreenshotURL(entryURL)
}

func (h *agentHost) previewBrowser() (cloudPreviewBrowser, error) {
	h.visualMu.Lock()
	defer h.visualMu.Unlock()
	if h.visualBrowser != nil {
		return h.visualBrowser, nil
	}
	started, err := corebrowser.StartPrivateHeadless()
	if err != nil {
		return nil, err
	}
	h.visualBrowser = started
	return started, nil
}

// shrinkCloudPreviewPNG scales an oversized viewport until it fits the
// vision cap, or until another pass no longer shrinks it. A picture that
// is still over the vision cap but within the file cap is kept for the
// desktop and must not be attached to the model. A picture over the file
// cap is dropped.
func shrinkCloudPreviewPNG(b64 string, visionMax, serveMax int) (string, bool, error) {
	if visionMax <= 0 || serveMax <= 0 {
		return "", false, errors.New("预览截图失败")
	}
	current := strings.TrimSpace(b64)
	raw, err := base64.StdEncoding.DecodeString(current)
	if err != nil || !pngMagicOK(raw) {
		return "", false, errors.New("预览截图失败")
	}
	for attempt := 0; attempt < 4 && len(raw) > visionMax; attempt++ {
		smaller, shrinkErr := remote.DownsizeScreenshotBase64(current, visionMax)
		if shrinkErr != nil {
			break
		}
		next, decodeErr := base64.StdEncoding.DecodeString(strings.TrimSpace(smaller))
		if decodeErr != nil || !pngMagicOK(next) || len(next) >= len(raw) {
			break
		}
		raw = next
		current = strings.TrimSpace(smaller)
	}
	if len(raw) > serveMax {
		return "", false, errors.New("预览截图失败")
	}
	return current, len(raw) <= visionMax, nil
}

func pngMagicOK(raw []byte) bool {
	return len(raw) >= len(pngMagic) && string(raw[:len(pngMagic)]) == string(pngMagic)
}

// saveVisualPreview writes the PNG next to the instance, not inside the
// workspace jail, so git_commit cannot stage it. The id is the first 16
// hex chars of the content hash. Identical bytes reuse the file.
func (h *agentHost) saveVisualPreview(b64 string) (string, error) {
	if h == nil || h.inst == nil || strings.TrimSpace(h.inst.dir) == "" {
		return "", errors.New("预览截图失败")
	}
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || !pngMagicOK(raw) {
		return "", errors.New("预览截图失败")
	}
	sum := sha256.Sum256(raw)
	id := hex.EncodeToString(sum[:8])
	if !cloudVisualPreviewID(id) {
		return "", errors.New("预览截图失败")
	}
	dir := filepath.Join(h.inst.dir, "visual-preview")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	dest := filepath.Join(dir, id+".png")
	info, statErr := os.Lstat(dest)
	switch {
	case statErr == nil && info.Mode().IsRegular() && info.Size() == int64(len(raw)):
		return id, nil
	case statErr == nil:
		// The name is a content hash. A shorter file, or a non-regular
		// name, is not the picture just captured.
		if err := os.Remove(dest); err != nil && !os.IsNotExist(err) {
			return "", err
		}
	case !os.IsNotExist(statErr):
		return "", statErr
	}
	if err := os.WriteFile(dest, raw, 0o600); err != nil {
		return "", err
	}
	return id, nil
}

func cloudVisualPreviewID(id string) bool {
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

// serveVisualPreview returns one saved page shot. The id is a content
// key, not a path. The file lives outside the jail and is not a produced artifact.
func (rt *Runtime) serveVisualPreview(inst *instance, id string) (json.RawMessage, error) {
	id = strings.TrimSpace(id)
	if inst == nil || !cloudVisualPreviewID(id) {
		return nil, errors.New("预览图无效")
	}
	path := filepath.Join(inst.dir, "visual-preview", id+".png")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > serveFileMaxBytes {
		return nil, errors.New("没有找到这张预览图")
	}
	raw, err := os.ReadFile(path)
	if err != nil || !pngMagicOK(raw) || int64(len(raw)) > serveFileMaxBytes {
		return nil, errors.New("没有找到这张预览图")
	}
	return json.Marshal(map[string]any{
		"mime":        "image/png",
		"data_base64": base64.StdEncoding.EncodeToString(raw),
	})
}

// startCloudPreviewServer serves one page directory on 127.0.0.1 for a
// single screenshot. The token is a capability and must not be written
// into the model note. The caller closes the server when the shot returns.
func startCloudPreviewServer(root, entryName string) (entryURL string, done func(), err error) {
	token, err := cloudPreviewToken()
	if err != nil {
		return "", nil, err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, err
	}
	srv := &http.Server{
		Handler:           newCloudPreviewHandler(root, token),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() { _ = srv.Serve(ln) }()
	entryURL = fmt.Sprintf("http://%s/v/%s/%s", ln.Addr().String(), token, url.PathEscape(entryName))
	return entryURL, func() { _ = srv.Close() }, nil
}

func cloudPreviewToken() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func newCloudPreviewHandler(root, token string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method", http.StatusMethodNotAllowed)
			return
		}
		rel, ok := cloudPreviewRel(r.URL.EscapedPath(), token)
		if !ok || rel == "" || strings.HasSuffix(rel, "/") {
			http.NotFound(w, r)
			return
		}
		full, err := cloudPreviewSafePath(root, rel)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		info, err := os.Lstat(full)
		if err != nil || !info.Mode().IsRegular() {
			http.NotFound(w, r)
			return
		}
		file, err := os.Open(full)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer file.Close()
		http.ServeContent(w, r, info.Name(), info.ModTime(), file)
	})
}

func cloudPreviewRel(escaped, token string) (string, bool) {
	const marker = "/v/"
	if !strings.HasPrefix(escaped, marker) {
		return "", false
	}
	rest := strings.TrimPrefix(escaped, marker)
	tokenPart, rel, ok := strings.Cut(rest, "/")
	if !ok || subtle.ConstantTimeCompare([]byte(tokenPart), []byte(token)) != 1 {
		return "", false
	}
	return rel, true
}

// cloudPreviewSafePath resolves one request onto a file inside the page
// directory. Encoded dots, backslash, and a cleaned parent segment are rejected.
func cloudPreviewSafePath(root, rel string) (string, error) {
	rel = strings.TrimPrefix(strings.TrimSpace(rel), "/")
	if rel == "" || strings.ContainsAny(rel, "\\\x00") || strings.Contains(rel, "..") {
		return "", os.ErrPermission
	}
	if strings.Contains(strings.ToLower(rel), "%2e%2e") {
		return "", os.ErrPermission
	}
	decoded, err := url.PathUnescape(rel)
	if err != nil || strings.Contains(decoded, "..") || strings.ContainsAny(decoded, "\\\x00") {
		return "", os.ErrPermission
	}
	cleaned := strings.TrimPrefix(path.Clean("/"+decoded), "/")
	if cleaned == "" || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", os.ErrPermission
	}
	full := filepath.Clean(filepath.Join(root, filepath.FromSlash(cleaned)))
	relBack, err := filepath.Rel(filepath.Clean(root), full)
	if err != nil || relBack == "." || relBack == ".." || strings.HasPrefix(relBack, ".."+string(os.PathSeparator)) {
		return "", os.ErrPermission
	}
	return full, nil
}

// cloudEventVisualPreview reads the page-shot address out of one progress
// line. The id and page are the only fields the desktop needs. A failed
// write and a non-picture page are not addresses.
func cloudEventVisualPreview(text string) (id, page string, ok bool) {
	text = strings.TrimSpace(text)
	payload := strings.TrimSpace(strings.TrimPrefix(text, cloudCodingEventPrefix))
	if payload == "" || payload == text || payload[0] != '{' {
		return "", "", false
	}
	var body struct {
		Event   string `json:"event"`
		Detail  string `json:"detail"`
		Outcome string `json:"outcome"`
		Visual  *struct {
			ID   string `json:"id"`
			Page string `json:"page"`
		} `json:"visual_preview"`
	}
	if err := json.Unmarshal([]byte(payload), &body); err != nil || body.Visual == nil {
		return "", "", false
	}
	if body.Event != "tool_finished" || strings.TrimSpace(body.Detail) != "write_file" {
		return "", "", false
	}
	if strings.EqualFold(strings.TrimSpace(body.Outcome), "failed") {
		return "", "", false
	}
	id = strings.ToLower(strings.TrimSpace(body.Visual.ID))
	page = strings.TrimSpace(strings.TrimPrefix(body.Visual.Page, "./"))
	if !cloudVisualPreviewID(id) || page == "" || strings.HasSuffix(strings.ToLower(page), ".preview.png") {
		return "", "", false
	}
	return id, page, true
}

// cloudVisualPreviewRef is the address of one saved page picture.
// The progress tail does not carry it once the row ages out.
type cloudVisualPreviewRef struct {
	ID   string `json:"id"`
	Page string `json:"page"`
}

// latestCloudVisualPreviews keeps the newest picture for each page, in
// first-seen page order. A later write of the same page replaces the id.
func latestCloudVisualPreviews(texts []string) []cloudVisualPreviewRef {
	order := make([]string, 0)
	latest := make(map[string]cloudVisualPreviewRef)
	for _, text := range texts {
		id, page, ok := cloudEventVisualPreview(text)
		if !ok {
			continue
		}
		if _, seen := latest[page]; !seen {
			order = append(order, page)
		}
		latest[page] = cloudVisualPreviewRef{ID: id, Page: page}
	}
	if len(order) == 0 {
		return nil
	}
	out := make([]cloudVisualPreviewRef, 0, len(order))
	for _, page := range order {
		out = append(out, latest[page])
	}
	return out
}

// noteCloudVisualPreview records one progress line's picture. The same
// page keeps its latest id and its place in the list.
func noteCloudVisualPreview(shots []cloudVisualPreviewRef, text string) []cloudVisualPreviewRef {
	id, page, ok := cloudEventVisualPreview(text)
	if !ok {
		return shots
	}
	for i := range shots {
		if shots[i].Page == page {
			shots[i].ID = id
			return shots
		}
	}
	return append(shots, cloudVisualPreviewRef{ID: id, Page: page})
}
