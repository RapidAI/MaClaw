package guiapp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/memory"
	"github.com/RapidAI/CodeClaw/corelib/user"
)

func TestAppendCurrentMemoryFactsPreservesHeaderNewlineAndNilMemoryStore(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "on")

	model := app.userModelForOwner(desktopUserID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	if err := model.CorrectDimension(user.DimensionPreferredLanguages, "Go"); err != nil {
		t.Fatalf("CorrectDimension: %v", err)
	}

	// Case 1: memoryStore == nil -> human profile still rendered with header & trailing newline.
	hNil := &IMMessageHandler{app: app}
	var bNil strings.Builder
	hNil.appendCurrentMemoryFacts(&bNil, desktopUserID)
	outNil := bNil.String()
	if !strings.HasPrefix(outNil, "用户偏好与指令: \n") || !strings.HasSuffix(outNil, "\n") || !strings.Contains(outNil, "Go") {
		t.Fatalf("nil memoryStore output malformed: %q", outNil)
	}

	// Case 2: memoryStore present but empty -> header & trailing newline preserved.
	ms, err := memory.NewStore(filepath.Join(t.TempDir(), "mem.json"))
	if err != nil {
		t.Fatalf("memory.NewStore: %v", err)
	}
	defer ms.Stop()
	h := &IMMessageHandler{app: app, memoryStore: ms}
	var bEmpty strings.Builder
	h.appendCurrentMemoryFacts(&bEmpty, desktopUserID)
	outEmpty := bEmpty.String()
	if !strings.HasPrefix(outEmpty, "用户偏好与指令: \n") || !strings.HasSuffix(outEmpty, "\n") || !strings.Contains(outEmpty, "Go") {
		t.Fatalf("empty memoryStore output malformed: %q", outEmpty)
	}

	// Case 3: memoryStore has preferences -> merged line keeps header AND trailing newline.
	if err := ms.Save(memory.Entry{
		Content:  "默认使用中文回复",
		Category: memory.CategoryPreference,
		Status:   memory.StatusActive,
		OwnerID:  desktopUserID,
	}); err != nil {
		t.Fatalf("ms.Save: %v", err)
	}
	var bBoth strings.Builder
	h.appendCurrentMemoryFacts(&bBoth, desktopUserID)
	outBoth := bBoth.String()
	if !strings.Contains(outBoth, "用户偏好与指令: \n") || !strings.Contains(outBoth, "默认使用中文回复") || !strings.Contains(outBoth, "Go") || !strings.HasSuffix(outBoth, "\n") {
		t.Fatalf("merged output malformed: %q", outBoth)
	}
}

func TestBubaoProfileHumanCardReplacesBothWorkPatternHabits(t *testing.T) {
	machine := []string{
		"你反复在做同一类活：写代码的活儿",
		"这几个项目里只有 0 个做出了东西（开了 2 个）",
	}
	facts := bubaoProfileHumanFacts{
		WorkPatterns: []string{
			"反复做的同类活适合交出去",
			"开工多于收尾，先把手头开了的收掉",
		},
	}
	got := bubaoProfileHumanCardHabits(facts, machine, "")
	if !profileHumanCardHas(got, "反复做的同类活适合交出去") {
		t.Fatalf("missing first work-pattern conclusion: %v", got)
	}
	if !profileHumanCardHas(got, "开工多于收尾，先把手头开了的收掉") {
		t.Fatalf("missing second work-pattern conclusion: %v", got)
	}
	if profileHumanCardHas(got, machine[0]) || profileHumanCardHas(got, machine[1]) {
		t.Fatalf("expected both machine work lines to be replaced: %v", got)
	}
}

func TestShadowLogPreservesTrimFailureInSyncState(t *testing.T) {
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	dir := t.TempDir()
	logPath := filepath.Join(dir, profileShadowLogName)
	// Block tmp file creation by placing a non-empty directory at logPath+".tmp".
	tmpDir := logPath + ".tmp"
	if err := os.MkdirAll(filepath.Join(tmpDir, "blocker"), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	origCap := profileShadowLogMaxBytes
	profileShadowLogMaxBytes = 10
	t.Cleanup(func() { profileShadowLogMaxBytes = origCap })

	appendProfileShadowLog(logPath, user.ShadowEvent{
		Kind:    user.ShadowKindPromptProfile,
		OwnerID: desktopUserID,
		At:      time.Now(),
		Payload: strings.Repeat("画像内容", 10),
	})

	state := user.CurrentSyncState()
	if !strings.HasPrefix(state.ShadowLastError, "trim:") {
		t.Fatalf("expected trim error to remain recorded in SyncState, got %q", state.ShadowLastError)
	}
}
