package knowledge

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/embedding"
)

// OntologyDataset is one spreadsheet sheet the settings page can open.
type OntologyDataset struct {
	ID              string `json:"id"`
	SourceID        string `json:"source_id"`
	SheetName       string `json:"sheet_name"`
	SheetKey        string `json:"sheet_key,omitempty"`
	RowCount        int    `json:"row_count"`
	OntologyState   string `json:"ontology_state"`
	ActiveColumns   int    `json:"active_columns"`
	DisabledColumns int    `json:"disabled_columns"`
	BrokenBindings  int    `json:"broken_bindings"`
	CompileStatus   string `json:"compile_status,omitempty"`
	CompileError    string `json:"compile_error,omitempty"`
}

// OntologyJoin is one probed link between two columns.
type OntologyJoin struct {
	ID             string `json:"id"`
	LeftDatasetID  string `json:"left_dataset_id"`
	LeftColumnID   string `json:"left_column_id"`
	RightDatasetID string `json:"right_dataset_id"`
	RightColumnID  string `json:"right_column_id"`
	Status         string `json:"status"`
	Broken         bool   `json:"broken"`
	// BrokenReason is probe_zero only when the stored break still has both
	// columns active. The settings page shows 数据校验失败 for that case.
	// A missing or disabled column leaves this empty.
	BrokenReason string `json:"broken_reason,omitempty"`
}

// OntologyMetric is one aggregate definition. Status becomes confirmed only
// through ConfirmOntologyMetric.
type OntologyMetric struct {
	ID           string `json:"id"`
	TermID       string `json:"term_id,omitempty"`
	DatasetID    string `json:"dataset_id"`
	Name         string `json:"name"`
	ExprJSON     string `json:"expr_json"`
	GrainJSON    string `json:"grain_json"`
	Status       string `json:"status"`
	Edited       bool   `json:"edited"`
	Broken       bool   `json:"broken"`
	BrokenReason string `json:"broken_reason,omitempty"`
}

// OntologyCatalog is the terms, joins, and metrics visible to one caller.
type OntologyCatalog struct {
	Terms   []OntologyTerm   `json:"terms"`
	Joins   []OntologyJoin   `json:"joins"`
	Metrics []OntologyMetric `json:"metrics"`
}

// OntologyTermEdit replaces the human-visible text of one term.
type OntologyTermEdit struct {
	TermID      string
	Name        string
	Description string
	Synonyms    []string
}

func (s *SQLiteStore) requireOntologyWrite(ctx context.Context) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("knowledge store is nil")
	}
	if !s.DataOntologyEnabled() {
		return fmt.Errorf("data ontology is off")
	}
	ok, err := tableExists(ctx, s.db, "kb_ontology_terms")
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("data ontology tables are absent")
	}
	return nil
}

// OntologyListDatasets lists sheets the caller can see. Missing ontology
// tables still return the datasets, with a zero broken-binding count.
func (s *SQLiteStore) OntologyListDatasets(ctx context.Context, opts OntologyReadOptions) ([]OntologyDataset, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("knowledge store is nil")
	}
	hasBindings, err := tableExists(ctx, s.db, "kb_ontology_term_bindings")
	if err != nil {
		return nil, err
	}
	brokenExpr := "0"
	if hasBindings {
		brokenExpr = `(SELECT COUNT(*) FROM kb_ontology_term_bindings b
			JOIN kb_columns bc ON bc.id = b.column_id
			WHERE b.dataset_id = t.id AND (b.broken != 0 OR COALESCE(bc.status, '') = 'disabled'))`
	}
	where, args := ontologySourceWhere(opts)
	if id := strings.TrimSpace(opts.DatasetID); id != "" {
		where = append(where, "t.id = ?")
		args = append(args, id)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT t.id, t.source_id, COALESCE(t.sheet_name, ''), COALESCE(t.sheet_key, ''),
			COALESCE(t.row_count, 0), COALESCE(t.ontology_state, 'data_ready'),
			(SELECT COUNT(*) FROM kb_columns c WHERE c.table_id = t.id AND COALESCE(c.status, 'active') = 'active'),
			(SELECT COUNT(*) FROM kb_columns c WHERE c.table_id = t.id AND COALESCE(c.status, '') = 'disabled'),
			`+brokenExpr+`
		FROM kb_tables t JOIN knowledge_sources s ON s.id = t.source_id
		WHERE `+strings.Join(where, " AND ")+`
		ORDER BY t.sheet_name, t.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]OntologyDataset, 0)
	for rows.Next() {
		var row OntologyDataset
		if err := rows.Scan(&row.ID, &row.SourceID, &row.SheetName, &row.SheetKey, &row.RowCount, &row.OntologyState, &row.ActiveColumns, &row.DisabledColumns, &row.BrokenBindings); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	if err := s.attachLatestOntologyCompiles(ctx, out); err != nil {
		return nil, err
	}
	return out, nil
}

// attachLatestOntologyCompiles copies the newest kb_ontology_compiles row
// onto each dataset. The settings page reads that row directly. A missing
// compile table leaves the fields empty and does not create one.
func (s *SQLiteStore) attachLatestOntologyCompiles(ctx context.Context, datasets []OntologyDataset) error {
	if len(datasets) == 0 {
		return nil
	}
	ok, err := tableExists(ctx, s.db, "kb_ontology_compiles")
	if err != nil || !ok {
		return err
	}
	args := make([]any, len(datasets))
	holders := make([]string, len(datasets))
	for i, row := range datasets {
		args[i] = row.ID
		holders[i] = "?"
	}
	compileRows, err := s.db.QueryContext(ctx, `SELECT dataset_id, status, error, generation FROM kb_ontology_compiles WHERE dataset_id IN (`+strings.Join(holders, ",")+`)`, args...)
	if err != nil {
		return err
	}
	defer compileRows.Close()
	type latestCompile struct {
		status, errText string
		generation      int64
	}
	best := map[string]latestCompile{}
	for compileRows.Next() {
		var datasetID, status, errText string
		var generation int64
		if err := compileRows.Scan(&datasetID, &status, &errText, &generation); err != nil {
			return err
		}
		cur, seen := best[datasetID]
		if seen && generation < cur.generation {
			continue
		}
		best[datasetID] = latestCompile{status: status, errText: errText, generation: generation}
	}
	if err := compileRows.Err(); err != nil {
		return err
	}
	for i := range datasets {
		row, seen := best[datasets[i].ID]
		if !seen {
			continue
		}
		datasets[i].CompileStatus = row.status
		datasets[i].CompileError = row.errText
	}
	return nil
}

// OntologyList returns the visible terms, joins, and metrics for a source or dataset.
func (s *SQLiteStore) OntologyList(ctx context.Context, opts OntologyReadOptions) (OntologyCatalog, error) {
	if s == nil || s.db == nil {
		return OntologyCatalog{}, fmt.Errorf("knowledge store is nil")
	}
	ok, err := tableExists(ctx, s.db, "kb_ontology_terms")
	if err != nil || !ok {
		return OntologyCatalog{Terms: []OntologyTerm{}, Joins: []OntologyJoin{}, Metrics: []OntologyMetric{}}, err
	}
	terms, err := s.listOntologyTerms(ctx, opts)
	if err != nil {
		return OntologyCatalog{}, err
	}
	joins, err := s.listOntologyJoins(ctx, opts)
	if err != nil {
		return OntologyCatalog{}, err
	}
	metrics, err := s.listOntologyMetrics(ctx, opts)
	if err != nil {
		return OntologyCatalog{}, err
	}
	return OntologyCatalog{Terms: terms, Joins: joins, Metrics: metrics}, nil
}

func (s *SQLiteStore) listOntologyTerms(ctx context.Context, opts OntologyReadOptions) ([]OntologyTerm, error) {
	where, args := ontologySourceWhere(opts)
	q := `SELECT DISTINCT t.id, t.name, t.normalized_name, t.description, t.status, t.origin, t.synonyms_json, t.edited, t.family_key, COALESCE(t.asset_id, '')
		FROM kb_ontology_terms t
		JOIN kb_ontology_term_bindings b ON b.term_id = t.id
		JOIN knowledge_sources s ON s.id = b.source_id
		WHERE ` + strings.Join(where, " AND ")
	if id := strings.TrimSpace(opts.TermID); id != "" {
		q += ` AND t.id = ?`
		args = append(args, id)
	}
	if id := strings.TrimSpace(opts.DatasetID); id != "" {
		q += ` AND b.dataset_id = ?`
		args = append(args, id)
	}
	q += ` ORDER BY t.name, t.id`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	terms, err := scanOntologyTerms(rows)
	if err != nil {
		return nil, err
	}
	if terms == nil {
		terms = []OntologyTerm{}
	}
	if err := s.attachVisibleOntologyBindings(ctx, opts, terms); err != nil {
		return nil, err
	}
	if err := s.attachTermOverlays(ctx, terms); err != nil {
		return nil, err
	}
	return terms, nil
}

// ontologyJoinBrokenProbeZero is the list code for a stored break whose
// columns are both still active: the refresh probe returned zero rows.
// The settings page shows 数据校验失败 for it.
const ontologyJoinBrokenProbeZero = "probe_zero"

func ontologyJoinListBroken(stored int, leftStatus, rightStatus string) (bool, string) {
	disabled := leftStatus == spreadsheetStatusDisabled || rightStatus == spreadsheetStatusDisabled
	broken := stored != 0 || disabled
	reason := ""
	if stored != 0 && leftStatus == spreadsheetStatusActive && rightStatus == spreadsheetStatusActive {
		reason = ontologyJoinBrokenProbeZero
	}
	return broken, reason
}

func (s *SQLiteStore) listOntologyJoins(ctx context.Context, opts OntologyReadOptions) ([]OntologyJoin, error) {
	leftWhere, leftArgs := ontologySourceWhereAlias(opts, "sl")
	rightWhere, rightArgs := ontologySourceWhereAlias(opts, "sr")
	args := append(append([]any{}, leftArgs...), rightArgs...)
	q := `SELECT j.id, j.left_dataset_id, j.left_column_id, j.right_dataset_id, j.right_column_id, j.status, j.broken,
			CASE WHEN cl.id IS NULL THEN '' ELSE COALESCE(cl.status, 'active') END,
			CASE WHEN cr.id IS NULL THEN '' ELSE COALESCE(cr.status, 'active') END
		FROM kb_ontology_joins j
		JOIN kb_tables tl ON tl.id = j.left_dataset_id
		JOIN knowledge_sources sl ON sl.id = tl.source_id
		JOIN kb_tables tr ON tr.id = j.right_dataset_id
		JOIN knowledge_sources sr ON sr.id = tr.source_id
		LEFT JOIN kb_columns cl ON cl.id = j.left_column_id
		LEFT JOIN kb_columns cr ON cr.id = j.right_column_id
		WHERE ` + strings.Join(leftWhere, " AND ") + ` AND ` + strings.Join(rightWhere, " AND ")
	if id := strings.TrimSpace(opts.DatasetID); id != "" {
		q += ` AND (j.left_dataset_id = ? OR j.right_dataset_id = ?)`
		args = append(args, id, id)
	}
	q += ` ORDER BY j.id`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]OntologyJoin, 0)
	for rows.Next() {
		var row OntologyJoin
		var broken int
		var leftStatus, rightStatus string
		if err := rows.Scan(&row.ID, &row.LeftDatasetID, &row.LeftColumnID, &row.RightDatasetID, &row.RightColumnID, &row.Status, &broken, &leftStatus, &rightStatus); err != nil {
			return nil, err
		}
		row.Broken, row.BrokenReason = ontologyJoinListBroken(broken, leftStatus, rightStatus)
		out = append(out, row)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) listOntologyMetrics(ctx context.Context, opts OntologyReadOptions) ([]OntologyMetric, error) {
	where, args := ontologySourceWhere(opts)
	q := `SELECT m.id, COALESCE(m.term_id, ''), m.dataset_id, m.name, m.expr_json, m.grain_json, m.status, m.edited, m.broken, COALESCE(m.broken_reason, ''),
			EXISTS(SELECT 1 FROM kb_columns c WHERE c.status = 'disabled' AND instr(m.expr_json, c.id) > 0)
		FROM kb_ontology_metrics m
		JOIN kb_tables t ON t.id = m.dataset_id
		JOIN knowledge_sources s ON s.id = t.source_id
		WHERE ` + strings.Join(where, " AND ")
	if id := strings.TrimSpace(opts.DatasetID); id != "" {
		q += ` AND m.dataset_id = ?`
		args = append(args, id)
	}
	q += ` ORDER BY m.name, m.id`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]OntologyMetric, 0)
	for rows.Next() {
		var row OntologyMetric
		var edited, broken, disabledLeaf int
		if err := rows.Scan(&row.ID, &row.TermID, &row.DatasetID, &row.Name, &row.ExprJSON, &row.GrainJSON, &row.Status, &edited, &broken, &row.BrokenReason, &disabledLeaf); err != nil {
			return nil, err
		}
		row.Edited = edited != 0
		row.Broken = broken != 0 || disabledLeaf != 0
		out = append(out, row)
	}
	return out, rows.Err()
}

// UpdateOntologyTerm saves human text. A local term is marked edited and
// re-embedded after the write commits. A synced term is a Hub baseline:
// the edit is stored only in kb_ontology_overlays, and the term row that
// OntologyAsk reads stays unchanged.
func (s *SQLiteStore) UpdateOntologyTerm(ctx context.Context, opts OntologyReadOptions, edit OntologyTermEdit) error {
	if err := s.requireOntologyWrite(ctx); err != nil {
		return err
	}
	term, err := s.visibleOntologyTerm(ctx, opts, edit.TermID)
	if err != nil {
		return err
	}
	name := term.name
	if next := strings.TrimSpace(edit.Name); next != "" {
		name = next
	}
	description := edit.Description
	synonymsJSON := ontologySynonymsJSON(edit.Synonyms)
	if term.origin == ontologyOriginSynced {
		return s.writeSyncedTermOverlay(ctx, term, map[string]string{
			ontologyOverlayFieldName:        name,
			ontologyOverlayFieldDescription: description,
			ontologyOverlayFieldSynonyms:    synonymsJSON,
		})
	}
	normalized := normalizeSpreadsheetColumnName(name)
	now := formatTime(time.Now().UTC())
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE kb_ontology_terms
		SET name = ?, normalized_name = ?, description = ?, synonyms_json = ?, edited = 1, updated_at = ?
		WHERE id = ?`, name, normalized, description, synonymsJSON, now, term.id); err != nil {
		return err
	}
	replaceOntologyTermFTSTx(ctx, tx, term.id, name, description, synonymsJSON)
	if err := tx.Commit(); err != nil {
		return err
	}
	s.embedOntologyTermText(ctx, term.id, ontologyTermEmbedText(name, description, synonymsJSON))
	return nil
}

// ConfirmOntologyTerm moves a visible term from suggested to confirmed.
func (s *SQLiteStore) ConfirmOntologyTerm(ctx context.Context, opts OntologyReadOptions, termID string) error {
	if err := s.requireOntologyWrite(ctx); err != nil {
		return err
	}
	termID = strings.TrimSpace(termID)
	where, args := ontologySourceWhere(opts)
	args = append([]any{termID}, args...)
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM kb_ontology_terms t
		WHERE t.id = ? AND EXISTS (
			SELECT 1 FROM kb_ontology_term_bindings b
			JOIN knowledge_sources s ON s.id = b.source_id
			WHERE b.term_id = t.id AND `+strings.Join(where, " AND ")+`)`, args...).Scan(&n); err != nil || n == 0 {
		return fmt.Errorf("ontology term is not visible")
	}
	now := formatTime(time.Now().UTC())
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE kb_ontology_terms SET status = ?, origin = CASE WHEN origin = 'synced' THEN origin ELSE 'local' END, updated_at = ? WHERE id = ?`, SourceLinkStatusConfirmed, now, termID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE kb_tables SET ontology_state = 'confirmed', updated_at = ?
		WHERE id IN (SELECT dataset_id FROM kb_ontology_term_bindings WHERE term_id = ?)`, now, termID); err != nil {
		return err
	}
	return tx.Commit()
}

// RejectOntologyTerm deletes a local term, its bindings, and its FTS row,
// then writes a suppression so the next compile does not restore that header.
// A synced term stays in place for OntologyAsk. The rejection is an overlay
// the next rebind does not delete and does not merge into the Hub baseline.
func (s *SQLiteStore) RejectOntologyTerm(ctx context.Context, opts OntologyReadOptions, termID string) error {
	if err := s.requireOntologyWrite(ctx); err != nil {
		return err
	}
	term, err := s.visibleOntologyTerm(ctx, opts, termID)
	if err != nil {
		return err
	}
	if term.origin == ontologyOriginSynced {
		return s.writeSyncedTermOverlay(ctx, term, map[string]string{
			ontologyOverlayFieldRejected: "1",
		})
	}
	termID = term.id
	where, args := ontologySourceWhere(opts)
	args = append([]any{termID}, args...)
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT t.owner_key, t.family_key, c.column_key
		FROM kb_ontology_terms t
		JOIN kb_ontology_term_bindings b ON b.term_id = t.id
		JOIN kb_columns c ON c.id = b.column_id
		JOIN knowledge_sources s ON s.id = b.source_id
		WHERE t.id = ? AND `+strings.Join(where, " AND "), args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	type pair struct{ owner, identity string }
	var pairs []pair
	for rows.Next() {
		var owner, family, columnKey string
		if err := rows.Scan(&owner, &family, &columnKey); err != nil {
			return err
		}
		pairs = append(pairs, pair{owner: owner, identity: family + "\n" + columnKey})
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(pairs) == 0 {
		return fmt.Errorf("ontology term is not visible")
	}
	now := formatTime(time.Now().UTC())
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, pair := range pairs {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO kb_ontology_suppressions (owner_key, kind, identity_key, created_at) VALUES (?, 'term', ?, ?)`, pair.owner, pair.identity, now); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM kb_ontology_term_bindings WHERE term_id = ?`, termID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM kb_ontology_terms_fts WHERE term_id = ?`, termID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM kb_ontology_terms WHERE id = ?`, termID); err != nil {
		return err
	}
	return tx.Commit()
}

// ConfirmOntologyMetric is the only path that writes a metric status of confirmed.
// An expression the executor would reject cannot be confirmed.
func (s *SQLiteStore) ConfirmOntologyMetric(ctx context.Context, opts OntologyReadOptions, metricID string) error {
	if err := s.requireOntologyWrite(ctx); err != nil {
		return err
	}
	row, err := s.visibleOntologyMetric(ctx, opts, metricID)
	if err != nil {
		return err
	}
	var expr OntologyExpr
	if err := json.Unmarshal([]byte(row.expr), &expr); err != nil || !ontologyExprAllowed(expr) {
		return fmt.Errorf("ontology metric cannot be confirmed")
	}
	now := formatTime(time.Now().UTC())
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE kb_ontology_metrics SET status = ?, origin = CASE WHEN origin = 'synced' THEN origin ELSE 'local' END, updated_at = ? WHERE id = ?`, SourceLinkStatusConfirmed, now, row.id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE kb_tables SET ontology_state = 'confirmed', updated_at = ? WHERE id = ?`, now, row.datasetID); err != nil {
		return err
	}
	return tx.Commit()
}

// RejectOntologyMetric deletes a suggested or confirmed metric and suppresses its expression.
func (s *SQLiteStore) RejectOntologyMetric(ctx context.Context, opts OntologyReadOptions, metricID string) error {
	if err := s.requireOntologyWrite(ctx); err != nil {
		return err
	}
	row, err := s.visibleOntologyMetric(ctx, opts, metricID)
	if err != nil {
		return err
	}
	now := formatTime(time.Now().UTC())
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO kb_ontology_suppressions (owner_key, kind, identity_key, created_at) VALUES (?, 'metric', ?, ?)`, row.ownerKey, row.datasetID+"\n"+row.expr, now); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM kb_ontology_metrics WHERE id = ?`, row.id); err != nil {
		return err
	}
	return tx.Commit()
}

// RejectOntologyJoin deletes a join and suppresses that column pair.
func (s *SQLiteStore) RejectOntologyJoin(ctx context.Context, opts OntologyReadOptions, joinID string) error {
	if err := s.requireOntologyWrite(ctx); err != nil {
		return err
	}
	joinID = strings.TrimSpace(joinID)
	leftWhere, leftArgs := ontologySourceWhereAlias(opts, "sl")
	rightWhere, rightArgs := ontologySourceWhereAlias(opts, "sr")
	args := append(append([]any{joinID}, leftArgs...), rightArgs...)
	var leftColumn, rightColumn, owner string
	err := s.db.QueryRowContext(ctx, `SELECT j.left_column_id, j.right_column_id, COALESCE(sl.owner_id, '')
		FROM kb_ontology_joins j
		JOIN kb_tables tl ON tl.id = j.left_dataset_id
		JOIN knowledge_sources sl ON sl.id = tl.source_id
		JOIN kb_tables tr ON tr.id = j.right_dataset_id
		JOIN knowledge_sources sr ON sr.id = tr.source_id
		WHERE j.id = ? AND `+strings.Join(leftWhere, " AND ")+` AND `+strings.Join(rightWhere, " AND "), args...).Scan(&leftColumn, &rightColumn, &owner)
	if err != nil {
		return fmt.Errorf("ontology join is not visible")
	}
	now := formatTime(time.Now().UTC())
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO kb_ontology_suppressions (owner_key, kind, identity_key, created_at) VALUES (?, 'join', ?, ?)`, MembershipUserKey(owner), ontologyJoinIdentity(leftColumn, rightColumn), now); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM kb_ontology_joins WHERE id = ?`, joinID); err != nil {
		return err
	}
	return tx.Commit()
}

// RecompileOntology queues a compile for each visible spreadsheet source.
func (s *SQLiteStore) RecompileOntology(ctx context.Context, opts OntologyReadOptions) error {
	if err := s.requireOntologyWrite(ctx); err != nil {
		return err
	}
	where, args := ontologySourceWhere(opts)
	q := `SELECT DISTINCT t.source_id FROM kb_tables t JOIN knowledge_sources s ON s.id = t.source_id WHERE ` + strings.Join(where, " AND ")
	if id := strings.TrimSpace(opts.DatasetID); id != "" {
		q += ` AND t.id = ?`
		args = append(args, id)
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	s.compileImportedSpreadsheets(ctx, ids)
	return nil
}

type ontologyMetricRef struct {
	id, datasetID, expr, ownerKey string
}

func (s *SQLiteStore) visibleOntologyMetric(ctx context.Context, opts OntologyReadOptions, metricID string) (ontologyMetricRef, error) {
	metricID = strings.TrimSpace(metricID)
	where, args := ontologySourceWhere(opts)
	args = append([]any{metricID}, args...)
	var row ontologyMetricRef
	var owner string
	err := s.db.QueryRowContext(ctx, `SELECT m.id, m.dataset_id, m.expr_json, COALESCE(s.owner_id, '')
		FROM kb_ontology_metrics m
		JOIN kb_tables t ON t.id = m.dataset_id
		JOIN knowledge_sources s ON s.id = t.source_id
		WHERE m.id = ? AND `+strings.Join(where, " AND "), args...).Scan(&row.id, &row.datasetID, &row.expr, &owner)
	if err != nil {
		return ontologyMetricRef{}, fmt.Errorf("ontology metric is not visible")
	}
	row.ownerKey = MembershipUserKey(owner)
	return row, nil
}

func (s *SQLiteStore) embedOntologyTermText(ctx context.Context, termID, text string) {
	emb := s.currentEmbedder()
	if emb == nil || embedding.IsNoop(emb) || strings.TrimSpace(termID) == "" || strings.TrimSpace(text) == "" {
		return
	}
	vector, err := embedding.EmbedAs(emb, text, embedding.RoleDocument)
	if err != nil || len(vector) == 0 {
		return
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE kb_ontology_terms SET embedding = ? WHERE id = ?`, float32SliceToBytes(vector), termID); err != nil {
		return
	}
	_ = s.upsertEmbeddingMetadata(ctx, embeddingEntityOntologyTerm, termID, embeddingModelIdentifier(emb), len(vector))
}

const (
	ontologyOverlayFieldName        = "name"
	ontologyOverlayFieldDescription = "description"
	ontologyOverlayFieldSynonyms    = "synonyms"
	ontologyOverlayFieldRejected    = "rejected"
)

type ontologyTermRef struct {
	id, origin, ownerKey, family, normalized, name, description, synonyms, assetID string
}

func ontologyTermLogicalKey(family, normalized, name string) string {
	normalized = strings.TrimSpace(normalized)
	if normalized == "" {
		normalized = normalizeSpreadsheetColumnName(name)
	}
	return family + "\n" + normalized
}

func (s *SQLiteStore) visibleOntologyTerm(ctx context.Context, opts OntologyReadOptions, termID string) (ontologyTermRef, error) {
	termID = strings.TrimSpace(termID)
	if termID == "" {
		return ontologyTermRef{}, fmt.Errorf("ontology term id is required")
	}
	where, args := ontologySourceWhere(opts)
	args = append([]any{termID}, args...)
	var term ontologyTermRef
	err := s.db.QueryRowContext(ctx, `SELECT t.id, t.origin, t.owner_key, t.family_key, t.normalized_name, t.name, t.description, t.synonyms_json, COALESCE(t.asset_id, '')
		FROM kb_ontology_terms t
		WHERE t.id = ? AND EXISTS (
			SELECT 1 FROM kb_ontology_term_bindings b
			JOIN knowledge_sources s ON s.id = b.source_id
			WHERE b.term_id = t.id AND `+strings.Join(where, " AND ")+`)`, args...).Scan(
		&term.id, &term.origin, &term.ownerKey, &term.family, &term.normalized, &term.name, &term.description, &term.synonyms, &term.assetID)
	if err != nil {
		return ontologyTermRef{}, fmt.Errorf("ontology term is not visible")
	}
	return term, nil
}

func (s *SQLiteStore) writeSyncedTermOverlay(ctx context.Context, term ontologyTermRef, fields map[string]string) error {
	if err := ensureOntologyOverlayTable(ctx, s.db); err != nil {
		return err
	}
	anchors, err := s.syncedTermOverlayAnchors(ctx, term)
	if err != nil {
		return err
	}
	logical := ontologyTermLogicalKey(term.family, term.normalized, term.name)
	now := formatTime(time.Now().UTC())
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, anchor := range anchors {
		for field, value := range fields {
			if _, err := tx.ExecContext(ctx, `INSERT INTO kb_ontology_overlays
				(owner_key, asset_kind, asset_id, logical_key, field_name, value_text, updated_at)
				VALUES (?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT(owner_key, asset_kind, asset_id, logical_key, field_name)
				DO UPDATE SET value_text = excluded.value_text, updated_at = excluded.updated_at`,
				anchor.ownerKey, anchor.assetKind, term.assetID, logical, field, value, now); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

type ontologyOverlayAnchor struct {
	ownerKey, assetKind string
}

func (s *SQLiteStore) syncedTermOverlayAnchors(ctx context.Context, term ontologyTermRef) ([]ontologyOverlayAnchor, error) {
	ok, err := tableExists(ctx, s.db, "kb_ontology_published_baselines")
	if err != nil {
		return nil, err
	}
	if ok && strings.TrimSpace(term.assetID) != "" {
		rows, err := s.db.QueryContext(ctx, `SELECT owner_key, asset_kind FROM kb_ontology_published_baselines WHERE asset_id = ?`, term.assetID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var anchors []ontologyOverlayAnchor
		for rows.Next() {
			var anchor ontologyOverlayAnchor
			if err := rows.Scan(&anchor.ownerKey, &anchor.assetKind); err != nil {
				return nil, err
			}
			anchors = append(anchors, anchor)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		if len(anchors) > 0 {
			return anchors, nil
		}
	}
	return []ontologyOverlayAnchor{{ownerKey: term.ownerKey}}, nil
}

// DiscardOntologyOverlay removes a subscriber's local notes for one synced term.
// The Hub baseline row stays, so OntologyAsk keeps using it. A local term has
// no overlay and the call does nothing.
func (s *SQLiteStore) DiscardOntologyOverlay(ctx context.Context, opts OntologyReadOptions, termID string) error {
	if err := s.requireOntologyWrite(ctx); err != nil {
		return err
	}
	term, err := s.visibleOntologyTerm(ctx, opts, termID)
	if err != nil {
		return err
	}
	if term.origin != ontologyOriginSynced {
		return nil
	}
	ok, err := tableExists(ctx, s.db, "kb_ontology_overlays")
	if err != nil || !ok {
		return err
	}
	_, err = s.db.ExecContext(ctx, `DELETE FROM kb_ontology_overlays WHERE asset_id = ? AND logical_key = ?`,
		term.assetID, ontologyTermLogicalKey(term.family, term.normalized, term.name))
	return err
}

func (s *SQLiteStore) attachTermOverlays(ctx context.Context, terms []OntologyTerm) error {
	if s == nil || s.db == nil || len(terms) == 0 {
		return nil
	}
	ok, err := tableExists(ctx, s.db, "kb_ontology_overlays")
	if err != nil || !ok {
		return err
	}
	for i := range terms {
		if terms[i].Origin != ontologyOriginSynced || strings.TrimSpace(terms[i].AssetID) == "" {
			continue
		}
		logical := ontologyTermLogicalKey(terms[i].FamilyKey, terms[i].NormalizedName, terms[i].Name)
		rows, err := s.db.QueryContext(ctx, `SELECT field_name, value_text FROM kb_ontology_overlays WHERE asset_id = ? AND logical_key = ?`, terms[i].AssetID, logical)
		if err != nil {
			return err
		}
		for rows.Next() {
			var field, value string
			if err := rows.Scan(&field, &value); err != nil {
				rows.Close()
				return err
			}
			terms[i].LocalOverlay = true
			switch field {
			case ontologyOverlayFieldName:
				terms[i].OverlayName = value
			case ontologyOverlayFieldDescription:
				terms[i].OverlayDescription = value
				terms[i].OverlayDescriptionSet = true
			case ontologyOverlayFieldSynonyms:
				terms[i].OverlaySynonyms = decodeOntologySynonyms(value)
			case ontologyOverlayFieldRejected:
				terms[i].OverlayRejected = value == "1"
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
	}
	return nil
}
