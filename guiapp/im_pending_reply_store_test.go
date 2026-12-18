package guiapp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
)

func TestPendingAskUserSurvivesHandlerRestart(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	memory := agent.NewConversationMemory()
	defer memory.Stop()
	history := []agent.ConversationEntry{
		{Role: "user", Content: "make a deck"},
		{Role: "assistant", Content: "which color?"},
	}
	memory.Save(desktopUserID, history)
	h := &IMMessageHandler{app: app, memory: memory}
	h.storePendingAskUser(desktopUserID, &pendingAskUserState{
		Question: "which color?", Options: []string{"blue", "red"}, InputType: "choice",
		History: history, Timestamp: time.Now(), WorkingState: agent.NewWorkingState("make a deck"),
	})
	store := h.ensurePendingReplyStore()
	var question string
	if err := store.db.QueryRow(`SELECT ask_question FROM pending_reply_sessions WHERE user_id=?`, desktopUserID).Scan(&question); err != nil {
		t.Fatal(err)
	}
	if question != "which color?" {
		t.Fatalf("question column = %q", question)
	}
	var options int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM pending_reply_options WHERE user_id=?`, desktopUserID).Scan(&options); err != nil {
		t.Fatal(err)
	}
	if options != 2 {
		t.Fatalf("option rows = %d", options)
	}
	historyPath := sqliteArrayFieldPath(sqliteMapFieldPath("", "History"), 0)
	historyPath = sqliteMapFieldPath(historyPath, "role")
	var role string
	if err := store.db.QueryRow(`SELECT value_text FROM pending_reply_fields WHERE user_id=? AND field_path=?`, desktopUserID, historyPath).Scan(&role); err != nil {
		t.Fatal(err)
	}
	if role != "user" {
		t.Fatalf("history role = %q", role)
	}
	var jsonColumns int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE sql LIKE '%payload%' OR sql LIKE '%_json%'`).Scan(&jsonColumns); err != nil {
		t.Fatal(err)
	}
	if jsonColumns != 0 {
		t.Fatalf("pending reply schema contains JSON document columns: %d", jsonColumns)
	}

	restarted := &IMMessageHandler{app: app, memory: memory}
	if !restarted.freshPendingAskUser(desktopUserID) {
		t.Fatal("pending ask_user was not restored")
	}
	context, working, ok, _ := restarted.consumePendingAskUserAnswer(desktopUserID, "1", history)
	if !ok || !strings.Contains(context, "blue") {
		t.Fatalf("restored answer context = %q, ok=%v", context, ok)
	}
	if working == nil || !strings.Contains(working.Goal, "make a deck") {
		t.Fatalf("working state was not restored: %#v", working)
	}

	restartedAgain := &IMMessageHandler{app: app, memory: memory}
	if restartedAgain.freshPendingAskUser(desktopUserID) {
		t.Fatal("consumed question was resurrected")
	}
}

func TestConsumePendingAskUserAnswerAcrossTwinSpellings(t *testing.T) {
	h := &IMMessageHandler{}
	asked := `desktop-user:C:/work/bird2`
	stored := `desktop-user:C:\work\bird2`
	entries := []agent.ConversationEntry{
		{Role: "user", Content: "做游戏"},
		{Role: "assistant", Content: "which file?"},
	}
	h.pendingAskUser.Store(stored, &pendingAskUserState{
		Question:  "which file?",
		Timestamp: time.Now(),
	})

	context, _, ok, _ := h.consumePendingAskUserAnswer(asked, "1", entries)
	if !ok || !strings.Contains(context, "which file?") {
		t.Fatalf("twin-spelling answer context = %q ok=%v", context, ok)
	}
	if _, still := h.pendingAskUser.Load(stored); still {
		t.Fatal("consumed twin-spelling question must be removed")
	}
}

func TestStoppedRunDiscardsTwinSpellingWaitingQuestion(t *testing.T) {
	h := &IMMessageHandler{}
	asked := `desktop-user:C:/work/bird2`
	stored := `desktop-user:C:\work\bird2`
	entries := []agent.ConversationEntry{
		{Role: "user", Content: "做游戏"},
		{Role: "assistant", Content: "which file?"},
	}
	h.pendingAskUser.Store(stored, &pendingAskUserState{
		Question:  "which file?",
		Timestamp: time.Now(),
	})
	h.markTaskCancelledByUser(asked)

	context, _, ok, _ := h.consumePendingAskUserAnswer(asked, "1", entries)
	if ok || context != "" {
		t.Fatalf("stopped run must discard the waiting question, got context=%q ok=%v", context, ok)
	}
	if _, still := h.pendingAskUser.Load(stored); still {
		t.Fatal("stopped run left the twin-spelling question behind")
	}
}

func TestPendingUserReplySurvivesHandlerRestart(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	h := &IMMessageHandler{app: app}
	history := []agent.ConversationEntry{{Role: "assistant", Content: "which model?"}}
	h.storePendingUserReply(desktopUserID, &pendingUserReplyState{Question: "which model?", History: history, Timestamp: time.Now()})

	restarted := &IMMessageHandler{app: app}
	restarted.ensurePendingReplyStore()
	raw, ok := restarted.takePendingUserReply(desktopUserID)
	if !ok {
		t.Fatal("pending prose reply was not restored")
	}
	pending, _ := raw.(*pendingUserReplyState)
	if pending == nil || pending.Question != "which model?" || len(pending.History) != 1 {
		t.Fatalf("restored pending reply = %#v", pending)
	}
	restartedAgain := &IMMessageHandler{app: app}
	restartedAgain.ensurePendingReplyStore()
	if _, ok := restartedAgain.pendingUserReply.Load(desktopUserID); ok {
		t.Fatal("consumed prose question was resurrected")
	}
}

func TestPendingAskUserDeleteWinsOverStaleHandler(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	first := &IMMessageHandler{app: app}
	second := &IMMessageHandler{app: app}
	first.storePendingAskUser(desktopUserID, &pendingAskUserState{
		Question: "which color?", Timestamp: time.Now(),
	})

	second.ensurePendingReplyStore()
	if _, ok := second.takePendingAskUser(desktopUserID); !ok {
		t.Fatal("second handler did not restore ask state")
	}

	first.storePendingUserReply(desktopUserID, &pendingUserReplyState{
		Question: "which model?", Timestamp: time.Now(),
	})
	third := &IMMessageHandler{app: app}
	third.ensurePendingReplyStore()
	if _, ok := third.pendingAskUser.Load(desktopUserID); ok {
		t.Fatal("stale handler resurrected a consumed ask")
	}
	if _, ok := third.pendingUserReply.Load(desktopUserID); !ok {
		t.Fatal("concurrent newer user reply was lost")
	}
}

func TestFreshPendingAskUserSyncsDeletionAcrossHandlers(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	history := []agent.ConversationEntry{{Role: "assistant", Content: "which color?"}}
	first := &IMMessageHandler{app: app}
	second := &IMMessageHandler{app: app}
	first.storePendingAskUser(desktopUserID, &pendingAskUserState{
		Question: "which color?", History: history, Timestamp: time.Now(),
	})
	t.Cleanup(func() {
		if store := first.ensurePendingReplyStore(); store != nil {
			store.Close()
		}
	})
	if !second.freshPendingAskUser(desktopUserID) {
		t.Fatal("second handler should see the persisted question")
	}

	first.deletePendingAskUser(desktopUserID)
	if second.freshPendingAskUser(desktopUserID) {
		t.Fatal("a stale handler must not keep a deleted ask_user question fresh")
	}
}

func TestPendingAskUserDeleteClearsAbsentSnapshotState(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	first := &IMMessageHandler{app: app}
	second := &IMMessageHandler{app: app}
	first.storePendingAskUser(desktopUserID, &pendingAskUserState{
		Question: "which color?", Timestamp: time.Now(),
	})

	second.ensurePendingReplyStore()
	if _, ok := second.takePendingAskUser(desktopUserID); !ok {
		t.Fatal("second handler did not restore ask state")
	}
	if _, ok := first.takePendingAskUser(desktopUserID); ok {
		t.Fatal("stale handler consumed a deleted ask after snapshot removal")
	}
}

func TestPendingUserReplyDeleteClearsAbsentSnapshotState(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	first := &IMMessageHandler{app: app}
	second := &IMMessageHandler{app: app}
	first.storePendingUserReply(desktopUserID, &pendingUserReplyState{
		Question: "which model?", Timestamp: time.Now(),
	})

	second.ensurePendingReplyStore()
	if _, ok := second.takePendingUserReply(desktopUserID); !ok {
		t.Fatal("second handler did not restore prose reply")
	}
	if _, ok := first.takePendingUserReply(desktopUserID); ok {
		t.Fatal("stale handler consumed a deleted prose reply after snapshot removal")
	}
}

func TestPendingReplyStoreSkipsTheUserProfileWhenTheTestHasNoHome(t *testing.T) {
	h := &IMMessageHandler{app: &App{}}
	if h.ensurePendingReplyStore() != nil {
		t.Fatal("a test app without its own profile opened the pending-reply file")
	}
	isolated := &IMMessageHandler{app: &App{testHomeDir: t.TempDir()}}
	if isolated.ensurePendingReplyStore() == nil {
		t.Fatal("a test app with its own profile has no pending-reply store")
	}
}

func TestPendingReplyStoreMigratesLegacyJSONOnce(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	path := filepath.Join(app.GetDataDir(), "pending_replies.json")
	snapshot := pendingReplyDiskSnapshot{Version: pendingReplyStoreVersion, Sessions: map[string]pendingReplyDiskSession{
		desktopUserID: {
			Ask: &pendingAskUserState{Question: "legacy question", Options: []string{"yes"}, History: []agent.ConversationEntry{{Role: "assistant", Content: "legacy question"}}, Timestamp: time.Now()},
		},
	}}
	data, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	handler := &IMMessageHandler{app: app}
	handler.ensurePendingReplyStore()
	if _, ok := handler.takePendingAskUser(desktopUserID); !ok {
		t.Fatal("legacy pending ask was not imported")
	}
	closePendingReplyDiskStores()
	reloaded := &IMMessageHandler{app: app}
	reloaded.ensurePendingReplyStore()
	if _, ok := reloaded.pendingAskUser.Load(desktopUserID); ok {
		t.Fatal("legacy JSON resurrected a consumed pending ask")
	}
}

func TestBindPendingUserReplyAnswerAcrossTwinSpellings(t *testing.T) {
	memory := agent.NewConversationMemory()
	defer memory.Stop()
	h := &IMMessageHandler{memory: memory}
	h.pendingReplyAnswerClassifier = func(question, answer string) (bool, error) { return true, nil }
	asked := `desktop-user:C:/work/bird2`
	stored := `desktop-user:C:\work\bird2`
	entries := []agent.ConversationEntry{
		{Role: "user", Content: "build a deck"},
		{Role: "assistant", Content: "which model?"},
	}
	h.pendingUserReply.Store(stored, &pendingUserReplyState{
		Question:  "which model?",
		History:   entries,
		Timestamp: time.Now(),
	})

	var slot *agent.UnfinishedTaskSlot
	context, ok := h.bindPendingUserReplyAnswer(IMUserMessage{UserID: asked}, "use qwen", &entries, &slot)
	if !ok || !strings.Contains(context, "which model?") {
		t.Fatalf("twin-spelling answer context = %q ok=%v", context, ok)
	}
	if _, still := h.pendingUserReply.Load(stored); still {
		t.Fatal("consumed twin-spelling prose question must be removed")
	}
}

func TestStoppedRunDiscardsTwinSpellingPendingUserReply(t *testing.T) {
	memory := agent.NewConversationMemory()
	defer memory.Stop()
	h := &IMMessageHandler{memory: memory}
	asked := `desktop-user:C:/work/bird2`
	stored := `desktop-user:C:\work\bird2`
	entries := []agent.ConversationEntry{
		{Role: "user", Content: "build a deck"},
		{Role: "assistant", Content: "which model?"},
	}
	h.pendingUserReply.Store(stored, &pendingUserReplyState{
		Question:  "which model?",
		History:   entries,
		Timestamp: time.Now(),
	})
	h.markTaskCancelledByUser(asked)

	var slot *agent.UnfinishedTaskSlot
	context, ok := h.bindPendingUserReplyAnswer(IMUserMessage{UserID: asked}, "use qwen", &entries, &slot)
	if ok || context != "" {
		t.Fatalf("stopped run must discard the waiting reply, got context=%q ok=%v", context, ok)
	}
	if _, still := h.pendingUserReply.Load(stored); still {
		t.Fatal("stopped run left the twin-spelling pending reply behind")
	}
}
