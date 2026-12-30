package guiapp

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
)

const (
	virtualRepositoryEnvVarMaxCount    = 100
	virtualRepositoryEnvVarNameMaxLen  = 128
	virtualRepositoryEnvVarDescMaxLen  = 256
)

var virtualRepositoryEnvVarNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// blockedVirtualRepositoryEnvVarNames protects critical OS/shell/loader
// variables from being hijacked through virtual repository variable mappings.
// Build/search variables such as CMAKE_INSTALL_PREFIX, CMAKE_PREFIX_PATH,
// VCPKG_ROOT, PKG_CONFIG_PATH, and LD_LIBRARY_PATH are deliberately allowed.
var blockedVirtualRepositoryEnvVarNames = map[string]struct{}{
	"PATH":                  {},
	"PATHEXT":               {},
	"HOME":                  {},
	"USERPROFILE":           {},
	"HOMEDRIVE":             {},
	"HOMEPATH":              {},
	"SYSTEMROOT":            {},
	"WINDIR":                {},
	"COMSPEC":               {},
	"TEMP":                  {},
	"TMP":                   {},
	"TMPDIR":                {},
	"LD_PRELOAD":            {},
	"DYLD_INSERT_LIBRARIES": {},
	"IFS":                   {},
	"SHELL":                 {},
	"SSH_AUTH_SOCK":         {},
	"GIT_SSH_COMMAND":       {},
}

type virtualRepositoryEnvVarRequest struct {
	RepositoryID string                  `json:"repository_id"`
	MappingID    string                  `json:"mapping_id"`
	OriginalName string                  `json:"original_name,omitempty"`
	EnvVar       VirtualRepositoryEnvVar `json:"env_var"`
}

func isValidVirtualRepositoryEnvVarName(name string) bool {
	name = strings.TrimSpace(name)
	return name != "" && len(name) <= virtualRepositoryEnvVarNameMaxLen && virtualRepositoryEnvVarNamePattern.MatchString(name)
}

func isBlockedVirtualRepositoryEnvVarName(name string) bool {
	_, blocked := blockedVirtualRepositoryEnvVarNames[strings.ToUpper(strings.TrimSpace(name))]
	return blocked
}

func normalizeVirtualRepositoryEnvVar(v VirtualRepositoryEnvVar, isLocal bool) (VirtualRepositoryEnvVar, error) {
	v.Name = strings.TrimSpace(v.Name)
	v.Path = strings.TrimSpace(v.Path)
	v.Description = strings.TrimSpace(v.Description)
	if v.Name == "" {
		return VirtualRepositoryEnvVar{}, errors.New("environment variable name is required")
	}
	if len(v.Name) > virtualRepositoryEnvVarNameMaxLen || !virtualRepositoryEnvVarNamePattern.MatchString(v.Name) {
		return VirtualRepositoryEnvVar{}, fmt.Errorf("environment variable name %q is invalid (must match [A-Za-z_][A-Za-z0-9_]*)", v.Name)
	}
	if isBlockedVirtualRepositoryEnvVarName(v.Name) {
		return VirtualRepositoryEnvVar{}, fmt.Errorf("environment variable %q is a protected system variable and cannot be overridden", v.Name)
	}
	if v.Path == "" {
		return VirtualRepositoryEnvVar{}, fmt.Errorf("environment variable %q requires a target path", v.Name)
	}
	if len(v.Path) > virtualRepositoryFieldMaxLength || strings.ContainsAny(v.Path, "\r\n\x00") || containsControlCharacter(v.Path) {
		return VirtualRepositoryEnvVar{}, fmt.Errorf("environment variable %q has an invalid path", v.Name)
	}
	if len(v.Description) > virtualRepositoryEnvVarDescMaxLen || containsControlCharacter(v.Description) {
		return VirtualRepositoryEnvVar{}, fmt.Errorf("environment variable %q has an invalid description", v.Name)
	}
	if isLocal && !strings.Contains(v.Path, string(filepath.ListSeparator)) {
		v.Path = filepath.Clean(v.Path)
	}
	return v, nil
}

func virtualRepositoryEnvVarKey(name string, isLocal bool) string {
	if isLocal && runtime.GOOS == "windows" {
		return strings.ToUpper(strings.TrimSpace(name))
	}
	return strings.TrimSpace(name)
}

func validateVirtualRepositoryEnvVars(vars []VirtualRepositoryEnvVar, isLocal bool) ([]VirtualRepositoryEnvVar, error) {
	if len(vars) == 0 {
		return nil, nil
	}
	if len(vars) > virtualRepositoryEnvVarMaxCount {
		return nil, fmt.Errorf("mapping contains more than %d environment variables", virtualRepositoryEnvVarMaxCount)
	}
	seen := make(map[string]struct{}, len(vars))
	out := make([]VirtualRepositoryEnvVar, 0, len(vars))
	for _, raw := range vars {
		normalized, err := normalizeVirtualRepositoryEnvVar(raw, isLocal)
		if err != nil {
			return nil, err
		}
		key := virtualRepositoryEnvVarKey(normalized.Name, isLocal)
		if _, dup := seen[key]; dup {
			return nil, fmt.Errorf("duplicate environment variable %q on the same machine mapping", normalized.Name)
		}
		seen[key] = struct{}{}
		out = append(out, normalized)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func canonicalVirtualRepositoryEnvVars(vars []VirtualRepositoryEnvVar, isLocal bool) []VirtualRepositoryEnvVar {
	if len(vars) == 0 {
		return nil
	}
	out := cloneVirtualRepositoryEnvVars(vars)
	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name
	})
	return out
}

// SaveVirtualRepositoryEnvVar creates or updates one environment variable
// mapping bound to a specific (repository_id, mapping_id) pair.
func (a *App) SaveVirtualRepositoryEnvVar(inputJSON string) (string, error) {
	var req virtualRepositoryEnvVarRequest
	if err := unmarshalVirtualRepositoryInput(inputJSON, "virtual repository environment variable", &req); err != nil {
		return "", err
	}
	repoID, err := validateVirtualRepositoryMappingRepositoryID(req.RepositoryID)
	if err != nil {
		return "", err
	}
	mappingID := strings.TrimSpace(req.MappingID)
	if mappingID == "" {
		return "", errors.New("virtual repository mapping id is required")
	}
	originalName := strings.TrimSpace(req.OriginalName)

	var isRemote bool
	virtualRepositoryStateMu.Lock()
	mappings, err := a.updateVirtualRepositoryEntryMappingsLocked(repoID, true, func(entry *virtualRepositoryIndexEntry) error {
		stored := virtualRepositoryMappingByID(entry.Mappings, mappingID)
		if stored == nil {
			return errors.New("virtual repository mapping was not found")
		}
		isLocal := stored.Kind == virtualRepositoryMappingKindLocal
		isRemote = stored.Kind == virtualRepositoryMappingKindRemoteSSH
		normalized, normErr := normalizeVirtualRepositoryEnvVar(req.EnvVar, isLocal)
		if normErr != nil {
			return normErr
		}
		targetKey := virtualRepositoryEnvVarKey(normalized.Name, isLocal)
		origKey := ""
		if originalName != "" {
			origKey = virtualRepositoryEnvVarKey(originalName, isLocal)
		}

		next := make([]VirtualRepositoryEnvVar, 0, len(stored.EnvVars)+1)
		replaced := false
		for _, existing := range stored.EnvVars {
			existingKey := virtualRepositoryEnvVarKey(existing.Name, isLocal)
			if origKey != "" && existingKey == origKey {
				next = append(next, normalized)
				replaced = true
				continue
			}
			if existingKey == targetKey {
				if origKey != "" && origKey != targetKey {
					return fmt.Errorf("environment variable %q already exists on this machine mapping", normalized.Name)
				}
				next = append(next, normalized)
				replaced = true
				continue
			}
			next = append(next, existing)
		}
		if !replaced {
			if len(next) >= virtualRepositoryEnvVarMaxCount {
				return fmt.Errorf("mapping cannot exceed %d environment variables", virtualRepositoryEnvVarMaxCount)
			}
			next = append(next, normalized)
		}
		validated, valErr := validateVirtualRepositoryEnvVars(next, isLocal)
		if valErr != nil {
			return valErr
		}
		stored.EnvVars = validated
		return nil
	})
	virtualRepositoryStateMu.Unlock()
	if err != nil {
		return "", err
	}
	if isRemote {
		a.markVirtualRepositorySyncMutation()
		a.scheduleVirtualRepositorySync()
	}
	return marshalVirtualRepositoryMappings(mappings)
}

// DeleteVirtualRepositoryEnvVar removes one environment variable mapping from
// the specified (repository_id, mapping_id) pair.
func (a *App) DeleteVirtualRepositoryEnvVar(repositoryID, mappingID, name string) (string, error) {
	repoID, err := validateVirtualRepositoryMappingRepositoryID(repositoryID)
	if err != nil {
		return "", err
	}
	mappingID = strings.TrimSpace(mappingID)
	name = strings.TrimSpace(name)
	if mappingID == "" || name == "" {
		return "", errors.New("mapping id and environment variable name are required")
	}

	var isRemote bool
	virtualRepositoryStateMu.Lock()
	mappings, err := a.updateVirtualRepositoryEntryMappingsLocked(repoID, true, func(entry *virtualRepositoryIndexEntry) error {
		stored := virtualRepositoryMappingByID(entry.Mappings, mappingID)
		if stored == nil {
			return errors.New("virtual repository mapping was not found")
		}
		isLocal := stored.Kind == virtualRepositoryMappingKindLocal
		isRemote = stored.Kind == virtualRepositoryMappingKindRemoteSSH
		targetKey := virtualRepositoryEnvVarKey(name, isLocal)
		next := make([]VirtualRepositoryEnvVar, 0, len(stored.EnvVars))
		removed := false
		for _, existing := range stored.EnvVars {
			if virtualRepositoryEnvVarKey(existing.Name, isLocal) == targetKey {
				removed = true
				continue
			}
			next = append(next, existing)
		}
		if !removed {
			return fmt.Errorf("environment variable %q was not found on this machine mapping", name)
		}
		stored.EnvVars = next
		return nil
	})
	virtualRepositoryStateMu.Unlock()
	if err != nil {
		return "", err
	}
	if isRemote {
		a.markVirtualRepositorySyncMutation()
		a.scheduleVirtualRepositorySync()
	}
	return marshalVirtualRepositoryMappings(mappings)
}

// resolveVirtualRepositoryTaskEnvVars dynamically loads the current env var
// mappings for a (repository_id, mapping_id) pair from the virtual repository
// index so mid-session edits take effect without recreating the coding task.
func (a *App) resolveVirtualRepositoryTaskEnvVars(repositoryID, mappingID string) []VirtualRepositoryEnvVar {
	if a == nil {
		return nil
	}
	repoID := strings.TrimSpace(repositoryID)
	if repoID == "" {
		return nil
	}
	item, err := a.virtualRepositoryIndexEntryByID(repoID)
	if err != nil {
		return nil
	}
	mapping, err := resolveVirtualRepositoryMapping(item, mappingID)
	if err != nil || mapping == nil || len(mapping.EnvVars) == 0 {
		return nil
	}
	return cloneVirtualRepositoryEnvVars(mapping.EnvVars)
}

func virtualRepositoryEnvVarsToMap(vars []VirtualRepositoryEnvVar) map[string]string {
	if len(vars) == 0 {
		return nil
	}
	out := make(map[string]string, len(vars))
	for _, v := range vars {
		name := strings.TrimSpace(v.Name)
		if !isValidVirtualRepositoryEnvVarName(name) || isBlockedVirtualRepositoryEnvVarName(name) {
			continue
		}
		if strings.TrimSpace(v.Path) == "" || strings.ContainsAny(v.Path, "\r\n\x00") {
			continue
		}
		out[name] = v.Path
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// Context propagation for task-scoped extra environment variables.
type codingExtraEnvContextKey struct{}

func withCodingExtraEnv(ctx context.Context, env map[string]string) context.Context {
	if len(env) == 0 {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	cloned := make(map[string]string, len(env))
	for k, v := range env {
		if isValidVirtualRepositoryEnvVarName(k) && !isBlockedVirtualRepositoryEnvVarName(k) && !strings.ContainsAny(v, "\r\n\x00") {
			cloned[k] = v
		}
	}
	if len(cloned) == 0 {
		return ctx
	}
	return context.WithValue(ctx, codingExtraEnvContextKey{}, cloned)
}

func codingExtraEnvFromContext(ctx context.Context) map[string]string {
	if ctx == nil {
		return nil
	}
	raw, _ := ctx.Value(codingExtraEnvContextKey{}).(map[string]string)
	if len(raw) == 0 {
		return nil
	}
	return raw
}

// mergeCodingExtraEnv overlays task-scoped environment variables onto a
// process environment slice without mutating os.Environ(). On Windows, keys
// match case-insensitively to prevent duplicate entries.
func mergeCodingExtraEnv(baseEnv []string, extra map[string]string) []string {
	if len(extra) == 0 {
		return baseEnv
	}
	keys := make([]string, 0, len(extra))
	for k, v := range extra {
		if !isValidVirtualRepositoryEnvVarName(k) || isBlockedVirtualRepositoryEnvVarName(k) || strings.ContainsAny(v, "\r\n\x00") {
			continue
		}
		keys = append(keys, k)
	}
	if len(keys) == 0 {
		return baseEnv
	}
	sort.Strings(keys)

	out := make([]string, len(baseEnv), len(baseEnv)+len(keys))
	copy(out, baseEnv)
	caseInsensitive := runtime.GOOS == "windows"
	for _, k := range keys {
		entry := k + "=" + extra[k]
		replaced := false
		for i, existing := range out {
			eq := strings.IndexByte(existing, '=')
			if eq <= 0 {
				continue
			}
			existingKey := existing[:eq]
			if (caseInsensitive && strings.EqualFold(existingKey, k)) || (!caseInsensitive && existingKey == k) {
				out[i] = entry
				replaced = true
				break
			}
		}
		if !replaced {
			out = append(out, entry)
		}
	}
	return out
}

// wrapRemoteCommandWithExtraEnv prefixes a remote POSIX shell command with
// safely quoted `export KEY='VAL'` statements. Values starting with `~/`
// expand via "$HOME" so CMake/build tools receive a real path rather than a
// literal tilde.
func wrapRemoteCommandWithExtraEnv(command string, env map[string]string) string {
	if len(env) == 0 || strings.TrimSpace(command) == "" {
		return command
	}
	keys := make([]string, 0, len(env))
	for k, v := range env {
		if !isValidVirtualRepositoryEnvVarName(k) || isBlockedVirtualRepositoryEnvVarName(k) || strings.ContainsAny(v, "\r\n\x00") {
			continue
		}
		keys = append(keys, k)
	}
	if len(keys) == 0 {
		return command
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString("export")
	for _, k := range keys {
		val := env[k]
		b.WriteByte(' ')
		b.WriteString(k)
		b.WriteByte('=')
		if val == "~" {
			b.WriteString(`"$HOME"`)
		} else if strings.HasPrefix(val, "~/") {
			b.WriteString(`"$HOME"'`)
			b.WriteString(strings.ReplaceAll(val[1:], "'", `'\''`))
			b.WriteByte('\'')
		} else {
			b.WriteByte('\'')
			b.WriteString(strings.ReplaceAll(val, "'", `'\''`))
			b.WriteByte('\'')
		}
	}
	b.WriteString("; ")
	b.WriteString(command)
	return b.String()
}

// formatVirtualRepositoryEnvPromptSection renders a concise workspace context
// snippet so the coding agent knows these env vars are already injected.
func formatVirtualRepositoryEnvPromptSection(vars []VirtualRepositoryEnvVar) string {
	if len(vars) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("[Virtual Repository Environment Variables]\n")
	b.WriteString("以下路径环境变量已自动注入当前工具执行环境，执行编译、安装或脚本（如 CMake）时可直接引用环境变量，无需硬编码路径：\n")
	for _, v := range vars {
		b.WriteString("- ")
		b.WriteString(v.Name)
		b.WriteString(" = ")
		b.WriteString(v.Path)
		if desc := strings.TrimSpace(v.Description); desc != "" {
			b.WriteString(" (")
			b.WriteString(desc)
			b.WriteString(")")
		}
		b.WriteByte('\n')
	}
	return strings.TrimSpace(b.String())
}

// buildVirtualRepositoryTaskMetaTags generates sanitized task metadata tags
// linking a coding task back to the virtual repository and machine mapping
// that launched it.
func buildVirtualRepositoryTaskMetaTags(repoID, mappingID string) []string {
	tags := make([]string, 0, 2)
	if cleaned := sanitizeTaskMetadataTagValue(repoID); cleaned != "" {
		tags = append(tags, "vrepo_id:"+cleaned)
	}
	if cleaned := sanitizeTaskMetadataTagValue(mappingID); cleaned != "" {
		tags = append(tags, "vrepo_mapping_id:"+cleaned)
	}
	return tags
}

// parseVirtualRepositoryTaskMetaTags extracts the virtual repository and
// machine mapping IDs persisted on a coding task record's Tags slice.
// When multiple tags exist (e.g. legacy records), the last tag wins.
func parseVirtualRepositoryTaskMetaTags(tags []string) (repoID, mappingID string) {
	for _, raw := range tags {
		tag := strings.TrimSpace(raw)
		if strings.HasPrefix(tag, "vrepo_id:") {
			if v := strings.TrimSpace(strings.TrimPrefix(tag, "vrepo_id:")); v != "" {
				repoID = v
			}
		} else if strings.HasPrefix(tag, "vrepo_mapping_id:") {
			if v := strings.TrimSpace(strings.TrimPrefix(tag, "vrepo_mapping_id:")); v != "" {
				mappingID = v
			}
		}
	}
	return repoID, mappingID
}
