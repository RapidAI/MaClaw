package memory

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"
)

type relationalV2Config struct {
	mainTable string
	metaTable string
	relPrefix string
}

var (
	memoryRelV2 = relationalV2Config{
		mainTable: "memories",
		metaTable: "memory_meta",
		relPrefix: "memory",
	}
	archiveRelV2 = relationalV2Config{
		mainTable: "archive_entries",
		metaTable: "archive_meta",
		relPrefix: "archive",
	}
)

// relationalV2SelectCols lists the 41 scalar columns read by scanEntry.
const relationalV2SelectCols = `id, content, compact_form, content_hash, category, owner_id,
		embedding, strength, access_count, scope, source_type, source_url,
		title, stale, dormant, superseded, pinned, level, version, created_at, updated_at,
		parent_id, valid_at, invalid_at, derived_kind,
		interval_start, interval_end,
		stability_present, stability_level, stability_confirm_count, stability_contradict_count, stability_last_verified_at,
		boundary_present, boundary_project_path, boundary_owner_id, boundary_task_type,
		boundary_workflow, boundary_toolchain, boundary_source_scope, boundary_since, boundary_until`

var relationalV2ScalarColumns = []struct {
	name string
	def  string
}{
	{"parent_id", "TEXT NOT NULL DEFAULT ''"},
	{"valid_at", "TEXT DEFAULT NULL"},
	{"invalid_at", "TEXT DEFAULT NULL"},
	{"derived_kind", "TEXT NOT NULL DEFAULT ''"},
	{"interval_start", "TEXT DEFAULT NULL"},
	{"interval_end", "TEXT DEFAULT NULL"},
	{"stability_present", "INTEGER NOT NULL DEFAULT 0"},
	{"stability_level", "TEXT NOT NULL DEFAULT ''"},
	{"stability_confirm_count", "INTEGER NOT NULL DEFAULT 0"},
	{"stability_contradict_count", "INTEGER NOT NULL DEFAULT 0"},
	{"stability_last_verified_at", "TEXT DEFAULT NULL"},
	{"boundary_present", "INTEGER NOT NULL DEFAULT 0"},
	{"boundary_project_path", "TEXT NOT NULL DEFAULT ''"},
	{"boundary_owner_id", "TEXT NOT NULL DEFAULT ''"},
	{"boundary_task_type", "TEXT NOT NULL DEFAULT ''"},
	{"boundary_workflow", "TEXT NOT NULL DEFAULT ''"},
	{"boundary_toolchain", "TEXT NOT NULL DEFAULT ''"},
	{"boundary_source_scope", "TEXT NOT NULL DEFAULT ''"},
	{"boundary_since", "TEXT DEFAULT NULL"},
	{"boundary_until", "TEXT DEFAULT NULL"},
}

func (c relationalV2Config) tagsTable() string      { return c.relPrefix + "_tags" }
func (c relationalV2Config) entitiesTable() string  { return c.relPrefix + "_entities" }
func (c relationalV2Config) relationsTable() string { return c.relPrefix + "_relations" }
func (c relationalV2Config) childrenTable() string  { return c.relPrefix + "_children" }
func (c relationalV2Config) evidenceTable() string  { return c.relPrefix + "_evidence" }
func (c relationalV2Config) versionsTable() string  { return c.relPrefix + "_versions" }

func createRelationalV2Tables(db *sql.DB, cfg relationalV2Config) error {
	ddl := fmt.Sprintf(`
CREATE TABLE IF NOT EXISTS %s (
    memory_id TEXT NOT NULL,
    ord       INTEGER NOT NULL,
    tag       TEXT NOT NULL,
    PRIMARY KEY (memory_id, ord)
);
CREATE INDEX IF NOT EXISTS idx_%s_tag ON %s(tag);

CREATE TABLE IF NOT EXISTS %s (
    memory_id TEXT NOT NULL,
    ord       INTEGER NOT NULL,
    entity    TEXT NOT NULL,
    PRIMARY KEY (memory_id, ord)
);
CREATE INDEX IF NOT EXISTS idx_%s_entity ON %s(entity);

CREATE TABLE IF NOT EXISTS %s (
    memory_id  TEXT NOT NULL,
    is_edge    INTEGER NOT NULL DEFAULT 0,
    ord        INTEGER NOT NULL,
    target_id  TEXT NOT NULL,
    strength   REAL NOT NULL DEFAULT 0,
    link_type  TEXT NOT NULL DEFAULT '',
    updated_at TEXT DEFAULT NULL,
    PRIMARY KEY (memory_id, is_edge, ord)
);

CREATE TABLE IF NOT EXISTS %s (
    memory_id TEXT NOT NULL,
    ord       INTEGER NOT NULL,
    child_id  TEXT NOT NULL,
    PRIMARY KEY (memory_id, ord)
);

CREATE TABLE IF NOT EXISTS %s (
    memory_id   TEXT NOT NULL,
    ord         INTEGER NOT NULL,
    evidence_id TEXT NOT NULL,
    PRIMARY KEY (memory_id, ord)
);

CREATE TABLE IF NOT EXISTS %s (
    memory_id TEXT NOT NULL,
    ord       INTEGER NOT NULL,
    content   TEXT NOT NULL DEFAULT '',
    timestamp TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (memory_id, ord)
);
`,
		cfg.tagsTable(), cfg.tagsTable(), cfg.tagsTable(),
		cfg.entitiesTable(), cfg.entitiesTable(), cfg.entitiesTable(),
		cfg.relationsTable(),
		cfg.childrenTable(),
		cfg.evidenceTable(),
		cfg.versionsTable(),
	)
	if _, err := db.Exec(ddl); err != nil {
		return fmt.Errorf("relational_v2: create relation tables for %s: %w", cfg.mainTable, err)
	}
	return nil
}

func tableColumns(db *sql.DB, table string) (map[string]bool, error) {
	rows, err := db.Query(fmt.Sprintf(`PRAGMA table_info(%s)`, table))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols := make(map[string]bool)
	for rows.Next() {
		var cid, notNull, pk int
		var name, ctype string
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notNull, &dflt, &pk); err != nil {
			return nil, err
		}
		cols[name] = true
	}
	return cols, rows.Err()
}

func ensureRelationalV2Schema(db *sql.DB, cfg relationalV2Config) error {
	var schemaVer string
	_ = db.QueryRow(fmt.Sprintf(`SELECT value FROM %s WHERE key = 'schema_version'`, cfg.metaTable)).Scan(&schemaVer)
	if schemaVer == "relational_v2" {
		return nil
	}

	if err := createRelationalV2Tables(db, cfg); err != nil {
		return err
	}

	existingCols, err := tableColumns(db, cfg.mainTable)
	if err != nil {
		return fmt.Errorf("relational_v2: table_info %s: %w", cfg.mainTable, err)
	}

	for _, col := range relationalV2ScalarColumns {
		if existingCols[col.name] {
			continue
		}
		stmt := fmt.Sprintf(`ALTER TABLE %s ADD COLUMN %s %s`, cfg.mainTable, col.name, col.def)
		if _, err := db.Exec(stmt); err != nil && !strings.Contains(strings.ToLower(err.Error()), "duplicate column") {
			return fmt.Errorf("relational_v2: add column %s.%s: %w", cfg.mainTable, col.name, err)
		}
		existingCols[col.name] = true
	}

	hasTags := existingCols["tags"]
	hasEntities := existingCols["entities"]
	hasExtra := existingCols["extra"]

	if !hasTags && !hasEntities && !hasExtra {
		_, err := db.Exec(fmt.Sprintf(`INSERT OR REPLACE INTO %s(key, value) VALUES ('schema_version', 'relational_v2')`, cfg.metaTable))
		return err
	}

	if schemaVer != "relational_v2_migrated" {
		// Legacy DB migration: unpack tags, entities, extra inside a single transaction,
		// verify counts & sample round-trip, and mark data migrated before dropping columns.
		tx, err := db.Begin()
		if err != nil {
			return fmt.Errorf("relational_v2: begin migration %s: %w", cfg.mainTable, err)
		}
		defer tx.Rollback()

		if err := clearAllRelationsTx(tx, cfg); err != nil {
			return err
		}

	tagsExpr := `'[]'`
	if hasTags {
		tagsExpr = `tags`
	}
	entitiesExpr := `'[]'`
	if hasEntities {
		entitiesExpr = `entities`
	}
	extraExpr := `'{}'`
	if hasExtra {
		extraExpr = `extra`
	}

	rows, err := tx.Query(fmt.Sprintf(`SELECT id, %s, %s, %s FROM %s`, tagsExpr, entitiesExpr, extraExpr, cfg.mainTable))
	if err != nil {
		return fmt.Errorf("relational_v2: scan legacy %s: %w", cfg.mainTable, err)
	}
	type legacyPack struct {
		id           string
		tagsJSON     string
		entitiesJSON string
		extraJSON    string
	}
	var packs []legacyPack
	for rows.Next() {
		var p legacyPack
		if err := rows.Scan(&p.id, &p.tagsJSON, &p.entitiesJSON, &p.extraJSON); err != nil {
			_ = rows.Close()
			return fmt.Errorf("relational_v2: scan legacy row %s: %w", cfg.mainTable, err)
		}
		packs = append(packs, p)
	}
	if err := rows.Close(); err != nil {
		return err
	}

	updateStmt, err := tx.Prepare(fmt.Sprintf(`UPDATE %s SET
		parent_id = ?, valid_at = ?, invalid_at = ?, derived_kind = ?,
		interval_start = ?, interval_end = ?,
		stability_present = ?, stability_level = ?, stability_confirm_count = ?, stability_contradict_count = ?, stability_last_verified_at = ?,
		boundary_present = ?, boundary_project_path = ?, boundary_owner_id = ?, boundary_task_type = ?,
		boundary_workflow = ?, boundary_toolchain = ?, boundary_source_scope = ?, boundary_since = ?, boundary_until = ?
		WHERE id = ?`, cfg.mainTable))
	if err != nil {
		return fmt.Errorf("relational_v2: prepare scalar update %s: %w", cfg.mainTable, err)
	}
	defer updateStmt.Close()

	var expTags, expEntities, expRelations, expChildren, expEvidence, expVersions int
	type sampleExpect struct {
		id      string
		tagsLen int
		entLen  int
		parent  string
		derived string
	}
	samples := make([]sampleExpect, 0, 5)

	for _, p := range packs {
		var e Entry
		e.ID = p.id
		if p.tagsJSON != "" && p.tagsJSON != "[]" {
			_ = json.Unmarshal([]byte(p.tagsJSON), &e.Tags)
		}
		if p.entitiesJSON != "" && p.entitiesJSON != "[]" {
			_ = json.Unmarshal([]byte(p.entitiesJSON), &e.Entities)
		}
		unmarshalExtra(&e, p.extraJSON)

		args := entryV2ScalarArgs(&e)
		args = append(args, p.id)
		if _, err := updateStmt.Exec(args...); err != nil {
			return fmt.Errorf("relational_v2: update scalar %s id=%s: %w", cfg.mainTable, p.id, err)
		}
		if err := insertEntryRelationsTx(tx, cfg, p.id, &e); err != nil {
			return err
		}
		expTags += len(e.Tags)
		expEntities += len(e.Entities)
		expRelations += len(e.RelatedIDs) + len(e.RelatedEdges)
		expChildren += len(e.ChildIDs)
		expEvidence += len(e.EvidenceIDs)
		expVersions += len(e.Versions)
		if len(samples) < 5 {
			samples = append(samples, sampleExpect{
				id:      p.id,
				tagsLen: len(e.Tags),
				entLen:  len(e.Entities),
				parent:  e.ParentID,
				derived: e.DerivedKind,
			})
		}
	}

	// Count verification inside the transaction before committing.
	checks := []struct {
		table string
		want  int
	}{
		{cfg.tagsTable(), expTags},
		{cfg.entitiesTable(), expEntities},
		{cfg.relationsTable(), expRelations},
		{cfg.childrenTable(), expChildren},
		{cfg.evidenceTable(), expEvidence},
		{cfg.versionsTable(), expVersions},
	}
	for _, chk := range checks {
		var got int
		if err := tx.QueryRow(fmt.Sprintf(`SELECT COUNT(*) FROM %s`, chk.table)).Scan(&got); err != nil {
			return fmt.Errorf("relational_v2: verify count %s: %w", chk.table, err)
		}
		if got != chk.want {
			return fmt.Errorf("relational_v2: count mismatch on %s: got=%d want=%d", chk.table, got, chk.want)
		}
	}
	for _, s := range samples {
		var gotParent, gotDerived string
		var gotTags, gotEnts int
		if err := tx.QueryRow(fmt.Sprintf(`SELECT parent_id, derived_kind FROM %s WHERE id = ?`, cfg.mainTable), s.id).Scan(&gotParent, &gotDerived); err != nil {
			return fmt.Errorf("relational_v2: sample verify %s id=%s: %w", cfg.mainTable, s.id, err)
		}
		if err := tx.QueryRow(fmt.Sprintf(`SELECT COUNT(*) FROM %s WHERE memory_id = ?`, cfg.tagsTable()), s.id).Scan(&gotTags); err != nil {
			return err
		}
		if err := tx.QueryRow(fmt.Sprintf(`SELECT COUNT(*) FROM %s WHERE memory_id = ?`, cfg.entitiesTable()), s.id).Scan(&gotEnts); err != nil {
			return err
		}
		if gotParent != s.parent || gotDerived != s.derived || gotTags != s.tagsLen || gotEnts != s.entLen {
			return fmt.Errorf("relational_v2: sample mismatch on %s id=%s", cfg.mainTable, s.id)
		}
	}

		if _, err := tx.Exec(fmt.Sprintf(`INSERT OR REPLACE INTO %s(key, value) VALUES ('schema_version', 'relational_v2_migrated')`, cfg.metaTable)); err != nil {
			return fmt.Errorf("relational_v2: mark migrated on %s: %w", cfg.metaTable, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("relational_v2: commit migration %s: %w", cfg.mainTable, err)
		}
		if len(packs) > 0 {
			log.Printf("[relational_v2] migrated %d rows in %s (tags=%d entities=%d relations=%d children=%d evidence=%d versions=%d)",
				len(packs), cfg.mainTable, expTags, expEntities, expRelations, expChildren, expEvidence, expVersions)
		}
	}

	for _, col := range []string{"extra", "tags", "entities"} {
		if !existingCols[col] {
			continue
		}
		if _, err := db.Exec(fmt.Sprintf(`ALTER TABLE %s DROP COLUMN %s`, cfg.mainTable, col)); err != nil {
			return fmt.Errorf("relational_v2: drop column %s.%s: %w", cfg.mainTable, col, err)
		}
	}

	if _, err := db.Exec(fmt.Sprintf(`INSERT OR REPLACE INTO %s(key, value) VALUES ('schema_version', 'relational_v2')`, cfg.metaTable)); err != nil {
		return fmt.Errorf("relational_v2: mark schema_version on %s: %w", cfg.metaTable, err)
	}
	return nil
}

func formatTimePtr(t *time.Time) any {
	if t == nil || t.IsZero() {
		return nil
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func formatTimeVal(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func parseTimeNull(ns sql.NullString) *time.Time {
	if !ns.Valid || ns.String == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339Nano, ns.String)
	if err != nil {
		return nil
	}
	return &t
}

func entryV2ScalarArgs(e *Entry) []any {
	var intervalStart, intervalEnd any
	if e.Interval != nil {
		intervalStart = e.Interval.Start.UTC().Format(time.RFC3339Nano)
		intervalEnd = e.Interval.End.UTC().Format(time.RFC3339Nano)
	}
	stabilityPresent := 0
	var stabilityLevel string
	var stabilityConfirm, stabilityContradict int
	var stabilityLastVerified any
	if e.Stability != nil {
		stabilityPresent = 1
		stabilityLevel = string(e.Stability.Level)
		stabilityConfirm = e.Stability.ConfirmCount
		stabilityContradict = e.Stability.ContradictCount
		stabilityLastVerified = formatTimeVal(e.Stability.LastVerifiedAt)
	}
	boundaryPresent := 0
	var bProject, bOwner, bTaskType, bWorkflow, bToolchain, bSourceScope string
	var bSince, bUntil any
	if e.Boundary != nil {
		boundaryPresent = 1
		bProject = e.Boundary.ProjectPath
		bOwner = e.Boundary.OwnerID
		bTaskType = e.Boundary.TaskType
		bWorkflow = e.Boundary.Workflow
		bToolchain = e.Boundary.Toolchain
		bSourceScope = e.Boundary.SourceScope
		bSince = formatTimePtr(e.Boundary.Since)
		bUntil = formatTimePtr(e.Boundary.Until)
	}
	return []any{
		e.ParentID,
		formatTimePtr(e.ValidAt),
		formatTimePtr(e.InvalidAt),
		e.DerivedKind,
		intervalStart,
		intervalEnd,
		stabilityPresent,
		stabilityLevel,
		stabilityConfirm,
		stabilityContradict,
		stabilityLastVerified,
		boundaryPresent,
		bProject,
		bOwner,
		bTaskType,
		bWorkflow,
		bToolchain,
		bSourceScope,
		bSince,
		bUntil,
	}
}

func saveEntryRelationsTx(tx *sql.Tx, cfg relationalV2Config, id string, e *Entry) error {
	if err := deleteSingleEntryRelationsTx(tx, cfg, id); err != nil {
		return err
	}
	return insertEntryRelationsTx(tx, cfg, id, e)
}

func insertEntryRelationsTx(tx *sql.Tx, cfg relationalV2Config, id string, e *Entry) error {
	for i, tag := range e.Tags {
		if _, err := tx.Exec(fmt.Sprintf(`INSERT INTO %s(memory_id, ord, tag) VALUES (?, ?, ?)`, cfg.tagsTable()), id, i, tag); err != nil {
			return fmt.Errorf("relational_v2: insert tag: %w", err)
		}
	}
	for i, ent := range e.Entities {
		if _, err := tx.Exec(fmt.Sprintf(`INSERT INTO %s(memory_id, ord, entity) VALUES (?, ?, ?)`, cfg.entitiesTable()), id, i, ent); err != nil {
			return fmt.Errorf("relational_v2: insert entity: %w", err)
		}
	}
	for i, rid := range e.RelatedIDs {
		if _, err := tx.Exec(fmt.Sprintf(`INSERT INTO %s(memory_id, is_edge, ord, target_id, strength, link_type, updated_at) VALUES (?, 0, ?, ?, 0, '', NULL)`, cfg.relationsTable()), id, i, rid); err != nil {
			return fmt.Errorf("relational_v2: insert related_id: %w", err)
		}
	}
	for i, edge := range e.RelatedEdges {
		if _, err := tx.Exec(fmt.Sprintf(`INSERT INTO %s(memory_id, is_edge, ord, target_id, strength, link_type, updated_at) VALUES (?, 1, ?, ?, ?, ?, ?)`, cfg.relationsTable()),
			id, i, edge.ID, edge.Strength, string(edge.LinkType), formatTimeVal(edge.UpdatedAt)); err != nil {
			return fmt.Errorf("relational_v2: insert related_edge: %w", err)
		}
	}
	for i, cid := range e.ChildIDs {
		if _, err := tx.Exec(fmt.Sprintf(`INSERT INTO %s(memory_id, ord, child_id) VALUES (?, ?, ?)`, cfg.childrenTable()), id, i, cid); err != nil {
			return fmt.Errorf("relational_v2: insert child: %w", err)
		}
	}
	for i, evid := range e.EvidenceIDs {
		if _, err := tx.Exec(fmt.Sprintf(`INSERT INTO %s(memory_id, ord, evidence_id) VALUES (?, ?, ?)`, cfg.evidenceTable()), id, i, evid); err != nil {
			return fmt.Errorf("relational_v2: insert evidence: %w", err)
		}
	}
	for i, ver := range e.Versions {
		ts := ""
		if !ver.Timestamp.IsZero() {
			ts = ver.Timestamp.UTC().Format(time.RFC3339Nano)
		}
		if _, err := tx.Exec(fmt.Sprintf(`INSERT INTO %s(memory_id, ord, content, timestamp) VALUES (?, ?, ?, ?)`, cfg.versionsTable()), id, i, ver.Content, ts); err != nil {
			return fmt.Errorf("relational_v2: insert version: %w", err)
		}
	}
	return nil
}

func deleteSingleEntryRelationsTx(tx *sql.Tx, cfg relationalV2Config, id string) error {
	for _, tbl := range []string{
		cfg.tagsTable(),
		cfg.entitiesTable(),
		cfg.relationsTable(),
		cfg.childrenTable(),
		cfg.evidenceTable(),
		cfg.versionsTable(),
	} {
		if _, err := tx.Exec(fmt.Sprintf(`DELETE FROM %s WHERE memory_id = ?`, tbl), id); err != nil {
			return fmt.Errorf("relational_v2: delete %s: %w", tbl, err)
		}
	}
	return nil
}

func deleteEntryRelationsTx(tx *sql.Tx, cfg relationalV2Config, ids []any) error {
	if len(ids) == 0 {
		return nil
	}
	const chunk = 200
	tables := []string{
		cfg.tagsTable(),
		cfg.entitiesTable(),
		cfg.relationsTable(),
		cfg.childrenTable(),
		cfg.evidenceTable(),
		cfg.versionsTable(),
	}
	for start := 0; start < len(ids); start += chunk {
		end := start + chunk
		if end > len(ids) {
			end = len(ids)
		}
		part := ids[start:end]
		ph := "?" + strings.Repeat(",?", len(part)-1)
		for _, tbl := range tables {
			if _, err := tx.Exec(fmt.Sprintf(`DELETE FROM %s WHERE memory_id IN (%s)`, tbl, ph), part...); err != nil {
				return fmt.Errorf("relational_v2: batch delete %s: %w", tbl, err)
			}
		}
	}
	return nil
}

func clearAllRelationsTx(tx *sql.Tx, cfg relationalV2Config) error {
	for _, tbl := range []string{
		cfg.tagsTable(),
		cfg.entitiesTable(),
		cfg.relationsTable(),
		cfg.childrenTable(),
		cfg.evidenceTable(),
		cfg.versionsTable(),
	} {
		if _, err := tx.Exec(fmt.Sprintf(`DELETE FROM %s`, tbl)); err != nil {
			return fmt.Errorf("relational_v2: clear %s: %w", tbl, err)
		}
	}
	return nil
}

// hydrateAllEntriesRelations loads all 6 relation tables in 6 sequential scans
// and attaches them to the provided entries slice.
func hydrateAllEntriesRelations(db *sql.DB, cfg relationalV2Config, entries []Entry) error {
	if len(entries) == 0 {
		return nil
	}
	idxByID := make(map[string]int, len(entries))
	for i := range entries {
		idxByID[entries[i].ID] = i
	}

	if rows, err := db.Query(fmt.Sprintf(`SELECT memory_id, tag FROM %s ORDER BY memory_id, ord ASC`, cfg.tagsTable())); err == nil {
		for rows.Next() {
			var id, tag string
			if err := rows.Scan(&id, &tag); err == nil {
				if idx, ok := idxByID[id]; ok {
					entries[idx].Tags = append(entries[idx].Tags, tag)
				}
			}
		}
		_ = rows.Close()
	} else {
		return err
	}

	if rows, err := db.Query(fmt.Sprintf(`SELECT memory_id, entity FROM %s ORDER BY memory_id, ord ASC`, cfg.entitiesTable())); err == nil {
		for rows.Next() {
			var id, ent string
			if err := rows.Scan(&id, &ent); err == nil {
				if idx, ok := idxByID[id]; ok {
					entries[idx].Entities = append(entries[idx].Entities, ent)
				}
			}
		}
		_ = rows.Close()
	} else {
		return err
	}

	if rows, err := db.Query(fmt.Sprintf(`SELECT memory_id, is_edge, target_id, strength, link_type, updated_at FROM %s ORDER BY memory_id, is_edge, ord ASC`, cfg.relationsTable())); err == nil {
		for rows.Next() {
			var id, targetID, linkType string
			var isEdge int
			var strength float64
			var updatedAt sql.NullString
			if err := rows.Scan(&id, &isEdge, &targetID, &strength, &linkType, &updatedAt); err == nil {
				if idx, ok := idxByID[id]; ok {
					if isEdge == 0 {
						entries[idx].RelatedIDs = append(entries[idx].RelatedIDs, targetID)
					} else {
						edge := RelatedEdge{
							ID:       targetID,
							Strength: strength,
							LinkType: LinkType(linkType),
						}
						if t := parseTimeNull(updatedAt); t != nil {
							edge.UpdatedAt = *t
						}
						entries[idx].RelatedEdges = append(entries[idx].RelatedEdges, edge)
					}
				}
			}
		}
		_ = rows.Close()
	} else {
		return err
	}

	if rows, err := db.Query(fmt.Sprintf(`SELECT memory_id, child_id FROM %s ORDER BY memory_id, ord ASC`, cfg.childrenTable())); err == nil {
		for rows.Next() {
			var id, cid string
			if err := rows.Scan(&id, &cid); err == nil {
				if idx, ok := idxByID[id]; ok {
					entries[idx].ChildIDs = append(entries[idx].ChildIDs, cid)
				}
			}
		}
		_ = rows.Close()
	} else {
		return err
	}

	if rows, err := db.Query(fmt.Sprintf(`SELECT memory_id, evidence_id FROM %s ORDER BY memory_id, ord ASC`, cfg.evidenceTable())); err == nil {
		for rows.Next() {
			var id, evid string
			if err := rows.Scan(&id, &evid); err == nil {
				if idx, ok := idxByID[id]; ok {
					entries[idx].EvidenceIDs = append(entries[idx].EvidenceIDs, evid)
				}
			}
		}
		_ = rows.Close()
	} else {
		return err
	}

	if rows, err := db.Query(fmt.Sprintf(`SELECT memory_id, content, timestamp FROM %s ORDER BY memory_id, ord ASC`, cfg.versionsTable())); err == nil {
		for rows.Next() {
			var id, content, ts string
			if err := rows.Scan(&id, &content, &ts); err == nil {
				if idx, ok := idxByID[id]; ok {
					v := VersionSnapshot{Content: content}
					if ts != "" {
						if t, err := time.Parse(time.RFC3339Nano, ts); err == nil {
							v.Timestamp = t
						}
					}
					entries[idx].Versions = append(entries[idx].Versions, v)
				}
			}
		}
		_ = rows.Close()
	} else {
		return err
	}

	return nil
}

// hydrateEntriesRelationsByIDs hydrates relations only for the entries present
// in the slice (used by incremental LoadSinceVersion).
func hydrateEntriesRelationsByIDs(db *sql.DB, cfg relationalV2Config, entries []Entry) error {
	if len(entries) == 0 {
		return nil
	}
	if len(entries) > 500 {
		return hydrateAllEntriesRelations(db, cfg, entries)
	}
	idxByID := make(map[string]int, len(entries))
	ids := make([]any, 0, len(entries))
	for i := range entries {
		idxByID[entries[i].ID] = i
		ids = append(ids, entries[i].ID)
	}

	const chunk = 200
	for start := 0; start < len(ids); start += chunk {
		end := start + chunk
		if end > len(ids) {
			end = len(ids)
		}
		part := ids[start:end]
		ph := "?" + strings.Repeat(",?", len(part)-1)

		if rows, err := db.Query(fmt.Sprintf(`SELECT memory_id, tag FROM %s WHERE memory_id IN (%s) ORDER BY memory_id, ord ASC`, cfg.tagsTable(), ph), part...); err == nil {
			for rows.Next() {
				var id, tag string
				if err := rows.Scan(&id, &tag); err == nil {
					if idx, ok := idxByID[id]; ok {
						entries[idx].Tags = append(entries[idx].Tags, tag)
					}
				}
			}
			_ = rows.Close()
		} else {
			return err
		}

		if rows, err := db.Query(fmt.Sprintf(`SELECT memory_id, entity FROM %s WHERE memory_id IN (%s) ORDER BY memory_id, ord ASC`, cfg.entitiesTable(), ph), part...); err == nil {
			for rows.Next() {
				var id, ent string
				if err := rows.Scan(&id, &ent); err == nil {
					if idx, ok := idxByID[id]; ok {
						entries[idx].Entities = append(entries[idx].Entities, ent)
					}
				}
			}
			_ = rows.Close()
		} else {
			return err
		}

		if rows, err := db.Query(fmt.Sprintf(`SELECT memory_id, is_edge, target_id, strength, link_type, updated_at FROM %s WHERE memory_id IN (%s) ORDER BY memory_id, is_edge, ord ASC`, cfg.relationsTable(), ph), part...); err == nil {
			for rows.Next() {
				var id, targetID, linkType string
				var isEdge int
				var strength float64
				var updatedAt sql.NullString
				if err := rows.Scan(&id, &isEdge, &targetID, &strength, &linkType, &updatedAt); err == nil {
					if idx, ok := idxByID[id]; ok {
						if isEdge == 0 {
							entries[idx].RelatedIDs = append(entries[idx].RelatedIDs, targetID)
						} else {
							edge := RelatedEdge{
								ID:       targetID,
								Strength: strength,
								LinkType: LinkType(linkType),
							}
							if t := parseTimeNull(updatedAt); t != nil {
								edge.UpdatedAt = *t
							}
							entries[idx].RelatedEdges = append(entries[idx].RelatedEdges, edge)
						}
					}
				}
			}
			_ = rows.Close()
		} else {
			return err
		}

		if rows, err := db.Query(fmt.Sprintf(`SELECT memory_id, child_id FROM %s WHERE memory_id IN (%s) ORDER BY memory_id, ord ASC`, cfg.childrenTable(), ph), part...); err == nil {
			for rows.Next() {
				var id, cid string
				if err := rows.Scan(&id, &cid); err == nil {
					if idx, ok := idxByID[id]; ok {
						entries[idx].ChildIDs = append(entries[idx].ChildIDs, cid)
					}
				}
			}
			_ = rows.Close()
		} else {
			return err
		}

		if rows, err := db.Query(fmt.Sprintf(`SELECT memory_id, evidence_id FROM %s WHERE memory_id IN (%s) ORDER BY memory_id, ord ASC`, cfg.evidenceTable(), ph), part...); err == nil {
			for rows.Next() {
				var id, evid string
				if err := rows.Scan(&id, &evid); err == nil {
					if idx, ok := idxByID[id]; ok {
						entries[idx].EvidenceIDs = append(entries[idx].EvidenceIDs, evid)
					}
				}
			}
			_ = rows.Close()
		} else {
			return err
		}

		if rows, err := db.Query(fmt.Sprintf(`SELECT memory_id, content, timestamp FROM %s WHERE memory_id IN (%s) ORDER BY memory_id, ord ASC`, cfg.versionsTable(), ph), part...); err == nil {
			for rows.Next() {
				var id, content, ts string
				if err := rows.Scan(&id, &content, &ts); err == nil {
					if idx, ok := idxByID[id]; ok {
						v := VersionSnapshot{Content: content}
						if ts != "" {
							if t, err := time.Parse(time.RFC3339Nano, ts); err == nil {
								v.Timestamp = t
							}
						}
						entries[idx].Versions = append(entries[idx].Versions, v)
					}
				}
			}
			_ = rows.Close()
		} else {
			return err
		}
	}
	return nil
}
