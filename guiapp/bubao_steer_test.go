package guiapp

import (
	"errors"
	"strings"
	"testing"
)

// 布宝插需求：任务在跑的时候，用户补一句新要求或改方向。
//
// 这条路的分界线只有一条：**当前轮不重启、run id 不变**。插需求与打断
// 重开是两件事 —— 后者会把这一轮已经做的东西扔掉。

// newBubaoSteerApp builds an app with one running task and a live handler.
func newBubaoSteerApp(t *testing.T, path string, runID string) (*App, *IMMessageHandler) {
	t.Helper()
	app := &App{}
	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: path,
		Name:        "游戏开发",
		Status:      mcpStatusRunning,
		RunID:       runID,
		RequestID:   "req-1",
	})
	handler := &IMMessageHandler{}
	app.imHandler = handler
	return app, handler
}

// 运行中的任务收下补充：不换 run、不换轮次，补充排进了那一轮的队列。
func TestBubaoSteerTaskQueuesIntoTheRunningRound(t *testing.T) {
	path := "C:/tasks/steer-queue"
	app, handler := newBubaoSteerApp(t, path, "run-1")

	result, err := app.BubaoSteerTask(path, "顺便把海报也做出来")
	if err != nil {
		t.Fatal(err)
	}
	if result["accepted"] != true {
		t.Fatalf("supplement was not queued: %+v", result)
	}
	if result["run_id"] != "run-1" {
		t.Fatalf("run id changed: %+v", result)
	}
	// 轮次没变、run 没换 —— 这是插需求与打断重开的分界线。
	view, ok := app.mcpViewFromRegistry(path)
	if !ok {
		t.Fatal("the task disappeared")
	}
	if view.RunID != "run-1" || view.Status != mcpStatusRunning {
		t.Fatalf("the running round was disturbed: %+v", view)
	}

	userID := desktopAIAssistantUserIDForProjectPath(path)
	raw, ok := handler.pendingInjection.Load(userID)
	if !ok {
		t.Fatal("the supplement never reached the loop queue")
	}
	text, _ := raw.(string)
	// 必须是引导包装：裸文本会被当 system 角色补充，语义退化成背景。
	if !isGuideLaunchReferenceInjection(text) {
		t.Fatalf("the queued supplement is not a guide launch: %q", text)
	}
	if !strings.Contains(stripInjectionPrefix(text), "顺便把海报也做出来") {
		t.Fatalf("the queued supplement lost the user's words: %q", text)
	}
}

// 补充落在下一次迭代：消费端把它当用户角色的话拼进当前对话，
// 而不是当成系统背景。
func TestBubaoSteerTaskLandsInTheNextIterationAsUserRole(t *testing.T) {
	path := "C:/tasks/steer-consume"
	app, handler := newBubaoSteerApp(t, path, "run-2")
	if _, err := app.BubaoSteerTask(path, "改成用 Rust 写"); err != nil {
		t.Fatal(err)
	}

	userID := desktopAIAssistantUserIDForProjectPath(path)
	conversation, injected, _ := handler.appendPendingSteerInjections(userID, []interface{}{}, 1)
	if injected == "" {
		t.Fatal("the supplement was not applied at the iteration boundary")
	}
	if len(conversation) == 0 {
		t.Fatal("the supplement did not reach the conversation")
	}
	entry, ok := conversation[0].(map[string]string)
	if !ok {
		t.Fatalf("unexpected conversation entry: %#v", conversation[0])
	}
	if entry["role"] != "user" {
		t.Fatalf("the supplement arrived as %q, want user", entry["role"])
	}
	if !strings.Contains(entry["content"], "改成用 Rust 写") {
		t.Fatalf("the user's words were lost: %q", entry["content"])
	}
	// 队列取空了：消费点读走的就是这一份。
	if _, ok := handler.pendingInjection.Load(userID); ok {
		t.Fatal("the queue still holds a consumed supplement")
	}
}

// 没在跑的任务不接补充：它要的是明确的话，让上层退回发命令。
func TestBubaoSteerTaskRefusesATaskThatIsNotRunning(t *testing.T) {
	app := &App{}
	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: "C:/tasks/steer-idle",
		Name:        "北京天气",
		Status:      mcpStatusCompleted,
		RunID:       "run-3",
	})
	app.imHandler = &IMMessageHandler{}

	_, err := app.BubaoSteerTask("C:/tasks/steer-idle", "再加一句")
	if err == nil {
		t.Fatal("a finished task must not accept a supplement")
	}
	if !errors.Is(err, errBubaoSteerNotRunning) {
		t.Fatalf("error = %v, want errBubaoSteerNotRunning", err)
	}
	if !strings.Contains(err.Error(), "没在跑") {
		t.Fatalf("the refusal must say why: %v", err)
	}
	// 没在跑 → 队列里不该留下任何东西。
	userID := desktopAIAssistantUserIDForProjectPath("C:/tasks/steer-idle")
	if _, ok := app.imHandler.pendingInjection.Load(userID); ok {
		t.Fatal("a refused supplement must not be queued")
	}
}

// 找不到的任务、空的补充：都要有明确的话，不能含糊过去。
func TestBubaoSteerTaskRejectsBadInput(t *testing.T) {
	app := &App{}
	app.imHandler = &IMMessageHandler{}
	if _, err := app.BubaoSteerTask("", "补充"); err == nil {
		t.Fatal("an empty path must be refused")
	}
	if _, err := app.BubaoSteerTask("C:/tasks/missing", "补充"); err == nil {
		t.Fatal("an unknown task must be refused")
	}
	app.mcpStoreRun(&mcpRunRecord{ProjectPath: "C:/tasks/empty", Status: mcpStatusRunning})
	if _, err := app.BubaoSteerTask("C:/tasks/empty", "   "); err == nil {
		t.Fatal("an empty supplement must be refused")
	}
}

// 补充没被消费时要明说：队列活过这一轮，用户必须知道它没算进这一轮。
func TestBubaoSteerPendingNoteReportsAnUnreadSupplement(t *testing.T) {
	path := "C:/tasks/steer-pending"
	app, handler := newBubaoSteerApp(t, path, "run-4")
	if _, err := app.BubaoSteerTask(path, "这一句还没生效"); err != nil {
		t.Fatal(err)
	}
	note, err := app.BubaoSteerPendingNote(path)
	if err != nil {
		t.Fatal(err)
	}
	if note == "" {
		t.Fatal("an unread supplement must be reported")
	}
	if !strings.Contains(note, "这一句还没生效") {
		t.Fatalf("the note lost the user's words: %q", note)
	}
	// 只看不取：报告本身不能把队列吃掉。
	userID := desktopAIAssistantUserIDForProjectPath(path)
	if _, ok := handler.pendingInjection.Load(userID); !ok {
		t.Fatal("the note consumed the queued supplement")
	}
}

// 没有待处理的补充时没有话要说 —— 不能凭空报一句。
func TestBubaoSteerPendingNoteIsSilentWhenNothingIsQueued(t *testing.T) {
	app, _ := newBubaoSteerApp(t, "C:/tasks/steer-quiet", "run-5")
	note, err := app.BubaoSteerPendingNote("C:/tasks/steer-quiet")
	if err != nil {
		t.Fatal(err)
	}
	if note != "" {
		t.Fatalf("note = %q, want empty", note)
	}
}
