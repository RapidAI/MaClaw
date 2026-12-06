package guiapp

import (
	"context"
	"strings"
)

// bubaoCreateTaskFn is the in-process create path. Tests replace it to
// record arguments without standing up a zero App, which panics inside
// mcpCreateTaskBody. The default calls mcpCreateTask directly.
var bubaoCreateTaskFn = func(a *App, args mcpCreateArgs) (mcpTaskView, error) {
	return a.mcpCreateTask(context.Background(), args)
}

func bubaoTaskMap(view mcpTaskView) map[string]any {
	return map[string]any{
		"project_path": view.ProjectPath,
		"status":       view.Status,
		"name":         view.Name,
		"task_id":      view.TaskID,
	}
}

// BubaoCreateTask creates a task through the same function the MCP host
// tool uses. It does not speak JSON-RPC, and it does not set dry-run.
func (a *App) BubaoCreateTask(name, prompt, mode, workingDir, location string) (map[string]any, error) {
	view, err := bubaoCreateTaskFn(a, mcpCreateArgs{
		Name:       strings.TrimSpace(name),
		Prompt:     prompt,
		Mode:       mode,
		WorkingDir: workingDir,
		Location:   location,
	})
	if err != nil {
		return nil, err
	}
	return bubaoTaskMap(view), nil
}

// BubaoStopTask stops a task through mcpStopTask.
func (a *App) BubaoStopTask(projectPath string) (map[string]any, error) {
	view, err := a.mcpStopTask(context.Background(), projectPath)
	if err != nil {
		return nil, err
	}
	return bubaoTaskMap(view), nil
}

// BubaoSendTaskCommand sends a command through mcpSendCommand. The wait
// flag stays false so the steward's reply is not held for the task.
func (a *App) BubaoSendTaskCommand(projectPath, command string) (map[string]any, error) {
	view, err := a.mcpSendCommand(context.Background(), projectPath, command, "", "", false)
	if err != nil {
		return nil, err
	}
	return bubaoTaskMap(view), nil
}

// SetBubaoPetWorking forces the on-screen pet to 布偶娘 while 布宝 is
// working, then restores the previous skin and visibility. It does not
// write PetSkin.
func (a *App) SetBubaoPetWorking(working bool) {
	if a == nil {
		return
	}
	cfg, err := a.LoadConfig()
	if err != nil {
		return
	}
	fa := a.existingFloatingAssistant()
	if fa == nil {
		return
	}
	fa.ApplyBubaoWorkingPet(cfg, working)
}
