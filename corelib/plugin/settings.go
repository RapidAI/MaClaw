package plugin

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// SettingSchemaField describes one configurable plugin setting in plugin.yaml.
// Forms are projected directly from this schema (analogous to DeepSeek Harness ctx.settings).
type SettingSchemaField struct {
	Key         string   `yaml:"key" json:"key"`
	Type        string   `yaml:"type" json:"type"` // string, number, boolean, select
	Title       string   `yaml:"title,omitempty" json:"title,omitempty"`
	Description string   `yaml:"description,omitempty" json:"description,omitempty"`
	Default     string   `yaml:"default,omitempty" json:"default,omitempty"`
	Options     []string `yaml:"options,omitempty" json:"options,omitempty"`
	Secret      bool     `yaml:"secret,omitempty" json:"secret,omitempty"`
	Required    bool     `yaml:"required,omitempty" json:"required,omitempty"`
}

// SettingFieldView is the UI-safe projection of one setting field.
// Secret values are never echoed back to the frontend; HasValue indicates whether a value is set.
type SettingFieldView struct {
	Key         string   `json:"key"`
	Type        string   `json:"type"`
	Title       string   `json:"title"`
	Description string   `json:"description,omitempty"`
	Default     string   `json:"default,omitempty"`
	Options     []string `json:"options,omitempty"`
	Secret      bool     `json:"secret"`
	Required    bool     `json:"required"`
	Value       string   `json:"value"`
	HasValue    bool     `json:"has_value"`
	Overridden  bool     `json:"overridden"`
}

// SettingsDescriptor is the complete form descriptor for one installed plugin.
type SettingsDescriptor struct {
	PluginName string             `json:"plugin_name"`
	Scope      string             `json:"scope"`
	Revision   int64              `json:"revision"`
	Fields     []SettingFieldView `json:"fields"`
}

var validSettingTypes = map[string]bool{
	"string":  true,
	"number":  true,
	"boolean": true,
	"select":  true,
}

func validateSettingsSchema(fields []SettingSchemaField) error {
	seen := make(map[string]bool, len(fields))
	for i := range fields {
		f := &fields[i]
		f.Key = strings.TrimSpace(f.Key)
		if !safeSettingEnvKey(f.Key) {
			return fmt.Errorf("plugin manifest: settings_schema[%d]: invalid key %q", i, f.Key)
		}
		if seen[f.Key] {
			return fmt.Errorf("plugin manifest: settings_schema: duplicate key %q", f.Key)
		}
		seen[f.Key] = true
		f.Type = strings.ToLower(strings.TrimSpace(f.Type))
		if f.Type == "" {
			f.Type = "string"
		}
		if !validSettingTypes[f.Type] {
			return fmt.Errorf("plugin manifest: settings_schema[%q]: unsupported type %q", f.Key, f.Type)
		}
		if f.Type == "select" && len(f.Options) == 0 {
			return fmt.Errorf("plugin manifest: settings_schema[%q]: select requires options", f.Key)
		}
	}
	return nil
}

// ValidateSettingValue checks one value against its schema field definition.
func ValidateSettingValue(f SettingSchemaField, value string) error {
	if strings.ContainsRune(value, '\x00') {
		return fmt.Errorf("setting %q contains NUL byte", f.Key)
	}
	if value == "" {
		if f.Required {
			return fmt.Errorf("setting %q is required", f.Key)
		}
		return nil
	}
	switch f.Type {
	case "boolean":
		lower := strings.ToLower(strings.TrimSpace(value))
		if lower != "true" && lower != "false" {
			return fmt.Errorf("setting %q must be true or false", f.Key)
		}
	case "number":
		if _, err := strconv.ParseFloat(strings.TrimSpace(value), 64); err != nil {
			return fmt.Errorf("setting %q must be a number", f.Key)
		}
	case "select":
		matched := false
		for _, opt := range f.Options {
			if opt == value {
				matched = true
				break
			}
		}
		if !matched {
			return fmt.Errorf("setting %q must be one of %v", f.Key, f.Options)
		}
	}
	return nil
}

// ResolveEffectiveSettings merges manifest schema defaults, static manifest settings,
// and SQLite runtime overrides into the final key->value string map passed to a sidecar.
func ResolveEffectiveSettings(root string, man *PluginManifest) (map[string]string, error) {
	out := map[string]string{}
	if man != nil {
		for _, f := range man.SettingsSchema {
			if safeSettingEnvKey(f.Key) && f.Default != "" {
				out[f.Key] = f.Default
			}
		}
		for k, v := range man.Settings {
			if !safeSettingEnvKey(k) {
				continue
			}
			if s, ok := stringifySettingValue(v); ok && !strings.ContainsRune(s, '\x00') {
				out[k] = s
			}
		}
	}
	rows, _, err := ReadRuntimeSettings(root)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		if safeSettingEnvKey(r.Key) && !strings.ContainsRune(r.Value, '\x00') {
			out[r.Key] = r.Value
		}
	}
	return out, nil
}

// DescribeSettings builds the redacted UI form descriptor for one plugin root.
func DescribeSettings(root, scope string, man *PluginManifest) (SettingsDescriptor, error) {
	desc := SettingsDescriptor{
		Scope: scope,
	}
	if man != nil {
		desc.PluginName = man.Name
	}
	rows, rev, err := ReadRuntimeSettings(root)
	if err != nil {
		return desc, err
	}
	desc.Revision = rev
	overrideByKey := make(map[string]RuntimeSettingRow, len(rows))
	for _, r := range rows {
		overrideByKey[r.Key] = r
	}

	seen := map[string]bool{}
	if man != nil {
		for _, f := range man.SettingsSchema {
			seen[f.Key] = true
			title := strings.TrimSpace(f.Title)
			if title == "" {
				title = f.Key
			}
			baseVal := f.Default
			if raw, ok := man.Settings[f.Key]; ok {
				if s, ok := stringifySettingValue(raw); ok {
					baseVal = s
				}
			}
			effective := baseVal
			overridden := false
			if ov, ok := overrideByKey[f.Key]; ok {
				effective = ov.Value
				overridden = true
			}
			view := SettingFieldView{
				Key:         f.Key,
				Type:        f.Type,
				Title:       title,
				Description: f.Description,
				Default:     f.Default,
				Options:     append([]string(nil), f.Options...),
				Secret:      f.Secret,
				Required:    f.Required,
				HasValue:    effective != "",
				Overridden:  overridden,
			}
			if !f.Secret {
				view.Value = effective
			}
			desc.Fields = append(desc.Fields, view)
		}
		// Include static manifest settings without explicit schema entries so they remain editable.
		extraKeys := make([]string, 0)
		for k := range man.Settings {
			if safeSettingEnvKey(k) && !seen[k] {
				extraKeys = append(extraKeys, k)
			}
		}
		sort.Strings(extraKeys)
		for _, k := range extraKeys {
			seen[k] = true
			baseVal, _ := stringifySettingValue(man.Settings[k])
			effective := baseVal
			overridden := false
			isSecret := looksSecretSettingKey(k)
			if ov, ok := overrideByKey[k]; ok {
				effective = ov.Value
				overridden = true
				if ov.IsSecret {
					isSecret = true
				}
			}
			view := SettingFieldView{
				Key:        k,
				Type:       "string",
				Title:      k,
				Default:    baseVal,
				Secret:     isSecret,
				HasValue:   effective != "",
				Overridden: overridden,
			}
			if !isSecret {
				view.Value = effective
			}
			desc.Fields = append(desc.Fields, view)
		}
	}
	// Include any extra runtime overrides stored in SQLite.
	for _, r := range rows {
		if seen[r.Key] {
			continue
		}
		isSecret := r.IsSecret || looksSecretSettingKey(r.Key)
		view := SettingFieldView{
			Key:        r.Key,
			Type:       "string",
			Title:      r.Key,
			Secret:     isSecret,
			HasValue:   r.Value != "",
			Overridden: true,
		}
		if !isSecret {
			view.Value = r.Value
		}
		desc.Fields = append(desc.Fields, view)
	}
	return desc, nil
}

// UpdatePluginSettings validates submitted setting values against the manifest schema
// and persists them into SQLite without touching plugin.yaml or source_sha256.
func UpdatePluginSettings(root string, man *PluginManifest, values map[string]SettingUpdate, expectedRevision int64) (int64, map[string]string, error) {
	schemaByKey := map[string]SettingSchemaField{}
	if man != nil {
		for _, f := range man.SettingsSchema {
			schemaByKey[f.Key] = f
		}
	}
	prepared := make(map[string]SettingUpdate, len(values))
	for k, u := range values {
		if !safeSettingEnvKey(k) {
			return 0, nil, fmt.Errorf("invalid setting key %q", k)
		}
		if f, ok := schemaByKey[k]; ok {
			u.IsSecret = f.Secret
			if !u.Preserve && !u.Delete {
				if err := ValidateSettingValue(f, u.Value); err != nil {
					return 0, nil, err
				}
			}
		} else if looksSecretSettingKey(k) {
			u.IsSecret = true
		}
		prepared[k] = u
	}
	rev, err := SaveRuntimeSettings(root, prepared, expectedRevision)
	if err != nil {
		return 0, nil, err
	}
	effective, err := ResolveEffectiveSettings(root, man)
	if err != nil {
		return rev, nil, err
	}
	return rev, effective, nil
}

func stringifySettingValue(v any) (string, bool) {
	switch val := v.(type) {
	case string:
		return val, true
	case bool:
		return strconv.FormatBool(val), true
	case int:
		return strconv.Itoa(val), true
	case int64:
		return strconv.FormatInt(val, 10), true
	case float64:
		return strconv.FormatFloat(val, 'f', -1, 64), true
	default:
		return "", false
	}
}

func looksSecretSettingKey(key string) bool {
	lower := strings.ToLower(key)
	for _, token := range []string{"secret", "token", "password", "passwd", "api_key", "apikey", "private_key", "credential"} {
		if strings.Contains(lower, token) {
			return true
		}
	}
	return false
}
