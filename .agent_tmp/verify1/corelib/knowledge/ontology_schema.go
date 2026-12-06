package knowledge

import (
	"context"
	"database/sql"
	"fmt"
)

const embeddingEntityOntologyTerm = "ontology_term"

func (s *SQLiteStore) SetDataOntologyEnabled(ctx context.Context, enabled bool) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("knowledge store is nil")
	}
	s.dataOntologyEnabled.Store(enabled)
	return ensureDataOntologySchema(ctx, s.db, enabled)
}

func (s *SQLiteStore) DataOntologyEnabled() bool {
	return s != nil && s.dataOntologyEnabled.Load()
}

// ensureDataOntologySchema creates the ontology working tables only when the
// switch is on, or when those tables are already present. It does not create
// kb_ontology_published_baselines.
func ensureDataOntologySchema(ctx context.Context, db *sql.DB, enabled bool) error {
	if db == nil {
		return fmt.Errorf("knowledge store is nil")
	}
	if !enabled {
		exists, err := tableExists(ctx, db, "kb_ontology_terms")
		if err != nil || !exists {
			return err
		}
	}
	for _, stmt := range dataOntologySchemaStatements() {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("knowledge ontology schema: %w", err)
		}
	}
	if err := ensureOntologyPublishColumns(ctx, db); err != nil {
		return err
	}
	return nil
}

func dataOntologySchemaStatements() []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS kb_ontology_terms (
			id TEXT PRIMARY KEY,
			owner_key TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			family_key TEXT NOT NULL,
			name TEXT NOT NULL,
			normalized_name TEXT NOT NULL,
			synonyms_json TEXT NOT NULL,
			description TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL,
			origin TEXT NOT NULL,
			edited INTEGER NOT NULL DEFAULT 0,
			asset_id TEXT NOT NULL DEFAULT '',
			revision INTEGER NOT NULL DEFAULT 0,
			compile_id TEXT,
			embedding BLOB,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_kb_ontology_terms_family ON kb_ontology_terms(owner_key, family_key, normalized_name)`,
		`CREATE TABLE IF NOT EXISTS kb_ontology_term_bindings (
			term_id TEXT NOT NULL,
			dataset_id TEXT NOT NULL,
			column_id TEXT NOT NULL,
			source_id TEXT NOT NULL,
			broken INTEGER NOT NULL DEFAULT 0,
			origin TEXT NOT NULL DEFAULT 'local',
			asset_id TEXT NOT NULL DEFAULT '',
			revision INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (term_id, dataset_id, column_id),
			FOREIGN KEY(dataset_id) REFERENCES kb_tables(id) ON DELETE CASCADE,
			FOREIGN KEY(column_id) REFERENCES kb_columns(id) ON DELETE CASCADE,
			FOREIGN KEY(source_id) REFERENCES knowledge_sources(id) ON DELETE CASCADE
		)`,
		`CREATE INDEX IF NOT EXISTS idx_kb_ontology_bindings_column ON kb_ontology_term_bindings(column_id)`,
		`CREATE INDEX IF NOT EXISTS idx_kb_ontology_bindings_source ON kb_ontology_term_bindings(source_id)`,
		`CREATE TABLE IF NOT EXISTS kb_ontology_joins (
			id TEXT PRIMARY KEY,
			left_dataset_id TEXT NOT NULL,
			left_column_id TEXT NOT NULL,
			right_dataset_id TEXT NOT NULL,
			right_column_id TEXT NOT NULL,
			status TEXT NOT NULL,
			broken INTEGER NOT NULL DEFAULT 0,
			origin TEXT NOT NULL DEFAULT 'local',
			asset_id TEXT NOT NULL DEFAULT '',
			revision INTEGER NOT NULL DEFAULT 0,
			compile_id TEXT,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			FOREIGN KEY(left_dataset_id) REFERENCES kb_tables(id) ON DELETE CASCADE,
			FOREIGN KEY(left_column_id) REFERENCES kb_columns(id) ON DELETE CASCADE,
			FOREIGN KEY(right_dataset_id) REFERENCES kb_tables(id) ON DELETE CASCADE,
			FOREIGN KEY(right_column_id) REFERENCES kb_columns(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS kb_ontology_metrics (
			id TEXT PRIMARY KEY,
			term_id TEXT,
			dataset_id TEXT NOT NULL,
			name TEXT NOT NULL,
			normalized_name TEXT NOT NULL,
			grain_json TEXT NOT NULL,
			expr_json TEXT NOT NULL,
			status TEXT NOT NULL,
			edited INTEGER NOT NULL DEFAULT 0,
			broken INTEGER NOT NULL DEFAULT 0,
			broken_reason TEXT NOT NULL DEFAULT '',
			origin TEXT NOT NULL DEFAULT 'local',
			asset_id TEXT NOT NULL DEFAULT '',
			revision INTEGER NOT NULL DEFAULT 0,
			compile_id TEXT,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			FOREIGN KEY(dataset_id) REFERENCES kb_tables(id) ON DELETE CASCADE
		)`,
		`CREATE INDEX IF NOT EXISTS idx_kb_ontology_metrics_dataset ON kb_ontology_metrics(dataset_id, status, normalized_name)`,
		`CREATE TABLE IF NOT EXISTS kb_ontology_compiles (
			id TEXT PRIMARY KEY,
			source_id TEXT NOT NULL,
			dataset_id TEXT NOT NULL,
			generation INTEGER NOT NULL,
			status TEXT NOT NULL,
			error TEXT NOT NULL DEFAULT '',
			started_at TEXT NOT NULL,
			finished_at TEXT
		)`,
		`CREATE TABLE IF NOT EXISTS kb_ontology_suppressions (
			owner_key TEXT NOT NULL,
			kind TEXT NOT NULL,
			identity_key TEXT NOT NULL,
			created_at TEXT NOT NULL,
			PRIMARY KEY (owner_key, kind, identity_key)
		)`,
		`CREATE VIRTUAL TABLE IF NOT EXISTS kb_ontology_terms_fts USING fts5(term_id UNINDEXED, name, description, synonyms)`,
	}
}
