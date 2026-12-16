package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

func (r *llmPromptCacheRepo) Get(ctx context.Context, cacheKey string) (*store.LLMPromptCacheEntry, error) {
	entry, err := r.getLLMPromptCacheEntry(ctx, cacheKey)
	if err != nil || entry == nil {
		return nil, err
	}
	now := time.Now().UTC()
	entry.AccessedAt = now
	entry.HitCount++
	if err := execWrite(ctx, r.batch, r.db, `UPDATE llm_prompt_cache SET accessed_at = ?, hit_count = hit_count + 1 WHERE cache_key = ?`, now.Format(time.RFC3339), cacheKey); err != nil {
		return nil, err
	}
	return entry, nil
}

// Peek returns an entry without counting a cache hit or changing its LRU
// timestamp. Admin inspection paths use it so viewing an entry cannot distort
// hit statistics or eviction order.
func (r *llmPromptCacheRepo) Peek(ctx context.Context, cacheKey string) (*store.LLMPromptCacheEntry, error) {
	return r.getLLMPromptCacheEntry(ctx, cacheKey)
}

func (r *llmPromptCacheRepo) getLLMPromptCacheEntry(ctx context.Context, cacheKey string) (*store.LLMPromptCacheEntry, error) {
	row := r.readDB.QueryRowContext(ctx, `SELECT cache_key, provider_id, model, kind, input_hash, payload, payload_bytes, cached_input_tokens, cache_write_tokens, hit_count, created_at, accessed_at, expires_at FROM llm_prompt_cache WHERE cache_key = ?`, cacheKey)

	var (
		entry                          store.LLMPromptCacheEntry
		payload                        []byte
		createdAt, accessedAt, expires sql.NullString
	)
	if err := row.Scan(
		&entry.CacheKey,
		&entry.ProviderID,
		&entry.Model,
		&entry.Kind,
		&entry.InputHash,
		&payload,
		&entry.PayloadBytes,
		&entry.CachedInputTokens,
		&entry.CacheWriteTokens,
		&entry.HitCount,
		&createdAt,
		&accessedAt,
		&expires,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	entry.Payload = append([]byte(nil), payload...)
	if createdAt.Valid {
		entry.CreatedAt = mustParseTime(createdAt.String)
	}
	if accessedAt.Valid {
		entry.AccessedAt = mustParseTime(accessedAt.String)
	}
	if expires.Valid {
		t := mustParseTime(expires.String)
		entry.ExpiresAt = &t
		if !t.IsZero() && !t.After(time.Now().UTC()) {
			_ = r.Delete(ctx, cacheKey)
			return nil, nil
		}
	}
	return &entry, nil
}

func (r *llmPromptCacheRepo) Put(ctx context.Context, entry *store.LLMPromptCacheEntry) error {
	if entry == nil {
		return nil
	}
	now := time.Now().UTC()
	if entry.CreatedAt.IsZero() {
		entry.CreatedAt = now
	}
	if entry.AccessedAt.IsZero() {
		entry.AccessedAt = entry.CreatedAt
	}
	if entry.Kind == "" {
		entry.Kind = "metadata"
	}
	if entry.PayloadBytes <= 0 {
		entry.PayloadBytes = int64(len(entry.Payload))
	}
	var expiresAt any
	if entry.ExpiresAt != nil && !entry.ExpiresAt.IsZero() {
		expiresAt = entry.ExpiresAt.UTC().Format(time.RFC3339)
	}
	return execWrite(ctx, r.batch, r.db, `INSERT INTO llm_prompt_cache (cache_key, provider_id, model, kind, input_hash, payload, payload_bytes, cached_input_tokens, cache_write_tokens, hit_count, created_at, accessed_at, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(cache_key) DO UPDATE SET
			provider_id = excluded.provider_id,
			model = excluded.model,
			kind = excluded.kind,
			input_hash = excluded.input_hash,
			payload = excluded.payload,
			payload_bytes = excluded.payload_bytes,
			cached_input_tokens = excluded.cached_input_tokens,
			cache_write_tokens = excluded.cache_write_tokens,
			accessed_at = excluded.accessed_at,
			expires_at = excluded.expires_at`,
		entry.CacheKey,
		entry.ProviderID,
		entry.Model,
		entry.Kind,
		entry.InputHash,
		entry.Payload,
		entry.PayloadBytes,
		entry.CachedInputTokens,
		entry.CacheWriteTokens,
		entry.HitCount,
		entry.CreatedAt.UTC().Format(time.RFC3339),
		entry.AccessedAt.UTC().Format(time.RFC3339),
		expiresAt,
	)
}

func (r *llmPromptCacheRepo) Delete(ctx context.Context, cacheKey string) error {
	return execWrite(ctx, r.batch, r.db, `DELETE FROM llm_prompt_cache WHERE cache_key = ?`, cacheKey)
}

func (r *llmPromptCacheRepo) Purge(ctx context.Context) (int64, error) {
	res, err := r.db.ExecContext(ctx, `DELETE FROM llm_prompt_cache`)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func promptCachePrefixUpperBound(prefix string) (string, bool) {
	b := []byte(prefix)
	for i := len(b) - 1; i >= 0; i-- {
		if b[i] < 0xff {
			b[i]++
			return string(b[:i+1]), true
		}
	}
	return "", false
}

func (r *llmPromptCacheRepo) PurgeByKeyPrefix(ctx context.Context, prefix string) (int64, error) {
	if prefix == "" {
		return 0, nil
	}
	var (
		res sql.Result
		err error
	)
	// Use a sargable B-tree range predicate on the PRIMARY KEY instead of
	// substr(cache_key, 1, ?) = ?, which forced a full table scan over BLOBs.
	if upper, ok := promptCachePrefixUpperBound(prefix); ok {
		res, err = r.db.ExecContext(ctx, `DELETE FROM llm_prompt_cache WHERE cache_key >= ? AND cache_key < ?`, prefix, upper)
	} else {
		res, err = r.db.ExecContext(ctx, `DELETE FROM llm_prompt_cache WHERE cache_key >= ?`, prefix)
	}
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (r *llmPromptCacheRepo) PurgeDefaultTenant(ctx context.Context) (int64, error) {
	res, err := r.db.ExecContext(ctx, `DELETE FROM llm_prompt_cache WHERE cache_key NOT LIKE 'tenant:%'`)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (r *llmPromptCacheRepo) DeleteExpired(ctx context.Context, now time.Time) (int64, error) {
	res, err := r.db.ExecContext(ctx, `DELETE FROM llm_prompt_cache WHERE expires_at IS NOT NULL AND expires_at <= ?`, now.UTC().Format(time.RFC3339))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (r *llmPromptCacheRepo) TrimToBytes(ctx context.Context, maxBytes int64) (int64, error) {
	if maxBytes < 0 {
		maxBytes = 0
	}
	stats, err := r.Stats(ctx, time.Now().UTC())
	if err != nil {
		return 0, err
	}
	if stats.TotalBytes <= maxBytes {
		return 0, nil
	}

	rows, err := r.readDB.QueryContext(ctx, `SELECT cache_key, payload_bytes FROM llm_prompt_cache ORDER BY accessed_at ASC, created_at ASC, cache_key ASC`)
	if err != nil {
		return 0, err
	}

	keysToDelete := make([]string, 0, 64)
	totalBytes := stats.TotalBytes
	for rows.Next() {
		if totalBytes <= maxBytes {
			break
		}
		var cacheKey string
		var payloadBytes int64
		if err := rows.Scan(&cacheKey, &payloadBytes); err != nil {
			_ = rows.Close()
			return 0, err
		}
		keysToDelete = append(keysToDelete, cacheKey)
		totalBytes -= payloadBytes
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, err
	}
	_ = rows.Close()

	if len(keysToDelete) == 0 {
		return 0, nil
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() {
		if tx != nil {
			_ = tx.Rollback()
		}
	}()

	const batchSize = 500
	trimmed := int64(0)
	for start := 0; start < len(keysToDelete); start += batchSize {
		end := start + batchSize
		if end > len(keysToDelete) {
			end = len(keysToDelete)
		}
		chunk := keysToDelete[start:end]
		placeholders := strings.Repeat("?,", len(chunk)-1) + "?"
		args := make([]any, len(chunk))
		for i, k := range chunk {
			args[i] = k
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM llm_prompt_cache WHERE cache_key IN (`+placeholders+`)`, args...)
		if err != nil {
			return trimmed, err
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return trimmed, err
		}
		trimmed += affected
	}
	if err := tx.Commit(); err != nil {
		return trimmed, err
	}
	tx = nil
	return trimmed, nil
}

const llmPromptCacheMetadataColumns = `cache_key, provider_id, model, kind, input_hash, payload_bytes, cached_input_tokens, cache_write_tokens, hit_count, created_at, accessed_at, expires_at`

// ListRecent returns recent cache metadata without payload bytes; callers that
// need the stored response body must use Get.
func (r *llmPromptCacheRepo) ListRecent(ctx context.Context, limit int) ([]*store.LLMPromptCacheEntry, error) {
	if limit <= 0 {
		limit = 20
	}
	return r.queryRecentPromptCacheEntries(ctx, `SELECT `+llmPromptCacheMetadataColumns+` FROM llm_prompt_cache ORDER BY accessed_at DESC, created_at DESC, cache_key DESC LIMIT ?`, limit)
}

// ListRecentForTenant returns recent metadata within one tenant's key space.
// Filtering in SQL keeps a busy tenant from crowding another tenant's entries
// out of the admin list's fixed recent window.
func (r *llmPromptCacheRepo) ListRecentForTenant(ctx context.Context, tenantID string, limit int) ([]*store.LLMPromptCacheEntry, error) {
	if limit <= 0 {
		limit = 20
	}
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" || tenantID == store.DefaultTenantID {
		return r.queryRecentPromptCacheEntries(ctx, `SELECT `+llmPromptCacheMetadataColumns+` FROM llm_prompt_cache WHERE cache_key NOT LIKE 'tenant:%' ORDER BY accessed_at DESC, created_at DESC, cache_key DESC LIMIT ?`, limit)
	}
	prefix := "tenant:" + tenantID + ":"
	if upper, ok := promptCachePrefixUpperBound(prefix); ok {
		return r.queryRecentPromptCacheEntries(ctx, `SELECT `+llmPromptCacheMetadataColumns+` FROM llm_prompt_cache WHERE cache_key >= ? AND cache_key < ? ORDER BY accessed_at DESC, created_at DESC, cache_key DESC LIMIT ?`, prefix, upper, limit)
	}
	return r.queryRecentPromptCacheEntries(ctx, `SELECT `+llmPromptCacheMetadataColumns+` FROM llm_prompt_cache WHERE cache_key >= ? ORDER BY accessed_at DESC, created_at DESC, cache_key DESC LIMIT ?`, prefix, limit)
}

func (r *llmPromptCacheRepo) queryRecentPromptCacheEntries(ctx context.Context, query string, args ...any) ([]*store.LLMPromptCacheEntry, error) {
	rows, err := r.readDB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]*store.LLMPromptCacheEntry, 0, 20)
	for rows.Next() {
		var (
			entry                          store.LLMPromptCacheEntry
			createdAt, accessedAt, expires sql.NullString
		)
		if err := rows.Scan(
			&entry.CacheKey,
			&entry.ProviderID,
			&entry.Model,
			&entry.Kind,
			&entry.InputHash,
			&entry.PayloadBytes,
			&entry.CachedInputTokens,
			&entry.CacheWriteTokens,
			&entry.HitCount,
			&createdAt,
			&accessedAt,
			&expires,
		); err != nil {
			return nil, err
		}
		if createdAt.Valid {
			entry.CreatedAt = mustParseTime(createdAt.String)
		}
		if accessedAt.Valid {
			entry.AccessedAt = mustParseTime(accessedAt.String)
		}
		if expires.Valid {
			t := mustParseTime(expires.String)
			entry.ExpiresAt = &t
		}
		items = append(items, &entry)
	}
	return items, rows.Err()
}
func (r *llmPromptCacheRepo) Stats(ctx context.Context, now time.Time) (*store.LLMPromptCacheStats, error) {
	row := r.readDB.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(payload_bytes), 0), COALESCE(SUM(CASE WHEN expires_at IS NOT NULL AND expires_at <= ? THEN 1 ELSE 0 END), 0), COALESCE(SUM(CASE WHEN expires_at IS NOT NULL AND expires_at <= ? THEN payload_bytes ELSE 0 END), 0), COALESCE(SUM(hit_count), 0) FROM llm_prompt_cache`, now.UTC().Format(time.RFC3339), now.UTC().Format(time.RFC3339))
	stats := &store.LLMPromptCacheStats{}
	if err := row.Scan(&stats.Entries, &stats.TotalBytes, &stats.ExpiredEntries, &stats.ExpiredBytes, &stats.TotalHits); err != nil {
		return nil, err
	}
	return stats, nil
}
