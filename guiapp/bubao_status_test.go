package guiapp

import (
	"context"
	"strings"
	"testing"
)

// 用户问「游戏开发得怎么样了」，布宝得拿任务自己的状态去回答。这条读法
// 就是那份事实：状态词是布宝自己的词，最后一段输出是任务自己的话。

func TestBubaoTaskStatusNilApp(t *testing.T) {
	if _, err := (*App)(nil).BubaoTaskStatus("D:/work/tasks/game"); err == nil {
		t.Fatal("nil app status read should fail")
	}
	if _, err := (&App{}).BubaoTaskStatus("   "); err == nil {
		t.Fatal("empty project path status read should fail")
	}
}

func TestBubaoTaskStatusReadsTheTaskState(t *testing.T) {
	original := bubaoGetTaskFn
	t.Cleanup(func() { bubaoGetTaskFn = original })
	bubaoGetTaskFn = func(a *App, ctx context.Context, projectPath string) (mcpTaskView, error) {
		return mcpTaskView{
			ProjectPath: projectPath,
			Name:        "游戏开发",
			Status:      mcpStatusRunning,
			Text:        "正在改编译错误",
			Round:       2,
			Location:    mcpLocationCloud,
		}, nil
	}
	view, err := (&App{}).BubaoTaskStatus("D:/work/tasks/game")
	if err != nil {
		t.Fatal(err)
	}
	if view.Status != "running" {
		t.Fatalf("status = %q, want running", view.Status)
	}
	if view.Text != "正在改编译错误" {
		t.Fatalf("text = %q", view.Text)
	}
	if view.Round != 2 {
		t.Fatalf("round = %d, want 2", view.Round)
	}
	if view.Location != mcpLocationCloud {
		t.Fatalf("location = %q, want %q", view.Location, mcpLocationCloud)
	}
}

func TestBubaoTaskStatusKeepsTheFailure(t *testing.T) {
	original := bubaoGetTaskFn
	t.Cleanup(func() { bubaoGetTaskFn = original })
	bubaoGetTaskFn = func(a *App, ctx context.Context, projectPath string) (mcpTaskView, error) {
		return mcpTaskView{}, context.DeadlineExceeded
	}
	view, err := (&App{}).BubaoTaskStatus("D:/work/tasks/game")
	if err == nil {
		t.Fatal("a failed read should surface the error")
	}
	// The caller keeps the sentence it already has: the path is still useful.
	if view.ProjectPath != "D:/work/tasks/game" {
		t.Fatalf("project path = %q", view.ProjectPath)
	}
}

func TestBubaoTaskStateWord(t *testing.T) {
	cases := map[string]string{
		mcpStatusRunning:           "running",
		mcpStatusCompleted:         "completed",
		mcpStatusFailed:            "failed",
		mcpStatusCancelled:         "cancelled",
		mcpStatusNeedsConfirmation: "waiting",
		mcpStatusIdle:              "idle",
		"Running":                  "running",
		"":                         "",
	}
	for status, want := range cases {
		if got := bubaoTaskStateWord(status); got != want {
			t.Fatalf("bubaoTaskStateWord(%q) = %q, want %q", status, got, want)
		}
	}
	if got := bubaoTaskStateWord("some_other_state"); !strings.Contains(got, "some_other_state") {
		t.Fatalf("unknown state = %q", got)
	}
}
