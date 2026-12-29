package knowledge

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"time"
)

func ensureSchema(ctx context.Context, db *sql.DB) error {
	version, err := detectSchemaVersion(ctx, db)
	if err != nil {
		return err
	}
	if version >= knowledgeSchemaVersionV2 {
		return ensureCurrentKnowledgeMaintenance(ctx, db)
	}
	legacy, err := tableExists(ctx, db, "knowledge_sources")
	if err != nil {
		return err
	}
	if err := createTables(db); err != nil {
		return err
	}
	if err := createSchemaV2(ctx, db); err != nil {
		return err
	}
	if err := scrubLegacyImageAssetPaths(ctx, db); err != nil {
		return err
	}
	if version == 0 && legacy {
		if err := migrateV1ToV2(ctx, db); err != nil {
			return err
		}
	}
	if err := repairStructuredColumnNormalization(ctx, db); err != nil {
		return err
	}
	if err := repairStructuredCellValues(ctx, db); err != nil {
		return err
	}
	// Run the spreadsheet identity step during the creating open as well. The
	// v2 maintenance path skips a locked index creation for the next open, but
	// a database born without idx_kb_tables_source_sheet_key then takes the
	// busy_timeout wait on every later open while an import holds the writer.
	if err := ensureSpreadsheetIdentitySchema(ctx, db); err != nil {
		return err
	}
	return setSchemaVersion(ctx, db, knowledgeSchemaVersionV2)
}

// ensureCurrentKnowledgeMaintenance applies any v2 table or index that is
// missing, then skips the image scrub when a read shows the rows are already
// clean. CREATE and the scrub UPDATE are writes. A folder import that still
// holds a transaction makes every knowledge open wait out busy_timeout and
// then surface SQLITE_BUSY. A locked scrub is skipped for this open and
// retried on the next one; readers still see the last committed snapshot.
// A missing schema object is not skipped: opening without it would hide a
// real migration failure.
func ensureCurrentKnowledgeMaintenance(ctx context.Context, db *sql.DB) error {
	if err := ensureDocumentNodeIndexedColumns(ctx, db); err != nil {
		return err
	}
	if err := ensureKnowledgeOrganizationSchema(ctx, db); err != nil {
		return err
	}
	if err := ensureKnowledgeSourceMachines(ctx, db); err != nil {
		return err
	}
	incomplete, err := knowledgeSchemaV2Incomplete(ctx, db)
	if err != nil {
		return err
	}
	if incomplete {
		if err := createSchemaV2(ctx, db); err != nil {
			return err
		}
	}
	if err := ensureKnowledgeBodyParent(ctx, db); err != nil {
		return err
	}
	if err := ensureKnowledgeForeignKeyIndexes(ctx, db); err != nil && !IsSQLiteLockedError(err) {
		return err
	}
	if err := alignCardOwnersFromSources(ctx, db); err != nil && !IsSQLiteLockedError(err) {
		return err
	}
	// The scrub UPDATE takes a reserved lock. On a clean database it matches
	// nothing, so a read is enough and knowledge settings can open while a
	// folder import holds its own write transaction. A busy scrub is retried
	// on the next open.
	needed, err := legacyImageAssetScrubNeeded(ctx, db)
	if err != nil {
		if IsSQLiteLockedError(err) {
			return nil
		}
		return err
	}
	if needed {
		if err := scrubLegacyImageAssetPaths(ctx, db); err != nil {
			if IsSQLiteLockedError(err) {
				return nil
			}
			return err
		}
	}
	if err := repairStructuredColumnNormalization(ctx, db); err != nil {
		if IsSQLiteLockedError(err) {
			return nil
		}
		return err
	}
	if err := repairStructuredCellValues(ctx, db); err != nil {
		if IsSQLiteLockedError(err) {
			return nil
		}
		return err
	}
	if err := ensureSpreadsheetIdentitySchema(ctx, db); err != nil {
		if IsSQLiteLockedError(err) {
			return nil
		}
		return err
	}
	return nil
}

func legacyImageAssetScrubNeeded(ctx context.Context, db *sql.DB) (bool, error) {
	var found int
	err := db.QueryRowContext(ctx, `SELECT 1 FROM document_nodes
		WHERE json_type(COALESCE(metadata_json, '{}'), '$.image_asset_path') IS NOT NULL
		   OR json_type(COALESCE(metadata_json, '{}'), '$.image_asset_id') != 'text'
		   OR (
				json_type(COALESCE(metadata_json, '{}'), '$.image_asset_id') = 'text'
				AND (
					length(json_extract(COALESCE(metadata_json, '{}'), '$.image_asset_id')) NOT BETWEEN 1 AND 200
					OR json_extract(COALESCE(metadata_json, '{}'), '$.image_asset_id') GLOB '*[^A-Za-z0-9_-]*'
				)
		   )
		LIMIT 1`).Scan(&found)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("knowledge sqlite probe legacy image asset paths: %w", err)
	}
	return true, nil
}

// scrubLegacyImageAssetPaths removes the historical metadata fields that do
// not satisfy the managed-image contract. image_asset_path can disclose a
// host path, and image_asset_id must be a canonical opaque token just like
// IDs accepted on new writes.
func scrubLegacyImageAssetPaths(ctx context.Context, db *sql.DB) error {
	if db == nil {
		return nil
	}
	if _, err := db.ExecContext(ctx, `UPDATE document_nodes
		SET metadata_json = json_remove(COALESCE(metadata_json, '{}'), '$.image_asset_path')
		WHERE json_type(COALESCE(metadata_json, '{}'), '$.image_asset_path') IS NOT NULL`); err != nil {
		return fmt.Errorf("knowledge sqlite scrub legacy image asset paths: %w", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE document_nodes
		SET metadata_json = json_remove(COALESCE(metadata_json, '{}'), '$.image_asset_id'),
			image_asset_id = ''
		WHERE json_type(COALESCE(metadata_json, '{}'), '$.image_asset_id') != 'text'
		   OR length(json_extract(COALESCE(metadata_json, '{}'), '$.image_asset_id')) NOT BETWEEN 1 AND 200
		   OR json_extract(COALESCE(metadata_json, '{}'), '$.image_asset_id') GLOB '*[^A-Za-z0-9_-]*'`); err != nil {
		return fmt.Errorf("knowledge sqlite scrub invalid image asset IDs: %w", err)
	}
	return nil
}

func detectSchemaVersion(ctx context.Context, db *sql.DB) (int, error) {
	exists, err := tableExists(ctx, db, "kb_meta")
	if err != nil || !exists {
		return 0, err
	}
	var raw string
	err = db.QueryRowContext(ctx, `SELECT value FROM kb_meta WHERE key = 'schema_version'`).Scan(&raw)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("knowledge sqlite detect schema version: %w", err)
	}
	version, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("knowledge sqlite invalid schema version %q: %w", raw, err)
	}
	return version, nil
}

func setSchemaVersion(ctx context.Context, db *sql.DB, version int) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	entries := map[string]string{
		"schema_version": strconv.Itoa(version),
		"migrated_at":    now,
	}
	for key, value := range entries {
		if _, err := db.ExecContext(ctx, `INSERT INTO kb_meta(key, value) VALUES (?, ?)
			ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value); err != nil {
			return fmt.Errorf("knowledge sqlite set schema version: %w", err)
		}
	}
	return nil
}

func tableExists(ctx context.Context, db *sql.DB, name string) (bool, error) {
	var count int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type IN ('table', 'view') AND name = ?`, name).Scan(&count); err != nil {
		return false, fmt.Errorf("knowledge sqlite inspect table %q: %w", name, err)
	}
	return count > 0, nil
}

func ensureKnowledgeForeignKeyIndexes(ctx context.Context, db *sql.DB) error {
	indexes := []struct {
		name string
		ddl  string
	}{
		{"idx_cards_source_id", `CREATE INDEX IF NOT EXISTS idx_cards_source_id ON knowledge_cards(source_id)`},
		{"idx_cards_node_id", `CREATE INDEX IF NOT EXISTS idx_cards_node_id ON knowledge_cards(node_id) WHERE node_id IS NOT NULL`},
		{"idx_facts_card_id", `CREATE INDEX IF NOT EXISTS idx_facts_card_id ON knowledge_facts(card_id)`},
		{"idx_facts_source_id", `CREATE INDEX IF NOT EXISTS idx_facts_source_id ON knowledge_facts(source_id)`},
		{"idx_import_items_source_id", `CREATE INDEX IF NOT EXISTS idx_import_items_source_id ON knowledge_import_items(source_id) WHERE source_id IS NOT NULL`},
	}
	rows, err := db.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'index' AND name IN ('idx_cards_source_id', 'idx_cards_node_id', 'idx_facts_card_id', 'idx_facts_source_id', 'idx_import_items_source_id')`)
	if err != nil {
		return fmt.Errorf("knowledge sqlite inspect foreign key indexes: %w", err)
	}
	existing := make(map[string]struct{}, len(indexes))
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			_ = rows.Close()
			return fmt.Errorf("knowledge sqlite scan foreign key index: %w", err)
		}
		existing[name] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("knowledge sqlite iterate foreign key indexes: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("knowledge sqlite close foreign key index query: %w", err)
	}
	for _, idx := range indexes {
		if _, ok := existing[idx.name]; ok {
			continue
		}
		if _, err := db.ExecContext(ctx, idx.ddl); err != nil {
			return fmt.Errorf("knowledge sqlite create index %q: %w", idx.name, err)
		}
	}
	return nil
}
