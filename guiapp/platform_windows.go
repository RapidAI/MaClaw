//go:build windows

package guiapp

import (
	"context"
	"errors"
	"fmt"
	"github.com/RapidAI/CodeClaw/corelib"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/RapidAI/CodeClaw/corelib/pyenv"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	esContinuous      = 0x80000000
	esSystemRequired  = 0x00000001
	esDisplayRequired = 0x00000002

	// _CREATE_NO_WINDOW hides the process being created. It does not
	// automatically apply to grandchildren that cmd/PowerShell start with
	// their own CreateProcess. A GUI host without a console still causes
	// those console tools to flash a new window unless the host attaches
	// a hidden console first (see ensureHiddenHostConsole).
	_CREATE_NO_WINDOW = 0x08000000
)

// compareVersions compares two semantic version strings
// Returns: -1 if v1 < v2, 0 if v1 == v2, 1 if v1 > v2
func (a *App) compareVersions(v1, v2 string) int {
	cleanVersion := func(v string) string {
		v = strings.TrimSpace(v)
		v = strings.TrimPrefix(v, "v")
		v = strings.TrimPrefix(v, "V")
		if idx := strings.Index(v, " "); idx > 0 {
			v = v[:idx]
		}
		return v
	}

	v1 = cleanVersion(v1)
	v2 = cleanVersion(v2)

	parts1 := strings.Split(v1, ".")
	parts2 := strings.Split(v2, ".")

	maxLen := len(parts1)
	if len(parts2) > maxLen {
		maxLen = len(parts2)
	}

	for i := 0; i < maxLen; i++ {
		var n1, n2 int
		if i < len(parts1) {
			numStr := parts1[i]
			for j, c := range numStr {
				if c < '0' || c > '9' {
					numStr = numStr[:j]
					break
				}
			}
			if numStr != "" {
				n1, _ = strconv.Atoi(numStr)
			}
		}
		if i < len(parts2) {
			numStr := parts2[i]
			for j, c := range numStr {
				if c < '0' || c > '9' {
					numStr = numStr[:j]
					break
				}
			}
			if numStr != "" {
				n2, _ = strconv.Atoi(numStr)
			}
		}
		if n1 < n2 {
			return -1
		}
		if n1 > n2 {
			return 1
		}
	}
	return 0
}

// isWindows11 reports whether the current OS is Windows 11 (build >= 22000).
// Windows 11 natively rounds frameless window corners via DWM, so we can
// let the OS handle rounding instead of faking it with CSS border-radius.
//
// The result is cached after the first call (OS version doesn't change at
// runtime).
var _isWin11 bool
var _isWin11Once sync.Once

func isWindows11() bool {
	_isWin11Once.Do(func() {
		ntdll := syscall.NewLazyDLL("ntdll.dll")
		rtlGetVersion := ntdll.NewProc("RtlGetNtVersionNumbers")
		if rtlGetVersion.Find() != nil {
			return
		}
		var major, minor, build uint32
		rtlGetVersion.Call(
			uintptr(unsafe.Pointer(&major)),
			uintptr(unsafe.Pointer(&minor)),
			uintptr(unsafe.Pointer(&build)),
		)
		// RtlGetNtVersionNumbers sets the high bit of the build number.
		build &= 0x0000FFFF
		_isWin11 = major >= 10 && build >= 22000
	})
	return _isWin11
}

// IsNativeRoundedCorners returns true when the OS provides native rounded
// corners for frameless windows (Windows 11+). The frontend reads this to
// remove custom window decorations when the OS owns the frame.
func (a *App) IsNativeRoundedCorners() bool {
	return isWindows11()
}

// PlatformTransparencyFlags returns the Wails WebView/window transparency
// options. An opaque shell is required for reliable Win10 frameless rendering.
func (a *App) PlatformTransparencyFlags() (webviewTransparent, windowTranslucent bool) {
	return false, false
}

// GetFramelessTopInset returns the number of pixels that DWM's invisible
// border may reserve at the top of a frameless window on Windows.
//
// On some Windows 10 builds (notably Enterprise/LTSC), and on recent Windows
// 11 builds with native rounded frameless windows, DWM can still reserve the
// non-client frame area at the top. That offsets the WebView content downward
// and crops the custom title bar. The frontend reserves the same CSS-pixel
// inset so the title bar stays within the usable client area.
//
// The live client origin is measured first. All Windows versions fall back to
// SM_CYFRAME + SM_CXPADDEDBORDER when WebView2's client origin cannot expose
// DWM's invisible frame (typically 7–8 px at 100 % DPI).
//
// The value is derived from the current window DPI. It must not be cached:
// moving a per-monitor-DPI-aware window between displays changes the physical
// non-client metrics while the frontend still needs a CSS-pixel inset.
func (a *App) GetFramelessTopInset() int {
	return framelessTopInsetForWindow(findMainWindowHWND())
}

var (
	framelessInsetUser32            = syscall.NewLazyDLL("user32.dll")
	procGetDpiForWindowInset        = framelessInsetUser32.NewProc("GetDpiForWindow")
	procGetSystemMetricsForDpiInset = framelessInsetUser32.NewProc("GetSystemMetricsForDpi")
	procGetSystemMetricsInset       = framelessInsetUser32.NewProc("GetSystemMetrics")
	procGetWindowRectInset          = framelessInsetUser32.NewProc("GetWindowRect")
	procClientToScreenInset         = framelessInsetUser32.NewProc("ClientToScreen")
)

const (
	smCYFrameInset        = 33 // SM_CYFRAME — sizing border height
	smCXPaddedBorderInset = 92 // SM_CXPADDEDBORDER — DWM padded border
	defaultWindowsDPI     = 96
)

type framelessInsetRect struct {
	Left, Top, Right, Bottom int32
}

type framelessInsetPoint struct {
	X, Y int32
}

func framelessTopInsetForWindow(hwnd uintptr) int {
	dpi := uint32(defaultWindowsDPI)
	if hwnd != 0 && procGetDpiForWindowInset.Find() == nil {
		if currentDPI, _, _ := procGetDpiForWindowInset.Call(hwnd); currentDPI != 0 {
			dpi = uint32(currentDPI)
		}
	}
	// The live client origin is more useful than system metrics and remains
	// available even on older Windows builds that lack GetSystemMetricsForDpi.
	clientInset := framelessClientTopInset(hwnd)
	if clientInset > 0 {
		return normalizeFramelessTopInset(clientInset, int(dpi))
	}

	var cyFrame, cxPadded uintptr
	if procGetSystemMetricsForDpiInset.Find() == nil {
		cyFrame, _, _ = procGetSystemMetricsForDpiInset.Call(uintptr(smCYFrameInset), uintptr(dpi))
		cxPadded, _, _ = procGetSystemMetricsForDpiInset.Call(uintptr(smCXPaddedBorderInset), uintptr(dpi))
	} else if procGetSystemMetricsInset.Find() == nil {
		// Windows 10 before 1607 has no per-DPI metrics API. The process metrics
		// are the most accurate fallback available on those builds.
		cyFrame, _, _ = procGetSystemMetricsInset.Call(uintptr(smCYFrameInset))
		cxPadded, _, _ = procGetSystemMetricsInset.Call(uintptr(smCXPaddedBorderInset))
	} else {
		return resolveFramelessTopInset(0, 0, int(dpi))
	}

	return resolveFramelessTopInset(clientInset, int(cyFrame)+int(cxPadded), int(dpi))
}

// resolveFramelessTopInset centralizes the platform policy so it can be
// regression-tested without a live HWND. A positive client origin is the
// authoritative source. Otherwise use the system metric: both Windows 10 and
// Windows 11 can report a zero client origin while DWM still offsets the
// WebView surface.
func resolveFramelessTopInset(clientInset int, metricInset int, dpi int) int {
	if clientInset > 0 {
		return normalizeFramelessTopInset(clientInset, dpi)
	}
	return normalizeFramelessTopInset(metricInset, dpi)
}

// framelessClientTopInset measures the actual non-client space above the
// WebView host rather than assuming the system frame metrics apply. It returns
// zero when the window cannot be measured or when its client area begins at
// the outer window edge.
func framelessClientTopInset(hwnd uintptr) int {
	if hwnd == 0 || procGetWindowRectInset.Find() != nil || procClientToScreenInset.Find() != nil {
		return 0
	}
	var window framelessInsetRect
	if ok, _, _ := procGetWindowRectInset.Call(hwnd, uintptr(unsafe.Pointer(&window))); ok == 0 {
		return 0
	}
	clientOrigin := framelessInsetPoint{}
	if ok, _, _ := procClientToScreenInset.Call(hwnd, uintptr(unsafe.Pointer(&clientOrigin))); ok == 0 {
		return 0
	}
	inset := int(clientOrigin.Y - window.Top)
	if inset < 0 || inset > 32 {
		return 0
	}
	return inset
}

// normalizeFramelessTopInset converts a physical non-client metric to CSS
// pixels. WebView2 applies the same DPI scale, so passing physical pixels to
// CSS would over-compensate at 125%/150% scaling.
func normalizeFramelessTopInset(physicalInset, dpi int) int {
	if physicalInset <= 0 {
		return 0
	}
	if dpi <= 0 {
		dpi = defaultWindowsDPI
	}
	inset := (physicalInset*defaultWindowsDPI + dpi/2) / dpi
	if inset < 0 || inset > 16 {
		return 0
	}
	return inset
}

func (a *App) platformStartup() {
	ensureHiddenHostConsole()
	// The toolchain walk stays out of this call. Main runs platformStartup
	// before the event loop, and the walk reads the Visual Studio registry
	// and Program Files. startup() starts it after the splash is up.
}

var hiddenHostConsoleOnce sync.Once

// ensureHiddenHostConsole gives a Windows GUI process a hidden console so
// console-subsystem grandchildren (git, cl, hello.exe, codegraph.cmd) inherit
// it instead of allocating a visible black window on every coding bash call.
// If the process already has a console (launched from a terminal or go test),
// leave that console alone.
func ensureHiddenHostConsole() {
	hiddenHostConsoleOnce.Do(func() {
		if hwnd := windowsConsoleWindow(); hwnd != 0 {
			return
		}
		kernel32 := syscall.NewLazyDLL("kernel32.dll")
		allocConsole := kernel32.NewProc("AllocConsole")
		ok, _, err := allocConsole.Call()
		if ok == 0 {
			log.Printf("[platform] AllocConsole failed: %v", err)
			return
		}
		hwnd := windowsConsoleWindow()
		if hwnd == 0 {
			return
		}
		user32 := syscall.NewLazyDLL("user32.dll")
		showWindow := user32.NewProc("ShowWindow")
		const swHide = 0
		showWindow.Call(hwnd, uintptr(swHide))
		log.Printf("[platform] attached a hidden host console so child tools do not flash a window")
	})
}

func windowsConsoleWindow() uintptr {
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	hwnd, _, _ := kernel32.NewProc("GetConsoleWindow").Call()
	return hwnd
}

func (a *App) platformShutdown() {
	a.powerStateMutex.Lock()
	defer a.powerStateMutex.Unlock()
	// The workstation Power Request is process-scoped and keeps the machine
	// awake independently of SetThreadExecutionState. Release it here as a
	// defensive cleanup even if shutdown exits before App.shutdown's earlier
	// workstation-mode cleanup point.
	a.releaseWorkstationPowerRequest()
	a.allowSystemSleep()
}

func (a *App) setPowerOptimizationEnabled(enabled bool) {
	a.powerStateMutex.Lock()
	defer a.powerStateMutex.Unlock()
	a.setPowerOptimizationEnabledLocked(enabled)
}

func (a *App) setPowerOptimizationEnabledLocked(enabled bool) {
	if enabled {
		a.preventSystemSleep()
		return
	}
	a.allowSystemSleep()
}

func (a *App) preventSystemSleep() {
	// ES_DISPLAY_REQUIRED keeps the display on, preventing DWM from suspending
	// desktop composition. Without it, screenshots return black after the
	// display auto-off timeout, even though the system stays awake.
	setPowerPolicyExecutionState(esContinuous | esSystemRequired | esDisplayRequired)
}

func (a *App) allowSystemSleep() {
	setPowerPolicyExecutionState(esContinuous)
}

var setPowerPolicyExecutionState = func(flags uintptr) {
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	setThreadExecutionState := kernel32.NewProc("SetThreadExecutionState")
	setThreadExecutionState.Call(uintptr(flags))
}

func (a *App) platformInitConsole() {
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	allocConsole := kernel32.NewProc("AllocConsole")
	allocConsole.Call()

	setConsoleTitle := kernel32.NewProc("SetConsoleTitleW")
	title, _ := syscall.UTF16PtrFromString("MaClaw - Environment Setup")
	setConsoleTitle.Call(uintptr(unsafe.Pointer(title)))
}

// RunEnvironmentCheckCLI runs environment check in command-line mode (synchronous, no GUI events)
// Installation order: Node.js - Git - VC++ Runtime - local Node.js - Python runtime
func (a *App) RunEnvironmentCheckCLI() {
	fmt.Println("\n========================================")
	fmt.Println("Environment Setup - Step by Step")
	fmt.Println("========================================")

	// ===== STEP 1: Node.js Installation =====
	fmt.Println("\n[1/5] Step 1: Node.js Installation")
	fmt.Println("--------------------------------------")

	nodeVersion := ""
	nodeCmd := exec.Command("node", "--version")
	nodeCmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: false}
	if out, err := nodeCmd.Output(); err == nil {
		nodeVersion = strings.TrimSpace(string(out))
		fmt.Printf("-Node.js is already installed: %s\n", nodeVersion)
	} else {
		fmt.Println("Node.js not found. Installing...")
		if err := a.installNodeJSCLI(); err != nil {
			fmt.Printf("-ERROR: Failed to install Node.js: %v\n", err)
			fmt.Println("\nEnvironment setup failed. Please install Node.js manually.")
			return
		}
		fmt.Println("Verifying Node.js installation...")
		a.updatePathForNode()
		time.Sleep(2 * time.Second)

		nodeCmd = exec.Command("node", "--version")
		nodeCmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: false}
		if out, err := nodeCmd.Output(); err == nil {
			nodeVersion = strings.TrimSpace(string(out))
			fmt.Printf("-Node.js installed and verified successfully: %s\n", nodeVersion)
		} else {
			fmt.Printf("-ERROR: Node.js installation verification failed: %v\n", err)
			return
		}
	}

	// Verify npm
	fmt.Println("Verifying npm availability...")
	a.updatePathForNode()

	var npmExec string
	var npmVersion string
	maxRetries := 10
	npmReady := false

	for i := 0; i < maxRetries; i++ {
		if i > 0 {
			fmt.Printf("  Retry %d/%d...\n", i+1, maxRetries)
			time.Sleep(2 * time.Second)
		}
		var err error
		npmExec, err = exec.LookPath("npm")
		if err != nil {
			npmExec, err = exec.LookPath("npm.cmd")
		}
		if err == nil && npmExec != "" {
			npmTestCmd := exec.Command(npmExec, "--version")
			npmTestCmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: false}
			if out, err := npmTestCmd.Output(); err == nil {
				npmVersion = strings.TrimSpace(string(out))
				fmt.Printf("-npm verified successfully: %s (version: %s)\n", npmExec, npmVersion)
				npmReady = true
				break
			}
		}
		a.updatePathForNode()
	}

	if !npmReady {
		fmt.Printf("-ERROR: npm not available after %d attempts\n", maxRetries)
		return
	}

	// ===== STEP 2: Git Installation =====
	fmt.Println("\n[2/5] Step 2: Git Installation")
	fmt.Println("--------------------------------------")

	gitInstalled := false
	gitVersion := ""

	if gitPath, err := exec.LookPath("git"); err == nil {
		gitCmd := exec.Command(gitPath, "--version")
		gitCmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: false}
		if out, err := gitCmd.Output(); err == nil {
			gitVersion = strings.TrimSpace(string(out))
			fmt.Printf("-Git is already installed: %s\n", gitVersion)
			gitInstalled = true
		}
	} else {
		if _, err := os.Stat(`C:\Program Files\Git\cmd\git.exe`); err == nil {
			a.updatePathForGit()
			fmt.Println("-Git found in standard location.")
			gitInstalled = true
		}
	}

	if !gitInstalled {
		fmt.Println("Git not found. Installing...")
		if err := a.installGitBashCLI(); err != nil {
			fmt.Printf("-ERROR: Failed to install Git: %v\n", err)
			fmt.Println("Git installation failed. Some features may not work.")
		} else {
			fmt.Println("Verifying Git installation...")
			a.updatePathForGit()
			time.Sleep(2 * time.Second)

			if gitPath, err := exec.LookPath("git"); err == nil {
				gitCmd := exec.Command(gitPath, "--version")
				gitCmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: false}
				if out, err := gitCmd.Output(); err == nil {
					gitVersion = strings.TrimSpace(string(out))
					fmt.Printf("-Git installed and verified successfully: %s\n", gitVersion)
					gitInstalled = true
				}
			}
			if !gitInstalled {
				fmt.Println("-WARNING: Git installation verification failed.")
			}
		}
	}

	// ===== STEP 3: Visual C++ Redistributable =====
	fmt.Println("\n[3/5] Step 3: Visual C++ Redistributable")
	fmt.Println("--------------------------------------")
	fmt.Println("Checking Visual C++ Redistributable...")

	arch := os.Getenv("PROCESSOR_ARCHITECTURE")
	fmt.Printf("System Architecture: %s\n", arch)

	isInstalled := a.isVCRedistInstalled()
	fmt.Printf("Registry Check Result: %v\n", isInstalled)

	if isInstalled {
		fmt.Println("-Visual C++ Redistributable is already installed")
	} else {
		fmt.Println("Visual C++ Redistributable not found. Installing...")
		if err := a.installVCRedist(); err != nil {
			fmt.Printf("-WARNING: Failed to install VC Redistributable: %v\n", err)
			fmt.Println("  Some features may not work properly without it.")
		} else {
			fmt.Println("-Visual C++ Redistributable installed successfully")
		}
	}

	// ===== STEP 4: Python Runtime Setup =====
	fmt.Println("\n[4/4] Step 4: Python Runtime Setup")
	fmt.Println("--------------------------------------")
	pySt := a.ensurePythonRuntimeForEnvironmentCheckCLI()

	// Base environment setup complete
	fmt.Println("\n========================================")
	fmt.Println("Base Environment Setup Complete")
	fmt.Println("========================================")
	fmt.Printf("Node.js: %s\n", nodeVersion)
	if gitInstalled {
		fmt.Printf("Git: %s\n", gitVersion)
	} else {
		fmt.Println("Git: Not installed (optional)")
	}
	if pythonRuntimeReady(pySt) {
		fmt.Printf("Python: %s\n", pySt.Version)
		fmt.Printf("uv: %s\n", pySt.UVPath)
		fmt.Printf("venv: %s\n", pySt.VenvPath)
	} else {
		fmt.Println("Python: Not ready")
	}

	if pythonRuntimeReady(pySt) {
		a.markEnvCheckComplete()
	} else {
		fmt.Println("\n-Base environment setup incomplete. It will retry on next startup.")
		return
	}

	fmt.Println("\n-Base environment setup completed!")
}

// findInstalledWindowsNode locates an existing node.exe in PATH or common
// Windows install directories without spawning any subprocess.
func (a *App) findInstalledWindowsNode() string {
	if p, err := exec.LookPath("node"); err == nil && p != "" {
		return p
	}
	candidates := append(windowsNodeCandidates(), filepath.Join(privateToolsDirForApp(a), "node.exe"))
	for _, p := range candidates {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p
		}
	}
	return ""
}

// findInstalledWindowsGit locates an existing git.exe in PATH or common
// Windows install directories without spawning any subprocess.
func findInstalledWindowsGit() string {
	if p, err := exec.LookPath("git"); err == nil && p != "" {
		return p
	}
	programFiles, programFilesX86 := windowsProgramFilesDirs()
	candidates := []string{
		filepath.Join(programFiles, "Git", "cmd", "git.exe"),
		filepath.Join(programFilesX86, "Git", "cmd", "git.exe"),
	}
	if local := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); local != "" {
		candidates = append(candidates, filepath.Join(local, "Programs", "Git", "cmd", "git.exe"))
	}
	candidates = append(candidates, windowsLocalInstallCandidates("git.exe")...)
	for _, p := range candidates {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p
		}
	}
	return ""
}

// prependDirToProcessPath ensures dir is present on the current process PATH.
func prependDirToProcessPath(dir string) bool {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return false
	}
	currentPath := os.Getenv("PATH")
	for _, part := range strings.Split(currentPath, string(os.PathListSeparator)) {
		if strings.EqualFold(strings.TrimSpace(part), dir) {
			return false
		}
	}
	if currentPath == "" {
		_ = os.Setenv("PATH", dir)
	} else {
		_ = os.Setenv("PATH", dir+string(os.PathListSeparator)+currentPath)
	}
	return true
}

// detectMissingCoreTools performs a zero-subprocess (<5ms) check for required
// core runtime dependencies (private Python/uv/venv and Node.js). When tools
// exist outside PATH, it also enriches the current process PATH so downstream
// callers can locate them immediately.
func (a *App) detectMissingCoreTools() string {
	if missing := missingPythonRuntimeComponentFast(); missing != "" {
		return missing
	}
	nodePath := a.findInstalledWindowsNode()
	if nodePath == "" {
		return "Node.js"
	}
	prependDirToProcessPath(filepath.Dir(nodePath))
	if gitPath := findInstalledWindowsGit(); gitPath != "" {
		prependDirToProcessPath(filepath.Dir(gitPath))
	}
	return ""
}

// CheckEnvironment checks and installs required base environment components
// (VC++ Runtime, Node.js, Git, and private Python/uv/venv).
//
// Lifecycle:
//   - First run (or force): runs the complete check & installation pass, verifies
//     executability, and persists file fingerprints to env_check_cache.json.
//   - Subsequent startups: validates env_check_cache.json in ~1ms (zero subprocesses),
//     emits env-check-done immediately, and runs a non-blocking background health
//     probe that auto-repairs if any binary was corrupted in-place.
//   - Missing or corrupted components: runs targeted self-healing repair only for
//     the affected component(s), then refreshes the cache.
func (a *App) CheckEnvironment(force bool) {
	noteEnvironmentCheckEntry()
	go func() {
		if a.IsInitMode {
			force = true
			a.log(a.tr("Init mode: Forcing environment check (ignoring configuration)."))
		}

		shouldRun, release := a.beginEnvCheck(force)
		if !shouldRun {
			return
		}
		defer release()

		needVC := true
		needNode := true
		needGit := true
		needPython := true
		isTargetedRepair := false
		var prevCache *EnvCheckCache

		if force {
			a.log(a.tr("Forced environment check triggered (ignoring configuration)."))
			a.log(a.tr("Checking base environment..."))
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
					log.Printf("[startup-trace] emitting env-check-done (cache skip path)")
					a.emitEvent("env-check-done")
					a.startBackgroundEnvHealthProbe(eval.Cache)
					return
				}
				// Cache missed or detected corruption: repair only affected domains
				// unless the cache file itself was missing/invalid.
				needNode = eval.NeedNode
				needPython = eval.NeedPython
				if !(eval.NeedNode && eval.NeedPython) {
					needVC = false
					needGit = false
					isTargetedRepair = true
				}
				a.log(a.tr("Environment repair needed (%s). Automatically repairing...", eval.Reason))
			} else {
				// First run (no config or env_check_done=false): always run full check.
				a.log(a.tr("First-time environment check: verifying and installing all required components..."))
			}
		}

		// Run the UAC-free private Python/uv/venv setup concurrently with the
		// sequential Windows UAC installers (VC++ -> Node.js -> Git) so UAC
		// prompts never overlap while total first-run setup time is cut sharply.
		var (
			pySt pyenv.Status
			pyWG sync.WaitGroup
		)
		if needPython {
			pyWG.Add(1)
			go func() {
				defer pyWG.Done()
				pySt = a.ensurePythonRuntimeForEnvironmentCheck("[4/4] Checking Python environment...")
			}()
		} else {
			pySt = pyenv.DetectFast()
		}

		allSuccess := true
		vcOK := true
		if !needVC && prevCache != nil {
			vcOK = prevCache.VCRedistOK
		}

		// ===== 1. Visual C++ Redistributable =====
		if needVC {
			a.log(a.tr("[1/4] Checking Visual C++ Redistributable..."))
			if !a.isVCRedistInstalledQuiet() {
				a.log(a.tr("Visual C++ Redistributable not found. Installing..."))
				if err := a.installVCRedist(); err != nil {
					a.log(a.tr("WARNING: Failed to install VC Redistributable: %v", err))
					vcOK = false
				} else {
					a.log(a.tr("Visual C++ Redistributable installed successfully."))
				}
			} else {
				a.log(a.tr("Visual C++ Redistributable is already installed."))
			}
		}

		// ===== 2. Node.js =====
		nodePath := ""
		nodeVer := ""
		if needNode {
			a.log(a.tr("[2/4] Checking Node.js..."))
			var nodeInstalled bool
			nodePath, nodeVer, nodeInstalled = a.ensureNodeJS()
			if nodeInstalled {
				a.updatePathForNode()
			} else {
				a.log(a.tr("WARNING: Node.js installation failed. Some features may not work."))
				allSuccess = false
			}
		} else {
			if prevCache != nil {
				if c, ok := prevCache.Components["node"]; ok && c.Path != "" {
					nodePath = c.Path
					nodeVer = c.Version
				}
			}
			if nodePath == "" {
				nodePath = a.findInstalledWindowsNode()
			}
			if nodePath != "" {
				prependDirToProcessPath(filepath.Dir(nodePath))
			} else {
				allSuccess = false
			}
		}

		// ===== 3. Git =====
		if needGit {
			a.log(a.tr("[3/4] Checking Git..."))
			a.ensureGit()
		}
		gitPath := findInstalledWindowsGit()
		if gitPath != "" {
			prependDirToProcessPath(filepath.Dir(gitPath))
		}

		// Wait for the concurrent Python setup to finish.
		pyWG.Wait()
		if pySt.Error != "" {
			allSuccess = false
		}

		if isTargetedRepair {
			a.log(a.tr("— Environment auto-repair complete."))
		} else {
			a.log(a.tr("— Base environment check complete."))
		}

		// Only persist cache & mark env check done if all critical components are verified ready.
		if allSuccess && pythonRuntimeReady(pySt) && nodePath != "" {
			if cache := buildEnvCheckCache(nodePath, nodeVer, gitPath, pySt, vcOK); cache != nil {
				_ = a.saveEnvCheckCache(cache)
			}
			a.markEnvCheckComplete()
		} else {
			a.invalidateEnvCheckCache()
			a.log(a.tr("Some components failed — environment check will retry on next startup."))
		}

		log.Printf("[startup-trace] emitting env-check-done (full-check path)")
		a.emitEvent("env-check-done")
	}()
}

// ensureNodeJS checks and installs Node.js, returning the verified binary path and version.
func (a *App) ensureNodeJS() (nodePath, version string, ok bool) {
	if p := a.findInstalledWindowsNode(); p != "" {
		prependDirToProcessPath(filepath.Dir(p))
		if ver, err := verifyBinaryVersion(p, "--version"); err == nil {
			a.log(a.tr("Node.js found: %s", ver))
			return p, ver, true
		}
	}

	a.log(a.tr("Node.js not found. Downloading and installing..."))
	if err := a.installNodeJS(); err != nil {
		a.log(a.tr("Failed to install Node.js: ") + err.Error())
		return "", "", false
	}
	a.updatePathForNode()
	if p := a.findInstalledWindowsNode(); p != "" {
		if ver, err := verifyBinaryVersion(p, "--version"); err == nil {
			a.log(a.tr("Node.js installed successfully (%s).", ver))
			return p, ver, true
		}
	}
	a.log(a.tr("Node.js installer finished, but node.exe could not be verified."))
	return "", "", false
}

// ensureGit checks and installs Git. Git failure is non-critical.
func (a *App) ensureGit() {
	if gitPath := findInstalledWindowsGit(); gitPath != "" {
		prependDirToProcessPath(filepath.Dir(gitPath))
		if ver, err := verifyBinaryVersion(gitPath, "--version"); err == nil {
			a.log(a.tr("Git found: %s", ver))
		} else {
			a.log(a.tr("Git found at: %s", gitPath))
		}
		return
	}

	a.log(a.tr("Git not found. Downloading and installing..."))
	if err := a.installGitBash(); err != nil {
		a.log(a.tr("WARNING: Failed to install Git: %v", err))
		return
	}
	a.log(a.tr("Git installed successfully."))
	a.updatePathForGit()
}

// InstallToolOnDemand installs a specific tool when user clicks on it
func (a *App) InstallToolOnDemand(toolName string) error {
	_ = toolName
	return errExternalProgrammingToolsDisabled()
}

func (a *App) installNodeJSCLI() error {
	arch := os.Getenv("PROCESSOR_ARCHITECTURE")
	nodeArch := "x64"
	if arch == "ARM64" || os.Getenv("PROCESSOR_ARCHITEW6432") == "ARM64" {
		nodeArch = "arm64"
	}

	nodeVersion := corelib.RequiredNodeVersion
	fileName := fmt.Sprintf("node-v%s-%s.msi", nodeVersion, nodeArch)
	downloadURL := fmt.Sprintf("https://nodejs.org/dist/v%s/%s", nodeVersion, fileName)
	fmt.Printf("  Downloading from: %s\n", downloadURL)

	client := &http.Client{Timeout: 10 * time.Second}
	headReq, _ := http.NewRequest("HEAD", downloadURL, nil)
	headReq.Header.Set("User-Agent", "Mozilla/5.0")
	headResp, err := client.Do(headReq)
	if err != nil || headResp.StatusCode != http.StatusOK {
		return fmt.Errorf("installer not accessible")
	}
	headResp.Body.Close()

	tempDir := a.GetTempDir()
	msiPath := filepath.Join(tempDir, fileName)

	fmt.Println("  Downloading Node.js installer...")
	if err := a.downloadFileCLI(msiPath, downloadURL); err != nil {
		return err
	}

	time.Sleep(500 * time.Millisecond)

	fmt.Println("  Installing Node.js (this may take a few minutes)...")
	fmt.Println("  You will be prompted for administrator permission. Please accept to continue.")

	err = shellExecuteFile("runas", "msiexec.exe",
		fmt.Sprintf("/i \"%s\" /qb ALLUSERS=1", msiPath), tempDir)
	if err != nil {
		if errors.Is(err, windows.ERROR_CANCELLED) {
			return fmt.Errorf("Node.js installation needs administrator approval; the elevation prompt was declined")
		}
		return fmt.Errorf("failed to launch installer with admin privileges: %v", err)
	}

	fmt.Println("  Waiting for installation to complete...")
	nodePath := `C:\Program Files\nodejs\node.exe`
	maxWaitTime := 5 * time.Minute
	checkInterval := 2 * time.Second
	elapsed := time.Duration(0)

	for elapsed < maxWaitTime {
		if _, err := os.Stat(nodePath); err == nil {
			fmt.Println("  Installation completed successfully.")
			fmt.Println("  Verifying npm availability...")
			npmReady := false
			npmWaitTime := 30 * time.Second
			npmCheckInterval := 1 * time.Second
			npmElapsed := time.Duration(0)

			for npmElapsed < npmWaitTime {
				npmCmd := exec.Command("npm", "--version")
				npmCmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: false}
				if err := npmCmd.Run(); err == nil {
					fmt.Println("  npm is ready.")
					npmReady = true
					break
				}
				time.Sleep(npmCheckInterval)
				npmElapsed += npmCheckInterval
			}

			if !npmReady {
				fmt.Println("  Warning: npm verification timed out, but continuing anyway...")
			}

			time.Sleep(2 * time.Second)
			go func() {
				time.Sleep(5 * time.Second)
				os.Remove(msiPath)
			}()
			return nil
		}
		time.Sleep(checkInterval)
		elapsed += checkInterval
	}

	fmt.Println("  Warning: Installation verification timed out.")
	os.Remove(msiPath)
	return nil
}

func (a *App) installGitBashCLI() error {
	gitVersion := "2.52.0"
	fullVersion := "v2.52.0.windows.1"
	fileName := fmt.Sprintf("Git-%s-64-bit.exe", gitVersion)

	downloadURL := fmt.Sprintf("https://github.com/git-for-windows/git/releases/download/%s/%s", fullVersion, fileName)
	fmt.Printf("  Downloading from: %s\n", downloadURL)

	tempDir := a.GetTempDir()
	exePath := filepath.Join(tempDir, fileName)

	if err := a.downloadFileCLI(exePath, downloadURL); err != nil {
		return err
	}

	time.Sleep(500 * time.Millisecond)

	fmt.Println("  Installing Git (this may take a few minutes)...")
	fmt.Println("  You will be prompted for administrator permission. Please accept to continue.")

	err := shellExecuteFile("runas", exePath,
		"/VERYSILENT /NORESTART /NOCANCEL /SP-", tempDir)
	if err != nil {
		if errors.Is(err, windows.ERROR_CANCELLED) {
			return fmt.Errorf("Git installation needs administrator approval; the elevation prompt was declined")
		}
		return fmt.Errorf("failed to launch installer with admin privileges: %v", err)
	}

	fmt.Println("  Waiting for installation to complete...")
	gitPath := `C:\Program Files\Git\cmd\git.exe`
	maxWaitTime := 5 * time.Minute
	checkInterval := 2 * time.Second
	elapsed := time.Duration(0)

	for elapsed < maxWaitTime {
		if _, err := os.Stat(gitPath); err == nil {
			fmt.Println("  Installation completed successfully.")
			time.Sleep(2 * time.Second)
			go func() {
				time.Sleep(5 * time.Second)
				os.Remove(exePath)
			}()
			return nil
		}
		time.Sleep(checkInterval)
		elapsed += checkInterval
	}

	fmt.Println("  Warning: Installation verification timed out.")
	os.Remove(exePath)
	return nil
}

func (a *App) downloadFileCLI(filepath string, url string) error {
	fmt.Printf("  Requesting URL: %s\n", url)

	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36")

	transport := &http.Transport{
		TLSHandshakeTimeout:   30 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		DisableKeepAlives:     true,
	}

	client := &http.Client{Transport: transport}

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("download failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.Request.URL.String() != url {
		fmt.Printf("  Redirected to: %s\n", resp.Request.URL.String())
	}

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download failed with status: %s", resp.Status)
	}

	size := resp.ContentLength
	out, err := os.Create(filepath)
	if err != nil {
		return err
	}
	defer out.Close()

	var downloaded int64
	buffer := make([]byte, 32768)
	lastReport := time.Now()

	for {
		n, err := resp.Body.Read(buffer)
		if n > 0 {
			out.Write(buffer[:n])
			downloaded += int64(n)
			if size > 0 && time.Since(lastReport) > 1*time.Second {
				percent := float64(downloaded) / float64(size) * 100
				fmt.Printf("  Progress: %.1f%% (%d/%d bytes)\n", percent, downloaded, size)
				lastReport = time.Now()
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}

	out.Sync()
	fmt.Println("  Download complete.")
	return nil
}

func (a *App) updatePathForNode() {
	home, _ := os.UserHomeDir()
	nodePath := `C:\Program Files\nodejs`
	npmPath := filepath.Join(os.Getenv("AppData"), "npm")
	localToolPath := privateToolsDirForApp(a)
	oldToolPath := filepath.Join(home, ".cceasy", "node") // legacy path, keep for cleanup

	currentPath := os.Getenv("PATH")
	if strings.Contains(strings.ToLower(currentPath), strings.ToLower(oldToolPath)) {
		parts := strings.Split(currentPath, string(os.PathListSeparator))
		var newParts []string
		for _, part := range parts {
			if !strings.EqualFold(part, oldToolPath) {
				newParts = append(newParts, part)
			}
		}
		currentPath = strings.Join(newParts, string(os.PathListSeparator))
	}

	newPath := currentPath

	if _, err := os.Stat(nodePath); err == nil {
		if !strings.Contains(strings.ToLower(currentPath), strings.ToLower(nodePath)) {
			newPath = nodePath + string(os.PathListSeparator) + newPath
		}
	}

	if _, err := os.Stat(npmPath); err == nil {
		if !strings.Contains(strings.ToLower(currentPath), strings.ToLower(npmPath)) {
			newPath = npmPath + string(os.PathListSeparator) + newPath
		}
	}

	if _, err := os.Stat(localToolPath); err == nil {
		if !strings.Contains(strings.ToLower(currentPath), strings.ToLower(localToolPath)) {
			newPath = localToolPath + string(os.PathListSeparator) + newPath
		}
	}

	if newPath != currentPath {
		os.Setenv("PATH", newPath)
		a.log(a.tr("Updated PATH environment variable: ") + newPath)
	}
}

func (a *App) installNodeJS() error {
	nodeArch := "x64"
	if isWindowsARM64() {
		nodeArch = "arm64"
	}

	urls, fileName := nodeDownloadURLs("windows", nodeArch, normalizeAppLanguageKind(a.CurrentLanguage).IsChinese())
	a.log(a.tr("Downloading Node.js %s for %s...", corelib.RequiredNodeVersion, nodeArch))

	tempDir := a.GetTempDir()
	msiPath := filepath.Join(tempDir, fileName)
	defer func() {
		go func() {
			time.Sleep(5 * time.Second)
			_ = os.Remove(msiPath)
		}()
	}()

	if err := a.downloadFileWithRetry(msiPath, urls); err != nil {
		return fmt.Errorf("error downloading Node.js installer: %w", err)
	}

	a.log(a.tr("Installing Node.js (this may take a moment, please grant administrator permission if prompted)..."))

	err := shellExecuteFile("runas", "msiexec.exe",
		fmt.Sprintf("/i \"%s\" /qb ALLUSERS=1", msiPath), tempDir)
	if err != nil {
		if errors.Is(err, windows.ERROR_CANCELLED) {
			return fmt.Errorf("Node.js installation needs administrator approval; the elevation prompt was declined")
		}
		return fmt.Errorf("failed to launch Node.js installer with admin privileges: %v. Please run the application as administrator.", err)
	}

	a.log(a.tr("Waiting for Node.js installation to complete..."))
	maxWaitTime := 5 * time.Minute
	checkInterval := 1500 * time.Millisecond
	deadline := time.Now().Add(maxWaitTime)

	for time.Now().Before(deadline) {
		if nodePath := a.findInstalledWindowsNode(); nodePath != "" {
			if ver, vErr := verifyBinaryVersion(nodePath, "--version"); vErr == nil {
				prependDirToProcessPath(filepath.Dir(nodePath))
				a.updatePathForNode()
				a.log(a.tr("Node.js installation completed successfully: %s", ver))
				return nil
			}
		}
		time.Sleep(checkInterval)
	}

	return fmt.Errorf("Node.js installation verification timed out after %v", maxWaitTime)
}

func (a *App) updatePathForGit() {
	gitPaths := []string{
		`C:\Program Files\Git\cmd`,
		`C:\Program Files\Git\bin`,
	}

	currentPath := os.Getenv("PATH")
	newPath := currentPath

	for _, path := range gitPaths {
		if _, err := os.Stat(path); err == nil {
			if !strings.Contains(strings.ToLower(currentPath), strings.ToLower(path)) {
				newPath = path + string(os.PathListSeparator) + newPath
			}
		}
	}

	if newPath != currentPath {
		os.Setenv("PATH", newPath)
		a.log(a.tr("Updated PATH environment variable for Git."))
	}
}

func (a *App) isVCRedistInstalled() bool {
	return a.isVCRedistInstalledVerbose(true)
}

func (a *App) isVCRedistInstalledQuiet() bool {
	return a.isVCRedistInstalledVerbose(false)
}

func (a *App) isVCRedistInstalledVerbose(verbose bool) bool {
	regPath := vcRedistRegistryPath()

	if verbose {
		a.log(fmt.Sprintf("VC Redist check: Checking registry path: HKLM\\%s", regPath))
	}

	if installed, err := isVCRedistInstalledViaRegistry(regPath); err == nil {
		if installed {
			if verbose {
				a.log("VC Redist check: Found installed via registry API")
			}
			return true
		}
		if verbose {
			a.log("VC Redist check: Registry API value not installed")
		}
		return false
	} else if errors.Is(err, registry.ErrNotExist) {
		if verbose {
			a.log("VC Redist check: Registry key not found")
		}
		return false
	} else {
		if verbose {
			a.log(fmt.Sprintf("VC Redist check: Registry API failed: %v", err))
		}
	}

	regExe := filepath.Join(windowsDir(), "System32", "reg.exe")
	if _, err := os.Stat(regExe); err != nil {
		regExe = "reg"
	}
	cmd := exec.Command(regExe, "query", fmt.Sprintf("HKLM\\%s", regPath), "/v", "Installed")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	output, err := cmd.Output()

	if err != nil {
		if verbose {
			a.log(fmt.Sprintf("VC Redist check: Registry key not found or error: %v", err))
		}
		return false
	}

	outputStr := string(output)
	if verbose {
		a.log(fmt.Sprintf("VC Redist check: Registry output: %s", outputStr))
	}

	if strings.Contains(outputStr, "0x1") {
		if verbose {
			a.log("VC Redist check: Found installed (0x1)")
		}
		return true
	}

	if verbose {
		a.log("VC Redist check: Not installed or value not 0x1")
	}
	return false
}

func vcRedistRegistryPath() string {
	if isWindowsARM64() {
		return `SOFTWARE\Microsoft\VisualStudio\14.0\VC\Runtimes\ARM64`
	}
	return `SOFTWARE\Microsoft\VisualStudio\14.0\VC\Runtimes\x64`
}

func isWindowsARM64() bool {
	return strings.EqualFold(os.Getenv("PROCESSOR_ARCHITECTURE"), "ARM64") ||
		strings.EqualFold(os.Getenv("PROCESSOR_ARCHITEW6432"), "ARM64")
}

func windowsDir() string {
	if dir := strings.TrimSpace(os.Getenv("SystemRoot")); dir != "" {
		return dir
	}
	if dir := strings.TrimSpace(os.Getenv("windir")); dir != "" {
		return dir
	}
	return `C:\Windows`
}

func isVCRedistInstalledViaRegistry(regPath string) (bool, error) {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, regPath, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return false, err
	}
	defer key.Close()

	installed, _, err := key.GetIntegerValue("Installed")
	if err != nil {
		return false, err
	}
	return installed == 1, nil
}

func vcRedistInstaller() (downloadURL, fileName string) {
	if isWindowsARM64() {
		return "https://aka.ms/vc14/vc_redist.arm64.exe", "vc_redist.arm64.exe"
	}
	return "https://aka.ms/vc14/vc_redist.x64.exe", "vc_redist.x64.exe"
}

func (a *App) installVCRedist() error {
	downloadURL, fileName := vcRedistInstaller()

	fmt.Printf("  -Downloading from: %s\n", downloadURL)
	a.log(a.tr("Downloading Visual C++ Redistributable..."))

	tempDir := a.GetTempDir()
	exePath := filepath.Join(tempDir, fileName)
	fmt.Printf("  -Download path: %s\n", exePath)

	if err := a.downloadFile(exePath, downloadURL); err != nil {
		errMsg := fmt.Sprintf("failed to download VC Redist: %v", err)
		fmt.Printf("  -%s\n", errMsg)
		return errors.New(errMsg)
	}

	fmt.Println("  -Download completed")
	time.Sleep(500 * time.Millisecond)

	if _, err := os.Stat(exePath); os.IsNotExist(err) {
		errMsg := "downloaded file not found"
		fmt.Printf("  -%s\n", errMsg)
		return errors.New(errMsg)
	}

	fmt.Println("  -Starting installation (requires admin privileges)...")
	a.log(a.tr("Installing Visual C++ Redistributable..."))

	err := shellExecuteFile("runas", exePath, "/install /quiet /norestart", tempDir)
	if err != nil {
		var errMsg string
		if errors.Is(err, windows.ERROR_CANCELLED) {
			errMsg = "VC Redistributable installation needs administrator approval; the elevation prompt was declined"
		} else {
			errMsg = fmt.Sprintf("failed to launch VC Redist installer with admin privileges: %v", err)
		}
		fmt.Printf("  -%s\n", errMsg)
		return errors.New(errMsg)
	}

	a.log(a.tr("Waiting for installation to complete..."))

	defer func() {
		go func() {
			time.Sleep(5 * time.Second)
			_ = os.Remove(exePath)
		}()
	}()

	maxWait := 90 * time.Second
	deadline := time.Now().Add(maxWait)
	for time.Now().Before(deadline) {
		time.Sleep(1500 * time.Millisecond)
		if a.isVCRedistInstalledQuiet() {
			a.log(a.tr("-Visual C++ Redistributable installed and verified successfully."))
			return nil
		}
	}

	return fmt.Errorf("VC Redistributable installation verification timed out after %v", maxWait)
}

func (a *App) installGitBash() error {
	gitVersion := "2.52.0"
	fullVersion := "v2.52.0.windows.1"
	fileName := fmt.Sprintf("Git-%s-64-bit.exe", gitVersion)

	// Build prioritized URL list based on user region
	githubURL := fmt.Sprintf("https://github.com/git-for-windows/git/releases/download/%s/%s", fullVersion, fileName)
	npmmirrorURL := fmt.Sprintf("https://npmmirror.com/mirrors/git-for-windows/%s/%s", fullVersion, fileName)

	var urls []string
	if normalizeAppLanguageKind(a.CurrentLanguage).IsChinese() {
		urls = []string{npmmirrorURL, githubURL}
	} else {
		urls = []string{githubURL, npmmirrorURL}
	}

	a.log(a.tr("Downloading Git %s...", gitVersion))

	tempDir := a.GetTempDir()
	exePath := filepath.Join(tempDir, fileName)

	if err := a.downloadFileWithRetry(exePath, urls); err != nil {
		return fmt.Errorf("error downloading Git installer: %w", err)
	}

	time.Sleep(500 * time.Millisecond)

	a.log(a.tr("Installing Git (this may take a moment, please grant administrator permission if prompted)..."))

	err := shellExecuteFile("runas", exePath,
		`/VERYSILENT /NORESTART /NOCANCEL /SP- /CLOSEAPPLICATIONS /RESTARTAPPLICATIONS /DIR="C:\Program Files\Git"`,
		tempDir)
	if err != nil {
		var errMsg string
		switch {
		case errors.Is(err, windows.ERROR_CANCELLED):
			errMsg = "Installation was cancelled at the administrator prompt."
		case errors.Is(err, windows.ERROR_ACCESS_DENIED):
			errMsg = "Access denied. Please ensure you have administrator privileges."
		case errors.Is(err, windows.ERROR_NOT_ENOUGH_MEMORY):
			errMsg = "Insufficient memory to complete the operation."
		default:
			errMsg = fmt.Sprintf("%v. Please try installing Git manually from https://git-scm.com/", err)
		}
		return fmt.Errorf("failed to launch Git installer: %s", errMsg)
	}

	a.log(a.tr("Waiting for Git installation to complete..."))
	defer func() {
		go func() {
			time.Sleep(5 * time.Second)
			_ = os.Remove(exePath)
		}()
	}()

	maxWaitTime := 5 * time.Minute
	checkInterval := 1500 * time.Millisecond
	deadline := time.Now().Add(maxWaitTime)

	for time.Now().Before(deadline) {
		if gitPath := findInstalledWindowsGit(); gitPath != "" {
			if ver, vErr := verifyBinaryVersion(gitPath, "--version"); vErr == nil {
				prependDirToProcessPath(filepath.Dir(gitPath))
				a.log(a.tr("Git installation completed successfully: %s", ver))
				return nil
			}
		}
		time.Sleep(checkInterval)
	}

	return fmt.Errorf("Git installation verification timed out after %v", maxWaitTime)
}

func (a *App) restartApp() {
	if testing.Testing() {
		return
	}
	executable, err := os.Executable()
	if err != nil {
		a.log("Failed to get executable path: " + err.Error())
		return
	}

	cmdLine := fmt.Sprintf(`cmd /c start "" "%s"`, executable)
	cmd := exec.Command(resolveCmdExe())
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CmdLine:    cmdLine,
		HideWindow: true,
	}
	if err := cmd.Start(); err != nil {
		a.log("Failed to restart: " + err.Error())
	} else {
		requestAppQuit(a.ctx)
	}
}

func (a *App) GetDownloadsFolder() (string, error) {
	if home := os.Getenv("USERPROFILE"); home != "" {
		downloads := filepath.Join(home, "Downloads")
		if _, err := os.Stat(downloads); err == nil {
			return downloads, nil
		}
	}

	shell32 := syscall.NewLazyDLL("shell32.dll")
	shGetKnownFolderPath := shell32.NewProc("SHGetKnownFolderPath")

	folderID := syscall.GUID{
		Data1: 0x374DE290,
		Data2: 0x123F,
		Data3: 0x4565,
		Data4: [8]byte{0x91, 0x64, 0x39, 0xC4, 0x92, 0x5E, 0x46, 0x7B},
	}

	var path *uint16
	res, _, _ := shGetKnownFolderPath.Call(
		uintptr(unsafe.Pointer(&folderID)),
		0,
		0,
		uintptr(unsafe.Pointer(&path)),
	)

	if res == 0 {
		defer syscall.NewLazyDLL("ole32.dll").NewProc("CoTaskMemFree").Call(uintptr(unsafe.Pointer(path)))
		return syscall.UTF16ToString((*[1 << 16]uint16)(unsafe.Pointer(path))[:]), nil
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Downloads"), nil
}

// startSystemOpenWindows opens a filesystem path with the associated app.
// ShellExecuteW is used instead of rundll32 FileProtocolHandler so Unicode
// names (e.g. 人工智能数学入门教程.pdf) actually launch.
func startSystemOpenWindows(path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return fmt.Errorf("empty path")
	}
	file, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	verb, err := syscall.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	shell32 := syscall.NewLazyDLL("shell32.dll")
	shellExecute := shell32.NewProc("ShellExecuteW")
	ret, _, callErr := shellExecute.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(file)),
		0,
		0,
		uintptr(syscall.SW_SHOW),
	)
	if ret <= 32 {
		if callErr != nil && callErr != syscall.Errno(0) {
			return fmt.Errorf("ShellExecuteW: %w (code %d)", callErr, ret)
		}
		return fmt.Errorf("ShellExecuteW failed: code %d", ret)
	}
	return nil
}

func (a *App) findSh() (string, error) {
	if path, err := resolveUnixShell(); err == nil {
		return path, nil
	}
	return "", fmt.Errorf(
		"找不到 Unix 兼容的 shell（如 Git Bash）\n" +
			"Suggestion: 安装 Git for Windows: https://git-scm.com/download/win\n" +
			"或运行: winget install Git.Git")
}

// resolveUnixShell returns a Git, MSYS, Cygwin, or Scoop shell.
// The WSL launcher in System32 and WindowsApps is not that shell.
func resolveUnixShell() (string, error) {
	userProfile := os.Getenv("USERPROFILE")
	candidates := []string{
		`C:\Program Files\Git\bin\sh.exe`,
		`C:\Program Files\Git\usr\bin\sh.exe`,
		`C:\Program Files\Git\bin\bash.exe`,
		`C:\Program Files\Git\usr\bin\bash.exe`,
		`C:\Program Files (x86)\Git\bin\sh.exe`,
		`C:\Program Files (x86)\Git\usr\bin\sh.exe`,
		`C:\Program Files (x86)\Git\bin\bash.exe`,
		`C:\Program Files (x86)\Git\usr\bin\bash.exe`,
		`C:\msys64\usr\bin\bash.exe`,
		`C:\cygwin64\bin\bash.exe`,
	}
	// Scoop 安装路径
	if userProfile != "" {
		candidates = append(candidates,
			filepath.Join(userProfile, "scoop", "shims", "bash.exe"),
			filepath.Join(userProfile, "scoop", "apps", "git", "current", "bin", "sh.exe"),
			filepath.Join(userProfile, "scoop", "apps", "git", "current", "bin", "bash.exe"),
		)
	}
	for _, p := range candidates {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() && unixShellCandidate(p) {
			return p, nil
		}
	}

	// 2. PATH 查找。WSL 转发器在执行前就被拒绝。
	for _, name := range []string{"sh.exe", "bash.exe"} {
		if path, err := exec.LookPath(name); err == nil && unixShellCandidate(path) {
			return path, nil
		}
	}

	return "", fmt.Errorf(
		"找不到 Unix 兼容的 shell（如 Git Bash）\n" +
			"Suggestion: 安装 Git for Windows: https://git-scm.com/download/win\n" +
			"或运行: winget install Git.Git")
}

// unixShellCandidate is true only for a shell that can run a command.
// System32 and WindowsApps bash.exe are rejected before they are executed.
func unixShellCandidate(path string) bool {
	path = strings.TrimSpace(path)
	if path == "" || isWSLShell(path) {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "-c", "echo ok")
	hideCommandWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return false
	}
	return strings.TrimSpace(string(out)) == "ok"
}

// isWSLShell 检测路径是否指向 WSL 转发器（不可用的 bash.exe / sh.exe）。
// WSL 转发器位于 System32、WindowsApps 等目录，当未安装 WSL 发行版时调用必失败。
func isWSLShell(path string) bool {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	lower := strings.ToLower(filepath.ToSlash(abs))
	return strings.Contains(lower, "windows/system32/") ||
		strings.Contains(lower, "windowsapps/") ||
		strings.Contains(lower, "microsoft/windowsapps/")
}

func (a *App) platformLaunch(binaryName string, yoloMode bool, adminMode bool, pythonEnv string, projectDir string, env map[string]string, modelId string) error {
	return errExternalProgrammingToolsDisabled()
}

func (a *App) syncToSystemEnv(config corelib.AppConfig) {
	// On Windows, we don't set environment variables in the main process
	// to avoid cross-contamination between multiple tool instances.
	// Environment variables are set in the batch scripts instead.
	// This function is kept for compatibility but does nothing on Windows.
}

func createVersionCmd(path string) *exec.Cmd {
	cmd := exec.Command(path, "--version")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: _CREATE_NO_WINDOW,
	}
	return cmd
}

func createNpmInstallCmd(npmPath string, args []string) *exec.Cmd {
	cmd := exec.Command(npmPath, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: _CREATE_NO_WINDOW,
	}
	return cmd
}

// resolveCmdExe returns the absolute path to cmd.exe.
// Uses ComSpec env var (always set by Windows), falls back to SystemRoot-based path,
// then hardcoded path. This avoids "executable file not found in %PATH%" errors
// when PATH is incomplete.
// Note: corelib/tool.ResolveCmdExe() provides the same function for corelib consumers.
func resolveCmdExe() string {
	if comspec := os.Getenv("ComSpec"); comspec != "" {
		return comspec
	}
	if sysroot := os.Getenv("SystemRoot"); sysroot != "" {
		return filepath.Join(sysroot, "System32", "cmd.exe")
	}
	return `C:\Windows\System32\cmd.exe`
}



// installerLaunchAttempts / installerLaunchRetryDelay bound the transient
// launch retry. A just-downloaded installer is a prime target for antivirus
// and indexer opens, and on slower machines those locks hold the file past
// the first ShellExecuteExW call — a sharing or access error there usually
// clears within a second or two. Without the retry every such machine ends
// on the manual "install now" fallback for a failure a moment would fix.
const (
	installerLaunchAttempts   = 4
	installerLaunchRetryDelay = 1 * time.Second
)

// installerLaunchErrRetryable reports whether a failed launch is worth
// another attempt. File-lock and shell-busy failures are transient; a
// declined elevation prompt is handled separately and never reaches here.
func installerLaunchErrRetryable(err error) bool {
	if err == nil {
		return false
	}
	var shellErr *shellExecuteError
	if errors.As(err, &shellErr) {
		switch shellErr.code {
		case 2, 3, 5, 26, 28, 30: // SE_ERR_FNF, SE_ERR_PNF, SE_ERR_ACCESSDENIED, SE_ERR_SHARE, SE_ERR_DDETIMEOUT, SE_ERR_DDEBUSY
			return true
		}
		return false
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		switch errno {
		case windows.ERROR_FILE_NOT_FOUND,
			windows.ERROR_PATH_NOT_FOUND,
			windows.ERROR_ACCESS_DENIED,
			windows.ERROR_SHARING_VIOLATION,
			windows.ERROR_LOCK_VIOLATION:
			return true
		}
	}
	return false
}

// LaunchInstallerAndExit hands control to the installer and quits.
//
// targetVersion is the release the installer will install. It is recorded
// before quitting so the next start can tell whether the update actually
// landed; without it a silent install failure would be invisible.
func (a *App) LaunchInstallerAndExit(installerPath string, targetVersion string) error {
	// Online update runs the installer unattended, so only ever launch the
	// installer this process downloaded and verified (hash re-checked here to
	// close the download-to-launch window).
	verifiedPath, err := a.authorizeInstallerLaunch(installerPath)
	if err != nil {
		a.log(fmt.Sprintf("[update-install] refusing silent install: %v", err))
		return err
	}

	// The installer targets Program Files and HKLM, so it declares
	// RequestExecutionLevel admin. When this process is already elevated,
	// "open" inherits the elevation and the whole update is invisible. When it
	// is not, "runas" is the only supported way to launch it: Windows shows a
	// single UAC prompt. That prompt is owned by the OS, not by the installer —
	// it is the one confirmation no application can answer on the user's
	// behalf, and everything behind it stays silent.
	elevated := currentProcessIsElevated()
	// "runas" never prompts when the caller is already elevated, so it is a
	// valid fallback in both orderings.
	verbs := []string{"open", "runas"}
	if !elevated {
		verbs = []string{"runas", "open"}
	}
	a.log(fmt.Sprintf("Launching installer silently: %s (elevated=%v verbs=%v)", verifiedPath, elevated, verbs))

	launched := false
	cancelled := false
	var lastErr error
	for attempt := 1; attempt <= installerLaunchAttempts && !launched && !cancelled; attempt++ {
		if attempt > 1 {
			a.log(fmt.Sprintf("Retrying installer launch after transient failure (attempt %d/%d)", attempt, installerLaunchAttempts))
			time.Sleep(installerLaunchRetryDelay)
		}
		retryable := false
		for _, verb := range verbs {
			err := shellExecuteFile(verb, verifiedPath, windowsInstallerSilentArgs, filepath.Dir(verifiedPath))
			if err == nil {
				launched = true
				break
			}
			if errors.Is(err, windows.ERROR_CANCELLED) {
				a.log(fmt.Sprintf("ShellExecuteExW %s cancelled at the elevation prompt", verb))
				cancelled = true
				break
			}
			a.log(fmt.Sprintf("ShellExecuteExW %s failed: %v", verb, err))
			lastErr = err
			if installerLaunchErrRetryable(err) {
				retryable = true
			}
		}
		if launched || cancelled {
			break
		}
		// Last resort inside the same attempt: start the installer directly
		// with the same silent switches. It only succeeds when this process
		// is already elevated, but it is the closest equivalent to the
		// ShellExecute path.
		cmd := exec.Command(verifiedPath, windowsInstallerSilentArgList...)
		if err := cmd.Start(); err != nil {
			a.log(fmt.Sprintf("Direct installer launch failed: %v", err))
			if installerLaunchErrRetryable(err) {
				retryable = true
			}
			if lastErr != nil {
				lastErr = fmt.Errorf("%v; direct launch also failed: %w", lastErr, err)
			} else {
				lastErr = err
			}
		} else {
			launched = true
		}
		if !launched && !retryable {
			// Terminal failure (e.g. a genuinely bad path): retrying would
			// only delay the same error.
			break
		}
	}

	if cancelled {
		return fmt.Errorf("%w; the update was not installed (%s)", errInstallerElevationCancelled, filepath.Base(verifiedPath))
	}

	if !launched {
		return fmt.Errorf("failed to launch installer %s: %v; run it manually to finish the update", verifiedPath, lastErr)
	}

	// Record only after the installer is actually running. A declined elevation
	// prompt or a failed launch never installs anything, and arming the
	// "update did not apply" notice for those would report a failure the user
	// already saw and chose.
	a.recordPendingUpdate(targetVersion, verifiedPath)

	go func() {
		time.Sleep(500 * time.Millisecond)
		requestAppQuit(a.ctx)
	}()

	return nil
}

// currentProcessIsElevated reports whether this process already runs with an
// elevated token. Only an elevated parent can start the installer without a
// UAC prompt.
func currentProcessIsElevated() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

// shellExecuteInfoW mirrors SHELLEXECUTEINFOW for ShellExecuteExW.
type shellExecuteInfoW struct {
	cbSize     uint32
	fMask      uint32
	hwnd       uintptr
	verb       *uint16
	file       *uint16
	parameters *uint16
	directory  *uint16
	show       int32
	instApp    uintptr
	idList     uintptr
	class      *uint16
	keyClass   uintptr
	hotKey     uint32
	iconOrMon  uintptr
	process    uintptr
}

// shellExecuteError reports a ShellExecuteExW failure. hInstApp carries the
// SE_ERR_* code; keeping it typed lets the update launch retry classify the
// failure instead of matching on a formatted string.
type shellExecuteError struct{ code uintptr }

func (e *shellExecuteError) Error() string {
	return fmt.Sprintf("shell error code %d", e.code)
}

// shellExecuteFile runs file through the shell with the given verb.
//
// It uses ShellExecuteExW rather than ShellExecuteW so failures report the
// real Win32 error: a declined UAC prompt comes back as ERROR_CANCELLED,
// while plain ShellExecuteW collapses it into the same access-denied code a
// genuine failure produces. nShow is SW_SHOWNORMAL, not SW_HIDE: the "runas"
// verb rejects SW_HIDE with ERROR_ACCESS_DENIED (which was the launch
// failure reported as "ShellExecute error code 5"), and the NSIS /S switch
// keeps the installer itself windowless regardless. lpDirectory is the
// file's own directory because some Windows builds refuse "runas" with an
// empty working directory.
func shellExecuteFile(verb, file, params, dir string) error {
	const (
		seeMaskNoAsync = 0x00000100
		swShowNormal   = 1
	)
	shell32 := syscall.NewLazyDLL("shell32.dll")
	shellExecuteEx := shell32.NewProc("ShellExecuteExW")

	verbPtr, err := syscall.UTF16PtrFromString(verb)
	if err != nil {
		return fmt.Errorf("invalid verb: %w", err)
	}
	filePtr, err := syscall.UTF16PtrFromString(file)
	if err != nil {
		return fmt.Errorf("invalid file path: %w", err)
	}
	paramsPtr, err := syscall.UTF16PtrFromString(params)
	if err != nil {
		return fmt.Errorf("invalid arguments: %w", err)
	}
	dirPtr, err := syscall.UTF16PtrFromString(dir)
	if err != nil {
		return fmt.Errorf("invalid working directory: %w", err)
	}

	info := shellExecuteInfoW{
		cbSize:     uint32(unsafe.Sizeof(shellExecuteInfoW{})),
		fMask:      seeMaskNoAsync,
		verb:       verbPtr,
		file:       filePtr,
		parameters: paramsPtr,
		directory:  dirPtr,
		show:       swShowNormal,
	}
	ret, _, callErr := shellExecuteEx.Call(uintptr(unsafe.Pointer(&info)))
	if ret != 0 {
		return nil
	}
	if callErr != syscall.Errno(0) {
		return callErr
	}
	// GetLastError is sometimes unset even though hInstApp carries a
	// SE_ERR_* failure code.
	if info.instApp > 0 && info.instApp <= 32 {
		return &shellExecuteError{code: info.instApp}
	}
	return fmt.Errorf("ShellExecuteExW failed")
}

// installerExtensionAllowed restricts silent launches to NSIS executables.
// The silent switches are NSIS-only, so an .msi is refused rather than
// launched with switches msiexec would not understand (which would silently
// degrade to an interactive install).
func installerExtensionAllowed(path string) bool {
	return strings.EqualFold(filepath.Ext(path), ".exe")
}

// pathCaseInsensitive reports whether installer paths compare case-insensitively.
func pathCaseInsensitive() bool { return true }

func getWindowsVersionHidden() string {
	cmd := exec.Command(resolveCmdExe())
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CmdLine:    `cmd /c ver`,
		HideWindow: true,
	}
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	verStr := string(out)
	safeVer := ""
	for _, r := range verStr {
		if r >= 32 && r <= 126 {
			safeVer += string(r)
		}
	}
	return strings.TrimSpace(safeVer)
}

func createUpdateCmd(path string) *exec.Cmd {
	cmd := exec.Command(path, "update")
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: _CREATE_NO_WINDOW}
	return cmd
}

func createHiddenCmd(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: _CREATE_NO_WINDOW}
	return cmd
}

// framelessCornerRadiusForPlatform returns the DIP corner radius that wails3
// uses to round frameless windows where the OS has no native DWM rounding.
// Windows 11 rounds frameless windows natively through DWM, so the manual
// radius is only requested on Windows 10. wails3 applies it as a window
// region on HWND-hosted windows and as a DirectComposition clip on
// visual-hosted (RDP) ones; the DirectComposition path is amd64-only
// (see third_party/wails3/pkg/application/webview_window_windows_corners.go).
func framelessCornerRadiusForPlatform() int {
	// Escape hatch: the manual clip is hard-edged and depends on the WebView2
	// widget chain cooperating; a driver/GPU combination that corrupts it can
	// be opted out without a rebuild. "force" opts in even on Windows 11 — it
	// is the only way to exercise the Windows 10 behavior on a Windows 11
	// machine, since DWM native rounding cannot be disabled there.
	switch v := strings.TrimSpace(os.Getenv("MACLAW_WIN10_ROUNDED_CORNERS")); v {
	case "off", "0", "false":
		return 0
	case "force", "on", "1", "true":
		return 8
	}
	if isWindows11() {
		return 0
	}
	return 8
}
