package agentservice

import (
	"bytes"
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib/bm25"
	"github.com/RapidAI/CodeClaw/corelib/knowledge"
	_ "modernc.org/sqlite"
)

// OnlineHelpDocsIndexName is the FTS database beside one docs generation.
const OnlineHelpDocsIndexName = "docs.db"

// onlineHelpDocsFTSScan is how many FTS rows one question may inspect.
// The usable-hit check throws away bigram-only rows, so the SQL limit has
// to be wider than the handful of passages returned to the model.
const onlineHelpDocsFTSScan = 200

// onlineHelpDocChunkRunes is the passage size returned to the model.
// onlineHelpDocIndexMaxBytes skips one enormous file instead of reading it
// into the index. Tests shrink the byte cap.
const onlineHelpDocChunkRunes = 2000

var onlineHelpDocIndexMaxBytes int64 = 8 << 20

// OnlineHelpDocHit is one heading-sized passage from the shared docs tree.
type OnlineHelpDocHit struct {
	Path    string
	Heading string
	Body    string
}

// BuildOnlineHelpDocsIndex writes a new docs.db for one published docs tree.
// The caller builds it before flipping current.json, so readers never open
// a database that is still being written.
func BuildOnlineHelpDocsIndex(docsRoot, indexPath string) error {
	if err := os.MkdirAll(filepath.Dir(indexPath), 0o755); err != nil {
		return err
	}
	_ = os.Remove(indexPath)
	db, err := sql.Open("sqlite", indexPath)
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := db.Exec(`
		CREATE TABLE chunks (
			id INTEGER PRIMARY KEY,
			path TEXT NOT NULL,
			heading TEXT NOT NULL,
			body TEXT NOT NULL
		);
		CREATE VIRTUAL TABLE chunks_fts USING fts5(chunk_id UNINDEXED, text);
	`); err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	insertChunk, err := tx.Prepare(`INSERT INTO chunks(path, heading, body) VALUES(?, ?, ?)`)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	defer insertChunk.Close()
	insertFTS, err := tx.Prepare(`INSERT INTO chunks_fts(chunk_id, text) VALUES(?, ?)`)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	defer insertFTS.Close()
	walkErr := filepath.Walk(docsRoot, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil || info == nil {
			return walkErr
		}
		if info.IsDir() {
			base := filepath.Base(path)
			// Same names the source search refuses. A secrets page must not
			// become a hit body just because it was committed beside the docs.
			if path != docsRoot && (base == ".git" || base == "secrets") {
				return filepath.SkipDir
			}
			return nil
		}
		if !info.Mode().IsRegular() || !onlineHelpDocIndexFile(path) || info.Size() > onlineHelpDocIndexMaxBytes {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			// One unreadable file must not fail the whole docs publish.
			return nil
		}
		if !utf8.Valid(raw) {
			return nil
		}
		rel, err := filepath.Rel(docsRoot, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		text := onlineHelpDocPlainText(path, string(raw))
		for _, chunk := range onlineHelpDocChunks(text) {
			res, err := insertChunk.Exec(rel, chunk.heading, chunk.body)
			if err != nil {
				return err
			}
			id, err := res.LastInsertId()
			if err != nil {
				return err
			}
			segmented := knowledge.SegmentTextForFTS(chunk.heading + "\n" + chunk.body)
			if _, err := insertFTS.Exec(id, segmented); err != nil {
				return err
			}
		}
		return nil
	})
	if walkErr != nil {
		_ = tx.Rollback()
		return walkErr
	}
	return tx.Commit()
}

type onlineHelpDocChunk struct {
	heading string
	body    string
}

func onlineHelpDocIndexFile(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".md", ".txt", ".html", ".htm":
		return true
	default:
		return false
	}
}

func onlineHelpDocPlainText(path, raw string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".html", ".htm":
		return stripOnlineHelpHTML(raw)
	default:
		return raw
	}
}

func stripOnlineHelpHTML(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	i := 0
	for i < len(raw) {
		if strings.HasPrefix(raw[i:], "<!--") {
			end := strings.Index(raw[i+4:], "-->")
			if end < 0 {
				break
			}
			i += 4 + end + 3
			b.WriteByte(' ')
			continue
		}
		if raw[i] != '<' {
			b.WriteByte(raw[i])
			i++
			continue
		}
		end := strings.IndexByte(raw[i:], '>')
		if end < 0 {
			break
		}
		// Tag names are ASCII. Lowercasing the whole document changes the
		// byte length of some characters, and the tag scan then reads the
		// script body as page text.
		inner := strings.TrimSpace(raw[i+1 : i+end])
		i += end + 1
		b.WriteByte(' ')
		name, closing, selfClose := onlineHelpHTMLTag(inner)
		name = onlineHelpASCIILower(name)
		if closing || selfClose || (name != "script" && name != "style") {
			continue
		}
		at := onlineHelpIndexFold(raw[i:], "</"+name)
		if at < 0 {
			break
		}
		i += at
	}
	return b.String()
}

func onlineHelpASCIILower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}

func onlineHelpIndexFold(raw, probe string) int {
	n := len(probe)
	if n == 0 || len(raw) < n {
		return -1
	}
	for i := 0; i+n <= len(raw); i++ {
		if onlineHelpASCIIEqFold([]byte(raw[i:i+n]), probe) {
			return i
		}
	}
	return -1
}

func onlineHelpHTMLTag(inner string) (name string, closing, selfClose bool) {
	inner = strings.TrimSpace(inner)
	if inner == "" {
		return "", false, false
	}
	if strings.HasSuffix(inner, "/") {
		selfClose = true
		inner = strings.TrimSpace(strings.TrimSuffix(inner, "/"))
	}
	if strings.HasPrefix(inner, "/") {
		closing = true
		inner = strings.TrimSpace(strings.TrimPrefix(inner, "/"))
	}
	if sp := strings.IndexAny(inner, " \t\r\n"); sp >= 0 {
		inner = inner[:sp]
	}
	return inner, closing, selfClose
}

// onlineHelpDocChunks splits a document on markdown headings. A heading and
// the text under it are one passage, so a hit can name the heading.
func onlineHelpDocChunks(text string) []onlineHelpDocChunk {
	lines := strings.Split(text, "\n")
	var chunks []onlineHelpDocChunk
	heading := ""
	var body strings.Builder
	fenced := false
	flush := func() {
		raw := strings.TrimSpace(body.String())
		body.Reset()
		if raw == "" && heading == "" {
			return
		}
		chunks = append(chunks, onlineHelpDocChunk{heading: heading, body: raw})
	}
	for _, line := range lines {
		if onlineHelpMarkdownFence(line) {
			fenced = !fenced
		} else if !fenced {
			if title, ok := onlineHelpMarkdownHeading(line); ok {
				flush()
				heading = title
				continue
			}
		}
		if body.Len() > 0 {
			body.WriteByte('\n')
		}
		body.WriteString(line)
	}
	flush()
	return onlineHelpSplitDocChunks(chunks)
}

// onlineHelpMarkdownHeading reports an ATX heading. A hash that is not a
// heading, such as #include or a comment inside a fence, stays in the passage.
func onlineHelpMarkdownHeading(line string) (string, bool) {
	i := 0
	for i < len(line) && i < 3 && line[i] == ' ' {
		i++
	}
	rest := line[i:]
	n := 0
	for n < len(rest) && rest[n] == '#' {
		n++
	}
	if n < 1 || n > 6 {
		return "", false
	}
	if n < len(rest) && rest[n] != ' ' && rest[n] != '\t' {
		return "", false
	}
	title := strings.TrimSpace(rest[n:])
	title = strings.TrimSpace(strings.TrimRight(title, "#"))
	return title, true
}

func onlineHelpMarkdownFence(line string) bool {
	i := 0
	for i < len(line) && i < 3 && line[i] == ' ' {
		i++
	}
	rest := line[i:]
	return strings.HasPrefix(rest, "```") || strings.HasPrefix(rest, "~~~")
}

// onlineHelpSplitDocChunks breaks a passage that is one long line. The line
// is kept whole by the heading split, and the model would otherwise receive
// the entire page. Overlap keeps a short span that sits on the cut.
func onlineHelpSplitDocChunks(chunks []onlineHelpDocChunk) []onlineHelpDocChunk {
	const overlap = 80
	var out []onlineHelpDocChunk
	for _, chunk := range chunks {
		runes := []rune(chunk.body)
		if len(runes) <= onlineHelpDocChunkRunes {
			out = append(out, chunk)
			continue
		}
		step := onlineHelpDocChunkRunes - overlap
		if step < 1 {
			step = onlineHelpDocChunkRunes
		}
		for start := 0; start < len(runes); start += step {
			end := start + onlineHelpDocChunkRunes
			if end > len(runes) {
				end = len(runes)
			}
			body := strings.TrimSpace(string(runes[start:end]))
			if body != "" {
				out = append(out, onlineHelpDocChunk{heading: chunk.heading, body: body})
			}
			if end == len(runes) {
				break
			}
		}
	}
	return out
}

// SearchOnlineHelpDocs returns passages whose original text contains every
// content span of the question. An FTS bigram hit that does not contain
// those spans is not a hit: it must not stop the source search.
func SearchOnlineHelpDocs(indexPath, query string, limit int) ([]OnlineHelpDocHit, error) {
	query = strings.TrimSpace(query)
	if query == "" || indexPath == "" {
		return nil, nil
	}
	if _, err := os.Stat(indexPath); err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	match := knowledge.BuildSegmentedFTSQuery(query)
	if strings.TrimSpace(match) == "" {
		return nil, nil
	}
	spans := OnlineHelpContentSpans(query)
	if len(spans) == 0 {
		return nil, nil
	}
	if limit <= 0 {
		limit = 5
	}
	// Bigram hits crowd the top of an FTS ranking. Scan well past the page
	// the caller asked for, then keep only passages that contain every span.
	scan := limit * 8
	if scan < onlineHelpDocsFTSScan {
		scan = onlineHelpDocsFTSScan
	}
	db, err := sql.Open("sqlite", onlineHelpDocsReadOnlyDSN(indexPath))
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := db.Query(`
		SELECT c.path, c.heading, c.body
		FROM chunks_fts
		JOIN chunks c ON c.id = chunks_fts.chunk_id
		WHERE chunks_fts MATCH ?
		ORDER BY bm25(chunks_fts)
		LIMIT ?`, match, scan)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var hits []OnlineHelpDocHit
	// A long page is stored as overlapping slices of one section. Those slices
	// share a path and heading; keeping every one would repeat the same page
	// and crowd out another document.
	seen := map[string]struct{}{}
	for rows.Next() {
		var hit OnlineHelpDocHit
		if err := rows.Scan(&hit.Path, &hit.Heading, &hit.Body); err != nil {
			return nil, err
		}
		key := hit.Path + "\n" + hit.Heading
		if _, ok := seen[key]; ok {
			continue
		}
		if !onlineHelpTextHasSpans(hit.Heading+"\n"+hit.Body, spans) {
			continue
		}
		seen[key] = struct{}{}
		hits = append(hits, hit)
		if len(hits) >= limit {
			break
		}
	}
	return hits, rows.Err()
}

// onlineHelpDocsReadOnlyDSN opens a published index without a writable
// connection. A bare path plus "?mode=ro" is a different filename on
// Windows; the file: URI is the form SQLite accepts there. query_only is
// not enough: closing that connection still checkpoints a write-ahead log.
func onlineHelpDocsReadOnlyDSN(indexPath string) string {
	abs, err := filepath.Abs(indexPath)
	if err != nil {
		abs = indexPath
	}
	escaped := (&url.URL{Path: filepath.ToSlash(abs)}).EscapedPath()
	return "file:" + escaped + "?mode=ro"
}

// OnlineHelpContentSpans are the words a usable hit has to contain.
// Question particles are not spans. A single Han character is not a span.
func OnlineHelpContentSpans(query string) []string {
	for _, particle := range []string{"怎么样", "怎么办", "为什么", "什么", "怎么", "如何", "哪些", "哪个", "哪里", "是否", "吗", "呢", "啊"} {
		query = strings.ReplaceAll(query, particle, " ")
	}
	var spans []string
	var han strings.Builder
	var latin strings.Builder
	flushHan := func() {
		if han.Len() == 0 {
			return
		}
		s := han.String()
		han.Reset()
		spans = append(spans, onlineHelpHanSpans(s)...)
	}
	flushLatin := func() {
		if latin.Len() == 0 {
			return
		}
		s := latin.String()
		latin.Reset()
		if len(s) >= 3 {
			spans = append(spans, s)
		}
	}
	for _, r := range query {
		switch {
		case unicode.Is(unicode.Han, r):
			flushLatin()
			han.WriteRune(r)
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_':
			flushHan()
			latin.WriteRune(r)
		default:
			flushHan()
			flushLatin()
		}
	}
	flushHan()
	flushLatin()
	return spans
}

// onlineHelpHanSpans keeps a short run intact, so 开机声音 does not match
// 开机的声音. A longer run is the clause around those words. Requiring the
// whole clause misses a passage that says the same words in another order.
func onlineHelpHanSpans(run string) []string {
	n := utf8.RuneCountInString(run)
	if n < 2 {
		return nil
	}
	if n <= 4 {
		return []string{run}
	}
	anchors := bm25.ContentAnchors(run)
	if len(anchors) == 0 {
		return []string{run}
	}
	return anchors
}

func onlineHelpTextHasSpans(text string, spans []string) bool {
	if len(spans) == 0 {
		return false
	}
	if !onlineHelpSpansNeedCaseFold(spans) {
		for _, span := range spans {
			if !strings.Contains(text, span) {
				return false
			}
		}
		return true
	}
	folded := strings.ToLower(text)
	for _, span := range spans {
		if !strings.Contains(folded, strings.ToLower(span)) {
			return false
		}
	}
	return true
}

func onlineHelpSpansNeedCaseFold(spans []string) bool {
	for _, span := range spans {
		for i := 0; i < len(span); i++ {
			c := span[i]
			if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') {
				return true
			}
		}
	}
	return false
}

func onlineHelpRawHasSpans(raw []byte, spans []string) bool {
	if len(spans) == 0 {
		return false
	}
	fold := onlineHelpSpansNeedCaseFold(spans)
	for _, span := range spans {
		if fold {
			if !onlineHelpRawHasSpanFold(raw, span) {
				return false
			}
			continue
		}
		if !bytes.Contains(raw, []byte(span)) {
			return false
		}
	}
	return true
}

// onlineHelpRawHasSpanFold matches an ASCII span without lowercasing the file.
// Source files are up to 1MiB, and a question that names an identifier would
// otherwise copy every one of them.
func onlineHelpRawHasSpanFold(raw []byte, span string) bool {
	if span == "" {
		return false
	}
	needle := []byte(span)
	if bytes.Contains(raw, needle) {
		return true
	}
	if !onlineHelpSpansNeedCaseFold([]string{span}) || len(raw) < len(span) {
		return false
	}
	first := span[0]
	lower, upper := first, first
	switch {
	case first >= 'A' && first <= 'Z':
		lower = first + ('a' - 'A')
	case first >= 'a' && first <= 'z':
		upper = first - ('a' - 'A')
	}
	offset := 0
	for offset+len(span) <= len(raw) {
		rest := raw[offset:]
		atLower := bytes.IndexByte(rest, lower)
		atUpper := bytes.IndexByte(rest, upper)
		at := atLower
		if at < 0 || (atUpper >= 0 && atUpper < at) {
			at = atUpper
		}
		if at < 0 || offset+at+len(span) > len(raw) {
			return false
		}
		if onlineHelpASCIIEqFold(raw[offset+at:offset+at+len(span)], span) {
			return true
		}
		offset += at + 1
	}
	return false
}

func onlineHelpASCIIEqFold(window []byte, span string) bool {
	if len(window) != len(span) {
		return false
	}
	for i := 0; i < len(span); i++ {
		c := window[i]
		s := span[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if s >= 'A' && s <= 'Z' {
			s += 'a' - 'A'
		}
		if c != s {
			return false
		}
	}
	return true
}

func onlineHelpSpansLongestFirst(spans []string) []string {
	if len(spans) < 2 {
		return spans
	}
	out := append([]string(nil), spans...)
	sort.SliceStable(out, func(i, j int) bool {
		return utf8.RuneCountInString(out[i]) > utf8.RuneCountInString(out[j])
	})
	return out
}

// onlineHelpSourceSearchBudget bounds one source walk. A question with no
// early hit must not read the whole tree before the model is allowed to speak.
var onlineHelpSourceSearchBudget = 5 * time.Second

// onlineHelpSourceReadFile is the file read the source walk uses. Tests
// record the order. Production reads the published generation.
var onlineHelpSourceReadFile = os.ReadFile

// onlineHelpSourceReadDir lists one directory. A subdirectory that cannot be
// listed is skipped; tests substitute a directory that fails on purpose.
var onlineHelpSourceReadDir = os.ReadDir

// onlineHelpSourceDir is one directory whose entries are taken one at a time,
// so the time budget is shared across the tree instead of being spent inside
// whichever directory sorts first.
type onlineHelpSourceDir struct {
	dir     string
	entries []os.DirEntry
	i       int
}

// onlineHelpSourceRing is a queue of directories. Dropping the front with a
// reslice and appending the directory back would copy the whole queue once
// per file.
type onlineHelpSourceRing struct {
	items []*onlineHelpSourceDir
	head  int
}

func (r *onlineHelpSourceRing) empty() bool {
	return r == nil || r.head >= len(r.items)
}

func (r *onlineHelpSourceRing) push(dir *onlineHelpSourceDir) {
	if dir == nil {
		return
	}
	r.items = append(r.items, dir)
}

func (r *onlineHelpSourceRing) pop() *onlineHelpSourceDir {
	if r.empty() {
		return nil
	}
	dir := r.items[r.head]
	r.items[r.head] = nil
	r.head++
	if r.head == len(r.items) {
		r.items = r.items[:0]
		r.head = 0
		return dir
	}
	if r.head > 64 && r.head*2 >= len(r.items) {
		remain := copy(r.items, r.items[r.head:])
		for i := remain; i < len(r.items); i++ {
			r.items[i] = nil
		}
		r.items = r.items[:remain]
		r.head = 0
	}
	return dir
}

// SearchOnlineHelpSource walks the published source tree for the same spans.
// Directories take turns, so a hit later in the tree is not stuck behind the
// first directory. It stops after limit hits or when the time budget runs
// out. truncated means the walk did not finish; an empty hit list is then
// not "nothing matched". Binary files and files over 1MiB are skipped.
func SearchOnlineHelpSource(sourceRoot, query string, limit int) (hits []OnlineHelpDocHit, truncated bool, err error) {
	spans := onlineHelpSpansLongestFirst(OnlineHelpContentSpans(query))
	if len(spans) == 0 || sourceRoot == "" {
		return nil, false, nil
	}
	if limit <= 0 {
		limit = 5
	}
	deadline := time.Now().Add(onlineHelpSourceSearchBudget)
	rootEntries, err := onlineHelpSourceReadDir(sourceRoot)
	if err != nil {
		return nil, false, err
	}
	var ring onlineHelpSourceRing
	ring.push(&onlineHelpSourceDir{dir: sourceRoot, entries: rootEntries})
	for !ring.empty() {
		if !time.Now().Before(deadline) {
			truncated = true
			break
		}
		cur := ring.pop()
		acted := false
		for cur.i < len(cur.entries) && !acted {
			if !time.Now().Before(deadline) {
				truncated = true
				return hits, true, nil
			}
			entry := cur.entries[cur.i]
			cur.i++
			name := entry.Name()
			if name == ".git" || name == "secrets" {
				continue
			}
			path := filepath.Join(cur.dir, name)
			if entry.Type()&os.ModeSymlink != 0 {
				continue
			}
			if entry.IsDir() {
				if info, infoErr := entry.Info(); infoErr == nil && info.Mode()&os.ModeSymlink != 0 {
					continue
				}
				sub, readErr := onlineHelpSourceReadDir(path)
				if readErr != nil {
					// One unreadable directory must not throw away hits
					// already found, or skip the rest of the tree.
					continue
				}
				ring.push(&onlineHelpSourceDir{dir: path, entries: sub})
				acted = true
				break
			}
			if !onlineHelpSourceTextFile(path) {
				continue
			}
			info, infoErr := entry.Info()
			if infoErr != nil || info.Mode()&os.ModeSymlink != 0 || info.Size() > 1<<20 {
				continue
			}
			raw, readErr := onlineHelpSourceReadFile(path)
			if readErr != nil || !onlineHelpRawHasSpans(raw, spans) || !utf8.Valid(raw) {
				acted = true
				break
			}
			text := string(raw)
			rel, relErr := filepath.Rel(sourceRoot, path)
			if relErr != nil {
				return hits, truncated, relErr
			}
			hits = append(hits, OnlineHelpDocHit{
				Path: filepath.ToSlash(rel),
				Body: onlineHelpSourceExcerpt(text, spans),
			})
			if len(hits) >= limit {
				return hits, false, nil
			}
			acted = true
		}
		if cur.i < len(cur.entries) {
			ring.push(cur)
		}
	}
	return hits, truncated, nil
}

func onlineHelpSourceTextFile(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".go", ".md", ".txt", ".json", ".yaml", ".yml", ".ts", ".tsx", ".js", ".jsx", ".py", ".rs", ".java", ".c", ".h", ".cc", ".cpp", ".cs", ".toml", ".xml", ".html", ".htm", ".css", ".sql", ".sh", ".ps1", ".bat":
		return true
	default:
		return false
	}
}

func onlineHelpSourceExcerpt(text string, spans []string) string {
	lines := strings.Split(text, "\n")
	if len(lines) == 0 || len(spans) == 0 {
		return onlineHelpTrimRunes(text, 500)
	}
	// The words that made this file a hit may sit far apart, including on one
	// long line. A single window around the first word hides the rest.
	var b strings.Builder
	covered := make([]bool, len(spans))
	for _, line := range lines {
		if onlineHelpSpansCovered(covered) || utf8.RuneCountInString(b.String()) >= 500 {
			break
		}
		pending := make([]string, 0, len(spans))
		for s, span := range spans {
			if covered[s] || !onlineHelpTextHasSpans(line, []string{span}) {
				continue
			}
			pending = append(pending, span)
		}
		if len(pending) == 0 {
			continue
		}
		piece := onlineHelpWindowsForSpans(line, pending, 40)
		if piece == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteString("\n…\n")
		}
		b.WriteString(piece)
		for s, span := range spans {
			if !covered[s] && onlineHelpTextHasSpans(piece, []string{span}) {
				covered[s] = true
			}
		}
	}
	if b.Len() == 0 {
		return onlineHelpTrimRunes(text, 500)
	}
	return onlineHelpTrimRunes(strings.TrimSpace(b.String()), 500)
}

// onlineHelpWindowsForSpans keeps a short slice around every span on one line.
// Slices that overlap are one slice, so nearby words are not repeated.
func onlineHelpWindowsForSpans(line string, spans []string, radius int) string {
	runes := []rune(line)
	if len(runes) == 0 {
		return ""
	}
	if radius < 1 {
		radius = 1
	}
	if len(runes) <= radius*2 {
		return line
	}
	type spanWindow struct{ start, end int }
	windows := make([]spanWindow, 0, len(spans))
	for _, span := range spans {
		at := onlineHelpSpanRuneIndex(line, []string{span})
		if at < 0 {
			continue
		}
		start := at - radius
		if start < 0 {
			start = 0
		}
		end := at + utf8.RuneCountInString(span) + radius
		if end > len(runes) {
			end = len(runes)
		}
		windows = append(windows, spanWindow{start: start, end: end})
	}
	if len(windows) == 0 {
		return onlineHelpFitLine(line, spans, radius*2)
	}
	sort.Slice(windows, func(i, j int) bool { return windows[i].start < windows[j].start })
	merged := []spanWindow{windows[0]}
	for _, w := range windows[1:] {
		last := &merged[len(merged)-1]
		if w.start <= last.end {
			if w.end > last.end {
				last.end = w.end
			}
			continue
		}
		merged = append(merged, w)
	}
	var b strings.Builder
	for i, w := range merged {
		if i > 0 {
			b.WriteString(" … ")
		}
		b.WriteString(string(runes[w.start:w.end]))
	}
	return b.String()
}

// onlineHelpFitLine keeps the part of a long line that contains a span.
// A minified line would otherwise show only its first few hundred runes.
func onlineHelpFitLine(line string, spans []string, limit int) string {
	if limit <= 0 || utf8.RuneCountInString(line) <= limit {
		return line
	}
	runes := []rune(line)
	at := onlineHelpSpanRuneIndex(line, spans)
	if at < 0 {
		return string(runes[:limit])
	}
	start := at - limit/5
	if start < 0 {
		start = 0
	}
	end := start + limit
	if end > len(runes) {
		end = len(runes)
		start = end - limit
		if start < 0 {
			start = 0
		}
	}
	return string(runes[start:end])
}

func onlineHelpSpanRuneIndex(line string, spans []string) int {
	folded := line
	if onlineHelpSpansNeedCaseFold(spans) {
		folded = strings.ToLower(line)
	}
	best := -1
	for _, span := range spans {
		probe := span
		if onlineHelpSpansNeedCaseFold([]string{span}) {
			probe = strings.ToLower(span)
		}
		byteAt := strings.Index(folded, probe)
		if byteAt < 0 {
			continue
		}
		runeAt := utf8.RuneCountInString(folded[:byteAt])
		if best < 0 || runeAt < best {
			best = runeAt
		}
	}
	return best
}

func onlineHelpTrimRunes(text string, n int) string {
	if utf8.RuneCountInString(text) <= n {
		return text
	}
	return string([]rune(text)[:n])
}

func onlineHelpSpansCovered(covered []bool) bool {
	for _, ok := range covered {
		if !ok {
			return false
		}
	}
	return true
}
