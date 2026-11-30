package knowledge

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
)

const (
	ontologySearchDefaultLimit = 8
	ontologySearchMaxLimit     = 20
)

// OntologyReadOptions uses the same membership filters as StructuredCatalog.
type OntologyReadOptions struct {
	OwnerID           string
	OwnerLineage      bool
	IncludeEmptyOwner bool
	UseMembership     bool
	TenantID          string
	ProjectPath       string
	SearchScope       string
	Query             string
	TermID            string
	DatasetID         string
	SourceID          string
	Limit             int
}

type OntologyReadiness struct {
	Enabled          bool           `json:"enabled"`
	DatasetCount     int            `json:"dataset_count"`
	States           map[string]int `json:"states"`
	ConfirmedMetrics int            `json:"confirmed_metrics"`
}

type OntologyBinding struct {
	TermID     string `json:"term_id"`
	DatasetID  string `json:"dataset_id"`
	ColumnID   string `json:"column_id"`
	SourceID   string `json:"source_id"`
	SheetName  string `json:"sheet_name,omitempty"`
	ColumnName string `json:"column_name,omitempty"`
	ColumnKey  string `json:"column_key,omitempty"`
	Broken     bool   `json:"broken"`
}

type OntologyTerm struct {
	ID                    string            `json:"id"`
	Name                  string            `json:"name"`
	NormalizedName        string            `json:"normalized_name"`
	Description           string            `json:"description,omitempty"`
	Status                string            `json:"status"`
	Origin                string            `json:"origin,omitempty"`
	Synonyms              []string          `json:"synonyms,omitempty"`
	Edited                bool              `json:"edited,omitempty"`
	Bindings              []OntologyBinding `json:"bindings,omitempty"`
	FamilyKey             string            `json:"-"`
	AssetID               string            `json:"-"`
	LocalOverlay          bool              `json:"local_overlay,omitempty"`
	OverlayName           string            `json:"overlay_name,omitempty"`
	OverlayDescription    string            `json:"overlay_description,omitempty"`
	OverlaySynonyms       []string          `json:"overlay_synonyms,omitempty"`
	OverlayDescriptionSet bool              `json:"-"`
	OverlayRejected       bool              `json:"overlay_rejected,omitempty"`
}

type OntologyTermList struct {
	Terms []OntologyTerm `json:"terms,omitempty"`
}

func (s *SQLiteStore) OntologyReadiness(ctx context.Context, opts OntologyReadOptions) (OntologyReadiness, error) {
	out := OntologyReadiness{Enabled: s.DataOntologyEnabled(), States: map[string]int{}}
	if s == nil || s.db == nil {
		return out, fmt.Errorf("knowledge store is nil")
	}
	where, args := ontologySourceWhere(opts)
	rows, err := s.db.QueryContext(ctx, `SELECT COALESCE(t.ontology_state, 'data_ready'), COUNT(*)
		FROM kb_tables t JOIN knowledge_sources s ON s.id = t.source_id
		WHERE `+strings.Join(where, " AND ")+` GROUP BY COALESCE(t.ontology_state, 'data_ready')`, args...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var state string
		var n int
		if err := rows.Scan(&state, &n); err != nil {
			return out, err
		}
		out.States[state] = n
		out.DatasetCount += n
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	hasMetrics, err := tableExists(ctx, s.db, "kb_ontology_metrics")
	if err != nil || !hasMetrics {
		return out, err
	}
	metricWhere, metricArgs := ontologySourceWhere(opts)
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM kb_ontology_metrics m
		JOIN kb_tables t ON t.id = m.dataset_id
		JOIN knowledge_sources s ON s.id = t.source_id
		WHERE m.status = ? AND `+strings.Join(metricWhere, " AND "), append([]any{SourceLinkStatusConfirmed}, metricArgs...)...).Scan(&out.ConfirmedMetrics); err != nil {
		return out, err
	}
	return out, nil
}

func (s *SQLiteStore) OntologySearchTerms(ctx context.Context, opts OntologyReadOptions) (OntologyTermList, error) {
	query := strings.TrimSpace(opts.Query)
	if query == "" {
		return OntologyTermList{}, fmt.Errorf("ontology search query is required")
	}
	if s == nil || s.db == nil {
		return OntologyTermList{}, fmt.Errorf("knowledge store is nil")
	}
	ok, err := tableExists(ctx, s.db, "kb_ontology_terms")
	if err != nil || !ok {
		return OntologyTermList{}, err
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = ontologySearchDefaultLimit
	}
	if limit > ontologySearchMaxLimit {
		limit = ontologySearchMaxLimit
	}
	needle := "%" + escapeSQLiteLikePattern(query) + "%"
	normalized := normalizeSpreadsheetColumnName(query)
	where, args := ontologySourceWhere(opts)
	// FTS is an extra id set. A bad MATCH expression must not fail the LIKE search.
	ftsIDs, err := s.ontologySearchFTSTermIDs(ctx, opts, buildFTSQuerySegmented(query), ontologySearchMaxLimit)
	if err != nil {
		return OntologyTermList{}, err
	}
	matchSQL := `t.normalized_name = ? OR t.name LIKE ? ESCAPE '\' OR t.description LIKE ? ESCAPE '\' OR t.synonyms_json LIKE ? ESCAPE '\'`
	termArgs := []any{normalized, needle, needle, needle}
	if len(ftsIDs) > 0 {
		matchSQL += ` OR t.id IN (` + strings.TrimRight(strings.Repeat("?,", len(ftsIDs)), ",") + `)`
		for _, id := range ftsIDs {
			termArgs = append(termArgs, id)
		}
	}
	termArgs = append(termArgs, args...)
	termArgs = append(termArgs, normalized)
	orderBy := `ORDER BY CASE WHEN t.normalized_name = ? THEN 0 ELSE 1 END, t.updated_at DESC`
	if len(ftsIDs) > 0 {
		var b strings.Builder
		b.WriteString("CASE t.id")
		for i, id := range ftsIDs {
			fmt.Fprintf(&b, " WHEN ? THEN %d", i)
			termArgs = append(termArgs, id)
		}
		b.WriteString(" ELSE ? END")
		termArgs = append(termArgs, len(ftsIDs))
		orderBy = `ORDER BY CASE WHEN t.normalized_name = ? THEN 0 ELSE 1 END, ` + b.String() + `, t.updated_at DESC`
	}
	termArgs = append(termArgs, limit)
	rows, err := s.db.QueryContext(ctx, `SELECT t.id, t.name, t.normalized_name, t.description, t.status, t.origin, t.synonyms_json, t.edited, t.family_key, COALESCE(t.asset_id, '')
		FROM kb_ontology_terms t
		WHERE (`+matchSQL+`)
		  AND EXISTS (
			SELECT 1 FROM kb_ontology_term_bindings b
			JOIN knowledge_sources s ON s.id = b.source_id
			WHERE b.term_id = t.id AND `+strings.Join(where, " AND ")+`
		  )
		`+orderBy+`
		LIMIT ?`, termArgs...)
	if err != nil {
		return OntologyTermList{}, err
	}
	defer rows.Close()
	terms, err := scanOntologyTerms(rows)
	if err != nil {
		return OntologyTermList{}, err
	}
	if err := s.attachVisibleOntologyBindings(ctx, opts, terms); err != nil {
		return OntologyTermList{}, err
	}
	if err := s.attachTermOverlays(ctx, terms); err != nil {
		return OntologyTermList{}, err
	}
	return OntologyTermList{Terms: terms}, nil
}

// ontologySearchFTSTermIDs reads kb_ontology_terms_fts for search_terms only.
// Callers keep the LIKE scan when this returns no ids. Context cancellation
// still fails the search. An invalid MATCH expression does not.
func (s *SQLiteStore) ontologySearchFTSTermIDs(ctx context.Context, opts OntologyReadOptions, matchExpr string, limit int) ([]string, error) {
	matchExpr = strings.TrimSpace(matchExpr)
	if matchExpr == "" || s == nil || s.db == nil {
		return nil, nil
	}
	if limit <= 0 {
		limit = ontologySearchMaxLimit
	}
	ok, err := tableExists(ctx, s.db, "kb_ontology_terms_fts")
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, nil
	}
	if !ok {
		return nil, nil
	}
	where, args := ontologySourceWhere(opts)
	qargs := make([]any, 0, len(args)+2)
	qargs = append(qargs, matchExpr)
	qargs = append(qargs, args...)
	qargs = append(qargs, limit)
	rows, err := s.db.QueryContext(ctx, `SELECT term_id FROM kb_ontology_terms_fts
		WHERE kb_ontology_terms_fts MATCH ?
		  AND EXISTS (
			SELECT 1 FROM kb_ontology_term_bindings b
			JOIN knowledge_sources s ON s.id = b.source_id
			WHERE b.term_id = kb_ontology_terms_fts.term_id AND `+strings.Join(where, " AND ")+`
		  )
		ORDER BY bm25(kb_ontology_terms_fts)
		LIMIT ?`, qargs...)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if ontologyFTSMatchIgnored(err) {
			return nil, nil
		}
		return nil, err
	}
	defer rows.Close()
	ids := make([]string, 0, limit)
	seen := make(map[string]struct{}, limit)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if ontologyFTSMatchIgnored(err) {
				return nil, nil
			}
			return nil, err
		}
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
	if err := rows.Err(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if ontologyFTSMatchIgnored(err) {
			return nil, nil
		}
		return nil, err
	}
	return ids, nil
}

func ontologyFTSMatchIgnored(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "fts5:") || strings.Contains(msg, "no such table")
}

func (s *SQLiteStore) OntologyGetTerm(ctx context.Context, opts OntologyReadOptions) (OntologyTermList, error) {
	termID := strings.TrimSpace(opts.TermID)
	datasetID := strings.TrimSpace(opts.DatasetID)
	if termID == "" && datasetID == "" {
		return OntologyTermList{}, fmt.Errorf("ontology get requires term_id or dataset_id")
	}
	if s == nil || s.db == nil {
		return OntologyTermList{}, fmt.Errorf("knowledge store is nil")
	}
	ok, err := tableExists(ctx, s.db, "kb_ontology_terms")
	if err != nil || !ok {
		return OntologyTermList{}, err
	}
	where, args := ontologySourceWhere(opts)
	q := `SELECT DISTINCT t.id, t.name, t.normalized_name, t.description, t.status, t.origin, t.synonyms_json, t.edited, t.family_key, COALESCE(t.asset_id, '')
		FROM kb_ontology_terms t
		JOIN kb_ontology_term_bindings b ON b.term_id = t.id
		JOIN knowledge_sources s ON s.id = b.source_id
		WHERE ` + strings.Join(where, " AND ")
	if termID != "" {
		q += ` AND t.id = ?`
		args = append(args, termID)
	}
	if datasetID != "" {
		q += ` AND b.dataset_id = ?`
		args = append(args, datasetID)
	}
	q += ` ORDER BY t.name, t.id`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return OntologyTermList{}, err
	}
	defer rows.Close()
	terms, err := scanOntologyTerms(rows)
	if err != nil {
		return OntologyTermList{}, err
	}
	if err := s.attachVisibleOntologyBindings(ctx, opts, terms); err != nil {
		return OntologyTermList{}, err
	}
	if err := s.attachTermOverlays(ctx, terms); err != nil {
		return OntologyTermList{}, err
	}
	return OntologyTermList{Terms: terms}, nil
}

// OntologyHasActiveDataset reports a visible spreadsheet whose status is active.
// DatasetCount is not this check: it includes disabled tables. A nil or false
// switch returns false and does not log.
func (s *SQLiteStore) OntologyHasActiveDataset(ctx context.Context, opts OntologyReadOptions) bool {
	if s == nil || s.db == nil || !s.DataOntologyEnabled() {
		return false
	}
	ok, err := tableExists(ctx, s.db, "kb_tables")
	if err != nil || !ok {
		return false
	}
	where, args := ontologySourceWhere(opts)
	var one int
	err = s.db.QueryRowContext(ctx, `SELECT 1 FROM kb_tables t
		JOIN knowledge_sources s ON s.id = t.source_id
		WHERE `+strings.Join(where, " AND ")+` AND COALESCE(t.status, 'active') = 'active'
		LIMIT 1`, args...).Scan(&one)
	return err == nil && one == 1
}

func ontologySourceWhere(opts OntologyReadOptions) ([]string, []any) {
	return ontologySourceWhereAlias(opts, "s")
}

func ontologySourceWhereAlias(opts OntologyReadOptions, alias string) ([]string, []any) {
	if strings.TrimSpace(alias) == "" {
		alias = "s"
	}
	where := []string{"1=1"}
	args := make([]any, 0)
	where, args = appendKBSourceFilters(where, args, alias, ownerScope{
		ID: opts.OwnerID, Lineage: opts.OwnerLineage, IncludeEmpty: opts.IncludeEmptyOwner, UseMembership: opts.UseMembership,
	}, opts.TenantID, opts.ProjectPath, opts.SearchScope, nil, nil, false)
	if id := strings.TrimSpace(opts.SourceID); id != "" {
		where = append(where, alias+".id = ?")
		args = append(args, id)
	}
	return where, args
}

func scanOntologyTerms(rows *sql.Rows) ([]OntologyTerm, error) {
	out := make([]OntologyTerm, 0)
	for rows.Next() {
		var term OntologyTerm
		var synonyms string
		var edited int
		if err := rows.Scan(&term.ID, &term.Name, &term.NormalizedName, &term.Description, &term.Status, &term.Origin, &synonyms, &edited, &term.FamilyKey, &term.AssetID); err != nil {
			return nil, err
		}
		term.Edited = edited != 0
		term.Synonyms = decodeOntologySynonyms(synonyms)
		out = append(out, term)
	}
	return out, rows.Err()
}

func decodeOntologySynonyms(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var synonyms []string
	if err := json.Unmarshal([]byte(raw), &synonyms); err != nil {
		return nil
	}
	return synonyms
}

func (s *SQLiteStore) attachVisibleOntologyBindings(ctx context.Context, opts OntologyReadOptions, terms []OntologyTerm) error {
	if len(terms) == 0 {
		return nil
	}
	ids := make([]any, len(terms))
	for i := range terms {
		ids[i] = terms[i].ID
	}
	where, args := ontologySourceWhere(opts)
	args = append(args, ids...)
	rows, err := s.db.QueryContext(ctx, `SELECT b.term_id, b.dataset_id, b.column_id, b.source_id, b.broken,
			COALESCE(t.sheet_name, ''), COALESCE(c.column_name, ''), COALESCE(c.column_key, ''), COALESCE(c.status, '')
		FROM kb_ontology_term_bindings b
		JOIN kb_tables t ON t.id = b.dataset_id
		JOIN kb_columns c ON c.id = b.column_id
		JOIN knowledge_sources s ON s.id = b.source_id
		WHERE `+strings.Join(where, " AND ")+` AND b.term_id IN (`+placeholders(len(terms))+`)
		ORDER BY b.term_id, t.sheet_name, c.column_index`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	byTerm := map[string][]OntologyBinding{}
	for rows.Next() {
		var binding OntologyBinding
		var broken int
		var columnStatus string
		if err := rows.Scan(&binding.TermID, &binding.DatasetID, &binding.ColumnID, &binding.SourceID, &broken, &binding.SheetName, &binding.ColumnName, &binding.ColumnKey, &columnStatus); err != nil {
			return err
		}
		binding.Broken = broken != 0 || columnStatus == spreadsheetStatusDisabled
		byTerm[binding.TermID] = append(byTerm[binding.TermID], binding)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i := range terms {
		terms[i].Bindings = byTerm[terms[i].ID]
	}
	return nil
}
