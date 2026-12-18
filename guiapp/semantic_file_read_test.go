package guiapp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/intent"
	"github.com/RapidAI/CodeClaw/corelib/tool"
)

func fileReadClassification() *intent.ClassificationResult {
	return &intent.ClassificationResult{
		Primary:    intent.LabelFileRead,
		Confidence: .98,
		ToolNames:  []string{"read_file", "list_directory", "search_files"},
	}
}

func TestIMSemanticFileReadUsesClosedHostAdapter(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry(), unifiedClassifier: semanticClassifierForLabel(t, intent.LabelFileRead)}
	h.semanticTrustedFileRead = func(userID, path, query, filePattern string, startLine int) (string, error) {
		t.Fatalf("planning must not execute read user=%q path=%q", userID, path)
		return "", nil
	}
	registerBuiltinTools(h.registry, h)
	registerNonCodeTools(h.registry, &App{testHomeDir: t.TempDir()})
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassification(
		"user-1", "看看 notes.txt", "lansenger", "root-fread", "turn-fread", fileReadClassification(),
	)
	if err != nil || !handled || surface == nil || len(defs) < 1 {
		t.Fatalf("defs=%#v handled=%v surface=%#v err=%v", defs, handled, surface, err)
	}
	selection := surface.plan.Selections[0]
	if selection.AdapterName != semanticTrustedFileReadAdapter || selection.FitProof.MatchedCapability != tool.CapabilityFSReadLocal {
		t.Fatalf("selection=%+v", selection)
	}
	if semanticSelectionRequiresReceipt(selection) {
		t.Fatalf("read-only file inspect must not require a receipt: %+v", selection.Effects)
	}
	definition := defs[0]["function"].(map[string]interface{})
	name := extractToolName(defs[0])
	assertManagedModelName(t, name, definition, selection, "read_file", "list_directory", "search_files", "read_tool_result")
	properties := definition["parameters"].(map[string]interface{})["properties"].(map[string]interface{})
	if _, ok := properties["path"]; !ok || len(properties) != 4 {
		t.Fatalf("file read schema=%#v", properties)
	}
	// file_pattern locates files by name. start_line is the host-fixed page
	// cursor. Both name outcomes path and query cannot reach. The forbidden
	// list is the legacy knob set, not these two fields.
	if _, ok := properties["file_pattern"]; !ok {
		t.Fatalf("managed file read cannot locate files by name: %#v", properties)
	}
	startLineSpec, _ := properties["start_line"].(map[string]interface{})
	if startLineSpec["description"] != "1-based start of one host-sized text page. The page length is fixed. Do not combine with query or file_pattern. For a .pptx this is the 1-based slide where a 3-slide visual check starts; omit it to see the first slides." {
		t.Fatalf("model-facing start_line description=%#v", startLineSpec)
	}
	// The renderer publishes the capability summary, not the adapter's
	// function description. The page contract has to live on the property.
	if fnDesc, _ := definition["description"].(string); !strings.HasPrefix(fnDesc, "Read or search local filesystem content") || strings.Contains(fnDesc, "host-sized") {
		t.Fatalf("rendered description=%q", fnDesc)
	}
	for _, forbidden := range []string{
		"lines", "offset", "end_line", "file_path", "content", "save_path",
		"channel", "destination", "group_name", "max_results", "include_hidden",
		"include_dirs", "type", "exclude", "project_path",
	} {
		if _, exists := properties[forbidden]; exists {
			t.Fatalf("model-facing file read schema exposed %q: %#v", forbidden, properties)
		}
	}
	cb := &sharedAgentLoopCallbacks{handler: h, semanticSurface: surface}
	if got := cb.ExecuteTool(semanticTrustedFileReadAdapter, `{"path":"notes.txt"}`); !strings.Contains(got, "selection_not_authorized") {
		t.Fatalf("direct adapter call=%q", got)
	}
	if got := cb.ExecuteTool(name, `{"path":"notes.txt","lines":20,"file_path":"C:/src"}`); !strings.Contains(got, "parameter_unknown_field") && !strings.Contains(got, "parameter_reserved_field") {
		t.Fatalf("forged read fields=%q", got)
	}
}

func TestIMSemanticFileReadExecutesPathQueryWithoutKeywordBranch(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry(), unifiedClassifier: semanticClassifierForLabel(t, intent.LabelFileRead)}
	var seenPath, seenQuery, seenPattern string
	var seenStart int
	var seenCalls int
	h.semanticTrustedFileRead = func(userID, path, query, filePattern string, startLine int) (string, error) {
		if userID != "user-1" {
			t.Fatalf("principal=%q", userID)
		}
		seenPath, seenQuery, seenPattern, seenStart = path, query, filePattern, startLine
		seenCalls++
		return "hello workspace", nil
	}
	registerBuiltinTools(h.registry, h)
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassification(
		"user-1", "列出目录再搜一下", "lansenger", "root-fread-exec", "turn-fread-exec", fileReadClassification(),
	)
	if err != nil || !handled || surface == nil || len(defs) < 1 {
		t.Fatalf("defs=%#v handled=%v err=%v", defs, handled, err)
	}
	name := extractToolName(defs[0])
	cb := &sharedAgentLoopCallbacks{handler: h, semanticSurface: surface}
	got := cb.ExecuteTool(name, `{"path":"notes.txt"}`)
	if !strings.Contains(got, "hello workspace") || strings.Contains(got, "read_file") || strings.Contains(got, "list_directory") {
		t.Fatalf("bound read=%q", got)
	}
	if seenPath != "notes.txt" || seenQuery != "" || seenPattern != "" || seenStart != 0 {
		t.Fatalf("dispatch path=%q query=%q file_pattern=%q start_line=%d", seenPath, seenQuery, seenPattern, seenStart)
	}
	// December: fs.read.local is a continuable repeat family — every settled
	// call leaves the next sibling grant on the surface, so the same call keeps
	// executing and dispatching instead of tripping the one-shot replay guard.
	for call := 2; call <= 4; call++ {
		if got := cb.ExecuteTool(name, `{"path":"notes.txt"}`); !strings.Contains(got, "hello workspace") {
			t.Fatalf("repeat read #%d=%q", call, got)
		}
	}
	if seenCalls != 4 {
		t.Fatalf("continuable read family dispatched %d calls, want 4", seenCalls)
	}
}

func TestIMSemanticFileReadRejectsFieldPresenceAndDeliveryTokens(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry(), unifiedClassifier: semanticClassifierForLabel(t, intent.LabelFileRead)}
	h.semanticTrustedFileRead = func(string, string, string, string, int) (string, error) {
		return "[file_base64|text/plain]AAAA", nil
	}
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassification(
		"user-1", "看看 notes.txt", "lansenger", "root-fread-token", "turn-fread-token", fileReadClassification(),
	)
	if err != nil || !handled || surface == nil || len(defs) < 1 {
		t.Fatalf("defs=%#v handled=%v err=%v", defs, handled, err)
	}
	name := extractToolName(defs[0])
	cb := &sharedAgentLoopCallbacks{handler: h, semanticSurface: surface}
	if got := cb.ExecuteTool(name, `{"path":"notes.txt","query":"x","channel":"lansenger"}`); !strings.Contains(got, "parameter_unknown_field") && !strings.Contains(got, "parameter_reserved_field") && !strings.Contains(got, "trusted_file_read_arguments_rejected") {
		t.Fatalf("extra field=%q", got)
	}

	defs, surface, handled, err = h.semanticCallSurfaceForSharedTurnWithIdentityAndClassification(
		"user-1", "看看 notes.txt", "lansenger", "root-fread-token-2", "turn-fread-token-2", fileReadClassification(),
	)
	if err != nil || !handled || surface == nil || len(defs) < 1 {
		t.Fatalf("second defs=%#v handled=%v err=%v", defs, handled, err)
	}
	name = extractToolName(defs[0])
	cb = &sharedAgentLoopCallbacks{handler: h, semanticSurface: surface}
	if got := cb.ExecuteTool(name, `{"path":"notes.txt"}`); !strings.Contains(got, "trusted_file_read_delivery_token") {
		t.Fatalf("delivery token=%q", got)
	}
	if _, err := h.readTrustedFile("", "notes.txt", "", "", 0); err == nil || !strings.Contains(err.Error(), "trusted_file_read_principal_required") {
		t.Fatalf("missing principal err=%v", err)
	}
}

func TestIMSemanticFileReadStaysInsideBoundWorkspace(t *testing.T) {
	h := &IMMessageHandler{}
	if _, err := h.readTrustedFile("user-1", `C:\Windows\System32\drivers\etc\hosts`, "", "", 0); err == nil || !strings.Contains(err.Error(), "trusted_file_read_path_unavailable") {
		t.Fatalf("empty workspace absolute path err=%v", err)
	}

	workspace := t.TempDir()
	principal := desktopUserID + ":" + workspace
	if _, err := h.writeTrustedFile(principal, "notes.txt", "hello workspace", ""); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "alpha.go"), []byte("package alpha\nfunc UniqueNeedle123() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "table.csv"), []byte("name,value\nhello-doc,workspace\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	read, err := h.readTrustedFile(principal, "notes.txt", "", "", 0)
	if err != nil || !strings.Contains(read, "hello workspace") || strings.Contains(read, workspace) || strings.Contains(read, "read_file") {
		t.Fatalf("read=%q err=%v", read, err)
	}
	listed, err := h.readTrustedFile(principal, "", "", "", 0)
	if err != nil || !strings.Contains(listed, "notes.txt") || strings.Contains(listed, workspace) || strings.Contains(listed, "list_directory") {
		t.Fatalf("list=%q err=%v", listed, err)
	}
	searched, err := h.readTrustedFile(principal, "", "UniqueNeedle123", "", 0)
	if err != nil || !strings.Contains(searched, "UniqueNeedle123") || !strings.Contains(searched, "alpha.go") {
		t.Fatalf("search=%q err=%v", searched, err)
	}
	if strings.Contains(searched, workspace) {
		t.Fatalf("search leaked workspace path: %q", searched)
	}
	csv, err := h.readTrustedFile(principal, "table.csv", "", "", 0)
	if err != nil || !strings.Contains(csv, "hello-doc") || strings.Contains(csv, "\x00") {
		t.Fatalf("csv=%q err=%v", csv, err)
	}
	if _, err := h.readTrustedFile(principal, `..\escape.txt`, "", "", 0); err == nil || !strings.Contains(err.Error(), "trusted_file_read_path_rejected") {
		t.Fatalf("escape path err=%v", err)
	}
}

func TestTrustedFileReadUsesDocumentReaderForStructuredFormats(t *testing.T) {
	for _, name := range []string{
		"a.dwg", "a.DWG", "a.dxf", "a.dxfb", "a.glb", "a.gltf",
		"a.epub", "a.mobi", "a.adoc", "a.asciidoc", "a.eml", "a.pdf", "a.docx", "a.csv",
	} {
		if !trustedFileReadUsesDocumentReader(name) {
			t.Errorf("%s should use the document reader", name)
		}
	}
	for _, name := range []string{"a.txt", "a.log", "a.go", "a.md", "a.markdown", "a.json", "a.xml", "a.yaml", "a.yml"} {
		if trustedFileReadUsesDocumentReader(name) {
			t.Errorf("%s should stay a text read", name)
		}
	}
}

const fetchedDocumentDXF = `0
SECTION
2
HEADER
9
$ACADVER
1
AC1032
0
ENDSEC
0
SECTION
2
TABLES
0
TABLE
2
LAYER
5
2
70
1
0
LAYER
5
10
2
TESTLAYER
70
0
62
7
0
ENDTAB
0
ENDSEC
0
SECTION
2
ENTITIES
0
TEXT
5
30
8
TESTLAYER
10
100.0
20
200.0
30
0.0
40
3.5
1
PumpLabel
50
45.0
0
ENDSEC
0
EOF
`

func TestTrustedFileReadDXFUsesDocumentReader(t *testing.T) {
	h := &IMMessageHandler{}
	workspace := t.TempDir()
	principal := desktopUserID + ":" + workspace
	if err := os.WriteFile(filepath.Join(workspace, "pump.dxf"), []byte(fetchedDocumentDXF), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "sample.dwg"), []byte("0\nSECTION\n2\nENTITIES\nnot a drawing\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := h.readTrustedFile(principal, "pump.dxf", "", "", 0)
	if err != nil || !strings.Contains(got, "PumpLabel") {
		t.Fatalf("dxf=%q err=%v", got, err)
	}
	if strings.Contains(got, "SECTION") || strings.Contains(got, "TESTLAYER") {
		t.Fatalf("dxf dumped source groups: %q", got)
	}
	raw, err := h.readTrustedFile(principal, "sample.dwg", "", "", 0)
	if err == nil && strings.Contains(raw, "SECTION") {
		t.Fatalf("dwg was read as text: %q", raw)
	}
	if err != nil && !strings.Contains(err.Error(), "trusted_document_read_failed") {
		t.Fatalf("dwg err=%v body=%q", err, raw)
	}
}

// TestIMSemanticFileReadLocatesFilesByName covers the outcome that path and
// query cannot reach. Without it a managed plan holding only fs.read.local can
// read a file it already knows about and grep for a string, but has no way to
// discover which files exist, which is what the legacy coding surface used Glob
// for.
func TestIMSemanticFileReadLocatesFilesByName(t *testing.T) {
	h := &IMMessageHandler{}
	workspace := t.TempDir()
	principal := desktopUserID + ":" + workspace
	if err := os.MkdirAll(filepath.Join(workspace, "pkg", "inner"), 0o755); err != nil {
		t.Fatal(err)
	}
	for path, body := range map[string]string{
		filepath.Join(workspace, "alpha.go"):                 "package alpha\n// UniqueNeedle123\n",
		filepath.Join(workspace, "pkg", "beta.go"):           "package pkg\n",
		filepath.Join(workspace, "pkg", "inner", "gamma.go"): "package inner\n// UniqueNeedle123\n",
		filepath.Join(workspace, "pkg", "notes.txt"):         "not a go file\n",
	} {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	located, err := h.readTrustedFile(principal, "", "", "**/*.go", 0)
	if err != nil {
		t.Fatalf("locate err=%v", err)
	}
	for _, want := range []string{"alpha.go", "beta.go", "gamma.go"} {
		if !strings.Contains(located, want) {
			t.Fatalf("locate did not reach %q: %q", want, located)
		}
	}
	if strings.Contains(located, "notes.txt") {
		t.Fatalf("locate ignored the name shape: %q", located)
	}
	if strings.Contains(located, workspace) {
		t.Fatalf("locate leaked the absolute workspace path: %q", located)
	}
	for _, leaked := range []string{"Glob", "search_files", "ripgrep"} {
		if strings.Contains(located, leaked) {
			t.Fatalf("locate leaked legacy tool name %q: %q", leaked, located)
		}
	}

	// A name shape alongside a query narrows the content search rather than
	// running a second, separate one.
	scoped, err := h.readTrustedFile(principal, "", "UniqueNeedle123", "*.go", 0)
	if err != nil || !strings.Contains(scoped, "UniqueNeedle123") {
		t.Fatalf("scoped search=%q err=%v", scoped, err)
	}
	if strings.Contains(scoped, "notes.txt") || strings.Contains(scoped, workspace) {
		t.Fatalf("scoped search escaped its file shape or leaked the workspace: %q", scoped)
	}

	// The name shape is matched under the resolved path, so it cannot be used
	// to walk out of the bound workspace.
	if _, err := h.readTrustedFile(principal, `..`, "", "*.go", 0); err == nil || !strings.Contains(err.Error(), "trusted_file_read_path_rejected") {
		t.Fatalf("locate escaped the workspace err=%v", err)
	}
}

func TestIMSemanticFileReadRejectsArgumentsOutsideTheClosedSet(t *testing.T) {
	for _, args := range []map[string]interface{}{
		{"path": "a", "query": "b", "file_pattern": "c", "lines": "4"},
		{"pattern": "*.go"},
		{"file_pattern": 7},
		{"start_line": "4"},
		{"start_line": 0},
		{"start_line": 1.5},
		{"path": "a", "query": "b", "start_line": float64(3)},
		{"path": "a", "file_pattern": "*.go", "start_line": 3},
	} {
		if _, _, _, _, err := semanticTrustedFileReadArgsAllowed(args); err == nil {
			t.Fatalf("arguments %v were accepted by the closed set", args)
		}
	}
	path, query, filePattern, startLine, err := semanticTrustedFileReadArgsAllowed(map[string]interface{}{
		"path": " pkg ", "query": " needle ", "file_pattern": " *.go ",
	})
	if err != nil || path != "pkg" || query != "needle" || filePattern != "*.go" || startLine != 0 {
		t.Fatalf("path=%q query=%q file_pattern=%q start_line=%d err=%v", path, query, filePattern, startLine, err)
	}
	_, _, _, startLine, err = semanticTrustedFileReadArgsAllowed(map[string]interface{}{
		"path": "notes.txt", "start_line": float64(40),
	})
	if err != nil || startLine != 40 {
		t.Fatalf("float64 start_line=%d err=%v", startLine, err)
	}
	_, _, _, startLine, err = semanticTrustedFileReadArgsAllowed(map[string]interface{}{
		"start_line": json.Number("12"),
	})
	if err != nil || startLine != 12 {
		t.Fatalf("json.Number start_line=%d err=%v", startLine, err)
	}
}

func TestIMSemanticFileReadForwardsStartLine(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry(), unifiedClassifier: semanticClassifierForLabel(t, intent.LabelFileRead)}
	var seen int
	h.semanticTrustedFileRead = func(_, _, _, _ string, startLine int) (string, error) {
		seen = startLine
		return "page", nil
	}
	registerBuiltinTools(h.registry, h)
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassification(
		"user-1", "看看 notes.txt", "lansenger", "root-fread-page", "turn-fread-page", fileReadClassification(),
	)
	if err != nil || !handled || surface == nil || len(defs) < 1 {
		t.Fatalf("defs=%#v handled=%v err=%v", defs, handled, err)
	}
	name := extractToolName(defs[0])
	cb := &sharedAgentLoopCallbacks{handler: h, semanticSurface: surface}
	got := cb.ExecuteTool(name, `{"path":"notes.txt","start_line":40}`)
	if !strings.Contains(got, "page") || seen != 40 {
		t.Fatalf("forwarded page=%q start_line=%d", got, seen)
	}
}

func TestIMSemanticFileReadPagesFromStartLine(t *testing.T) {
	h := &IMMessageHandler{}
	workspace := t.TempDir()
	principal := desktopUserID + ":" + workspace
	total := readFileMaxLines + 30
	var body strings.Builder
	for i := 1; i <= total; i++ {
		fmt.Fprintf(&body, "LINE-%d\n", i)
	}
	if err := os.WriteFile(filepath.Join(workspace, "long.txt"), []byte(body.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	var logBody strings.Builder
	logBody.WriteString("HEAD-MARKER\n")
	for i := 0; i < readFileMaxLines+20; i++ {
		logBody.WriteString("line\n")
	}
	logBody.WriteString("TAIL-MARKER\n")
	if err := os.WriteFile(filepath.Join(workspace, "long.log"), []byte(logBody.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "short.txt"), []byte("only\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "table.csv"), []byte("name,value\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	short, err := h.readTrustedFile(principal, "short.txt", "", "", 0)
	if err != nil || short != "only\n" {
		t.Fatalf("omitted start on a short file=%q err=%v", short, err)
	}
	shortFromOne, err := h.readTrustedFile(principal, "short.txt", "", "", 1)
	if err != nil || shortFromOne != "only\n" {
		t.Fatalf("start_line=1 on a short file=%q err=%v", shortFromOne, err)
	}
	// A trailing newline is not an extra line. A file that fills the page
	// exactly must come back whole, and the next cursor must not name a line
	// past the end.
	var exact strings.Builder
	for i := 1; i <= readFileMaxLines; i++ {
		fmt.Fprintf(&exact, "EDGE-%d\n", i)
	}
	if err := os.WriteFile(filepath.Join(workspace, "exact.txt"), []byte(exact.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	exactPage, err := h.readTrustedFile(principal, "exact.txt", "", "", 0)
	if err != nil || exactPage != exact.String() || strings.Contains(exactPage, "Next:") {
		t.Fatalf("exact page=%q err=%v", exactPage, err)
	}
	lastLine, err := h.readTrustedFile(principal, "exact.txt", "", "", readFileMaxLines)
	if err != nil || !strings.Contains(lastLine, fmt.Sprintf("EDGE-%d\n", readFileMaxLines)) || strings.Contains(lastLine, "Next:") || strings.Contains(lastLine, "EDGE-1\n") {
		t.Fatalf("last line=%q err=%v", lastLine, err)
	}
	if _, err := h.readTrustedFile(principal, "exact.txt", "", "", readFileMaxLines+1); err == nil || !strings.Contains(err.Error(), "trusted_file_read_start_past_end") {
		t.Fatalf("one past the last line err=%v", err)
	}

	head, err := h.readTrustedFile(principal, "long.txt", "", "", 0)
	if err != nil || !strings.Contains(head, "LINE-1\n") || strings.Contains(head, fmt.Sprintf("LINE-%d\n", total)) || !strings.Contains(head, fmt.Sprintf("Next: start_line=%d", readFileMaxLines+1)) {
		t.Fatalf("head page=%q err=%v", head, err)
	}
	page, err := h.readTrustedFile(principal, "long.txt", "", "", readFileMaxLines+1)
	if err != nil || strings.Contains(page, "LINE-1\n") || !strings.Contains(page, fmt.Sprintf("LINE-%d\n", readFileMaxLines+1)) || !strings.HasPrefix(page, fmt.Sprintf("(lines %d-", readFileMaxLines+1)) {
		t.Fatalf("later page=%q err=%v", page, err)
	}
	if _, err := h.readTrustedFile(principal, "long.txt", "", "", 1000000); err == nil || !strings.Contains(err.Error(), "trusted_file_read_start_past_end") {
		t.Fatalf("past end err=%v", err)
	}
	logTail, err := h.readTrustedFile(principal, "long.log", "", "", 0)
	if err != nil || !strings.Contains(logTail, "TAIL-MARKER") || strings.Contains(logTail, "HEAD-MARKER") {
		t.Fatalf("log tail=%q err=%v", logTail, err)
	}
	logHead, err := h.readTrustedFile(principal, "long.log", "", "", 1)
	if err != nil || !strings.Contains(logHead, "HEAD-MARKER") || strings.Contains(logHead, "TAIL-MARKER") || !strings.Contains(logHead, "Next: start_line=") {
		t.Fatalf("log head=%q err=%v", logHead, err)
	}
	if _, err := h.readTrustedFile(principal, "", "", "", 1); err == nil || !strings.Contains(err.Error(), "trusted_file_read_start_line_unsupported") {
		t.Fatalf("directory start_line err=%v", err)
	}
	if _, err := h.readTrustedFile(principal, "table.csv", "", "", 1); err == nil || !strings.Contains(err.Error(), "trusted_file_read_start_line_unsupported") {
		t.Fatalf("document start_line err=%v", err)
	}
	called := false
	h.semanticTrustedFileRead = func(_, _, _, _ string, _ int) (string, error) {
		called = true
		return "hook", nil
	}
	if _, err := h.readTrustedFile(principal, "long.txt", "needle", "", 2); err == nil || !strings.Contains(err.Error(), "trusted_file_read_conflicting_fields") || called {
		t.Fatalf("conflict err=%v called=%v", err, called)
	}
}

func TestIMSemanticFileReadProjectionKeepsPagedText(t *testing.T) {
	// Line 1 is blank. The model-facing text has to keep it, or the footer
	// names a different line than the body starts on.
	var body strings.Builder
	body.WriteString("\n")
	for i := 2; i <= readFileMaxLines+1; i++ {
		fmt.Fprintf(&body, "L-%d\n", i)
	}
	window, err := trustedFileReadWindow(body.String(), 0, false)
	if err != nil {
		t.Fatal(err)
	}
	got, err := semanticTrustedFileReadResultProjection(window)
	if err != nil || got != window || !strings.HasPrefix(got, "\n") || !strings.Contains(got, fmt.Sprintf("Next: start_line=%d", readFileMaxLines+1)) {
		t.Fatalf("head projection=%q err=%v", got, err)
	}
	later, err := trustedFileReadWindow("a\n\nb\n", 2, false)
	if err != nil {
		t.Fatal(err)
	}
	got, err = semanticTrustedFileReadResultProjection(later)
	if err != nil || got != "(lines 2-3 of 3)\n\nb\n" {
		t.Fatalf("later projection=%q err=%v", got, err)
	}
	blank, err := semanticTrustedFileReadResultProjection("\n")
	if err != nil || blank != "\n" {
		t.Fatalf("blank line projection=%q err=%v", blank, err)
	}
	if _, err := semanticTrustedFileReadResultProjection(""); err == nil || !strings.Contains(err.Error(), "trusted_file_read_empty") {
		t.Fatalf("empty read err=%v", err)
	}
	if _, err := semanticTrustedFileReadResultProjection("see [file_base64]"); err == nil || !strings.Contains(err.Error(), "trusted_file_read_delivery_token") {
		t.Fatalf("delivery token err=%v", err)
	}
}

func TestPPTXReadStartLineSkipsFullExtract(t *testing.T) {
	dir := t.TempDir()
	deck := filepath.Join(dir, "deck.pptx")
	if err := os.WriteFile(deck, []byte("not-a-deck"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := readResolvedTrustedFile(dir, deck, "deck.pptx", "", "", 4)
	if err != nil || !strings.Contains(got, "第 4 页") {
		t.Fatalf("later page = %q err %v", got, err)
	}
	first, err := readResolvedTrustedFile(dir, deck, "deck.pptx", "", "", 1)
	if err != nil || !strings.Contains(first, "第 1 页") || strings.Contains(first, "not-a-deck") {
		t.Fatalf("first picture page = %q err %v", first, err)
	}
}

func TestFetchedDocumentReadStartLineKeepsGrant(t *testing.T) {
	if err := semanticFileReadDocumentStartLineCheck(map[string]interface{}{"path": "notes.txt", "start_line": json.Number("1")}); err != nil {
		t.Fatal(err)
	}
	if err := semanticFileReadDocumentStartLineCheck(map[string]interface{}{"path": "pump.dwg"}); err != nil {
		t.Fatal(err)
	}
	if err := semanticFileReadDocumentStartLineCheck(map[string]interface{}{"path": "Pump.DWG", "start_line": float64(0)}); err != nil {
		t.Fatal(err)
	}
	if err := semanticFileReadDocumentStartLineCheck(map[string]interface{}{"path": "deck.pptx", "start_line": json.Number("4")}); err != nil {
		t.Fatal(err)
	}
	rejected := semanticFileReadDocumentStartLineCheck(map[string]interface{}{"path": "pump.dwg", "start_line": json.Number("1")})
	if rejected == nil || !strings.Contains(rejected.Error(), "trusted_file_read_start_line_unsupported") || !strings.Contains(rejected.Error(), "remains available") {
		t.Fatalf("document start_line=%v", rejected)
	}
	if got := semanticCanonicalRejectionText(rejected); !strings.Contains(got, "pump.dwg") || strings.Contains(got, "parameter_schema_invalid") {
		t.Fatalf("detail=%s", got)
	}
	dxf := semanticFileReadDocumentStartLineCheck(map[string]interface{}{"path": "sheet.dxf", "start_line": json.Number("4")})
	if dxf == nil || !strings.Contains(dxf.Error(), "sheet.dxf") {
		t.Fatalf("dxf start_line=%v", dxf)
	}

	// Plain text still pages. This surface is file_read primary, so the
	// repeat ceiling is not the assertion; the stub must observe start_line.
	textHandler := &IMMessageHandler{registry: NewToolRegistry(), unifiedClassifier: semanticClassifierForLabel(t, intent.LabelFileRead)}
	var textStart int
	textHandler.semanticTrustedFileRead = func(_, _, _, _ string, startLine int) (string, error) {
		textStart = startLine
		return "LINE-1\n", nil
	}
	registerBuiltinTools(textHandler.registry, textHandler)
	_, textSurface, handled, err := textHandler.semanticCallSurfaceForSharedTurnWithIdentityAndClassification(
		"user-1", "看看 notes.txt", "lansenger", "root-fread-page", "turn-fread-page", fileReadClassification(),
	)
	if err != nil || !handled || textSurface == nil {
		t.Fatalf("text surface handled=%v err=%v", handled, err)
	}
	textName := semanticGrantNameForAdapter(textSurface, semanticTrustedFileReadAdapter)
	textCB := &sharedAgentLoopCallbacks{handler: textHandler, semanticSurface: textSurface}
	if got := textCB.ExecuteToolCall(textName, `{"path":"notes.txt","start_line":1}`, "call-text-page").Result; !strings.Contains(got, "LINE-1") || textStart != 1 {
		t.Fatalf("text page=%q start_line=%d", got, textStart)
	}

	// start_line on the drawing is refused before the grant is spent. The
	// path-only retry must still run on that same grant.
	evidence := "网上搜索一个dwg文档，理解其中的内容"
	rewritten := semanticFetchedDocumentReadRewrite(&intent.ClassificationResult{Primary: intent.LabelSearch, Confidence: 0.94, Layer: 3}, evidence)
	if rewritten == nil || rewritten.Primary != intent.LabelSearch {
		t.Fatalf("rewrite=%+v", rewritten)
	}
	h := &IMMessageHandler{registry: NewToolRegistry(), unifiedClassifier: semanticClassifierForLabel(t, intent.LabelSearch)}
	var reads []int
	h.semanticTrustedFileRead = func(userID, path, query, filePattern string, startLine int) (string, error) {
		if userID != "user-1" || path != "pump.dwg" || query != "" || filePattern != "" {
			t.Fatalf("read user=%q path=%q query=%q pattern=%q", userID, path, query, filePattern)
		}
		reads = append(reads, startLine)
		return "PumpLabel", nil
	}
	registerBuiltinTools(h.registry, h)
	// December: only the primary label mints the first grant wave. The rewrite
	// keeps search primary and appends file_download/file_read as secondary,
	// so the first wave carries the search grant; the reader legs stay
	// petitionable turn directory rows until the model petitions them.
	_, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassification(
		"user-1", evidence, "desktop", "root-dwg-read", "turn-dwg-read", rewritten,
	)
	if err != nil || !handled || surface == nil {
		t.Fatalf("surface handled=%v err=%v", handled, err)
	}
	if !planHasCapabilities(surface.plan, "information.search.web") {
		t.Fatalf("first wave must keep the search grant: %#v", surface.plan.Selections)
	}
	if planHasCapabilities(surface.plan, "fs.read.local") || planHasCapabilities(surface.plan, "artifact.acquire.remote") {
		t.Fatalf("secondary reader legs must not mint first-wave selections: %#v", surface.plan.Selections)
	}
	if !semanticDirectoryPetitionRow(rewritten, "read_file") || !semanticDirectoryPetitionRow(rewritten, "download_file") {
		t.Fatal("reader legs must stay petitionable in the turn directory")
	}
	// The model petitions the reader: the expansion re-plans with file_read as
	// the petitioned primary and issues the read grant.
	petitionCtx := withSemanticPetitionedLabels(context.Background(), []intent.IntentLabel{intent.LabelFileRead})
	_, readSurface, handled, err := h.semanticCallSurfaceForSharedTurnWithContextAndIdentityAndClassificationAndAttachments(
		petitionCtx, "user-1", evidence, "desktop", "root-dwg-read-petition", "turn-dwg-read-petition", rewritten, nil,
	)
	if err != nil || !handled || readSurface == nil {
		t.Fatalf("petition surface handled=%v err=%v", handled, err)
	}
	name := semanticGrantNameForAdapter(readSurface, semanticTrustedFileReadAdapter)
	if name != "read_file" {
		t.Fatalf("read grant=%q", name)
	}
	cb := &sharedAgentLoopCallbacks{handler: h, semanticSurface: readSurface}
	first := cb.ExecuteToolCall(name, `{"path":"pump.dwg","start_line":1}`, "call-dwg-start").Result
	if !strings.Contains(first, "trusted_file_read_start_line_unsupported") || !strings.Contains(first, "remains available") || len(reads) != 0 {
		t.Fatalf("pre-admission rejection=%q reads=%v", first, reads)
	}
	second := cb.ExecuteToolCall(name, `{"path":"pump.dwg"}`, "call-dwg-body").Result
	if !strings.Contains(second, "PumpLabel") || len(reads) != 1 || reads[0] != 0 {
		t.Fatalf("retry=%q reads=%v", second, reads)
	}
}

// A missing path is decided before any bytes are read, and a directory is
// refused before anything is unlinked. Recording either as a failed execution
// would consume the grant. A page past the end has already read the file, so
// that result stays an outcome.
func TestFileReadAndDeleteBeforeEffectStayRetractable(t *testing.T) {
	workspace := t.TempDir()
	principal := desktopUserID + ":" + workspace
	cb := &sharedAgentLoopCallbacks{handler: &IMMessageHandler{}, userID: principal}
	if err := os.WriteFile(filepath.Join(workspace, "note.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(workspace, "folder"), 0o755); err != nil {
		t.Fatal(err)
	}

	missing := cb.executeTrustedFileRead(tool.PlannedSelection{}, tool.CanonicalRequest{CanonicalJSON: []byte(`{"path":"missing.txt"}`)})
	if !tool.ArgumentRejectionWithoutEffect(tool.SelectionExecutionResult{Result: missing}) || !strings.Contains(missing, "trusted_file_read_not_found") {
		t.Fatalf("missing file was an outcome: %s", missing)
	}
	escaped := cb.executeTrustedFileRead(tool.PlannedSelection{}, tool.CanonicalRequest{CanonicalJSON: []byte(`{"path":"../escape.txt"}`)})
	if !tool.ArgumentRejectionWithoutEffect(tool.SelectionExecutionResult{Result: escaped}) || !strings.Contains(escaped, "trusted_file_read_path_rejected") {
		t.Fatalf("escaping read was an outcome: %s", escaped)
	}
	paged := cb.executeTrustedFileRead(tool.PlannedSelection{}, tool.CanonicalRequest{CanonicalJSON: []byte(`{"path":"note.txt","start_line":5}`)})
	if tool.ArgumentRejectionWithoutEffect(tool.SelectionExecutionResult{Result: paged}) || !strings.Contains(paged, "trusted_file_read_start_past_end") {
		t.Fatalf("a page past the end must stay an outcome: %s", paged)
	}

	deleted := cb.executeTrustedFileDelete(tool.PlannedSelection{}, tool.CanonicalRequest{CanonicalJSON: []byte(`{"path":"folder"}`)})
	if !tool.ArgumentRejectionWithoutEffect(tool.SelectionExecutionResult{Result: deleted}) || !strings.Contains(deleted, "trusted_file_delete_path_is_directory") {
		t.Fatalf("directory delete was an outcome: %s", deleted)
	}
	if info, err := os.Stat(filepath.Join(workspace, "folder")); err != nil || !info.IsDir() {
		t.Fatalf("directory refusal removed the directory: %v", err)
	}
}
