//go:build windows

package guiapp

import (
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
)

// WebView2 presentation policy.
//
// GPU compositing is on by default. It is what makes scrolling, transitions and
// the assistant's streaming output smooth; with it disabled every frame is
// rasterized on the CPU, which is unusable on low-end hardware.
//
// It used to be disabled unconditionally as a workaround for a real failure
// mode: on some NVIDIA/high-DPI setups the WebView2 GPU compositor leaves a
// blank window that never requests assets. A blanket disable pays that
// workaround's cost on every other machine, so the failure is now detected and
// remembered instead:
//
//   - the paint watchdog (frontend_paint_watch.go) writes a marker when the
//     document still has not painted several seconds after launch;
//   - the next launch reads the marker and disables GPU for this user only.
//
// Operators can force either direction:
//
//	MACLAW_WEBVIEW_GPU=on     the default mode (GPU raster, CPU compositing)
//	MACLAW_WEBVIEW_GPU=dcomp  the full DirectComposition presentation
//	MACLAW_WEBVIEW_GPU=off    software rendering (--disable-gpu)
//
// Two further modes exist for the reader's invisible pointer. That failure is
// a presentation problem, not a raster problem: with GPU compositing the
// WebView2 content reaches the screen through a DirectComposition swapchain
// that DWM may promote to a hardware overlay plane, and the system pointer is
// painted underneath that plane. The pointer disappears while every OS level
// check still reports a perfectly normal arrow cursor (GetCursorInfo reports
// CURSOR_SHOWING and a bitmap with visible pixels), so nothing in the app can
// detect it. Software rendering never creates that plane and the pointer comes
// back, at the cost of a CPU rasteriser for the whole app. The two extra modes
// keep the GPU rasteriser and only move the presentation off that plane:
//
//	MACLAW_WEBVIEW_GPU=nodcomp  GPU raster, no DirectComposition presentation
//	MACLAW_WEBVIEW_GPU=nocomp   GPU raster, the frame is composited on the CPU
//
// The marker lives beside the WebView profile so it is brand-isolated like the
// rest of the WebView state.

const webviewGPUPolicyEnvKey = "MACLAW_WEBVIEW_GPU"

// webviewGPUFailureMarkerName records that GPU compositing produced a blank
// window on this machine.
const webviewGPUFailureMarkerName = ".maclaw-webview-gpu-failed"

// webviewGPUActive mirrors the decision made for this launch, so the paint
// watchdog only blames GPU compositing when it was actually in use.
var webviewGPUActive atomic.Bool

// resolveWebviewRenderMode decides how this launch presents WebView2 content.
// The precedence is: explicit env override > recorded blank-window failure >
// remote session > default.
func resolveWebviewRenderMode(userDataPath string) webviewRenderMode {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(webviewGPUPolicyEnvKey))) {
	case "off", "0", "false", "no", "disable", "disabled":
		log.Printf("[webview-gpu] disabled by %s", webviewGPUPolicyEnvKey)
		return webviewRenderModeSoftware
	case "nombcr", "no-memory-buffer-resources":
		log.Printf("[webview-gpu] %s=nombcr: GPU raster stays on, the compositor stops using GPU memory buffer resources", webviewGPUPolicyEnvKey)
		return webviewRenderModeNoMemoryBufferResources
	case "nodcomp", "no-dcomp", "nodirectcomposition":
		log.Printf("[webview-gpu] %s=nodcomp: GPU raster stays on, the DirectComposition presentation is dropped", webviewGPUPolicyEnvKey)
		return webviewRenderModeNoDirectComposition
	case "on", "nocomp", "no-gpu-compositing", "nogpucompositing", "1", "true", "yes", "enable", "enabled":
		// An explicit enable is a request to retry: drop the recorded failure
		// so the next automatic decision starts clean.
		clearWebviewGPUFailure(userDataPath)
		log.Printf("[webview-gpu] enabled by %s", webviewGPUPolicyEnvKey)
		return webviewRenderModeNoGPUCompositing
	case "dcomp", "gpu", "directcomposition":
		// Opt back into the full DirectComposition presentation: that is
		// the behaviour the app had before the pointer bug was traced to
		// the overlay plane. Keep it reachable for A/B checks.
		clearWebviewGPUFailure(userDataPath)
		log.Printf("[webview-gpu] %s=dcomp: full DirectComposition presentation", webviewGPUPolicyEnvKey)
		return webviewRenderModeDirectComposition
	}

	if marker, err := webviewGPUFailureMarkerPath(userDataPath); err == nil {
		if _, statErr := os.Stat(marker); statErr == nil {
			log.Printf("[webview-gpu] disabled: previous launch recorded a blank-window failure marker=%q", marker)
			return webviewRenderModeSoftware
		}
	}

	// A Remote Desktop session has no hardware GPU to accelerate with. WebView2
	// falls back to a software D3D rasterizer (WARP), which is slower at
	// compositing this UI than the plain CPU path that --disable-gpu selects.
	// The blank-window workaround this policy replaces was also most often hit
	// on exactly these GPU-less configurations (VMs, RDP, high-DPI NVIDIA).
	if perfSessionIsRemote() {
		log.Printf("[webview-gpu] disabled: remote desktop session without hardware acceleration")
		return webviewRenderModeSoftware
	}

	// Default: the GPU rasteriser stays on, the compositor builds the
	// frame on the CPU. DWM then never gets a promotable swapchain from
	// the WebView, so the system pointer stays on top of the content -
	// while the GPU still rasterises the reader's PDF canvas.
	return webviewRenderModeNoGPUCompositing
}

// webviewGPUDisabled reports whether this launch renders WebView2 in software.
func webviewGPUDisabled(userDataPath string) bool {
	return !resolveWebviewRenderMode(userDataPath).gpuActive
}

// noteWebviewGPUActive records whether this launch actually enabled GPU
// compositing. Recording a failure only makes sense when acceleration was on:
// otherwise an unrelated slow paint on a software-rendered session would write a
// marker that disables GPU forever on the next local (non-RDP) launch.
func noteWebviewGPUActive(enabled bool) {
	webviewGPUActive.Store(enabled)
}

func webviewGPUIsActive() bool {
	return webviewGPUActive.Load()
}

// recordWebviewGPUFailure remembers that the WebView stayed blank long enough
// to need recovery, so the next launch starts with software rendering.
func recordWebviewGPUFailure(userDataPath, reason string) {
	if !webviewGPUIsActive() {
		// GPU was already off; a blank window here is a different bug and
		// must not be remembered as a GPU failure.
		return
	}
	marker, err := webviewGPUFailureMarkerPath(userDataPath)
	if err != nil {
		return
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		return
	}
	if mkErr := os.MkdirAll(filepath.Dir(marker), 0o755); mkErr != nil {
		return
	}
	payload := "reason=" + reason + "\n"
	if writeErr := os.WriteFile(marker, []byte(payload), 0o644); writeErr != nil {
		log.Printf("[webview-gpu] failed to record failure marker %q: %v", marker, writeErr)
		return
	}
	log.Printf("[webview-gpu] recorded blank-window failure reason=%s marker=%q; next launch will disable GPU", reason, marker)
}

func clearWebviewGPUFailure(userDataPath string) {
	marker, err := webviewGPUFailureMarkerPath(userDataPath)
	if err != nil {
		return
	}
	if removeErr := os.Remove(marker); removeErr != nil && !os.IsNotExist(removeErr) {
		log.Printf("[webview-gpu] failed to clear failure marker %q: %v", marker, removeErr)
	}
}

func webviewGPUFailureMarkerPath(userDataPath string) (string, error) {
	userDataPath = strings.TrimSpace(userDataPath)
	if userDataPath == "" {
		return "", os.ErrInvalid
	}
	return filepath.Join(userDataPath, webviewGPUFailureMarkerName), nil
}

// SM_REMOTESESSION is the GetSystemMetrics index that reports whether the
// calling process is bound to a Remote Desktop session.
const smRemoteSession = 0x1000

var procGetSystemMetricsGPU = func() *syscall.LazyProc {
	user32 := syscall.NewLazyDLL("user32.dll")
	return user32.NewProc("GetSystemMetrics")
}()

// perfSessionIsRemote reports whether this process runs in a Remote Desktop
// session, where hardware GPU acceleration is unavailable.
func perfSessionIsRemote() bool {
	ret, _, _ := procGetSystemMetricsGPU.Call(uintptr(smRemoteSession))
	return ret != 0
}
