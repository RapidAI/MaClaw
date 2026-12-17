package guiapp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInjectFileCompanionGuideReferenceInterjectsIntoRunningTurn(t *testing.T) {
	app := newVideoNoteTestApp(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "notes.md")
	if err := os.WriteFile(path, []byte("alpha"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := app.FileCompanionOpen(path); err != nil {
		t.Fatal(err)
	}
	canonical, err := fileCompanionCanonicalPath(path)
	if err != nil {
		t.Fatal(err)
	}
	sessionID := fileCompanionSessionID(canonical)
	userID := "file-companion:" + sessionID
	if err := app.ensureFileCompanionHandler(userID, sessionID); err != nil {
		t.Fatal(err)
	}
	handler := app.fileCompanionHandler()
	ctx := NewLoopContext("chat", 4, nil)
	ctx.Runtime.RequestID = "req-companion-1"
	cleanup := handler.beginAgentLoopRuntime(ctx, userID, "总结这一份", desktopLaunchFileCompanion)

	if accepted, err := app.InjectFileCompanionGuideReference(sessionID, "请把结论改成表格", "companion-q-1", "req-other"); err != nil || accepted {
		t.Fatalf("mismatched turn accepted: accepted=%v err=%v", accepted, err)
	}
	if accepted, err := app.InjectFileCompanionGuideReference(sessionID, "请把结论改成表格", "companion-q-1", "req-companion-1"); err != nil || !accepted {
		t.Fatalf("running companion turn refused interjection: accepted=%v err=%v", accepted, err)
	}
	// A duplicate launch id reports the first acceptance without adding the
	// line to the running turn a second time.
	if accepted, err := app.InjectFileCompanionGuideReference(sessionID, "请把结论改成表格", "companion-q-1", "req-companion-1"); err != nil || !accepted {
		t.Fatalf("duplicate launch id rejected: accepted=%v err=%v", accepted, err)
	}
	out, injected, guide := handler.appendPendingSteerInjections(userID, nil, 0)
	if injected != "请把结论改成表格" || guide != "请把结论改成表格" {
		t.Fatalf("injected=%q guide=%q, want the interjection text", injected, guide)
	}
	if len(out) != 1 {
		t.Fatalf("conversation len = %d, want 1", len(out))
	}
	msg, ok := out[0].(map[string]string)
	if !ok {
		t.Fatalf("injected message type = %T", out[0])
	}
	if msg["role"] != "user" || !strings.Contains(msg["content"], "请把结论改成表格") {
		t.Fatalf("interjection did not land as a user-role steer: %#v", msg)
	}

	cleanup()
	if accepted, err := app.InjectFileCompanionGuideReference(sessionID, "下一句话", "companion-q-2", "req-companion-1"); err != nil || accepted {
		t.Fatalf("ended turn accepted interjection: accepted=%v err=%v", accepted, err)
	}
}
