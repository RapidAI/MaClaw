package guiapp

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/bm25"
	"github.com/RapidAI/CodeClaw/guiapp/internal/maclawplayer"
	"github.com/fsnotify/fsnotify"
)

// environmentCheckEntries counts entries into CheckEnvironment. The increment
// happens before the install goroutine so a latch test can see the call
// without waiting for Visual C++ / Node / Git setup.
var environmentCheckEntries atomic.Uint64

func noteEnvironmentCheckEntry() {
	environmentCheckEntries.Add(1)
}

// staleSingleInstanceLockIDs are the Darwin lock files removed after a crash.
// The retired companion id is included so an upgrade cannot leave the old
// open-file lock behind.
func staleSingleInstanceLockIDs() []string {
	return []string{singleInstanceUniqueID(), fileCompanionLockID()}
}

// desktopProcessHooks replaces native window and lifecycle boundaries in tests.
type desktopProcessHooks struct {
	showWindow func()
	// hideMainWindow and showMainWindow replace the main-window swap the
	// companion performs. Tests set them; production leaves them nil and uses
	// the real main window.
	hideMainWindow func()
	showMainWindow func()
	runMainStartup func(*App)
	// requestQuit replaces requestAppQuit for companion-quit tests. Production
	// leaves it nil and uses the process-wide exit controller.
	requestQuit func(context.Context)
	// chooseFiles replaces the system file dialog. Tests set it. Production
	// leaves it nil and uses the native dialog.
	chooseFiles func() ([]string, error)
}

type fileCompanionRuntime struct {
	mu sync.Mutex

	handler      *IMMessageHandler
	started      bool
	configCancel func()

	latchOpen        bool
	latchNotes       []string
	startupRequested bool
	windowShown      bool
	domReadyDeferred bool
	domReadyReplayed bool

	uiReady   bool
	bootTaken bool
	pending   []string
	// libraryView asks the window to open its 文档管理 view. A launch or a
	// second-instance --library sets it; GetFileCompanionBoot and
	// FileCompanionTakeLibraryView each drain it for the frontend.
	libraryView bool
	// place lists browser-add paths that still need a category dialog.
	// A path leaves this list when boot, TakePlaces, or the place event
	// delivers it, so the dialog is not shown twice.
	place   []string
	notice  string
	notices []string
	shows   int
	seen    map[string]bool
	emitted [][]string
	grants  map[string]*fileCompanionGrant
	fileMu  keyedMutexTable
	// paperBuild serializes one session's paper PDF. The figures directory
	// is that session's cache, so two builds must not clear it together.
	// Each attempt still writes its own paper-stage directory.
	paperBuild keyedMutexTable
	// discussionPaths maps a share-discussion session to the document it
	// answers for. The host's background agent is not an open tab, so it has no
	// document session id; this entry lets the PDF tools find the same file.
	discussionPaths map[string]string
	// figures caches each open document's image inventory. The key is the
	// canonical path; size and mtime decide whether it must be rebuilt.
	figures map[string]*companionFigureInventory
	// turnFigures is one live turn's displayable 图N list: the figures
	// attached at turn start, then whatever companion tools produced. Keyed
	// by user id ("file-companion:<session>"); a new turn reseeds it.
	turnFigures map[string][]companionFigure
	// figureLedger is what the display bridge may still serve: every figure
	// this session produced, however many turns ago. Numbering restarts with
	// each turn, but an earlier bubble must not lose its drawing when a later
	// turn reseeds the numbering list. Append-only and bounded per session;
	// /clear forgets it along with the transcript.
	figureLedger map[string][]string
	// turnFiles is one live turn's produced files: the PDFs pdf_generate
	// wrote this turn. Keyed by user id ("file-companion:<session>"); a new
	// turn starts empty and the finished list rides on the reply.
	turnFiles map[string][]FileCompanionFile

	// recordEvents keeps the final companion reply for tests. Production
	// leaves it false, so the slice stays empty.
	recordEvents bool
	events       []recordedCompanionEvent

	// chatMu guards the clear generation and the companion transcript
	// snapshot. A turn reads chatGen and the entries together. /clear and a
	// synced transcript bump the generation and, for a sync, write the new
	// transcript before releasing the lock, so a later save cannot put the
	// previous chat back.
	chatMu      sync.Mutex
	chatGen     map[string]uint64
	chatDiscard map[string]bool
	// chatStop is the request the progress button cancelled. Deliver of that
	// request skips selection, office, and paper writes. It does not bump
	// chatGen and does not drop the transcript. The next request id is absent.
	chatStop map[string]struct{}

	// noteMu guards the in-flight note cancel. Cancelling a note does not
	// bump chatGen. /clear cancels the note and then drops the transcript.
	// webStop ends the web recording without cancelling the note, so
	// the note is written and only then the recording is deleted.
	// webStopGen is the capture attempt stored in webStop.
	// webStopAt is the newest attempt the user already stopped. A stop that
	// arrives before webStop is stored still ends that attempt.
	// webNotePhase is recording through capture and recognition. It becomes
	// writing when the status changes to 正在整理笔记, and stays there until
	// the note function returns. webStop is still registered during both,
	// so the phase is what tells 停止 to write the note or cancel it.
	noteMu     sync.Mutex
	noteCancel map[string]context.CancelFunc
	// noteCancelID is the request stored with noteCancel. A progress-button
	// cancel and EndNote touch that request only.
	noteCancelID map[string]string
	// noteStopped is every request id the progress button cancelled for this
	// session. One id does not erase another. Begin removes only its own id.
	noteStopped map[string]map[string]struct{}
	webStop     map[string]context.CancelFunc
	// webStopID is the request stored with webStop. EndWebCapture removes
	// that attempt only, so a newer capture keeps its stop func.
	webStopID    map[string]string
	webStopGen   map[string]int64
	webStopAt    map[string]int64
	webNotePhase map[string]int
	// webPlayerGen is the player on screen. Leaving that player advances it.
	// 停止 and leaving fullscreen do not: the in-flight preview is still this one.
	webPlayerGen atomic.Uint64
	// webPlayerWatch is cancelled when that player leaves. noteMu guards the pair.
	// The capture wait selects on the context copied at note start, so a leave
	// that arrives after 停止 has already begun waiting still wakes it.
	webPlayerWatch       context.Context
	webPlayerWatchCancel context.CancelFunc

	// webSessions maps a web playback session id to its normalized page URL.
	// Those tabs have no filesystem grant.
	webSessions map[string]string
	// webTouch and webTouchSeq order the bounded web session and page caches
	// (least recently used smallest) so the next eviction is deterministic
	// even when two opens land in the same clock tick. Guarded by mu.
	webTouch    map[string]uint64
	webTouchSeq uint64
	// webPages caches the readable body of each web tab, keyed by the same
	// session id. The chat reads this text the way a file turn reads the open
	// document. Entries are prefetched at open so the first question does not
	// wait on the network.
	webPages map[string]*fileCompanionWebPage
	// appearanceWatch is set once the companion window is watching the shared
	// UI appearance file.
	appearanceWatch bool
	// languageWatch is set once the companion window is watching ui-language.json.
	// languageWatcher is closed by stopFileCompanionLanguageWatcher; the read
	// loop does not close it.
	languageWatch   bool
	languageWatcher *fsnotify.Watcher
}

type recordedCompanionEvent struct {
	Name string
	Data string
}

func (a *App) companionRuntime() *fileCompanionRuntime {
	if a == nil {
		return nil
	}
	a.fileCompanionInitMu.Lock()
	defer a.fileCompanionInitMu.Unlock()
	if a.fileCompanion == nil {
		a.fileCompanion = &fileCompanionRuntime{}
	}
	st := a.fileCompanion
	if st.seen == nil {
		st.seen = map[string]bool{}
	}
	if st.grants == nil {
		st.grants = map[string]*fileCompanionGrant{}
	}
	if st.discussionPaths == nil {
		st.discussionPaths = map[string]string{}
	}
	if st.figures == nil {
		st.figures = map[string]*companionFigureInventory{}
	}
	if st.turnFigures == nil {
		st.turnFigures = map[string][]companionFigure{}
	}
	if st.turnFiles == nil {
		st.turnFiles = map[string][]FileCompanionFile{}
	}
	return st
}

// fileCompanionActive reports whether a file-companion window has been started
// in this process. The companion shares the main process's log and trajectory
// sinks, so consumers that would discard captured diagnostics (the About
// daily reset) check this first. A nil runtime (never started) is inactive;
// the latched started flag is read under the runtime's own mutex.
func (a *App) fileCompanionActive() bool {
	if a == nil {
		return false
	}
	st := a.companionRuntime()
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.started
}

// fileCompanionFileLock serializes reads and writes of one open file.
// The grant object is replaced on every open, so the lock cannot live on it.
func (a *App) fileCompanionFileLock(canonical string) func() {
	st := a.companionRuntime()
	return st.fileMu.lock(canonical)
}

// fileCompanionPaperBuildLock serializes paper builds for one session.
// Generation stays outside chatMu. Cancel takes chatMu and does not take this lock.
func (a *App) fileCompanionPaperBuildLock(sessionID string) func() {
	st := a.companionRuntime()
	return st.paperBuild.lock(sessionID)
}

// FileCompanionBoot is the first payload the companion window reads.
type FileCompanionBoot struct {
	Mode   string   `json:"mode,omitempty"`
	Paths  []string `json:"paths,omitempty"`
	Notice string   `json:"notice,omitempty"`
	// Place is the subset of Paths that came from a browser add.
	Place []string `json:"place,omitempty"`
	// Library asks the window to open on its 文档管理 view instead of a
	// document or the 打开 panel.
	Library bool `json:"library,omitempty"`
}

func (a *App) darwinDocumentLatchOpen() bool {
	if a == nil || a.fileCompanion == nil {
		return false
	}
	a.fileCompanion.mu.Lock()
	defer a.fileCompanion.mu.Unlock()
	return a.fileCompanion.latchOpen
}

func (a *App) armDarwinDocumentLatch() {
	st := a.companionRuntime()
	st.mu.Lock()
	st.latchOpen = true
	st.mu.Unlock()
}

// darwinLatchedStartup stores the Wails context and returns. It does not call
// App.startup or WindowShow: those wait for OnLaunchFileBatch, which runs
// only after applicationDidFinishLaunching.
func (a *App) darwinLatchedStartup(ctx context.Context) {
	if a == nil {
		return
	}
	a.ctx = ctx
	a.armDarwinDocumentLatch()
	logFileCompanion("darwin latch armed; main startup deferred")
}

// darwinOnURLOpen drops maclaw://companion-paper. No nonce is ever issued,
// so the URL does not download and does not show a window. Other host names
// stay dropped, which is what Darwin already did.
func (a *App) darwinOnURLOpen(raw string) {
	if companionPaperURL(raw) {
		return
	}
}

// darwinOnFileOpen is mac.Options.OnFileOpen. While the latch is open it only
// records the path. It does not exec and it does not os.Exit, so one callback
// cannot drop the rest of the launch batch.
func (a *App) darwinOnFileOpen(path string) {
	path = strings.TrimSpace(path)
	if path == "" || a == nil {
		return
	}
	if a.darwinDocumentLatchOpen() {
		st := a.companionRuntime()
		st.mu.Lock()
		st.latchNotes = append(st.latchNotes, path)
		st.mu.Unlock()
		logFileCompanion("latch recorded open path")
		return
	}
	if err := a.LaunchFileCompanion([]string{path}); err != nil {
		logFileCompanion("open failed: %v", err)
	}
}

// darwinOnLaunchFileBatch commits the Finder launch. Wails 3 reports documents
// through individual open-file events, so their latched notes are merged with
// any paths supplied by the host. An empty result is the no-document commit.
func (a *App) darwinOnLaunchFileBatch(paths []string) {
	if a == nil {
		return
	}
	st := a.companionRuntime()
	st.mu.Lock()
	if !st.latchOpen {
		st.mu.Unlock()
		return
	}
	st.latchOpen = false
	notes := append([]string(nil), st.latchNotes...)
	st.latchNotes = nil
	st.mu.Unlock()
	forward := make([]string, 0, len(notes)+len(paths))
	seen := make(map[string]struct{}, len(notes)+len(paths))
	for _, batch := range [][]string{notes, paths} {
		for _, path := range batch {
			path = strings.TrimSpace(path)
			if path == "" {
				continue
			}
			key := fileCompanionDedupeKey(path)
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			forward = append(forward, path)
		}
	}
	if len(forward) > 0 {
		logFileCompanion("launch batch opening %d path(s)", len(forward))
		if err := a.LaunchFileCompanion(forward); err != nil {
			logFileCompanion("launch batch open failed: %v", err)
		}
		return
	}
	logFileCompanion("launch batch empty; showing main window")
	a.commitDarwinMainWindow()
}

func (a *App) commitDarwinMainWindow() {
	st := a.companionRuntime()
	st.mu.Lock()
	st.startupRequested = true
	st.mu.Unlock()
	a.invokeMainStartup()
	a.invokeShowMainWindow()
	if a.shouldReplayDarwinDomReady() {
		a.replayDeferredDomReady()
	}
}

func (a *App) deferDarwinDomReady() {
	st := a.companionRuntime()
	st.mu.Lock()
	st.domReadyDeferred = true
	st.mu.Unlock()
}

func (a *App) shouldReplayDarwinDomReady() bool {
	if a == nil {
		return false
	}
	if a.frontendHTMLReady.Load() {
		return true
	}
	st := a.companionRuntime()
	st.mu.Lock()
	deferred := st.domReadyDeferred
	st.mu.Unlock()
	return deferred
}

func (a *App) replayDeferredDomReady() {
	st := a.companionRuntime()
	st.mu.Lock()
	if st.domReadyReplayed {
		st.mu.Unlock()
		return
	}
	st.domReadyReplayed = true
	st.mu.Unlock()
	a.finishDomReady(a.ctx)
}

func (a *App) invokeMainStartup() {
	if a != nil && a.processHooks.runMainStartup != nil {
		a.processHooks.runMainStartup(a)
		return
	}
	mainWindowStartOnce.Do(func() { a.startup(a.ctx) })
	markMainWindowStarted()
}

func (a *App) invokeShowMainWindow() {
	st := a.companionRuntime()
	st.mu.Lock()
	st.windowShown = true
	st.mu.Unlock()
	if a.processHooks.showWindow != nil {
		a.processHooks.showWindow()
		return
	}
	a.revealMainWindow()
}

// fileCompanionDocumentArg returns a document path. A plain relative path is
// resolved against dir, an absolute directory from the launch, so this
// process's cwd cannot move it. An absolute path is unchanged. A rooted
// path (\notes.md) or a drive-relative path on another volume (D:notes.md)
// is not a child of dir; joining it there would name a different file.
// A drive-relative path on dir's own volume uses dir, because that volume's
// cwd is dir. An empty string or a NUL is not a document. A path that cannot
// be resolved stays as given.
func fileCompanionDocumentArg(path, dir string) (string, bool) {
	path = strings.TrimSpace(path)
	if path == "" || strings.ContainsRune(path, 0) {
		return "", false
	}
	original := path
	dir = strings.TrimSpace(dir)
	if filepath.IsAbs(path) || !filepath.IsAbs(dir) {
		return original, true
	}
	if vol := filepath.VolumeName(path); vol != "" {
		if !strings.EqualFold(vol, filepath.VolumeName(dir)) {
			return original, true
		}
		path = path[len(vol):]
		if path == "" {
			return dir, true
		}
	}
	if os.IsPathSeparator(path[0]) {
		return original, true
	}
	abs, err := filepath.Abs(filepath.Join(dir, path))
	if err != nil || abs == "" || !filepath.IsAbs(abs) {
		return original, true
	}
	return abs, true
}

func companionExecutable() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return exe, nil
}

// ShowFileCompanion creates or reveals the companion window without starting
// another process. Opening the companion from the workbench hands the screen
// over to it: the main window is hidden until the companion is dismissed.
func (a *App) ShowFileCompanion() error {
	if a == nil {
		return errors.New("app unavailable")
	}
	if err := a.ensureFileCompanionWindow(); err != nil {
		return err
	}
	a.revealFileCompanionWindow()
	a.notifyFileCompanionShow()
	a.hideMainWindowForFileCompanion()
	return nil
}

// ShowFileCompanionLibrary opens the companion's 文档管理 view.
func (a *App) ShowFileCompanionLibrary() error {
	if a == nil {
		return errors.New("app unavailable")
	}
	if err := a.ensureFileCompanionWindow(); err != nil {
		return err
	}
	a.requestFileCompanionLibraryView()
	a.revealFileCompanionWindow()
	return nil
}

// LaunchFileCompanion opens documents in the companion window without
// inserting them into the main assistant session.
func (a *App) LaunchFileCompanion(paths []string) error {
	if a == nil {
		return errors.New("app unavailable")
	}
	cleaned := make([]string, 0, len(paths))
	for _, path := range paths {
		path = strings.TrimSpace(path)
		if path == "" || strings.ContainsRune(path, 0) {
			continue
		}
		cleaned = append(cleaned, path)
	}
	if len(cleaned) == 0 {
		return errors.New("no file selected")
	}
	dir, _ := os.Getwd()
	docs := make([]string, 0, len(cleaned))
	for _, path := range cleaned {
		doc, ok := fileCompanionDocumentArg(path, dir)
		if !ok {
			continue
		}
		docs = append(docs, doc)
	}
	if len(docs) == 0 {
		return errors.New("no file to open")
	}
	if err := a.ensureFileCompanionWindow(); err != nil {
		return err
	}
	a.enqueueFileCompanionPaths(docs)
	a.revealFileCompanionWindow()
	return nil
}

func (a *App) seedFileCompanionPaths(paths []string) {
	a.enqueueFileCompanionPaths(paths)
}

func (a *App) seedFileCompanionPlace(paths []string) {
	a.enqueueFileCompanionOpen(paths, true)
}

// seedFileCompanionLibrary marks an `open-file --library` launch: the window
// boots into its 文档管理 view instead of a document.
func (a *App) seedFileCompanionLibrary() {
	st := a.companionRuntime()
	st.mu.Lock()
	st.libraryView = true
	st.mu.Unlock()
}

// requestFileCompanionLibraryView asks the already-running window to show
// 文档管理. Before the UI is ready the flag waits for the boot read or
// FileCompanionTakeLibraryView; afterwards it goes out as an event and the
// flag stays unset, so a later take cannot redeliver it.
func (a *App) requestFileCompanionLibraryView() {
	st := a.companionRuntime()
	st.mu.Lock()
	ready := st.uiReady
	if !ready {
		st.libraryView = true
	}
	st.mu.Unlock()
	if ready {
		a.emitEvent("file-companion:view", "library")
	}
}

func (a *App) seedFileCompanionNotice(code string) {
	if !companionPaperNoticeCode(code) {
		return
	}
	st := a.companionRuntime()
	st.mu.Lock()
	st.notice = code
	st.mu.Unlock()
}

func (a *App) enqueueFileCompanionPaths(paths []string) {
	a.enqueueFileCompanionOpen(paths, false)
}

// fileCompanionEmittedLimit keeps the last few open events for tests and
// diagnostics without retaining every path ever opened.
const fileCompanionEmittedLimit = 32

func (a *App) enqueueFileCompanionOpen(paths []string, place bool) {
	if a == nil || len(paths) == 0 {
		return
	}
	st := a.companionRuntime()
	st.mu.Lock()
	var fresh []string
	for _, path := range paths {
		path = strings.TrimSpace(path)
		if path == "" || strings.ContainsRune(path, 0) {
			continue
		}
		key := fileCompanionDedupeKey(path)
		// Before the window subscribes, one canonical path is queued once.
		// After that, a later open of the same path is a user request to show
		// it again, so it is emitted instead of dropped.
		if !st.uiReady {
			if st.seen[key] {
				continue
			}
			st.seen[key] = true
			st.pending = append(st.pending, path)
			if place {
				st.place = companionRememberPlace(st.place, path)
			}
			continue
		}
		// seen only dedupes opens queued before the window subscribed. After
		// uiReady nothing reads it, so storing every opened path here just
		// grew the map for the rest of the process lifetime.
		fresh = append(fresh, path)
		if place {
			st.place = companionRememberPlace(st.place, path)
		}
	}
	if len(fresh) > 0 {
		copied := append([]string(nil), fresh...)
		ask := takeCompanionPlace(&st.place, copied)
		st.emitted = append(st.emitted, copied)
		if len(st.emitted) > fileCompanionEmittedLimit {
			// Production keeps this recording list too; without a cap every
			// open event stayed in memory for the whole process lifetime.
			st.emitted = append([][]string(nil), st.emitted[len(st.emitted)-fileCompanionEmittedLimit:]...)
		}
		st.mu.Unlock()
		a.emitEvent("file-companion:open", copied)
		if len(ask) > 0 {
			a.emitEvent("file-companion:place", ask)
		}
		return
	}
	st.mu.Unlock()
}

func companionRememberPlace(place []string, path string) []string {
	if companionPlaceHas(place, path) {
		return place
	}
	return append(place, path)
}

func companionPlaceHas(place []string, path string) bool {
	key := fileCompanionDedupeKey(path)
	for _, item := range place {
		if fileCompanionDedupeKey(item) == key {
			return true
		}
	}
	return false
}

func takeCompanionPlace(place *[]string, paths []string) []string {
	if place == nil || len(*place) == 0 || len(paths) == 0 {
		return nil
	}
	want := map[string]bool{}
	for _, path := range paths {
		want[fileCompanionDedupeKey(path)] = true
	}
	var ask []string
	kept := make([]string, 0, len(*place))
	for _, item := range *place {
		if want[fileCompanionDedupeKey(item)] {
			ask = append(ask, item)
			continue
		}
		kept = append(kept, item)
	}
	*place = kept
	return ask
}

func fileCompanionDedupeKey(path string) string {
	canonical, err := fileCompanionCanonicalPath(path)
	if err != nil || canonical == "" {
		return path
	}
	return canonical
}

// GetFileCompanionBoot returns argv paths plus paths queued before the
// companion UI subscribed, and removes them from the queue. Those paths are
// not emitted again. The window reads this once; a later call only sees paths
// that arrived after the previous read and have not been delivered yet.
func (a *App) GetFileCompanionBoot() FileCompanionBoot {
	boot := FileCompanionBoot{}
	if a == nil {
		return boot
	}
	st := a.companionRuntime()
	st.mu.Lock()
	defer st.mu.Unlock()
	boot.Mode = desktopLaunchFileCompanion
	st.bootTaken = true
	boot.Paths = append([]string(nil), st.pending...)
	boot.Place = takeCompanionPlace(&st.place, boot.Paths)
	boot.Notice = st.notice
	boot.Library = st.libraryView
	st.pending = nil
	st.notice = ""
	st.libraryView = false
	return boot
}

// FileCompanionTakeLibraryView drains a --library request that landed after
// the boot read but before the window finished subscribing. Requests that
// arrive once the window is ready emit file-companion:view instead.
func (a *App) FileCompanionTakeLibraryView() bool {
	if a == nil {
		return false
	}
	st := a.companionRuntime()
	st.mu.Lock()
	defer st.mu.Unlock()
	out := st.libraryView
	st.libraryView = false
	return out
}

// FileCompanionTakePlaces returns browser-add paths queued after boot.
// The caller shows the category dialog. Paths already returned by boot are
// not included.
func (a *App) FileCompanionTakePlaces() []string {
	if a == nil {
		return []string{}
	}
	st := a.companionRuntime()
	st.mu.Lock()
	defer st.mu.Unlock()
	out := append([]string(nil), st.place...)
	st.place = nil
	if out == nil {
		return []string{}
	}
	return out
}

// FileCompanionUIReady marks the window as subscribed and returns paths queued
// after GetFileCompanionBoot. Those paths are not emitted: the caller applies
// them before deciding the window is empty, so a later event cannot lose the
// race to the file dialog. Paths already returned by the boot read are not
// included. Pending that the window has not read yet stays queued for
// GetFileCompanionBoot. Paths that arrive after this call emit
// file-companion:open.
func (a *App) FileCompanionUIReady() []string {
	if a == nil {
		return []string{}
	}
	st := a.companionRuntime()
	st.mu.Lock()
	st.uiReady = true
	var pending []string
	if st.bootTaken {
		pending = append([]string(nil), st.pending...)
		st.pending = nil
	}
	st.mu.Unlock()
	logFileCompanion("ui ready")
	if pending == nil {
		pending = []string{}
	}
	// DEBUG-ONLY: mount the second WebView2 controller without UI steps.
	if url := strings.TrimSpace(os.Getenv("MACLAW_PROBE_PLAYER")); url != "" {
		logFileCompanion("probe player url=%s", url)
		go func() {
			time.Sleep(4 * time.Second)
			_ = maclawplayer.Place(url, maclawplayer.Bounds{X: 0, Y: 0, W: 1200, H: 750})
		}()
	}
	return pending
}

func (a *App) notifyFileCompanionShow() {
	if a == nil {
		return
	}
	st := a.companionRuntime()
	st.mu.Lock()
	ready := st.uiReady
	if ready {
		st.shows++
	}
	st.mu.Unlock()
	if !ready {
		return
	}
	a.emitEvent("file-companion:show", nil)
}

// fileCompanionNoticeLimit keeps the last few paper-notice codes. Production
// has no reader for them (it renders the emitted code); the list exists for
// diagnostics and tests, so it must not retain every notice for the whole
// process lifetime.
const fileCompanionNoticeLimit = 32

// presentCompanionPaperNotice shows one of the six failure sentences.
// It reveals the companion and does not open the 打开 panel.
func (a *App) presentCompanionPaperNotice(code string) {
	if a == nil || !companionPaperNoticeCode(code) {
		return
	}
	st := a.companionRuntime()
	st.mu.Lock()
	st.notices = append(st.notices, code)
	if len(st.notices) > fileCompanionNoticeLimit {
		st.notices = append([]string(nil), st.notices[len(st.notices)-fileCompanionNoticeLimit:]...)
	}
	ready := st.uiReady
	if !ready {
		st.notice = code
	}
	st.mu.Unlock()
	a.revealFileCompanionWindow()
	if ready {
		a.emitEvent("file-companion:notice", code)
	}
}

func (a *App) stopFileCompanionConfigWatcher() {
	st := a.companionRuntime()
	st.mu.Lock()
	stop := st.configCancel
	st.configCancel = nil
	st.mu.Unlock()
	if stop != nil {
		stop()
	}
}

// fileCompanionStartup initializes the companion backend for a cold
// companion-only launch. A later main-window open promotes this same App to
// the full startup path.
func (a *App) fileCompanionStartup(ctx context.Context) {
	if a == nil {
		return
	}
	st := a.companionRuntime()
	st.mu.Lock()
	if st.started {
		st.mu.Unlock()
		return
	}
	st.started = true
	st.mu.Unlock()
	a.ctx = ctx
	if secondInstanceRequestsQuit(os.Args[1:]) {
		requestAppQuit(ctx)
		return
	}
	a.installMermaidPDFRaster()
	if _, err := a.LoadConfig(); err != nil {
		logFileCompanion("config load: %v", err)
	}
	if err := registerFileCompanionLinuxDesktop(); err != nil {
		logFileCompanion("linux desktop register: %v", err)
	}
	a.startFileCompanionConfigWatcher()
	a.startFileCompanionAppearanceWatcher()
	a.startFileCompanionLanguageWatcher()
	a.prepareFileCompanionHub()
	a.startFileCompanionShareDiscussionWatch()
	a.startFileCompanionNotificationWatch()
	logFileCompanion("startup complete")
}

func (a *App) fileCompanionDomReady(ctx context.Context) {
	if a == nil {
		return
	}
	if ctx != nil {
		a.ctx = ctx
	}
	logFileCompanion("dom ready")
	// The WebView environment exists once this callback runs. The toolchain
	// walk and the segmenter dictionary each take seconds; starting them in
	// fileCompanionStartup raced that environment's creation. Companion-only
	// startup never enters App.startup, which is the GUI's copy of this load.
	prewarmWindowsCodingToolchain()
	bm25.PrewarmDict()
}

func (a *App) startFileCompanionConfigWatcher() {
	if a == nil {
		return
	}
	st := a.companionRuntime()
	st.mu.Lock()
	alreadyRunning := st.configCancel != nil
	st.mu.Unlock()
	if alreadyRunning {
		return
	}
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		logFileCompanion("config watch: %v", err)
		return
	}
	st.mu.Lock()
	if st.configCancel != nil {
		st.mu.Unlock()
		_ = watcher.Close()
		return
	}
	stop := make(chan struct{})
	st.configCancel = func() { close(stop); _ = watcher.Close() }
	st.mu.Unlock()
	go func() {
		for {
			select {
			case <-stop:
				return
			case event, ok := <-watcher.Events:
				if !ok {
					return
				}
				if event.Op&(fsnotify.Write|fsnotify.Create|fsnotify.Rename) != 0 {
					a.noteFileCompanionConfigChanged()
				}
			case _, ok := <-watcher.Errors:
				if !ok {
					return
				}
			}
		}
	}()
	configPath, err := a.getConfigPath()
	if err != nil {
		return
	}
	storagePath := a.configStoreForPath(configPath).StoragePath()
	if err := watcher.Add(storagePath); err != nil {
		logFileCompanion("watch %s: %v", storagePath, err)
	}
}

// noteFileCompanionConfigChanged drops the published snapshot. It does not
// refresh power settings or sync IM gateways.
func (a *App) noteFileCompanionConfigChanged() {
	if a == nil {
		return
	}
	a.configMu.Lock()
	a.invalidateConfigCacheLocked()
	a.configMu.Unlock()
}

// prepareFileCompanionHub builds the Hub client only. The IM handler is
// attached later with a private transcript and is not constructed here.
func (a *App) prepareFileCompanionHub() {
	if a == nil {
		return
	}
	if a.remoteSessions == nil {
		a.remoteSessions = NewRemoteSessionManager(a)
	}
	if a.remoteSessions.GetHubClient() != nil {
		return
	}
	a.remoteSessions.SetHubClient(NewRemoteHubClient(a, a.remoteSessions))
}

func logFileCompanion(format string, args ...any) {
	log.Printf("[file-companion] "+format, args...)
}

// fileCompanionBootFlagMarker is the exact script the startup shell
// carries once the companion flag is set.
//
// The guard below must match THIS assignment, not the bare
// "__MACLAW_FILE_COMPANION__" token: the shell itself reads that token (the
// static splash skips the brand clip when the window is the companion), so a
// token-shaped guard treated every real index.html as "already injected",
// skipped the injection entirely, and the companion window booted the main
// app instead of the companion UI.
const fileCompanionBootFlagMarker = "window.__MACLAW_FILE_COMPANION__=true</script>"

// shellHeadTagPattern matches the shell's opening <head> tag. The tag may
// carry attributes (<head lang="en">), so a literal "<head>" match is not
// enough: a shell that renders with attributes would silently miss the
// injection and the companion window would boot the MAIN app again.
var shellHeadTagPattern = regexp.MustCompile(`<head(\s[^>]*)?>`)

// insertAfterShellHead inserts snippet right after the shell's opening <head>
// tag. It returns the HTML unchanged when the shell has no <head> tag.
func insertAfterShellHead(html []byte, snippet string) []byte {
	loc := shellHeadTagPattern.FindIndex(html)
	if loc == nil {
		return html
	}
	out := make([]byte, 0, len(html)+len(snippet))
	out = append(out, html[:loc[1]]...)
	out = append(out, snippet...)
	out = append(out, html[loc[1]:]...)
	return out
}

// injectFileCompanionBootFlag marks index.html so the shell can choose the
// companion window before any main-app effect runs.
func injectFileCompanionBootFlag(html []byte) []byte {
	if strings.Contains(string(html), fileCompanionBootFlagMarker) {
		return html
	}
	return insertAfterShellHead(html, "<script>"+fileCompanionBootFlagMarker)
}
