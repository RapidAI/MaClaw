package guiapp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/knowledge"
)

// The computer this app runs on names every note it holds. The id is the one
// the Hub knows this computer by, and the one a bot passes as machine= to
// address it.
func TestKnowledgeMachineIDUsesTheMachineIDOfThisComputer(t *testing.T) {
	app := &App{
		testHomeDir:      t.TempDir(),
		configCacheValid: true,
		configCache:      corelib.AppConfig{RemoteMachineID: "m_desktop", RemoteClientID: "u_viewer"},
	}
	if got := app.knowledgeMachineID(); got != "m_desktop" {
		t.Fatalf("knowledgeMachineID = %q, want m_desktop", got)
	}
}

// An app that was never registered with a Hub still runs on one computer.
func TestKnowledgeMachineIDFallsBackToTheViewerID(t *testing.T) {
	app := &App{
		testHomeDir:      t.TempDir(),
		configCacheValid: true,
		configCache:      corelib.AppConfig{RemoteClientID: "u_viewer"},
	}
	if got := app.knowledgeMachineID(); got != "u_viewer" {
		t.Fatalf("knowledgeMachineID = %q, want u_viewer", got)
	}
}

// A note saved on this computer names this computer, and the package the
// app syncs to the cloud carries that name with it.
func TestKnowledgePackageCarriesTheComputerOfEveryNote(t *testing.T) {
	ctx := context.Background()
	app := &App{
		testHomeDir:      t.TempDir(),
		configCacheValid: true,
		configCache:      corelib.AppConfig{RemoteMachineID: "m_desktop"},
	}
	store, err := app.openKnowledgeStore()
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	source, err := store.SaveText(ctx, knowledge.TextSaveRequest{
		Text:  "the intranet box lives at 192.168.1.155",
		Title: "intranet note",
	})
	if err != nil {
		t.Fatalf("SaveText: %v", err)
	}
	if source.MachineID != "m_desktop" {
		t.Fatalf("saved source machine = %q, want m_desktop", source.MachineID)
	}

	sources, err := store.ListSources(ctx, knowledge.ListSourcesOptions{Limit: 10, Status: "all"})
	if err != nil {
		t.Fatalf("ListSources: %v", err)
	}
	pkg, _, err := buildGUIKnowledgePackage(ctx, store, app.peekConfigOrEmpty(), "Knowledge Sync", "test", sources, false, false)
	if err != nil {
		t.Fatalf("buildGUIKnowledgePackage: %v", err)
	}
	if len(pkg.Sources) != 1 {
		t.Fatalf("package has %d sources, want 1", len(pkg.Sources))
	}
	if pkg.Sources[0].MachineID != "m_desktop" {
		t.Fatalf("package source machine = %q, want m_desktop", pkg.Sources[0].MachineID)
	}
}

// A note that arrives from another computer keeps that computer when it is
// imported here.
func TestKnowledgeImportKeepsTheComputerOfTheNote(t *testing.T) {
	ctx := context.Background()
	app := &App{
		testHomeDir:      t.TempDir(),
		configCacheValid: true,
		configCache:      corelib.AppConfig{RemoteMachineID: "m_desktop"},
	}
	store, err := app.openKnowledgeStore()
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	result := knowledge.ImportPackageSources(ctx, store, []knowledge.PackageSource{{
		Kind:      "text",
		Title:     "note from the other computer",
		Content:   "the intranet box lives at 192.168.1.155",
		MachineID: "m_other",
	}}, knowledge.PackageImportOptions{})
	if result.Imported != 1 {
		t.Fatalf("imported = %d, want 1 (result %#v)", result.Imported, result)
	}

	sources, err := store.ListSources(ctx, knowledge.ListSourcesOptions{Limit: 10, Status: "all"})
	if err != nil {
		t.Fatalf("ListSources: %v", err)
	}
	if len(sources) != 1 {
		t.Fatalf("listed %d sources, want 1", len(sources))
	}
	if sources[0].MachineID != "m_other" {
		t.Fatalf("imported source machine = %q, want m_other", sources[0].MachineID)
	}
}

// The notes that were in this library before any computer was recorded were
// written on this computer, and the library says so once the app opens it.
func TestKnowledgeStoreNamesTheOlderNotesOfThisComputer(t *testing.T) {
	ctx := context.Background()
	app := &App{
		testHomeDir:      t.TempDir(),
		configCacheValid: true,
		configCache:      corelib.AppConfig{RemoteMachineID: "m_desktop"},
	}
	// Write a note the way the library looked before any computer was
	// recorded: a store that does not name this computer.
	old, err := knowledge.NewSQLiteStore(app.knowledgeDBPath())
	if err != nil {
		t.Fatalf("open old store: %v", err)
	}
	if _, err := old.SaveText(ctx, knowledge.TextSaveRequest{
		Text:  "the intranet box lives at 192.168.1.155",
		Title: "intranet note",
	}); err != nil {
		t.Fatalf("SaveText: %v", err)
	}
	if err := old.Close(); err != nil {
		t.Fatalf("close old store: %v", err)
	}

	store, err := app.openKnowledgeStore()
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()
	sources, err := store.ListSources(ctx, knowledge.ListSourcesOptions{Limit: 10, Status: "all"})
	if err != nil {
		t.Fatalf("ListSources: %v", err)
	}
	if len(sources) != 1 {
		t.Fatalf("listed %d sources, want 1", len(sources))
	}
	if sources[0].MachineID != "m_desktop" {
		t.Fatalf("older note machine = %q, want m_desktop", sources[0].MachineID)
	}
}

// The machine of a note travels in the package under machine_id. A side
// that does not know the field drops the machine silently, so the field
// name is pinned here.
func TestKnowledgePackageSourceCarriesTheMachineOnTheWire(t *testing.T) {
	data, err := json.Marshal(guiKnowledgePackageSource{ID: "ksrc_1", Title: "note", MachineID: "m_desktop"})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !strings.Contains(string(data), "\"machine_id\":\"m_desktop\"") {
		t.Fatalf("package source json = %s, want machine_id", data)
	}

	var back guiKnowledgePackageSource
	if err := json.Unmarshal([]byte(`{"id":"ksrc_1","machine_id":"m_other"}`), &back); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if back.MachineID != "m_other" {
		t.Fatalf("machine = %q, want m_other", back.MachineID)
	}
}
