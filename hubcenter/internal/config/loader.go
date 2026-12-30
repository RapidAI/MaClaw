package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/RapidAI/CodeClaw/corelib/cluster"
	"gopkg.in/yaml.v3"
)

var configWriteMu sync.Mutex

func Load(path string) (*Config, error) {
	cfg := Default()
	cfg.ConfigPath = strings.TrimSpace(path)
	if path == "" {
		return cfg, nil
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config file: %w", err)
	}

	if err := yaml.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("unmarshal config file: %w", err)
	}
	cfg.ConfigPath = strings.TrimSpace(path)
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("validate config file: %w", err)
	}

	return cfg, nil
}

// SaveClusterConfig atomically persists HubCenter's unified cluster section into
// its YAML config file while preserving all other sections and file permissions.
func SaveClusterConfig(path string, clusterCfg cluster.Config) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("config path is required")
	}
	configWriteMu.Lock()
	defer configWriteMu.Unlock()

	var raw map[string]any
	perm := os.FileMode(0o600)
	if data, err := os.ReadFile(path); err == nil {
		if fi, statErr := os.Stat(path); statErr == nil {
			perm = fi.Mode().Perm()
		}
		if err := yaml.Unmarshal(data, &raw); err != nil {
			return fmt.Errorf("unmarshal config: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("read config file: %w", err)
	} else {
		defaults := Default()
		defBytes, err := yaml.Marshal(defaults)
		if err != nil {
			return fmt.Errorf("marshal default config: %w", err)
		}
		if err := yaml.Unmarshal(defBytes, &raw); err != nil {
			return fmt.Errorf("unmarshal default config: %w", err)
		}
	}
	if raw == nil {
		raw = make(map[string]any)
	}

	clusterBytes, err := yaml.Marshal(clusterCfg)
	if err != nil {
		return fmt.Errorf("marshal cluster config: %w", err)
	}
	var clusterMap map[string]any
	if err := yaml.Unmarshal(clusterBytes, &clusterMap); err != nil {
		return fmt.Errorf("unmarshal cluster config map: %w", err)
	}
	raw["cluster"] = clusterMap

	out, err := yaml.Marshal(raw)
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create config dir: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("create temp config: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(out); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp config file: %w", err)
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp config file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp config file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp config: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("replace config file: %w", err)
	}
	cleanup = false
	return nil
}
