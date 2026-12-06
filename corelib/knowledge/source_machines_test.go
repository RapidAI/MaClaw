package knowledge

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

func newMachineTestStore(t *testing.T) *SQLiteStore {
	t.Helper()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "knowledge.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

// A note has to say which computer it was written on: the person may have
// several, each on its own network, and a note that names an intranet
// address only means something on the computer it was written on.
func TestSaveTextStampsTheComputerOfTheStore(t *testing.T) {
	ctx := context.Background()
	store := newMachineTestStore(t)
	store.SetMachineID("m_desktop")

	source, err := store.SaveText(ctx, TextSaveRequest{Text: "the intranet box lives at 192.168.1.155", Title: "intranet note"})
	if err != nil {
		t.Fatalf("SaveText: %v", err)
	}
	if source.MachineID != "m_desktop" {
		t.Fatalf("saved source machine = %q, want m_desktop", source.MachineID)
	}

	listed, err := store.ListSources(ctx, ListSourcesOptions{Limit: 10, Status: "all"})
	if err != nil {
		t.Fatalf("ListSources: %v", err)
	}
	if len(listed) != 1 {
		t.Fatalf("listed %d sources, want 1", len(listed))
	}
	if listed[0].MachineID != "m_desktop" {
		t.Fatalf("listed source machine = %q, want m_desktop", listed[0].MachineID)
	}

	fetched, err := store.GetSource(ctx, source.ID)
	if err != nil {
		t.Fatalf("GetSource: %v", err)
	}
	if fetched.MachineID != "m_desktop" {
		t.Fatalf("fetched source machine = %q, want m_desktop", fetched.MachineID)
	}
}

// The cloud library is not on one of the person's computers, so a note the
// cloud holds on its own names no computer.
func TestCloudStoreNamesNoComputer(t *testing.T) {
	ctx := context.Background()
	store := newMachineTestStore(t)

	source, err := store.SaveText(ctx, TextSaveRequest{Text: "a note the cloud made", Title: "cloud note"})
	if err != nil {
		t.Fatalf("SaveText: %v", err)
	}
	if source.MachineID != "" {
		t.Fatalf("cloud source machine = %q, want empty", source.MachineID)
	}
}

// A hit has to name the computer its library lives on, or a bot cannot tell
// a note about the machine in front of the person from a note about another
// one of their computers.
func TestSearchNamesTheComputerOfTheHit(t *testing.T) {
	ctx := context.Background()
	store := newMachineTestStore(t)
	store.SetMachineID("m_desktop")

	if _, err := store.SaveText(ctx, TextSaveRequest{Text: "the api2 server build notes", Title: "api2"}); err != nil {
		t.Fatalf("SaveText: %v", err)
	}
	results, err := store.Search(ctx, SearchOptions{Query: "api2", Limit: 8})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(results) == 0 {
		t.Fatalf("expected a hit for api2, got none")
	}
	for _, result := range results {
		if result.Source.MachineID != "m_desktop" {
			t.Fatalf("hit machine = %q, want m_desktop", result.Source.MachineID)
		}
	}
}

// A note that arrives from another computer keeps that computer.
func TestImportPackageKeepsTheComputerOfTheNote(t *testing.T) {
	ctx := context.Background()
	store := newMachineTestStore(t)
	store.SetMachineID("m_desktop")

	result := ImportPackageSources(ctx, store, []PackageSource{{
		Kind:      "text",
		Title:     "note from the other computer",
		Content:   "the intranet box lives at 192.168.1.155",
		MachineID: "m_other",
	}}, PackageImportOptions{})
	if result.Imported != 1 {
		t.Fatalf("imported = %d, want 1 (result %#v)", result.Imported, result)
	}

	listed, err := store.ListSources(ctx, ListSourcesOptions{Limit: 10, Status: "all"})
	if err != nil {
		t.Fatalf("ListSources: %v", err)
	}
	if len(listed) != 1 {
		t.Fatalf("listed %d sources, want 1", len(listed))
	}
	if listed[0].MachineID != "m_other" {
		t.Fatalf("imported source machine = %q, want m_other", listed[0].MachineID)
	}
}

// The first computer that names a note wins. A note that was synced from
// another computer keeps that computer when the person saves the same text
// again on the machine in front of them.
func TestResaveKeepsTheComputerOfTheNote(t *testing.T) {
	ctx := context.Background()
	store := newMachineTestStore(t)
	store.SetMachineID("m_desktop")

	first, err := store.SaveText(ctx, TextSaveRequest{Text: "shared note body", Title: "shared", MachineID: "m_other"})
	if err != nil {
		t.Fatalf("first SaveText: %v", err)
	}
	second, err := store.SaveText(ctx, TextSaveRequest{Text: "shared note body", Title: "shared"})
	if err != nil {
		t.Fatalf("second SaveText: %v", err)
	}
	if second.ID != first.ID {
		t.Fatalf("resave created a new source %q, want %q", second.ID, first.ID)
	}
	if second.MachineID != "m_other" {
		t.Fatalf("resaved source machine = %q, want m_other", second.MachineID)
	}

	machines, err := store.SourceMachines(ctx, []string{first.ID})
	if err != nil {
		t.Fatalf("SourceMachines: %v", err)
	}
	if machines[first.ID] != "m_other" {
		t.Fatalf("stored machine = %q, want m_other", machines[first.ID])
	}
}

// The notes that were in the library before any computer was recorded were
// written on this computer: the library lives here, and nothing said
// otherwise.
func TestStampUnnamedSourcesNamesTheOlderNotes(t *testing.T) {
	ctx := context.Background()
	store := newMachineTestStore(t)

	if _, err := store.SaveText(ctx, TextSaveRequest{Text: "a note from before", Title: "old"}); err != nil {
		t.Fatalf("SaveText: %v", err)
	}
	stamped, err := store.StampUnnamedSources(ctx, "m_desktop")
	if err != nil {
		t.Fatalf("StampUnnamedSources: %v", err)
	}
	if stamped != 1 {
		t.Fatalf("stamped %d notes, want 1", stamped)
	}
	listed, err := store.ListSources(ctx, ListSourcesOptions{Limit: 10, Status: "all"})
	if err != nil {
		t.Fatalf("ListSources: %v", err)
	}
	if len(listed) != 1 || listed[0].MachineID != "m_desktop" {
		t.Fatalf("older note machine = %#v, want m_desktop", listed)
	}

	// Once per library: a note that arrives later from the cloud without a
	// computer keeps saying that its origin is unknown.
	stamped, err = store.StampUnnamedSources(ctx, "m_desktop")
	if err != nil {
		t.Fatalf("second StampUnnamedSources: %v", err)
	}
	if stamped != 0 {
		t.Fatalf("second backfill stamped %d notes, want 0", stamped)
	}
}

// A note that arrives from a computer which cannot say which computer
// wrote it keeps saying that its origin is unknown. The computer that
// receives it must not claim a note it knows nothing about: a note that
// mentions an intranet address is only reachable from the computer it was
// written on.
func TestImportedNoteWithoutMachineKeepsItsOriginUnknown(t *testing.T) {
	ctx := context.Background()
	store := newMachineTestStore(t)
	store.SetMachineID("m_receiver")

	result := ImportPackageSources(ctx, store, []PackageSource{{
		Kind:    "text",
		Title:   "note from a computer that cannot stamp",
		Content: "the intranet box lives at 192.168.1.155",
	}}, PackageImportOptions{})
	if result.Imported != 1 {
		t.Fatalf("imported = %d, want 1", result.Imported)
	}
	listed, err := store.ListSources(ctx, ListSourcesOptions{Limit: 10, Status: "all"})
	if err != nil {
		t.Fatalf("ListSources: %v", err)
	}
	if len(listed) != 1 {
		t.Fatalf("listed %d sources, want 1", len(listed))
	}
	if listed[0].MachineID != "" {
		t.Fatalf("imported note machine = %q, want empty (the origin is unknown)", listed[0].MachineID)
	}
}

// A note that says where it was written corrects a wrong attribution. The
// person may have several computers, and the note has to name the one it
// was written on even when it first arrived without that name.
func TestImportedNoteWithMachineCorrectsAWrongAttribution(t *testing.T) {
	ctx := context.Background()
	store := newMachineTestStore(t)
	store.SetMachineID("m_receiver")

	// The note first arrives without a computer: the computer that receives
	// it may only guess, and a guess is not a fact.
	if _, err := store.SaveText(ctx, TextSaveRequest{
		Text:  "the intranet box lives at 192.168.1.155",
		Title: "intranet note",
	}); err != nil {
		t.Fatalf("SaveText: %v", err)
	}

	// Then its origin becomes known.
	result := ImportPackageSources(ctx, store, []PackageSource{{
		Kind:      "text",
		Title:     "intranet note",
		Content:   "the intranet box lives at 192.168.1.155",
		MachineID: "m_origin",
	}}, PackageImportOptions{})
	if result.Imported != 1 {
		t.Fatalf("imported = %d, want 1 (result %#v)", result.Imported, result)
	}
	listed, err := store.ListSources(ctx, ListSourcesOptions{Limit: 10, Status: "all"})
	if err != nil {
		t.Fatalf("ListSources: %v", err)
	}
	if len(listed) != 1 {
		t.Fatalf("listed %d sources, want 1", len(listed))
	}
	if listed[0].MachineID != "m_origin" {
		t.Fatalf("note machine = %q, want m_origin", listed[0].MachineID)
	}
}

// A note this computer wrote keeps its computer when it is saved again
// here: a later save on another computer does not rewrite where it came
// from.
func TestLocalResaveKeepsTheComputerOfTheNote(t *testing.T) {
	ctx := context.Background()
	store := newMachineTestStore(t)
	store.SetMachineID("m_desktop")

	first, err := store.SaveText(ctx, TextSaveRequest{Text: "shared note body", Title: "shared"})
	if err != nil {
		t.Fatalf("first SaveText: %v", err)
	}
	if first.MachineID != "m_desktop" {
		t.Fatalf("first save machine = %q, want m_desktop", first.MachineID)
	}
	second, err := store.SaveText(ctx, TextSaveRequest{Text: "shared note body", Title: "shared"})
	if err != nil {
		t.Fatalf("second SaveText: %v", err)
	}
	if second.ID != first.ID {
		t.Fatalf("resave created a new source %q, want %q", second.ID, first.ID)
	}
	if second.MachineID != "m_desktop" {
		t.Fatalf("resaved source machine = %q, want m_desktop", second.MachineID)
	}
}

// A note that arrives without a computer keeps saying that its origin is
// unknown, even when the person saves the same text on the computer in
// front of them. The receiving computer must not claim a note it knows
// nothing about: a note that mentions an intranet address is only
// reachable from the computer it was written on.
func TestImportedNoteWithoutMachineIsNotClaimedWhenSavedHere(t *testing.T) {
	ctx := context.Background()
	store := newMachineTestStore(t)
	store.SetMachineID("m_receiver")

	result := ImportPackageSources(ctx, store, []PackageSource{{
		Kind:    "text",
		Title:   "note from a computer that cannot stamp",
		Content: "the intranet box lives at 192.168.1.155",
	}}, PackageImportOptions{})
	if result.Imported != 1 {
		t.Fatalf("imported = %d, want 1 (result %#v)", result.Imported, result)
	}

	// The same text is saved here. The note was not written here: it came
	// from a computer that could not say which one wrote it.
	saved, err := store.SaveText(ctx, TextSaveRequest{
		Text:  "the intranet box lives at 192.168.1.155",
		Title: "intranet note",
	})
	if err != nil {
		t.Fatalf("SaveText: %v", err)
	}
	if saved.MachineID != "" {
		t.Fatalf("saved note machine = %q, want empty (the origin is unknown)", saved.MachineID)
	}

	listed, err := store.ListSources(ctx, ListSourcesOptions{Limit: 10, Status: "all"})
	if err != nil {
		t.Fatalf("ListSources: %v", err)
	}
	if len(listed) != 1 {
		t.Fatalf("listed %d sources, want 1", len(listed))
	}
	if listed[0].MachineID != "" {
		t.Fatalf("listed note machine = %q, want empty (the origin is unknown)", listed[0].MachineID)
	}
}

// A note whose origin becomes known is corrected, even when it first
// arrived without a computer and nobody claimed it in the meantime.
func TestImportedNoteWithoutMachineIsCorrectedByAKnownOrigin(t *testing.T) {
	ctx := context.Background()
	store := newMachineTestStore(t)
	store.SetMachineID("m_receiver")

	result := ImportPackageSources(ctx, store, []PackageSource{{
		Kind:    "text",
		Title:   "note from a computer that cannot stamp",
		Content: "the intranet box lives at 192.168.1.155",
	}}, PackageImportOptions{})
	if result.Imported != 1 {
		t.Fatalf("imported = %d, want 1 (result %#v)", result.Imported, result)
	}

	result = ImportPackageSources(ctx, store, []PackageSource{{
		Kind:      "text",
		Title:     "note from a computer that cannot stamp",
		Content:   "the intranet box lives at 192.168.1.155",
		MachineID: "m_origin",
	}}, PackageImportOptions{})
	if result.Imported != 1 {
		t.Fatalf("second imported = %d, want 1 (result %#v)", result.Imported, result)
	}

	listed, err := store.ListSources(ctx, ListSourcesOptions{Limit: 10, Status: "all"})
	if err != nil {
		t.Fatalf("ListSources: %v", err)
	}
	if len(listed) != 1 {
		t.Fatalf("listed %d sources, want 1", len(listed))
	}
	if listed[0].MachineID != "m_origin" {
		t.Fatalf("note machine = %q, want m_origin", listed[0].MachineID)
	}
}

// A note this computer wrote keeps its computer when the same note arrives
// from a computer that cannot say where it was written. A concrete origin
// is better than no answer, and only a known origin may correct it.
func TestLocalNoteKeepsThisComputerWhenAnUnknownNoteArrives(t *testing.T) {
	ctx := context.Background()
	store := newMachineTestStore(t)
	store.SetMachineID("m_desktop")

	if _, err := store.SaveText(ctx, TextSaveRequest{Text: "a note written here", Title: "mine"}); err != nil {
		t.Fatalf("SaveText: %v", err)
	}
	result := ImportPackageSources(ctx, store, []PackageSource{{
		Kind:    "text",
		Title:   "the same note from a computer that cannot stamp",
		Content: "a note written here",
	}}, PackageImportOptions{})
	if result.Imported != 1 {
		t.Fatalf("imported = %d, want 1 (result %#v)", result.Imported, result)
	}

	listed, err := store.ListSources(ctx, ListSourcesOptions{Limit: 10, Status: "all"})
	if err != nil {
		t.Fatalf("ListSources: %v", err)
	}
	if len(listed) != 1 {
		t.Fatalf("listed %d sources, want 1", len(listed))
	}
	if listed[0].MachineID != "m_desktop" {
		t.Fatalf("note machine = %q, want m_desktop", listed[0].MachineID)
	}
}

// A page that arrives without a computer is not claimed by the computer
// that receives it either.
func TestImportedURLWithoutMachineIsNotClaimedWhenSavedHere(t *testing.T) {
	ctx := context.Background()
	store := newMachineTestStore(t)
	store.SetMachineID("m_receiver")

	const page = "<html><body><p>the intranet box lives at 192.168.1.155</p></body></html>"
	first, err := store.SaveURL(ctx, URLSaveRequest{
		URL:            "https://example.com/intranet-note",
		PrefetchedHTML: page,
		MachineKnown:   true,
	})
	if err != nil {
		t.Fatalf("SaveURL: %v", err)
	}
	if first.MachineID != "" {
		t.Fatalf("first save machine = %q, want empty (the origin is unknown)", first.MachineID)
	}

	second, err := store.SaveURL(ctx, URLSaveRequest{
		URL:            "https://example.com/intranet-note",
		PrefetchedHTML: page,
	})
	if err != nil {
		t.Fatalf("second SaveURL: %v", err)
	}
	if second.ID != first.ID {
		t.Fatalf("second save created a new source %q, want %q", second.ID, first.ID)
	}
	if second.MachineID != "" {
		t.Fatalf("second save machine = %q, want empty (the origin is unknown)", second.MachineID)
	}
}

// A library holds thousands of notes, and the machine of every one of them
// is read in one go. The ids are asked for in batches, so a library larger
// than one statement still answers for every note.
func TestSourceMachinesAnswersForALargeLibrary(t *testing.T) {
	ctx := context.Background()
	store := newMachineTestStore(t)

	const notes = 1200
	ids := make([]string, 0, notes)
	for i := 0; i < notes; i++ {
		id := fmt.Sprintf("ksrc_%04d", i)
		ids = append(ids, id)
		now := formatTime(time.Now().UTC())
		if _, err := store.db.ExecContext(ctx, `INSERT INTO knowledge_sources (id, kind, uri, title, fetched_at, content_hash, status, created_at, updated_at)
			VALUES (?, 'text', ?, ?, ?, ?, 'parsed', ?, ?)`,
			id, "knowledge://text/"+id, "note "+id, now, "hash_"+id, now, now); err != nil {
			t.Fatalf("insert source: %v", err)
		}
		if _, err := store.db.ExecContext(ctx, `INSERT INTO knowledge_source_machines (source_id, machine_id, updated_at) VALUES (?, ?, ?)`,
			id, fmt.Sprintf("m_%04d", i), formatTime(time.Now().UTC())); err != nil {
			t.Fatalf("insert machine: %v", err)
		}
	}

	machines, err := store.SourceMachines(ctx, ids)
	if err != nil {
		t.Fatalf("SourceMachines: %v", err)
	}
	if len(machines) != notes {
		t.Fatalf("got %d machines, want %d", len(machines), notes)
	}
	for i, id := range ids {
		if machines[id] != fmt.Sprintf("m_%04d", i) {
			t.Fatalf("machine of %s = %q, want m_%04d", id, machines[id], i)
		}
	}
}
