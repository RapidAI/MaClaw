package cdc

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/cluster/wire"
)

const (
	// DefaultTombstoneRetentionMs keeps tombstones for 14 days before GC advances the horizon.
	DefaultTombstoneRetentionMs int64 = 14 * 24 * 60 * 60 * 1000
	// DefaultOffloadNamespace stores offloaded large row columns (>64KiB).
	DefaultOffloadNamespace = "cdc_col_offload"
)

// DomainConfig configures one self-contained per-DB CDC Domain.
type DomainConfig struct {
	DBID              string
	NodeID            string
	ShardID           string
	Policies          []TableSyncPolicy
	Clock             wire.Clock
	HLC               *wire.HLCClock
	Scheduler         *WriteScheduler
	Offloader         BlobOffloader
	OffloadThreshold  int
	StrictCoverage    bool
	PoisonMaxFailures int
}

// Domain manages atomic CDC capture, promotion, pull-reading, micro-batch Apply,
// Pre-Commit Quorum Sync, FK replay, pruning, and Anti-Entropy for one SQLite DB.
type Domain struct {
	dbID             string
	nodeID           string
	shardID          string
	writeDB          *sql.DB
	readDB           *sql.DB
	clock            wire.Clock
	hlc              *wire.HLCClock
	sched            *WriteScheduler
	offloader        BlobOffloader
	offloadThreshold int
	poisonMaxFail    int

	incarnationID int64
	txGroupSeq    atomic.Int64

	metas      map[string]*TableMeta
	fkRank     map[string]int
	hooksMu    sync.RWMutex
	hooks      map[string][]ApplyHook
	batchHooks []func([]AppliedEvent)

	// Tracks per-(table, key) consecutive apply errors for poison-pill DLQ isolation.
	failMu     sync.Mutex
	failCounts map[string]int
}

// NewDomain initializes cluster tables, inspects schema/FKs, optionally enforces the
// Post-Bootstrap Strict Coverage Gate, and installs pure-SQL Triggers on writeDB.
func NewDomain(ctx context.Context, writeDB, readDB *sql.DB, cfg DomainConfig) (*Domain, error) {
	if writeDB == nil {
		return nil, errors.New("writeDB is required")
	}
	if readDB == nil {
		readDB = writeDB
	}
	if strings.TrimSpace(cfg.DBID) == "" {
		cfg.DBID = "main"
	}
	if strings.TrimSpace(cfg.ShardID) == "" {
		cfg.ShardID = "shard-0"
	}
	if cfg.Clock == nil {
		cfg.Clock = wire.NewRealClock()
	}
	if cfg.Scheduler == nil {
		cfg.Scheduler = NewWriteScheduler()
	}
	if cfg.OffloadThreshold <= 0 {
		cfg.OffloadThreshold = wire.LargeColumnOffloadThreshold
	}
	if cfg.PoisonMaxFailures <= 0 {
		cfg.PoisonMaxFailures = 3
	}

	if err := InitClusterSchema(ctx, writeDB); err != nil {
		return nil, err
	}
	incID, err := EnsureIncarnationID(ctx, writeDB)
	if err != nil {
		return nil, err
	}
	if cfg.HLC == nil {
		wall, logi, err := LoadPersistedHLC(ctx, writeDB)
		if err != nil {
			return nil, fmt.Errorf("load persisted HLC: %w", err)
		}
		cfg.HLC = wire.NewHLCClock(cfg.NodeID, cfg.Clock, wall, logi)
	}
	if cfg.StrictCoverage {
		if err := VerifyTableCoverage(ctx, writeDB, cfg.Policies); err != nil {
			return nil, err
		}
	}

	metas := make(map[string]*TableMeta, len(cfg.Policies))
	for _, p := range cfg.Policies {
		if p.Plane == "" {
			p.Plane = PlaneShard
		}
		meta, err := InspectTableSchema(ctx, writeDB, p)
		if err != nil {
			return nil, err
		}
		metas[p.Table] = meta
	}

	if err := InstallTriggers(ctx, writeDB, metas, cfg.Clock.NowMilli()); err != nil {
		return nil, err
	}

	d := &Domain{
		dbID:             cfg.DBID,
		nodeID:           cfg.NodeID,
		shardID:          cfg.ShardID,
		writeDB:          writeDB,
		readDB:           readDB,
		clock:            cfg.Clock,
		hlc:              cfg.HLC,
		sched:            cfg.Scheduler,
		offloader:        cfg.Offloader,
		offloadThreshold: cfg.OffloadThreshold,
		poisonMaxFail:    cfg.PoisonMaxFailures,
		incarnationID:    incID,
		metas:            metas,
		fkRank:           TopologicalFKOrder(metas),
		hooks:            make(map[string][]ApplyHook),
		failCounts:       make(map[string]int),
	}
	return d, nil
}

// DBID returns the logical database identifier ("main", "mobile_state", ...).
func (d *Domain) DBID() string { return d.dbID }

// IncarnationID returns this DB's unique incarnation ID (changes on fresh/restored DB).
func (d *Domain) IncarnationID() int64 { return d.incarnationID }

// HLC returns the domain's Hybrid Logical Clock.
func (d *Domain) HLC() *wire.HLCClock { return d.hlc }

// OnTableApplied registers a post-commit notification hook for a specific table.
func (d *Domain) OnTableApplied(table string, fn ApplyHook) {
	if fn == nil {
		return
	}
	d.hooksMu.Lock()
	d.hooks[table] = append(d.hooks[table], fn)
	d.hooksMu.Unlock()
}

// OnBatchApplied registers a post-commit notification hook invoked once per committed
// ApplyBatch with the full slice of applied events, avoiding N-times reload amplification
// on bulk sync batches.
func (d *Domain) OnBatchApplied(fn func([]AppliedEvent)) {
	if fn == nil {
		return
	}
	d.hooksMu.Lock()
	d.batchHooks = append(d.batchHooks, fn)
	d.hooksMu.Unlock()
}

func (d *Domain) emitHooks(events []AppliedEvent) {
	if len(events) == 0 {
		return
	}
	type pendingCall struct {
		ev  AppliedEvent
		fns []ApplyHook
	}
	d.hooksMu.RLock()
	var calls []pendingCall
	for _, ev := range events {
		if list := d.hooks[ev.Table]; len(list) > 0 {
			cp := make([]ApplyHook, len(list))
			copy(cp, list)
			calls = append(calls, pendingCall{ev: ev, fns: cp})
		}
	}
	var bHooks []func([]AppliedEvent)
	if len(d.batchHooks) > 0 {
		bHooks = make([]func([]AppliedEvent), len(d.batchHooks))
		copy(bHooks, d.batchHooks)
	}
	d.hooksMu.RUnlock()

	for _, c := range calls {
		for _, fn := range c.fns {
			fn(c.ev)
		}
	}
	if len(bHooks) > 0 {
		evCopy := make([]AppliedEvent, len(events))
		copy(evCopy, events)
		for _, fn := range bHooks {
			fn(evCopy)
		}
	}
}

func newOpUID() [16]byte {
	var u [16]byte
	_, _ = rand.Read(u[:])
	return u
}

type dirtyRow struct {
	seq       int64
	txGroupID int64
	table     string
	syncKey   string
	op        wire.OpKind
}

type dirtyDelta struct {
	seq       int64
	table     string
	syncKey   string
	colName   string
	deltaInt  int64
	deltaReal float64
}

// PromoteDirty atomically drains cluster_dirty_log and cluster_dirty_deltas into
// cluster_change_log and cluster_row_clocks inside one single SQLite transaction.
// Returns the number of promoted change-log entries.
func (d *Domain) PromoteDirty(ctx context.Context) (int, error) {
	// Zero-write-lock fast path for idle sync ticks: skip WriteScheduler & writeDB BeginTx
	// when both dirty queues are empty (WAL readDB observes all committed local writes).
	var dummy int
	errDirty := d.readDB.QueryRowContext(ctx, `SELECT 1 FROM cluster_dirty_log LIMIT 1`).Scan(&dummy)
	if errDirty != nil && !errors.Is(errDirty, sql.ErrNoRows) {
		return 0, errDirty
	}
	if errors.Is(errDirty, sql.ErrNoRows) {
		errDelta := d.readDB.QueryRowContext(ctx, `SELECT 1 FROM cluster_dirty_deltas LIMIT 1`).Scan(&dummy)
		if errDelta != nil && !errors.Is(errDelta, sql.ErrNoRows) {
			return 0, errDelta
		}
		if errors.Is(errDelta, sql.ErrNoRows) {
			return 0, nil
		}
	}

	if err := d.sched.Acquire(ctx, P2IncrementalApply); err != nil {
		return 0, err
	}
	defer d.sched.Release()

	tx, err := d.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	// 1. Read pending dirty log rows.
	rows, err := tx.QueryContext(ctx, `SELECT seq, tx_group_id, table_name, sync_key_text, op_kind FROM cluster_dirty_log ORDER BY seq ASC LIMIT 1000`)
	if err != nil {
		return 0, err
	}
	var dirty []dirtyRow
	var maxDirtySeq int64
	for rows.Next() {
		var r dirtyRow
		var opInt int
		if err := rows.Scan(&r.seq, &r.txGroupID, &r.table, &r.syncKey, &opInt); err != nil {
			rows.Close()
			return 0, err
		}
		r.op = wire.OpKind(opInt)
		dirty = append(dirty, r)
		if r.seq > maxDirtySeq {
			maxDirtySeq = r.seq
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}

	// 2. Read pending dirty deltas.
	dRows, err := tx.QueryContext(ctx, `SELECT seq, table_name, sync_key_text, col_name, delta_int, delta_real FROM cluster_dirty_deltas ORDER BY seq ASC LIMIT 4000`)
	if err != nil {
		return 0, err
	}
	var deltas []dirtyDelta
	var maxDeltaSeq int64
	for dRows.Next() {
		var dd dirtyDelta
		if err := dRows.Scan(&dd.seq, &dd.table, &dd.syncKey, &dd.colName, &dd.deltaInt, &dd.deltaReal); err != nil {
			dRows.Close()
			return 0, err
		}
		deltas = append(deltas, dd)
		if dd.seq > maxDeltaSeq {
			maxDeltaSeq = dd.seq
		}
	}
	dRows.Close()
	if err := dRows.Err(); err != nil {
		return 0, err
	}

	if len(dirty) == 0 && len(deltas) == 0 {
		return 0, nil
	}

	// Aggregate deltas by (table, syncKey, colName).
	type deltaAggKey struct {
		table   string
		syncKey string
	}
	type colDelta struct {
		intSum  int64
		realSum float64
		isReal  bool
	}
	deltaMap := make(map[deltaAggKey]map[string]*colDelta)
	for _, dd := range deltas {
		k := deltaAggKey{table: dd.table, syncKey: dd.syncKey}
		cols := deltaMap[k]
		if cols == nil {
			cols = make(map[string]*colDelta)
			deltaMap[k] = cols
		}
		agg := cols[dd.colName]
		if agg == nil {
			agg = &colDelta{}
			cols[dd.colName] = agg
		}
		agg.intSum += dd.deltaInt
		agg.realSum += dd.deltaReal
		if dd.deltaReal != 0 {
			agg.isReal = true
		}
	}

	// Coalesce repeated LWW keys within this promotion batch while preserving order of last touch.
	type keyRef struct {
		table   string
		syncKey string
	}
	lastLWWIdx := make(map[keyRef]int)
	for i, r := range dirty {
		meta := d.metas[r.table]
		if meta != nil && (meta.Policy.Mode == SyncLWW || meta.Policy.Mode == SyncDelta) {
			lastLWWIdx[keyRef{table: r.table, syncKey: r.syncKey}] = i
		}
	}

	batchTxGroup := d.txGroupSeq.Add(1)
	nowMs := d.clock.NowMilli()
	promoted := 0
	var lastHLC wire.HLC
	consumedDeltas := make(map[deltaAggKey]bool, len(deltaMap))

	buildAndRecordDelta := func(meta *TableMeta, table, syncKey string, txGrp int64, hlc wire.HLC, opUID [16]byte, agg map[string]*colDelta) (frameBlob []byte, rowHash []byte, ok bool, err error) {
		liveCols, found, err := d.readRowTx(ctx, tx, meta, syncKey)
		if err != nil {
			return nil, nil, false, err
		}
		if !found {
			return nil, nil, false, nil
		}
		outCols := make([]wire.ColumnValue, 0, len(liveCols))
		for _, c := range liveCols {
			if meta.DeltaColSet[c.Name] {
				if cd := agg[c.Name]; cd != nil {
					if cd.isReal || isRealSQLType(meta.ColumnSet[c.Name].Type) {
						outCols = append(outCols, wire.ColumnValue{Name: c.Name, Tag: wire.TagFloat64, Float64: cd.realSum})
					} else {
						outCols = append(outCols, wire.ColumnValue{Name: c.Name, Tag: wire.TagInt64, Int64: cd.intSum})
					}
				} else {
					if isRealSQLType(meta.ColumnSet[c.Name].Type) {
						outCols = append(outCols, wire.ColumnValue{Name: c.Name, Tag: wire.TagFloat64, Float64: 0})
					} else {
						outCols = append(outCols, wire.ColumnValue{Name: c.Name, Tag: wire.TagInt64, Int64: 0})
					}
				}
			} else {
				outCols = append(outCols, c)
			}
		}
		fr := wire.RowFrame{
			DBID:      d.dbID,
			Plane:     string(meta.Policy.Plane),
			ShardID:   d.shardID,
			Table:     table,
			SyncKey:   syncKey,
			Op:        wire.OpDelta,
			OpUID:     opUID,
			TxGroupID: txGrp,
			HLC:       hlc,
			Columns:   outCols,
		}
		rh := fr.RowHash()
		fb, err := wire.EncodeFrame(&fr)
		if err != nil {
			return nil, nil, false, err
		}
		_, _ = tx.ExecContext(ctx, `INSERT OR IGNORE INTO cluster_applied_op_uids (op_uid, applied_at_ms) VALUES (?, ?)`, opUID[:], nowMs)
		return fb, rh[:], true, nil
	}

	for i, r := range dirty {
		meta := d.metas[r.table]
		if meta == nil || meta.Policy.Mode == SyncLocalOnly {
			continue
		}
		if (meta.Policy.Mode == SyncLWW || meta.Policy.Mode == SyncDelta) && lastLWWIdx[keyRef{table: r.table, syncKey: r.syncKey}] != i {
			continue // superseded by a later touch in the same batch
		}

		txGrp := r.txGroupID
		if txGrp == 0 {
			txGrp = batchTxGroup
		}
		hlc := d.hlc.Next()
		lastHLC = hlc
		opUID := newOpUID()

		var frameBlob []byte
		var rowHash []byte

		switch meta.Policy.Mode {
		case SyncLWW:
			// Update row clock (and tombstone flag on DELETE).
			deletedFlag := 0
			deletedAt := int64(0)
			if r.op == wire.OpDelete {
				deletedFlag = 1
				deletedAt = nowMs
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO cluster_row_clocks (table_name, sync_key_text, hlc_wall_ms, hlc_logical, source_node_id, deleted, deleted_at_ms)
				VALUES (?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT(table_name, sync_key_text) DO UPDATE SET
					hlc_wall_ms = excluded.hlc_wall_ms,
					hlc_logical = excluded.hlc_logical,
					source_node_id = excluded.source_node_id,
					deleted = excluded.deleted,
					deleted_at_ms = excluded.deleted_at_ms
			`, r.table, r.syncKey, hlc.WallMs, hlc.Logical, hlc.NodeID, deletedFlag, deletedAt); err != nil {
				return 0, err
			}
			// LWW leaves frame_blob NULL so cluster_change_log stays tiny; ReadPullBatch reads live row.

		case SyncAppendOnly:
			cols, found, err := d.readRowTx(ctx, tx, meta, r.syncKey)
			if err != nil {
				return 0, err
			}
			if !found {
				continue
			}
			cols, err = d.offloadLargeColumns(cols)
			if err != nil {
				return 0, err
			}
			fr := wire.RowFrame{
				DBID:      d.dbID,
				Plane:     string(meta.Policy.Plane),
				ShardID:   d.shardID,
				Table:     r.table,
				SyncKey:   r.syncKey,
				Op:        wire.OpUpsert,
				OpUID:     opUID,
				TxGroupID: txGrp,
				HLC:       hlc,
				Columns:   cols,
			}
			rh := fr.RowHash()
			rowHash = rh[:]
			frameBlob, err = wire.EncodeFrame(&fr)
			if err != nil {
				return 0, err
			}
			_, _ = tx.ExecContext(ctx, `INSERT OR IGNORE INTO cluster_applied_op_uids (op_uid, applied_at_ms) VALUES (?, ?)`, opUID[:], nowMs)

		case SyncDelta:
			dk := deltaAggKey{table: r.table, syncKey: r.syncKey}
			consumedDeltas[dk] = true
			if r.op == wire.OpDelete {
				if _, err := tx.ExecContext(ctx, `
					INSERT INTO cluster_row_clocks (table_name, sync_key_text, hlc_wall_ms, hlc_logical, source_node_id, deleted, deleted_at_ms)
					VALUES (?, ?, ?, ?, ?, 1, ?)
					ON CONFLICT(table_name, sync_key_text) DO UPDATE SET
						hlc_wall_ms = excluded.hlc_wall_ms, hlc_logical = excluded.hlc_logical,
						source_node_id = excluded.source_node_id, deleted = 1, deleted_at_ms = excluded.deleted_at_ms
				`, r.table, r.syncKey, hlc.WallMs, hlc.Logical, hlc.NodeID, nowMs); err != nil {
					return 0, err
				}
			} else {
				var ok bool
				frameBlob, rowHash, ok, err = buildAndRecordDelta(meta, r.table, r.syncKey, txGrp, hlc, opUID, deltaMap[dk])
				if err != nil {
					return 0, err
				}
				if !ok {
					continue
				}
			}
		}

		if _, err := tx.ExecContext(ctx, `
			INSERT INTO cluster_change_log (
				plane, shard_id, table_name, sync_key_text, op_kind, op_uid, tx_group_id,
				hlc_wall_ms, hlc_logical, source_node_id, row_hash, frame_blob, created_at_ms
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, string(meta.Policy.Plane), d.shardID, r.table, r.syncKey, int(r.op), opUID[:], txGrp,
			hlc.WallMs, hlc.Logical, hlc.NodeID, rowHash, frameBlob, nowMs); err != nil {
			return 0, err
		}
		promoted++
	}

	// Emit any remaining deltaMap keys that were read from cluster_dirty_deltas beyond
	// cluster_dirty_log's LIMIT 1000 or left over from a >4000 delta burst, so deleting
	// cluster_dirty_deltas WHERE seq <= maxDeltaSeq is guaranteed 100% lossless!
	if len(deltaMap) > len(consumedDeltas) {
		extraKeys := make([]deltaAggKey, 0, len(deltaMap)-len(consumedDeltas))
		for dk := range deltaMap {
			if !consumedDeltas[dk] {
				extraKeys = append(extraKeys, dk)
			}
		}
		sort.Slice(extraKeys, func(i, j int) bool {
			if extraKeys[i].table != extraKeys[j].table {
				return extraKeys[i].table < extraKeys[j].table
			}
			return extraKeys[i].syncKey < extraKeys[j].syncKey
		})
		for _, dk := range extraKeys {
			meta := d.metas[dk.table]
			if meta == nil || meta.Policy.Mode != SyncDelta {
				continue
			}
			hlc := d.hlc.Next()
			lastHLC = hlc
			opUID := newOpUID()
			frameBlob, rowHash, ok, err := buildAndRecordDelta(meta, dk.table, dk.syncKey, batchTxGroup, hlc, opUID, deltaMap[dk])
			if err != nil {
				return 0, err
			}
			if !ok {
				continue
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO cluster_change_log (
					plane, shard_id, table_name, sync_key_text, op_kind, op_uid, tx_group_id,
					hlc_wall_ms, hlc_logical, source_node_id, row_hash, frame_blob, created_at_ms
				) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			`, string(meta.Policy.Plane), d.shardID, dk.table, dk.syncKey, int(wire.OpDelta), opUID[:], batchTxGroup,
				hlc.WallMs, hlc.Logical, hlc.NodeID, rowHash, frameBlob, nowMs); err != nil {
				return 0, err
			}
			promoted++
		}
	}

	if maxDirtySeq > 0 {
		if _, err := tx.ExecContext(ctx, `DELETE FROM cluster_dirty_log WHERE seq <= ?`, maxDirtySeq); err != nil {
			return 0, err
		}
	}
	if maxDeltaSeq > 0 {
		if _, err := tx.ExecContext(ctx, `DELETE FROM cluster_dirty_deltas WHERE seq <= ?`, maxDeltaSeq); err != nil {
			return 0, err
		}
	}
	if !lastHLC.IsZero() {
		_, _ = tx.ExecContext(ctx, `INSERT INTO cluster_local_meta (key, int_val, text_val) VALUES (?, ?, '') ON CONFLICT(key) DO UPDATE SET int_val = MAX(cluster_local_meta.int_val, excluded.int_val)`, metaKeyLastHLCWall, lastHLC.WallMs)
		_, _ = tx.ExecContext(ctx, `INSERT INTO cluster_local_meta (key, int_val, text_val) VALUES (?, ?, '') ON CONFLICT(key) DO UPDATE SET int_val = excluded.int_val`, metaKeyLastHLCLogical, int64(lastHLC.Logical))
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return promoted, nil
}

// ReadPullBatch reads up to limit change-log entries after afterSeq for the given plane/shard,
// hydrating live rows for LWW pointers, coalescing duplicate LWW keys within the page (keeping
// the highest seq), and never splitting a tx_group_id mid-batch.
func (d *Domain) ReadPullBatch(ctx context.Context, plane Plane, shardID string, afterSeq int64, limit int) (*wire.BatchWireFrame, error) {
	if limit <= 0 {
		limit = 500
	}
	if shardID == "" {
		shardID = d.shardID
	}

	var minSeq, maxSeq sql.NullInt64
	if err := d.readDB.QueryRowContext(ctx, `SELECT MIN(seq), MAX(seq) FROM cluster_change_log WHERE plane = ? AND shard_id = ?`, string(plane), shardID).Scan(&minSeq, &maxSeq); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}

	type logEntry struct {
		seq       int64
		table     string
		syncKey   string
		op        wire.OpKind
		opUID     [16]byte
		txGroupID int64
		hlc       wire.HLC
		frameBlob []byte
	}
	type lwwKey struct{ table, syncKey string }

	curAfter := afterSeq
	var frames []wire.RowFrame
	var hasMore bool

	for pageGuard := 0; pageGuard < 32; pageGuard++ {
		// Query limit+1 to detect HasMore and avoid slicing a tx_group_id.
		rows, err := d.readDB.QueryContext(ctx, `
			SELECT seq, table_name, sync_key_text, op_kind, op_uid, tx_group_id, hlc_wall_ms, hlc_logical, source_node_id, frame_blob
			FROM cluster_change_log
			WHERE plane = ? AND shard_id = ? AND seq > ?
			ORDER BY seq ASC
			LIMIT ?
		`, string(plane), shardID, curAfter, limit+1)
		if err != nil {
			return nil, err
		}

		var entries []logEntry
		for rows.Next() {
			var e logEntry
			var opInt int
			var uidBytes []byte
			if err := rows.Scan(&e.seq, &e.table, &e.syncKey, &opInt, &uidBytes, &e.txGroupID, &e.hlc.WallMs, &e.hlc.Logical, &e.hlc.NodeID, &e.frameBlob); err != nil {
				rows.Close()
				return nil, err
			}
			e.op = wire.OpKind(opInt)
			copy(e.opUID[:], uidBytes)
			entries = append(entries, e)
		}
		rowsErr := rows.Err()
		rows.Close()
		if rowsErr != nil {
			return nil, rowsErr
		}

		hasMore = false
		if len(entries) > limit {
			hasMore = true
			// Never split a tx_group_id across batches: if the boundary entry shares a tx_group_id
			// with entries[limit], trim back to previous tx boundary, or if a single tx_group_id
			// exceeds limit, fetch the remaining contiguous entries of that tx_group_id.
			cut := limit
			boundaryTx := entries[cut-1].txGroupID
			if boundaryTx != 0 && entries[cut].txGroupID == boundaryTx {
				trimmed := cut - 1
				for trimmed > 0 && entries[trimmed-1].txGroupID == boundaryTx {
					trimmed--
				}
				if trimmed > 0 {
					cut = trimmed
					entries = entries[:cut]
				} else {
					// Single tx_group_id larger than limit: extend to include the full tx (bounded).
					const maxTxGroupExtend = 10000
					lastLoadedSeq := entries[len(entries)-1].seq
					extRows, extErr := d.readDB.QueryContext(ctx, `
						SELECT seq, table_name, sync_key_text, op_kind, op_uid, tx_group_id, hlc_wall_ms, hlc_logical, source_node_id, frame_blob
						FROM cluster_change_log
						WHERE plane = ? AND shard_id = ? AND seq > ? AND tx_group_id = ?
						ORDER BY seq ASC
						LIMIT ?
					`, string(plane), shardID, lastLoadedSeq, boundaryTx, maxTxGroupExtend)
					if extErr != nil {
						return nil, extErr
					}
					for extRows.Next() {
						var e logEntry
						var opInt int
						var uidBytes []byte
						if err := extRows.Scan(&e.seq, &e.table, &e.syncKey, &opInt, &uidBytes, &e.txGroupID, &e.hlc.WallMs, &e.hlc.Logical, &e.hlc.NodeID, &e.frameBlob); err != nil {
							extRows.Close()
							return nil, err
						}
						e.op = wire.OpKind(opInt)
						copy(e.opUID[:], uidBytes)
						entries = append(entries, e)
					}
					extRowsErr := extRows.Err()
					extRows.Close()
					if extRowsErr != nil {
						return nil, extRowsErr
					}
					// Recompute hasMore accurately after extending past the initial limit+1 window.
					var nextSeq int64
					nextErr := d.readDB.QueryRowContext(ctx, `
						SELECT seq FROM cluster_change_log
						WHERE plane = ? AND shard_id = ? AND seq > ?
						ORDER BY seq ASC LIMIT 1
					`, string(plane), shardID, entries[len(entries)-1].seq).Scan(&nextSeq)
					hasMore = (nextErr == nil)
				}
			} else {
				entries = entries[:cut]
			}
		}
		if len(entries) == 0 {
			break
		}

		// Coalesce duplicate LWW keys within the page while always keeping the last entry (highest seq).
		lastIdx := make(map[lwwKey]int, len(entries))
		for i, e := range entries {
			meta := d.metas[e.table]
			if meta != nil && meta.Policy.Mode == SyncLWW {
				lastIdx[lwwKey{e.table, e.syncKey}] = i
			}
		}

		frames = make([]wire.RowFrame, 0, len(entries))
		for i, e := range entries {
			meta := d.metas[e.table]
			if meta == nil || meta.Policy.Mode == SyncLocalOnly {
				continue
			}
			if meta.Policy.Mode == SyncLWW && lastIdx[lwwKey{e.table, e.syncKey}] != i {
				continue
			}
			if len(e.frameBlob) > 0 {
				fr, err := wire.DecodeFrame(e.frameBlob)
				if err != nil {
					return nil, fmt.Errorf("decode change_log seq=%d: %w", e.seq, err)
				}
				fr.LocalSeq = e.seq
				frames = append(frames, *fr)
				continue
			}

			// LWW pointer row: hydrate live columns from business table (or emit Tombstone if deleted/filtered out),
			// pairing the hydrated row with its current cluster_row_clocks HLC so newer updates or remote-applied
			// versions are never mislabeled with an older change_log HLC.
			fr := wire.RowFrame{
				DBID:      d.dbID,
				Plane:     string(plane),
				ShardID:   shardID,
				Table:     e.table,
				SyncKey:   e.syncKey,
				Op:        e.op,
				OpUID:     e.opUID,
				TxGroupID: e.txGroupID,
				HLC:       e.hlc,
				LocalSeq:  e.seq,
			}
			var liveClock wire.HLC
			var liveDeleted int
			hasLiveClock := false
			if meta.Policy.Mode == SyncLWW {
				scanErr := d.readDB.QueryRowContext(ctx, `
					SELECT hlc_wall_ms, hlc_logical, source_node_id, deleted
					FROM cluster_row_clocks WHERE table_name = ? AND sync_key_text = ?
				`, e.table, e.syncKey).Scan(&liveClock.WallMs, &liveClock.Logical, &liveClock.NodeID, &liveDeleted)
				if scanErr == nil {
					hasLiveClock = true
				} else if !errors.Is(scanErr, sql.ErrNoRows) {
					return nil, scanErr
				}
			}
			if e.op == wire.OpUpsert {
				cols, found, err := d.readRowDB(ctx, d.readDB, meta, e.syncKey)
				if err != nil {
					return nil, err
				}
				if !found {
					// Row was deleted or transitioned out of RowFilterSQL after this log entry; emit tombstone.
					fr.Op = wire.OpDelete
					if hasLiveClock && liveClock.Compare(fr.HLC) > 0 {
						fr.HLC = liveClock
					}
				} else {
					cols, err = d.offloadLargeColumns(cols)
					if err != nil {
						return nil, err
					}
					fr.Columns = cols
					if hasLiveClock && liveDeleted == 0 && liveClock.Compare(fr.HLC) > 0 {
						fr.HLC = liveClock
					}
				}
			} else if e.op == wire.OpDelete && hasLiveClock && liveDeleted == 1 && liveClock.Compare(fr.HLC) > 0 {
				fr.HLC = liveClock
			}
			frames = append(frames, fr)
		}

		// If every entry on this page was skipped (e.g. table retired to SyncLocalOnly)
		// and more entries exist, advance past this page so pull cursors never wedge.
		if len(frames) > 0 || !hasMore {
			break
		}
		lastScanned := entries[len(entries)-1].seq
		if lastScanned <= curAfter {
			break
		}
		curAfter = lastScanned
	}

	return &wire.BatchWireFrame{
		SourceNodeID:    d.nodeID,
		DBIncarnationID: d.incarnationID,
		MaxSeq:          maxSeq.Int64,
		MinSeq:          minSeq.Int64,
		HasMore:         hasMore,
		Frames:          frames,
	}, nil
}

// ApplyResult summarizes a remote batch Apply.
type ApplyResult struct {
	Applied     int
	Skipped     int
	DeferredFK  int
	Quarantined int
	DLQ         int
}

// ApplyBatch applies a remote BatchWireFrame in yielding micro-batches (never splitting a
// tx_group_id), hydrating offloaded BlobRefs outside SQLite locks, enforcing Causal Dirty-vs-Apply
// Guard, FK-DAG ordering, rolling-upgrade column intersection, and Poison-Pill DLQ isolation.
func (d *Domain) ApplyBatch(ctx context.Context, batch *wire.BatchWireFrame, prio WritePriority) (*ApplyResult, error) {
	res := &ApplyResult{}
	if batch == nil || len(batch.Frames) == 0 {
		return res, nil
	}

	// Promote pending local dirty writes (including dirty deltas) before applying a remote
	// batch so local mutations receive real HLC row clocks and cannot be clobbered by older
	// delayed remote frames; PromoteDirty has a zero-write-lock fast path when both queues are empty.
	if batch.SourceNodeID != d.nodeID {
		_, _ = d.PromoteDirty(ctx)
	}

	// Step 1: Hydrate any TagBlobRef columns OUTSIDE the SQLite write lock (zero network I/O under lock).
	hydrated := make([]wire.RowFrame, len(batch.Frames))
	for i := range batch.Frames {
		fr := batch.Frames[i]
		cols, err := d.hydrateBlobRefs(fr.Columns)
		if err != nil {
			return res, fmt.Errorf("hydrate blob refs table=%s key=%s: %w", fr.Table, fr.SyncKey, err)
		}
		fr.Columns = cols
		hydrated[i] = fr
	}

	// Step 2: Partition into micro-batches that NEVER split a tx_group_id.
	maxRows := d.sched.MaxMicroBatchRow
	if maxRows <= 0 {
		maxRows = 200
	}
	chunks := splitTxCoherentChunks(hydrated, maxRows)

	var allEvents []AppliedEvent
	defer func() {
		if len(allEvents) > 0 {
			d.emitHooks(allEvents)
		}
	}()
	for idx, chunk := range chunks {
		if idx > 0 && d.sched.HasHigherPriorityWaiter(prio) && d.sched.YieldDuration > 0 {
			timer := time.NewTimer(d.sched.YieldDuration)
			select {
			case <-ctx.Done():
				timer.Stop()
				return res, ctx.Err()
			case <-timer.C:
			}
		}

		chunkEvents, err := d.applyMicroBatch(ctx, chunk, prio, res)
		if err != nil {
			return res, err
		}
		allEvents = append(allEvents, chunkEvents...)
	}

	return res, nil
}

func splitTxCoherentChunks(frames []wire.RowFrame, maxRows int) [][]wire.RowFrame {
	var chunks [][]wire.RowFrame
	start := 0
	for start < len(frames) {
		end := start + maxRows
		if end >= len(frames) {
			chunks = append(chunks, frames[start:])
			break
		}
		// Keep all contiguous frames sharing the boundary tx_group_id together.
		boundaryTx := frames[end-1].TxGroupID
		if boundaryTx != 0 && frames[end].TxGroupID == boundaryTx {
			for end < len(frames) && frames[end].TxGroupID == boundaryTx {
				end++
			}
		}
		chunks = append(chunks, frames[start:end])
		start = end
	}
	return chunks
}

func (d *Domain) applyMicroBatch(ctx context.Context, frames []wire.RowFrame, prio WritePriority, res *ApplyResult) ([]AppliedEvent, error) {
	if err := d.sched.Acquire(ctx, prio); err != nil {
		return nil, err
	}
	defer d.sched.Release()

	// Sort frames by FK-DAG topological order (Upsert/Delta: parent -> child; Delete: child -> parent).
	sorted := make([]wire.RowFrame, len(frames))
	copy(sorted, frames)
	sort.SliceStable(sorted, func(i, j int) bool {
		a, b := sorted[i], sorted[j]
		aDel := a.Op == wire.OpDelete
		bDel := b.Op == wire.OpDelete
		if aDel != bDel {
			return !aDel // upserts/deltas before deletes
		}
		ra, rb := d.fkRank[a.Table], d.fkRank[b.Table]
		if aDel {
			return ra > rb // child delete before parent delete
		}
		return ra < rb // parent upsert before child upsert
	})

	tx, err := d.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	// Transactional loop suppression + deferred FK check (both auto-reverted on rollback/crash).
	if _, err := tx.ExecContext(ctx, `UPDATE cluster_apply_guard SET applying = 1 WHERE id = 1`); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `PRAGMA defer_foreign_keys = ON`); err != nil {
		return nil, err
	}

	nowMs := d.clock.NowMilli()
	var events []AppliedEvent
	var batchRes ApplyResult

	for i := range sorted {
		fr := &sorted[i]
		meta := d.metas[fr.Table]
		if meta == nil || meta.Policy.Mode == SyncLocalOnly {
			batchRes.Skipped++
			continue
		}

		// Observe remote HLC (ignoring runaway drift by clamping/rejecting into DLQ).
		if _, err := d.hlc.Observe(fr.HLC); err != nil {
			d.recordDLQ(ctx, tx, fr, err.Error(), nowMs)
			batchRes.DLQ++
			continue
		}

		applied, deferFK, err := d.applyOneFrameTx(ctx, tx, meta, fr, nowMs, &batchRes)
		if err != nil {
			return nil, err
		}
		if deferFK {
			batchRes.DeferredFK++
			continue
		}
		if applied {
			batchRes.Applied++
			events = append(events, AppliedEvent{
				DBID:    d.dbID,
				Table:   fr.Table,
				SyncKey: fr.SyncKey,
				Op:      fr.Op,
				HLC:     fr.HLC,
			})
		} else {
			batchRes.Skipped++
		}
	}

	// Persist observed HLC watermark in the same transaction (zero extra fsyncs) so a
	// restart immediately after applying a remote batch never regresses local HLC.
	if curHLC := d.hlc.Current(); !curHLC.IsZero() {
		_, _ = tx.ExecContext(ctx, `INSERT INTO cluster_local_meta (key, int_val, text_val) VALUES (?, ?, '') ON CONFLICT(key) DO UPDATE SET int_val = MAX(cluster_local_meta.int_val, excluded.int_val)`, metaKeyLastHLCWall, curHLC.WallMs)
		_, _ = tx.ExecContext(ctx, `INSERT INTO cluster_local_meta (key, int_val, text_val) VALUES (?, ?, '') ON CONFLICT(key) DO UPDATE SET int_val = excluded.int_val`, metaKeyLastHLCLogical, int64(curHLC.Logical))
	}

	// Restore applying guard to 0 before commit.
	if _, err := tx.ExecContext(ctx, `UPDATE cluster_apply_guard SET applying = 0 WHERE id = 1`); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		// If deferred FK check failed at commit time on a cross-batch orphan, retry row-by-row
		// so only the orphan row enters cluster_pending_fk_queue and valid rows still commit!
		if isForeignKeyErr(err) {
			return d.applyRowByRowFallback(ctx, sorted, res)
		}
		return nil, err
	}
	res.Applied += batchRes.Applied
	res.Skipped += batchRes.Skipped
	res.DeferredFK += batchRes.DeferredFK
	res.Quarantined += batchRes.Quarantined
	res.DLQ += batchRes.DLQ
	return events, nil
}

func (d *Domain) applyRowByRowFallback(ctx context.Context, sorted []wire.RowFrame, res *ApplyResult) ([]AppliedEvent, error) {
	var events []AppliedEvent
	nowMs := d.clock.NowMilli()
	for i := range sorted {
		fr := &sorted[i]
		meta := d.metas[fr.Table]
		if meta == nil || meta.Policy.Mode == SyncLocalOnly {
			res.Skipped++
			continue
		}
		tx, err := d.writeDB.BeginTx(ctx, nil)
		if err != nil {
			return events, err
		}
		if _, err := d.hlc.Observe(fr.HLC); err != nil {
			d.recordDLQ(ctx, tx, fr, err.Error(), nowMs)
			if commitErr := tx.Commit(); commitErr != nil {
				_ = tx.Rollback()
				return events, commitErr
			}
			res.DLQ++
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE cluster_apply_guard SET applying = 1 WHERE id = 1`); err != nil {
			_ = tx.Rollback()
			return events, err
		}
		var rowRes ApplyResult
		applied, deferFK, err := d.applyOneFrameTx(ctx, tx, meta, fr, nowMs, &rowRes)
		if err != nil {
			_ = tx.Rollback()
			return events, err
		}
		if curHLC := d.hlc.Current(); !curHLC.IsZero() {
			_, _ = tx.ExecContext(ctx, `INSERT INTO cluster_local_meta (key, int_val, text_val) VALUES (?, ?, '') ON CONFLICT(key) DO UPDATE SET int_val = MAX(cluster_local_meta.int_val, excluded.int_val)`, metaKeyLastHLCWall, curHLC.WallMs)
			_, _ = tx.ExecContext(ctx, `INSERT INTO cluster_local_meta (key, int_val, text_val) VALUES (?, ?, '') ON CONFLICT(key) DO UPDATE SET int_val = excluded.int_val`, metaKeyLastHLCLogical, int64(curHLC.Logical))
		}
		if _, err := tx.ExecContext(ctx, `UPDATE cluster_apply_guard SET applying = 0 WHERE id = 1`); err != nil {
			_ = tx.Rollback()
			return events, err
		}
		if commitErr := tx.Commit(); commitErr != nil {
			_ = tx.Rollback()
			if isForeignKeyErr(commitErr) {
				_ = d.enqueuePendingFK(ctx, fr, commitErr.Error(), nowMs)
				res.DeferredFK++
				continue
			}
			return events, commitErr
		}
		res.Quarantined += rowRes.Quarantined
		res.DLQ += rowRes.DLQ
		if deferFK {
			res.DeferredFK++
		} else if applied {
			res.Applied++
			events = append(events, AppliedEvent{DBID: d.dbID, Table: fr.Table, SyncKey: fr.SyncKey, Op: fr.Op, HLC: fr.HLC})
		} else if rowRes.Quarantined == 0 && rowRes.DLQ == 0 {
			res.Skipped++
		}
	}
	return events, nil
}

func (d *Domain) applyOneFrameTx(ctx context.Context, tx *sql.Tx, meta *TableMeta, fr *wire.RowFrame, nowMs int64, res *ApplyResult) (applied bool, deferredFK bool, err error) {
	switch meta.Policy.Mode {
	case SyncAppendOnly:
		// Idempotent via op_uid AND SyncKey.
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT 1 FROM cluster_applied_op_uids WHERE op_uid = ?`, fr.OpUID[:]).Scan(&exists); err == nil {
			return false, false, nil
		} else if !errors.Is(err, sql.ErrNoRows) {
			return false, false, err
		}
		if err := d.execUpsertFrame(ctx, tx, meta, fr, true); err != nil {
			return d.handleApplyError(ctx, tx, fr, err, nowMs, res)
		}
		_, _ = tx.ExecContext(ctx, `INSERT OR IGNORE INTO cluster_applied_op_uids (op_uid, applied_at_ms) VALUES (?, ?)`, fr.OpUID[:], nowMs)
		return true, false, nil

	case SyncDelta:
		var curWall int64
		var curLogic int32
		var curNode string
		var hasClock bool
		scanErr := tx.QueryRowContext(ctx, `
			SELECT hlc_wall_ms, hlc_logical, source_node_id
			FROM cluster_row_clocks WHERE table_name = ? AND sync_key_text = ?
		`, fr.Table, fr.SyncKey).Scan(&curWall, &curLogic, &curNode)
		if scanErr == nil {
			hasClock = true
		} else if !errors.Is(scanErr, sql.ErrNoRows) {
			return false, false, scanErr
		}
		localHLC := wire.HLC{WallMs: curWall, Logical: curLogic, NodeID: curNode}
		if fr.Op == wire.OpDelete {
			if hasClock && fr.HLC.Compare(localHLC) <= 0 {
				return false, false, nil // stale delete cannot wipe a newer delta/re-creation
			}
			return d.applyLWWDeleteTx(ctx, tx, meta, fr, nowMs, res)
		}
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT 1 FROM cluster_applied_op_uids WHERE op_uid = ?`, fr.OpUID[:]).Scan(&exists); err == nil {
			return false, false, nil
		} else if !errors.Is(err, sql.ErrNoRows) {
			return false, false, err
		}
		if err := d.execDeltaFrame(ctx, tx, meta, fr); err != nil {
			return d.handleApplyError(ctx, tx, fr, err, nowMs, res)
		}
		_, _ = tx.ExecContext(ctx, `INSERT OR IGNORE INTO cluster_applied_op_uids (op_uid, applied_at_ms) VALUES (?, ?)`, fr.OpUID[:], nowMs)
		if !hasClock || fr.HLC.Compare(localHLC) > 0 {
			_, _ = tx.ExecContext(ctx, `
				INSERT INTO cluster_row_clocks (table_name, sync_key_text, hlc_wall_ms, hlc_logical, source_node_id, deleted, deleted_at_ms)
				VALUES (?, ?, ?, ?, ?, 0, 0)
				ON CONFLICT(table_name, sync_key_text) DO UPDATE SET
					hlc_wall_ms = excluded.hlc_wall_ms,
					hlc_logical = excluded.hlc_logical,
					source_node_id = excluded.source_node_id,
					deleted = 0,
					deleted_at_ms = 0
			`, fr.Table, fr.SyncKey, fr.HLC.WallMs, fr.HLC.Logical, fr.HLC.NodeID)
		}
		d.resetFailCount(fr.Table, fr.SyncKey)
		return true, false, nil

	case SyncLWW:
		// Check local HLC row clock.
		var curWall int64
		var curLogic int32
		var curNode string
		var hasClock bool
		scanErr := tx.QueryRowContext(ctx, `
			SELECT hlc_wall_ms, hlc_logical, source_node_id
			FROM cluster_row_clocks WHERE table_name = ? AND sync_key_text = ?
		`, fr.Table, fr.SyncKey).Scan(&curWall, &curLogic, &curNode)
		if scanErr == nil {
			hasClock = true
		} else if !errors.Is(scanErr, sql.ErrNoRows) {
			return false, false, scanErr
		}
		if hasClock {
			localHLC := wire.HLC{WallMs: curWall, Logical: curLogic, NodeID: curNode}
			if fr.HLC.Compare(localHLC) <= 0 {
				return false, false, nil // stale or duplicate
			}
		}

		// Causal Dirty-vs-Apply Guard: if an unpromoted local dirty row arrived in the
		// narrow race window between PromoteDirty and this tx, only overwrite and remove
		// it when the remote frame's HLC beats our current wall clock; otherwise leave
		// the newer local dirty write intact for promotion.
		if fr.HLC.NodeID != d.nodeID {
			var hasDirty int
			scanErr := tx.QueryRowContext(ctx, `SELECT 1 FROM cluster_dirty_log WHERE table_name = ? AND sync_key_text = ? LIMIT 1`, fr.Table, fr.SyncKey).Scan(&hasDirty)
			if scanErr == nil {
				localNow := wire.HLC{WallMs: nowMs, Logical: 0, NodeID: d.nodeID}
				if fr.HLC.Compare(localNow) <= 0 {
					return false, false, nil
				}
				_, _ = tx.ExecContext(ctx, `DELETE FROM cluster_dirty_log WHERE table_name = ? AND sync_key_text = ?`, fr.Table, fr.SyncKey)
			} else if !errors.Is(scanErr, sql.ErrNoRows) {
				return false, false, scanErr
			}
		} else {
			_, _ = tx.ExecContext(ctx, `DELETE FROM cluster_dirty_log WHERE table_name = ? AND sync_key_text = ?`, fr.Table, fr.SyncKey)
		}

		if fr.Op == wire.OpDelete {
			return d.applyLWWDeleteTx(ctx, tx, meta, fr, nowMs, res)
		}
		if err := d.execUpsertFrame(ctx, tx, meta, fr, false); err != nil {
			return d.handleApplyError(ctx, tx, fr, err, nowMs, res)
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO cluster_row_clocks (table_name, sync_key_text, hlc_wall_ms, hlc_logical, source_node_id, deleted, deleted_at_ms)
			VALUES (?, ?, ?, ?, ?, 0, 0)
			ON CONFLICT(table_name, sync_key_text) DO UPDATE SET
				hlc_wall_ms = excluded.hlc_wall_ms,
				hlc_logical = excluded.hlc_logical,
				source_node_id = excluded.source_node_id,
				deleted = 0,
				deleted_at_ms = 0
		`, fr.Table, fr.SyncKey, fr.HLC.WallMs, fr.HLC.Logical, fr.HLC.NodeID); err != nil {
			return false, false, err
		}
		d.resetFailCount(fr.Table, fr.SyncKey)
		return true, false, nil
	}
	return false, false, nil
}

func (d *Domain) applyLWWDeleteTx(ctx context.Context, tx *sql.Tx, meta *TableMeta, fr *wire.RowFrame, nowMs int64, res *ApplyResult) (bool, bool, error) {
	keyVals, err := wire.DecodeSyncKey(fr.SyncKey)
	if err != nil || len(keyVals) != len(meta.SyncKeyCols) {
		d.recordDLQ(ctx, tx, fr, fmt.Sprintf("invalid sync key %q", fr.SyncKey), nowMs)
		res.DLQ++
		return false, false, nil
	}
	conds, args := buildSyncKeyWhere(meta.SyncKeyCols, keyVals)
	q := fmt.Sprintf(`DELETE FROM "%s" WHERE %s`, strings.ReplaceAll(meta.Policy.Table, `"`, `""`), strings.Join(conds, " AND "))
	if _, err := tx.ExecContext(ctx, q, args...); err != nil {
		return d.handleApplyError(ctx, tx, fr, err, nowMs, res)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO cluster_row_clocks (table_name, sync_key_text, hlc_wall_ms, hlc_logical, source_node_id, deleted, deleted_at_ms)
		VALUES (?, ?, ?, ?, ?, 1, ?)
		ON CONFLICT(table_name, sync_key_text) DO UPDATE SET
			hlc_wall_ms = excluded.hlc_wall_ms,
			hlc_logical = excluded.hlc_logical,
			source_node_id = excluded.source_node_id,
			deleted = 1,
			deleted_at_ms = excluded.deleted_at_ms
	`, fr.Table, fr.SyncKey, fr.HLC.WallMs, fr.HLC.Logical, fr.HLC.NodeID, nowMs); err != nil {
		return false, false, err
	}
	d.resetFailCount(fr.Table, fr.SyncKey)
	return true, false, nil
}

// execUpsertFrame applies a RowFrame with rolling-upgrade column intersection:
// unknown future columns are skipped; existing local columns omitted by an older peer are preserved!
func (d *Domain) execUpsertFrame(ctx context.Context, tx *sql.Tx, meta *TableMeta, fr *wire.RowFrame, insertIgnore bool) error {
	var cols []string
	var placeholders []string
	var updates []string
	var args []any

	keySet := make(map[string]bool, len(meta.SyncKeyCols))
	for _, k := range meta.SyncKeyCols {
		keySet[k] = true
	}

	for _, cv := range fr.Columns {
		if _, exists := meta.ColumnSet[cv.Name]; !exists {
			continue // forward compatibility: skip unknown future column
		}
		if meta.SkipColSet[cv.Name] {
			continue // skip local physical AUTOINCREMENT column
		}
		ec := `"` + strings.ReplaceAll(cv.Name, `"`, `""`) + `"`
		cols = append(cols, ec)
		placeholders = append(placeholders, "?")
		args = append(args, cv.ToSQLArg())
		if !keySet[cv.Name] {
			updates = append(updates, fmt.Sprintf(`%s = excluded.%s`, ec, ec))
		}
	}
	if len(cols) == 0 {
		return nil
	}

	tbl := `"` + strings.ReplaceAll(meta.Policy.Table, `"`, `""`) + `"`
	conflictCols := make([]string, len(meta.SyncKeyCols))
	for i, k := range meta.SyncKeyCols {
		conflictCols[i] = `"` + strings.ReplaceAll(k, `"`, `""`) + `"`
	}

	var stmt string
	if insertIgnore || len(updates) == 0 {
		stmt = fmt.Sprintf(`INSERT INTO %s (%s) VALUES (%s) ON CONFLICT(%s) DO NOTHING`,
			tbl, strings.Join(cols, ", "), strings.Join(placeholders, ", "), strings.Join(conflictCols, ", "))
	} else {
		stmt = fmt.Sprintf(`INSERT INTO %s (%s) VALUES (%s) ON CONFLICT(%s) DO UPDATE SET %s`,
			tbl, strings.Join(cols, ", "), strings.Join(placeholders, ", "), strings.Join(conflictCols, ", "), strings.Join(updates, ", "))
	}
	_, err := tx.ExecContext(ctx, stmt, args...)
	return err
}

func (d *Domain) execDeltaFrame(ctx context.Context, tx *sql.Tx, meta *TableMeta, fr *wire.RowFrame) error {
	var cols []string
	var placeholders []string
	var updates []string
	var args []any

	keySet := make(map[string]bool, len(meta.SyncKeyCols))
	for _, k := range meta.SyncKeyCols {
		keySet[k] = true
	}

	tbl := `"` + strings.ReplaceAll(meta.Policy.Table, `"`, `""`) + `"`
	for _, cv := range fr.Columns {
		if _, exists := meta.ColumnSet[cv.Name]; !exists || meta.SkipColSet[cv.Name] {
			continue
		}
		ec := `"` + strings.ReplaceAll(cv.Name, `"`, `""`) + `"`
		cols = append(cols, ec)
		placeholders = append(placeholders, "?")
		args = append(args, cv.ToSQLArg())
		if keySet[cv.Name] {
			continue
		}
		if meta.DeltaColSet[cv.Name] {
			updates = append(updates, fmt.Sprintf(`%s = COALESCE(%s.%s, 0) + COALESCE(excluded.%s, 0)`, ec, tbl, ec, ec))
		} else {
			updates = append(updates, fmt.Sprintf(`%s = excluded.%s`, ec, ec))
		}
	}
	if len(cols) == 0 {
		return nil
	}
	conflictCols := make([]string, len(meta.SyncKeyCols))
	for i, k := range meta.SyncKeyCols {
		conflictCols[i] = `"` + strings.ReplaceAll(k, `"`, `""`) + `"`
	}
	var stmt string
	if len(updates) == 0 {
		stmt = fmt.Sprintf(`INSERT INTO %s (%s) VALUES (%s) ON CONFLICT(%s) DO NOTHING`,
			tbl, strings.Join(cols, ", "), strings.Join(placeholders, ", "), strings.Join(conflictCols, ", "))
	} else {
		stmt = fmt.Sprintf(`INSERT INTO %s (%s) VALUES (%s) ON CONFLICT(%s) DO UPDATE SET %s`,
			tbl, strings.Join(cols, ", "), strings.Join(placeholders, ", "), strings.Join(conflictCols, ", "), strings.Join(updates, ", "))
	}
	_, err := tx.ExecContext(ctx, stmt, args...)
	return err
}

func (d *Domain) handleApplyError(ctx context.Context, tx *sql.Tx, fr *wire.RowFrame, applyErr error, nowMs int64, res *ApplyResult) (bool, bool, error) {
	if isForeignKeyErr(applyErr) {
		d.recordPendingFKTx(ctx, tx, fr, applyErr.Error(), nowMs)
		return false, true, nil
	}
	if isUniqueConstraintErr(applyErr) {
		// Non-PK UNIQUE constraint collision (e.g. concurrent same-email user creation during split).
		// Deterministic quarantine: local row stays intact, conflicting loser is quarantined for audit.
		raw, _ := wire.EncodeFrame(fr)
		_, _ = tx.ExecContext(ctx, `
			INSERT INTO cluster_conflict_quarantine (
				table_name, sync_key_text, conflict_reason, winner_node_id, loser_node_id, loser_frame_blob, occurred_at_ms
			) VALUES (?, ?, ?, ?, ?, ?, ?)
		`, fr.Table, fr.SyncKey, applyErr.Error(), d.nodeID, fr.HLC.NodeID, raw, nowMs)
		res.Quarantined++
		return false, false, nil
	}
	// Poison-pill isolation: non-transient failures isolate into DLQ after PoisonMaxFailures.
	fails := d.bumpFailCount(fr.Table, fr.SyncKey)
	if fails >= d.poisonMaxFail {
		d.recordDLQ(ctx, tx, fr, applyErr.Error(), nowMs)
		d.resetFailCount(fr.Table, fr.SyncKey)
		res.DLQ++
		return false, false, nil
	}
	return false, false, applyErr
}

func (d *Domain) bumpFailCount(table, key string) int {
	d.failMu.Lock()
	defer d.failMu.Unlock()
	k := table + "\x00" + key
	d.failCounts[k]++
	return d.failCounts[k]
}

func (d *Domain) resetFailCount(table, key string) {
	d.failMu.Lock()
	delete(d.failCounts, table+"\x00"+key)
	d.failMu.Unlock()
}

func (d *Domain) recordDLQ(ctx context.Context, tx *sql.Tx, fr *wire.RowFrame, reason string, nowMs int64) {
	raw, _ := wire.EncodeFrame(fr)
	_, _ = tx.ExecContext(ctx, `
		INSERT INTO cluster_apply_dlq (table_name, sync_key_text, hlc_wall_ms, hlc_logical, source_node_id, reason, frame_blob, created_at_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, fr.Table, fr.SyncKey, fr.HLC.WallMs, fr.HLC.Logical, fr.HLC.NodeID, reason, raw, nowMs)
}

func (d *Domain) recordPendingFKTx(ctx context.Context, tx *sql.Tx, fr *wire.RowFrame, reason string, nowMs int64) {
	raw, _ := wire.EncodeFrame(fr)
	_, _ = tx.ExecContext(ctx, `DELETE FROM cluster_pending_fk_queue WHERE table_name = ? AND sync_key_text = ?`, fr.Table, fr.SyncKey)
	_, _ = tx.ExecContext(ctx, `
		INSERT INTO cluster_pending_fk_queue (table_name, sync_key_text, hlc_wall_ms, hlc_logical, source_node_id, frame_blob, retry_count, last_error, created_at_ms)
		VALUES (?, ?, ?, ?, ?, ?, 0, ?, ?)
	`, fr.Table, fr.SyncKey, fr.HLC.WallMs, fr.HLC.Logical, fr.HLC.NodeID, raw, reason, nowMs)
}

func (d *Domain) enqueuePendingFK(ctx context.Context, fr *wire.RowFrame, reason string, nowMs int64) error {
	raw, _ := wire.EncodeFrame(fr)
	_, _ = d.writeDB.ExecContext(ctx, `DELETE FROM cluster_pending_fk_queue WHERE table_name = ? AND sync_key_text = ?`, fr.Table, fr.SyncKey)
	_, err := d.writeDB.ExecContext(ctx, `
		INSERT INTO cluster_pending_fk_queue (table_name, sync_key_text, hlc_wall_ms, hlc_logical, source_node_id, frame_blob, retry_count, last_error, created_at_ms)
		VALUES (?, ?, ?, ?, ?, ?, 0, ?, ?)
	`, fr.Table, fr.SyncKey, fr.HLC.WallMs, fr.HLC.Logical, fr.HLC.NodeID, raw, reason, nowMs)
	return err
}

// ReplayPendingFK retries rows deferred due to cross-batch foreign-key arrival order.
// Deduplicates re-deferred entries so orphaned rows never cause exponential queue growth,
// and isolates permanently orphaned rows into cluster_apply_dlq after maxFKReplayRetries.
const maxFKReplayRetries = 50

func (d *Domain) ReplayPendingFK(ctx context.Context) (replayed int, remaining int, err error) {
	rows, err := d.readDB.QueryContext(ctx, `SELECT id, retry_count, frame_blob FROM cluster_pending_fk_queue ORDER BY id ASC LIMIT 200`)
	if err != nil {
		return 0, 0, err
	}
	type item struct {
		id         int64
		retryCount int
		blob       []byte
		frame      *wire.RowFrame
	}
	var items []item
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.id, &it.retryCount, &it.blob); err != nil {
			rows.Close()
			return 0, 0, err
		}
		items = append(items, it)
	}
	rowsErr := rows.Err()
	rows.Close()
	if rowsErr != nil {
		return 0, 0, rowsErr
	}
	if len(items) == 0 {
		return 0, 0, nil
	}

	// Decode up front and sort by FK topological rank (parents before children)
	// so multi-level deferred FK chains resolve cleanly in a single replay pass.
	valid := make([]item, 0, len(items))
	for _, it := range items {
		fr, decErr := wire.DecodeFrame(it.blob)
		if decErr != nil {
			_, _ = d.writeDB.ExecContext(ctx, `DELETE FROM cluster_pending_fk_queue WHERE id = ?`, it.id)
			continue
		}
		it.frame = fr
		valid = append(valid, it)
	}
	sort.SliceStable(valid, func(i, j int) bool {
		ri, rj := d.fkRank[valid[i].frame.Table], d.fkRank[valid[j].frame.Table]
		if ri != rj {
			return ri < rj
		}
		return valid[i].id < valid[j].id
	})

	nowMs := d.clock.NowMilli()
	for idx, it := range valid {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return replayed, remaining + (len(valid) - idx), ctxErr
		}
		fr := it.frame
		if it.retryCount >= maxFKReplayRetries {
			if err := d.movePendingFKToDLQ(ctx, it.id, fr, it.blob, "fk_orphan_max_retries_exceeded", nowMs); err != nil {
				return replayed, remaining + (len(valid) - idx), err
			}
			continue
		}
		res, appErr := d.ApplyBatch(ctx, &wire.BatchWireFrame{Frames: []wire.RowFrame{*fr}}, P2IncrementalApply)
		if appErr == nil && res.DeferredFK == 0 {
			_, _ = d.writeDB.ExecContext(ctx, `DELETE FROM cluster_pending_fk_queue WHERE id = ?`, it.id)
			replayed++
		} else if ctx.Err() != nil {
			return replayed, remaining + (len(valid) - idx), ctx.Err()
		} else {
			// ApplyBatch's enqueuePendingFK already replaced (table, sync_key) with a fresh row;
			// preserve the incremented retry_count on the surviving row and never leave duplicates.
			_, _ = d.writeDB.ExecContext(ctx, `
				UPDATE cluster_pending_fk_queue
				SET retry_count = ?
				WHERE table_name = ? AND sync_key_text = ?
			`, it.retryCount+1, fr.Table, fr.SyncKey)
			remaining++
		}
	}
	return replayed, remaining, nil
}

func (d *Domain) movePendingFKToDLQ(ctx context.Context, pendingID int64, fr *wire.RowFrame, rawBlob []byte, reason string, nowMs int64) error {
	if err := d.sched.Acquire(ctx, P2IncrementalApply); err != nil {
		return err
	}
	defer d.sched.Release()
	tx, err := d.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO cluster_apply_dlq (table_name, sync_key_text, hlc_wall_ms, hlc_logical, source_node_id, reason, frame_blob, created_at_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, fr.Table, fr.SyncKey, fr.HLC.WallMs, fr.HLC.Logical, fr.HLC.NodeID, reason, rawBlob, nowMs); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM cluster_pending_fk_queue WHERE id = ?`, pendingID); err != nil {
		return err
	}
	return tx.Commit()
}

// PrepareAndCommitQuorumSync implements Lock-Free Pre-Commit Quorum Sync (RPO=0, zero ghost commits):
//  1. Assigns HLC & OpUID and offloads any >64KiB columns OUTSIDE the SQLite write lock.
//  2. Calls replicateQuorumFn to synchronously replicate the RowFrame to a majority of peers
//     (still holding ZERO SQLite write locks during network RTT).
//  3. ONLY after replicateQuorumFn succeeds does it commit the frame, persist the HLC watermark,
//     and append the cluster_change_log entry in ONE atomic SQLite transaction (eliminating any
//     crash window between local commit and change-log recording and avoiding a second WAL fsync).
//     If replicateQuorumFn fails/times out, returns the error with ZERO local ghost commit!
func (d *Domain) PrepareAndCommitQuorumSync(
	ctx context.Context,
	fr wire.RowFrame,
	replicateQuorumFn func(ctx context.Context, batch *wire.BatchWireFrame) error,
) error {
	meta := d.metas[fr.Table]
	if meta == nil {
		return fmt.Errorf("unknown table %q", fr.Table)
	}
	if meta.Policy.Mode == SyncLocalOnly {
		return fmt.Errorf("table %q is SyncLocalOnly and cannot use QuorumSync", fr.Table)
	}
	if fr.DBID == "" {
		fr.DBID = d.dbID
	}
	if fr.Plane == "" {
		fr.Plane = string(meta.Policy.Plane)
	}
	if fr.ShardID == "" {
		fr.ShardID = d.shardID
	}
	if fr.HLC.IsZero() {
		fr.HLC = d.hlc.Next()
	}
	var zeroUID [16]byte
	if fr.OpUID == zeroUID {
		fr.OpUID = newOpUID()
	}
	if fr.TxGroupID == 0 {
		fr.TxGroupID = d.txGroupSeq.Add(1)
	}

	// Keep hydrated columns for local SQLite apply (only hydrating if caller passed TagBlobRef)
	// while offloading >threshold columns once for network replication & change_log storage.
	applyCols := fr.Columns
	needsHydrate := false
	for _, c := range applyCols {
		if c.Tag == wire.TagBlobRef {
			needsHydrate = true
			break
		}
	}
	if needsHydrate {
		var err error
		applyCols, err = d.hydrateBlobRefs(applyCols)
		if err != nil {
			return fmt.Errorf("hydrate blob refs table=%s key=%s: %w", fr.Table, fr.SyncKey, err)
		}
	}

	wireCols, err := d.offloadLargeColumns(applyCols)
	if err != nil {
		return err
	}
	wireFr := fr
	wireFr.Columns = wireCols

	applyFr := fr
	applyFr.Columns = applyCols

	frameBlob, err := wire.EncodeFrame(&wireFr)
	if err != nil {
		return err
	}
	rowHash := wireFr.RowHash()

	batch := &wire.BatchWireFrame{
		SourceNodeID:    d.nodeID,
		DBIncarnationID: d.incarnationID,
		Frames:          []wire.RowFrame{wireFr},
	}

	// Step 1: Synchronously reach peer quorum BEFORE local SQLite write lock.
	if replicateQuorumFn != nil {
		if err := replicateQuorumFn(ctx, batch); err != nil {
			return fmt.Errorf("pre-commit quorum sync failed (zero local ghost commit): %w", err)
		}
	}

	// Step 2: Quorum reached! Commit locally + record cluster_change_log in ONE atomic P1 tx.
	applied, err := d.commitQuorumFrameAtomic(ctx, meta, &applyFr, &wireFr, frameBlob, rowHash)
	if err != nil {
		return err
	}
	if applied {
		d.emitHooks([]AppliedEvent{{
			DBID:    d.dbID,
			Table:   wireFr.Table,
			SyncKey: wireFr.SyncKey,
			Op:      wireFr.Op,
			HLC:     wireFr.HLC,
		}})
	}
	return nil
}

func (d *Domain) commitQuorumFrameAtomic(
	ctx context.Context,
	meta *TableMeta,
	applyFr *wire.RowFrame,
	wireFr *wire.RowFrame,
	frameBlob []byte,
	rowHash [32]byte,
) (bool, error) {
	if err := d.sched.Acquire(ctx, P1ForegroundWrite); err != nil {
		return false, err
	}
	defer d.sched.Release()

	tx, err := d.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `UPDATE cluster_apply_guard SET applying = 1 WHERE id = 1`); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `PRAGMA defer_foreign_keys = ON`); err != nil {
		return false, err
	}

	if _, err := d.hlc.Observe(wireFr.HLC); err != nil {
		return false, fmt.Errorf("local quorum commit rejected HLC: %w", err)
	}

	nowMs := d.clock.NowMilli()
	var res ApplyResult
	applied, deferFK, err := d.applyOneFrameTx(ctx, tx, meta, applyFr, nowMs, &res)
	if err != nil {
		return false, err
	}
	if deferFK || res.DLQ > 0 || res.Quarantined > 0 {
		return false, fmt.Errorf("local quorum commit rejected (deferred_fk=%v dlq=%d quarantined=%d)", deferFK, res.DLQ, res.Quarantined)
	}

	// Record the committed frame in originator's cluster_change_log inside the SAME tx so
	// any temporarily offline/slower replica that missed Step 1's synchronous quorum push
	// converges automatically via incremental Pull on recovery (peers that already applied
	// it in Step 1 skip it idempotently via OpUID/HLC).
	if applied {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO cluster_change_log (
				plane, shard_id, table_name, sync_key_text, op_kind, op_uid, tx_group_id,
				hlc_wall_ms, hlc_logical, source_node_id, row_hash, frame_blob, created_at_ms
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, wireFr.Plane, wireFr.ShardID, wireFr.Table, wireFr.SyncKey, int(wireFr.Op), wireFr.OpUID[:], wireFr.TxGroupID,
			wireFr.HLC.WallMs, wireFr.HLC.Logical, wireFr.HLC.NodeID, rowHash[:], frameBlob, nowMs); err != nil {
			return false, fmt.Errorf("record quorum commit in change log: %w", err)
		}
	}

	if curHLC := d.hlc.Current(); !curHLC.IsZero() {
		_, _ = tx.ExecContext(ctx, `INSERT INTO cluster_local_meta (key, int_val, text_val) VALUES (?, ?, '') ON CONFLICT(key) DO UPDATE SET int_val = MAX(cluster_local_meta.int_val, excluded.int_val)`, metaKeyLastHLCWall, curHLC.WallMs)
		_, _ = tx.ExecContext(ctx, `INSERT INTO cluster_local_meta (key, int_val, text_val) VALUES (?, ?, '') ON CONFLICT(key) DO UPDATE SET int_val = excluded.int_val`, metaKeyLastHLCLogical, int64(curHLC.Logical))
	}

	if _, err := tx.ExecContext(ctx, `UPDATE cluster_apply_guard SET applying = 0 WHERE id = 1`); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return applied, nil
}

func (d *Domain) offloadLargeColumns(cols []wire.ColumnValue) ([]wire.ColumnValue, error) {
	if d.offloader == nil || d.offloadThreshold <= 0 {
		return cols, nil
	}
	out := make([]wire.ColumnValue, len(cols))
	for i, c := range cols {
		switch c.Tag {
		case wire.TagText:
			if len(c.Text) > d.offloadThreshold {
				h, err := d.offloader.PutOffload(DefaultOffloadNamespace, []byte(c.Text))
				if err != nil {
					return nil, err
				}
				c = wire.ColumnValue{Name: c.Name, Tag: wire.TagBlobRef, BlobRefOrig: wire.TagText, Blob: h[:]}
			}
		case wire.TagBlob:
			if len(c.Blob) > d.offloadThreshold {
				h, err := d.offloader.PutOffload(DefaultOffloadNamespace, c.Blob)
				if err != nil {
					return nil, err
				}
				c = wire.ColumnValue{Name: c.Name, Tag: wire.TagBlobRef, BlobRefOrig: wire.TagBlob, Blob: h[:]}
			}
		}
		out[i] = c
	}
	return out, nil
}

func (d *Domain) hydrateBlobRefs(cols []wire.ColumnValue) ([]wire.ColumnValue, error) {
	out := make([]wire.ColumnValue, len(cols))
	for i, c := range cols {
		if c.Tag == wire.TagBlobRef {
			if d.offloader == nil {
				return nil, fmt.Errorf("cannot hydrate BlobRef column %q without BlobOffloader", c.Name)
			}
			if len(c.Blob) != 32 {
				return nil, fmt.Errorf("invalid BlobRef length %d for column %q", len(c.Blob), c.Name)
			}
			var h [32]byte
			copy(h[:], c.Blob)
			raw, err := d.offloader.GetOffload(DefaultOffloadNamespace, h)
			if err != nil {
				return nil, err
			}
			if c.BlobRefOrig == wire.TagText {
				c = wire.ColumnValue{Name: c.Name, Tag: wire.TagText, Text: string(raw)}
			} else {
				c = wire.ColumnValue{Name: c.Name, Tag: wire.TagBlob, Blob: raw}
			}
		}
		out[i] = c
	}
	return out, nil
}

type rowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func (d *Domain) readRowTx(ctx context.Context, tx *sql.Tx, meta *TableMeta, syncKey string) ([]wire.ColumnValue, bool, error) {
	return d.readRowGeneric(ctx, tx, meta, syncKey)
}

func (d *Domain) readRowDB(ctx context.Context, db *sql.DB, meta *TableMeta, syncKey string) ([]wire.ColumnValue, bool, error) {
	return d.readRowGeneric(ctx, db, meta, syncKey)
}

func buildSyncKeyWhere(cols []string, vals []any) (conds []string, args []any) {
	conds = make([]string, len(cols))
	args = make([]any, 0, len(vals))
	for i, c := range cols {
		ec := strings.ReplaceAll(c, `"`, `""`)
		if vals[i] == nil {
			conds[i] = fmt.Sprintf(`"%s" IS NULL`, ec)
		} else {
			conds[i] = fmt.Sprintf(`"%s" = ?`, ec)
			args = append(args, vals[i])
		}
	}
	return conds, args
}

func (d *Domain) readRowGeneric(ctx context.Context, q rowQuerier, meta *TableMeta, syncKey string) ([]wire.ColumnValue, bool, error) {
	keyVals, err := wire.DecodeSyncKey(syncKey)
	if err != nil {
		return nil, false, err
	}
	if len(keyVals) != len(meta.SyncKeyCols) {
		return nil, false, fmt.Errorf("sync key %q has %d values, want %d", syncKey, len(keyVals), len(meta.SyncKeyCols))
	}

	colExprs := make([]string, len(meta.SyncCols))
	for i, c := range meta.SyncCols {
		colExprs[i] = `"` + strings.ReplaceAll(c, `"`, `""`) + `"`
	}
	conds, args := buildSyncKeyWhere(meta.SyncKeyCols, keyVals)
	if filter := strings.TrimSpace(meta.Policy.RowFilterSQL); filter != "" {
		conds = append(conds, "("+rowFilterNewPrefixRe.ReplaceAllString(filter, "")+")")
	}
	query := fmt.Sprintf(`SELECT %s FROM "%s" WHERE %s LIMIT 1`,
		strings.Join(colExprs, ", "),
		strings.ReplaceAll(meta.Policy.Table, `"`, `""`),
		strings.Join(conds, " AND "),
	)

	rawVals := make([]any, len(meta.SyncCols))
	ptrs := make([]any, len(meta.SyncCols))
	for i := range rawVals {
		ptrs[i] = &rawVals[i]
	}
	if err := q.QueryRowContext(ctx, query, args...).Scan(ptrs...); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, false, nil
		}
		return nil, false, err
	}

	out := make([]wire.ColumnValue, len(meta.SyncCols))
	for i, name := range meta.SyncCols {
		cv, err := wire.ColumnValueFromAny(name, rawVals[i])
		if err != nil {
			return nil, false, err
		}
		out[i] = cv
	}
	return out, true, nil
}

func isForeignKeyErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToUpper(err.Error())
	return strings.Contains(msg, "FOREIGN KEY CONSTRAINT FAILED")
}

func isUniqueConstraintErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToUpper(err.Error())
	return strings.Contains(msg, "UNIQUE CONSTRAINT FAILED")
}
