package cdc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/cluster/wire"
)

// ColumnMeta holds schema metadata obtained from PRAGMA table_info.
type ColumnMeta struct {
	Name    string
	Type    string
	NotNull bool
	PKOrder int // 1-based PK order, 0 if not PK
}

// TableMeta holds resolved schema metadata and policy for one table.
type TableMeta struct {
	Policy       TableSyncPolicy
	Columns      []ColumnMeta
	ColumnSet    map[string]ColumnMeta
	SyncKeyCols  []string
	SyncCols     []string // columns included in RowFrame (excluding SkipColumns)
	SkipColSet   map[string]bool
	DeltaColSet  map[string]bool
	ParentTables []string // foreign key parent tables
}

// InspectTableSchema resolves columns, primary key, and foreign-key parents via SQLite PRAGMAs.
func InspectTableSchema(ctx context.Context, db *sql.DB, policy TableSyncPolicy) (*TableMeta, error) {
	escaped := strings.ReplaceAll(policy.Table, `"`, `""`)
	rows, err := db.QueryContext(ctx, fmt.Sprintf(`PRAGMA table_info("%s")`, escaped))
	if err != nil {
		return nil, fmt.Errorf("pragma table_info(%s): %w", policy.Table, err)
	}
	defer rows.Close()

	var cols []ColumnMeta
	colSet := make(map[string]ColumnMeta)
	type pkPair struct {
		order int
		name  string
	}
	var pks []pkPair

	for rows.Next() {
		var cid int
		var name, ctype string
		var notNull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &ctype, &notNull, &dflt, &pk); err != nil {
			return nil, err
		}
		cm := ColumnMeta{Name: name, Type: strings.ToUpper(strings.TrimSpace(ctype)), NotNull: notNull != 0, PKOrder: pk}
		cols = append(cols, cm)
		colSet[name] = cm
		if pk > 0 {
			pks = append(pks, pkPair{order: pk, name: name})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(cols) == 0 {
		return nil, fmt.Errorf("table %q does not exist or has no columns", policy.Table)
	}

	syncKeyCols := policy.SyncKeyCols
	if len(syncKeyCols) == 0 {
		sort.Slice(pks, func(i, j int) bool { return pks[i].order < pks[j].order })
		syncKeyCols = make([]string, len(pks))
		for i, p := range pks {
			syncKeyCols[i] = p.name
		}
	}
	if policy.Mode != SyncLocalOnly && len(syncKeyCols) == 0 {
		return nil, fmt.Errorf("table %q has no PRIMARY KEY and no explicit SyncKeyCols", policy.Table)
	}
	for _, k := range syncKeyCols {
		if _, ok := colSet[k]; !ok {
			return nil, fmt.Errorf("table %q SyncKeyCol %q does not exist", policy.Table, k)
		}
	}

	skipSet := make(map[string]bool, len(policy.SkipColumns))
	for _, c := range policy.SkipColumns {
		skipSet[c] = true
	}
	ignoreSet := make(map[string]bool, len(policy.IgnoreColumns))
	for _, c := range policy.IgnoreColumns {
		ignoreSet[c] = true
	}
	for _, k := range syncKeyCols {
		if skipSet[k] {
			return nil, fmt.Errorf("table %q SyncKeyCol %q cannot also be in SkipColumns", policy.Table, k)
		}
		if ignoreSet[k] {
			return nil, fmt.Errorf("table %q SyncKeyCol %q cannot also be in IgnoreColumns", policy.Table, k)
		}
	}
	if policy.Mode == SyncDelta && len(policy.DeltaColumns) == 0 {
		return nil, fmt.Errorf("table %q SyncDelta policy requires at least one DeltaColumn", policy.Table)
	}
	deltaSet := make(map[string]bool, len(policy.DeltaColumns))
	for _, c := range policy.DeltaColumns {
		if _, ok := colSet[c]; !ok {
			return nil, fmt.Errorf("table %q DeltaColumn %q does not exist", policy.Table, c)
		}
		if skipSet[c] {
			return nil, fmt.Errorf("table %q DeltaColumn %q cannot also be in SkipColumns", policy.Table, c)
		}
		deltaSet[c] = true
	}

	syncCols := make([]string, 0, len(cols))
	for _, c := range cols {
		if !skipSet[c.Name] {
			syncCols = append(syncCols, c.Name)
		}
	}

	// Inspect foreign keys for topological Apply ordering.
	fkRows, err := db.QueryContext(ctx, fmt.Sprintf(`PRAGMA foreign_key_list("%s")`, escaped))
	if err != nil {
		return nil, fmt.Errorf("pragma foreign_key_list(%s): %w", policy.Table, err)
	}
	defer fkRows.Close()

	parentSeen := make(map[string]bool)
	var parents []string
	for fkRows.Next() {
		var id, seq int
		var refTable, fromCol, toCol, onUpdate, onDelete, match string
		if err := fkRows.Scan(&id, &seq, &refTable, &fromCol, &toCol, &onUpdate, &onDelete, &match); err != nil {
			return nil, err
		}
		if refTable != "" && refTable != policy.Table && !parentSeen[refTable] {
			parentSeen[refTable] = true
			parents = append(parents, refTable)
		}
	}
	if err := fkRows.Err(); err != nil {
		return nil, err
	}
	sort.Strings(parents)

	return &TableMeta{
		Policy:       policy,
		Columns:      cols,
		ColumnSet:    colSet,
		SyncKeyCols:  syncKeyCols,
		SyncCols:     syncCols,
		SkipColSet:   skipSet,
		DeltaColSet:  deltaSet,
		ParentTables: parents,
	}, nil
}

// TopologicalFKOrder returns a map from table_name -> topological rank (parents < children).
func TopologicalFKOrder(metas map[string]*TableMeta) map[string]int {
	inDegree := make(map[string]int, len(metas))
	children := make(map[string][]string, len(metas))
	for name, m := range metas {
		if _, ok := inDegree[name]; !ok {
			inDegree[name] = 0
		}
		for _, p := range m.ParentTables {
			if _, ok := metas[p]; ok {
				children[p] = append(children[p], name)
				inDegree[name]++
			}
		}
	}

	var queue []string
	for name, deg := range inDegree {
		if deg == 0 {
			queue = append(queue, name)
		}
	}
	sort.Strings(queue)

	rank := make(map[string]int, len(metas))
	idx := 0
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		rank[cur] = idx
		idx++
		nextChildren := children[cur]
		sort.Strings(nextChildren)
		for _, ch := range nextChildren {
			inDegree[ch]--
			if inDegree[ch] == 0 {
				queue = append(queue, ch)
				sort.Strings(queue)
			}
		}
	}
	// Cycles (if any) get deterministic fallback ranks.
	var remaining []string
	for name := range metas {
		if _, ok := rank[name]; !ok {
			remaining = append(remaining, name)
		}
	}
	sort.Strings(remaining)
	for _, name := range remaining {
		rank[name] = idx
		idx++
	}
	return rank
}

// InstallTriggers builds and installs 100% pure-SQLite CDC triggers for all non-local tables
// inside a single atomic transaction (eliminating hundreds of per-statement WAL fsyncs at startup).
// It hashes each table's trigger spec into cluster_trigger_registry so triggers are only
// dropped and rebuilt when columns or TableSyncPolicy actually change.
func InstallTriggers(ctx context.Context, db *sql.DB, metas map[string]*TableMeta, nowMs int64) error {
	names := make([]string, 0, len(metas))
	for name := range metas {
		names = append(names, name)
	}
	sort.Strings(names)

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	for _, name := range names {
		meta := metas[name]
		if meta.Policy.Mode == SyncLocalOnly {
			// Ensure any previously installed triggers and registry hash are removed if policy switched to LocalOnly,
			// so a subsequent switch back to a replicated mode will cleanly reinstall triggers.
			if err := dropTableTriggersTx(ctx, tx, name); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM cluster_trigger_registry WHERE table_name = ?`, name); err != nil {
				return err
			}
			continue
		}

		stmts := buildTriggerSQL(meta)
		specHash := hashTriggerSpec(stmts)

		var existingHash []byte
		err := tx.QueryRowContext(ctx, `SELECT spec_hash FROM cluster_trigger_registry WHERE table_name = ?`, name).Scan(&existingHash)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("read trigger registry for %s: %w", name, err)
		}
		if err == nil && bytes.Equal(existingHash, specHash[:]) {
			continue
		}

		if err := dropTableTriggersTx(ctx, tx, name); err != nil {
			return err
		}
		for _, stmt := range stmts {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return fmt.Errorf("install trigger on %s: %w\nSQL:\n%s", name, err, stmt)
			}
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO cluster_trigger_registry (table_name, spec_hash, updated_at_ms) VALUES (?, ?, ?)
			ON CONFLICT(table_name) DO UPDATE SET spec_hash = excluded.spec_hash, updated_at_ms = excluded.updated_at_ms
		`, name, specHash[:], nowMs); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func dropTableTriggersTx(ctx context.Context, tx *sql.Tx, table string) error {
	suffixes := []string{"ins", "upd", "upd_keymove", "upd_filterout", "del"}
	for _, s := range suffixes {
		trg := fmt.Sprintf(`trg_c_%s_%s`, sanitizeIdent(table), s)
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`DROP TRIGGER IF EXISTS "%s"`, trg)); err != nil {
			return err
		}
	}
	return nil
}

func sanitizeIdent(s string) string {
	return strings.ReplaceAll(s, `"`, ``)
}

func hashTriggerSpec(stmts []string) [32]byte {
	h := sha256.New()
	for _, s := range stmts {
		h.Write([]byte(s))
		h.Write([]byte{0})
	}
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

func buildTriggerSQL(meta *TableMeta) []string {
	tbl := meta.Policy.Table
	escapedTbl := strings.ReplaceAll(tbl, `"`, `""`)
	escapedTblLit := strings.ReplaceAll(tbl, `'`, `''`)
	newKey := wire.SQLQuoteKeyExpr("NEW", meta.SyncKeyCols)
	oldKey := wire.SQLQuoteKeyExpr("OLD", meta.SyncKeyCols)

	guard := `(SELECT applying FROM cluster_apply_guard WHERE id = 1) = 0`
	whenNew := guard
	whenOld := guard
	if strings.TrimSpace(meta.Policy.RowFilterSQL) != "" {
		fNew := strings.TrimSpace(meta.Policy.RowFilterSQL)
		fOld := rowFilterNewPrefixRe.ReplaceAllString(fNew, "OLD.")
		whenNew = guard + " AND (" + fNew + ")"
		whenOld = guard + " AND (" + fOld + ")"
	}

	var stmts []string

	switch meta.Policy.Mode {
	case SyncAppendOnly:
		insTrg := fmt.Sprintf(`trg_c_%s_ins`, sanitizeIdent(tbl))
		stmts = append(stmts, fmt.Sprintf(
			`CREATE TRIGGER "%s" AFTER INSERT ON "%s" FOR EACH ROW WHEN %s BEGIN `+
				`INSERT INTO cluster_dirty_log (table_name, sync_key_text, op_kind) VALUES ('%s', %s, %d); END`,
			insTrg, escapedTbl, whenNew, escapedTblLit, newKey, wire.OpUpsert,
		))

	case SyncLWW:
		insTrg := fmt.Sprintf(`trg_c_%s_ins`, sanitizeIdent(tbl))
		stmts = append(stmts, fmt.Sprintf(
			`CREATE TRIGGER "%s" AFTER INSERT ON "%s" FOR EACH ROW WHEN %s BEGIN `+
				`INSERT INTO cluster_dirty_log (table_name, sync_key_text, op_kind) VALUES ('%s', %s, %d); END`,
			insTrg, escapedTbl, whenNew, escapedTblLit, newKey, wire.OpUpsert,
		))

		ignoreSet := make(map[string]bool, len(meta.Policy.IgnoreColumns))
		for _, c := range meta.Policy.IgnoreColumns {
			ignoreSet[c] = true
		}
		var trackedCols []string
		for _, c := range meta.Columns {
			if !ignoreSet[c.Name] && !meta.SkipColSet[c.Name] {
				trackedCols = append(trackedCols, `"`+strings.ReplaceAll(c.Name, `"`, `""`)+`"`)
			}
		}
		updClause := "AFTER UPDATE"
		if len(trackedCols) > 0 && len(trackedCols) < len(meta.Columns) {
			updClause = "AFTER UPDATE OF " + strings.Join(trackedCols, ", ")
		}

		updTrg := fmt.Sprintf(`trg_c_%s_upd`, sanitizeIdent(tbl))
		stmts = append(stmts, fmt.Sprintf(
			`CREATE TRIGGER "%s" %s ON "%s" FOR EACH ROW WHEN %s BEGIN `+
				`INSERT INTO cluster_dirty_log (table_name, sync_key_text, op_kind) VALUES ('%s', %s, %d); END`,
			updTrg, updClause, escapedTbl, whenNew, escapedTblLit, newKey, wire.OpUpsert,
		))

		// If an UPDATE mutates a SyncKey column, also emit a tombstone for OLD key.
		keyMoveTrg := fmt.Sprintf(`trg_c_%s_upd_keymove`, sanitizeIdent(tbl))
		stmts = append(stmts, fmt.Sprintf(
			`CREATE TRIGGER "%s" %s ON "%s" FOR EACH ROW WHEN %s AND (%s) <> (%s) BEGIN `+
				`INSERT INTO cluster_dirty_log (table_name, sync_key_text, op_kind) VALUES ('%s', %s, %d); END`,
			keyMoveTrg, updClause, escapedTbl, whenOld, oldKey, newKey, escapedTblLit, oldKey, wire.OpDelete,
		))

		// If RowFilterSQL is configured and an UPDATE moves a row from matching (OLD) to
		// non-matching (NEW, including SQL NULL), emit a tombstone so peers remove the filtered-out row.
		if fNew := strings.TrimSpace(meta.Policy.RowFilterSQL); fNew != "" {
			fOld := rowFilterNewPrefixRe.ReplaceAllString(fNew, "OLD.")
			filterOutTrg := fmt.Sprintf(`trg_c_%s_upd_filterout`, sanitizeIdent(tbl))
			stmts = append(stmts, fmt.Sprintf(
				`CREATE TRIGGER "%s" AFTER UPDATE ON "%s" FOR EACH ROW WHEN %s AND (%s) AND NOT COALESCE((%s), 0) BEGIN `+
					`INSERT INTO cluster_dirty_log (table_name, sync_key_text, op_kind) VALUES ('%s', %s, %d); END`,
				filterOutTrg, escapedTbl, guard, fOld, fNew, escapedTblLit, oldKey, wire.OpDelete,
			))
		}

		delTrg := fmt.Sprintf(`trg_c_%s_del`, sanitizeIdent(tbl))
		stmts = append(stmts, fmt.Sprintf(
			`CREATE TRIGGER "%s" AFTER DELETE ON "%s" FOR EACH ROW WHEN %s BEGIN `+
				`INSERT INTO cluster_dirty_log (table_name, sync_key_text, op_kind) VALUES ('%s', %s, %d); END`,
			delTrg, escapedTbl, whenOld, escapedTblLit, oldKey, wire.OpDelete,
		))

	case SyncDelta:
		// Pure-SQL exact delta capture: on INSERT record NEW.col; on UPDATE record NEW.col - OLD.col.
		insTrg := fmt.Sprintf(`trg_c_%s_ins`, sanitizeIdent(tbl))
		var insBody strings.Builder
		fmt.Fprintf(&insBody, `INSERT INTO cluster_dirty_log (table_name, sync_key_text, op_kind) VALUES ('%s', %s, %d); `,
			escapedTblLit, newKey, wire.OpDelta)
		for _, colName := range meta.Policy.DeltaColumns {
			cm := meta.ColumnSet[colName]
			ec := strings.ReplaceAll(colName, `"`, `""`)
			el := strings.ReplaceAll(colName, `'`, `''`)
			if isRealSQLType(cm.Type) {
				fmt.Fprintf(&insBody,
					`INSERT INTO cluster_dirty_deltas (table_name, sync_key_text, col_name, delta_int, delta_real) `+
						`SELECT '%s', %s, '%s', 0, COALESCE(NEW."%s", 0.0) WHERE COALESCE(NEW."%s", 0.0) <> 0.0; `,
					escapedTblLit, newKey, el, ec, ec)
			} else {
				fmt.Fprintf(&insBody,
					`INSERT INTO cluster_dirty_deltas (table_name, sync_key_text, col_name, delta_int, delta_real) `+
						`SELECT '%s', %s, '%s', COALESCE(NEW."%s", 0), 0.0 WHERE COALESCE(NEW."%s", 0) <> 0; `,
					escapedTblLit, newKey, el, ec, ec)
			}
		}
		stmts = append(stmts, fmt.Sprintf(
			`CREATE TRIGGER "%s" AFTER INSERT ON "%s" FOR EACH ROW WHEN %s BEGIN %s END`,
			insTrg, escapedTbl, whenNew, insBody.String(),
		))

		updTrg := fmt.Sprintf(`trg_c_%s_upd`, sanitizeIdent(tbl))
		var updBody strings.Builder
		fmt.Fprintf(&updBody, `INSERT INTO cluster_dirty_log (table_name, sync_key_text, op_kind) VALUES ('%s', %s, %d); `,
			escapedTblLit, newKey, wire.OpDelta)
		for _, colName := range meta.Policy.DeltaColumns {
			cm := meta.ColumnSet[colName]
			ec := strings.ReplaceAll(colName, `"`, `""`)
			el := strings.ReplaceAll(colName, `'`, `''`)
			if isRealSQLType(cm.Type) {
				fmt.Fprintf(&updBody,
					`INSERT INTO cluster_dirty_deltas (table_name, sync_key_text, col_name, delta_int, delta_real) `+
						`SELECT '%s', %s, '%s', 0, COALESCE(NEW."%s", 0.0) - COALESCE(OLD."%s", 0.0) `+
						`WHERE COALESCE(NEW."%s", 0.0) <> COALESCE(OLD."%s", 0.0); `,
					escapedTblLit, newKey, el, ec, ec, ec, ec)
			} else {
				fmt.Fprintf(&updBody,
					`INSERT INTO cluster_dirty_deltas (table_name, sync_key_text, col_name, delta_int, delta_real) `+
						`SELECT '%s', %s, '%s', COALESCE(NEW."%s", 0) - COALESCE(OLD."%s", 0), 0.0 `+
						`WHERE COALESCE(NEW."%s", 0) <> COALESCE(OLD."%s", 0); `,
					escapedTblLit, newKey, el, ec, ec, ec, ec)
			}
		}
		stmts = append(stmts, fmt.Sprintf(
			`CREATE TRIGGER "%s" AFTER UPDATE ON "%s" FOR EACH ROW WHEN %s BEGIN %s END`,
			updTrg, escapedTbl, whenNew, updBody.String(),
		))

		if fNew := strings.TrimSpace(meta.Policy.RowFilterSQL); fNew != "" {
			fOld := rowFilterNewPrefixRe.ReplaceAllString(fNew, "OLD.")
			filterOutTrg := fmt.Sprintf(`trg_c_%s_upd_filterout`, sanitizeIdent(tbl))
			stmts = append(stmts, fmt.Sprintf(
				`CREATE TRIGGER "%s" AFTER UPDATE ON "%s" FOR EACH ROW WHEN %s AND (%s) AND NOT COALESCE((%s), 0) BEGIN `+
					`INSERT INTO cluster_dirty_log (table_name, sync_key_text, op_kind) VALUES ('%s', %s, %d); END`,
				filterOutTrg, escapedTbl, guard, fOld, fNew, escapedTblLit, oldKey, wire.OpDelete,
			))
		}

		delTrg := fmt.Sprintf(`trg_c_%s_del`, sanitizeIdent(tbl))
		stmts = append(stmts, fmt.Sprintf(
			`CREATE TRIGGER "%s" AFTER DELETE ON "%s" FOR EACH ROW WHEN %s BEGIN `+
				`INSERT INTO cluster_dirty_log (table_name, sync_key_text, op_kind) VALUES ('%s', %s, %d); END`,
			delTrg, escapedTbl, whenOld, escapedTblLit, oldKey, wire.OpDelete,
		))
	}

	return stmts
}

func isRealSQLType(t string) bool {
	u := strings.ToUpper(t)
	return strings.Contains(u, "REAL") || strings.Contains(u, "FLOA") || strings.Contains(u, "DOUB")
}
