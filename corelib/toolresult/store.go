// Package toolresult provides dual-view tool outputs:
//
//   - Runtime view: full raw result persisted on disk (handle).
//   - Provider view: compact preview sent back to the model.
//
// This is the MaClaw counterpart to OpenSquilla-style tool compression:
// large logs/pages stay available without flooding the context window.
package toolresult

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/RapidAI/CodeClaw/corelib/fileutil"
	"github.com/RapidAI/CodeClaw/corelib/maclawpath"
)

// Handle identifies a spilled full tool result on disk.
type Handle struct {
	ID            string    `json:"id"`
	Path          string    `json:"path"`
	ToolName      string    `json:"tool_name,omitempty"`
	SessionKey    string    `json:"session_key,omitempty"`
	OriginalBytes int       `json:"original_bytes"`
	PreviewBytes  int       `json:"preview_bytes"`
	CreatedAt     time.Time `json:"created_at"`
	// Encrypted marks handles whose on-disk payload is sealed with the store
	// key (AES-256-GCM). Read/Resolve handle decryption transparently.
	Encrypted bool `json:"encrypted,omitempty"`
}

// Projection is the dual-view result after Project.
type Projection struct {
	// Preview is the model-visible text (may include a handle footer).
	Preview string `json:"preview"`
	// Handle is non-nil when the full raw content was spilled to disk.
	Handle *Handle `json:"handle,omitempty"`
	// Spilled is true when Preview is a compact view of a stored full result.
	Spilled bool `json:"spilled"`
}

// ProjectOptions configures dual-view projection.
type ProjectOptions struct {
	// ToolName is the tool that produced Content (for metadata / footer).
	ToolName string
	// SessionKey isolates spilled files per user/session (optional).
	SessionKey string
	// Content is the full runtime tool result.
	Content string
	// Preview is the model-bound compact text. When empty, a default head/tail
	// truncation of Content is used with Limit.
	Preview string
	// Limit is the maximum preview size used when Preview is empty. Default 4096.
	Limit int
	// MinSpillBytes only spills when Content is at least this large.
	// Default: same as Limit (spill only when truncated).
	MinSpillBytes int
	// Root overrides the storage directory. Empty uses maclawpath.ToolResultsDir().
	Root string
	// ForceSpill stores Content even when Preview equals Content.
	ForceSpill bool
	// IncludeHandleFooter appends the model-facing read-back handle to Preview.
	// Nil defaults to true. Set false for preview-only compatibility helpers;
	// the full content is still spilled and Projection.Handle remains available.
	IncludeHandleFooter *bool
	// Encrypt seals the spilled payload at rest. Project additionally forces
	// encryption for tools flagged by isEncryptedToolResult.
	Encrypt bool
}

// Project builds a provider preview and optionally spills the full content.
//
// Spill happens when Content is longer than Preview (caller already truncated),
// or when ForceSpill is set, or when Preview is empty and Content exceeds Limit.
func Project(opts ProjectOptions) (Projection, error) {
	content := opts.Content
	if content == "" {
		return Projection{Preview: opts.Preview}, nil
	}

	limit := opts.Limit
	if limit <= 0 {
		limit = 4096
	}
	minSpill := opts.MinSpillBytes
	if minSpill <= 0 {
		minSpill = limit
	}

	includeFooter := opts.IncludeHandleFooter == nil || *opts.IncludeHandleFooter
	// Reserve the handle footer before the first cut. Building a preview at the
	// full limit and then shrinking it again inserts a second "已截断" marker
	// that cites the first preview ("共 4096 字节") and drops the middle of
	// that preview. Content that already fits in limit is returned whole, with
	// no footer and no spill.
	previewLimit := limit
	if includeFooter && len(content) > limit {
		if reserve := handleFooterReserve(opts.ToolName, len(content), limit); reserve > 0 && reserve < limit {
			previewLimit = limit - reserve
		}
	}
	preview := opts.Preview
	// An empty preview is built here. A caller preview that is the untouched
	// content, or that is already larger than the budget, must be cut once
	// as well. Leaving it unchanged ignored Limit and skipped the spill.
	if preview == "" || len(preview) > previewLimit || (preview == content && len(content) > previewLimit) {
		preview = StructuredPreview(opts.ToolName, content, previewLimit)
	}

	shouldSpill := opts.ForceSpill ||
		(len(content) >= minSpill && (len(preview) < len(content) || preview != content))
	if !shouldSpill {
		RecordProjection(opts.ToolName, len(content), len(preview), false)
		return Projection{Preview: preview}, nil
	}

	handle, err := Spill(SpillOptions{
		ToolName:   opts.ToolName,
		SessionKey: opts.SessionKey,
		Content:    content,
		Root:       opts.Root,
		// Tools flagged as sensitive (currently: database) always spill
		// encrypted, regardless of which projection path triggered the spill.
		Encrypt: opts.Encrypt || isEncryptedToolResult(opts.ToolName),
	})
	if err != nil {
		// Spill failure must not break the agent turn — return preview only.
		RecordProjection(opts.ToolName, len(content), len(preview), false)
		return Projection{Preview: preview}, err
	}
	handle.PreviewBytes = len(preview)
	modelPreview := preview
	if includeFooter {
		preview = fitPreviewWithHandleFooter(preview, handle, limit)
		handle.PreviewBytes = len(preview)
		modelPreview = appendHandleFooter(preview, handle)
	}
	out := Projection{
		Preview: modelPreview,
		Handle:  handle,
		Spilled: true,
	}
	RecordProjection(opts.ToolName, len(content), len(out.Preview), true)
	return out, nil
}

// SpillOptions configures raw content persistence.
type SpillOptions struct {
	ToolName   string
	SessionKey string
	Content    string
	Root       string
	// Encrypt seals the payload with the store key (AES-256-GCM). Project
	// forces this for tools flagged by isEncryptedToolResult; direct Spill
	// callers can opt in explicitly.
	Encrypt bool
}

// SessionDirectoryName returns the opaque on-disk namespace for a session key.
// Hosts may use it for diagnostics; models should only see handle IDs.
func SessionDirectoryName(sessionKey string) string {
	raw := strings.TrimSpace(sessionKey)
	if raw == "" {
		return ""
	}
	segment := sanitizePathSegment(raw)
	// Preserve the historical directory for common portable owner IDs. Other
	// values get an additional stable digest so case-insensitive filesystems,
	// Windows device names, and Unicode normalization cannot merge owners.
	if sessionKey == raw && segment == raw && isPortableSessionSegment(raw) && !isWindowsDeviceName(raw) && len(raw) <= maxSessionSegmentBytes {
		return raw
	}
	return hashedSessionSegment(segment, sessionKey)
}

// Spill writes full content to disk and returns a handle.
func Spill(opts SpillOptions) (*Handle, error) {
	root := strings.TrimSpace(opts.Root)
	if root == "" {
		root = maclawpath.ToolResultsDir()
	}
	session := SessionDirectoryName(opts.SessionKey)
	if session == "" {
		session = "default"
	}
	dir := filepath.Join(root, session)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("toolresult: mkdir: %w", err)
	}

	id, err := newHandleID(opts.ToolName)
	if err != nil {
		return nil, err
	}
	payload := []byte(opts.Content)
	suffix := ".txt"
	if opts.Encrypt {
		key, err := storeKey(root)
		if err != nil {
			return nil, err
		}
		payload, err = encryptPayload(key, payload)
		if err != nil {
			return nil, fmt.Errorf("toolresult: encrypt: %w", err)
		}
		suffix = encryptedSuffix
	}
	path := filepath.Join(dir, id+suffix)
	if err := fileutil.AtomicWriteFile(path, payload, 0o600); err != nil {
		return nil, fmt.Errorf("toolresult: write: %w", err)
	}
	invalidateStoreStats(root)

	return &Handle{
		ID:            id,
		Path:          path,
		ToolName:      strings.TrimSpace(opts.ToolName),
		SessionKey:    opts.SessionKey,
		OriginalBytes: len(opts.Content),
		CreatedAt:     time.Now().UTC(),
		Encrypted:     opts.Encrypt,
	}, nil
}

// CopyHandleToSession places an existing spill in another session directory
// under the same id. Spill always allocates a new id; calling it to "copy"
// would leave the footer the model already has pointing at the old file, so
// the next read misses and copies again. The store key belongs to the root,
// so the stored bytes are copied unchanged, including an encrypted file.
// A destination file that already exists is left untouched. The other suffix
// of the same id must not already be a readable file: Resolve opens .txt
// before .enc, so a footer for this id would otherwise read a different body.
// An empty session is only default/. Other session directories are not searched.
func CopyHandleToSession(id, fromSession, toSession, root string) error {
	id = NormalizeHandleID(id)
	if id == "" || id == "x" {
		return fmt.Errorf("toolresult: invalid id")
	}
	rootAbs, err := storeRoot(root)
	if err != nil {
		return err
	}
	src, err := resolveSessionHandle(rootAbs, id, fromSession)
	if err != nil {
		return err
	}
	suffix, err := handleFileSuffix(src)
	if err != nil {
		return err
	}
	destDirName := SessionDirectoryName(toSession)
	if destDirName == "" {
		destDirName = "default"
	}
	destDir := filepath.Join(rootAbs, destDirName)
	dest := filepath.Join(destDir, id+suffix)
	sibling := filepath.Join(destDir, id+otherHandleSuffix(suffix))
	if !isUnderRoot(destDir, dest) || !isUnderRoot(rootAbs, dest) ||
		!isUnderRoot(destDir, sibling) || !isUnderRoot(rootAbs, sibling) {
		return fmt.Errorf("toolresult: copy destination escaped the session store")
	}
	if err := rejectShadowingHandleSuffix(sibling); err != nil {
		return err
	}
	if filepath.Clean(src) == filepath.Clean(dest) {
		return nil
	}
	if exists, err := regularStoreFile(dest); err != nil {
		return err
	} else if exists {
		return nil
	}
	data, err := readHandleFileBytes(rootAbs, src, fromSession)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return fmt.Errorf("toolresult: mkdir: %w", err)
	}
	if err := validateResolvedStorePath(rootAbs, destDir, toSession); err != nil {
		return err
	}
	if err := rejectShadowingHandleSuffix(sibling); err != nil {
		return err
	}
	if exists, err := regularStoreFile(dest); err != nil {
		return err
	} else if exists {
		return nil
	}
	if err := writeNewStoreFile(dest, data); err != nil {
		if os.IsExist(err) {
			// The name was claimed by someone else. Only a regular file is a
			// finished spill. A directory or symlink must not become a footer.
			exists, statErr := regularStoreFile(dest)
			if statErr != nil {
				return statErr
			}
			if exists {
				if err := rejectShadowingHandleSuffix(sibling); err != nil {
					return err
				}
				return nil
			}
		}
		return err
	}
	invalidateStoreStats(rootAbs)
	return rejectShadowingHandleSuffix(sibling)
}

func otherHandleSuffix(suffix string) string {
	if suffix == ".txt" {
		return encryptedSuffix
	}
	return ".txt"
}

// rejectShadowingHandleSuffix fails when path is a file Resolve would open.
// Resolve tries id.txt and then id.enc, and skips directories. A directory
// at the other suffix does not hide the copy. A readable file does: the
// footer id would return that body instead of the spill just published.
func rejectShadowingHandleSuffix(path string) error {
	st, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("toolresult: stat: %w", err)
	}
	if st.IsDir() {
		return nil
	}
	return fmt.Errorf("toolresult: handle id resolves to another suffix")
}

// resolveSessionHandle opens one session. An empty session is default/ only.
// Resolve with an empty session also walks every other directory; this copy
// must not do that.
func resolveSessionHandle(rootAbs, id, sessionKey string) (string, error) {
	if strings.TrimSpace(sessionKey) == "" {
		return resolveDefaultSessionHandle(rootAbs, id)
	}
	return Resolve(id, "", sessionKey, rootAbs)
}

func handleFileSuffix(path string) (string, error) {
	switch {
	case strings.HasSuffix(path, encryptedSuffix):
		return encryptedSuffix, nil
	case strings.HasSuffix(path, ".txt"):
		return ".txt", nil
	default:
		return "", fmt.Errorf("toolresult: unexpected handle suffix")
	}
}

func regularStoreFile(path string) (bool, error) {
	st, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, fmt.Errorf("toolresult: stat: %w", err)
	}
	if !st.Mode().IsRegular() {
		return false, fmt.Errorf("toolresult: path is not a regular file")
	}
	return true, nil
}

// readHandleFileBytes returns the stored bytes. It does not decrypt: the
// caller copies those bytes into a directory of the same store.
func readHandleFileBytes(rootAbs, path, sessionKey string) ([]byte, error) {
	if err := validateResolvedStorePath(rootAbs, path, sessionKey); err != nil {
		return nil, err
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("toolresult: open: %w", err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("toolresult: stat open file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("toolresult: path is not a regular file")
	}
	if info.Size() < 0 || info.Size() > maxEncryptedFileBytes {
		return nil, fmt.Errorf("toolresult: handle exceeds the %d byte limit", maxEncryptedFileBytes)
	}
	if err := validateResolvedStorePath(rootAbs, path, sessionKey); err != nil {
		return nil, err
	}
	current, err := os.Stat(path)
	if err != nil || !os.SameFile(info, current) {
		return nil, fmt.Errorf("toolresult: file changed during open")
	}
	data := make([]byte, info.Size())
	if _, err := io.ReadFull(file, data); err != nil {
		return nil, fmt.Errorf("toolresult: read: %w", err)
	}
	return data, nil
}

// linkNewStoreFile publishes a finished temp under path. A hard link fails
// when path already exists, so it cannot replace a same-id file. Tests
// replace it to force the no-replace fallback.
var linkNewStoreFile = os.Link

// writeNewStoreFile publishes data only when path is absent.
// os.Rename is not the fallback: Unix rename replaces the destination, and
// Go's Windows rename uses MOVEFILE_REPLACE_EXISTING. Checking with Lstat
// and then renaming still loses to a file created in between. The fallback
// publish fails when the name is taken.
func writeNewStoreFile(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-handle-*")
	if err != nil {
		return fmt.Errorf("toolresult: create copy: %w", err)
	}
	tmpPath := tmp.Name()
	keep := false
	defer func() {
		if !keep {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("toolresult: write copy: %w", err)
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("toolresult: chmod copy: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("toolresult: sync copy: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("toolresult: close copy: %w", err)
	}
	if err := linkNewStoreFile(tmpPath, path); err != nil {
		if os.IsExist(err) {
			return os.ErrExist
		}
		if pubErr := publishExclusive(tmpPath, path); pubErr != nil {
			if os.IsExist(pubErr) || exclusiveCollision(pubErr) {
				return os.ErrExist
			}
			return fmt.Errorf("toolresult: publish copy: %w", pubErr)
		}
		keep = true
		return nil
	}
	return nil
}

// ReadFile returns the full spilled content at path, decrypting encrypted
// handles transparently.
// Path must resolve under the tool_results store (unless Root is overridden via
// Resolve/Read). Prefer Read() for model-facing partial re-reads.
func ReadFile(path string) (string, error) {
	abs, err := Resolve("", path, "", "")
	if err != nil {
		return "", err
	}
	keyRoot, err := storeRootForKey("")
	if err != nil {
		return "", err
	}
	data, err := readStoreFile(keyRoot, abs)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// DefaultPreview builds a head/tail preview within limit bytes.
func DefaultPreview(s string, limit int) string {
	if limit <= 0 {
		limit = 4096
	}
	if len(s) <= limit {
		return s
	}
	sep := fmt.Sprintf("\n\n... (已截断，共 %d 字节) ...\n\n", len(s))
	budget := limit - len(sep)
	if budget < 64 {
		return utf8Prefix(s, limit)
	}
	headLen := budget * 2 / 3
	tailLen := budget - headLen
	return utf8Prefix(s, headLen) + sep + utf8Suffix(s, tailLen)
}

// HandleFooterMarker introduces the model-facing read-back footer appended to
// a spilled preview. The host can append more than one footer at the end of
// a tool result: the result's own spill, then the spill of an oversized
// argument body. Truncation keeps that trailing run. A copy of the marker
// inside the result is body text, not a host pointer.
const HandleFooterMarker = "[tool_result_handle]"

const (
	// handleFooterHintGeneric is the spill footer for tools whose handle
	// holds the whole formatted output.
	handleFooterHintGeneric = "hint: 完整结果已落盘。需要细节时用 read_tool_result(id=...) 读取一页，不要传 limit。若返回 truncated: true，再把 offset 设为结果里 next_offset 那一行的整数继续，不要重复同一个 offset。勿要求模型复述全文。"
	// handleFooterHintFetch replaces it for a web_fetch spill whose preview
	// ends with the fetch continuation trailer: the spill holds only the
	// FIRST fetched window, and "完整结果已落盘" is exactly the promise that
	// sent the 2026-12-18 explorer paging read_tool_result for a remainder
	// this handle never held. Content past the window must come from
	// web_fetch itself.
	handleFooterHintFetch = "hint: 这是 web_fetch 的落盘结果，只含第一次抓取的窗口（结果页脚标 has_more: true）。细节回读用 read_tool_result(id=...)，不要传 limit；窗口之后的网页内容 read_tool_result 读不到，要用 web_fetch 本身续读：同一个 url 加 offset=<页脚 next_offset 那一行的整数>。勿要求模型复述全文。"
)

// handleFooterHint picks the footer hint line. A web_fetch preview that
// ends with the fetch continuation trailer gets the fetch-specific hint;
// every other spill keeps the generic one.
func handleFooterHint(preview, toolName string) string {
	if modelVisibleToolName(toolName) == "web_fetch" {
		if next, _ := parseFetchTrailer(utf8Suffix(preview, fetchTrailerTailBytes)); next > 0 {
			return handleFooterHintFetch
		}
	}
	return handleFooterHintGeneric
}

func appendHandleFooter(preview string, h *Handle) string {
	if h == nil {
		return preview
	}
	var b strings.Builder
	b.WriteString(strings.TrimRight(preview, "\n"))
	b.WriteString("\n\n")
	b.WriteString(HandleFooterMarker + "\n")
	fmt.Fprintf(&b, "id: %s\n", h.ID)
	fmt.Fprintf(&b, "tool: %s\n", modelVisibleToolName(h.ToolName))
	fmt.Fprintf(&b, "original_bytes: %d\n", h.OriginalBytes)
	fmt.Fprintf(&b, "preview_bytes: %d\n", h.PreviewBytes)
	b.WriteString(handleFooterHint(preview, h.ToolName))
	b.WriteString("\n")
	return b.String()
}

// PreserveHandleFooters keeps the trailing run of host spill footers, plus a
// head and tail of the text before that run. The host appends those footers
// after the tool result and separates them from each other only by
// whitespace. A footer-shaped quote earlier in the result has more result
// text after it, so it stays in the body. Treating every such quote as a
// host footer deletes the hits between them. ok is false when the text has
// no trailing footer.
func PreserveHandleFooters(content string, headRunes, tailRunes int, sep string) (string, bool) {
	spans := trailingHandleFooters(content)
	if len(spans) == 0 {
		return content, false
	}
	body := []rune(content[:spans[0][0]])
	if headRunes < 0 {
		headRunes = 0
	}
	if tailRunes < 0 {
		tailRunes = 0
	}
	var b strings.Builder
	switch {
	case len(body) <= headRunes+tailRunes:
		b.WriteString(string(body))
	case tailRunes == 0:
		if headRunes > len(body) {
			headRunes = len(body)
		}
		b.WriteString(string(body[:headRunes]))
		b.WriteString(sep)
	default:
		if headRunes > len(body) {
			headRunes = len(body)
		}
		b.WriteString(string(body[:headRunes]))
		b.WriteString(sep)
		b.WriteString(string(body[len(body)-tailRunes:]))
	}
	if b.Len() > 0 && !strings.HasSuffix(b.String(), "\n") {
		b.WriteByte('\n')
	}
	for _, span := range spans {
		b.WriteString(content[span[0]:span[1]])
		if !strings.HasSuffix(content[span[0]:span[1]], "\n") {
			b.WriteByte('\n')
		}
	}
	return b.String(), true
}

// trailingHandleFooters is the host spill run at the end of a tool result.
// Each span in that run reaches the next span, or the end of the text, with
// only whitespace between them. An earlier footer-shaped quote is not part
// of the run.
func trailingHandleFooters(text string) [][2]int {
	spans := handleFooterRanges(text)
	if len(spans) == 0 {
		return nil
	}
	end := len(text)
	cluster := make([][2]int, 0, len(spans))
	for i := len(spans) - 1; i >= 0; i-- {
		if strings.TrimSpace(text[spans[i][1]:end]) != "" {
			break
		}
		cluster = append(cluster, spans[i])
		end = spans[i][0]
	}
	for l, r := 0, len(cluster)-1; l < r; l, r = l+1, r-1 {
		cluster[l], cluster[r] = cluster[r], cluster[l]
	}
	return cluster
}

// handleFooterRanges lists each footer as a byte range. A footer is the
// marker line, an id line, and the following metadata lines (tool,
// original_bytes, preview_bytes, hint). A marker with no id is not a
// pointer: tool output that mentions the marker must not discard the text
// after it. The next non-metadata line belongs to later text.
func handleFooterRanges(text string) [][2]int {
	var spans [][2]int
	from := 0
	for from < len(text) {
		rel := strings.Index(text[from:], HandleFooterMarker)
		if rel < 0 {
			break
		}
		start := from + rel
		end, ok := handleFooterEnd(text, start)
		if !ok || end <= start {
			from = start + len(HandleFooterMarker)
			continue
		}
		spans = append(spans, [2]int{start, end})
		from = end
	}
	return spans
}

func handleFooterEnd(text string, start int) (int, bool) {
	i := start
	first := true
	sawID := false
	for i < len(text) {
		next := strings.IndexByte(text[i:], '\n')
		var line string
		lineEnd := len(text)
		if next >= 0 {
			line = text[i : i+next]
			lineEnd = i + next + 1
		} else {
			line = text[i:]
		}
		line = strings.TrimSpace(strings.TrimRight(line, "\r"))
		if first {
			first = false
			i = lineEnd
			if next < 0 {
				return len(text), false
			}
			continue
		}
		if !handleFooterMetaLine(line) {
			return i, sawID
		}
		if handleFooterIDLine(line) {
			sawID = true
		}
		i = lineEnd
		if next < 0 {
			return len(text), sawID
		}
	}
	return i, sawID
}

// handleFooterIDLine is the id field written by appendHandleFooter.
// "identity:" shares the "id:" prefix and is not an id.
func handleFooterIDLine(line string) bool {
	rest, ok := strings.CutPrefix(line, "id:")
	if !ok || rest == "" || (rest[0] != ' ' && rest[0] != '\t') {
		return false
	}
	return strings.TrimSpace(rest) != ""
}

func handleFooterMetaLine(line string) bool {
	for _, prefix := range []string{"id:", "tool:", "original_bytes:", "preview_bytes:", "hint:"} {
		if strings.HasPrefix(line, prefix) {
			return true
		}
	}
	return false
}

func modelVisibleToolName(toolName string) string {
	name := strings.TrimSpace(toolName)
	if name == "" {
		return "tool"
	}
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return '_'
		}
		return r
	}, name)
	const maxToolNameBytes = 96
	if len(name) > maxToolNameBytes {
		name = utf8Prefix(name, maxToolNameBytes)
	}
	return name
}

// handleFooterReserve is the byte width of the model-facing footer for a
// payload of originalBytes, using the widest preview_bytes value this limit
// can print. The random handle id has a fixed width, so the reserve matches
// the footer Project will append.
func handleFooterReserve(toolName string, originalBytes, limit int) int {
	if limit < 0 {
		limit = 0
	}
	if originalBytes < 0 {
		originalBytes = 0
	}
	tool := sanitizePathSegment(toolName)
	if tool == "" {
		tool = "tool"
	}
	if len(tool) > 24 {
		tool = utf8Prefix(tool, 24)
	}
	id := "20060102T150405_" + tool + "_" + strings.Repeat("a", 16)
	reserve := len(appendHandleFooter("", &Handle{
		ID:            id,
		ToolName:      toolName,
		OriginalBytes: originalBytes,
		PreviewBytes:  limit,
	}))
	// The empty probe always gets the generic hint. When the real preview
	// carries the fetch trailer, the footer is the fetch variant — reserve
	// its larger width so the fitted preview plus footer stays inside limit.
	if modelVisibleToolName(toolName) == "web_fetch" {
		reserve += len(handleFooterHintFetch) - len(handleFooterHintGeneric)
	}
	return reserve
}

const (
	truncationMarkerPrefix = "\n\n... (已截断，共 "
	truncationMarkerSuffix = " 字节) ...\n\n"
)

// splitFirstTruncationMarker splits on the first size marker. A later marker
// cites an intermediate preview, not the payload, and must not be treated as
// the original length.
func splitFirstTruncationMarker(s string) (head, marker, tail string, ok bool) {
	start := strings.Index(s, truncationMarkerPrefix)
	if start < 0 {
		return "", "", "", false
	}
	rest := s[start+len(truncationMarkerPrefix):]
	rel := strings.Index(rest, truncationMarkerSuffix)
	if rel < 0 {
		return "", "", "", false
	}
	digits := rest[:rel]
	if digits == "" || strings.Trim(digits, "0123456789") != "" {
		return "", "", "", false
	}
	end := start + len(truncationMarkerPrefix) + rel + len(truncationMarkerSuffix)
	return s[:start], s[start:end], s[end:], true
}

// compactPreviewToBudget shrinks s to budget bytes. An existing truncation
// marker is kept so a second cut does not cite the intermediate preview
// length. Unmarked text uses the normal head/tail preview.
func compactPreviewToBudget(s string, budget int) string {
	if budget <= 0 {
		return ""
	}
	if len(s) <= budget {
		return s
	}
	// A second cut must not turn a per-hit search preview back into a byte
	// window. That window deletes the middle hits the first cut kept.
	if strings.HasPrefix(strings.TrimSpace(s), "Public web results for ") {
		return previewWebSearch(s, budget)
	}
	head, marker, tail, ok := splitFirstTruncationMarker(s)
	if !ok || len(marker) >= budget {
		return DefaultPreview(s, budget)
	}
	room := budget - len(marker)
	total := len(head) + len(tail)
	if total <= room {
		return head + marker + tail
	}
	headKeep := 0
	if total > 0 {
		headKeep = room * len(head) / total
	}
	if headKeep > len(head) {
		headKeep = len(head)
	}
	tailKeep := room - headKeep
	if tailKeep > len(tail) {
		tailKeep = len(tail)
		headKeep = room - tailKeep
	}
	if headKeep < 0 {
		headKeep = 0
	}
	return utf8Prefix(head, headKeep) + marker + utf8Suffix(tail, tailKeep)
}

// fitPreviewWithHandleFooter keeps the complete model projection within the
// caller's preview budget. Historically callers applied a second blind byte
// truncation after Project, which could cut the handle footer itself. Reserve
// footer space up front instead, then compact only the lossy preview portion.
// handleFooterLenFor is footerOnly's length with the hint the REAL preview
// will get. The empty-probe footer always carries the generic hint; a
// fetch-trailer preview gets the longer fetch hint, and budgeting against
// the generic width would let the assembled preview+footer exceed limit.
func handleFooterLenFor(h *Handle, preview string) int {
	footer := appendHandleFooter("", h)
	switch handleFooterHint(preview, h.ToolName) {
	case handleFooterHintFetch:
		return len(footer) - len(handleFooterHintGeneric) + len(handleFooterHintFetch)
	default:
		return len(footer)
	}
}

func fitPreviewWithHandleFooter(preview string, h *Handle, limit int) string {
	if h == nil || limit <= 0 {
		return preview
	}
	// PreviewBytes only changes decimal width by a few bytes. Iterate to a fixed
	// point so the final footer length is accounted for exactly.
	for i := 0; i < 8; i++ {
		h.PreviewBytes = len(preview)
		budget := limit - handleFooterLenFor(h, preview)
		if budget < 0 {
			budget = 0
		}
		if len(preview) <= budget {
			return preview
		}
		if budget == 0 {
			preview = ""
			continue
		}
		preview = compactPreviewToBudget(preview, budget)
	}
	return preview
}

func newHandleID(toolName string) (string, error) {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("toolresult: rand: %w", err)
	}
	tool := sanitizePathSegment(toolName)
	if tool == "" {
		tool = "tool"
	}
	if len(tool) > 24 {
		tool = utf8Prefix(tool, 24)
	}
	return fmt.Sprintf("%s_%s_%s",
		time.Now().UTC().Format("20060102T150405"),
		tool,
		hex.EncodeToString(buf[:]),
	), nil
}

func sanitizePathSegment(s string) string {
	raw := strings.TrimSpace(s)
	if raw == "" {
		return ""
	}
	var b strings.Builder
	changed := false
	for _, r := range raw {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
		case r == '-' || r == '_' || r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
			changed = true
		}
	}
	built := b.String()
	out := strings.Trim(built, "._")
	if out != built {
		changed = true
	}
	if out == "" {
		out = "x"
		changed = true
	}
	// Escaping alone is not injective ("a:b" and "a/b" both became "a_b"),
	// which could merge security namespaces. Keep readable safe IDs unchanged;
	// append a stable digest whenever normalization altered the raw owner/tool.
	if changed {
		sum := sha256.Sum256([]byte(raw))
		out += "_" + hex.EncodeToString(sum[:8])
	}
	return out
}

const maxSessionSegmentBytes = 120

const derivedSessionPrefix = "_tr_"

func isPortableSessionSegment(s string) bool {
	if s == "" || strings.HasPrefix(s, ".") || strings.HasSuffix(s, ".") ||
		strings.EqualFold(s, "default") || strings.HasPrefix(strings.ToLower(s), derivedSessionPrefix) {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' {
			continue
		}
		return false
	}
	return true
}

func isWindowsDeviceName(s string) bool {
	base := strings.ToLower(strings.SplitN(s, ".", 2)[0])
	switch base {
	case "con", "prn", "aux", "nul":
		return true
	}
	if len(base) == 4 && base[3] >= '1' && base[3] <= '9' {
		return strings.HasPrefix(base, "com") || strings.HasPrefix(base, "lpt")
	}
	return false
}

func hashedSessionSegment(readable, raw string) string {
	sum := sha256.Sum256([]byte(raw))
	suffix := "_" + hex.EncodeToString(sum[:8])
	budget := maxSessionSegmentBytes - len(derivedSessionPrefix) - len(suffix)
	if budget < 1 {
		return derivedSessionPrefix + hex.EncodeToString(sum[:8])
	}
	prefix := strings.TrimRight(utf8Prefix(readable, budget), "._")
	if prefix == "" {
		prefix = "x"
	}
	return derivedSessionPrefix + prefix + suffix
}
