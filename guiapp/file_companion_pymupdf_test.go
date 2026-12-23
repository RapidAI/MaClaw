package guiapp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/pyenv"
)

func resetPyMuPDFStateForTest(t *testing.T) {
	t.Helper()
	paperRasterMu.Lock()
	prevCache, prevProbed := paperRasterCached, paperRasterProbedAt
	paperRasterCached = paperRasterEngine{}
	paperRasterProbedAt = time.Now()
	paperRasterMu.Unlock()

	paperPyMuPDFStateMu.Lock()
	prevRetryAt, prevLastErr := paperPyMuPDFRetryAt, paperPyMuPDFLastErr
	paperPyMuPDFRetryAt, paperPyMuPDFLastErr = time.Time{}, nil
	paperPyMuPDFWarming = false
	paperPyMuPDFStateMu.Unlock()

	paperDataDirPyMuPDFMu.Lock()
	prevLocalCache := paperDataDirPyMuPDFCache
	paperDataDirPyMuPDFCache = map[string]paperDataDirPyMuPDFCacheEntry{}
	paperDataDirPyMuPDFMu.Unlock()

	prevEnsureRuntime := paperPyMuPDFEnsureSharedRuntime
	prevEnsurePrivate := paperPyMuPDEEnsurePrivateEnv
	prevAllow := paperPyMuPDFAllowInstall
	prevProbe := paperPyMuPDFProbe

	t.Cleanup(func() {
		paperRasterMu.Lock()
		paperRasterCached, paperRasterProbedAt = prevCache, prevProbed
		paperRasterMu.Unlock()
		paperPyMuPDFStateMu.Lock()
		paperPyMuPDFRetryAt, paperPyMuPDFLastErr = prevRetryAt, prevLastErr
		paperPyMuPDFWarming = false
		paperPyMuPDFStateMu.Unlock()
		paperDataDirPyMuPDFMu.Lock()
		paperDataDirPyMuPDFCache = prevLocalCache
		paperDataDirPyMuPDFMu.Unlock()
		paperPyMuPDFEnsureSharedRuntime = prevEnsureRuntime
		paperPyMuPDEEnsurePrivateEnv = prevEnsurePrivate
		paperPyMuPDFAllowInstall = prevAllow
		paperPyMuPDFProbe = prevProbe
	})
}

func touchFakePython(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("fake-python"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestEnsureFileCompanionPyMuPDFInstallsIntoDataDirAndCaches(t *testing.T) {
	resetPyMuPDFStateForTest(t)
	dataDir := t.TempDir()

	plan, err := pyenv.PlanSharedPythonRuntime(dataDir, dataDirPyMuPDFSpec())
	if err != nil {
		t.Fatal(err)
	}

	var installs int32
	paperPyMuPDFAllowInstall = func() bool { return true }
	paperPyMuPDFEnsureSharedRuntime = func(gotDataDir string, spec pyenv.SharedPythonRuntimeSpec, usedBy string, emit pyenv.ProgressFunc) (pyenv.SharedPythonRuntimePlan, error) {
		atomic.AddInt32(&installs, 1)
		if gotDataDir != dataDir {
			t.Errorf("install dataDir = %q, want %q", gotDataDir, dataDir)
		}
		if len(spec.Packages) != 1 || spec.Packages[0] != "pymupdf" {
			t.Errorf("install packages = %v, want [pymupdf]", spec.Packages)
		}
		touchFakePython(t, plan.PythonPath)
		return plan, nil
	}
	paperPyMuPDFProbe = func(ctx context.Context, python string, seen map[string]bool) bool {
		if python != plan.PythonPath {
			return false
		}
		_, statErr := os.Stat(plan.PythonPath)
		return statErr == nil
	}

	got, err := ensureFileCompanionPyMuPDF(context.Background(), dataDir)
	if err != nil {
		t.Fatalf("ensure failed: %v", err)
	}
	if got != plan.PythonPath {
		t.Fatalf("python = %q, want dataDir runtime %q", got, plan.PythonPath)
	}
	got2, err := ensureFileCompanionPyMuPDF(context.Background(), dataDir)
	if err != nil || got2 != plan.PythonPath {
		t.Fatalf("second ensure = %q, %v", got2, err)
	}
	if n := atomic.LoadInt32(&installs); n != 1 {
		t.Fatalf("install ran %d times, want 1 (cached)", n)
	}
	if eng := paperRasterEngines().python; eng != plan.PythonPath {
		t.Fatalf("paperRasterEngines python = %q, want cached %q", eng, plan.PythonPath)
	}
}

func TestEnsureFileCompanionPyMuPDFReusesExistingDataDirRuntimeWithoutInstall(t *testing.T) {
	resetPyMuPDFStateForTest(t)
	dataDir := t.TempDir()

	envRoot := filepath.Join(dataDir, "runtimes", "python", "envs", "sha256-existing")
	venvDir := filepath.Join(envRoot, ".venv")
	pyPath := filepath.Join(venvDir, "bin", "python")
	if runtime.GOOS == "windows" {
		pyPath = filepath.Join(venvDir, "Scripts", "python.exe")
	}
	touchFakePython(t, pyPath)
	lockData, _ := json.Marshal(map[string]interface{}{
		"schema":      "maclaw.python_runtime.v1",
		"id":          "sha256-existing",
		"status":      "ready",
		"packages":    []string{"pymupdf"},
		"python_path": pyPath,
		"env_dir":     venvDir,
	})
	if err := os.WriteFile(filepath.Join(envRoot, "runtime.lock.json"), lockData, 0o644); err != nil {
		t.Fatal(err)
	}

	paperPyMuPDFAllowInstall = func() bool { return true }
	paperPyMuPDFProbe = func(ctx context.Context, python string, seen map[string]bool) bool {
		return python == pyPath
	}
	paperPyMuPDFEnsureSharedRuntime = func(string, pyenv.SharedPythonRuntimeSpec, string, pyenv.ProgressFunc) (pyenv.SharedPythonRuntimePlan, error) {
		t.Fatal("install must not run when an existing dataDir runtime already has pymupdf")
		return pyenv.SharedPythonRuntimePlan{}, nil
	}

	got, err := ensureFileCompanionPyMuPDF(context.Background(), dataDir)
	if err != nil || got != pyPath {
		t.Fatalf("ensure = %q, %v; want existing %q", got, err, pyPath)
	}
}

func TestEnsureFileCompanionPyMuPDFFailureCooldownAvoidsInstallLoop(t *testing.T) {
	resetPyMuPDFStateForTest(t)
	dataDir := t.TempDir()

	paperPyMuPDFAllowInstall = func() bool { return true }
	paperPyMuPDFProbe = func(context.Context, string, map[string]bool) bool { return false }
	var installs int32
	paperPyMuPDFEnsureSharedRuntime = func(string, pyenv.SharedPythonRuntimeSpec, string, pyenv.ProgressFunc) (pyenv.SharedPythonRuntimePlan, error) {
		atomic.AddInt32(&installs, 1)
		return pyenv.SharedPythonRuntimePlan{}, errors.New("network unreachable")
	}

	_, err1 := ensureFileCompanionPyMuPDF(context.Background(), dataDir)
	_, err2 := ensureFileCompanionPyMuPDF(context.Background(), dataDir)
	if err1 == nil || err2 == nil || !strings.Contains(err2.Error(), "network unreachable") {
		t.Fatalf("errors = %v / %v, want install failure", err1, err2)
	}
	if n := atomic.LoadInt32(&installs); n != 1 {
		t.Fatalf("install ran %d times during cooldown, want 1", n)
	}
}

func TestEnsureFileCompanionPyMuPDFDisabledInTestsByDefault(t *testing.T) {
	resetPyMuPDFStateForTest(t)
	if _, err := ensureFileCompanionPyMuPDF(context.Background(), t.TempDir()); err == nil {
		t.Fatal("auto-install must stay off in unit tests unless explicitly enabled")
	}
}

func TestPaperPythonSkipsWindowsAppsStoreStub(t *testing.T) {
	stub := `C:\Users\yuton\AppData\Local\Microsoft\WindowsApps\python.exe`
	if !paperPythonSkipsProbe(stub) {
		t.Fatalf("WindowsApps stub %q must not be executed", stub)
	}
}

func TestFileCompanionRenderPDFPagePNGInvokesEnsureCallbackWhenNoPython(t *testing.T) {
	resetPyMuPDFStateForTest(t)
	prevNative := fileCompanionNativePDFRender
	fileCompanionNativePDFRender = nil
	t.Cleanup(func() { fileCompanionNativePDFRender = prevNative })

	calls := 0
	out := filepath.Join(t.TempDir(), "out.png")
	err := fileCompanionRenderPDFPagePNG(context.Background(), "paper.pdf", out, 1, 140, func() (string, error) {
		calls++
		return "", errors.New("install failed")
	})
	if !errors.Is(err, errNoRasterEngine) {
		t.Fatalf("err = %v, want errNoRasterEngine", err)
	}
	if calls != 1 {
		t.Fatalf("ensure callback called %d times, want 1", calls)
	}
}

// Opt-in real provisioning check (downloads pymupdf into a fresh dataDir):
// MACLAW_TEST_PYMUPDF_INSTALL=1 go test ./guiapp -run TestFileCompanionPyMuPDFRealInstallAndClip
func TestFileCompanionPyMuPDFRealInstallAndClip(t *testing.T) {
	if os.Getenv("MACLAW_TEST_PYMUPDF_INSTALL") != "1" {
		t.Skip("set MACLAW_TEST_PYMUPDF_INSTALL=1 to run real pymupdf provisioning")
	}
	font := `C:\Windows\Fonts\arial.ttf`
	if _, err := os.Stat(font); err != nil {
		t.Skip("no arial font")
	}
	resetPyMuPDFStateForTest(t)
	paperPyMuPDFAllowInstall = func() bool { return true }

	dataDir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), paperPyMuPDFToolBudget)
	defer cancel()
	python, err := ensureFileCompanionPyMuPDF(ctx, dataDir)
	if err != nil {
		t.Fatalf("real pymupdf provisioning failed: %v", err)
	}
	if !strings.HasPrefix(strings.ToLower(python), strings.ToLower(dataDir)) {
		t.Fatalf("python %q is not under dataDir %q", python, dataDir)
	}

	pdfPath := filepath.Join(t.TempDir(), "vector.pdf")
	writePaperPDFFigureThenCaption(t, pdfPath, font)
	clips, err := fileCompanionClipPageFigures(context.Background(), pdfPath, filepath.Join(t.TempDir(), "clips"), 1, 120, "")
	if err != nil || len(clips) == 0 {
		t.Fatalf("clip after auto-install failed: clips=%d err=%v", len(clips), err)
	}
	if info, err := os.Stat(clips[0].path); err != nil || info.Size() < paperFigureMinBytes {
		t.Fatalf("clipped figure not written properly: info=%v err=%v", info, err)
	}

	fullPNG := filepath.Join(t.TempDir(), "page.png")
	if err := fileCompanionRenderPDFPagePNG(context.Background(), pdfPath, fullPNG, 1, 120, nil); err != nil {
		t.Fatalf("full page render after auto-install failed: %v", err)
	}
}

func TestEnsureFileCompanionPyMuPDFReturnsInsteadOfHangingWhenInstallPanics(t *testing.T) {
	resetPyMuPDFStateForTest(t)
	paperPyMuPDFAllowInstall = func() bool { return true }
	paperPyMuPDFProbe = func(context.Context, string, map[string]bool) bool { return false }
	paperPyMuPDFEnsureSharedRuntime = func(string, pyenv.SharedPythonRuntimeSpec, string, pyenv.ProgressFunc) (pyenv.SharedPythonRuntimePlan, error) {
		panic("boom")
	}

	done := make(chan error, 1)
	go func() {
		_, err := ensureFileCompanionPyMuPDF(context.Background(), t.TempDir())
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "panicked") {
			t.Fatalf("err = %v, want panic reported as error", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ensureFileCompanionPyMuPDF hung after install panic")
	}
}
