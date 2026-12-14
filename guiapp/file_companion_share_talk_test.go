package guiapp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

func TestFileCompanionTalkQuietDoesNotDownloadTheList(t *testing.T) {
	saveFileCompanionShareRefreshCheck(t)
	saveFileCompanionShareDiscussionSync(t)
	resetFileCompanionTalkBroadcast()
	t.Cleanup(resetFileCompanionTalkBroadcast)
	const token = "cd_0123456789abcdef0123456789abcdef"
	const other = "cd_fedcba9876543210fedcba9876543210"
	var mu sync.Mutex
	var listHits int
	var events []fileCompanionTalkNotice
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/mobile/documents/shares/changes":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"seq":7,"remote_seq":2,"shares":[{"token":"` + token + `","revision":1,"notes_revision":1,"marks_revision":0,"chat_revision":0,"talk_revision":3}],"remote_shares":[{"token":"` + other + `","hub_origin":"https://other.example","revision":1,"notes_revision":0,"marks_revision":0,"chat_revision":0,"talk_revision":4}]}`))
		case "/api/mobile/documents/shares":
			mu.Lock()
			listHits++
			mu.Unlock()
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	app := &App{
		testHomeDir:      t.TempDir(),
		configCacheValid: true,
		configCache: corelib.AppConfig{
			RemoteHubURL:      server.URL,
			RemoteViewerToken: "viewer-token",
		},
		testEmit: func(name string, data ...interface{}) {
			if name != "file-companion:talk" || len(data) == 0 {
				return
			}
			rows, _ := data[0].([]fileCompanionTalkNotice)
			events = append(events, rows...)
		},
	}
	paper := filepath.Join(t.TempDir(), "a.pdf")
	if err := os.WriteFile(paper, []byte("%PDF-"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := app.upsertFileCompanionCloud(FileCompanionLibraryItem{
		ID: token, Token: token, Name: "a.pdf", Path: paper, Source: "cloud",
		Visibility: "public", Revision: 1, NotesRevision: 1,
	}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(app.fileCompanionLibraryPath())
	if err != nil {
		t.Fatal(err)
	}
	primeFileCompanionShareRefreshCheck(server.URL, 7, 2)
	fileCompanionShareDiscussionRecordFullRefresh(server.URL, 7, map[string]fileCompanionDiscussionShare{
		token: {Notes: 1},
	})
	fileCompanionShareDiscussionSyncState.mu.Lock()
	fileCompanionShareDiscussionSyncState.hadLogin = true
	fileCompanionShareDiscussionSyncState.mu.Unlock()

	quiet, notice, look := app.fileCompanionShareRefreshQuiet(server.URL, "viewer-token", true)
	if !quiet || notice != "" {
		t.Fatalf("quiet=%v notice=%q", quiet, notice)
	}
	if fileCompanionShareChangeNeedsList(look.Shares[0], FileCompanionLibraryItem{Revision: 1, NotesRevision: 1, Visibility: "public"}) {
		t.Fatal("talk revision asked for the share list")
	}
	app.noteFileCompanionShareTalk(look)
	after, err := os.ReadFile(app.fileCompanionLibraryPath())
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("talk rewrote the library")
	}
	if len(events) != 2 {
		t.Fatalf("events = %+v", events)
	}
	seen := map[string]int{}
	for _, event := range events {
		seen[event.HubOrigin+"\n"+event.Token] = event.Revision
	}
	if seen["\n"+token] != 3 || seen["https://other.example\n"+other] != 4 {
		t.Fatalf("events = %+v", events)
	}
	events = nil
	stale := look
	stale.RemoteShares[0].TalkRevision = 1
	app.noteFileCompanionShareTalk(stale)
	if len(events) != 0 {
		t.Fatalf("stale snapshot rewound: %+v", events)
	}
	fileCompanionTalkBroadcast.mu.Lock()
	kept := fileCompanionTalkBroadcast.seen[fileCompanionTalkKey("https://other.example", other)]
	fileCompanionTalkBroadcast.mu.Unlock()
	if kept != 4 {
		t.Fatalf("cursor = %d, want 4", kept)
	}
	localOnly := look
	localOnly.HasRemoteShares = false
	localOnly.RemoteShares = nil
	app.noteFileCompanionShareTalk(localOnly)
	fileCompanionTalkBroadcast.mu.Lock()
	kept = fileCompanionTalkBroadcast.seen[fileCompanionTalkKey("https://other.example", other)]
	fileCompanionTalkBroadcast.mu.Unlock()
	if kept != 4 {
		t.Fatalf("missing remote list cleared the foreign room: %d", kept)
	}
	if n := app.pollFileCompanionShareDiscussionsQuiet(); n != 0 {
		t.Fatalf("discussion poll ran, count %d", n)
	}
	mu.Lock()
	hits := listHits
	mu.Unlock()
	if hits != 0 {
		t.Fatalf("share list was downloaded %d times", hits)
	}
}

func TestFileCompanionTalkPostsToTheSelectedToken(t *testing.T) {
	resetFileCompanionTalkBroadcast()
	t.Cleanup(resetFileCompanionTalkBroadcast)
	const mine = "cd_0123456789abcdef0123456789abcdef"
	const received = "cd_fedcba9876543210fedcba9876543210"
	var got string
	var authorSent bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.Path
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if _, ok := body["author"]; ok {
			authorSent = true
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"talk_revision":2,"oldest_seq":1,"reset":false,"messages":[{"id":"ct_0123456789abcdef","seq":2,"author":"me","text":"你好","at":"2026-12-12T00:00:00Z"}]}`))
	}))
	defer server.Close()
	paper := filepath.Join(t.TempDir(), "a.pdf")
	if err := os.WriteFile(paper, []byte("%PDF-"), 0o644); err != nil {
		t.Fatal(err)
	}
	var repeated int
	app := &App{
		testHomeDir:      t.TempDir(),
		configCacheValid: true,
		configCache: corelib.AppConfig{
			RemoteHubURL:      server.URL,
			RemoteViewerToken: "viewer-token",
		},
		testEmit: func(name string, data ...interface{}) {
			if name == "file-companion:talk" {
				repeated++
			}
		},
	}
	if err := app.upsertFileCompanionCloud(FileCompanionLibraryItem{
		ID: mine, Token: mine, Name: "a.pdf", Path: paper, Source: "cloud", Mine: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := app.upsertFileCompanionCloud(FileCompanionLibraryItem{
		ID: received, Token: received, Name: "a.pdf", Path: paper, Source: "cloud",
	}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(app.fileCompanionLibraryPath())
	if err != nil {
		t.Fatal(err)
	}
	first, ok := app.fileCompanionShareByPath(paper)
	if !ok {
		t.Fatal("path route missing")
	}
	chosen := mine
	if first.Token == mine {
		chosen = received
	}
	result, err := app.PostFileCompanionShareTalk(chosen, "ct_0123456789abcdef", "你好", 1, 2, "引用")
	if err != nil {
		t.Fatal(err)
	}
	if result.TalkRevision != 2 || result.Messages[0].Text != "你好" {
		t.Fatalf("result = %+v", result)
	}
	if got != "/api/mobile/documents/shares/"+chosen+"/talk" {
		t.Fatalf("posted to %s, path route was %s", got, first.Token)
	}
	if authorSent {
		t.Fatal("client sent an author")
	}
	after, err := os.ReadFile(app.fileCompanionLibraryPath())
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("send rewrote the library")
	}
	fileCompanionTalkBroadcast.mu.Lock()
	cursor := fileCompanionTalkBroadcast.seen[fileCompanionTalkKey("", chosen)]
	foreignKey := fileCompanionTalkBroadcast.seen[fileCompanionTalkKey(server.URL, chosen)]
	fileCompanionTalkBroadcast.mu.Unlock()
	if cursor != 2 || foreignKey != 0 {
		t.Fatalf("posted cursor = %d, hub-origin key = %d", cursor, foreignKey)
	}
	app.noteFileCompanionShareTalk(fileCompanionShareChanges{
		HasShares: true,
		Shares:    []fileCompanionShareChange{{Token: chosen, TalkRevision: 2}},
	})
	if repeated != 0 {
		t.Fatalf("home send was announced again (%d)", repeated)
	}
}

func TestFileCompanionTalkOldHubHidesOnlyThatOrigin(t *testing.T) {
	resetFileCompanionTalkBroadcast()
	t.Cleanup(resetFileCompanionTalkBroadcast)
	const token = "cd_0123456789abcdef0123456789abcdef"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer server.Close()
	app := &App{
		testHomeDir:      t.TempDir(),
		configCacheValid: true,
		configCache: corelib.AppConfig{
			RemoteHubURL:      server.URL,
			RemoteViewerToken: "viewer-token",
		},
	}
	if err := app.upsertFileCompanionCloud(FileCompanionLibraryItem{
		ID: token, Token: token, Name: "a.pdf", Source: "cloud",
	}); err != nil {
		t.Fatal(err)
	}
	got, err := app.FetchFileCompanionShareTalk(token, 0)
	if err != nil || !got.Unsupported {
		t.Fatalf("old hub err=%v result=%+v", err, got)
	}
	again, err := app.FetchFileCompanionShareTalk(token, 0)
	if err != nil || !again.Unsupported {
		t.Fatalf("remembered err=%v result=%+v", err, again)
	}
	if !fileCompanionTalkOriginUnsupported(server.URL) {
		t.Fatal("origin was not remembered")
	}
}
