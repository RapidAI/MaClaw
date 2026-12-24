package toolresult

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib/maclawpath"
)

// ReadOptions configures a partial re-read of a spilled tool result handle.
type ReadOptions struct {
	// ID is the handle id from the [tool_result_handle] footer (preferred).
	ID string
	// Path is a legacy internal absolute path. Must resolve under the store root;
	// model-facing handle footers and schemas intentionally do not expose it.
	Path string
	// SessionKey narrows ID resolution when Path is empty.
	SessionKey string
	// Root overrides the storage directory. Empty uses maclawpath.ToolResultsDir().
	Root string
	// Offset is a 0-based byte offset into the stored content.
	Offset int
	// Limit is the max number of bytes to return. A non-positive limit uses
	// DefaultReadLimit. Values above MaxReadLimit are capped.
	Limit int
	// Query returns bounded case-insensitive matching excerpts instead of a
	// sequential page. Match offsets can be used to read surrounding raw bytes.
	Query string
	// Queries runs multiple queries against the handle in one call, merging
	// ranked chunks via Reciprocal Rank Fusion (RRF).
	Queries []string
	// BeforeBytes and AfterBytes bound context around each match.
	BeforeBytes int
	AfterBytes  int
	// MaxMatches caps one search response. DefaultReadLimit caps their total size.
	MaxMatches int
}

// ReadResult is a bounded slice of a spilled tool result.
type ReadResult struct {
	Content       string `json:"content"`
	Path          string `json:"path"`
	ID            string `json:"id,omitempty"`
	Offset        int    `json:"offset"`
	ReturnedBytes int    `json:"returned_bytes"`
	TotalBytes    int    `json:"total_bytes"`
	Truncated     bool   `json:"truncated"`
	NextOffset    int    `json:"next_offset,omitempty"`
	// Query is set for a filtered search. Matches counts merged match windows.
	Query   string   `json:"query,omitempty"`
	Queries []string `json:"queries,omitempty"`
	Matches int      `json:"matches,omitempty"`
	// FetchNextOffset and FetchURL are set when the spilled text ends with a
	// web_fetch continuation trailer (完整性信号 / Continuation): the spill
	// holds only the FIRST fetched window of the page, so content past it
	// must come from web_fetch itself (same url + offset=<FetchNextOffset>),
	// not from paging this handle. 0 means the spill carries no trailer.
	FetchNextOffset int    `json:"fetch_next_offset,omitempty"`
	FetchURL        string `json:"fetch_url,omitempty"`
}

// DefaultReadLimit is the model-facing default slice size for read_tool_result.
// One page matches a spilled terminal capture that did not fit the 16KB inline
// preview, so a status dump can be read back without several 6KB slices.
const DefaultReadLimit = 16 * 1024

// MaxReadLimit caps a single read_tool_result call.
const MaxReadLimit = 32768

// ModelReadLimit is the page size the model-facing reader applies.
// Read itself still honors an exact limit for byte-level callers.
//
// A missing limit and a limit below one page both mean the default page.
// The tool schema used to say "prefer small limit windows". Models answered
// with limit=1 and offset=0. A one-byte slice is truncated, the result says
// to call read_tool_result again, and the same arguments never advance
// through the spilled payload.
func ModelReadLimit(limit int) int {
	if limit < DefaultReadLimit {
		return DefaultReadLimit
	}
	if limit > MaxReadLimit {
		return MaxReadLimit
	}
	return limit
}

// Resolve finds the on-disk path for a handle id and/or path under the store root.
func Resolve(id, path, sessionKey, root string) (string, error) {
	rootAbs, err := storeRoot(root)
	if err != nil {
		return "", err
	}

	path = strings.TrimSpace(path)
	if path != "" {
		abs, err := filepath.Abs(path)
		if err != nil {
			return "", fmt.Errorf("toolresult: abs path: %w", err)
		}
		if !isUnderRoot(rootAbs, abs) {
			return "", fmt.Errorf("toolresult: path outside tool_results store")
		}
		if session := SessionDirectoryName(sessionKey); session != "" {
			sessionRoot := filepath.Join(rootAbs, session)
			if !isUnderRoot(sessionRoot, abs) {
				return "", fmt.Errorf("toolresult: path outside session tool_results store")
			}
		}
		if err := validateResolvedStorePath(rootAbs, abs, sessionKey); err != nil {
			return "", err
		}
		if st, err := os.Stat(abs); err != nil {
			return "", fmt.Errorf("toolresult: stat: %w", err)
		} else if st.IsDir() {
			return "", fmt.Errorf("toolresult: path is a directory")
		}
		return abs, nil
	}

	id = strings.TrimSpace(id)
	if id == "" {
		return "", fmt.Errorf("toolresult: id or path is required")
	}
	id = NormalizeHandleID(id)
	if id == "" || id == "x" {
		return "", fmt.Errorf("toolresult: invalid id")
	}

	session := SessionDirectoryName(sessionKey)
	candidates := make([]string, 0, 6)
	if session != "" {
		candidates = append(candidates, filepath.Join(rootAbs, session, id+".txt"))
		candidates = append(candidates, filepath.Join(rootAbs, session, id+encryptedSuffix))
	} else {
		candidates = append(candidates, filepath.Join(rootAbs, "default", id+".txt"))
		candidates = append(candidates, filepath.Join(rootAbs, "default", id+encryptedSuffix))
		// Direct join when session was empty in spill but id path known.
		candidates = append(candidates, filepath.Join(rootAbs, id+".txt"))
		candidates = append(candidates, filepath.Join(rootAbs, id+encryptedSuffix))
	}

	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			if err := validateResolvedStorePath(rootAbs, c, sessionKey); err != nil {
				continue
			}
			return c, nil
		}
	}

	// With an explicit session, fail closed instead of discovering another
	// owner's handle by globally unique id. Unscoped legacy callers retain the
	// bounded one-level fallback for backward compatibility. In particular, do
	// not fall back to pre-hash normalized directories: those lack owner metadata
	// and may represent multiple logical owners (for example, a:b and a/b).
	if session != "" {
		return "", fmt.Errorf("toolresult: handle %q not found", id)
	}

	// Fallback: walk one level of session dirs for id handles (bounded).
	entries, err := os.ReadDir(rootAbs)
	if err != nil {
		return "", fmt.Errorf("toolresult: handle %q not found", id)
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		for _, suffix := range []string{".txt", encryptedSuffix} {
			c := filepath.Join(rootAbs, e.Name(), id+suffix)
			if st, err := os.Stat(c); err == nil && !st.IsDir() {
				if err := validateResolvedStorePath(rootAbs, c, ""); err != nil {
					continue
				}
				return c, nil
			}
		}
	}
	return "", fmt.Errorf("toolresult: handle %q not found", id)
}

func validateResolvedStorePath(rootAbs, path, sessionKey string) error {
	resolvedRoot, err := filepath.EvalSymlinks(rootAbs)
	if err != nil {
		return fmt.Errorf("toolresult: resolve store root: %w", err)
	}
	resolvedPath, err := filepath.EvalSymlinks(path)
	if err != nil {
		return fmt.Errorf("toolresult: resolve path: %w", err)
	}
	if !isUnderRoot(resolvedRoot, resolvedPath) {
		return fmt.Errorf("toolresult: resolved path outside tool_results store")
	}
	if session := SessionDirectoryName(sessionKey); session != "" {
		resolvedSession, err := filepath.EvalSymlinks(filepath.Join(rootAbs, session))
		if err != nil {
			return fmt.Errorf("toolresult: resolve session store: %w", err)
		}
		if !isUnderRoot(resolvedSession, resolvedPath) {
			return fmt.Errorf("toolresult: resolved path outside session tool_results store")
		}
	}
	return nil
}

// Read returns a bounded byte slice of a spilled tool result.
func Read(opts ReadOptions) (ReadResult, error) {
	path, err := Resolve(opts.ID, opts.Path, opts.SessionKey, opts.Root)
	if err != nil {
		return ReadResult{}, err
	}
	file, err := os.Open(path)
	if err != nil {
		return ReadResult{}, fmt.Errorf("toolresult: open: %w", err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return ReadResult{}, fmt.Errorf("toolresult: stat open file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return ReadResult{}, fmt.Errorf("toolresult: path is not a regular file")
	}
	// Revalidate after opening to close the path-validation/open race. If a
	// symlink or file was swapped between Resolve and Open, reject the already
	// opened descriptor before reading any content.
	rootAbs, err := storeRoot(opts.Root)
	if err != nil {
		return ReadResult{}, err
	}
	if err := validateResolvedStorePath(rootAbs, path, opts.SessionKey); err != nil {
		return ReadResult{}, err
	}
	current, err := os.Stat(path)
	if err != nil || !os.SameFile(info, current) {
		return ReadResult{}, fmt.Errorf("toolresult: file changed during open")
	}
	// From here on, ONLY the already-validated descriptor is read. Closing it
	// and reopening by path would invalidate the SameFile check above and
	// reopen the TOCTOU window it was meant to close.
	if strings.TrimSpace(opts.Query) != "" || len(normalizeQueries(opts.Queries)) > 0 {
		res, err := readSearchOpened(rootAbs, path, file, info.Size(), opts)
		if err == nil {
			RecordRead(res.ReturnedBytes, true, res.Matches, len(res.Queries) > 1)
		}
		return res, err
	}
	if strings.HasSuffix(path, encryptedSuffix) {
		// Encrypted handles are bounded (spills cap payload size), so a
		// whole-file decrypt is safe and keeps the read path simple.
		res, err := readEncryptedSlice(rootAbs, path, file, info.Size(), opts)
		if err == nil {
			RecordRead(res.ReturnedBytes, false, 0, false)
		}
		return res, err
	}
	maxInt := int64(^uint(0) >> 1)
	if info.Size() < 0 || info.Size() > maxInt {
		return ReadResult{}, fmt.Errorf("toolresult: file is too large to address")
	}
	total := int(info.Size())
	requestedOffset := min(max(opts.Offset, 0), total)
	offset := requestedOffset
	limit := opts.Limit
	if limit <= 0 {
		limit = DefaultReadLimit
	}
	if limit > MaxReadLimit {
		limit = MaxReadLimit
	}
	end := total
	if limit < total-offset {
		end = offset + limit
	}
	// Read only the requested page plus the maximum UTF-8 boundary context on
	// each side. This keeps memory O(limit) even for multi-gigabyte results.
	probeStart := max(0, offset-(utf8.UTFMax-1))
	probeEnd := min(total, end+(utf8.UTFMax-1))
	data := make([]byte, probeEnd-probeStart)
	if len(data) > 0 {
		n, readErr := file.ReadAt(data, int64(probeStart))
		if readErr != nil && readErr != io.EOF {
			return ReadResult{}, fmt.Errorf("toolresult: read: %w", readErr)
		}
		if n != len(data) {
			return ReadResult{}, fmt.Errorf("toolresult: short read: got %d bytes, want %d", n, len(data))
		}
	}
	afterRead, err := file.Stat()
	if err != nil {
		return ReadResult{}, fmt.Errorf("toolresult: stat after read: %w", err)
	}
	if afterRead.Size() != info.Size() {
		return ReadResult{}, fmt.Errorf("toolresult: file changed during read")
	}
	localStart, localEnd := alignUTF8ReadWindow(data, offset-probeStart, end-probeStart)
	offset = probeStart + localStart
	end = probeStart + localEnd
	chunk := data[localStart:localEnd]
	out := ReadResult{
		Content:       string(chunk),
		Path:          path,
		ID:            strings.TrimSpace(opts.ID),
		Offset:        offset,
		ReturnedBytes: len(chunk),
		TotalBytes:    total,
		Truncated:     end < total,
	}
	if base := filepath.Base(path); strings.HasSuffix(base, ".txt") {
		out.ID = strings.TrimSuffix(base, ".txt")
	}
	if out.Truncated {
		out.NextOffset = end
	}
	// The scan must run while `file` is still the SameFile-validated
	// descriptor from above.
	if next, url := fetchTrailerOfSpill(file, info.Size()); next > 0 {
		out.FetchNextOffset, out.FetchURL = next, url
	}
	RecordRead(out.ReturnedBytes, false, 0, false)
	return out, nil
}

// readEncryptedSlice decrypts an encrypted handle in full and returns the
// requested bounded page. Encrypted payloads are spill-bounded (database
// results are capped at the tool's byte budget), so whole-file decryption
// here does not create an unbounded memory path. r must be the descriptor
// already validated by Read (SameFile-checked), and size its stat size.
func readEncryptedSlice(rootAbs, path string, r io.Reader, size int64, opts ReadOptions) (ReadResult, error) {
	plain, err := readStorePayload(rootAbs, path, r, size)
	if err != nil {
		return ReadResult{}, err
	}
	total := len(plain)
	offset := min(max(opts.Offset, 0), total)
	limit := opts.Limit
	if limit <= 0 {
		limit = DefaultReadLimit
	}
	if limit > MaxReadLimit {
		limit = MaxReadLimit
	}
	end := total
	if limit < total-offset {
		end = offset + limit
	}
	start, alignedEnd := alignUTF8ReadWindow(plain, offset, end)
	chunk := plain[start:alignedEnd]
	out := ReadResult{
		Content:       string(chunk),
		Path:          path,
		ID:            strings.TrimSpace(opts.ID),
		Offset:        start,
		ReturnedBytes: len(chunk),
		TotalBytes:    total,
		Truncated:     alignedEnd < total,
	}
	if base := filepath.Base(path); strings.HasSuffix(base, encryptedSuffix) {
		out.ID = strings.TrimSuffix(base, encryptedSuffix)
	}
	if out.Truncated {
		out.NextOffset = alignedEnd
	}
	// The decrypted payload is already in memory; scan its tail directly.
	if next, url := parseFetchTrailer(plainTail(plain, fetchTrailerTailBytes)); next > 0 {
		out.FetchNextOffset, out.FetchURL = next, url
	}
	return out, nil
}

func alignUTF8ReadWindow(data []byte, start, end int) (int, int) {
	start = nextValidUTF8Boundary(data, start)
	if end < start {
		end = start
	}
	if end > len(data) {
		end = len(data)
	}
	alignedEnd := end
	for alignedEnd > start && alignedEnd < len(data) && !validUTF8Boundary(data, alignedEnd) {
		alignedEnd--
	}
	if alignedEnd > start || end == len(data) {
		return start, alignedEnd
	}
	alignedEnd = end
	alignedEnd = nextValidUTF8Boundary(data, alignedEnd)
	return start, alignedEnd
}

func validUTF8Boundary(data []byte, offset int) bool {
	if offset <= 0 || offset >= len(data) {
		return true
	}
	// A position is not a boundary only when it sits inside a complete valid
	// multi-byte rune. Invalid bytes remain individually addressable, preserving
	// arbitrary binary/non-UTF-8 tool output across pagination.
	for start := max(0, offset-(utf8.UTFMax-1)); start < offset; start++ {
		if !utf8.RuneStart(data[start]) {
			continue
		}
		r, size := utf8.DecodeRune(data[start:])
		if r != utf8.RuneError && size > 1 && start+size > offset {
			return false
		}
	}
	return true
}

func nextValidUTF8Boundary(data []byte, offset int) int {
	if offset < 0 {
		offset = 0
	}
	for offset < len(data) && !validUTF8Boundary(data, offset) {
		offset++
	}
	return offset
}

// fetchTrailerTailBytes bounds how much of a spill tail the web_fetch
// trailer scan reads. The trailer is a handful of lines at the very end.
const fetchTrailerTailBytes = 4096

// plainTail returns the last `n` bytes of an in-memory spill payload.
func plainTail(plain []byte, n int) string {
	if len(plain) > n {
		plain = plain[len(plain)-n:]
	}
	return string(plain)
}

// fetchTrailerOfSpill scans the tail of an already-open spill for the
// web_fetch continuation trailer. Both host formatters end it with
// "has_more: true" + "next_offset: N" (the legacy one may add "url=...").
// When present, the spill holds only the FIRST fetched window of the page:
// paging read_tool_result can never reach the rest, only web_fetch itself
// (same url + offset=<next_offset>) can.
func fetchTrailerOfSpill(file *os.File, size int64) (int, string) {
	if file == nil || size <= 0 {
		return 0, ""
	}
	tailStart := size - fetchTrailerTailBytes
	if tailStart < 0 {
		tailStart = 0
	}
	tail := make([]byte, size-tailStart)
	n, err := file.ReadAt(tail, tailStart)
	if err != nil && err != io.EOF {
		return 0, ""
	}
	if n < len(tail) {
		tail = tail[:n]
	}
	return parseFetchTrailer(string(tail))
}

var (
	fetchTrailerMarkerRE = regexp.MustCompile(`(?m)^--- (?:完整性信号|Continuation) ---$`)
	fetchTrailerNextRE   = regexp.MustCompile(`(?m)^next_offset:\s*(\d+)\s*$`)
	fetchTrailerURLRE    = regexp.MustCompile(`(?m)^url=(\S+)\s*$`)
)

// parseFetchTrailer extracts (next_offset, url) from a web_fetch continuation
// trailer. It only fires when the trailer block says has_more: true — the
// completeness footer of a fully fetched page names no continuation.
func parseFetchTrailer(tail string) (int, string) {
	// The last marker wins: a fetched page can quote a literal trailer block
	// in its own body, and the real trailer is appended after the content.
	markers := fetchTrailerMarkerRE.FindAllStringIndex(tail, -1)
	if len(markers) == 0 {
		return 0, ""
	}
	marker := markers[len(markers)-1]
	rest := tail[marker[0]:]
	if !strings.Contains(rest, "has_more: true") {
		return 0, ""
	}
	m := fetchTrailerNextRE.FindStringSubmatch(rest)
	if m == nil {
		return 0, ""
	}
	next, err := strconv.Atoi(m[1])
	if err != nil || next <= 0 {
		return 0, ""
	}
	url := ""
	if u := fetchTrailerURLRE.FindStringSubmatch(rest); u != nil {
		url = strings.TrimSpace(u[1])
	}
	return next, url
}

// NormalizeHandleID is the id Resolve opens. A model may append .txt or .enc,
// or include characters that cannot appear in the stored name. Those spellings
// are one spilled page.
func NormalizeHandleID(id string) string {
	id = strings.TrimSpace(id)
	id = strings.TrimSuffix(id, ".txt")
	id = strings.TrimSuffix(id, encryptedSuffix)
	return sanitizePathSegment(id)
}

// FormatReadResult renders a model-facing text response for read_tool_result.
// The page bytes sit between the two fences. The action hint is after the
// closing fence: a hint above a 16KB body was followed by the same offset the
// model had just sent, and a hint glued onto the body was copied into the file.
func FormatReadResult(r ReadResult) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[tool_result_read]\nid: %s\noffset: %d\nreturned_bytes: %d\ntotal_bytes: %d\n",
		r.ID, r.Offset, r.ReturnedBytes, r.TotalBytes)
	if r.Query != "" {
		fmt.Fprintf(&b, "query: %q\nreturned_matches: %d\n", r.Query, r.Matches)
	} else if len(r.Queries) > 0 {
		if encoded, err := json.Marshal(r.Queries); err == nil {
			fmt.Fprintf(&b, "queries: %s\nreturned_matches: %d\n", encoded, r.Matches)
		}
	}
	if r.Truncated {
		fmt.Fprintf(&b, "truncated: true\nnext_offset: %d\n", r.NextOffset)
	} else {
		b.WriteString("truncated: false\n")
	}
	b.WriteString("\n---\n")
	b.WriteString(r.Content)
	b.WriteString("\n--- end ---\n")
	if r.Truncated {
		if r.Query != "" {
			fmt.Fprintf(&b, "hint: truncated is true. Call read_tool_result with this id, query %q, and offset=%d. Omit limit. Do not send offset=%d and do not drop the query.\n",
				r.Query, r.NextOffset, r.Offset)
		} else {
			fmt.Fprintf(&b, "hint: truncated is true. Call read_tool_result with this id and offset=%d. Omit limit. Do not send offset=%d.\n",
				r.NextOffset, r.Offset)
		}
	} else if len(r.Queries) > 0 {
		fmt.Fprintf(&b, "hint: multi-query search complete (%d queries, %d matched chunks). Do not repeat the same id and queries.\n", len(r.Queries), r.Matches)
	} else if r.Query != "" {
		fmt.Fprintf(&b, "hint: search complete for query %q. Do not repeat the same id, query, and offset %d.\n", r.Query, r.Offset)
	} else {
		fmt.Fprintf(&b, "hint: truncated is false. This page is complete. Do not call read_tool_result for this id and offset %d.\n",
			r.Offset)
	}
	// A spill with a fetch trailer only holds the FIRST fetched window of a
	// web_fetch page. Once the spill is exhausted (truncated false — this
	// includes a query that found nothing), content past the window lives on
	// the SITE, and the only continuation is web_fetch itself. Models burned
	// iterations paging this tool for a remainder it will never hold.
	if r.FetchNextOffset > 0 && !r.Truncated {
		if r.FetchURL != "" {
			fmt.Fprintf(&b, "hint: this handle only stores the first fetched window of a web_fetch page (its footer says has_more: true); read_tool_result cannot page past it. To read the rest of the page call web_fetch with url=%s and offset=%d.\n",
				r.FetchURL, r.FetchNextOffset)
		} else {
			fmt.Fprintf(&b, "hint: this handle only stores the first fetched window of a web_fetch page (its footer says has_more: true); read_tool_result cannot page past it. To read the rest of the page call web_fetch with the same url as before and offset=%d.\n",
				r.FetchNextOffset)
		}
	}
	return b.String()
}

// ParseArgsInt extracts an int from tool args (int/float64/string).
// A missing key uses def. A present value that is not a finite integer also
// uses def; callers that must not treat that as the first page use
// InvalidArgsInt.
func ParseArgsInt(args map[string]interface{}, key string, def int) int {
	n, ok := parseArgsInt(args, key, def)
	if !ok {
		return def
	}
	return n
}

// InvalidArgsInt reports that key is present and is not a finite integer.
// A missing key is valid: the caller default applies. The words "next_offset"
// are not a byte index; treating them as 0 re-reads the first page.
func InvalidArgsInt(args map[string]interface{}, key string) bool {
	_, ok := parseArgsInt(args, key, 0)
	return !ok
}

func parseArgsInt(args map[string]interface{}, key string, def int) (int, bool) {
	if args == nil {
		return def, true
	}
	v, ok := args[key]
	if !ok || v == nil {
		return def, true
	}
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		if int64(int(n)) != n {
			return 0, false
		}
		return int(n), true
	case float64:
		return wholeInt(n)
	case string:
		s := strings.TrimSpace(n)
		if i, err := strconv.Atoi(s); err == nil {
			return i, true
		}
		// "16384.0" is the same byte offset. Atoi rejects it and the page
		// identity would collapse onto offset 0, which then looks like a repeat
		// of the first page. A fraction is not that page: truncating 16384.9
		// would land on 16384 and stop the real continuation.
		f, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return 0, false
		}
		return wholeInt(f)
	default:
		return 0, false
	}
}

// wholeInt accepts only values that are already integers. Truncating a
// fraction would alias a different byte index.
func wholeInt(f float64) (int, bool) {
	if math.IsNaN(f) || math.IsInf(f, 0) || f < float64(math.MinInt) || f > float64(math.MaxInt) {
		return 0, false
	}
	n := int(f)
	if float64(n) != f {
		return 0, false
	}
	return n, true
}

// ParseArgsString extracts a string tool argument.
func ParseArgsString(args map[string]interface{}, key string) string {
	if args == nil {
		return ""
	}
	v, ok := args[key]
	if !ok || v == nil {
		return ""
	}
	switch s := v.(type) {
	case string:
		return strings.TrimSpace(s)
	default:
		return strings.TrimSpace(fmt.Sprint(s))
	}
}

// ParseArgsStringSlice extracts a slice of non-empty trimmed strings from tool
// args. Accepts []string, []interface{}, or a single string.
func ParseArgsStringSlice(args map[string]interface{}, key string) []string {
	if args == nil {
		return nil
	}
	v, ok := args[key]
	if !ok || v == nil {
		return nil
	}
	var raw []string
	switch list := v.(type) {
	case []string:
		raw = list
	case []interface{}:
		raw = make([]string, 0, len(list))
		for _, item := range list {
			if item == nil {
				continue
			}
			if s, ok := item.(string); ok {
				raw = append(raw, s)
			} else {
				raw = append(raw, fmt.Sprint(item))
			}
		}
	case string:
		if s := strings.TrimSpace(list); s != "" {
			raw = []string{s}
		}
	default:
		return nil
	}
	return normalizeQueries(raw)
}

func storeRoot(root string) (string, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		root = maclawpath.ToolResultsDir()
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("toolresult: abs root: %w", err)
	}
	return abs, nil
}

func isUnderRoot(root, path string) bool {
	root = filepath.Clean(root)
	path = filepath.Clean(path)
	sep := string(os.PathSeparator)
	if path == root {
		return true
	}
	return strings.HasPrefix(path, root+sep)
}
