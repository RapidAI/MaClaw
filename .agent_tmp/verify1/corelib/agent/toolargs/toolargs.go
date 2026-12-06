// Package toolargs provides the canonical parsing of model-supplied tool
// arguments. Models emit inconsistent shapes — numbers as strings, scalars
// wrapped in arrays, booleans as tokens — and every tool family used to grow
// its own slightly-different helpers. This package is the single superset:
// shared cores (knowledgetool, filetool, sshtool) and executors should parse
// through it rather than re-implement.
package toolargs

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// String returns the first non-empty trimmed string for key, unwrapping
// single values out of arrays the way models actually emit them.
func String(args map[string]interface{}, key string) string {
	return FirstString(args, key)
}

// FirstString returns the first non-empty trimmed string among keys.
func FirstString(args map[string]interface{}, keys ...string) string {
	for _, key := range keys {
		if args == nil {
			return ""
		}
		switch typed := args[key].(type) {
		case string:
			if value := strings.TrimSpace(typed); value != "" {
				return value
			}
		case []string:
			for _, item := range typed {
				if value := strings.TrimSpace(item); value != "" {
					return value
				}
			}
		case []interface{}:
			for _, item := range typed {
				if text, ok := item.(string); ok {
					if value := strings.TrimSpace(text); value != "" {
						return value
					}
				}
			}
		}
	}
	return ""
}

// Int reads an integer argument in the shapes models emit: JSON float64,
// ints in tests, json.Number, numeric strings ("42", also float-looking),
// and array-wrapped single values.
func Int(args map[string]interface{}, key string, fallback int) int {
	if args == nil {
		return fallback
	}
	value, ok := firstScalarValue(args[key])
	if !ok {
		return fallback
	}
	switch typed := value.(type) {
	case int:
		return typed
	case int32:
		return int(typed)
	case int64:
		return int(typed)
	case float32:
		return int(typed)
	case float64:
		return int(typed)
	case json.Number:
		if parsed, err := typed.Int64(); err == nil {
			return int(parsed)
		}
		if parsed, err := typed.Float64(); err == nil {
			return int(parsed)
		}
	case string:
		raw := strings.TrimSpace(typed)
		if parsed, err := strconv.Atoi(raw); err == nil {
			return parsed
		}
		if parsed, err := strconv.ParseFloat(raw, 64); err == nil {
			return int(parsed)
		}
		var scan int
		if _, err := fmt.Sscanf(raw, "%d", &scan); err == nil {
			return scan
		}
	}
	return fallback
}

// Float reads a numeric argument in the same shapes as Int.
func Float(args map[string]interface{}, key string) (float64, bool) {
	if args == nil {
		return 0, false
	}
	value, ok := firstScalarValue(args[key])
	if !ok {
		return 0, false
	}
	switch typed := value.(type) {
	case float64:
		return typed, true
	case float32:
		return float64(typed), true
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case json.Number:
		if f, err := typed.Float64(); err == nil {
			return f, true
		}
	case string:
		if f, err := strconv.ParseFloat(strings.TrimSpace(typed), 64); err == nil {
			return f, true
		}
	}
	return 0, false
}

// Bool reads a boolean argument, accepting the extended token set models
// emit and array-wrapped single values.
func Bool(args map[string]interface{}, key string, fallback bool) bool {
	if args == nil {
		return fallback
	}
	value, ok := firstScalarValue(args[key])
	if !ok {
		return fallback
	}
	switch typed := value.(type) {
	case bool:
		return typed
	case string:
		if v, ok2 := BoolToken(typed); ok2 {
			return v
		}
	}
	return fallback
}

// BoolToken coerces the extended boolean token set models emit.
func BoolToken(value string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "true", "1", "yes", "y", "on", "enabled":
		return true, true
	case "false", "0", "no", "n", "off", "disabled", "optional":
		return false, true
	default:
		return false, false
	}
}

// StringSlice parses list arguments: arrays (each element further split),
// or a single string split on the accepted separators — comma, semicolon,
// newlines, tab, and the CJK variants models frequently emit — with
// trimming and dedup.
func StringSlice(value interface{}) []string {
	unique := func(items []string) []string {
		result := make([]string, 0, len(items))
		seen := map[string]struct{}{}
		for _, item := range items {
			for _, part := range strings.FieldsFunc(item, isListSeparator) {
				part = strings.TrimSpace(part)
				if part == "" {
					continue
				}
				if _, ok := seen[part]; ok {
					continue
				}
				seen[part] = struct{}{}
				result = append(result, part)
			}
		}
		return result
	}
	switch typed := value.(type) {
	case []string:
		return unique(typed)
	case []interface{}:
		items := make([]string, 0, len(typed))
		for _, item := range typed {
			if text, ok := item.(string); ok {
				items = append(items, text)
			}
		}
		return unique(items)
	case string:
		if strings.TrimSpace(typed) == "" {
			return nil
		}
		return unique([]string{typed})
	default:
		return nil
	}
}

func isListSeparator(r rune) bool {
	switch r {
	case ',', ';', '\n', '\r', '\t', '，', '；', '、':
		return true
	default:
		return false
	}
}

// firstScalarValue unwraps array-wrapped scalar arguments.
func firstScalarValue(value interface{}) (interface{}, bool) {
	switch typed := value.(type) {
	case nil:
		return nil, false
	case []interface{}:
		for _, item := range typed {
			if v, ok := firstScalarValue(item); ok {
				return v, true
			}
		}
	case []string:
		for _, item := range typed {
			if v := strings.TrimSpace(item); v != "" {
				return v, true
			}
		}
	case string:
		if strings.TrimSpace(typed) == "" {
			return nil, false
		}
		return typed, true
	default:
		return typed, true
	}
	return nil, false
}
