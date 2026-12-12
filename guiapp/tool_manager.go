package guiapp

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/remote"
)

var (
	claudeReleasesBase = "https://storage.googleapis.com/claude-code-dist-86c565f3-f756-42ad-8dfa-d59b1c096819/claude-code-releases"
	httpGet            = http.Get
)

type ToolStatus struct {
	Name      string `json:"name"`
	Installed bool   `json:"installed"`
	Version   string `json:"version"`
	Path      string `json:"path"`
}

type ToolManager struct {
	app *App
}

// toolStatusCache caches GetToolStatus results to avoid spawning child
// processes (e.g. "claude --version") on every call. The cache is
// invalidated by calling InvalidateToolStatusCache (after install/uninstall).
var (
	toolStatusCacheMu     sync.RWMutex
	toolStatusCacheMap    = make(map[string]toolStatusCacheEntry)
	toolStatusCacheTTL    = 10 * time.Minute // positive results (tool installed)
	toolStatusCacheNegTTL = 1 * time.Minute  // negative results (tool not found)
)

type toolStatusCacheEntry struct {
	status   ToolStatus
	cachedAt time.Time
}

// InvalidateToolStatusCache clears the cached tool status for the given tool,
// or all tools if name is empty. Call this after installing or uninstalling a tool.
func InvalidateToolStatusCache(name string) {
	toolStatusCacheMu.Lock()
	defer toolStatusCacheMu.Unlock()
	if name == "" {
		toolStatusCacheMap = make(map[string]toolStatusCacheEntry)
	} else {
		prefix := remote.NormalizeRemoteToolName(name) + "\x00"
		for key := range toolStatusCacheMap {
			if key == remote.NormalizeRemoteToolName(name) || strings.HasPrefix(key, prefix) {
				delete(toolStatusCacheMap, key)
			}
		}
	}
}

func NewToolManager(app *App) *ToolManager {
	return &ToolManager{app: app}
}

func privateToolsDirForApp(app *App) string {
	if app != nil {
		return filepath.Join(app.GetDataDir(), "tools")
	}
	return remote.ToolsDir()
}

func (tm *ToolManager) privateToolsDir() string {
	return privateToolsDirForApp(tm.app)
}

// GetToolInstallStatus reports whether a tool binary exists under the private
// tools directory without executing it. Prefer this for UI catalog / metadata
// paths so tab switches never spawn claude/codex processes.
//
// Version is intentionally left empty — callers that need a version must use
// GetToolStatus (or ToolVersionCache) so TTL / refresh semantics stay correct.
func (tm *ToolManager) GetToolInstallStatus(name string) ToolStatus {
	status := ToolStatus{Name: name}
	toolsDir := tm.privateToolsDir()
	if strings.TrimSpace(toolsDir) == "" {
		return status
	}
	path, found := remote.ResolveToolPathInDir(name, toolsDir)
	if !found {
		return status
	}
	status.Installed = true
	status.Path = path
	return status
}

func (tm *ToolManager) GetToolStatus(name string) ToolStatus {
	normalized := remote.NormalizeRemoteToolName(name)
	toolsDir := tm.privateToolsDir()
	if strings.TrimSpace(toolsDir) == "" {
		return ToolStatus{Name: name}
	}
	cacheKey := normalized + "\x00" + toolsDir

	// Check cache first — avoids spawning child processes on every UI tab switch.
	toolStatusCacheMu.RLock()
	if entry, ok := toolStatusCacheMap[cacheKey]; ok {
		ttl := toolStatusCacheTTL
		if !entry.status.Installed {
			ttl = toolStatusCacheNegTTL
		}
		if time.Since(entry.cachedAt) < ttl {
			toolStatusCacheMu.RUnlock()
			return entry.status
		}
	}
	toolStatusCacheMu.RUnlock()

	tm.app.log(fmt.Sprintf("GetToolStatus: Checking tool '%s'", name))

	// Path probe only first (no process). Version probe may spawn the tool.
	status := tm.GetToolInstallStatus(name)
	if !status.Installed {
		tm.app.log(fmt.Sprintf("GetToolStatus: Tool '%s' NOT found", name))
		toolStatusCacheMu.Lock()
		toolStatusCacheMap[cacheKey] = toolStatusCacheEntry{status: status, cachedAt: time.Now()}
		toolStatusCacheMu.Unlock()
		return status
	}

	tm.app.log(fmt.Sprintf("GetToolStatus: Tool '%s' found at: %s", name, status.Path))
	// Version probes exec "<tool> --version". External coding CLIs are not
	// launched, so a status check must not start them.
	if !isExternalCodingCLITool(name) {
		if version, err := tm.getToolVersion(name, status.Path); err == nil {
			status.Version = version
		}
	}

	toolStatusCacheMu.Lock()
	toolStatusCacheMap[cacheKey] = toolStatusCacheEntry{status: status, cachedAt: time.Now()}
	toolStatusCacheMu.Unlock()

	return status
}

func (tm *ToolManager) claudeVersionEndpoint(target string) string {
	return fmt.Sprintf("%s/%s", claudeReleasesBase, target)
}

func (tm *ToolManager) fetchRemoteVersion(url string) (string, error) {
	resp, err := httpGet(url)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("http %s", resp.Status)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	version := strings.TrimSpace(string(body))
	if version == "" || len(version) > 64 || strings.Contains(version, "<") {
		return "", fmt.Errorf("invalid version response: %q", version)
	}
	return version, nil
}

func (tm *ToolManager) fetchLatestClaudeVersion(target string) (string, error) {
	if target == "" {
		target = "latest"
	}
	version, err := tm.fetchRemoteVersion(tm.claudeVersionEndpoint(target))
	if err != nil {
		return "", fmt.Errorf("failed to get %s version: %w", target, err)
	}
	return version, nil
}

func (tm *ToolManager) GetLatestVersion(name string) (string, error) {
	switch remote.NormalizeRemoteToolName(name) {
	case "claude":
		return tm.fetchLatestClaudeVersion("latest")
	default:
		packageName := tm.GetPackageName(name)
		if packageName == "" {
			return "", fmt.Errorf("automatic update checks are not supported for tool %s", name)
		}
		npmPath := tm.getNpmPath()
		if npmPath == "" {
			return "", fmt.Errorf("npm not found")
		}
		return tm.app.getLatestNpmVersion(npmPath, packageName)
	}
}

func (tm *ToolManager) NeedsUpdate(name, currentVersion string) (bool, string, error) {
	latest, err := tm.GetLatestVersion(name)
	if err != nil {
		return false, "", err
	}
	if strings.TrimSpace(latest) == "" {
		return false, "", fmt.Errorf("empty latest version for tool %s", name)
	}
	if strings.TrimSpace(currentVersion) == "" {
		return true, latest, nil
	}
	return compareVersions(currentVersion, latest) < 0, latest, nil
}

func (tm *ToolManager) getToolVersion(name, path string) (string, error) {
	var cmd *exec.Cmd
	cmd = createVersionCmd(path)

	out, err := cmd.Output()
	if err != nil {
		return "", err
	}

	output := strings.TrimSpace(string(out))
	// Parse version based on tool output format
	if strings.Contains(name, "claude") {
		// Native format: "2.1.29 (Claude Code)"
		// NPM format: "claude-code/0.2.29 darwin-arm64 node-v22.12.0"
		if strings.Contains(output, "(Claude Code)") {
			// Native format
			parts := strings.Split(output, " ")
			if len(parts) > 0 {
				return parts[0], nil
			}
		} else {
			// NPM format
			parts := strings.Split(output, " ")
			if len(parts) > 0 {
				verParts := strings.Split(parts[0], "/")
				if len(verParts) == 2 {
					return verParts[1], nil
				}
			}
		}
	}

	return output, nil
}

func (tm *ToolManager) InstallTool(name string) error {
	return errExternalProgrammingToolsDisabled()
}

func (a *App) installToolOnDemandForOwner(ownerID, toolName string) error {
	toolName = strings.ToLower(strings.TrimSpace(toolName))
	if err := a.ensureWorkflowAllowsRemoteToolCallForOwner(ownerID, "bash", map[string]interface{}{"command": "install tool " + toolName, "tool": toolName}); err != nil {
		return err
	}
	return a.installToolOnDemandUnchecked(toolName)
}

func (a *App) installToolOnDemandUnchecked(toolName string) error {
	toolName = normalizeRemoteToolName(toolName)
	if !remoteToolAutoInstallSupported(toolName) {
		return fmt.Errorf("automatic installation is not supported for %s", toolName)
	}
	return errExternalProgrammingToolsDisabled()
}

func (tm *ToolManager) UpdateTool(name string) error {
	return errExternalProgrammingToolsDisabled()
}

func (tm *ToolManager) GetPackageName(name string) string {
	return remote.PackageName(name)
}

func (tm *ToolManager) getNpmPath() string {
	// 1. Check local node environment first
	toolsDir := tm.privateToolsDir()
	var localNpm string
	if runtime.GOOS == "windows" {
		localNpm = filepath.Join(toolsDir, "npm.cmd")
	} else {
		localNpm = filepath.Join(toolsDir, "bin", "npm")
	}

	if _, err := os.Stat(localNpm); err == nil {
		return localNpm
	}

	// 2. Fallback to system npm
	path, err := exec.LookPath("npm")
	if err == nil {
		return path
	}

	return ""
}

func (a *App) InstallTool(name string) error {
	if err := a.ensureWorkflowAllowsRemoteToolCall("bash", map[string]interface{}{"command": "install tool " + strings.TrimSpace(name), "tool": strings.TrimSpace(name)}); err != nil {
		return err
	}
	tm := NewToolManager(a)
	return tm.InstallTool(name)
}

func (a *App) UpdateTool(name string) error {
	if err := a.ensureWorkflowAllowsRemoteToolCall("bash", map[string]interface{}{"command": "update tool " + strings.TrimSpace(name), "tool": strings.TrimSpace(name)}); err != nil {
		return err
	}
	tm := NewToolManager(a)
	return tm.UpdateTool(name)
}

func (a *App) CheckToolsStatus() []ToolStatus {
	return nil
}
