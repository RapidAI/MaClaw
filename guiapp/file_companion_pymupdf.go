package guiapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/pyenv"
)

const (
	paperPyMuPDFToolBudget    = 4 * time.Minute
	paperPyMuPDFRetryCooldown = 2 * time.Minute
	paperPyMuPDFWarmRetryTTL  = 45 * time.Second
	paperPyMuPDFLocalCacheTTL = 5 * time.Minute
	paperPyMuPDFRuntimeUsedBy = "file-companion"
	paperPyMuPDFRuntimePySpec = ">=3.10,<3.14"
)

var (
	paperPyMuPDFEnsureSharedRuntime = pyenv.EnsureSharedPythonRuntimeWithDataDir
	paperPyMuPDEEnsurePrivateEnv    = pyenv.EnsureEnvironment
	paperPyMuPDFAllowInstall        = func() bool { return !testing.Testing() }
	paperPyMuPDFProbe               = probePyMuPDF

	paperPyMuPDFStateMu  sync.Mutex
	paperPyMuPDFInFlight *paperPyMuPDFInstallCall
	paperPyMuPDFRetryAt  time.Time
	paperPyMuPDFLastErr  error
	paperPyMuPDFWarming  bool

	paperDataDirPyMuPDFMu    sync.Mutex
	paperDataDirPyMuPDFCache = map[string]paperDataDirPyMuPDFCacheEntry{}
)

type paperPyMuPDFInstallCall struct {
	done   chan struct{}
	python string
	err    error
}

type paperPyMuPDFRuntimeLock struct {
	ID         string   `json:"id"`
	Status     string   `json:"status"`
	Packages   []string `json:"packages"`
	PythonPath string   `json:"python_path"`
}

type paperDataDirPyMuPDFCacheEntry struct {
	python    string
	checkedAt time.Time
}

func dataDirPyMuPDFSpec() pyenv.SharedPythonRuntimeSpec {
	return pyenv.SharedPythonRuntimeSpec{
		Python:   paperPyMuPDFRuntimePySpec,
		Manager:  "uv",
		Packages: []string{"pymupdf"},
	}
}

func runtimeHasPackage(packages []string, want string) bool {
	for _, pkg := range packages {
		name := strings.TrimSpace(pkg)
		if i := strings.IndexAny(name, "=<>!~[ "); i >= 0 {
			name = name[:i]
		}
		if strings.EqualFold(name, want) {
			return true
		}
	}
	return false
}

// findDataDirPyMuPDF looks for an already-installed private Python runtime under
// dataDir that imports pymupdf. It never downloads anything: only runtimes whose
// lock file lists pymupdf (plus this feature's own dedicated runtime) are run.
func findDataDirPyMuPDF(ctx context.Context, dataDir string) string {
	dataDir = strings.TrimSpace(dataDir)
	if dataDir == "" {
		return ""
	}
	paperDataDirPyMuPDFMu.Lock()
	cached, ok := paperDataDirPyMuPDFCache[dataDir]
	paperDataDirPyMuPDFMu.Unlock()
	if ok && time.Since(cached.checkedAt) < paperPyMuPDFLocalCacheTTL {
		if cached.python == "" {
			return ""
		}
		if _, err := os.Stat(cached.python); err == nil {
			return cached.python
		}
		return ""
	}
	python := ""
	seen := map[string]bool{}
	if plan, err := pyenv.PlanSharedPythonRuntime(dataDir, dataDirPyMuPDFSpec()); err == nil {
		if st := plan.PythonPath; st != "" {
			if _, statErr := os.Stat(st); statErr == nil && paperPyMuPDFProbe(ctx, st, seen) {
				python = st
			}
		}
	}
	if python == "" {
		// Read lock files directly instead of pyenv.ListSharedPythonRuntimes,
		// which spawns `python -m pip --version` once per runtime on disk.
		envsDir := filepath.Join(dataDir, "runtimes", "python", "envs")
		entries, _ := os.ReadDir(envsDir)
		for _, entry := range entries {
			if ctx != nil && ctx.Err() != nil {
				break
			}
			if !entry.IsDir() {
				continue
			}
			envRoot := filepath.Join(envsDir, entry.Name())
			raw, readErr := os.ReadFile(filepath.Join(envRoot, "runtime.lock.json"))
			if readErr != nil {
				continue
			}
			var lock paperPyMuPDFRuntimeLock
			if json.Unmarshal(raw, &lock) != nil {
				continue
			}
			if lock.ID != "" && lock.ID != entry.Name() {
				continue
			}
			if !strings.EqualFold(lock.Status, "ready") || !runtimeHasPackage(lock.Packages, "pymupdf") {
				continue
			}
			pyPath := strings.TrimSpace(lock.PythonPath)
			if pyPath == "" {
				pyPath = filepath.Join(envRoot, ".venv", "Scripts", "python.exe")
				if runtime.GOOS != "windows" {
					pyPath = filepath.Join(envRoot, ".venv", "bin", "python")
				}
			}
			if info, statErr := os.Stat(pyPath); statErr != nil || info.IsDir() {
				continue
			}
			if paperPyMuPDFProbe(ctx, pyPath, seen) {
				python = pyPath
				break
			}
		}
	}
	paperDataDirPyMuPDFMu.Lock()
	paperDataDirPyMuPDFCache[dataDir] = paperDataDirPyMuPDFCacheEntry{python: python, checkedAt: time.Now()}
	paperDataDirPyMuPDFMu.Unlock()
	return python
}

func notePaperPyMuPDFPython(python string) {
	python = strings.TrimSpace(python)
	if python == "" {
		return
	}
	paperRasterMu.Lock()
	paperRasterCached.python = python
	paperRasterMu.Unlock()
	paperPyMuPDFStateMu.Lock()
	paperPyMuPDFLastErr = nil
	paperPyMuPDFRetryAt = time.Time{}
	paperPyMuPDFStateMu.Unlock()
	paperDataDirPyMuPDFMu.Lock()
	for dir := range paperDataDirPyMuPDFCache {
		delete(paperDataDirPyMuPDFCache, dir)
	}
	paperDataDirPyMuPDFMu.Unlock()
}

func cachedPaperPyMuPDFPython() string {
	paperRasterMu.Lock()
	defer paperRasterMu.Unlock()
	return paperRasterCached.python
}

// invalidatePaperPyMuPDFPython drops a cached python whose render/crop failed
// at runtime (binary still on disk, package broken) so the next ensure re-probes
// and can rebuild it instead of reusing it for the rest of the process.
func invalidatePaperPyMuPDFPython(python string) {
	paperRasterMu.Lock()
	if python == "" || paperRasterCached.python == python {
		paperRasterCached.python = ""
	}
	paperRasterMu.Unlock()
	paperPyMuPDFStateMu.Lock()
	paperPyMuPDFRetryAt = time.Time{}
	paperPyMuPDFLastErr = nil
	paperPyMuPDFStateMu.Unlock()
	paperDataDirPyMuPDFMu.Lock()
	for dir := range paperDataDirPyMuPDFCache {
		delete(paperDataDirPyMuPDFCache, dir)
	}
	paperDataDirPyMuPDFMu.Unlock()
}

// ensureFileCompanionPyMuPDF returns a Python that imports pymupdf, reusing a
// private Python runtime under dataDir and installing pymupdf into dataDir when
// missing. callerCtx bounds how long the caller waits; an install already under
// way still finishes in the background and caches its result for the next call.
func ensureFileCompanionPyMuPDF(callerCtx context.Context, dataDir string) (string, error) {
	if callerCtx != nil && callerCtx.Err() != nil {
		return "", callerCtx.Err()
	}
	if python := cachedPaperPyMuPDFPython(); python != "" {
		if _, err := os.Stat(python); err == nil {
			return python, nil
		}
		paperRasterMu.Lock()
		if paperRasterCached.python == python {
			paperRasterCached.python = ""
		}
		paperRasterMu.Unlock()
	}
	dataDir = strings.TrimSpace(dataDir)
	if dataDir == "" {
		return "", errors.New("dataDir is empty")
	}
	if local := findDataDirPyMuPDF(callerCtx, dataDir); local != "" {
		notePaperPyMuPDFPython(local)
		return local, nil
	}

	paperPyMuPDFStateMu.Lock()
	if call := paperPyMuPDFInFlight; call != nil {
		paperPyMuPDFStateMu.Unlock()
		return waitPaperPyMuPDFInstall(callerCtx, call)
	}
	if cached := cachedPaperPyMuPDFPython(); cached != "" {
		if _, err := os.Stat(cached); err == nil {
			paperPyMuPDFStateMu.Unlock()
			return cached, nil
		}
	}
	if !paperPyMuPDFAllowInstall() {
		paperPyMuPDFStateMu.Unlock()
		return "", errors.New("pdf pymupdf auto-install is disabled in this environment")
	}
	if !paperPyMuPDFRetryAt.IsZero() && time.Now().Before(paperPyMuPDFRetryAt) && paperPyMuPDFLastErr != nil {
		err := paperPyMuPDFLastErr
		paperPyMuPDFStateMu.Unlock()
		return "", err
	}
	call := &paperPyMuPDFInstallCall{done: make(chan struct{})}
	paperPyMuPDFInFlight = call
	paperPyMuPDFStateMu.Unlock()

	go runPaperPyMuPDFInstall(dataDir, call)
	return waitPaperPyMuPDFInstall(callerCtx, call)
}

func waitPaperPyMuPDFInstall(callerCtx context.Context, call *paperPyMuPDFInstallCall) (string, error) {
	select {
	case <-call.done:
		return call.python, call.err
	case <-callerDone(callerCtx):
		return "", callerErr(callerCtx)
	}
}

func runPaperPyMuPDFInstall(dataDir string, call *paperPyMuPDFInstallCall) {
	defer func() {
		if r := recover(); r != nil {
			call.python, call.err = "", fmt.Errorf("pymupdf runtime install panicked: %v", r)
		}
		// Record the outcome here, not in the waiting caller: a caller that
		// timed out must not leave a failed or finished install unrecorded.
		if call.err != nil {
			paperPyMuPDFStateMu.Lock()
			paperPyMuPDFLastErr = call.err
			paperPyMuPDFRetryAt = time.Now().Add(paperPyMuPDFRetryCooldown)
			paperPyMuPDFStateMu.Unlock()
		} else {
			notePaperPyMuPDFPython(call.python)
		}
		paperPyMuPDFStateMu.Lock()
		if paperPyMuPDFInFlight == call {
			paperPyMuPDFInFlight = nil
		}
		paperPyMuPDFStateMu.Unlock()
		close(call.done)
	}()
	call.python, call.err = installDataDirPyMuPDFRuntime(dataDir)
}

func ensurePyMuPDFSharedRuntimeOnce(dataDir string, spec pyenv.SharedPythonRuntimeSpec) (string, pyenv.SharedPythonRuntimePlan, error) {
	plan, err := paperPyMuPDFEnsureSharedRuntime(dataDir, spec, paperPyMuPDFRuntimeUsedBy, nil)
	if err != nil {
		return "", plan, err
	}
	if strings.TrimSpace(plan.PythonPath) == "" {
		return "", plan, errors.New("pymupdf runtime has no python path")
	}
	seen := map[string]bool{}
	if !paperPyMuPDFProbe(context.Background(), plan.PythonPath, seen) {
		return "", plan, errPyMuPDFImportCheck
	}
	return plan.PythonPath, plan, nil
}

var errPyMuPDFImportCheck = errors.New("pymupdf runtime failed import check")

func installDataDirPyMuPDFRuntime(dataDir string) (string, error) {
	if !paperPyMuPDFAllowInstall() {
		return "", errors.New("python/uv runtime missing and auto-install disabled")
	}
	if st := pyenv.Detect(); !st.Available || !st.UVAvailable {
		ensured := paperPyMuPDEEnsurePrivateEnv(nil)
		if ensured.Error != "" {
			return "", fmt.Errorf("private python runtime preparation failed: %s", ensured.Error)
		}
	}
	python, plan, firstErr := ensurePyMuPDFSharedRuntimeOnce(dataDir, dataDirPyMuPDFSpec())
	if errors.Is(firstErr, errPyMuPDFImportCheck) && plan.EnvDir != "" {
		// pyenv trusts a lock file marked "ready" and python.exe on disk. If the
		// venv still cannot import pymupdf (partial/corrupt package), rebuilding
		// that venv from scratch is what repairs it.
		if removeErr := os.RemoveAll(plan.EnvDir); removeErr == nil {
			python, _, firstErr = ensurePyMuPDFSharedRuntimeOnce(dataDir, dataDirPyMuPDFSpec())
		}
	}
	if firstErr == nil {
		return python, nil
	}
	// Default PyPI unreachable from some networks: retry once against a public
	// mirror before giving up and entering the failure cooldown.
	mirrorSpec := dataDirPyMuPDFSpec()
	mirrorSpec.IndexURLs = []string{paperPyMuPDFChinaMirrorIndex}
	if mirrorPython, _, mirrorErr := ensurePyMuPDFSharedRuntimeOnce(dataDir, mirrorSpec); mirrorErr == nil {
		return mirrorPython, nil
	} else {
		return "", fmt.Errorf("pymupdf install failed (%s); mirror retry failed (%s)",
			shortPyMuPDFInstallErr(firstErr), shortPyMuPDFInstallErr(mirrorErr))
	}
}

const paperPyMuPDFChinaMirrorIndex = "https://pypi.tuna.tsinghua.edu.cn/simple"

func shortPyMuPDFInstallErr(err error) string {
	if err == nil {
		return ""
	}
	msg := strings.Join(strings.Fields(err.Error()), " ")
	runes := []rune(msg)
	if len(runes) > 120 {
		return string(runes[:120]) + "…"
	}
	return msg
}

func shortPyMuPDFStderr(raw []byte) string {
	msg := strings.Join(strings.Fields(string(raw)), " ")
	runes := []rune(msg)
	if len(runes) > 200 {
		// Python tracebacks put the exception class and message last.
		return "…" + string(runes[len(runes)-200:])
	}
	return msg
}

func shortFileCompanionRenderErr(err error) string {
	if err == nil {
		return ""
	}
	msg := strings.Join(strings.Fields(err.Error()), " ")
	runes := []rune(msg)
	if len(runes) > 200 {
		return string(runes[:200]) + "…"
	}
	return msg
}

func callerDone(ctx context.Context) <-chan struct{} {
	if ctx == nil {
		return nil
	}
	return ctx.Done()
}

func callerErr(ctx context.Context) error {
	if ctx == nil {
		return errors.New("context canceled")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return context.Canceled
}

// (a *App) fileCompanionEnsurePyMuPDF prepares or reuses the dataDir private
// pymupdf runtime for an interactive tool call, giving the first-time install
// its own budget so the page-render budget below stays fresh.
func (a *App) fileCompanionEnsurePyMuPDF() (string, error) {
	if a == nil {
		return "", errors.New("app unavailable")
	}
	pyenv.SetUseChinaMirror(normalizeAppLanguageKind(a.GetCurrentLanguage()).IsChinese())
	ctx, cancel := context.WithTimeout(context.Background(), paperPyMuPDFToolBudget)
	defer cancel()
	return ensureFileCompanionPyMuPDF(ctx, a.GetDataDir())
}

// (a *App) warmFileCompanionPyMuPDF starts a one-shot background preparation of
// the dataDir pymupdf runtime when a PDF with vector figures is being read.
// Passive turns never block on the install and never fail because of it.
func (a *App) warmFileCompanionPyMuPDF() {
	if a == nil || !paperPyMuPDFAllowInstall() {
		return
	}
	if cachedPaperPyMuPDFPython() != "" || strings.TrimSpace(a.GetDataDir()) == "" {
		return
	}
	paperPyMuPDFStateMu.Lock()
	if paperPyMuPDFWarming {
		paperPyMuPDFStateMu.Unlock()
		return
	}
	paperPyMuPDFWarming = true
	paperPyMuPDFStateMu.Unlock()
	go func() {
		defer func() {
			paperPyMuPDFStateMu.Lock()
			paperPyMuPDFWarming = false
			paperPyMuPDFStateMu.Unlock()
		}()
		_, _ = a.fileCompanionEnsurePyMuPDF()
	}()
}
