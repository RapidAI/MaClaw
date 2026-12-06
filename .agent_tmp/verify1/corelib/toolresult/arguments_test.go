package toolresult

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRecoverProjectedArgumentsRoundTrip(t *testing.T) {
	root := t.TempDir()
	const session = "desktop-user"
	original := `{"path":"E:/workprj/maclaw/desktopd","pattern":"desktop_type|orientation"}`
	wrapper := spillArgumentEnvelope(t, root, session, original, true)

	if !IsContextProjectedArguments(wrapper) {
		t.Fatal("spilled envelope was not recognized as a context projection")
	}
	got, ok := RecoverProjectedArguments(wrapper, session, root)
	if !ok || got != original {
		t.Fatalf("recover = %q ok=%v", got, ok)
	}
	if _, ok := RecoverProjectedArguments(wrapper, "other-user", root); ok {
		t.Fatal("foreign session recovered another owner's arguments")
	}
}

func TestRecoverProjectedArgumentsUnwrapsNestedSpill(t *testing.T) {
	root := t.TempDir()
	const session = "desktop-user"
	original := `{"path":"E:/workprj/maclaw/desktopd","pattern":"desktop_type"}`
	outer := original
	for i := 0; i < 2; i++ {
		outer = spillArgumentEnvelope(t, root, session, outer, true)
	}
	got, id, ok := RecoverProjectedArgumentHandle(outer, session, root)
	if !ok || got != original || id == "" {
		t.Fatalf("nested recover = %q id=%q ok=%v", got, id, ok)
	}
	stored, err := Read(ReadOptions{ID: id, SessionKey: session, Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if stored.Content != original {
		t.Fatalf("root spill is not the parameter object: %s", stored.Content)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(got), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["_context_compressed"] != nil {
		t.Fatalf("recovered payload is still a projection: %s", got)
	}
	if payload["pattern"] != "desktop_type" {
		t.Fatalf("pattern = %#v", payload["pattern"])
	}
}

func TestRecoverProjectedArgumentsHonorsDepthAndCycles(t *testing.T) {
	root := t.TempDir()
	const session = "desktop-user"
	original := `{"pattern":"root"}`
	capped := original
	for i := 0; i < maxProjectedArgumentDepth; i++ {
		capped = spillArgumentEnvelope(t, root, session, capped, true)
	}
	got, ok := RecoverProjectedArguments(capped, session, root)
	if !ok || got != original {
		t.Fatalf("depth %d recover = %q ok=%v", maxProjectedArgumentDepth, got, ok)
	}

	tooDeep := spillArgumentEnvelope(t, root, session, capped, true)
	got, ok = RecoverProjectedArguments(tooDeep, session, root)
	if ok || got != "" {
		t.Fatalf("over-depth recover = %q ok=%v", got, ok)
	}
	if !IsContextProjectedArguments(tooDeep) {
		t.Fatal("over-depth wrapper was not reported as a projection")
	}

	handle, err := Spill(SpillOptions{
		ToolName:   ArgumentsSpillTool,
		SessionKey: session,
		Content:    "placeholder",
		Root:       root,
	})
	if err != nil {
		t.Fatal(err)
	}
	cycle := argumentEnvelope(HandleFooterMarker + "\nid: " + handle.ID + "\ntool: " + ArgumentsSpillTool + "\n")
	if err := os.WriteFile(handle.Path, []byte(cycle), 0o600); err != nil {
		t.Fatal(err)
	}
	got, ok = RecoverProjectedArguments(cycle, session, root)
	if ok || got != "" {
		t.Fatalf("cycle recover = %q ok=%v", got, ok)
	}
}

func TestRecoverProjectedArgumentsEmptyOwnerStaysInDefault(t *testing.T) {
	root := t.TempDir()
	original := `{"pattern":"desktop_type"}`
	wrapper := spillArgumentEnvelope(t, root, "", original, true)
	got, ok := RecoverProjectedArguments(wrapper, "", root)
	if !ok || got != original {
		t.Fatalf("empty owner recover = %q ok=%v", got, ok)
	}
	if _, ok := RecoverProjectedArguments(wrapper, "desktop-user", root); ok {
		t.Fatal("named session read an empty-owner spill")
	}
}

func TestRecoverProjectedArgumentsFailClosed(t *testing.T) {
	root := t.TempDir()
	const session = "desktop-user"
	original := `{"pattern":"desktop_type"}`
	if got, ok := RecoverProjectedArguments(original, session, root); ok || got != "" {
		t.Fatalf("plain arguments recover = %q ok=%v", got, ok)
	}
	if IsContextProjectedArguments(original) {
		t.Fatal("plain arguments looked like a projection")
	}

	missing := argumentEnvelope("no-handle")
	if !IsContextProjectedArguments(missing) {
		t.Fatal("wrapper without a handle was not a projection")
	}
	if got, ok := RecoverProjectedArguments(missing, session, root); ok || got != "" {
		t.Fatalf("missing handle recover = %q ok=%v", got, ok)
	}

	foreignTool := argumentEnvelope(HandleFooterMarker + "\nid: args-handle\ntool: bash\n")
	if got, ok := RecoverProjectedArguments(foreignTool, session, root); ok || got != "" {
		t.Fatalf("non-argument spill recover = %q ok=%v", got, ok)
	}

	proj, err := Project(ProjectOptions{
		ToolName:   ArgumentsSpillTool,
		SessionKey: session,
		Content:    original,
		Limit:      2048,
		ForceSpill: true,
		Encrypt:    true,
		Root:       root,
	})
	if err != nil || proj.Handle == nil {
		t.Fatal(err)
	}
	noToolLine := argumentEnvelope(HandleFooterMarker + "\nid: " + proj.Handle.ID + "\n")
	got, ok := RecoverProjectedArguments(noToolLine, session, root)
	if !ok || got != original {
		t.Fatalf("footer without a tool line = %q ok=%v", got, ok)
	}

	empty, err := Spill(SpillOptions{
		ToolName:   ArgumentsSpillTool,
		SessionKey: session,
		Content:    "",
		Root:       root,
		Encrypt:    true,
	})
	if err != nil {
		t.Fatal(err)
	}
	emptyWrap := argumentEnvelope(HandleFooterMarker + "\nid: " + empty.ID + "\ntool: " + ArgumentsSpillTool + "\n")
	if got, ok := RecoverProjectedArguments(emptyWrap, session, root); ok || got != "" {
		t.Fatalf("empty spill recover = %q ok=%v", got, ok)
	}
}

func spillArgumentEnvelope(t *testing.T, root, session, content string, encrypt bool) string {
	t.Helper()
	proj, err := Project(ProjectOptions{
		ToolName:   ArgumentsSpillTool,
		SessionKey: session,
		Content:    content,
		Preview:    content,
		Limit:      2048,
		ForceSpill: true,
		Encrypt:    encrypt,
		Root:       root,
	})
	if err != nil || proj.Handle == nil || !proj.Spilled {
		t.Fatalf("spill: err=%v spilled=%v", err, proj.Spilled)
	}
	if !strings.Contains(proj.Preview, HandleFooterMarker) {
		t.Fatalf("preview has no footer: %s", proj.Preview)
	}
	return argumentEnvelope(proj.Preview)
}

func argumentEnvelope(preview string) string {
	payload, err := json.Marshal(map[string]any{
		"_context_compressed": true,
		"tool":                "ripgrep",
		"original_bytes":      len(preview),
		"preview":             preview,
	})
	if err != nil {
		panic(err)
	}
	return string(payload)
}

func TestCopyHandleToSessionKeepsTheSameID(t *testing.T) {
	root := t.TempDir()
	const content = `{"pattern":"desktop_type"}`
	src, err := Spill(SpillOptions{
		ToolName:   ArgumentsSpillTool,
		SessionKey: "desktop-user",
		Content:    content,
		Root:       root,
		Encrypt:    true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := CopyHandleToSession(src.ID, "desktop-user", "remote:mobile", root); err != nil {
		t.Fatal(err)
	}
	got, err := Read(ReadOptions{ID: src.ID, SessionKey: "remote:mobile", Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if got.Content != content {
		t.Fatalf("copied spill = %q", got.Content)
	}
	dest := filepath.Join(root, SessionDirectoryName("remote:mobile"), src.ID+encryptedSuffix)
	srcRaw, err := os.ReadFile(src.Path)
	if err != nil {
		t.Fatal(err)
	}
	destRaw, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(srcRaw, destRaw) {
		t.Fatal("copy re-encoded the spill")
	}
	entries, err := os.ReadDir(filepath.Dir(dest))
	if err != nil {
		t.Fatal(err)
	}
	if err := CopyHandleToSession(src.ID, "desktop-user", "remote:mobile", root); err != nil {
		t.Fatal(err)
	}
	again, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadDir(filepath.Dir(dest))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(destRaw, again) || len(after) != len(entries) {
		t.Fatalf("second copy changed the destination: files %d -> %d", len(entries), len(after))
	}
	if _, err := Read(ReadOptions{ID: src.ID, SessionKey: "other-user", Root: root}); err == nil {
		t.Fatal("copy was visible from an unrelated session")
	}
	if err := CopyHandleToSession(src.ID, "", "another-user", root); err == nil {
		t.Fatal("empty session searched other directories")
	}
	if _, err := Read(ReadOptions{ID: src.ID, SessionKey: "another-user", Root: root}); err == nil {
		t.Fatal("failed copy still published a file")
	}
	if err := CopyHandleToSession("", "desktop-user", "remote:mobile", root); err == nil {
		t.Fatal("empty id was copied")
	}
	if err := CopyHandleToSession("missing-id", "desktop-user", "remote:mobile", root); err == nil {
		t.Fatal("missing id was copied")
	}

	planted := filepath.Join(root, SessionDirectoryName("kept-owner"), src.ID+encryptedSuffix)
	if err := os.MkdirAll(filepath.Dir(planted), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(planted, []byte("different"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := CopyHandleToSession(src.ID, "desktop-user", "kept-owner", root); err != nil {
		t.Fatal(err)
	}
	plantedRaw, err := os.ReadFile(planted)
	if err != nil {
		t.Fatal(err)
	}
	if string(plantedRaw) != "different" {
		t.Fatal("copy overwrote an existing same-id file")
	}

	original := `{"pattern":"root-object"}`
	nested := spillArgumentEnvelope(t, root, "desktop-user", original, true)
	nested = spillArgumentEnvelope(t, root, "desktop-user", nested, true)
	payload, rootID, ok := RecoverProjectedArgumentHandle(nested, "desktop-user", root)
	if !ok || payload != original || rootID == "" || rootID == src.ID {
		t.Fatalf("nested recover = %q id=%s ok=%v", payload, rootID, ok)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(nested), &doc); err != nil {
		t.Fatal(err)
	}
	outerID, _, found := projectedArgumentHandle(doc["preview"].(string))
	if !found || outerID == "" || outerID == rootID {
		t.Fatalf("outer id = %q root = %q", outerID, rootID)
	}
	if err := CopyHandleToSession(rootID, "desktop-user", "reader-owner", root); err != nil {
		t.Fatal(err)
	}
	copied, err := Read(ReadOptions{ID: rootID, SessionKey: "reader-owner", Root: root})
	if err != nil || copied.Content != original {
		t.Fatalf("root copy = %q err=%v", copied.Content, err)
	}
	if _, err := Read(ReadOptions{ID: outerID, SessionKey: "reader-owner", Root: root}); err == nil {
		t.Fatal("outer wrapper was copied")
	}
}
