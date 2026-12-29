package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/hubcenter/internal/store"
)

const (
	// maxNoisyPayloadDedupBytes bounds JSON unmarshaling during noisy-field
	// equivalence checks so multi-MB snapshots never stall the SQLite writer.
	maxNoisyPayloadDedupBytes = 64 << 10
	// peerAckWriteMinInterval throttles redundant ha_peer_acks writes when a
	// peer's acked_seq and protocol have not changed. It is far smaller than
	// the default 6-hour peer lag grace so MinPeerAck freshness is preserved.
	peerAckWriteMinInterval = time.Minute
)

func (r *haSyncOpRepo) AppendLocalWithVersion(ctx context.Context, op *store.HASyncOp) (int64, error) {
	return r.appendLocalWithVersion(ctx, op, false)
}

// AppendLocalWithVersionForced always inserts a new op even when the payload is
// identical to the latest one. Used for admin HA catch-up broadcasts (e.g. skillhub
// re-emit after history prune) so lagging peers receive a new seq to pull.
func (r *haSyncOpRepo) AppendLocalWithVersionForced(ctx context.Context, op *store.HASyncOp) (int64, error) {
	return r.appendLocalWithVersion(ctx, op, true)
}

func (r *haSyncOpRepo) checkEntityHashCache(key, rawVal, normVal string) bool {
	if rawVal == "" && normVal == "" {
		return false
	}
	r.hashCacheMu.RLock()
	entry, ok := r.hashCache[key]
	r.hashCacheMu.RUnlock()
	if !ok {
		return false
	}
	if rawVal != "" && entry.raw == rawVal {
		return true
	}
	if normVal != "" && entry.norm == normVal {
		return true
	}
	return false
}

func (r *haSyncOpRepo) updateEntityHashCache(key string, seq int64, rawVal, normVal string) {
	if seq <= 0 || (rawVal == "" && normVal == "") {
		return
	}
	r.hashCacheMu.Lock()
	if r.hashCache == nil {
		r.hashCache = make(map[string]haEntityHashCacheEntry)
	}
	existing := r.hashCache[key]
	if seq > existing.seq {
		r.hashCache[key] = haEntityHashCacheEntry{seq: seq, raw: rawVal, norm: normVal}
	} else if seq == existing.seq && (existing.raw != "" || existing.norm != "") {
		if existing.raw == "" && rawVal != "" {
			existing.raw = rawVal
		}
		if existing.norm == "" && normVal != "" {
			existing.norm = normVal
		}
		r.hashCache[key] = existing
	}
	r.hashCacheMu.Unlock()
}

func (r *haSyncOpRepo) invalidateEntityHashCache(key string, seq int64) {
	r.hashCacheMu.Lock()
	if r.hashCache == nil {
		if seq > 0 {
			r.hashCache = map[string]haEntityHashCacheEntry{key: {seq: seq}}
		}
		r.hashCacheMu.Unlock()
		return
	}
	if seq <= 0 {
		delete(r.hashCache, key)
	} else if existing := r.hashCache[key]; seq >= existing.seq {
		// Record a seq tombstone so an older concurrent commit cannot
		// resurrect a stale hash after this invalidation.
		r.hashCache[key] = haEntityHashCacheEntry{seq: seq}
	}
	r.hashCacheMu.Unlock()
}

func (r *haSyncOpRepo) appendLocalWithVersion(ctx context.Context, op *store.HASyncOp, force bool) (int64, error) {
	if op == nil {
		return 0, errors.New("nil ha sync op")
	}

	// Memory pre-check: if the payload hash (or normalized payload hash for
	// noisy-timestamp entities like hub_instance heartbeats) matches the cached
	// value for this entity, skip the SQLite transaction entirely. This
	// eliminates BEGIN IMMEDIATE + SELECT + COMMIT for repeated identical
	// payloads. Force mode skips this — catch-up needs a new seq.
	cacheKey := op.EntityType + ":" + op.EntityID
	payloadHash := strings.TrimSpace(op.PayloadHash)
	rawCacheVal := ""
	if payloadHash != "" {
		rawCacheVal = op.OpType + ":" + payloadHash
	}
	if !force && rawCacheVal != "" && r.checkEntityHashCache(cacheKey, rawCacheVal, "") {
		return 0, nil
	}
	var normCacheVal string
	var normalizedCurrent map[string]any
	checkNoisy := !force && op.OpType == "upsert" && haPayloadHasNoisyTimestamps(op.EntityType, len(op.PayloadJSON))
	if checkNoisy {
		if normalized, normHash, ok := normalizedNoisyHAPayloadAndHash(op.EntityType, op.PayloadJSON); ok {
			normalizedCurrent = normalized
			normCacheVal = op.OpType + ":" + normHash
			if r.checkEntityHashCache(cacheKey, "", normCacheVal) {
				return 0, nil
			}
		}
	}

	conn, err := r.db.Conn(ctx)
	if err != nil {
		return 0, err
	}
	defer conn.Close()

	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return 0, err
	}
	committed := false
	defer func() {
		if !committed {
			rollbackRawTx(conn)
		}
	}()

	var latestSeq int64
	var latestPayloadJSON string
	var latestPayloadHash string
	var latestOpType string
	var current sql.NullInt64
	var latestErr error
	if checkNoisy {
		latestErr = conn.QueryRowContext(ctx, `
			SELECT seq, op_type, payload_json, payload_hash
			FROM ha_sync_ops INDEXED BY idx_ha_sync_ops_entity_seq
			WHERE entity_type = ? AND entity_id = ?
			ORDER BY seq DESC
			LIMIT 1
		`, op.EntityType, op.EntityID).Scan(&latestSeq, &latestOpType, &latestPayloadJSON, &latestPayloadHash)
	} else {
		// Never load multi-MB payload_json overflow pages inside BEGIN IMMEDIATE
		// when exact SHA-256 hash comparison is sufficient.
		latestErr = conn.QueryRowContext(ctx, `
			SELECT seq, op_type, payload_hash
			FROM ha_sync_ops INDEXED BY idx_ha_sync_ops_entity_seq
			WHERE entity_type = ? AND entity_id = ?
			ORDER BY seq DESC
			LIMIT 1
		`, op.EntityType, op.EntityID).Scan(&latestSeq, &latestOpType, &latestPayloadHash)
	}
	if latestErr != nil && !errors.Is(latestErr, sql.ErrNoRows) {
		return 0, latestErr
	} else if !force && latestErr == nil && latestOpType == op.OpType && haPayloadEquivalentPrepared(op.EntityType, op.OpType, op.PayloadJSON, payloadHash, normalizedCurrent, latestPayloadJSON, latestPayloadHash) {
		if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
			return 0, err
		}
		committed = true
		r.updateEntityHashCache(cacheKey, latestSeq, rawCacheVal, normCacheVal)
		return 0, nil
	}

	if err := conn.QueryRowContext(ctx, `
		SELECT version
		FROM ha_entity_versions
		WHERE entity_type = ? AND entity_id = ?
	`, op.EntityType, op.EntityID).Scan(&current); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}

	version := int64(1)
	if current.Valid {
		version = current.Int64 + 1
	}

	if _, err := conn.ExecContext(ctx, `
		INSERT INTO ha_entity_versions (entity_type, entity_id, version, updated_at, updated_by_node_id)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(entity_type, entity_id) DO UPDATE SET
			version = excluded.version,
			updated_at = excluded.updated_at,
			updated_by_node_id = excluded.updated_by_node_id
	`, op.EntityType, op.EntityID, version, op.OccurredAt.Format(time.RFC3339), op.SourceNodeID); err != nil {
		return 0, err
	}

	op.EntityVersion = version
	res, err := conn.ExecContext(ctx, `
		INSERT INTO ha_sync_ops (
			op_id, source_node_id, entity_type, entity_id, op_type,
			entity_version, occurred_at, payload_json, payload_hash
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		op.OpID,
		op.SourceNodeID,
		op.EntityType,
		op.EntityID,
		op.OpType,
		op.EntityVersion,
		formatHAOccuredAt(op.OccurredAt),
		op.PayloadJSON,
		op.PayloadHash,
	)
	if err != nil {
		return 0, err
	}
	if seq, idErr := res.LastInsertId(); idErr == nil && seq > 0 {
		op.Seq = seq
	}

	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return 0, err
	}
	committed = true
	r.updateEntityHashCache(cacheKey, op.Seq, rawCacheVal, normCacheVal)
	return version, nil
}

// haPayloadHasNoisyTimestamps reports whether entityType carries top-level
// volatile timestamp fields (updated_at / created_at / last_seen_at) that
// warrant JSON-level normalization when raw hashes differ. Snapshot blobs,
// system_setting payloads ({"key","value_json"}), append-only batches, and
// large payloads rely on exact SHA-256 hash comparison so we never unmarshal
// multi-MB blobs while holding SQLite's write lock.
func haPayloadHasNoisyTimestamps(entityType string, payloadLen int) bool {
	if payloadLen <= 0 || payloadLen > maxNoisyPayloadDedupBytes {
		return false
	}
	switch entityType {
	case "system_setting",
		"gossip_snapshot",
		"skillhub_snapshot",
		"latex_template_snapshot",
		"skillmarket_snapshot",
		"pet_store_snapshot",
		"expert_market_snapshot",
		"expert_market_categories",
		"llm_usage_batch",
		"token_bank_ledger_batch":
		return false
	default:
		return true
	}
}

func haPayloadEquivalent(entityType, opType, currentJSON, currentHash, previousJSON, previousHash string) bool {
	return haPayloadEquivalentPrepared(entityType, opType, currentJSON, currentHash, nil, previousJSON, previousHash)
}

func haPayloadEquivalentPrepared(entityType, opType, currentJSON, currentHash string, normalizedCurrent map[string]any, previousJSON, previousHash string) bool {
	if strings.TrimSpace(currentHash) != "" && currentHash == previousHash {
		return true
	}
	if !haPayloadHasNoisyTimestamps(entityType, len(currentJSON)) || len(previousJSON) > maxNoisyPayloadDedupBytes {
		return false
	}
	current := normalizedCurrent
	if current == nil {
		var ok bool
		current, ok = normalizedNoisyHAPayload(entityType, currentJSON)
		if !ok {
			return false
		}
	}
	previous, ok := normalizedNoisyHAPayload(entityType, previousJSON)
	if !ok {
		return false
	}
	return reflect.DeepEqual(current, previous)
}

func normalizedNoisyHAPayloadAndHash(entityType, payloadJSON string) (map[string]any, string, bool) {
	payload, ok := normalizedNoisyHAPayload(entityType, payloadJSON)
	if !ok {
		return nil, "", false
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return payload, "", false
	}
	sum := sha256.Sum256(encoded)
	return payload, hex.EncodeToString(sum[:]), true
}

func normalizedNoisyHAPayload(entityType, payloadJSON string) (map[string]any, bool) {
	var payload map[string]any
	if err := json.Unmarshal([]byte(payloadJSON), &payload); err != nil {
		return nil, false
	}
	// All entity types: remove timestamp fields that change on every write
	// but don't represent meaningful state changes.
	delete(payload, "updated_at")
	delete(payload, "created_at")
	switch entityType {
	case "hub_instance":
		delete(payload, "last_seen_at")
	}
	return payload, true
}

func formatHAOccuredAt(t time.Time) string {
	// occurred_at is compared lexically against the RFC3339 UTC cutoff during
	// history pruning. Rows written from non-UTC times (entity paths passing
	// local wall-clock values) used to keep their "+08:00"-style offsets,
	// which sorted after same-instant UTC strings and let old ops escape the
	// time-based prune forever. Normalize every write to UTC.
	return t.UTC().Format(time.RFC3339)
}

func (r *haSyncOpRepo) Append(ctx context.Context, op *store.HASyncOp) error {
	if err := execWrite(ctx, r.batch, r.db, `
		INSERT INTO ha_sync_ops (
			op_id, source_node_id, entity_type, entity_id, op_type,
			entity_version, occurred_at, payload_json, payload_hash
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		op.OpID,
		op.SourceNodeID,
		op.EntityType,
		op.EntityID,
		op.OpType,
		op.EntityVersion,
		formatHAOccuredAt(op.OccurredAt),
		op.PayloadJSON,
		op.PayloadHash,
	); err != nil {
		return err
	}
	if op != nil {
		r.invalidateEntityHashCache(op.EntityType+":"+op.EntityID, 0)
	}
	return nil
}

func (r *haSyncOpRepo) AppendRemoteIfMissing(ctx context.Context, op *store.HASyncOp) error {
	if op == nil {
		return nil
	}
	res, err := r.db.ExecContext(ctx, `
		INSERT OR IGNORE INTO ha_sync_ops (
			op_id, source_node_id, entity_type, entity_id, op_type,
			entity_version, occurred_at, payload_json, payload_hash
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		op.OpID,
		op.SourceNodeID,
		op.EntityType,
		op.EntityID,
		op.OpType,
		op.EntityVersion,
		formatHAOccuredAt(op.OccurredAt),
		op.PayloadJSON,
		op.PayloadHash,
	)
	if err != nil {
		return err
	}
	if rows, rErr := res.RowsAffected(); rErr == nil && rows > 0 {
		seq, _ := res.LastInsertId()
		r.invalidateEntityHashCache(op.EntityType+":"+op.EntityID, seq)
	}
	return nil
}

// AppliedOpIDs loads which op ids were already applied in one query per chunk
// so ApplyRemoteOps can check a whole pulled batch without one SELECT per op
// (DB-9). Unknown ids are simply absent from the returned set.
func (r *haSyncOpRepo) AppliedOpIDs(ctx context.Context, opIDs []string) (map[string]bool, error) {
	out := make(map[string]bool, len(opIDs))
	seen := make(map[string]struct{}, len(opIDs))
	ids := make([]string, 0, len(opIDs))
	for _, id := range opIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	const chunk = 400
	for start := 0; start < len(ids); start += chunk {
		end := start + chunk
		if end > len(ids) {
			end = len(ids)
		}
		batch := ids[start:end]
		placeholders := make([]string, len(batch))
		args := make([]any, len(batch))
		for i, id := range batch {
			placeholders[i] = "?"
			args[i] = id
		}
		rows, err := r.readDB.QueryContext(ctx, `SELECT op_id FROM ha_applied_ops WHERE op_id IN (`+strings.Join(placeholders, ",")+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return nil, err
			}
			out[id] = true
		}
		rowErr := rows.Err()
		rows.Close()
		if rowErr != nil {
			return nil, rowErr
		}
	}
	return out, nil
}

// EntityVersions loads the current versions for many entities at once (DB-9).
func (r *haSyncOpRepo) EntityVersions(ctx context.Context, refs []store.HAEntityKey) (map[store.HAEntityKey]*store.HAEntityVersion, error) {
	out := make(map[store.HAEntityKey]*store.HAEntityVersion, len(refs))
	seen := make(map[store.HAEntityKey]struct{}, len(refs))
	keys := make([]store.HAEntityKey, 0, len(refs))
	for _, ref := range refs {
		if ref.EntityType == "" || ref.EntityID == "" {
			continue
		}
		if _, ok := seen[ref]; ok {
			continue
		}
		seen[ref] = struct{}{}
		keys = append(keys, ref)
	}
	const chunk = 150
	for start := 0; start < len(keys); start += chunk {
		end := start + chunk
		if end > len(keys) {
			end = len(keys)
		}
		batch := keys[start:end]
		placeholders := make([]string, len(batch))
		args := make([]any, 0, len(batch)*2)
		for i, ref := range batch {
			placeholders[i] = "(?, ?)"
			args = append(args, ref.EntityType, ref.EntityID)
		}
		rows, err := r.readDB.QueryContext(ctx, `
			SELECT entity_type, entity_id, version, updated_at, updated_by_node_id
			FROM ha_entity_versions
			WHERE (entity_type, entity_id) IN (`+strings.Join(placeholders, ",")+`)
		`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var item store.HAEntityVersion
			var updatedAt string
			if err := rows.Scan(&item.EntityType, &item.EntityID, &item.Version, &updatedAt, &item.UpdatedByNodeID); err != nil {
				rows.Close()
				return nil, err
			}
			item.UpdatedAt = mustParseTime(updatedAt)
			key := store.HAEntityKey{EntityType: item.EntityType, EntityID: item.EntityID}
			copyItem := item
			out[key] = &copyItem
		}
		rowErr := rows.Err()
		rows.Close()
		if rowErr != nil {
			return nil, rowErr
		}
	}
	return out, nil
}

// RecordRemoteBookkeeping persists the op-log rows, entity versions and
// applied markers of one pulled batch in a single write transaction (DB-9).
// Entity mutations already happened through applyEntityOp; this only records
// their progress. On failure the transaction rolls back and the caller falls
// back to the per-op write methods.
func (r *haSyncOpRepo) RecordRemoteBookkeeping(ctx context.Context, ops []*store.HASyncOp, versions []*store.HAEntityVersion, applied []*store.HAAppliedOp) error {
	if r == nil || r.db == nil {
		return errors.New("nil sqlite database")
	}
	if len(ops) == 0 && len(versions) == 0 && len(applied) == 0 {
		return nil
	}
	var insertedSeqs map[string]int64
	err := WithImmediateTx(ctx, r.db, func(tx *sql.Tx) error {
		insertedSeqs = make(map[string]int64, len(ops))
		for _, op := range ops {
			if op == nil {
				continue
			}
			res, err := tx.ExecContext(ctx, `
				INSERT OR IGNORE INTO ha_sync_ops (
					op_id, source_node_id, entity_type, entity_id, op_type,
					entity_version, occurred_at, payload_json, payload_hash
				) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			`, op.OpID, op.SourceNodeID, op.EntityType, op.EntityID, op.OpType, op.EntityVersion, formatHAOccuredAt(op.OccurredAt), op.PayloadJSON, op.PayloadHash)
			if err != nil {
				return err
			}
			if rows, rErr := res.RowsAffected(); rErr == nil && rows > 0 {
				if seq, idErr := res.LastInsertId(); idErr == nil && seq > 0 {
					key := op.EntityType + ":" + op.EntityID
					if seq > insertedSeqs[key] {
						insertedSeqs[key] = seq
					}
				}
			}
		}
		for _, item := range versions {
			if item == nil {
				continue
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO ha_entity_versions (entity_type, entity_id, version, updated_at, updated_by_node_id)
				VALUES (?, ?, ?, ?, ?)
				ON CONFLICT(entity_type, entity_id) DO UPDATE SET
					version = excluded.version,
					updated_at = excluded.updated_at,
					updated_by_node_id = excluded.updated_by_node_id
			`, item.EntityType, item.EntityID, item.Version, item.UpdatedAt.Format(time.RFC3339), item.UpdatedByNodeID); err != nil {
				return err
			}
		}
		for _, item := range applied {
			if item == nil {
				continue
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO ha_applied_ops (op_id, source_node_id, entity_type, entity_id, applied_at)
				VALUES (?, ?, ?, ?, ?)
				ON CONFLICT(op_id) DO NOTHING
			`, item.OpID, item.SourceNodeID, item.EntityType, item.EntityID, item.AppliedAt.Format(time.RFC3339)); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		for key, seq := range insertedSeqs {
			r.invalidateEntityHashCache(key, seq)
		}
	}
	return err
}

func (r *haSyncOpRepo) ListAfterSeq(ctx context.Context, afterSeq int64, limit int) ([]*store.HASyncOp, error) {
	query := `
		SELECT seq, op_id, source_node_id, entity_type, entity_id, op_type, entity_version, occurred_at, payload_json, payload_hash
		FROM ha_sync_ops
		WHERE seq > ?
		ORDER BY seq ASC`
	args := []any{afterSeq}
	if limit > 0 {
		query += `
		LIMIT ?`
		args = append(args, limit)
	}
	rows, err := r.readDB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []*store.HASyncOp
	for rows.Next() {
		var item store.HASyncOp
		var occurredAt string
		if err := rows.Scan(&item.Seq, &item.OpID, &item.SourceNodeID, &item.EntityType, &item.EntityID, &item.OpType, &item.EntityVersion, &occurredAt, &item.PayloadJSON, &item.PayloadHash); err != nil {
			return nil, err
		}
		item.OccurredAt = mustParseTime(occurredAt)
		out = append(out, &item)
	}
	return out, rows.Err()
}

// ListMetaAfterSeq returns op headers after afterSeq without reading the
// potentially multi-megabyte payload_json column from SQLite. Pullers use
// this in meta-first sync mode to filter out already-applied, self-originated,
// or obsolete ops before requesting full payloads via ListBySeqs.
func (r *haSyncOpRepo) ListMetaAfterSeq(ctx context.Context, afterSeq int64, limit int) ([]*store.HASyncOp, error) {
	query := `
		SELECT seq, op_id, source_node_id, entity_type, entity_id, op_type, entity_version, occurred_at, payload_hash
		FROM ha_sync_ops
		WHERE seq > ?
		ORDER BY seq ASC`
	args := []any{afterSeq}
	if limit > 0 {
		query += `
		LIMIT ?`
		args = append(args, limit)
	}
	rows, err := r.readDB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []*store.HASyncOp
	for rows.Next() {
		var item store.HASyncOp
		var occurredAt string
		if err := rows.Scan(&item.Seq, &item.OpID, &item.SourceNodeID, &item.EntityType, &item.EntityID, &item.OpType, &item.EntityVersion, &occurredAt, &item.PayloadHash); err != nil {
			return nil, err
		}
		item.OccurredAt = mustParseTime(occurredAt)
		out = append(out, &item)
	}
	return out, rows.Err()
}

// ListBySeqs loads full HA ops (including payload_json) only for the requested
// sequence numbers, sorted ascending by seq.
func (r *haSyncOpRepo) ListBySeqs(ctx context.Context, seqs []int64) ([]*store.HASyncOp, error) {
	if len(seqs) == 0 {
		return nil, nil
	}
	unique := make([]int64, 0, len(seqs))
	seen := make(map[int64]struct{}, len(seqs))
	for _, seq := range seqs {
		if seq <= 0 {
			continue
		}
		if _, ok := seen[seq]; ok {
			continue
		}
		seen[seq] = struct{}{}
		unique = append(unique, seq)
	}
	if len(unique) == 0 {
		return nil, nil
	}
	sort.Slice(unique, func(i, j int) bool { return unique[i] < unique[j] })

	const chunk = 400
	out := make([]*store.HASyncOp, 0, len(unique))
	for start := 0; start < len(unique); start += chunk {
		end := start + chunk
		if end > len(unique) {
			end = len(unique)
		}
		batch := unique[start:end]
		placeholders := make([]string, len(batch))
		args := make([]any, len(batch))
		for i, seq := range batch {
			placeholders[i] = "?"
			args[i] = seq
		}
		rows, err := r.readDB.QueryContext(ctx, `
			SELECT seq, op_id, source_node_id, entity_type, entity_id, op_type, entity_version, occurred_at, payload_json, payload_hash
			FROM ha_sync_ops
			WHERE seq IN (`+strings.Join(placeholders, ",")+`)
			ORDER BY seq ASC
		`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var item store.HASyncOp
			var occurredAt string
			if err := rows.Scan(&item.Seq, &item.OpID, &item.SourceNodeID, &item.EntityType, &item.EntityID, &item.OpType, &item.EntityVersion, &occurredAt, &item.PayloadJSON, &item.PayloadHash); err != nil {
				rows.Close()
				return nil, err
			}
			item.OccurredAt = mustParseTime(occurredAt)
			out = append(out, &item)
		}
		rowErr := rows.Err()
		rows.Close()
		if rowErr != nil {
			return nil, rowErr
		}
	}
	return out, nil
}

func (r *haSyncOpRepo) ListLatestByEntityTypes(ctx context.Context, entityTypes []string) ([]*store.HASyncOp, error) {
	cleaned := cleanEntityTypes(entityTypes)
	if len(cleaned) == 0 {
		return nil, nil
	}
	placeholders := make([]string, len(cleaned))
	args := make([]any, 0, len(cleaned)*2)
	for i, entityType := range cleaned {
		placeholders[i] = "?"
		args = append(args, entityType)
	}
	args = append(args, args...)
	query := `
		SELECT seq, op_id, source_node_id, entity_type, entity_id, op_type, entity_version, occurred_at, payload_json, payload_hash
		FROM ha_sync_ops
		WHERE entity_type IN (` + strings.Join(placeholders, ",") + `)
		  AND seq IN (
			SELECT MAX(seq)
			FROM ha_sync_ops
			WHERE entity_type IN (` + strings.Join(placeholders, ",") + `)
			GROUP BY entity_type
		  )
		ORDER BY seq ASC`
	rows, err := r.readDB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []*store.HASyncOp
	for rows.Next() {
		var item store.HASyncOp
		var occurredAt string
		if err := rows.Scan(&item.Seq, &item.OpID, &item.SourceNodeID, &item.EntityType, &item.EntityID, &item.OpType, &item.EntityVersion, &occurredAt, &item.PayloadJSON, &item.PayloadHash); err != nil {
			return nil, err
		}
		item.OccurredAt = mustParseTime(occurredAt)
		out = append(out, &item)
	}
	return out, rows.Err()
}

// ListLatestMetaByEntityTypes returns the newest op of each entity type with
// only the metadata the admin sync view needs. Unlike ListLatestByEntityTypes
// it never selects payload_json, so a SkillMarket/SkillHub whole-catalog
// snapshot payload is not loaded and discarded per status request (DB-10).
func (r *haSyncOpRepo) ListLatestMetaByEntityTypes(ctx context.Context, entityTypes []string) ([]*store.HASyncOp, error) {
	cleaned := cleanEntityTypes(entityTypes)
	if len(cleaned) == 0 {
		return nil, nil
	}
	placeholders := make([]string, len(cleaned))
	args := make([]any, 0, len(cleaned)*2)
	for i, entityType := range cleaned {
		placeholders[i] = "?"
		args = append(args, entityType)
	}
	args = append(args, args...)
	query := `
		SELECT seq, entity_type, occurred_at
		FROM ha_sync_ops
		WHERE entity_type IN (` + strings.Join(placeholders, ",") + `)
		  AND seq IN (
			SELECT MAX(seq)
			FROM ha_sync_ops
			WHERE entity_type IN (` + strings.Join(placeholders, ",") + `)
			GROUP BY entity_type
		  )
		ORDER BY seq ASC`
	rows, err := r.readDB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []*store.HASyncOp
	for rows.Next() {
		var item store.HASyncOp
		var occurredAt string
		if err := rows.Scan(&item.Seq, &item.EntityType, &occurredAt); err != nil {
			return nil, err
		}
		item.OccurredAt = mustParseTime(occurredAt)
		out = append(out, &item)
	}
	return out, rows.Err()
}

func cleanEntityTypes(entityTypes []string) []string {
	cleaned := make([]string, 0, len(entityTypes))
	seen := make(map[string]struct{}, len(entityTypes))
	for _, entityType := range entityTypes {
		entityType = strings.TrimSpace(entityType)
		if entityType == "" {
			continue
		}
		if _, ok := seen[entityType]; ok {
			continue
		}
		seen[entityType] = struct{}{}
		cleaned = append(cleaned, entityType)
	}
	return cleaned
}

func (r *haSyncOpRepo) HasEntityTypeOps(ctx context.Context, entityTypes []string) (bool, error) {
	cleaned := cleanEntityTypes(entityTypes)
	if len(cleaned) == 0 {
		return false, nil
	}
	placeholders := make([]string, len(cleaned))
	args := make([]any, 0, len(cleaned))
	for i, entityType := range cleaned {
		placeholders[i] = "?"
		args = append(args, entityType)
	}
	var one int
	err := r.readDB.QueryRowContext(ctx, `SELECT 1 FROM ha_sync_ops WHERE entity_type IN (`+strings.Join(placeholders, ",")+`) LIMIT 1`, args...).Scan(&one)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func (r *haSyncOpRepo) GetMaxSeq(ctx context.Context) (int64, error) {
	var seq sql.NullInt64
	if err := r.readDB.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) FROM ha_sync_ops`).Scan(&seq); err != nil {
		return 0, err
	}
	return seq.Int64, nil
}

func (r *haSyncOpRepo) GetMinSeq(ctx context.Context) (int64, error) {
	var seq sql.NullInt64
	if err := r.readDB.QueryRowContext(ctx, `SELECT COALESCE(MIN(seq), 0) FROM ha_sync_ops`).Scan(&seq); err != nil {
		return 0, err
	}
	return seq.Int64, nil
}

const haSyncOpsSeqBoundsQuery = `SELECT COALESCE((SELECT MAX(seq) FROM ha_sync_ops), 0), COALESCE((SELECT MIN(seq) FROM ha_sync_ops), 0)`

// GetSeqBounds returns (maxSeq, minSeq) in one round-trip using two O(log N)
// primary-key B-tree endpoint searches. Combining MAX(seq) and MIN(seq) in a
// single FROM ha_sync_ops query disables SQLite's min/max optimization and
// forces a full table scan.
func (r *haSyncOpRepo) GetSeqBounds(ctx context.Context) (int64, int64, error) {
	var maxSeq, minSeq sql.NullInt64
	if err := r.readDB.QueryRowContext(ctx, haSyncOpsSeqBoundsQuery).Scan(&maxSeq, &minSeq); err != nil {
		return 0, 0, err
	}
	return maxSeq.Int64, minSeq.Int64, nil
}

func (r *haSyncOpRepo) Count(ctx context.Context) (int64, error) {
	var count int64
	err := r.readDB.QueryRowContext(ctx, `SELECT COUNT(1) FROM ha_sync_ops`).Scan(&count)
	return count, err
}

func (r *haSyncOpRepo) PruneHistory(ctx context.Context, cutoff time.Time, maxRetainedOps, batchSize int64) (*store.HAPruneResult, error) {
	return r.PruneHistoryWithAck(ctx, cutoff, maxRetainedOps, batchSize, store.HAPeerAckFloor{})
}

// PruneHistoryWithAck prunes HA history.
//
// Without an ack floor the historical rules apply: a last-write-wins op is
// removed only when a newer op for the same entity exists, and append-only
// ops (usage and ledger batches) are removed once they are older than cutoff.
// That keeps a lagging peer able to converge, but it does not bound the table
// when every row is already the newest op of its entity.
//
// With Floor.Known set, last-write-wins ops that every pinning peer has
// acknowledged are copied into ha_entity_heads and then deleted in short
// autocommit batches, including newest-per-entity rows. The snapshot rows
// stay, so a peer that restarts behind the truncated log can catch up
// without a full history replay. Append-only ops stay until the age cutoff.
// ForceWindow is the offline compact escape hatch: it checkpoints and then
// drops last-write-wins ops outside the retained seq window even when acks
// are incomplete. It never deletes append-only rows that are still inside
// the age window, and it never writes to any table other than ha_sync_ops,
// ha_applied_ops, and ha_entity_heads.
func (r *haSyncOpRepo) PruneHistoryWithAck(ctx context.Context, cutoff time.Time, maxRetainedOps, batchSize int64, floor store.HAPeerAckFloor) (*store.HAPruneResult, error) {
	return r.pruneHistory(ctx, historyPruneOptions{
		Cutoff:         cutoff,
		MaxRetainedOps: maxRetainedOps,
		BatchSize:      batchSize,
		Floor:          floor,
	})
}

type historyPruneOptions struct {
	Cutoff         time.Time
	MaxRetainedOps int64
	BatchSize      int64
	Floor          store.HAPeerAckFloor
	ForceWindow    bool
}

func (r *haSyncOpRepo) pruneHistory(ctx context.Context, opts historyPruneOptions) (*store.HAPruneResult, error) {
	batchSize := clampPruneBatch(opts.BatchSize)
	maxSeq, err := r.GetMaxSeq(ctx)
	if err != nil {
		return nil, err
	}
	seqFloor := int64(-1)
	if opts.MaxRetainedOps > 0 && maxSeq > opts.MaxRetainedOps {
		seqFloor = maxSeq - opts.MaxRetainedOps
	}
	cutoff := opts.Cutoff
	cutoffText := cutoff.UTC().Format(time.RFC3339)
	deleteByTime := !cutoff.IsZero()
	result := &store.HAPruneResult{MaxSeq: maxSeq, AckKnown: opts.Floor.Known, AckSeq: opts.Floor.PinAck}
	if deleteByTime {
		deleted, err := r.pruneSyncOpsBefore(ctx, cutoffText, batchSize)
		if err != nil {
			return nil, err
		}
		result.DeletedOps += deleted
		// One-shot entities (a new entity id per op) never receive a newer op,
		// so the newest-op protection above would pin every one of them forever
		// and the table would grow without bound. Their ops are immutable,
		// self-contained facts, so the configured time cutoff alone decides how
		// long peers get to pull them — the same intent as retention_days.
		deleted, err = r.pruneOneShotOpsBefore(ctx, cutoffText, batchSize)
		if err != nil {
			return nil, err
		}
		result.DeletedOps += deleted
	}
	if seqFloor >= 0 {
		deleted, err := r.pruneSyncOpsAtOrBeforeSeq(ctx, seqFloor, batchSize)
		if err != nil {
			return nil, err
		}
		result.DeletedOps += deleted
	}
	if deleteByTime {
		for {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			res, err := r.db.ExecContext(ctx, `
				DELETE FROM ha_applied_ops
				WHERE op_id IN (
					SELECT op_id
					FROM ha_applied_ops
					WHERE applied_at < ?
					ORDER BY applied_at ASC
					LIMIT ?
				)
			`, cutoffText, batchSize)
			if err != nil {
				return nil, err
			}
			rows, _ := res.RowsAffected()
			result.DeletedAppliedOps += rows
			if rows > 0 {
				if err := r.releaseFreedPages(ctx); err != nil {
					return nil, err
				}
			}
			if rows == 0 || rows < batchSize {
				break
			}
		}
	}
	if err := r.pruneAckedOps(ctx, result, opts, batchSize); err != nil {
		return nil, err
	}
	if opts.ForceWindow {
		if err := r.pruneForceWindow(ctx, result, opts.MaxRetainedOps, batchSize); err != nil {
			return nil, err
		}
	}
	remaining, err := r.Count(ctx)
	if err != nil {
		return nil, err
	}
	result.RemainingOps = remaining
	maxSeq, err = r.GetMaxSeq(ctx)
	if err != nil {
		return nil, err
	}
	result.MaxSeq = maxSeq
	return result, nil
}

// clampPruneBatch keeps each DELETE statement small enough that the single
// writer lock is released between batches. Callers may ask for more; the
// loop still runs until the matching rows are gone.
func clampPruneBatch(batchSize int64) int64 {
	if batchSize <= 0 {
		return 1000
	}
	if batchSize > 2000 {
		return 2000
	}
	return batchSize
}

func (r *haSyncOpRepo) pruneAckedOps(ctx context.Context, result *store.HAPruneResult, opts historyPruneOptions, batchSize int64) error {
	floor := opts.Floor
	if !floor.Known || floor.PinAck <= 0 {
		return nil
	}
	maxSeq := result.MaxSeq
	deleteThrough := floor.PinAck
	if opts.MaxRetainedOps > 0 && maxSeq > opts.MaxRetainedOps {
		windowFloor := maxSeq - opts.MaxRetainedOps
		if deleteThrough > windowFloor {
			deleteThrough = windowFloor
		}
	}
	if deleteThrough <= 0 {
		return nil
	}
	// Copy the latest last-write-wins payload for every entity whose op is
	// about to leave the log. The copy stays in ha_entity_heads after the
	// delete, so a peer that restarts behind the truncated log can catch up
	// from the snapshot instead of a full history replay. Append-only ops
	// stay in the log until the age cutoff: they are facts, not heads.
	copied, err := r.checkpointHeads(ctx, 0, deleteThrough, batchSize)
	if err != nil {
		return err
	}
	result.CheckpointedHeads += copied
	deleted, err := r.deleteSyncOpsSeqRange(ctx, 0, deleteThrough, batchSize, true)
	if err != nil {
		return err
	}
	result.DeletedOps += deleted
	return nil
}

// pruneForceWindow drops last-write-wins ops outside the retained seq window
// after copying their latest payload into ha_entity_heads. Append-only ops
// are not touched here; age-based pruning is the only way those leave.
func (r *haSyncOpRepo) pruneForceWindow(ctx context.Context, result *store.HAPruneResult, maxRetainedOps, batchSize int64) error {
	if maxRetainedOps <= 0 {
		return nil
	}
	count, err := r.Count(ctx)
	if err != nil {
		return err
	}
	maxSeq, err := r.GetMaxSeq(ctx)
	if err != nil {
		return err
	}
	if count <= maxRetainedOps || maxSeq <= maxRetainedOps {
		return nil
	}
	floor := maxSeq - maxRetainedOps
	copied, err := r.checkpointHeads(ctx, 0, floor, batchSize)
	if err != nil {
		return err
	}
	result.CheckpointedHeads += copied
	deleted, err := r.deleteSyncOpsSeqRange(ctx, 0, floor, batchSize, true)
	if err != nil {
		return err
	}
	result.DeletedOps += deleted
	return nil
}

func (r *haSyncOpRepo) pruneSyncOpsBefore(ctx context.Context, cutoffText string, batchSize int64) (int64, error) {
	return r.pruneSyncOps(ctx, batchSize, `
		SELECT candidate.seq
		FROM ha_sync_ops candidate INDEXED BY idx_ha_sync_ops_occurred_at
		WHERE candidate.occurred_at < ?
		  AND EXISTS (
			SELECT 1
			FROM ha_sync_ops newer INDEXED BY idx_ha_sync_ops_entity_seq
			WHERE newer.entity_type = candidate.entity_type
			  AND newer.entity_id = candidate.entity_id
			  AND newer.seq > candidate.seq
			LIMIT 1
		  )
		ORDER BY candidate.occurred_at ASC, candidate.seq ASC
		LIMIT ?
	`, cutoffText, batchSize)
}

func (r *haSyncOpRepo) pruneSyncOpsAtOrBeforeSeq(ctx context.Context, seqFloor int64, batchSize int64) (int64, error) {
	return r.pruneSyncOps(ctx, batchSize, `
		SELECT candidate.seq
		FROM ha_sync_ops candidate
		WHERE candidate.seq <= ?
		  AND EXISTS (
			SELECT 1
			FROM ha_sync_ops newer INDEXED BY idx_ha_sync_ops_entity_seq
			WHERE newer.entity_type = candidate.entity_type
			  AND newer.entity_id = candidate.entity_id
			  AND newer.seq > candidate.seq
			LIMIT 1
		  )
		ORDER BY candidate.seq ASC
		LIMIT ?
	`, seqFloor, batchSize)
}

// haAppendOnlyEntityTypes are facts that must not be collapsed into a single
// head. Kept as literals to avoid an import cycle with the ha package.
var haAppendOnlyEntityTypes = []string{"llm_usage_batch", "token_bank_ledger_batch"}

// pruneOneShotOpsBefore deletes ops whose entity id is unique per op (so the
// newest-op protection can never apply) once they are older than the time
// cutoff.
func (r *haSyncOpRepo) pruneOneShotOpsBefore(ctx context.Context, cutoffText string, batchSize int64) (int64, error) {
	var deleted int64
	for _, entityType := range haAppendOnlyEntityTypes {
		n, err := r.pruneOneShotEntityBefore(ctx, entityType, cutoffText, batchSize)
		deleted += n
		if err != nil {
			return deleted, err
		}
	}
	return deleted, nil
}

func (r *haSyncOpRepo) pruneOneShotEntityBefore(ctx context.Context, entityType, cutoffText string, batchSize int64) (int64, error) {
	var deleted int64
	for {
		if err := ctx.Err(); err != nil {
			return deleted, err
		}
		res, err := r.db.ExecContext(ctx, `
			DELETE FROM ha_sync_ops WHERE seq IN (
				SELECT seq
				FROM ha_sync_ops INDEXED BY idx_ha_sync_ops_occurred_at
				WHERE entity_type = ?
				  AND occurred_at < ?
				ORDER BY occurred_at ASC, seq ASC
				LIMIT ?
			)
		`, entityType, cutoffText, batchSize)
		if err != nil {
			return deleted, err
		}
		rows, _ := res.RowsAffected()
		deleted += rows
		if rows > 0 {
			if err := r.releaseFreedPages(ctx); err != nil {
				return deleted, err
			}
		}
		if rows == 0 || rows < batchSize {
			break
		}
	}
	return deleted, nil
}

// NormalizeHAOccuredAtUTC rewrites legacy occurred_at values that carry a
// numeric timezone offset (e.g. "+08:00") into canonical UTC strings. Before
// formatHAOccuredAt existed, entity paths passing local wall-clock times wrote
// offset-formatted values, which sort after same-instant UTC strings and
// escape the lexical time cutoff used by history pruning. Runs batched;
// returns the number of rows rewritten.
func NormalizeHAOccuredAtUTC(ctx context.Context, db *sql.DB, batchSize int64) (int64, error) {
	if db == nil {
		return 0, errors.New("nil sqlite database")
	}
	if batchSize <= 0 {
		batchSize = 500
	}
	var total int64
	for {
		rows, err := db.QueryContext(ctx, `
			SELECT seq, occurred_at
			FROM ha_sync_ops
			WHERE occurred_at LIKE '%+%'
			ORDER BY seq ASC
			LIMIT ?
		`, batchSize)
		if err != nil {
			return total, err
		}
		type fix struct {
			seq int64
			at  string
		}
		var batch []fix
		for rows.Next() {
			var f fix
			if err := rows.Scan(&f.seq, &f.at); err != nil {
				rows.Close()
				return total, err
			}
			batch = append(batch, f)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return total, err
		}
		if len(batch) == 0 {
			break
		}
		for _, f := range batch {
			t, err := time.Parse(time.RFC3339, f.at)
			if err != nil {
				continue
			}
			if _, err := db.ExecContext(ctx, `UPDATE ha_sync_ops SET occurred_at = ? WHERE seq = ?`, formatHAOccuredAt(t), f.seq); err != nil {
				return total, err
			}
			total++
		}
		if int64(len(batch)) < batchSize {
			break
		}
	}
	return total, nil
}

func (r *haSyncOpRepo) pruneSyncOps(ctx context.Context, batchSize int64, selectSQL string, args ...any) (int64, error) {
	var deleted int64
	for {
		if err := ctx.Err(); err != nil {
			return deleted, err
		}
		queryArgs := append([]any(nil), args...)
		res, err := r.db.ExecContext(ctx, `DELETE FROM ha_sync_ops WHERE seq IN (`+selectSQL+`)`, queryArgs...)
		if err != nil {
			return deleted, err
		}
		rows, _ := res.RowsAffected()
		deleted += rows
		if rows > 0 {
			if err := r.releaseFreedPages(ctx); err != nil {
				return deleted, err
			}
		}
		if rows == 0 || rows < batchSize {
			break
		}
	}
	return deleted, nil
}

// HistoryPruneOptions configures an offline or in-process history prune.
// PeerIDs, when set and Floor.Known is false, loads the ack floor from
// ha_peer_acks. ForceWindow checkpoints and drops last-write-wins ops outside
// the retained window; leave it false on a live server.
type HistoryPruneOptions struct {
	Cutoff         time.Time
	MaxRetainedOps int64
	BatchSize      int64
	Floor          store.HAPeerAckFloor
	ForceWindow    bool
	PeerIDs        []string
	PeerLagGrace   time.Duration
}

func PruneHAHistory(ctx context.Context, db *sql.DB, cutoff time.Time, maxRetainedOps, batchSize int64) (*store.HAPruneResult, error) {
	return PruneHAHistoryOptions(ctx, db, HistoryPruneOptions{
		Cutoff:         cutoff,
		MaxRetainedOps: maxRetainedOps,
		BatchSize:      batchSize,
	})
}

func PruneHAHistoryOptions(ctx context.Context, db *sql.DB, opts HistoryPruneOptions) (*store.HAPruneResult, error) {
	if db == nil {
		return nil, errors.New("nil sqlite database")
	}
	repo := &haSyncOpRepo{db: db, readDB: db}
	if len(opts.PeerIDs) > 0 && !opts.Floor.Known {
		floor, err := repo.MinPeerAck(ctx, opts.PeerIDs, opts.PeerLagGrace)
		if err != nil {
			return nil, err
		}
		opts.Floor = floor
	}
	return repo.pruneHistory(ctx, historyPruneOptions{
		Cutoff:         opts.Cutoff,
		MaxRetainedOps: opts.MaxRetainedOps,
		BatchSize:      opts.BatchSize,
		Floor:          opts.Floor,
		ForceWindow:    opts.ForceWindow,
	})
}

// RecordPeerAck stores how far peerNodeID has applied this node's op log.
// The ack only moves forward. A rebuilt peer that reports a lower seq does
// not reopen a hole in a log that may already have been truncated; it catches
// up from snapshot heads or an operator restore.
func (r *haSyncOpRepo) RecordPeerAck(ctx context.Context, peerNodeID string, ackSeq int64, protocol int) error {
	peerNodeID = strings.TrimSpace(peerNodeID)
	if peerNodeID == "" || ackSeq < 0 {
		return nil
	}
	if protocol <= 0 {
		protocol = 1
	}
	now := time.Now().UTC()
	r.peerAckMu.Lock()
	if cached, ok := r.lastPeerAck[peerNodeID]; ok {
		if ackSeq <= cached.ackedSeq && protocol == cached.protocol && now.Sub(cached.writtenAt) < peerAckWriteMinInterval {
			r.peerAckMu.Unlock()
			return nil
		}
	}
	r.peerAckMu.Unlock()
	err := RetryBusy(ctx, func() error {
		_, err := r.db.ExecContext(ctx, `
			INSERT INTO ha_peer_acks (peer_node_id, acked_seq, protocol_version, acked_at)
			VALUES (?, ?, ?, ?)
			ON CONFLICT(peer_node_id) DO UPDATE SET
				acked_seq = CASE
					WHEN excluded.acked_seq > ha_peer_acks.acked_seq THEN excluded.acked_seq
					ELSE ha_peer_acks.acked_seq
				END,
				protocol_version = excluded.protocol_version,
				acked_at = excluded.acked_at
		`, peerNodeID, ackSeq, protocol, now.Format(time.RFC3339))
		return err
	})
	if err == nil {
		r.peerAckMu.Lock()
		if r.lastPeerAck == nil {
			r.lastPeerAck = make(map[string]peerAckCacheEntry)
		}
		existing := r.lastPeerAck[peerNodeID]
		recordedSeq := ackSeq
		if existing.ackedSeq > recordedSeq {
			recordedSeq = existing.ackedSeq
		}
		writtenAt := now
		if existing.writtenAt.After(writtenAt) {
			writtenAt = existing.writtenAt
		}
		r.lastPeerAck[peerNodeID] = peerAckCacheEntry{
			ackedSeq:  recordedSeq,
			protocol:  protocol,
			writtenAt: writtenAt,
		}
		r.peerAckMu.Unlock()
	}
	return err
}

// MinPeerAck computes the truncation floor for the configured peers.
// A peer with no ack row makes the floor unknown so newest ops stay put
// (rolling upgrade: old binaries do not report acks). A protocol-2 peer
// whose ack is older than lagGrace does not pin the log; Checkpoint asks
// the pruner to copy last-write-wins heads before deleting past that peer.
func (r *haSyncOpRepo) MinPeerAck(ctx context.Context, peerIDs []string, lagGrace time.Duration) (store.HAPeerAckFloor, error) {
	if lagGrace <= 0 {
		lagGrace = 6 * time.Hour
	}
	var floor store.HAPeerAckFloor
	seen := 0
	var pin *int64
	var strict *int64
	now := time.Now().UTC()
	for _, id := range peerIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		seen++
		var seq int64
		var proto int
		var at sql.NullString
		err := r.readDB.QueryRowContext(ctx, `
			SELECT acked_seq, protocol_version, acked_at
			FROM ha_peer_acks
			WHERE peer_node_id = ?
		`, id).Scan(&seq, &proto, &at)
		if errors.Is(err, sql.ErrNoRows) {
			return store.HAPeerAckFloor{}, nil
		}
		if err != nil {
			return store.HAPeerAckFloor{}, err
		}
		if strict == nil || seq < *strict {
			v := seq
			strict = &v
		}
		fresh := true
		if proto >= 2 && at.Valid {
			if t, parseErr := time.Parse(time.RFC3339, at.String); parseErr == nil && now.Sub(t) > lagGrace {
				fresh = false
				floor.Checkpoint = true
			}
		}
		if fresh {
			if pin == nil || seq < *pin {
				v := seq
				pin = &v
			}
		}
	}
	if seen == 0 || pin == nil || strict == nil {
		return store.HAPeerAckFloor{}, nil
	}
	floor.Known = true
	floor.PinAck = *pin
	floor.StrictAck = *strict
	return floor, nil
}

func (r *haSyncOpRepo) deleteSyncOpsSeqRange(ctx context.Context, afterSeq, throughSeq, batchSize int64, lwwOnly bool) (int64, error) {
	if throughSeq <= afterSeq {
		return 0, nil
	}
	extra := ""
	if lwwOnly {
		extra = " AND entity_type NOT IN ('llm_usage_batch', 'token_bank_ledger_batch')"
	}
	var deleted int64
	for {
		if err := ctx.Err(); err != nil {
			return deleted, err
		}
		res, err := r.db.ExecContext(ctx, `
			DELETE FROM ha_sync_ops WHERE seq IN (
				SELECT seq FROM ha_sync_ops
				WHERE seq > ? AND seq <= ?`+extra+`
				ORDER BY seq ASC
				LIMIT ?
			)
		`, afterSeq, throughSeq, batchSize)
		if err != nil {
			return deleted, err
		}
		rows, _ := res.RowsAffected()
		deleted += rows
		if rows > 0 {
			if err := r.releaseFreedPages(ctx); err != nil {
				return deleted, err
			}
		}
		if rows == 0 || rows < batchSize {
			break
		}
	}
	return deleted, nil
}

// checkpointHeads copies the latest last-write-wins op at or below upTo into
// ha_entity_heads. Each row is its own autocommit so a multi-GB payload is
// not wrapped in one transaction. Append-only entities are skipped.
func (r *haSyncOpRepo) checkpointHeads(ctx context.Context, afterSeq, upTo, batchSize int64) (int64, error) {
	if upTo <= afterSeq {
		return 0, nil
	}
	readDB := r.readDB
	if readDB == nil {
		readDB = r.db
	}
	after := afterSeq
	var copied int64
	for {
		if err := ctx.Err(); err != nil {
			return copied, err
		}
		rows, err := readDB.QueryContext(ctx, `
			SELECT o.seq
			FROM ha_sync_ops o
			WHERE o.seq > ? AND o.seq <= ?
			  AND o.entity_type NOT IN ('llm_usage_batch', 'token_bank_ledger_batch')
			  AND NOT EXISTS (
				SELECT 1 FROM ha_sync_ops newer
				WHERE newer.entity_type = o.entity_type
				  AND newer.entity_id = o.entity_id
				  AND newer.seq > o.seq
			  )
			ORDER BY o.seq ASC
			LIMIT ?
		`, after, upTo, batchSize)
		if err != nil {
			return copied, err
		}
		var seqs []int64
		for rows.Next() {
			var seq int64
			if err := rows.Scan(&seq); err != nil {
				rows.Close()
				return copied, err
			}
			seqs = append(seqs, seq)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return copied, err
		}
		rows.Close()
		if len(seqs) == 0 {
			return copied, nil
		}
		for _, seq := range seqs {
			if seq > after {
				after = seq
			}
			if err := ctx.Err(); err != nil {
				return copied, err
			}
			if _, err := r.db.ExecContext(ctx, `
				INSERT INTO ha_entity_heads (
					entity_type, entity_id, seq, op_id, source_node_id, op_type,
					entity_version, occurred_at, payload_json, payload_hash
				)
				SELECT entity_type, entity_id, seq, op_id, source_node_id, op_type,
					entity_version, occurred_at, payload_json, payload_hash
				FROM ha_sync_ops WHERE seq = ?
				ON CONFLICT(entity_type, entity_id) DO UPDATE SET
					seq = excluded.seq,
					op_id = excluded.op_id,
					source_node_id = excluded.source_node_id,
					op_type = excluded.op_type,
					entity_version = excluded.entity_version,
					occurred_at = excluded.occurred_at,
					payload_json = excluded.payload_json,
					payload_hash = excluded.payload_hash
				WHERE excluded.seq >= ha_entity_heads.seq
			`, seq); err != nil {
				return copied, err
			}
			copied++
		}
		if int64(len(seqs)) < batchSize {
			return copied, nil
		}
	}
}

func (r *haSyncOpRepo) ListSnapshotHeads(ctx context.Context, afterSeq int64, limit int) ([]*store.HASyncOp, error) {
	if limit <= 0 {
		limit = 200
	}
	if limit > 2000 {
		limit = 2000
	}
	readDB := r.readDB
	if readDB == nil {
		readDB = r.db
	}
	rows, err := readDB.QueryContext(ctx, `
		SELECT seq, op_id, source_node_id, entity_type, entity_id, op_type, entity_version, occurred_at, payload_json, payload_hash
		FROM ha_entity_heads
		WHERE seq > ?
		ORDER BY seq ASC
		LIMIT ?
	`, afterSeq, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*store.HASyncOp
	for rows.Next() {
		var item store.HASyncOp
		var occurredAt string
		if err := rows.Scan(&item.Seq, &item.OpID, &item.SourceNodeID, &item.EntityType, &item.EntityID, &item.OpType, &item.EntityVersion, &occurredAt, &item.PayloadJSON, &item.PayloadHash); err != nil {
			return nil, err
		}
		item.OccurredAt = mustParseTime(occurredAt)
		out = append(out, &item)
	}
	return out, rows.Err()
}

// Vacuum rebuilds the SQLite file to reclaim the free pages that repeated
// delete/insert churn leaves behind (ha_sync_ops pruning can bloat the main
// database file to several times its live data). It also persists
// auto_vacuum=INCREMENTAL in the rebuilt database header, so afterwards the
// runtime checkpointer can release newly freed pages with
// PRAGMA incremental_vacuum instead of the file re-bloating between manual
// VACUUMs. VACUUM needs an exclusive lock briefly — run it only while
// Hub Center is stopped (offline `maintenance vacuum` / ha-prune --vacuum),
// with free disk space for the rebuilt copy.
func Vacuum(ctx context.Context, db *sql.DB) error {
	if db == nil {
		return errors.New("nil sqlite database")
	}
	// Merge and truncate the WAL first so the rebuild starts from a canonical
	// main-database image and no stale WAL lingers beside it.
	if _, err := db.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		return err
	}
	// Switch the mode before the rebuild: per SQLite semantics, a VACUUM that
	// follows this pragma persists auto_vacuum=INCREMENTAL in the new file
	// header (setting it on a non-empty database is otherwise a no-op).
	if _, err := db.ExecContext(ctx, `PRAGMA auto_vacuum = INCREMENTAL`); err != nil {
		return err
	}
	if _, err := db.ExecContext(ctx, `VACUUM`); err != nil {
		return err
	}
	// In WAL mode VACUUM writes the rebuilt pages into a fresh WAL; truncate
	// it so the disk space is actually handed back to the OS.
	_, err := db.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
	return err
}

func (r *haSyncOpRepo) HasApplied(ctx context.Context, opID string) (bool, error) {
	var count int
	if err := r.readDB.QueryRowContext(ctx, `SELECT COUNT(1) FROM ha_applied_ops WHERE op_id = ?`, opID).Scan(&count); err != nil {
		return false, err
	}
	return count > 0, nil
}

func (r *haSyncOpRepo) MarkApplied(ctx context.Context, item *store.HAAppliedOp) error {
	return execWrite(ctx, r.batch, r.db, `
		INSERT INTO ha_applied_ops (op_id, source_node_id, entity_type, entity_id, applied_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(op_id) DO NOTHING
	`, item.OpID, item.SourceNodeID, item.EntityType, item.EntityID, item.AppliedAt.Format(time.RFC3339))
}

func (r *haPeerCursorRepo) Get(ctx context.Context, peerNodeID string) (*store.HAPeerCursor, error) {
	row := r.readDB.QueryRowContext(ctx, `
		SELECT peer_node_id, last_pulled_seq, last_pulled_at, last_success_at, last_error
		FROM ha_peer_cursors
		WHERE peer_node_id = ?
	`, peerNodeID)
	var item store.HAPeerCursor
	var lastPulledAt sql.NullString
	var lastSuccessAt sql.NullString
	if err := row.Scan(&item.PeerNodeID, &item.LastPulledSeq, &lastPulledAt, &lastSuccessAt, &item.LastError); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	if lastPulledAt.Valid {
		t := mustParseTime(lastPulledAt.String)
		item.LastPulledAt = &t
	}
	if lastSuccessAt.Valid {
		t := mustParseTime(lastSuccessAt.String)
		item.LastSuccessAt = &t
	}
	return &item, nil
}

func (r *haPeerCursorRepo) Upsert(ctx context.Context, item *store.HAPeerCursor) error {
	return execWrite(ctx, r.batch, r.db, `
		INSERT INTO ha_peer_cursors (peer_node_id, last_pulled_seq, last_pulled_at, last_success_at, last_error)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(peer_node_id) DO UPDATE SET
			last_pulled_seq = excluded.last_pulled_seq,
			last_pulled_at = excluded.last_pulled_at,
			last_success_at = excluded.last_success_at,
			last_error = excluded.last_error
	`, item.PeerNodeID, item.LastPulledSeq, timePtrString(item.LastPulledAt), timePtrString(item.LastSuccessAt), item.LastError)
}

func (r *haEntityVersionRepo) Get(ctx context.Context, entityType, entityID string) (*store.HAEntityVersion, error) {
	row := r.readDB.QueryRowContext(ctx, `
		SELECT entity_type, entity_id, version, updated_at, updated_by_node_id
		FROM ha_entity_versions
		WHERE entity_type = ? AND entity_id = ?
	`, entityType, entityID)
	var item store.HAEntityVersion
	var updatedAt string
	if err := row.Scan(&item.EntityType, &item.EntityID, &item.Version, &updatedAt, &item.UpdatedByNodeID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	item.UpdatedAt = mustParseTime(updatedAt)
	return &item, nil
}

func (r *haEntityVersionRepo) Upsert(ctx context.Context, item *store.HAEntityVersion) error {
	return execWrite(ctx, r.batch, r.db, `
		INSERT INTO ha_entity_versions (entity_type, entity_id, version, updated_at, updated_by_node_id)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(entity_type, entity_id) DO UPDATE SET
			version = excluded.version,
			updated_at = excluded.updated_at,
			updated_by_node_id = excluded.updated_by_node_id
	`, item.EntityType, item.EntityID, item.Version, item.UpdatedAt.Format(time.RFC3339), item.UpdatedByNodeID)
}

func (r *haHeartbeatSyncStateRepo) Get(ctx context.Context, hubID string) (*store.HAHeartbeatSyncState, error) {
	row := r.readDB.QueryRowContext(ctx, `
		SELECT hub_id, last_synced_seen_at
		FROM ha_heartbeat_sync_state
		WHERE hub_id = ?
	`, hubID)
	var item store.HAHeartbeatSyncState
	var lastSynced sql.NullString
	if err := row.Scan(&item.HubID, &lastSynced); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	if lastSynced.Valid {
		t := mustParseTime(lastSynced.String)
		item.LastSyncedSeenAt = &t
	}
	return &item, nil
}

func (r *haHeartbeatSyncStateRepo) Upsert(ctx context.Context, item *store.HAHeartbeatSyncState) error {
	return execWrite(ctx, r.batch, r.db, `
		INSERT INTO ha_heartbeat_sync_state (hub_id, last_synced_seen_at)
		VALUES (?, ?)
		ON CONFLICT(hub_id) DO UPDATE SET
			last_synced_seen_at = excluded.last_synced_seen_at
	`, item.HubID, timePtrString(item.LastSyncedSeenAt))
}
