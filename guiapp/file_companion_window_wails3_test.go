package guiapp

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func TestFileCompanionDropBridgesCleanedPaths(t *testing.T) {
	app := &App{}
	app.companionRuntime().uiReady = true
	var gotName string
	var gotPaths []string
	app.testEmit = func(name string, data ...interface{}) {
		gotName = name
		if len(data) == 1 {
			gotPaths, _ = data[0].([]string)
		}
	}

	app.handleFileCompanionDrop([]string{" C:/notes/a.md ", "", "\x00bad", "D:/notes/b.pdf"})
	if gotName != "file-companion:drop" {
		t.Fatalf("event = %q, want file-companion:drop", gotName)
	}
	if want := []string{"C:/notes/a.md", "D:/notes/b.pdf"}; !reflect.DeepEqual(gotPaths, want) {
		t.Fatalf("paths = %#v, want %#v", gotPaths, want)
	}

	gotName = ""
	app.handleFileCompanionDrop([]string{" ", "\x00bad"})
	if gotName != "" {
		t.Fatalf("empty drop emitted %q", gotName)
	}
}

func TestFileCompanionDropBeforeUIReadyQueuesPaths(t *testing.T) {
	app := &App{}
	app.testEmit = func(name string, data ...interface{}) {
		t.Fatalf("early drop emitted %q before UI readiness", name)
	}

	app.handleFileCompanionDrop([]string{" C:/notes/early.md "})
	st := app.companionRuntime()
	if len(st.pending) != 1 || st.pending[0] != "C:/notes/early.md" {
		t.Fatalf("pending = %#v, want early path queued once", st.pending)
	}
	if len(st.place) != 1 || st.place[0] != "C:/notes/early.md" {
		t.Fatalf("place = %#v, want early path placement queued once", st.place)
	}
}

func TestShowFileCompanionDisplacesTheWorkbench(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	var companionShown, mainHidden, mainShown int
	app.processHooks.showWindow = func() { companionShown++ }
	app.processHooks.hideMainWindow = func() { mainHidden++ }
	app.processHooks.showMainWindow = func() { mainShown++ }

	if err := app.ShowFileCompanion(); err != nil {
		t.Fatal(err)
	}
	if companionShown != 1 {
		t.Fatalf("companion shown = %d, want 1", companionShown)
	}
	if mainHidden != 1 || !app.mainWindowHidden.Load() {
		t.Fatalf("main hidden calls = %d hidden = %v, want 1/true", mainHidden, app.mainWindowHidden.Load())
	}

	app.revealMainWindowAfterFileCompanion()
	if mainShown != 1 || app.mainWindowHidden.Load() {
		t.Fatalf("main shown = %d hidden = %v, want 1/false", mainShown, app.mainWindowHidden.Load())
	}
	// A close request and the hide it causes both report; only the first one
	// may bring the workbench back.
	app.revealMainWindowAfterFileCompanion()
	if mainShown != 1 {
		t.Fatalf("a repeated hide signal toggled the workbench again: shown=%d", mainShown)
	}
}

func TestCompanionOnlyLaunchDoesNotTakeTheWorkbenchDown(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	// Launched as `MaClaw open-file …`: the main window is pending, not
	// visible, and must not be promoted by the companion being dismissed.
	app.mainWindowHidden.Store(true)
	app.processHooks.showWindow = func() {}
	var mainHidden, mainShown int
	app.processHooks.hideMainWindow = func() { mainHidden++ }
	app.processHooks.showMainWindow = func() { mainShown++ }

	if err := app.ShowFileCompanion(); err != nil {
		t.Fatal(err)
	}
	if mainHidden != 0 {
		t.Fatalf("companion-only launch hid an already hidden main window: %d", mainHidden)
	}
	app.revealMainWindowAfterFileCompanion()
	if mainShown != 0 {
		t.Fatalf("companion-only launch promoted the pending workbench: %d", mainShown)
	}
}

func TestDirectCompanionRevealLeavesTheWorkbenchAlone(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	var mainHidden int
	app.processHooks.showWindow = func() {}
	app.processHooks.hideMainWindow = func() { mainHidden++ }

	// open-file / tray / notification paths reveal the window without going
	// through ShowFileCompanion. They open the companion beside the workbench;
	// only the 伴读 icon entry point takes the screen over.
	app.revealFileCompanionWindow()

	if mainHidden != 0 {
		t.Fatalf("a direct companion reveal hid the workbench: %d", mainHidden)
	}
	if app.companionHidMainWindow.Load() {
		t.Fatal("a direct companion reveal armed the workbench takeover")
	}
}

func TestServiceStartupDarwinLatchDefersWithoutCompanionBackend(t *testing.T) {
	app := &App{}
	app.mainWindowHidden.Store(true)
	app.armDarwinDocumentLatch()

	if err := app.ServiceStartup(context.Background(), application.ServiceOptions{}); err != nil {
		t.Fatal(err)
	}
	if app.ctx == nil || app.ctx.Value(eventsCtxKey) == nil {
		t.Fatal("latched startup did not retain the Wails event context")
	}
	if !app.darwinDocumentLatchOpen() {
		t.Fatal("latched startup closed the Finder document latch")
	}
	if app.companionRuntime().started {
		t.Fatal("ordinary Darwin launch started the companion backend")
	}
}

func TestSecondInstanceLaunchesQueueUntilStartupCompletes(t *testing.T) {
	doc := filepath.Join(t.TempDir(), "queued.md")
	if err := os.WriteFile(doc, []byte("notes"), 0o600); err != nil {
		t.Fatal(err)
	}
	app := &App{}
	shown := 0
	app.processHooks.showWindow = func() { shown++ }

	// application.New starts the single-instance listener before Run invokes
	// ServiceStartup; a launch in that window must not be dropped.
	app.dispatchSecondInstanceLaunch([]string{"open-file", doc}, "")
	if shown != 0 {
		t.Fatalf("early launch acted before startup completed: shown=%d", shown)
	}
	if got := app.companionRuntime().pending; len(got) != 0 {
		t.Fatalf("early launch leaked into companion state: %#v", got)
	}

	app.markSecondInstanceReady()
	if shown != 1 {
		t.Fatalf("queued launch did not replay: shown=%d", shown)
	}
	if got := app.companionRuntime().pending; len(got) != 1 || got[0] != doc {
		t.Fatalf("pending = %#v, want the queued document", got)
	}

	// Readiness is one-way: later launches are handled immediately.
	app.dispatchSecondInstanceLaunch([]string{"open-file", doc}, "")
	if shown != 2 {
		t.Fatalf("post-startup launch was queued again: shown=%d", shown)
	}
}

func TestMainWindowStartupReadinessIsSeparateFromStartOnce(t *testing.T) {
	setWails3MainWindow(nil)
	t.Cleanup(func() {
		wails3MainWindow = nil
		mainWindowStarted = nil
		mainWindowStartOnce = sync.Once{}
		mainWindowReadyOnce = sync.Once{}
	})

	mainWindowStartOnce.Do(func() {})
	markMainWindowStarted()
	if !(&App{}).mainStarted() {
		t.Fatal("main window did not become ready after startup completed")
	}
}
