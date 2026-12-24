//go:build linux
// +build linux

package guiapp

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/pyenv"
	wails_runtime "github.com/RapidAI/CodeClaw/guiapp/wruntime"
)

func (a *App) platformStartup() {
}

// IsNativeRoundedCorners returns false on Linux — the window manager handles
// decorations; the CSS border-radius is harmless.
func (a *App) IsNativeRoundedCorners() bool {
	return false
}

// PlatformTransparencyFlags stays opaque because compositor support varies.
func (a *App) PlatformTransparencyFlags() (webviewTransparent, windowTranslucent bool) {
	return false, false
}

// GetFramelessTopInset returns 0 on Linux — no DWM offset issue.
func (a *App) GetFramelessTopInset() int {
	return 0
}

func (a *App) platformShutdown() {
	a.setPowerOptimizationEnabled(false)
}

func (a *App) setPowerOptimizationEnabled(enabled bool) {
	a.powerStateMutex.Lock()
	defer a.powerStateMutex.Unlock()

	if !enabled {
		if a.powerStateProcess != nil && a.powerStateProcess.Process != nil {
			_ = a.powerStateProcess.Process.Kill()
			_, _ = a.powerStateProcess.Process.Wait()
		}
		a.powerStateProcess = nil
		return
	}

	if a.powerStateProcess != nil && a.powerStateProcess.Process != nil && a.powerStateProcess.ProcessState == nil {
		return
	}

	if _, err := exec.LookPath("systemd-inhibit"); err != nil {
		a.log("systemd-inhibit not found; power optimization is unavailable on this Linux system")
		return
	}

	cmd := exec.Command(
		"systemd-inhibit",
		"--what=sleep",
		"--why=AICoder remote task active",
		"sh",
		"-c",
		"while kill -0 "+strconv.Itoa(os.Getpid())+" 2>/dev/null; do sleep 60; done",
	)
	if err := cmd.Start(); err != nil {
		a.log("Failed to start systemd-inhibit: " + err.Error())
		return
	}
	a.powerStateProcess = cmd
}

func (a *App) reconcilePlatformPowerState(powerOptimization, _ bool) {
	a.setPowerOptimizationEnabled(powerOptimization)
}

// platformInitConsole is a no-op on Linux (console is already available)
func (a *App) platformInitConsole() {
	// No-op on Linux
}

// RunEnvironmentCheckCLI runs environment check in command-line mode
func (a *App) RunEnvironmentCheckCLI() {
	fmt.Println("Init mode not fully implemented for Linux yet.")
	// TODO: Port logic from CheckEnvironment
}

// findInstalledLinuxNode locates an existing node binary in PATH or standard
// Linux locations without spawning subprocesses.
func (a *App) findInstalledLinuxNode() string {
	if p, err := exec.LookPath("node"); err == nil && p != "" {
		return p
	}
	localBinDir := filepath.Join(privateToolsDirForApp(a), "bin")
	for _, fullPath := range []string{
		filepath.Join(localBinDir, "node"),
		"/usr/local/bin/node",
		"/usr/bin/node",
	} {
		if fi, err := os.Stat(fullPath); err == nil && !fi.IsDir() {
			return fullPath
		}
	}
	return ""
}

// detectMissingCoreTools performs a zero-subprocess (<5ms) check for required
// core runtime dependencies (private Python/uv/venv and Node.js).
func (a *App) detectMissingCoreTools() string {
	if missing := missingPythonRuntimeComponentFast(); missing != "" {
		return missing
	}
	if a.findInstalledLinuxNode() == "" {
		return "Node.js"
	}
	return ""
}

// CheckEnvironment checks and installs required base environment components
// (Node.js and private Python/uv/venv) independently and in parallel, with
// persistent fingerprint caching on warm startups and automatic self-healing
// repair when any component is missing or corrupted.
func (a *App) CheckEnvironment(force bool) {
	noteEnvironmentCheckEntry()
	go func() {
		if a.IsInitMode {
			force = true
			a.log(a.tr("Init mode: Forcing environment check (ignoring configuration)."))
		}

		// If the active data directory doesn't exist, force environment check.
		ccDir := a.GetDataDir()
		if _, err := os.Stat(ccDir); os.IsNotExist(err) {
			force = true
			a.log(a.tr("Detected missing data directory. Forcing environment check..."))
		}

		shouldRun, release := a.beginEnvCheck(force)
		if !shouldRun {
			return
		}
		defer release()

		localNodeDir := privateToolsDirForApp(a)
		localBinDir := filepath.Join(localNodeDir, "bin")
		if envPath, changed := appendMissingPathEntries(os.Getenv("PATH"),
			localBinDir, "/usr/local/bin", "/usr/bin", "/bin", "/usr/sbin", "/sbin"); changed {
			_ = os.Setenv("PATH", envPath)
		}

		needNode := true
		needPython := true
		var prevCache *EnvCheckCache

		if force {
			a.log(a.tr("Forced environment check triggered (ignoring configuration)."))
		} else {
			config, err := a.LoadConfig()
			if err == nil && config.PauseEnvCheck && config.EnvCheckDone {
				eval := a.evaluateEnvCheckCache()
				prevCache = eval.Cache
				if eval.Valid {
					applyCachedProcessPaths(eval.Cache)
					if eval.Refreshed {
						a.log(a.tr("Environment cache refreshed (core tools verified)."))
					} else {
						a.log(a.tr("Skipping base environment check (cached core tools verified)."))
					}
					a.emitEvent("env-check-done")
					a.startBackgroundEnvHealthProbe(eval.Cache)
					return
				}
				needNode = eval.NeedNode
				needPython = eval.NeedPython
				a.log(a.tr("Environment repair needed (%s). Automatically repairing...", eval.Reason))
			} else {
				a.log(a.tr("First-time environment check: verifying and installing all required components..."))
			}
		}

		a.log(a.tr("Checking base environment..."))

		// Node.js and private Python/uv/venv are independent — run needed ones in parallel.
		var (
			nodePath  string
			nodeVer   string
			nodeReady bool
			pySt      pyenv.Status
			wg        sync.WaitGroup
		)

		if needNode {
			wg.Add(1)
			go func() {
				defer wg.Done()
				nodePath, nodeVer, nodeReady = a.ensureLinuxNodeJS(localNodeDir, localBinDir)
			}()
		} else {
			if prevCache != nil {
				if c, ok := prevCache.Components["node"]; ok && c.Path != "" {
					nodePath = c.Path
					nodeVer = c.Version
				}
			}
			if nodePath == "" {
				nodePath = a.findInstalledLinuxNode()
			}
			nodeReady = nodePath != ""
		}

		if needPython {
			wg.Add(1)
			go func() {
				defer wg.Done()
				pySt = a.ensurePythonRuntimeForEnvironmentCheck("Checking Python environment...")
			}()
		} else {
			pySt = pyenv.DetectFast()
			if prevCache != nil {
				pySt.Version = prevCache.Components["python"].Version
			}
		}
		wg.Wait()

		a.log(a.tr("OK Base environment check complete."))

		if nodeReady && nodePath != "" && pySt.Error == "" && pythonRuntimeReady(pySt) {
			if cache := buildEnvCheckCache(nodePath, nodeVer, "", pySt, false); cache != nil {
				_ = a.saveEnvCheckCache(cache)
			}
			a.markEnvCheckComplete()
		} else {
			a.invalidateEnvCheckCache()
			a.log(a.tr("Some components failed — environment check will retry on next startup."))
		}

		a.emitEvent("env-check-done")
	}()
}

func (a *App) ensureLinuxNodeJS(localNodeDir, localBinDir string) (nodePath, version string, ok bool) {
	a.log(a.tr("Checking Node.js..."))
	if p := a.findInstalledLinuxNode(); p != "" {
		if ver, err := verifyBinaryVersion(p, "--version"); err == nil {
			a.log(a.tr("Node.js found: %s (%s)", ver, p))
			return p, ver, true
		}
	}

	a.log(a.tr("Node.js not found. Attempting manual installation..."))
	if err := a.installNodeJSManually(localNodeDir); err != nil {
		a.log(a.tr("Manual installation failed: ") + err.Error())
		return "", "", false
	}
	a.updatePathForNode()
	localNodePath := filepath.Join(localBinDir, "node")
	ver, err := verifyBinaryVersion(localNodePath, "--version")
	if err != nil {
		a.log(a.tr("Node.js binary exists but failed to run: ") + err.Error())
		_ = os.Remove(localNodePath)
		return "", "", false
	}
	a.log(a.tr("Node.js installed: %s (%s)", ver, localNodePath))
	return localNodePath, ver, true
}

// InstallToolOnDemand installs a specific tool when user clicks on it
// Returns error if installation fails
func (a *App) InstallToolOnDemand(toolName string) error {
	_ = toolName
	return errExternalProgrammingToolsDisabled()
}

func (a *App) updatePathForNode() {
	localBinDir := filepath.Join(privateToolsDirForApp(a), "bin")
	if _, err := os.Stat(localBinDir); err != nil {
		return
	}

	currentPath := os.Getenv("PATH")
	parts := strings.Split(currentPath, string(os.PathListSeparator))
	for _, part := range parts {
		if part == localBinDir {
			return
		}
	}

	newPath := localBinDir + string(os.PathListSeparator) + currentPath
	os.Setenv("PATH", newPath)
	a.log(a.tr("Updated PATH: ") + newPath)
}

func (a *App) installNodeJSManually(targetDir string) error {
	arch := "x64"
	if runtime.GOARCH == "arm64" {
		arch = "arm64"
	}

	urls, fileName := nodeDownloadURLs("linux", arch, normalizeAppLanguageKind(a.CurrentLanguage).IsChinese())
	a.log(a.tr("Downloading Node.js %s for %s...", corelib.RequiredNodeVersion, arch))

	tempDir := a.GetTempDir()
	tarPath := filepath.Join(tempDir, fileName)
	if err := a.downloadFileWithRetry(tarPath, urls); err != nil {
		return err
	}
	defer os.Remove(tarPath)

	a.log(a.tr("Extracting Node.js..."))
	stageDir := targetDir + ".staging"
	_ = os.RemoveAll(stageDir)
	if err := os.MkdirAll(stageDir, 0755); err != nil {
		return fmt.Errorf("failed to create staging dir: %w", err)
	}
	defer os.RemoveAll(stageDir)

	cmd := exec.Command("tar", "-xzf", tarPath, "--strip-components=1", "-C", stageDir)
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("tar failed: %s\n%s", err, string(output))
	}

	if _, err := verifyBinaryVersion(filepath.Join(stageDir, "bin", "node"), "--version"); err != nil {
		return fmt.Errorf("extracted Node.js verification failed: %w", err)
	}

	// Preserve sibling tools stored under <dataDir>/tools by overlaying the
	// verified archive into targetDir instead of wiping targetDir. Remove any
	// stale or broken bin/node first so tar can write cleanly.
	if err := os.MkdirAll(targetDir, 0755); err != nil {
		return fmt.Errorf("failed to create target dir: %w", err)
	}
	_ = os.Remove(filepath.Join(targetDir, "bin", "node"))
	installCmd := exec.Command("tar", "-xzf", tarPath, "--strip-components=1", "-C", targetDir)
	if output, err := installCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("failed to install verified Node.js into %s: %s\n%s", targetDir, err, string(output))
	}
	return nil
}

func (a *App) restartApp() {
	if testing.Testing() {
		return
	}
	// Basic restart for linux
	executable, err := os.Executable()
	if err != nil {
		return
	}
	exec.Command(executable).Start()
	wails_runtime.Quit(a.ctx)
}

func (a *App) GetDownloadsFolder() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Downloads"), nil
}

func startSystemOpenWindows(string) error {
	return fmt.Errorf("windows-only")
}

func (a *App) platformLaunch(binaryName string, yoloMode bool, adminMode bool, pythonEnv string, projectDir string, env map[string]string, modelId string) error {
	return errExternalProgrammingToolsDisabled()
}

func contains(slice []string, item string) bool {
	for _, s := range slice {
		if s == item {
			return true
		}
	}
	return false
}

func createVersionCmd(path string) *exec.Cmd {
	return exec.Command(path, "--version")
}

func createHiddenCmd(name string, args ...string) *exec.Cmd {
	return exec.Command(name, args...)
}

func createNpmInstallCmd(npmPath string, args []string) *exec.Cmd {
	return exec.Command(npmPath, args...)
}

func (a *App) LaunchInstallerAndExit(installerPath string, targetVersion string) error {
	// Only launch the installer this process downloaded and verified.
	verifiedPath, err := a.authorizeInstallerLaunch(installerPath)
	if err != nil {
		a.log(fmt.Sprintf("[update-install] refusing silent install: %v", err))
		return err
	}

	// Linux has no single unattended install path (deb/rpm/AppImage each need
	// their own handling and usually root), so hand the package to the desktop
	// handler rather than guessing a silent command that could half-apply.
	cmd := exec.Command("xdg-open", verifiedPath)
	if err := cmd.Start(); err != nil {
		return err
	}
	// Only arm the notice once the handler actually started: a failed launch
	// installs nothing, so reporting it as an incomplete update would describe
	// a failure the user already saw.
	a.recordPendingUpdate(targetVersion, verifiedPath)
	wails_runtime.Quit(a.ctx)
	return nil
}

// installerExtensionAllowed restricts launches to real Linux package formats.
func installerExtensionAllowed(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".appimage", ".deb", ".rpm", ".run":
		return true
	default:
		return false
	}
}

// pathCaseInsensitive reports whether installer paths compare case-insensitively.
func pathCaseInsensitive() bool { return false }

func getWindowsVersionHidden() string {
	return ""
}

func (a *App) syncToSystemEnv(config corelib.AppConfig) {
}

// findSh locates a Unix shell. On Linux, /bin/sh is always available.
func (a *App) findSh() (string, error) {
	return "/bin/sh", nil
}

// framelessCornerRadiusForPlatform returns zero on Linux: the option is
// Windows-only and rounding is the compositor's job.
func framelessCornerRadiusForPlatform() int {
	return 0
}
