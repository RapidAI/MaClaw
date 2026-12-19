package guiapp

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func TestFileCompanionWebPageCacheStaysBounded(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	app.seedFileCompanionPaths(nil)
	st := app.companionRuntime()
	opened := func(i int) string {
		return fmt.Sprintf("https://example.com/page/%d", i)
	}
	for i := 0; i < fileCompanionWebPageLimit; i++ {
		id := fileCompanionSessionID(opened(i))
		app.fileCompanionWebPageEntry(id, opened(i))
	}
	// Refreshing a cached page keeps it ahead of the ones never asked again.
	kept := fileCompanionSessionID(opened(0))
	app.fileCompanionWebPageEntry(kept, opened(0))
	// One more page must evict the least recently used entry, not the
	// refreshed one and not a random map victim.
	extra := fileCompanionSessionID(opened(fileCompanionWebPageLimit))
	app.fileCompanionWebPageEntry(extra, opened(fileCompanionWebPageLimit))
	st.mu.Lock()
	defer st.mu.Unlock()
	if len(st.webPages) > fileCompanionWebPageLimit {
		t.Fatalf("webPages grew to %d, limit %d", len(st.webPages), fileCompanionWebPageLimit)
	}
	if _, ok := st.webPages[kept]; !ok {
		t.Fatal("recently used page was evicted")
	}
	if _, ok := st.webPages[fileCompanionSessionID(opened(1))]; ok {
		t.Fatal("least recently used page survived eviction")
	}
	if _, ok := st.webPages[extra]; !ok {
		t.Fatal("newest page was not cached")
	}
}

func TestFileCompanionWebSessionCacheStaysBounded(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	app.seedFileCompanionPaths(nil)
	firstURL := "https://example.com/session/0"
	first := fileCompanionSessionID(firstURL)
	last := fileCompanionSessionID(fmt.Sprintf("https://example.com/session/%d", fileCompanionWebSessionLimit))
	if _, err := app.FileCompanionOpenWebPage(firstURL); err != nil {
		t.Fatal(err)
	}
	// A stop arrives before the tab is evicted; its bookkeeping must go with
	// the session so the maps do not grow one stale entry per URL forever.
	app.fileCompanionStopWebCapture(first, 7)
	app.fileCompanionMarkNoteStopped(first, "stopped-request")
	st := app.companionRuntime()
	firstUser := "file-companion:" + first
	lastUser := "file-companion:" + last
	seedWebSessionState := func(userID string) {
		st.chatMu.Lock()
		if st.chatGen == nil {
			st.chatGen = map[string]uint64{}
		}
		if st.chatDiscard == nil {
			st.chatDiscard = map[string]bool{}
		}
		st.chatGen[userID] = 3
		st.chatDiscard[userID] = true
		st.chatMu.Unlock()
		st.mu.Lock()
		if st.turnFigures == nil {
			st.turnFigures = map[string][]companionFigure{}
		}
		if st.turnFiles == nil {
			st.turnFiles = map[string][]FileCompanionFile{}
		}
		if st.figureLedger == nil {
			st.figureLedger = map[string][]string{}
		}
		st.turnFigures[userID] = []companionFigure{{path: "fig.png"}}
		st.turnFiles[userID] = []FileCompanionFile{{}}
		st.figureLedger[userID] = []string{"fig.png"}
		st.mu.Unlock()
	}
	seedWebSessionState(firstUser)
	for i := 1; i <= fileCompanionWebSessionLimit; i++ {
		u := fmt.Sprintf("https://example.com/session/%d", i)
		if _, err := app.FileCompanionOpenWebPage(u); err != nil {
			t.Fatal(err)
		}
	}
	seedWebSessionState(lastUser)
	st.mu.Lock()
	sessions := len(st.webSessions)
	pages := len(st.webPages)
	_, firstOpen := st.webSessions[first]
	_, firstPage := st.webPages[first]
	_, lastOpen := st.webSessions[last]
	_, firstFigure := st.turnFigures[firstUser]
	_, lastFigure := st.turnFigures[lastUser]
	_, firstLedger := st.figureLedger[firstUser]
	_, lastLedger := st.figureLedger[lastUser]
	_, firstFiles := st.turnFiles[firstUser]
	_, lastFiles := st.turnFiles[lastUser]
	st.mu.Unlock()
	st.chatMu.Lock()
	_, firstGen := st.chatGen[firstUser]
	_, firstDiscard := st.chatDiscard[firstUser]
	_, lastGen := st.chatGen[lastUser]
	_, lastDiscard := st.chatDiscard[lastUser]
	st.chatMu.Unlock()
	st.noteMu.Lock()
	_, firstStop := st.webStopAt[first]
	_, firstNoteStop := st.noteStopped[first]
	st.noteMu.Unlock()
	if sessions > fileCompanionWebSessionLimit {
		t.Fatalf("webSessions grew to %d, limit %d", sessions, fileCompanionWebSessionLimit)
	}
	if pages > fileCompanionWebPageLimit {
		t.Fatalf("webPages grew to %d, limit %d", pages, fileCompanionWebPageLimit)
	}
	if firstOpen || firstPage {
		t.Fatalf("oldest session survived: open=%v page=%v", firstOpen, firstPage)
	}
	if !lastOpen {
		t.Fatal("newest session was not registered")
	}
	if firstStop || firstNoteStop || firstGen || firstDiscard || firstFigure || firstLedger || firstFiles {
		t.Fatalf("evicted session kept stale state: stop=%v noteStop=%v gen=%v discard=%v figure=%v ledger=%v files=%v",
			firstStop, firstNoteStop, firstGen, firstDiscard, firstFigure, firstLedger, firstFiles)
	}
	if !lastGen || !lastDiscard || !lastFigure || !lastLedger || !lastFiles {
		t.Fatalf("open session lost its state: gen=%v discard=%v figure=%v ledger=%v files=%v",
			lastGen, lastDiscard, lastFigure, lastLedger, lastFiles)
	}
	if got := app.fileCompanionWebFrame(last); got == "" {
		t.Fatal("newest session tab is not open")
	}
}

func TestFileCompanionOpenEventsStayBounded(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	app.seedFileCompanionPaths(nil)
	st := app.companionRuntime()
	st.mu.Lock()
	st.uiReady = true
	st.mu.Unlock()
	total := fileCompanionEmittedLimit + 5
	for i := 0; i < total; i++ {
		path := filepath.Join(t.TempDir(), fmt.Sprintf("doc-%d.md", i))
		app.enqueueFileCompanionOpen([]string{path}, false)
	}
	st.mu.Lock()
	got := len(st.emitted)
	first := st.emitted[0]
	st.mu.Unlock()
	if got != fileCompanionEmittedLimit {
		t.Fatalf("emitted events = %d, want %d", got, fileCompanionEmittedLimit)
	}
	if len(first) == 0 || !strings.Contains(first[0], fmt.Sprintf("doc-%d.md", total-fileCompanionEmittedLimit)) {
		t.Fatalf("oldest retained event = %v", first)
	}
}

func TestFileCompanionPaperNoticesStayBounded(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	app.seedFileCompanionPaths(nil)
	app.processHooks.showWindow = func() {}
	st := app.companionRuntime()
	st.mu.Lock()
	st.uiReady = true
	st.mu.Unlock()
	codes := []string{
		companionPaperCodeBadScheme,
		companionPaperCodeNoPDF,
		companionPaperCodeNotPDF,
		companionPaperCodeTooBig,
		companionPaperCodeTimeout,
		companionPaperCodeSaveFailed,
	}
	total := fileCompanionNoticeLimit + 5
	for i := 0; i < total; i++ {
		app.presentCompanionPaperNotice(codes[i%len(codes)])
	}
	st.mu.Lock()
	got := append([]string(nil), st.notices...)
	st.mu.Unlock()
	if len(got) != fileCompanionNoticeLimit {
		t.Fatalf("notices = %d, want %d", len(got), fileCompanionNoticeLimit)
	}
	if want := codes[(total-fileCompanionNoticeLimit)%len(codes)]; got[0] != want {
		t.Fatalf("oldest retained notice = %q, want %q", got[0], want)
	}
	if want := codes[(total-1)%len(codes)]; got[len(got)-1] != want {
		t.Fatalf("newest notice = %q, want %q", got[len(got)-1], want)
	}
}
