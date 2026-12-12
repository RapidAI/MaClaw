package knowledge

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// deadlineHoldDistiller spends the caller deadline and, while it does, checks
// that SaveText has not left the write transaction open.
type deadlineHoldDistiller struct {
	store  *SQLiteStore
	called bool
	err    error
}

func (d *deadlineHoldDistiller) DistillCards(ctx context.Context, source Source, nodes []DocumentNode) ([]Card, error) {
	d.called = true
	probeCtx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	tx, err := d.store.db.BeginTx(probeCtx, nil)
	if err != nil {
		d.err = err
	} else {
		_ = tx.Rollback()
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestSaveTextCommitsWhenDistillMissesTheDeadline(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "knowledge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	distiller := &deadlineHoldDistiller{store: store}
	store.SetCardDistiller(distiller)

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	body := "设备 Mac mini，地址 znsoft-mini-marker，账号 znsoft。"
	source, err := store.SaveText(ctx, TextSaveRequest{
		Title:       "Mac mini 连接信息",
		Text:        body,
		DistillMode: DistillModeLLMIfAny,
	})
	if err != nil {
		t.Fatalf("SaveText: %v", err)
	}
	if source.ID == "" {
		t.Fatal("committed source has no id")
	}
	if !distiller.called {
		t.Fatal("distiller was not asked")
	}
	if distiller.err != nil {
		t.Fatalf("distillation ran while the write transaction was open: %v", distiller.err)
	}
	results, err := store.Search(context.Background(), SearchOptions{Query: "znsoft", Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(results) == 0 {
		var indexed string
		_ = store.db.QueryRowContext(context.Background(), `SELECT title || ' || ' || text FROM document_nodes_fts LIMIT 1`).Scan(&indexed)
		t.Fatalf("saved note is not searchable after the distill deadline; fts row: %q", indexed)
	}
	found := false
	for _, result := range results {
		if strings.Contains(result.Source.Title, "Mac mini") || strings.Contains(result.NodeTitle, "Mac mini") || strings.Contains(result.Snippet, "znsoft-mini-marker") || strings.Contains(result.Claim, "znsoft-mini-marker") || strings.Contains(result.Summary, "znsoft-mini-marker") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("hits did not include the saved note: %#v", results)
	}
}

func TestSaveTextDoesNotCommitACancelledCaller(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "knowledge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := store.SaveText(ctx, TextSaveRequest{Text: "这条不该落库 cancelledmarker"}); err == nil {
		t.Fatal("cancelled SaveText returned success")
	}
	results, err := store.Search(context.Background(), SearchOptions{Query: "cancelledmarker", Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 0 {
		t.Fatalf("cancelled note was stored: %#v", results)
	}
}
