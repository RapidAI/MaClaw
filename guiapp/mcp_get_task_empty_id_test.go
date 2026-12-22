package guiapp

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// A bare user line like「部署」leaves the model without any task id. A
// get_task call with an empty id must come back as task_id_empty steering
// the model to list_tasks, NOT as task_not_found: that code is for a real
// id that simply has no record, and answering a caller mistake with it is
// what produced the useless「任务不存在」exchange on screen.
func TestMCPGetTaskEmptyIDPointsToListTasks(t *testing.T) {
	app := &App{}
	for _, id := range []string{"", "   "} {
		_, err := app.mcpGetTask(context.Background(), id, "")
		if !mcpCodeIs(err, mcpCodeTaskIDEmpty) {
			t.Fatalf("id %q: code %v, want task_id_empty", id, err)
		}
		var coded *mcpCallError
		if !errors.As(err, &coded) || coded == nil {
			t.Fatalf("id %q: no coded error: %v", id, err)
		}
		if !strings.Contains(coded.Msg, "list_tasks") {
			t.Fatalf("id %q: message does not steer to list_tasks: %s", id, coded.Msg)
		}
	}

	// A non-empty id keeps the old semantics: unknown task is task_not_found.
	_, err := app.mcpGetTask(context.Background(), `D:\no\such\project`, "")
	if !mcpCodeIs(err, mcpCodeTaskNotFound) {
		t.Fatalf("non-empty missing id: code %v, want task_not_found", err)
	}
}

// The tool catalog must cross-reference the two tools so a model that has
// no task id reaches for list_tasks instead of an empty get_task.
func TestMCPGetTaskAndListTasksCrossRefer(t *testing.T) {
	var getTask, listTasks map[string]any
	for _, d := range mcpToolDefinitions() {
		name, _ := d["name"].(string)
		switch name {
		case "get_task":
			getTask = d
		case "list_tasks":
			listTasks = d
		}
	}
	if getTask == nil || listTasks == nil {
		t.Fatalf("catalog missing tools: get_task=%v list_tasks=%v", getTask != nil, listTasks != nil)
	}
	getDesc, _ := getTask["description"].(string)
	listDesc, _ := listTasks["description"].(string)
	if !strings.Contains(getDesc, "list_tasks") || !strings.Contains(getDesc, mcpCodeTaskIDEmpty) {
		t.Fatalf("get_task description lacks the empty-id -> list_tasks guidance")
	}
	if !strings.Contains(listDesc, "get_task") {
		t.Fatalf("list_tasks description lacks the get_task guidance")
	}
}
