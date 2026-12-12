package guiapp

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib"
)

var remotePTYCapabilityProbe = remotePTYCapability
var remotePTYInteractiveProbe = remotePTYInteractiveSmokeProbe
var remoteClaudeLaunchProbe = remoteClaudeLaunchSmokeProbe

type RemoteToolLaunchProbeResult struct {
	Tool        string `json:"tool"`
	Supported   bool   `json:"supported"`
	Ready       bool   `json:"ready"`
	Message     string `json:"message"`
	CommandPath string `json:"command_path"`
	ProjectPath string `json:"project_path"`
}

type RemoteToolReadiness struct {
	Tool            string   `json:"tool"`
	Ready           bool     `json:"ready"`
	RemoteEnabled   bool     `json:"remote_enabled"`
	ToolInstalled   bool     `json:"tool_installed"`
	ModelConfigured bool     `json:"model_configured"`
	ProjectPath     string   `json:"project_path"`
	ToolPath        string   `json:"tool_path"`
	CommandPath     string   `json:"command_path"`
	HubURL          string   `json:"hub_url"`
	PTYSupported    bool     `json:"pty_supported"`
	PTYMessage      string   `json:"pty_message"`
	SelectedModel   string   `json:"selected_model"`
	SelectedModelID string   `json:"selected_model_id"`
	Issues          []string `json:"issues"`
	Warnings        []string `json:"warnings"`
}

type RemotePTYProbeResult struct {
	Supported bool   `json:"supported"`
	Ready     bool   `json:"ready"`
	Message   string `json:"message"`
}

func (a *App) CheckRemoteToolReadiness(toolName, projectDir string, useProxy bool) RemoteToolReadiness {
	tool := normalizeRemoteToolName(toolName)
	toolLabel := remoteToolDisplayName(tool)
	readiness := RemoteToolReadiness{
		Tool:     tool,
		Issues:   []string{},
		Warnings: []string{},
	}
	if isExternalCodingCLITool(tool) {
		readiness.Issues = append(readiness.Issues, errExternalProgrammingToolsDisabled().Error())
		return readiness
	}
	if tool == "browser" {
		readiness.ToolInstalled = true
		readiness.ToolPath = "builtin"
		readiness.ModelConfigured = true
		readiness.Ready = true
		if cleaned := filepath.Clean(strings.TrimSpace(projectDir)); cleaned != "" && cleaned != "." {
			readiness.ProjectPath = cleaned
		}
		return readiness
	}

	_ = useProxy
	readiness.Issues = append(readiness.Issues, fmt.Sprintf("remote launch is not supported for tool: %s", toolLabel))
	return readiness
}

func (a *App) CheckRemoteClaudeReadiness(projectDir string, useProxy bool) RemoteToolReadiness {
	return a.CheckRemoteToolReadiness("claude", projectDir, useProxy)
}

func (a *App) findSelectedModel(cfg corelib.AppConfig, toolName string) *corelib.ModelConfig {
	toolCfg, err := remoteToolConfig(cfg, toolName)
	if err != nil {
		return nil
	}
	current := strings.TrimSpace(toolCfg.CurrentModel)
	if current == "" {
		return nil
	}
	for _, m := range toolCfg.Models {
		if strings.TrimSpace(m.ModelName) == current {
			model := m
			return &model
		}
	}
	return nil
}

func (a *App) CheckRemotePTYProbe() RemotePTYProbeResult {
	// Capability only. The interactive smoke used to start a console process
	// to prove ConPTY; that launch is disabled with the external CLIs, and
	// reporting it as a failure made a working console look broken.
	supported, message := remotePTYCapabilityProbe()
	return RemotePTYProbeResult{
		Supported: supported,
		Ready:     supported,
		Message:   message,
	}
}

func (a *App) CheckRemoteToolLaunchProbe(toolName, projectDir string, useProxy bool) RemoteToolLaunchProbeResult {
	tool := normalizeRemoteToolName(toolName)
	if tool == "browser" {
		return RemoteToolLaunchProbeResult{
			Tool:        tool,
			ProjectPath: strings.TrimSpace(projectDir),
			Ready:       true,
			Supported:   true,
			CommandPath: "builtin",
			Message:     "builtin browser agent",
		}
	}
	return RemoteToolLaunchProbeResult{
		Tool:        tool,
		ProjectPath: strings.TrimSpace(projectDir),
		Ready:       false,
		Supported:   false,
		Message:     errExternalProgrammingToolsDisabled().Error(),
	}
}

func (a *App) CheckRemoteClaudeLaunchProbe(projectDir string, useProxy bool) RemoteToolLaunchProbeResult {
	return a.CheckRemoteToolLaunchProbe("claude", projectDir, useProxy)
}
