package knowledge

import (
	"context"
	"path/filepath"
	"testing"
)

func TestDataOntologySchemaStaysAbsentWhileSwitchIsOff(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "knowledge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if store.DataOntologyEnabled() {
		t.Fatal("new store enabled ontology")
	}
	if err := ensureDataOntologySchema(ctx, store.db, false); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"kb_ontology_terms", "kb_ontology_term_bindings", "kb_ontology_joins", "kb_ontology_metrics", "kb_ontology_compiles", "kb_ontology_suppressions", "kb_ontology_terms_fts", "kb_ontology_published_baselines"} {
		ok, err := tableExists(ctx, store.db, name)
		if err != nil {
			t.Fatal(err)
		}
		if ok {
			t.Fatalf("%s was created while the switch is off", name)
		}
	}
	if err := store.SetDataOntologyEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	ok, err := tableExists(ctx, store.db, "kb_ontology_terms")
	if err != nil || !ok {
		t.Fatalf("terms table exists=%v err=%v", ok, err)
	}
	baseline, err := tableExists(ctx, store.db, "kb_ontology_published_baselines")
	if err != nil || baseline {
		t.Fatalf("baseline table exists=%v err=%v", baseline, err)
	}
	if err := store.SetDataOntologyEnabled(ctx, false); err != nil {
		t.Fatal(err)
	}
	ok, err = tableExists(ctx, store.db, "kb_ontology_terms")
	if err != nil || !ok {
		t.Fatalf("turning the switch off dropped the working tables: exists=%v err=%v", ok, err)
	}
}

func TestOntologyReadHidesOtherUsersAndMarksDisabledBindings(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "sales.csv")
	writeTestFile(t, path, "姓名,部门,金额\n张三,法务,10\n")
	store, err := NewSQLiteStore(filepath.Join(dir, "knowledge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.SetDataOntologyEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	store.SetDesktopOwnerStamp(desktopMembershipUser)
	importCSVFile(t, store, path)
	sourceID := spreadsheetSourceID(t, store.db)
	cols := loadSpreadsheetColumns(t, store.db, sourceID)
	var amount, dept spreadsheetColumnIdentity
	for _, col := range cols {
		if col.raw == "金额" {
			amount = col
		}
		if col.raw == "部门" {
			dept = col
		}
	}
	if amount.id == "" || dept.id == "" {
		t.Fatalf("columns = %#v", cols)
	}
	now := formatTime(parseTime("2026-11-30T00:00:00Z"))
	if _, err := store.db.ExecContext(ctx, `INSERT INTO kb_ontology_terms
		(id, owner_key, tenant_id, family_key, name, normalized_name, synonyms_json, description, status, origin, edited, created_at, updated_at)
		VALUES ('kont_amount', ?, '', 'fam', '销售额', '销售额', '["营收"]', '金额合计', 'suggested', 'header_fallback', 0, ?, ?)`,
		desktopMembershipUser, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `INSERT INTO kb_ontology_term_bindings
		(term_id, dataset_id, column_id, source_id, broken) VALUES ('kont_amount', ?, ?, ?, 0)`,
		amount.tableID, dept.id, sourceID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `INSERT INTO kb_ontology_metrics
		(id, term_id, dataset_id, name, normalized_name, grain_json, expr_json, status, created_at, updated_at)
		VALUES ('konm_amount', 'kont_amount', ?, '销售额', '销售额', '{"group_by":[]}', '{}', 'confirmed', ?, ?)`,
		amount.tableID, now, now); err != nil {
		t.Fatal(err)
	}
	owner := OntologyReadOptions{OwnerID: desktopMembershipUser, UseMembership: true, OwnerLineage: true}
	ready, err := store.OntologyReadiness(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	if !ready.Enabled || ready.DatasetCount < 1 || ready.ConfirmedMetrics != 1 {
		t.Fatalf("readiness = %#v", ready)
	}
	other, err := store.OntologyGetTerm(ctx, OntologyReadOptions{OwnerID: "alice", UseMembership: true, TermID: "kont_amount"})
	if err != nil {
		t.Fatal(err)
	}
	if len(other.Terms) != 0 {
		t.Fatalf("other user saw %#v", other.Terms)
	}
	found, err := store.OntologySearchTerms(ctx, OntologyReadOptions{OwnerID: desktopMembershipUser, UseMembership: true, OwnerLineage: true, Query: "销售额"})
	if err != nil {
		t.Fatal(err)
	}
	if len(found.Terms) != 1 || found.Terms[0].ID != "kont_amount" || len(found.Terms[0].Synonyms) != 1 {
		t.Fatalf("search = %#v", found.Terms)
	}
	writeTestFile(t, path, "姓名,金额\n张三,11\n")
	importCSVFile(t, store, path)
	got, err := store.OntologyGetTerm(ctx, OntologyReadOptions{OwnerID: desktopMembershipUser, UseMembership: true, OwnerLineage: true, TermID: "kont_amount"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Terms) != 1 || len(got.Terms[0].Bindings) != 1 {
		t.Fatalf("term after disable = %#v", got.Terms)
	}
	binding := got.Terms[0].Bindings[0]
	if binding.ColumnID != dept.id || !binding.Broken {
		t.Fatalf("binding was retargeted or not broken: %#v", binding)
	}
	var stored int
	if err := store.db.QueryRow(`SELECT broken FROM kb_ontology_term_bindings WHERE column_id = ?`, dept.id).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != 1 {
		t.Fatalf("stored broken = %d", stored)
	}
}
