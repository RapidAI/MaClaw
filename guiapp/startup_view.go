package guiapp

import (
	"fmt"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib"
)

// StartupView picks the surface the app opens on (设置 → UI 设置 → 启动界面).
// The empty stored value keeps the default for configs written before the
// field existed; PatchConfigFields itself only accepts concrete ids.
const (
	StartupViewNewTask        = "new_task"
	StartupViewBubaoWorkbench = "bubao_workbench"
)

// NormalizeStartupView canonicalizes a startup-view id. Unknown or empty
// input returns "" — callers decide whether that means the default (reads)
// or is an error (PatchConfigFields).
func NormalizeStartupView(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case StartupViewNewTask:
		return StartupViewNewTask
	case StartupViewBubaoWorkbench:
		return StartupViewBubaoWorkbench
	default:
		return ""
	}
}

// StartupViewOrDefault resolves the stored choice; empty and unknown keep the
// default (the new-task creation page).
func StartupViewOrDefault(cfg corelib.AppConfig) string {
	if view := NormalizeStartupView(cfg.StartupView); view != "" {
		return view
	}
	return StartupViewNewTask
}

// GetStartupView reports the stored startup view. A failed load is an error:
// callers must not treat that failure as the stored default, or a choice
// already taken from a config payload flips back.
func (a *App) GetStartupView() (string, error) {
	cfg, err := a.LoadConfig()
	if err != nil {
		return "", err
	}
	return StartupViewOrDefault(cfg), nil
}

// SetStartupView persists the startup-view choice.
func (a *App) SetStartupView(view string) error {
	normalized := NormalizeStartupView(view)
	if normalized == "" {
		return fmt.Errorf("invalid startup_view %q: valid values are %s, %s", view, StartupViewNewTask, StartupViewBubaoWorkbench)
	}
	_, err := a.PatchConfigFields(map[string]interface{}{"startup_view": normalized})
	return err
}
