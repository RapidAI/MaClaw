package knowledge

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// A Chinese library entry whose title and body contain the Latin token "AI"
// must be retrieved by that token. The library list shows the title, so a
// query that is exactly the token in the title cannot come back empty.
func TestSearchFindsLatinTokenGluedInsideChineseTitle(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "knowledge.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()
	ctx := context.Background()

	title := "布布AI助手产品介绍"
	body := "布布AI助手是桌面工作伙伴。它帮助用户整理资料。"
	t.Logf("indexed title: %q", segmentTextForFTS(title))
	t.Logf("indexed body: %q", segmentTextForFTS(body))
	t.Logf("query expr: %q", buildFTSQuerySegmented("AI"))

	if _, err := store.SaveText(ctx, TextSaveRequest{Title: title, Text: body}); err != nil {
		t.Fatalf("SaveText: %v", err)
	}
	results, err := store.Search(ctx, SearchOptions{Query: "AI", Limit: 5})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(results) == 0 {
		var indexed string
		_ = store.db.QueryRowContext(ctx, `SELECT title || ' || ' || text FROM document_nodes_fts LIMIT 1`).Scan(&indexed)
		t.Fatalf("query AI returned no hits; fts row: %q", indexed)
	}
	found := false
	for _, result := range results {
		if strings.Contains(result.Source.Title, "布布AI助手") || strings.Contains(result.NodeTitle, "布布AI助手") || strings.Contains(result.CardTitle, "布布AI助手") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("hits did not include the AI source: %#v", results)
	}
}

// The title the library shows is the document name. A body that never repeats
// that name must still be found by a token that only the title carries.
func TestSearchFindsLatinTokenThatExistsOnlyInSourceTitle(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "knowledge.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()
	ctx := context.Background()
	if _, err := store.SaveText(ctx, TextSaveRequest{
		Title: "布布AI助手产品介绍",
		Text:  "这份说明讲桌面工作伙伴怎么整理资料、怎么回答问题。",
	}); err != nil {
		t.Fatalf("SaveText: %v", err)
	}
	results, err := store.Search(ctx, SearchOptions{Query: "AI", Limit: 5})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(results) == 0 {
		t.Fatal("query AI returned no hits for a title-only Latin token")
	}
}
