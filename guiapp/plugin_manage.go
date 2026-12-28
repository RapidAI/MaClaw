package guiapp

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/plugin"
	"github.com/RapidAI/CodeClaw/corelib/plugin/sandbox"
)

// GoPluginInstallRequest is a person-chosen directory, git URL, or zip.
type GoPluginInstallRequest struct {
	Kind       string `json:"kind"`
	Source     string `json:"source"`
	Scope      string `json:"scope"`
	ProjectDir string `json:"project_dir"`
}

// GoPluginInstallResult is returned before a compile finishes.
// TrustRequired stops the caller. The page asks, then confirms.
type GoPluginInstallResult struct {
	Name          string   `json:"name"`
	Scope         string   `json:"scope"`
	Root          string   `json:"root"`
	SourceSHA256  string   `json:"source_sha256"`
	TrustRequired bool     `json:"trust_required"`
	Permissions   []string `json:"permissions"`
	Status        string   `json:"status"`
	Channel       string   `json:"channel,omitempty"`
	Error         string   `json:"error,omitempty"`
}

// GoPluginTestResult is the sandboxed plugintest verification outcome for Creator Mode.
type GoPluginTestResult struct {
	OK         bool                 `json:"ok"`
	Tools      []plugin.ToolInfo    `json:"tools,omitempty"`
	Commands   []plugin.CommandInfo `json:"commands,omitempty"`
	CallText   string               `json:"call_text,omitempty"`
	Transcript string               `json:"transcript,omitempty"`
	Error      string               `json:"error,omitempty"`
}

// GoPluginInfo is one row on the plugins page.
type GoPluginInfo struct {
	Name           string               `json:"name"`
	Version        string               `json:"version"`
	Description    string               `json:"description"`
	Scope          string               `json:"scope"`
	Root           string               `json:"root"`
	Status         string               `json:"status"`
	LastError      string               `json:"last_error,omitempty"`
	ToolCount      int                  `json:"tool_count"`
	Tools          []plugin.ToolInfo    `json:"tools,omitempty"`
	Commands       []plugin.CommandInfo `json:"commands,omitempty"`
	HasSettings    bool                 `json:"has_settings"`
	Module         string               `json:"module"`
	Entry          string               `json:"entry"`
	SDKAPI         string               `json:"sdk_api"`
	SourceSHA256   string               `json:"source_sha256"`
	PID            int                  `json:"pid"`
	CompileMS      int64                `json:"compile_ms"`
	Hooks          []string             `json:"hooks"`
	AdvancedGrants []string             `json:"advanced_grants"`
	Permissions    []string             `json:"permissions"`
	Channel        string               `json:"channel"`
	UIEnabled      bool                 `json:"ui_enabled"`
	UITitle        string               `json:"ui_title"`
	UIPort         int                  `json:"ui_port,omitempty"`
	Shadowed       bool                 `json:"shadowed"`
}

// GoPluginCatalogRow is a visible HubCenter row. PR7 fills this from the
// signed-in list. This page does not call the admin catalog.
type GoPluginCatalogRow struct {
	ID                   string   `json:"id"`
	Name                 string   `json:"name"`
	Pricing              string   `json:"pricing"`
	Price                int64    `json:"price"`
	Owned                bool     `json:"owned"`
	EnterpriseAuthorized bool     `json:"enterprise_authorized"`
	ApprovedPermissions  []string `json:"approved_permissions"`
}

// pluginHostConfigFn overrides the config read in tests.
var pluginHostConfigFn func(a *App) corelib.AppConfig

// goModuleInstallRoots resolves the user and project install directories.
// Tests point both at temp directories.
var goModuleInstallRoots = defaultGoModuleInstallRoots

// goModuleCompileHook replaces the background compile in tests.
var goModuleCompileHook func(root, scope string, force bool)

func defaultGoModuleInstallRoots(projectDir string) (string, string) {
	user := filepath.Join(corelib.MaclawBaseDir(), "plugins")
	project := ""
	if strings.TrimSpace(projectDir) != "" {
		project = filepath.Join(projectDir, ".maclaw", "plugins")
	}
	return user, project
}

// goModuleInstallCompiling reports a go_module whose state file still says
// compiling. A project plugin shadows the user row of the same name, so a
// shadowed user tree is not a launch and does not count. Trust display is
// ignored: ScanInstalled rewrites an untrusted row and would hide this status.
func goModuleInstallCompiling(userRoot, projectRoot string) bool {
	projectNames := map[string]struct{}{}
	if goModuleRootCompiling(projectRoot, nil, projectNames) {
		return true
	}
	return goModuleRootCompiling(userRoot, projectNames, nil)
}

func goModuleRootCompiling(root string, skip map[string]struct{}, record map[string]struct{}) bool {
	entries, err := os.ReadDir(root)
	if err != nil {
		return false
	}
	compiling := false
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := filepath.Join(root, entry.Name())
		man, err := plugin.ParseManifestFile(filepath.Join(dir, "plugin.yaml"))
		if err != nil || man == nil || man.Type != plugin.PluginTypeGoModule {
			continue
		}
		name := strings.TrimSpace(man.Name)
		if name == "" {
			continue
		}
		if record != nil {
			record[name] = struct{}{}
		}
		if skip != nil {
			if _, shadowed := skip[name]; shadowed {
				continue
			}
		}
		st, err := plugin.ReadModuleState(dir)
		if err != nil {
			continue
		}
		if st.Status == plugin.StatusCompiling {
			compiling = true
		}
	}
	return compiling
}

func pluginHostConfig(a *App) corelib.AppConfig {
	if pluginHostConfigFn != nil {
		return pluginHostConfigFn(a)
	}
	if a == nil {
		return corelib.AppConfig{}
	}
	if p := a.PeekConfig(); p != nil {
		return *p
	}
	return corelib.AppConfig{}
}

func (a *App) pluginTrust() *plugin.TrustStore {
	if a == nil || a.goModule == nil {
		return nil
	}
	return a.goModule.trust
}

func (a *App) pluginSupervisor() *plugin.GoModuleSupervisor {
	if a == nil || a.goModule == nil {
		return nil
	}
	return a.goModule.supervisor
}

// ListGoPlugins lists installed go_module trees.
func (a *App) ListGoPlugins(projectDir string) ([]GoPluginInfo, error) {
	userRoot, projectRoot := goModuleInstallRoots(projectDir)
	rows := plugin.ScanInstalled(userRoot, projectRoot, a.pluginTrust())
	out := make([]GoPluginInfo, 0, len(rows))
	sup := a.pluginSupervisor()
	for _, row := range rows {
		info := goPluginInfoFrom(row)
		if row.Shadowed {
			out = append(out, info)
			continue
		}
		if pid, tools, uiPort, ok := sup.LiveProcess(row.Name); ok {
			info.PID = pid
			info.ToolCount = tools
			info.Tools = sup.Tools(row.Name)
			info.Commands = sup.Commands(row.Name)
			info.Status = plugin.StatusRunning
			if info.UIEnabled && uiPort >= 1 && uiPort <= 65535 {
				info.UIPort = uiPort
			}
		} else if info.Status == plugin.StatusRunning {
			info.Status = plugin.StatusUnhealthy
		}
		out = append(out, info)
	}
	return out, nil
}

// GetGoPluginSettings returns the redacted schema-driven configuration form for one plugin.
func (a *App) GetGoPluginSettings(name, scope, projectDir string) (plugin.SettingsDescriptor, error) {
	root, err := a.goPluginRoot(name, scope, projectDir)
	if err != nil {
		return plugin.SettingsDescriptor{}, err
	}
	man, err := plugin.ParseManifestFile(filepath.Join(root, "plugin.yaml"))
	if err != nil {
		return plugin.SettingsDescriptor{}, err
	}
	return plugin.DescribeSettings(root, scope, man)
}

// SaveGoPluginSettings validates and persists runtime settings in SQLite without
// modifying plugin.yaml or source_sha256, then hot-pushes config_changed to a running sidecar.
func (a *App) SaveGoPluginSettings(name, scope, projectDir string, updates map[string]plugin.SettingUpdate, expectedRevision int64) (plugin.SettingsDescriptor, error) {
	root, err := a.goPluginRoot(name, scope, projectDir)
	if err != nil {
		return plugin.SettingsDescriptor{}, err
	}
	man, err := plugin.ParseManifestFile(filepath.Join(root, "plugin.yaml"))
	if err != nil {
		return plugin.SettingsDescriptor{}, err
	}
	_, effective, err := plugin.UpdatePluginSettings(root, man, updates, expectedRevision)
	if err != nil {
		return plugin.SettingsDescriptor{}, err
	}
	status := plugin.StatusDisabled
	if sup := a.pluginSupervisor(); sup != nil && sup.Running(man.Name) {
		if pushErr := sup.PushConfigChanged(context.Background(), man.Name, effective); pushErr != nil {
			log.Printf("[plugin] config_changed plugin=%s: %v", man.Name, pushErr)
		}
		status = plugin.StatusRunning
	} else if st, rerr := plugin.ReadModuleState(root); rerr == nil && st.Status != "" {
		status = st.Status
	}
	a.emitGoPluginState(man.Name, scope, status)
	return plugin.DescribeSettings(root, scope, man)
}

// TestGoPluginDir runs plugintest in an isolated temporary sandbox without installing
// or registering the plugin in the running MaClaw supervisor.
func (a *App) TestGoPluginDir(dir string) (GoPluginTestResult, error) {
	res, err := sandbox.Run(context.Background(), sandbox.Options{Dir: dir})
	out := GoPluginTestResult{
		OK:         err == nil && res.CallOK,
		Tools:      res.Tools,
		Commands:   res.Commands,
		CallText:   res.CallText,
		Transcript: res.Transcript,
	}
	if err != nil {
		out.Error = err.Error()
	}
	return out, nil
}

// GoPluginCatalogInstallRequest installs one catalog id into a scope.
type GoPluginCatalogInstallRequest struct {
	ID         string `json:"id"`
	Scope      string `json:"scope"`
	ProjectDir string `json:"project_dir"`
}

// ListGoPluginCatalog merges the enterprise hub and the signed-in HubCenter list.
// It does not download a zip and it does not call the admin catalog.
func (a *App) ListGoPluginCatalog() ([]GoPluginCatalogRow, error) {
	cfg := pluginHostConfig(a)
	return listGoPluginCatalogRows(cfg)
}

// InstallGoPlugin copies a local source and stops when the hash is untrusted.
// Enterprise policy runs first.
func (a *App) InstallGoPlugin(req GoPluginInstallRequest) (GoPluginInstallResult, error) {
	cfg := pluginHostConfig(a)
	if reason, blocked := cfg.CapabilityMarketPolicy.RejectNonEnterpriseInstall("local", cfg.RemoteHubURL); blocked {
		return GoPluginInstallResult{Error: reason}, nil
	}
	userRoot, projectRoot := goModuleInstallRoots(req.ProjectDir)
	prepared, err := plugin.PrepareLocalInstall(context.Background(), plugin.LocalInstallRequest{
		Kind:        req.Kind,
		Source:      req.Source,
		Scope:       req.Scope,
		ProjectDir:  req.ProjectDir,
		UserRoot:    userRoot,
		ProjectRoot: projectRoot,
		StopExisting: func(name, scope string) {
			if sup := a.pluginSupervisor(); sup != nil {
				sup.StopScoped(name, scope)
			}
		},
	}, a.pluginTrust())
	if err != nil {
		return GoPluginInstallResult{Error: err.Error()}, nil
	}
	result := GoPluginInstallResult{
		Name:          prepared.Name,
		Scope:         prepared.Scope,
		Root:          prepared.Root,
		SourceSHA256:  prepared.SourceSHA256,
		TrustRequired: prepared.TrustRequired,
		Permissions:   prepared.Permissions,
		Status:        prepared.Status,
	}
	if prepared.TrustRequired {
		a.emitGoPluginState(prepared.Name, prepared.Scope, prepared.Status)
		return result, nil
	}
	a.startGoModuleCompile(prepared.Root, prepared.Scope, true)
	return result, nil
}

// ConfirmGoPluginTrust grants the declared advanced names, then compiles.
func (a *App) ConfirmGoPluginTrust(name, scope, sourceSHA256, projectDir string) (GoPluginInstallResult, error) {
	root, err := a.goPluginRoot(name, scope, projectDir)
	if err != nil {
		return GoPluginInstallResult{Error: err.Error()}, nil
	}
	gotName, err := plugin.ConfirmLocalTrust(root, scope, sourceSHA256, a.pluginTrust())
	if err != nil {
		return GoPluginInstallResult{Error: err.Error()}, nil
	}
	a.startGoModuleCompile(root, scope, true)
	return GoPluginInstallResult{Name: gotName, Scope: scope, Root: root, SourceSHA256: sourceSHA256, Status: plugin.StatusCompiling}, nil
}

// EnableGoPlugin starts a trusted plugin. An untrusted hash does not compile.
func (a *App) EnableGoPlugin(name, scope, projectDir string) (GoPluginInstallResult, error) {
	return a.changeGoPluginEnabled(name, scope, projectDir, true)
}

// DisableGoPlugin stops the sidecar and leaves the directory in place.
func (a *App) DisableGoPlugin(name, scope, projectDir string) (GoPluginInstallResult, error) {
	return a.changeGoPluginEnabled(name, scope, projectDir, false)
}

func (a *App) changeGoPluginEnabled(name, scope, projectDir string, enabled bool) (GoPluginInstallResult, error) {
	root, err := a.goPluginRoot(name, scope, projectDir)
	if err != nil {
		return GoPluginInstallResult{Error: err.Error()}, nil
	}
	got, ready, err := plugin.SetEnabled(root, scope, enabled, a.pluginTrust())
	if err != nil {
		return GoPluginInstallResult{Error: err.Error()}, nil
	}
	if !enabled {
		if sup := a.pluginSupervisor(); sup != nil {
			sup.StopScoped(name, scope)
		}
		a.emitGoPluginState(got, scope, plugin.StatusDisabled)
		return GoPluginInstallResult{Name: got, Scope: scope, Root: root, Status: plugin.StatusDisabled}, nil
	}
	if !ready {
		a.emitGoPluginState(got, scope, plugin.StatusUntrusted)
		return GoPluginInstallResult{Name: got, Scope: scope, Root: root, Status: plugin.StatusUntrusted, TrustRequired: true}, nil
	}
	a.startGoModuleCompile(root, scope, false)
	return GoPluginInstallResult{Name: got, Scope: scope, Root: root, Status: plugin.StatusCompiling}, nil
}

// RebuildGoPlugin forces a compile of a trusted tree.
func (a *App) RebuildGoPlugin(name, scope, projectDir string) (GoPluginInstallResult, error) {
	root, err := a.goPluginRoot(name, scope, projectDir)
	if err != nil {
		return GoPluginInstallResult{Error: err.Error()}, nil
	}
	hash, hashErr := plugin.SourceSHA256(root)
	if hashErr != nil {
		return GoPluginInstallResult{Error: hashErr.Error()}, nil
	}
	if a.pluginTrust() == nil || !a.pluginTrust().GoModuleTrusted(scope, name, hash) {
		return GoPluginInstallResult{Name: name, Scope: scope, Root: root, Status: plugin.StatusUntrusted, TrustRequired: true, SourceSHA256: hash}, nil
	}
	a.startGoModuleCompile(root, scope, true)
	return GoPluginInstallResult{Name: name, Scope: scope, Root: root, Status: plugin.StatusCompiling, SourceSHA256: hash}, nil
}

// RemoveGoPlugin stops the sidecar, drops the trust record, and deletes the install root.
func (a *App) RemoveGoPlugin(name, scope, projectDir string) error {
	root, err := a.goPluginRoot(name, scope, projectDir)
	if err != nil {
		return err
	}
	if sup := a.pluginSupervisor(); sup != nil {
		sup.StopScoped(name, scope)
	}
	if err := plugin.RemoveInstall(root, scope, name, a.pluginTrust()); err != nil {
		return err
	}
	a.emitGoPluginState(name, scope, "removed")
	return nil
}

// TailGoPluginLog returns the install log tail.
func (a *App) TailGoPluginLog(name, scope, projectDir string) (string, error) {
	root, err := a.goPluginRoot(name, scope, projectDir)
	if err != nil {
		return "", err
	}
	return plugin.TailLog(root), nil
}

// OpenGoPluginDir reveals the install root. It does not open a plugin UI window.
func (a *App) OpenGoPluginDir(name, scope, projectDir string) error {
	root, err := a.goPluginRoot(name, scope, projectDir)
	if err != nil {
		return err
	}
	return a.ShowItemInFolder(root)
}

// OpenGoPluginUserDir reveals the user plugin directory. The root is only
// created by the first install, and Explorer's /select on a missing path
// opens a default location instead — so create the empty directory first.
func (a *App) OpenGoPluginUserDir() error {
	userRoot, _ := goModuleInstallRoots("")
	if err := os.MkdirAll(userRoot, 0o755); err != nil {
		return err
	}
	return a.ShowItemInFolder(userRoot)
}

func (a *App) goPluginRoot(name, scope, projectDir string) (string, error) {
	userRoot, projectRoot := goModuleInstallRoots(projectDir)
	base := userRoot
	if scope == string(plugin.ScopeProject) {
		base = projectRoot
	}
	if strings.TrimSpace(base) == "" || strings.TrimSpace(name) == "" {
		return "", errPlugin("plugin not found")
	}
	if err := plugin.ValidPluginDirName(name); err != nil {
		return "", errPlugin("plugin not found")
	}
	return filepath.Join(base, name), nil
}

// goModuleProjectPath is the configured current project, or the first
// project when none is marked current. It is never the process working
// directory, and it is the only project SyncInstalled may scan.
func goModuleProjectPath(cfg *corelib.AppConfig) string {
	if cfg == nil {
		return ""
	}
	for _, p := range cfg.Projects {
		if p.Id == cfg.CurrentProject && strings.TrimSpace(p.Path) != "" {
			return p.Path
		}
	}
	if len(cfg.Projects) > 0 {
		return cfg.Projects[0].Path
	}
	return ""
}

// syncInstalledGoModules starts enabled user plugins and the one current
// project. A missing supervisor does not scan.
func (a *App) syncInstalledGoModules(projectDir string) {
	if a == nil || a.pluginSupervisor() == nil {
		return
	}
	sup := a.pluginSupervisor()
	userRoot, projectRoot := goModuleInstallRoots(projectDir)
	go sup.SyncInstalled(context.Background(), userRoot, projectRoot)
}

func (a *App) startGoModuleCompile(root, scope string, force bool) {
	if goModuleCompileHook != nil {
		goModuleCompileHook(root, scope, force)
		a.emitGoPluginState(filepath.Base(root), scope, plugin.StatusCompiling)
		return
	}
	sup := a.pluginSupervisor()
	if sup == nil {
		return
	}
	go func() {
		var (
			res plugin.EnsureResult
			err error
		)
		if force {
			res, err = sup.Rebuild(context.Background(), root, scope)
		} else {
			res, err = sup.Ensure(context.Background(), root, scope)
		}
		status := res.Status
		if err != nil && status == "" {
			status = plugin.StatusBuildFailed
		}
		a.emitGoPluginState(filepath.Base(root), scope, status)
	}()
}

func (a *App) emitGoPluginState(name, scope, status string) {
	if a == nil {
		return
	}
	a.emitEvent("go-plugin-state", map[string]string{
		"name":   name,
		"scope":  scope,
		"status": status,
	})
}

func goPluginInfoFrom(row plugin.InstalledPlugin) GoPluginInfo {
	return GoPluginInfo{
		Name:           row.Name,
		Version:        row.Version,
		Description:    row.Description,
		Scope:          row.Scope,
		Root:           row.Root,
		Status:         row.Status,
		LastError:      row.LastError,
		ToolCount:      row.ToolCount,
		Module:         row.Module,
		Entry:          row.Entry,
		SDKAPI:         row.SDKAPI,
		SourceSHA256:   row.SourceSHA256,
		CompileMS:      row.CompileMS,
		Hooks:          row.Hooks,
		AdvancedGrants: row.AdvancedGrants,
		Permissions:    row.Permissions,
		Channel:        row.Channel,
		UIEnabled:      row.UIEnabled,
		UITitle:        row.UITitle,
		HasSettings:    row.HasSettings,
		Shadowed:       row.Shadowed,
	}
}

type pluginCallError string

func (e pluginCallError) Error() string { return string(e) }

func errPlugin(msg string) error { return pluginCallError(msg) }
