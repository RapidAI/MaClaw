//go:build windows

package guiapp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// renderModeKeepsGPU reports whether the resolved presentation mode keeps
// GPU acceleration on.
func renderModeKeepsGPU(dir string) bool {
	return resolveWebviewRenderMode(dir).gpuActive
}

// The GPU policy must be decided before the window is created, so it cannot
// depend on anything the running app reports later. These tests pin the
// precedence order: explicit env override > recorded failure > remote session >
// default on.
func TestWebviewGPUExplicitEnvOverrideWins(t *testing.T) {
	dir := t.TempDir()
	// A recorded failure marker must not beat an explicit enable.
	if err := os.WriteFile(filepath.Join(dir, webviewGPUFailureMarkerName), []byte("reason=test\n"), 0o644); err != nil {
		t.Fatalf("write marker: %v", err)
	}

	t.Setenv(webviewGPUPolicyEnvKey, "on")
	if !renderModeKeepsGPU(dir) {
		t.Fatal("MACLAW_WEBVIEW_GPU=on must enable GPU even with a failure marker")
	}
	// The explicit enable also clears the marker so the next automatic run is clean.
	if _, err := os.Stat(filepath.Join(dir, webviewGPUFailureMarkerName)); !os.IsNotExist(err) {
		t.Fatalf("failure marker should be cleared after explicit enable, stat err = %v", err)
	}

	t.Setenv(webviewGPUPolicyEnvKey, "off")
	if renderModeKeepsGPU(dir) {
		t.Fatal("MACLAW_WEBVIEW_GPU=off must disable GPU")
	}
}

// A recorded blank-window failure disables acceleration on the next launch.
func TestWebviewGPUFailureMarkerDisables(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(webviewGPUPolicyEnvKey, "")
	// The marker is only written when this launch actually enabled GPU; without
	// this the test would pass on a remote session for the session reason and
	// never exercise the marker at all.
	noteWebviewGPUActive(true)
	t.Cleanup(func() { noteWebviewGPUActive(false) })

	recordWebviewGPUFailure(dir, "test")
	if renderModeKeepsGPU(dir) {
		t.Fatal("GPU should be disabled after a recorded failure")
	}
	if _, err := os.Stat(filepath.Join(dir, webviewGPUFailureMarkerName)); err != nil {
		t.Fatalf("failure marker was not written: %v", err)
	}

	// Recording twice must be idempotent and keep the app running.
	recordWebviewGPUFailure(dir, "test-again")
	if renderModeKeepsGPU(dir) {
		t.Fatal("GPU should stay disabled")
	}
}

// When GPU was already off, a blank window is some other bug and must not be
// remembered as a GPU failure — otherwise an RDP user would have acceleration
// disabled permanently on their next local session.
func TestWebviewGPUFailureNotRecordedWhenGPUWasOff(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(webviewGPUPolicyEnvKey, "")
	noteWebviewGPUActive(false)
	t.Cleanup(func() { noteWebviewGPUActive(false) })

	recordWebviewGPUFailure(dir, "software-rendered-blank")
	if _, err := os.Stat(filepath.Join(dir, webviewGPUFailureMarkerName)); !os.IsNotExist(err) {
		t.Fatalf("marker must not be written when GPU was not in use, stat err = %v", err)
	}
}

// The presentation mode decides which browser switches reach WebView2. The
// reader's invisible pointer is a presentation failure, so the two extra
// modes have to keep the GPU rasteriser (the paint watchdog still has to be
// able to blame the GPU for a blank window) while taking the DirectComposition
// presentation away.
func TestWebviewRenderModeSelection(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		env      string
		wantName string
		wantArgs []string
		wantGPU  bool
	}{
		{env: "", wantName: "nocomp", wantArgs: []string{"--disable-gpu-compositing"}, wantGPU: true},
		{env: "on", wantName: "nocomp", wantArgs: []string{"--disable-gpu-compositing"}, wantGPU: true},
		{env: "nocomp", wantName: "nocomp", wantArgs: []string{"--disable-gpu-compositing"}, wantGPU: true},
		{env: "dcomp", wantName: "dcomp", wantArgs: nil, wantGPU: true},
		{env: "nodcomp", wantName: "nodcomp", wantArgs: []string{"--disable-direct-composition"}, wantGPU: true},
		{env: "nombcr", wantName: "nombcr", wantArgs: []string{"--disable-gpu-memory-buffer-compositor-resources"}, wantGPU: true},
		{env: "off", wantName: "software", wantArgs: []string{"--disable-gpu"}, wantGPU: false},
	}
	for _, tc := range cases {
		t.Setenv(webviewGPUPolicyEnvKey, tc.env)
		mode := resolveWebviewRenderMode(dir)
		if mode.name != tc.wantName {
			t.Errorf("%s=%q: mode = %q, want %q", webviewGPUPolicyEnvKey, tc.env, mode.name, tc.wantName)
		}
		if mode.gpuActive != tc.wantGPU {
			t.Errorf("%s=%q: gpuActive = %v, want %v", webviewGPUPolicyEnvKey, tc.env, mode.gpuActive, tc.wantGPU)
		}
		if strings.Join(mode.args, " ") != strings.Join(tc.wantArgs, " ") {
			t.Errorf("%s=%q: args = %v, want %v", webviewGPUPolicyEnvKey, tc.env, mode.args, tc.wantArgs)
		}
	}
}

// A missing user-data path must not panic; it simply means the marker cannot
// be persisted.
func TestWebviewGPUFailureMarkerEmptyPath(t *testing.T) {
	t.Setenv(webviewGPUPolicyEnvKey, "")
	recordWebviewGPUFailure("", "no-path")
	clearWebviewGPUFailure("")
	if _, err := webviewGPUFailureMarkerPath(""); err == nil {
		t.Fatal("empty user-data path should not produce a marker path")
	}
}
