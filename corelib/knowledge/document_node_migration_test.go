package knowledge

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

func TestOpenExistingV2DatabaseMigratesDocumentNodeIndexedColumns(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "knowledge.db")

	// Start from a valid v2 database, then rebuild document_nodes with the
	// pre-indexed-columns schema (no image_asset_id/chunk_index/extractor/language/script).
	initial, err := NewSQLiteStore(dbPath)
	if err != nil {
		t.Fatalf("NewSQLiteStore initial: %v", err)
	}
	if err := initial.Close(); err != nil {
		t.Fatalf("close initial: %v", err)
	}

	legacy, err := sql.Open("sqlite", knowledgeSQLiteDSN(dbPath))
	if err != nil {
		t.Fatalf("open legacy: %v", err)
	}
	defer legacy.Close()

	if _, err := legacy.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
		t.Fatalf("disable fk: %v", err)
	}
	if _, err := legacy.ExecContext(ctx, `DROP TABLE document_nodes`); err != nil {
		t.Fatalf("drop document_nodes: %v", err)
	}
	if _, err := legacy.ExecContext(ctx, `CREATE TABLE document_nodes (
		id TEXT PRIMARY KEY,
		source_id TEXT NOT NULL,
		parent_id TEXT,
		type TEXT NOT NULL,
		title TEXT,
		text TEXT,
		level INTEGER DEFAULT 0,
		page INTEGER DEFAULT 0,
		sheet_name TEXT,
		row_range TEXT,
		col_range TEXT,
		xpath TEXT,
		offset INTEGER DEFAULT 0,
		metadata_json TEXT,
		token_count INTEGER DEFAULT 0,
		FOREIGN KEY(source_id) REFERENCES knowledge_sources(id) ON DELETE CASCADE
	)`); err != nil {
		t.Fatalf("create legacy document_nodes: %v", err)
	}
	if _, err := legacy.ExecContext(ctx, `INSERT INTO knowledge_sources(id, kind, uri, title, fetched_at, content_hash, owner_id, status, created_at, updated_at)
		VALUES ('src-legacy', 'markdown', 'legacy.md', '北京天气记录', '2026-12-26T00:00:00Z', 'hash-1', 'desktop-user', 'ready', '2026-12-26T00:00:00Z', '2026-12-26T00:00:00Z')`); err != nil {
		t.Fatalf("insert source: %v", err)
	}
	if _, err := legacy.ExecContext(ctx, `INSERT INTO document_nodes(id, source_id, parent_id, type, title, text, level, offset, metadata_json, token_count)
		VALUES
		('node-parent', 'src-legacy', '', 'section', '北京天气', '北京冬季晴冷', 1, 0, '{"extractor":"markdown","language":"zh","script":"Hans"}', 10),
		('node-c2', 'src-legacy', 'node-parent', 'paragraph', '第二段', '夜间最低气温零下五度', 2, 20, '{"chunk_index":"2","extractor":"markdown","language":"zh","script":"Hans"}', 10),
		('node-c1', 'src-legacy', 'node-parent', 'paragraph', '第一段', '白天最高气温三度', 2, 10, '{"chunk_index":"1","extractor":"markdown","language":"zh","script":"Hans","image_asset_id":"img_abc_123"}', 10)`); err != nil {
		t.Fatalf("insert legacy nodes: %v", err)
	}
	if _, err := legacy.ExecContext(ctx, `INSERT INTO document_nodes_fts(node_id, title, text) VALUES
		('node-parent', '北京天气', '北京冬季晴冷'),
		('node-c1', '第一段', '白天最高气温三度'),
		('node-c2', '第二段', '夜间最低气温零下五度')`); err != nil {
		t.Fatalf("insert fts: %v", err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatalf("close legacy: %v", err)
	}

	// Reopening the existing v2 DB must migrate document_nodes and backfill the columns.
	store, err := NewSQLiteStore(dbPath)
	if err != nil {
		t.Fatalf("NewSQLiteStore reopen migrated: %v", err)
	}
	defer store.Close()

	family, err := store.loadChunkSiblings(ctx, "node-parent")
	if err != nil {
		t.Fatalf("loadChunkSiblings after v2 migration: %v", err)
	}
	if len(family.children) != 2 || family.children[0].id != "node-c1" || family.children[1].id != "node-c2" {
		t.Fatalf("unexpected chunk sibling order after backfill: %+v", family.children)
	}

	var imageAssetID, extractor, language, script string
	var chunkIndex int
	if err := store.db.QueryRowContext(ctx, `SELECT image_asset_id, chunk_index, extractor, language, script FROM document_nodes WHERE id = 'node-c1'`).
		Scan(&imageAssetID, &chunkIndex, &extractor, &language, &script); err != nil {
		t.Fatalf("query backfilled columns: %v", err)
	}
	if imageAssetID != "img_abc_123" || chunkIndex != 1 || extractor != "markdown" || language != "zh" || script != "Hans" {
		t.Fatalf("unexpected backfilled values: image=%q chunk=%d extractor=%q lang=%q script=%q",
			imageAssetID, chunkIndex, extractor, language, script)
	}

	if _, err := store.ListNodesBySource(ctx, "src-legacy", 10); err != nil {
		t.Fatalf("ListNodesBySource: %v", err)
	}
	if _, err := store.ListNodePreviewsBySource(ctx, "src-legacy", 10); err != nil {
		t.Fatalf("ListNodePreviewsBySource: %v", err)
	}
	if _, err := store.Stats(ctx); err != nil {
		t.Fatalf("Stats: %v", err)
	}

	// Opening an already-migrated DB must perform zero writes so it does not
	// fail with SQLITE_BUSY while another connection holds a write transaction.
	writer, err := sql.Open("sqlite", knowledgeSQLiteDSN(dbPath))
	if err != nil {
		t.Fatalf("open writer: %v", err)
	}
	defer writer.Close()
	tx, err := writer.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin writer tx: %v", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE knowledge_sources SET title = title WHERE id = 'src-legacy'`); err != nil {
		_ = tx.Rollback()
		t.Fatalf("acquire write lock: %v", err)
	}
	defer tx.Rollback()

	reader, err := sql.Open("sqlite", dbPath+"?_pragma=busy_timeout(50)")
	if err != nil {
		t.Fatalf("open reader: %v", err)
	}
	defer reader.Close()
	if err := ensureDocumentNodeIndexedColumns(ctx, reader); err != nil {
		t.Fatalf("ensureDocumentNodeIndexedColumns should be read-only when already migrated: %v", err)
	}
}
