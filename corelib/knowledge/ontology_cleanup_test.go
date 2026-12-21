package knowledge

import "testing"

func TestSQLiteStoreCloseClearsOntologyGenerations(t *testing.T) {
	store := &SQLiteStore{dbPath: t.TempDir() + "/kb.db"}
	gen, ctx := store.bumpOntologyGeneration("src-1")
	if gen == 0 {
		t.Fatal("expected non-zero ontology generation")
	}
	key := store.dbPath + "\nsrc-1"
	if _, ok := ontologyGens.Load(key); !ok {
		t.Fatal("expected ontologyGens entry before Close")
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, ok := ontologyGens.Load(key); ok {
		t.Fatal("ontologyGens retained entry after SQLiteStore.Close")
	}
	if ctx.Err() == nil {
		t.Fatal("ontology generation context was not cancelled on Close")
	}
}
