package toolresult

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestChunkTextPreservesMarkdownHeadingPath(t *testing.T) {
	var b strings.Builder
	b.WriteString("# Root Guide\n\n")
	b.WriteString(strings.Repeat("intro line for section padding\n", 140))
	b.WriteString("\n## Deployment\n\n### Windows\n\nRestart the daemon cleanly.\n")
	chunks := ChunkText(b.String(), 2048)
	if len(chunks) < 2 {
		t.Fatalf("expected multiple chunks, got %d", len(chunks))
	}
	found := false
	for _, ch := range chunks {
		if strings.Contains(ch.ContentOrText(), "Restart the daemon") {
			found = true
			if !strings.Contains(ch.Heading, "Deployment") || !strings.Contains(ch.Heading, "Windows") {
				t.Fatalf("expected hierarchical heading path, got %q", ch.Heading)
			}
		}
	}
	if !found {
		t.Fatal("target section missing from chunks")
	}
}

func (c Chunk) ContentOrText() string { return c.Text }

func TestReadQueriesMultiQueryRRFAndZeroPlaintextLeakOnEncrypted(t *testing.T) {
	root := t.TempDir()
	raw := buildReplayMixedCJK()
	proj, err := Project(ProjectOptions{
		ToolName:   "context_checkpoint",
		SessionKey: "owner",
		Content:    raw,
		Root:       root,
		ForceSpill: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if proj.Handle == nil || !proj.Handle.Encrypted {
		t.Fatal("expected encrypted handle")
	}
	ResetCompressionStats()
	res, err := Read(ReadOptions{
		ID:         proj.Handle.ID,
		SessionKey: "owner",
		Root:       root,
		Queries:    []string{"skydive_asr 下载失败", "context_compressor 无损检查点"},
		MaxMatches: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Matches < 2 {
		t.Fatalf("expected both queries to match, got matches=%d content=%s", res.Matches, res.Content)
	}
	if !strings.Contains(res.Content, "skydive_asr.go") || !strings.Contains(res.Content, "context_compressor.go") {
		t.Fatalf("expected both target hits in content:\n%s", res.Content)
	}
	formatted := FormatReadResult(res)
	if !strings.Contains(formatted, `queries: ["skydive_asr 下载失败","context_compressor 无损检查点"]`) {
		t.Fatalf("expected queries header in formatted multi-query result:\n%s", formatted)
	}
	st := GetCompressionStats()
	if st.MultiQueryCalls != 1 || st.SearchCalls != 1 || st.SearchZeroHits != 0 {
		t.Fatalf("unexpected stats: %+v", st)
	}

	// Ensure no plaintext sidecar index file was created on disk.
	err = filepath.WalkDir(root, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(d.Name()))
		if ext == ".db" || ext == ".sqlite" || ext == ".idx" || ext == ".txt" {
			t.Fatalf("unexpected plaintext file created alongside encrypted handle: %s", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestReadSingleQueryFallsBackToRankedChunksWhenLarge(t *testing.T) {
	root := t.TempDir()
	raw := buildReplayBuildLog()
	proj, err := Project(ProjectOptions{
		ToolName:   "bash",
		SessionKey: "owner",
		Content:    raw,
		Root:       root,
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := Read(ReadOptions{
		ID:         proj.Handle.ID,
		SessionKey: "owner",
		Root:       root,
		Query:      "TestWorkerPoolShutdown closed channel deadline",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Matches == 0 || !strings.Contains(res.Content, "worker_pool.go:218") {
		t.Fatalf("expected ranked fallback hit on build log, got matches=%d content=%s", res.Matches, res.Content)
	}
}

func TestParseArgsStringSlice(t *testing.T) {
	got := ParseArgsStringSlice(map[string]interface{}{
		"queries": []interface{}{"  panic  ", "", "PANIC", "timeout", 42},
	}, "queries")
	want := []string{"panic", "timeout", "42"}
	if len(got) != len(want) {
		t.Fatalf("got %v want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got[%d]=%q want %q", i, got[i], want[i])
		}
	}
}

func TestChunkTextLongLineUTF8Boundaries(t *testing.T) {
	// Single long line with 3-byte CJK runes; must not split any rune.
	raw := strings.Repeat("中文日志字段", 1200)
	chunks := ChunkText(raw, 1024)
	if len(chunks) < 2 {
		t.Fatalf("expected multiple chunks for long line, got %d", len(chunks))
	}
	var rebuilt strings.Builder
	for _, ch := range chunks {
		if len(ch.Text) > 1024 {
			t.Fatalf("chunk %d exceeded maxBytes: %d", ch.Index, len(ch.Text))
		}
		rebuilt.WriteString(ch.Text)
	}
	if rebuilt.String() != raw {
		t.Fatalf("rebuilt text mismatch: got %d bytes want %d", rebuilt.Len(), len(raw))
	}
}
