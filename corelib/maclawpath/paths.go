package maclawpath

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/RapidAI/CodeClaw/corelib/configdb"
)

var (
	defaultBaseOnce sync.Once
	defaultBasePath string

	baseOnce     sync.Once
	baseMu       sync.RWMutex
	basePath     string
	baseExplicit bool
)

// DefaultBaseDir returns the fixed MaClaw config home (~/.maclaw).
func DefaultBaseDir() string {
	defaultBaseOnce.Do(func() {
		home, err := os.UserHomeDir()
		if err != nil || strings.TrimSpace(home) == "" {
			defaultBasePath = filepath.Join(".", ".maclaw")
			return
		}
		defaultBasePath = filepath.Join(home, ".maclaw")
	})
	return defaultBasePath
}

// BaseDir returns the effective MaClaw base dir. config.db remains in
// DefaultBaseDir(), while data_dir can move logs/data/runtime payloads.
func BaseDir() string {
	baseOnce.Do(func() {
		baseMu.Lock()
		if !baseExplicit {
			basePath = resolveBaseDir(loadConfiguredDataDir())
		}
		baseMu.Unlock()
	})
	baseMu.RLock()
	defer baseMu.RUnlock()
	if strings.TrimSpace(basePath) == "" {
		return DefaultBaseDir()
	}
	return basePath
}

func SetBaseDirFromConfig(configuredDir string) {
	SetBaseDir(resolveBaseDir(configuredDir))
}

func SetBaseDir(dir string) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		dir = DefaultBaseDir()
	}
	baseMu.Lock()
	basePath = dir
	baseExplicit = true
	baseMu.Unlock()
}

func DataDir() string {
	return filepath.Join(BaseDir(), "data")
}

func LogsDir() string {
	return filepath.Join(BaseDir(), "logs")
}

func SkillsDir() string {
	return filepath.Join(DataDir(), "skills")
}

func RuntimeDir() string {
	return filepath.Join(DataDir(), "runtimes")
}

func AppOutputsDir() string {
	return filepath.Join(DataDir(), "app-outputs")
}

// ToolResultsDir stores full tool outputs spilled out of the model context
// (tool_result handles). Preview text stays in the conversation; raw bytes live here.
func ToolResultsDir() string {
	return filepath.Join(DataDir(), "tool_results")
}

// TempDir returns the managed temporary directory under the effective base dir
// (<MaclawBaseDir>/temp). Files stored here are automatically tracked by
// system cleanup.
func TempDir() string {
	return filepath.Join(BaseDir(), "temp")
}

// TempSubDir returns a sanitized namespaced subdirectory under TempDir()
// (<MaclawBaseDir>/temp/<namespace>) so producers keep temporary files
// organized under one managed root instead of scattering them across OS temp
// or data subdirectories.
func TempSubDir(namespace string) string {
	clean := SanitizeTempNamespace(namespace)
	if clean == "" {
		return TempDir()
	}
	return filepath.Join(TempDir(), clean)
}

// SanitizeTempNamespace normalizes a caller-provided temp namespace into a
// single safe directory name under <MaclawBaseDir>/temp.
func SanitizeTempNamespace(namespace string) string {
	namespace = strings.TrimSpace(namespace)
	if namespace == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(namespace))
	for _, r := range namespace {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-_")
	if out == "" || out == "." || out == ".." {
		return ""
	}
	return out
}

func resolveBaseDir(configuredDir string) string {
	dir := strings.TrimSpace(configuredDir)
	if dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "[maclawpath] WARNING: configured data_dir %q not accessible (%v), falling back to default\n", dir, err)
			dir = ""
		}
	}
	if dir == "" {
		dir = DefaultBaseDir()
	}
	return dir
}

func loadConfiguredDataDir() string {
	var configured string
	configdb.ReadValue(DefaultBaseDir(), "data_dir", &configured)
	return strings.TrimSpace(configured)
}
