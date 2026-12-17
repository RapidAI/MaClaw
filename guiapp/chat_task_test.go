package guiapp

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
	"github.com/RapidAI/CodeClaw/corelib/intent"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/RapidAI/CodeClaw/corelib/tool"
)

func testChatTaskHandler(t *testing.T) (*IMMessageHandler, *agent.ConversationMemory) {
	t.Helper()
	mem := agent.NewConversationMemory()
	// A bare handler is enough. newIMMessageHandler wires the database tool
	// through App.LoadConfig, which these isolation tests do not need.
	return &IMMessageHandler{memory: mem}, mem
}

func waitChatTaskStatus(t *testing.T, reg *chatTaskRegistry, id string, want chatTaskStatus) AIAssistantChatTask {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		for _, task := range reg.List("") {
			if task.ID == id && task.Status == string(want) {
				return task
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("task %s did not reach %s", id, want)
	return AIAssistantChatTask{}
}

func waitChatTaskPersistIdle(t *testing.T, reg *chatTaskRegistry) {
	t.Helper()
	reg.persistMu.Lock()
	reg.persistMu.Unlock()
}

func TestChatTaskDoesNotBlockChatOrClobberTranscript(t *testing.T) {
	h, mem := testChatTaskHandler(t)
	mem.Save(desktopUserID, []agent.ConversationEntry{
		{Role: "user", Content: "hello"},
		{Role: "assistant", Content: "hi"},
	})
	reg := h.ensureChatTasks()
	started := make(chan struct{})
	release := make(chan struct{})
	reg.executor = func(handler *IMMessageHandler, task *chatTaskRecord) chatTaskRunResult {
		handler.memory.Save(task.MemoryKey, []agent.ConversationEntry{{Role: "user", Content: "task-only"}})
		close(started)
		<-release
		return chatTaskRunResult{Text: "deck is ready", Artifacts: []string{"/tmp/out.pptx"}}
	}

	snap, err := reg.Dispatch(AIAssistantChatTaskDispatchRequest{Text: "make a slide deck", SessionKey: desktopUserID})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("task did not start")
	}

	acquired := make(chan imMessageSerializationResult, 1)
	go func() {
		acquired <- h.enterIMMessageSerializationBoundary(IMUserMessage{UserID: desktopUserID, Platform: desktopPlatform, Text: "still chatting"}, nil, nil, nil, explicitTaskSlotDecision{})
	}()
	select {
	case boundary := <-acquired:
		if boundary.Handled {
			t.Fatal("chat send was handled inside the serialization boundary")
		}
		if boundary.Unlock != nil {
			boundary.Unlock()
		}
	case <-time.After(2 * time.Second):
		t.Fatal("chat send blocked while a background task was running")
	}

	chat := mem.Load(desktopUserID)
	if len(chat) != 2 || chat[0].Content != "hello" || chat[1].Content != "hi" {
		t.Fatalf("desktop transcript changed while the task ran: %+v", chat)
	}
	forked := mem.Load(chatTaskMemoryOwner(desktopUserID, snap.ID))
	if len(forked) != 1 || forked[0].Content != "task-only" {
		t.Fatalf("task fork = %+v", forked)
	}

	close(release)
	done := waitChatTaskStatus(t, reg, snap.ID, chatTaskDone)
	if len(done.ArtifactPaths) != 1 || done.ArtifactPaths[0] != "/tmp/out.pptx" {
		t.Fatalf("artifacts = %+v", done.ArtifactPaths)
	}
	chat = mem.Load(desktopUserID)
	if len(chat) != 3 || chat[0].Content != "hello" || chat[1].Content != "hi" {
		t.Fatalf("result replaced the transcript: %+v", chat)
	}
	note, _ := chat[2].Content.(string)
	if !strings.Contains(note, "deck is ready") {
		t.Fatalf("result note = %q", note)
	}
	if mem.Load(desktopUserID)[0].Content == "task-only" {
		t.Fatal("task memory clobbered desktop-user")
	}
}

func TestChatTaskRestartDoesNotResume(t *testing.T) {
	dir := t.TempDir()
	h, _ := testChatTaskHandler(t)
	reg := newChatTaskRegistry(h, dir)
	called := 0
	reg.executor = func(*IMMessageHandler, *chatTaskRecord) chatTaskRunResult {
		called++
		return chatTaskRunResult{Text: "should not run"}
	}
	reg.mu.Lock()
	reg.tasks["ct-old"] = &chatTaskRecord{
		ID:         "ct-old",
		SessionKey: desktopUserID,
		MemoryKey:  chatTaskMemoryOwner(desktopUserID, "ct-old"),
		Title:      "slides",
		Status:     chatTaskRunning,
		CreatedAt:  time.Now(),
		UpdatedAt:  time.Now(),
		answerCh:   make(chan string, 1),
	}
	reg.mu.Unlock()
	reg.persist()

	reloaded := newChatTaskRegistry(h, dir)
	tasks := reloaded.List(desktopUserID)
	if len(tasks) != 1 || tasks[0].Status != string(chatTaskInterrupted) || !tasks[0].Recovered {
		t.Fatalf("reloaded = %+v", tasks)
	}
	if tasks[0].Progress != "" {
		t.Fatalf("restart progress = %q", tasks[0].Progress)
	}
	if called != 0 {
		t.Fatalf("restart resumed the task %d times", called)
	}
	if _, err := os.Stat(chatTaskDBPath(filepath.Join(dir, chatTaskStoreFile))); err != nil {
		t.Fatal(err)
	}
}

func TestChatTaskRestartKeepsARealStep(t *testing.T) {
	dir := t.TempDir()
	h, _ := testChatTaskHandler(t)
	reg := newChatTaskRegistry(h, dir)
	now := time.Now()
	seed := func(id, progress string, status chatTaskStatus) {
		reg.tasks[id] = &chatTaskRecord{
			ID:         id,
			SessionKey: desktopUserID,
			MemoryKey:  chatTaskMemoryOwner(desktopUserID, id),
			Title:      "slides",
			Status:     status,
			Progress:   progress,
			Recovered:  status == chatTaskInterrupted,
			CreatedAt:  now,
			UpdatedAt:  now,
			answerCh:   make(chan string, 1),
		}
	}
	reg.mu.Lock()
	seed("ct-empty", "", chatTaskRunning)
	seed("ct-clock", "〔进度〕仍在执行中，正在处理中（已耗时 5 分 50 秒）...", chatTaskRunning)
	seed("ct-notice", "任务耗时较长，完成后会立即通知你。", chatTaskRunning)
	seed("ct-english", "Was running when the app stopped. It was not resumed.", chatTaskRunning)
	seed("ct-step", "第 3 页已经写好", chatTaskRunning)
	seed("ct-wrapped", "〔进度〕仍在执行中，整理结果", chatTaskRunning)
	seed("ct-saved-english", "Was running when the app stopped. It was not resumed.", chatTaskInterrupted)
	seed("ct-saved-clock", "〔进度〕仍在执行中，正在处理中（已耗时 5 分 50 秒）...", chatTaskInterrupted)
	seed("ct-saved-step", "第 3 页已经写好", chatTaskInterrupted)
	reg.mu.Unlock()
	reg.persist()

	got := map[string]string{}
	for _, task := range newChatTaskRegistry(h, dir).List(desktopUserID) {
		got[task.ID] = task.Progress
		if task.Status != string(chatTaskInterrupted) || !task.Recovered {
			t.Fatalf("reloaded %s = %+v", task.ID, task)
		}
	}
	for _, id := range []string{"ct-empty", "ct-clock", "ct-notice", "ct-english", "ct-saved-english", "ct-saved-clock"} {
		if got[id] != "" {
			t.Fatalf("status copy kept for %s: %q", id, got[id])
		}
	}
	if got["ct-step"] != "第 3 页已经写好" || got["ct-saved-step"] != "第 3 页已经写好" {
		t.Fatalf("step = %q saved = %q", got["ct-step"], got["ct-saved-step"])
	}
	if got["ct-wrapped"] != "整理结果" {
		t.Fatalf("wrapped step = %q", got["ct-wrapped"])
	}
}

func TestChatTaskNeedsInputSteerAndSessionCap(t *testing.T) {
	h, _ := testChatTaskHandler(t)
	reg := h.ensureChatTasks()
	reg.executor = func(handler *IMMessageHandler, task *chatTaskRecord) chatTaskRunResult {
		answer, err := handler.ensureChatTasks().requestInput(task.ID, "which color?")
		if err != nil {
			return chatTaskRunResult{Err: err}
		}
		return chatTaskRunResult{Text: "color=" + answer}
	}
	first, err := reg.Dispatch(AIAssistantChatTaskDispatchRequest{Text: "paint the deck", SessionKey: desktopUserID})
	if err != nil {
		t.Fatal(err)
	}
	waitChatTaskStatus(t, reg, first.ID, chatTaskNeedsInput)
	if err := reg.Steer(first.ID, "blue"); err != nil {
		t.Fatal(err)
	}
	done := waitChatTaskStatus(t, reg, first.ID, chatTaskDone)
	if done.ResultText != "color=blue" {
		t.Fatalf("result = %q", done.ResultText)
	}

	release := make(chan struct{})
	defer close(release)
	reg.executor = func(*IMMessageHandler, *chatTaskRecord) chatTaskRunResult {
		<-release
		return chatTaskRunResult{Text: "ok"}
	}
	for i := 0; i < chatTaskPerSessionLimit; i++ {
		if _, err := reg.Dispatch(AIAssistantChatTaskDispatchRequest{Text: "another task", SessionKey: desktopUserID}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := reg.Dispatch(AIAssistantChatTaskDispatchRequest{Text: "one too many", SessionKey: desktopUserID}); err == nil {
		t.Fatal("expected the per-session cap to reject another task")
	}
	if _, err := reg.Dispatch(AIAssistantChatTaskDispatchRequest{Text: "mirror", SessionKey: "desktop-user:acp:mirror"}); err == nil {
		t.Fatal("expected ACP sessions to reject dispatch")
	}
}

func TestChatTaskSteerInjectsIntoTaskLoopOnly(t *testing.T) {
	h, _ := testChatTaskHandler(t)
	reg := h.ensureChatTasks()
	started := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	reg.executor = func(handler *IMMessageHandler, task *chatTaskRecord) chatTaskRunResult {
		loop := NewLoopContext("chat-task-"+task.ID, 4, nil)
		handler.bindChatTaskLoop(task.ID, loop)
		close(started)
		<-release
		return chatTaskRunResult{Text: "ok"}
	}
	snap, err := reg.Dispatch(AIAssistantChatTaskDispatchRequest{Text: "write the notes", SessionKey: desktopUserID})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("task did not start")
	}
	if err := reg.Steer(snap.ID, "keep it short"); err != nil {
		t.Fatal(err)
	}
	raw, ok := h.pendingInjection.Load(chatTaskMemoryOwner(desktopUserID, snap.ID))
	if !ok || !strings.Contains(raw.(string), "keep it short") {
		t.Fatalf("task injection = %#v ok=%v", raw, ok)
	}
	if _, ok := h.pendingInjection.Load(desktopUserID); ok {
		t.Fatal("steer landed on the desktop chat session")
	}
}

func TestChatTaskStatusReplyDoesNotRequireALoop(t *testing.T) {
	h, _ := testChatTaskHandler(t)
	reg := h.ensureChatTasks()
	reg.mu.Lock()
	reg.tasks["ct-live"] = &chatTaskRecord{
		ID: "ct-live", SessionKey: desktopUserID, Title: "slides", Status: chatTaskRunning,
		Progress: "building page 3", CreatedAt: time.Now(), UpdatedAt: time.Now(), answerCh: make(chan string, 1),
	}
	reg.mu.Unlock()
	resp, handled := h.tryChatTaskStatusReply(IMUserMessage{UserID: desktopUserID, Platform: desktopPlatform, Text: "进度怎么样了"})
	if !handled || resp == nil || strings.Contains(resp.Text, "ct-live") || !strings.Contains(resp.Text, "slides") || !strings.Contains(resp.Text, "building page 3") {
		t.Fatalf("status = handled:%v resp:%+v", handled, resp)
	}
	if _, handled := h.tryChatTaskStatusReply(IMUserMessage{UserID: desktopUserID, Platform: desktopPlatform, Text: "please write a new essay about rivers"}); handled {
		t.Fatal("a new request was treated as a status question")
	}
	if _, handled := h.tryChatTaskStatusReply(IMUserMessage{UserID: desktopUserID, Platform: desktopPlatform, Text: "git status"}); handled {
		t.Fatal("git status was treated as a background-task question")
	}
	resp, handled = h.tryChatTaskStatusReply(IMUserMessage{UserID: desktopUserID, Platform: desktopPlatform, Text: "task status"})
	if !handled || resp == nil || strings.Contains(resp.Text, "ct-live") || !strings.Contains(resp.Text, "slides") {
		t.Fatalf("task status = handled:%v resp:%+v", handled, resp)
	}
}

func TestChatTaskDispatchCapIsAtomic(t *testing.T) {
	h, _ := testChatTaskHandler(t)
	reg := h.ensureChatTasks()
	release := make(chan struct{})
	reg.executor = func(*IMMessageHandler, *chatTaskRecord) chatTaskRunResult {
		<-release
		return chatTaskRunResult{Text: "ok"}
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	okN, errN := 0, 0
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := reg.Dispatch(AIAssistantChatTaskDispatchRequest{Text: "parallel task", SessionKey: desktopUserID})
			mu.Lock()
			if err != nil {
				errN++
			} else {
				okN++
			}
			mu.Unlock()
		}()
	}
	wg.Wait()
	close(release)
	if okN != chatTaskPerSessionLimit || errN != 8-chatTaskPerSessionLimit {
		t.Fatalf("accepted %d rejected %d", okN, errN)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if reg.activeCount(desktopUserID) == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("accepted tasks still active: %d", reg.activeCount(desktopUserID))
}

func TestChatTaskCancelUnblocksRequestInput(t *testing.T) {
	h, _ := testChatTaskHandler(t)
	reg := h.ensureChatTasks()
	waiting := make(chan struct{})
	reg.executor = func(handler *IMMessageHandler, task *chatTaskRecord) chatTaskRunResult {
		close(waiting)
		_, err := handler.ensureChatTasks().requestInput(task.ID, "which color?")
		if err == nil {
			return chatTaskRunResult{Text: "should have been canceled"}
		}
		return chatTaskRunResult{Err: err}
	}
	snap, err := reg.Dispatch(AIAssistantChatTaskDispatchRequest{Text: "paint the deck", SessionKey: desktopUserID})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-waiting:
	case <-time.After(2 * time.Second):
		t.Fatal("task did not wait for input")
	}
	waitChatTaskStatus(t, reg, snap.ID, chatTaskNeedsInput)
	if err := reg.Cancel(snap.ID); err != nil {
		t.Fatal(err)
	}
	got := waitChatTaskStatus(t, reg, snap.ID, chatTaskCanceled)
	if got.ResultText != "" {
		t.Fatalf("canceled task returned %q", got.ResultText)
	}
}

func TestChatTaskCancelReleasesQueuedSlot(t *testing.T) {
	h, _ := testChatTaskHandler(t)
	mgr := NewBackgroundLoopManager(nil)
	mgr.SetSlotLimit(SlotKindChatTask, 1)
	h.bgManager = mgr
	reg := h.ensureChatTasks()
	entered := make(chan string, 4)
	release := make(chan struct{})
	reg.executor = func(_ *IMMessageHandler, task *chatTaskRecord) chatTaskRunResult {
		entered <- task.ID
		<-release
		return chatTaskRunResult{Text: "ok"}
	}
	first, err := reg.Dispatch(AIAssistantChatTaskDispatchRequest{Text: "first task", SessionKey: desktopUserID})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case id := <-entered:
		if id != first.ID {
			t.Fatalf("first executor was %s", id)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("first task did not start")
	}
	second, err := reg.Dispatch(AIAssistantChatTaskDispatchRequest{Text: "second task", SessionKey: desktopUserID})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && mgr.QueueLength(SlotKindChatTask) != 1 {
		time.Sleep(10 * time.Millisecond)
	}
	if mgr.QueueLength(SlotKindChatTask) != 1 {
		t.Fatalf("queue length = %d", mgr.QueueLength(SlotKindChatTask))
	}
	if err := reg.Cancel(second.ID); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && mgr.QueueLength(SlotKindChatTask) != 0 {
		time.Sleep(10 * time.Millisecond)
	}
	if mgr.QueueLength(SlotKindChatTask) != 0 {
		t.Fatalf("canceled task stayed queued: %d", mgr.QueueLength(SlotKindChatTask))
	}
	select {
	case id := <-entered:
		t.Fatalf("queued task started: %s", id)
	case <-time.After(300 * time.Millisecond):
	}
	close(release)
	waitChatTaskStatus(t, reg, first.ID, chatTaskDone)
	waitChatTaskStatus(t, reg, second.ID, chatTaskCanceled)
	select {
	case id := <-entered:
		t.Fatalf("queued task started after the slot freed: %s", id)
	case <-time.After(300 * time.Millisecond):
	}
	if mgr.RunningCount(SlotKindChatTask) != 0 || mgr.QueueLength(SlotKindChatTask) != 0 {
		t.Fatalf("slot leaked: running=%d queued=%d", mgr.RunningCount(SlotKindChatTask), mgr.QueueLength(SlotKindChatTask))
	}
}

func TestDesktopChatTurnBudgetDoesNotAutoExtend(t *testing.T) {
	ctx := NewLoopContext("chat", 30, nil)
	ctx.ForegroundChatBudget = desktopChatForegroundIterationBudget
	limits := computeAgentLoopIterationLimits(ctx, 30, 0)
	if limits.EffectiveMax != desktopChatForegroundIterationBudget || limits.ChatFinalizeGrace != 0 {
		t.Fatalf("limits = %+v", limits)
	}
	h := &IMMessageHandler{}
	got := h.refreshAgentLoopEffectiveMax(ctx, 3, limits.EffectiveMax, 0, nil, func(string) {})
	if got != desktopChatForegroundIterationBudget {
		t.Fatalf("auto-extend returned %d", got)
	}
}

func TestChatTaskLLMPriorityIsNotPreemptedByForeground(t *testing.T) {
	scheduler := newLLMConcurrencyScheduler()
	ctx := context.Background()
	taskLease, err := scheduler.Acquire(ctx, llm.RequestTrace{Caller: chatTaskLLMCaller, OwnerID: "desktop-user:task:1"})
	if err != nil {
		t.Fatal(err)
	}
	cancelled := false
	taskLease.SetCancel(func() { cancelled = true })
	foreground, err := scheduler.Acquire(ctx, llm.RequestTrace{Caller: "agent_loop", OwnerID: desktopUserID})
	if err != nil {
		t.Fatal(err)
	}
	if cancelled {
		t.Fatal("foreground chat cancelled the running chat-task lease")
	}
	second, err := scheduler.Acquire(ctx, llm.RequestTrace{Caller: chatTaskLLMCaller, OwnerID: "desktop-user:task:2"})
	if err != nil {
		t.Fatal(err)
	}
	foreground.Release()
	taskLease.Release()
	second.Release()

	backgroundScheduler := newLLMConcurrencyScheduler()
	backgroundLease, err := backgroundScheduler.Acquire(ctx, llm.RequestTrace{Caller: "background_agent_loop"})
	if err != nil {
		t.Fatal(err)
	}
	backgroundCancelled := false
	backgroundLease.SetCancel(func() { backgroundCancelled = true })
	if _, err := backgroundScheduler.Acquire(ctx, llm.RequestTrace{Caller: "agent_loop", OwnerID: desktopUserID}); err != nil {
		t.Fatal(err)
	}
	if !backgroundCancelled {
		t.Fatal("foreground chat should still preempt ordinary background leases")
	}
}

func TestProjectPathIgnoresChatTaskMemoryKey(t *testing.T) {
	if got := projectPathFromSessionOwnerID("desktop-user:task:ct-1"); got != "" {
		t.Fatalf("task memory key resolved as a path: %q", got)
	}
	const project = `C:\Users\ma139\.maclaw\data\tasks\deck-1`
	got := projectPathFromSessionOwnerID("desktop-user:" + project + ":task:ct-9")
	if got != normalizeProjectSessionPath(project) {
		t.Fatalf("worker project = %q", got)
	}
}

func TestChatTaskGuidanceKeepsFollowUpsOnTheSameWork(t *testing.T) {
	h, _ := testChatTaskHandler(t)
	reg := h.ensureChatTasks()
	reg.mu.Lock()
	reg.tasks["ct-live"] = &chatTaskRecord{
		ID: "ct-live", SessionKey: desktopUserID, Title: "slides", Status: chatTaskRunning,
		CreatedAt: time.Now(), UpdatedAt: time.Now(), answerCh: make(chan string, 1), cancelCh: make(chan struct{}),
	}
	reg.mu.Unlock()
	text := h.chatTaskDispatchGuidance(desktopUserID)
	if strings.Contains(text, "new chat turn") || strings.Contains(text, "ct-live") {
		t.Fatalf("guidance leaked the old follow-up rule or an id:\n%s", text)
	}
	if !strings.Contains(text, "steer_background_task") || !strings.Contains(text, "slides") || !strings.Contains(text, "stop_all_work") {
		t.Fatalf("guidance = %s", text)
	}
	worker := chatTaskWorkerGuidance()
	helper := chatTaskHelperReportGuidance()
	if !strings.Contains(worker, "verified") || !strings.Contains(helper, "verified") {
		t.Fatal("worker guidance missing the verified-result rule")
	}
	if strings.Contains(worker, "文件：") || !strings.Contains(helper, "文件：") || strings.Contains(helper, "what the person reads") {
		t.Fatalf("report contract mixed with the person-facing reply:\nworker=%s\nhelper=%s", worker, helper)
	}
}

func TestChatTaskResultNoteKeepsReplyAndNamesFiles(t *testing.T) {
	reply := "已经改好。这两句现在放在概要最前面。"
	path := `F:\resume\resume-inference-engine.pdf`
	note := formatChatTaskResultNote("简历", reply, []string{path})
	if !strings.Contains(note, reply) || !strings.Contains(note, path) || strings.Contains(note, "\n1. ") {
		t.Fatalf("note = %q", note)
	}
	if got := strings.Count(formatChatTaskResultNote("简历", reply+"\n"+path, []string{path}), path); got != 1 {
		t.Fatalf("path count = %d", got)
	}
	fileOnly := formatChatTaskResultNote("简历", "", []string{path})
	if !strings.Contains(fileOnly, "简历") || !strings.Contains(fileOnly, path) {
		t.Fatalf("file-only note = %q", fileOnly)
	}
	slash := formatChatTaskResultNote("简历", `文件在 F:/resume/resume-inference-engine.pdf`, []string{path})
	if strings.Count(slash, "resume-inference-engine.pdf") != 1 {
		t.Fatalf("slash variant duplicated: %q", slash)
	}
	mixed := formatChatTaskResultNote("简历", `见 f:/resume/resume-inference-engine.pdf.`, []string{path})
	if strings.Count(mixed, "resume-inference-engine.pdf") != 1 {
		t.Fatalf("case, slash, or sentence period duplicated the path: %q", mixed)
	}
	both := formatChatTaskResultNote("简历", "做好了", []string{path, `F:/resume/resume-inference-engine.pdf`})
	if strings.Count(both, "resume-inference-engine.pdf") != 1 {
		t.Fatalf("slash twins both listed: %q", both)
	}
	longer := formatChatTaskResultNote("简历", `备份在 F:\resume\resume-inference-engine.pdf.bak`, []string{path})
	if !strings.Contains(longer, path) {
		t.Fatalf("prefix file hid the real path: %q", longer)
	}
	spaced := formatChatTaskResultNote("简历", "做好了", []string{`C:\Users\ma139\Desktop\演讲稿 完整版.docx`, `D:\out\b.docx`})
	if !strings.Contains(spaced, `演讲稿 完整版.docx`) || strings.Count(spaced, "\n") < 2 {
		t.Fatalf("spaced paths were joined on one line: %q", spaced)
	}
	reply = strings.Repeat("改好了。", 30)
	var many []string
	for i := 0; i < 8; i++ {
		many = append(many, fmt.Sprintf(`F:\resume\part-%d.pdf`, i))
	}
	noted := formatChatTaskResultNote("简历", reply, many)
	if !strings.HasPrefix(noted, reply) || !strings.Contains(noted, "part-0.pdf") || strings.Contains(noted, "part-3.pdf") || !strings.Contains(noted, "+5") {
		t.Fatalf("paths replaced the reply: %q", noted)
	}
	status := formatChatTaskStatus([]AIAssistantChatTask{{
		Title: "简历", Status: string(chatTaskDone), ResultText: "已经改好。", ArtifactPaths: []string{path},
	}}, "zh", true)
	if !strings.Contains(status, "已经改好。") || !strings.Contains(status, path) {
		t.Fatalf("status = %q", status)
	}
}

func TestChatTaskFailureReportIsLocalized(t *testing.T) {
	record := "helper_report_empty\nfile: none\ndetail:\n执行策略阻止了 PowerShell 下载"
	zh := formatChatTaskStatus([]AIAssistantChatTask{{
		Title: "安装包", Status: string(chatTaskFailed), Error: record,
	}}, "zh-Hans", true)
	if strings.Contains(zh, "helper_report_empty") || !strings.Contains(zh, "助手报告没有结论") || !strings.Contains(zh, "执行策略阻止了 PowerShell") {
		t.Fatalf("zh status = %q", zh)
	}
	en := formatChatTaskStatus([]AIAssistantChatTask{{
		Title: "installer", Status: string(chatTaskFailed), Error: record,
	}}, "en", false)
	if !strings.Contains(en, "The helper report had no conclusion") || !strings.Contains(en, "The file line did not name a path.") {
		t.Fatalf("en status = %q", en)
	}
	hant := formatChatTaskStatus([]AIAssistantChatTask{{
		Title: "安裝包", Status: string(chatTaskFailed), Error: "chat_task_no_result",
	}}, "zh-Hant", true)
	if !strings.Contains(hant, "任務結束了，但沒有返回結果。") {
		t.Fatalf("hant status = %q", hant)
	}
	mn := formatChatTaskStatus([]AIAssistantChatTask{{
		Title: "installer", Status: string(chatTaskFailed), Error: "helper report has no conclusion and no path",
	}}, "mn", false)
	if !strings.Contains(mn, "Туслахын тайланд") || strings.Contains(mn, "没有给出") {
		t.Fatalf("mn status = %q", mn)
	}
	done := formatChatTaskStatus([]AIAssistantChatTask{{
		Title: "installer", Status: string(chatTaskDone),
		ResultText: "1. package downloaded\n2. 无\n3. 无\n文件：C:\\Users\\ma139\\Downloads\\ryzen.exe",
	}}, "en", false)
	if !strings.Contains(done, "What finished: package downloaded") || !strings.Contains(done, "File path: C:\\Users\\ma139\\Downloads\\ryzen.exe") || strings.Contains(done, "文件：") {
		t.Fatalf("done = %q", done)
	}
	prose := "1. 先打开页面\n2. 再点下载\n3. 然后安装\n文件已经放在桌面"
	kept := formatChatTaskStatus([]AIAssistantChatTask{{
		Title: "安装包", Status: string(chatTaskDone), ResultText: prose,
	}}, "zh-Hans", true)
	if !strings.Contains(kept, "文件已经放在桌面") || strings.Contains(kept, "已完成") {
		t.Fatalf("prose was relabeled: %q", kept)
	}
	named := presentChatTaskFailure("en", false, "helper_report_empty is the log line")
	if named != "helper_report_empty is the log line" {
		t.Fatalf("prose failure = %q", named)
	}
	result := chatTaskResultFromAgentResponse(&IMAgentResponse{
		Text: "文件：无\n执行策略阻止了 PowerShell 下载",
	}, &LoopContext{ComputerHelper: true})
	if result.Err == nil || !strings.Contains(result.Err.Error(), "file: none") || !strings.Contains(result.Err.Error(), "执行策略阻止了 PowerShell") {
		t.Fatalf("helper failure = %+v", result)
	}
	empty := chatTaskResultFromAgentResponse(&IMAgentResponse{}, nil)
	if empty.Err == nil || empty.Err.Error() != "chat_task_no_result" {
		t.Fatalf("empty = %+v", empty)
	}
}

func TestChatTaskFollowUpSteersTheSameTask(t *testing.T) {
	h, _ := testChatTaskHandler(t)
	reg := h.ensureChatTasks()
	release := make(chan struct{})
	defer close(release)
	reg.executor = func(handler *IMMessageHandler, task *chatTaskRecord) chatTaskRunResult {
		loop := NewLoopContext("chat-task-"+task.ID, 4, nil)
		handler.bindChatTaskLoop(task.ID, loop)
		<-release
		return chatTaskRunResult{Text: "ok"}
	}
	snap, err := reg.Dispatch(AIAssistantChatTaskDispatchRequest{Text: "write the notes", SessionKey: desktopUserID})
	if err != nil {
		t.Fatal(err)
	}
	waitChatTaskStatus(t, reg, snap.ID, chatTaskRunning)
	resp, handled := h.tryChatTaskFollowUp(IMUserMessage{UserID: desktopUserID, Platform: desktopPlatform, Text: "改成短一点", Lang: "zh-Hans"})
	if !handled || resp == nil || strings.Contains(resp.Text, snap.ID) {
		t.Fatalf("follow-up = handled:%v resp:%+v", handled, resp)
	}
	raw, ok := h.pendingInjection.Load(chatTaskMemoryOwner(desktopUserID, snap.ID))
	if !ok || !strings.Contains(raw.(string), "改成短一点") {
		t.Fatalf("injection = %#v ok=%v", raw, ok)
	}
	if _, handled := h.tryChatTaskFollowUp(IMUserMessage{UserID: desktopUserID, Platform: desktopPlatform, Text: "please write a new essay about rivers"}); handled {
		t.Fatal("a new request was steered into the running work")
	}
}

func TestDesktopChatStopConfirmsOnlyAfterTasksAreIdle(t *testing.T) {
	h, _ := testChatTaskHandler(t)
	reg := h.ensureChatTasks()
	release := make(chan struct{})
	defer close(release)
	reg.executor = func(*IMMessageHandler, *chatTaskRecord) chatTaskRunResult {
		<-release
		return chatTaskRunResult{Text: "should not be delivered"}
	}
	first, err := reg.Dispatch(AIAssistantChatTaskDispatchRequest{Text: "first", SessionKey: desktopUserID})
	if err != nil {
		t.Fatal(err)
	}
	second, err := reg.Dispatch(AIAssistantChatTaskDispatchRequest{Text: "second", SessionKey: desktopUserID})
	if err != nil {
		t.Fatal(err)
	}
	waitChatTaskStatus(t, reg, first.ID, chatTaskRunning)
	waitChatTaskStatus(t, reg, second.ID, chatTaskRunning)
	resp, handled := h.tryDesktopChatStopReply(IMUserMessage{UserID: desktopUserID, Platform: desktopPlatform, Text: "都停下", Lang: "zh-Hans"})
	if !handled || resp == nil || resp.Text != "停了。" || strings.Contains(resp.Text, first.ID) {
		t.Fatalf("stop = handled:%v resp:%+v", handled, resp)
	}
	if reg.activeCount(desktopUserID) != 0 {
		t.Fatalf("tasks still active: %d", reg.activeCount(desktopUserID))
	}
	again, handled := h.tryDesktopChatStopReply(IMUserMessage{UserID: desktopUserID, Platform: desktopPlatform, Text: "停下，不干了。", Lang: "zh-Hans"})
	if !handled || again == nil || again.Text != "没在做事。" {
		t.Fatalf("compound stop = handled:%v resp:%+v", handled, again)
	}
	idle, handled := h.tryDesktopChatStopReply(IMUserMessage{UserID: desktopUserID, Platform: desktopPlatform, Text: "stop", Lang: "en"})
	if !handled || idle == nil || idle.Text != "Nothing is running." {
		t.Fatalf("idle stop = handled:%v resp:%+v", handled, idle)
	}
}

func TestDispatchDesktopMessageSendStartsComputerHelper(t *testing.T) {
	desktopbot.ResetComputerScreens()
	t.Cleanup(desktopbot.ResetComputerScreens)
	h, _ := testChatTaskHandler(t)
	h.unifiedClassifier = computerUseGateTestClassifier(t)
	reg := h.ensureChatTasks()
	reg.executor = func(*IMMessageHandler, *chatTaskRecord) chatTaskRunResult {
		return chatTaskRunResult{Text: "1. 已发出\n2. 张勇\n3. 我是码卡龙"}
	}
	loop := NewLoopContext("chat", desktopChatForegroundIterationBudget, nil)
	loop.OfferChatTaskDispatch = true
	loop.UserID = desktopUserID
	h.setSessionLoopCtx(desktopUserID, loop)

	// The gate already owns this screen. A later desktop handoff must not
	// start a second worker.
	loop.ComputerHelperDispatched = true
	held := h.dispatchBackgroundTaskTool(desktopUserID, map[string]interface{}{
		"request": "在本机桌面打开蓝信，找到张勇，发送一条文本消息：我是码卡龙",
	})
	if !strings.Contains(held.Text, "已经在做") {
		t.Fatalf("held = %q", held.Text)
	}
	introduced := h.dispatchBackgroundTaskTool(desktopUserID, map[string]interface{}{
		"request": "给蓝信上的终端安全的马勇发个消息，介绍一下maclaw的伴读功能。",
	})
	if !strings.Contains(introduced.Text, "已经在做") {
		t.Fatalf("introduced = %q", introduced.Text)
	}
	if tasks := reg.List(desktopUserID); len(tasks) != 0 {
		t.Fatalf("second worker started: %d", len(tasks))
	}

	loop.ComputerHelperDispatched = false
	loop.ComputerHelperQueued = false
	loop.ComputerHelperNoted = false
	loop.mu.Lock()
	loop.ChatTaskHandoffSent = false
	loop.mu.Unlock()
	opened := h.dispatchBackgroundTaskTool(desktopUserID, map[string]interface{}{"request": "打开记事本"})
	if !strings.Contains(opened.Text, "Started:") {
		t.Fatalf("notepad dispatch = %q", opened.Text)
	}
	tasks := reg.List(desktopUserID)
	if len(tasks) != 1 {
		t.Fatalf("notepad tasks = %d", len(tasks))
	}
	reg.mu.Lock()
	notepad := reg.tasks[tasks[0].ID]
	notepadComputer := notepad != nil && notepad.Computer
	reg.mu.Unlock()
	if notepadComputer {
		t.Fatal("opening notepad became a computer helper")
	}
	waitChatTaskStatus(t, reg, tasks[0].ID, chatTaskDone)

	loop.mu.Lock()
	loop.ChatTaskHandoffSent = false
	loop.mu.Unlock()
	loop.ComputerHelperNoted = false
	sent := h.dispatchBackgroundTaskTool(desktopUserID, map[string]interface{}{
		"request": "在本机桌面打开蓝信，找到张勇，发送一条文本消息：我是码卡龙",
	})
	if !strings.Contains(sent.Text, "Started:") {
		t.Fatalf("message dispatch = %q", sent.Text)
	}
	if !loop.ComputerHelperDispatched || !strings.Contains(loop.ComputerHelperLimits, "只发送") {
		t.Fatalf("helper flags dispatched=%v limits=%q", loop.ComputerHelperDispatched, loop.ComputerHelperLimits)
	}
	var helperID, helperPrompt string
	reg.mu.Lock()
	for id, task := range reg.tasks {
		if task != nil && task.Computer {
			helperID = id
			helperPrompt = task.Prompt
		}
	}
	reg.mu.Unlock()
	if helperID == "" {
		t.Fatal("message send did not start a computer helper")
	}
	if !strings.Contains(helperPrompt, "只发送") || !strings.Contains(helperPrompt, "没有文件也算完成") {
		t.Fatalf("helper prompt = %q", helperPrompt)
	}
	waitChatTaskStatus(t, reg, helperID, chatTaskDone)

	// While the helper still owns the screen, unrelated work does not start
	// another worker either.
	loop.mu.Lock()
	loop.ChatTaskHandoffSent = false
	loop.mu.Unlock()
	blockedWeather := h.dispatchBackgroundTaskTool(desktopUserID, map[string]interface{}{"request": "查天气生成 PDF"})
	if !strings.Contains(blockedWeather.Text, "已经在做") {
		t.Fatalf("weather while helper owns the screen = %q", blockedWeather.Text)
	}
	loop.ComputerHelperDispatched = false
	loop.ComputerHelperQueued = false
	loop.ComputerHelperNoted = false
	loop.mu.Lock()
	loop.ChatTaskHandoffSent = false
	loop.mu.Unlock()
	weather := h.dispatchBackgroundTaskTool(desktopUserID, map[string]interface{}{"request": "查天气生成 PDF"})
	if !strings.Contains(weather.Text, "Started:") {
		t.Fatalf("weather dispatch = %q", weather.Text)
	}
	weatherTasks := reg.List(desktopUserID)
	var weatherID string
	reg.mu.Lock()
	for id, task := range reg.tasks {
		if task != nil && task.Prompt == "查天气生成 PDF" {
			weatherID = id
			if task.Computer {
				weatherID = ""
			}
		}
	}
	reg.mu.Unlock()
	if weatherID == "" {
		t.Fatalf("weather task missing: %+v", weatherTasks)
	}
	waitChatTaskStatus(t, reg, weatherID, chatTaskDone)
}

func TestForegroundChatHandsOffComputerUseAndLongToolRuns(t *testing.T) {
	h, _ := testChatTaskHandler(t)
	loop := NewLoopContext("chat", desktopChatForegroundIterationBudget, nil)
	loop.OfferChatTaskDispatch = true
	h.sessionLoops.Store(desktopUserID, &sessionLoopState{loopCtx: loop})
	if got := h.rejectForegroundWorkTool(desktopUserID, "read_file"); got != "" {
		t.Fatal(got)
	}
	if got := h.rejectForegroundWorkTool(desktopUserID, "web_search"); got != "" {
		t.Fatal(got)
	}
	if got := h.rejectForegroundWorkTool(desktopUserID, "bash"); got != "" {
		t.Fatalf("a later tool call was refused: %s", got)
	}
	for _, name := range []string{"ssh", "write_file", "web_fetch", "download_file"} {
		if got := h.rejectForegroundWorkTool(desktopUserID, name); got != "" {
			t.Fatalf("%s was refused for a call count: %s", name, got)
		}
	}
	if loop.ForegroundHandoffNeeded {
		t.Fatal("a call count closed the chat turn")
	}
	vision := NewLoopContext("chat-vision", desktopChatForegroundIterationBudget, nil)
	vision.OfferChatTaskDispatch = true
	h.sessionLoops.Store(desktopUserID, &sessionLoopState{loopCtx: vision})
	if got := h.rejectForegroundWorkTool(desktopUserID, "computer_observe"); got != chatTaskComputerUseHandoffMessage {
		t.Fatalf("computer use = %q", got)
	}
	if vision.ForegroundToolRounds != 0 || vision.ForegroundHandoffNeeded {
		t.Fatalf("computer use closed the turn rounds=%d needed=%v", vision.ForegroundToolRounds, vision.ForegroundHandoffNeeded)
	}
	cb := &sharedAgentLoopCallbacks{
		handler: h,
		loopCtx: vision,
		semanticSurface: &semanticCallSurface{
			registry: tool.NewCapabilityRegistry("test"),
			rendered: map[string]bool{},
		},
	}
	names := toolNames(cb.BuildToolsForModelRequest("看一下屏幕上的窗口", 1))
	if !names[semanticToolsSearchName] || !names[chatTaskToolDispatch] {
		t.Fatalf("computer-use refusal collapsed the turn: %v", names)
	}
	if _, ok := h.continueSpentForegroundChat(vision, desktopUserID, "看一下屏幕上的窗口", agent.LoopResult{}); ok {
		t.Fatal("a refused desktop call started another task")
	}
}

func toolNames(defs []map[string]interface{}) map[string]bool {
	names := map[string]bool{}
	for _, def := range defs {
		if name := extractToolName(def); name != "" {
			names[name] = true
		}
	}
	return names
}

func TestSemanticChatRequestListsBackgroundHandoff(t *testing.T) {
	loop := NewLoopContext("chat", desktopChatForegroundIterationBudget, nil)
	loop.OfferChatTaskDispatch = true
	cb := &sharedAgentLoopCallbacks{
		handler: &IMMessageHandler{},
		loopCtx: loop,
		semanticSurface: &semanticCallSurface{
			registry: tool.NewCapabilityRegistry("test"),
			rendered: map[string]bool{},
		},
	}
	names := toolNames(cb.BuildToolsForModelRequest("需要相关图片展示", 0))
	if !names[chatTaskToolDispatch] || !names[chatTaskToolSteer] || !names[chatTaskToolStop] {
		t.Fatalf("handoff tools missing: %v", names)
	}
	if names[chatTaskToolRequestInput] {
		t.Fatal("foreground request listed the worker question tool")
	}
	if !names[semanticToolsSearchName] {
		t.Fatal("discovery meta-tool dropped")
	}
	if !cb.IsToolAllowed(chatTaskToolDispatch) {
		t.Fatal("dispatch was stripped by the authorizer")
	}

	loop.mu.Lock()
	loop.ForegroundToolRounds = desktopChatInlineToolRounds + 8
	loop.mu.Unlock()
	kept := toolNames(cb.BuildToolsForModelRequest("需要相关图片展示", 3))
	if !kept[semanticToolsSearchName] || !kept[chatTaskToolDispatch] {
		t.Fatalf("a call count removed tools: %v", kept)
	}
	loop.mu.Lock()
	loop.ForegroundHandoffNeeded = true
	loop.mu.Unlock()
	collapsed := toolNames(cb.BuildToolsForModelRequest("需要相关图片展示", 4))
	if !collapsed[chatTaskToolDispatch] || !collapsed[chatTaskToolSteer] || !collapsed[chatTaskToolStop] {
		t.Fatalf("handoff missing after computer use: %v", collapsed)
	}
	if collapsed[semanticToolsSearchName] || collapsed["bash"] || collapsed["write_file"] || len(collapsed) != 3 {
		t.Fatalf("work tools stayed listed after computer use: %v", collapsed)
	}
	if cb.IsToolAllowed("bash") || cb.IsToolAllowed("write_file") {
		t.Fatal("work tools stayed authorized after computer use")
	}
	allowed, reason := cb.IsToolCallAllowed("write_file", `{"path":"fetch_images.py"}`)
	if allowed || reason != chatTaskComputerUseHandoffMessage {
		t.Fatalf("write intake = %v %q", allowed, reason)
	}
	granted, message := cb.PetitionToolCall("bash")
	if granted || message != chatTaskComputerUseHandoffMessage {
		t.Fatalf("bash petition = %v %q", granted, message)
	}
	if denial := cb.ToolDenialMessage("bash"); !strings.Contains(denial, "Desktop control does not run") {
		t.Fatalf("authorizer denial = %q", denial)
	}
	// A grant refresh after the budget must not put work tools back on the
	// host record. Sync publishes the capability closure, not the request.
	cb.setVisibleToolDefinitions([]map[string]interface{}{
		toolDef("bash", "shell", map[string]interface{}{"command": map[string]string{"type": "string"}}, []string{"command"}),
	})
	if err := cb.syncSemanticToolSurface(); err != nil {
		t.Fatal(err)
	}
	refreshed := toolNames(cb.tools)
	if refreshed["bash"] || refreshed[semanticToolsSearchName] || len(refreshed) != 3 {
		t.Fatalf("refresh restored work tools: %v", refreshed)
	}
	if cb.semanticSurface.rendered["bash"] || !cb.semanticSurface.rendered[chatTaskToolDispatch] {
		t.Fatalf("rendered = %#v", cb.semanticSurface.rendered)
	}

	loop.markChatTaskHandoffSent()
	after := toolNames(cb.BuildToolsForModelRequest("需要相关图片展示", 4))
	if after[chatTaskToolDispatch] || after["bash"] || !after[chatTaskToolSteer] || !after[chatTaskToolStop] || len(after) != 2 {
		t.Fatalf("after dispatch = %v", after)
	}
	if denial := cb.ToolDenialMessage("write_file"); !strings.Contains(denial, "already handed the work off") {
		t.Fatalf("post-dispatch denial = %q", denial)
	}
	granted, message = cb.PetitionToolCall(chatTaskToolDispatch)
	if granted || message != chatTaskAlreadyHandedOffMessage {
		t.Fatalf("second dispatch petition = %v %q", granted, message)
	}
}

func TestSemanticDispatchClosesTheRestOfTheTurn(t *testing.T) {
	h, _ := testChatTaskHandler(t)
	reg := h.ensureChatTasks()
	reg.executor = func(*IMMessageHandler, *chatTaskRecord) chatTaskRunResult {
		return chatTaskRunResult{Text: "deck is ready"}
	}
	loop := NewLoopContext("chat", desktopChatForegroundIterationBudget, nil)
	loop.OfferChatTaskDispatch = true
	loop.UserID = desktopUserID
	h.sessionLoops.Store(desktopUserID, &sessionLoopState{loopCtx: loop})
	cb := &sharedAgentLoopCallbacks{
		handler: h,
		userID:  desktopUserID,
		loopCtx: loop,
		semanticSurface: &semanticCallSurface{
			registry: tool.NewCapabilityRegistry("test"),
			rendered: map[string]bool{},
		},
	}
	first := cb.executeSemanticTool(chatTaskToolDispatch, `{"request":"download licensed photos and rebuild the deck"}`)
	if !strings.Contains(first, "Started:") {
		t.Fatalf("first dispatch = %q", first)
	}
	second := cb.executeSemanticTool(chatTaskToolDispatch, `{"request":"do it again"}`)
	if strings.Contains(second, "Started:") || !strings.Contains(second, "already handed the work off") {
		t.Fatalf("second dispatch = %q", second)
	}
	if got := h.rejectForegroundWorkTool(desktopUserID, "bash"); got != chatTaskAlreadyHandedOffMessage {
		t.Fatalf("bash after dispatch = %q", got)
	}
	if h.rejectForegroundWorkTool(desktopUserID, "read_file") == "" {
		t.Fatal("a lookup after dispatch stayed inline")
	}
}

func TestChatTaskTurnEnvelopeResetsOnPrepare(t *testing.T) {
	h, _ := testChatTaskHandler(t)
	loop := NewLoopContext("chat", 30, nil)
	loop.OfferChatTaskDispatch = true
	loop.ForegroundChatBudget = desktopChatForegroundIterationBudget
	loop.ForegroundToolRounds = desktopChatInlineToolRounds + 1
	loop.ForegroundHandoffNeeded = true
	loop.markChatTaskHandoffSent()
	got := h.prepareIMLoopContext(loop, IMUserMessage{UserID: desktopUserID, Platform: desktopPlatform, Text: "继续"}, nil, false, false)
	if got != loop {
		t.Fatal("prepare replaced the reused loop")
	}
	if loop.OfferChatTaskDispatch || loop.ForegroundChatBudget != 0 || loop.ForegroundToolRounds != 0 || loop.chatTaskHandoffSent() || loop.ForegroundHandoffNeeded {
		t.Fatalf("turn envelope survived prepare: offer=%v budget=%d rounds=%d sent=%v needed=%v", loop.OfferChatTaskDispatch, loop.ForegroundChatBudget, loop.ForegroundToolRounds, loop.chatTaskHandoffSent(), loop.ForegroundHandoffNeeded)
	}
}

func TestSemanticWorkerListsOnlyTheQuestionTool(t *testing.T) {
	loop := NewLoopContext("chat-task", 30, nil)
	loop.ChatTaskID = "ct-1"
	loop.OfferChatTaskDispatch = true
	cb := &sharedAgentLoopCallbacks{
		handler: &IMMessageHandler{},
		loopCtx: loop,
		semanticSurface: &semanticCallSurface{
			registry: tool.NewCapabilityRegistry("test"),
			rendered: map[string]bool{},
		},
	}
	names := toolNames(cb.BuildToolsForModelRequest("rebuild the deck", 0))
	if !names[chatTaskToolRequestInput] {
		t.Fatalf("worker question missing: %v", names)
	}
	if names[chatTaskToolDispatch] || names[chatTaskToolSteer] || names[chatTaskToolStop] {
		t.Fatalf("worker listed foreground handoff tools: %v", names)
	}
	if cb.foregroundHandoffOnly() {
		t.Fatal("a background chat task was treated as the foreground handoff")
	}
}

func TestSemanticDispatchRunsWithoutCapabilityGrant(t *testing.T) {
	h, _ := testChatTaskHandler(t)
	reg := h.ensureChatTasks()
	reg.executor = func(*IMMessageHandler, *chatTaskRecord) chatTaskRunResult {
		return chatTaskRunResult{Text: "deck is ready"}
	}
	loop := NewLoopContext("chat", desktopChatForegroundIterationBudget, nil)
	loop.OfferChatTaskDispatch = true
	loop.UserID = desktopUserID
	h.sessionLoops.Store(desktopUserID, &sessionLoopState{loopCtx: loop})
	cb := &sharedAgentLoopCallbacks{
		handler:         h,
		userID:          desktopUserID,
		loopCtx:         loop,
		semanticSurface: &semanticCallSurface{},
	}
	text := cb.executeSemanticTool(chatTaskToolDispatch, `{"request":"download licensed photos and rebuild the deck with them"}`)
	if !strings.Contains(text, "Started:") {
		t.Fatalf("dispatch = %q", text)
	}
	if strings.Contains(text, "selection_not_authorized") {
		t.Fatalf("handoff was treated as a capability grant: %q", text)
	}
	if loop.MaxIterations() != desktopChatForegroundIterationBudget {
		t.Fatalf("dispatch changed the turn ceiling to %d", loop.MaxIterations())
	}
}

func TestSpentForegroundChatContinuesWithoutAnotherUserMessage(t *testing.T) {
	h, _ := testChatTaskHandler(t)
	reg := h.ensureChatTasks()
	reg.executor = func(*IMMessageHandler, *chatTaskRecord) chatTaskRunResult {
		return chatTaskRunResult{Text: "container is healthy"}
	}
	loop := NewLoopContext("chat", desktopChatForegroundIterationBudget, nil)
	loop.OfferChatTaskDispatch = true
	loop.UserID = desktopUserID
	loop.ForegroundHandoffNeeded = true
	note, ok := h.continueSpentForegroundChat(loop, desktopUserID, "继续", agent.LoopResult{
		HistoryDelta: []agent.ConversationEntry{
			{Role: "tool", ToolName: "ssh", ToolOutcome: "succeeded", Content: "service name is omniroute-host; image tag is 3.8.52; container still 3.8.51"},
			{Role: "tool", ToolName: "ssh", ToolOutcome: "failed", Content: "[system rejected] " + chatTaskHandoffRequiredMessage},
		},
	})
	if !ok || note != "剩下的接着做，做完发这里。" {
		t.Fatalf("note = %q ok=%v", note, ok)
	}
	tasks := reg.List(desktopUserID)
	if len(tasks) != 1 {
		t.Fatalf("tasks = %d", len(tasks))
	}
	if !strings.Contains(tasks[0].Prompt, "继续") || !strings.Contains(tasks[0].Prompt, "omniroute-host") {
		t.Fatalf("prompt = %s", tasks[0].Prompt)
	}
	if tasks[0].Title != "继续" {
		t.Fatalf("title = %q", tasks[0].Title)
	}
	if strings.Contains(tasks[0].Prompt, chatTaskHandoffRequiredMessage) {
		t.Fatal("worker prompt repeated the lookup denial")
	}
	if _, again := h.continueSpentForegroundChat(loop, desktopUserID, "继续", agent.LoopResult{}); again {
		t.Fatal("the same turn handed the work off twice")
	}
	under := NewLoopContext("chat-under", desktopChatForegroundIterationBudget, nil)
	under.OfferChatTaskDispatch = true
	under.ForegroundToolRounds = desktopChatInlineToolRounds + 8
	if _, ok := h.continueSpentForegroundChat(under, desktopUserID, "继续", agent.LoopResult{}); ok {
		t.Fatal("a call count was treated as unfinished work")
	}
	capped := NewLoopContext("chat-capped", desktopChatForegroundIterationBudget, nil)
	capped.OfferChatTaskDispatch = true
	if _, ok := h.continueSpentForegroundChat(capped, desktopUserID, "继续", agent.LoopResult{Error: "max iterations reached"}); ok {
		t.Fatal("an iteration ceiling started another task")
	}
	handed := NewLoopContext("chat-handed", desktopChatForegroundIterationBudget, nil)
	handed.OfferChatTaskDispatch = true
	if _, ok := h.continueSpentForegroundChat(handed, desktopUserID, "继续", agent.LoopResult{Text: "本轮操作额度已用完，请再发一条消息。"}); !ok {
		t.Fatal("a reply that asks for another message was the final answer")
	}
	finished := NewLoopContext("chat-finished", desktopChatForegroundIterationBudget, nil)
	finished.OfferChatTaskDispatch = true
	if _, ok := h.continueSpentForegroundChat(finished, desktopUserID, "继续", agent.LoopResult{Text: "升级已经完成，服务已是最新版本。"}); ok {
		t.Fatal("a finished report started another task")
	}
	worker := NewLoopContext("chat-worker", 30, nil)
	worker.OfferChatTaskDispatch = true
	worker.ChatTaskID = "ct-1"
	if _, ok := h.continueSpentForegroundChat(worker, desktopUserID, "继续", agent.LoopResult{Error: "max iterations reached"}); ok {
		t.Fatal("a background task started another one")
	}
	stopped := NewLoopContext("chat-dead", desktopChatForegroundIterationBudget, nil)
	stopped.OfferChatTaskDispatch = true
	stopped.ForegroundHandoffNeeded = true
	if _, ok := h.continueSpentForegroundChat(stopped, desktopUserID, "继续", agent.LoopResult{HardExit: true}); ok {
		t.Fatal("a dead-loop stop was handed off")
	}
}

func TestSpentForegroundChatLeavesAnUnobservedCommandAlone(t *testing.T) {
	h, _ := testChatTaskHandler(t)
	reg := h.ensureChatTasks()
	reg.executor = func(*IMMessageHandler, *chatTaskRecord) chatTaskRunResult {
		return chatTaskRunResult{Text: "done"}
	}
	unobserved := []agent.ConversationEntry{
		{Role: "tool", ToolName: "tools_search", Content: "ssh"},
		{Role: "tool", ToolName: "ssh", ToolOutcome: "error", Content: "[system unknown] trusted_ssh_outcome_unobserved"},
	}
	loop := NewLoopContext("chat", desktopChatForegroundIterationBudget, nil)
	loop.OfferChatTaskDispatch = true
	if _, ok := h.continueSpentForegroundChat(loop, desktopUserID, "继续", agent.LoopResult{
		Text:         "本轮操作额度已用完，请再发一条消息。",
		HistoryDelta: unobserved,
	}); ok {
		t.Fatal("an unobserved command was started again")
	}
	capped := NewLoopContext("chat-capped", desktopChatForegroundIterationBudget, nil)
	capped.OfferChatTaskDispatch = true
	if _, ok := h.continueSpentForegroundChat(capped, desktopUserID, "继续", agent.LoopResult{
		Error: "max iterations reached",
		HistoryDelta: []agent.ConversationEntry{
			{Role: "tool", ToolName: "ssh", Content: "[system unknown] still running"},
		},
	}); ok {
		t.Fatal("an iteration ceiling reissued an unobserved command")
	}
	waiting := NewLoopContext("chat-waiting", desktopChatForegroundIterationBudget, nil)
	waiting.OfferChatTaskDispatch = true
	waiting.ForegroundHandoffNeeded = true
	if _, ok := h.continueSpentForegroundChat(waiting, desktopUserID, "继续", agent.LoopResult{
		HistoryDelta: []agent.ConversationEntry{
			{Role: "tool", ToolName: "send_file", Content: "[system rejected] selection_awaiting_receipt"},
		},
	}); ok {
		t.Fatal("an explicit close reissued an unobserved command")
	}
	if len(reg.List(desktopUserID)) != 0 {
		t.Fatalf("tasks = %d", len(reg.List(desktopUserID)))
	}
	settled := NewLoopContext("chat-settled", desktopChatForegroundIterationBudget, nil)
	settled.OfferChatTaskDispatch = true
	if _, ok := h.continueSpentForegroundChat(settled, desktopUserID, "继续", agent.LoopResult{
		Text: "本轮操作额度已用完，请再发一条消息。",
		HistoryDelta: []agent.ConversationEntry{
			{Role: "tool", ToolName: "ssh", ToolOutcome: "error", Content: "[system unknown] trusted_ssh_outcome_unobserved"},
			{Role: "tool", ToolName: "ssh", ToolOutcome: "succeeded", Content: "EXIT=0"},
		},
	}); !ok {
		t.Fatal("a later settled command was left for the user")
	}
	quoted := NewLoopContext("chat-quoted", desktopChatForegroundIterationBudget, nil)
	quoted.OfferChatTaskDispatch = true
	if _, ok := h.continueSpentForegroundChat(quoted, desktopUserID, "继续", agent.LoopResult{
		Text: "本轮操作额度已用完，请再发一条消息。",
		HistoryDelta: []agent.ConversationEntry{
			{Role: "tool", ToolName: "read_file", ToolOutcome: "ok", Content: "the plan stays awaiting_receipt\nreturn \"[system unknown] lost\""},
		},
	}); !ok {
		t.Fatal("a settled read that quotes the marker was treated as in flight")
	}
	notAwaiting := NewLoopContext("chat-not-awaiting", desktopChatForegroundIterationBudget, nil)
	notAwaiting.OfferChatTaskDispatch = true
	if _, ok := h.continueSpentForegroundChat(notAwaiting, desktopUserID, "继续", agent.LoopResult{
		Text: "本轮操作额度已用完，请再发一条消息。",
		HistoryDelta: []agent.ConversationEntry{
			{Role: "tool", ToolName: "ssh", ToolOutcome: "error", Content: "[system rejected] selection_execution_not_awaiting_receipt"},
		},
	}); !ok {
		t.Fatal("a settled rejection was treated as in flight")
	}
}

func TestSpentForegroundChatSteersTheSingleOpenTask(t *testing.T) {
	h, _ := testChatTaskHandler(t)
	reg := h.ensureChatTasks()
	release := make(chan struct{})
	defer close(release)
	reg.executor = func(*IMMessageHandler, *chatTaskRecord) chatTaskRunResult {
		<-release
		return chatTaskRunResult{Text: "done"}
	}
	first, err := reg.Dispatch(AIAssistantChatTaskDispatchRequest{Text: "make the deck", SessionKey: desktopUserID})
	if err != nil {
		t.Fatal(err)
	}
	waitChatTaskStatus(t, reg, first.ID, chatTaskRunning)

	loop := NewLoopContext("chat", desktopChatForegroundIterationBudget, nil)
	loop.OfferChatTaskDispatch = true
	loop.UserID = desktopUserID
	loop.ForegroundHandoffNeeded = true
	note, ok := h.continueSpentForegroundChat(loop, desktopUserID, "需要相关图片", agent.LoopResult{
		HistoryDelta: []agent.ConversationEntry{
			{Role: "tool", ToolName: "web_search", ToolOutcome: "succeeded", Content: "licensed photo list"},
		},
	})
	if !ok || note != "剩下的接着做，做完发这里。" {
		t.Fatalf("note = %q ok=%v", note, ok)
	}
	tasks := reg.List(desktopUserID)
	if len(tasks) != 1 || tasks[0].ID != first.ID {
		t.Fatalf("started another task: %+v", tasks)
	}
	if tasks[0].Prompt != first.Prompt {
		t.Fatalf("prompt replaced: %s", tasks[0].Prompt)
	}
	raw, loaded := h.pendingInjection.Load(chatTaskMemoryOwner(desktopUserID, first.ID))
	injected, _ := raw.(string)
	if !loaded || !strings.Contains(injected, "[用户补充]") || !strings.Contains(injected, "需要相关图片") || !strings.Contains(injected, "licensed photo list") {
		t.Fatalf("injection = %q loaded=%v", injected, loaded)
	}
}

func TestChatTaskDeliverSteerAcceptsAdditiveSupplementWithoutReplan(t *testing.T) {
	h := &IMMessageHandler{}
	reg := &chatTaskRegistry{handler: h}
	worker := NewLoopContext("chat-task-worker", 30, nil)
	memoryKey := chatTaskMemoryOwner(desktopUserID, "task-1")
	if !reg.deliverSteer(worker, memoryKey, "需要相关图片") {
		t.Fatal("live worker should accept the note")
	}
	if worker.ReplanRevision() != 0 || worker.SupplementRevision() != 1 {
		t.Fatalf("revisions = replan %d supplement %d, want 0/1", worker.ReplanRevision(), worker.SupplementRevision())
	}
	if worker.IsCancelled() {
		t.Fatal("additive task note must not cancel the worker loop")
	}
	if worker.TrySealReplans(0) {
		t.Fatal("worker final response sealed before the note was consumed")
	}
	raw, ok := h.pendingInjection.Load(memoryKey)
	if !ok || !strings.Contains(raw.(string), "[用户补充] 需要相关图片") {
		t.Fatalf("task note missing from pending injection: %#v", raw)
	}
}

func TestSpentForegroundChatStartsFreshWhenTheOpenTaskCannotTakeASteer(t *testing.T) {
	h, _ := testChatTaskHandler(t)
	reg := h.ensureChatTasks()
	release := make(chan struct{})
	defer close(release)
	reg.executor = func(*IMMessageHandler, *chatTaskRecord) chatTaskRunResult {
		<-release
		return chatTaskRunResult{Text: "done"}
	}
	first, err := reg.Dispatch(AIAssistantChatTaskDispatchRequest{Text: "make the deck", SessionKey: desktopUserID})
	if err != nil {
		t.Fatal(err)
	}
	waitChatTaskStatus(t, reg, first.ID, chatTaskRunning)
	worker := NewLoopContext("chat-task-"+first.ID, 30, nil)
	if !worker.TrySealReplans(worker.ReplanRevision()) {
		t.Fatal("worker replans did not seal")
	}
	h.bindChatTaskLoop(first.ID, worker)

	loop := NewLoopContext("chat", desktopChatForegroundIterationBudget, nil)
	loop.OfferChatTaskDispatch = true
	loop.UserID = desktopUserID
	loop.ForegroundHandoffNeeded = true
	note, ok := h.continueSpentForegroundChat(loop, desktopUserID, "需要相关图片", agent.LoopResult{
		HistoryDelta: []agent.ConversationEntry{
			{Role: "tool", ToolName: "web_search", ToolOutcome: "succeeded", Content: "licensed photo list"},
		},
	})
	if !ok || note != "剩下的接着做，做完发这里。" {
		t.Fatalf("note = %q ok=%v", note, ok)
	}
	var fresh AIAssistantChatTask
	for _, task := range reg.List(desktopUserID) {
		if task.ID != first.ID {
			fresh = task
		}
	}
	if fresh.ID == "" || !strings.Contains(fresh.Prompt, "需要相关图片") || !strings.Contains(fresh.Prompt, "licensed photo list") {
		t.Fatalf("fresh = %+v", fresh)
	}
	if raw, loaded := h.pendingInjection.Load(chatTaskMemoryOwner(desktopUserID, first.ID)); loaded {
		t.Fatalf("sealed task kept the note: %#v", raw)
	}
}

func TestSpentForegroundChatLeavesSeveralOpenTasks(t *testing.T) {
	h, _ := testChatTaskHandler(t)
	reg := h.ensureChatTasks()
	release := make(chan struct{})
	defer close(release)
	reg.executor = func(*IMMessageHandler, *chatTaskRecord) chatTaskRunResult {
		<-release
		return chatTaskRunResult{Text: "done"}
	}
	for _, text := range []string{"first deck", "second deck"} {
		snap, err := reg.Dispatch(AIAssistantChatTaskDispatchRequest{Text: text, SessionKey: desktopUserID})
		if err != nil {
			t.Fatal(err)
		}
		waitChatTaskStatus(t, reg, snap.ID, chatTaskRunning)
	}
	loop := NewLoopContext("chat", desktopChatForegroundIterationBudget, nil)
	loop.OfferChatTaskDispatch = true
	loop.ForegroundHandoffNeeded = true
	if _, ok := h.continueSpentForegroundChat(loop, desktopUserID, "需要相关图片", agent.LoopResult{}); ok {
		t.Fatal("several open tasks were handed a new one")
	}
	if len(reg.List(desktopUserID)) != 2 {
		t.Fatalf("tasks = %d", len(reg.List(desktopUserID)))
	}
	if loop.chatTaskHandoffSent() {
		t.Fatal("an ambiguous handoff closed the turn")
	}
}

func TestSpentForegroundChatDoesNotAnswerAWaitingTask(t *testing.T) {
	h, _ := testChatTaskHandler(t)
	reg := h.ensureChatTasks()
	reg.executor = func(handler *IMMessageHandler, task *chatTaskRecord) chatTaskRunResult {
		_, _ = handler.ensureChatTasks().requestInput(task.ID, "which file?")
		return chatTaskRunResult{Text: "done"}
	}
	snap, err := reg.Dispatch(AIAssistantChatTaskDispatchRequest{Text: "edit the deck", SessionKey: desktopUserID})
	if err != nil {
		t.Fatal(err)
	}
	waitChatTaskStatus(t, reg, snap.ID, chatTaskNeedsInput)
	loop := NewLoopContext("chat", desktopChatForegroundIterationBudget, nil)
	loop.OfferChatTaskDispatch = true
	loop.ForegroundHandoffNeeded = true
	if _, ok := h.continueSpentForegroundChat(loop, desktopUserID, "需要相关图片", agent.LoopResult{}); ok {
		t.Fatal("a waiting question was answered by the host")
	}
	got := waitChatTaskStatus(t, reg, snap.ID, chatTaskNeedsInput)
	if got.Question == "" {
		t.Fatal("the question was cleared")
	}
	if len(reg.List(desktopUserID)) != 1 {
		t.Fatalf("tasks = %d", len(reg.List(desktopUserID)))
	}
	if err := reg.Cancel(snap.ID); err != nil {
		t.Fatal(err)
	}
}

func TestApplyForegroundHandoffNoteReplacesTheClosingSentence(t *testing.T) {
	history := []agent.ConversationEntry{
		{Role: "user", Content: "需要相关图片"},
		{Role: "assistant", Content: "", ToolCalls: []any{map[string]any{"id": "1"}}},
		{Role: "tool", ToolName: "web_search", Content: "photo"},
		{Role: "assistant", Content: "后台执行通道没有启动成功"},
	}
	got := applyForegroundHandoffNote(history, 0, "剩余工作已继续处理，完成后会发到这个对话。")
	if len(got) != 4 {
		t.Fatalf("len = %d", len(got))
	}
	if got[1].Content != "" || got[1].ToolCalls == nil {
		t.Fatalf("tool call = %+v", got[1])
	}
	if got[3].Content != "剩余工作已继续处理，完成后会发到这个对话。" || got[3].FinishReason != "stop" {
		t.Fatalf("closing = %+v", got[3])
	}
	if history[3].Content != "后台执行通道没有启动成功" {
		t.Fatal("input history was mutated")
	}
	typedNil := []agent.ConversationEntry{
		{Role: "assistant", Content: "再发一句继续", ToolCalls: []llm.ToolCall(nil)},
	}
	replaced := applyForegroundHandoffNote(typedNil, 0, "剩余工作已继续处理，完成后会发到这个对话。")
	if len(replaced) != 1 || replaced[0].Content != "剩余工作已继续处理，完成后会发到这个对话。" || replaced[0].ToolCalls != nil {
		t.Fatalf("empty tool calls were kept: %+v", replaced)
	}
	emptySlice := []agent.ConversationEntry{
		{Role: "assistant", Content: "我下一步核实服务名", ToolCalls: []llm.ToolCall{}},
	}
	replaced = applyForegroundHandoffNote(emptySlice, 0, "剩余工作已继续处理，完成后会发到这个对话。")
	if len(replaced) != 1 || replaced[0].Content != "剩余工作已继续处理，完成后会发到这个对话。" {
		t.Fatalf("empty slice was kept: %+v", replaced)
	}
	endedOnTools := []agent.ConversationEntry{
		{Role: "assistant", Content: "looking", ToolCalls: []any{"call"}},
		{Role: "tool", Content: "result"},
	}
	appended := applyForegroundHandoffNote(endedOnTools, 0, "note")
	if len(appended) != 3 || appended[0].Content != "looking" || appended[2].Role != "assistant" || appended[2].Content != "note" {
		t.Fatalf("appended = %+v", appended)
	}
	withPrior := []agent.ConversationEntry{
		{Role: "assistant", Content: "上一轮的正文"},
		{Role: "user", Content: "需要相关图片"},
		{Role: "assistant", Content: "looking", ToolCalls: []any{"call"}},
		{Role: "tool", Content: "result"},
	}
	kept := applyForegroundHandoffNote(withPrior, 1, "剩余工作已继续处理，完成后会发到这个对话。")
	if len(kept) != 5 || kept[0].Content != "上一轮的正文" || kept[4].Content != "剩余工作已继续处理，完成后会发到这个对话。" {
		t.Fatalf("prior turn = %+v", kept)
	}
}

func TestLightLookupCeilingDoesNotStartATask(t *testing.T) {
	h, _ := testChatTaskHandler(t)
	h.ensureChatTasks().executor = func(*IMMessageHandler, *chatTaskRecord) chatTaskRunResult {
		return chatTaskRunResult{Text: "done"}
	}
	light := NewLoopContext("chat-light", 3, nil)
	light.OfferChatTaskDispatch = true
	light.Runtime.Execution = ExecutionProfile{Layer: string(executionLayerLight), PromptProfile: "light", IterationBudget: 3}
	if _, ok := h.continueSpentForegroundChat(light, desktopUserID, "北京天气", agent.LoopResult{Error: "max iterations reached"}); ok {
		t.Fatal("a light lookup ceiling started a background task")
	}
	if _, ok := h.continueSpentForegroundChat(light, desktopUserID, "北京天气", agent.LoopResult{Text: "本轮操作额度已用完，请再发一条消息。"}); !ok {
		t.Fatal("a light lookup that handed the task back was left with the user")
	}
}

func TestForegroundContinuationPromptKeepsTheEarlierRequest(t *testing.T) {
	h, mem := testChatTaskHandler(t)
	mem.Save(desktopUserID, []agent.ConversationEntry{
		{Role: "user", Content: "把配图版讲稿做完"},
		{Role: "assistant", Content: "先写大纲"},
		{Role: "user", Content: "[系统] 不要停"},
		{Role: "user", Content: "继续"},
	})
	reg := h.ensureChatTasks()
	reg.executor = func(*IMMessageHandler, *chatTaskRecord) chatTaskRunResult {
		return chatTaskRunResult{Text: "done"}
	}
	loop := NewLoopContext("chat", 30, nil)
	loop.OfferChatTaskDispatch = true
	if _, ok := h.continueSpentForegroundChat(loop, desktopUserID, "继续", agent.LoopResult{Text: "本轮操作额度已用完，请再发一条消息。"}); !ok {
		t.Fatal("short follow-up did not continue")
	}
	tasks := reg.List(desktopUserID)
	if len(tasks) != 1 || !strings.Contains(tasks[0].Prompt, "把配图版讲稿做完") || !strings.Contains(tasks[0].Prompt, "User request:\n继续") {
		t.Fatalf("prompt = %s", tasks[0].Prompt)
	}
	if strings.Contains(tasks[0].Prompt, "不要停") || strings.Contains(tasks[0].Prompt, "先写大纲") {
		t.Fatal("a system line or an assistant reply was copied")
	}
	long := strings.Repeat("配", 41)
	if got := h.chatTaskEarlierUserRequest(desktopUserID, long); got != "" {
		t.Fatalf("long request kept an earlier line: %q", got)
	}
}

func TestForegroundContinuationPromptReadsTextBesideImages(t *testing.T) {
	h, mem := testChatTaskHandler(t)
	const imagePayload = "data:image/png;base64,SHOULD-NOT-COPY"
	mem.Save(desktopUserID, []agent.ConversationEntry{
		{Role: "user", Content: []interface{}{
			map[string]interface{}{"type": "text", "text": "把配图版讲稿做完\n\n" + agent.AutoExtractNotice + "\n\n" + agent.AttachedImageReadHint + "\n\n这份 PDF 没有文字层。页面图片已附在本条消息里，请直接看图回答。不要再调用 office、read_document 或 OCR。\n\n## Page 1\n[image attached]\n\n" + visionFirstInstruction},
			map[string]interface{}{"type": "image_url", "image_url": map[string]interface{}{"url": imagePayload}},
		}},
		{Role: "user", Content: []interface{}{
			map[string]interface{}{"type": "text", "text": visionFirstInstruction},
			map[string]interface{}{"type": "image_url", "image_url": map[string]interface{}{"url": imagePayload}},
		}},
	})
	reg := h.ensureChatTasks()
	reg.executor = func(*IMMessageHandler, *chatTaskRecord) chatTaskRunResult {
		return chatTaskRunResult{Text: "done"}
	}
	loop := NewLoopContext("chat", 30, nil)
	loop.OfferChatTaskDispatch = true
	delta := []agent.ConversationEntry{{
		Role: "tool", ToolName: "write_file", ToolOutcome: "succeeded",
		Content: []interface{}{
			map[string]interface{}{"type": "text", "text": "wrote slide 3"},
			map[string]interface{}{"type": "image_url", "image_url": map[string]interface{}{"url": imagePayload}},
		},
	}}
	if _, ok := h.continueSpentForegroundChat(loop, desktopUserID, "继续", agent.LoopResult{
		Text:         "请再发一条消息。",
		HistoryDelta: delta,
	}); !ok {
		t.Fatal("short follow-up after an image message did not continue")
	}
	tasks := reg.List(desktopUserID)
	if len(tasks) != 1 {
		t.Fatalf("tasks = %d", len(tasks))
	}
	prompt := tasks[0].Prompt
	if !strings.Contains(prompt, "Earlier request:\n把配图版讲稿做完") || !strings.Contains(prompt, "wrote slide 3") {
		t.Fatalf("prompt = %s", prompt)
	}
	if strings.Contains(prompt, "SHOULD-NOT-COPY") || strings.Contains(prompt, "base64") || strings.Contains(prompt, "vision input") || strings.Contains(prompt, "不要再调用") || strings.Contains(prompt, "请直接看图") || strings.Contains(prompt, "优先基于下列内容") || strings.Contains(prompt, "Analyze attached images first") {
		t.Fatal("image payload or an attached-image instruction was copied into the worker prompt")
	}
}

func TestForegroundContinuationPromptKeepsTheGoalBesideAFile(t *testing.T) {
	h, mem := testChatTaskHandler(t)
	mem.Save(desktopUserID, []agent.ConversationEntry{
		{Role: "user", Content: "把配图版讲稿做完"},
	})
	fileOnly := agent.FilePathPromptPrefix + "\nC:\\slides\\pic.png\n" + agent.AttachedImageReadHint
	if got := h.chatTaskEarlierUserRequest(desktopUserID, fileOnly); got != "" {
		t.Fatalf("file-only message kept an earlier line: %q", got)
	}
	long := strings.Repeat("配", 41) + "\n\n" + agent.FilePathPromptPrefix + "\nC:\\slides\\pic.png"
	if got := h.chatTaskEarlierUserRequest(desktopUserID, long); got != "" {
		t.Fatalf("long request kept an earlier line: %q", got)
	}
	current := "继续\n\n" + agent.FilePathPromptPrefix + "\nC:\\slides\\pic.png\n" + agent.AttachedImageReadHint
	reg := h.ensureChatTasks()
	reg.executor = func(*IMMessageHandler, *chatTaskRecord) chatTaskRunResult {
		return chatTaskRunResult{Text: "done"}
	}
	loop := NewLoopContext("chat", 30, nil)
	loop.OfferChatTaskDispatch = true
	if _, ok := h.continueSpentForegroundChat(loop, desktopUserID, current, agent.LoopResult{Text: "请再发一条消息。"}); !ok {
		t.Fatal("short follow-up with a file did not continue")
	}
	tasks := reg.List(desktopUserID)
	if len(tasks) != 1 {
		t.Fatalf("tasks = %d", len(tasks))
	}
	prompt := tasks[0].Prompt
	if !strings.Contains(prompt, "Earlier request:\n把配图版讲稿做完") || !strings.Contains(prompt, `C:\slides\pic.png`) {
		t.Fatalf("prompt = %s", prompt)
	}
	if strings.Contains(prompt, "Analyze attached images first") {
		t.Fatal("the picker image note was copied into the worker prompt")
	}
}

func TestForegroundContinuationPromptMarksTheEarlierFileAsHistory(t *testing.T) {
	h, mem := testChatTaskHandler(t)
	const oldPath = `C:\slides\deck.pdf`
	const secret = "SECRET-BODY-SHOULD-DROP"
	earlier := "把配图版讲稿做完\n\n" + agent.FilePathPromptPrefix + "\n" + oldPath + "\n\n" +
		agent.AutoExtractNotice + "\n\n" +
		agent.AutoExtractBeginMarker + fmt.Sprintf("path=%q format=%q total_chars=40 injected_chars=40 injected_tokens=10 truncated=false ---\n", oldPath, "pdf") +
		"# text_source: vision\n# vision_bytes: 12\n" +
		"这份 PDF 没有文字层。页面图片已附在本条消息里，请直接看图回答。不要再调用 office、read_document 或 OCR。\n\n" +
		"## Page 1\n[image attached]\n" + secret + "\n" +
		agent.AutoExtractEndMarker + fmt.Sprintf("path=%q ---", oldPath)
	mem.Save(desktopUserID, []agent.ConversationEntry{{Role: "user", Content: earlier}})
	current := "继续\n\n" + agent.FilePathPromptPrefix + "\nC:\\slides\\pic.png\n" + agent.AttachedImageReadHint
	reg := h.ensureChatTasks()
	reg.executor = func(*IMMessageHandler, *chatTaskRecord) chatTaskRunResult {
		return chatTaskRunResult{Text: "done"}
	}
	loop := NewLoopContext("chat", 30, nil)
	loop.OfferChatTaskDispatch = true
	if _, ok := h.continueSpentForegroundChat(loop, desktopUserID, current, agent.LoopResult{Text: "请再发一条消息。"}); !ok {
		t.Fatal("short follow-up with a new file did not continue")
	}
	tasks := reg.List(desktopUserID)
	if len(tasks) != 1 {
		t.Fatalf("tasks = %d", len(tasks))
	}
	prompt := tasks[0].Prompt
	if !strings.Contains(prompt, "Earlier request:\n把配图版讲稿做完") || !strings.Contains(prompt, agent.FilePathPromptPrefixHistorical) || !strings.Contains(prompt, oldPath) {
		t.Fatalf("prompt = %s", prompt)
	}
	if strings.Count(prompt, agent.FilePathPromptPrefix) != 1 || !strings.Contains(prompt, `C:\slides\pic.png`) {
		t.Fatalf("current upload marker = %s", prompt)
	}
	if strings.Index(prompt, agent.FilePathPromptPrefix) < strings.Index(prompt, "Tool results from this turn:") {
		t.Fatal("file grant precedes the tool results")
	}
	if got := agent.SelectedLocalFilePathsFromPrompt(prompt); len(got) != 1 || got[0] != `C:\slides\pic.png` {
		t.Fatalf("grant = %#v", got)
	}
	if strings.Contains(prompt, secret) || strings.Contains(prompt, "# text_source: vision") || strings.Contains(prompt, "[image attached]") || strings.Contains(prompt, "不要再调用") || strings.Contains(prompt, "优先基于下列内容") || strings.Contains(prompt, "Analyze attached images first") {
		t.Fatal("the earlier extract or an attached-image instruction was copied")
	}
	if !strings.Contains(prompt, fmt.Sprintf("之前已自动解析文档，正文已省略 path=%q", oldPath)) {
		t.Fatalf("omitted-body summary missing: %s", prompt)
	}

	const kept = "KEEP-CURRENT-BODY"
	long := strings.Repeat("配", 41) + "\n\n" + agent.FilePathPromptPrefix + "\nC:\\slides\\now.pdf\n\n" +
		agent.AutoExtractNotice + "\n\n" +
		agent.AutoExtractBeginMarker + `path="C:\slides\now.pdf" format="pdf" total_chars=18 injected_chars=18 injected_tokens=4 truncated=false ---` + "\n" +
		kept + "\n" + agent.AutoExtractEndMarker + `path="C:\slides\now.pdf" ---`
	own := foregroundChatContinuationPrompt("", long, "", nil)
	if !strings.Contains(own, kept) || !strings.Contains(own, agent.AutoExtractNotice) || strings.Contains(own, agent.FilePathPromptPrefixHistorical) {
		t.Fatalf("current upload was rewritten: %s", own)
	}

	bare := h.chatTaskEarlierUserRequest(desktopUserID, "继续")
	withOutcome := foregroundChatContinuationPrompt("", "继续", bare, []agent.ConversationEntry{{
		Role: "tool", ToolName: "office", ToolOutcome: "succeeded",
		Content: `office(action="read_document") kept-outcome`,
	}})
	if strings.Count(withOutcome, agent.FilePathPromptPrefix) != 1 || strings.Index(withOutcome, agent.FilePathPromptPrefix) < strings.Index(withOutcome, "kept-outcome") {
		t.Fatalf("earlier file grant = %s", withOutcome)
	}
	if got := agent.SelectedLocalFilePathsFromPrompt(withOutcome); len(got) != 1 || got[0] != oldPath {
		t.Fatalf("earlier grant = %#v", got)
	}
	expanded := agent.ExpandUserSelectedFilePaths(withOutcome)
	if !strings.Contains(expanded, "kept-outcome") || !strings.Contains(expanded, "把配图版讲稿做完") || !strings.Contains(expanded, "Do not repeat a send") {
		t.Fatalf("expansion dropped the briefing: %s", expanded)
	}
}

func TestForegroundContinuationPromptUsesManagedTaskWorkspace(t *testing.T) {
	app := newProjectSearchTestApp(t)
	taskRoot := filepath.Join(app.GetDataDir(), "tasks", "deck-1")
	workspace := filepath.Join(taskRoot, "workspace")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	h := &IMMessageHandler{app: app}
	session := "desktop-user:" + taskRoot
	got := h.foregroundChatContinuationWorkspace(session)
	want := normalizeProjectSessionPath(workspace)
	if normalizeProjectSessionPath(got) != want {
		t.Fatalf("workspace = %q, want %q", got, want)
	}
	worker := h.projectTabWorkDirForOwner(chatTaskMemoryOwner(session, "ct-1"))
	if normalizeProjectSessionPath(worker) != want {
		t.Fatalf("worker dir = %q, want %q", worker, want)
	}
	prompt := foregroundChatContinuationPrompt(got, "需要相关图片展示，更正式一些。", "", nil)
	if !strings.Contains(prompt, "Workspace:\n"+want+"\n") {
		t.Fatalf("prompt workspace = %s", prompt)
	}
	if strings.Contains(prompt, "Workspace:\n"+normalizeProjectSessionPath(taskRoot)+"\n") {
		t.Fatalf("prompt names the task metadata root: %s", prompt)
	}
	if desktop := h.foregroundChatContinuationWorkspace(desktopUserID); desktop != "" {
		t.Fatalf("plain desktop chat workspace = %q", desktop)
	}
}

func TestForegroundContinuationPromptKeepsTheRecentOutcome(t *testing.T) {
	prefix := strings.Repeat("log line before the outcome ", 80)
	body := prefix + "MIDDLEMARKER-should-drop " + strings.Repeat("more log ", 80) + "no such service: omniroute-host"
	excerpt := chatTaskResultExcerpt(body, 480)
	if !strings.Contains(excerpt, "no such service: omniroute-host") || !strings.HasPrefix(excerpt, "log line") {
		t.Fatalf("excerpt = %s", excerpt)
	}
	if strings.Contains(excerpt, "MIDDLEMARKER-should-drop") {
		t.Fatalf("excerpt kept the middle: %s", excerpt)
	}
	if n := utf8.RuneCountInString(excerpt); n > 480 {
		t.Fatalf("excerpt runes = %d", n)
	}

	delta := make([]agent.ConversationEntry, 0, 10)
	for i := 1; i <= 8; i++ {
		delta = append(delta, agent.ConversationEntry{
			Role: "tool", ToolName: "ssh", ToolOutcome: "succeeded",
			Content: fmt.Sprintf("fact-%d", i),
		})
	}
	delta = append(delta,
		agent.ConversationEntry{Role: "tool", ToolName: "ssh", ToolOutcome: "failed", Content: body},
		agent.ConversationEntry{Role: "tool", ToolName: "ssh", ToolOutcome: "failed", Content: "[system rejected] " + chatTaskHandoffRequiredMessage},
	)
	project := `C:\Users\ma139\.maclaw\data\tasks\omni-1`
	prompt := foregroundChatContinuationPrompt(normalizeProjectSessionPath(project), "继续", "", delta)
	if !strings.Contains(prompt, normalizeProjectSessionPath(project)) {
		t.Fatalf("workspace missing: %s", prompt)
	}
	for _, early := range []string{"fact-1", "fact-2", "fact-3", "MIDDLEMARKER-should-drop", chatTaskHandoffRequiredMessage} {
		if strings.Contains(prompt, early) {
			t.Fatalf("prompt kept %q: %s", early, prompt)
		}
	}
	if !strings.Contains(prompt, "fact-4") || !strings.Contains(prompt, "fact-8") || !strings.Contains(prompt, "no such service: omniroute-host") {
		t.Fatalf("recent outcome missing: %s", prompt)
	}
	keptTools := chatTaskPromptToolNames(prompt)
	if len(keptTools) != 1 || keptTools[0] != "ssh" {
		t.Fatalf("kept tools = %v", keptTools)
	}
}

func TestChatTaskWorkerIsNotAnotherQuickLookup(t *testing.T) {
	search := intent.ClassificationResult{Primary: intent.LabelSearch, Confidence: 0.96}
	plain := NewLoopContext("chat", 30, nil)
	plain.Runtime.SemanticIntent = &search
	plain.Runtime.Execution = ExecutionProfile{Layer: string(executionLayerLight), PromptProfile: "light", ToolBudget: 1, IterationBudget: 3}
	if !loopContextBlocksLegacyToolRouter(plain) {
		t.Fatal("managed lookup still used the name router")
	}
	worker := NewLoopContext("chat-task", 30, nil)
	worker.ChatTaskID = "ct-1"
	worker.Runtime.SemanticIntent = &search
	worker.Runtime.Execution = plain.Runtime.Execution
	worker.semanticTurnAnswerOnly = true
	if loopContextBlocksLegacyToolRouter(worker) {
		t.Fatal("background chat task skipped the tool router")
	}
	applyChatTaskWorkerExecutionProfile(worker)
	if worker.Runtime.Execution.IsLight() || worker.Runtime.Execution.IterationBudget != 0 || worker.Runtime.Execution.Reason != "background chat task" || worker.semanticTurnAnswerOnly {
		t.Fatalf("profile = %+v answerOnly=%v", worker.Runtime.Execution, worker.semanticTurnAnswerOnly)
	}
	h, _ := testChatTaskHandler(t)
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithContext(worker, desktopUserID, "Continue the user's task", desktopPlatform)
	if err != nil || handled || len(defs) != 0 || surface != nil {
		t.Fatalf("surface handled=%v err=%v defs=%d", handled, err, len(defs))
	}
	project := `C:\Users\ma139\.maclaw\data\tasks\omni-update-1792449160929319200`
	if got := foregroundChatContinuationTitle("desktop-user:"+project, "继续", ""); got != "omni-update" {
		t.Fatalf("task title = %q", got)
	}
	if got := foregroundChatContinuationTitle(desktopUserID, "继续做配图版", ""); got != "继续做配图版" {
		t.Fatalf("chat title = %q", got)
	}
	if got := foregroundChatContinuationTitle("desktop-user:"+project, "测试下这台macmini的GPU性能数据", ""); got != "测试下这台macmini的GPU性能数据" {
		t.Fatalf("new request kept the folder title: %q", got)
	}
	if got := foregroundChatContinuationTitle("desktop-user:"+project, "继续", "查询 macmini状态"); got != "查询 macmini状态" {
		t.Fatalf("continuation title = %q", got)
	}
	if got := foregroundChatContinuationTitle("desktop-user:"+project, "继续做配图版", ""); got != "继续做配图版" {
		t.Fatalf("named continuation title = %q", got)
	}
	withFile := "继续\n\n[用户选择的本地文件路径]\nC:\\Users\\ma139\\Desktop\\a.pdf"
	if got := foregroundChatContinuationTitle("desktop-user:"+project, withFile, ""); got != "omni-update" {
		t.Fatalf("file block became the title: %q", got)
	}
	gpuWithFile := "测试下这台macmini的GPU性能数据\n\n[用户选择的本地文件路径]\nC:\\Users\\ma139\\Desktop\\a.pdf"
	if got := foregroundChatContinuationTitle("desktop-user:"+project, gpuWithFile, ""); got != "测试下这台macmini的GPU性能数据" {
		t.Fatalf("request title = %q", got)
	}
}

func TestOpenNextRepeatWaveStaysClosedAfterInlineHandoff(t *testing.T) {
	loop := NewLoopContext("chat", desktopChatForegroundIterationBudget, nil)
	loop.OfferChatTaskDispatch = true
	loop.ForegroundHandoffNeeded = true
	cb := &sharedAgentLoopCallbacks{
		loopCtx: loop,
		semanticSurface: &semanticCallSurface{
			grants: map[string]tool.InvocationGrant{"ssh": {Token: "live"}},
			plan: tool.ToolPlan{Selections: []tool.PlannedSelection{{
				ID: "selection:need:shell.execute.remote_host:abc", NeedID: "need:shell.execute.remote_host:abc", AdapterName: "ssh",
			}}},
		},
	}
	if cb.OpenNextRepeatWave("ssh") {
		t.Fatal("a spent chat turn reopened ssh")
	}
	if len(cb.semanticSurface.plan.Selections) != 1 {
		t.Fatalf("selections = %d", len(cb.semanticSurface.plan.Selections))
	}
}

func TestForegroundChatContinuationTitle(t *testing.T) {
	project := `C:\Users\ma139\.maclaw\data\tasks\omni-update-1792449160929319200`
	session := "desktop-user:" + project
	if got := foregroundChatContinuationTitle(session, "继续", ""); got != "omni-update" {
		t.Fatalf("cue title = %q", got)
	}
	if got := foregroundChatContinuationTitle(desktopUserID, "继续做配图版", ""); got != "继续做配图版" {
		t.Fatalf("named cue = %q", got)
	}
	if got := foregroundChatContinuationTitle(session, "测试下这台macmini的GPU性能数据", ""); got != "测试下这台macmini的GPU性能数据" {
		t.Fatalf("new request = %q", got)
	}
	if got := foregroundChatContinuationTitle(session, "继续", "查询 macmini状态"); got != "查询 macmini状态" {
		t.Fatalf("earlier title = %q", got)
	}
	withFile := "继续\n\n[用户选择的本地文件路径]\nC:\\Users\\ma139\\Desktop\\a.pdf"
	if got := foregroundChatContinuationTitle(session, withFile, ""); got != "omni-update" {
		t.Fatalf("file block title = %q", got)
	}
	gpuWithFile := "测试下这台macmini的GPU性能数据\n\n[用户选择的本地文件路径]\nC:\\Users\\ma139\\Desktop\\a.pdf"
	if got := foregroundChatContinuationTitle(session, gpuWithFile, ""); got != "测试下这台macmini的GPU性能数据" {
		t.Fatalf("request with file = %q", got)
	}
	if got := foregroundChatContinuationTitle(session, "请继续", ""); got != "omni-update" {
		t.Fatalf("polite cue title = %q", got)
	}
	if got := foregroundChatContinuationTitle(session, "请继续做配图版", ""); got != "请继续做配图版" {
		t.Fatalf("polite named title = %q", got)
	}
	led := "请继续\n测试下这台macmini的GPU性能数据"
	if got := foregroundChatContinuationTitle(session, led, ""); got != "测试下这台macmini的GPU性能数据" {
		t.Fatalf("cue then request = %q", got)
	}
	if got := foregroundChatContinuationTitle(session, "请继续，", ""); got != "omni-update" {
		t.Fatalf("cue with comma = %q", got)
	}
	if got := foregroundChatContinuationTitle(session, "请继续，测试下GPU", ""); got != "请继续，测试下GPU" {
		t.Fatalf("cue with a named remainder = %q", got)
	}
	if got := foregroundChatContinuationTitle(session, "請繼續", ""); got != "omni-update" {
		t.Fatalf("traditional cue = %q", got)
	}
	hist := "继续\n\n" + agent.FilePathPromptPrefixHistorical + "\nC:\\Users\\ma139\\Desktop\\a.pdf"
	if got := foregroundChatContinuationTitle(session, "请继续", hist); got != "omni-update" {
		t.Fatalf("historical file block title = %q", got)
	}
	namedHist := "查询 macmini状态\n\n" + agent.FilePathPromptPrefixHistorical + "\nC:\\Users\\ma139\\Desktop\\a.pdf"
	if got := foregroundChatContinuationTitle(session, "请继续", namedHist); got != "查询 macmini状态" {
		t.Fatalf("wording before historical block = %q", got)
	}
	fileOnly := agent.FilePathPromptPrefix + "\nC:\\Users\\ma139\\Desktop\\信息安全数学基础_文字版.pdf\n"
	if got := foregroundChatContinuationTitle(desktopUserID, fileOnly, ""); got != "信息安全数学基础_文字版.pdf" {
		t.Fatalf("file-only title = %q", got)
	}
	if got := foregroundChatContinuationTitle(session, fileOnly, ""); got != "信息安全数学基础_文字版.pdf" {
		t.Fatalf("file-only managed title = %q", got)
	}
	if got := foregroundChatContinuationTitle(desktopUserID, "", ""); got != "This work" {
		t.Fatalf("empty title = %q", got)
	}
	if got := foregroundChatContinuationTitle(session, "", ""); got != "omni-update" {
		t.Fatalf("empty managed title = %q", got)
	}
	if got := foregroundChatContinuationTitle(desktopUserID, "继续", ""); got != "继续" {
		t.Fatalf("desktop cue = %q", got)
	}
	desktopFile := "继续\n\n" + agent.FilePathPromptPrefix + "\nC:\\Users\\ma139\\Desktop\\a.pdf"
	if got := foregroundChatContinuationTitle(desktopUserID, desktopFile, ""); got != "a.pdf" {
		t.Fatalf("desktop cue with file = %q", got)
	}
	earlierFile := agent.FilePathPromptPrefixHistorical + "\nC:\\Users\\ma139\\Desktop\\a.pdf\n"
	if got := foregroundChatContinuationTitle(desktopUserID, "请继续", earlierFile); got != "a.pdf" {
		t.Fatalf("desktop cue with earlier file = %q", got)
	}
	if got := foregroundChatContinuationTitle(session, "", earlierFile); got != "omni-update" {
		t.Fatalf("managed empty with earlier file = %q", got)
	}
	back := `desktop-user:C:\Users\ma139\.maclaw\data\tasks\pdf-1`
	fwd := `desktop-user:C:/Users/ma139/.maclaw/data/tasks/pdf-1/`
	if !sameChatSession(back, fwd) {
		t.Fatalf("session keys differ: %q vs %q", canonicalChatSessionKey(back), canonicalChatSessionKey(fwd))
	}
	if sameChatSession(back, `desktop-user:C:/Users/ma139/.maclaw/data/tasks/other`) {
		t.Fatal("different tasks matched")
	}
	dot := `desktop-user:C:\Users\ma139\.maclaw\data\tasks\pdf-1\.\`
	up := `desktop-user:C:\Users\ma139\.maclaw\data\tasks\foo\..\pdf-1`
	if !sameChatSession(back, dot) || !sameChatSession(back, up) {
		t.Fatalf("dot session keys differ: %q %q", canonicalChatSessionKey(dot), canonicalChatSessionKey(up))
	}
	if sameChatSession(`desktop-user:expert:ab\cd`, `desktop-user:expert:ab/cd`) {
		t.Fatal("expert ids were cleaned as paths")
	}
}

func TestChatTaskProgressAndEmptyResult(t *testing.T) {
	if _, ok := chatTaskProgressMilestone("[Status] 已接收任务"); ok {
		t.Fatal("status prep was kept")
	}
	if _, ok := chatTaskProgressMilestone("Agent reasoning (2/30)..."); ok {
		t.Fatal("reasoning counter was kept")
	}
	if _, ok := chatTaskProgressMilestone("$ ls -la"); ok {
		t.Fatal("command narration was kept")
	}
	got, ok := chatTaskProgressMilestone("第 3 页已经写好")
	if !ok || got == "" {
		t.Fatalf("milestone = %q ok=%v", got, ok)
	}
	retry, ok := chatTaskProgressMilestone("[LiveStatus:llm-retry] 重试 2/5：API 暂时不可用，4 秒后重试")
	if !ok || retry != "重试 2/5：API 暂时不可用，4 秒后重试" {
		t.Fatalf("retry milestone = %q ok=%v", retry, ok)
	}
	for _, silence := range []string{
		"〔进度〕仍在执行中，正在处理中（已耗时 5 分 50 秒）...",
		"〔进度〕任务耗时较长，完成后会立即通知你。",
		"〔进度〕收到，正在处理",
		"[Status] This is taking a while; I'll notify you when done.",
		"Still working: Still processing (elapsed 5m50s)...",
		"[Төлөв] Хэвээр ажиллаж байна: Боловсруулж байна (1 мин 30 сек өнгөрлөө)...",
	} {
		if _, ok := chatTaskProgressMilestone(silence); ok {
			t.Fatalf("silence was kept: %q", silence)
		}
	}
	kept, ok := chatTaskProgressMilestone("〔进度〕仍在执行中，整理结果")
	if !ok || kept != "整理结果" {
		t.Fatalf("named heartbeat = %q ok=%v", kept, ok)
	}
	page, ok := chatTaskProgressMilestone("〔进度〕第 3 页已经写好")
	if !ok || page != "第 3 页已经写好" {
		t.Fatalf("labeled milestone = %q ok=%v", page, ok)
	}
	if result := chatTaskResultFromAgentResponse(&IMAgentResponse{}, nil); result.Err == nil {
		t.Fatal("empty result was treated as done")
	}
	withFile := chatTaskResultFromAgentResponse(&IMAgentResponse{LocalFilePaths: []string{"/tmp/out.pptx"}}, nil)
	if withFile.Err != nil || len(withFile.Artifacts) != 1 || withFile.Text != "" {
		t.Fatalf("file result = %+v", withFile)
	}
	helperFile := chatTaskResultFromAgentResponse(&IMAgentResponse{LocalFilePaths: []string{`F:\resume\a.pdf`}}, &LoopContext{ComputerHelper: true})
	if helperFile.Err != nil || helperFile.Text != "" || len(helperFile.Artifacts) != 1 {
		t.Fatalf("empty helper reply became a card: %+v", helperFile)
	}
	oneLine := "已经改好。\n1. 只是其中一句"
	keptLine := chatTaskResultFromAgentResponse(&IMAgentResponse{
		Text:           oneLine,
		LocalFilePaths: []string{`F:\resume\a.pdf`},
	}, &LoopContext{ComputerHelper: true})
	if keptLine.Err != nil || keptLine.Text != oneLine {
		t.Fatalf("one numbered line was parsed as a helper card: %+v", keptLine)
	}
	reply := "已经改好。\n\n这两句现在放在概要最前面。"
	person := chatTaskResultFromAgentResponse(&IMAgentResponse{
		Text:           reply,
		LocalFilePaths: []string{`F:\resume\resume-inference-engine.pdf`},
	}, nil)
	if person.Err != nil || person.Text != reply || len(person.Artifacts) != 1 {
		t.Fatalf("person-facing result = %+v", person)
	}
	if strings.Contains(person.Text, "文件：") {
		t.Fatalf("reply was rewritten as a helper card: %q", person.Text)
	}
	numbered := "1. 概要已前移\n2. 重复条目已删\n3. PDF 已生成\n其余说明仍在正文里。"
	numberedResult := chatTaskResultFromAgentResponse(&IMAgentResponse{
		Text:           numbered,
		LocalFilePaths: []string{`F:\resume\resume-inference-engine.pdf`},
	}, nil)
	if numberedResult.Err != nil || numberedResult.Text != numbered {
		t.Fatalf("numbered reply = %+v", numberedResult)
	}
}

// A filtered-out progress line (heartbeat, "still working", identical poll
// output) is still proof the loop is alive. Feeding it through noteLiveness
// must refresh UpdatedAt and emit a snapshot while leaving the last real step
// frozen on the card. This is the path the run callback takes for every line
// chatTaskProgressMilestone drops, so a long quiet ssh poll can no longer
// freeze a running task's card.
func TestChatTaskNoteLivenessKeepsCardAlive(t *testing.T) {
	reg := newChatTaskRegistry(nil, t.TempDir())
	stale := time.Now().Add(-10 * time.Minute)
	reg.tasks["ct-live"] = &chatTaskRecord{
		ID: "ct-live", SessionKey: desktopUserID, Title: "monitor",
		Status: chatTaskRunning, Progress: "等待远端完成下载", NextStep: "轮询输出",
		CreatedAt: stale, UpdatedAt: stale,
	}
	before := stale
	// A filtered heartbeat line is what a quiet ssh poll emits. Before the fix
	// it was dropped by the milestone gate and UpdatedAt never moved.
	reg.noteLiveness("ct-live", "〔进度〕仍在执行中，正在处理中（已耗时 5 分 50 秒）...")

	reg.mu.Lock()
	got := reg.tasks["ct-live"]
	if !got.UpdatedAt.After(before) {
		reg.mu.Unlock()
		t.Fatalf("liveness did not refresh UpdatedAt: still %v", got.UpdatedAt)
	}
	if got.Progress != "等待远端完成下载" || got.NextStep != "轮询输出" {
		reg.mu.Unlock()
		t.Fatalf("liveness clobbered the last real step: progress=%q next=%q", got.Progress, got.NextStep)
	}
	if got.Status != chatTaskRunning {
		reg.mu.Unlock()
		t.Fatalf("liveness changed status: %v", got.Status)
	}
	reg.mu.Unlock()

	// A line that does carry a milestone must be routed to noteProgress, not
	// swallowed by the liveness path — a real step can never be lost.
	reg.noteLiveness("ct-live", "第 4 页已经写好")
	reg.mu.Lock()
	got = reg.tasks["ct-live"]
	reg.mu.Unlock()
	if got.Progress != "第 4 页已经写好" {
		t.Fatalf("milestone line was not recorded as a step: %q", got.Progress)
	}

	// A terminal task must not be revived or re-emitted by liveness.
	reg.mu.Lock()
	reg.tasks["ct-done"] = &chatTaskRecord{
		ID: "ct-done", Status: chatTaskDone, CreatedAt: stale, UpdatedAt: stale,
	}
	reg.mu.Unlock()
	reg.noteLiveness("ct-done", "〔进度〕仍在执行中，正在处理中")
	reg.mu.Lock()
	done := reg.tasks["ct-done"]
	reg.mu.Unlock()
	if !done.UpdatedAt.Equal(stale) {
		t.Fatalf("liveness touched a terminal task: %v", done.UpdatedAt)
	}
}

func TestChatTaskLivenessPersistsAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	reg := newChatTaskRegistry(nil, dir)
	stale := time.Now().Add(-10 * time.Minute).Truncate(time.Second)
	reg.mu.Lock()
	reg.tasks["ct-live"] = &chatTaskRecord{
		ID: "ct-live", SessionKey: desktopUserID, Title: "monitor",
		Status: chatTaskRunning, Progress: "等待远端完成下载", NextStep: "轮询输出",
		CreatedAt: stale, UpdatedAt: stale,
	}
	reg.mu.Unlock()
	if !reg.persist() {
		t.Fatal("seed persist")
	}
	reg.noteLiveness("ct-live", "〔进度〕仍在执行中，正在处理中（已耗时 5 分 50 秒）...")

	reloaded := newChatTaskRegistry(nil, dir)
	got := reloaded.List("")
	if len(got) != 1 {
		t.Fatalf("reloaded = %+v", got)
	}
	if got[0].Status != string(chatTaskInterrupted) {
		t.Fatalf("restart status = %s, want interrupted", got[0].Status)
	}
	if got[0].UpdatedAtUnix < time.Now().Add(-time.Minute).Unix() {
		t.Fatalf("restart kept the pre-heartbeat timestamp: %d", got[0].UpdatedAtUnix)
	}
	if got[0].Progress != "等待远端完成下载" {
		t.Fatalf("restart clobbered progress: %q", got[0].Progress)
	}
}

func TestChatTaskRestartCanResumeSameTask(t *testing.T) {
	dir := t.TempDir()
	h, _ := testChatTaskHandler(t)
	reg := newChatTaskRegistry(h, dir)
	reg.tasks["ct-resume"] = &chatTaskRecord{
		ID: "ct-resume", SessionKey: desktopUserID, MemoryKey: chatTaskMemoryOwner(desktopUserID, "ct-resume"),
		Title: "slides", Prompt: "finish the slides", Status: chatTaskNeedsInput,
		Question: "which color?", WhereWeAre: "three slides ready", NextStep: "style them",
		answerCh: make(chan string, 1), cancelCh: make(chan struct{}),
	}
	h.memory.Save(chatTaskMemoryOwner(desktopUserID, "ct-resume"), []agent.ConversationEntry{{Role: "user", Content: "finish the slides"}})
	reg.persist()

	reloaded := newChatTaskRegistry(h, dir)
	executed := make(chan *chatTaskRecord, 1)
	reloaded.executor = func(_ *IMMessageHandler, task *chatTaskRecord) chatTaskRunResult {
		executed <- task
		return chatTaskRunResult{Text: "done"}
	}
	if _, err := reloaded.Resume("ct-resume", "blue"); err != nil {
		t.Fatal(err)
	}
	if _, err := reloaded.Resume("ct-resume", "again"); err == nil {
		t.Fatal("concurrent resume unexpectedly succeeded")
	}
	var task *chatTaskRecord
	select {
	case task = <-executed:
	case <-time.After(time.Second):
		t.Fatal("resumed task did not execute")
	}
	if task.ID != "ct-resume" || task.MemoryKey != chatTaskMemoryOwner(desktopUserID, "ct-resume") {
		t.Fatalf("resumed identity = %#v", task)
	}
	for _, want := range []string{"finish the slides", "three slides ready", "which color?", "blue"} {
		if !strings.Contains(task.resumePrompt, want) {
			t.Fatalf("resume prompt %q does not contain %q", task.resumePrompt, want)
		}
	}
	if got := h.memory.Load(task.MemoryKey); len(got) != 1 {
		t.Fatalf("task history was not preserved: %#v", got)
	}
	waitChatTaskStatus(t, reloaded, "ct-resume", chatTaskDone)
	waitChatTaskPersistIdle(t, reloaded)
}

func TestChatTaskInterruptedAnswerResumes(t *testing.T) {
	dir := t.TempDir()
	h, _ := testChatTaskHandler(t)
	reg := newChatTaskRegistry(h, dir)
	reg.tasks["ct-answer"] = &chatTaskRecord{
		ID: "ct-answer", SessionKey: desktopUserID, MemoryKey: chatTaskMemoryOwner(desktopUserID, "ct-answer"),
		Prompt: "make a deck", Status: chatTaskNeedsInput, Question: "which color?",
		answerCh: make(chan string, 1), cancelCh: make(chan struct{}),
	}
	reg.persist()
	reloaded := newChatTaskRegistry(h, dir)
	reloaded.executor = func(_ *IMMessageHandler, task *chatTaskRecord) chatTaskRunResult {
		if !strings.Contains(task.resumePrompt, "User continuation/answer: blue") {
			t.Errorf("answer missing from resume prompt: %q", task.resumePrompt)
		}
		return chatTaskRunResult{Text: "done"}
	}
	if err := reloaded.Answer("ct-answer", "blue"); err != nil {
		t.Fatal(err)
	}
	waitChatTaskStatus(t, reloaded, "ct-answer", chatTaskDone)
	waitChatTaskPersistIdle(t, reloaded)
}

func TestChatTaskGuidanceDoesNotOfferStopAsAnEscape(t *testing.T) {
	h, _ := testChatTaskHandler(t)
	text := h.chatTaskDispatchGuidance(desktopUserID)
	if strings.Contains(text, "If you are unsure, call stop_all_work") {
		t.Fatalf("uncertainty still routes to the stop tool:\n%s", text)
	}
	if !strings.Contains(text, "Never call stop_all_work because you are unsure how to continue") {
		t.Fatalf("guidance lost the stop-tool boundary:\n%s", text)
	}
	var stopDescription string
	for _, def := range chatTaskForegroundHandoffDefinitions() {
		if extractToolName(def) != chatTaskToolStop {
			continue
		}
		if fn, ok := def["function"].(map[string]interface{}); ok {
			stopDescription, _ = fn["description"].(string)
		}
	}
	if !strings.Contains(stopDescription, "only when the person's own message asks") {
		t.Fatalf("tool description still invites a self-initiated stop: %q", stopDescription)
	}
	if strings.Contains(stopDescription, "Call this whenever the user wants") {
		t.Fatal("tool description still offers stop as a general escape")
	}
}

func TestChatTaskTitleCleansDispatcherBanner(t *testing.T) {
	cases := []struct {
		name   string
		prompt string
		want   string
	}{
		{
			name:   "chinese banner and step lead",
			prompt: `工作目录：C:\Users\ma139\Desktop\作业。任务两步： 1) 生成 Word 讲稿文档：把「演讲稿 完整版 SDG1 Brazil」`,
			want:   "1) 生成 Word 讲稿文档：把「演讲稿 完整版 SDG1 Brazil」",
		},
		{
			name:   "english banner and steps",
			prompt: `Working directory: C:\work. Task steps: export the deck`,
			want:   "export the deck",
		},
		{
			name:   "full-width space after the step colon",
			prompt: `工作目录：C:\Users\ma139\Desktop\作业。任务两步：　1) 生成 Word 讲稿文档`,
			want:   "1) 生成 Word 讲稿文档",
		},
		{
			name:   "banner only keeps the raw text",
			prompt: `工作目录：C:\a。`,
			want:   `工作目录：C:\a。`,
		},
		{
			name:   "plain title passes through",
			prompt: "总结部分",
			want:   "总结部分",
		},
		{
			name:   "empty falls back to the placeholder",
			prompt: "   ",
			want:   "This work",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := chatTaskTitle(tc.prompt); got != tc.want {
				t.Fatalf("chatTaskTitle(%q) = %q, want %q", tc.prompt, got, tc.want)
			}
		})
	}
	long := `工作目录：C:\Users\ma139\Desktop\作业。任务两步： ` + strings.Repeat("生成讲稿", 30)
	got := chatTaskTitle(long)
	if !strings.HasSuffix(got, "…") || utf8.RuneCountInString(got) > 73 {
		t.Fatalf("long cleaned title not truncated to 72 runes: %q", got)
	}
	if strings.Contains(got, "工作目录") {
		t.Fatalf("cleaned title still carries the banner: %q", got)
	}
}

func TestChatTaskTitleEqualsMatchesBannerAndCleanedForms(t *testing.T) {
	stored := "1) 生成 Word 讲稿文档：把「演讲稿 完整版 SDG1 Brazil」"
	banner := `工作目录：C:\Users\ma139\Desktop\作业。任务两步： ` + stored
	if !chatTaskTitleEquals(stored, banner) {
		t.Fatal("steer by the banner-prefixed request no longer matches the cleaned stored title")
	}
	if !chatTaskTitleEquals(banner, stored) {
		t.Fatal("steer matching is not symmetric for banner-prefixed titles")
	}
	if !chatTaskTitleEquals("总结部分", "总结部分") {
		t.Fatal("plain equal titles stopped matching")
	}
	if chatTaskTitleEquals("总结部分", "别的任务") {
		t.Fatal("unrelated titles match")
	}
}

func TestOpenTaskForSteerMatchesCleanedStoredTitle(t *testing.T) {
	r := &chatTaskRegistry{tasks: map[string]*chatTaskRecord{
		"ct-1": {ID: "ct-1", SessionKey: "desktop-user", Title: "1) 生成 Word 讲稿文档", Status: chatTaskRunning},
		"ct-2": {ID: "ct-2", SessionKey: "other-user", Title: "1) 生成 Word 讲稿文档", Status: chatTaskRunning},
		"ct-3": {ID: "ct-3", SessionKey: "desktop-user", Title: "1) 生成 Word 讲稿文档", Status: chatTaskDone},
	}}
	task, err := r.openTaskForSteer("desktop-user", "", `工作目录：C:\Users\ma139\Desktop\作业。任务两步： 1) 生成 Word 讲稿文档`)
	if err != nil {
		t.Fatalf("steer by banner title failed: %v", err)
	}
	if task.ID != "ct-1" {
		t.Fatalf("matched %q, want ct-1 (session-scoped, non-terminal)", task.ID)
	}
	if _, err := r.openTaskForSteer("desktop-user", "", "不存在的任务"); err == nil {
		t.Fatal("unmatched title should error")
	}
}
