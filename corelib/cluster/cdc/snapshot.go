package cdc

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/cluster/wire"
)

var rowFilterNewPrefixRe = regexp.MustCompile(`(?i)\bNEW\.`)

// OnlineSnapshotInfo describes a consistent WAL snapshot exported via VACUUM INTO.
type OnlineSnapshotInfo struct {
	Path            string
	CutSeq          int64
	DBIncarnationID int64
	SizeBytes       int64
}

// ExportOnlineSnapshot creates a WAL-consistent physical snapshot of the database
// using SQLite's read-consistent `VACUUM INTO` without blocking live foreground writers,
// returning the exact cutSeq from which the joining node should resume incremental Pull.
func (d *Domain) ExportOnlineSnapshot(ctx context.Context, dstPath string) (*OnlineSnapshotInfo, error) {
	if strings.TrimSpace(dstPath) == "" || strings.ContainsRune(dstPath, '\x00') {
		return nil, fmt.Errorf("invalid snapshot destination path")
	}
	// Ensure recent dirty entries are promoted before cutting the snapshot.
	_, _ = d.PromoteDirty(ctx)

	_ = os.Remove(dstPath)

	// Record cutSeq and run VACUUM INTO under P3SnapshotApply serialization so no concurrent
	// PromoteDirty / ApplyBatch / CommitQuorumSync can advance cluster_change_log between
	// reading cutSeq and cutting the physical snapshot, while foreground reads remain unblocked.
	if err := d.sched.Acquire(ctx, P3SnapshotApply); err != nil {
		return nil, err
	}
	var cutSeq sql.NullInt64
	if err := d.readDB.QueryRowContext(ctx, `SELECT MAX(seq) FROM cluster_change_log`).Scan(&cutSeq); err != nil {
		d.sched.Release()
		return nil, err
	}
	escaped := strings.ReplaceAll(dstPath, `'`, `''`)
	_, vacErr := d.readDB.ExecContext(ctx, fmt.Sprintf(`VACUUM INTO '%s'`, escaped))
	d.sched.Release()
	if vacErr != nil {
		_ = os.Remove(dstPath)
		return nil, fmt.Errorf("online snapshot vacuum into %s: %w", dstPath, vacErr)
	}
	st, err := os.Stat(dstPath)
	if err != nil {
		return nil, err
	}
	return &OnlineSnapshotInfo{
		Path:            dstPath,
		CutSeq:          cutSeq.Int64,
		DBIncarnationID: d.incarnationID,
		SizeBytes:       st.Size(),
	}, nil
}

// TableMerkleChecksum computes a deterministic order-independent 32-byte digest
// across all live replicated rows of table for Anti-Entropy drift verification.
func (d *Domain) TableMerkleChecksum(ctx context.Context, table string) ([32]byte, int64, error) {
	meta := d.metas[table]
	if meta == nil {
		return [32]byte{}, 0, fmt.Errorf("unknown table %q", table)
	}
	colExprs := make([]string, len(meta.SyncCols))
	for i, c := range meta.SyncCols {
		colExprs[i] = `"` + strings.ReplaceAll(c, `"`, `""`) + `"`
	}
	keyExpr := wire.SQLQuoteKeyExpr("", meta.SyncKeyCols)
	whereClause := ""
	if filter := strings.TrimSpace(meta.Policy.RowFilterSQL); filter != "" {
		whereClause = " WHERE (" + rowFilterNewPrefixRe.ReplaceAllString(filter, "") + ")"
	}
	query := fmt.Sprintf(`SELECT %s, %s FROM "%s"%s ORDER BY %s ASC`,
		keyExpr,
		strings.Join(colExprs, ", "),
		strings.ReplaceAll(table, `"`, `""`),
		whereClause,
		keyExpr,
	)

	rows, err := d.readDB.QueryContext(ctx, query)
	if err != nil {
		return [32]byte{}, 0, err
	}
	defer rows.Close()

	h := sha256.New()
	var count int64
	rawVals := make([]any, len(meta.SyncCols)+1)
	ptrs := make([]any, len(meta.SyncCols)+1)
	for i := range rawVals {
		ptrs[i] = &rawVals[i]
	}

	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return [32]byte{}, 0, err
		}
		var syncKey string
		switch v := rawVals[0].(type) {
		case string:
			syncKey = v
		case []byte:
			syncKey = string(v)
		}
		cols := make([]wire.ColumnValue, len(meta.SyncCols))
		for i, name := range meta.SyncCols {
			cv, err := wire.ColumnValueFromAny(name, rawVals[i+1])
			if err != nil {
				return [32]byte{}, 0, err
			}
			cols[i] = cv
		}
		fr := wire.RowFrame{
			DBID:    d.dbID,
			Table:   table,
			SyncKey: syncKey,
			Op:      wire.OpUpsert,
			Columns: cols,
		}
		rh := fr.RowHash()
		h.Write(rh[:])
		count++
	}
	if err := rows.Err(); err != nil {
		return [32]byte{}, 0, err
	}
	var sum [32]byte
	copy(sum[:], h.Sum(nil))
	return sum, count, nil
}

// RecordPeerAck stores the latest applied seq reported by a peer (monotonic forward).
func (d *Domain) RecordPeerAck(ctx context.Context, peerID string, plane Plane, shardID string, ackedSeq int64, protoVer int) error {
	peerID = strings.TrimSpace(peerID)
	if peerID == "" {
		return errors.New("peerID is required")
	}
	shardID = strings.TrimSpace(shardID)
	if shardID == "" {
		shardID = d.shardID
	}
	if protoVer <= 0 {
		protoVer = int(wire.WireProtocolVersion)
	}
	_, err := d.writeDB.ExecContext(ctx, `
		INSERT INTO cluster_peer_acks (peer_node_id, plane, shard_id, acked_seq, protocol_version, updated_at_ms)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(peer_node_id, plane, shard_id) DO UPDATE SET
			acked_seq = MAX(cluster_peer_acks.acked_seq, excluded.acked_seq),
			protocol_version = excluded.protocol_version,
			updated_at_ms = excluded.updated_at_ms
	`, peerID, string(plane), shardID, ackedSeq, protoVer, d.clock.NowMilli())
	return err
}

// UpdatePeerCursor records our pull cursor for peerID, resetting cleanly if peerIncarnation changed!
func (d *Domain) UpdatePeerCursor(ctx context.Context, peerID string, plane Plane, shardID string, peerIncarnation, pulledSeq int64, lastErr string) (incarnationChanged bool, err error) {
	peerID = strings.TrimSpace(peerID)
	if peerID == "" {
		return false, errors.New("peerID is required")
	}
	shardID = strings.TrimSpace(shardID)
	if shardID == "" {
		shardID = d.shardID
	}
	var prevInc int64
	scanErr := d.readDB.QueryRowContext(ctx, `
		SELECT peer_incarnation FROM cluster_peer_cursors WHERE peer_node_id = ? AND plane = ? AND shard_id = ?
	`, peerID, string(plane), shardID).Scan(&prevInc)
	if scanErr != nil && !errors.Is(scanErr, sql.ErrNoRows) {
		return false, scanErr
	}
	if scanErr == nil && prevInc > 0 && peerIncarnation > 0 && prevInc != peerIncarnation {
		incarnationChanged = true
	}
	_, err = d.writeDB.ExecContext(ctx, `
		INSERT INTO cluster_peer_cursors (peer_node_id, plane, shard_id, peer_incarnation, last_pulled_seq, last_ack_seq, last_pull_ms, last_error)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(peer_node_id, plane, shard_id) DO UPDATE SET
			peer_incarnation = excluded.peer_incarnation,
			last_pulled_seq = excluded.last_pulled_seq,
			last_ack_seq = excluded.last_ack_seq,
			last_pull_ms = excluded.last_pull_ms,
			last_error = excluded.last_error
	`, peerID, string(plane), shardID, peerIncarnation, pulledSeq, pulledSeq, d.clock.NowMilli(), lastErr)
	return incarnationChanged, err
}

// GetPeerCursor returns the saved (peerIncarnation, lastPulledSeq) for a peer.
func (d *Domain) GetPeerCursor(ctx context.Context, peerID string, plane Plane, shardID string) (incarnation int64, lastSeq int64, err error) {
	peerID = strings.TrimSpace(peerID)
	if peerID == "" {
		return 0, 0, nil
	}
	shardID = strings.TrimSpace(shardID)
	if shardID == "" {
		shardID = d.shardID
	}
	err = d.readDB.QueryRowContext(ctx, `
		SELECT peer_incarnation, last_pulled_seq FROM cluster_peer_cursors WHERE peer_node_id = ? AND plane = ? AND shard_id = ?
	`, peerID, string(plane), shardID).Scan(&incarnation, &lastSeq)
	if err == sql.ErrNoRows {
		return 0, 0, nil
	}
	return incarnation, lastSeq, err
}

// PruneChangeLog removes acked change-log rows beyond the retained tail window,
// cleans expired tombstones, and monotonically advances tombstone_horizon_ms.
func (d *Domain) PruneChangeLog(ctx context.Context, plane Plane, shardID string, peerIDs []string, retainedWindow int64, lagGraceMs int64, tombstoneRetentionMs int64) (deletedOps int64, deletedTombstones int64, err error) {
	if err := d.sched.Acquire(ctx, P4Maintenance); err != nil {
		return 0, 0, err
	}
	defer d.sched.Release()

	if shardID == "" {
		shardID = d.shardID
	}
	if retainedWindow <= 0 {
		retainedWindow = 4000
	}
	if tombstoneRetentionMs <= 0 {
		tombstoneRetentionMs = DefaultTombstoneRetentionMs
	}

	nowMs := d.clock.NowMilli()
	var maxSeq, minCreatedMs sql.NullInt64
	if err := d.readDB.QueryRowContext(ctx, `SELECT MAX(seq), MIN(created_at_ms) FROM cluster_change_log WHERE plane = ? AND shard_id = ?`, string(plane), shardID).Scan(&maxSeq, &minCreatedMs); err != nil {
		return 0, 0, err
	}

	// Determine safe Ack floor across fresh configured peers.
	var ackFloor int64 = maxSeq.Int64
	if len(peerIDs) > 0 {
		freshCount := 0
		for _, rawPID := range peerIDs {
			pid := strings.TrimSpace(rawPID)
			if pid == "" {
				continue
			}
			var ackSeq, updMs int64
			scanErr := d.readDB.QueryRowContext(ctx, `
				SELECT acked_seq, updated_at_ms FROM cluster_peer_acks
				WHERE peer_node_id = ? AND plane = ? AND shard_id = ?
			`, pid, string(plane), shardID).Scan(&ackSeq, &updMs)
			if scanErr != nil {
				if !errors.Is(scanErr, sql.ErrNoRows) {
					return 0, 0, scanErr
				}
				// If a peer has never acked yet, protect recent logs within lagGraceMs;
				// once the oldest change-log entry is older than lagGraceMs, stop letting a
				// never-started/decommissioned peer pin cluster_change_log indefinitely.
				if lagGraceMs > 0 && minCreatedMs.Valid && nowMs-minCreatedMs.Int64 > lagGraceMs {
					continue
				}
				ackFloor = 0
				break
			}
			if lagGraceMs > 0 && nowMs-updMs > lagGraceMs {
				// Quiet peer beyond lag grace stops pinning log; it catches up via snapshot.
				continue
			}
			freshCount++
			if ackSeq < ackFloor {
				ackFloor = ackSeq
			}
		}
		if freshCount == 0 && ackFloor > 0 {
			ackFloor = maxSeq.Int64
		}
	}

	var cutoff int64
	if err := d.readDB.QueryRowContext(ctx, `
		SELECT seq FROM cluster_change_log
		WHERE plane = ? AND shard_id = ?
		ORDER BY seq DESC
		LIMIT 1 OFFSET ?
	`, string(plane), shardID, retainedWindow).Scan(&cutoff); err != nil && err != sql.ErrNoRows {
		return 0, 0, err
	}
	if cutoff > 0 && ackFloor < cutoff {
		cutoff = ackFloor
	}
	if cutoff > 0 {
		res, err := d.writeDB.ExecContext(ctx, `
			DELETE FROM cluster_change_log
			WHERE seq IN (
				SELECT seq FROM cluster_change_log
				WHERE plane = ? AND shard_id = ? AND seq <= ?
				ORDER BY seq ASC LIMIT 2000
			)
		`, string(plane), shardID, cutoff)
		if err != nil {
			return 0, 0, err
		}
		deletedOps, _ = res.RowsAffected()
	}

	// Tombstone GC + advance tombstone_horizon_ms to prevent zombie row resurrection.
	// Bound deletions per tick (LIMIT 2000) so maintenance never stalls foreground P1 writes,
	// and advance tombstone_horizon_ms to the exact max deleted_at_ms actually collected so
	// partially pruned backlogs never falsely force healthy peers into full snapshot rebuilds.
	tombCutoff := nowMs - tombstoneRetentionMs
	if tombCutoff > 0 {
		var batchMax sql.NullInt64
		if err := d.readDB.QueryRowContext(ctx, `
			SELECT MAX(deleted_at_ms) FROM (
				SELECT deleted_at_ms FROM cluster_row_clocks
				WHERE deleted = 1 AND deleted_at_ms > 0 AND deleted_at_ms <= ?
				ORDER BY deleted_at_ms ASC LIMIT 2000
			)
		`, tombCutoff).Scan(&batchMax); err != nil {
			return deletedOps, 0, err
		}
		if batchMax.Valid && batchMax.Int64 > 0 {
			res, err := d.writeDB.ExecContext(ctx, `
				DELETE FROM cluster_row_clocks
				WHERE rowid IN (
					SELECT rowid FROM cluster_row_clocks
					WHERE deleted = 1 AND deleted_at_ms > 0 AND deleted_at_ms <= ?
					ORDER BY deleted_at_ms ASC LIMIT 2000
				)
			`, tombCutoff)
			if err != nil {
				return deletedOps, 0, err
			}
			deletedTombstones, _ = res.RowsAffected()
			if deletedTombstones > 0 {
				if err := SetTombstoneHorizonMs(ctx, d.writeDB, batchMax.Int64); err != nil {
					return deletedOps, deletedTombstones, err
				}
			}
		}
		_, _ = d.writeDB.ExecContext(ctx, `
			DELETE FROM cluster_applied_op_uids
			WHERE rowid IN (
				SELECT rowid FROM cluster_applied_op_uids
				WHERE applied_at_ms <= ?
				ORDER BY applied_at_ms ASC LIMIT 2000
			)
		`, tombCutoff)
	}

	return deletedOps, deletedTombstones, nil
}

// CheckStalePeerBeyondHorizon reports whether a peer's last sync time is older than our
// tombstone GC horizon, requiring a full Snapshot re-bootstrap instead of pushing stale rows.
func (d *Domain) CheckStalePeerBeyondHorizon(ctx context.Context, peerLastSyncMs int64) (bool, int64, error) {
	horizon, err := GetTombstoneHorizonMs(ctx, d.readDB)
	if err != nil || horizon == 0 {
		return false, horizon, err
	}
	return peerLastSyncMs < horizon, horizon, nil
}

// MinUnackedSeq returns the starting cursor from which Drain should push pending
// unacknowledged change-log entries so every healthy peer catches up to MaxSeq
// without an ancient dead peer starving the drain page budget.
func (d *Domain) MinUnackedSeq(ctx context.Context, plane Plane, shardID string, peerIDs []string, fallbackWindow int64) int64 {
	shardID = strings.TrimSpace(shardID)
	if shardID == "" {
		shardID = d.shardID
	}
	if fallbackWindow <= 0 {
		fallbackWindow = 500
	}
	var maxSeq sql.NullInt64
	_ = d.readDB.QueryRowContext(ctx, `SELECT MAX(seq) FROM cluster_change_log WHERE plane = ? AND shard_id = ?`, string(plane), shardID).Scan(&maxSeq)
	if !maxSeq.Valid || maxSeq.Int64 <= 0 {
		return 0
	}
	// Resolve the exact fallbackWindow-th newest seq for this (plane, shard_id) so heavy
	// traffic on the other plane advancing the shared AUTOINCREMENT seq never skips rows here.
	var windowFloor int64
	_ = d.readDB.QueryRowContext(ctx, `
		SELECT seq FROM cluster_change_log
		WHERE plane = ? AND shard_id = ?
		ORDER BY seq DESC
		LIMIT 1 OFFSET ?
	`, string(plane), shardID, fallbackWindow).Scan(&windowFloor)

	var bestAck int64 = -1
	minRecentAck := maxSeq.Int64
	foundRecent := false
	for _, rawPID := range peerIDs {
		pid := strings.TrimSpace(rawPID)
		if pid == "" {
			continue
		}
		var ack int64
		if err := d.readDB.QueryRowContext(ctx, `
			SELECT acked_seq FROM cluster_peer_acks WHERE peer_node_id = ? AND plane = ? AND shard_id = ?
		`, pid, string(plane), shardID).Scan(&ack); err == nil {
			if ack > bestAck {
				bestAck = ack
			}
			if ack >= windowFloor {
				foundRecent = true
				if ack < minRecentAck {
					minRecentAck = ack
				}
			}
		}
	}
	if foundRecent {
		return minRecentAck
	}
	if bestAck >= 0 && bestAck > windowFloor {
		return bestAck
	}
	return windowFloor
}
