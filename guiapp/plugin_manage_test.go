package guiapp

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/plugin"
)

// OpenGoPluginUserDir must not reveal a root that does not exist: Explorer's
// /select on a missing path opens a default location instead of the plugin
// tree. The empty directory is created first.
func TestOpenGoPluginUserDirCreatesMissingUserRoot(t *testing.T) {
	app, roots := newPluginPageTest(t)
	user := filepath.Join(roots.user, "sub", "plugins")
	prevRoots := goModuleInstallRoots
	goModuleInstallRoots = func(projectDir string) (string, string) {
		if projectDir == "" {
			return user, ""
		}
		return user, roots.project
	}
	t.Cleanup(func() { goModuleInstallRoots = prevRoots })
	if _, err := os.Stat(user); !os.IsNotExist(err) {
		t.Fatalf("user root should start missing, stat err=%v", err)
	}

	var revealed *exec.Cmd
	prevReveal := startShownItemCommand
	startShownItemCommand = func(cmd *exec.Cmd) error {
		revealed = cmd
		return nil
	}
	t.Cleanup(func() { startShownItemCommand = prevReveal })

	if err := app.OpenGoPluginUserDir(); err != nil {
		t.Fatalf("OpenGoPluginUserDir: %v", err)
	}
	if revealed == nil {
		t.Fatal("expected the reveal command to be captured")
	}
	if runtime.GOOS == "windows" {
		line := ""
		if revealed.SysProcAttr != nil {
			line = revealed.SysProcAttr.CmdLine
		}
		if !strings.Contains(line, user) {
			t.Fatalf("CmdLine %q does not reveal %q", line, user)
		}
	}
	info, err := os.Stat(user)
	if err != nil || !info.IsDir() {
		t.Fatalf("user root after open: stat=%v err=%v", info, err)
	}
}

func TestInstallGoPluginEnterprisePolicyBeforeCopy(t *testing.T) {
	app, roots := newPluginPageTest(t)
	src := writeHelloSource(t, "hello", "tool.deny")
	on := true
	pluginHostConfigFn = func(*App) corelib.AppConfig {
		return corelib.AppConfig{
			RemoteHubURL: "https://hub.example",
			CapabilityMarketPolicy: corelib.CapabilityMarketPolicy{
				EnterpriseOnlyInstall: &on,
			},
		}
	}
	var compiles int
	goModuleCompileHook = func(string, string, bool) { compiles++ }
	got, err := app.InstallGoPlugin(GoPluginInstallRequest{Kind: "dir", Source: src, Scope: "user"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Error != corelib.ErrEnterpriseOnlyInstall || compiles != 0 {
		t.Fatalf("result %+v compiles %d", got, compiles)
	}
	entries, _ := os.ReadDir(roots.user)
	if len(entries) != 0 {
		t.Fatal("enterprise block still copied")
	}
}

func TestInstallGoPluginTrustRequiredDoesNotCompile(t *testing.T) {
	app, _ := newPluginPageTest(t)
	src := writeHelloSource(t, "hello", "tool.deny")
	var compiles int
	goModuleCompileHook = func(string, string, bool) { compiles++ }
	got, err := app.InstallGoPlugin(GoPluginInstallRequest{Kind: "dir", Source: src, Scope: "user"})
	if err != nil {
		t.Fatal(err)
	}
	if !got.TrustRequired || got.Status != plugin.StatusUntrusted || compiles != 0 {
		t.Fatalf("result %+v compiles %d", got, compiles)
	}
	if len(got.Permissions) != 1 || got.Permissions[0] != "tool.deny" {
		t.Fatalf("permissions %+v", got.Permissions)
	}
	rows, err := app.ListGoPlugins("")
	if err != nil || len(rows) != 1 || rows[0].Status != plugin.StatusUntrusted {
		t.Fatalf("list %+v %v", rows, err)
	}
	confirmed, err := app.ConfirmGoPluginTrust(got.Name, got.Scope, got.SourceSHA256, "")
	if err != nil {
		t.Fatal(err)
	}
	if confirmed.Status != plugin.StatusCompiling || compiles != 1 {
		t.Fatalf("confirm %+v compiles %d", confirmed, compiles)
	}
	if !app.pluginTrust().GoModuleTrusted("user", "hello", got.SourceSHA256) {
		t.Fatal("confirm did not grant the hash")
	}
	grants := app.pluginTrust().AdvancedGrants("user", "hello", got.SourceSHA256)
	if len(grants) != 1 || grants[0] != "tool.deny" {
		t.Fatalf("grants %+v", grants)
	}
}

func TestListGoPluginUIPortOnlyWhileATrustedUIIsRunning(t *testing.T) {
	app, _ := newPluginPageTest(t)
	src := writeHelloSource(t, "hello", "")
	blob, err := os.ReadFile(filepath.Join(src, "plugin.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "plugin.yaml"), append(blob, []byte("ui:\n  enabled: true\n  title: Hello\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	plain := writeHelloSource(t, "plain", "")
	var compiles int
	goModuleCompileHook = func(string, string, bool) { compiles++ }
	installed, err := app.InstallGoPlugin(GoPluginInstallRequest{Kind: "dir", Source: src, Scope: "user"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.InstallGoPlugin(GoPluginInstallRequest{Kind: "dir", Source: plain, Scope: "user"}); err != nil {
		t.Fatal(err)
	}
	rows, err := app.ListGoPlugins("")
	if err != nil {
		t.Fatal(err)
	}
	hello := pluginRowByName(t, rows, "hello")
	if !hello.UIEnabled || hello.UITitle != "Hello" || hello.Status != plugin.StatusUntrusted || hello.UIPort != 0 {
		t.Fatalf("untrusted %+v", hello)
	}
	if _, err := app.ConfirmGoPluginTrust(installed.Name, installed.Scope, installed.SourceSHA256, ""); err != nil {
		t.Fatal(err)
	}
	app.pluginSupervisor().AttachSession("hello", nil, nil)
	app.pluginSupervisor().AttachSession("plain", nil, nil)
	app.pluginSupervisor().SetUIPort("hello", 43123)
	app.pluginSupervisor().SetUIPort("plain", 43124)
	app.pluginSupervisor().SetUIPort("hello", 0)
	app.pluginSupervisor().SetUIPort("hello", 43123)
	rows, err = app.ListGoPlugins("")
	if err != nil {
		t.Fatal(err)
	}
	hello = pluginRowByName(t, rows, "hello")
	plainRow := pluginRowByName(t, rows, "plain")
	if hello.Status != plugin.StatusRunning || hello.UIPort != 43123 || plainRow.UIPort != 0 || plainRow.UIEnabled {
		t.Fatalf("running hello %+v plain %+v", hello, plainRow)
	}
	app.pluginSupervisor().Stop("hello")
	rows, err = app.ListGoPlugins("")
	if err != nil {
		t.Fatal(err)
	}
	hello = pluginRowByName(t, rows, "hello")
	if hello.Status == plugin.StatusRunning || hello.UIPort != 0 {
		t.Fatalf("stopped %+v", hello)
	}
	if compiles != 1 {
		t.Fatalf("compiles %d", compiles)
	}
}

func pluginRowByName(t *testing.T, rows []GoPluginInfo, name string) GoPluginInfo {
	t.Helper()
	for _, row := range rows {
		if row.Name == name {
			return row
		}
	}
	t.Fatalf("missing %s in %+v", name, rows)
	return GoPluginInfo{}
}

func TestEnableUntrustedGoPluginDoesNotCompile(t *testing.T) {
	app, _ := newPluginPageTest(t)
	src := writeHelloSource(t, "hello", "")
	var compiles int
	goModuleCompileHook = func(string, string, bool) { compiles++ }
	if _, err := app.InstallGoPlugin(GoPluginInstallRequest{Kind: "dir", Source: src, Scope: "user"}); err != nil {
		t.Fatal(err)
	}
	got, err := app.EnableGoPlugin("hello", "user", "")
	if err != nil {
		t.Fatal(err)
	}
	if !got.TrustRequired || compiles != 0 {
		t.Fatalf("enable %+v compiles %d", got, compiles)
	}
}

type pluginPageRoots struct {
	user    string
	project string
}

func newPluginPageTest(t *testing.T) (*App, pluginPageRoots) {
	t.Helper()
	roots := pluginPageRoots{user: t.TempDir(), project: t.TempDir()}
	prevRoots := goModuleInstallRoots
	prevCfg := pluginHostConfigFn
	prevHook := goModuleCompileHook
	goModuleInstallRoots = func(projectDir string) (string, string) {
		if projectDir == "" {
			return roots.user, ""
		}
		return roots.user, roots.project
	}
	pluginHostConfigFn = func(*App) corelib.AppConfig { return corelib.AppConfig{} }
	goModuleCompileHook = nil
	trust := plugin.OpenTrustFile(filepath.Join(t.TempDir(), "trusted_plugins.json"))
	app := &App{goModule: &goModuleRuntime{
		trust:      trust,
		supervisor: plugin.NewGoModuleSupervisor(trust),
	}}
	t.Cleanup(func() {
		goModuleInstallRoots = prevRoots
		pluginHostConfigFn = prevCfg
		goModuleCompileHook = prevHook
	})
	return app, roots
}

func writeHelloSource(t *testing.T, name, permission string) string {
	t.Helper()
	dir := t.TempDir()
	body := "name: " + name + "\nmanifest_version: 1\ntype: go_module\n"
	if permission != "" {
		body += "permissions:\n  - " + permission + "\n"
	}
	body += "go_module:\n  module: example.com/hello\n  entry: .\n  go: \"1.22\"\n"
	if err := os.WriteFile(filepath.Join(dir, "plugin.yaml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}
