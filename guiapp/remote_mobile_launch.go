package guiapp

import (
	"fmt"
	"github.com/RapidAI/CodeClaw/corelib"
	"os"
	"path/filepath"
	"strings"
)

type RemoteLaunchProject struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Path          string `json:"path"`
	UseProxy      bool   `json:"use_proxy"`
	YoloMode      bool   `json:"yolo_mode"`
	AdminMode     bool   `json:"admin_mode"`
	PythonProject bool   `json:"python_project"`
	PythonEnv     string `json:"python_env"`
	IsCurrent     bool   `json:"is_current"`
}

type RemoteStartSessionRequest struct {
	Tool               string             `json:"tool"`
	ProjectID          string             `json:"project_id,omitempty"`
	ProjectPath        string             `json:"project_path,omitempty"`
	Provider           string             `json:"provider,omitempty"`
	UseProxy           *bool              `json:"use_proxy,omitempty"`
	YoloMode           *bool              `json:"yolo_mode,omitempty"`
	AdminMode          *bool              `json:"admin_mode,omitempty"`
	PythonEnv          string             `json:"python_env,omitempty"`
	LaunchSource       RemoteLaunchSource `json:"launch_source,omitempty"`
	ResumeSessionID    string             `json:"resume_session_id,omitempty"`
	InjectResumePrompt bool               `json:"inject_resume_prompt,omitempty"`
}

func (a *App) ListRemoteLaunchProjects() ([]RemoteLaunchProject, error) {
	cfg, err := a.LoadConfig()
	if err != nil {
		return nil, err
	}

	projects := make([]RemoteLaunchProject, 0, len(cfg.Projects))
	for _, project := range cfg.Projects {
		projectPath := strings.TrimSpace(project.Path)
		if projectPath == "" {
			continue
		}
		projects = append(projects, RemoteLaunchProject{
			ID:            strings.TrimSpace(project.Id),
			Name:          strings.TrimSpace(project.Name),
			Path:          filepath.Clean(projectPath),
			UseProxy:      project.UseProxy,
			YoloMode:      project.YoloMode,
			AdminMode:     project.AdminMode,
			PythonProject: project.PythonProject,
			PythonEnv:     strings.TrimSpace(project.PythonEnv),
			IsCurrent:     project.Id == cfg.CurrentProject,
		})
	}

	return projects, nil
}

func (a *App) StartRemoteSessionForProject(req RemoteStartSessionRequest) (RemoteSessionView, error) {
	return RemoteSessionView{}, errExternalProgrammingToolsDisabled()
}

func remoteLaunchPolicyOwnerID(source RemoteLaunchSource) string {
	switch normalizeRemoteLaunchSource(source) {
	case RemoteLaunchSourceMobile:
		return "remote:mobile"
	case RemoteLaunchSourceHandoff:
		return "remote:handoff"
	case RemoteLaunchSourceAI:
		return "remote:ai"
	default:
		return ""
	}
}

func remoteLaunchPolicyOwnerIDForProject(source RemoteLaunchSource, projectPath string) string {
	// Desktop quick-start and handoff launches are project-scoped (the desktop
	// UI requires a selected project), so they are governed by the project's
	// workflow policy, not by a synthetic remote:* owner that never has one.
	switch normalizeRemoteLaunchSource(source) {
	case RemoteLaunchSourceDesktop, RemoteLaunchSourceHandoff:
		return projectSessionOwnerID(projectPath)
	}
	return remoteLaunchPolicyOwnerID(source)
}

func resolveRemoteProject(cfg corelib.AppConfig, projectID string, projectPath string) (corelib.ProjectConfig, error) {
	projectID = strings.TrimSpace(projectID)
	projectPath = strings.TrimSpace(projectPath)

	if projectID != "" {
		for _, project := range cfg.Projects {
			if strings.TrimSpace(project.Id) == projectID {
				project.Path = filepath.Clean(strings.TrimSpace(project.Path))
				return project, nil
			}
		}
	}

	if projectPath != "" {
		cleanTarget := filepath.Clean(projectPath)
		for _, project := range cfg.Projects {
			if filepath.Clean(strings.TrimSpace(project.Path)) == cleanTarget {
				project.Path = cleanTarget
				return project, nil
			}
		}
		// The provided path doesn't match any configured project. If it's a
		// valid directory (e.g. a skill directory under ~/.maclaw/data/skills/),
		// use it directly instead of falling back to the current project.
		if info, err := os.Stat(cleanTarget); err == nil && info.IsDir() {
			return corelib.ProjectConfig{
				Path: cleanTarget,
				Name: filepath.Base(cleanTarget),
			}, nil
		}
	}

	if cfg.CurrentProject != "" {
		for _, project := range cfg.Projects {
			if strings.TrimSpace(project.Id) == strings.TrimSpace(cfg.CurrentProject) {
				project.Path = filepath.Clean(strings.TrimSpace(project.Path))
				return project, nil
			}
		}
	}

	if len(cfg.Projects) > 0 && strings.TrimSpace(cfg.Projects[0].Path) != "" {
		project := cfg.Projects[0]
		project.Path = filepath.Clean(strings.TrimSpace(project.Path))
		return project, nil
	}

	return corelib.ProjectConfig{}, fmt.Errorf("no launchable project found")
}
