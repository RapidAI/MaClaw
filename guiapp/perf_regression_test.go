package guiapp

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/security"
)

func TestRepetitionFilter_LongUnpunctuatedRepetitionDetected(t *testing.T) {
	var out strings.Builder
	f := newRepetitionFilter(func(s string) { out.WriteString(s) })
	// Build a 600-rune phrase without sentence boundaries or double newlines,
	// repeated twice so pending exceeds repWindowMaxRunes/2.
	phrase := strings.Repeat("alpha beta gamma delta epsilon ", 20)
	full := phrase + phrase + phrase
	for i := 0; i < len(full); i += 8 {
		end := i + 8
		if end > len(full) {
			end = len(full)
		}
		f.Write(full[i:end])
		if f.Halted() {
			break
		}
	}
	f.Flush()
	if !f.Halted() {
		t.Fatal("expected long unpunctuated repetition to halt")
	}
	if f.SuppressedRunes() == 0 {
		t.Fatal("expected suppressed runes > 0")
	}
}

func TestRepetitionFilter_LongFencedCodeBlockPassesThrough(t *testing.T) {
	var out strings.Builder
	f := newRepetitionFilter(func(s string) { out.WriteString(s) })
	var sb strings.Builder
	sb.WriteString("```go\n")
	for i := 0; i < 80; i++ {
		sb.WriteString(fmt.Sprintf("\tfmt.Println(\"line %d with values x < y and a == b\")\n", i))
	}
	sb.WriteString("```")
	code := sb.String()
	for i := 0; i < len(code); i += 12 {
		end := i + 12
		if end > len(code) {
			end = len(code)
		}
		f.Write(code[i:end])
	}
	f.Flush()
	if f.Halted() {
		t.Fatal("expected fenced code block not to halt")
	}
	if out.String() != code {
		t.Fatalf("output length = %d, want %d", out.Len(), len(code))
	}
}

func BenchmarkRepetitionFilter_LongUnpunctuatedProse(b *testing.B) {
	var sb strings.Builder
	for i := 0; i < 120; i++ {
		sb.WriteString(fmt.Sprintf("item %03d processes record alpha beta gamma delta ", i))
	}
	text := sb.String()
	b.ReportAllocs()
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		f := newRepetitionFilter(func(string) {})
		for i := 0; i < len(text); i += 6 {
			end := i + 6
			if end > len(text) {
				end = len(text)
			}
			f.Write(text[i:end])
		}
		f.Flush()
	}
}

func BenchmarkTokenViewerEvents_ReasoningStream(b *testing.B) {
	b.ReportAllocs()
	for n := 0; n < b.N; n++ {
		session := fmt.Sprintf("bench-think-%d", n)
		for i := 0; i < 500; i++ {
			_ = tokenViewerEvents(AIAssistantStreamEvent{
				SessionKey: session,
				RequestID:  "req-1",
				Sequence:   uint64(i + 1),
				Text:       "\x01thinking token piece ",
			}, "")
		}
		_ = closeThinkingEvents(session, "req-1", 501, "")
	}
}

func BenchmarkClipPendingPieces(b *testing.B) {
	b.ReportAllocs()
	for n := 0; n < b.N; n++ {
		var pieces []string
		nbytes := 0
		clipped := false
		for i := 0; i < 2000; i++ {
			tok := "token-piece-01234567"
			pieces = append(pieces, tok)
			nbytes += len(tok)
			pieces = clipPendingPieces(pieces, &nbytes, &clipped, 4096)
		}
	}
}

func BenchmarkPolicyEngineEvaluateParallel(b *testing.B) {
	engine := &PolicyEngine{
		mode: "standard",
		rules: []security.PolicyRule{
			{Name: "deny-rm", ToolPattern: "bash", ArgsPattern: `rm\s+-rf\s+/`, Action: security.PolicyDeny, Priority: 1},
			{Name: "invalid-re", ToolPattern: "bash", ArgsPattern: `[invalid(`, Action: security.PolicyDeny, Priority: 2},
			{Name: "allow-read", ToolPattern: "read_file", Action: security.PolicyAllow, Priority: 3},
		},
	}
	args := map[string]interface{}{"command": "go test ./..."}
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			_ = engine.Evaluate("bash", args, security.RiskMedium)
		}
	})
}

func TestPostConversationScheduler_IdleWorkersExit(t *testing.T) {
	done := make(chan string, 10)
	s := newPostConversationScheduler(&IMMessageHandler{})
	s.idleTimeout = 25 * time.Millisecond
	s.runTask = func(_ context.Context, task postConversationTask) {
		done <- task.UserID
	}

	for i := 0; i < 8; i++ {
		s.Enqueue(postConversationTask{UserID: fmt.Sprintf("owner-%d", i), RequestID: "r1"})
	}
	for i := 0; i < 8; i++ {
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for scheduled tasks")
		}
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		n := len(s.owners)
		s.mu.Unlock()
		if n == 0 {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	s.mu.Lock()
	remaining := len(s.owners)
	s.mu.Unlock()
	t.Fatalf("expected all idle owner workers to exit and be evicted, still have %d", remaining)
}

func TestBubaoPublishMobileStatusSkipsCatalogScanWhenSettledUnchanged(t *testing.T) {
	bubaoWatch.Lock()
	oldTasks := bubaoWatch.state.tasks
	oldGen := bubaoWatch.state.gen
	bubaoWatch.state.tasks = map[string]*bubaoWatchEntry{}
	bubaoWatch.state.gen++
	bubaoWatch.Unlock()
	t.Cleanup(func() {
		bubaoWatch.Lock()
		bubaoWatch.state.tasks = oldTasks
		bubaoWatch.state.gen = oldGen
		bubaoWatch.Unlock()
	})

	bubaoMobilePublish.Lock()
	oldFP := bubaoMobilePublish.fingerprint
	oldLastGen := bubaoMobilePublish.lastGen
	oldExpiry := bubaoMobilePublish.nextSettledExpiry
	bubaoMobilePublish.fingerprint = ""
	bubaoMobilePublish.lastGen = 0
	bubaoMobilePublish.nextSettledExpiry = time.Time{}
	bubaoMobilePublish.Unlock()
	t.Cleanup(func() {
		bubaoMobilePublish.Lock()
		bubaoMobilePublish.fingerprint = oldFP
		bubaoMobilePublish.lastGen = oldLastGen
		bubaoMobilePublish.nextSettledExpiry = oldExpiry
		bubaoMobilePublish.Unlock()
	})

	var stageReads atomic.Int32
	var pushes atomic.Int32
	oldStages := bubaoMobileCatalogStages
	oldSend := bubaoSendMobileStatusFn
	bubaoMobileCatalogStages = func(_ *App) map[string]string {
		stageReads.Add(1)
		return map[string]string{}
	}
	bubaoSendMobileStatusFn = func(_ *RemoteHubClient, _ map[string]any) error {
		pushes.Add(1)
		return nil
	}
	t.Cleanup(func() {
		bubaoMobileCatalogStages = oldStages
		bubaoSendMobileStatusFn = oldSend
	})

	taskPath := filepath.Join(t.TempDir(), "done-task")
	bubaoWatchTask(taskPath, "Done Task")
	bubaoWatchNoteView(taskPath, mcpTaskView{
		Status:     mcpStatusCompleted,
		Location:   "local",
		FinishedAt: time.Now().UTC().Format(time.RFC3339),
	})

	app := &App{remoteSessions: &RemoteSessionManager{hubClient: &RemoteHubClient{}}}
	app.bubaoPublishMobileStatus()
	if got := stageReads.Load(); got != 1 {
		t.Fatalf("expected initial catalog stage read=1, got %d", got)
	}
	if got := pushes.Load(); got != 1 {
		t.Fatalf("expected initial mobile push=1, got %d", got)
	}

	// Repeating idle ticks with only settled unchanged tasks must skip catalog scan.
	for i := 0; i < 5; i++ {
		app.bubaoPublishMobileStatus()
	}
	if got := stageReads.Load(); got != 1 {
		t.Fatalf("expected settled unchanged ticks to skip catalog scan (want 1, got %d)", got)
	}
	if got := pushes.Load(); got != 1 {
		t.Fatalf("expected no duplicate pushes (want 1, got %d)", got)
	}
}

func TestBubaoWatchPollDuePathsBacksOffQuiescentSettledTasks(t *testing.T) {
	bubaoWatch.Lock()
	oldTasks := bubaoWatch.state.tasks
	oldGen := bubaoWatch.state.gen
	bubaoWatch.state.tasks = map[string]*bubaoWatchEntry{}
	bubaoWatch.state.gen++
	bubaoWatch.Unlock()
	t.Cleanup(func() {
		bubaoWatch.Lock()
		bubaoWatch.state.tasks = oldTasks
		bubaoWatch.state.gen = oldGen
		bubaoWatch.Unlock()
	})

	now := time.Now()
	p := normalizeProjectSessionPath(filepath.Join(t.TempDir(), "quiescent"))
	bubaoWatchTask(p, "Quiescent")
	bubaoWatchNoteView(p, mcpTaskView{
		Status:     mcpStatusCompleted,
		FinishedAt: now.UTC().Format(time.RFC3339),
	})
	bubaoWatch.Lock()
	bubaoWatch.state.tasks[p].reported[bubaoReasonCompleted] = true
	bubaoWatch.state.tasks[p].seenAt = now
	bubaoWatch.Unlock()

	if due := bubaoWatchPollDuePaths(now.Add(10 * time.Second)); len(due) != 0 {
		t.Fatalf("expected quiescent settled task to back off within 2m, got %v", due)
	}
	if due := bubaoWatchPollDuePaths(now.Add(bubaoWatchSettledPollInterval + time.Second)); len(due) != 1 {
		t.Fatalf("expected quiescent settled task due after backoff window, got %v", due)
	}

	// Re-registering resets backoff so next tick checks immediately.
	bubaoWatchTask(p, "Quiescent")
	if due := bubaoWatchPollDuePaths(now.Add(time.Second)); len(due) != 1 {
		t.Fatalf("expected bubaoWatchTask to reset backoff, got %v", due)
	}
}

func TestSkillScanReadCacheHitsWithoutReopeningDB(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "scan.db")
	jsonPath := filepath.Join(dir, "scan.json")

	want := skillScanCacheRecord{
		SkillName:      "demo-skill",
		Hash:           "abc123",
		ScannerVersion: "v1",
		Status:         "safe",
		Summary:        "ok",
	}
	if err := writeSkillScanCacheDB(dbPath, want); err != nil {
		t.Fatalf("writeSkillScanCacheDB: %v", err)
	}
	got1, err := readSkillScanCacheDB(dbPath, jsonPath)
	if err != nil {
		t.Fatalf("first readSkillScanCacheDB: %v", err)
	}
	if got1 != want {
		t.Fatalf("first read mismatch: got %+v want %+v", got1, want)
	}

	skillScanReadCacheMu.RLock()
	_, cached := skillScanReadCache[dbPath]
	skillScanReadCacheMu.RUnlock()
	if !cached {
		t.Fatalf("expected skillScanReadCache to be populated for %s", dbPath)
	}

	got2, err := readSkillScanCacheDB(dbPath, jsonPath)
	if err != nil {
		t.Fatalf("second readSkillScanCacheDB: %v", err)
	}
	if got2 != want {
		t.Fatalf("second read mismatch: got %+v want %+v", got2, want)
	}

	// Updating via writeSkillScanCacheDB must update/invalidate the cached record.
	want2 := want
	want2.Hash = "def456"
	if err := writeSkillScanCacheDB(dbPath, want2); err != nil {
		t.Fatalf("second writeSkillScanCacheDB: %v", err)
	}
	got3, err := readSkillScanCacheDB(dbPath, jsonPath)
	if err != nil {
		t.Fatalf("third readSkillScanCacheDB: %v", err)
	}
	if got3 != want2 {
		t.Fatalf("third read mismatch after write: got %+v want %+v", got3, want2)
	}
}
