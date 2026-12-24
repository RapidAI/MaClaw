package guiapp

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func createValidTestCache(t *testing.T, home string) (*App, *EnvCheckCache) {
	t.Helper()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	app := &App{testHomeDir: home}
	binDir := filepath.Join(home, "mock-bins")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		t.Fatal(err)
	}

	writeFile := func(name, content string) string {
		p := filepath.Join(binDir, name)
		if err := os.WriteFile(p, []byte(content), 0755); err != nil {
			t.Fatal(err)
		}
		return p
	}

	nodePath := writeFile("node.bin", "fake-node-v24")
	pyPath := writeFile("python.bin", "fake-python-3.12")
	uvPath := writeFile("uv.bin", "fake-uv-0.7")
	venvPyPath := writeFile("venv-python.bin", "fake-venv-python")
	venvCfgPath := writeFile("pyvenv.cfg", "home = /mock\n")

	comps := make(map[string]CachedComponent, 5)
	for key, p := range map[string]string{
		"node":        nodePath,
		"python":      pyPath,
		"uv":          uvPath,
		"venv_python": venvPyPath,
		"venv_cfg":    venvCfgPath,
	} {
		meta, ok := statCachedComponent(p, "", true)
		if !ok {
			t.Fatalf("statCachedComponent(%s) failed", key)
		}
		comps[key] = meta
	}

	cache := &EnvCheckCache{
		Version:    envCheckCacheVersion,
		GOOS:       runtime.GOOS,
		GOARCH:     runtime.GOARCH,
		Components: comps,
	}
	if err := app.saveEnvCheckCache(cache); err != nil {
		t.Fatalf("saveEnvCheckCache() error = %v", err)
	}
	return app, cache
}

func TestEnvCheckCacheRoundTripAndFastHit(t *testing.T) {
	app, _ := createValidTestCache(t, t.TempDir())

	eval := app.evaluateEnvCheckCache()
	if !eval.Valid || eval.Refreshed || eval.NeedNode || eval.NeedPython {
		t.Fatalf("evaluateEnvCheckCache() = %+v, want Valid=true Refreshed=false NeedNode=false NeedPython=false", eval)
	}
	if eval.Cache == nil || len(eval.Cache.Components) != 5 {
		t.Fatalf("loaded cache = %+v, want 5 components", eval.Cache)
	}
}

func TestEnvCheckCacheDetectsMissingComponentForTargetedRepair(t *testing.T) {
	t.Run("missing venv_cfg repairs only python", func(t *testing.T) {
		app, cache := createValidTestCache(t, t.TempDir())
		if err := os.Remove(cache.Components["venv_cfg"].Path); err != nil {
			t.Fatal(err)
		}

		eval := app.evaluateEnvCheckCache()
		if eval.Valid || !eval.NeedPython || eval.NeedNode {
			t.Fatalf("evaluateEnvCheckCache() = %+v, want Valid=false NeedPython=true NeedNode=false", eval)
		}
		if eval.Cache == nil || eval.Cache.Components["node"].Path == "" {
			t.Fatalf("partial repair lost healthy node metadata from eval.Cache: %+v", eval.Cache)
		}
		if !strings.Contains(eval.Reason, "venv_cfg") {
			t.Fatalf("Reason = %q, want mention of venv_cfg", eval.Reason)
		}
	})

	t.Run("missing node repairs only node", func(t *testing.T) {
		app, cache := createValidTestCache(t, t.TempDir())
		if err := os.Remove(cache.Components["node"].Path); err != nil {
			t.Fatal(err)
		}

		eval := app.evaluateEnvCheckCache()
		if eval.Valid || !eval.NeedNode || eval.NeedPython {
			t.Fatalf("evaluateEnvCheckCache() = %+v, want Valid=false NeedNode=true NeedPython=false", eval)
		}
		if !strings.Contains(eval.Reason, "node") {
			t.Fatalf("Reason = %q, want mention of node", eval.Reason)
		}
	})

	t.Run("missing cache file requests full check", func(t *testing.T) {
		app, _ := createValidTestCache(t, t.TempDir())
		app.invalidateEnvCheckCache()

		eval := app.evaluateEnvCheckCache()
		if eval.Valid || !eval.NeedNode || !eval.NeedPython {
			t.Fatalf("evaluateEnvCheckCache() = %+v, want Valid=false NeedNode=true NeedPython=true", eval)
		}
	})
}

func TestEnvCheckCacheDetectsTamperedNonExecutableBinary(t *testing.T) {
	app, cache := createValidTestCache(t, t.TempDir())

	// Overwrite node with corrupted bytes of a different size.
	if err := os.WriteFile(cache.Components["node"].Path, []byte("corrupted-payload-cannot-execute"), 0755); err != nil {
		t.Fatal(err)
	}

	eval := app.evaluateEnvCheckCache()
	if eval.Valid || !eval.NeedNode || eval.NeedPython {
		t.Fatalf("evaluateEnvCheckCache() = %+v, want Valid=false NeedNode=true NeedPython=false", eval)
	}
	if !strings.Contains(eval.Reason, "node corrupted") {
		t.Fatalf("Reason = %q, want 'node corrupted'", eval.Reason)
	}
}

func TestEnvCheckCacheDetectsTamperedPyvenvCfg(t *testing.T) {
	app, cache := createValidTestCache(t, t.TempDir())

	// Overwrite pyvenv.cfg with corrupted contents (different size/mtime).
	if err := os.WriteFile(cache.Components["venv_cfg"].Path, []byte("home = /nonexistent/broken\n"), 0644); err != nil {
		t.Fatal(err)
	}

	eval := app.evaluateEnvCheckCache()
	if eval.Valid || !eval.NeedPython || eval.NeedNode {
		t.Fatalf("evaluateEnvCheckCache() = %+v, want Valid=false NeedPython=true NeedNode=false", eval)
	}
	if !strings.Contains(eval.Reason, "venv_cfg") {
		t.Fatalf("Reason = %q, want mention of venv_cfg", eval.Reason)
	}
}

func TestEnvCheckCacheSchemaMismatchInvalidates(t *testing.T) {
	app, _ := createValidTestCache(t, t.TempDir())

	// Write a cache with wrong platform so loadEnvCheckCache rejects it.
	raw := `{"version":1,"goos":"plan9","goarch":"amd64","components":{"node":{"path":"/x","size":1,"mod_time_ns":1}}}`
	if err := os.WriteFile(app.envCheckCachePath(), []byte(raw), 0644); err != nil {
		t.Fatal(err)
	}

	if _, err := app.loadEnvCheckCache(); err == nil {
		t.Fatalf("loadEnvCheckCache() succeeded for mismatched GOOS, want error")
	}
	eval := app.evaluateEnvCheckCache()
	if eval.Valid || !eval.NeedNode || !eval.NeedPython {
		t.Fatalf("evaluateEnvCheckCache() = %+v, want full check on schema/platform mismatch", eval)
	}
}

func TestVerifyCachedBinariesLiveDetectsBrokenExecutable(t *testing.T) {
	_, cache := createValidTestCache(t, t.TempDir())

	brokenKey, err := verifyCachedBinariesLive(cache)
	if err == nil || brokenKey != "node" {
		t.Fatalf("verifyCachedBinariesLive() = (%q, %v), want brokenKey='node' and non-nil error", brokenKey, err)
	}
}
