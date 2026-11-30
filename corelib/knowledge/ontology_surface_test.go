package knowledge

import (
	"context"
	"path/filepath"
	"testing"
)

func TestOntologySurfaceHasActiveDataset(t *testing.T) {
	store := ontologyTestStore(t)
	if store.OntologyHasActiveDataset(context.Background(), OntologyReadOptions{}) {
		t.Fatal("an empty store reported an active dataset")
	}

	if err := store.SetDataOntologyEnabled(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "amount.csv")
	writeTestFile(t, path, "金额\n10\n10\n")
	importCSVFile(t, store, path)
	if store.OntologyHasActiveDataset(context.Background(), OntologyReadOptions{}) {
		t.Fatal("switch off still reported an active dataset")
	}

	if err := store.SetDataOntologyEnabled(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if !store.OntologyHasActiveDataset(context.Background(), OntologyReadOptions{}) {
		t.Fatal("re-enabling the switch did not see the imported table")
	}
	if _, err := store.db.Exec(`UPDATE kb_tables SET status='disabled'`); err != nil {
		t.Fatal(err)
	}
	if store.OntologyHasActiveDataset(context.Background(), OntologyReadOptions{}) {
		t.Fatal("a disabled table still counted as active")
	}
}
