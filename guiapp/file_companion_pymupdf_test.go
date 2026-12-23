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

	// Never let a unit test reach real private Python/uv downloads.
	paperPyMuPDEEnsurePrivateEnv = func(pyenv.ProgressFunc) pyenv.Status { return pyenv.Status{} }

	t.Cleanup(func() {
		paperPyMuPDFStateMu.Lock()
		call := paperPyMuPDFInFlight
		paperPyMuPDFStateMu.Unlock()
		if call != nil {
			select {
			case <-call.done:
			case <-time.After(10 * time.Second):
			}
		}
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
	var defaultInstalls, mirrorInstalls int32
	paperPyMuPDFEnsureSharedRuntime = func(_ string, spec pyenv.SharedPythonRuntimeSpec, _ string, _ pyenv.ProgressFunc) (pyenv.SharedPythonRuntimePlan, error) {
		if len(spec.IndexURLs) == 0 {
			atomic.AddInt32(&defaultInstalls, 1)
		} else {
			atomic.AddInt32(&mirrorInstalls, 1)
		}
		return pyenv.SharedPythonRuntimePlan{}, errors.New("network unreachable")
	}

	_, err1 := ensureFileCompanionPyMuPDF(context.Background(), dataDir)
	_, err2 := ensureFileCompanionPyMuPDF(context.Background(), dataDir)
	if err1 == nil || err2 == nil || !strings.Contains(err2.Error(), "network unreachable") {
		t.Fatalf("errors = %v / %v, want install failure", err1, err2)
	}
	if n := atomic.LoadInt32(&defaultInstalls); n != 1 {
		t.Fatalf("default install ran %d times during cooldown, want 1", n)
	}
	if n := atomic.LoadInt32(&mirrorInstalls); n != 1 {
		t.Fatalf("mirror fallback ran %d times for one failed attempt, want 1", n)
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

func TestFileCompanionToolRenderPageAutoPreparesWithoutPipHint(t *testing.T) {
	resetPyMuPDFStateForTest(t)
	prevNative := fileCompanionNativePDFRender
	fileCompanionNativePDFRender = nil
	t.Cleanup(func() { fileCompanionNativePDFRender = prevNative })

	app := &App{testHomeDir: t.TempDir()}
	app.seedFileCompanionPaths(nil)
	pdfPath := filepath.Join(t.TempDir(), "paper.pdf")
	writePaperPDFWithFigures(t, pdfPath)
	_, doc := seedCompanionTestFileAt(t, app, pdfPath)
	userID := "file-companion:" + doc.SessionID
	canonical, err := fileCompanionCanonicalPath(pdfPath)
	if err != nil {
		t.Fatal(err)
	}

	paperPyMuPDFAllowInstall = func() bool { return true }
	paperPyMuPDFProbe = func(context.Context, string, map[string]bool) bool { return false }
	var defaultInstalls int32
	paperPyMuPDFEnsureSharedRuntime = func(_ string, spec pyenv.SharedPythonRuntimeSpec, _ string, _ pyenv.ProgressFunc) (pyenv.SharedPythonRuntimePlan, error) {
		if len(spec.IndexURLs) == 0 {
			atomic.AddInt32(&defaultInstalls, 1)
		}
		return pyenv.SharedPythonRuntimePlan{}, errors.New("offline unit test failure")
	}

	text, ok := app.fileCompanionToolRenderPage(userID, canonical, map[string]interface{}{"page": 1, "figure": 1})
	if ok || !strings.Contains(text, "自动安装未完成") || !strings.Contains(text, "不要换页码或图号反复重试") || strings.Contains(text, "pip install") {
		t.Fatalf("crop failure text = %q ok=%v", text, ok)
	}
	text, ok = app.fileCompanionToolRenderPage(userID, canonical, map[string]interface{}{"page": 1, "full": true})
	if ok || !strings.Contains(text, "自动安装未完成") || !strings.Contains(text, "无需用户手动安装") || strings.Contains(text, "pip install") {
		t.Fatalf("full failure text = %q ok=%v", text, ok)
	}
	if n := atomic.LoadInt32(&defaultInstalls); n != 1 {
		t.Fatalf("default install ran %d times across crop+full failures during cooldown, want 1", n)
	}
}

func TestEnsureFileCompanionPyMuPDFTimeoutCallerStillSharesAndRecordsInstall(t *testing.T) {
	resetPyMuPDFStateForTest(t)
	paperPyMuPDFAllowInstall = func() bool { return true }
	paperPyMuPDFProbe = func(context.Context, string, map[string]bool) bool { return false }

	release := make(chan struct{})
	var installs int32
	paperPyMuPDFEnsureSharedRuntime = func(_ string, spec pyenv.SharedPythonRuntimeSpec, _ string, _ pyenv.ProgressFunc) (pyenv.SharedPythonRuntimePlan, error) {
		if len(spec.IndexURLs) == 0 {
			atomic.AddInt32(&installs, 1)
		}
		<-release
		return pyenv.SharedPythonRuntimePlan{}, errors.New("late install failure")
	}

	dataDir := t.TempDir()
	shortCtx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := ensureFileCompanionPyMuPDF(shortCtx, dataDir)
	if err == nil {
		t.Fatal("first short caller should have timed out")
	}

	done2 := make(chan error, 1)
	go func() {
		_, err2 := ensureFileCompanionPyMuPDF(context.Background(), dataDir)
		done2 <- err2
	}()
	time.Sleep(50 * time.Millisecond)
	if n := atomic.LoadInt32(&installs); n != 1 {
		t.Fatalf("installs while first still running = %d, want exactly 1 shared install", n)
	}
	close(release)
	select {
	case err2 := <-done2:
		if err2 == nil || !strings.Contains(err2.Error(), "late install failure") {
			t.Fatalf("second caller error = %v, want late install failure", err2)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("second caller did not receive in-flight install result")
	}

	// Failure cooldown must have been recorded by the install goroutine even
	// though the first caller had already timed out.
	_, err3 := ensureFileCompanionPyMuPDF(context.Background(), dataDir)
	if err3 == nil || !strings.Contains(err3.Error(), "late install failure") {
		t.Fatalf("cooldown error = %v, want late install failure", err3)
	}
	if n := atomic.LoadInt32(&installs); n != 1 {
		t.Fatalf("installs after cooldown = %d, want 1", n)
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
	if err := fileCompanionRenderPDFPagePNG(context.Background(), pdfPath, fullPNG, 1, 120); err != nil {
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

	dataDir := t.TempDir()
	done := make(chan error, 1)
	go func() {
		_, err := ensureFileCompanionPyMuPDF(context.Background(), dataDir)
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

func TestInstallDataDirPyMuPDFRuntimeRepairsBrokenVenvAndMirrorFallback(t *testing.T) {
	t.Run("rebuilds venv when ready lock fails import", func(t *testing.T) {
		resetPyMuPDFStateForTest(t)
		dataDir := t.TempDir()
		plan, err := pyenv.PlanSharedPythonRuntime(dataDir, dataDirPyMuPDFSpec())
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(plan.EnvDir, 0o755); err != nil {
			t.Fatal(err)
		}
		touchFakePython(t, plan.PythonPath)

		paperPyMuPDFAllowInstall = func() bool { return true }
		var defaultCalls, mirrorCalls int32
		paperPyMuPDFEnsureSharedRuntime = func(_ string, spec pyenv.SharedPythonRuntimeSpec, _ string, _ pyenv.ProgressFunc) (pyenv.SharedPythonRuntimePlan, error) {
			if len(spec.IndexURLs) > 0 {
				atomic.AddInt32(&mirrorCalls, 1)
				return pyenv.SharedPythonRuntimePlan{}, errors.New("mirror should not run when rebuild succeeded")
			}
			n := atomic.AddInt32(&defaultCalls, 1)
			if n == 2 {
				if _, statErr := os.Stat(plan.EnvDir); !os.IsNotExist(statErr) {
					t.Errorf("broken venv dir was not removed before rebuild")
				}
			}
			touchFakePython(t, plan.PythonPath)
			return plan, nil
		}
		var probes int32
		paperPyMuPDFProbe = func(context.Context, string, map[string]bool) bool {
			return atomic.AddInt32(&probes, 1) > 1
		}

		got, err := installDataDirPyMuPDFRuntime(dataDir)
		if err != nil || got != plan.PythonPath {
			t.Fatalf("rebuild ensure = %q, %v", got, err)
		}
		if atomic.LoadInt32(&defaultCalls) != 2 || atomic.LoadInt32(&mirrorCalls) != 0 {
			t.Fatalf("calls default=%d mirror=%d, want 2 and 0", atomic.LoadInt32(&defaultCalls), atomic.LoadInt32(&mirrorCalls))
		}
	})

	t.Run("network failure tries mirror without wiping venv", func(t *testing.T) {
		resetPyMuPDFStateForTest(t)
		dataDir := t.TempDir()
		plan, err := pyenv.PlanSharedPythonRuntime(dataDir, dataDirPyMuPDFSpec())
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(plan.EnvDir, 0o755); err != nil {
			t.Fatal(err)
		}

		paperPyMuPDFAllowInstall = func() bool { return true }
		var defaultCalls, mirrorCalls int32
		paperPyMuPDFEnsureSharedRuntime = func(_ string, spec pyenv.SharedPythonRuntimeSpec, _ string, _ pyenv.ProgressFunc) (pyenv.SharedPythonRuntimePlan, error) {
			if len(spec.IndexURLs) == 0 {
				atomic.AddInt32(&defaultCalls, 1)
				return pyenv.SharedPythonRuntimePlan{}, errors.New("pypi connection reset")
			}
			atomic.AddInt32(&mirrorCalls, 1)
			if spec.IndexURLs[0] != paperPyMuPDFChinaMirrorIndex {
				t.Errorf("mirror index = %v", spec.IndexURLs)
			}
			touchFakePython(t, plan.PythonPath)
			return plan, nil
		}
		paperPyMuPDFProbe = func(context.Context, string, map[string]bool) bool { return true }

		got, err := installDataDirPyMuPDFRuntime(dataDir)
		if err != nil || got != plan.PythonPath {
			t.Fatalf("mirror ensure = %q, %v", got, err)
		}
		if atomic.LoadInt32(&defaultCalls) != 1 || atomic.LoadInt32(&mirrorCalls) != 1 {
			t.Fatalf("calls default=%d mirror=%d, want 1 and 1", atomic.LoadInt32(&defaultCalls), atomic.LoadInt32(&mirrorCalls))
		}
		if _, statErr := os.Stat(plan.EnvDir); statErr != nil {
			t.Fatalf("network failure must not wipe venv: %v", statErr)
		}
	})
}

func TestInvalidatePaperPyMuPDFPythonClearsCaches(t *testing.T) {
	resetPyMuPDFStateForTest(t)
	notePaperPyMuPDFPython(filepath.Join(t.TempDir(), "python.exe"))
	if cachedPaperPyMuPDFPython() == "" {
		t.Fatal("expected python cached")
	}
	invalidatePaperPyMuPDFPython(cachedPaperPyMuPDFPython())
	if cachedPaperPyMuPDFPython() != "" {
		t.Fatal("invalidate did not clear cached python")
	}
}
