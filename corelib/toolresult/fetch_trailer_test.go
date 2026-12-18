package toolresult

import (
	"strings"
	"testing"
)

func TestParseFetchTrailerLegacyFooter(t *testing.T) {
	tail := "body…\n\n--- 完整性信号 ---\nhas_more: true\nnext_offset: 16384\n继续读取时请传入 offset=16384\nurl=https://example.com/src.rs\n"
	next, url := parseFetchTrailer(tail)
	if next != 16384 {
		t.Fatalf("next_offset = %d, want 16384", next)
	}
	if url != "https://example.com/src.rs" {
		t.Fatalf("url = %q", url)
	}
}

func TestParseFetchTrailerContinuationFooter(t *testing.T) {
	tail := "body…\n\n--- Continuation ---\nhas_more: true\nnext_offset: 5000\nPass offset=5000 to continue reading.\n"
	next, url := parseFetchTrailer(tail)
	if next != 5000 || url != "" {
		t.Fatalf("next=%d url=%q", next, url)
	}
}

func TestParseFetchTrailerIgnoresCompleteFetchFooter(t *testing.T) {
	tail := "body…\n\n--- 完整性信号 ---\nhas_more: false\nnext_offset: 0\n"
	if next, _ := parseFetchTrailer(tail); next != 0 {
		t.Fatalf("a complete fetch must not advertise a continuation: %d", next)
	}
}

func TestParseFetchTrailerPrefersTheLastMarker(t *testing.T) {
	// A fetched page can quote a literal trailer block in its own body. The
	// real trailer is appended after the content, so the last marker wins;
	// parsing the first would hand the model the body's stale offset.
	tail := "the article ended with:\n\n--- Continuation ---\nhas_more: true\nnext_offset: 999\nPass offset=999 to continue reading.\n\n--- 完整性信号 ---\nhas_more: true\nnext_offset: 16384\n继续读取时请传入 offset=16384\nurl=https://example.com/src.rs\n"
	next, url := parseFetchTrailer(tail)
	if next != 16384 || url != "https://example.com/src.rs" {
		t.Fatalf("next=%d url=%q, want the appended trailer's 16384", next, url)
	}
}

func TestParseFetchTrailerIgnoresPageBody(t *testing.T) {
	tail := "the article quoted a literal next_offset: 99 line and has_more: false markers\n"
	if next, _ := parseFetchTrailer(tail); next != 0 {
		t.Fatalf("body text without the trailer block must not parse: %d", next)
	}
}

// A spilled web_fetch page only holds the first fetched window. Once the
// spill is exhausted (truncated false), the read response must point at
// web_fetch itself — paging read_tool_result burned an explorer's whole
// iteration budget on a remainder it will never hold.
func TestFormatReadResultRedirectsExhaustedFetchSpillToWebFetch(t *testing.T) {
	got := FormatReadResult(ReadResult{
		ID: "fetch", Offset: 16000, ReturnedBytes: 0, TotalBytes: 16825,
		Truncated: false, Query: "pub fn solve", Matches: 0,
		FetchNextOffset: 16384, FetchURL: "https://example.com/src.rs",
	})
	if !strings.Contains(got, "call web_fetch with url=https://example.com/src.rs and offset=16384") {
		t.Fatalf("exhausted fetch spill must redirect to web_fetch offset: %q", got)
	}
	// Mid-spill pages keep the paging hint; the redirect only fires when the
	// spill itself is done (the fetch trailer is on the last page).
	mid := FormatReadResult(ReadResult{
		ID: "fetch", Offset: 0, ReturnedBytes: 100, TotalBytes: 200,
		Truncated: true, NextOffset: 100, FetchNextOffset: 16384,
	})
	if strings.Contains(mid, "call web_fetch with") {
		t.Fatalf("a mid-spill page must keep the paging hint: %q", mid)
	}
	plain := FormatReadResult(ReadResult{
		ID: "bash", Offset: 0, ReturnedBytes: 100, TotalBytes: 100,
	})
	if strings.Contains(plain, "call web_fetch with") {
		t.Fatalf("a non-fetch spill must not carry the redirect: %q", plain)
	}
}

func TestReadAttachesFetchTrailerFromSpillTail(t *testing.T) {
	dir := t.TempDir()
	window := strings.Repeat("x", 20000)
	content := "URL: https://example.com/big\n\n" + window +
		"\n\n--- 完整性信号 ---\nhas_more: true\nnext_offset: 16384\n继续读取时请传入 offset=16384\nurl=https://example.com/big\n"
	proj, err := Project(ProjectOptions{ToolName: "web_fetch", SessionKey: "u", Content: content, Root: dir})
	if err != nil {
		t.Fatal(err)
	}
	if !proj.Spilled || proj.Handle == nil {
		t.Fatalf("expected spill: %+v", proj)
	}
	res, err := Read(ReadOptions{ID: proj.Handle.ID, SessionKey: "u", Root: dir, Offset: 16384})
	if err != nil {
		t.Fatal(err)
	}
	if res.FetchNextOffset != 16384 || res.FetchURL != "https://example.com/big" {
		t.Fatalf("trailer fields missing: next=%d url=%q", res.FetchNextOffset, res.FetchURL)
	}
	if !strings.Contains(FormatReadResult(res), "offset=16384") {
		t.Fatalf("formatted read must carry the redirect: %s", tailLines(FormatReadResult(res), 4))
	}

	// A search that misses must carry the same redirect: the keyword can sit
	// past the fetched window, and that miss is what looped the model.
	miss, err := Read(ReadOptions{ID: proj.Handle.ID, SessionKey: "u", Root: dir, Query: "pub fn solve"})
	if err != nil {
		t.Fatal(err)
	}
	if miss.Matches != 0 {
		t.Fatalf("unexpected matches: %d", miss.Matches)
	}
	if miss.FetchNextOffset != 16384 || !strings.Contains(FormatReadResult(miss), "call web_fetch with") {
		t.Fatalf("a missed search must redirect to web_fetch: next=%d fmt=%s", miss.FetchNextOffset, tailLines(FormatReadResult(miss), 4))
	}

	// A spill without a fetch trailer stays hint-free.
	plain, err := Project(ProjectOptions{ToolName: "bash", SessionKey: "u", Content: strings.Repeat("log\n", 6000), Root: dir})
	if err != nil {
		t.Fatal(err)
	}
	bash, err := Read(ReadOptions{ID: plain.Handle.ID, SessionKey: "u", Root: dir, Offset: 0})
	if err != nil {
		t.Fatal(err)
	}
	if bash.FetchNextOffset != 0 || strings.Contains(FormatReadResult(bash), "call web_fetch with") {
		t.Fatalf("non-fetch spill must not redirect: %+v", bash)
	}
}

func tailLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// The handle footer is the FIRST instruction a model sees on a spill. For a
// web_fetch spill the generic "完整结果已落盘" is false — the spill holds only
// the first fetched window — and that promise is what sent the 2026-12-18
// explorer into read_tool_result paging. A fetch-trailer preview must get
// the fetch-specific footer; other tools keep the generic one.
func TestAppendHandleFooterNamesTheFetchContinuation(t *testing.T) {
	fetchPreview := "URL: https://example.com/big\n\n" + strings.Repeat("x", 300) +
		"\n\n--- 完整性信号 ---\nhas_more: true\nnext_offset: 16384\n继续读取时请传入 offset=16384\nurl=https://example.com/big"
	h := &Handle{ID: "fetch", ToolName: "web_fetch"}
	got := appendHandleFooter(fetchPreview, h)
	if strings.Contains(got, "完整结果已落盘") {
		t.Fatalf("a fetch spill footer must not promise the full page: %s", got)
	}
	if !strings.Contains(got, "web_fetch 本身续读") || !strings.Contains(got, "offset=<页脚 next_offset 那一行的整数>") {
		t.Fatalf("fetch footer must redirect to web_fetch offset: %s", got)
	}

	// Without the trailer (a fully fetched page, or a different window shape)
	// the generic footer stands.
	full := appendHandleFooter("URL: https://example.com/small\nbody", h)
	if !strings.Contains(full, "完整结果已落盘") || strings.Contains(full, "web_fetch 本身续读") {
		t.Fatalf("a trailer-free fetch spill keeps the generic footer: %s", full)
	}

	// Other tools never see the fetch variant.
	bash := appendHandleFooter("log line\n--- 完整性信号 ---\nhas_more: true\nnext_offset: 9", &Handle{ID: "sh", ToolName: "bash"})
	if !strings.Contains(bash, "完整结果已落盘") {
		t.Fatalf("non-fetch tools keep the generic footer: %s", bash)
	}
}

// The fitted preview plus the fetch footer must stay inside the projection
// limit: budgeting the fit loop against the generic footer's width let the
// longer fetch hint push the assembled preview past the budget.
func TestProjectFetchSpillPreviewPlusFooterStaysInLimit(t *testing.T) {
	dir := t.TempDir()
	limit := 6000
	window := strings.Repeat("x", 9000)
	content := "URL: https://example.com/big\n\n" + window +
		"\n\n--- 完整性信号 ---\nhas_more: true\nnext_offset: 8192\n继续读取时请传入 offset=8192\nurl=https://example.com/big"
	proj, err := Project(ProjectOptions{
		ToolName:   "web_fetch",
		SessionKey: "u",
		Content:    content,
		Root:       dir,
		Limit:      limit,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !proj.Spilled || proj.Handle == nil {
		t.Fatalf("expected spill: %+v", proj)
	}
	if len(proj.Preview) > limit {
		t.Fatalf("assembled preview is %d bytes, over the %d limit", len(proj.Preview), limit)
	}
	if !strings.Contains(proj.Preview, "web_fetch 本身续读") {
		t.Fatalf("fetch footer hint missing from the fitted preview: %s", tailLines(proj.Preview, 3))
	}
	if !strings.Contains(proj.Preview, HandleFooterMarker) {
		t.Fatalf("handle footer missing: %s", tailLines(proj.Preview, 3))
	}
}
