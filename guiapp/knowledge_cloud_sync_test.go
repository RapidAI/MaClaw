package guiapp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/knowledge"
)

// The cloud knowledge mirror, write side.
//
// A note that is written or changed on the person's own computer is
// published to the Hub on its own: nobody presses anything, the next cycle
// (or the kick right after the write) does it. Only the notes that changed
// travel, and a note the person deleted says so.

type knowledgeCloudTestHub struct {
	mu        sync.Mutex
	published []knowledgeCloudSyncEnvelope
	server    *httptest.Server
}

func newKnowledgeCloudTestHub(t *testing.T) *knowledgeCloudTestHub {
	t.Helper()
	hub := &knowledgeCloudTestHub{}
	hub.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut || r.URL.Path != knowledgeCloudSyncPath {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var env knowledgeCloudSyncEnvelope
		if err := json.NewDecoder(r.Body).Decode(&env); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		hub.mu.Lock()
		hub.published = append(hub.published, env)
		hub.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"digest":"sha256:test","source_count":1}`))
	}))
	t.Cleanup(hub.server.Close)
	return hub
}

func (h *knowledgeCloudTestHub) envelopes() []knowledgeCloudSyncEnvelope {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]knowledgeCloudSyncEnvelope, len(h.published))
	copy(out, h.published)
	return out
}

func newKnowledgeCloudTestApp(t *testing.T, hub *knowledgeCloudTestHub) *App {
	t.Helper()
	return &App{
		testHomeDir:      t.TempDir(),
		configCacheValid: true,
		configCache: corelib.AppConfig{
			RemoteHubURL:      hub.server.URL,
			RemoteViewerToken: "viewer-token",
			RemoteUserID:      "user-a",
			RemoteTenantID:    "tenant-a",
			RemoteMachineID:   "m_macmini",
		},
	}
}

// A note that is written on the person's computer reaches the Hub by itself,
// and it says which computer it was written on.
func TestKnowledgeCloudSyncPublishesANewNoteWithoutBeingAsked(t *testing.T) {
	hub := newKnowledgeCloudTestHub(t)
	app := newKnowledgeCloudTestApp(t, hub)

	if _, err := app.KnowledgeSaveText(knowledge.TextSaveRequest{
		Text:  "the intranet box lives at 192.168.1.155",
		Title: "macmini",
	}); err != nil {
		t.Fatalf("save note: %v", err)
	}
	app.publishKnowledgeCloudChanges()

	envelopes := hub.envelopes()
	if len(envelopes) != 1 {
		t.Fatalf("published %d times, want 1", len(envelopes))
	}
	env := envelopes[0]
	if len(env.Package.Sources) != 1 {
		t.Fatalf("published %d sources, want 1", len(env.Package.Sources))
	}
	source := env.Package.Sources[0]
	if source.Title != "macmini" {
		t.Fatalf("published title = %q", source.Title)
	}
	if !strings.Contains(source.Content, "192.168.1.155") {
		t.Fatalf("published content = %q", source.Content)
	}
	// The note names the computer it was written on: a bot that finds it
	// has to know which machine it belongs to.
	if source.MachineID != "m_macmini" {
		t.Fatalf("published machine = %q, want m_macmini", source.MachineID)
	}
	if env.MachineID != "m_macmini" {
		t.Fatalf("published envelope machine = %q", env.MachineID)
	}
}

// Only what changed travels. A note that did not change is not published
// again, and the second publish carries only the new note.
func TestKnowledgeCloudSyncPublishesOnlyWhatChanged(t *testing.T) {
	hub := newKnowledgeCloudTestHub(t)
	app := newKnowledgeCloudTestApp(t, hub)

	if _, err := app.KnowledgeSaveText(knowledge.TextSaveRequest{Text: "first note", Title: "first"}); err != nil {
		t.Fatalf("save first note: %v", err)
	}
	app.publishKnowledgeCloudChanges()
	if got := len(hub.envelopes()); got != 1 {
		t.Fatalf("published %d times, want 1", got)
	}

	// Nothing changed: nothing is published.
	app.publishKnowledgeCloudChanges()
	if got := len(hub.envelopes()); got != 1 {
		t.Fatalf("published %d times after an idle cycle, want 1", got)
	}

	if _, err := app.KnowledgeSaveText(knowledge.TextSaveRequest{Text: "second note", Title: "second"}); err != nil {
		t.Fatalf("save second note: %v", err)
	}
	app.publishKnowledgeCloudChanges()
	envelopes := hub.envelopes()
	if len(envelopes) != 2 {
		t.Fatalf("published %d times, want 2", len(envelopes))
	}
	delta := envelopes[1]
	if len(delta.Package.Sources) != 1 {
		t.Fatalf("second publish carried %d sources, want 1", len(delta.Package.Sources))
	}
	if delta.Package.Sources[0].Title != "second" {
		t.Fatalf("second publish carried %q", delta.Package.Sources[0].Title)
	}
}

// A note the person deleted must not keep answering the bot.
func TestKnowledgeCloudSyncSaysWhichNotesWentAway(t *testing.T) {
	hub := newKnowledgeCloudTestHub(t)
	app := newKnowledgeCloudTestApp(t, hub)

	saved, err := app.KnowledgeSaveText(knowledge.TextSaveRequest{Text: "a note that goes away", Title: "temporary"})
	if err != nil {
		t.Fatalf("save note: %v", err)
	}
	app.publishKnowledgeCloudChanges()
	if got := len(hub.envelopes()); got != 1 {
		t.Fatalf("published %d times, want 1", got)
	}

	store, err := app.openKnowledgeStore()
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	if err := store.DeleteSource(app.knowledgeContext(), saved.ID); err != nil {
		_ = store.Close()
		t.Fatalf("delete source: %v", err)
	}
	_ = store.Close()

	app.publishKnowledgeCloudChanges()
	envelopes := hub.envelopes()
	if len(envelopes) != 2 {
		t.Fatalf("published %d times, want 2", len(envelopes))
	}
	removed := envelopes[1].RemovedSourceIDs
	if len(removed) != 1 || removed[0] != saved.ID {
		t.Fatalf("removed_source_ids = %v, want [%s]", removed, saved.ID)
	}
}

// A note that is disabled is not published: the bot must not answer with a
// note the person turned off.
func TestKnowledgeCloudSyncSkipsDisabledNotes(t *testing.T) {
	hub := newKnowledgeCloudTestHub(t)
	app := newKnowledgeCloudTestApp(t, hub)

	saved, err := app.KnowledgeSaveText(knowledge.TextSaveRequest{Text: "switched off", Title: "off"})
	if err != nil {
		t.Fatalf("save note: %v", err)
	}
	app.publishKnowledgeCloudChanges()
	if got := len(hub.envelopes()); got != 1 {
		t.Fatalf("published %d times, want 1", got)
	}
	store, err := app.openKnowledgeStore()
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	if _, err := store.DisableSource(app.knowledgeContext(), saved.ID); err != nil {
		_ = store.Close()
		t.Fatalf("disable source: %v", err)
	}
	_ = store.Close()

	app.publishKnowledgeCloudChanges()
	envelopes := hub.envelopes()
	if len(envelopes) != 2 {
		t.Fatalf("published %d times, want 2 (the removal)", len(envelopes))
	}
	if len(envelopes[1].Package.Sources) != 0 {
		t.Fatalf("a disabled note was published: %+v", envelopes[1].Package.Sources)
	}
	if len(envelopes[1].RemovedSourceIDs) != 1 || envelopes[1].RemovedSourceIDs[0] != saved.ID {
		t.Fatalf("removed_source_ids = %v, want [%s]", envelopes[1].RemovedSourceIDs, saved.ID)
	}
}

// An app that is not signed in to a Hub publishes nothing and does not
// complain about it.
func TestKnowledgeCloudSyncWithoutHubCredentialsDoesNothing(t *testing.T) {
	hub := newKnowledgeCloudTestHub(t)
	app := &App{testHomeDir: t.TempDir(), configCacheValid: true, configCache: corelib.AppConfig{}}
	if _, err := app.KnowledgeSaveText(knowledge.TextSaveRequest{Text: "note", Title: "note"}); err != nil {
		t.Fatalf("save note: %v", err)
	}
	app.publishKnowledgeCloudChanges()
	if got := len(hub.envelopes()); got != 0 {
		t.Fatalf("published %d times without a Hub, want 0", got)
	}
}