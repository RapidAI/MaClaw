package toolresult

import (
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
)

const (
	defaultSearchBeforeBytes = 256
	defaultSearchAfterBytes  = 512
	defaultSearchMaxMatches  = 5
	searchChunkBytes         = 64 * 1024
	maxTotalQueriesBytes     = 4096
)

// chunkSearcher is the internal seam for chunked multi-query ranking.
// The default implementation is pure Go in-memory BM25/trigram (works for both
// encrypted and plaintext handles without writing unencrypted index files).
type chunkSearcher interface {
	search(content string, queries []string, maxResults int) ([]Chunk, []RankedHit)
}

type inMemoryChunkSearcher struct{}

func (inMemoryChunkSearcher) search(content string, queries []string, maxResults int) ([]Chunk, []RankedHit) {
	chunks := ChunkText(content, defaultChunkMaxBytes)
	if len(chunks) == 0 {
		return nil, nil
	}
	texts := make([]string, len(chunks))
	headings := make([]string, len(chunks))
	for i, ch := range chunks {
		texts[i] = ch.Text
		headings[i] = ch.Heading
	}
	hits := RankTexts(texts, headings, queries, maxResults)
	return chunks, hits
}

var defaultChunkSearcher chunkSearcher = inMemoryChunkSearcher{}

type searchMatch struct {
	start int
	end   int
	text  string
}

type searchCollector struct {
	opts       ReadOptions
	readRange  func(start, end int) (string, error)
	re         *regexp.Regexp
	matches    []searchMatch
	nextOffset int
	truncated  bool
	total      int
	err        error
}

func readSearchOpened(rootAbs, path string, file *os.File, size int64, opts ReadOptions) (ReadResult, error) {
	maxInt := int64(^uint(0) >> 1)
	if size < 0 || size > maxInt {
		return ReadResult{}, fmt.Errorf("toolresult: file is too large to address")
	}
	total := int(size)
	offset := min(max(opts.Offset, 0), total)
	limit := opts.Limit
	if limit <= 0 {
		limit = DefaultReadLimit
	}
	if limit > MaxReadLimit {
		limit = MaxReadLimit
	}
	opts.Limit = limit

	multiQueries := normalizeQueries(opts.Queries)
	if len(multiQueries) > 0 {
		queryBytes := 0
		for _, q := range multiQueries {
			queryBytes += len(q)
		}
		if queryBytes > maxTotalQueriesBytes {
			return ReadResult{}, fmt.Errorf("toolresult: queries exceed %d bytes", maxTotalQueriesBytes)
		}
		// Include single query if also provided.
		if single := strings.TrimSpace(opts.Query); single != "" {
			multiQueries = normalizeQueries(append([]string{single}, multiQueries...))
		}
		return readRankedSearchOpened(rootAbs, path, file, size, opts, multiQueries)
	}

	query := strings.TrimSpace(opts.Query)
	if query == "" {
		return ReadResult{}, fmt.Errorf("toolresult: query is required for search")
	}
	if len(query) > 4096 {
		return ReadResult{}, fmt.Errorf("toolresult: query exceeds 4096 bytes")
	}
	re, err := regexp.Compile("(?i)" + regexp.QuoteMeta(query))
	if err != nil {
		return ReadResult{}, fmt.Errorf("toolresult: invalid query: %w", err)
	}
	opts.Query = query
	readRange := func(start, end int) (string, error) {
		data := make([]byte, end-start)
		n, err := file.ReadAt(data, int64(start))
		if err != nil && err != io.EOF {
			return "", fmt.Errorf("toolresult: read search window: %w", err)
		}
		if n != len(data) {
			return "", fmt.Errorf("toolresult: short search window: got %d bytes, want %d", n, len(data))
		}
		startAligned, endAligned := alignUTF8ReadWindow(data, 0, len(data))
		return string(data[startAligned:endAligned]), nil
	}
	collector := searchCollector{opts: opts, readRange: readRange, re: re, nextOffset: total, total: total}
	var plain []byte
	if strings.HasSuffix(path, encryptedSuffix) {
		plain, err = readStorePayload(rootAbs, path, file, size)
		if err != nil {
			return ReadResult{}, err
		}
		total = len(plain)
		offset = min(offset, total)
		collector.total = total
		collector.nextOffset = total
		collector.readRange = func(start, end int) (string, error) {
			data := plain[start:end]
			startAligned, endAligned := alignUTF8ReadWindow(data, 0, len(data))
			return string(data[startAligned:endAligned]), nil
		}
		collector.scan(plain, 0)
	} else {
		err = collector.scanFile(file, offset, total)
	}
	if err != nil {
		return ReadResult{}, err
	}
	if collector.err != nil {
		return ReadResult{}, collector.err
	}
	if !collector.truncated {
		collector.nextOffset = total
	}
	afterRead, err := file.Stat()
	if err != nil {
		return ReadResult{}, fmt.Errorf("toolresult: stat after search: %w", err)
	}
	if afterRead.Size() != size {
		return ReadResult{}, fmt.Errorf("toolresult: file changed during search")
	}
	if len(collector.matches) == 0 && total >= MinChunkSearchBytes {
		var content string
		if plain != nil {
			content = string(plain)
		} else {
			var rerr error
			content, rerr = readFullValidated(file, total)
			if rerr != nil {
				return ReadResult{}, rerr
			}
		}
		chunks, hits := defaultChunkSearcher.search(content, []string{query}, maxMatchesOrDefault(opts.MaxMatches))
		if len(hits) > 0 {
			rendered, used := renderRankedHits(chunks, hits, limit)
			out := ReadResult{
				Content:       rendered,
				Path:          path,
				ID:            handleIDFromPath(path, opts.ID),
				Offset:        offset,
				ReturnedBytes: len(rendered),
				TotalBytes:    total,
				Truncated:     false,
				NextOffset:    total,
				Query:         query,
				Matches:       used,
			}
			if next, url := fetchTrailerForRead(plain, file, size); next > 0 {
				out.FetchNextOffset, out.FetchURL = next, url
			}
			return out, nil
		}
	}

	content := collector.render()
	out := ReadResult{
		Content:       content,
		Path:          path,
		ID:            handleIDFromPath(path, opts.ID),
		Offset:        offset,
		ReturnedBytes: len(content),
		TotalBytes:    total,
		Truncated:     collector.truncated,
		NextOffset:    collector.nextOffset,
		Query:         query,
		Matches:       len(collector.matches),
	}
	if next, url := fetchTrailerForRead(plain, file, size); next > 0 {
		out.FetchNextOffset, out.FetchURL = next, url
	}
	return out, nil
}

func readRankedSearchOpened(rootAbs, path string, file *os.File, size int64, opts ReadOptions, queries []string) (ReadResult, error) {
	var (
		plain   []byte
		content string
		total   int
		err     error
	)
	if strings.HasSuffix(path, encryptedSuffix) {
		plain, err = readStorePayload(rootAbs, path, file, size)
		if err != nil {
			return ReadResult{}, err
		}
		total = len(plain)
		content = string(plain)
	} else {
		maxInt := int64(^uint(0) >> 1)
		if size < 0 || size > maxInt {
			return ReadResult{}, fmt.Errorf("toolresult: file is too large to address")
		}
		total = int(size)
		content, err = readFullValidated(file, total)
		if err != nil {
			return ReadResult{}, err
		}
	}
	afterRead, err := file.Stat()
	if err != nil {
		return ReadResult{}, fmt.Errorf("toolresult: stat after search: %w", err)
	}
	if afterRead.Size() != size {
		return ReadResult{}, fmt.Errorf("toolresult: file changed during search")
	}

	chunks, hits := defaultChunkSearcher.search(content, queries, maxMatchesOrDefault(opts.MaxMatches))
	rendered, used := renderRankedHits(chunks, hits, opts.Limit)
	out := ReadResult{
		Content:       rendered,
		Path:          path,
		ID:            handleIDFromPath(path, opts.ID),
		Offset:        0,
		ReturnedBytes: len(rendered),
		TotalBytes:    total,
		Truncated:     false,
		NextOffset:    total,
		Queries:       queries,
		Matches:       used,
	}
	if len(queries) == 1 {
		out.Query = queries[0]
	}
	if next, url := fetchTrailerForRead(plain, file, size); next > 0 {
		out.FetchNextOffset, out.FetchURL = next, url
	}
	return out, nil
}

func readFullValidated(file *os.File, total int) (string, error) {
	data := make([]byte, total)
	n, err := file.ReadAt(data, 0)
	if err != nil && err != io.EOF {
		return "", fmt.Errorf("toolresult: read ranked search content: %w", err)
	}
	if n != total {
		return "", fmt.Errorf("toolresult: short read for ranked search: got %d bytes, want %d", n, total)
	}
	return string(data), nil
}

func maxMatchesOrDefault(n int) int {
	if n <= 0 {
		return defaultSearchMaxMatches
	}
	return n
}

func handleIDFromPath(path, fallback string) string {
	if base := filepathBase(path); strings.HasSuffix(base, ".txt") {
		return strings.TrimSuffix(base, ".txt")
	} else if strings.HasSuffix(base, encryptedSuffix) {
		return strings.TrimSuffix(base, encryptedSuffix)
	}
	return strings.TrimSpace(fallback)
}

func fetchTrailerForRead(plain []byte, file *os.File, size int64) (int, string) {
	if plain != nil {
		return parseFetchTrailer(plainTail(plain, fetchTrailerTailBytes))
	}
	return fetchTrailerOfSpill(file, size)
}

func renderRankedHits(chunks []Chunk, hits []RankedHit, limit int) (string, int) {
	if len(hits) == 0 {
		return "", 0
	}
	if limit <= 0 {
		limit = DefaultReadLimit
	}
	var b strings.Builder
	used := 0
	for i, h := range hits {
		ch := chunks[h.Index]
		var block strings.Builder
		if i > 0 {
			block.WriteString("\n---\n")
		}
		fmt.Fprintf(&block, "[match_offset: %d..%d", ch.StartByte, ch.EndByte)
		if ch.Heading != "" {
			fmt.Fprintf(&block, " | %s", ch.Heading)
		}
		if len(h.MatchedQueries) > 0 {
			fmt.Fprintf(&block, " | queries: %s", strings.Join(h.MatchedQueries, ", "))
		}
		block.WriteString("]\n")
		block.WriteString(ch.Text)
		if b.Len()+block.Len() > limit && used > 0 {
			break
		}
		if b.Len()+block.Len() > limit {
			rem := limit - b.Len()
			if rem <= 64 {
				break
			}
			s := block.String()
			_, end := alignUTF8ReadWindow([]byte(s), 0, rem)
			b.WriteString(s[:end])
			used++
			break
		}
		b.WriteString(block.String())
		used++
	}
	return b.String(), used
}

func filepathBase(path string) string {
	if i := strings.LastIndexAny(path, `/\\`); i >= 0 {
		return path[i+1:]
	}
	return path
}

func (c *searchCollector) scanFile(file *os.File, offset, total int) error {
	carry := make([]byte, 0)
	for pos := offset; pos < total && !c.truncated; {
		n := min(searchChunkBytes, total-pos)
		chunk := make([]byte, n)
		read, err := file.ReadAt(chunk, int64(pos))
		if err != nil && err != io.EOF {
			return fmt.Errorf("toolresult: read search chunk: %w", err)
		}
		if read != n {
			return fmt.Errorf("toolresult: short search chunk: got %d bytes, want %d", read, n)
		}
		data := make([]byte, 0, len(carry)+len(chunk))
		data = append(data, carry...)
		data = append(data, chunk...)
		c.scan(data, pos-len(carry))
		keep := min(len(c.opts.Query)-1, len(data))
		carry = append(carry[:0], data[len(data)-keep:]...)
		pos += n
	}
	return nil
}

func (c *searchCollector) scan(data []byte, base int) {
	for _, loc := range c.re.FindAllIndex(data, -1) {
		if c.truncated {
			return
		}
		start := base + loc[0]
		end := base + loc[1]
		if start < c.opts.Offset {
			continue
		}
		before := c.opts.BeforeBytes
		if before <= 0 {
			before = defaultSearchBeforeBytes
		}
		after := c.opts.AfterBytes
		if after <= 0 {
			after = defaultSearchAfterBytes
		}
		contextStart := max(c.opts.Offset, start-before)
		contextEnd := min(c.total, end+after)
		text, err := c.readRange(contextStart, contextEnd)
		if err != nil {
			c.err = err
			c.truncated = true
			c.nextOffset = start
			return
		}
		if len(c.matches) > 0 && contextStart <= c.matches[len(c.matches)-1].end {
			last := &c.matches[len(c.matches)-1]
			if contextEnd <= last.end {
				c.nextOffset = end
				continue
			}
			merged, err := c.readRange(last.start, contextEnd)
			if err != nil {
				c.err = err
				c.truncated = true
				c.nextOffset = start
				return
			}
			last.end = contextEnd
			last.text = merged
			c.nextOffset = end
			continue
		}
		c.matches = append(c.matches, searchMatch{start: contextStart, end: contextEnd, text: text})
		c.nextOffset = end
		maxMatches := c.opts.MaxMatches
		if maxMatches <= 0 {
			maxMatches = defaultSearchMaxMatches
		}
		if len(c.matches) >= maxMatches || c.contentBytes() > c.opts.Limit {
			c.truncated = true
			return
		}
	}
}

func (c *searchCollector) contentBytes() int {
	total := 0
	for _, match := range c.matches {
		total += len(match.text) + 32
	}
	return total
}

func (c *searchCollector) render() string {
	var b strings.Builder
	for i, match := range c.matches {
		if i > 0 {
			b.WriteString("\n---\n")
		}
		fmt.Fprintf(&b, "[match_offset: %d]\n%s", match.start, match.text)
	}
	return b.String()
}
