package knowledge

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/embedding"
)

const (
	embeddingEntityCard = "card"
	embeddingEntityNode = "node"
	embeddingEntityRow  = "table_row"
)

// embeddingModelIdentifier uses an explicit ID when an embedder exposes one.
// The fallback is deliberately conservative: vectors from different concrete
// implementations or dimensions never share a retrieval space.
// EmbeddingModelID is the retrieval-space identity persisted with each vector.
func EmbeddingModelID(emb embedding.Embedder) string {
	return embeddingModelIdentifier(emb)
}

func embeddingModelIdentifier(emb embedding.Embedder) string {
	if emb == nil || embedding.IsNoop(emb) {
		return ""
	}
	if identified, ok := emb.(interface{ ModelID() string }); ok {
		if id := strings.TrimSpace(identified.ModelID()); id != "" {
			return id
		}
	}
	return fmt.Sprintf("%T:%d", emb, emb.Dim())
}

func ensureEmbeddingMetadataSchema(ctx context.Context, db *sql.DB) error {
	// CREATE TABLE / CREATE INDEX take a write lock even when the objects
	// already exist. Skip them on a current database so search and the
	// knowledge overview can open while a folder import is writing.
	exists, err := tableExists(ctx, db, "knowledge_embedding_metadata")
	if err != nil {
		return err
	}
	if !exists {
		if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS knowledge_embedding_metadata (
		entity_type TEXT NOT NULL,
		entity_id TEXT NOT NULL,
		model_id TEXT NOT NULL,
		dimension INTEGER NOT NULL,
		updated_at TEXT NOT NULL,
		PRIMARY KEY(entity_type, entity_id)
	)`); err != nil {
			return err
		}
	}
	var indexes int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = 'knowledge_embedding_metadata_space'`).Scan(&indexes); err != nil {
		return err
	}
	if indexes > 0 {
		return nil
	}
	// Search asks "does this model have any vector?" before embedding the query.
	// The primary key is (entity_type, entity_id), so that probe cannot use it.
	_, err = db.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS knowledge_embedding_metadata_space
		ON knowledge_embedding_metadata(model_id, dimension, entity_type)`)
	return err
}

func upsertEmbeddingMetadataTx(ctx context.Context, tx *sql.Tx, entityType, entityID, modelID string, dimension int) error {
	if strings.TrimSpace(entityID) == "" || strings.TrimSpace(modelID) == "" || dimension <= 0 {
		return nil
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO knowledge_embedding_metadata(entity_type, entity_id, model_id, dimension, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(entity_type, entity_id) DO UPDATE SET model_id = excluded.model_id, dimension = excluded.dimension, updated_at = excluded.updated_at`,
		entityType, entityID, modelID, dimension, formatTime(time.Now().UTC()))
	return err
}

func (s *SQLiteStore) upsertEmbeddingMetadata(ctx context.Context, entityType, entityID, modelID string, dimension int) error {
	if s == nil || s.db == nil || strings.TrimSpace(entityID) == "" || strings.TrimSpace(modelID) == "" || dimension <= 0 {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO knowledge_embedding_metadata(entity_type, entity_id, model_id, dimension, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(entity_type, entity_id) DO UPDATE SET model_id = excluded.model_id, dimension = excluded.dimension, updated_at = excluded.updated_at`,
		entityType, entityID, modelID, dimension, formatTime(time.Now().UTC()))
	return err
}

type embeddingPersistBatchItem struct {
	entityID   string
	vector     []float32
	updateArgs []interface{}
}

// persistEmbeddingsBatchIfCurrent atomically persists a whole batch of
// conditionally-matched vectors and their model metadata inside one SQLite
// transaction with prepared statements, avoiding per-row commit overhead.
func (s *SQLiteStore) persistEmbeddingsBatchIfCurrent(ctx context.Context, entityType, modelID string, generation uint64, updateSQL string, items []embeddingPersistBatchItem) (int, error) {
	if s == nil || s.db == nil {
		return 0, fmt.Errorf("knowledge store is nil")
	}
	if strings.TrimSpace(modelID) == "" || strings.TrimSpace(updateSQL) == "" || len(items) == 0 {
		return 0, nil
	}
	s.embedderMu.RLock()
	defer s.embedderMu.RUnlock()
	if generation == 0 || s.embedderGeneration != generation {
		return 0, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	updateStmt, err := tx.PrepareContext(ctx, updateSQL)
	if err != nil {
		return 0, err
	}
	defer updateStmt.Close()

	metaStmt, err := tx.PrepareContext(ctx, `INSERT INTO knowledge_embedding_metadata(entity_type, entity_id, model_id, dimension, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(entity_type, entity_id) DO UPDATE SET model_id = excluded.model_id, dimension = excluded.dimension, updated_at = excluded.updated_at`)
	if err != nil {
		return 0, err
	}
	defer metaStmt.Close()

	nowStr := formatTime(time.Now().UTC())
	persisted := 0
	for _, item := range items {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		if strings.TrimSpace(item.entityID) == "" || !validEmbeddingVector(item.vector, 0) {
			continue
		}
		result, err := updateStmt.ExecContext(ctx, item.updateArgs...)
		if err != nil {
			return 0, err
		}
		updated, err := result.RowsAffected()
		if err != nil {
			return 0, err
		}
		if updated == 0 {
			continue
		}
		if _, err := metaStmt.ExecContext(ctx, entityType, item.entityID, modelID, len(item.vector), nowStr); err != nil {
			return 0, err
		}
		persisted++
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return persisted, nil
}

// persistEmbeddingIfCurrent atomically persists a conditionally-matched vector
// and its model metadata. The caller's UPDATE must include a content/version
// predicate. Doing both writes in one transaction prevents a concurrent edit
// from landing between them and leaving metadata attached to different content.
func (s *SQLiteStore) persistEmbeddingIfCurrent(ctx context.Context, entityType, entityID, modelID string, vector []float32, generation uint64, updateSQL string, updateArgs ...interface{}) (bool, error) {
	if s == nil || s.db == nil {
		return false, fmt.Errorf("knowledge store is nil")
	}
	if strings.TrimSpace(entityID) == "" || strings.TrimSpace(modelID) == "" || !validEmbeddingVector(vector, 0) || strings.TrimSpace(updateSQL) == "" {
		return false, nil
	}
	// Hold the model read lock until commit. SetEmbedder takes the write lock, so
	// it cannot advance generation after this validation and before the vector +
	// metadata transaction becomes durable.
	s.embedderMu.RLock()
	defer s.embedderMu.RUnlock()
	if generation == 0 || s.embedderGeneration != generation {
		return false, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, updateSQL, updateArgs...)
	if err != nil {
		return false, err
	}
	updated, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if updated == 0 {
		if err := tx.Commit(); err != nil {
			return false, err
		}
		return false, nil
	}
	if err := upsertEmbeddingMetadataTx(ctx, tx, entityType, entityID, modelID, len(vector)); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// recordEmbeddingMetadataWithEmbedder is used by low-level write paths which
// receive a vector but not an explicit model identifier (for example direct
// SaveCard). Refuse to invent an identity for externally supplied vectors:
// an unlabelled vector must be backfilled by the configured model before it can
// enter semantic retrieval.
