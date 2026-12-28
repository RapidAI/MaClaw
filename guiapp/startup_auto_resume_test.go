package guiapp

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/goal"
)

func TestStartupAutoResumeGoals(t *testing.T) {
	dir := t.TempDir()
	store := goal.NewStore(dir)
	gActive1, err := store.Set("desktop-user", "finish report")
	if err != nil {
		t.Fatalf("set gActive1: %v", err)
	}
	gActive2, err := store.Set("desktop-user:"+filepath.Join(t.TempDir(), "proj"), "build feature")
	if err != nil {
		t.Fatalf("set gActive2: %v", err)
	}
	gPaused, err := store.Set("desktop-user:paused", "paused goal")
	if err != nil {
		t.Fatalf("set gPaused: %v", err)
	}
	store.Pause(gPaused.UserID, gPaused.GoalID)

	// Reload from the same directory to simulate a GUI restart.
	reloadedStore := goal.NewStore(dir)
	app := &App{}
	engine := NewGoalContinuationEngine(reloadedStore, app)
	engine.cooldown = 10 * time.Second
	t.Cleanup(func() {
		engine.mu.Lock()
		for _, timer := range engine.scheduledTimers {
			timer.Stop()
		}
		engine.mu.Unlock()
	})
	handler := &IMMessageHandler{app: app, goalStore: reloadedStore}
	app.goalContinuation = engine
	app.imHandler = handler

	resumed := app.resumeAllRestartedGoals()
	if resumed != 2 {
		t.Fatalf("GoalsResumed = %d, want 2", resumed)
	}
	if !engine.continuationAlreadyQueued(gActive1.UserID) {
		t.Fatalf("expected active goal 1 (%s) to be queued", gActive1.UserID)
	}
	if !engine.continuationAlreadyQueued(gActive2.UserID) {
		t.Fatalf("expected active goal 2 (%s) to be queued", gActive2.UserID)
	}
	if engine.continuationAlreadyQueued(gPaused.UserID) {
		t.Fatalf("paused goal should not be queued")
	}

	// Second sweep must be a no-op.
	if again := app.resumeAllRestartedGoals(); again != 0 {
		t.Fatalf("second resumeAllRestartedGoals = %d, want 0", again)
	}
}

func TestStartupAutoResumeChatTasks(t *testing.T) {
	dir := t.TempDir()
	h, _ := testChatTaskHandler(t)
	reg := newChatTaskRegistry(h, dir)
	t.Cleanup(func() {
		if reg.db != nil {
			_ = reg.db.Close()
		}
	})
	reg.mu.Lock()
	now := time.Now()
	reg.tasks["ct-running"] = &chatTaskRecord{
		ID:         "ct-running",
		SessionKey: desktopUserID,
		MemoryKey:  chatTaskMemoryOwner(desktopUserID, "ct-running"),
		Title:      "running task",
		Prompt:     "summarize notes",
		Status:     chatTaskRunning,
		CreatedAt:  now,
		UpdatedAt:  now,
		answerCh:   make(chan string, 1),
	}
	reg.tasks["ct-queued"] = &chatTaskRecord{
		ID:         "ct-queued",
		SessionKey: desktopUserID,
		MemoryKey:  chatTaskMemoryOwner(desktopUserID, "ct-queued"),
		Title:      "queued task",
		Prompt:     "draft email outline",
		Status:     chatTaskQueued,
		CreatedAt:  now,
		UpdatedAt:  now,
		answerCh:   make(chan string, 1),
	}
	reg.tasks["ct-waiting"] = &chatTaskRecord{
		ID:         "ct-waiting",
		SessionKey: desktopUserID,
		MemoryKey:  chatTaskMemoryOwner(desktopUserID, "ct-waiting"),
		Title:      "waiting task",
		Prompt:     "deploy",
		Question:   "which environment?",
		Status:     chatTaskNeedsInput,
		CreatedAt:  now,
		UpdatedAt:  now,
		answerCh:   make(chan string, 1),
	}
	reg.tasks["ct-done"] = &chatTaskRecord{
		ID:         "ct-done",
		SessionKey: desktopUserID,
		MemoryKey:  chatTaskMemoryOwner(desktopUserID, "ct-done"),
		Title:      "done task",
		Prompt:     "already done",
		Status:     chatTaskDone,
		CreatedAt:  now,
		UpdatedAt:  now,
		answerCh:   make(chan string, 1),
	}
	reg.mu.Unlock()
	reg.persist()
	if reg.db != nil {
		_ = reg.db.Close()
		reg.db = nil
	}

	reloaded := newChatTaskRegistry(h, dir)
	t.Cleanup(func() {
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			reloaded.mu.Lock()
			busy := reloaded.activeCountLocked(desktopUserID) > 0
			reloaded.mu.Unlock()
			if !busy {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		time.Sleep(100 * time.Millisecond)
		reloaded.persistMu.Lock()
		if reloaded.db != nil {
			_ = reloaded.db.Close()
		}
		reloaded.persistMu.Unlock()
	})
	doneCh := make(chan string, 4)
	reloaded.executor = func(_ *IMMessageHandler, task *chatTaskRecord) chatTaskRunResult {
		doneCh <- task.ID
		return chatTaskRunResult{Text: "resumed ok"}
	}

	resumed := reloaded.AutoResumeInterrupted()
	if resumed != 2 {
		t.Fatalf("AutoResumeInterrupted = %d, want 2 (running + queued)", resumed)
	}

	got := map[string]bool{}
	for i := 0; i < 2; i++ {
		select {
		case id := <-doneCh:
			got[id] = true
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for auto-resumed chat task %d", i+1)
		}
	}
	if !got["ct-running"] || !got["ct-queued"] {
		t.Fatalf("resumed tasks = %#v, want ct-running and ct-queued", got)
	}
	listed := map[string]AIAssistantChatTask{}
	for _, task := range reloaded.List(desktopUserID) {
		listed[task.ID] = task
	}
	if waiting, ok := listed["ct-waiting"]; !ok || waiting.Status != string(chatTaskInterrupted) {
		t.Fatalf("waiting task should remain interrupted, got %+v ok=%v", waiting, ok)
	}
	if done, ok := listed["ct-done"]; !ok || done.Status != string(chatTaskDone) {
		t.Fatalf("done task should remain done, got %+v ok=%v", done, ok)
	}

	// Second call must be a no-op.
	if again := reloaded.AutoResumeInterrupted(); again != 0 {
		t.Fatalf("second AutoResumeInterrupted = %d, want 0", again)
	}
}

func TestIsAutoResumableUnfinishedSlot(t *testing.T) {
	cases := []struct {
		name string
		slot *agent.UnfinishedTaskSlot
		want bool
	}{
		{
			name: "nil",
			slot: nil,
			want: false,
		},
		{
			name: "app exit safe",
			slot: &agent.UnfinishedTaskSlot{
				SlotID:   "s1",
				Status:   agent.UnfinishedTaskSlotStatusInterrupted,
				Source:   agent.UnfinishedTaskSlotSourceAppExit,
				LastTask: "refactor handler",
			},
			want: true,
		},
		{
			name: "inflight recovery safe",
			slot: &agent.UnfinishedTaskSlot{
				SlotID:   "s2",
				Status:   agent.UnfinishedTaskSlotStatusInterrupted,
				Source:   agent.UnfinishedTaskSlotSourceInFlightRecovery,
				LastTask: "write tests",
			},
			want: true,
		},
		{
			name: "lease expired safe",
			slot: &agent.UnfinishedTaskSlot{
				SlotID:   "s3",
				Status:   agent.UnfinishedTaskSlotStatusInterrupted,
				Source:   agent.UnfinishedTaskSlotSourceInFlightLeaseExpired,
				LastTask: "analyze logs",
			},
			want: true,
		},
		{
			name: "already resumed",
			slot: &agent.UnfinishedTaskSlot{
				SlotID:   "s4",
				Status:   agent.UnfinishedTaskSlotStatusResumed,
				Source:   agent.UnfinishedTaskSlotSourceAppExit,
				LastTask: "old task",
			},
			want: false,
		},
		{
			name: "external uncertain",
			slot: &agent.UnfinishedTaskSlot{
				SlotID:          "s5",
				Status:          agent.UnfinishedTaskSlotStatusInterrupted,
				Source:          agent.UnfinishedTaskSlotSourceInFlightRecovery,
				LastTask:        "send email",
				SideEffectState: "external_uncertain",
			},
			want: false,
		},
		{
			name: "requires review",
			slot: &agent.UnfinishedTaskSlot{
				SlotID:       "s6",
				Status:       agent.UnfinishedTaskSlotStatusInterrupted,
				Source:       agent.UnfinishedTaskSlotSourceInFlightRecovery,
				LastTask:     "send mail",
				RecoveryMode: "requires_review",
			},
			want: false,
		},
		{
			name: "coding runtime requires probe",
			slot: &agent.UnfinishedTaskSlot{
				SlotID:        "s7",
				Status:        agent.UnfinishedTaskSlotStatusInterrupted,
				Source:        agent.UnfinishedTaskSlotSourceInFlightRecovery,
				LastTask:      "coding run",
				RuntimeTaskID: "rt-123",
			},
			want: false,
		},
		{
			name: "session exit skipped",
			slot: &agent.UnfinishedTaskSlot{
				SlotID:   "s8",
				Status:   agent.UnfinishedTaskSlotStatusInterrupted,
				Source:   agent.UnfinishedTaskSlotSourceSessionExit,
				LastTask: "old session",
			},
			want: false,
		},
		{
			name: "empty task text skipped",
			slot: &agent.UnfinishedTaskSlot{
				SlotID: "s9",
				Status: agent.UnfinishedTaskSlotStatusInterrupted,
				Source: agent.UnfinishedTaskSlotSourceAppExit,
			},
			want: false,
		},
		{
			name: "chat task memory owner skipped",
			slot: &agent.UnfinishedTaskSlot{
				SlotID:   "s10",
				UserID:   "desktop-user:task:ct-123",
				Status:   agent.UnfinishedTaskSlotStatusInterrupted,
				Source:   agent.UnfinishedTaskSlotSourceInFlightRecovery,
				LastTask: "background task",
			},
			want: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isAutoResumableUnfinishedSlot(tc.slot); got != tc.want {
				t.Fatalf("isAutoResumableUnfinishedSlot = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestStartupAutoResumeNormalTasks(t *testing.T) {
	mem := agent.NewConversationMemory()
	t.Cleanup(mem.Stop)

	now := time.Now()
	// Eligible app-exit slot on desktop-user (older) and newer one — only newest should run.
	mem.UpsertUnfinishedSlot(desktopUserID, &agent.UnfinishedTaskSlot{
		SlotID:    "slot-old",
		UserID:    desktopUserID,
		Status:    agent.UnfinishedTaskSlotStatusInterrupted,
		Source:    agent.UnfinishedTaskSlotSourceAppExit,
		LastTask:  "older task",
		CreatedAt: now.Add(-2 * time.Minute),
		UpdatedAt: now.Add(-2 * time.Minute),
	})
	mem.UpsertUnfinishedSlot(desktopUserID, &agent.UnfinishedTaskSlot{
		SlotID:    "slot-new",
		UserID:    desktopUserID,
		Status:    agent.UnfinishedTaskSlotStatusInterrupted,
		Source:    agent.UnfinishedTaskSlotSourceInFlightRecovery,
		LastTask:  "newer interrupted task",
		Summary:   "step 2 done",
		CreatedAt: now.Add(-1 * time.Minute),
		UpdatedAt: now.Add(-1 * time.Minute),
	})
	// Unsafe external delivery slot on another owner must block an older safe slot on the same owner.
	mem.UpsertUnfinishedSlot("desktop-user:mail", &agent.UnfinishedTaskSlot{
		SlotID:    "slot-mail-older-safe",
		UserID:    "desktop-user:mail",
		Status:    agent.UnfinishedTaskSlotStatusInterrupted,
		Source:    agent.UnfinishedTaskSlotSourceAppExit,
		LastTask:  "older safe task behind uncertain send",
		CreatedAt: now.Add(-5 * time.Minute),
		UpdatedAt: now.Add(-5 * time.Minute),
	})
	mem.UpsertUnfinishedSlot("desktop-user:mail", &agent.UnfinishedTaskSlot{
		SlotID:          "slot-mail",
		UserID:          "desktop-user:mail",
		Status:          agent.UnfinishedTaskSlotStatusInterrupted,
		Source:          agent.UnfinishedTaskSlotSourceInFlightRecovery,
		LastTask:        "send invoice email",
		LastToolName:    "mailbox_send",
		SideEffectState: "external_uncertain",
		RecoveryMode:    "requires_review",
		CreatedAt:       now,
		UpdatedAt:       now,
	})
	// Active goal owner must be skipped (handled by GoalContinuationEngine).
	goalStore := goal.NewStore(t.TempDir())
	goalOwner := "desktop-user:goal-owner"
	if _, err := goalStore.Set(goalOwner, "goal objective"); err != nil {
		t.Fatalf("set goal: %v", err)
	}
	mem.UpsertUnfinishedSlot(goalOwner, &agent.UnfinishedTaskSlot{
		SlotID:    "slot-goal-owner",
		UserID:    goalOwner,
		Status:    agent.UnfinishedTaskSlotStatusInterrupted,
		Source:    agent.UnfinishedTaskSlotSourceAppExit,
		LastTask:  "goal turn",
		CreatedAt: now,
		UpdatedAt: now,
	})
	// Slash-normalized goal key must also suppress normal task auto-resume.
	slashGoalStoreKey := `desktop-user:C:\proj\slash-test`
	slashSlotOwner := `desktop-user:C:/proj/slash-test`
	if _, err := goalStore.Set(slashGoalStoreKey, "slash goal"); err != nil {
		t.Fatalf("set slash goal: %v", err)
	}
	mem.UpsertUnfinishedSlot(slashSlotOwner, &agent.UnfinishedTaskSlot{
		SlotID:    "slot-slash-goal",
		UserID:    slashSlotOwner,
		Status:    agent.UnfinishedTaskSlotStatusInterrupted,
		Source:    agent.UnfinishedTaskSlotSourceAppExit,
		LastTask:  "slash goal turn",
		CreatedAt: now,
		UpdatedAt: now,
	})

	app := &App{
		testHomeDir:          t.TempDir(),
		aiConversationMemory: mem,
		goalContinuation:     NewGoalContinuationEngine(goalStore, nil),
	}
	app.imHandler = &IMMessageHandler{app: app, memory: mem}

	var dispatched []IMUserMessage
	prev := startupAutoResumeDispatchFn
	startupAutoResumeDispatchFn = func(_ *App, _ *IMMessageHandler, msg IMUserMessage) {
		dispatched = append(dispatched, msg)
	}
	t.Cleanup(func() { startupAutoResumeDispatchFn = prev })

	resumed := app.resumeInterruptedNormalTasks()
	if resumed != 1 {
		t.Fatalf("NormalResumed = %d, want 1", resumed)
	}
	if len(dispatched) != 1 || dispatched[0].UserID != desktopUserID || dispatched[0].ResumeSlotID != "slot-new" {
		t.Fatalf("dispatched = %+v, want single resume of slot-new on desktop-user", dispatched)
	}
	// Unsafe mail slot must remain interrupted.
	if mailSlot := mem.GetUnfinishedSlot("desktop-user:mail"); mailSlot == nil || mailSlot.Status != agent.UnfinishedTaskSlotStatusInterrupted {
		t.Fatalf("mail slot should remain interrupted, got %+v", mailSlot)
	}
	// Second sweep must be a no-op for slot-new.
	if again := app.resumeInterruptedNormalTasks(); again != 0 {
		t.Fatalf("second resumeInterruptedNormalTasks = %d, want 0", again)
	}
}
