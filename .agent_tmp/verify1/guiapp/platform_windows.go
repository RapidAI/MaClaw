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
			fmt.Println("Git installation failed. AI tools will be installed, but some features may not work.")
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
	fmt.Println("Checking Visual C++ Redistributable (required for codex)...")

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
			fmt.Println("  Some tools like codex may not work properly without it.")
		} else {
			fmt.Println("-Visual C++ Redistributable installed successfully")
		}
	}

	// ===== STEP 4: Local Node Environment Setup =====
	fmt.Println("\n[4/5] Step 4: Local Node.js Environment Setup")
	fmt.Println("--------------------------------------")
	a.ensureLocalNodeBinary()
	fmt.Println("-Local Node.js environment configured")

	// ===== STEP 5: Python Runtime Setup =====
	fmt.Println("\n[5/5] Step 5: Python Runtime Setup")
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
		_, _ = a.PatchConfigFields(map[string]interface{}{"env_check_done": true, "pause_env_check": true})
	} else {
		fmt.Println("\n-Base environment setup incomplete. It will retry on next startup.")
		return
	}

	fmt.Println("\n-Base environment setup completed!")
	fmt.Println("AI tools will be installed in background when the application starts.")
}

// detectMissingCoreTools performs a lightweight (<100ms) check for core runtime
// dependencies. Returns the name of the first missing tool, or "" if all present.
// This runs on every startup regardless of PauseEnvCheck — detection is free,
// only installation is expensive.
func (a *App) detectMissingCoreTools() string {
	if !a.isVCRedistInstalledQuiet() {
		return "Visual C++ Redistributable"
	}
	// Python — the most commonly lost dependency (PATH changes, uninstall, Store stub)
	pySt := pyenv.Detect()
	if missing := missingPythonRuntimeComponent(pySt); missing != "" {
		return missing
	}
	// Git — needed for version control and some skills
	if _, err := exec.LookPath("git"); err != nil {
		// Also check standard install location (not in PATH but present on disk)
		if _, statErr := os.Stat(`C:\Program Files\Git\cmd\git.exe`); statErr != nil {
			return "Git"
		}
	}
	// Node.js — needed for some skills and tools
	if _, err := exec.LookPath("node"); err != nil {
		// Check private install location
		privateNode := filepath.Join(privateToolsDirForApp(a), "node.exe")
		if _, statErr := os.Stat(privateNode); statErr != nil {
			return "Node.js"
		}
	}
	return ""
}

// CheckEnvironment checks and installs base environment (Node.js, Git, VC++ Runtime)
// Tools are checked and updated in background after base environment is ready
func (a *App) CheckEnvironment(force bool) {
	noteEnvironmentCheckEntry()
	go func() {
		if a.IsInitMode {
			force = true
			a.log(a.tr("Init mode: Forcing environment check (ignoring configuration)."))
		}

		if force {
			a.log(a.tr("Forced environment check triggered (ignoring configuration)."))
			a.log(a.tr("Checking base environment..."))
		} else {
			config, err := a.LoadConfig()
			if err == nil {
				if config.PauseEnvCheck && config.EnvCheckDone {
					coreMissing := a.detectMissingCoreTools()
					if coreMissing == "" {
						a.log(a.tr("Skipping base environment check (core tools verified)."))
						log.Printf("[startup-trace] emitting env-check-done (skip path)")
						a.emitEvent("env-check-done")
						go a.installToolsInBackground()
						return
					}
					a.log(a.tr("Core tool missing: %s. Re-running environment setup...", coreMissing))
				}
			} else {
				coreMissing := a.detectMissingCoreTools()
				if coreMissing == "" {
					a.log(a.tr("Config/data directory not initialized, but core tools are verified. Skipping system package installation."))
					a.ensureLocalNodeBinary()
					log.Printf("[startup-trace] emitting env-check-done (config-missing skip path)")
					a.emitEvent("env-check-done")
					go a.installToolsInBackground()
					return
				}
				a.log(a.tr("Config not loaded yet, but core tool missing: %s. Running environment setup...", coreMissing))
			}
		}

		// Each component is installed independently — one failure does not block others.
		// Track overall success to decide whether to mark env_check_done.
		allSuccess := true

		// ===== 1. Visual C++ Redistributable =====
		a.log(a.tr("[1/4] Checking Visual C++ Redistributable..."))
		if !a.isVCRedistInstalled() {
			a.log(a.tr("Visual C++ Redistributable not found. Installing..."))
			if err := a.installVCRedist(); err != nil {
				a.log(a.tr("WARNING: Failed to install VC Redistributable: %v", err))
				// Non-critical: continue with other components
			} else {
				a.log(a.tr("Visual C++ Redistributable installed successfully."))
			}
		} else {
			a.log(a.tr("Visual C++ Redistributable is already installed."))
		}

		// ===== 2. Node.js =====
		a.log(a.tr("[2/4] Checking Node.js..."))
		nodeInstalled := a.ensureNodeJS()
		if nodeInstalled {
			a.updatePathForNode()
		} else {
			a.log(a.tr("WARNING: Node.js installation failed. Some features may not work."))
			allSuccess = false
			// Continue — Python and Git don't depend on Node.js
		}

		// ===== 3. Git =====
		a.log(a.tr("[3/4] Checking Git..."))
		a.ensureGit()

		// ===== 4. Python =====
		if nodeInstalled {
			a.ensureLocalNodeBinary()
		}

		pySt := a.ensurePythonRuntimeForEnvironmentCheck("[4/4] Checking Python environment...")
		if pySt.Error != "" {
			allSuccess = false
		}

		a.log(a.tr("— Base environment check complete."))

		// Only mark env check done if all critical components are available.
		if allSuccess && pythonRuntimeReady(pySt) {
			_, _ = a.PatchConfigFields(map[string]interface{}{"env_check_done": true, "pause_env_check": true})
		} else {
			a.log(a.tr("Some components failed — environment check will retry on next startup."))
		}

		log.Printf("[startup-trace] emitting env-check-done (full-check path)")
		a.emitEvent("env-check-done")

		// Always start background tool check/update after base environment is ready
		go a.installToolsInBackground()
	}()
}

// ensureNodeJS checks and installs Node.js. Returns true if Node.js is available after this call.
func (a *App) ensureNodeJS() bool {
	nodeCmd := exec.Command("node", "--version")
	nodeCmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	nodeOutput, nodeErr := nodeCmd.Output()

	if nodeErr == nil {
		a.log(a.tr("Node.js found: %s", strings.TrimSpace(string(nodeOutput))))
		return true
	}

	a.installMutex.Lock()
	if a.installingNode {
		a.log(a.tr("Node.js installation already in progress, waiting for completion..."))
		a.installMutex.Unlock()
		select {
		case <-a.nodeInstallDone:
			a.log(a.tr("Node.js installation completed by another process."))
			return true
		case <-time.After(10 * time.Minute):
			a.log(a.tr("ERROR: Timeout waiting for Node.js installation to complete."))
			return false
		}
	}

	a.installingNode = true
	a.installMutex.Unlock()

	a.log(a.tr("Node.js not found. Downloading and installing..."))
	if err := a.installNodeJS(); err != nil {
		a.log(a.tr("Failed to install Node.js: ") + err.Error())
		a.installMutex.Lock()
		a.installingNode = false
		a.installMutex.Unlock()
		return false
	}
	a.log(a.tr("Node.js installed successfully."))

	a.installMutex.Lock()
	a.installingNode = false
	a.installMutex.Unlock()

	select {
	case a.nodeInstallDone <- true:
	default:
	}
	return true
}

// ensureGit checks and installs Git. Git failure is non-critical.
func (a *App) ensureGit() {
	if gitPath, err := exec.LookPath("git"); err == nil {
		gitCmd := exec.Command(gitPath, "--version")
		gitCmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		if out, err := gitCmd.Output(); err == nil {
			a.log(a.tr("Git found: %s", strings.TrimSpace(string(out))))
		} else {
			a.log(a.tr("Git found at: %s", gitPath))
		}
		return
	}

	// Check standard install location not in PATH
	if _, err := os.Stat(`C:\Program Files\Git\cmd\git.exe`); err == nil {
		a.updatePathForGit()
		a.log(a.tr("Git found in standard location."))
		return
	}

	a.installMutex.Lock()
	if a.installingGit {
		a.log(a.tr("Git installation already in progress, skipping..."))
		a.installMutex.Unlock()
		time.Sleep(5 * time.Second)
		return
	}
	a.installingGit = true
	a.installMutex.Unlock()

	a.log(a.tr("Git not found. Downloading and installing..."))
	if err := a.installGitBash(); err != nil {
		a.log(a.tr("WARNING: Failed to install Git: %v", err))
		a.installMutex.Lock()
		a.installingGit = false
		a.installMutex.Unlock()
		return
	}
	a.log(a.tr("Git installed successfully."))
	a.updatePathForGit()
	a.installMutex.Lock()
	a.installingGit = false
	a.installMutex.Unlock()
}

// installToolsInBackground checks, installs and updates AI tools in background
// This runs on every application startup
func (a *App) installToolsInBackground() {
	a.log(a.tr("Starting background tool check/update..."))

	// Verify npm is available
	a.log(a.tr("Verifying npm is available before installing AI tools..."))

	var npmExec string
	var npmReady bool
	maxRetries := 10
	retryDelay := 3 * time.Second

	for i := 0; i < maxRetries; i++ {
		if i > 0 {
			a.log(a.tr("Retrying npm verification (attempt %d/%d)...", i+1, maxRetries))
			time.Sleep(retryDelay)
		}

		var err error
		npmExec, err = exec.LookPath("npm")
		if err != nil {
			npmExec, err = exec.LookPath("npm.cmd")
		}

		if err != nil || npmExec == "" {
			a.log(a.tr("npm not found in PATH, updating environment..."))
			a.updatePathForNode()
			continue
		}

		npmTestCmd := exec.Command(npmExec, "--version")
		npmTestCmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: _CREATE_NO_WINDOW}
		if err := npmTestCmd.Run(); err != nil {
			a.log(a.tr("npm command test failed: %v", err))
			continue
		}

		npmReady = true
		break
	}

	if !npmReady || npmExec == "" {
		a.log(a.tr("WARNING: npm not found after %d attempts. Background checks will continue, but npm-based tools may not install or update.", maxRetries))
	} else {
		a.log(a.tr("npm verified successfully: %s", npmExec))
	}

	tm := NewToolManager(a)
	tools := []string{"kilo", "claude", "codex", "opencode", "codebuddy", "iflow"}
	expectedPrefix := filepath.Clean(privateToolsDirForApp(a))

	for _, tool := range tools {
		// Try to acquire lock for this tool
		if !a.tryLockTool(tool) {
			a.log(a.tr("Background: %s is being installed by user, skipping...", tool))
			continue
		}

		a.log(a.tr("Background: Checking %s in private directory...", tool))
		a.emitEvent("tool-checking", tool)
		status := tm.GetToolStatus(tool)

		if !status.Installed {
			// Do NOT auto-install tools that the user hasn't explicitly installed.
			// Auto-installation causes unwanted side effects: cmd window flashes,
			// unexpected process launches (e.g. claude.exe --version triggers Node.js
			// initialization), and wastes bandwidth/disk for unused tools.
			// Users can install tools on-demand via the UI.
			a.log(a.tr("Background: %s not installed, skipping (install via UI when needed).", tool))
			a.unlockTool(tool)
			continue
		} else {
			statusPath := filepath.Clean(status.Path)
			if expectedPrefix == "" || (statusPath != expectedPrefix && !strings.HasPrefix(statusPath, expectedPrefix+string(os.PathSeparator))) {
				a.log(a.tr("Background: WARNING: %s found at %s (not in private directory, skipping)", tool, status.Path))
				a.unlockTool(tool)
				continue
			}

			a.log(a.tr("Background: %s found in private directory at %s (version: %s).", tool, status.Path, status.Version))
			a.log(a.tr("Background: Checking for %s updates...", tool))
			needsUpdate, latest, err := tm.NeedsUpdate(tool, status.Version)
			if err != nil {
				a.log(a.tr("Background: Warning: failed to check updates for %s: %v", tool, err))
			} else if needsUpdate {
				a.log(a.tr("Background: New version available for %s: %s (current: %s). Updating...", tool, latest, status.Version))
				a.emitEvent("tool-updating", tool)
				if err := tm.UpdateTool(tool); err != nil {
					errStr := err.Error()
					if strings.Contains(errStr, "ripgrep") && strings.Contains(errStr, "403") {
						a.log(a.tr("Background: Warning: %s update completed with ripgrep download issue.", tool))
					} else if strings.Contains(errStr, "EPERM") || strings.Contains(errStr, "EBUSY") {
						a.log(a.tr("Background: Warning: %s update failed due to file lock.", tool))
					} else {
						a.log(a.tr("Background: ERROR: Failed to update %s: %v", tool, err))
					}
				} else {
					a.log(a.tr("Background: %s updated successfully to %s.", tool, latest))
					a.emitEvent("tool-updated", tool)
				}
			} else {
				a.log(a.tr("Background: %s is already up to date (version: %s).", tool, status.Version))
			}
		}

		// Release lock for this tool
		a.unlockTool(tool)
	}

	a.log(a.tr("Background tool check/update complete."))
	a.emitEvent("tools-install-done")
}

// InstallToolOnDemand installs a specific tool when user clicks on it
func (a *App) InstallToolOnDemand(toolName string) error {
	return fmt.Errorf("external programming tools are disabled")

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
	arch := os.Getenv("PROCESSOR_ARCHITECTURE")
	nodeArch := "x64"
	if arch == "ARM64" || os.Getenv("PROCESSOR_ARCHITEW6432") == "ARM64" {
		nodeArch = "arm64"
	}

	nodeVersion := corelib.RequiredNodeVersion
	fileName := fmt.Sprintf("node-v%s-%s.msi", nodeVersion, nodeArch)

	// Build prioritized URL list based on user region
	officialURL := fmt.Sprintf("https://nodejs.org/dist/v%s/%s", nodeVersion, fileName)
	var urls []string
	if normalizeAppLanguageKind(a.CurrentLanguage).IsChinese() && nodeArch != "arm64" {
		tunaURL := fmt.Sprintf("https://mirrors.tuna.tsinghua.edu.cn/nodejs-release/v%s/%s", nodeVersion, fileName)
		npmmirrorURL := fmt.Sprintf("https://cdn.npmmirror.com/binaries/node/v%s/%s", nodeVersion, fileName)
		urls = []string{tunaURL, npmmirrorURL, officialURL}
	} else {
		urls = []string{officialURL}
	}

	a.log(a.tr("Downloading Node.js %s for %s...", nodeVersion, nodeArch))

	tempDir := a.GetTempDir()
	msiPath := filepath.Join(tempDir, fileName)

	if err := a.downloadFileWithRetry(msiPath, urls); err != nil {
		return fmt.Errorf("error downloading Node.js installer: %w", err)
	}

	time.Sleep(500 * time.Millisecond)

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
	nodePath := `C:\Program Files\nodejs\node.exe`
	maxWaitTime := 5 * time.Minute
	checkInterval := 2 * time.Second
	elapsed := time.Duration(0)

	for elapsed < maxWaitTime {
		if _, err := os.Stat(nodePath); err == nil {
			a.log(a.tr("Node.js installation completed successfully."))

			a.log(a.tr("Verifying npm availability..."))
			npmReady := false
			npmWaitTime := 30 * time.Second
			npmCheckInterval := 1 * time.Second
			npmElapsed := time.Duration(0)

			for npmElapsed < npmWaitTime {
				npmCmd := exec.Command("npm", "--version")
				npmCmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: _CREATE_NO_WINDOW}
				if err := npmCmd.Run(); err == nil {
					a.log(a.tr("npm is ready."))
					npmReady = true
					break
				}
				time.Sleep(npmCheckInterval)
				npmElapsed += npmCheckInterval
			}

			if !npmReady {
				a.log(a.tr("Warning: npm verification timed out, but continuing anyway..."))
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

	a.log(a.tr("Warning: Node.js installation verification timed out. Please check if Node.js was installed correctly."))
	os.Remove(msiPath)
	return nil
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

	fmt.Println("  -Installer launched successfully")
	fmt.Println("  -Waiting for installation to complete...")
	a.log(a.tr("Waiting for installation to complete..."))

	maxRetries := 10
	installed := false
	for i := 0; i < maxRetries; i++ {
		time.Sleep(5 * time.Second)

		if a.isVCRedistInstalled() {
			installed = true
			fmt.Println("  -Installation verified successfully")
			a.log(a.tr("-Visual C++ Redistributable installed and verified successfully."))
			break
		}

		if i < maxRetries-1 {
			fmt.Printf("  -Still waiting... (%d/%d)\n", i+2, maxRetries)
		}
	}

	go func() {
		time.Sleep(5 * time.Second)
		os.Remove(exePath)
	}()

	if !installed {
		errMsg := fmt.Sprintf("VC Redistributable installation verification failed after %d attempts", maxRetries)
		fmt.Printf("  -%s\n", errMsg)
		return errors.New(errMsg)
	}

	return nil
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
	gitPath := `C:\Program Files\Git\cmd\git.exe`
	maxWaitTime := 5 * time.Minute
	checkInterval := 2 * time.Second
	elapsed := time.Duration(0)

	for elapsed < maxWaitTime {
		if _, err := os.Stat(gitPath); err == nil {
			a.log(a.tr("Git installation completed successfully."))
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

	a.log(a.tr("Warning: Git installation verification timed out. Please check if Git was installed correctly."))
	os.Remove(exePath)
	return nil
}

func (a *App) downloadFile(destPath string, url string) error {
	return a.downloadFileWithRetry(destPath, []string{url})
}

// downloadFileWithRetry downloads from multiple URLs with retry and fallback.
// Used by Node.js, Git, and VC++ installers.
func (a *App) downloadFileWithRetry(destPath string, urls []string) error {
	if len(urls) == 0 {
		return fmt.Errorf("no download URLs provided")
	}

	var lastErr error
	for i, url := range urls {
		const maxRetries = 2
		for attempt := 0; attempt <= maxRetries; attempt++ {
			if attempt > 0 {
				backoff := time.Duration(3*(1<<(attempt-1))) * time.Second
				a.log(a.tr("Download failed, retrying in %ds (%d/%d)...", int(backoff.Seconds()), attempt, maxRetries))
				time.Sleep(backoff)
			}

			err := a.downloadFileSingle(destPath, url)
			if err == nil {
				return nil
			}
			lastErr = err

			// Unrecoverable errors: switch to next source immediately
			if a.isDownloadUnrecoverable(err) && i < len(urls)-1 {
				a.log(a.tr("Source %d unavailable, trying next source...", i+1))
				break
			}
		}
	}
	return lastErr
}

// isDownloadUnrecoverable checks if a download error should trigger immediate fallback.
func (a *App) isDownloadUnrecoverable(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	patterns := []string{
		"connection refused", "connection reset", "no such host",
		"network is unreachable", "tls handshake timeout",
		"connectex:", "wsarecv:", "certificate",
		"host unreachable", "no route to host",
		"status: 403", "status: 404", "status: 401",
	}
	for _, pat := range patterns {
		if strings.Contains(msg, pat) {
			return true
		}
	}
	return false
}

// downloadFileSingle performs a single HTTP download attempt with proper timeouts.
func (a *App) downloadFileSingle(destPath string, url string) error {
	a.log(fmt.Sprintf("Downloading: %s", url))

	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return fmt.Errorf("failed to create download request: %w", err)
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36")

	transport := &http.Transport{
		TLSHandshakeTimeout:   30 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		DisableKeepAlives:     true,
	}

	client := &http.Client{
		Transport: transport,
		Timeout:   15 * time.Minute, // Total download timeout — prevents infinite hang
	}

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("network error: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download failed with status: %s", resp.Status)
	}

	size := resp.ContentLength
	out, err := os.Create(destPath)
	if err != nil {
		return fmt.Errorf("failed to create local file: %w", err)
	}
	defer out.Close()

	var downloaded int64
	buffer := make([]byte, 64*1024)
	lastReport := time.Now()

	for {
		n, readErr := resp.Body.Read(buffer)
		if n > 0 {
			out.Write(buffer[:n])
			downloaded += int64(n)
			if size > 0 && time.Since(lastReport) > 2*time.Second {
				percent := float64(downloaded) / float64(size) * 100
				a.log(a.tr("Downloading... %.1f%% (%.1f MB)", percent, float64(downloaded)/(1024*1024)))
				lastReport = time.Now()
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return fmt.Errorf("download interrupted: %v", readErr)
		}
	}

	out.Sync()
	return nil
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
	tm := NewToolManager(a)
	a.log(fmt.Sprintf("platformLaunch: Looking for tool '%s'", binaryName))
	status := tm.GetToolStatus(binaryName)

	a.log(fmt.Sprintf("Tool status - Installed: %v, Path: %s, Version: %s", status.Installed, status.Path, status.Version))

	binaryPath := ""
	if status.Installed {
		binaryPath = status.Path
	}

	if binaryPath == "" {
		// Tool not found, attempt automatic repair/installation
		a.log(fmt.Sprintf("Tool %s not found. Attempting automatic installation...", binaryName))

		// Emit event to show installation progress dialog
		a.emitEvent("tool-repair-start", binaryName)

		// Check if npm is available first
		npmPath := tm.getNpmPath()
		if npmPath == "" {
			a.emitEvent("tool-repair-failed", binaryName, a.tr("npm not found. Please run environment check first."))
			a.ShowMessage(a.tr("Installation Error"), a.tr("npm not found. Please run environment check first."))
			return fmt.Errorf("npm not found. Please run environment check first")
		}

		// Attempt to install the tool
		err := tm.InstallTool(binaryName)
		if err != nil {
			a.emitEvent("tool-repair-failed", binaryName, err.Error())
			a.ShowMessage(a.tr("Installation Error"), a.tr("Failed to install %s: %v", binaryName, err))
			return fmt.Errorf("failed to install %s: %w", binaryName, err)
		}

		// Re-check tool status after installation
		status = tm.GetToolStatus(binaryName)
		if !status.Installed {
			a.emitEvent("tool-repair-failed", binaryName, a.tr("Installation completed but tool not found"))
			a.ShowMessage(a.tr("Installation Error"), a.tr("Installation completed but %s still not found. Please try running environment check.", binaryName))
			return fmt.Errorf("installation completed but %s still not found", binaryName)
		}

		binaryPath = status.Path
		a.emitEvent("tool-repair-success", binaryName, status.Version)
		a.log(fmt.Sprintf("Tool %s installed successfully. Version: %s", binaryName, status.Version))
	}
	a.log("Using binary at: " + binaryPath)

	projectDir = filepath.Clean(projectDir)

	// Validate projectDir exists before launching. A stale or test-generated
	// path will cause cmd /c start /d "..." to fail with ERROR_DIRECTORY.
	if info, err := os.Stat(projectDir); err != nil || !info.IsDir() {
		a.log(fmt.Sprintf("platformLaunch: projectDir %q does not exist or is not a directory, falling back to GetCurrentProjectPath()", projectDir))
		fallback := a.GetCurrentProjectPath()
		if fallback != "" {
			projectDir = filepath.Clean(fallback)
		}
		// Final check: if still invalid, use user home
		if info2, err2 := os.Stat(projectDir); err2 != nil || !info2.IsDir() {
			home, _ := os.UserHomeDir()
			projectDir = home
			a.log(fmt.Sprintf("platformLaunch: fallback also invalid, using home dir: %s", projectDir))
		}
	}

	binaryPath = filepath.Clean(binaryPath)

	cmdArgs := ""
	if binaryName == "codebuddy" && modelId != "" {
		cmdArgs += fmt.Sprintf(" --model %s", modelId)
	}

	if yoloMode {
		var flag string
		switch binaryName {
		case "claude":
			flag = "--dangerously-skip-permissions"
		case "codex":
			flag = codexYoloModeFlag
		case "codebuddy":
			flag = "-y"
		case "iflow":
			flag = "-y"
		case "kilo":
			flag = ""
		}
		if flag != "" {
			cmdArgs += " " + flag
		}
	}

	batchContent := "@echo off\r\n"
	batchContent += "setlocal\r\n"
	batchContent += "chcp 65001 > nul\r\n"
	batchContent += fmt.Sprintf("cd /d \"%s\"\r\n", projectDir)

	for k, v := range env {
		batchContent += fmt.Sprintf("set %s=%s\r\n", k, v)
	}

	localToolPath := privateToolsDirForApp(a)
	nodePath := `C:\Program Files\nodejs`
	npmPath := filepath.Join(os.Getenv("AppData"), "npm")

	gitCmdPath := `C:\Program Files\Git\cmd`
	gitBinPath := `C:\Program Files\Git\bin`
	gitUsrBinPath := `C:\Program Files\Git\usr\bin`

	batchContent += fmt.Sprintf("set PATH=%s;%s;%s;%s;%s;%s;%%PATH%%\r\n",
		localToolPath, npmPath, nodePath, gitCmdPath, gitBinPath, gitUsrBinPath)

	if pythonEnv != "" && pythonEnv != "None (Default)" {
		condaRoot := a.getCondaRoot()
		if condaRoot != "" {
			activateScript := filepath.Join(condaRoot, "Scripts", "activate.bat")
			batchContent += fmt.Sprintf("echo Initializing Conda from: %s\r\n", condaRoot)
			batchContent += fmt.Sprintf("call \"%s\"\r\n", activateScript)
			batchContent += fmt.Sprintf("echo Activating Python environment: %s\r\n", pythonEnv)
			batchContent += fmt.Sprintf("call conda activate \"%s\"\r\n", pythonEnv)
			batchContent += "if errorlevel 1 (\r\n"
			batchContent += fmt.Sprintf("  echo Warning: Failed to activate conda environment '%s'. Continuing with base environment.\r\n", pythonEnv)
			batchContent += ")\r\n"
		} else {
			batchContent += "echo Warning: Conda installation not found. Cannot activate environment.\r\n"
		}
	}

	batchContent += fmt.Sprintf("echo Launching %s...\r\n", binaryName)
	batchContent += "echo.\r\n"

	ext := strings.ToLower(filepath.Ext(binaryPath))

	if ext == ".cmd" || ext == ".bat" {
		localToolsDir := filepath.Clean(privateToolsDirForApp(a))
		cleanBinaryPath := filepath.Clean(binaryPath)
		if localToolsDir != "" && (cleanBinaryPath == localToolsDir || strings.HasPrefix(cleanBinaryPath, localToolsDir+string(os.PathSeparator))) {
			var jsEntryPoint string
			packageName := tm.GetPackageName(binaryName)
			if packageName != "" {
				pkgDir := filepath.Join(localToolsDir, "node_modules", packageName)

				possibleEntries := []string{
					filepath.Join(pkgDir, "index.js"),
					filepath.Join(pkgDir, "cli.js"),
					filepath.Join(pkgDir, "dist", "index.js"),
					filepath.Join(pkgDir, "bin", "index.js"),
					filepath.Join(pkgDir, "bin", binaryName+".js"),
					filepath.Join(pkgDir, "lib", "index.js"),
					filepath.Join(pkgDir, "src", "index.js"),
				}

				for _, entry := range possibleEntries {
					if _, err := os.Stat(entry); err == nil {
						jsEntryPoint = entry
						break
					}
				}
			}

			if jsEntryPoint != "" {
				a.log(fmt.Sprintf("Using direct node invocation with entry point: %s", jsEntryPoint))
				batchContent += fmt.Sprintf("node \"%s\"%s\r\n", jsEntryPoint, cmdArgs)
			} else {
				a.log(fmt.Sprintf("No JS entry point found, using wrapper script with 'call': %s", binaryPath))
				batchContent += fmt.Sprintf("call \"%s\"%s\r\n", binaryPath, cmdArgs)
			}
		} else {
			batchContent += fmt.Sprintf("call \"%s\"%s\r\n", binaryPath, cmdArgs)
		}
	} else if ext == ".ps1" {
		batchContent += fmt.Sprintf("powershell -ExecutionPolicy Bypass -File \"%s\"%s\r\n", binaryPath, cmdArgs)
	} else if ext == ".js" {
		batchContent += fmt.Sprintf("node \"%s\"%s\r\n", binaryPath, cmdArgs)
	} else if ext == "" {
		if shPath, err := a.findSh(); err == nil {
			batchContent += fmt.Sprintf("\"%s\" \"%s\"%s\r\n", shPath, binaryPath, cmdArgs)
		} else {
			// No Unix shell found, try to run the binary directly
			batchContent += fmt.Sprintf("\"%s\"%s\r\n", binaryPath, cmdArgs)
		}
	} else {
		batchContent += fmt.Sprintf("\"%s\"%s\r\n", binaryPath, cmdArgs)
	}

	batchContent += "set TOOL_EXIT_CODE=%errorlevel%\r\n"
	batchContent += "echo.\r\n"
	batchContent += "if %TOOL_EXIT_CODE% neq 0 (\r\n"
	batchContent += "  echo ========================================\r\n"
	batchContent += fmt.Sprintf("  echo %s exited with error code %%TOOL_EXIT_CODE%%\r\n", binaryName)
	batchContent += "  echo ========================================\r\n"
	batchContent += "  echo.\r\n"
	batchContent += "  echo Press any key to close this window...\r\n"
	batchContent += "  pause >nul\r\n"
	batchContent += ") else (\r\n"
	batchContent += "  echo ========================================\r\n"
	batchContent += fmt.Sprintf("  echo %s completed successfully\r\n", binaryName)
	batchContent += "  echo ========================================\r\n"
	batchContent += ")\r\n"

	tempBatchPath := filepath.Join(a.GetTempDir(), fmt.Sprintf("maclaw_launch_%d.bat", time.Now().UnixNano()))
	err := os.WriteFile(tempBatchPath, []byte(batchContent), 0644)
	if err != nil {
		a.log("Error creating batch file: " + err.Error())
		a.ShowMessage("Launch Error", "Failed to create temporary batch file")
		return fmt.Errorf("failed to create temporary batch file: %w", err)
	}

	a.log(fmt.Sprintf("Created launch script: %s", tempBatchPath))

	// Delay cleanup: give the freshly-spawned terminal a moment to finish
	// reading the batch file before it is deleted.
	cleanupDelay := 10 * time.Second
	go func() {
		time.Sleep(cleanupDelay)
		os.Remove(tempBatchPath)
	}()

	if adminMode {
		file := "cmd.exe"
		params := fmt.Sprintf("/c \"%s\"", tempBatchPath)

		if err := shellExecuteFile("runas", file, params, projectDir); err != nil {
			a.log(fmt.Sprintf("ShellExecuteExW runas failed: %v", err))
			if errors.Is(err, windows.ERROR_CANCELLED) {
				a.ShowMessage("Launch Error", "Administrator approval was declined.")
				return fmt.Errorf("failed to launch with admin privileges: the elevation prompt was declined")
			}
			a.ShowMessage("Launch Error", "Failed to launch with admin privileges.")
			return fmt.Errorf("failed to launch with admin privileges: %w", err)
		}
		if binaryName == "claude" {
			// ShellExecute does not return the child PID, but recording this
			// success still distinguishes an elevated user launch from a retry.
			log.Printf("[claude-launch] local-wrapper-started elevated=true pid=unknown project=%q batch=%q",
				projectDir, tempBatchPath)
		}
	} else {
		if binaryName == "codex" || binaryName == "openai" {
			codexBatchContent := "@echo off\r\n"
			codexBatchContent += "setlocal\r\n"
			codexBatchContent += "chcp 65001 > nul\r\n"
			codexBatchContent += fmt.Sprintf("cd /d \"%s\"\r\n", projectDir)

			for k, v := range env {
				codexBatchContent += fmt.Sprintf("set %s=%s\r\n", k, v)
			}
			codexBatchContent += fmt.Sprintf("set PATH=%s;%%PATH%%\r\n", localToolPath)

			codexBatchContent += fmt.Sprintf("echo Launching %s...\r\n", binaryName)
			codexBatchContent += "echo.\r\n"
			// Bypass the .cmd shim and invoke node directly.
			// npm's .cmd shim uses "goto #_undefined_#" trick that breaks under "call".
			nodeExe := filepath.Join(filepath.Dir(binaryPath), "node.exe")
			codexJsPath := filepath.Join(filepath.Dir(binaryPath), "node_modules", "@openai", "codex", "bin", "codex.js")
			if _, err := os.Stat(nodeExe); err == nil {
				// Local node.exe bundled alongside the tool
				codexBatchContent += fmt.Sprintf("\"%s\" \"%s\"%s\r\n", nodeExe, codexJsPath, cmdArgs)
			} else {
				// Fall back to system node
				codexBatchContent += fmt.Sprintf("node \"%s\"%s\r\n", codexJsPath, cmdArgs)
			}

			codexBatchContent += "set TOOL_EXIT_CODE=%errorlevel%\r\n"
			codexBatchContent += "echo.\r\n"
			codexBatchContent += "if %TOOL_EXIT_CODE% neq 0 (\r\n"
			codexBatchContent += "  echo ========================================\r\n"
			codexBatchContent += fmt.Sprintf("  echo %s exited with error code %%TOOL_EXIT_CODE%%\r\n", binaryName)
			codexBatchContent += "  echo ========================================\r\n"
			codexBatchContent += "  echo.\r\n"
			codexBatchContent += "  echo Press any key to close this window...\r\n"
			codexBatchContent += "  pause >nul\r\n"
			codexBatchContent += ") else (\r\n"
			codexBatchContent += "  echo ========================================\r\n"
			codexBatchContent += fmt.Sprintf("  echo %s completed successfully\r\n", binaryName)
			codexBatchContent += "  echo ========================================\r\n"
			codexBatchContent += ")\r\n"

			codexBatchPath := filepath.Join(a.GetTempDir(), fmt.Sprintf("maclaw_codex_%d.bat", time.Now().UnixNano()))
			if err := os.WriteFile(codexBatchPath, []byte(codexBatchContent), 0644); err != nil {
				a.log("Error creating codex batch file: " + err.Error())
				a.ShowMessage("Launch Error", "Failed to create temporary batch file")
				return fmt.Errorf("failed to create temporary codex batch file: %w", err)
			}

			a.log(fmt.Sprintf("Launching %s with TTY batch mode", binaryName))

			go func() {
				time.Sleep(cleanupDelay)
				os.Remove(codexBatchPath)
			}()

			cmdLine := fmt.Sprintf(`cmd /c start "MaClaw - %s" /d "%s" cmd /k "%s"`,
				binaryName, projectDir, codexBatchPath)
			cmd := exec.Command(resolveCmdExe())
			cmd.SysProcAttr = &syscall.SysProcAttr{
				CmdLine:    cmdLine,
				HideWindow: true,
			}

			if err := cmd.Start(); err != nil {
				a.log("Error launching tool: " + err.Error())
				a.ShowMessage("Launch Error", "Failed to start process: "+err.Error())
				return fmt.Errorf("failed to start process: %w", err)
			}
		} else {
			cmdLine := fmt.Sprintf(`cmd /c start "MaClaw - %s" /d "%s" cmd /k "%s"`, binaryName, projectDir, tempBatchPath)

			cmd := exec.Command(resolveCmdExe())
			cmd.SysProcAttr = &syscall.SysProcAttr{
				CmdLine:    cmdLine,
				HideWindow: true,
			}

			if err := cmd.Start(); err != nil {
				a.log("Error launching tool: " + err.Error())
				a.ShowMessage("Launch Error", "Failed to start process: "+err.Error())
				return fmt.Errorf("failed to start process: %w", err)
			}
			if binaryName == "claude" {
				log.Printf("[claude-launch] local-wrapper-started pid=%d cmd=%q project=%q batch=%q",
					cmd.Process.Pid, resolveCmdExe(), projectDir, tempBatchPath)
			}
		}
	}

	return nil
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

func createCondaEnvListCmd(condaCmd string) *exec.Cmd {
	cmd := exec.Command(resolveCmdExe(), "/c", condaCmd, "env", "list")
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: _CREATE_NO_WINDOW}
	return cmd
}

func (a *App) ensureLocalNodeBinary() {
	localNodeDir := privateToolsDirForApp(a)

	if err := os.MkdirAll(localNodeDir, 0755); err != nil {
		a.log("Failed to create local tools dir: " + err.Error())
		return
	}

	localNodeExe := filepath.Join(localNodeDir, "node.exe")

	if _, err := os.Stat(localNodeExe); err == nil {
		return
	}

	systemNode, err := exec.LookPath("node")
	if err != nil {
		commonPaths := []string{
			`C:\Program Files\nodejs\node.exe`,
			filepath.Join(os.Getenv("AppData"), "npm", "node.exe"),
		}
		for _, p := range commonPaths {
			if _, err := os.Stat(p); err == nil {
				systemNode = p
				break
			}
		}
	}

	if systemNode == "" {
		a.log("Warning: Could not find system node.exe to copy to local tool dir.")
		return
	}

	a.log(fmt.Sprintf("Copying node.exe from %s to %s to ensure wrapper compatibility...", systemNode, localNodeExe))

	input, err := os.ReadFile(systemNode)
	if err != nil {
		a.log("Failed to read system node.exe: " + err.Error())
		return
	}

	if err := os.WriteFile(localNodeExe, input, 0755); err != nil {
		a.log("Failed to write local node.exe: " + err.Error())
		return
	}

	a.log("Successfully copied node.exe to local directory.")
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

// framelessCornerRadiusForPlatform returns the DIP corner radius applied
// through window-region clipping. Windows 11 rounds frameless windows
// natively through DWM, so the manual clip only applies to Windows 10.
func framelessCornerRadiusForPlatform() int {
	// Escape hatch: region clipping is hard-edged and depends on the WebView2
	// widget chain accepting window regions; a driver/GPU combination that
	// corrupts it can be opted out without a rebuild. "force" opts in even on
	// Windows 11 — the region path is the only way to exercise the Windows 10
	// behavior on a Windows 11 machine, since DWM native rounding cannot be
	// disabled there.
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
