package guiapp

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/pyenv"
)

const envCheckCacheVersion = 1

// CachedComponent records the verified filesystem fingerprint of a single
// runtime binary or marker file so warm startups can validate integrity in ~1ms
// without spawning subprocesses, while detecting deletions, truncations, or
// in-place corruption.
type CachedComponent struct {
	Path      string `json:"path"`
	Version   string `json:"version,omitempty"`
	Size      int64  `json:"size"`
	ModTimeNS int64  `json:"mod_time_ns"`
	Required  bool   `json:"required"`
}

// EnvCheckCache persists verified environment metadata under <dataDir>/env_check_cache.json.
type EnvCheckCache struct {
	Version    int                        `json:"version"`
	GOOS       string                     `json:"goos"`
	GOARCH     string                     `json:"goarch"`
	VerifiedAt string                     `json:"verified_at"`
	VCRedistOK bool                       `json:"vc_redist_ok,omitempty"`
	Components map[string]CachedComponent `json:"components"`
}

// envCacheEval summarizes the result of validating the persistent cache on startup.
type envCacheEval struct {
	// Valid is true when all required components exist and are verified healthy
	// (either exact fingerprint match or upgraded binary re-verified in place).
	Valid bool
	// Refreshed is true when one or more fingerprints changed (e.g., user
	// upgraded Node.js) and passed live execution verification, updating cache.
	Refreshed bool
	// NeedNode indicates Node.js is missing or broken and needs targeted repair.
	NeedNode bool
	// NeedPython indicates private Python, uv, or venv is missing/broken and needs repair.
	NeedPython bool
	// Reason describes why the cache missed or which component failed.
	Reason string
	// Cache holds the loaded (and possibly refreshed) cache snapshot when Valid.
	Cache *EnvCheckCache
}

var requiredEnvCacheKeys = []string{"node", "python", "uv", "venv_python", "venv_cfg"}

func (a *App) envCheckCachePath() string {
	return filepath.Join(a.GetDataDir(), "env_check_cache.json")
}

func (a *App) loadEnvCheckCache() (*EnvCheckCache, error) {
	raw, err := os.ReadFile(a.envCheckCachePath())
	if err != nil {
		return nil, err
	}
	var c EnvCheckCache
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, err
	}
	if c.Version != envCheckCacheVersion || c.GOOS != runtime.GOOS || c.GOARCH != runtime.GOARCH {
		return nil, fmt.Errorf("cache schema or platform mismatch")
	}
	if len(c.Components) == 0 {
		return nil, fmt.Errorf("empty cache components")
	}
	return &c, nil
}

func (a *App) saveEnvCheckCache(c *EnvCheckCache) error {
	if c == nil {
		return fmt.Errorf("nil cache")
	}
	path := a.envCheckCachePath()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	c.Version = envCheckCacheVersion
	c.GOOS = runtime.GOOS
	c.GOARCH = runtime.GOARCH
	if c.VerifiedAt == "" {
		c.VerifiedAt = time.Now().Format(time.RFC3339)
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmpFile, err := os.CreateTemp(filepath.Dir(path), "env_check_cache-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	if _, err := tmpFile.Write(data); err != nil {
		tmpFile.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(path)
		if err2 := os.Rename(tmpPath, path); err2 != nil {
			_ = os.Remove(tmpPath)
			return err2
		}
	}
	return nil
}

func (a *App) invalidateEnvCheckCache() {
	_ = os.Remove(a.envCheckCachePath())
}

func statCachedComponent(path, version string, required bool) (CachedComponent, bool) {
	path = strings.TrimSpace(path)
	if path == "" {
		return CachedComponent{}, false
	}
	fi, err := os.Stat(path)
	if err != nil || fi.IsDir() || fi.Size() <= 0 {
		return CachedComponent{}, false
	}
	return CachedComponent{
		Path:      path,
		Version:   strings.TrimSpace(version),
		Size:      fi.Size(),
		ModTimeNS: fi.ModTime().UnixNano(),
		Required:  required,
	}, true
}

// buildEnvCheckCache snapshots the verified paths and file fingerprints of all
// installed runtime components. Returns nil if any required component cannot be
// stat'd cleanly.
func buildEnvCheckCache(nodePath, nodeVer, gitPath string, pySt pyenv.Status, vcRedistOK bool) *EnvCheckCache {
	if !pythonRuntimeReady(pySt) {
		return nil
	}
	venvPy, err := pyenv.VenvPython()
	if err != nil || venvPy == "" {
		return nil
	}
	venvCfg := filepath.Join(pySt.VenvPath, "pyvenv.cfg")

	comps := make(map[string]CachedComponent, 6)
	requiredEntries := []struct {
		key     string
		path    string
		version string
	}{
		{"node", nodePath, nodeVer},
		{"python", pySt.PythonPath, pySt.Version},
		{"uv", pySt.UVPath, ""},
		{"venv_python", venvPy, pySt.Version},
		{"venv_cfg", venvCfg, ""},
	}
	for _, entry := range requiredEntries {
		meta, ok := statCachedComponent(entry.path, entry.version, true)
		if !ok {
			return nil
		}
		comps[entry.key] = meta
	}
	if gitPath != "" {
		if meta, ok := statCachedComponent(gitPath, "", false); ok {
			comps["git"] = meta
		}
	}
	return &EnvCheckCache{
		Version:    envCheckCacheVersion,
		GOOS:       runtime.GOOS,
		GOARCH:     runtime.GOARCH,
		VerifiedAt: time.Now().Format(time.RFC3339),
		VCRedistOK: vcRedistOK,
		Components: comps,
	}
}

// evaluateEnvCheckCache validates the persistent cache on warm startup.
//
// Fast path (~1ms, 0 subprocesses): all required cached files exist with matching
// size and mtime.
// Smart refresh path: if a cached binary changed on disk (e.g., user upgraded
// Node.js), only the changed binary is probed with --version; if healthy, the
// cache is refreshed in place without reinstalling.
// Repair path: if any required file is missing, zero-byte, or fails execution,
// returns Valid=false with NeedNode / NeedPython indicating exact repair targets.
func (a *App) evaluateEnvCheckCache() envCacheEval {
	cache, err := a.loadEnvCheckCache()
	if err != nil {
		return envCacheEval{
			Valid:      false,
			NeedNode:   true,
			NeedPython: true,
			Reason:     "cache missing or invalid",
		}
	}

	var (
		eval    = envCacheEval{Cache: cache}
		changed []string
		reasons []string
	)
	for _, key := range requiredEnvCacheKeys {
		comp, ok := cache.Components[key]
		if !ok || strings.TrimSpace(comp.Path) == "" {
			markEnvRepairDomain(&eval, key)
			reasons = append(reasons, key+" missing from cache")
			continue
		}
		fi, statErr := os.Stat(comp.Path)
		if statErr != nil || fi.IsDir() || fi.Size() <= 0 {
			markEnvRepairDomain(&eval, key)
			reasons = append(reasons, key+" missing or empty")
			continue
		}
		if fi.Size() != comp.Size || fi.ModTime().UnixNano() != comp.ModTimeNS {
			changed = append(changed, key)
		}
	}

	// If any component is already missing/empty, go straight to targeted repair.
	if eval.NeedNode || eval.NeedPython {
		eval.Reason = strings.Join(reasons, "; ")
		return eval
	}

	// Fast path: all required fingerprints matched exactly (0 subprocesses).
	if len(changed) == 0 {
		eval.Valid = true
		eval.Cache = cache
		return eval
	}

	// Fingerprint changed (e.g. upgraded or modified file): probe only changed binaries.
	venvPyVerified := false
	for _, key := range changed {
		comp := cache.Components[key]
		fi, err := os.Stat(comp.Path)
		if err != nil || fi.IsDir() || fi.Size() <= 0 {
			markEnvRepairDomain(&eval, key)
			reasons = append(reasons, key+" disappeared")
			continue
		}
		if key == "venv_cfg" {
			// pyvenv.cfg changed: verify the venv interpreter still actually executes.
			if !venvPyVerified {
				venvPy := cache.Components["venv_python"].Path
				if _, verErr := verifyBinaryVersion(venvPy, "--version"); verErr != nil {
					markEnvRepairDomain(&eval, key)
					reasons = append(reasons, fmt.Sprintf("venv_cfg modified and venv broken (%v)", verErr))
					continue
				}
				venvPyVerified = true
			}
		} else {
			ver, verErr := verifyBinaryVersion(comp.Path, "--version")
			if verErr != nil {
				markEnvRepairDomain(&eval, key)
				reasons = append(reasons, fmt.Sprintf("%s corrupted (%v)", key, verErr))
				continue
			}
			comp.Version = ver
			if key == "venv_python" {
				venvPyVerified = true
			}
		}
		comp.Size = fi.Size()
		comp.ModTimeNS = fi.ModTime().UnixNano()
		cache.Components[key] = comp
	}

	if eval.NeedNode || eval.NeedPython {
		eval.Reason = strings.Join(reasons, "; ")
		return eval
	}

	cache.VerifiedAt = time.Now().Format(time.RFC3339)
	_ = a.saveEnvCheckCache(cache)
	eval.Valid = true
	eval.Refreshed = true
	eval.Cache = cache
	return eval
}

func markEnvRepairDomain(eval *envCacheEval, key string) {
	if key == "node" {
		eval.NeedNode = true
	} else {
		eval.NeedPython = true
	}
}

// applyCachedProcessPaths prepends the parent directories of verified cached
// node (and optional git) binaries to the current process PATH when missing,
// ensuring verified runtimes take precedence over broken entries.
func applyCachedProcessPaths(cache *EnvCheckCache) {
	if cache == nil {
		return
	}
	current := os.Getenv("PATH")
	sep := string(os.PathListSeparator)
	existing := filepath.SplitList(current)
	hasDir := func(target string) bool {
		for _, p := range existing {
			if runtime.GOOS == "windows" {
				if strings.EqualFold(strings.TrimSpace(p), target) {
					return true
				}
			} else if strings.TrimSpace(p) == target {
				return true
			}
		}
		return false
	}
	var toPrepend []string
	for _, key := range []string{"node", "git"} {
		if comp, ok := cache.Components[key]; ok && comp.Path != "" {
			dir := strings.TrimSpace(filepath.Dir(comp.Path))
			if dir != "" && dir != "." && !hasDir(dir) {
				toPrepend = append(toPrepend, dir)
				existing = append(existing, dir)
			}
		}
	}
	if len(toPrepend) == 0 {
		return
	}
	if current == "" {
		_ = os.Setenv("PATH", strings.Join(toPrepend, sep))
	} else {
		_ = os.Setenv("PATH", strings.Join(toPrepend, sep)+sep+current)
	}
}

// verifyCachedBinariesLive runs lightweight --version probes on the cached
// executable binaries to catch silent in-place corruption (e.g., broken DLLs,
// damaged symlinks, or invalid binaries whose size/mtime did not change).
func verifyCachedBinariesLive(cache *EnvCheckCache) (brokenKey string, err error) {
	if cache == nil {
		return "cache", fmt.Errorf("nil cache")
	}
	for _, key := range []string{"node", "python", "uv", "venv_python"} {
		comp, ok := cache.Components[key]
		if !ok || comp.Path == "" {
			return key, fmt.Errorf("%s not in cache", key)
		}
		if _, vErr := verifyBinaryVersion(comp.Path, "--version"); vErr != nil {
			return key, vErr
		}
	}
	return "", nil
}

// startBackgroundEnvHealthProbe runs a single non-blocking executable health
// verification after a fast-path startup hit. If any cached binary fails to
// execute, it invalidates the cache and triggers automatic self-healing repair
// (at most once per process to prevent infinite retry loops when offline).
func (a *App) startBackgroundEnvHealthProbe(cache *EnvCheckCache) {
	if a == nil || cache == nil {
		return
	}
	if !a.envBgProbeDone.CompareAndSwap(false, true) {
		return
	}
	go func() {
		brokenKey, err := verifyCachedBinariesLive(cache)
		if err == nil {
			return
		}
		log.Printf("[env-check] background health probe detected broken %s (%v); invalidating cache and triggering auto-repair", brokenKey, err)
		a.log(a.tr("Detected corrupted runtime component (%s). Automatically repairing environment...", brokenKey))
		a.invalidateEnvCheckCache()
		if a.envAutoRepairTriggered.CompareAndSwap(false, true) {
			a.CheckEnvironment(true)
		}
	}()
}
