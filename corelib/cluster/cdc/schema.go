package cdc

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

const (
	metaKeyIncarnationID    = "db_incarnation_id"
	metaKeyTombstoneHorizon = "tombstone_horizon_ms"
	metaKeyLastHLCWall      = "last_hlc_wall_ms"
	metaKeyLastHLCLogical   = "last_hlc_logical"
)

// internalTablePrefixes are cluster metadata tables owned by corelib/cluster/cdc
// and exempt from business TableSyncPolicy coverage checks.
var internalTables = map[string]bool{
	"cluster_apply_guard":         true,
	"cluster_local_meta":          true,
	"cluster_trigger_registry":    true,
	"cluster_dirty_log":           true,
	"cluster_dirty_deltas":        true,
	"cluster_change_log":          true,
	"cluster_row_clocks":          true,
	"cluster_applied_op_uids":     true,
	"cluster_peer_cursors":        true,
	"cluster_peer_acks":           true,
	"cluster_pending_fk_queue":    true,
	"cluster_apply_dlq":           true,
	"cluster_conflict_quarantine": true,
	"cluster_lease_votes":         true,
	"cluster_nodes":               true,
	"cluster_blob_replicas":       true,
	"cluster_shard_routes":        true,
	"sqlite_sequence":             true,
	"sqlite_stat1":                true,
	"sqlite_stat4":                true,
}

// IsInternalTable reports whether table is an internal SQLite or cluster metadata table.
func IsInternalTable(table string) bool {
	if internalTables[table] {
		return true
	}
	return strings.HasPrefix(table, "sqlite_")
}

// InitClusterSchema creates all self-contained per-DB strongly-typed replication tables (zero JSON).
func InitClusterSchema(ctx context.Context, db *sql.DB) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS cluster_apply_guard (
			id INTEGER PRIMARY KEY CHECK (id = 1),
			applying INTEGER NOT NULL DEFAULT 0
		)`,
		`INSERT OR IGNORE INTO cluster_apply_guard (id, applying) VALUES (1, 0)`,
		`UPDATE cluster_apply_guard SET applying = 0 WHERE id = 1`,

		`CREATE TABLE IF NOT EXISTS cluster_local_meta (
			key TEXT PRIMARY KEY,
			int_val INTEGER NOT NULL DEFAULT 0,
			text_val TEXT NOT NULL DEFAULT ''
		)`,

		`CREATE TABLE IF NOT EXISTS cluster_trigger_registry (
			table_name TEXT PRIMARY KEY,
			spec_hash BLOB NOT NULL,
			updated_at_ms INTEGER NOT NULL
		)`,

		`CREATE TABLE IF NOT EXISTS cluster_dirty_log (
			seq INTEGER PRIMARY KEY AUTOINCREMENT,
			tx_group_id INTEGER NOT NULL DEFAULT 0,
			table_name TEXT NOT NULL,
			sync_key_text TEXT NOT NULL,
			op_kind INTEGER NOT NULL
		)`,

		`CREATE TABLE IF NOT EXISTS cluster_dirty_deltas (
			seq INTEGER PRIMARY KEY AUTOINCREMENT,
			tx_group_id INTEGER NOT NULL DEFAULT 0,
			table_name TEXT NOT NULL,
			sync_key_text TEXT NOT NULL,
			col_name TEXT NOT NULL,
			delta_int INTEGER NOT NULL DEFAULT 0,
			delta_real REAL NOT NULL DEFAULT 0.0
		)`,

		`CREATE TABLE IF NOT EXISTS cluster_change_log (
			seq INTEGER PRIMARY KEY AUTOINCREMENT,
			plane TEXT NOT NULL,
			shard_id TEXT NOT NULL,
			table_name TEXT NOT NULL,
			sync_key_text TEXT NOT NULL,
			op_kind INTEGER NOT NULL,
			op_uid BLOB NOT NULL,
			tx_group_id INTEGER NOT NULL DEFAULT 0,
			hlc_wall_ms INTEGER NOT NULL,
			hlc_logical INTEGER NOT NULL,
			source_node_id TEXT NOT NULL,
			row_hash BLOB,
			frame_blob BLOB,
			created_at_ms INTEGER NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_ccl_plane_shard_seq ON cluster_change_log (plane, shard_id, seq)`,
		`CREATE INDEX IF NOT EXISTS idx_ccl_table_key ON cluster_change_log (table_name, sync_key_text)`,

		`CREATE TABLE IF NOT EXISTS cluster_row_clocks (
			table_name TEXT NOT NULL,
			sync_key_text TEXT NOT NULL,
			hlc_wall_ms INTEGER NOT NULL,
			hlc_logical INTEGER NOT NULL,
			source_node_id TEXT NOT NULL,
			deleted INTEGER NOT NULL DEFAULT 0,
			deleted_at_ms INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (table_name, sync_key_text)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_crc_deleted_at ON cluster_row_clocks (deleted_at_ms) WHERE deleted = 1`,

		`CREATE TABLE IF NOT EXISTS cluster_applied_op_uids (
			op_uid BLOB PRIMARY KEY,
			applied_at_ms INTEGER NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_caou_applied_at ON cluster_applied_op_uids (applied_at_ms)`,

		`CREATE TABLE IF NOT EXISTS cluster_peer_cursors (
			peer_node_id TEXT NOT NULL,
			plane TEXT NOT NULL,
			shard_id TEXT NOT NULL,
			peer_incarnation INTEGER NOT NULL DEFAULT 0,
			last_pulled_seq INTEGER NOT NULL DEFAULT 0,
			last_ack_seq INTEGER NOT NULL DEFAULT 0,
			last_pull_ms INTEGER NOT NULL DEFAULT 0,
			last_error TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (peer_node_id, plane, shard_id)
		)`,

		`CREATE TABLE IF NOT EXISTS cluster_peer_acks (
			peer_node_id TEXT NOT NULL,
			plane TEXT NOT NULL,
			shard_id TEXT NOT NULL,
			acked_seq INTEGER NOT NULL DEFAULT 0,
			protocol_version INTEGER NOT NULL DEFAULT 3,
			updated_at_ms INTEGER NOT NULL,
			PRIMARY KEY (peer_node_id, plane, shard_id)
		)`,

		`CREATE TABLE IF NOT EXISTS cluster_pending_fk_queue (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			table_name TEXT NOT NULL,
			sync_key_text TEXT NOT NULL,
			hlc_wall_ms INTEGER NOT NULL,
			hlc_logical INTEGER NOT NULL,
			source_node_id TEXT NOT NULL,
			frame_blob BLOB NOT NULL,
			retry_count INTEGER NOT NULL DEFAULT 0,
			last_error TEXT NOT NULL DEFAULT '',
			created_at_ms INTEGER NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_cpfk_table_key ON cluster_pending_fk_queue (table_name, sync_key_text)`,

		`CREATE TABLE IF NOT EXISTS cluster_apply_dlq (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			table_name TEXT NOT NULL,
			sync_key_text TEXT NOT NULL,
			hlc_wall_ms INTEGER NOT NULL,
			hlc_logical INTEGER NOT NULL,
			source_node_id TEXT NOT NULL,
			reason TEXT NOT NULL,
			frame_blob BLOB NOT NULL,
			created_at_ms INTEGER NOT NULL
		)`,

		`CREATE TABLE IF NOT EXISTS cluster_conflict_quarantine (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			table_name TEXT NOT NULL,
			sync_key_text TEXT NOT NULL,
			conflict_reason TEXT NOT NULL,
			winner_node_id TEXT NOT NULL,
			loser_node_id TEXT NOT NULL,
			loser_frame_blob BLOB NOT NULL,
			occurred_at_ms INTEGER NOT NULL
		)`,
	}

	for _, stmt := range stmts {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("init cluster schema: %w", err)
		}
	}
	return nil
}

// EnsureIncarnationID returns the database's persisted incarnation ID, creating a random
// positive 64-bit ID on first initialization.
func EnsureIncarnationID(ctx context.Context, db *sql.DB) (int64, error) {
	var id int64
	err := db.QueryRowContext(ctx, `SELECT int_val FROM cluster_local_meta WHERE key = ?`, metaKeyIncarnationID).Scan(&id)
	if err == nil && id > 0 {
		return id, nil
	}
	if err != nil && err != sql.ErrNoRows {
		return 0, err
	}
	return ResetIncarnationID(ctx, db)
}

// ResetIncarnationID assigns a brand-new random incarnation ID (invoked on fresh DB,
// snapshot bootstrap, or backup restore to prevent peer cursor rewind bugs).
func ResetIncarnationID(ctx context.Context, db *sql.DB) (int64, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return 0, err
	}
	id := int64(binary.LittleEndian.Uint64(b[:]) & 0x7fffffffffffffff)
	if id == 0 {
		id = 1
	}
	_, err := db.ExecContext(ctx, `
		INSERT INTO cluster_local_meta (key, int_val, text_val) VALUES (?, ?, '')
		ON CONFLICT(key) DO UPDATE SET int_val = excluded.int_val
	`, metaKeyIncarnationID, id)
	if err != nil {
		return 0, err
	}
	return id, nil
}

// LoadPersistedHLC reads the last persisted HLC watermark from cluster_local_meta.
func LoadPersistedHLC(ctx context.Context, db *sql.DB) (wallMs int64, logical int32, err error) {
	if err := db.QueryRowContext(ctx, `SELECT int_val FROM cluster_local_meta WHERE key = ?`, metaKeyLastHLCWall).Scan(&wallMs); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, 0, err
	}
	var log64 int64
	if err := db.QueryRowContext(ctx, `SELECT int_val FROM cluster_local_meta WHERE key = ?`, metaKeyLastHLCLogical).Scan(&log64); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, 0, err
	}
	if wallMs < 0 {
		wallMs = 0
	}
	if log64 < 0 {
		log64 = 0
	} else if log64 > math.MaxInt32 {
		log64 = math.MaxInt32
	}
	return wallMs, int32(log64), nil
}

// GetTombstoneHorizonMs returns the HLC timestamp up to which tombstones have been GC'd.
func GetTombstoneHorizonMs(ctx context.Context, db *sql.DB) (int64, error) {
	var horizon int64
	err := db.QueryRowContext(ctx, `SELECT int_val FROM cluster_local_meta WHERE key = ?`, metaKeyTombstoneHorizon).Scan(&horizon)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	return horizon, err
}

// SetTombstoneHorizonMs advances the tombstone GC horizon watermark monotonically.
func SetTombstoneHorizonMs(ctx context.Context, db *sql.DB, horizonMs int64) error {
	_, err := db.ExecContext(ctx, `
		INSERT INTO cluster_local_meta (key, int_val, text_val) VALUES (?, ?, '')
		ON CONFLICT(key) DO UPDATE SET int_val = MAX(cluster_local_meta.int_val, excluded.int_val)
	`, metaKeyTombstoneHorizon, horizonMs)
	return err
}

// VerifyTableCoverage is the Post-Bootstrap Strict Coverage Gate: it inspects sqlite_master
// and fails if any non-internal user table is missing an explicit TableSyncPolicy.
func VerifyTableCoverage(ctx context.Context, db *sql.DB, policies []TableSyncPolicy) error {
	declared := make(map[string]bool, len(policies))
	for _, p := range policies {
		declared[p.Table] = true
	}
	rows, err := db.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'table'`)
	if err != nil {
		return fmt.Errorf("coverage gate query sqlite_master: %w", err)
	}
	defer rows.Close()

	var unclassified []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return err
		}
		if IsInternalTable(name) || declared[name] {
			continue
		}
		unclassified = append(unclassified, name)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(unclassified) > 0 {
		sort.Strings(unclassified)
		return fmt.Errorf("cluster CDC coverage gate failed: unclassified tables without TableSyncPolicy: %s", strings.Join(unclassified, ", "))
	}
	return nil
}
