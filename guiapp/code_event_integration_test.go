package guiapp

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/remote"
)

// ---------------------------------------------------------------------------
// extractFilePathFromSummary tests
// ---------------------------------------------------------------------------

func TestExtractFilePathFromSummary(t *testing.T) {
	cases := []struct {
		summary string
		want    string
	}{
		{"Inspected /project/main.go", "/project/main.go"},
		{"Modified /project/src/app.ts", "/project/src/app.ts"},
		{"Read /project/config.yaml", "/project/config.yaml"},
		{"Edited /project/lib.rs", "/project/lib.rs"},
		{"Created /project/new_file.py", "/project/new_file.py"},
		{"Wrote /project/output.json", "/project/output.json"},
		{"Some random summary", ""},
		{"", ""},
		{"Tool: Bash", ""},
	}
	for _, tc := range cases {
		t.Run(tc.summary, func(t *testing.T) {
			got := extractFilePathFromSummary(tc.summary)
			if got != tc.want {
				t.Errorf("extractFilePathFromSummary(%q) = %q, want %q", tc.summary, got, tc.want)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// maxCodeFileSize constant test
// ---------------------------------------------------------------------------

func TestMaxCodeFileSize(t *testing.T) {
	if maxCodeFileSize != 1<<20 {
		t.Errorf("maxCodeFileSize = %d, want %d (1 MB)", maxCodeFileSize, 1<<20)
	}
}

// ---------------------------------------------------------------------------
// emitCodeFileEvents — nil safety tests
// ---------------------------------------------------------------------------

func TestEmitCodeFileEvents_NilEmitter(t *testing.T) {
	m := &RemoteSessionManager{
		app: &App{}, // codeEventEmitter is nil
	}
	s := &RemoteSession{ID: "test-session"}
	events := []ImportantEvent{
		{Type: "file.change", RelatedFile: "main.go"},
	}
	// Should not panic when codeEventEmitter is nil
	m.emitCodeFileEvents(s, events)
}

func TestEmitCodeFileEvents_NilApp(t *testing.T) {
	m := &RemoteSessionManager{
		app: nil,
	}
	s := &RemoteSession{ID: "test-session"}
	events := []ImportantEvent{
		{Type: "file.change", RelatedFile: "main.go"},
	}
	// Should not panic when app is nil
	m.emitCodeFileEvents(s, events)
}

// ---------------------------------------------------------------------------
// emitCodeFileEvents — event filtering tests
// ---------------------------------------------------------------------------

func TestEmitCodeFileEvents_SkipsNonFileEvents(t *testing.T) {
	app := &App{}
	emitter := NewCodeEventEmitter(app)
	app.codeEventEmitter = emitter

	m := &RemoteSessionManager{app: app}
	s := &RemoteSession{ID: "test-session"}

	// These event types should be skipped
	events := []ImportantEvent{
		{Type: "command.started", Summary: "Running: go test"},
		{Type: "command.success", Summary: "Tests passed"},
		{Type: "session.error", Summary: "Error detected"},
		{Type: "task.completed", Summary: "Task completed"},
		{Type: "tool.use", Summary: "Tool: Bash"},
	}
	// Should not panic and should skip all events (no file path to read)
	m.emitCodeFileEvents(s, events)
}

func TestEmitCodeFileEvents_SkipsEmptyRelatedFile(t *testing.T) {
	app := &App{}
	emitter := NewCodeEventEmitter(app)
	app.codeEventEmitter = emitter

	m := &RemoteSessionManager{app: app}
	s := &RemoteSession{ID: "test-session"}

	events := []ImportantEvent{
		{Type: "file.change", RelatedFile: "", Summary: ""},
	}
	// Should not panic — event has no file path
	m.emitCodeFileEvents(s, events)
}

// ---------------------------------------------------------------------------
// emitCodeFileEvents — file size guard test
// ---------------------------------------------------------------------------

func TestEmitCodeFileEvents_SkipsLargeFiles(t *testing.T) {
	// Create a temp file larger than 1MB
	tmpDir := t.TempDir()
	largePath := filepath.Join(tmpDir, "large.go")
	data := make([]byte, maxCodeFileSize+1)
	for i := range data {
		data[i] = 'x'
	}
	if err := os.WriteFile(largePath, data, 0644); err != nil {
		t.Fatal(err)
	}

	app := &App{}
	emitter := NewCodeEventEmitter(app)
	app.codeEventEmitter = emitter

	m := &RemoteSessionManager{app: app}
	s := &RemoteSession{ID: "test-session", ProjectPath: tmpDir}

	events := []ImportantEvent{
		{Type: "file.change", RelatedFile: "large.go"},
	}
	// Should not panic — file is too large, event should be skipped
	m.emitCodeFileEvents(s, events)
}

// ---------------------------------------------------------------------------
// emitCodeFileEvents — reads file content from disk
// ---------------------------------------------------------------------------

func TestEmitCodeFileEvents_ReadsFileContent(t *testing.T) {
	tmpDir := t.TempDir()
	testFile := filepath.Join(tmpDir, "hello.go")
	content := "package main\n\nfunc main() {}\n"
	if err := os.WriteFile(testFile, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	app := &App{}
	emitter := NewCodeEventEmitter(app)
	app.codeEventEmitter = emitter

	m := &RemoteSessionManager{app: app}
	s := &RemoteSession{ID: "test-session", ProjectPath: tmpDir}

	events := []ImportantEvent{
		{Type: "file.read", RelatedFile: "hello.go"},
	}
	// Should not panic — reads file content from disk
	m.emitCodeFileEvents(s, events)
}

func TestBuildRemoteCodeFileEventFileReadUsesReadOpType(t *testing.T) {
	tmpDir := t.TempDir()
	testFile := filepath.Join(tmpDir, "hello.go")
	content := "package main\n\nfunc main() {}\n"
	if err := os.WriteFile(testFile, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	evt, ok := buildRemoteCodeFileEvent(&RemoteSession{ID: "test-session", ProjectPath: tmpDir}, ImportantEvent{
		Type:        "file.read",
		RelatedFile: "hello.go",
	})

	if !ok {
		t.Fatal("buildRemoteCodeFileEvent returned ok=false")
	}
	if evt.OpType != "read" {
		t.Fatalf("opType = %q, want read", evt.OpType)
	}
	if evt.Original != "" {
		t.Fatalf("read original = %q, want empty", evt.Original)
	}
	if evt.Content != content {
		t.Fatalf("content = %q, want %q", evt.Content, content)
	}
}

// ---------------------------------------------------------------------------
// emitCodeFileEvents — file.change determines opType as "modify"
// ---------------------------------------------------------------------------

func TestEmitCodeFileEvents_FileChangeOpType(t *testing.T) {
	tmpDir := t.TempDir()
	testFile := filepath.Join(tmpDir, "app.ts")
	if err := os.WriteFile(testFile, []byte("const x = 1;"), 0644); err != nil {
		t.Fatal(err)
	}

	app := &App{}
	emitter := NewCodeEventEmitter(app)
	app.codeEventEmitter = emitter

	m := &RemoteSessionManager{app: app}
	s := &RemoteSession{ID: "test-session", ProjectPath: tmpDir}

	events := []ImportantEvent{
		{Type: "file.change", RelatedFile: "app.ts"},
	}
	// Should not panic — processes file.change event
	m.emitCodeFileEvents(s, events)
}

// ---------------------------------------------------------------------------
// emitCodeFileEvents — extracts file path from SDK summary
// ---------------------------------------------------------------------------

func TestBuildCodingSubAgentCodeFileEvents(t *testing.T) {
	tmpDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(tmpDir, "src"), 0755); err != nil {
		t.Fatal(err)
	}
	modifiedPath := filepath.Join(tmpDir, "src", "app.ts")
	createdPath := filepath.Join(tmpDir, "src", "new.go")
	if err := os.WriteFile(modifiedPath, []byte("export const n = 1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(createdPath, []byte("package src\n"), 0644); err != nil {
		t.Fatal(err)
	}

	events := buildCodingSubAgentCodeFileEvents(
		"subagent-test",
		tmpDir,
		[]string{"src/app.ts", filepath.Join(tmpDir, "src", "new.go")},
		[]string{"src/new.go"},
	)

	if len(events) != 2 {
		t.Fatalf("events len = %d, want 2: %#v", len(events), events)
	}
	if events[0].SessionID != "subagent-test" || events[0].FilePath != "src/app.ts" || events[0].FileName != "app.ts" || events[0].OpType != "modify" || events[0].Language != "typescript" {
		t.Fatalf("modified event = %#v", events[0])
	}
	if !events[0].ForceOpen {
		t.Fatalf("modified event ForceOpen = false, want true")
	}
	if events[0].Content != "export const n = 1\n" {
		t.Fatalf("modified content = %q", events[0].Content)
	}
	if events[1].FilePath != "src/new.go" || events[1].FileName != "new.go" || events[1].OpType != "create" || events[1].Language != "go" {
		t.Fatalf("created event = %#v", events[1])
	}
	if events[1].Original != "" {
		t.Fatalf("created original = %q, want empty", events[1].Original)
	}
}

func TestBuildCodingSubAgentCodeFileEventsForPathsHonorsForceOpen(t *testing.T) {
	tmpDir := t.TempDir()
	path := filepath.Join(tmpDir, "preview.go")
	if err := os.WriteFile(path, []byte("package main\n"), 0644); err != nil {
		t.Fatal(err)
	}

	events := buildCodingSubAgentCodeFileEventsForPaths("local-tools", tmpDir, []subAgentCodeEventInput{{
		path:      path,
		created:   true,
		forceOpen: true,
	}})

	if len(events) != 1 {
		t.Fatalf("events len = %d, want 1: %#v", len(events), events)
	}
	if events[0].FilePath != "preview.go" || events[0].OpType != "create" {
		t.Fatalf("event = %#v, want create preview.go", events[0])
	}
	if !events[0].ForceOpen {
		t.Fatal("ForceOpen = false, want true")
	}
	if events[0].Original != "" {
		t.Fatalf("created original = %q, want empty", events[0].Original)
	}
}

func TestBuildCodingSubAgentCodeFileEventsForPathsUsesOriginalOverride(t *testing.T) {
	tmpDir := t.TempDir()
	path := filepath.Join(tmpDir, "preview.go")
	if err := os.WriteFile(path, []byte("package main\n\nconst value = 2\n"), 0644); err != nil {
		t.Fatal(err)
	}

	original := "package main\n\nconst value = 1\n"
	events := buildCodingSubAgentCodeFileEventsForPaths("local-tools", tmpDir, []subAgentCodeEventInput{{
		path:      path,
		forceOpen: true,
		original:  &original,
	}})

	if len(events) != 1 {
		t.Fatalf("events len = %d, want 1: %#v", len(events), events)
	}
	if events[0].OpType != "modify" {
		t.Fatalf("opType = %q, want modify", events[0].OpType)
	}
	if events[0].Original != original {
		t.Fatalf("original = %q, want %q", events[0].Original, original)
	}
	if events[0].Content != "package main\n\nconst value = 2\n" {
		t.Fatalf("content = %q", events[0].Content)
	}
}

func TestListCodingWorkbenchPreviewSourcesFindsTextSources(t *testing.T) {
	tmpDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(tmpDir, "hello.cpp"), []byte("#include \"hello.h\"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "hello.h"), []byte("#pragma once\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "test_hello.exe"), []byte{0x00, 0x01, 0x02}, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(tmpDir, "node_modules", "pkg"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "node_modules", "pkg", "index.js"), []byte("module.exports=1\n"), 0644); err != nil {
		t.Fatal(err)
	}

	got := listCodingWorkbenchPreviewSources(tmpDir, 10)
	if len(got) != 2 {
		t.Fatalf("sources = %#v, want hello.cpp + hello.h", got)
	}
	joined := strings.Join(got, ",")
	if !strings.Contains(joined, "hello.cpp") || !strings.Contains(joined, "hello.h") {
		t.Fatalf("sources = %#v, missing expected files", got)
	}
}

func TestEmitCodingWorkbenchSourcePreviewFallsBackToProjectScan(t *testing.T) {
	tmpDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(tmpDir, "main.go"), []byte("package main\n"), 0644); err != nil {
		t.Fatal(err)
	}
	// Config/docs should rank below implementation sources.
	if err := os.WriteFile(filepath.Join(tmpDir, "README.md"), []byte("# hi\n"), 0644); err != nil {
		t.Fatal(err)
	}
	// Sticky / scan fallback is emitted as modify (not create) for honest dirty state.
	events := buildCodingSubAgentCodeFileEvents(
		"coding-workbench-test",
		tmpDir,
		listCodingWorkbenchPreviewSources(tmpDir, 8),
		nil,
	)
	if len(events) < 1 {
		t.Fatalf("events = %#v, want at least main.go", events)
	}
	if events[0].FilePath != "main.go" || events[0].OpType != "modify" || !events[0].ForceOpen {
		t.Fatalf("event = %#v, want modify main.go forceOpen", events[0])
	}
}

func TestFilterExistingProjectRelPathsDropsMissing(t *testing.T) {
	tmpDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(tmpDir, "keep.cpp"), []byte("int x;\n"), 0644); err != nil {
		t.Fatal(err)
	}
	got := filterExistingProjectRelPaths(tmpDir, []string{"keep.cpp", "gone.cpp", ""})
	if len(got) != 1 || got[0] != "keep.cpp" {
		t.Fatalf("got %#v, want [keep.cpp]", got)
	}

	// Absolute path under project should normalize to relative (dedupe tabs).
	abs := filepath.Join(tmpDir, "keep.cpp")
	gotAbs := filterExistingProjectRelPaths(tmpDir, []string{abs, "keep.cpp"})
	if len(gotAbs) != 1 || gotAbs[0] != "keep.cpp" {
		t.Fatalf("abs normalize = %#v, want [keep.cpp]", gotAbs)
	}
}

func TestEmitCodingWorkbenchSourcePreviewMergesStickyWithTurnFiles(t *testing.T) {
	tmpDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(tmpDir, "old.cpp"), []byte("int old;\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "new.cpp"), []byte("int neu;\n"), 0644); err != nil {
		t.Fatal(err)
	}
	// Simulate end-of-turn selection: turn only wrote new.cpp; sticky still has old.cpp.
	// Both must appear so multi-turn panel survives session_start wipe.
	merged := mergePreviewPathsPreferFirst([]string{"new.cpp"}, []string{"old.cpp", "gone.cpp"}, 40)
	if len(merged) != 3 || merged[0] != "new.cpp" {
		t.Fatalf("merge = %#v, want primary-first with sticky fill", merged)
	}
	existing := filterExistingProjectRelPaths(tmpDir, merged)
	if len(existing) != 2 {
		t.Fatalf("existing = %#v, want new.cpp + old.cpp (gone dropped)", existing)
	}
	events := buildCodingSubAgentCodeFileEvents(
		"coding-workbench-test",
		tmpDir,
		existing,
		nil,
	)
	if len(events) != 2 {
		t.Fatalf("events = %#v, want old.cpp + new.cpp", events)
	}
	paths := map[string]bool{}
	for _, e := range events {
		paths[e.FilePath] = true
		if e.OpType != "modify" || !e.ForceOpen {
			t.Fatalf("event = %#v, want modify forceOpen", e)
		}
	}
	if !paths["old.cpp"] || !paths["new.cpp"] {
		t.Fatalf("paths = %#v", paths)
	}
}

func TestMergePreviewPathsPreferFirstCapsAndDedupes(t *testing.T) {
	got := mergePreviewPathsPreferFirst(
		[]string{"a.go", "b.go", "a.go"},
		[]string{"b.go", "c.go", "d.go"},
		3,
	)
	if len(got) != 3 || got[0] != "a.go" || got[1] != "b.go" || got[2] != "c.go" {
		t.Fatalf("got %#v", got)
	}
}

func TestCodePreviewRouteProjectPathUsesTabPathFromOwner(t *testing.T) {
	tabPath := `D:\data\tasks\hello-123`
	execDir := `D:\testprj6`
	owner := projectSessionOwnerID(tabPath)
	got := codePreviewRouteProjectPath(owner, execDir)
	if got != normalizeProjectSessionPath(tabPath) {
		t.Fatalf("route = %q, want tab path %q (not execDir %q)", got, tabPath, execDir)
	}
	// Unbound desktop-user falls back to disk path.
	if got := codePreviewRouteProjectPath(desktopUserID, execDir); got != execDir {
		t.Fatalf("unbound route = %q, want execDir %q", got, execDir)
	}
	// Empty owner falls back to disk path.
	if got := codePreviewRouteProjectPath("", execDir); got != execDir {
		t.Fatalf("empty owner route = %q, want execDir", got)
	}
}

func TestFirstNonEmptyRoutePath(t *testing.T) {
	if got := firstNonEmptyRoutePath(`D:\exec`, `D:\tab`); got != `D:\tab` {
		t.Fatalf("explicit route = %q", got)
	}
	if got := firstNonEmptyRoutePath(`D:\exec`, ""); got != `D:\exec` {
		t.Fatalf("empty override = %q", got)
	}
	if got := firstNonEmptyRoutePath(`D:\exec`); got != `D:\exec` {
		t.Fatalf("no override = %q", got)
	}
	if got := firstNonEmptyRoutePath(`D:\exec`, "  "); got != `D:\exec` {
		t.Fatalf("whitespace override = %q", got)
	}
}

func TestShouldStickyMergePreviewScan(t *testing.T) {
	// Scan recovery: no turn audit, no sticky, emit has paths.
	if !shouldStickyMergePreviewScan(nil, nil, nil, []string{"hello.cpp"}) {
		t.Fatal("want merge for pure scan recovery")
	}
	// write_file audit already owns sticky via recordStickyLocalCodingTurn.
	if shouldStickyMergePreviewScan([]string{"a.go"}, nil, nil, []string{"a.go"}) {
		t.Fatal("must not merge when turn audit non-empty")
	}
	if shouldStickyMergePreviewScan(nil, []string{"new.go"}, nil, []string{"new.go"}) {
		t.Fatal("must not merge when turn created non-empty")
	}
	// Sticky fill re-emit — already in sticky, no scan.
	if shouldStickyMergePreviewScan(nil, nil, []string{"old.go"}, []string{"old.go"}) {
		t.Fatal("must not merge when sticky already had history")
	}
	if shouldStickyMergePreviewScan(nil, nil, nil, nil) {
		t.Fatal("empty emit must not merge")
	}
	// Whitespace-only turn paths are ignored → still treated as scan recovery.
	if !shouldStickyMergePreviewScan([]string{"  ", ""}, nil, nil, []string{"hello.cpp"}) {
		t.Fatal("whitespace-only turn audit should not block scan sticky merge")
	}
}

func TestEmitCodingWorkbenchSourcePreviewForceOpenRequiresTurnChanges(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "snake.cpp"), []byte("int main(){return 0;}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "old.cpp"), []byte("int old(){return 1;}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "new.cpp"), []byte("int neu(){return 2;}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	app := &App{}
	var captured []CodeFileEvent
	app.codePreviewEventObserver = func(evt CodeFileEvent) { captured = append(captured, evt) }
	app.codeEventEmitter = NewCodeEventEmitter(app)

	// Read-only turn: sticky history and a tree full of sources are not changes.
	got := emitCodingWorkbenchSourcePreview(app, "turn-read", dir, nil, nil, []string{"old.cpp"}, true, true)
	if len(got) != 0 || len(captured) != 0 {
		t.Fatalf("read-only turn emitted preview paths=%v events=%d", got, len(captured))
	}

	got = emitCodingWorkbenchSourcePreview(app, "turn-edit", dir, []string{"snake.cpp"}, nil, []string{"old.cpp"}, true, true)
	if len(got) != 1 || got[0] != "snake.cpp" {
		t.Fatalf("emitted = %#v, want only snake.cpp", got)
	}
	if len(captured) != 1 {
		t.Fatalf("captured %d events, want the edited file", len(captured))
	}
	if captured[0].FilePath != "snake.cpp" || captured[0].OpType != "modify" || !captured[0].ForceOpen {
		t.Fatalf("event = %+v, want force-open modify of snake.cpp", captured[0])
	}

	captured = nil
	got = emitCodingWorkbenchSourcePreview(app, "turn-create", dir, nil, []string{"new.cpp"}, []string{"old.cpp"}, true, true)
	if len(got) != 1 || got[0] != "new.cpp" {
		t.Fatalf("emitted = %#v, want only new.cpp", got)
	}
	if len(captured) != 1 || captured[0].FilePath != "new.cpp" || captured[0].OpType != "create" || !captured[0].ForceOpen {
		t.Fatalf("event = %+v, want force-open create of new.cpp", captured[0])
	}

	captured = nil
	got = emitCodingWorkbenchSourcePreview(app, "arm", dir, nil, nil, []string{"old.cpp"}, false, false)
	if len(got) != 1 || got[0] != "old.cpp" {
		t.Fatalf("arm restore emitted %#v, want old.cpp", got)
	}
	if len(captured) != 1 || captured[0].ForceOpen || captured[0].OpType != "read" || captured[0].FilePath != "old.cpp" {
		t.Fatalf("arm event = %+v, want a non-opening sticky read", captured[0])
	}
}

func TestEmitCodingWorkbenchSourcePreviewRoutesToManagedTaskTab(t *testing.T) {
	// Route rewrite for a file list built under execDir. End-of-turn emit does
	// not scan; this checks the lower-level event builder and tab path only.
	tmpDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(tmpDir, "hello.cpp"), []byte("int main(){return 0;}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	tabPath := normalizeProjectSessionPath(`D:\data\tasks\cpp-hello-managed`)
	scanned := listCodingWorkbenchPreviewSources(tmpDir, 8)
	if len(scanned) == 0 || scanned[0] != "hello.cpp" {
		t.Fatalf("scan = %#v, want hello.cpp", scanned)
	}
	events := buildCodingSubAgentCodeFileEvents("coding-workbench-eot", tmpDir, scanned, nil)
	events = applyCodeEventRouteProjectPath(events, tabPath)
	if len(events) != 1 {
		t.Fatalf("events = %#v", events)
	}
	if events[0].ProjectPath != tabPath {
		t.Fatalf("ProjectPath = %q, want managed tab %q", events[0].ProjectPath, tabPath)
	}
	if events[0].OpType != "modify" || !events[0].ForceOpen {
		t.Fatalf("want force-open modify for scan restore, got %#v", events[0])
	}
	// Frontend filter would accept when active tab is the managed task path.
	// (Mirrors shouldAcceptCodeEventForProject: exact path match after normalize.)
	if normalizeProjectSessionPath(events[0].ProjectPath) != tabPath {
		t.Fatal("route path not normalized consistently")
	}
}

func TestApplyCodeEventRouteProjectPathRewritesRoutingField(t *testing.T) {
	events := []CodeFileEvent{{
		FilePath:    "hello.cpp",
		ProjectPath: `D:\testprj6`,
		Content:     "int main(){}",
		OpType:      "create",
	}}
	tabPath := `D:\data\tasks\hello-123`
	out := applyCodeEventRouteProjectPath(events, tabPath)
	if len(out) != 1 || out[0].ProjectPath != tabPath {
		t.Fatalf("events = %#v, want ProjectPath=%q", out, tabPath)
	}
	// Content/path for disk must stay intact.
	if out[0].FilePath != "hello.cpp" || out[0].Content != "int main(){}" {
		t.Fatalf("rewrote non-routing fields: %#v", out[0])
	}
}

func TestBuildCodingSubAgentCodeFileEventsThenRouteForManagedTaskTab(t *testing.T) {
	// Simulates pure-coding: files live under execDir; frontend tab filters on task dir.
	tmpDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(tmpDir, "hello.cpp"), []byte("#include <iostream>\n"), 0644); err != nil {
		t.Fatal(err)
	}
	tabPath := `C:\Users\ma139\.maclaw\data\tasks\cpp-hello-1`
	events := buildCodingSubAgentCodeFileEvents("coding-workbench-test", tmpDir, []string{"hello.cpp"}, []string{"hello.cpp"})
	events = applyCodeEventRouteProjectPath(events, tabPath)
	if len(events) != 1 {
		t.Fatalf("events = %#v", events)
	}
	if events[0].ProjectPath != tabPath {
		t.Fatalf("ProjectPath = %q, want tab path %q so frontend accepts the event", events[0].ProjectPath, tabPath)
	}
	if events[0].FilePath != "hello.cpp" || !strings.Contains(events[0].Content, "iostream") {
		t.Fatalf("event content/path wrong: %#v", events[0])
	}
	if events[0].AbsPath == "" || !strings.Contains(events[0].AbsPath, "hello.cpp") {
		t.Fatalf("AbsPath should still point at disk file: %q", events[0].AbsPath)
	}
}

func TestCodingWorkbenchPreviewRestoreSessionIDStable(t *testing.T) {
	if a, b := codingWorkbenchPreviewRestoreSessionID("u1"), codingWorkbenchPreviewRestoreSessionID("u1"); a != b {
		t.Fatalf("session ids differ: %q vs %q", a, b)
	}
	if codingWorkbenchPreviewRestoreSessionID("u1") == codingWorkbenchPreviewRestoreSessionID("u2") {
		t.Fatal("different users should not share restore session id")
	}
}

func TestLocalToolCodePreviewOriginalGuardsSizeAndBinary(t *testing.T) {
	tmpDir := t.TempDir()
	textPath := filepath.Join(tmpDir, "preview.txt")
	if err := os.WriteFile(textPath, []byte("before\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if got, ok := localToolCodePreviewOriginal(textPath); got != "before\n" || !ok {
		t.Fatalf("text original = %q, %v; want before, true", got, ok)
	}

	emptyPath := filepath.Join(tmpDir, "empty.txt")
	if err := os.WriteFile(emptyPath, nil, 0644); err != nil {
		t.Fatal(err)
	}
	if got, ok := localToolCodePreviewOriginal(emptyPath); got != "" || !ok {
		t.Fatalf("empty original = %q, %v; want empty, true", got, ok)
	}

	binaryPath := filepath.Join(tmpDir, "preview.bin")
	if err := os.WriteFile(binaryPath, []byte{0xff, 0x00, 0x01}, 0644); err != nil {
		t.Fatal(err)
	}
	if got, ok := localToolCodePreviewOriginal(binaryPath); got != "" || ok {
		t.Fatalf("binary original = %q, %v; want empty, false", got, ok)
	}

	largePath := filepath.Join(tmpDir, "large.txt")
	if err := os.WriteFile(largePath, make([]byte, maxCodeFileSize+1), 0644); err != nil {
		t.Fatal(err)
	}
	if got, ok := localToolCodePreviewOriginal(largePath); got != "" || ok {
		t.Fatalf("large original length = %d, %v; want empty, false", len(got), ok)
	}
}

func TestBuildCodingSubAgentCodeFileEventsSkipsMissingAndLargeFiles(t *testing.T) {
	tmpDir := t.TempDir()
	largePath := filepath.Join(tmpDir, "large.go")
	if err := os.WriteFile(largePath, make([]byte, maxCodeFileSize+1), 0644); err != nil {
		t.Fatal(err)
	}

	events := buildCodingSubAgentCodeFileEvents("subagent-test", tmpDir, []string{"missing.go", "large.go"}, nil)
	if len(events) != 0 {
		t.Fatalf("events = %#v, want none", events)
	}
}

func TestBuildCodingSubAgentCodeFileEventsSkipsBinaryFiles(t *testing.T) {
	tmpDir := t.TempDir()
	binaryPath := filepath.Join(tmpDir, "asset.bin")
	if err := os.WriteFile(binaryPath, []byte{'p', 'k', 0, 1, 2}, 0644); err != nil {
		t.Fatal(err)
	}
	invalidUTF8Path := filepath.Join(tmpDir, "invalid.txt")
	if err := os.WriteFile(invalidUTF8Path, []byte{0xff, 0xfe, 0xfd}, 0644); err != nil {
		t.Fatal(err)
	}

	events := buildCodingSubAgentCodeFileEvents("subagent-test", tmpDir, []string{"asset.bin", "invalid.txt"}, nil)
	if len(events) != 0 {
		t.Fatalf("events = %#v, want none", events)
	}
}

func TestBuildCodingSubAgentCodeFileEventsEmitsImagePathOnly(t *testing.T) {
	tmpDir := t.TempDir()
	pngPath := filepath.Join(tmpDir, "shot.png")
	if err := os.WriteFile(pngPath, []byte{0x89, 'P', 'N', 'G', 0, 1}, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "asset.bin"), []byte{0, 1, 2}, 0644); err != nil {
		t.Fatal(err)
	}
	svgPath := filepath.Join(tmpDir, "icon.svg")
	if err := os.WriteFile(svgPath, []byte("<svg xmlns=\"http://www.w3.org/2000/svg\"></svg>\n"), 0644); err != nil {
		t.Fatal(err)
	}

	if !isCodePreviewImageFile("shot.png") || isCodePreviewImageFile("icon.svg") || isCodePreviewImageFile("asset.bin") {
		t.Fatal("image classification drifted from the preview pane")
	}
	if !cloudAgentInAppPreviewExt("assets/shot.png") || !cloudAgentInAppPreviewExt("a.pdf") || !cloudAgentInAppPreviewExt("bundle.zip") {
		t.Fatal("png, pdf, and zip must be cacheable for the in-app viewer")
	}
	if cloudAgentInAppPreviewExt("main.cpp") || cloudAgentInAppPreviewExt("notes.doc") || cloudAgentInAppPreviewExt("icon.svg") {
		t.Fatal("source, legacy doc, and svg stay off the binary cache")
	}

	events := buildCodingSubAgentCodeFileEvents("subagent-test", tmpDir, []string{"shot.png", "asset.bin", "icon.svg"}, nil)
	if len(events) != 2 {
		t.Fatalf("events len = %d, want png + svg: %#v", len(events), events)
	}
	var png, svg *CodeFileEvent
	for i := range events {
		switch events[i].FilePath {
		case "shot.png":
			png = &events[i]
		case "icon.svg":
			svg = &events[i]
		}
	}
	if png == nil || png.Content != "" || png.Language != "image" || png.AbsPath != pngPath || !png.ForceOpen || png.OpType != "modify" || png.Original != "" || png.PreviewRevision == "" {
		t.Fatalf("png event = %#v", png)
	}
	if svg == nil || svg.Language == "image" || svg.Content == "" || !svg.ForceOpen {
		t.Fatalf("svg event = %#v", svg)
	}
	unchanged := buildCodingSubAgentCodeFileEvents("subagent-test", tmpDir, []string{"shot.png"}, nil)
	if len(unchanged) != 1 || unchanged[0].PreviewRevision != png.PreviewRevision {
		t.Fatalf("unchanged image revision = %#v, want %q", unchanged, png.PreviewRevision)
	}
	info, err := os.Stat(pngPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pngPath, []byte{0x89, 'P', 'N', 'G', 0, 1, 2}, 0644); err != nil {
		t.Fatal(err)
	}
	later := info.ModTime().Add(time.Second)
	if err := os.Chtimes(pngPath, later, later); err != nil {
		t.Fatal(err)
	}
	rewritten := buildCodingSubAgentCodeFileEvents("subagent-test", tmpDir, []string{"shot.png"}, nil)
	if len(rewritten) != 1 || rewritten[0].PreviewRevision == "" || rewritten[0].PreviewRevision == png.PreviewRevision {
		t.Fatalf("rewritten image revision = %#v, want a new stamp after %q", rewritten, png.PreviewRevision)
	}
}

func TestBuildCodingSubAgentCodeFileEventsKeepsImageAboveTextCap(t *testing.T) {
	tmpDir := t.TempDir()
	pngPath := filepath.Join(tmpDir, "wide.png")
	file, err := os.Create(pngPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Truncate(maxCodeFileSize + 1); err != nil {
		file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}

	events := buildCodingSubAgentCodeFileEvents("subagent-test", tmpDir, []string{"wide.png"}, nil)
	if len(events) != 1 || events[0].Content != "" || events[0].Language != "image" || events[0].AbsPath != pngPath || events[0].PreviewRevision == "" {
		t.Fatalf("events = %#v", events)
	}
}

func TestBuildCodingSubAgentCodeFileEventsSkipsOutsideProject(t *testing.T) {
	projectDir := t.TempDir()
	outsideDir := t.TempDir()
	insidePath := filepath.Join(projectDir, "inside.go")
	outsidePath := filepath.Join(outsideDir, "outside.go")
	if err := os.WriteFile(insidePath, []byte("package main\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outsidePath, []byte("package outside\n"), 0644); err != nil {
		t.Fatal(err)
	}

	events := buildCodingSubAgentCodeFileEvents("subagent-test", projectDir, []string{"inside.go", outsidePath}, nil)
	if len(events) != 1 {
		t.Fatalf("events len = %d, want 1: %#v", len(events), events)
	}
	if events[0].FilePath != "inside.go" {
		t.Fatalf("event path = %q, want inside.go", events[0].FilePath)
	}
}

func TestIsCodePreviewTextContentAllowsUTF8Text(t *testing.T) {
	if !isCodePreviewTextContent([]byte("package main\n// 中文\n")) {
		t.Fatal("valid UTF-8 source text should be allowed")
	}
}

func TestCodingSubAgentCodeSessionID(t *testing.T) {
	if got := codingSubAgentCodeSessionID(" delegate ", " user-1 "); got != "delegate:user-1" {
		t.Fatalf("session id = %q, want delegate:user-1", got)
	}
	if got := codingSubAgentCodeSessionID("", ""); got != "subagent" {
		t.Fatalf("empty session id = %q, want subagent", got)
	}
}

func TestNewCodingSubAgentCodeSessionIDIsUniquePerRun(t *testing.T) {
	first := newCodingSubAgentCodeSessionID("delegate", "user-1")
	second := newCodingSubAgentCodeSessionID("delegate", "user-1")
	if first == second {
		t.Fatalf("session ids should be unique per run, both were %q", first)
	}
	if !strings.HasPrefix(first, "delegate:user-1:") || !strings.HasPrefix(second, "delegate:user-1:") {
		t.Fatalf("session ids should keep base prefix, got %q and %q", first, second)
	}
}

func TestEmitCodeFileEvents_ExtractsFromSummary(t *testing.T) {
	tmpDir := t.TempDir()
	testFile := filepath.Join(tmpDir, "main.go")
	if err := os.WriteFile(testFile, []byte("package main"), 0644); err != nil {
		t.Fatal(err)
	}

	app := &App{}
	emitter := NewCodeEventEmitter(app)
	app.codeEventEmitter = emitter

	m := &RemoteSessionManager{app: app}
	s := &RemoteSession{ID: "test-session", ProjectPath: tmpDir}

	// SDK events may not have RelatedFile set, but have file path in Summary
	absPath := filepath.Join(tmpDir, "main.go")
	events := []ImportantEvent{
		{Type: "file.change", RelatedFile: "", Summary: "Modified " + absPath},
	}
	// Should not panic — extracts file path from summary
	m.emitCodeFileEvents(s, events)
}

// ---------------------------------------------------------------------------
// gitShowOriginal tests
// ---------------------------------------------------------------------------

func TestGitShowOriginal_EmptyProjectPath(t *testing.T) {
	result := gitShowOriginal("", "/some/file.go")
	if result != "" {
		t.Errorf("gitShowOriginal with empty project path should return empty string, got %q", result)
	}
}

func TestGitShowOriginal_NonGitDir(t *testing.T) {
	tmpDir := t.TempDir()
	testFile := filepath.Join(tmpDir, "test.go")
	if err := os.WriteFile(testFile, []byte("package main"), 0644); err != nil {
		t.Fatal(err)
	}
	// tmpDir is not a git repo, so git show should fail gracefully
	result := gitShowOriginal(tmpDir, testFile)
	if result != "" {
		t.Errorf("gitShowOriginal in non-git dir should return empty string, got %q", result)
	}
}

// ---------------------------------------------------------------------------
// App.codeEventEmitter initialization test
// ---------------------------------------------------------------------------

func TestApp_CodeEventEmitter_InitializedInStartup(t *testing.T) {
	// Verify the field exists on App struct and can be set
	app := &App{}
	app.codeEventEmitter = NewCodeEventEmitter(app)
	if app.codeEventEmitter == nil {
		t.Fatal("codeEventEmitter should not be nil after initialization")
	}
	if app.codeEventEmitter.app != app {
		t.Error("codeEventEmitter.app should reference the App instance")
	}
}

func TestExtractRemoteReadPreviewContent_StripsSSHEnvelopeAndLineNumbers(t *testing.T) {
	raw := "[ssh-1] 状态: done\n$ python3 -c '...'\n1\tpackage main\n2\t\n3\tfunc main() {}\n"
	if got, want := extractRemoteReadPreviewContent(raw), "package main\n\nfunc main() {}"; got != want {
		t.Fatalf("preview content = %q, want %q", got, want)
	}
}

func TestExtractRemoteReadPreviewContent_EmptyRemoteFile(t *testing.T) {
	raw := "[ssh-1] 状态: done\n$ python3 -c '...'\n[remote read_file EOF: offset 1 is beyond scanned file length 0]"
	if got := extractRemoteReadPreviewContent(raw); got != "" {
		t.Fatalf("preview content = %q, want empty", got)
	}
}

func TestRemotePreviewOutputIsTruncated(t *testing.T) {
	if !remotePreviewOutputIsTruncated("prefix\n... (truncated) ...\nsuffix") {
		t.Fatal("expected SSH middle truncation marker to be detected")
	}
	if remotePreviewOutputIsTruncated("complete source") {
		t.Fatal("complete source must not be treated as truncated")
	}
	if !remotePreviewOutputIsTransportTruncated("prefix\r\n... (truncated) ...\r\nsuffix") {
		t.Fatal("expected CRLF SSH truncation marker to be detected")
	}
}

func TestRemotePreviewCaptureIsTheWholeFileNotAnAgentPage(t *testing.T) {
	if remotePreviewMaxCaptureBytes() >= 1<<20 || remotePreviewMaxCaptureBytes() <= 0 {
		t.Fatalf("preview capture budget = %d, want a positive size under the 1MB exec-channel cap", remotePreviewMaxCaptureBytes())
	}
	decoded := decodeRemotePythonCommandForTest(t, remotePreviewFileCommand("/home/znsoft/prj8/src/i18n.cpp"))
	for _, want := range []string{"preview_file.read", remotePreviewEndPrefix, "preview_truncated", "bytes="} {
		if !strings.Contains(decoded, want) {
			t.Fatalf("preview command missing %q\n%s", want, decoded)
		}
	}
	for _, banned := range []string{"shown >= limit", "limit = 100", "limit = 2000", "[remote read_file truncated:"} {
		if strings.Contains(decoded, banned) {
			t.Fatalf("preview command still uses the agent page protocol %q\n%s", banned, decoded)
		}
	}
	python, err := exec.LookPath("python")
	if err != nil {
		t.Skip("python is not on PATH")
	}
	scriptPath := filepath.Join(t.TempDir(), "preview.py")
	if err := os.WriteFile(scriptPath, []byte(decoded), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(python, "-m", "py_compile", scriptPath).CombinedOutput(); err != nil {
		t.Fatalf("preview python does not compile: %v\n%s\n%s", err, out, decoded)
	}
}

func remotePreviewTestCapture(content string, truncated bool) string {
	bit := "0"
	if truncated {
		bit = "1"
	}
	return content + "\n" + remotePreviewEndPrefix + bit + " bytes=" + strconv.Itoa(len(content)) + "]\n"
}

func TestParseRemotePreviewCapture(t *testing.T) {
	content, truncated, ok := parseRemotePreviewCapture(remotePreviewTestCapture("int main() {}", false))
	if !ok || truncated || content != "int main() {}" {
		t.Fatalf("complete file = %q truncated=%v ok=%v", content, truncated, ok)
	}
	content, truncated, ok = parseRemotePreviewCapture(remotePreviewTestCapture("line", true))
	if !ok || !truncated || content != "line" {
		t.Fatalf("budget cut = %q truncated=%v ok=%v", content, truncated, ok)
	}
	content, truncated, ok = parseRemotePreviewCapture(remotePreviewTestCapture("the word truncated is source", false))
	if !ok || truncated || content != "the word truncated is source" {
		t.Fatalf("source text must not become a truncated preview: %q truncated=%v ok=%v", content, truncated, ok)
	}
	content, truncated, ok = parseRemotePreviewCapture(remotePreviewTestCapture("kept\n", false))
	if !ok || truncated || content != "kept\n" {
		t.Fatalf("trailing newline = %q truncated=%v ok=%v", content, truncated, ok)
	}
	framed := remotePreviewTestCapture("    int x;  \n", false)
	content, truncated, ok = parseRemotePreviewCapture("channel-noise\n" + framed)
	if !ok || truncated || content != "    int x;  \n" {
		t.Fatalf("channel prefix = %q truncated=%v ok=%v", content, truncated, ok)
	}
	content, truncated, ok = parseRemotePreviewCapture("NOISE" + remotePreviewTestCapture("int x;\n", false))
	if !ok || truncated || content != "int x;\n" {
		t.Fatalf("glued channel prefix = %q truncated=%v ok=%v", content, truncated, ok)
	}
	content, truncated, ok = parseRemotePreviewCapture(remotePreviewTestCapture("", false))
	if !ok || truncated || content != "" {
		t.Fatalf("empty file = %q truncated=%v ok=%v", content, truncated, ok)
	}
	if _, _, ok = parseRemotePreviewCapture("hello\n" + remotePreviewEndPrefix + "0 bytes=99]\n"); ok {
		t.Fatal("a trailer whose byte count does not fit the capture must be rejected")
	}
	if _, _, ok = parseRemotePreviewCapture("hello\n" + remotePreviewEndPrefix + "0]\n"); ok {
		t.Fatal("a trailer without its byte count must be rejected")
	}
	if _, _, ok = parseRemotePreviewCapture("no trailer\n"); ok {
		t.Fatal("a capture without the completeness trailer must be rejected")
	}
	if _, _, ok = parseRemotePreviewCapture(remotePreviewBinaryMarker + "\n"); ok {
		t.Fatal("binary capture must not become a text preview")
	}
	if _, _, ok = parseRemotePreviewCapture(""); ok {
		t.Fatal("empty capture must be rejected")
	}
	mention := "see " + remotePreviewBinaryMarker + " in a comment\n"
	if _, _, ok = parseRemotePreviewCapture(mention); ok {
		t.Fatal("a source mention of the binary marker is not a preview")
	}
	if remotePreviewCaptureIsBinary(mention) {
		t.Fatal("a source mention of the binary marker must not be classified as a binary file")
	}
	if !remotePreviewCaptureIsBinary(remotePreviewBinaryMarker + "\n") {
		t.Fatal("the binary marker alone is a binary capture")
	}
	if !remotePreviewCaptureIsBinary("channel-noise\n" + remotePreviewBinaryMarker + "\n") {
		t.Fatal("a channel prefix must not hide the binary signal")
	}
	marked := "see " + remotePreviewBinaryMarker + "\n"
	content, truncated, ok = parseRemotePreviewCapture(remotePreviewTestCapture(marked, false))
	if !ok || truncated || content != marked || remotePreviewCaptureIsBinary(remotePreviewTestCapture(marked, false)) {
		t.Fatalf("marker text inside a framed file = %q truncated=%v ok=%v", content, truncated, ok)
	}
}

func TestRemotePreviewDeliveryDoesNotTreatOldCutAsCurrentTruncation(t *testing.T) {
	original, missing, truncated := remotePreviewDelivery("old-head", true, false, false)
	if original != "" || !missing || truncated {
		t.Fatalf("shrunk file: original=%q missing=%v truncated=%v", original, missing, truncated)
	}
	original, missing, truncated = remotePreviewDelivery("old full", false, false, false)
	if original != "old full" || missing || truncated {
		t.Fatalf("whole file: original=%q missing=%v truncated=%v", original, missing, truncated)
	}
	original, missing, truncated = remotePreviewDelivery("old-head", true, true, false)
	if original != "" || !missing || !truncated {
		t.Fatalf("still over budget: original=%q missing=%v truncated=%v", original, missing, truncated)
	}
	original, missing, truncated = remotePreviewDelivery("", false, false, true)
	if original != "" || !missing || truncated {
		t.Fatalf("missing before-image: original=%q missing=%v truncated=%v", original, missing, truncated)
	}
}

func TestRemoteReadFilePageIsNotPreviewTruncation(t *testing.T) {
	page := "1\tline\n[remote read_file truncated: showing lines 1-100; call again with offset=101]\n"
	if !remotePreviewOutputIsTruncated(page) {
		t.Fatal("the agent page marker still means the model should request the next page")
	}
	if _, _, ok := parseRemotePreviewCapture(page); ok {
		t.Fatal("an agent page must not parse as preview file bytes")
	}
	numbered := "1\tline\n2\tmore\n"
	if _, _, ok := parseRemotePreviewCapture(numbered); ok {
		t.Fatal("numbered agent output is not the file")
	}
}

func TestPreviewCaptureKeepsSourceBytesThatTerminalCompactionRemoves(t *testing.T) {
	raw := remotePreviewTestCapture("    int x;  \n", false)
	content, truncated, ok := parseRemotePreviewCapture(raw)
	if !ok || truncated || content != "    int x;  \n" {
		t.Fatalf("capture = %q truncated=%v ok=%v", content, truncated, ok)
	}
	compacted, _, compactedOK := parseRemotePreviewCapture(remote.CompactPtyOutput(raw))
	if compactedOK && compacted == content {
		t.Fatal("terminal compaction rewrites source bytes and must not be the preview capture")
	}
}

func TestRemotePreviewScriptPreservesFileBytes(t *testing.T) {
	python, err := exec.LookPath("python")
	if err != nil {
		t.Skip("python is not on PATH")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "i18n.cpp")
	body := []byte("    const char *s = \"sys\";  \n字符串\n")
	if err := os.WriteFile(path, body, 0o644); err != nil {
		t.Fatal(err)
	}
	content, truncated, ok := runRemotePreviewScript(t, python, path)
	if !ok || truncated || content != string(body) {
		t.Fatalf("preview bytes = %q truncated=%v ok=%v", content, truncated, ok)
	}

	markerPath := filepath.Join(dir, "marker.cpp")
	markerBody := []byte("note [remote preview end truncated=0 bytes=1]\nkept\n")
	if err := os.WriteFile(markerPath, markerBody, 0o644); err != nil {
		t.Fatal(err)
	}
	content, truncated, ok = runRemotePreviewScript(t, python, markerPath)
	if !ok || truncated || content != string(markerBody) {
		t.Fatalf("trailer text inside the file = %q truncated=%v ok=%v", content, truncated, ok)
	}

	budget := remotePreviewMaxCaptureBytes()
	exactPath := filepath.Join(dir, "exact.cpp")
	exact := strings.Repeat("a", budget)
	if err := os.WriteFile(exactPath, []byte(exact), 0o644); err != nil {
		t.Fatal(err)
	}
	content, truncated, ok = runRemotePreviewScript(t, python, exactPath)
	if !ok || truncated || content != exact {
		t.Fatalf("file that fills the budget must stay whole: len=%d truncated=%v ok=%v", len(content), truncated, ok)
	}
	head := strings.Repeat("a", budget-len("字"))
	largePath := filepath.Join(dir, "boundary.cpp")
	if err := os.WriteFile(largePath, []byte(head+"字tail"), 0o644); err != nil {
		t.Fatal(err)
	}
	content, truncated, ok = runRemotePreviewScript(t, python, largePath)
	if !ok || !truncated || content != head+"字" {
		t.Fatalf("complete character on the budget boundary was dropped: len=%d truncated=%v ok=%v", len(content), truncated, ok)
	}

	midHead := strings.Repeat("b", budget-1)
	midPath := filepath.Join(dir, "midrune.cpp")
	if err := os.WriteFile(midPath, []byte(midHead+"字"), 0o644); err != nil {
		t.Fatal(err)
	}
	content, truncated, ok = runRemotePreviewScript(t, python, midPath)
	if !ok || !truncated || content != midHead {
		t.Fatalf("partial rune leaked or a complete byte was dropped: len=%d truncated=%v ok=%v", len(content), truncated, ok)
	}

	emoji := "😀"
	emojiHead := strings.Repeat("c", budget-len(emoji))
	emojiPath := filepath.Join(dir, "emoji.cpp")
	if err := os.WriteFile(emojiPath, []byte(emojiHead+emoji+"tail"), 0o644); err != nil {
		t.Fatal(err)
	}
	content, truncated, ok = runRemotePreviewScript(t, python, emojiPath)
	if !ok || !truncated || content != emojiHead+emoji {
		t.Fatalf("complete 4-byte character on the budget boundary was dropped: len=%d truncated=%v ok=%v", len(content), truncated, ok)
	}
}

func runRemotePreviewScript(t *testing.T, python, path string) (string, bool, bool) {
	t.Helper()
	script := decodeRemotePythonCommandForTest(t, remotePreviewFileCommand(path))
	out, err := exec.Command(python, "-c", script).Output()
	if err != nil {
		t.Fatalf("preview script for %s: %v", path, err)
	}
	return parseRemotePreviewCapture(string(out))
}

func TestRemoteSourcePreviewRequiresFirstFileRange(t *testing.T) {
	for _, offset := range []int{0, 1} {
		if !remoteReadCanUpdatePreview(offset) {
			t.Fatalf("offset %d should be eligible for first-file preview", offset)
		}
	}
	for _, offset := range []int{2, 100} {
		if remoteReadCanUpdatePreview(offset) {
			t.Fatalf("offset %d must not replace the complete-file preview", offset)
		}
	}
}

func TestRemoteSourcePreviewSessionID_IsolatedPerAgentRun(t *testing.T) {
	first := &RemoteCodingSubAgent{sessionID: "ssh-shared"}
	second := &RemoteCodingSubAgent{sessionID: "ssh-shared"}
	first.SetSourcePreviewEnabled(true)
	second.SetSourcePreviewEnabled(true)

	if !strings.HasPrefix(first.sourcePreviewSessionID, "remote:ssh-shared:") {
		t.Fatalf("unexpected preview session ID: %q", first.sourcePreviewSessionID)
	}
	if first.sourcePreviewSessionID == second.sourcePreviewSessionID {
		t.Fatal("concurrent remote coding runs must have distinct preview session IDs")
	}
}

func TestRemoteSourcePreview_IsExplicitlyOptIn(t *testing.T) {
	agent := &RemoteCodingSubAgent{sessionID: "ssh-1"}
	if agent.sourcePreviewEnabled || agent.sourcePreviewSessionID != "" {
		t.Fatal("remote source preview must be disabled by default")
	}
	agent.SetSourcePreviewEnabled(true)
	if !agent.sourcePreviewEnabled || agent.sourcePreviewSessionID == "" {
		t.Fatal("explicit enable should create a preview session")
	}
	agent.SetSourcePreviewEnabled(false)
	if agent.sourcePreviewEnabled || agent.sourcePreviewSessionID != "" {
		t.Fatal("disable should clear the preview session")
	}
}

func TestBuildRemoteCodingCodeFileEvent_ForceOpensRightHandPanel(t *testing.T) {
	tabPath := `D:\workprj\aicoder\data\tasks\linux-sysinfo`
	// Writes open the right-hand pane; a read only fills a background tab so
	// exploration cannot pop the pane over the user's screen.
	forceOpenByOp := map[string]bool{"read": false, "modify": true, "create": true}
	for _, op := range []string{"read", "modify", "create"} {
		evt := buildRemoteCodingCodeFileEvent(
			"remote:ssh-1:1:1",
			tabPath,
			"/home/user/proj/src/main.go",
			"package main\n",
			"",
			op,
			false,
			false,
		)
		if evt.ForceOpen != forceOpenByOp[op] {
			t.Fatalf("op %s: ForceOpen = %v, want %v", op, evt.ForceOpen, forceOpenByOp[op])
		}
		if evt.AutoOpenPreview != forceOpenByOp[op] {
			t.Fatalf("op %s: AutoOpenPreview = %v, want %v", op, evt.AutoOpenPreview, forceOpenByOp[op])
		}
		if evt.OpType != op {
			t.Fatalf("opType = %q, want %q", evt.OpType, op)
		}
		if evt.FileName != "main.go" {
			t.Fatalf("fileName = %q, want main.go", evt.FileName)
		}
		if evt.ProjectPath != tabPath {
			t.Fatalf("ProjectPath = %q, want local tab path %q (not the remote SSH path)", evt.ProjectPath, tabPath)
		}
		if evt.FilePath != "/home/user/proj/src/main.go" {
			t.Fatalf("FilePath = %q, want remote display path", evt.FilePath)
		}
		if evt.Language != "go" {
			t.Fatalf("language = %q, want go", evt.Language)
		}
	}
	empty := buildRemoteCodingCodeFileEvent("remote:ssh-1:1:1", "", "/home/user/proj/src/main.go", "package main\n", "", "read", false, false)
	if empty.ProjectPath != "" {
		t.Fatalf("empty route path must stay empty, got %q", empty.ProjectPath)
	}
}

func TestEmitRemoteCodePreview_SkipsWhenLocalTabPathMissing(t *testing.T) {
	app := &App{}
	app.codeEventEmitter = NewCodeEventEmitter(app)
	agent := &RemoteCodingSubAgent{
		sessionID:  "ssh-1",
		projectDir: "/home/testprj-2",
		handler:    &IMMessageHandler{app: app},
	}
	agent.SetSourcePreviewEnabled(true)
	cb := &remoteCodingCallbacks{agent: agent}
	cb.emitRemoteCodePreview("/home/testprj-2/src/updater.cpp", "#include \"updater.h\"\n", "", "read", true, false)
}

func TestRemoteCodingPreviewRouteProjectPath_UsesLocalTabOwner(t *testing.T) {
	tabPath := `C:\Users\ma139\.maclaw\data\tasks\linux-sysinfo`
	agent := &RemoteCodingSubAgent{
		loopCtx:    &LoopContext{UserID: projectSessionOwnerID(tabPath)},
		projectDir: "/home/testprj-2",
		workDir:    "/home/testprj-2",
	}
	got := remoteCodingPreviewRouteProjectPath(agent)
	if got != normalizeProjectSessionPath(tabPath) {
		t.Fatalf("route path = %q, want local tab %q (not remote %q)", got, tabPath, agent.projectDir)
	}
	if remoteCodingPreviewRouteProjectPath(&RemoteCodingSubAgent{projectDir: "/home/testprj-2"}) != "" {
		t.Fatal("missing session owner must not invent a remote project path")
	}
	cb := &remoteCodingCallbacks{agent: agent}
	if cb.previewRouteProjectPath() != got {
		t.Fatalf("callback route path = %q, want %q", cb.previewRouteProjectPath(), got)
	}
}

func TestEmitRemoteCodePreview_RespectsSourcePreviewOptIn(t *testing.T) {
	// Disabled by default: must be a no-op (no panic with nil handler fields either).
	cb := &remoteCodingCallbacks{agent: &RemoteCodingSubAgent{sessionID: "ssh-1"}}
	cb.emitRemoteCodePreview("/remote/main.go", "package main\n", "", "read", false, false)

	// Enabled with real emitter + nil ctx: EmitCodeFileEvent is a silent no-op.
	app := &App{}
	app.codeEventEmitter = NewCodeEventEmitter(app)
	agent := &RemoteCodingSubAgent{
		sessionID: "ssh-1",
		handler:   &IMMessageHandler{app: app},
	}
	agent.SetSourcePreviewEnabled(true)
	cb = &remoteCodingCallbacks{agent: agent}
	cb.emitRemoteCodePreview("/remote/main.go", "package main\n", "", "modify", false, false)
}
