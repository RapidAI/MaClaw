package knowledge

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

const (
	// OntologyPackageFormat is the confirmed-ontology document carried inside a
	// knowledge package and an enterprise sidecar. It is not a JSONL record type.
	OntologyPackageFormat = "maclaw.ontology.package"
	// MaxPublishedOntologyBytes is the fail-closed cap for one confirmed document.
	// A larger document is not truncated and is not dropped to make the package fit.
	MaxPublishedOntologyBytes = 8 << 20
	// OntologyAssetKindShare is a personal knowledge-share baseline.
	OntologyAssetKindShare = "share"
	// OntologyAssetKindLibrary is an enterprise-library baseline.
	OntologyAssetKindLibrary = "library"

	ontologyOriginLocal         = "local"
	ontologyOriginSynced        = "synced"
	enterpriseKnowledgeFileName = "enterprise_knowledge.db"
)

// OntologyPublishDocument is the confirmed ontology transported with a knowledge
// package. Leaves use logical keys. Publisher column ids and cell values stay out.
type OntologyPublishDocument struct {
	Format          string                   `json:"format,omitempty"`
	Revision        int64                    `json:"revision,omitempty"`
	PublisherUserID string                   `json:"publisher_user_id,omitempty"`
	Datasets        []OntologyPublishDataset `json:"datasets,omitempty"`
	Terms           []OntologyPublishTerm    `json:"terms,omitempty"`
	Bindings        []OntologyPublishBinding `json:"bindings,omitempty"`
	Joins           []OntologyPublishJoin    `json:"joins,omitempty"`
	Metrics         []OntologyPublishMetric  `json:"metrics,omitempty"`
}

// Published reports a document that actually carries confirmed objects.
func (d OntologyPublishDocument) Published() bool {
	return d.Format == OntologyPackageFormat && len(d.Terms)+len(d.Bindings)+len(d.Joins)+len(d.Metrics) > 0
}

// OntologyPublishDataset is one sheet addressed by workbook hash and frozen sheet key.
type OntologyPublishDataset struct {
	SourceContentHash string `json:"source_content_hash"`
	SheetKey          string `json:"sheet_key"`
	SheetName         string `json:"sheet_name,omitempty"`
}

// OntologyPublishTerm is one confirmed local term. LogicalKey is family plus normalized name.
type OntologyPublishTerm struct {
	LogicalKey     string   `json:"logical_key"`
	FamilyKey      string   `json:"family_key"`
	Name           string   `json:"name"`
	NormalizedName string   `json:"normalized_name"`
	Synonyms       []string `json:"synonyms,omitempty"`
	Description    string   `json:"description,omitempty"`
}

// OntologyPublishBinding ties a term to a frozen column key.
type OntologyPublishBinding struct {
	TermLogicalKey    string `json:"term_logical_key"`
	SourceContentHash string `json:"source_content_hash"`
	SheetKey          string `json:"sheet_key"`
	ColumnKey         string `json:"column_key"`
}

// OntologyPublishColumnRef is a leaf column without a publisher column id.
type OntologyPublishColumnRef struct {
	SourceContentHash string `json:"source_content_hash"`
	SheetKey          string `json:"sheet_key"`
	ColumnKey         string `json:"column_key"`
}

// OntologyPublishJoin is one confirmed unbroken join of two logical columns.
type OntologyPublishJoin struct {
	Left  OntologyPublishColumnRef `json:"left"`
	Right OntologyPublishColumnRef `json:"right"`
}

// OntologyPublishGrain is the published group-by list. v1 metrics use an empty list.
type OntologyPublishGrain struct {
	GroupBy []string `json:"group_by"`
}

// OntologyPublishExpr is an aggregate whose leaves are logical column refs.
type OntologyPublishExpr struct {
	Op   string                    `json:"op"`
	Col  *OntologyPublishColumnRef `json:"col,omitempty"`
	Args []OntologyPublishExpr     `json:"args,omitempty"`
}

// OntologyPublishMetric is one confirmed aggregate. Expr leaves are logical keys.
type OntologyPublishMetric struct {
	Name              string               `json:"name"`
	TermLogicalKey    string               `json:"term_logical_key,omitempty"`
	SourceContentHash string               `json:"source_content_hash"`
	SheetKey          string               `json:"sheet_key"`
	Grain             OntologyPublishGrain `json:"grain"`
	Expr              OntologyPublishExpr  `json:"expr"`
}

// OntologyRebindResult reports whether personal steps 1–5 ran.
type OntologyRebindResult struct {
	Steps int
}

var ontologyRebindPersonalSteps atomic.Int64

// OntologyRebindPersonalSteps is how many personal rebinds entered step 1.
// Enterprise baseline upserts do not increment it.
func OntologyRebindPersonalSteps() int64 {
	return ontologyRebindPersonalSteps.Load()
}

// ResetOntologyRebindPersonalSteps zeroes the personal-step counter.
func ResetOntologyRebindPersonalSteps() {
	ontologyRebindPersonalSteps.Store(0)
}

// LogOntologyPublishSkippedTooLarge records an oversized sidecar that was not written.
func LogOntologyPublishSkippedTooLarge() {
	log.Printf("[data-ontology] publish skipped reason=too_large")
}

// LogOntologySidecarSkipped records a sidecar failure that must not fail the knowledge snapshot.
// reason is a short code. Callers must not pass an error string, document body, or cell value.
func LogOntologySidecarSkipped(libraryID string, rev int64, reason string) {
	log.Printf("[data-ontology] sidecar skipped library=%s rev=%d reason=%s", libraryID, rev, reason)
}

// LogOntologyRebindSkipped records a personal rebind failure that must not roll back committed cells.
// reason is a short code. Callers must not pass an error string, document body, or cell value.
func LogOntologyRebindSkipped(sourceID, reason string) {
	log.Printf("[data-ontology] rebind skipped source=%s reason=%s", sourceID, reason)
}

// EnsurePublishedOntologyBaseline creates only the baseline table.
func (s *SQLiteStore) EnsurePublishedOntologyBaseline(ctx context.Context) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("knowledge store is nil")
	}
	return ensurePublishedOntologyBaselineTable(ctx, s.db)
}

// HasPublishedOntologyBaseline reports whether the baseline table exists.
func (s *SQLiteStore) HasPublishedOntologyBaseline(ctx context.Context) (bool, error) {
	if s == nil || s.db == nil {
		return false, fmt.Errorf("knowledge store is nil")
	}
	return tableExists(ctx, s.db, "kb_ontology_published_baselines")
}

// HasOntologyWorkingTables reports whether the term table exists.
func (s *SQLiteStore) HasOntologyWorkingTables(ctx context.Context) (bool, error) {
	if s == nil || s.db == nil {
		return false, fmt.Errorf("knowledge store is nil")
	}
	return tableExists(ctx, s.db, "kb_ontology_terms")
}

func ensurePublishedOntologyBaselineTable(ctx context.Context, db *sql.DB) error {
	if db == nil {
		return fmt.Errorf("knowledge store is nil")
	}
	_, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS kb_ontology_published_baselines (
		owner_key TEXT NOT NULL,
		asset_kind TEXT NOT NULL,
		asset_id TEXT NOT NULL,
		document_json TEXT NOT NULL,
		revision INTEGER NOT NULL,
		updated_at TEXT NOT NULL,
		PRIMARY KEY (owner_key, asset_kind, asset_id)
	)`)
	if err != nil {
		return fmt.Errorf("knowledge ontology baseline: %w", err)
	}
	return nil
}

func ensureOntologyOverlayTable(ctx context.Context, db *sql.DB) error {
	if db == nil {
		return fmt.Errorf("knowledge store is nil")
	}
	_, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS kb_ontology_overlays (
		owner_key TEXT NOT NULL,
		asset_kind TEXT NOT NULL,
		asset_id TEXT NOT NULL,
		logical_key TEXT NOT NULL,
		field_name TEXT NOT NULL,
		value_text TEXT NOT NULL DEFAULT '',
		updated_at TEXT NOT NULL,
		PRIMARY KEY (owner_key, asset_kind, asset_id, logical_key, field_name)
	)`)
	if err != nil {
		return fmt.Errorf("knowledge ontology overlay: %w", err)
	}
	return nil
}

func ensureOntologyPublishColumns(ctx context.Context, db *sql.DB) error {
	columns := []struct{ table, column, stmt string }{
		{"kb_ontology_terms", "asset_id", `ALTER TABLE kb_ontology_terms ADD COLUMN asset_id TEXT NOT NULL DEFAULT ''`},
		{"kb_ontology_terms", "revision", `ALTER TABLE kb_ontology_terms ADD COLUMN revision INTEGER NOT NULL DEFAULT 0`},
		{"kb_ontology_term_bindings", "origin", `ALTER TABLE kb_ontology_term_bindings ADD COLUMN origin TEXT NOT NULL DEFAULT 'local'`},
		{"kb_ontology_term_bindings", "asset_id", `ALTER TABLE kb_ontology_term_bindings ADD COLUMN asset_id TEXT NOT NULL DEFAULT ''`},
		{"kb_ontology_term_bindings", "revision", `ALTER TABLE kb_ontology_term_bindings ADD COLUMN revision INTEGER NOT NULL DEFAULT 0`},
		{"kb_ontology_joins", "origin", `ALTER TABLE kb_ontology_joins ADD COLUMN origin TEXT NOT NULL DEFAULT 'local'`},
		{"kb_ontology_joins", "asset_id", `ALTER TABLE kb_ontology_joins ADD COLUMN asset_id TEXT NOT NULL DEFAULT ''`},
		{"kb_ontology_joins", "revision", `ALTER TABLE kb_ontology_joins ADD COLUMN revision INTEGER NOT NULL DEFAULT 0`},
		{"kb_ontology_metrics", "origin", `ALTER TABLE kb_ontology_metrics ADD COLUMN origin TEXT NOT NULL DEFAULT 'local'`},
		{"kb_ontology_metrics", "asset_id", `ALTER TABLE kb_ontology_metrics ADD COLUMN asset_id TEXT NOT NULL DEFAULT ''`},
		{"kb_ontology_metrics", "revision", `ALTER TABLE kb_ontology_metrics ADD COLUMN revision INTEGER NOT NULL DEFAULT 0`},
	}
	for _, column := range columns {
		ok, err := tableExists(ctx, db, column.table)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		if err := addColumnIfMissing(ctx, db, column.table, column.column, column.stmt); err != nil {
			return err
		}
	}
	return nil
}

func (s *SQLiteStore) ontologyPublishOwnerKey() string {
	if s == nil {
		return ""
	}
	return MembershipUserKey(s.desktopOwnerStampValue())
}

func (s *SQLiteStore) isEnterpriseKnowledgeFile() bool {
	return s != nil && strings.EqualFold(filepath.Base(s.dbPath), enterpriseKnowledgeFileName)
}

// BuildPublishedOntology packs origin=local confirmed objects. A nil sourceIDs
// publishes every such object; an empty slice publishes none. The switch off,
// or a store without working tables, returns a zero document and creates nothing.
func (s *SQLiteStore) BuildPublishedOntology(ctx context.Context, sourceIDs []string) (OntologyPublishDocument, error) {
	if s == nil || s.db == nil {
		return OntologyPublishDocument{}, fmt.Errorf("knowledge store is nil")
	}
	if !s.DataOntologyEnabled() {
		return OntologyPublishDocument{}, nil
	}
	ok, err := tableExists(ctx, s.db, "kb_ontology_terms")
	if err != nil || !ok {
		return OntologyPublishDocument{}, err
	}
	if err := ensureOntologyPublishColumns(ctx, s.db); err != nil {
		return OntologyPublishDocument{}, err
	}
	if sourceIDs != nil && len(sourceIDs) == 0 {
		return OntologyPublishDocument{}, nil
	}
	var allowed map[string]struct{}
	if sourceIDs != nil {
		allowed = map[string]struct{}{}
		for _, id := range sourceIDs {
			id = strings.TrimSpace(id)
			if id != "" {
				allowed[id] = struct{}{}
			}
		}
		if len(allowed) == 0 {
			return OntologyPublishDocument{}, nil
		}
	}
	columns, err := s.loadOntologyPublishColumns(ctx)
	if err != nil {
		return OntologyPublishDocument{}, err
	}
	terms, bindings, termIDs, err := s.loadPublishableTerms(ctx, columns, allowed)
	if err != nil {
		return OntologyPublishDocument{}, err
	}
	joins, joinIDs, err := s.loadPublishableJoins(ctx, columns, allowed)
	if err != nil {
		return OntologyPublishDocument{}, err
	}
	metrics, metricIDs, err := s.loadPublishableMetrics(ctx, columns, terms, allowed)
	if err != nil {
		return OntologyPublishDocument{}, err
	}
	if len(terms) == 0 && len(bindings) == 0 && len(joins) == 0 && len(metrics) == 0 {
		return OntologyPublishDocument{}, nil
	}
	doc := OntologyPublishDocument{
		Format:   OntologyPackageFormat,
		Datasets: ontologyPublishDatasets(bindings, joins, metrics),
		Terms:    terms,
		Bindings: bindings,
		Joins:    joins,
		Metrics:  metrics,
	}
	revision, err := s.nextOntologyPublishRevision(ctx, termIDs, metricIDs, joinIDs)
	if err != nil {
		return OntologyPublishDocument{}, err
	}
	doc.Revision = revision
	if err := s.stampOntologyPublishRevision(ctx, revision, termIDs, metricIDs, joinIDs); err != nil {
		return OntologyPublishDocument{}, err
	}
	return doc, nil
}

type ontologyPublishColumn struct {
	ID, SourceID, DatasetID, Hash, SheetKey, SheetName, ColumnKey, Status, ValueType, Normalized string
	Revision                                                                                     int64
}

func (s *SQLiteStore) loadOntologyPublishColumns(ctx context.Context) (map[string]ontologyPublishColumn, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT c.id, t.source_id, t.id, COALESCE(s.content_hash, ''),
			COALESCE(t.sheet_key, ''), COALESCE(t.sheet_name, ''), COALESCE(c.column_key, ''),
			COALESCE(c.status, 'active'), COALESCE(c.value_type, ''), COALESCE(c.normalized_name, '')
		FROM kb_columns c
		JOIN kb_tables t ON t.id = c.table_id
		JOIN knowledge_sources s ON s.id = t.source_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]ontologyPublishColumn{}
	for rows.Next() {
		var column ontologyPublishColumn
		if err := rows.Scan(&column.ID, &column.SourceID, &column.DatasetID, &column.Hash, &column.SheetKey, &column.SheetName, &column.ColumnKey, &column.Status, &column.ValueType, &column.Normalized); err != nil {
			return nil, err
		}
		out[column.ID] = column
	}
	return out, rows.Err()
}

func ontologyPublishAllowed(id string, allowed map[string]struct{}) bool {
	if allowed == nil {
		return true
	}
	_, ok := allowed[id]
	return ok
}

func (s *SQLiteStore) loadPublishableTerms(ctx context.Context, columns map[string]ontologyPublishColumn, allowed map[string]struct{}) ([]OntologyPublishTerm, []OntologyPublishBinding, []string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT t.id, t.family_key, t.name, t.normalized_name, t.synonyms_json, t.description, t.revision, b.column_id
		FROM kb_ontology_terms t
		JOIN kb_ontology_term_bindings b ON b.term_id = t.id
		WHERE t.status = ? AND t.origin = ?`, SourceLinkStatusConfirmed, ontologyOriginLocal)
	if err != nil {
		return nil, nil, nil, err
	}
	defer rows.Close()
	type termRow struct {
		id, family, name, normalized, synonyms, description string
		revision                                            int64
		columns                                             []string
	}
	byID := map[string]*termRow{}
	var order []string
	for rows.Next() {
		var id, family, name, normalized, synonyms, description, columnID string
		var revision int64
		if err := rows.Scan(&id, &family, &name, &normalized, &synonyms, &description, &revision, &columnID); err != nil {
			return nil, nil, nil, err
		}
		column, ok := columns[columnID]
		if !ok || strings.TrimSpace(column.ColumnKey) == "" || strings.TrimSpace(column.Hash) == "" || !ontologyPublishAllowed(column.SourceID, allowed) {
			continue
		}
		row := byID[id]
		if row == nil {
			row = &termRow{id: id, family: family, name: name, normalized: normalized, synonyms: synonyms, description: description, revision: revision}
			byID[id] = row
			order = append(order, id)
		}
		row.columns = append(row.columns, columnID)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, nil, err
	}
	var terms []OntologyPublishTerm
	var bindings []OntologyPublishBinding
	var ids []string
	for _, id := range order {
		row := byID[id]
		normalized := strings.TrimSpace(row.normalized)
		if normalized == "" {
			normalized = normalizeSpreadsheetColumnName(row.name)
		}
		logical := row.family + "\n" + normalized
		terms = append(terms, OntologyPublishTerm{
			LogicalKey: logical, FamilyKey: row.family, Name: row.name, NormalizedName: normalized,
			Synonyms: decodeOntologySynonyms(row.synonyms), Description: row.description,
		})
		ids = append(ids, row.id)
		for _, columnID := range row.columns {
			column := columns[columnID]
			bindings = append(bindings, OntologyPublishBinding{
				TermLogicalKey: logical, SourceContentHash: column.Hash, SheetKey: column.SheetKey, ColumnKey: column.ColumnKey,
			})
		}
	}
	return terms, bindings, ids, nil
}

func (s *SQLiteStore) loadPublishableJoins(ctx context.Context, columns map[string]ontologyPublishColumn, allowed map[string]struct{}) ([]OntologyPublishJoin, []string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, left_column_id, right_column_id FROM kb_ontology_joins
		WHERE status = ? AND COALESCE(broken, 0) = 0 AND COALESCE(origin, 'local') = ?`, SourceLinkStatusConfirmed, ontologyOriginLocal)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var joins []OntologyPublishJoin
	var ids []string
	for rows.Next() {
		var id, leftID, rightID string
		if err := rows.Scan(&id, &leftID, &rightID); err != nil {
			return nil, nil, err
		}
		left, lok := columns[leftID]
		right, rok := columns[rightID]
		if !lok || !rok || left.ColumnKey == "" || right.ColumnKey == "" || left.Hash == "" || right.Hash == "" {
			continue
		}
		if !ontologyPublishAllowed(left.SourceID, allowed) || !ontologyPublishAllowed(right.SourceID, allowed) {
			continue
		}
		joins = append(joins, OntologyPublishJoin{
			Left:  OntologyPublishColumnRef{SourceContentHash: left.Hash, SheetKey: left.SheetKey, ColumnKey: left.ColumnKey},
			Right: OntologyPublishColumnRef{SourceContentHash: right.Hash, SheetKey: right.SheetKey, ColumnKey: right.ColumnKey},
		})
		ids = append(ids, id)
	}
	return joins, ids, rows.Err()
}

func (s *SQLiteStore) loadPublishableMetrics(ctx context.Context, columns map[string]ontologyPublishColumn, terms []OntologyPublishTerm, allowed map[string]struct{}) ([]OntologyPublishMetric, []string, error) {
	logicalByTerm := map[string]string{}
	for _, term := range terms {
		logicalByTerm[term.LogicalKey] = term.LogicalKey
	}
	// The store allows one connection. Read term ids before the metric cursor
	// so the second query does not wait on the first.
	termLogical := map[string]string{}
	if len(terms) > 0 {
		termRows, err := s.db.QueryContext(ctx, `SELECT id, family_key, normalized_name FROM kb_ontology_terms WHERE status = ? AND origin = ?`, SourceLinkStatusConfirmed, ontologyOriginLocal)
		if err != nil {
			return nil, nil, err
		}
		for termRows.Next() {
			var id, family, normalized string
			if err := termRows.Scan(&id, &family, &normalized); err != nil {
				termRows.Close()
				return nil, nil, err
			}
			termLogical[id] = family + "\n" + normalized
		}
		err = termRows.Err()
		termRows.Close()
		if err != nil {
			return nil, nil, err
		}
	}
	rows, err := s.db.QueryContext(ctx, `SELECT m.id, m.name, COALESCE(m.term_id, ''), m.dataset_id, m.expr_json, m.grain_json
		FROM kb_ontology_metrics m
		WHERE m.status = ? AND COALESCE(m.origin, 'local') = ?`, SourceLinkStatusConfirmed, ontologyOriginLocal)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var metrics []OntologyPublishMetric
	var ids []string
	for rows.Next() {
		var id, name, termID, datasetID, exprJSON, grainJSON string
		if err := rows.Scan(&id, &name, &termID, &datasetID, &exprJSON, &grainJSON); err != nil {
			return nil, nil, err
		}
		var expr OntologyExpr
		if err := json.Unmarshal([]byte(exprJSON), &expr); err != nil {
			continue
		}
		published, dataset, ok := ontologyExprToPublished(expr, columns, allowed)
		if !ok || strings.TrimSpace(dataset.Hash) == "" {
			continue
		}
		var grain struct {
			GroupBy []string `json:"group_by"`
		}
		_ = json.Unmarshal([]byte(grainJSON), &grain)
		if grain.GroupBy == nil {
			grain.GroupBy = []string{}
		}
		logical := ""
		if termID != "" {
			if key := termLogical[termID]; key != "" {
				if _, publishedTerm := logicalByTerm[key]; publishedTerm || len(terms) == 0 {
					logical = key
				} else if _, ok := logicalByTerm[key]; ok {
					logical = key
				} else {
					logical = key
				}
			}
		}
		metrics = append(metrics, OntologyPublishMetric{
			Name: name, TermLogicalKey: logical, SourceContentHash: dataset.Hash, SheetKey: dataset.SheetKey,
			Grain: OntologyPublishGrain{GroupBy: grain.GroupBy}, Expr: published,
		})
		ids = append(ids, id)
	}
	return metrics, ids, rows.Err()
}

func ontologyExprToPublished(expr OntologyExpr, columns map[string]ontologyPublishColumn, allowed map[string]struct{}) (OntologyPublishExpr, ontologyPublishColumn, bool) {
	out := OntologyPublishExpr{Op: expr.Op}
	var dataset ontologyPublishColumn
	if expr.Col != nil {
		column, ok := columns[strings.TrimSpace(expr.Col.ColumnID)]
		if !ok || column.ColumnKey == "" || column.Hash == "" || !ontologyPublishAllowed(column.SourceID, allowed) {
			return OntologyPublishExpr{}, ontologyPublishColumn{}, false
		}
		out.Col = &OntologyPublishColumnRef{SourceContentHash: column.Hash, SheetKey: column.SheetKey, ColumnKey: column.ColumnKey}
		dataset = column
	}
	for _, arg := range expr.Args {
		child, childDataset, ok := ontologyExprToPublished(arg, columns, allowed)
		if !ok {
			return OntologyPublishExpr{}, ontologyPublishColumn{}, false
		}
		out.Args = append(out.Args, child)
		if dataset.Hash == "" {
			dataset = childDataset
		}
	}
	if expr.Col == nil && len(expr.Args) == 0 {
		return OntologyPublishExpr{}, ontologyPublishColumn{}, false
	}
	return out, dataset, true
}

func ontologyPublishDatasets(bindings []OntologyPublishBinding, joins []OntologyPublishJoin, metrics []OntologyPublishMetric) []OntologyPublishDataset {
	seen := map[string]struct{}{}
	var out []OntologyPublishDataset
	add := func(hash, sheet, name string) {
		hash = strings.TrimSpace(hash)
		if hash == "" {
			return
		}
		key := hash + "\n" + sheet
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		out = append(out, OntologyPublishDataset{SourceContentHash: hash, SheetKey: sheet, SheetName: name})
	}
	for _, binding := range bindings {
		add(binding.SourceContentHash, binding.SheetKey, "")
	}
	for _, join := range joins {
		add(join.Left.SourceContentHash, join.Left.SheetKey, "")
		add(join.Right.SourceContentHash, join.Right.SheetKey, "")
	}
	for _, metric := range metrics {
		add(metric.SourceContentHash, metric.SheetKey, "")
	}
	return out
}

func (s *SQLiteStore) nextOntologyPublishRevision(ctx context.Context, termIDs, metricIDs, joinIDs []string) (int64, error) {
	maxRev := int64(0)
	consider := func(query string, ids []string) error {
		if len(ids) == 0 {
			return nil
		}
		for _, id := range ids {
			var rev int64
			if err := s.db.QueryRowContext(ctx, query, id).Scan(&rev); err != nil {
				return err
			}
			if rev > maxRev {
				maxRev = rev
			}
		}
		return nil
	}
	if err := consider(`SELECT COALESCE(revision, 0) FROM kb_ontology_terms WHERE id = ?`, termIDs); err != nil {
		return 0, err
	}
	if err := consider(`SELECT COALESCE(revision, 0) FROM kb_ontology_metrics WHERE id = ?`, metricIDs); err != nil {
		return 0, err
	}
	if err := consider(`SELECT COALESCE(revision, 0) FROM kb_ontology_joins WHERE id = ?`, joinIDs); err != nil {
		return 0, err
	}
	ok, err := tableExists(ctx, s.db, "kb_ontology_published_baselines")
	if err != nil {
		return 0, err
	}
	if ok {
		var rev sql.NullInt64
		if err := s.db.QueryRowContext(ctx, `SELECT MAX(revision) FROM kb_ontology_published_baselines`).Scan(&rev); err != nil {
			return 0, err
		}
		if rev.Valid && rev.Int64 > maxRev {
			maxRev = rev.Int64
		}
	}
	return maxRev + 1, nil
}

func (s *SQLiteStore) stampOntologyPublishRevision(ctx context.Context, revision int64, termIDs, metricIDs, joinIDs []string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, id := range termIDs {
		if _, err := tx.ExecContext(ctx, `UPDATE kb_ontology_terms SET revision = ? WHERE id = ? AND origin = ? AND status = ?`, revision, id, ontologyOriginLocal, SourceLinkStatusConfirmed); err != nil {
			return err
		}
	}
	for _, id := range metricIDs {
		if _, err := tx.ExecContext(ctx, `UPDATE kb_ontology_metrics SET revision = ? WHERE id = ? AND COALESCE(origin, 'local') = ? AND status = ?`, revision, id, ontologyOriginLocal, SourceLinkStatusConfirmed); err != nil {
			return err
		}
	}
	for _, id := range joinIDs {
		if _, err := tx.ExecContext(ctx, `UPDATE kb_ontology_joins SET revision = ? WHERE id = ? AND COALESCE(origin, 'local') = ? AND status = ?`, revision, id, ontologyOriginLocal, SourceLinkStatusConfirmed); err != nil {
			return err
		}
	}
	return tx.Commit()
}

type ontologyBaselineAction int

const (
	ontologyBaselineReplaced ontologyBaselineAction = iota
	ontologyBaselineKept
	ontologyBaselineOlder
)

// UpsertPublishedOntologyBaseline writes the document under the enterprise or
// personal baseline key. An older revision does not replace the stored JSON.
// This path never runs personal steps 1–5.
func (s *SQLiteStore) UpsertPublishedOntologyBaseline(ctx context.Context, doc OntologyPublishDocument, assetKind, assetID string, revision int64) error {
	if revision <= 0 {
		revision = doc.Revision
	}
	_, _, _, err := s.applyPublishedOntologyBaseline(ctx, doc, assetKind, assetID, revision)
	return err
}

// RebindPublishedOntology upserts the baseline, then on a personal store runs
// steps 1–5. An enterprise file only stores the document. An older revision
// returns without replacing the document and without personal steps.
func (s *SQLiteStore) RebindPublishedOntology(ctx context.Context, doc OntologyPublishDocument, assetKind, assetID string) (OntologyRebindResult, error) {
	if s == nil || s.db == nil {
		return OntologyRebindResult{}, fmt.Errorf("knowledge store is nil")
	}
	revision := doc.Revision
	stored, action, appliedRev, err := s.applyPublishedOntologyBaseline(ctx, doc, assetKind, assetID, revision)
	if err != nil {
		return OntologyRebindResult{}, err
	}
	if action == ontologyBaselineOlder || s.isEnterpriseKnowledgeFile() {
		return OntologyRebindResult{}, nil
	}
	ontologyRebindPersonalSteps.Add(1)
	if err := ensureOntologyOverlayTable(ctx, s.db); err != nil {
		return OntologyRebindResult{}, err
	}
	if err := s.rebindPersonalOntology(ctx, stored, assetKind, assetID, appliedRev); err != nil {
		return OntologyRebindResult{}, err
	}
	return OntologyRebindResult{Steps: 1}, nil
}

func (s *SQLiteStore) applyPublishedOntologyBaseline(ctx context.Context, doc OntologyPublishDocument, assetKind, assetID string, revision int64) (OntologyPublishDocument, ontologyBaselineAction, int64, error) {
	assetKind = strings.TrimSpace(assetKind)
	assetID = strings.TrimSpace(assetID)
	if assetKind == "" || assetID == "" {
		return OntologyPublishDocument{}, 0, 0, fmt.Errorf("ontology asset identity is required")
	}
	if revision <= 0 {
		revision = doc.Revision
	}
	if err := ensurePublishedOntologyBaselineTable(ctx, s.db); err != nil {
		return OntologyPublishDocument{}, 0, 0, err
	}
	owner := s.ontologyPublishOwnerKey()
	var existingJSON string
	var existingRev int64
	found := true
	err := s.db.QueryRowContext(ctx, `SELECT document_json, revision FROM kb_ontology_published_baselines
		WHERE owner_key = ? AND asset_kind = ? AND asset_id = ?`, owner, assetKind, assetID).Scan(&existingJSON, &existingRev)
	if errors.Is(err, sql.ErrNoRows) {
		found = false
	} else if err != nil {
		return OntologyPublishDocument{}, 0, 0, err
	} else {
		if revision < existingRev {
			return OntologyPublishDocument{}, ontologyBaselineOlder, existingRev, nil
		}
		if revision == existingRev {
			var stored OntologyPublishDocument
			if err := json.Unmarshal([]byte(existingJSON), &stored); err != nil {
				return OntologyPublishDocument{}, 0, 0, fmt.Errorf("ontology baseline json: %w", err)
			}
			return stored, ontologyBaselineKept, existingRev, nil
		}
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		return OntologyPublishDocument{}, 0, 0, err
	}
	now := formatTime(time.Now().UTC())
	if !found {
		_, err = s.db.ExecContext(ctx, `INSERT INTO kb_ontology_published_baselines
			(owner_key, asset_kind, asset_id, document_json, revision, updated_at)
			VALUES (?, ?, ?, ?, ?, ?)`, owner, assetKind, assetID, string(raw), revision, now)
	} else {
		_, err = s.db.ExecContext(ctx, `UPDATE kb_ontology_published_baselines
			SET document_json = ?, revision = ?, updated_at = ?
			WHERE owner_key = ? AND asset_kind = ? AND asset_id = ?`, string(raw), revision, now, owner, assetKind, assetID)
	}
	if err != nil {
		return OntologyPublishDocument{}, 0, 0, err
	}
	return doc, ontologyBaselineReplaced, revision, nil
}

type ontologyLocalColumn struct {
	ID, Status, ValueType, Key, Normalized, SheetKey, SheetName, DatasetID, SourceID, OwnerID, TenantID, Hash string
}

func (s *SQLiteStore) rebindPersonalOntology(ctx context.Context, doc OntologyPublishDocument, assetKind, assetID string, revision int64) error {
	hashes := ontologyDocumentHashes(doc)
	if len(hashes) == 0 {
		return nil
	}
	matched, err := s.ontologySpreadsheetHashes(ctx, hashes)
	if err != nil {
		return err
	}
	if len(matched) == 0 {
		return nil
	}
	if err := ensureDataOntologySchema(ctx, s.db, true); err != nil {
		return err
	}
	if err := ensureOntologyPublishColumns(ctx, s.db); err != nil {
		return err
	}
	type resolved struct {
		column ontologyLocalColumn
		ok     bool
	}
	lookup := map[string]resolved{}
	var resolveErr error
	resolve := func(hash, sheet, columnKey string) (ontologyLocalColumn, bool) {
		key := hash + "\n" + sheet + "\n" + columnKey
		if row, ok := lookup[key]; ok {
			return row.column, row.ok
		}
		column, ok, err := s.ontologyMatchPublishedColumn(ctx, hash, sheet, columnKey)
		if err != nil {
			resolveErr = err
			lookup[key] = resolved{}
			return ontologyLocalColumn{}, false
		}
		lookup[key] = resolved{column: column, ok: ok}
		return column, ok
	}
	writeTerm := false
	for _, binding := range doc.Bindings {
		if _, ok := resolve(binding.SourceContentHash, binding.SheetKey, binding.ColumnKey); ok {
			writeTerm = true
			break
		}
	}
	writeMetric := false
	if !writeTerm {
		for _, metric := range doc.Metrics {
			if ontologyPublishedExprResolvable(metric.Expr, func(ref OntologyPublishColumnRef) bool {
				_, ok := resolve(ref.SourceContentHash, ref.SheetKey, ref.ColumnKey)
				return ok
			}) {
				writeMetric = true
				break
			}
		}
	}
	if resolveErr != nil {
		return resolveErr
	}
	if !writeTerm && !writeMetric {
		return nil
	}
	activeByDataset := map[string][]ontologyCompileColumn{}
	seenDataset := map[string]struct{}{}
	for _, binding := range doc.Bindings {
		column, ok := resolve(binding.SourceContentHash, binding.SheetKey, binding.ColumnKey)
		if !ok {
			continue
		}
		if _, seen := seenDataset[column.DatasetID]; seen {
			continue
		}
		seenDataset[column.DatasetID] = struct{}{}
		columns, err := s.loadActiveOntologyCompileColumns(ctx, column.DatasetID)
		if err != nil {
			return err
		}
		activeByDataset[column.DatasetID] = columns
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := deleteSyncedOntologyAssetTx(ctx, tx, assetID); err != nil {
		return err
	}
	now := formatTime(time.Now().UTC())
	termIDs := map[string]string{}
	for _, term := range doc.Terms {
		var bindings []OntologyPublishBinding
		for _, binding := range doc.Bindings {
			if binding.TermLogicalKey == term.LogicalKey {
				bindings = append(bindings, binding)
			}
		}
		var usable []ontologyLocalColumn
		for _, binding := range bindings {
			column, ok := resolve(binding.SourceContentHash, binding.SheetKey, binding.ColumnKey)
			if ok {
				usable = append(usable, column)
			}
		}
		if len(usable) == 0 {
			continue
		}
		ownerKey := MembershipUserKey(usable[0].OwnerID)
		family := term.FamilyKey
		if columns := activeByDataset[usable[0].DatasetID]; len(columns) > 0 {
			family = ontologyFamilyKey(ownerKey, columns)
		}
		id := NewID("kont")
		normalized := strings.TrimSpace(term.NormalizedName)
		if normalized == "" {
			normalized = normalizeSpreadsheetColumnName(term.Name)
		}
		synonyms := ontologySynonymsJSON(term.Synonyms)
		if _, err := tx.ExecContext(ctx, `INSERT INTO kb_ontology_terms
			(id, owner_key, tenant_id, family_key, name, normalized_name, synonyms_json, description, status, origin, edited, asset_id, revision, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?)`,
			id, ownerKey, usable[0].TenantID, family, term.Name, normalized, synonyms, term.Description, SourceLinkStatusConfirmed, ontologyOriginSynced, assetID, revision, now, now); err != nil {
			return err
		}
		replaceOntologyTermFTSTx(ctx, tx, id, term.Name, term.Description, synonyms)
		for _, column := range usable {
			broken := 0
			if column.Status == spreadsheetStatusDisabled {
				broken = 1
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO kb_ontology_term_bindings
				(term_id, dataset_id, column_id, source_id, broken, origin, asset_id, revision)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
				id, column.DatasetID, column.ID, column.SourceID, broken, ontologyOriginSynced, assetID, revision); err != nil {
				return err
			}
		}
		termIDs[term.LogicalKey] = id
	}
	for _, metric := range doc.Metrics {
		dataset, expr, broken, ok := s.ontologyLocalMetric(metric, resolve)
		if !ok {
			continue
		}
		exprJSON, err := canonicalOntologyExprJSON(expr)
		if err != nil {
			continue
		}
		grain, _ := json.Marshal(struct {
			DatasetID string   `json:"dataset_id"`
			GroupBy   []string `json:"group_by"`
		}{DatasetID: dataset.DatasetID, GroupBy: append([]string{}, metric.Grain.GroupBy...)})
		brokenInt := 0
		if broken {
			brokenInt = 1
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO kb_ontology_metrics
			(id, term_id, dataset_id, name, normalized_name, grain_json, expr_json, status, edited, broken, broken_reason, origin, asset_id, revision, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0, ?, '', ?, ?, ?, ?, ?)`,
			NewID("konm"), emptyToNil(termIDs[metric.TermLogicalKey]), dataset.DatasetID, metric.Name, normalizeSpreadsheetColumnName(metric.Name), string(grain), exprJSON, SourceLinkStatusConfirmed, brokenInt, ontologyOriginSynced, assetID, revision, now, now); err != nil {
			return err
		}
	}
	for _, join := range doc.Joins {
		left, lok := resolve(join.Left.SourceContentHash, join.Left.SheetKey, join.Left.ColumnKey)
		right, rok := resolve(join.Right.SourceContentHash, join.Right.SheetKey, join.Right.ColumnKey)
		if !lok || !rok {
			continue
		}
		broken := 0
		if left.Status == spreadsheetStatusDisabled || right.Status == spreadsheetStatusDisabled {
			broken = 1
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO kb_ontology_joins
			(id, left_dataset_id, left_column_id, right_dataset_id, right_column_id, status, broken, origin, asset_id, revision, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			NewID("konj"), left.DatasetID, left.ID, right.DatasetID, right.ID, SourceLinkStatusConfirmed, broken, ontologyOriginSynced, assetID, revision, now, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func ontologyPublishedExprResolvable(expr OntologyPublishExpr, ok func(OntologyPublishColumnRef) bool) bool {
	if expr.Col != nil {
		return ok(*expr.Col)
	}
	if len(expr.Args) == 0 {
		return false
	}
	for _, arg := range expr.Args {
		if !ontologyPublishedExprResolvable(arg, ok) {
			return false
		}
	}
	return true
}

func (s *SQLiteStore) ontologyLocalMetric(metric OntologyPublishMetric, resolve func(string, string, string) (ontologyLocalColumn, bool)) (ontologyLocalColumn, OntologyExpr, bool, bool) {
	var dataset ontologyLocalColumn
	broken := false
	expr, ok := ontologyPublishedExprToLocal(metric.Expr, resolve, &dataset, &broken)
	if !ok {
		return ontologyLocalColumn{}, OntologyExpr{}, false, false
	}
	if metric.Grain.GroupBy == nil {
		metric.Grain.GroupBy = []string{}
	}
	return dataset, expr, broken, true
}

func ontologyPublishedExprToLocal(expr OntologyPublishExpr, resolve func(string, string, string) (ontologyLocalColumn, bool), dataset *ontologyLocalColumn, broken *bool) (OntologyExpr, bool) {
	out := OntologyExpr{Op: expr.Op}
	if expr.Col != nil {
		column, ok := resolve(expr.Col.SourceContentHash, expr.Col.SheetKey, expr.Col.ColumnKey)
		if !ok || column.ID == "" || column.DatasetID == "" {
			return OntologyExpr{}, false
		}
		if column.Status == spreadsheetStatusDisabled {
			*broken = true
		}
		out.Col = &OntologyCol{DatasetID: column.DatasetID, ColumnID: column.ID}
		if dataset.DatasetID == "" {
			*dataset = column
		}
	}
	for _, arg := range expr.Args {
		child, ok := ontologyPublishedExprToLocal(arg, resolve, dataset, broken)
		if !ok {
			return OntologyExpr{}, false
		}
		out.Args = append(out.Args, child)
	}
	return out, true
}

func (s *SQLiteStore) ontologyMatchPublishedColumn(ctx context.Context, hash, sheet, columnKey string) (ontologyLocalColumn, bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT c.id, COALESCE(c.status, 'active'), COALESCE(c.value_type, ''), COALESCE(c.column_key, ''),
			COALESCE(c.normalized_name, ''), COALESCE(t.sheet_key, ''), COALESCE(t.sheet_name, ''), t.id, s.id,
			COALESCE(s.owner_id, ''), COALESCE(s.tenant_id, ''), COALESCE(s.content_hash, ''), COALESCE(s.kind, '')
		FROM kb_columns c
		JOIN kb_tables t ON t.id = c.table_id
		JOIN knowledge_sources s ON s.id = t.source_id
		WHERE s.content_hash = ? AND COALESCE(t.sheet_key, '') = ? AND COALESCE(c.column_key, '') = ?`, hash, sheet, columnKey)
	if err != nil {
		return ontologyLocalColumn{}, false, err
	}
	defer rows.Close()
	var found []ontologyLocalColumn
	for rows.Next() {
		var column ontologyLocalColumn
		var kind string
		if err := rows.Scan(&column.ID, &column.Status, &column.ValueType, &column.Key, &column.Normalized, &column.SheetKey, &column.SheetName, &column.DatasetID, &column.SourceID, &column.OwnerID, &column.TenantID, &column.Hash, &kind); err != nil {
			return ontologyLocalColumn{}, false, err
		}
		if !isSpreadsheetKind(kind) || strings.HasPrefix(column.SourceID, "dal_") {
			continue
		}
		found = append(found, column)
	}
	if err := rows.Err(); err != nil {
		return ontologyLocalColumn{}, false, err
	}
	if len(found) != 1 {
		return ontologyLocalColumn{}, false, nil
	}
	return found[0], true, nil
}

func (s *SQLiteStore) loadActiveOntologyCompileColumns(ctx context.Context, datasetID string) ([]ontologyCompileColumn, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, COALESCE(column_name, ''), COALESCE(raw_header, ''), COALESCE(column_key, ''),
			COALESCE(normalized_name, ''), COALESCE(value_type, '')
		FROM kb_columns WHERE table_id = ? AND COALESCE(status, 'active') = ?`, datasetID, spreadsheetStatusActive)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ontologyCompileColumn
	for rows.Next() {
		var column ontologyCompileColumn
		if err := rows.Scan(&column.ID, &column.Name, &column.Raw, &column.Key, &column.Normalized, &column.ValueType); err != nil {
			return nil, err
		}
		out = append(out, column)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) ontologySpreadsheetHashes(ctx context.Context, hashes map[string]struct{}) (map[string]struct{}, error) {
	out := map[string]struct{}{}
	for hash := range hashes {
		var kind, id string
		err := s.db.QueryRowContext(ctx, `SELECT id, COALESCE(kind, '') FROM knowledge_sources WHERE content_hash = ? LIMIT 1`, hash).Scan(&id, &kind)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return nil, err
		}
		rows, err := s.db.QueryContext(ctx, `SELECT id, COALESCE(kind, '') FROM knowledge_sources WHERE content_hash = ?`, hash)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			if err := rows.Scan(&id, &kind); err != nil {
				rows.Close()
				return nil, err
			}
			if isSpreadsheetKind(kind) && !strings.HasPrefix(id, "dal_") {
				out[hash] = struct{}{}
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	return out, nil
}

func deleteSyncedOntologyAssetTx(ctx context.Context, tx *sql.Tx, assetID string) error {
	rows, err := tx.QueryContext(ctx, `SELECT id FROM kb_ontology_terms WHERE origin = ? AND asset_id = ?`, ontologyOriginSynced, assetID)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `DELETE FROM kb_ontology_terms_fts WHERE term_id = ?`, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM kb_ontology_term_bindings WHERE term_id = ?`, id); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM kb_ontology_term_bindings WHERE origin = ? AND asset_id = ?`, ontologyOriginSynced, assetID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM kb_ontology_metrics WHERE origin = ? AND asset_id = ?`, ontologyOriginSynced, assetID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM kb_ontology_joins WHERE origin = ? AND asset_id = ?`, ontologyOriginSynced, assetID); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM kb_ontology_terms WHERE origin = ? AND asset_id = ?`, ontologyOriginSynced, assetID)
	return err
}

func ontologyDocumentHashes(doc OntologyPublishDocument) map[string]struct{} {
	out := map[string]struct{}{}
	add := func(hash string) {
		hash = strings.TrimSpace(hash)
		if hash != "" {
			out[hash] = struct{}{}
		}
	}
	for _, dataset := range doc.Datasets {
		add(dataset.SourceContentHash)
	}
	for _, binding := range doc.Bindings {
		add(binding.SourceContentHash)
	}
	for _, metric := range doc.Metrics {
		add(metric.SourceContentHash)
	}
	for _, join := range doc.Joins {
		add(join.Left.SourceContentHash)
		add(join.Right.SourceContentHash)
	}
	return out
}

// rebindPublishedOntologyAfterSpreadsheetCommit binds baselines whose workbook
// hash matches a just-committed spreadsheet. A missing baseline table is a no-op.
// Failures are logged and do not roll back the cells.
func (s *SQLiteStore) rebindPublishedOntologyAfterSpreadsheetCommit(ctx context.Context, sourceIDs []string) {
	if s == nil || s.db == nil || len(sourceIDs) == 0 || s.isEnterpriseKnowledgeFile() {
		return
	}
	ok, err := tableExists(ctx, s.db, "kb_ontology_published_baselines")
	if err != nil || !ok {
		if err != nil {
			LogOntologyRebindSkipped(sourceIDs[0], "baseline_lookup")
		}
		return
	}
	hashes := map[string]struct{}{}
	for _, id := range sourceIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		var kind, hash string
		err := s.db.QueryRowContext(ctx, `SELECT COALESCE(kind, ''), COALESCE(content_hash, '') FROM knowledge_sources WHERE id = ?`, id).Scan(&kind, &hash)
		if err != nil {
			continue
		}
		if isSpreadsheetKind(kind) && strings.TrimSpace(hash) != "" {
			hashes[hash] = struct{}{}
		}
	}
	if len(hashes) == 0 {
		return
	}
	rows, err := s.db.QueryContext(ctx, `SELECT asset_kind, asset_id, document_json, revision FROM kb_ontology_published_baselines WHERE owner_key = ?`, s.ontologyPublishOwnerKey())
	if err != nil {
		LogOntologyRebindSkipped(sourceIDs[0], "baseline_read")
		return
	}
	defer rows.Close()
	type baselineRow struct {
		kind, id, raw string
		rev           int64
	}
	var baselines []baselineRow
	for rows.Next() {
		var row baselineRow
		if err := rows.Scan(&row.kind, &row.id, &row.raw, &row.rev); err != nil {
			LogOntologyRebindSkipped(sourceIDs[0], "baseline_read")
			return
		}
		baselines = append(baselines, row)
	}
	if err := rows.Err(); err != nil {
		LogOntologyRebindSkipped(sourceIDs[0], "baseline_read")
		return
	}
	rows.Close()
	for _, row := range baselines {
		var doc OntologyPublishDocument
		if err := json.Unmarshal([]byte(row.raw), &doc); err != nil {
			LogOntologyRebindSkipped(sourceIDs[0], "baseline_document")
			continue
		}
		hit := false
		for hash := range ontologyDocumentHashes(doc) {
			if _, ok := hashes[hash]; ok {
				hit = true
				break
			}
		}
		if !hit {
			continue
		}
		if doc.Revision < row.rev {
			doc.Revision = row.rev
		}
		if _, err := s.RebindPublishedOntology(ctx, doc, row.kind, row.id); err != nil {
			LogOntologyRebindSkipped(sourceIDs[0], "rebind_failed")
		}
	}
}

func (s *SQLiteStore) ontologyEnterpriseBaselinePresent(ctx context.Context) bool {
	if !s.isEnterpriseKnowledgeFile() {
		return false
	}
	ok, err := tableExists(ctx, s.db, "kb_ontology_published_baselines")
	if err != nil || !ok {
		return false
	}
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM kb_ontology_published_baselines`).Scan(&n); err != nil {
		return false
	}
	return n > 0
}

func (s *SQLiteStore) upgradeUncoveredOntologyBaseline(ctx context.Context, opts SearchOptions, question string, answer OntologyAnswer) OntologyAnswer {
	if answer.Code != "not_measure" || !s.DataOntologyEnabled() || strings.TrimSpace(question) == "" {
		return answer
	}
	ok, err := tableExists(ctx, s.db, "kb_ontology_published_baselines")
	if err != nil || !ok {
		return answer
	}
	rows, err := s.db.QueryContext(ctx, `SELECT document_json FROM kb_ontology_published_baselines WHERE owner_key = ?`, s.ontologyPublishOwnerKey())
	if err != nil {
		return answer
	}
	defer rows.Close()
	var metrics []ontologyAskMetric
	var hashes []string
	seenHash := map[string]struct{}{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return answer
		}
		var doc OntologyPublishDocument
		if err := json.Unmarshal([]byte(raw), &doc); err != nil {
			continue
		}
		for _, metric := range doc.Metrics {
			name := strings.TrimSpace(metric.Name)
			if name == "" {
				continue
			}
			metrics = append(metrics, ontologyAskMetric{ID: name, Name: name, Confirmed: true})
			if metric.SourceContentHash != "" {
				if _, ok := seenHash[metric.SourceContentHash]; !ok {
					seenHash[metric.SourceContentHash] = struct{}{}
					hashes = append(hashes, metric.SourceContentHash)
				}
			}
		}
	}
	if err := rows.Err(); err != nil || len(metrics) == 0 {
		return answer
	}
	hits := ontologyMatchAskHits(question, metrics, nil)
	if len(hits) == 0 {
		return answer
	}
	if _, explanation := ontologyAskResidual(question, hits); explanation {
		return answer
	}
	if hidden, err := s.ontologyBaselineHiddenFromOwner(ctx, opts, hashes); err == nil && hidden {
		return answer
	}
	return ontologyAnswerFromCoverage(ontologyRefuse("cells_not_in_store", "measure", nil, nil, nil))
}

func (s *SQLiteStore) ontologyBaselineHiddenFromOwner(ctx context.Context, opts SearchOptions, hashes []string) (bool, error) {
	if len(hashes) == 0 || strings.TrimSpace(opts.OwnerID) == "" {
		return false, nil
	}
	total := 0
	visible := 0
	where, args := ontologyAskWhere(opts)
	for _, hash := range hashes {
		var n int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM knowledge_sources WHERE content_hash = ? AND lower(kind) IN ('csv', 'xlsx', 'xls')`, hash).Scan(&n); err != nil {
			return false, err
		}
		total += n
		visArgs := append(append([]any{}, args...), hash)
		var seen int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM knowledge_sources s WHERE `+strings.Join(where, " AND ")+` AND s.content_hash = ? AND lower(s.kind) IN ('csv', 'xlsx', 'xls')`, visArgs...).Scan(&seen); err != nil {
			return false, err
		}
		visible += seen
	}
	return total > 0 && visible == 0, nil
}
