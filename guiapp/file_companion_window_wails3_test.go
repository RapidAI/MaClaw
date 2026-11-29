package guiapp

import (
	"context"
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
