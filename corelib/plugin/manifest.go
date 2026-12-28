package plugin

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// knownPluginTypes is the set of valid PluginType values.
var knownPluginTypes = map[PluginType]bool{
	PluginTypeMCP:      true,
	PluginTypeLocalMCP: true,
	PluginTypeNLSkill:  true,
	PluginTypeNative:   true,
	PluginTypeScript:   true,
	PluginTypeGoModule: true,
}

// typeConfigKeys lists the YAML keys that hold type-specific configuration.
var typeConfigKeys = map[string]bool{
	"mcp":      true,
	"local_mcp": true,
	"nlskill":   true,
	"script":    true,
	"go_module": true,
}

// rawManifest is the intermediate struct used for YAML round-tripping.
// It captures all known top-level fields. Type-specific config sections
// (mcp, local_mcp, nlskill) are extracted separately from the raw map.
type rawManifest struct {
	Name            string                 `yaml:"name"`
	Version         string                 `yaml:"version,omitempty"`
	Description     string                 `yaml:"description,omitempty"`
	Type            PluginType             `yaml:"type"`
	Author          string                 `yaml:"author,omitempty"`
	Tags            []string               `yaml:"tags,omitempty"`
	Platforms       []string               `yaml:"platforms,omitempty"`
	Settings        map[string]interface{} `yaml:"settings,omitempty"`
	SettingsSchema  []SettingSchemaField   `yaml:"settings_schema,omitempty"`
	ManifestVersion int                    `yaml:"manifest_version,omitempty"`
	SDKAPI          string                 `yaml:"sdk_api,omitempty"`
	MinHostBuild    int                    `yaml:"min_host_build,omitempty"`
	Permissions     []string               `yaml:"permissions,omitempty"`
	UI              *PluginUI              `yaml:"ui,omitempty"`
}

// ParseManifestFile reads a plugin.yaml file from disk and parses it
// into a PluginManifest. Returns an error if the file cannot be read,
// the YAML is invalid, name is empty, or type is unknown.
func ParseManifestFile(path string) (*PluginManifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read plugin manifest: %w", err)
	}
	return ParseManifestBytes(data)
}

// ParseManifestBytes parses raw YAML bytes into a PluginManifest.
// Validates that name is non-empty and type is a known PluginType.
func ParseManifestBytes(data []byte) (*PluginManifest, error) {
	// First pass: parse into raw map to capture type-specific config sections.
	var raw map[string]interface{}
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("invalid YAML: %w", err)
	}

	// Second pass: parse known fields into the intermediate struct.
	var rm rawManifest
	if err := yaml.Unmarshal(data, &rm); err != nil {
		return nil, fmt.Errorf("invalid YAML: %w", err)
	}

	// Validate required fields.
	if rm.Name == "" {
		return nil, fmt.Errorf("plugin manifest: name must be non-empty")
	}
	if !knownPluginTypes[rm.Type] {
		return nil, fmt.Errorf("plugin manifest: unknown type %q", rm.Type)
	}

	// Extract type-specific config sections from the raw map.
	rawTypeConfig := make(map[string]interface{})
	for key := range typeConfigKeys {
		if v, ok := raw[key]; ok {
			rawTypeConfig[key] = v
		}
	}
	if len(rawTypeConfig) == 0 {
		rawTypeConfig = nil
	}

	m := &PluginManifest{
		Name:            rm.Name,
		Version:         rm.Version,
		Description:     rm.Description,
		Type:            rm.Type,
		Author:          rm.Author,
		Tags:            rm.Tags,
		Platforms:       rm.Platforms,
		Settings:        rm.Settings,
		SettingsSchema:  rm.SettingsSchema,
		RawTypeConfig:   rawTypeConfig,
		ManifestVersion: rm.ManifestVersion,
		SDKAPI:          rm.SDKAPI,
		MinHostBuild:    rm.MinHostBuild,
		Permissions:     rm.Permissions,
		UI:              rm.UI,
	}
	if m.Type == PluginTypeGoModule {
		if err := fillGoModule(m, raw["go_module"]); err != nil {
			return nil, err
		}
	}
	return m, nil
}

// Advanced permission names. Basic capabilities are not listed here.
var advancedPermissionNames = map[string]bool{
	"prompt.append":       true,
	"tool.deny":           true,
	"tool.rewrite_args":   true,
	"tool.rewrite_result": true,
	"session.context":     true,
	"coding.tools":        true,
	"turn.steer":          true,
}

var observerHookNames = map[string]bool{
	"pre_tool_call":  true,
	"post_tool_call": true,
	"tool_result":    true,
	"turn_start":     true,
	"turn_end":       true,
	"session_start":  true,
	"session_end":    true,
}

func fillGoModule(m *PluginManifest, raw any) error {
	if m.ManifestVersion != 1 {
		return fmt.Errorf("plugin manifest: go_module requires manifest_version: 1")
	}
	for _, name := range m.Permissions {
		if !advancedPermissionNames[name] {
			return fmt.Errorf("plugin manifest: unknown permission %q", name)
		}
	}
	if len(m.SettingsSchema) > 0 {
		if err := validateSettingsSchema(m.SettingsSchema); err != nil {
			return err
		}
	}
	spec := &GoModuleSpec{Entry: ".", ToolTimeoutSec: 30}
	if raw != nil {
		blob, err := yaml.Marshal(raw)
		if err != nil {
			return fmt.Errorf("plugin manifest: go_module: %w", err)
		}
		if err := yaml.Unmarshal(blob, spec); err != nil {
			return fmt.Errorf("plugin manifest: go_module: %w", err)
		}
	}
	if spec.Entry == "" {
		spec.Entry = "."
	}
	if spec.ToolTimeoutSec == 0 {
		spec.ToolTimeoutSec = 30
	}
	if spec.ToolTimeoutSec < 1 || spec.ToolTimeoutSec > 120 {
		return fmt.Errorf("plugin manifest: tool_timeout_sec must be 1..120")
	}
	for _, h := range spec.Hooks {
		if !observerHookNames[h] {
			return fmt.Errorf("plugin manifest: unknown hook %q", h)
		}
	}
	if err := validateModuleEntry(spec.Entry); err != nil {
		return err
	}
	if m.SDKAPI == "" {
		m.SDKAPI = "v1"
	}
	if m.SDKAPI != "v1" {
		return fmt.Errorf("plugin manifest: sdk_api %q is not supported", m.SDKAPI)
	}
	m.GoModule = spec
	return nil
}

func validateModuleEntry(entry string) error {
	if entry == "" || entry == "." {
		return nil
	}
	if filepath.IsAbs(entry) || strings.Contains(entry, ":") || strings.HasPrefix(strings.TrimSpace(entry), "-") {
		return fmt.Errorf("plugin manifest: entry must be a relative path")
	}
	clean := filepath.Clean(entry)
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return fmt.Errorf("plugin manifest: entry must stay inside the install root")
	}
	return nil
}

// FormatManifestFile serializes a PluginManifest to valid YAML bytes.
// The RawTypeConfig entries are placed under their respective top-level
// keys (e.g., "mcp", "local_mcp", "nlskill") to match the plugin.yaml format.
func FormatManifestFile(m *PluginManifest) ([]byte, error) {
	// Marshal the known fields first.
	rm := rawManifest{
		Name:            m.Name,
		Version:         m.Version,
		Description:     m.Description,
		Type:            m.Type,
		Author:          m.Author,
		Tags:            m.Tags,
		Platforms:       m.Platforms,
		Settings:        m.Settings,
		SettingsSchema:  m.SettingsSchema,
		ManifestVersion: m.ManifestVersion,
		SDKAPI:          m.SDKAPI,
		MinHostBuild:    m.MinHostBuild,
		Permissions:     m.Permissions,
		UI:              m.UI,
	}
	data, err := yaml.Marshal(&rm)
	if err != nil {
		return nil, fmt.Errorf("marshal plugin manifest: %w", err)
	}

	if len(m.RawTypeConfig) == 0 {
		return data, nil
	}

	// Merge type-specific config sections into the output.
	var base map[string]interface{}
	if err := yaml.Unmarshal(data, &base); err != nil {
		return nil, fmt.Errorf("marshal plugin manifest: %w", err)
	}
	if base == nil {
		base = make(map[string]interface{})
	}
	for k, v := range m.RawTypeConfig {
		base[k] = v
	}
	merged, err := yaml.Marshal(base)
	if err != nil {
		return nil, fmt.Errorf("marshal plugin manifest: %w", err)
	}
	return merged, nil
}
